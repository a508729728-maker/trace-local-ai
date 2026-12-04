package model

// FileHit 单次检索命中文件的最小摘要信息
type FileHit struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Mtime int64  `json:"mtime"`
	Hash  string `json:"hash"`
}
