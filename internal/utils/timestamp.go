package utils

import "time"

// timestampFilenameLayout 毫秒精度文件名时间戳格式（同秒内多次生成不会互相覆盖）
const timestampFilenameLayout = "20060102-150405.000"

// TimestampFilename 生成毫秒精度时间戳片段，用于截图/剪贴板/数据库备份等落盘文件命名。
// 统一收敛此前散落在 pickup/database 各处的 time.Now().Format("20060102-150405.000")。
func TimestampFilename() string {
	return time.Now().Format(timestampFilenameLayout)
}
