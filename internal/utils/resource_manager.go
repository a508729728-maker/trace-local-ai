package utils

import (
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ResourcePolicy 资源管理策略（智能调度的唯一状态源）
//
// SOLID 单一职责：本结构是「并行度档位」的唯一权威来源——
//
//	静态上限：MaxWorkers / MaxInferBatchSize（由 initializePolicy 从硬件推导）
//	动态档位：CurrentWorkers / WorkerThreads / InferBatchSize / BatchSize（由 adjustPolicy 每 10s 按压力 slowDown/speedUp）
//
// 下游（ResolveEmbedConfig）只做「调度档位 → 物理约束」的映射，不再自行写死任何并行度数值。
//
// ⚠️ 旧语义遗留字段（调度器内部调速仍在维护，但 EmbedConfig 已不消费）：
//
//	WorkerThreads / MaxWorkerThreads 曾是"per-worker ONNX 线程"语义（= cores/maxWorkers）；
//	ONNX 线程池改为 session 级全局共享后（= min(cores,8)，见 ResolveEmbedConfig），
//	这两个字段不再参与线程池推导——若将其用作全局池上限会把 8 核机的池压回 2 线程
//	（2026-09-05 实测吞吐 18-22 texts/s 的根因）。调速由 CurrentWorkers/InferBatchSize 承担。
type ResourcePolicy struct {
	MaxWorkers         int           // 最大并发数（硬件推导 = cores/2，保证每 worker ≥2 线程时总线程 = 核数）
	CurrentWorkers     int           // 当前并发数（调度器动态调整）
	WorkerThreads      int           // 【已废弃·仅日志审计】旧 per-worker 线程档位（调度器仍动态维护，无消费方）
	MaxWorkerThreads   int           // 【已废弃·仅日志审计】旧 per-worker 线程上限（不得用作 ONNX 全局池上限）
	InferBatchSize     int           // 推理级 batch 目标（调度器动态调整）
	MaxInferBatchSize  int           // 推理 batch 上限（调度器可爬升的最大值；物理上限由 ResolveEmbedConfig 再按内存/响应性收紧）
	BatchSize          int           // 批量处理大小（文档索引批次）
	MinBatchSize       int           // 最小批量大小
	MaxBatchSize       int           // 最大批量大小
	MemoryLimitMB      uint64        // 内存限制(MB) - 基于可用内存动态计算
	CPULimitPercent    int           // CPU使用率限制(%)
	AdjustmentInterval time.Duration // 调整间隔
	SlowdownFactor     float64       // 降速因子
	SpeedupFactor      float64       // 加速因子
	ReservePercent     int           // 预留资源百分比(给系统)
	AllocatePercent    int           // 分配给索引的资源百分比
}

// minInferBatchSize 推理 batch 下限（调度器 slowDown 的最低档位；过小则单次 Run 开销占比过高）
const minInferBatchSize = 16

// DefaultResourcePolicy 返回按硬件推导的默认策略（不依赖管理器实例，供单元测试 /
// embedder 早期创建等「无管理器」场景兜底；与 initializePolicy 的推导公式完全一致，单一来源）。
func DefaultResourcePolicy() *ResourcePolicy {
	cores := runtime.NumCPU()
	if cores < 1 {
		cores = 1
	}
	maxWorkers := cores / 2
	if maxWorkers < 1 {
		maxWorkers = 1
	}
	threadsPerWorker := cores / maxWorkers
	if threadsPerWorker < 1 {
		threadsPerWorker = 1
	}
	return &ResourcePolicy{
		MaxWorkers:        maxWorkers,
		CurrentWorkers:    maxWorkers,
		WorkerThreads:     threadsPerWorker,
		MaxWorkerThreads:  threadsPerWorker,
		InferBatchSize:    64,
		MaxInferBatchSize: 96,
		BatchSize:         1000,
		MinBatchSize:      100,
		MaxBatchSize:      2000,
		MemoryLimitMB:     4096,
		CPULimitPercent:   80,
	}
}

// ResourceManager 智能资源管理器
type ResourceManager struct {
	policy          *ResourcePolicy
	logger          *Logger
	startMu         sync.Mutex // 保护 stopCh 重建与 started/stopped 状态切换
	stopCh          chan struct{}
	stopped         atomic.Bool
	started         atomic.Bool // 动态调速循环是否已启动（幂等保护）
	isIndexing      atomic.Bool // 标记是否正在索引
	systemMemoryMB  uint64
	systemCPUCount  int
	lastSnapshot    *ResourceSnapshot
	isUnderPressure atomic.Bool
	lastGCCount     uint32
	lastAdjustTime  time.Time
}

// NewResourceManager 创建智能资源管理器
func NewResourceManager(logger *Logger) *ResourceManager {
	rm := &ResourceManager{
		logger:         logger,
		stopCh:         make(chan struct{}),
		systemCPUCount: runtime.NumCPU(),
		systemMemoryMB: getSystemTotalMemoryMB(),
		policy: &ResourcePolicy{
			MaxWorkers:         runtime.NumCPU(),
			CurrentWorkers:     1,
			WorkerThreads:      2,
			MaxWorkerThreads:   2,
			InferBatchSize:     64,
			MaxInferBatchSize:  96,
			BatchSize:          500,
			MinBatchSize:       100,
			MaxBatchSize:       2000,
			MemoryLimitMB:      0, // 初始化后根据可用内存计算
			CPULimitPercent:    80,
			AdjustmentInterval: 10 * time.Second,
			SlowdownFactor:     0.7,
			SpeedupFactor:      1.3,
			ReservePercent:     20, // 预留20%可用资源给系统
			AllocatePercent:    70, // 分配70%可用资源给索引
		},
	}

	// 根据系统配置初始化策略
	rm.initializePolicy()

	return rm
}

// getSystemTotalMemoryMB 获取系统总内存(MB)
func getSystemTotalMemoryMB() uint64 {
	var modkernel32 = windows.NewLazyDLL("kernel32.dll")
	var procGlobalMemoryStatusEx = modkernel32.NewProc("GlobalMemoryStatusEx")

	type memoryStatusEx struct {
		dwLength                uint32
		dwMemoryLoad            uint32
		ullTotalPhys            uint64
		ullAvailPhys            uint64
		ullTotalPageFile        uint64
		ullAvailPageFile        uint64
		ullTotalVirtual         uint64
		ullAvailVirtual         uint64
		ullAvailExtendedVirtual uint64
	}

	var memStatus memoryStatusEx
	memStatus.dwLength = uint32(unsafe.Sizeof(memStatus))

	ret, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&memStatus)))
	if ret == 0 {
		return 8192
	}
	return memStatus.ullTotalPhys / 1024 / 1024
}

// getSystemAvailableMemoryMB 获取当前系统可用内存(MB)
func getSystemAvailableMemoryMB() uint64 {
	var modkernel32 = windows.NewLazyDLL("kernel32.dll")
	var procGlobalMemoryStatusEx = modkernel32.NewProc("GlobalMemoryStatusEx")

	type memoryStatusEx struct {
		dwLength                uint32
		dwMemoryLoad            uint32
		ullTotalPhys            uint64
		ullAvailPhys            uint64
		ullTotalPageFile        uint64
		ullAvailPageFile        uint64
		ullTotalVirtual         uint64
		ullAvailVirtual         uint64
		ullAvailExtendedVirtual uint64
	}

	var memStatus memoryStatusEx
	memStatus.dwLength = uint32(unsafe.Sizeof(memStatus))

	ret, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&memStatus)))
	if ret == 0 {
		return 4096
	}
	return memStatus.ullAvailPhys / 1024 / 1024
}

// initializePolicy 根据系统配置初始化策略
//
// 并行度档位全部从硬件推导（无魔法数字）：
//
//	最优剖面 = (cores/2) 个 worker × 2 线程/worker = 总线程 = 核数，满算力且不过订阅。
//	ONNX intra-op 线程 < 2 时无并行价值，故按 2 线程粒度切分 worker 数。
//
// 调度器从「最优剖面」起步，仅在真实资源压力下退让（adjustPolicy 每 10s slowDown/speedUp）。
func (rm *ResourceManager) initializePolicy() {
	// 获取当前系统可用内存
	availableMemoryMB := getSystemAvailableMemoryMB()

	cores := rm.systemCPUCount
	if cores < 1 {
		cores = 1
	}

	// ---------- 并行度剖面（硬件推导，单一公式） ----------
	// worker = cores/2：每 worker 2 线程时 worker×threads = (cores/2)×2 = cores = 满核
	maxWorkers := cores / 2
	if maxWorkers < 1 {
		maxWorkers = 1
	}
	threadsPerWorker := cores / maxWorkers
	if threadsPerWorker < 1 {
		threadsPerWorker = 1
	}
	rm.policy.MaxWorkers = maxWorkers
	rm.policy.MaxWorkerThreads = threadsPerWorker
	rm.policy.CurrentWorkers = maxWorkers // 起始即最优剖面，调度器按压力退让
	rm.policy.WorkerThreads = threadsPerWorker

	// 根据系统配置设置批次参数（文档索引批次，与向量推理 batch 相互独立）
	if cores <= 2 {
		rm.policy.BatchSize = 200
		rm.policy.CPULimitPercent = 60
		rm.logger.Info("Detected low-end system (<=2 cores), setting conservative policy")
	} else if cores <= 4 {
		rm.policy.BatchSize = 500
		rm.policy.CPULimitPercent = 70
		rm.logger.Info("Detected medium system (4 cores), setting balanced policy")
	} else if cores <= 8 {
		rm.policy.BatchSize = 1000
		rm.policy.CPULimitPercent = 80
		rm.logger.Info("Detected high-end system (<=8 cores), setting aggressive policy")
	} else {
		rm.policy.BatchSize = 2000
		rm.policy.CPULimitPercent = 85
		rm.logger.Info("Detected workstation system (>8 cores), setting maximum policy")
	}

	// 根据可用内存调整批量大小和内存限制
	// 核心逻辑：内存限制 = 可用内存 × 分配比例
	// 预留20%可用资源给系统，分配70%给索引任务
	rm.policy.MemoryLimitMB = availableMemoryMB * uint64(rm.policy.AllocatePercent) / 100

	// 根据可用内存调整batch size
	if availableMemoryMB < 2048 {
		rm.policy.BatchSize = int(float64(rm.policy.BatchSize) * 0.3)
	} else if availableMemoryMB < 4096 {
		rm.policy.BatchSize = int(float64(rm.policy.BatchSize) * 0.6)
	} else if availableMemoryMB < 8192 {
		rm.policy.BatchSize = int(float64(rm.policy.BatchSize) * 0.8)
	} else if availableMemoryMB < 16384 {
		rm.policy.BatchSize = int(float64(rm.policy.BatchSize) * 0.9)
	}
	// 超大内存系统保持原始batch size

	rm.logger.Infof("Resource policy initialized: CPU=%d cores, Memory=%dMB (available=%dMB), MaxWorkers=%d, CurrentWorkers=%d, WorkerThreads=%d, InferBatchSize=%d, MaxInferBatchSize=%d, BatchSize=%d, MemoryLimit=%dMB",
		rm.systemCPUCount, rm.systemMemoryMB, availableMemoryMB, rm.policy.MaxWorkers, rm.policy.CurrentWorkers,
		rm.policy.WorkerThreads, rm.policy.InferBatchSize, rm.policy.MaxInferBatchSize, rm.policy.BatchSize, rm.policy.MemoryLimitMB)
}

// Start 启动资源监控和动态调整（Stop 后可再次 Start，适配每次索引重建复用同一管理器）
func (rm *ResourceManager) Start() {
	rm.startMu.Lock()
	defer rm.startMu.Unlock()

	// 幂等保护：防止 Phase 2 多批次重复启动多个调速循环
	if rm.started.Load() {
		return
	}
	// 上一轮 Stop 已关闭 stopCh：重启必须换新 channel，否则循环会立即退出
	rm.stopCh = make(chan struct{})
	ch := rm.stopCh
	rm.stopped.Store(false)
	rm.started.Store(true)

	go func() {
		ticker := time.NewTicker(rm.policy.AdjustmentInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				rm.adjustPolicy()
			case <-ch:
				return
			}
		}
	}()
}

// Stop 停止资源管理器（优雅关闭：等待索引完成）
func (rm *ResourceManager) Stop() {
	// 如果正在索引，等待完成或超时
	if rm.isIndexing.Load() {
		rm.logger.Warn("Indexing in progress, waiting for completion...")

		timeout := time.After(30 * time.Minute)
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-timeout:
				rm.logger.Error("Indexing timeout, force shutdown")
				goto shutdown
			case <-ticker.C:
				if !rm.isIndexing.Load() {
					rm.logger.Info("Indexing completed, shutting down")
					goto shutdown
				}
			}
		}

	shutdown:
	}

	rm.startMu.Lock()
	if !rm.started.Swap(false) {
		rm.startMu.Unlock()
		return
	}
	close(rm.stopCh)
	rm.stopped.Store(true)
	rm.startMu.Unlock()
}

// SetIndexingStatus 设置索引状态
//
// 日志语义（跨夜日志实证）：重建按批循环，每批都会 true→false，
// 此前每批都输出 "Indexing completed"，57 条批次日志冒充 1 条整体完成。
// 现改为：状态未变不刷屏；开始打 Info（带批次限定），结束只打 Debug——
// 「整体完成」由插件 logBuildCompletion 的 Indexing complete. Total 兜底。
func (rm *ResourceManager) SetIndexingStatus(indexing bool) {
	if rm.isIndexing.Swap(indexing) == indexing {
		return
	}
	if indexing {
		rm.logger.Info("Indexing in progress (batch start)")
	} else {
		rm.logger.Debug("Indexing batch idle")
	}
}

// IsIndexing 检查是否正在索引
func (rm *ResourceManager) IsIndexing() bool {
	return rm.isIndexing.Load()
}

// GetCurrentWorkers 获取当前建议并发数
func (rm *ResourceManager) GetCurrentWorkers() int {
	return rm.policy.CurrentWorkers
}

// GetCurrentBatchSize 获取当前建议批量大小
func (rm *ResourceManager) GetCurrentBatchSize() int {
	return rm.policy.BatchSize
}

// adjustPolicy 动态调整资源策略
func (rm *ResourceManager) adjustPolicy() {
	if rm.lastSnapshot == nil {
		return
	}

	// 实时更新可用内存限制：内存限制 = 当前可用内存 × 分配比例
	availableMemoryMB := getSystemAvailableMemoryMB()
	newMemoryLimitMB := availableMemoryMB * uint64(rm.policy.AllocatePercent) / 100

	if newMemoryLimitMB != rm.policy.MemoryLimitMB {
		rm.logger.Infof("Updating memory limit based on available memory: %dMB -> %dMB (available=%dMB)",
			rm.policy.MemoryLimitMB, newMemoryLimitMB, availableMemoryMB)
		rm.policy.MemoryLimitMB = newMemoryLimitMB
	}

	snapshot := rm.lastSnapshot
	underPressure := false

	// 内存压力：基于AllocMB（实际堆内存）判断
	if snapshot.AllocMB > float64(rm.policy.MemoryLimitMB) {
		underPressure = true
	}

	// GC压力：增量GC次数（两次采样间隔内的增量）
	deltaGCCount := 0
	if snapshot.GCCount > rm.lastGCCount {
		deltaGCCount = int(snapshot.GCCount - rm.lastGCCount)
	}
	rm.lastGCCount = snapshot.GCCount

	// 每10秒超过50次GC认为压力过大（索引任务会产生大量临时对象，需要更高阈值）
	if deltaGCCount > 50 {
		underPressure = true
	}

	// Goroutine数量过多
	if snapshot.NumGoroutines > rm.policy.MaxWorkers*15 {
		underPressure = true
	}

	rm.isUnderPressure.Store(underPressure)

	if underPressure {
		rm.slowDown()
	} else {
		rm.speedUp()
	}
}

// slowDown 降低处理速度（并行度全剖面退让：worker / 线程 / 推理 batch / 文档 batch）
// 取整方向：降速向下取整（floor），保证真正降下来。
func (rm *ResourceManager) slowDown() {
	newWorkers := int(math.Max(1, math.Floor(float64(rm.policy.CurrentWorkers)*rm.policy.SlowdownFactor)))
	if newWorkers != rm.policy.CurrentWorkers {
		rm.logger.Warnf("Resource pressure detected, reducing workers: %d -> %d",
			rm.policy.CurrentWorkers, newWorkers)
		rm.policy.CurrentWorkers = newWorkers
	}

	newThreads := int(math.Max(1, math.Floor(float64(rm.policy.WorkerThreads)*rm.policy.SlowdownFactor)))
	if newThreads != rm.policy.WorkerThreads {
		rm.logger.Warnf("Resource pressure detected, reducing worker threads: %d -> %d",
			rm.policy.WorkerThreads, newThreads)
		rm.policy.WorkerThreads = newThreads
	}

	newInferBatch := int(math.Max(minInferBatchSize, math.Floor(float64(rm.policy.InferBatchSize)*rm.policy.SlowdownFactor)))
	if newInferBatch != rm.policy.InferBatchSize {
		rm.logger.Warnf("Resource pressure detected, reducing infer batch: %d -> %d",
			rm.policy.InferBatchSize, newInferBatch)
		rm.policy.InferBatchSize = newInferBatch
	}

	newBatchSize := int(math.Max(float64(rm.policy.MinBatchSize),
		math.Floor(float64(rm.policy.BatchSize)*rm.policy.SlowdownFactor)))
	if int(newBatchSize) != rm.policy.BatchSize {
		rm.logger.Warnf("Resource pressure detected, reducing batch size: %d -> %d",
			rm.policy.BatchSize, newBatchSize)
		rm.policy.BatchSize = newBatchSize
	}
}

// speedUp 提高处理速度（并行度全剖面恢复：worker / 线程 / 推理 batch / 文档 batch）
// 取整方向：加速向上取整（ceil），否则 2×1.3=2.6→2 会永久卡在低位无法爬升。
func (rm *ResourceManager) speedUp() {
	newWorkers := int(math.Min(float64(rm.policy.MaxWorkers),
		math.Ceil(float64(rm.policy.CurrentWorkers)*rm.policy.SpeedupFactor)))
	if newWorkers != rm.policy.CurrentWorkers {
		rm.logger.Infof("Resource pressure relieved, increasing workers: %d -> %d",
			rm.policy.CurrentWorkers, newWorkers)
		rm.policy.CurrentWorkers = newWorkers
	}

	newThreads := int(math.Min(float64(rm.policy.MaxWorkerThreads),
		math.Ceil(float64(rm.policy.WorkerThreads)*rm.policy.SpeedupFactor)))
	if newThreads != rm.policy.WorkerThreads {
		rm.logger.Infof("Resource pressure relieved, increasing worker threads: %d -> %d",
			rm.policy.WorkerThreads, newThreads)
		rm.policy.WorkerThreads = newThreads
	}

	newInferBatch := int(math.Min(float64(rm.policy.MaxInferBatchSize),
		math.Ceil(float64(rm.policy.InferBatchSize)*rm.policy.SpeedupFactor)))
	if newInferBatch != rm.policy.InferBatchSize {
		rm.logger.Infof("Resource pressure relieved, increasing infer batch: %d -> %d",
			rm.policy.InferBatchSize, newInferBatch)
		rm.policy.InferBatchSize = newInferBatch
	}

	newBatchSize := int(math.Min(float64(rm.policy.MaxBatchSize),
		math.Ceil(float64(rm.policy.BatchSize)*rm.policy.SpeedupFactor)))
	if int(newBatchSize) != rm.policy.BatchSize {
		rm.logger.Infof("Resource pressure relieved, increasing batch size: %d -> %d",
			rm.policy.BatchSize, newBatchSize)
		rm.policy.BatchSize = newBatchSize
	}
}

// GetPolicy 获取当前策略
func (rm *ResourceManager) GetPolicy() *ResourcePolicy {
	return rm.policy
}
