package utils

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

type DriveInfo struct {
	Letter        string
	VolumeSerial  string
	VolumeName    string
	FileSystem    string
	IsRemovable   bool
	IsReady       bool
}

func GetVolumeSerial(path string) string {
	drive := GetDriveLetter(path)
	if drive == "" {
		return ""
	}

	rootPath := drive + "\\"
	rootPathUTF16 := utf16.Encode([]rune(rootPath))
	rootPathUTF16 = append(rootPathUTF16, 0)

	var volumeName [256]uint16
	var fileSystemName [256]uint16
	var serialNumber uint32

	err := windows.GetVolumeInformation(
		&rootPathUTF16[0],
		&volumeName[0],
		uint32(len(volumeName)),
		&serialNumber,
		nil,
		nil,
		&fileSystemName[0],
		uint32(len(fileSystemName)),
	)
	if err != nil {
		return ""
	}

	return fmt.Sprintf("%08X", serialNumber)
}

func GetDriveInfo(driveLetter string) *DriveInfo {
	if len(driveLetter) < 2 || driveLetter[1] != ':' {
		if len(driveLetter) == 1 {
			driveLetter = strings.ToUpper(driveLetter) + ":"
		} else {
			return nil
		}
	}

	rootPath := driveLetter + "\\"
	rootPathUTF16 := utf16.Encode([]rune(rootPath))
	rootPathUTF16 = append(rootPathUTF16, 0)

	var volumeName [256]uint16
	var fileSystemName [256]uint16
	var serialNumber uint32
	var maxComponentLen uint32
	var fileSystemFlags uint32

	err := windows.GetVolumeInformation(
		&rootPathUTF16[0],
		&volumeName[0],
		uint32(len(volumeName)),
		&serialNumber,
		&maxComponentLen,
		&fileSystemFlags,
		&fileSystemName[0],
		uint32(len(fileSystemName)),
	)

	isReady := err == nil

	volumeSerial := ""
	if isReady && serialNumber != 0 {
		volumeSerial = fmt.Sprintf("%08X", serialNumber)
	}

	volumeNameStr := strings.TrimRight(string(utf16.Decode(volumeName[:])), "\x00")
	fileSystemStr := strings.TrimRight(string(utf16.Decode(fileSystemName[:])), "\x00")

	isRemovable := false
	if isReady {
		var freeBytesAvailable, totalNumberOfBytes, totalNumberOfFreeBytes uint64
		err := windows.GetDiskFreeSpaceEx(
			&rootPathUTF16[0],
			&freeBytesAvailable,
			&totalNumberOfBytes,
			&totalNumberOfFreeBytes,
		)
		if err != nil {
			isReady = false
		} else {
			isRemovable = isRemovableDrive(driveLetter, int64(totalNumberOfBytes))
		}
	}

	return &DriveInfo{
		Letter:        strings.ToUpper(driveLetter),
		VolumeSerial:  volumeSerial,
		VolumeName:    volumeNameStr,
		FileSystem:    fileSystemStr,
		IsRemovable:   isRemovable,
		IsReady:       isReady,
	}
}

// isRemovableDrive 判定盘符是否为移动盘（U盘/移动硬盘）。
// 判定链路（准确度优先，避免把内置盘误判为移动盘）：
//  1. GetDriveType 直接给出可移动介质（U盘/读卡器/光驱/内存盘）；
//  2. 外接 USB 硬盘/SSD 在 Windows 下同样报告 DRIVE_FIXED，需补充判定：
//     内置固定盘根目录一定存在 System Volume Information（系统卷影副本/还原点），
//     外接盘通常没有；再以 2TB 容量门槛进一步收敛，避免把无还原点的内置数据盘误判。
func isRemovableDrive(driveLetter string, totalBytes int64) bool {
	if totalBytes == 0 {
		return false
	}

	rootPath := driveLetter + "\\"
	rootPathUTF16 := utf16.Encode([]rune(rootPath))
	rootPathUTF16 = append(rootPathUTF16, 0)

	switch windows.GetDriveType(&rootPathUTF16[0]) {
	case windows.DRIVE_REMOVABLE, windows.DRIVE_CDROM, windows.DRIVE_RAMDISK:
		return true
	case windows.DRIVE_FIXED:
		const removableThreshold = int64(2 * 1024 * 1024 * 1024 * 1024) // 2TB
		if totalBytes >= removableThreshold {
			return false
		}
		if _, err := os.Stat(rootPath + "System Volume Information"); os.IsNotExist(err) {
			return true
		}
		return false
	default:
		return false
	}
}

func IsRemovableDrive(path string) bool {
	drive := GetDriveLetter(path)
	if drive == "" {
		return false
	}

	info := GetDriveInfo(drive)
	if info == nil {
		return false
	}
	return info.IsRemovable
}

func IsDriveReady(path string) bool {
	drive := GetDriveLetter(path)
	if drive == "" {
		return true
	}

	info := GetDriveInfo(drive)
	if info == nil {
		return false
	}
	return info.IsReady
}

// GetAllDrives 并行探测全部盘符（A-Z）
// 并行 + 整体超时兜底：无响应的设备（光驱/未就绪 U 盘/慢速卷）不再拖慢整体扫描
// （实测串行枚举在异常设备上可阻塞 50s+，会导致后台初始化与 U 盘监控事件延迟）。
func GetAllDrives() []*DriveInfo {
	const probeTimeout = 5 * time.Second
	letters := "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	results := make([]*DriveInfo, len(letters))

	var wg sync.WaitGroup
	for i := 0; i < len(letters); i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			drive := string(letters[idx]) + ":"
			results[idx] = GetDriveInfo(drive)
		}(i)
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(probeTimeout):
	}

	drives := make([]*DriveInfo, 0, len(letters))
	for _, info := range results {
		if info != nil && info.IsReady {
			drives = append(drives, info)
		}
	}
	return drives
}

func GetVolumeToDriveMap() map[string]string {
	mapping := make(map[string]string)
	for _, info := range GetAllDrives() {
		if info.VolumeSerial != "" {
			mapping[info.VolumeSerial] = info.Letter
		}
	}
	return mapping
}

// RemapPath 把旧盘符路径映射到卷当前盘符（卷序列号仅用于语义标注，不参与计算）。
// currentDrive 允许带或不带冒号（"D:" / "D"）。
// 注意：GetDriveLetter 返回的盘符已含冒号，旧实现再拼 ":" 会得到 "D::\"，永远匹配不到，
// 导致移动盘换盘符后重映射实际从未生效（搜索结果被判为文件不存在）。
func RemapPath(oldPath string, volumeSerial string, currentDrive string) string {
	oldDrive := GetDriveLetter(oldPath)
	if oldDrive == "" {
		return oldPath
	}
	drive := strings.TrimSuffix(strings.ToUpper(currentDrive), ":")
	if drive == "" {
		return oldPath
	}
	drive += ":"
	if len(oldPath) <= len(oldDrive) {
		return drive + `\`
	}
	return drive + oldPath[len(oldDrive):]
}

func FindCurrentPath(path string, volumeSerial string, driveMap map[string]string) string {
	if _, err := os.Stat(path); err == nil {
		return path
	}

	if volumeSerial == "" || driveMap == nil {
		return path
	}

	if currentDrive, exists := driveMap[volumeSerial]; exists {
		newPath := RemapPath(path, volumeSerial, currentDrive)
		if _, err := os.Stat(newPath); err == nil {
			return newPath
		}
	}

	return path
}