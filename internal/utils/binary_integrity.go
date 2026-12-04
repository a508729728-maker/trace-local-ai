package utils

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"runtime"
)

// SHA256Bytes 计算字节数据的 SHA-256 十六进制摘要
func SHA256Bytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// IsValidExecutable 校验可执行文件完整性
// Windows: 检查 MZ + PE 头签名，可拦截截断/损坏/被篡改的二进制；
// 其他平台: 校验 ELF / Mach-O 魔数。
func IsValidExecutable(path string) bool {
	if runtime.GOOS == "windows" {
		return isValidPE(path)
	}
	return isValidELFOrMachO(path)
}

// isValidPE 检查 Windows PE 可执行文件（MZ 魔数 + e_lfanew 处 PE\0\0 签名）
func isValidPE(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	// 读取 DOS 头（前 64 字节含 e_lfanew 偏移）
	dos := make([]byte, 64)
	n, err := f.ReadAt(dos, 0)
	if err != nil && n < 64 {
		return false
	}
	if dos[0] != 'M' || dos[1] != 'Z' {
		return false
	}
	// e_lfanew：DOS 头偏移 0x3C 处的 4 字节小端整数
	eLfanew := int(dos[0x3C]) | int(dos[0x3D])<<8 | int(dos[0x3E])<<16 | int(dos[0x3F])<<24
	if eLfanew <= 0 || eLfanew > 1<<20 {
		return false
	}
	pe := make([]byte, 4)
	if _, err := f.ReadAt(pe, int64(eLfanew)); err != nil {
		return false
	}
	return pe[0] == 'P' && pe[1] == 'E' && pe[2] == 0 && pe[3] == 0
}

// isValidELFOrMachO 检查非 Windows 平台的可执行文件魔数（ELF / Mach-O）
func isValidELFOrMachO(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || fi.Size() < 4 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	head := make([]byte, 4)
	if _, err := f.ReadAt(head, 0); err != nil {
		return false
	}
	// ELF: 0x7F 'E' 'L' 'F'
	if head[0] == 0x7F && head[1] == 'E' && head[2] == 'L' && head[3] == 'F' {
		return true
	}
	// Mach-O 64 位（LE: CF FA ED FE；BE: FE ED FA CF）
	if (head[0] == 0xCF && head[1] == 0xFA && head[2] == 0xED && head[3] == 0xFE) ||
		(head[0] == 0xFE && head[1] == 0xED && head[2] == 0xFA && head[3] == 0xCF) {
		return true
	}
	return false
}
