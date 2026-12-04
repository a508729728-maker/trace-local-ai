package pickup

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 文字识别 ====================

// OCRStatus 模型就绪状态（含当前引擎/档位/云端配置可用性）
func (s *HostService) OCRStatus() map[string]interface{} { return s.ocr.Status() }

// OCREngineGet 当前 OCR 引擎（mobile/server/cloud）
func (s *HostService) OCREngineGet() string { return s.rt.LoadOCREngine() }

// OCREngineSet 切换 OCR 引擎并持久化（本地档位变化时重载模型会话）
func (s *HostService) OCREngineSet(engine string) error { return s.ocr.SetEngine(engine) }

// OCRDownloadModel 下载 OCR 模型（多镜像自动回退）
func (s *HostService) OCRDownloadModel() error {
	return s.ocr.DownloadModel()
}

// OCRImportModel 手动导入模型（目录模式：自动查找 det.onnx/rec.onnx/ppocr_keys_v1.txt）
func (s *HostService) OCRImportModel(dir string) error {
	return s.ocr.ImportModel(dir, "", "")
}

// OCRRecognizeImage 识别本地图片文件（PNG）中的文字
func (s *HostService) OCRRecognizeImage(path string) (string, error) {
	return s.ocr.RecognizeImage(path)
}

// OCRPickImage 弹出文件选择框选取图片（OCR 识别来源）
func (s *HostService) OCRPickImage() (string, error) {
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return "", fmt.Errorf("窗口上下文未就绪")
	}
	path, err := runtime.OpenFileDialog(ctx, runtime.OpenDialogOptions{
		Title: "选择要识别的图片",
		Filters: []runtime.FileFilter{
			{DisplayName: "图片文件", Pattern: "*.png;*.jpg;*.jpeg;*.bmp;*.webp"},
		},
	})
	if err != nil {
		return "", err
	}
	return path, nil
}

// OCRPickModelDir 弹出文件夹选择框选取模型目录（自动识别 det.onnx/rec.onnx/ppocr_keys_v1.txt）
func (s *HostService) OCRPickModelDir() (string, error) {
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return "", fmt.Errorf("窗口上下文未就绪")
	}
	dir, err := runtime.OpenDirectoryDialog(ctx, runtime.OpenDialogOptions{
		Title: "选择包含 OCR 模型的文件夹",
	})
	if err != nil {
		return "", err
	}
	return dir, nil
}

// SaveClipboardImage 将前端剪贴板图片 dataURL 落盘到历史目录，返回文件路径（OCR 粘贴识别用）
func (s *HostService) SaveClipboardImage(dataURL string) (string, error) {
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(dataURL, prefix) {
		return "", fmt.Errorf("非 PNG 图片数据")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, prefix))
	if err != nil {
		return "", err
	}
	name := "ocr-clip-" + utils.TimestampFilename() + ".png"
	dir := filepath.Join(s.rt.HistoryDir(), "ocr")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0644); err != nil {
		return "", err
	}
	// 记录落盘图像尺寸：与后续检测框数/识别字符数串联，定位「框选内容异常」类问题
	if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil {
		b := img.Bounds()
		s.rt.Logger.Infof("[ShotWeChat] clip saved: %s (%dx%d)", path, b.Dx(), b.Dy())
	}
	return path, nil
}
