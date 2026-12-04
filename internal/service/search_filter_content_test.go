package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// newFilterTestService 构造只用于 filterAndRemapSearchResults 的轻量服务实例。
// volumeMap 直接注入，避免启动真实盘符探测（NewDriveMonitor.Start 会并行枚举 A-Z）。
func newFilterTestService(volumeMap map[string]string) *SearchService {
	if volumeMap == nil {
		volumeMap = map[string]string{}
	}
	return &SearchService{
		logger:       utils.NewLogger(),
		driveMonitor: &DriveMonitor{volumeMap: volumeMap},
	}
}

func writeSearchTestFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

// TestFilterAndRemap_DropsFakeDocument 内容与扩展名不符的伪装文档不得出现在结果里
func TestFilterAndRemap_DropsFakeDocument(t *testing.T) {
	realDoc := writeSearchTestFile(t, "real.md", []byte("# hello\n正常内容\n"))
	fakePDF := writeSearchTestFile(t, "fake.pdf", []byte{0x00, 0x01, 0x9F, 0x8B, 0xFF, 0x00})

	s := newFilterTestService(nil)
	got := s.filterAndRemapSearchResults([]model.FileInfo{
		{Path: realDoc, Size: 20, VolumeSerial: "S1"},
		{Path: fakePDF, Size: 6, VolumeSerial: "S1"},
	})

	if len(got) != 1 || got[0].Path != realDoc {
		t.Fatalf("expected only real document to survive, got %+v", got)
	}
}

// TestFilterAndRemap_DropsStaleAndReports 卷在线但文件不存在：剔出结果并上报陈旧记录
func TestFilterAndRemap_DropsStaleAndReports(t *testing.T) {
	s := newFilterTestService(map[string]string{"S1": "C:"})

	reported := make(chan string, 4)
	s.SetStaleResultHook(func(p string) { reported <- p })

	missing := `C:\definitely-not-exists-9f3a\Cache\File\a.dat`
	got := s.filterAndRemapSearchResults([]model.FileInfo{
		{Path: missing, Size: 100, VolumeSerial: "S1"},
	})
	if len(got) != 0 {
		t.Fatalf("stale record should be dropped, got %+v", got)
	}

	select {
	case p := <-reported:
		if p != missing {
			t.Fatalf("stale hook got %q, want %q", p, missing)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stale hook was not called for missing file on connected volume")
	}
}

// TestFilterAndRemap_KeepsOfflineVolume 卷未连接（无法重映射）：保留结果并标记离线，不误删
func TestFilterAndRemap_KeepsOfflineVolume(t *testing.T) {
	s := newFilterTestService(nil) // 空 volumeMap：所有卷都视为未连接
	called := false
	s.SetStaleResultHook(func(string) { called = true })

	got := s.filterAndRemapSearchResults([]model.FileInfo{
		{Path: `Q:\offline\report.pdf`, Size: 1024, VolumeSerial: "GONE"},
	})
	if len(got) != 1 {
		t.Fatalf("offline volume result should be kept, got %+v", got)
	}
	if !got[0].IsOffline || !got[0].IsRemovable {
		t.Errorf("offline result should be flagged, got %+v", got[0])
	}
	time.Sleep(50 * time.Millisecond)
	if called {
		t.Error("offline volume must not be reported as stale (disk may simply be disconnected)")
	}
}

// pickUnassignedDrive 挑一个当前机器上真实未分配的盘符，构造「历史盘符」场景。
// 不能硬编码 Z:：部分机器 Z: 是真实存在的断连网络盘（Type=Network, Ready=False），
// os.Stat 打到其下路径会阻塞数十秒（SMB 超时）且返回非 NotExist 错误，
// 按生产语义「暂时不可读→保留并标离线」处理——重映射分支根本不会执行，用例被误判为失败。
func pickUnassignedDrive(t *testing.T) string {
	t.Helper()
	for _, c := range []string{"Q:", "P:", "V:", "W:", "X:", "Y:", "Z:"} {
		if _, err := os.Stat(c + `\`); os.IsNotExist(err) {
			return c
		}
	}
	t.Skip("当前机器没有可用的未分配盘符，跳过盘符重映射用例")
	return ""
}

// TestFilterAndRemap_RemapsToCurrentDrive 卷在线但盘符变化：按卷序列号重映射后返回新路径
func TestFilterAndRemap_RemapsToCurrentDrive(t *testing.T) {
	p := writeSearchTestFile(t, "moved.md", []byte("# moved\n"))
	// 构造历史盘符下、与原文件同尾的路径（不假定临时目录在 C:）
	currentDrive := utils.GetDriveLetter(p)
	staleDrive := pickUnassignedDrive(t)
	oldPath := staleDrive + strings.TrimPrefix(p, currentDrive)

	s := newFilterTestService(map[string]string{"SER-Z": currentDrive})
	got := s.filterAndRemapSearchResults([]model.FileInfo{
		{Path: oldPath, Size: 10, VolumeSerial: "SER-Z"},
	})
	if len(got) != 1 {
		t.Fatalf("remapped result should be kept, got %+v", got)
	}
	if got[0].Path != p {
		t.Errorf("remapped path = %q, want %q", got[0].Path, p)
	}
}

// TestFilterAndRemap_RemapDropsFakeDocument 重映射命中的文件同样要过内容校验
func TestFilterAndRemap_RemapDropsFakeDocument(t *testing.T) {
	p := writeSearchTestFile(t, "fake.docx", []byte("not a zip container at all"))
	currentDrive := utils.GetDriveLetter(p)
	staleDrive := pickUnassignedDrive(t)
	oldPath := staleDrive + strings.TrimPrefix(p, currentDrive)

	s := newFilterTestService(map[string]string{"SER-Z": currentDrive})
	got := s.filterAndRemapSearchResults([]model.FileInfo{
		{Path: oldPath, Size: 28, VolumeSerial: "SER-Z"},
	})
	if len(got) != 0 {
		t.Fatalf("fake docx reached via remap should be dropped, got %+v", got)
	}
}

// TestFilterAndRemap_BasicFilters 空路径 / 0B / 无卷序列号（历史数据）的既有行为
func TestFilterAndRemap_BasicFilters(t *testing.T) {
	realDoc := writeSearchTestFile(t, "a.md", []byte("# a\n"))
	s := newFilterTestService(nil)

	got := s.filterAndRemapSearchResults([]model.FileInfo{
		{Path: "", Size: 10, VolumeSerial: "S1"},
		{Path: realDoc, Size: 0, VolumeSerial: "S1"},
		{Path: realDoc, Size: 4, VolumeSerial: ""},
	})
	if len(got) != 1 {
		t.Fatalf("expected only the no-serial record to survive, got %+v", got)
	}
}

// TestFilterAndRemap_NilDriveMonitorDegrades 无盘符监控时保持既有降级行为（仅过滤空/0B）
func TestFilterAndRemap_NilDriveMonitorDegrades(t *testing.T) {
	s := &SearchService{logger: utils.NewLogger()}
	got := s.filterAndRemapSearchResults([]model.FileInfo{
		{Path: "", Size: 10},
		{Path: `C:\x.txt`, Size: 0},
		{Path: `C:\y.txt`, Size: 10},
	})
	if len(got) != 1 || got[0].Path != `C:\y.txt` {
		t.Fatalf("nil driveMonitor should only drop empty/0B, got %+v", got)
	}
}

// TestTotalAdjustedAfterFilter C5：过滤丢弃后 Total 收敛（只降不升），避免"有页码、点进去是空"。
func TestTotalAdjustedAfterFilter(t *testing.T) {
	cases := []struct {
		name                         string
		total, offset, kept, dropped int
		want                         int
	}{
		{"丢弃5条后收敛到本页上界", 100, 0, 15, 5, 15},
		{"无丢弃不动Total", 100, 0, 20, 0, 100},
		{"丢弃低于总量时保持原Total", 10, 0, 15, 5, 10},
		{"第二页丢弃后收敛", 100, 20, 12, 8, 32},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := adjustTotalAfterFilter(tc.total, tc.offset, tc.kept, tc.dropped); got != tc.want {
				t.Fatalf("adjustTotalAfterFilter(%d,%d,%d,%d)=%d, want %d",
					tc.total, tc.offset, tc.kept, tc.dropped, got, tc.want)
			}
		})
	}

	// 收敛后 Total 不会反弹：offset >= Total 时返回空列表，Total 保持收敛值
	adjusted := adjustTotalAfterFilter(100, 20, 12, 8)
	if 20 >= 12 && adjusted != 32 {
		t.Fatalf("第二页收敛值应为 32, got %d", adjusted)
	}
	if adjusted > 100 {
		t.Fatalf("Total 只能降不能升, got %d", adjusted)
	}
}
