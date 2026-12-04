[English](README.md) | 简体中文

# 编写 Trace 插件

Trace 插件以**独立进程**运行：主程序启动插件可执行文件，通过 stdin/stdout 上的按行 JSON-RPC 通道与之通信。因此单个插件崩溃或卡死不会拖垮主程序。

插件分两种形态：

| 形态 | 适用场景 | 入口包 |
| --- | --- | --- |
| 服务型插件 | 以后台 hook 形式提供功能（无窗口） | `pkg/pluginsdk` |
| 应用型插件 | 独立的 Wails 窗口（参见 `cmd/nav`） | `pkg/pluginsdk/app` |

## 快速上手：一个服务型插件

模块路径：

```
github.com/a508729728-maker/trace-local-ai
```

### 1. 编写 manifest

`hello/plugin.json`：

```json
{
  "id": "hello",
  "name": "Hello",
  "version": "0.1.0",
  "description": "Minimal Trace plugin",
  "author": "you",
  "category": "Demo",
  "binary": "hello-plugin.exe"
}
```

### 2. 实现 `Plugin` 接口

```go
type helloPlugin struct{}

func (p *helloPlugin) ID() string             { return "hello" }
func (p *helloPlugin) Name() string           { return "Hello" }
func (p *helloPlugin) Version() string        { return "0.1.0" }
func (p *helloPlugin) Description() string    { return "Minimal Trace plugin" }
func (p *helloPlugin) Author() string         { return "you" }
func (p *helloPlugin) Category() string       { return "Demo" }
func (p *helloPlugin) Dependencies() []string { return nil }

func (p *helloPlugin) Init(ctx *pluginsdk.PluginContext, config map[string]interface{}) error {
	ctx.Logger().Infof("[hello] initialized, dir=%s", ctx.GetPluginDir())
	return nil
}

func (p *helloPlugin) Start() error { return nil }
func (p *helloPlugin) Stop() error  { return nil }

func (p *helloPlugin) RegisterHooks(hm *pluginsdk.HookManager) {
	hm.RegisterHook("hello.echo", func(ctx context.Context, params []byte) ([]byte, error) {
		// params 是宿主传入的原始 JSON；返回值同样为原始 JSON。
		return params, nil
	}, 0, p.ID())
}
```

### 3. 注册工厂并启动宿主

```go
func main() {
	pluginsdk.SetBuiltinFactoryLookup(func(id string) (func() pluginsdk.Plugin, error) {
		if id == "hello" {
			return func() pluginsdk.Plugin { return &helloPlugin{} }, nil
		}
		return nil, nil
	})
	pluginsdk.RunPluginHost()
}
```

`RunPluginHost` 会阻塞运行并持续响应 RPC，直到宿主关闭连接。宿主先发 `init` 再发 `start`；hook 在 `init` 注册完成后才能被触发。

### 4. 构建与安装

```powershell
go build -o hello/hello-plugin.exe ./examples/hello-plugin
```

将 manifest 与可执行文件放入主程序的插件目录；也可以把该文件夹打成 zip，通过 **插件 → 导入本地插件** 导入。

## 不写前端也能有配置界面

注册以下三个 hook，即可获得内置的 JSON-Schema 设置表单：

| 事件 | 用途 |
| --- | --- |
| `{pluginID}.config_schema` | 返回描述字段的 JSON Schema |
| `{pluginID}.get_config` | 返回当前配置值 |
| `{pluginID}.set_config` | 持久化并返回新配置 |

对应常量：`pluginsdk.HookPluginConfigSchema`、`pluginsdk.HookPluginGetConfig`、`pluginsdk.HookPluginSetConfig`。

## 日志与内存

- 插件内部使用 `ctx.Logger()`；`main` 中可用 `pluginsdk.NewLoggerWithDir(dir)`。
- 内存占用较大的插件，在 `main` 最开始用 `pluginsdk.RecommendProcessMemoryLimitMB()` 调用 `debug.SetMemoryLimit`。
- 模型/缓存路径可通过 `PluginContext` 获取（`GetPluginDir`、`GetDataDir` 等）。

## 应用型插件（Wails 窗口）

应用型插件以 `<id>-plugin.exe` 形式启动完整窗口。完整示例见 `cmd/nav`，API 见 `pkg/pluginsdk/app`：

```go
rt, err := app.NewFromArgs(os.Args, "nav")
rt.Init()
svc := app.NewHostService(rt)
// 将 svc 绑定到 Wails；退出时调用 svc.Shutdown() 与 rt.Close()。
```

## 范围声明

SDK 与参考插件（`cmd/nav`、`cmd/clipboard`、`cmd/screenshot`）以 MIT 协议开源。官方高级插件（智能工坊、笔记、全息媒体库）通过官方商城单独分发，不属于本仓库。
