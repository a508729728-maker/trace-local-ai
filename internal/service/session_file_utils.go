package service

import (
	"sort"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// SelectedFile 最佳文件选择结果
type SelectedFile struct {
	SelectedPath  string `json:"selected_path"`
	SelectedMtime int64  `json:"selected_mtime"`
	SelectedName  string `json:"selected_name"`
	OriginalIndex int    `json:"original_index"`
}

// select_bestFile 纯函数：从文件列表中按规则选中最佳文件
//
// 规则：
// 1. 名称包含 targetName 的文件优先（区分大小写先匹配，不区分大小写兜底）
// 2. 在满足规则1的文件中，按 mtime 降序取最新
// 3. mtime 相同时，优先排除路径含 /archive/、/backup/ 的文件
func select_bestFile(fileList []model.FileHit, targetName string) SelectedFile {
	if len(fileList) == 0 || targetName == "" {
		return SelectedFile{OriginalIndex: -1}
	}

	type candidate struct {
		idx     int
		hit     model.FileHit
		exact   bool
		isStale bool
	}

	candidates := make([]candidate, 0, len(fileList))
	targetLower := strings.ToLower(targetName)

	for i, f := range fileList {
		name := f.Name
		nameLower := strings.ToLower(name)

		if strings.Contains(name, targetName) {
			candidates = append(candidates, candidate{
				idx: i, hit: f, exact: true,
				isStale: strings.Contains(strings.ToLower(f.Path), "/archive/") ||
					strings.Contains(strings.ToLower(f.Path), "/backup/"),
			})
		} else if strings.Contains(nameLower, targetLower) {
			candidates = append(candidates, candidate{
				idx: i, hit: f, exact: false,
				isStale: strings.Contains(strings.ToLower(f.Path), "/archive/") ||
					strings.Contains(strings.ToLower(f.Path), "/backup/"),
			})
		}
	}

	if len(candidates) == 0 {
		return SelectedFile{OriginalIndex: -1}
	}

	sort.Slice(candidates, func(a, b int) bool {
		if candidates[a].exact != candidates[b].exact {
			return candidates[a].exact
		}
		if candidates[a].hit.Mtime != candidates[b].hit.Mtime {
			return candidates[a].hit.Mtime > candidates[b].hit.Mtime
		}
		return !candidates[a].isStale && candidates[b].isStale
	})

	best := candidates[0]
	return SelectedFile{
		SelectedPath:  best.hit.Path,
		SelectedMtime: best.hit.Mtime,
		SelectedName:  best.hit.Name,
		OriginalIndex: best.idx,
	}
}

// selectFilesForCompare 批量选取两个对比文件
func selectFilesForCompare(fileList []model.FileHit, targetA, targetB string) (SelectedFile, SelectedFile, bool) {
	a := select_bestFile(fileList, targetA)
	b := select_bestFile(fileList, targetB)
	return a, b, a.OriginalIndex >= 0 && b.OriginalIndex >= 0
}
