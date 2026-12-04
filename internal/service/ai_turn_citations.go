package service

import (
	"context"
	"strconv"
	"strings"
	"sync"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// turnCitations 一次提问（per-turn）的引用收集器，随 context 传递。
// FC 多轮工具循环中每轮检索只追加、不覆盖，避免共享实例字段被后轮整体覆盖；
// refs 与 confidence 由互斥锁保护，并发会话之间互不污染。
type turnCitations struct {
	mu        sync.Mutex
	refs      []model.Reference
	seen      map[string]int // 归一化 SourceFile → refs 全局下标（跨轮去重，复用旧编号）
	confSum   float64        // 按 refs 条数加权的置信度累计值
	confCount int            // 参与累计的 refs 条数
}

// turnCitationsKey context key（私有类型，避免与其它包的 key 冲突）
type turnCitationsKey struct{}

// withTurnCitations 在请求入口挂载 per-turn 引用收集器
func withTurnCitations(ctx context.Context) context.Context {
	return context.WithValue(ctx, turnCitationsKey{}, &turnCitations{})
}

// turnCitationsFrom 取出当前请求的引用收集器；未挂载时 ok=false（走实例字段兼容回退）
func turnCitationsFrom(ctx context.Context) (*turnCitations, bool) {
	if ctx == nil {
		return nil, false
	}
	t, ok := ctx.Value(turnCitationsKey{}).(*turnCitations)
	if !ok || t == nil {
		return nil, false
	}
	return t, true
}

// appendRefs 追加一轮检索结果（只增不覆盖），返回本轮 refs 的局部→全局编号映射。
// mapping[i] 为 refs[i] 的全局编号（1-based，正文/素材标注 [来源N] 对应该值）。
// 同一文件（SourceFile 忽略大小写与首尾空白；媒体复合 ID 原样参与）跨轮重复出现时
// 复用既有编号、不再追加，避免 FC 循环反复检索/读取同一文件导致编号膨胀与引用重复。
func (t *turnCitations) appendRefs(refs []model.Reference, conf float64) []int {
	if t == nil {
		return identityMapping(len(refs))
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		t.seen = make(map[string]int)
	}
	mapping := make([]int, len(refs))
	added := 0
	for i, r := range refs {
		key := strings.ToLower(strings.TrimSpace(r.SourceFile))
		if key != "" {
			if idx, ok := t.seen[key]; ok {
				mapping[i] = idx + 1 // 复用旧编号
				continue
			}
		}
		idx := len(t.refs)
		cp := r
		cp.Index = idx
		t.refs = append(t.refs, cp)
		if key != "" {
			t.seen[key] = idx
		}
		mapping[i] = idx + 1
		added++
	}
	// 仅累计有置信度的检索轮次且按本轮新增条数加权
	//（read_file 等无分来源不参与均分；全部重复命中的轮次不重复加权）
	if added > 0 && conf > 0 {
		t.confSum += conf * float64(added)
		t.confCount += added
	}
	return mapping
}

// replaceRefs 覆盖式写入（仅架构辅助模式使用：arch 引用是独立编号体系，语义不变）
func (t *turnCitations) replaceRefs(refs []model.Reference, conf float64) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.refs = make([]model.Reference, len(refs))
	copy(t.refs, refs)
	t.confSum = conf * float64(len(refs))
	t.confCount = len(refs)
}

// snapshot 返回引用列表的副本与累计平均置信度，供下发前读取（避免外部改动内部切片）
func (t *turnCitations) snapshot() ([]model.Reference, float64) {
	if t == nil {
		return nil, 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.refs) == 0 {
		return nil, 0
	}
	cp := make([]model.Reference, len(t.refs))
	copy(cp, t.refs)
	conf := 0.0
	if t.confCount > 0 {
		conf = t.confSum / float64(t.confCount)
	}
	if conf > 1.0 {
		conf = 1.0
	}
	if conf < 0 {
		conf = 0
	}
	return cp, conf
}

// submitTurnRefs 提交一轮检索结果，返回本轮 refs 的局部→全局编号映射（1-based），
// 供 remapSourceLabels 把素材文本中的 [来源N] 对齐全局编号。
// 有收集器时按 SourceFile 去重累计追加；无收集器时回退写实例字段（局部序号即全局序号）。
func (s *AIService) submitTurnRefs(ctx context.Context, refs []model.Reference, conf float64) []int {
	if t, ok := turnCitationsFrom(ctx); ok {
		mapping := t.appendRefs(refs, conf)
		s.mirrorTurnRefs(t)
		return mapping
	}
	s.lastKbReferences = refs
	s.lastKbConfidence = conf
	return identityMapping(len(refs))
}

// identityMapping 返回 1..n 的恒等映射（素材局部编号 == 全局编号）。
func identityMapping(n int) []int {
	m := make([]int, n)
	for i := range m {
		m[i] = i + 1
	}
	return m
}

// replaceTurnRefs 覆盖式提交（仅架构辅助模式）：arch 引用随正文 [N] 重排，不参与多轮累计。
func (s *AIService) replaceTurnRefs(ctx context.Context, refs []model.Reference) {
	if t, ok := turnCitationsFrom(ctx); ok {
		t.replaceRefs(refs, 0)
		s.mirrorTurnRefs(t)
		return
	}
	s.lastKbReferences = refs
	s.lastKbConfidence = 0
}

// finalTurnRefs 取本次提问的最终引用与置信度：
// 有收集器时返回累计快照；无收集器时回退实例字段（兼容旧链路）。
func (s *AIService) finalTurnRefs(ctx context.Context) ([]model.Reference, float64) {
	if t, ok := turnCitationsFrom(ctx); ok {
		return t.snapshot()
	}
	return s.lastKbReferences, s.lastKbConfidence
}

// mirrorTurnRefs 把收集器快照同步到实例字段。
// sanitizeAnswerCitations 等既有调用点仍读取 s.lastKbReferences，
// 这里保持一致（快照为累计结果，不会再出现「后轮覆盖前轮」）。
// 注意：实例字段本身无锁，仅用于兼容既有的单会话读取路径。
func (s *AIService) mirrorTurnRefs(t *turnCitations) {
	refs, conf := t.snapshot()
	s.lastKbReferences = refs
	s.lastKbConfidence = conf
}

// remapSourceLabels 把素材文本中已有的 [来源N]（N 为本轮局部 1-based 编号）
// 按 mapping 替换为全局编号，使多轮素材与 references 使用同一套全局序号：
// mapping[i] 是本轮第 i 条 ref 的全局编号（1-based）。
// 映射缺失（越界/非正值）时保留原标注，避免误伤素材内合法的自述编号。
func remapSourceLabels(text string, mapping []int) string {
	if len(mapping) == 0 || text == "" {
		return text
	}
	return sourceTagPattern.ReplaceAllStringFunc(text, func(m string) string {
		sub := sourceTagPattern.FindStringSubmatch(m)
		n, err := strconv.Atoi(sub[1])
		if err != nil || n < 1 || n > len(mapping) || mapping[n-1] <= 0 {
			return m
		}
		return "[来源" + strconv.Itoa(mapping[n-1]) + "]"
	})
}
