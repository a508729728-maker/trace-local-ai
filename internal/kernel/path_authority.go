package kernel

import (
	"path/filepath"
	"runtime"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// IsAuthorizedLocalPath 判定渲染层传入的本地路径是否允许服务端读取
// （SEC-003 预览 / SEC-004 本地媒体流的统一授权口径）。
//
// 放行条件（任一）：
//  1. 位于应用数据根目录内（知识库附件、笔记资源、插件缩略图）；
//  2. 位于用户配置的监听/索引目录内（含「全盘索引」这类显式配置）；
//  3. 命中索引库记录（监听目录调整后仍可预览/播放已索引文件）。
//
// 其余路径一律拒绝：桌面端渲染层不等于可信层，预览与媒体通道不能退化成任意文件读取原语。
func (k *Kernel) IsAuthorizedLocalPath(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	abs = filepath.Clean(abs)

	if isUnderRoot(abs, utils.GetAppDataRoot()) {
		return true
	}
	if k.watcherService != nil {
		for _, root := range k.watcherService.GetWatchPaths() {
			if isUnderRoot(abs, root) {
				return true
			}
		}
	}
	if k.indexRepo != nil {
		if rec, err := k.indexRepo.Get(abs); err == nil && rec != nil && !rec.Deleted {
			return true
		}
	}
	return false
}

// isUnderRoot 判断 abs 是否位于 root 之内（含 root 自身；Windows 下大小写不敏感）。
func isUnderRoot(abs, root string) bool {
	if root == "" {
		return false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absRoot = filepath.Clean(absRoot)
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(abs)
		absRoot = strings.ToLower(absRoot)
	}
	rel, err := filepath.Rel(absRoot, abs)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
