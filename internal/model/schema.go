package model

// KBInfo 知识库元数据
type KBInfo struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	EmbedMode    string `json:"embed_mode"`    // bge / remote
	LLMModel     string `json:"llm_model"`     // 关联的 LLM 模型
	ChunkSize    int    `json:"chunk_size"`
	ChunkOverlap int    `json:"chunk_overlap"`
	DocCount     int    `json:"doc_count"`
	CreatedAt    int64  `json:"created_at"`
}

// Document RAG 知识库文档
type Document struct {
	ID         string            `json:"id"`
	KBID       string            `json:"kb_id"`
	Title      string            `json:"title"`
	Content    string            `json:"content"`      // 全文（存储时可能较大）
	Metadata   map[string]string `json:"metadata"`     // 来源、格式等
	ChunkHashs []string          `json:"chunk_hashes"` // 关联的分块哈希列表
	CreatedAt  int64             `json:"created_at"`
}

// PluginState 插件状态快照（用于启动恢复）
type PluginState struct {
	PluginID     string `json:"plugin_id"`
	LastHealthAt int64  `json:"last_health_at"`
	Mode         string `json:"mode"`    // 向量: light/remote/none
	Running      bool   `json:"running"`
	IndexCount   int    `json:"index_count"` // 向量索引条目数（启动校验用）
}

// MgmtHandshake 子进程启动握手包（stdout 第一行）
type MgmtHandshake struct {
	MgmtPort    int    `json:"mgmt_port"`
	ProtocolVer int    `json:"protocol_ver"` // 协议版本号
	PluginID    string `json:"plugin_id"`    // 插件标识
}
