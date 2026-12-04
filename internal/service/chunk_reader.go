package service

import "github.com/a508729728-maker/trace-local-ai/internal/model"

// chunk_reader.go 主索引切片正文库的消费侧端口（大文件流水线 P0 §3.5）。
//
// 依赖倒置：AI 检索只需要「按文件召回切片 / 全局召回切片 / 懒写切片」三件事，
// 由 search.FTSIndex 实现，经 kernel 以接口形态注入，避免 service 反向依赖
// search 包的具体类型（同时让测试可以注入内存实现）。

// ChunkReader 主索引切片正文库端口。
//
// 说明：端口不暴露按 (fileID, chunkIndex) 的点查——向量检索响应契约只下发
// file_id/score，文档分段序号在主程序侧不可得（媒体复合 ID 会被还原为真实路径），
// 因此「命中文件 → 正文」统一走文件内 BM25（SearchChunksInFile），
// 既等价又不会因跨文件竞争名额而取不到正文。
type ChunkReader interface {
	// SearchChunks 全局关键词检索切片（文件级检索无命中时的兜底通道）。
	SearchChunks(query string, limit int) ([]model.ChunkHit, error)
	// SearchChunksInFile 在单个文件内检索切片（命中文件的正文回填）。
	SearchChunksInFile(fileID, query string, limit int) ([]model.ChunkHit, error)
	// UpsertChunks 写入/覆盖切片（AI 侧懒入库，幂等）。
	UpsertChunks(fileID string, chunks []model.ChunkRecord) (int, error)
}

// SetChunkReader 注入切片正文库（nil = 不启用切片回填，全部回退到原文件解析）。
func (s *AIService) SetChunkReader(r ChunkReader) {
	s.chunkReader = r
}
