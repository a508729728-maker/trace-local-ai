package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ==================== 日志上报（商城 /api/logs/upload） ====================
//
// 用户主动上传日志排障包：客户端本地脱敏 → 打包 zip（manifest.json + 日志文件）→
// multipart/form-data 上传到商城。匿名（无 token）仅允许主程序日志且压缩后 < 2MB。
// 上传失败不得影响主程序核心功能：调用方（app 层）统一把错误映射为中文提示。

// 日志上传可识别错误（app 层据此映射为明确中文提示；不要直接暴露技术细节）
var (
	ErrLogBundleTooLarge     = errors.New("日志包超过大小上限")
	ErrLogUploadUnauthorized = errors.New("日志上传未授权")
	ErrLogUploadRateLimited  = errors.New("日志上传过于频繁")
)

// LogRejectedFile 服务端拒收的文件项
type LogRejectedFile struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// LogUploadAck 服务端上传回执
type LogUploadAck struct {
	UploadUID     string            `json:"upload_uid"`
	AcceptedFiles int               `json:"accepted_files"`
	RejectedFiles []LogRejectedFile `json:"rejected_files"`
}

// UploadLogBundle 上传日志包（multipart/form-data：manifest + bundle.zip）。
//   - clientID：客户端本地随机标识（X-Client-Id，必需），为空则不带该头（服务端降级按 IP 限流）；
//   - authToken：商城登录 token，为空表示匿名上传（服务端仅接受主程序日志且 < 2MB）。
func (c *MarketplaceClient) UploadLogBundle(manifest []byte, zipPath, clientID, authToken string) (*LogUploadAck, error) {
	zipFile, err := os.Open(zipPath)
	if err != nil {
		return nil, fmt.Errorf("打开日志包失败: %w", err)
	}
	defer zipFile.Close()

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("manifest", string(manifest)); err != nil {
		return nil, fmt.Errorf("写入 manifest 字段失败: %w", err)
	}
	part, err := mw.CreateFormFile("bundle", filepath.Base(zipPath))
	if err != nil {
		return nil, fmt.Errorf("创建上传字段失败: %w", err)
	}
	if _, err := io.Copy(part, zipFile); err != nil {
		return nil, fmt.Errorf("读取日志包失败: %w", err)
	}
	if err := mw.Close(); err != nil {
		return nil, fmt.Errorf("组装上传请求失败: %w", err)
	}

	url := c.baseURL + "/api/logs/upload"
	req, err := http.NewRequest("POST", url, &buf)
	if err != nil {
		return nil, fmt.Errorf("创建上传请求失败: %w", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if clientID != "" {
		req.Header.Set("X-Client-Id", clientID)
	}
	if authToken != "" {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}

	// 单独使用较长超时的 client：日志包可能较大，复用 5 分钟下载超时对上传偏长、
	// 但短超时会误伤弱网用户，取 3 分钟折中。
	client := &http.Client{Timeout: 3 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("日志上传请求失败: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	switch resp.StatusCode {
	case http.StatusOK:
		// 正常，继续解析
	case http.StatusRequestEntityTooLarge:
		return nil, ErrLogBundleTooLarge
	case http.StatusUnauthorized:
		return nil, ErrLogUploadUnauthorized
	case http.StatusTooManyRequests:
		return nil, ErrLogUploadRateLimited
	default:
		return nil, fmt.Errorf("日志上传失败: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var result apiResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("解析上传响应失败: %w", err)
	}
	if !result.Success {
		return nil, fmt.Errorf("日志上传失败: %s", strings.TrimSpace(result.Message))
	}
	var ack LogUploadAck
	if err := json.Unmarshal(result.Data, &ack); err != nil {
		return nil, fmt.Errorf("解析上传回执失败: %w", err)
	}
	c.logger.Infof("[Marketplace] Log bundle uploaded: uid=%s accepted=%d rejected=%d",
		ack.UploadUID, ack.AcceptedFiles, len(ack.RejectedFiles))
	return &ack, nil
}
