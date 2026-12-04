package repository

// Key 前缀常量，用于 PebbleDB 扁平键空间
const (
	// 对话历史（AI 助手上下文保持）
	PrefixAIHistory = "ai:history:"

	// 搜索关键词（向量索引上下文注入）
	PrefixSearchKeywords = "search:keywords:recent"

	// RAG 知识库
	PrefixRAGKB = "rag:kb:"

	// 插件状态快照
	PrefixPluginState = "plugin:state:"

	// 文件热度（冷热分离阶段一）：heat:c:<canonicalHash>
	PrefixFileHeat = "heat:c:"
)

// BuildFileHeatKey 构建文件热度 Key
// 格式：heat:c:{canonicalHash}
func BuildFileHeatKey(canonicalHash string) string {
	return PrefixFileHeat + canonicalHash
}

// ==================== 前缀扫描上界计算 ====================

// PrefixNext 计算前缀的迭代器上界（对最后一个字节 +1）
// 用于 PebbleDB 迭代器范围扫描
func PrefixNext(prefix string) string {
	if len(prefix) == 0 {
		return "\xff"
	}
	// 对前缀最后一个字节 +1
	bytes := []byte(prefix)
	bytes[len(bytes)-1]++
	return string(bytes)
}
