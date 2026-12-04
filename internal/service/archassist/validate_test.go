package archassist

import "testing"

// TestValidateFieldsExplicitKept explicit + 高置信度 → 原样保留（含跨项目绝对路径来源）
func TestValidateFieldsExplicitKept(t *testing.T) {
	fields := []ArchContextField{
		{
			Field: FieldHistoryDecision, Value: "采用微内核架构", Origin: OriginExplicit, Confidence: 0.9,
			Evidence: []ArchEvidence{{SourceID: "doc:docs/01-架构设计/整体架构设计_v7.0.md", Quote: "采用微内核架构"}},
		},
		{
			// 白名单外来源（此前会被拒绝）：v1.2 起一律可信
			Field: FieldConstraint, Value: "本地私有化部署", Origin: OriginExplicit, Confidence: 0.85,
			Evidence: []ArchEvidence{{SourceID: `D:\xiangmu\xiaoshuo\docs\01-架构设计方案.md`, Quote: "仅本地部署"}},
		},
	}
	got := ValidateFields(fields)
	for _, f := range got {
		if f.Origin != OriginExplicit || f.Missing {
			t.Fatalf("field %s origin/missing = %s/%v, want explicit/false", f.Field, f.Origin, f.Missing)
		}
		if len(f.Evidence) != 1 {
			t.Fatalf("field %s evidence should be preserved", f.Field)
		}
	}
	if got[0].Confidence != 0.9 || got[1].Confidence != 0.85 {
		t.Fatalf("confidence should keep original: %v %v", got[0].Confidence, got[1].Confidence)
	}
}

// TestValidateFieldsExplicitLowConfidence explicit 自评 <0.8 → 降级 inferred ≤0.6，证据保留
func TestValidateFieldsExplicitLowConfidence(t *testing.T) {
	fields := []ArchContextField{{
		Field: FieldHistoryDecision, Value: "v", Origin: OriginExplicit, Confidence: 0.7,
		Evidence: []ArchEvidence{{SourceID: "repo:CHANGELOG.md", Quote: "v1.0.0 初始版本"}},
	}}
	got := ValidateFields(fields)
	f := got[0]
	if f.Origin != OriginInferred || f.Confidence != MaxInferredConfidence {
		t.Fatalf("origin/conf = %s/%v, want inferred/%v", f.Origin, f.Confidence, MaxInferredConfidence)
	}
	if len(f.Evidence) != 1 || f.Missing {
		t.Fatalf("evidence must be preserved and field must not be Missing")
	}
}

// TestValidateFieldsInferredClamp inferred（含未知 Origin）强制截断 ≤0.6
func TestValidateFieldsInferredClamp(t *testing.T) {
	fields := []ArchContextField{
		{Field: "a", Value: "v", Origin: OriginInferred, Confidence: 0.9},
		{Field: "b", Value: "v", Origin: "hallucinated", Confidence: 0.95}, // 未知 Origin 保守按推断
		{Field: "c", Value: "v", Origin: "", Confidence: 0.4},              // 空 Origin 同上，且不放大
	}
	got := ValidateFields(fields)
	for i, want := range []float64{0.6, 0.6, 0.4} {
		if got[i].Origin != OriginInferred {
			t.Fatalf("field %d origin = %s, want inferred", i, got[i].Origin)
		}
		if got[i].Confidence != want {
			t.Fatalf("field %d confidence = %v, want %v", i, got[i].Confidence, want)
		}
	}
}

// TestValidateFieldsClampRange 置信度越界 → 夹取到 [0,1]
func TestValidateFieldsClampRange(t *testing.T) {
	fields := []ArchContextField{
		{Field: "a", Value: "v", Origin: OriginExplicit, Confidence: 1.8},
		{Field: "b", Value: "v", Origin: OriginExplicit, Confidence: -0.5},
	}
	got := ValidateFields(fields)
	if got[0].Confidence != 1 {
		t.Fatalf("confidence clamp high = %v, want 1", got[0].Confidence)
	}
	if got[1].Confidence != 0 {
		t.Fatalf("confidence clamp low = %v, want 0", got[1].Confidence)
	}
}
