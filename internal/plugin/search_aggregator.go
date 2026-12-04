package plugin

// SearchAggregator（搜索聚合器）：主程序统一搜索时向所有"支持搜索"的插件并发广播，
// 与本地 FTS/向量搜索并行执行。
//
// 舱壁原则（沿用主程序-插件隔离体系）：
//   - 单插件 500ms 硬超时：插件卡死/满载时主程序直接丢弃这一路结果，绝不拖慢本地搜索；
//   - 静默降级：插件未运行、不支持搜索（RPC 错误 / HTTP 404）、返回错误一律跳过，
//     仅 debug/warn 级日志，不影响其他插件与主搜索链路；
//   - 父 ctx 取消（用户输入新词）立即放弃等待；在途 HTTP 随 ctx 中断，
//     RPC 由协议层按请求 ID 丢弃迟到响应，不会回填到新一轮结果。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

const (
	// perProviderSearchTimeout 单个插件搜索硬超时（毫秒级，本地 SQLite 查询正常 <10ms）
	perProviderSearchTimeout = 500 * time.Millisecond
	// defaultProviderLimit 单插件默认召回上限
	defaultProviderLimit = 8
	// activateStartTimeout 激活结果时等待插件冷启动 + mgmt 就绪的最长时间
	// （Wails webview 冷启动通常 1-3s，慢机器留足余量；与 waitAppMgmtPort 的 15s 对齐但略短）
	activateStartTimeout = 12 * time.Second
)

// AggregateSearch 并发查询所有运行中且支持搜索的插件（应用型走 HTTP，服务型走 RPC）。
// query 为空直接返回 nil；limit<=0 时每插件最多召回 defaultProviderLimit 条。
// 返回的条目已按 (Type, Payload) 去重；任何插件失败都不返回错误（搜索聚合永不致命）。
func (m *Manager) AggregateSearch(ctx context.Context, query string, limit int) []model.SearchItem {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	if limit <= 0 {
		limit = defaultProviderLimit
	}

	entries := m.registry.ListAll()
	// 预筛选：只对启用且运行中的插件发起调用
	type candidate struct {
		id   string
		kind string // "app" | "remote"
		app  *AppPlugin
		rp   *RemotePlugin
	}
	candidates := make([]candidate, 0, len(entries))
	for _, entry := range entries {
		if entry == nil || entry.Info == nil || !entry.Info.Enabled || entry.State != StateRunning {
			continue
		}
		switch p := entry.Plugin.(type) {
		case *AppPlugin:
			candidates = append(candidates, candidate{id: entry.Plugin.ID(), kind: "app", app: p})
		case *RemotePlugin:
			candidates = append(candidates, candidate{id: entry.Plugin.ID(), kind: "remote", rp: p})
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	var (
		mu  sync.Mutex
		all = make([]model.SearchItem, 0)
		wg  sync.WaitGroup
	)
	wg.Add(len(candidates))
	for _, c := range candidates {
		c := c
		go func() {
			defer wg.Done()
			// 每个插件独立超时 ctx，同时响应父 ctx 取消
			pctx, cancel := context.WithTimeout(ctx, perProviderSearchTimeout)
			defer cancel()

			var items []model.SearchItem
			var err error
			switch c.kind {
			case "app":
				items, err = m.searchAppPlugin(pctx, c.app, query, limit)
			case "remote":
				items, err = m.searchRemotePlugin(pctx, c.rp, query, limit)
			}
			if err != nil {
				// "不支持搜索"属预期分支（绝大多数插件不实现），debug 级即可
				if m.logger != nil {
					m.logger.Debugf("[SearchAggregator] plugin %s skipped: %v", c.id, err)
				}
				return
			}
			if len(items) == 0 {
				return
			}
			mu.Lock()
			all = append(all, items...)
			mu.Unlock()
		}()
	}

	// 等待全部完成或父 ctx 取消（各 goroutine 内部也有 500ms 上限，Wait 不会长时间挂住）
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		// 父 ctx 取消：不再等待在途插件，已回收的结果也不采用（避免回填到已过期的查询轮次）
		return nil
	}

	return dedupSearchItems(all)
}

// searchAppPlugin 通过应用型插件 mgmt HTTP 端点查询（GET /app/search）。
// 404 表示该插件不提供搜索能力，返回 nil 无错误。
func (m *Manager) searchAppPlugin(ctx context.Context, app *AppPlugin, query string, limit int) ([]model.SearchItem, error) {
	port, token, ok := app.getMgmtEndpoint()
	if !ok {
		return nil, fmt.Errorf("mgmt endpoint not ready")
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/app/search?q=%s&limit=%d",
		port, url.QueryEscape(query), limit)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("X-Auth-Token", token)
	}
	client := &http.Client{Timeout: perProviderSearchTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil // 插件不支持搜索（如剪贴板/截图）
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("app search http %d", resp.StatusCode)
	}
	var out model.PluginSearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode app search response: %w", err)
	}
	return out.Items, nil
}

// searchRemotePlugin 通过服务型插件 RPC（method="search"）查询。
// 插件未实现 SearchProvider 时宿主返回 error，按"不支持"静默跳过。
func (m *Manager) searchRemotePlugin(ctx context.Context, p *RemotePlugin, query string, limit int) ([]model.SearchItem, error) {
	p.mu.Lock()
	client := p.client
	running := p.running
	p.mu.Unlock()
	if !running || client == nil {
		return nil, fmt.Errorf("plugin not running")
	}
	// RPC 协议不携带 ctx：用 500ms 超时对齐父 ctx；父 ctx 先取消时主程序直接放弃读取，
	// 迟到响应由 RPCClient 按请求 ID 丢弃，不会误投递给其他调用。
	resp, err := client.CallWithTimeout("search", model.PluginSearchRequest{
		Query: query,
		Limit: limit,
	}, perProviderSearchTimeout)
	if err != nil {
		return nil, err
	}
	// ctx 已取消（用户连续输入）则不解析不回填
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var out model.PluginSearchResponse
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return nil, fmt.Errorf("decode rpc search response: %w", err)
	}
	return out.Items, nil
}

// dedupSearchItems 按 (Type, 规范化 Payload) 去重，保留首次出现条目。
// URL 一律小写比较（https://Taobao.com 与 https://taobao.com 视为同一站点）。
func dedupSearchItems(items []model.SearchItem) []model.SearchItem {
	if len(items) <= 1 {
		return items
	}
	seen := make(map[string]struct{}, len(items))
	out := items[:0:0]
	for _, it := range items {
		key := string(it.Type) + "|"
		if it.Type == model.ItemTypeURL {
			key += strings.ToLower(strings.TrimSpace(it.Payload))
		} else {
			key += it.Payload
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, it)
	}
	return out
}

// ActivateAppItem 激活应用型插件的一条聚合搜索结果（如打开某篇笔记）。
// 完整链路：必要时冷启动插件窗口 → 等 mgmt 端口就绪 → POST /app/open-item，
// 宿主唤起窗口（含常驻隐藏态）并把定位请求经 app:open-item 事件转发插件前端；
// 冷启动竞态由宿主侧 pending 缓存 + 前端启动拉取兜底。
//
// 人工优先：即使用户此前关闭/插件异常，也始终保留"点击结果重新唤起"入口，
// 不因状态机判定而阻断操作（启动失败时返回明确错误，由前端提示重试）。
func (m *Manager) ActivateAppItem(pluginID, itemType, payload string) error {
	pluginID = m.resolvePluginID(strings.TrimSpace(pluginID))
	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return m.errNotInstalled(pluginID)
	}
	app, ok := entry.Plugin.(*AppPlugin)
	if !ok {
		return pkgerrors.NewUserFacing(fmt.Errorf("该插件不支持在统一搜索中打开条目"))
	}
	payload = strings.TrimSpace(payload)
	if payload == "" {
		return pkgerrors.NewUserFacing(fmt.Errorf("条目标识为空，无法打开"))
	}

	// 未运行则冷启动（LaunchAppPlugin 对已运行实例等价于唤起显示）
	if _, _, ready := app.getMgmtEndpoint(); !ready {
		if err := m.LaunchAppPlugin(pluginID); err != nil {
			return err
		}
	} else {
		_ = m.appMgmtCall(app, "/app/show")
	}

	port, token, err := m.waitAppEndpointForActivate(app)
	if err != nil {
		return err
	}
	return m.postAppOpenItem(port, token, itemType, payload)
}

// waitAppEndpointForActivate 轮询等待 mgmt 端点就绪（冷启动 webview 场景）。
// 轮询间隔 200ms，上限 activateStartTimeout；端点字段由 waitAppMgmtPort 探测通过后写入。
func (m *Manager) waitAppEndpointForActivate(app *AppPlugin) (int, string, error) {
	deadline := time.Now().Add(activateStartTimeout)
	for {
		if port, token, ok := app.getMgmtEndpoint(); ok && probeAppMgmt(port, token) {
			return port, token, nil
		}
		if !time.Now().Before(deadline) {
			return 0, "", pkgerrors.NewUserFacing(fmt.Errorf("插件启动超时，请稍后重试或从插件管理手动打开"))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// postAppOpenItem 下发定位请求（POST /app/open-item，3s 超时）
func (m *Manager) postAppOpenItem(port int, token, itemType, payload string) error {
	body, err := json.Marshal(map[string]string{
		"type":    itemType,
		"payload": payload,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost,
		fmt.Sprintf("http://127.0.0.1:%d/app/open-item", port), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Auth-Token", token)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		m.logger.Warnf("[Plugin] connect plugin window failed (port %d): %v", port, err)
		return pkgerrors.NewUserFacing(fmt.Errorf("无法连接插件窗口，请确认插件已启动"))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return pkgerrors.NewUserFacing(fmt.Errorf("插件拒绝打开请求（HTTP %d）", resp.StatusCode))
	}
	return nil
}
