//go:build !windows

package utils

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// dpapiEncrypt 非 Windows 平台占位实现（不使用 DPAPI）
func dpapiEncrypt(data []byte) ([]byte, error) {
	return nil, fmt.Errorf("DPAPI not supported on this platform")
}

// dpapiDecrypt 非 Windows 平台占位实现
func dpapiDecrypt(data []byte) ([]byte, error) {
	return nil, fmt.Errorf("DPAPI not supported on this platform")
}

// fileKeyPath 非 Windows 平台密钥文件路径（用户配置目录下，权限 0600）
func fileKeyPath() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(configDir, "hechugui-xunji", "keys", "enc.key"), nil
}

// loadOrCreateFileKey 读取或生成随机 AES-256 密钥文件。
// V5：非 Windows 平台密钥从"机器信息可推导"升级为"首次生成随机密钥并持久化"，
// 攻击者无法再通过主机名/用户名推导密钥；密钥文件权限 0600 仅当前用户可读。
func loadOrCreateFileKey() ([]byte, error) {
	path, err := fileKeyPath()
	if err != nil {
		return nil, err
	}
	if data, err := os.ReadFile(path); err == nil && len(data) == 32 {
		return data, nil
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

// fileKeyEncrypt 使用随机密钥文件 AES-GCM 加密
func fileKeyEncrypt(data []byte) ([]byte, error) {
	key, err := loadOrCreateFileKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aesGCM.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return aesGCM.Seal(nonce, nonce, data, nil), nil
}

// fileKeyDecrypt 使用随机密钥文件 AES-GCM 解密
func fileKeyDecrypt(data []byte) ([]byte, error) {
	key, err := loadOrCreateFileKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonceSize := aesGCM.NonceSize()
	if len(data) < nonceSize {
		return nil, fmt.Errorf("密文长度不足")
	}
	nonce, cipherBytes := data[:nonceSize], data[nonceSize:]
	return aesGCM.Open(nil, nonce, cipherBytes, nil)
}
