// Hello 插件示例：演示服务型插件的最小实现。
//
// 构建：
//
//	go build -o hello-plugin.exe ./examples/hello-plugin
//
// 运行由主程序托管（主程序按 plugin.json 的 binary 拉起子进程并传入 --plugin-id/--plugins-dir）。
package main

import (
	"context"
	"encoding/json"

	"github.com/a508729728-maker/trace-local-ai/pkg/pluginsdk"
)

type helloPlugin struct{}

func (p *helloPlugin) ID() string             { return "hello" }
func (p *helloPlugin) Name() string           { return "Hello 示例" }
func (p *helloPlugin) Version() string        { return "0.1.0" }
func (p *helloPlugin) Description() string    { return "最小可运行的服务型插件示例" }
func (p *helloPlugin) Author() string         { return "Trace" }
func (p *helloPlugin) Category() string       { return "示例" }
func (p *helloPlugin) Dependencies() []string { return nil }

func (p *helloPlugin) Init(ctx *pluginsdk.PluginContext, config map[string]interface{}) error {
	ctx.Logger().Infof("[hello] initialized, dir=%s", ctx.GetPluginDir())
	return nil
}

func (p *helloPlugin) Start() error { return nil }
func (p *helloPlugin) Stop() error  { return nil }

func (p *helloPlugin) RegisterHooks(hm *pluginsdk.HookManager) {
	// 收到 {"text":"..."} 返回 {"echo":"..."}
	hm.RegisterHook("hello.echo", func(ctx context.Context, params []byte) ([]byte, error) {
		var req struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"echo": req.Text})
	}, 0, p.ID())
}

func main() {
	pluginsdk.SetBuiltinFactoryLookup(func(pluginID string) (func() pluginsdk.Plugin, error) {
		if pluginID == "hello" {
			return func() pluginsdk.Plugin { return &helloPlugin{} }, nil
		}
		return nil, nil
	})
	pluginsdk.RunPluginHost()
}
