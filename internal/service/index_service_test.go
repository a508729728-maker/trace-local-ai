package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/sysload"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== ExecuteIndex 扫描互斥锁回归测试（P0-2） ====================

// TestExecuteIndex_RejectsConcurrentBuild 验证：索引构建中重复触发 ExecuteIndex
// 立即返回「正在构建」错误，且不破坏原始进行中的状态（防并发双写）
func TestExecuteIndex_RejectsConcurrentBuild(t *testing.T) {
	logger := utils.NewLogger()
	is := &IndexService{
		logger:          logger,
		indexingDone:    make(chan struct{}),
		resourceManager: utils.NewResourceManager(logger),
		resourceMonitor: utils.NewResourceMonitor(logger, time.Second),
	}

	// 模拟已有索引任务进行中
	is.indexingMu.Lock()
	is.isIndexing = true
	is.indexingMu.Unlock()

	_, err := is.ExecuteIndex(&model.IndexRequest{})
	if err == nil {
		t.Fatal("expected error when indexing is already in progress")
	}
	if !strings.Contains(err.Error(), "正在构建") {
		t.Fatalf("expected '正在构建' in error, got: %v", err)
	}

	// 被拒绝的重复请求不得清除原始任务的状态
	is.indexingMu.Lock()
	defer is.indexingMu.Unlock()
	if !is.isIndexing {
		t.Error("isIndexing should remain true after rejected duplicate request")
	}
}

// ==================== WaitForCompletion 退出等待回归测试 ====================

// TestWaitForCompletion_ReturnsImmediatelyWhenIdle 未在构建时应立即返回。
// 回归点：indexingDone 在构造时是未关闭通道，若进程内从未跑过全量构建
// （只做增量入库），无条件等待会一直阻塞到 kernel 外层 8s 超时，
// 退出时白白多等 8 秒并打出「Index shutdown timeout」误导性告警。
func TestWaitForCompletion_ReturnsImmediatelyWhenIdle(t *testing.T) {
	is := &IndexService{
		logger:       utils.NewLogger(),
		indexingDone: make(chan struct{}), // 构造后从未关闭
	}

	done := make(chan struct{})
	go func() {
		is.WaitForCompletion()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("空闲状态 WaitForCompletion 应立即返回，不应阻塞在未关闭的 indexingDone 上")
	}
}

// TestWaitForCompletion_WaitsForBuildDone 构建中时等待完成信号，信号关闭后返回。
func TestWaitForCompletion_WaitsForBuildDone(t *testing.T) {
	is := &IndexService{
		logger:       utils.NewLogger(),
		indexingDone: make(chan struct{}),
	}
	is.indexingMu.Lock()
	is.isIndexing = true
	is.indexingMu.Unlock()

	returned := make(chan struct{})
	go func() {
		is.WaitForCompletion()
		close(returned)
	}()

	select {
	case <-returned:
		t.Fatal("索引构建中不应立即返回")
	case <-time.After(100 * time.Millisecond):
	}

	is.indexingMu.Lock()
	close(is.indexingDone)
	is.indexingMu.Unlock()

	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("索引完成后 WaitForCompletion 应返回")
	}
}

// TestExecuteIndex_AllowsSequentialCalls 验证：互斥状态释放后可再次触发（状态可复用）
func TestExecuteIndex_AllowsSequentialCalls(t *testing.T) {
	logger := utils.NewLogger()
	is := &IndexService{
		logger:          logger,
		indexingDone:    make(chan struct{}),
		resourceManager: utils.NewResourceManager(logger),
		resourceMonitor: utils.NewResourceMonitor(logger, time.Second),
	}

	// 模拟上一轮索引已完成并释放互斥
	is.indexingMu.Lock()
	is.isIndexing = false
	is.indexingMu.Unlock()

	// 第一次调用应通过互斥守卫（进入后续流程，此处依赖缺失会报错而非「正在构建」，
	// 证明守卫未误拦）——用非互斥错误区分
	_, err := is.ExecuteIndex(&model.IndexRequest{})
	if err != nil && strings.Contains(err.Error(), "正在构建") {
		t.Fatalf("unexpected rejection when not indexing: %v", err)
	}
}

// ==================== WaitForShutdown 退出等待回归测试（finish-or-checkpoint） ====================

// newShutdownTestService 构造退出等待测试用 IndexService（isIndexing=false、通道未关闭）
func newShutdownTestService() *IndexService {
	logger := utils.NewLogger()
	return &IndexService{
		logger:          logger,
		indexingDone:    make(chan struct{}),
		resourceManager: utils.NewResourceManager(logger),
		resourceMonitor: utils.NewResourceMonitor(logger, time.Second),
	}
}

// TestWaitForShutdown_IdleReturnsImmediately 空闲时应立即返回 true，不再白等 8 秒。
func TestWaitForShutdown_IdleReturnsImmediately(t *testing.T) {
	is := newShutdownTestService()

	start := time.Now()
	ok := is.WaitForShutdown(3*time.Minute, 300*time.Millisecond)
	elapsed := time.Since(start)

	if !ok {
		t.Fatal("空闲状态 WaitForShutdown 应返回 true")
	}
	if elapsed > time.Second {
		t.Fatalf("空闲状态应立即返回，实际耗时 %v", elapsed)
	}
}

// TestWaitForShutdown_ProgressExtendsWait 索引持续推进时不应触发停滞取消，
// 完成信号关闭后返回 true（超越历史 8s 硬上限的关键行为）。
func TestWaitForShutdown_ProgressExtendsWait(t *testing.T) {
	is := newShutdownTestService()
	is.indexingMu.Lock()
	is.isIndexing = true
	is.indexingMu.Unlock()

	returned := make(chan bool)
	go func() {
		// 停滞阈值 600ms；后台每 100ms 推进一次文件计数，保持「有进度」
		go func() {
			for i := 0; i < 12; i++ {
				is.resourceMonitor.IncrementFilesProcessed(10)
				time.Sleep(100 * time.Millisecond)
			}
			is.indexingMu.Lock()
			close(is.indexingDone)
			is.indexingMu.Unlock()
		}()
		returned <- is.WaitForShutdown(3*time.Minute, 600*time.Millisecond)
	}()

	select {
	case ok := <-returned:
		if !ok {
			t.Fatal("持续推进且最终完成的索引应返回 true，而非停滞取消")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("WaitForShutdown 应在完成信号关闭后及时返回")
	}
}

// TestWaitForShutdown_StallRequestsCancel 停滞（无进度）时应请求断点取消，
// 并在取消宽限窗口后返回（cancelFunc 为 nil 时 Cancel 是 no-op，走强制放行分支）。
func TestWaitForShutdown_StallRequestsCancel(t *testing.T) {
	is := newShutdownTestService()
	is.indexingMu.Lock()
	is.isIndexing = true
	is.indexingMu.Unlock()

	start := time.Now()
	// 停滞阈值 300ms：开始后无任何进度，应在 300ms 后请求取消
	ok := is.WaitForShutdown(3*time.Minute, 300*time.Millisecond)
	elapsed := time.Since(start)

	if ok {
		t.Fatal("停滞索引（取消无果）应返回 false 而非谎报完成")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("停滞取消应快速放行，实际耗时 %v", elapsed)
	}
}

// ==================== throttleGate 前台/后台节流裁决回归测试 ====================

// newGovernorForTest 构造未启动采样的真实 Governor：
// 初始档位 Normal（BaseSleepMs=200）且未 Start（DutySleepMs 恒 0），节流时长确定。
func newGovernorForTest() *sysload.Governor {
	return sysload.NewGovernor(sysload.Options{})
}

// TestThrottleGate_NilGovernorNoop governor 未启用时裁决为 no-op，立即放行。
func TestThrottleGate_NilGovernorNoop(t *testing.T) {
	start := time.Now()
	if err := throttleGate(nil, false, context.Background()); err != nil {
		t.Fatalf("nil governor 不应报错: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("nil governor 应立即返回，实际耗时 %v", elapsed)
	}
}

// TestThrottleGate_ForegroundSkipsThrottle 核心回归点：前台任务跳过节奏让路，
// 后台任务仍按档位睡眠（未启动 Governor 固定 Normal 档 200ms）。
func TestThrottleGate_ForegroundSkipsThrottle(t *testing.T) {
	gov := newGovernorForTest()
	defer gov.Stop()

	// 前台：不睡，应在远小于 BaseSleepMs 的时间内返回
	start := time.Now()
	if err := throttleGate(gov, true, context.Background()); err != nil {
		t.Fatalf("前台任务不应报错: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= 150*time.Millisecond {
		t.Fatalf("前台任务不应执行节奏休眠（BaseSleepMs=200ms），实际耗时 %v", elapsed)
	}

	// 后台：必须睡满一个节流周期（200ms），证明让路机制未被破坏
	start = time.Now()
	if err := throttleGate(gov, false, context.Background()); err != nil {
		t.Fatalf("后台任务不应报错: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 200*time.Millisecond {
		t.Fatalf("后台任务应保留节奏让路（≥200ms），实际耗时 %v", elapsed)
	}
}

// TestThrottleGate_HardProtectionAppliesToForeground 硬保护对前台同样生效：
// 手动暂停态下，前台任务也必须阻塞放弃，不得绕过 WaitIfPaused。
func TestThrottleGate_HardProtectionAppliesToForeground(t *testing.T) {
	gov := newGovernorForTest()
	defer gov.Stop()

	gov.SetPaused(true)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := throttleGate(gov, true, ctx)
	if err == nil {
		t.Fatal("暂停态下前台任务应返回错误（硬保护不可绕过）")
	}
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("暂停态下应阻塞到 ctx 超时（而非立即放行），实际耗时 %v", elapsed)
	}

	// 恢复后前台任务立即放行
	gov.SetPaused(false)
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if err := throttleGate(gov, true, ctx2); err != nil {
		t.Fatalf("恢复后前台任务应放行: %v", err)
	}
}
