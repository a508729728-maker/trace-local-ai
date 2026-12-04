//go:build windows

package utils

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	crypt32                = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtectData   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
	procLocalFree          = syscall.NewLazyDLL("kernel32.dll").NewProc("LocalFree")
)

// dataBlob 与 Windows DATA_BLOB 结构对应
type dataBlob struct {
	cbData uint32
	pbData *byte
}

// dpapiEncrypt 使用当前用户凭据加密数据（CryptProtectData，CRYPTPROTECT_UI_FORBIDDEN）
func dpapiEncrypt(data []byte) ([]byte, error) {
	var in dataBlob
	if len(data) > 0 {
		in.cbData = uint32(len(data))
		in.pbData = &data[0]
	}
	var out dataBlob
	r1, _, callErr := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0, // szDataDescr
		0, // optionalEntropy
		0, // reserved
		0, // promptStruct
		0, // dwFlags（CRYPTPROTECT_UI_FORBIDDEN=0，禁止弹 UI）
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return nil, callErr
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	result := make([]byte, out.cbData)
	copy(result, unsafe.Slice(out.pbData, out.cbData))
	return result, nil
}

// dpapiDecrypt 使用当前用户凭据解密数据（CryptUnprotectData）
func dpapiDecrypt(data []byte) ([]byte, error) {
	var in dataBlob
	if len(data) > 0 {
		in.cbData = uint32(len(data))
		in.pbData = &data[0]
	}
	var out dataBlob
	r1, _, callErr := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0, // ppszDataDescr
		0, // optionalEntropy
		0, // reserved
		0, // promptStruct
		0, // dwFlags
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return nil, callErr
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	result := make([]byte, out.cbData)
	copy(result, unsafe.Slice(out.pbData, out.cbData))
	return result, nil
}

// fileKeyEncrypt Windows 占位：Windows 一律走 DPAPI（当前用户级），不使用密钥文件
func fileKeyEncrypt(data []byte) ([]byte, error) {
	return nil, fmt.Errorf("file-key not supported on Windows (DPAPI used)")
}

// fileKeyDecrypt Windows 占位：仅用于 legacyDecrypt 回退旧 deriveKey 路径
func fileKeyDecrypt(data []byte) ([]byte, error) {
	return nil, fmt.Errorf("file-key not supported on Windows (DPAPI used)")
}
