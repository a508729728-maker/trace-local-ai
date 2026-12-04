package media

// 音视频切片复合 ID 编解码。
//
// 背景：VectorStore.Upsert(fileID string, vector []float32) 只存「一个 ID 一条向量」，
// 检索结果也只回 FileID（无 payload）。音视频一个文件会产生几十上百个切片，
// 因此必须把「文件 + 切片类型 + 序号 + 时间区间」编码进 ID 本身，命中后再解码还原。
//
// 本文件放在 internal/media（纯 Go、无 CGO）而不是插件实现里，是为了让主程序的
// 检索结果解析（internal/execution/search）与插件侧的写入共用同一套编解码，
// 避免两边格式漂移。
//
// 格式：<escaped_file_id>#av#<kind>#<chunkIndex>#<startMs>-<endMs>
//   kind = "a"（音频切片）| "v"（视频帧）
// 转义：file_id 中的 '%' 与 '#' 分别转义为 %25 / %23，保证分隔符唯一且可逆。

import (
	"strconv"
	"strings"
)

const (
	chunkMarker = "#av#"
	// KindAudio 音频切片
	KindAudio = "a"
	// KindFrame 视频帧
	KindFrame = "v"
)

// ChunkRef 复合 ID 解码结果。
type ChunkRef struct {
	FileID  string
	Kind    string
	Index   int
	StartMs int64
	EndMs   int64
}

// EncodeChunkID 生成切片复合 ID。
func EncodeChunkID(kind, fileID string, index int, startMs, endMs int64) string {
	var b strings.Builder
	b.WriteString(escapeFileID(fileID))
	b.WriteString(chunkMarker)
	b.WriteString(kind)
	b.WriteByte('#')
	b.WriteString(strconv.Itoa(index))
	b.WriteByte('#')
	b.WriteString(strconv.FormatInt(startMs, 10))
	b.WriteByte('-')
	b.WriteString(strconv.FormatInt(endMs, 10))
	return b.String()
}

// DecodeChunkID 解析切片复合 ID；非切片 ID 或格式非法返回 ok=false。
func DecodeChunkID(id string) (ChunkRef, bool) {
	pos := strings.Index(id, chunkMarker)
	if pos < 0 {
		return ChunkRef{}, false
	}
	fileID := unescapeFileID(id[:pos])
	rest := id[pos+len(chunkMarker):]

	parts := strings.Split(rest, "#")
	if len(parts) != 3 {
		return ChunkRef{}, false
	}
	kind := parts[0]
	if kind != KindAudio && kind != KindFrame {
		return ChunkRef{}, false
	}
	index, err := strconv.Atoi(parts[1])
	if err != nil || index < 0 {
		return ChunkRef{}, false
	}
	startStr, endStr, ok := strings.Cut(parts[2], "-")
	if !ok {
		return ChunkRef{}, false
	}
	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || start < 0 {
		return ChunkRef{}, false
	}
	end, err := strconv.ParseInt(endStr, 10, 64)
	if err != nil || end < start {
		return ChunkRef{}, false
	}

	return ChunkRef{
		FileID:  fileID,
		Kind:    kind,
		Index:   index,
		StartMs: start,
		EndMs:   end,
	}, true
}

// ChunkPrefix 返回某文件全部切片的 ID 前缀，供按前缀批量删除使用。
func ChunkPrefix(fileID string) string {
	return escapeFileID(fileID) + chunkMarker
}

// IsChunkID 判断 ID 是否为切片复合 ID。
func IsChunkID(id string) bool {
	_, ok := DecodeChunkID(id)
	return ok
}

// CanonicalFileID 把检索命中的 ID 还原为真实文件路径。
// 切片复合 ID 还原为原始文件路径，普通 ID 原样返回——主程序各检索消费方
// （搜索服务、AI 引用、RAG 上下文）统一走此函数，避免把复合 ID 当路径去 stat/读取。
func CanonicalFileID(id string) string {
	if ref, ok := DecodeChunkID(id); ok {
		return ref.FileID
	}
	return id
}

func escapeFileID(s string) string {
	s = strings.ReplaceAll(s, "%", "%25")
	return strings.ReplaceAll(s, "#", "%23")
}

func unescapeFileID(s string) string {
	s = strings.ReplaceAll(s, "%23", "#")
	return strings.ReplaceAll(s, "%25", "%")
}
