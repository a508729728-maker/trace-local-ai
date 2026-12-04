package extract

// OLE 复合文档（Compound File Binary，CFB）只读解析器：.doc/.xls/.ppt 的容器格式。
// 零外部依赖，严格限制扇区链长度与读取字节量，防止畸形文件造成死循环/内存爆量。

import (
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

const (
	cfbEndOfChain   = 0xFFFFFFFE
	cfbFreeSector   = 0xFFFFFFFF
	cfbFATSector    = 0xFFFFFFFD
	cfbMaxRegSector = 0xFFFFFFFA
	cfbHeaderSize   = 512
	cfbDirEntrySize = 128
	// cfbMaxDirEntries 目录项数量上限（防御异常目录树）
	cfbMaxDirEntries = 200000
)

// cfbSignature OLE 复合文档魔数
var cfbSignature = [8]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// cfbDirEntry 目录项（流/存储）
type cfbDirEntry struct {
	name  string
	typ   byte // 1=storage 2=stream 5=root
	start uint32
	size  uint64
}

// cfbReader 只读 CFB 容器
type cfbReader struct {
	r          io.ReaderAt
	fileSize   int64
	sectorSize int64
	miniSector int64
	miniCutoff uint32
	fat        []uint32
	miniFAT    []uint32
	dirs       []cfbDirEntry
	miniStream []byte
}

// openCFB 解析 CFB 头部、FAT、目录与 mini stream。
func openCFB(r io.ReaderAt, fileSize int64) (*cfbReader, error) {
	if fileSize < cfbHeaderSize {
		return nil, fmt.Errorf("cfb: file too small (%d bytes)", fileSize)
	}
	hdr := make([]byte, cfbHeaderSize)
	if _, err := r.ReadAt(hdr, 0); err != nil {
		return nil, fmt.Errorf("cfb: read header: %w", err)
	}
	for i := 0; i < len(cfbSignature); i++ {
		if hdr[i] != cfbSignature[i] {
			return nil, fmt.Errorf("cfb: bad signature")
		}
	}
	sectorSize := int64(1) << binary.LittleEndian.Uint16(hdr[30:32])
	miniSector := int64(1) << binary.LittleEndian.Uint16(hdr[32:34])
	if sectorSize < 128 || sectorSize > 65536 || miniSector < 16 || miniSector > sectorSize {
		return nil, fmt.Errorf("cfb: invalid sector size (%d/%d)", sectorSize, miniSector)
	}

	c := &cfbReader{
		r:          r,
		fileSize:   fileSize,
		sectorSize: sectorSize,
		miniSector: miniSector,
		miniCutoff: binary.LittleEndian.Uint32(hdr[56:60]),
	}
	numFAT := binary.LittleEndian.Uint32(hdr[44:48])
	firstDir := binary.LittleEndian.Uint32(hdr[48:52])
	firstMiniFAT := binary.LittleEndian.Uint32(hdr[60:64])
	numMiniFAT := binary.LittleEndian.Uint32(hdr[64:68])
	firstDIFAT := binary.LittleEndian.Uint32(hdr[68:72])
	numDIFAT := binary.LittleEndian.Uint32(hdr[72:76])

	// DIFAT：头部 109 项 + 后续 DIFAT 扇区链
	difatCap := 109 + int(numDIFAT)*int(sectorSize/4)
	if difatCap > 1<<20 {
		return nil, fmt.Errorf("cfb: implausible DIFAT size")
	}
	difat := make([]uint32, 0, difatCap)
	for i := 0; i < 109; i++ {
		v := binary.LittleEndian.Uint32(hdr[76+i*4 : 80+i*4])
		if v == cfbFreeSector {
			continue
		}
		difat = append(difat, v)
	}
	for sec, n := firstDIFAT, uint32(0); n < numDIFAT && sec < cfbMaxRegSector; n++ {
		buf, err := c.readSector(sec)
		if err != nil {
			return nil, err
		}
		entries := len(buf)/4 - 1
		for i := 0; i < entries; i++ {
			if v := binary.LittleEndian.Uint32(buf[i*4 : i*4+4]); v != cfbFreeSector {
				difat = append(difat, v)
			}
		}
		sec = binary.LittleEndian.Uint32(buf[len(buf)-4:])
	}

	// FAT：所有 FAT 扇区拼成扇区链数组
	fatEntries := int(numFAT) * int(sectorSize/4)
	if fatEntries > 1<<24 {
		return nil, fmt.Errorf("cfb: FAT too large")
	}
	c.fat = make([]uint32, 0, fatEntries)
	for _, fs := range difat {
		buf, err := c.readSector(fs)
		if err != nil {
			return nil, err
		}
		for i := 0; i+4 <= len(buf); i += 4 {
			c.fat = append(c.fat, binary.LittleEndian.Uint32(buf[i:i+4]))
		}
	}
	if len(c.fat) == 0 {
		return nil, fmt.Errorf("cfb: empty FAT")
	}

	// 目录项
	dirBuf, err := c.readChain(firstDir, maxArchiveExpandBytes)
	if err != nil {
		return nil, fmt.Errorf("cfb: read directory: %w", err)
	}
	for off := 0; off+cfbDirEntrySize <= len(dirBuf); off += cfbDirEntrySize {
		e := dirBuf[off : off+cfbDirEntrySize]
		typ := e[66]
		if typ != 1 && typ != 2 && typ != 5 {
			continue
		}
		c.dirs = append(c.dirs, cfbDirEntry{
			name:  cfbEntryName(e),
			typ:   typ,
			start: binary.LittleEndian.Uint32(e[116:120]),
			size:  binary.LittleEndian.Uint64(e[120:128]),
		})
		if len(c.dirs) > cfbMaxDirEntries {
			return nil, fmt.Errorf("cfb: too many directory entries")
		}
	}
	if len(c.dirs) == 0 {
		return nil, fmt.Errorf("cfb: empty directory")
	}

	// miniFAT + mini stream（root entry 的流）
	if numMiniFAT > 0 && firstMiniFAT < cfbMaxRegSector {
		mf, err := c.readChain(firstMiniFAT, maxArchiveExpandBytes)
		if err != nil {
			return nil, fmt.Errorf("cfb: read miniFAT: %w", err)
		}
		for i := 0; i+4 <= len(mf); i += 4 {
			c.miniFAT = append(c.miniFAT, binary.LittleEndian.Uint32(mf[i:i+4]))
		}
	}
	for _, d := range c.dirs {
		if d.typ == 5 && d.size > 0 {
			ms, err := c.readChain(d.start, int64(d.size))
			if err != nil {
				return nil, fmt.Errorf("cfb: read mini stream: %w", err)
			}
			c.miniStream = ms
			break
		}
	}
	return c, nil
}

// readSector 读取单个常规扇区。
func (c *cfbReader) readSector(id uint32) ([]byte, error) {
	off := (int64(id) + 1) * c.sectorSize
	if off < 0 || off >= c.fileSize {
		return nil, fmt.Errorf("cfb: sector %d out of range", id)
	}
	n := c.sectorSize
	if off+n > c.fileSize {
		n = c.fileSize - off
	}
	buf := make([]byte, n)
	if _, err := c.r.ReadAt(buf, off); err != nil && err != io.EOF {
		return nil, fmt.Errorf("cfb: read sector %d: %w", id, err)
	}
	return buf, nil
}

// readChain 沿 FAT 读取扇区链（limit 为字节上限，超限直接截断）。
func (c *cfbReader) readChain(start uint32, limit int64) ([]byte, error) {
	if limit <= 0 || limit > maxArchiveExpandBytes {
		limit = maxArchiveExpandBytes
	}
	out := make([]byte, 0, 4096)
	for id, steps := start, 0; id < cfbMaxRegSector; steps++ {
		if steps > len(c.fat)+1 || int64(len(out)) >= limit {
			break
		}
		buf, err := c.readSector(id)
		if err != nil {
			return nil, err
		}
		out = append(out, buf...)
		if int(id) >= len(c.fat) {
			break
		}
		next := c.fat[id]
		if next == cfbEndOfChain || next == cfbFreeSector || next == cfbFATSector || next >= cfbMaxRegSector {
			break
		}
		id = next
	}
	if int64(len(out)) > limit {
		out = out[:limit]
	}
	return out, nil
}

// readMiniChain 沿 miniFAT 读取 root mini stream 内的流。
func (c *cfbReader) readMiniChain(start uint32, limit int64) ([]byte, error) {
	if limit <= 0 || limit > maxArchiveExpandBytes {
		limit = maxArchiveExpandBytes
	}
	out := make([]byte, 0, 1024)
	for id, steps := start, 0; int64(len(out)) < limit; steps++ {
		if steps > len(c.miniFAT)+1 {
			break
		}
		off := int64(id) * c.miniSector
		if off < 0 || off >= int64(len(c.miniStream)) {
			break
		}
		end := off + c.miniSector
		if end > int64(len(c.miniStream)) {
			end = int64(len(c.miniStream))
		}
		out = append(out, c.miniStream[off:end]...)
		if int(id) >= len(c.miniFAT) {
			break
		}
		next := c.miniFAT[id]
		if next == cfbEndOfChain || next == cfbFreeSector || next >= cfbMaxRegSector {
			break
		}
		id = next
	}
	if int64(len(out)) > limit {
		out = out[:limit]
	}
	return out, nil
}

// stream 按名称读取流（大小写不敏感）；流不存在返回错误。
func (c *cfbReader) stream(name string) ([]byte, error) {
	for _, d := range c.dirs {
		if d.typ != 2 || !strings.EqualFold(d.name, name) {
			continue
		}
		if d.size == 0 {
			return nil, nil
		}
		if d.size > maxArchiveExpandBytes {
			return nil, fmt.Errorf("%w: stream %s is %d bytes", ErrDocTooLarge, name, d.size)
		}
		if c.miniCutoff > 0 && d.size < uint64(c.miniCutoff) && len(c.miniStream) > 0 {
			return c.readMiniChain(d.start, int64(d.size))
		}
		return c.readChain(d.start, int64(d.size))
	}
	return nil, fmt.Errorf("cfb: stream %q not found", name)
}

// hasStream 判断流是否存在（不读取内容）。
func (c *cfbReader) hasStream(name string) bool {
	for _, d := range c.dirs {
		if d.typ == 2 && strings.EqualFold(d.name, name) {
			return true
		}
	}
	return false
}

// cfbEntryName 解析目录项名字（UTF-16LE，长度字段含结尾 NUL）。
func cfbEntryName(raw []byte) string {
	n := int(binary.LittleEndian.Uint16(raw[64:66]))
	if n > 64 {
		n = 64
	}
	if n < 2 {
		return ""
	}
	u := make([]uint16, 0, n/2)
	for i := 0; i+1 < n; i += 2 {
		v := binary.LittleEndian.Uint16(raw[i : i+2])
		if v == 0 {
			break
		}
		u = append(u, v)
	}
	return string(utf16.Decode(u))
}
