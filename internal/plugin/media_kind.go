package plugin

import (
	"sort"
	"strings"
)

// MediaKind 媒体类型（主程序扫描与全息媒体库插件共用，保证媒体判定规则单一数据源）。
type MediaKind string

const (
	MediaKindImage MediaKind = "image"
	MediaKindVideo MediaKind = "video"
	MediaKindAudio MediaKind = "audio"
)

var imageExts = map[string]struct{}{
	".jpg": {}, ".jpeg": {}, ".jfif": {}, ".png": {}, ".gif": {}, ".bmp": {},
	".webp": {}, ".tiff": {}, ".tif": {}, ".ico": {}, ".svg": {}, ".avif": {},
	".heic": {}, ".heif": {}, ".dng": {}, ".cr2": {}, ".nef": {}, ".arw": {},
}

var videoExts = map[string]struct{}{
	".mp4": {}, ".avi": {}, ".mkv": {}, ".mov": {}, ".wmv": {}, ".flv": {},
	".webm": {}, ".m4v": {}, ".mpg": {}, ".mpeg": {}, ".3gp": {}, ".ts": {},
	".rmvb": {}, ".rm": {}, ".vob": {}, ".m2ts": {}, ".mts": {},
}

var audioExts = map[string]struct{}{
	".mp3": {}, ".wav": {}, ".flac": {}, ".aac": {}, ".ogg": {}, ".wma": {},
	".m4a": {}, ".opus": {}, ".aiff": {}, ".ape": {}, ".amr": {}, ".mid": {}, ".midi": {},
}

// normalizeExt 归一化扩展名为小写带点形式（兼容 ".jpg" 与 "jpg" 两种来源）
func normalizeExt(ext string) string {
	e := strings.ToLower(strings.TrimSpace(ext))
	if e == "" {
		return ""
	}
	if !strings.HasPrefix(e, ".") {
		e = "." + e
	}
	return e
}

// MediaKindOf 返回扩展名对应的媒体类型；非媒体返回空字符串 ""
func MediaKindOf(ext string) MediaKind {
	e := normalizeExt(ext)
	if e == "" {
		return ""
	}
	if _, ok := imageExts[e]; ok {
		return MediaKindImage
	}
	if _, ok := videoExts[e]; ok {
		return MediaKindVideo
	}
	if _, ok := audioExts[e]; ok {
		return MediaKindAudio
	}
	return ""
}

// IsMediaExt 判断扩展名是否属于受支持的媒体类型
func IsMediaExt(ext string) bool {
	return MediaKindOf(ext) != ""
}

// MediaExts 返回媒体类型对应的扩展名清单（小写带点、稳定排序）。
// kind 为空或未知时返回全部媒体扩展名；供主程序媒体检索构造 FileTypes 过滤条件，
// 避免在服务层复制一份扩展名表导致媒体判定规则漂移。
func MediaExts(kind MediaKind) []string {
	sources := []map[string]struct{}{imageExts, videoExts, audioExts}
	switch kind {
	case MediaKindImage:
		sources = sources[:1]
	case MediaKindVideo:
		sources = sources[1:2]
	case MediaKindAudio:
		sources = sources[2:]
	}
	out := make([]string, 0, len(imageExts)+len(videoExts)+len(audioExts))
	for _, src := range sources {
		for ext := range src {
			out = append(out, ext)
		}
	}
	sort.Strings(out)
	return out
}
