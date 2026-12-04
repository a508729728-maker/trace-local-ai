package plugin

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// marketplace.go P3-8 拆分: 签名验证逻辑
// ==================== 签名验证 ====================

// VerifySignature 验证插件包的 Ed25519 签名
func (c *MarketplaceClient) VerifySignature(zipPath string, signatureBase64 string) error {
	c.logger.Infof("[Marketplace] Verifying signature for %s", filepath.Base(zipPath))

	// 1. 获取公钥
	publicKeyPEM, err := c.GetPublicKey()
	if err != nil {
		return fmt.Errorf("获取公钥失败: %w", err)
	}

	// 2. 解析 PEM 公钥
	// Ed25519 公钥是 32 字节，SPKI 格式的 PEM 需要解析
	publicKey, err := parseEd25519PublicKey(publicKeyPEM)
	if err != nil {
		return fmt.Errorf("解析公钥失败: %w", err)
	}

	// 3. 解码签名
	signature, err := base64.StdEncoding.DecodeString(signatureBase64)
	if err != nil {
		return fmt.Errorf("解码签名失败: %w", err)
	}

	// 4. 读取文件（C-3：验签前先校验文件大小，避免超大包整体读入内存 OOM）
	// 上限与下载上限一致（2GB）：内置模型的分发包可达 1GB+，沿用单文件解压上限会误拒
	info, err := os.Stat(zipPath)
	if err != nil {
		return fmt.Errorf("读取文件信息失败: %w", err)
	}
	if info.Size() > maxPluginZipSize {
		return fmt.Errorf("插件包超过大小上限 %d 字节，拒绝验签", int64(maxPluginZipSize))
	}
	fileData, err := os.ReadFile(zipPath)
	if err != nil {
		return fmt.Errorf("读取文件失败: %w", err)
	}

	// 5. 验证签名
	if !ed25519.Verify(publicKey, fileData, signature) {
		return fmt.Errorf("签名验证失败: 插件包可能被篡改")
	}

	c.logger.Infof("[Marketplace] Signature verification passed for %s", filepath.Base(zipPath))
	return nil
}

// parseEd25519PublicKey 从 SPKI PEM 格式解析 Ed25519 公钥
func parseEd25519PublicKey(pemData string) (ed25519.PublicKey, error) {
	// 简单实现：从 PEM 中提取 base64 编码的公钥字节
	// Ed25519 SPKI PEM 格式: -----BEGIN PUBLIC KEY-----\nbase64\n-----END PUBLIC KEY-----
	lines := strings.Split(strings.TrimSpace(pemData), "\n")
	var b64 strings.Builder
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "-----") {
			continue
		}
		b64.WriteString(line)
	}

	derBytes, err := base64.StdEncoding.DecodeString(b64.String())
	if err != nil {
		return nil, fmt.Errorf("解码 PEM 数据失败: %w", err)
	}

	// Ed25519 SPKI 格式: 固定前缀 12 字节 + 32 字节公钥
	// 前缀: 30 2A 30 05 06 03 2B 65 70 03 21 00 (ASN.1 DER 编码)
	if len(derBytes) != 44 {
		return nil, fmt.Errorf("无效的 Ed25519 SPKI 公钥长度: %d (期望 44)", len(derBytes))
	}

	publicKey := ed25519.PublicKey(derBytes[12:])
	return publicKey, nil
}
