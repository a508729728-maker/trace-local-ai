English | [简体中文](README.zh-CN.md)

# Writing a Trace plugin

Trace plugins run as **separate processes**. The host launches a plugin executable and talks to it over a line-based JSON-RPC channel on stdin/stdout, so a crash or hang in one plugin cannot take down the main application.

There are two plugin types:

| Type | Use case | Entry point |
| --- | --- | --- |
| Service plugin | Background features exposed as hooks (no window) | `pkg/pluginsdk` |
| App plugin | A standalone Wails window (see `cmd/nav`) | `pkg/pluginsdk/app` |

## Quick start: a service plugin

Module path:

```
github.com/a508729728-maker/trace-local-ai
```

### 1. Add a manifest

`hello/plugin.json`:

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

### 2. Implement `Plugin`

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
		// params is raw JSON from the host; return raw JSON.
		return params, nil
	}, 0, p.ID())
}
```

### 3. Register the factory and start the host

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

`RunPluginHost` blocks and serves RPC until the host closes the connection. The host sends `init` first, then `start`; hooks are triggered after `init` has registered them.

### 4. Build and install

```powershell
go build -o hello/hello-plugin.exe ./examples/hello-plugin
```

Place the manifest and executable in the host's plugins directory, or zip the folder and import it from **Plugins → Import local plugin**.

## Config UI without writing a frontend

Register these three hooks to get the built-in JSON-Schema settings form:

| Event | Purpose |
| --- | --- |
| `{pluginID}.config_schema` | Return a JSON Schema describing the fields |
| `{pluginID}.get_config` | Return the current config values |
| `{pluginID}.set_config` | Persist and return the new config |

Use the constants `pluginsdk.HookPluginConfigSchema`, `pluginsdk.HookPluginGetConfig`, `pluginsdk.HookPluginSetConfig`.

## Logging and memory

- Use `ctx.Logger()` inside the plugin, or `pluginsdk.NewLoggerWithDir(dir)` in `main`.
- For memory-heavy plugins, call `debug.SetMemoryLimit` using `pluginsdk.RecommendProcessMemoryLimitMB()` at the very start of `main`.
- Paths for models/cache are available from `PluginContext` (`GetPluginDir`, `GetDataDir`, etc.).

## App plugins (Wails window)

App plugins are full windows launched as `<id>-plugin.exe`. See `cmd/nav` for a complete example and `pkg/pluginsdk/app` for the API:

```go
rt, err := app.NewFromArgs(os.Args, "nav")
rt.Init()
svc := app.NewHostService(rt)
// Bind svc to Wails; call svc.Shutdown() and rt.Close() on shutdown.
```

## Scope

The SDK and the reference plugins (`cmd/nav`, `cmd/clipboard`, `cmd/screenshot`) are MIT-licensed. The official premium plugins (Smart Workshop, Notes, HoloMedia) are distributed separately and are not part of this repository.
