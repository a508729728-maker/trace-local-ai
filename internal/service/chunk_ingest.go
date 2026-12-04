package service

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/event"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// chunk_ingest.go 切片正文入库通道（大文件流水线 P0 §3.2）。
//
// 职责边界：
//   - 生产方（向量插件）通过 EventBus 发布 event.TopicVectorChunks，插件进程不直接写主程序库；
//   - 本服务在事件回调里只做「非阻塞入队 + 切片拷贝」，绝不因为磁盘 IO 阻塞 RPC 线程；
//   - 单 worker 串行落库（SQLite 单写入者），批量事务由 ChunkWriter 实现负责。
//
// 依赖倒置：本服务只依赖 ChunkWriter 小接口，不直接引用 search 包具体类型，
// 便于单测替换与后续存储实现演进（SOLID-D / SOLID-I）。

const (
	// chunkIngestQueueSize 入库队列容量（以「批」为单位，不是切片条数）。
	// 单批 ≤200 条或 ≤1MB（生产方约定），64 批足以吸收一次大文件解析的突发上报。
	chunkIngestQueueSize = 64
)

// ChunkWriter 切片正文落库端（由 search.FTSIndex 实现）。
type ChunkWriter interface {
	// UpsertChunks 写入/覆盖单个文件的切片，返回实际写入条数。
	UpsertChunks(fileID string, chunks []model.ChunkRecord) (int, error)
}

// ChunkIngestService 切片正文入库服务：事件 → 队列 → 单 worker 批量落库。
type ChunkIngestService struct {
	writer ChunkWriter
	logger *utils.Logger
	queue  chan event.VectorChunksEvent

	// done worker 退出时关闭；started 标记 worker 是否已启动（供 Wait 避免空等）。
	done     chan struct{}
	closeOne sync.Once
	started  atomic.Bool

	// 计数仅用于诊断与日志，不做业务判断。
	written atomic.Int64 // 成功写入的切片条数
	dropped atomic.Int64 // 队列满被丢弃的批次数
	failed  atomic.Int64 // 落库失败的批次数
}

// NewChunkIngestService 创建入库服务（writer 为 nil 时 worker 启动即退出）。
func NewChunkIngestService(writer ChunkWriter, logger *utils.Logger) *ChunkIngestService {
	return &ChunkIngestService{
		writer: writer,
		logger: logger,
		queue:  make(chan event.VectorChunksEvent, chunkIngestQueueSize),
		done:   make(chan struct{}),
	}
}

// Enqueue 非阻塞入队一个切片批次。
//
// 调用方为 EventBus 订阅者（同步执行），因此这里绝不能阻塞：
// 队列满时丢弃本批并累计 dropped，由上层日志与诊断接口暴露，
// 避免拖慢插件 RPC 线程（丢数据优于阻塞解析流水线）。
func (s *ChunkIngestService) Enqueue(ev event.VectorChunksEvent) {
	if s == nil {
		return
	}

	fileID := strings.TrimSpace(ev.FileID)
	if fileID == "" {
		s.logWarnf("[ChunkIngest] drop batch: empty file id (path=%s, chunks=%d)", ev.Path, len(ev.Chunks))
		return
	}
	if len(ev.Chunks) == 0 {
		return
	}

	// 拷贝切片并统一覆盖 FileID：订阅者不能修改生产方（插件 RPC 序列化）传入的数据，
	// 同时保证落库键与事件 FileID 一致。
	batch := event.VectorChunksEvent{
		FileID: fileID,
		Path:   ev.Path,
		Chunks: make([]model.ChunkRecord, len(ev.Chunks)),
	}
	copy(batch.Chunks, ev.Chunks)
	for i := range batch.Chunks {
		batch.Chunks[i].FileID = fileID
	}

	select {
	case s.queue <- batch:
	default:
		s.dropped.Add(1)
		s.logWarnf("[ChunkIngest] queue full, drop batch (file=%s, chunks=%d)", fileID, len(batch.Chunks))
	}
}

// Run 启动单 worker 落库循环（阻塞，应在独立 goroutine 中调用）。
// ctx 取消时先把队列中剩余批次落盘再退出，尽力保证已接收数据不丢失。
func (s *ChunkIngestService) Run(ctx context.Context) {
	if s == nil {
		return
	}
	if !s.started.CompareAndSwap(false, true) {
		s.logWarnf("[ChunkIngest] worker already started, ignore duplicate Run")
		return
	}
	defer s.closeOne.Do(func() { close(s.done) })

	if s.writer == nil {
		s.logWarn("[ChunkIngest] writer is nil, worker exits")
		return
	}

	for {
		select {
		case <-ctx.Done():
			s.drain()
			s.logInfof("[ChunkIngest] worker stopped (written=%d dropped=%d failed=%d)",
				s.written.Load(), s.dropped.Load(), s.failed.Load())
			return
		case ev := <-s.queue:
			s.persist(ev)
		}
	}
}

// Wait 等待 worker 退出（最多 timeout），返回是否在超时内退出。
// worker 未启动（后台初始化未执行）时立即返回 true，避免退出流程空等。
func (s *ChunkIngestService) Wait(timeout time.Duration) bool {
	if s == nil || !s.started.Load() {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-s.done:
		return true
	case <-timer.C:
		return false
	}
}

// DroppedBatches 返回因队列满被丢弃的批次数（诊断用）。
func (s *ChunkIngestService) DroppedBatches() int64 {
	if s == nil {
		return 0
	}
	return s.dropped.Load()
}

// WrittenChunks 返回累计成功写入的切片条数（诊断用）。
func (s *ChunkIngestService) WrittenChunks() int64 {
	if s == nil {
		return 0
	}
	return s.written.Load()
}

// drain 非阻塞清空队列：ctx 取消后把已接收的批次尽力落盘。
func (s *ChunkIngestService) drain() {
	for {
		select {
		case ev := <-s.queue:
			s.persist(ev)
		default:
			return
		}
	}
}

// persist 落库单批；失败只记日志并计数，不中断 worker（单文件解析失败不应影响后续文件）。
func (s *ChunkIngestService) persist(ev event.VectorChunksEvent) {
	n, err := s.writer.UpsertChunks(ev.FileID, ev.Chunks)
	if err != nil {
		s.failed.Add(1)
		s.logErrorf("[ChunkIngest] persist chunks failed (file=%s, path=%s, chunks=%d): %v",
			ev.FileID, ev.Path, len(ev.Chunks), err)
		return
	}
	s.written.Add(int64(n))
	s.logDebugf("[ChunkIngest] persisted chunks (file=%s, chunks=%d)", ev.FileID, n)
}

func (s *ChunkIngestService) logDebugf(format string, args ...interface{}) {
	if s.logger != nil {
		s.logger.Debugf(format, args...)
	}
}

func (s *ChunkIngestService) logInfof(format string, args ...interface{}) {
	if s.logger != nil {
		s.logger.Infof(format, args...)
	}
}

func (s *ChunkIngestService) logWarnf(format string, args ...interface{}) {
	if s.logger != nil {
		s.logger.Warnf(format, args...)
	}
}

func (s *ChunkIngestService) logWarn(args ...interface{}) {
	if s.logger != nil {
		s.logger.Warn(args...)
	}
}

func (s *ChunkIngestService) logErrorf(format string, args ...interface{}) {
	if s.logger != nil {
		s.logger.Errorf(format, args...)
	}
}
