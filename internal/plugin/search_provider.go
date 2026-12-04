package plugin

// 聚合搜索（Search Aggregator）契约：
// 主程序向所有"支持搜索"的插件广播 search 请求，与本地 FTS/向量搜索并发执行，
// 把文件/网址/笔记等结果合并为统一入口（对标 Raycast / uTools）。
//
// 设计原则（与舱壁隔离/熔断体系一致）：
//   - 能力可选：插件不实现本接口时，host 对 search 方法返回明确错误，主程序直接跳过，
//     不影响插件既有生命周期与其他 RPC；
//   - 快速返回：实现方只做本地数据匹配（SQLite/内存），禁止发起网络请求，
//     主程序侧统一 500ms 超时，超时结果丢弃，绝不拖慢本地文件搜索；
//   - 取消友好：ctx 取消代表用户已输入新关键词，实现方应立即放弃本次查询。

import (
	"context"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// SearchProvider 可选插件接口：插件实现后即声明"我能被主程序统一搜索聚合"。
// 服务型插件（RemotePlugin 宿主）实现本接口后，主程序经 RPC method="search" 调用。
type SearchProvider interface {
	// SearchItems 按关键词召回本插件数据。
	// query 为已 trim 的非空关键词；limit 为主程序建议的最大条数（<=0 时实现方自定）。
	// 返回的每个 SearchItem 必须填 Type/Title/Action/Payload，Provider 字段由主程序统一填充。
	SearchItems(ctx context.Context, query string, limit int) ([]model.SearchItem, error)
}
