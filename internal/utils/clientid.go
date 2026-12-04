package utils

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// 客户端随机标识（日志上报匿名标识）：
//   - 与 DeviceID（下载统计指纹）完全独立，不复用、不互通；
//   - 32 位 hex 随机串，持久化到 dir/client_id，不含任何个人信息；
//   - 用户可通过 ResetClientID 重置（重置后旧标识作废）。

var (
	clientIDMu    sync.Mutex
	clientIDCache = map[string]string{} // dir → 已持久化的客户端标识
)

// ClientID 读取或生成本机客户端随机标识（持久化到 dir/client_id）。
// 生成/持久化失败时返回空串，调用方降级为不携带该标识（服务端按 IP 短时哈希限流）。
// logger 可为 nil；dir 为空视为不可用，直接返回空串。
func ClientID(dir string, logger *Logger) string {
	clientIDMu.Lock()
	defer clientIDMu.Unlock()

	if dir == "" {
		return ""
	}
	if id, ok := clientIDCache[dir]; ok {
		return id
	}

	id := readClientIDFile(dir, logger)
	if id == "" {
		id = generateClientID(dir, logger)
	}
	if id != "" {
		clientIDCache[dir] = id
	}
	return id
}

// readClientIDFile 读取磁盘上已有的合法客户端标识，非法/缺失返回空串
func readClientIDFile(dir string, logger *Logger) string {
	path := filepath.Join(dir, "client_id")
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(data))
	if deviceIDPattern.MatchString(id) { // 复用同一格式校验（8-64 位字母数字/_/-）
		return id
	}
	if logger != nil {
		logger.Warnf("[ClientID] invalid client_id content, regenerating: %s", path)
	}
	return ""
}

// generateClientID 生成新的随机标识并落盘
func generateClientID(dir string, logger *Logger) string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		if logger != nil {
			logger.Warnf("[ClientID] generate failed: %v", err)
		}
		return ""
	}
	id := hex.EncodeToString(buf)

	if err := os.MkdirAll(dir, 0755); err != nil {
		if logger != nil {
			logger.Warnf("[ClientID] create dir failed: %v", err)
		}
		return ""
	}
	if err := os.WriteFile(filepath.Join(dir, "client_id"), []byte(id), 0644); err != nil {
		if logger != nil {
			logger.Warnf("[ClientID] persist failed: %v", err)
		}
		return ""
	}
	return id
}
