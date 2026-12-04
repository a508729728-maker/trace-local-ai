package utils

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"runtime"
	"strings"
)

// encPrefix AES 加密值的前缀标识（旧格式，机器派生密钥，仅用于迁移解密）
const encPrefix = "enc:"

// dpapiPrefix Windows DPAPI 加密值的前缀标识（新格式，当前用户级保护）
const dpapiPrefix = "dpapi:"

// deriveKey 从机器唯一标识派生 AES-256 密钥。
// V5：仅保留用于旧 enc: 数据的迁移回退解密；新数据加密不再使用（改为随机密钥文件）。
func deriveKey() []byte {
	hostname, _ := os.Hostname()
	username := os.Getenv("USERNAME")
	if username == "" {
		username = os.Getenv("USER")
	}
	salt := fmt.Sprintf("%s@%s:%s", username, hostname, runtime.GOOS)
	h := sha256.Sum256([]byte(salt))
	return h[:]
}

// Encrypt 加密明文。
// Windows 使用 DPAPI（当前用户级保护，密钥由操作系统管理、不可预测）；其他平台回退 AES。
// 加密失败返回空串（fail-closed，绝不降级为明文，修复 C-6 的 fail-open 问题）。
func Encrypt(plaintext string) string {
	if plaintext == "" {
		return ""
	}
	if runtime.GOOS == "windows" {
		blob, err := dpapiEncrypt([]byte(plaintext))
		if err != nil {
			return ""
		}
		return dpapiPrefix + base64.StdEncoding.EncodeToString(blob)
	}
	return legacyEncrypt(plaintext)
}

// Decrypt 解密。
// - dpapi: 前缀 → DPAPI 解密（失败 fail-closed 返回空串，不泄漏密文/明文）
// - enc: 前缀 → 旧 AES 解密（迁移兼容，失败返回原密文保持旧行为）
// - 无前缀 → 明文直通（兼容旧配置）
func Decrypt(ciphertext string) string {
	if ciphertext == "" {
		return ""
	}
	if strings.HasPrefix(ciphertext, dpapiPrefix) {
		data, err := base64.StdEncoding.DecodeString(ciphertext[len(dpapiPrefix):])
		if err != nil {
			return ""
		}
		plain, err := dpapiDecrypt(data)
		if err != nil {
			return ""
		}
		return string(plain)
	}
	if strings.HasPrefix(ciphertext, encPrefix) {
		return legacyDecrypt(ciphertext)
	}
	return ciphertext
}

// IsEncrypted 判断值是否为加密格式（兼容新旧前缀）
func IsEncrypted(value string) bool {
	return strings.HasPrefix(value, encPrefix) || strings.HasPrefix(value, dpapiPrefix)
}

// legacyEncrypt 非 Windows 平台加密（AES-GCM + 随机密钥文件）。
// V5：密钥从"机器信息可推导"升级为"首次加密时随机生成并持久化到用户配置目录（0600）"，
// 攻击者无法再通过主机名/用户名推导密钥。
func legacyEncrypt(plaintext string) string {
	blob, err := fileKeyEncrypt([]byte(plaintext))
	if err != nil {
		return ""
	}
	return encPrefix + base64.StdEncoding.EncodeToString(blob)
}

// legacyDecrypt 非 Windows 平台解密（enc: 前缀，AES-GCM）。
// V5：优先使用随机密钥文件解密（新格式），失败回退旧 deriveKey（历史数据一次性迁移兼容）。
// 解密失败返回原输入保持旧行为。
func legacyDecrypt(ciphertext string) string {
	if len(ciphertext) <= len(encPrefix) {
		return ciphertext
	}
	data, err := base64.StdEncoding.DecodeString(ciphertext[len(encPrefix):])
	if err != nil {
		return ciphertext
	}
	if plain, err := fileKeyDecrypt(data); err == nil {
		return string(plain)
	}
	key := deriveKey()
	block, err := aes.NewCipher(key)
	if err != nil {
		return ciphertext
	}
	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return ciphertext
	}
	nonceSize := aesGCM.NonceSize()
	if len(data) < nonceSize {
		return ciphertext
	}
	nonce, cipherBytes := data[:nonceSize], data[nonceSize:]
	plaintext, err := aesGCM.Open(nil, nonce, cipherBytes, nil)
	if err != nil {
		return ciphertext
	}
	return string(plaintext)
}
