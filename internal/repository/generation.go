package repository

import "sync/atomic"

// IndexGeneration 索引代次（全局单调递增）。
//
// 设计目的：解决「全量重建」与「增量监控」并发时的幽灵文件问题。
//   - 全量重建开始时调用 Bump() 推进代次；
//   - 增量写入任务在开始时用 Current() 快照代次，落盘前用 IsStale(snapshot)
//     校验：若期间发生过重建（代次已推进），说明该任务的输入快照早于重建，
//     直接丢弃，避免陈旧写入覆盖重建/删除的结果。
//
// 语义边界：只用于「读快照 → 延迟落盘」的增量写入；删除类操作永不过滤，
// 因为「文件已不存在」这一事实在任何代次下都成立。
type IndexGeneration struct {
	v atomic.Uint64
}

// NewIndexGeneration 创建代次计数器（初始代次为 0）。
func NewIndexGeneration() *IndexGeneration {
	return &IndexGeneration{}
}

// Current 返回当前代次。nil 安全，便于可选注入。
func (g *IndexGeneration) Current() uint64 {
	if g == nil {
		return 0
	}
	return g.v.Load()
}

// Bump 推进代次并返回新值（全量重建入口调用）。
func (g *IndexGeneration) Bump() uint64 {
	if g == nil {
		return 0
	}
	return g.v.Add(1)
}

// IsStale 判断快照代次是否已过期（期间发生过代次推进）。
func (g *IndexGeneration) IsStale(snapshot uint64) bool {
	if g == nil {
		return false
	}
	return g.v.Load() > snapshot
}
