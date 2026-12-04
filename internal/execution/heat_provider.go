package execution

// heat_provider.go 搜索排序的热度提供者（阶段三，方案 v1.2 §2.6）。
//
// 定位：只解决"同覆盖度/同权重下的平手裁决"，不改 FTS5 存储、不拆库，
// 也不指望它降低普通搜索的 100+ms——MATCH 遍历与重排序耗时不变。
// 放在 execution 包而非 service：执行层只依赖接口，不反向依赖 service/repository。

// HeatRankBoost 热度加权系数 α：heatBoost = 1 + α × normalizedHeat（方案 §2.6 固定 0.3）。
const HeatRankBoost = 0.3

// HeatProvider 提供候选集的热度归一化分值。
type HeatProvider interface {
	// HeatScores 返回 path → 归一化热度（0~1]。
	// 仅返回候选集中热门前 20%（分位由热度配置决定）的路径；返回 nil/空表示
	// 热度关闭、无命中或不可用，调用方应退化为纯权重排序。
	HeatScores(paths []string) map[string]float64
}
