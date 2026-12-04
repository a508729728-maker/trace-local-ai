package archassist

// validate.go 置信度轻量归一（方案 v1.2：移除白名单与引文强校验）。
//
// 降噪原则：模型给出的来源只要指向本地真实文件即可信，后端不再判定
// 「是否编造」，也不做逐字引文定位。此处仅保留两条轻量规则：
//   - 置信度夹取到 [0,1]；
//   - explicit 自评低于放行下限 → 降级 inferred（≤0.6）；
//     inferred 及未知 Origin → 强制截断 ≤0.6。
//
// 不写 origin_check 审计、不置 Invalid、不累计失败次数、不触发任何告警。

import (
	"strings"
)

// 审计常量（category=arch_ctx，action=ref_fix）
const (
	AuditCategoryArchCtx = "arch_ctx"
	AuditActionRefFix    = "ref_fix"
)

// ValidateFields 归一化全部字段（无拦截，不做来源/引文审查）。
func ValidateFields(fields []ArchContextField) []ArchContextField {
	for i := range fields {
		f := &fields[i]
		f.Confidence = clamp01(f.Confidence)

		if strings.EqualFold(strings.TrimSpace(f.Origin), OriginExplicit) {
			if f.Confidence < MinExplicitConfidence {
				demoteToInferred(f)
			}
			continue
		}
		// inferred 及未知/空 Origin：保守按推断处理，强制截断
		f.Origin = OriginInferred
		if f.Confidence > MaxInferredConfidence {
			f.Confidence = MaxInferredConfidence
		}
	}
	return fields
}

// demoteToInferred 降级：改判 inferred 并截断置信度至 ≤0.6（Evidence 保留）
func demoteToInferred(f *ArchContextField) {
	f.Origin = OriginInferred
	if f.Confidence > MaxInferredConfidence {
		f.Confidence = MaxInferredConfidence
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
