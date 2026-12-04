package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// searchMedia 经主程序统一媒体检索（SearchService.SearchMedia）查找图片/视频/音频。
// 图片以文搜图由主程序直接调用智能工坊图像向量，视频/音频走文件名关键词；
// 媒体库插件不再是必需依赖（仅负责向量入库与展示）。
// 结果以纯文本列表返回给 LLM 汇总回答（含路径/类型/尺寸/拍摄时间，供其引用与追问）。
func (s *AIService) searchMedia(ctx context.Context, query, mediaType string, topK int) string {
	if strings.TrimSpace(query) == "" {
		return "缺少搜索描述，请提供想查找的媒体内容描述。"
	}
	if s.searchService == nil {
		return "媒体检索服务未就绪，请稍后重试。"
	}
	// 意图闸（任务三）：纯文本/代码/小说片段查询不触发媒体检索，
	// 避免模型在文本问答里顺手调用 search_media 拉回一堆无关噪点图。
	if !isMediaQuery(query) {
		return "当前查询不是视觉检索意图（未包含图片/照片/视频/截图等特征词），已跳过媒体检索；" +
			"如需查找图片/视频，请给出明确的视觉描述（如「海边日落照片」「项目截图」）。"
	}
	switch mediaType {
	case "image", "video", "audio", "all":
	default:
		mediaType = "image"
	}
	if topK <= 0 || topK > 20 {
		topK = 8
	}

	res := s.searchService.SearchMedia(&model.MediaSearchRequest{
		Query:     query,
		MediaType: mediaType,
		TopK:      topK,
		Limit:     topK,
	})
	if res == nil || len(res.Items) == 0 {
		hint := "可尝试更简短的描述或换一组关键词"
		if mediaType != "image" && mediaType != "all" {
			hint += "（该类型暂仅支持文件名关键词匹配）"
		}
		msg := fmt.Sprintf("主程序媒体检索中未找到与「%s」相关的%s。%s。", query, mediaTypeCN(mediaType), hint)
		if res != nil && res.Degraded && res.Info != "" {
			msg += fmt.Sprintf("（%s）", res.Info)
		}
		return msg
	}

	var b strings.Builder
	fmt.Fprintf(&b, "在主程序媒体检索中找到 %d 个相关媒体（共 %d 个候选）：\n", len(res.Items), res.Total)
	for i, it := range res.Items {
		line := fmt.Sprintf("%d. %s", i+1, it.Path)
		if it.Width > 0 && it.Height > 0 {
			line += fmt.Sprintf(" [%dx%d]", it.Width, it.Height)
		}
		if it.TakenAt > 0 {
			line += fmt.Sprintf(" 拍摄于 %s", time.Unix(it.TakenAt, 0).Format("2006-01-02"))
		}
		if it.Match == model.MediaMatchSemantic || it.Match == model.MediaMatchHybrid {
			line += "（语义命中）"
		}
		b.WriteString(line + "\n")
	}
	if res.Degraded && res.Info != "" {
		fmt.Fprintf(&b, "注意：智能工坊不可用或响应异常（%s），以上为文件名关键词匹配结果。\n", res.Info)
	}
	b.WriteString("以上为本地媒体文件路径，用户可在媒体库或文件管理器中查看。")
	return b.String()
}

func mediaTypeCN(t string) string {
	switch t {
	case "image":
		return "图片"
	case "video":
		return "视频"
	case "audio":
		return "音频"
	}
	return "媒体"
}
