package plugin

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// fakeZipEntry 手工构造的 zip 条目（存储模式），可伪造声明解压大小
type fakeZipEntry struct {
	name       string
	data       []byte
	declaredSz uint32 // 中央目录中声明的解压大小（可伪造，用于模拟 zip bomb）
}

// buildFakeZip 手工拼装 zip 文件：local header + data + central dir + EOCD
func buildFakeZip(entries []fakeZipEntry) []byte {
	var buf bytes.Buffer

	type entryOff struct {
		localOffset uint32
		name        []byte
		declaredSz  uint32
		crc         uint32
		compSize    uint32
	}

	var offs []entryOff

	for _, e := range entries {
		localOffset := uint32(buf.Len())
		crc := crc32.ChecksumIEEE(e.data)

		// --- local file header ---
		var lh bytes.Buffer
		lh.Write([]byte{'P', 'K', 3, 4})                   // 0x04034b50
		binary.Write(&lh, binary.LittleEndian, uint16(20)) // version needed
		binary.Write(&lh, binary.LittleEndian, uint16(0))  // flags=0（信任头部声明的尺寸）
		binary.Write(&lh, binary.LittleEndian, uint16(0))  // method: stored
		binary.Write(&lh, binary.LittleEndian, uint16(0))  // mod time
		binary.Write(&lh, binary.LittleEndian, uint16(0))  // mod date
		binary.Write(&lh, binary.LittleEndian, crc)
		binary.Write(&lh, binary.LittleEndian, uint32(len(e.data))) // compressed size
		binary.Write(&lh, binary.LittleEndian, e.declaredSz)        // 伪造解压大小
		binary.Write(&lh, binary.LittleEndian, uint16(len(e.name)))
		binary.Write(&lh, binary.LittleEndian, uint16(0)) // extra len
		lh.WriteString(e.name)
		buf.Write(lh.Bytes())

		// --- 数据区 ---
		buf.Write(e.data)

		offs = append(offs, entryOff{
			localOffset: localOffset,
			name:        []byte(e.name),
			declaredSz:  e.declaredSz,
			crc:         crc,
			compSize:    uint32(len(e.data)),
		})
	}

	cdOffset := uint32(buf.Len())

	// --- central directory ---
	for _, o := range offs {
		var cd bytes.Buffer
		cd.Write([]byte{'P', 'K', 1, 2}) // 0x02014b50
		var u16 = func(x uint16) { binary.Write(&cd, binary.LittleEndian, x) }
		u16(20) // version made by
		u16(20) // version needed
		u16(0)  // flags
		u16(0)  // method (stored)
		u16(0)  // mod time
		u16(0)  // mod date
		binary.Write(&cd, binary.LittleEndian, o.crc)
		binary.Write(&cd, binary.LittleEndian, o.compSize)
		binary.Write(&cd, binary.LittleEndian, o.declaredSz)
		u16(uint16(len(o.name)))
		u16(0)                                            // extra
		u16(0)                                            // comment
		u16(0)                                            // disk start
		u16(0)                                            // internal attrs
		binary.Write(&cd, binary.LittleEndian, uint32(0)) // external attrs
		binary.Write(&cd, binary.LittleEndian, o.localOffset)
		cd.Write(o.name)
		buf.Write(cd.Bytes())
	}

	cdSize := uint32(buf.Len()) - cdOffset

	// --- EOCD ---
	var eocd bytes.Buffer
	eocd.Write([]byte{'P', 'K', 5, 6}) // 0x06054b50
	var u16e = func(x uint16) { binary.Write(&eocd, binary.LittleEndian, x) }
	u16e(0) // disk num
	u16e(0) // disk with cd
	u16e(uint16(len(entries)))
	u16e(uint16(len(entries)))
	binary.Write(&eocd, binary.LittleEndian, cdSize)
	binary.Write(&eocd, binary.LittleEndian, cdOffset)
	u16e(0) // comment len
	buf.Write(eocd.Bytes())

	return buf.Bytes()
}

// newTestMarketplace 构造测试用商城客户端
func newTestMarketplace(t *testing.T) *MarketplaceClient {
	t.Helper()
	logger := utils.NewLoggerWithDir(t.TempDir())
	t.Cleanup(logger.Close)
	return NewMarketplaceClient("http://127.0.0.1:1", t.TempDir(), logger)
}

// TestExtractPlugin_RejectsDeclaredZipBomb 伪造单文件声明解压大小超过上限 → 直接拒绝
func TestExtractPlugin_RejectsDeclaredZipBomb(t *testing.T) {
	client := newTestMarketplace(t)
	zipData := buildFakeZip([]fakeZipEntry{
		{name: "plugin.json", data: []byte("{\"id\":\"evil\"}"), declaredSz: maxZipEntrySize + 1},
	})
	zipPath := filepath.Join(t.TempDir(), "bomb.zip")
	if err := os.WriteFile(zipPath, zipData, 0644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "out")
	if err := client.ExtractPlugin(zipPath, dest); err == nil {
		t.Fatal("expected error for declared zip bomb, got nil")
	}
	if _, err := os.Stat(filepath.Join(dest, "plugin.json")); err == nil {
		t.Fatal("zip bomb must not leave extracted files")
	}
}

// TestExtractPlugin_RejectsTotalZipBomb 多个条目累计声明大小超过总上限 → 拒绝
func TestExtractPlugin_RejectsTotalZipBomb(t *testing.T) {
	client := newTestMarketplace(t)
	// 7 个条目各声明 300MB，均低于单文件上限，但累计 2.1GB 超过总上限
	entries := make([]fakeZipEntry, 7)
	for i := range entries {
		entries[i] = fakeZipEntry{
			name:       "f" + string(rune('a'+i)) + ".bin",
			data:       []byte("small"),
			declaredSz: 300 << 20,
		}
	}
	zipData := buildFakeZip(entries)
	zipPath := filepath.Join(t.TempDir(), "bomb2.zip")
	if err := os.WriteFile(zipPath, zipData, 0644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "out")
	if err := client.ExtractPlugin(zipPath, dest); err == nil {
		t.Fatal("expected error for total zip bomb, got nil")
	}
}

// TestExtractPlugin_NormalZip 正常小 zip 应解压成功
func TestExtractPlugin_NormalZip(t *testing.T) {
	client := newTestMarketplace(t)
	content := []byte("{\"id\":\"ok\"}")
	zipData := buildFakeZip([]fakeZipEntry{
		{name: "plugin.json", data: content, declaredSz: uint32(len(content))},
	})
	zipPath := filepath.Join(t.TempDir(), "ok.zip")
	if err := os.WriteFile(zipPath, zipData, 0644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "out")
	if err := client.ExtractPlugin(zipPath, dest); err != nil {
		t.Fatalf("expected success, got: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "plugin.json"))
	if err != nil {
		t.Fatalf("expected extracted file: %v", err)
	}
	if string(got) != string(content) {
		t.Fatalf("unexpected content: %s", got)
	}
}
