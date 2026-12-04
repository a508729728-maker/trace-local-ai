package utils

import "context"

// traceIDKeyType context 键类型（私有类型，避免跨包键碰撞）
type traceIDKeyType struct{}

var traceIDKey traceIDKeyType

// ContextWithTraceID 将 trace_id 注入 context，随调用链（含跨 goroutine）传递。
// trace_id 为空串时返回原 ctx（不注入空字段）。
func ContextWithTraceID(ctx context.Context, traceID string) context.Context {
	if traceID == "" {
		return ctx
	}
	return context.WithValue(ctx, traceIDKey, traceID)
}

// TraceIDFromContext 从 context 中取出 trace_id；无则返回空串。
func TraceIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id, ok := ctx.Value(traceIDKey).(string); ok {
		return id
	}
	return ""
}
