package utils

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// 设备指纹格式（对齐商城服务端校验：8-64 位字母数字/中划线/下划线）
var deviceIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{8,64}$`)

var (
	deviceIDMu    sync.Mutex
	deviceIDCache = map[string]string{} // dir → 已持久化的设备指纹（避免并发下载生成多个不同指纹）
)

// DeviceID 读取或生成本机设备指纹（随机数，持久化到 dir/device_id 文件）。
// 仅用于下载统计去重（插件/软件两个统计域各自独立持久化，域内口径一致）：
// 服务端只存指纹的 HMAC 哈希，不落明文，不含任何个人信息。
// 同一 dir 下指纹持久一致；生成/持久化失败时返回空串，调用方降级为按次统计。
// logger 可为 nil；dir 为空视为不可用，直接返回空串。
func DeviceID(dir string, logger *Logger) string {
	deviceIDMu.Lock()
	defer deviceIDMu.Unlock()

	if dir == "" {
		return ""
	}
	if id, ok := deviceIDCache[dir]; ok {
		return id
	}

	fpPath := filepath.Join(dir, "device_id")
	if data, err := os.ReadFile(fpPath); err == nil {
		id := strings.TrimSpace(string(data))
		if deviceIDPattern.MatchString(id) {
			deviceIDCache[dir] = id
			return id
		}
		if logger != nil {
			logger.Warnf("[DeviceID] invalid device_id content, regenerating: %s", fpPath)
		}
	}

	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		if logger != nil {
			logger.Warnf("[DeviceID] generate failed: %v", err)
		}
		return ""
	}
	id := hex.EncodeToString(buf) // 32 字符 hex，符合服务端校验

	if err := os.MkdirAll(dir, 0755); err != nil {
		if logger != nil {
			logger.Warnf("[DeviceID] create dir failed: %v", err)
		}
		return ""
	}
	if err := os.WriteFile(fpPath, []byte(id), 0644); err != nil {
		if logger != nil {
			logger.Warnf("[DeviceID] persist failed: %v", err)
		}
		return ""
	}

	deviceIDCache[dir] = id
	return id
}
