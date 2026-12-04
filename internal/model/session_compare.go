package model

import "strings"

// CompareFileContext 对比文件上下文（后端 → 前端 JSON）
type CompareFileContext struct {
	CanSwitch      bool             `json:"can_switch"`
	CurrentA       FileHit          `json:"current_a"`
	CurrentB       FileHit          `json:"current_b"`
	AllVersions    []FileHit        `json:"all_versions"`
	DuplicateNames []DuplicateGroup `json:"duplicate_names"`
}

// DuplicateGroup 同名文件分组
type DuplicateGroup struct {
	BaseName string    `json:"base_name"`
	Versions []FileHit `json:"versions"`
}

// BuildCompareContext 构建对比上下文
func BuildCompareContext(hitFiles []FileHit, selectedAIndex, selectedBIndex int) CompareFileContext {
	ctx := CompareFileContext{
		CanSwitch:   false,
		CurrentA:    FileHit{},
		CurrentB:    FileHit{},
		AllVersions: hitFiles,
	}

	if selectedAIndex >= 0 && selectedAIndex < len(hitFiles) {
		ctx.CurrentA = hitFiles[selectedAIndex]
	}
	if selectedBIndex >= 0 && selectedBIndex < len(hitFiles) {
		ctx.CurrentB = hitFiles[selectedBIndex]
	}

	groups := make(map[string][]FileHit)
	for _, f := range hitFiles {
		base := extractBaseName(f.Name)
		groups[base] = append(groups[base], f)
	}

	for base, vers := range groups {
		if len(vers) >= 2 {
			ctx.CanSwitch = true
			ctx.DuplicateNames = append(ctx.DuplicateNames, DuplicateGroup{
				BaseName: base,
				Versions: vers,
			})
		}
	}

	return ctx
}

func extractBaseName(name string) string {
	dotIdx := strings.LastIndex(name, ".")
	if dotIdx > 0 {
		name = name[:dotIdx]
	}
	for _, suffix := range []string{"_v3", "_v4", "_v5", "_备份", "_backup", "_archive", "_副本", "_copy", "_最终版", "_final"} {
		if idx := strings.LastIndex(name, suffix); idx > 0 {
			name = name[:idx]
			break
		}
	}
	return name
}
