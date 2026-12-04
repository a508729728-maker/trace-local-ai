# Trace

> **Trace your local files with AI.**

Trace is a local-first file management and search tool for Windows, built with **Go + Wails** and **Vue 3**. It indexes your files locally, keeps the index up to date, and lets you search, browse, and ask questions about your own data without uploading it by default.

![Trace](img/logo.png)

## Why Trace

- **Local-first**: the index, metadata, and settings stay on your machine.
- **Fast search**: indexed search over large file collections, with incremental updates.
- **Live monitoring**: file changes are detected and reflected in the index automatically.
- **AI-assisted reading**: connect an OpenAI-compatible endpoint or a local model to ask questions about your files.
- **Plugin system**: features are isolated in separate plugin processes, so a plugin crash does not take down the host.
- **Extensible UI**: Vue 3 frontend, theme support, and a plugin marketplace client.

## Platform

Trace currently targets **Windows 10/11 (x64)**. The UI uses WebView2, which is included in modern Windows versions and can also be installed separately.

The project is **Chinese-first**: the default models and some content are optimized for Chinese, and the English UI is machine-translated. Corrections and PRs are welcome.

## Download

Prebuilt portable builds are published in [GitHub Releases](https://github.com/a508729728-maker/trace-local-ai/releases). Download the latest Windows zip, extract it, and run `Trace.exe`.

> The portable build contains the main application only. It does not bundle the reference plugins in `cmd/` or the official advanced plugins (Smart Workshop, Notes, HoloMedia). Build the reference plugins from source, and get the advanced plugins from the official plugin marketplace.

## Build from source

### Prerequisites

- Windows 10/11
- Go 1.26+
- Node.js 18+
- Wails v2 CLI
- WebView2 Runtime

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@latest
```

### Build

```powershell
git clone https://github.com/a508729728-maker/trace-local-ai.git
cd trace-local-ai

# Build the frontend first: main.go embeds frontend/dist
cd frontend
npm install
npm run build
cd ..

# Build the desktop app
wails build -clean
```

The output is written to `build/bin/`. If you prefer plain Go builds, make sure `frontend/dist` exists first, then run:

```powershell
go build -o Trace.exe .
```

### Run tests

```powershell
go test ./...
cd frontend
npm test
```

## AI configuration

Trace works without any cloud account. To use AI features, configure an OpenAI-compatible endpoint in **Settings → AI**, or point it at a local inference server. API keys are stored locally.

The bundled default models are Chinese-oriented. You can replace them with your own embedding/OCR models in the settings or import a local model directory.

## Architecture

```text
+--------------------------------------------------+
|                    Trace host                    |
|  Vue 3 UI  <->  Wails (WebView2)                 |
|  Go kernel: file index / search / AI / plugins   |
+------------------------+-------------------------+
                         | JSON-RPC over stdin/stdout
        +----------------+----------------+----------------+
        v                v                v                v
   nav-plugin      clipboard-plugin  screenshot-plugin  third-party
   (own window)    (service)         (service)          plugins
```

## Plugins

Trace uses a multi-process plugin model:

- Each plugin is a separate executable launched by the host.
- Plugins communicate with the host over a local RPC channel.
- A crashing or hanging plugin is isolated from the main application.

`cmd/nav` is a reference app-type plugin included in this repository. It is intentionally small and shows how a plugin is structured.

### Plugin SDK

A Go SDK for third-party plugins is included:

- `pkg/pluginsdk` — service-type plugins (hook-based, no window).
- `pkg/pluginsdk/app` — app-type plugins (standalone Wails window).
- `examples/hello-plugin` — a minimal, buildable Hello World plugin.

See [examples/hello-plugin/README.md](examples/hello-plugin/README.md) for a one-page guide (also available in [简体中文](examples/hello-plugin/README.zh-CN.md)).

### Open-core notice

This repository contains the **open-source core** of Trace. The official advanced plugins — **Smart Workshop**, **Notes**, and **HoloMedia** — are distributed separately through the official marketplace and are **not** part of this repository or its MIT license. The plugin SDK is public; premium plugin implementations are not.

## Privacy

- Trace is local-first. File contents and the search index are not uploaded by default.
- If you configure a remote AI endpoint, the content you send to that endpoint is governed by that provider's policy.
- Marketplace, update, and anonymous usage checks may contact the official server. Device identifiers are hashed; they are not used to read your files.

## Status and limitations

- Windows-only at the moment.
- English UI is machine-translated and may contain awkward wording.
- Default models are Chinese-first; English search quality depends on the model you configure.
- The plugin SDK is new; the plugin protocol may still evolve between minor releases.

## Contributing

Issues and pull requests are welcome. Please keep changes focused and run `go build ./...` and `go test ./...` before opening a PR. For UI translation fixes, include a screenshot when possible.

## License and trademarks

The source code is licensed under the **MIT License**. See [LICENSE](LICENSE).

The names **Trace** and **合橱瑰・寻迹**, and their logos, are trademarks of the project owner. The MIT license grants rights to the code only; it does not grant permission to use the project name or branding. Forks and derivative distributions must use a different name and remove the official logos.

Third-party components and their licenses are listed in [NOTICE](NOTICE).

## Links

- GitHub: https://github.com/a508729728-maker/trace-local-ai
- Gitee (Chinese edition): https://gitee.com/hechugui/hechugui
- Blog: https://www.hechugui.top
