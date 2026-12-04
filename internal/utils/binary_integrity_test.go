package utils

import (
	"os"
	"path/filepath"
	"testing"
)

// buildFakePE 构造一个含合法 PE 头的临时文件（MZ + e_lfanew 指向 PE\0\0 签名）
func buildFakePE(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake.exe")
	data := make([]byte, 128)
	data[0] = 'M'
	data[1] = 'Z'
	eLfanew := 0x40
	data[0x3C] = byte(eLfanew)
	data[0x40] = 'P'
	data[0x41] = 'E'
	data[0x42] = 0
	data[0x43] = 0
	if err := os.WriteFile(path, data, 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestIsValidExecutable_PE(t *testing.T) {
	path := buildFakePE(t)
	if !IsValidExecutable(path) {
		t.Fatalf("expected valid PE binary: %s", path)
	}
}

func TestIsValidExecutable_Invalid(t *testing.T) {
	cases := []struct {
		name  string
		bytes []byte
	}{
		{"too-short", []byte("MZ")},
		{"no-mz", []byte("random content that is not a binary at all")},
		{"bad-pe-signature", append([]byte("MZ"), make([]byte, 80)...)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bad.bin")
			if err := os.WriteFile(path, c.bytes, 0755); err != nil {
				t.Fatal(err)
			}
			if IsValidExecutable(path) {
				t.Fatalf("expected invalid binary: %s", path)
			}
		})
	}
}

func TestIsValidExecutable_NotExist(t *testing.T) {
	if IsValidExecutable(filepath.Join(t.TempDir(), "missing.exe")) {
		t.Fatal("expected false for missing file")
	}
}

func TestSHA256BytesDeterministic(t *testing.T) {
	a := SHA256Bytes([]byte("hello"))
	b := SHA256Bytes([]byte("hello"))
	if a != b {
		t.Fatalf("hash not deterministic: %s vs %s", a, b)
	}
	c := SHA256Bytes([]byte("world"))
	if a == c {
		t.Fatalf("different inputs must not collide: %s", a)
	}
}
