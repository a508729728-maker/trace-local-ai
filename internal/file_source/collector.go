package file_source

import (
	"context"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// FSCollector 文件增量采集器实现
// 接收文件变更事件，批量写入文件元数据到持久层
type FSCollector struct {
	eventQueue chan ChangeEvent
	writer     *MetadataWriter
	config     CollectorConfig
	isRunning  bool
	mu         sync.RWMutex
	logger     *utils.Logger
	done       chan struct{}

	// batchHook 批量落库时的事件回调（阶梯四：供上层做轻量活动统计/晨报台账）。
	// 在「按路径合并之后」触发，事件已去重；回调实现必须非阻塞、无 IO。
	batchHook func(eventType string, path string)
}

// NewFSCollector 创建文件增量采集器实例
func NewFSCollector(writer *MetadataWriter, cfg CollectorConfig, logger *utils.Logger) *FSCollector {
	if cfg.MaxQueueSize <= 0 {
		cfg.MaxQueueSize = 1000
	}
	if cfg.BatchDelay <= 0 {
		// 250ms：记事本/IDE 保存后尽快落库，避免用户改完文件搜不到。
		// 仍保留批量合并能力（连续事件在窗口内合并为一次写入）。
		cfg.BatchDelay = 250 * time.Millisecond
	}

	return &FSCollector{
		eventQueue: make(chan ChangeEvent, cfg.MaxQueueSize),
		writer:     writer,
		config:     cfg,
		logger:     logger,
	}
}

// Start 启动采集循环
func (c *FSCollector) Start(ctx context.Context) error {
	c.mu.Lock()
	if c.isRunning {
		c.mu.Unlock()
		return nil
	}
	c.isRunning = true
	c.done = make(chan struct{})
	c.mu.Unlock()

	go c.processEvents(ctx)
	return nil
}

// Stop 停止采集循环
func (c *FSCollector) Stop() error {
	c.mu.Lock()
	if !c.isRunning {
		c.mu.Unlock()
		return nil
	}
	c.isRunning = false

	if c.done != nil {
		close(c.done)
	}
	c.mu.Unlock()

	return nil
}

// OnFileChange 接收文件变更通知（非阻塞）
func (c *FSCollector) OnFileChange(event ChangeEvent) {
	select {
	case c.eventQueue <- event:
	default:
		// 队列满时丢弃最旧的事件，放入新事件
		select {
		case <-c.eventQueue:
		default:
		}
		c.eventQueue <- event
	}
}

// QueueSize 返回当前队列大小
func (c *FSCollector) QueueSize() int {
	return len(c.eventQueue)
}

// SetBatchHook 设置批量落库事件回调（须在 Start 之前调用；回调非阻塞）
func (c *FSCollector) SetBatchHook(fn func(eventType string, path string)) {
	c.batchHook = fn
}

// processEvents 事件处理循环（带批量合并优化）
func (c *FSCollector) processEvents(ctx context.Context) {
	batchTimer := time.NewTimer(c.config.BatchDelay)
	batchTimer.Stop()

	// pending 按路径合并同一文件的多条事件
	pending := make(map[string]ChangeEvent)

	for {
		select {
		case event := <-c.eventQueue:
			// 合并同一路径的事件，以最新事件为准
			pending[event.Path] = event

			// 首次收到事件时启动批量定时器
			if len(pending) == 1 {
				batchTimer.Reset(c.config.BatchDelay)
			}

		case <-batchTimer.C:
			if len(pending) > 0 {
				c.flushBatch(ctx, pending)
				pending = make(map[string]ChangeEvent)
			}

		case <-c.done:
			batchTimer.Stop()
			// 退出前刷新剩余事件
			if len(pending) > 0 {
				c.flushBatch(ctx, pending)
			}
			return

		case <-ctx.Done():
			batchTimer.Stop()
			if len(pending) > 0 {
				c.flushBatch(ctx, pending)
			}
			return
		}
	}
}

// flushBatch 批量处理待写入事件
func (c *FSCollector) flushBatch(ctx context.Context, pending map[string]ChangeEvent) {
	if c.logger != nil {
		c.logger.Infof("[FSCollector] flushBatch: processing %d events", len(pending))
	}
	for path, event := range pending {
		if ctx.Err() != nil {
			return
		}

		// 阶梯四：活动统计钩子（按路径合并后的最终事件；失败绝不阻断落库）
		if c.batchHook != nil {
			c.batchHook(string(event.Type), path)
		}

		switch event.Type {
		case EventCreate, EventModify:
			if err := c.writer.WriteFile(path); err != nil {
				if c.logger != nil {
					c.logger.Errorf("WriteFile failed for %s: %v", path, err)
				}
			}
		case EventDelete:
			if err := c.writer.DeleteFile(path); err != nil {
				if c.logger != nil {
					c.logger.Errorf("DeleteFile failed for %s: %v", path, err)
				}
			}
		case EventRename:
			// 重命名：删除旧路径索引
			if err := c.writer.DeleteFile(path); err != nil {
				if c.logger != nil {
					c.logger.Errorf("DeleteFile (rename) failed for %s: %v", path, err)
				}
			}
		default:
			if c.logger != nil {
				c.logger.Warnf("Unknown event type: %s for path: %s", event.Type, path)
			}
		}
	}
}
