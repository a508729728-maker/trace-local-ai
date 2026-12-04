package utils

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDeviceID 验证设备指纹的生成、持久化与恢复语义（下载统计去重的基础）
func TestDeviceID(t *testing.T) {
	dir := t.TempDir()

	// 首次生成：非空、符合服务端校验格式、并持久化到文件
	id1 := DeviceID(dir, nil)
	if id1 == "" {
		t.Fatal("首次调用应生成非空指纹")
	}
	if !deviceIDPattern.MatchString(id1) {
		t.Fatalf("指纹格式不符合服务端校验: %s", id1)
	}
	data, err := os.ReadFile(filepath.Join(dir, "device_id"))
	if err != nil {
		t.Fatalf("device_id 文件应已持久化: %v", err)
	}
	if string(data) != id1 {
		t.Fatalf("文件内容应与返回值一致: file=%s, got=%s", string(data), id1)
	}

	// 模拟进程重启：清内存缓存后应从文件读回同一指纹
	delete(deviceIDCache, dir)
	if id2 := DeviceID(dir, nil); id2 != id1 {
		t.Fatalf("重启后应从文件恢复同一指纹: %s != %s", id1, id2)
	}

	// 文件内容损坏（含非法字符）时应重新生成合法指纹
	if err := os.WriteFile(filepath.Join(dir, "device_id"), []byte("bad id!@#"), 0644); err != nil {
		t.Fatalf("写入损坏内容失败: %v", err)
	}
	delete(deviceIDCache, dir)
	id3 := DeviceID(dir, nil)
	if id3 == "" || !deviceIDPattern.MatchString(id3) {
		t.Fatalf("损坏内容应触发重新生成合法指纹: %q", id3)
	}

	// 空目录视为不可用，直接返回空串（调用方降级按次统计）
	if id := DeviceID("", nil); id != "" {
		t.Fatalf("空 dir 应返回空串: %q", id)
	}
}
