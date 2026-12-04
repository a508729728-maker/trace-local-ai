package archassist

// refcheck.go 引用四步流水线（方案 §5.2，纯函数，不触 I/O 与审计）。
//
//	步 1 解析：先摘除代码块/行内代码/链接再匹配（防误伤，用例 14）；
//	步 2 剔除：非法编号删除标记（保留正文）、相邻重复编号去重、[Gn] 归一为
//	     （通用知识）（对齐用例 7：两种标注不混用）、剥离模型自写的文末参考
//	     来源列表段（最终列表以响应对象下发，正文不保留）；
//	步 3 重排：按正文首次出现顺序重编 [1..N]，范围引用展开后按编号升序渲染；
//	步 4 再渲染：还原被保护片段，输出修正正文 + 重排后来源列表 + 修改轨迹。
//
// 已撤销来源渲染 [已撤销] 属 P1（grant.go），P0 不涉及。

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// reCitation 三种引用形态（单趟扫描）：[G1] 通用知识 / [1-3] [1~3] 范围 / [2] 单编号
var reCitation = regexp.MustCompile(`\[\s*(?:([Gg]\s*\d+)|(\d+)\s*[-~]\s*(\d+)|(\d+))\s*\]`)

// RefCheckResult 流水线输出
type RefCheckResult struct {
	Text     string   // 步 4 再渲染后的正文
	CitedIDs []string // 重排后来源列表（下标 i 对应新编号 [i+1]），仅含被正文引用的来源
	Changes  []string // 修改轨迹（删除/去重/重排明细），由调用方写审计 ref_fix
}

// cite 单个引用标记的解析结果
type cite struct {
	generic bool   // [Gn] 通用知识
	gn      string // Gn 原文（去重比对用）
	nums    []int  // 展开排序后的合法旧编号（generic / 全部非法时为空）
}

// RefCheck 对回复正文执行四步流水线。
// sourceIDs 为本次注入提示词的编号资料来源（sourceIDs[i] 对应正文 [i+1]）。
func RefCheck(prose string, sourceIDs []string) RefCheckResult {
	changes := []string{}
	res := RefCheckResult{CitedIDs: []string{}}

	// ---- 步 1 解析：摘除代码块/行内代码/链接（复用 §5.2 同款保护逻辑）----
	protected, restore := protectSegments(prose)

	// ---- 步 2 剥离模型自写的文末参考来源列表段 ----
	if loc := reRefSection.FindStringIndex(protected); loc != nil {
		changes = append(changes, "剥离模型自写参考来源列表段")
		protected = strings.TrimRight(protected[:loc[0]], " \n\t")
	}

	// 新编号分配：旧编号按首次出现顺序重编 [1..N]（步 3）
	newOf := map[int]int{}
	var order []int // 首次出现的旧编号序列
	render := func(c cite) string {
		// 先为本次标记的全部旧编号分配新编号，再按新编号升序渲染
		// （§5.2 步 3：范围引用按展开后编号排序，与来源列表一一对应）
		news := make([]int, 0, len(c.nums))
		for _, n := range c.nums {
			nn, ok := newOf[n]
			if !ok {
				nn = len(order) + 1
				newOf[n] = nn
				order = append(order, n)
			}
			news = append(news, nn)
		}
		sort.Ints(news)
		var sb strings.Builder
		for _, nn := range news {
			sb.WriteByte('[')
			sb.WriteString(strconv.Itoa(nn))
			sb.WriteByte(']')
		}
		return sb.String()
	}

	// ---- 步 2+3 单趟扫描：解析 → 剔除/去重/归一 → 重编 ----
	locs := reCitation.FindAllStringSubmatchIndex(protected, -1)
	var sb strings.Builder
	last := 0
	var prev cite
	prevValid := false
	for _, loc := range locs {
		gap := protected[last:loc[0]]
		m := protected[loc[0]:loc[1]]
		c := parseCiteAt(protected, loc, len(sourceIDs))
		sb.WriteString(gap)

		switch {
		case prevValid && strings.TrimSpace(gap) == "" && sameCite(prev, c):
			// 相邻重复去重（[1][1] / [1] [1]），跨句重复属合法重复引用，保留
			changes = append(changes, "相邻重复引用去重："+m)
		case c.generic:
			sb.WriteString("（通用知识）")
			changes = append(changes, "通用知识标记归一："+m+" → （通用知识）")
		case len(c.nums) == 0:
			// 非法编号（越界/无法解析）：删标记保留正文（用例 9）
			changes = append(changes, "剔除非法编号："+m)
		default:
			sb.WriteString(render(c))
		}
		last = loc[1]
		prev, prevValid = c, true
	}
	sb.WriteString(protected[last:])

	// ---- 步 4 再渲染：还原被保护片段 ----
	res.Text = restore(sb.String())

	// 重排轨迹（仅记变化的编号；map 迭代序不稳定，排序保证审计确定性）
	var pairs []string
	for old, nn := range newOf {
		if nn != old {
			pairs = append(pairs, fmt.Sprintf("[%d]→[%d]", old, nn))
		}
	}
	if len(pairs) > 0 {
		sort.Strings(pairs)
		changes = append(changes, "引用重排："+strings.Join(pairs, " "))
	}

	// 同步重排后的来源列表 + 未引用来源剔除轨迹
	for _, old := range order {
		res.CitedIDs = append(res.CitedIDs, sourceIDs[old-1])
	}
	citedSet := map[int]bool{}
	for _, old := range order {
		citedSet[old] = true
	}
	for i := 1; i <= len(sourceIDs); i++ {
		if !citedSet[i] {
			changes = append(changes, fmt.Sprintf("来源 [%d] %s 未被正文引用，从列表剔除", i, sourceIDs[i-1]))
		}
	}
	res.Changes = changes
	return res
}

// parseCiteAt 从 FindAllStringSubmatchIndex 结果解析单个引用标记。
// maxN 为合法编号上限（= len(sourceIDs)）；越界编号剔除。
func parseCiteAt(s string, loc []int, maxN int) cite {
	if loc[2] >= 0 { // 组 1：[Gn]
		return cite{generic: true, gn: strings.TrimSpace(s[loc[2]:loc[3]])}
	}
	if loc[4] >= 0 { // 组 2/3：[a-b] 范围
		a, err1 := strconv.Atoi(s[loc[4]:loc[5]])
		b, err2 := strconv.Atoi(s[loc[6]:loc[7]])
		if err1 != nil || err2 != nil {
			return cite{}
		}
		return cite{nums: expandRange(a, b, maxN)}
	}
	// 组 4：单编号 [n]
	n, err := strconv.Atoi(s[loc[8]:loc[9]])
	if err != nil || n < 1 || n > maxN {
		return cite{}
	}
	return cite{nums: []int{n}}
}

// expandRange 范围展开为升序去重的合法编号列表（[3-1] 视同 [1-3]，用例 14）
func expandRange(a, b, maxN int) []int {
	if a > b {
		a, b = b, a
	}
	if b > maxN {
		b = maxN
	}
	var nums []int
	for n := a; n <= b; n++ {
		if n >= 1 {
			nums = append(nums, n) // 升序遍历天然有序且无重复
		}
	}
	return nums
}

// sameCite 两个标记是否指向同一引用集合（相邻去重比对用）
func sameCite(a, b cite) bool {
	if a.generic != b.generic {
		return false
	}
	if a.generic {
		return a.gn == b.gn
	}
	if len(a.nums) != len(b.nums) {
		return false
	}
	for i := range a.nums {
		if a.nums[i] != b.nums[i] {
			return false
		}
	}
	return true
}
