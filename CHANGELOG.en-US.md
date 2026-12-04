# Trace — Changelog (English)

All notable changes to this project will be documented in this file.

> **Naming**: this project is distributed internationally as **Trace** (Chinese edition: 合橱瑰・寻迹).
> Slogan: *Trace your local files with AI.*
> Historical build artifacts below keep their original `hechugui-xunji` filenames for traceability.

> Notes plugin changelog has moved to [cmd/notes/CHANGELOG.en-US.md](cmd/notes/CHANGELOG.en-US.md).
>
> Plugin changelogs live in their own plugin directories; main-app entries only keep a one-line version registration under "Dependencies": [vector](internal/plugin/impl/vector/CHANGELOG.md), [holomedia](internal/plugin/impl/holomedia/CHANGELOG.md).

## [v0.11.2] - 2026-11-14

> Maintainability refactor wrap-up (NEST-002 + SOLID-002/003 + DUP-002): the AI main loop is decomposed, FC status events are collapsed, the plugin manager interface is split by purpose, and the plugin ID is centralized in a constant; vector-plugin-side extension registry, mode registry and write consolidation are recorded in the plugin changelog

### 🔧 Refactor

- **322-line AI main loop (NEST-002)** ([ai_service.go](internal/service/ai_service.go)): `chatViaPluginHTTP` keeps orchestration only; extracted `normalizeToolCalls` (FC protocol patching) and `confirmAndExecute` (confirm + execute + feed back), flattening four nesting levels with guard clauses
- **10 duplicated FC status events (DUP-002)** ([ai_service.go](internal/service/ai_service.go) + [ai_stream.go](internal/service/ai_stream.go)): collapsed into `statusEvent(step, msg, round, start)` with identical field semantics
- **68-line mixed `PluginManagerPort` (SOLID-002)** ([contracts.go](internal/plugin/contracts.go)): split into `LifecyclePort`/`QueryPort`/`MarketplacePort`/`AppPluginPort` with compile-time assertions; the original interface remains their composition, and consumers such as `IndexService`, `WikiSinkService`, `StatusNoticeService`, `LogUploadService` now depend only on what they use
- **Hard-coded plugin ID (SOLID-003)** ([contracts.go](internal/plugin/contracts.go) + [ai_service.go](internal/service/ai_service.go)): added `plugin.PluginIDVector` and replaced literals; introduced a `chatTransport` adapter so business code no longer spells the plugin ID or transport method names

### ✅ Verification

- `go build ./...` and `go vet` over plugin/service/kernel/app pass
- `go test ./internal/service/ ./internal/plugin/ -count=1` all ok
- Repo-wide `grep '"vector"' --include=*.go` now only hits the constant definition and non-plugin-ID uses (column names/paths/error text)

### 📦 Dependencies

- Vector plugin v0.3.61: document extension registry (incl. the `doc_refresh` fix), mode registry, atomic writes and dropped accounting (see plugin changelog)

## [v0.11.1] - 2026-11-14

> Vector plugin health-server cohesion refactor (NEST-001 + DUP-001): the health server is split into 8 handlers and JSON response boilerplate is collapsed; external behavior unchanged. Details in the plugin changelog

### 📦 Dependencies

- Vector plugin v0.3.60: health server split into 8 handlers and JSON response boilerplate collapsed (NEST-001 / DUP-001)

## [v0.11.0] - 2026-11-14

> Both deferred items closed: a production-only CSP is injected at build time (`script-src 'self'`, smoke-tested in a browser with no white screen), and audit entries now carry old/new snapshots (size + content hash, redacted and truncated)

### 🔐 Security

- **No CSP in the renderer (SEC-009)** ([vite.config.js](frontend/vite.config.js)): a build-only `inject-csp` plugin adds `Content-Security-Policy` to `dist/index.html` — `script-src 'self'` (the bundle contains no `eval`/`new Function`; Wails `runtime.js`/`ipc.js` are same-origin), `object-src 'none'`, `base-uri 'self'`. `style-src` keeps `'unsafe-inline'` (inline first-paint styles and Vue runtime styles); `connect-src` allows http/https/ws because AI provider BaseURLs and plugin ports are dynamic. Dev is left untouched so Vite HMR keeps working

### 🐛 Fixes

- **Audit entries had no old/new snapshot (BIZ-010 remainder)** ([audit.go](internal/audit/audit.go) + [ai_security.go](internal/service/ai_security.go) + [ai_tool_exec.go](internal/service/ai_tool_exec.go)): `Entry` gains `old`/`new` summary fields, redacted and truncated to 256 runes before writing; `create_file` logs `absent → size+sha256`, and `delete_file` (previously not audited at all) snapshots `size+sha256` before removal — overwrite/delete changes are now traceable without storing file contents

### ✅ Verification

- `npm run build` passes and `dist/index.html` carries the CSP meta
- Static server + browser smoke: zero CSP violations (no blocked scripts), bundle returns 200, `#app` renders `<div class="app-container">`
- `go build ./...` and `go vet ./internal/audit/ ./internal/service/` pass
- `go test ./internal/audit/ ./internal/service/ -count=1` passes (new redaction/truncation cases)

## [v0.10.9] - 2026-11-14

> Audit hardening (low-cost subset of BIZ-010): audit logs are split per local date and write failures are reported (rate-limited) to the main logger instead of being swallowed; old/new snapshots and rename-based rotation remain deferred

### 🐛 Fixes

- **Audit write failures were swallowed** ([audit.go](internal/audit/audit.go) + [init.go](internal/kernel/init.go)): any mkdir/open/write error returned silently. Failures now go through a `SetErrorHandler` callback wired to the main logger (Warn, `[Audit]` prefix), rate-limited to one report per 60s with suppressed-count merging; without a handler they stay silent but are counted internally, so auditing never blocks business (BIZ-010)
- **Single audit file grew unbounded** ([audit.go](internal/audit/audit.go)): the fixed `skill_audit.jsonl` is replaced by per-local-date `audit-YYYYMMDD.jsonl`, switching automatically at midnight without rename (rename fails on Windows while another process holds the handle under O_APPEND); the legacy `skill_audit.jsonl` is left untouched (BIZ-010)

### ⏸ Still deferred

- **Audit old/new snapshots**: requires extending the `Entry` contract across all callers; scheduled separately
- **CSP for the renderer (SEC-009)**: build-time injection plus GUI smoke test; a wrong policy blanks the app

### ✅ Verification

- `go build ./...` and `go vet ./internal/audit/ ./internal/kernel/` pass
- `go test ./internal/audit/ ./internal/data/ ./internal/service/ -count=1` passes (new audit cases: per-date files, rate-limited failure reporting, silent counting without a handler, 50 concurrent appends stay intact)

## [v0.10.8] - 2026-11-14

> Audit wrap-up (batch 2, 10 items): plugin install/uninstall share one lifecycle lock, index timeout and external-URL policy tightened, update apply uses the absolute PowerShell path; CSP and audit-log enhancements deferred after evaluation

### 🐛 Fixes

- **Store install could escape the plugins directory** ([marketplace_install.go](internal/plugin/marketplace_install.go)): `pluginID` was joined into the plugins path unchecked. `validatePluginID` now runs before any download/write, so `../evil` is rejected (SEC-005)
- **Local import/uninstall raced with store install** ([local_import.go](internal/plugin/local_import.go) + [store.go](internal/plugin/store.go)): both now share `installMu`; the in-lock cleanup path calls `uninstallPluginLocked` to avoid self-deadlock (BIZ-005)
- **Resource monitoring never restarted after Stop** ([resource_manager.go](internal/utils/resource_manager.go) + [resource_monitor.go](internal/utils/resource_monitor.go)): `Stop` closed `stopCh` while `started` stayed true, so the next index run silently lost sampling. Restart now recreates the channel with a `startMu + started` guard (BIZ-006)
- **Unbounded index timeout** ([index_service.go](internal/service/index_service.go)): negative values cancelled indexing instantly. Normalised to 0→3600, negatives→1, cap 3600 (BIZ-011)

### 🔐 Security

- **PowerShell resolved via PATH during update apply** ([update_service.go](internal/app/update_service.go)): now uses the absolute `%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe` (SEC-007)
- **No scheme allow-list when opening external URLs** ([safeurl.go](internal/utils/safeurl.go) + [search_service.go](internal/service/search_service.go) + [plugin_store_service.go](internal/app/plugin_store_service.go)): only http/https with a host, rejecting `file://`, `javascript:`, `mailto:` and userinfo tricks (SEC-008)

### ⏸ Deferred

- **CSP for the renderer (SEC-009)**: must be injected at build time and smoke-tested against Wails runtime/Vite HMR; a wrong policy blanks the app
- **Audit log snapshots/rotation (BIZ-010)**: requires extending the `Entry` contract and multi-process-safe rotation; scheduled separately

### 📦 Dependencies

- vector: v0.3.59 (rollback `started` on failed Start)
- notes: v0.8.14 (constant-time token, rev-write warning, WAL for history.db)

### ✅ Verification

- `go build ./...` and `go vet` on the touched packages pass
- `go test ./internal/utils/ ./internal/service/ ./internal/plugin/ ./internal/app/ ./internal/pickup/ -count=1` passes (new cases for SEC-005/007/008/010, BIZ-005/006/011; stale "unsigned allowed" assertions from SEC-001 updated)

## [v0.10.0] - 2026-11-12

> Error presentation and copy governance: self-check failures no longer surface the provider's raw response (full JSON) in the UI — they become an error code plus one readable sentence; the browser-native alert and the "light mode confirmation" modal are removed; light-mode copy shrinks to "no download · lower accuracy" (requires vector plugin v0.3.52)

### 🐛 Fixes

- **LLM self-check failure dumped raw provider JSON into the UI** ([setup.go](internal/plugin/impl/vector/service/assistant/setup.go) + [hook_settings.go](internal/plugin/impl/vector/hook_settings.go) + [mapper.go](internal/errors/mapper.go) + [useVectorChat.ts](frontend/src/composables/useVectorChat.ts)): `Health.Message` used to carry `primary.LastError` verbatim (e.g. `api error (status 404): {"error":{"code":"ModelNotOpen",...}}`) and the frontend concatenated it into `window.alert`, so users saw the whole upstream payload under a "wails.localhost says" title. Fix: failures are classified through `MapToCode` first (model not activated 20707 / model not found 20708 / auth failed 20704 / insufficient balance 20702 / rate limited 20703) and the UI only shows the readable message for that code; `llm_health` gains an `error_code` field (the top-level `code` still reports the call result); the raw response is logged only. Since the plugin-side error chain is flattened to text, `mapper.go` adds Chinese/English keyword fallbacks
- **Native alert dialog** ([useVectorChat.ts](frontend/src/composables/useVectorChat.ts) + [ChatPanel.vue](frontend/src/components/vector/ChatPanel.vue)): removed `window.alert` and the "show once" state; a failed self-check now renders one inline banner in the chat page — "LLM self-check failed, AI chat is unavailable. Check your network and API Key." — with the specific reason kept in the title attribute only
- **"Light mode" modal wrongly shown in local mode** ([vector.vue](frontend/src/components/plugins/vector.vue)): the trigger relied on the frontend-local `currentTextMode` (default `light`), so it fired before plugin status arrived; and since the previous release deleted the copy, the dialog rendered raw keys such as `vector.lightModeAckTitle`. Fix: the whole confirmation modal is deleted (state, check/confirm/dismiss functions, template, `AckLightMode` call)
- **Chat failures passed upstream text through** ([hook_chat.go](internal/plugin/impl/vector/hook_chat.go)): the insufficient-balance branch now returns a readable message and logs the original text only
- **Copy simplification** ([vector.json](frontend/src/i18n/locales/zh-CN/vector.json)): light-mode description "zero resource usage · instant · medium accuracy" → "no download · lower accuracy", selection hint shortened to one sentence; the trailing "other features are unaffected" note is removed; unreferenced i18n keys (`lightModeAck*`, `featureZeroResource`) are cleaned up in both languages

### 🧩 Versioning

- **Version corrected to v0.10.0** ([VERSION](VERSION) / [wails.json](wails.json) / [kernel.go](internal/kernel/kernel.go)): this batch contains the accumulated v0.9.60–v0.9.62 bug fixes, so per rule 11.4 ("multiple accumulated bug fixes → MINOR+1") the MINOR is bumped; v0.9.62 was never packaged or released and is merged into v0.10.0
- **New test-build version identifier rule (11.9)** ([API layering doc](docs/知识库/通用/API接口分层文档_v1.0.md) + [build-test.ps1](scripts/build-test.ps1)): test builds use the SemVer pre-release form `vX.Y.Z-test.N`, where N auto-increments per base version; the identifier is injected into the binary via `-ldflags -X hechugui-xunji/internal/kernel.AppVersion=...` and never written back to VERSION (`kernel.AppVersion` becomes `var` instead of `const`); artifacts are named `hechugui-xunji-vX.Y.Z-test.N-portable.zip` and land only in `release-test/`

### 📦 Dependencies

- vector: v0.3.52 (zero-sample tuner lock guard, startup reuse of the EG2 instance, error-code-based self-check)

### ✅ Verification

- `go test ./internal/errors ./internal/plugin/impl/vector/... -count=1` all green; `-run "TestInferTunerLockSkippedWithoutSamples|TestEnsureMultimodalEmbedderReady"` pass
- `npm run build` pass; manual: no modal when opening the plugin in local mode; a failed self-check shows one readable sentence with no raw JSON and no raw i18n keys

## [v0.9.61] - 2026-11-12

> Plugin start/self-heal correction: read-only management events no longer trigger "auto start → start failure → circuit breaker"; a missing model degrades instead of failing (requires vector plugin v0.3.51), so the config page and model download entry are no longer blocked by the error state

### 🐛 Fixes

- **"Start failures" and background recovery logged although nobody pressed "Start"** ([manager_hooks.go](internal/plugin/manager_hooks.go) + [manager_hook_recovery.go](internal/plugin/manager_hook_recovery.go)): read-only management events such as `vector.get_status` / `vector.chunk_params_info` went through HookRecovery, so a `loaded` state was treated as a fault and `StartLoadedPlugin` was invoked; with a missing local model, Start refused → state error → recovery fired again → failures counted toward the circuit breaker. Fix: management/read-only events pass straight through while the subprocess is alive (RPC reachable) — no self-heal, no cooldown/error-state interception; only an unreachable process goes back to fault handling. Read-only polling no longer starts an unstarted plugin, and the error state still allows status queries and model download/import for self-rescue
- **Stopped-state message** ([manager_circuit_breaker.go](internal/plugin/manager_circuit_breaker.go)): `notAliveMessage` gains a `StateStopped` branch — after a manual stop it says "Plugin stopped, click Start" instead of "process not responding / heartbeat timeout"
- **Missing-model start failure chain** relies on vector v0.3.51 (Start degrades; a missing model no longer raises the error state)

### ✅ Verification

- `go build ./...` green; `go test ./internal/plugin/ -run "TestManualStop|TestQuickCheck|TestHookRecovery|TestCircuit|TestManagement"` pass
- Manual: removing local models then starting produces no error/circuit-breaker logs; config queries and model download work; management events after a stop return an explicit "please start" message

## [v0.9.60] - 2026-11-12

> Plugin lifecycle notice de-noising: a freshly installed plugin no longer shows "recovering in the background" on first screen; an unstarted plugin hints "click Start" once; a failed mode switch no longer stacks a second equivalent warning; EG2/CLIP downloads drop the duplicate confirmation dialog (the page already shows the size estimate)

### 🐛 Fixes

- **Freshly installed plugin wrongly reports "vector plugin not ready, recovering in the background"** ([useVectorModelStatus.ts](frontend/src/composables/vector/useVectorModelStatus.ts) + [useVectorPluginControl.ts](frontend/src/composables/vector/useVectorPluginControl.ts)): `loaded` (installed, awaiting start) and `unloaded` previously fell into the else branch and were treated as faults, contradicting the "click Start" hint below. Fix: branch by manager state — `stopped` → stopped hint, `loaded/unloaded` → "plugin not started: click Start", and only `running/error` (was running and lost connection / breaker open) emits the "recovering" banner
- **Duplicate mode-switch failure notices** ([useVectorModeSwitch.ts](frontend/src/composables/vector/useVectorModeSwitch.ts)): when auto-recovery has not resolved it, the global banner already provides the single instruction, so the module-level "plugin communication not ready" permanent warning is no longer appended; it only appears as a fallback when there is no global notice
- **EG2/CLIP download confirmation duplicated the size estimate** ([useVectorModelStatus.ts](frontend/src/composables/vector/useVectorModelStatus.ts)): removed `window.confirm` — the persistent size estimate and usage description on the page are the confirmation, and clicking "Download model" counts as explicit consent; the backend `confirm=true` contract is unchanged
- **EG2 download deadlock** relies on vector v0.3.50 (off state allows pre-download after confirmation)

### ✅ Verification

- `vite build` pass; `go build ./...` green
- Manual: open the plugin right after install (loaded) → only one "plugin not started" info; after starting, ready clears it; clicking download goes straight to progress with no second dialog

## [v0.9.59] - 2026-11-12

> Foreground indexing at full speed: first scan / manual rebuild skip rhythm throttling (measured ceiling 295K files/s, 35x headroom over the historical 8.3K files/s baseline), while memory-redline hard protection is preserved for every task — the global governor introduced in v0.9.51 had slowed foreground indexing 166x (50 files/s)

### 🐛 Fixes

- **Foreground indexing throttled 166x by the resource governor** ([model.go](internal/model/model.go) + [index_service.go](internal/service/index_service.go) + [app/index_service.go](internal/app/index_service.go) + [test_mode.go](test_mode.go) + [governor.go](internal/sysload/governor.go) + [gear.go](internal/sysload/gear.go)): since v0.9.51, onRecord force-sleeps every 20 files (hard-coded eco=800ms / normal=200ms, tuning disabled), and the gear rule "app in foreground → Eco" pinned first-run indexing — which the user actively watches — to the slowest gear: ~165K files took ~55 minutes. Three fixes:
  1. **Foreground/background split**: `IndexRequest` gains `Foreground bool` (omitempty, zero impact on legacy callers); a unified `throttleGate` rule — `WaitIfPaused` (disk/battery redline, manual pause) is hard protection every task must obey, while rhythm throttling (`Throttle`) applies to background tasks only; the four frontend-bound / ForceRebuild / AutoRebuildIndex / test-mode entry points set it automatically — zero frontend changes, no UI switch
  2. **SetPaused public wrapper**: the Machine interface always had manual-pause capability but Governor never exposed it (dead feature); added `SetPaused(paused bool)`
  3. **Resume deadlock defect**: pausing before sampling started then resuming skipped re-evaluation when lastSnap was invalid, leaving the gear stuck in Paused and blocking all tasks forever — now falls back to a conservative gear via a zero-value snapshot

### ✅ Verification

- Added 3 throttle-gate regression tests in [index_service_test.go](internal/service/index_service_test.go) (nil no-op / foreground skips rhythm sleep while background keeps it / paused-state hard protection applies to foreground and releases after resume) — all green
- Speed probe (same machine, same pipeline): foreground 295,390 files/s vs background 100 files/s (20 files ÷ 200ms matches the throttle formula exactly) — 2900x faster
- `go build ./...` green; `go test ./internal/sysload/` fully PASS (incl. existing SetPaused lifecycle tests)

## [v0.9.58] - 2026-11-12

> Manual-stop persistence wrap-up: the ManualStop flag is now persisted (a user-intent channel independent of Enabled) — after an app restart, plugins the user explicitly stopped are no longer auto-restarted; only "Start / Enable" clears it. Companion plugin-side hardening: see vector v0.3.49

### 🐛 Fixes

- **Manual stop lost across restarts** ([app_config.go](internal/config/app_config.go) + [config.go](internal/plugin/config.go) + [manager_manual_stop.go](internal/plugin/manager_manual_stop.go) + [manager_startup.go](internal/plugin/manager_startup.go) + [manager_lifecycle.go](internal/plugin/manager_lifecycle.go)): the v0.9.57 UserManualStopped flag was in-memory only and vanished on restart — after a restart Patrol/HookRecovery would re-launch plugins the user explicitly stopped, violating the highest priority of human operation. Three-point wrap-up:
  1. **Persistence layer**: `PluginEntry` gains `ManualStop *bool` (`nil` compatible with historical data), fully independent from Enabled — Enabled means "the plugin is available", ManualStop means "the user explicitly asked it to stop" (highest priority); StopPluginByUser / StartPluginByUser sync the persistence layer (save failures Warn, never silent)
  2. **Startup restore**: the auto-launch decisions in registerConfiguredPlugin (both builtin and generic branches) go through `restorePersistedManualStop` first — when the persisted flag is true, loadAndStartPlugin is skipped and the in-memory flag is restored so the existing checks on all four self-heal paths (Patrol / HookRecovery / watchdog / crash recovery) take effect with zero changes; logs Info "startup skipped: user manual stop persisted" on restore
  3. **Clearing entry points converged to three**: StartPluginByUser (user start) / EnablePlugin (user enable) / DisablePlugin (disable semantics already imply "not running", preventing a stale flag from permanently silencing future crash self-heal)

### ✅ Verification

- New persistence gate tests in [manager_manual_stop_test.go](internal/plugin/manager_manual_stop_test.go), +2 cases (persist round-trip: Stop→true / Start→false; startup-restore blocking: persisted true → restore returns true and the in-memory flag is set) all green
- Full: `go build ./...` green, `go vet` pass, `go test -race -count=1 ./internal/plugin/...` all 17 packages ok (plugin 95s / vector 270s / index 194s / extract 38s), no FAIL

### Dependencies

- vector: [v0.3.48 → v0.3.49](internal/plugin/impl/vector/CHANGELOG.md) (workerRegistry one-way gate eliminates the late-Add panic hazard + media-pipeline sub-batch-granularity instant stop + hook registration guard tests for all 81 events)

## [v0.9.57] - 2026-11-12

> State machine refactor: user manual stop (Manual Stop) and abnormal crash (Crashed) are now fully separated — after a manual stop, Patrol watchdogs and HookRecovery disaster recovery stay silent and never auto-restart; only the user clicking "Start" again clears the flag

### 🐛 Fixes

- **Root fix for manually stopped plugins being auto-restarted** ([registry.go](internal/plugin/registry.go) + new [manager_manual_stop.go](internal/plugin/manager_manual_stop.go) + [manager_hook_recovery.go](internal/plugin/manager_hook_recovery.go) + [patrol.go](internal/plugin/patrol.go) + [manager_circuit_breaker.go](internal/plugin/manager_circuit_breaker.go) + [manager_lifecycle.go](internal/plugin/manager_lifecycle.go)): logs from 2026-11-11 proved that after the user manually stopped vector, frontend polling (get_status/llm_health/download_eg2_model/index_status) kept triggering the HookRecovery gateway for 3 minutes (23:50:46–23:53:03) and repeatedly pulled the plugin back up (needsHookRecovery returned true unconditionally for StateLoaded), accompanied by 40 circuit-breaker warnings per 30s. Refactored per spec:
  1. **Strict state separation**: new `StateStopped` independent state, fully isolated from `StateError` (crashed); only StopPluginByUser (the user-stop entry) can enter it
  2. **Manual-stop flag**: frontend "Stop" → StopPluginByUser sets the `UserManualStopped` flag (only for running/stopped pre-states, never polluting loaded/error internal pipeline semantics)
  3. **Watchdog & disaster-recovery silence**: all five auto-restart entry points force-check the flag — needsHookRecovery (flag + state double check), runPatrolCycle (skip all probes and self-heal when StateStopped or flag is hit), tryHandlePluginFailure/handlePluginFailure (double), handlePluginCrashExit + runCrashRestart (entry + backoff-loop double guard); when the flag is true, everything stays silent — no auto retry/reconnect/restart
  4. **Cleared only by user start**: StartPluginByUser / EnablePlugin (user enable = start intent) / DisablePlugin (prevent a stale flag from permanently silencing future crash self-heal); crash-state (StateError) self-heal keeps the existing cooldown backoff unchanged
- **Adaptations**: StartLoadedPlugin/LoadPlugin accept StateStopped (via the NeedsReinit reload path, same as "loaded but connection lost"); the stopped-state multimodal takeover (set_multimodal_mode fake-save fix) covers the stopped state to prevent relapse; StopPluginByUser cancels in-flight crash restarts first (cancelCrashRestart, same "manual intervention wins" rule as P2-1)
- **Frontend sync** ([PluginDetailPage.vue](frontend/src/components/PluginDetailPage.vue) + [useVectorPluginControl.ts](frontend/src/composables/vector/useVectorPluginControl.ts) + [useVectorModelStatus.ts](frontend/src/composables/vector/useVectorModelStatus.ts) + [pluginDetail.json](frontend/src/i18n/locales/en-US/pluginDetail.json)): start button supports the stopped state with a "Stopped" label; autoRecoverVectorPlugin's stopped-state guard now includes stopped (frontend layer never auto-restarts either); polling-failure banner for stopped plugins shows "Plugin stopped, start manually" instead of the misleading "auto-recovering"

### ✅ Verification

- New gate tests ([manager_manual_stop_test.go](internal/plugin/manager_manual_stop_test.go)), 6 cases (stop lands StateStopped + flag; five entry points silenced; flag alone silences; StartPluginByUser clears; loaded pre-state not mis-marked; EnablePlugin clears) all green; `go build ./...` / `go vet` / `go test ./... -count=1` full pass; `npm run build` pass

## [v0.9.54] - 2026-11-11

> Root fix for dangling citations in AI answers + hook-trigger-side self-healing + LLM connectivity test error translation + AI first-question cold-start optimization; plugin update: vector v0.3.47 (streaming page-by-page PDF parsing). Official release.

### 🆕 Features

- **Hook-trigger-side self-healing** (new [`manager_hook_recovery.go`](internal/plugin/manager_hook_recovery.go); wired in [`manager.go`](internal/plugin/manager.go) / [`manager_hooks.go`](internal/plugin/manager_hooks.go)): when a plugin is in StateError (start failure / crash leftover), loaded-but-not-started (awaiting manual enable), or running with an expired heartbeat (stuck inference / half-open RPC), TriggerHook inserts a self-healing gateway before the rejection path — a bounded background restart reusing StartLoadedPlugin (error/unloaded auto-reload, loaded direct start, stale-connection reload-rebuild) runs while the caller waits with a 20s sync cap (< 30s hook watchdog; on timeout it returns "recovering" and the caller retries later while recovery continues in the background); singleflight de-duplication + 10s min-gap rate limit per plugin (prevents UI polling restart storms), recovery failures feed the call-side circuit breaker; the response copy distinguishes "recovering, retry shortly" from "recovery failed, restart manually" instead of a deadlocked error message. StateUnloaded (explicitly disabled by the user) is never auto-healed, respecting the explicit enable flow
- **LLM connectivity test error translation** ([`llm_settings.go`](internal/service/llm_settings.go) + [`useModelSettings.ts`](frontend/src/composables/useModelSettings.ts)): backend exit uniformly runs translateLLMProviderError — users see a readable message with an error code (spec §5.5 display convention), while the provider's raw error travels via the Detail field to the frontend console for troubleshooting and is never shown directly; match order is deliberate: "model not activated" is matched before "model does not exist", balance/insufficient-funds before generic auth; unmatched keywords fall back to HTTP status-code copy
- **AI first-question cold-start fix, main-app side** ([`ai_search.go`](internal/service/ai_search.go)): isVectorPluginQuickAvailable upgraded from a liveness probe to a semantic-channel readiness gate — it consumes the new busy/embedder_ready health fields (healthy = k8s liveness semantics, business readiness is judged separately): when the plugin is busy (indexing / initializing / merging, ONNX inference saturating the CPU) or the embedder is not loaded, the semantic channel is abandoned immediately (semanticUnavailable) and search falls back to FTS5 keywords instead of hanging on HookRAGSearchAll until the 30s hard deadline (plugin-side warm-up: see vector CHANGELOG v0.3.47)

### 🐛 Fixes

- **Dangling citations in AI answers (relapse)** ([`ai_stream.go`](internal/service/ai_stream.go)): `RenumberCitedReferences` allocated the remap array by the **count** of refs passed in but indexed it by the **original Index**. All three call sites (streaming ChatStream / non-streaming HTTP / RPC fallback) filter first (`selectReferences` / `filterCitedReferences`) then pass — citing `[Source1] [Source4]` leaves `[Index0, Index3]` after filtering, so the remap has only 2 slots: Index3 silently overflows and is dropped (missing from the source cards), number 4 is not covered by the remap (the frontend's "keep original label on overflow" anti-deletion design behaves correctly) → the answer keeps `[Source4]` pointing to a nonexistent card. Fix: allocate the remap by **max Index+1** so all original numbers are covered regardless of whether the input is the full or the filtered refs

### 📦 Packaging

- Official release: [release/hechugui-xunji-v0.9.54-portable.zip](release/hechugui-xunji-v0.9.54-portable.zip) (18.6 MB; entries: hechugui-xunji.exe + onnxruntime.dll); vector v0.3.47 rebuilt in sync (lite 13.3 MB / full 898.8 MB; deployed to release-test/plugins/vector with a staging/vector-v0.3.47 copy); all historical release archives moved to release/archive (17), release-test/archive (2), chajian/_archive (2)

### Dependencies

- Vector (智能工坊): [v0.3.46 → v0.3.47](internal/plugin/impl/vector/CHANGELOG.md) (streaming page-by-page PDF parsing + page-level resume + dead-letter cleanup + startup warm-up)

### ✅ Verification

- New regression case for the production call shape ([`ai_stream_refs_test.go`](internal/service/ai_stream_refs_test.go)): filtered input `[Index0, Index3]` with the answer citing `[Source1] [Source4]` → asserts 2 entries kept with consecutive re-indexed numbers, remap `[0,-1,-1,1]` covers number 4, and `remapAnswerSourceLabels` replaces `[Source4]` with `[Source2]`. Previous unit tests passed all 4 refs and never hit the overflow path — the root cause of repeated relapses after earlier fixes
- Targeted: `go test ./internal/service/ -run 'TestRenumberCitedReferences|TestSelectReferences|TestSanitizeAnswerCitations|TestTurnCitations' -count=1` all pass
- Regression: `go build ./...` + `go vet ./internal/service/` + `go test ./internal/service/ -count=1` all green (64.3s)
- Packaging smoke: official main app + vector v0.3.47 deployed to release-test and started — plugin registered (vector v0.3.47), isolated process spawned, legacy migration to_version=0.3.47, BGE/CLIP initialized, no crash

## [v0.9.51] - 2026-11-10

> Vector plugin dependency tree and state machine hardening (text embeddings are the only hard dependency; EG2/CLIP downloads require an explicit UI opt-in + second confirmation + idle index; any model change while indexing is rejected); hardcoded performance limits removed (dynamic batch cap, dynamic backlog watermark, reader soft backpressure); InferTuner locks once the probe window ends; Patrol relaxes readiness while a model is downloading. Test-build verification package

### 🐛 Fixes

- **Models could download while unchecked / non-required components blocked startup** ([`manager_start_guard.go`](internal/plugin/impl/vector/manager_start_guard.go) / [`hook_eg2_download.go`](internal/plugin/impl/vector/hook_eg2_download.go) / [`hook_model_download.go`](internal/plugin/impl/vector/hook_model_download.go)): text embeddings are the only hard dependency and fail startup when missing; CLIP / EG2 missing now only warns and startup continues. EG2 downloads require `multimodal_mode=eg2`, CLIP downloads require `image_mode=clip`, plus `confirm=true` (frontend second confirmation) and an idle index — no more silent downloads with `mode=off`
- **Changing models during indexing corrupted vector dimensions** ([`manager_start_guard.go`](internal/plugin/impl/vector/manager_start_guard.go) / [`manager_embedder.go`](internal/plugin/impl/vector/manager_embedder.go) / [`manager_multimodal.go`](internal/plugin/impl/vector/manager_multimodal.go)): added `indexBusyResponse()` across 8 entry points (BGE/CLIP/EG2 download, ONNX Runtime download, BGE/CLIP/EG2 import); `recreateEmbedder` / `recreateMultimodalEmbedder` refuse to swap the underlying embedder while the index is busy (files land on disk, take effect when idle or on next start); model/engine config still returns the 10115 running lock while the plugin is `started`
- **Patrol misreported "model downloading" as needs manual start** ([`health_server.go`](internal/plugin/impl/vector/health_server.go) / [`patrol.go`](internal/plugin/patrol.go)): `/ready` 503 now reports a `reason` (`downloading_model` / `indexing` / `initializing`); the downloading state gets a relaxed readiness threshold and is retained while the process is alive
- **Imports were wrongly blocked while unchecked** ([`hook_eg2_import.go`](internal/plugin/impl/vector/hook_eg2_import.go) / [`hook_model_import.go`](internal/plugin/impl/vector/hook_model_import.go)): import only copies files and never loads them, so the mode gate was removed; only the index-busy guard remains

### ⚡ Improvements

- **Hardcoded batch 2000 / watermark 15000 capped high-end machines** (new [`batch_sizing.go`](internal/plugin/impl/vector/batch_sizing.go) / [`rebuild_core.go`](internal/plugin/impl/vector/rebuild_core.go) / [`rebuild_pipeline_flush.go`](internal/plugin/impl/vector/rebuild_pipeline_flush.go)): batch cap = min(memory budget, measured throughput × 5 min), reaching tens of thousands on strong hardware — 512~50000 is only a checkpoint-granularity fuse; backlog watermark = `MemoryLimitMB × 10% ÷ 4KB` (6000~120000), flush starts early at `high/3`. On the local 8-core / 16GB machine (MemoryLimit 3112MB) the batch is no longer pinned at 2000
- **Soft backpressure replaces full stalls** ([`rebuild_pipeline_worker.go`](internal/plugin/impl/vector/rebuild_pipeline_worker.go) / [`rebuild_pipeline_flush.go`](internal/plugin/impl/vector/rebuild_pipeline_flush.go)): the reader throttles in tiers (2/8/20/40ms) by watermark ratio; workers pause only at the memory hard line and resume at `hard×7/8`
- **InferTuner kept hill-climbing mid-run and broke the pipeline** ([`embed/infer_tuner.go`](internal/plugin/impl/vector/embed/infer_tuner.go) / [`rebuild_pipeline.go`](internal/plugin/impl/vector/rebuild_pipeline.go)): tuning only happens in the first batch or the first 2 minutes; expiry or first-batch completion calls `Lock`, pinning the best point and persisting the profile. After locking, throughput dips are logged at most once a minute and never trigger re-climbing; batch-end worker scaling is silent, removing `pipeline ended` noise

### ✅ Verification

- Targeted: `TestInferTuner*` (8 cases incl. no re-probing on throughput dip after lock, `Lock` stops probing, probe-window auto lock), `TestComputeBatchFileLimit` (4 scenarios), `TestPendingWatermarksDynamic`, `TestValidateModelsBeforeStart` (17 sub-cases), `TestRunningConfigLock_AllWriteHandlers`, `TestImportEG2Model*`
- Regression: `go test ./internal/... ./cmd/...` all green; `TestRenameDirRetryWithRecover_SucceedsAfterRecover` in `internal/plugin` failed once due to an environment file lock and passed on re-run (flaky, unrelated to this round)
- Frontend: `npm test` 12 files / 118 cases all pass
- Test exe contains the `v0.9.51` version string

### Dependencies

- vector plugin **0.3.44 → 0.3.45** (dependency tree / state machine / dynamic batching / InferTuner lock; re-import the package)

### 📦 Packaging

- Main-app test build: `release-test/hechugui-xunji-v0.9.51-test-portable.zip` (18.6 MB / 19,486,990 B; `hechugui-xunji.exe` 34,453,504 B + `onnxruntime.dll` 14,677,528 B)
- Vector plugin lite: `chajian/vector-v0.3.45-lite.zip` (13,278,681 B, 3 entries: plugin.json + vector-plugin.exe + onnxruntime.dll)
- Vector plugin full: `chajian/vector-v0.3.45.zip` (855.0 MB / 896,444,273 B, 16 file entries)
- Archive: `release-test/archive/` now holds the v0.9.47 / v0.9.49 / v0.9.50 test builds; `chajian/_archive/` holds vector 0.3.43 / 0.3.44 (lite + full)

## [v0.9.48] - 2026-11-07

> Clipboard plugin dual-instance governance (orphan adoption); clipboard 0.1.13 shipped with v0.9.47 reworked into 0.1.14 (missing Wails build tags); major FAQ help update. Includes the AI error-prompt misclassification fix recorded under v0.9.47 that was not shipped in that package; the vector full package pending since 0.3.35 is now filled in

### 🐛 Fixes

- **Clipboard plugin dual instances / memory bloat** ([`app_plugin.go`](internal/plugin/app_plugin.go) / [`cmd/clipboard/main.go`](cmd/clipboard/main.go)): when the host app crashed / was force-killed, the resident plugin (clipboard) window process survived; after a restart the in-memory running flag was always false, so the old flow deleted mgmt.port and spawned a fresh instance — two instances side by side, doubling memory with both processes writing the same history.db (SQLite lock contention, history never landed). Three-layer fix: before spawning, probe the port file — if alive, adopt the running state and bring the existing window to front instead of spawning (`adoptOrphanAppInstance`); the plugin itself guards re-launch with `ActivateExistingInstance` (aligned with the screenshot plugin); closing an adopted instance (no process handle) now polls the mgmt probe until it disappears (3s timeout logs a warning and leaves it for re-adoption)
- **Clipboard 0.1.13 shipped package popped a Wails error dialog** (packaging rework): the v0.9.47 rebuild used a plain `go build` and missed `-tags "desktop,production"`, so the exe lacked production assets (13.25 MB vs the normal 19.1 MB) and errored at startup. 0.1.14 is rebuilt with `-tags "desktop,production" -trimpath -ldflags "-s -w -H windowsgui"`; `go version -m` verified `-tags=desktop,production`; the defective `chajian/clipboard-v0.1.13.zip` moved into `_archive/` and is no longer distributed

### ⚡ Improvements

- **Major FAQ help update** ([`internal/app/faqdata`](internal/app/faqdata), 8 categories + README): added double-launch instant resume, tray presence with close prompt, skills-plugin usage (4 import methods / disabled by default until enabled / security guards), where the preview & album plugins went, dual-instance guard self-check, 👍/👎 feedback notes (since v0.9.44 on AI answer bubbles, locally aggregated counts, no raw text stored), "candidate unavailable / recovered" failover hysteresis log decoding (2 consecutive probes, 30s inference timeout), status bar "System ready" completion state; troubleshooting quick table gained 4 rows of fixed issues; file-preview wording changed from "built-in plugin" to "built into the host app"; timestamps unified to November 2026
- **Home subtitle copy** ([`app.json`](frontend/src/i18n/locales/zh-CN/app.json)): "AI知识管家" → "Manage every file on your disk, then let AI understand them", zh & en in sync

### ✅ Verification

- Orphan adoption: 3 new regression cases (`TestAdoptOrphanAppInstance_HealthAlive/_DeadPort/_NoFile`, [`app_plugin_orphan_adopt_test.go`](internal/plugin/app_plugin_orphan_adopt_test.go)), `go test ./internal/plugin -count=1` all pass; `go build ./...` clean
- Clipboard 0.1.14: `go version -m` verified `path hechugui-xunji/cmd/clipboard` + `-tags=desktop,production` + `-trimpath=true`, exe 19,124,224 B; zip entries `plugin.json` + `clipboard-plugin.exe` match the screenshot plugin package layout
- Main-app v0.9.48 release packaging verification under "Packaging"

### Dependencies

- clipboard 0.1.13 → **0.1.14** (dual-instance guard + packaging fix, re-import required; the 0.1.13 shipped package is defective)

### 📦 Packaging

- Main-app release build: `release/hechugui-xunji-v0.9.48-portable.zip` (18.5 MB / 19,403,743 B; `hechugui-xunji.exe` 34,237,440 B + `onnxruntime.dll`)
- Clipboard plugin: `chajian/clipboard-v0.1.14.zip` (entries `plugin.json` + `clipboard-plugin.exe` 19,124,224 B), built with `-tags "desktop,production" -trimpath -ldflags "-s -w -H windowsgui" -o clipboard-plugin.exe ./cmd/clipboard`
- Vector plugin full package: `chajian/vector-v0.3.43.zip` (857 MB / 898,735,826 B, 16 entries), filling the full variant pending since 0.3.35 — exe/plugin.json reuse the exact lite 0.3.43 build (`vector-plugin.exe` 19,851,776 B, `go version -m` verified `path hechugui-xunji/cmd/plugins/vector` + `-trimpath=true`); `bin/` (ffmpeg + whisper.cpp), `models/` (BGE / CLIP / ggml-small) and `LICENSES/` sourced from release-test/plugins/vector and the 0.3.34 full-package archive, entry layout fully aligned with it
- Archive: `chajian/_archive/` now also holds clipboard-v0.1.13.zip (defective shipped package missing build tags, must not be redistributed)

## [v0.9.47] - 2026-11-07

> Status bar completion-state collapse (hover for index details); scanner binary filtering aligned with the watch blacklist; five plugins rebuilt along with shared sources / host revisions

### 🐛 Fixes

- **AI error-prompt misclassification** ([`useErrorHandler.ts`](frontend/src/composables/useErrorHandler.ts) / [`errors.json`](frontend/src/i18n/locales/en-US/errors.json)): the error classifier was too broad — with non-SiliconFlow providers (e.g. DeepSeek) any upstream failure popped the "LLM not configured" card and the insufficient-balance branch was swallowed. Balance checks now run first (`balance|insufficient`), and the API-Key branch only matches precisely (`未配置 / 已失效 / not configured / invalid api key / unauthorized / 401`); `errors.json` copy no longer hardcodes the provider name ("confirm your SiliconFlow balance" → "confirm the currently selected provider (e.g. DeepSeek/SiliconFlow) has sufficient balance"). Note: added after the v0.9.47 test build was packaged, **not shipped in the v0.9.47 package**; it will ship with the next release

### ⚡ Improvements

- **Status bar completion-state collapse** ([`StatusBar.vue`](frontend/src/components/StatusBar.vue) / [`vectorStatusStore.ts`](frontend/src/composables/vector/vectorStatusStore.ts)): progress display stays untouched while data is being processed; once done it collapses to "System ready", and hovering reveals details — metadata index count, vectorized count, skipped count, instead of a row of opaque intermediate-state icons pinned at the bottom
- **Scanner binary filtering** ([`filter.go`](internal/file_source/filter.go) / [`scanner.go`](internal/file_source/scanner.go)): metadata-scan extension filtering is now fully aligned with the watch blacklist; program files without natural-language semantics (`.dll` / `.exe` / `.so` / `.lib`) no longer enter the metadata index, and both entry paths (live scan and incremental watch) share the same rules

### ✅ Verification

- `go build ./...`, `go vet ./...`, `gofmt -l` clean; `go test ./internal/plugin/impl/vector/extract ./internal/plugin/impl/holomedia ./internal/pickup -count=1` all pass
- `internal/file_source` filtering cases and the test exe containing the `v0.9.47` version string verified

### Dependencies

- vector plugin 0.3.42 → **0.3.43** (extract package adds structured outline extraction, outline.go, rebuilt with the shared source)
- holomedia 0.1.11 → **0.1.12** (selfRoots self-directory noise exclusion)
- clipboard 0.1.12 → **0.1.13** ([history.go](internal/pickup/history.go) second-round legacy-DB migration fix)
- **Removed preview plugin leftovers**: file preview is built into the host app and no longer registered as a plugin; deleted [`internal/plugin/impl/preview`](internal/plugin/impl) and [`cmd/plugins/preview`](cmd/plugins) sources, the [`VersionPreviewPlugin`](internal/plugin/version.go) constant, error codes 10401/30401, the marketplace catalog entry and the [`preview.vue`](frontend/src/components/PluginDetailPage.vue) config-panel mount, and all preview packages in `chajian/` (not archived)
- **Removed album plugin leftovers**: album was superseded by holomedia and no longer registered by the host; deleted [`internal/plugin/impl/album`](internal/plugin/impl) and [`cmd/plugins/album`](cmd/plugins) sources, the [`VersionAlbumPlugin`](internal/plugin/version.go) constant, error codes 10301/30301, and all album packages in `chajian/` (not archived)
- nav 0.3.9 / notes 0.8.9 / screenshot 0.1.12 / skills 0.1.1 unchanged, not rebuilt

### 📦 Packaging

- Main-app test build: `release-test/hechugui-xunji-v0.9.47-test-portable.zip` (18.5 MB / 19,407,799 B; `hechugui-xunji.exe` 34,253,312 B + `onnxruntime.dll`)
- Plugin rebuilds: `chajian/vector-v0.3.43-lite.zip` (12.7 MB / 13,268,562 B, includes `onnxruntime.dll`), `chajian/holomedia-v0.1.12.zip` (5.1 MB), `chajian/clipboard-v0.1.13.zip` (5.5 MB); plugin exes built with `-trimpath -ldflags "-s -w -H windowsgui"`
- Archive: `release-test/archive/` now holds v0.9.41–v0.9.46 test builds; `chajian/_archive/` holds vector 0.3.42 / holomedia 0.1.9–0.1.11 / clipboard 0.1.10–0.1.12 / nav 0.3.8 / notes 0.8.8 / screenshot 0.1.11 / lancedb runtime 0.1.3 (album/preview packages fully removed, not archived)

## [v0.9.46] - 2026-11-07

> AI read tool chapter locating v2: structured outline extraction (DOCX/PPTX/PDF page-level TOC) + sliding-window fallback for unstructured long text, three-layer progression (additive, not replacing)

### ⚡ Improvements

- **Three-layer TOC feature extraction** ([`ai_read_chapter.go`](internal/service/ai_read_chapter.go) / new [`outline.go`](internal/plugin/impl/vector/extract/outline.go)): v0.9.45's chapter locating only matched literal "第N章" regex in the body, failing outright on Word/PPT/PDF (structure hidden in format tags) and unstructured long text (tender docs, novels without chapter markers). Now three layers, additive not replacing — layer 2 (kept) regex "第N章" with ≥2 hits remains strongest and wins; layer 1 (new) structured outline: DOCX parses Heading1-9 / 标题1-9 styles plus `outlineLvl`, PPTX takes each slide's first text, PDF uses a zero-dependency page-level TOC (first line per page + page number, lines repeating on >15% of pages treated as headers/footers and dropped), anchors use LastIndex to avoid TOC-page mis-anchoring with an LRU cache; layer 3 (fallback) sliding window: when no structure exists and the body exceeds 9,000 chars, deterministic segmentation with 6,000-char windows + 800-char overlap, `chapter="list"` returns the window map

### ✅ Verification

- New outline-extraction cases in [`outline_test.go`](internal/plugin/impl/vector/extract/outline_test.go), `go test ./internal/plugin/impl/vector/extract -count=1` passes; `go build ./...`, `go vet ./...`, `gofmt -l` clean

### Dependencies

- The `extract` package is shared source between plugin and main app: compiled into the main app first this release; the vector plugin side 0.3.42 → 0.3.43 was rebuilt and shipped with v0.9.47

### 📦 Packaging

- Main-app test build: `release-test/hechugui-xunji-v0.9.46-test-portable.zip` (18.5 MB / 19,407,515 B)

## [v0.9.45] - 2026-11-07

> AI read tool fix: read_file gains chapter locating (TOC / single-chapter full text); chapter-level questions no longer get stitched from wrong-file snippets

### 🐛 Fixes

- **Chapter-level questions answered from wrong files** ([`ai_read_chapter.go`](internal/service/ai_read_chapter.go)): a deployment-machine retrospective showed that asking "what happens in chapter 10 of this local novel" retrieved ~300-char snippets from the wrong book, answer quality ≈ 0, and the AI had no tool to read a whole book by chapter. `read_file` now accepts a `chapter` parameter: `list` returns the TOC (located via "第N章/Chapter N" markers in the body), `N` reads the full single chapter, giving the AI whole-chapter context instead of fragment snippets

### ✅ Verification

- Regression on the deployment retrospective scenario: chapter-level questions retrieve the correct book and answer from full-chapter text; `go build ./...`, `go vet ./...` clean

### 📦 Packaging

- Main-app test build: `release-test/hechugui-xunji-v0.9.45-test-portable.zip` (18.5 MB / 19,393,683 B)
- Vector plugin stays at 0.3.42

## [v0.9.44] - 2026-11-07

> Self-healing and UX batch: chunk backfill self-healing after main-index-store migration, graceful index shutdown wait with checkpoint protection, index settings moved to main-app settings, AI thumbs-up/down feedback relocation, status-bar data-ready split

### 🐛 Fixes

- **Chunk backfill self-healing after main index store migration** (new [`hook_backfill.go`](internal/plugin/impl/vector/hook_backfill.go)): the `fts_index.db` hash_version migration DROP-rebuild silently wiped the co-located `file_chunks` table — the FTS file index rebuilds itself, but chunk bodies are only produced by the plugin's extraction pipeline, leaving "files searchable, chunk-body search and AI citations all empty" (before v0.9.44 the only way out was a manual full rebuild). At startup the host reconciles (`internal/kernel`): when the file index is non-empty but chunks are empty and stable for 60s, it triggers `vector.chunks_backfill` — the plugin re-extracts office-document bodies and reports chunks back (vector store untouched, no re-embedding); it yields with busy while a build is running, backfill is single-flight, and (file_id, chunk_index) writes are idempotent overwrites
- **Graceful index shutdown with checkpoint protection** ([`index_service.go`](internal/service/index_service.go)): through v0.9.43 the shutdown sequence cancelled the index immediately (Step 3) then waited a fixed 8s (Step 8) — "wait" and "cancel" were ordered backwards, so long vector rebuilds / large-library builds were cut off mid-write and progress regressed after restart. Now finish-or-checkpoint: no immediate cancel; poll real progress and extend the wait while it advances (up to 3 minutes), request a checkpoint cancel only after 15s of stall or on expiry

### ⚡ Improvements

- **Index settings moved to main-app settings** (new [`VectorIndexCard.vue`](frontend/src/components/settings/VectorIndexCard.vue)): index build params (flush / batch size / optimize threshold) and the "rebuild vector index" entry move from the plugin page into the host's Settings → Index section alongside the storage card; together with vector 0.3.42 removing the running-state write lock for resource-scheduling configs, params can now be edited while running without stopping the plugin; chunk params (chunk_size) stay per-knowledge-base and are not moved
- **AI answer feedback (👍/👎) relocation** ([`ai_store.go`](internal/feedback/ai_store.go) / [`AIChatPanel.vue`](frontend/src/components/AIChatPanel.vue) / [`FileResultList.vue`](frontend/src/components/search/FileResultList.vue)): feedback moves from search-result cards to the bottom-right of AI answer bubbles, aggregated counts persisted locally to `data/ai_feedback.json` (raw RLHF signal — counts only, no query or answer text); the old card slot becomes "Open containing folder"
- **Status bar data-ready split** ([`StatusBar.vue`](frontend/src/components/StatusBar.vue) / [`vectorStatusStore.ts`](frontend/src/composables/vector/vectorStatusStore.ts)): "processing" and "data ready" are now separate states, so busy icons no longer linger after processing completes (v0.9.47 further collapses this into hover details)

### Dependencies

- vector plugin 0.3.40 → **0.3.42** (new `vector.chunks_backfill` hook; `set_power_mode` / `index_params_set` / `index_scope_set` / `hot_cold_set` drop the `configWriteLocked` running lock and become hot-editable; the intermediate 0.3.41 was a rebuild-only version registration with no functional change)

### 📦 Packaging

- Main-app test build: `release-test/hechugui-xunji-v0.9.44-test-portable.zip` (18.5 MB / 19,387,998 B)
- Vector plugin: `chajian/vector-v0.3.42-lite.zip` (12.7 MB / 13,268,156 B)

## [v0.9.43] - 2026-11-07

> EG2 stopped-state takeover narrowed to prevent split-brain: alive-but-not-started processes keep using the plugin's own dual-write

### 🐛 Fixes

- **EG2 takeover narrowed to prevent split-brain** ([`manager_hooks.go`](internal/plugin/manager_hooks.go) / [`manager_multimodal_stopped.go`](internal/plugin/manager_multimodal_stopped.go) / [`useVectorStoreGuard.ts`](frontend/src/composables/vector/useVectorStoreGuard.ts)): v0.9.42's stopped-state takeover triggered too broadly, causing the mode toggle to snap back and the settings panel to lock up. The takeover condition is narrowed — the host takes over config writes only when "state==loaded AND the child process is dead"; when the process is alive but not started, the plugin's own dual-write path is kept, and state==running goes through the original RPC, preventing the host and plugin configs from overwriting each other

### ✅ Verification

- Post-narrowing regression: state==running goes through the original RPC, alive-but-not-started goes through the plugin itself, and only a dead child process triggers takeover; `go test ./internal/plugin/...` passes

### 📦 Packaging

- Main-app test build: `release-test/hechugui-xunji-v0.9.43-test-portable.zip` (18.5 MB / 19,377,465 B)
- Vector plugin stays at 0.3.40-lite

## [v0.9.42] - 2026-11-07

> EG2 multimodal "cannot enable in stopped state + fake save" three-layer fix; EG2 startup preflight validation and running-state config lock

### 🐛 Fixes

- **EG2 stopped-state fake save** (new [`manager_multimodal_stopped.go`](internal/plugin/manager_multimodal_stopped.go) / [`manager_hooks.go`](internal/plugin/manager_hooks.go) / [`useVectorStoreGuard.ts`](frontend/src/composables/vector/useVectorStoreGuard.ts)): enabling EG2 while the vector plugin was stopped produced an RPC-unreachable error with no `code` field, which the frontend `resolveHookError` misread as success — the UI said "saved" while nothing was written, and EG2 stayed off after the next start, **making EG2 impossible to enable in any state**. Three-layer fix: ① the host takes over config writes for `*.set_multimodal_mode` in the stopped state (param validation mirrors the plugin, secrets encrypted into plugin.json, masked values never overwrite stored ones); ② the frontend treats "no code but error present" as failure, closing the fake-success channel for all hooks; ③ the plugin's running-state guard semantics are preserved

### ⚡ Improvements

- **EG2 startup preflight validation** ([`manager_start_guard.go`](internal/plugin/impl/vector/manager_start_guard.go)): `validateModelsBeforeStart` fails fast when no model is ready, instead of surfacing config problems mid-startup
- **Running-state config lock**: new error code 10115 `ErrVectorConfigLocked`; model/engine-class config writes while running are rejected explicitly (resource-scheduling configs stay hot-editable)

### ✅ Verification

- [`manager_multimodal_stopped_test.go`](internal/plugin/manager_multimodal_stopped_test.go) covers 5 scenarios: valid params in stopped state persist for real / invalid params rejected / running state not taken over / masked secrets never overwrite / StateError circuit-break regression; `go test ./internal/plugin/...` passes

### 📦 Packaging

- Main-app test build: `release-test/hechugui-xunji-v0.9.42-test-portable.zip` (18.5 MB / 19,376,006 B)
- Vector plugin stays at 0.3.40-lite (`chajian/vector-v0.3.40-lite.zip`)

## [v0.9.41] - 2026-11-06

> Shutdown crash fix: race between database close and in-flight batch reads (`panic: pebble: closed`)

### 🐛 Fixes

- **Intermittent crash on exit** ([`database.go`](internal/database/database.go)): crash log `crash-20261106-082143-21092.log` recorded `panic: pebble: closed` with the stack in `database.(*DB).GetMany.func1`. Root cause: `DB.Close()` closed the Pebble handle directly while `GetMany` workers on search / patrol paths could still be inside `pebbleDB.Get`, and Pebble panics once it detects a closed handle. Switched to a lifecycle counter: every read/write calls `acquire` to register in-flight work, `Close` first sets `closed` to reject new operations, waits for the in-flight counter to reach zero, then closes Pebble; calls after close return `ErrClosed` instead of handing a dead handle to the engine
- **Iterators / batches covered too** ([`database.go`](internal/database/database.go)): new `Iter` / `Batch` wrappers (embedding the native types, so call sites stay unchanged) return their permit on `Close()`, preventing the same class of crash when an iterator or batch outlives the DB; `DB.Close` is now idempotent, and `cache.Unref()` moved after `pebbleDB.Close()` (the old order let the shutdown path touch a released cache)
- **Call sites updated** ([`index_repo.go`](internal/repository/index_repo.go) / [`search_repo.go`](internal/repository/search_repo.go) / [`heat_repo.go`](internal/repository/heat_repo.go)): `NewBatch()` now returns `(*Batch, error)` and all 6 call sites handle the error (including rebuilding a batch mid-way in `DeleteAll`)

### ✅ Verification

- New regression tests ([`database_test.go`](internal/database/database_test.go)): after close, `Get / Set / Delete / NewIter / NewBatch / GetMany` all return `ErrClosed`; `Close` waits for an open iterator (which stays readable while waiting); `GetMany` concurrent with `Close` does not panic; `Close` is idempotent
- `go test -race ./internal/database -count=1` and `go test ./internal/... -count=1` pass; `go build ./...`, `go vet ./...`, `gofmt -l` clean
- Artifact check: the test-build exe contains `v0.9.41` and the `database: closed` error string, confirming the new code shipped

### 📦 Packaging

- Main-app test build: `release-test/hechugui-xunji-v0.9.41-test-portable.zip` (18.5 MB / 19,372,816 B; `hechugui-xunji.exe` 34,163,712 B + `onnxruntime.dll`)
- Old versions archived: `release-test/archive/` now holds the v0.9.40 test zip
- Vector plugin stays at 0.3.40 (`chajian/vector-v0.3.40-lite.zip`)

## [v0.9.40] - 2026-11-06

> Startup UX: double-clicking again no longer restarts the app — the existing window is restored; startup baseline measured

### ⚡ Improvements

- **Instant second launch** ([`single_instance.go`](single_instance.go) / [`single_instance_pipe.go`](single_instance_pipe.go)): when the app was already resident in the tray, double-clicking the icon used to ask the old instance to exit and then start a new process (up to 5s waiting for shutdown + ~2s kernel/WebView2 re-init), taking **7.37s** before a window appeared. A new `-activate` named pipe lets the new process send one "restore window" message and exit in **0.1s**, while the old instance calls `WindowShow + WindowUnminimise`
- **Graceful fallback**: if the running instance is an older build without the activate pipe, the original flow (request graceful exit with a 5s timeout, then force terminate) is used, so two instances never coexist
- **Startup baseline** (measured locally): process start → kernel init complete ≈ **0.4s**; kernel complete → main window visible ≈ **1.3s** (WebView2 creation + frontend load). The first run of a freshly built exe adds ≈ **1.5s** due to antivirus scanning, which disappears afterwards

### ✅ Verification

- Measured: second instance exits in 0.1s, the original process stays alive with its window visible; logs show a single startup session with no re-initialization
- `go build ./...`, `go vet .`, `gofmt -l` clean

### 📦 Packaging

- Main-app test build: `release-test/hechugui-xunji-v0.9.40-test-portable.zip` (18.5 MB / 19,358,974 B; `hechugui-xunji.exe` 34,112,512 B + `onnxruntime.dll`)
- Old versions archived: `release-test/archive/` now holds v0.9.37 / v0.9.38 / v0.9.39 test zips
- Vector plugin stays at 0.3.40 (`chajian/vector-v0.3.40-lite.zip`)

## [v0.9.39] - 2026-11-06

> Fixed failover probe flapping and a false index-shutdown timeout; clipboard history migration degradation fixed in plugin 0.1.12

### 🐛 Fixes

- **Failover candidate health flapping** ([`failover.go`](internal/plugin/impl/vector/llm/failover.go)): background probes flipped health based on a single result, but reasoning models (R1 et al.) routinely exceed the 10s probe timeout on first token, producing "candidate unavailable → recovered" log churn all day (101 flips/day observed). Probing now uses hysteresis — **unavailable only after 2 consecutive failures, recovered only after 2 consecutive successes** — while real request failures still take effect immediately via `report`. Probe timeout is now model-aware: 30s for R1 / reasoner / thinking / qwq / o1 / o3, 10s for standard chat models
- **False index-shutdown timeout** ([`index_service.go`](internal/service/index_service.go)): `indexingDone` is an unclosed channel created at construction time, so when no full build ever ran in the process (incremental ingest only) `WaitForCompletion` always blocked until the kernel's 8s outer timeout, wasting 8 seconds on exit and logging a misleading "Index shutdown timeout". It now checks `isIndexing` first: idle returns immediately, only a real build waits for the completion signal
- **Clipboard history not persisted** ([`history.go`](internal/pickup/history.go), shipped in clipboard plugin 0.1.12): legacy `history` tables lack `sync_id/rev/server_rev`; after the no-op `CREATE TABLE IF NOT EXISTS`, the following `CREATE UNIQUE INDEX ... (sync_id)` failed with `no such column`, returning early from `init()` so `migrate()` never ran and the history store stayed degraded forever. The create-table batch now only creates indexes that do not depend on new columns; the unique index is created by `migrate()` after the columns are added

### ✅ Verification

- 8 new regression tests: single probe failure does not flip, 2 consecutive failures mark unavailable, alternating jitter does not flip, recovery needs 2 consecutive successes, real failures apply immediately, `ProbeAll` needs two rounds, reasoning-model probe timeout is 30s; `WaitForCompletion` returns immediately when idle and still waits during a real build
- `go test ./internal/plugin/impl/vector/llm ./internal/service ./internal/pickup -count=1` all pass; `go build ./...`, `go vet`, `gofmt -l` clean
- Test-build binary embeds `v0.9.39` and the new shutdown log line, confirming the fixes are in the artifact

### Dependencies

- Vector plugin 0.3.39 → **0.3.40** ([`VersionVectorPlugin`](internal/plugin/version.go))
- Clipboard 0.1.12 / Nav 0.3.9 / Notes 0.8.9 / Screenshot 0.1.12 (shared `internal/pickup`, rebuilt)

### 📦 Packaging

- Main-app test build: `release-test/hechugui-xunji-v0.9.39-test-portable.zip` (18.5 MB / 19,356,231 B; entries `hechugui-xunji.exe` 34,107,904 B + `onnxruntime.dll`; via `scripts/build-test.ps1`, `-tags localimport,devlog` + `-ldflags "-s -w -H windowsgui"`)
- Vector plugin: `chajian/vector-v0.3.40-lite.zip` (12.6 MB / 13,255,931 B; entries `plugin.json` / `vector-plugin.exe` 19,821,056 B / `onnxruntime.dll` 14,677,528 B; `-trimpath -ldflags "-s -w -H windowsgui"`)
- Old versions archived: `release-test/archive/` now holds the v0.9.37 / v0.9.38 test zips; `chajian/_archive/` holds `vector-v0.3.38-lite.zip`
- `release-test/plugins/vector` synced to 0.3.40 (local `model/models` and runtime data preserved)

## [v0.9.38] - 2026-11-06

> Skill-manager plugin plus main-app skill dispatch; search-result feedback tuning; search ctx leak fixed and `go vet ./...` fully green

### ✨ Features

- **Skill-manager plugin** (new [`internal/plugin/impl/skills`](internal/plugin/impl/skills), 0.1.0): a standalone plugin that exclusively owns the skill repository (default `<data dir>/skills_repo`) and handles registration, enable/disable, uninstall and body reading. Compatible with the Agent Skills / ClawHub / SkillHub "YAML frontmatter + Markdown" SKILL.md format
- **Four import paths** ([`importer.go`](internal/plugin/impl/skills/importer.go)): local folder, a single SKILL.md, a zip package, or a URL. Imported skills stay disabled until enabled on the plugin page
- **Skill-manager UI** (new [`skills.vue`](frontend/src/components/plugins/skills.vue)): list with enabled counts, four import entries, enable toggles, confirm-before-uninstall; mounted by [`PluginDetailPage.vue`](frontend/src/components/PluginDetailPage.vue) via `ui_component`
- **Main-app skill dispatch** (new [`skill_provider.go`](internal/service/skill_provider.go) / [`remote.go`](internal/skills/remote.go)): a `RemoteProvider` abstraction backed by the plugin, with a 30s manifest cache exposing enabled skills only; [`ai_tool_defs.go`](internal/service/ai_tool_defs.go) appends the `use_skill` tool dynamically when the plugin is available, and hides it entirely (silent degradation) when it is not
- **Visible skill invocation** (new [`ai_skill_tool.go`](internal/service/ai_skill_tool.go)): reports `Step=skill` before loading the skill body, so the UI shows "🛠 Calling skill xxx · loading instructions" through the same streaming status channel
- **Search-result feedback and adaptive weighting** (new [`internal/feedback`](internal/feedback)): 👍/👎 on result cards, aggregated per (query kind × result modality) without storing query text or file paths; after ≥6 samples the semantic channel weight is nudged by at most ±15%, and behaviour is unchanged below that threshold

### 🐛 Fixes

- **Search `ctx` leak** ([`search_service.go`](internal/service/search_service.go)): `cancel` was only called on the timeout branch, so normal returns never released it (`go vet` lostcancel). Every return path now goes through `defer cancel()`; the semantic channel is derived via `context.WithoutCancel(ctx)` plus its own 4s budget ([`hybrid_search.go`](internal/execution/search/hybrid_search.go)), so the "finish after the grace window → write cache → backfill the UI" path is no longer cut short by the parent cancellation
- **`unsafe.Pointer` false positive** ([`lancedb_ffi.go`](internal/plugin/impl/vector/index/lancedb_ffi.go)): converting the C-side address returned by a Windows DLL call into a pointer tripped `go vet`'s "possible misuse"; switched to the semantically equivalent `unsafe.Add(unsafe.Pointer(nil), r1)` with no behaviour change

### 🔒 Security

- **Zip Slip protection**: every extracted entry is validated to land inside the skill directory and symlinks are rejected; ≤200 entries, ≤64MB total, ≤16MB per file
- **SSRF protection**: URL import rejects loopback / private / link-local / unspecified addresses (3s DNS timeout); downloads are capped at 30s / 1MB / 5 redirects, re-validating on each hop
- **Uninstall boundary**: deletion is restricted to paths inside `skills_repo`; out-of-scope requests are rejected
- **Plugin contract authorization**: [`hook.go`](internal/plugin/hook.go) allows the `skills.` event prefix, and [`manager_circuit_breaker.go`](internal/plugin/manager_circuit_breaker.go) classifies zip import as a management hook (excluded from circuit-breaker counting)

### ✅ Verification

- `go vet ./...` fully green (including the pre-existing unsafe warning); `gofmt -l` clean for new files
- `go test ./internal/... -count=1` all packages `ok`: 12 cases for skill parsing/storage/import, 13 for the service-layer manifest cache and `use_skill`, 4 office_read regressions
- `npm run test` 12 files / 118 cases pass (5 new skill-panel component cases); `npm run build` succeeds

### Dependencies

- New skill-manager plugin 0.1.0 ([`VersionSkillsPlugin`](internal/plugin/version.go))
- Vector plugin 0.3.38 → **0.3.39** ([`VersionVectorPlugin`](internal/plugin/version.go)): rebuilt alongside this release, no behaviour change

### 📦 Packaging

- Official build: `release/hechugui-xunji-v0.9.38-portable.zip` (18.5 MB; entries `hechugui-xunji.exe` 34,091,520 B + `onnxruntime.dll`; via `scripts/build.ps1`: `wails build -clean` without the `devlog` tag → `clean.ps1` stashes and restores dev plugins/data → `validate.ps1` passes (no db/config/log files, no leftover plugins/data/themes/logs) → entries written one by one with a no-backslash check)
- Test build: `release-test/hechugui-xunji-v0.9.38-test-portable.zip` (18.5 MB; entries `hechugui-xunji.exe` + `onnxruntime.dll`; via `scripts/build-test.ps1` with `-tags localimport,devlog` and `-ldflags "-s -w -H windowsgui"`)
- Vector plugin: `chajian/vector-v0.3.39-lite.zip` (12.6 MB; entries `plugin.json` / `vector-plugin.exe` 19,818,496 B / `onnxruntime.dll`; built with `-trimpath -ldflags "-s -w -H windowsgui"`); `release-test/plugins/vector` synced to 0.3.39 (staying on the `full` variant with bundled models)
- Skill-manager plugin (new): `chajian/skills-v0.1.0.zip` (4.7 MB; entries `plugin.json` / `skills-plugin.exe` 11,694,080 B); `min_app_version` set to **0.9.38** because the plugin depends on the new `skills.*` hook contract
- Other plugins (album 0.1.1 / preview 0.2.1 / holomedia 0.1.11) had no source changes and were not rebuilt
- Packaged-binary smoke: the skill plugin ran standalone through init → start (9 hooks registered) → empty list → import SKILL.md → enable → list shows `enabled=true` → read body → uninstall, all returning `status=ok` with exit code 0

## [v0.9.37] - 2026-11-05

> Pre-release hardening of 12 monkey-test findings: physically isolate the destructive test channel, stop cross-domain hallucination and ghost citations, make the privacy policy readable offline, unify result counts, and give scanned documents an honest answer

### 🐛 Fixes

- **`--test` delete-DB channel physically isolated** ([`test_mode.go`](test_mode.go)): adds `//go:build devlog`; release builds keep only a refusal stub. Previously anyone passing `--test` to a release exe would `RemoveAll(data/pebble.db)` and rebuild, a direct data-loss risk
- **Cross-domain hallucination**: relevance gate 0.45 → **0.6** ([`ai_relevance.go`](internal/service/ai_relevance.go) and the plugin side), so the 0.30–0.45 noise band is no longer grafted into model context
- **Ghost citations** (new [`citation_sanitize.go`](internal/plugin/impl/vector/rag/citation_sanitize.go)): the plugin RAG response path strips out-of-range `[来源N]` before matching references, fixing bodies citing `[来源5]` while only 4 sources are listed
- **Scanned documents with no text layer** ([`ai_material.go`](internal/service/ai_material.go)): `errNoTextLayer` sentinel plus actionable guidance (enable OCR vectorization), and the hint is not written into the chunk store so it cannot pollute retrieval
- **Cleanup failures reporting an LLM error** ([`useErrorHandler.ts`](frontend/src/composables/useErrorHandler.ts)): adds an `aiContext` option; non-AI operations no longer map to "check your LLM config"
- **Conflicting result counts** ([`useSearch.ts`](frontend/src/composables/useSearch.ts)): header total now uses the same files + media + plugin items formula
- **Long-text truncation** ([`AIChatPanel.vue`](frontend/src/components/AIChatPanel.vue)): reference summaries beyond 4 lines can expand/collapse instead of being cut mid-sentence
- **Semantic degradation wording**: busy (indexing, normal) and circuit-breaker failures are now reported separately; busy says it will recover automatically

### ✨ Features

- **Offline privacy policy** (new [`PrivacyPolicyDialog.vue`](frontend/src/components/PrivacyPolicyDialog.vue)): full text built in and readable locally; the online link is downgraded to "view the latest version". Previously a purely local app depended on a cloud page that returned 404 when offline
- **Data management tab** (new [`DataManagementCard.vue`](frontend/src/components/settings/DataManagementCard.vue)): dedicated entry for app.db snapshot create/restore/cancel pending restore, separate from index settings

### 📄 Docs

- [Plugin development guide](docs/知识库/插件系统/插件开发实操指南_v1.0.md) rewritten (v1.1) for the out-of-process ParentRPC architecture, removing the old in-process `RegisterHook` guidance

### 🔗 Dependencies

- vector **0.3.38** (RAG citation-trust hardening)

## [v0.9.36] - 2026-11-04

> Fix AI auto-routing for long queries: cold-start transient idle and a stuck loading state caused by early stream events.

### 🐛 Fixes

- **First long query did not open AI automatically**: `probeAIStatus` now retries once after a short delay when the plugin reports `idle` (once per session). During early startup the vector plugin config/self-check is not ready and briefly reports `idle`, which was treated as "not configured" and fell back to local search; clicking "Ask AI" manually worked.
- **AI answer stuck on loading**: `useAIStream.startStream` now registers stream listeners before calling `ChatStream` and buffers early events until the `streamId` is known, then replays them. Previously a fast/cached answer or immediate error could emit `done`/`error` before listeners were registered, leaving `analyzing` true forever.
- **No listener leak on late streams**: cancelled/superseded late streams now clean up their listeners so buffered events cannot leak into the next question.

## [v0.9.35] - 2026-11-04

> Notification center Phase 1: standalone notifications.db, three-axis classification, debounce/rate limiting, four-tab bell, in-app toasts, and notification settings.

### ✨ Features

- **Notification domain layer** (new [`internal/notification`](internal/notification)): `model/policy/debounce/repository/service/native`; the policy table maps events to category (alert/warning/info/progress), priority (P1/P2/P3), and lifecycle; new events only need one rule line
- **Standalone notification DB**: `data/notifications.db` with schema/indexes; automatic migration of legacy `notifications.json`; retention of read 30d / unread 90d / progress 1d / 500-row cap
- **Debounce and rate limiting**: merge by `source+event_key+group_key` within a window with occurrence counting; token bucket of 10 per source per 5s; per-plugin daily cap (200); progress updates one row in place by `group_key`
- **Delivery tiers**: P3 native notification + in-app strong alert (breaks through quiet hours), P2 foreground toast / background native, P1 bell only; sound remains controlled by Windows
- **Four-tab bell** ([`NotificationBell.vue`](frontend/src/components/NotificationBell.vue)): All / To-dos / System / Plugins, with `official` folded into System; unread badge, occurrence count, progress bar, internal-route navigation
- **In-app toast host** (new [`NotificationToastHost.vue`](frontend/src/components/NotificationToastHost.vue)): subscribes to `notification:toast`, max 3 items, P3 6s / P2 3s
- **Notification settings card** (new [`NotificationSettingsCard.vue`](frontend/src/components/settings/NotificationSettingsCard.vue)): master switch, source categories, quiet hours, progress persistence, daily cap, daily briefing

### ♻️ Changes

- `NotificationService` is now a thin adapter exposing only read APIs and settings to the frontend; `Push` stays host-internal
- Removed the legacy JSON queue `internal/service/notification_store.go`, replaced by `internal/notification`
- Initial event hooks: index completion/failure, storage snapshot completion, restore queued, maintenance failure, plugin crash circuit breaker

### ✅ Verification

- `go test ./internal/notification/... ./internal/app/... ./internal/service/...` passes; `go test ./...` passes
- `npm run test` passes (9 files, 99 cases); `npm run build` passes
- `wails generate module` refreshed bindings (`model.NotifySettings`, `Get/SetNotifySettings`)

## [v0.9.34] - 2026-11-04

> Resource governance moves to the main app: the Vector workshop's Resources tab is retired, resource mode lives in Settings → General, storage maintenance and backups in Settings → Index, and the plugin keeps only the data plane.

### ✨ Features

- **Single control plane for resource governance** (new [`frontend/src/components/settings/ResourceGovernorCard.vue`](frontend/src/components/settings/ResourceGovernorCard.vue)): Settings → General now hosts the three resource modes plus current gear and reason, polled every 5s; write actions are disabled with a hint while the plugin is stopped
- **Vector storage maintenance and backups in Settings → Index** (new [`frontend/src/components/settings/VectorStorageCard.vue`](frontend/src/components/settings/VectorStorageCard.vue)): prune old versions/compact fragments, create or restore knowledge-base backups, list backups and surface `pending_restart`, reusing the existing `vector.*` hooks
- **Composable extraction** (new [`useVectorGearText.ts`](frontend/src/composables/useVectorGearText.ts), [`useVectorMaintenance.ts`](frontend/src/composables/useVectorMaintenance.ts)): gear/reason copy mapping and the maintenance/backup polling state machine leave the component, which only renders
- **Control relocation** (new [`settings/PowerModeSwitch.vue`](frontend/src/components/settings/PowerModeSwitch.vue)): the mode switch moves from the plugin folder into the settings folder

### ♻️ Changes

- **Plugin Resources tab removed** ([`frontend/src/components/plugins/vector.vue`](frontend/src/components/plugins/vector.vue)): the Vector workshop drops from 6 tabs to 5; `ResourcesTab` mounting and `loadPowerMode` calls removed
- **Inline resource switch removed from the home page** ([`frontend/src/components/IndexComponent.vue`](frontend/src/components/IndexComponent.vue)): the initial full-index progress bar no longer offers mode switching
- Deleted `frontend/src/components/plugins/vector/ResourcesTab.vue` and `frontend/src/components/vector/PowerModeSwitch.vue`, and removed the `resourceTab` strings in both locales

### ✅ Verification

- `cd frontend && npm run build` passes; `npm run test` passes (9 files, 99 cases)
- Global search confirms no leftover references to `ResourcesTab`, `resourceTab`, or the old `PowerModeSwitch` path
- Backend hooks and plugin runtime are untouched, so the control-plane/data-plane boundary stays intact

### 📦 Packaging

- Main app v0.9.33 → **v0.9.34** (`VERSION` / `internal/kernel/kernel.go` / `wails.json`), artifact `release/hechugui-xunji-v0.9.34-portable.zip`

## [v0.9.33] - 2026-11-04

> Unified plugin storage wrap-up: P4 storage doctor/snapshot rollback, P5 shared outbox SDK, P6 history into the main DB. Text history survives reinstalls; images/files keep metadata only.

### ✨ Features

- **Storage doctor and snapshots** ([`internal/data/maintenance.go`](internal/data/maintenance.go), [`internal/app/data_maintenance_service.go`](internal/app/data_maintenance_service.go), [`frontend/src/components/settings/StorageDoctor.vue`](frontend/src/components/settings/StorageDoctor.vue)): inspect legacy-DB coverage and search-projection drift, rebuild projections, create `VACUUM INTO` snapshots, and queue a rollback for the next startup
- **Shared offline queue SDK** (new [`internal/pickup/outbox.go`](internal/pickup/outbox.go)): JSONL append + fsync, torn/dirty line tolerance on read, atomic rewrite by row id, 1s→60s exponential backoff; notes/nav now reuse it
- **History unified sync** (new [`internal/pickup/history_data_sync.go`](internal/pickup/history_data_sync.go)): local writes enqueue outbox → `data.push(history)`; `text/ocr/color/bookmark` bodies go to `plugin_bodies`, `image/file` sync only `kind/path/name/hash` metadata; `data.pull` incrementally restores text history after reinstall
- **History dedup and rev guard** ([`internal/pickup/history.go`](internal/pickup/history.go)): `history` gains `sync_id` (stable across installs so reinstalls/multi-device do not overwrite rows via duplicate auto-increment ids) plus `rev/server_rev` migration; duplicate text refreshes the usage time and enqueues once; lower remote `rev` is skipped so unpushed local edits are not overwritten
- **Clipboard data scope** (`staging/clipboard-v0.1.11/plugin.json`): declares `data_scopes: ["history:rw"]`

### ✅ Verification

- `go test ./...` green; new [`internal/pickup/outbox_test.go`](internal/pickup/outbox_test.go), [`internal/pickup/history_data_sync_test.go`](internal/pickup/history_data_sync_test.go) (torn lines, backoff, text/media split, dedup, remote restore)
- `cd frontend && npm run build` passes

### 📦 Packaging

- Main app v0.9.32 → **v0.9.33** (`VERSION` / `internal/kernel/kernel.go` / `wails.json`), artifact `release/hechugui-xunji-v0.9.33-portable.zip`
- Clipboard v0.1.10 → **v0.1.11** (`staging/clipboard-v0.1.11`, `chajian/clipboard-v0.1.11.zip`), re-import required

### 🔗 Dependencies

- notes **0.8.8**
- vector **0.3.35**
- clipboard **0.1.11**

## [v0.9.32] - 2026-11-04

> Unified plugin storage, P2/P3: `app.db` is now the single source of truth for plugin A-class data. Notes bodies and todos use push + pull, the search index moves into the main DB, and nav's direct projection is removed.

### ✨ Features

- **Large-field body table** ([`internal/data/schema.go`](internal/data/schema.go), schema 1 → 2): new `plugin_bodies(gid, plugin_id, local_id, content, updated_at)` maintained in the same transaction as the row; `data.push` rejects bodies over 8MB ([`internal/data/service.go`](internal/data/service.go))
- **Body-aware push/pull** ([`internal/data/repository.go`](internal/data/repository.go)): existing-row and pull queries `LEFT JOIN plugin_bodies`; `writeBody` upserts non-empty and deletes on empty; soft delete reclaims body and search projection; `sameContent` now compares bodies, so same-rev/different-body is treated as a conflict and backfilled by `local_id`
- **Search projection in the main DB** (new [`internal/data/search.go`](internal/data/search.go), [`internal/search/plugin_items_db.go`](internal/search/plugin_items_db.go)): `plugin_items_fts` (FTS5, unicode61, 8 columns) inside `app.db`, maintained by `data.push` instead of SQLite triggers; note bodies are indexed in `subtitle`
- **Search read path switched** ([`internal/service/search_service.go`](internal/service/search_service.go)): prefer `SearchPluginItemsDB` against `app.db`, with the old `fts_index.db` as fallback
- **One-time legacy migration** ([`internal/kernel/init.go`](internal/kernel/init.go)): legacy `fts_index.db` plugin items are copied into `app.db` at startup (skipped when the target table is non-empty), logging a warning on failure
- **Notes unified sync** (new [`internal/pickup/notes_data_sync.go`](internal/pickup/notes_data_sync.go)): local writes enqueue `outbox.jsonl`, 30s push/pull loop with persisted cursor; first run backfills existing notes as upserts; local outbox wins, higher local `rev` is skipped, remote soft delete removes the local row and Markdown mirror
- **Search projection cleanup on uninstall** ([`internal/plugin/manager_lifecycle.go`](internal/plugin/manager_lifecycle.go)): both RPC cleanup and `app.db` projection cleanup

### 🗑 Removals

- Removed nav's direct projection [`internal/pickup/nav_sync.go`](internal/pickup/nav_sync.go); nav writes go through `data.push`. The "search sync" toggle is preserved in the new [`internal/pickup/nav_search_toggle.go`](internal/pickup/nav_search_toggle.go)

### ✅ Verification

- `go test ./...` green; new tests in [`internal/data/bodies_test.go`](internal/data/bodies_test.go), [`internal/data/search_test.go`](internal/data/search_test.go), [`internal/pickup/notes_data_sync_test.go`](internal/pickup/notes_data_sync_test.go)
- `node --check cmd/notes/assets/app.js` passes

### 📦 Packaging

- Main app v0.9.31 → **v0.9.32** (`VERSION` / `internal/kernel/kernel.go` / `wails.json`), artifact `release/hechugui-xunji-v0.9.32-portable.zip`
- Notes v0.8.7 → **v0.8.8** (`staging/notes-v0.8.8`, `plugin.json` adds `data_scopes: ["notes:rw"]`)

### 🔗 Dependencies

- notes **0.8.8**
- vector **0.3.35**
- clipboard **0.1.10**

## [v0.9.31] - 2026-11-03

> Retrieval loop fixes: citation numbers no longer drift, provenance questions use exact matching, and long queries stop recalling across domains; idle incremental rescan added for office documents and media files

### 🐞 Fixes

- **Citation numbering** (new [`ai_turn_citations.go`](internal/service/ai_turn_citations.go)): per-turn collector so numbers only grow across turns; out-of-range `[来源N]` stripped, and no citations attached when the AI explicitly says nothing was found locally
- **Provenance questions routed to semantic generalization**: new `IntentCitation`; queries like "where is this from" skip semantic retrieval
- **Long-query cross-domain false positives**: the semantic floor adapts to query length (0.55 for ≥20 characters)
- **Generic words flooding media**: the media channel skips queries over 20 characters and cancels in-flight requests
- **Missing category counts / blank loading state**: search results carry `file_count`, shown on the Files tab; loading state is now a skeleton

### ✨ Features

- **Idle incremental rescan**: fsnotify only covers runtime events, so startup and newly watched directories now get idempotent mtime-based rescans; runs only after ≥2 minutes idle or while the screen is locked, and pauses immediately when the user returns; copying a whole folder pushes its existing files

### 📦 Packaging

- Main app v0.9.30 → **v0.9.31** (`VERSION` / `internal/kernel/kernel.go` / `wails.json`), artifact `release-test/hechugui-xunji-v0.9.31-test-portable.zip`
- vector 0.3.35 needs no rebuild (all changes are in the main app)

### 🔗 Dependencies

- vector **0.3.35**
- clipboard **0.1.10**

## [v0.9.30] - 2026-11-03

> Retrieval accuracy and index-coverage work: a relevance gate suppresses unrelated hits, coverage reports expose index gaps, and dead letters are persisted instead of silently dropped. Ships with vector 0.3.35; clipboard 0.1.10 fixes resident memory growth and adds three retention tiers.

### 🐞 Fixes

- **Unrelated recall**: single-character OR fallback now requires 40% coverage plus an exact Latin model-number hit; the semantic floor is extracted into `relevanceFloorScore` so the 0.30–0.42 branch does not become dead code
- **Invisible index gaps**: new `vector.coverage_report` hook and `[VectorPlugin] Coverage report` log (candidates/indexed/missing/deadletter); remote mode explicitly reports `media_scan_skipped`
- **Silent terminal failures**: dead-letter JSONL persistence with debounced atomic writes (new [`deadletter.go`](internal/plugin/impl/vector/deadletter.go))
- **Stuck rebuild pipelines**: new watchdog ([`rebuild_pipeline_watchdog.go`](internal/plugin/impl/vector/rebuild_pipeline_watchdog.go))
- **Health-check false negatives**: 2s → 5s with a recorded reason, so rebuilds are not mistaken for an unavailable plugin
- **Clipboard resident memory growth** (plugin 0.1.10): byte-capped thumbnail cache, bounded image decoding, and list/UI release when hidden to tray

### ✨ Features

- **Clipboard retention tiers**: 50 / 200 / 500 (default 50) with memory/disk guidance in settings
- **Split RAG answers**: single-document answers separate "local material" from "general knowledge" (the latter marked as general advice)

### 📦 Packaging

- Main app v0.9.29 → **v0.9.30** (`VERSION` / `internal/kernel/kernel.go` / `wails.json`), artifact `release-test/hechugui-xunji-v0.9.30-test-portable.zip`
- Vector 0.3.34 → **0.3.35**, lite package `chajian/vector-v0.3.35-lite.zip` first (full package pending)
- Clipboard 0.1.9 → **0.1.10**, artifact `chajian/clipboard-v0.1.10.zip`

### 🔗 Dependencies

- Vector **0.3.35**
- Clipboard **0.1.10**

## [v0.9.29] - 2026-11-02

> Smart AI-panel layout flow: the search page turns intent-driven — AI routing/analyzing automatically enters the chat layout, split columns animate over 0.35s, the stack overlay collapses into a fixed-height bar, the panel stays mounted to kill remount flicker, and pure search results get a "✨ Let AI summarize" nudge. Frontend-only; zero backend changes.

### ✨ Features

- **Intent layout state machine** ([`useSearch.ts`](frontend/src/composables/useSearch.ts)): new `aiManualPin` (user-pinned) and a single source of truth `isIntentChat = aiRouted || ai.analyzing || aiManualPin` (priority pin > analyzing > routed); `executeSearch` and `markAIFallback` clear the pin; layout components no longer keep private collapsed state
- **One-click summarize nudge** ([`ResultHeader.vue`](frontend/src/components/search/ResultHeader.vue)): when pure search results are ready and the AI panel is closed, the header shows a dashed pill "✨ Let AI summarize these {count} results" (28px control family, visuals aligned with ai-fallback-banner: dashed primary border, hover solid + primary-light); clicking runs `summarizeResults()` — top 20 results plus the query are sent through `askAIWithPreflight`, opening and pinning the AI panel
- **AI panel collapsed bar** ([`AIChatPanel.vue`](frontend/src/components/AIChatPanel.vue)): when collapsed in stack mode a 44px bar header renders (title + ⌃ expand + × close, reusing the existing `.ai-panel-head` styles, zero new CSS); new `collapsed` / `scrollInternal` props and an `expand` event; the component keeps no private state

### ⚡ 优化 / Interaction

- **Split column-width transition** ([`SearchLayout.vue`](frontend/src/layouts/SearchLayout.vue)): `grid-template-columns` animates over 0.35s with cubic-bezier; the collapsed column uses `minmax(0,0fr)` with `column-gap` animating to 0 (a bare 0fr gets stretched by content min-width, and a leftover gap remains otherwise); content visibility flips after 0.35s so text doesn't reflow while squeezed
- **Stack fixed-height collapse** ([`SearchComponent.vue`](frontend/src/components/SearchComponent.vue)): the AI slot is now permanently mounted (v-if empty placeholder removed) and driven by an `.is-collapsed` class — container height 46vh ↔ 44px with overflow hidden, eliminating state loss and remount flicker of unmount-style toggling
- **In-panel scroll following**: with stack's fixed height the page-level follow-scroll no longer works; AIChatPanel's new `scrollInternal` auto-scrolls the panel body to the bottom on new replies only when already near the bottom (<64px), respecting the user reading upward
- **Motion accessibility**: all split/stack transitions degrade to instant switches under `prefers-reduced-motion: reduce`

### 🌐 i18n

- zh-CN / en-US in sync: added `search.aiSummarizeResults` ({count} interpolation) and `app.aiPanelExpand`; removed unreferenced dead keys `search.splitPlaceholderHint` / `splitPlaceholderAIDisabled`

### ✅ Verification

- Frontend `npm run build` (vite) passes; `go build ./internal/kernel` passes after the version sync
- Manual checks: smooth split collapse/expand with no leftover gap; stack 46vh↔44px clipping and bar expand/close; summarize button appears only for pure results with the panel closed, click opens + pins the panel and a new search unpins; auto-scroll only near the bottom; en-US strings complete; instant transitions under reduced motion

### 📦 Packaging

- Main app v0.9.28 → **v0.9.29** (`VERSION` / `internal/kernel/kernel.go` / `wails.json` synced); frontend-only, zero backend changes, no new distribution package

## [v0.9.28] - 2026-11-02

> Root-cause fix for the LanceDB disk blow-up (544GB): three defects in the dependency-dll upgrade chain (upgrade short-circuited by the re-entry guard / dll locked so the overwrite failed / version record written in the wrong order) are all fixed, plus a new main-app-side runtime auto-upgrader for dependencies — "stop plugin → swap dll → restart plugin" done entirely inside the app with zero customer action. Ships with Smart Workshop v0.3.34.

### 🐞 Fixes

- **LanceDB disk usage 544GB (root cause)**: LanceDB is append-only storage — add/delete/indexing all produce new versions, and old version files are only physically removed after `cleanup_old_versions`. Customer dlls were stuck on an old build (missing the `simple_lancedb_table_cleanup` export) due to the three defects below, so cleanup was a no-op and historical version files accumulated forever
  - Upgrade short-circuited by the re-entry guard ([`internal/plugin/impl/vector/lancedb_runtime.go`](internal/plugin/impl/vector/lancedb_runtime.go)): `ensureLanceDBDLL` returned as soon as the dll was in place, so overwrite upgrades never reached the download step; it now distinguishes "first install" from "overwrite upgrade" via `needUpgrade` and performs one corrective upgrade when the version record is missing
  - dll locked by the FFI load (Windows sharing violation): overwriting the old dll always failed; the download now lands as `.pending` for a deferred swap, and `applyPendingLanceDBDLL` (early in `manager_lifecycle.go` Start) completes "delete old → rename → write version record" after the plugin restarts; the version is staged in `version.pending` and only promoted when the swap succeeds, eliminating the "version recorded but dll still old" deadlock
  - The new dll is validated with a `LoadLibrary` probe before landing (corrupt/wrong-architecture files surface early; the library is freed right after)
- **Maintenance probe self-healing** ([`internal/plugin/impl/vector/index/lancedb_maintenance.go`](internal/plugin/impl/vector/index/lancedb_maintenance.go)): new `SetRuntimeUpgradeHook` / `fireRuntimeUpgrade` — when the `hasProc` probe finds the table-cleanup function missing (old dll), the upgrade callback fires and the running instance heals itself; hooks injected in [`manager_config.go`](internal/plugin/impl/vector/manager_config.go) / [`manager_multimodal.go`](internal/plugin/impl/vector/manager_multimodal.go), `pending_upgrade` state exposed via `manager_state.go`

### ✨ Features

- **Main-app-side LanceDB dependency auto-upgrader** (new [`internal/kernel/lancedb_dep_upgrader.go`](internal/kernel/lancedb_dep_upgrader.go), mounted in [`background.go`](internal/kernel/background.go)): starts 2 minutes after launch, then patrols every 6 hours. The upgrade source prefers a `.pending` package already downloaded by the plugin (no download, 30s size-stability check), otherwise it checks the marketplace version and downloads; the core swap `swapLanceDBDLL` — `StopLoadedPlugin` (idempotent, guards against the watchdog racing a restart; dll unlocked on return) → delete old dll → copy to `.upgrading` → atomic same-volume rename → write version record → `StartLoadedPlugin`. The dll is only locked by the vector plugin subprocess, so the main app can complete the file swap; existing customers (0.3.33 + old dll) are fixed automatically after upgrading the main app, with zero manual steps

### ✅ Verification

- Repo-wide `go build ./...` passes; the main app does not import vector plugin packages (avoiding linking plugin cgo code) and defines its own constants
- Simulated old-dll + missing-version-record scenario: the main-app upgrader completes the full "stop plugin → swap dll → restart plugin" chain; the plugin-side locked-dll `.pending` swap and `version.pending` write order verified

### 📦 Packaging

- Main app v0.9.27 → **v0.9.28** (`VERSION` / `internal/kernel/kernel.go` / `wails.json` synced)
- Test build `release-test/hechugui-xunji-v0.9.28-test-portable.zip` (`-tags localimport,devlog`)
- Smart Workshop v0.3.33 → **v0.3.34**: `chajian/vector-v0.3.34.zip` (full) / `chajian/vector-v0.3.34-lite.zip` (lite)

## [v0.9.27] - 2026-11-02

> Knowledge-base slimming and dynamic chunking: automatic LanceDB old-version cleanup, logical snapshot backup/restore, chunk parameters derived from model capabilities instead of hard-coded values (BGE defaults to 300 chars), and adaptive weight tilting in hybrid search. Ships with Smart Workshop v0.3.33.

### ✨ Features

- **Logical snapshot backup/restore** (new [`internal/plugin/impl/vector/hook_backup.go`](internal/plugin/impl/vector/hook_backup.go)): `vector.backup_create` flushes, runs `compact + cleanup_old_versions`, then asks the main process via ParentRPC to export a consistent SQLite snapshot with `VACUUM INTO`, and packs `vector_storage` plus the snapshot into a zip with a manifest (format version / dimension / model name / row count), keeping the latest 2; `vector.backup_restore` validates the manifest, extracts to `backups/.restore_staging`, and the main process swaps the data early on next startup, renaming old data to `.retired` to avoid Windows file locks
- **LanceDB storage maintenance** (new [`internal/plugin/impl/vector/index/lancedb_maintenance.go`](internal/plugin/impl/vector/index/lancedb_maintenance.go)): `cleanup_old_versions` after rebuilds, automatic incremental merges and bulk deletes; `compact_files` every 5,000 writes; cleanup on plugin startup; nightly/idle scheduled maintenance; manual "compact / rebuild" entry in the Resources tab
- **Dynamic chunk parameters** (new [`internal/plugin/impl/vector/embed/chunk_params.go`](internal/plugin/impl/vector/embed/chunk_params.go)): `DetectModelMaxTokens` reads config.json/tokenizer_config.json metadata and `CalculateChunkParams` derives chunkSize/overlap from 80% of the maximum context plus a language factor; priority is "user override > model metadata > built-in known model rule > conservative 256-token default"; detection cap raised to 2^21 and chunk cap to 2,600 chars; BGE defaults to 300 chars / overlap 40
- **Adaptive weight tilting in hybrid search** ([`internal/execution/search/hybrid_search.go`](internal/execution/search/hybrid_search.go)): when semantic hits ≥3, Top1 ≥0.90 and the Top1-Top3 gap ≤0.02, keyword weight doubles and semantic weight halves as a fallback, covering pure-English cases with weak semantic separation; pure semantic mode is unaffected
- **Chunk parameter visibility** ([`TextVectorTab.vue`](frontend/src/components/plugins/vector/TextVectorTab.vue) / [`ImportPreviewModal.vue`](frontend/src/components/plugins/vector/ImportPreviewModal.vue)): the text-vector tab shows the active chunk window and its source, a yellow warning after edits ("rebuild required for existing files"), and the current chunk size next to the rebuild button; advanced settings in the custom-model import dialog are collapsed by default and only shown when metadata cannot be read; a multilingual-model hint appears when bge-small-zh is in use
- **Blacklist alignment** ([`internal/plugin/embedrules/embedrules.go`](internal/plugin/embedrules/embedrules.go)): rules now match the plugin-side filter exactly, adding system directory segments, blocking all `.log` files, and logging the filtered file count

### 🐞 Fixes

- Clarified that chunk parameter changes only affect future indexing; existing files require "Rebuild index" to use the new window, with an explicit UI warning
- Fixed custom models falling back to 512 tokens when metadata is unreadable; they now degrade to the conservative 256-token default

### ✅ Verification

- `go build ./...`, relevant unit tests and frontend `npm run build` pass
- End-to-end Top1 hit-rate validation for PDF/DOCX/XLSX/PPTX with 300-char chunks passed; confirmed bge-small-zh's weak semantic separation on pure-English PDFs is covered by the adaptive weight tilting fallback

### 📦 Packaging

- Main app v0.9.26 → **v0.9.27** (`VERSION` / `internal/kernel/kernel.go` / `wails.json` synced)
- Test build `release-test/hechugui-xunji-v0.9.27-test-portable.zip` (`-tags localimport,devlog`)
- Smart Workshop v0.3.32 → **v0.3.33**: `chajian/vector-v0.3.33.zip` (full) / `chajian/vector-v0.3.33-lite.zip` (lite)

## [v0.9.26] - 2026-11-01

> Large-file pipeline P0: size gates moved from "whole file" to per-shard boundaries, page-level and per-zip-entry streaming, progressive indexing with crash-resumable cursors, a chunk text store with retrieval backfill, media down-scaling, and end-to-end index progress events. Ships with Smart Workshop v0.3.32.

> 📌 **Version note**: v0.9.23 / v0.9.24 / v0.9.25 were intermediate builds during this P0 work with no separate package or changelog entry; their changes are folded into this release.

### ✨ Features

- **Chunk text store `file_chunks`** (new [`internal/search/chunk_store.go`](internal/search/chunk_store.go)): bound to the existing `fts_index.db`, `(file_id, chunk_index)` links vector ordinals to text with `page_num` / `ts_start_ms` / `ts_end_ms` / `source`; includes `UpsertChunks` (500 rows per transaction), `GetChunks`, `SearchChunks` (FTS5 + bm25), `DeleteChunksByFile`, `PruneOrphanChunks`, `ChunkStats`. `fts.go` adds the DDL plus a separate `chunk_schema_version`, and `DeleteByPath` cascades chunk deletion
- **Plugin → host chunk upload** ([`internal/event/topics.go`](internal/event/topics.go) / [`internal/kernel/background.go`](internal/kernel/background.go) / [`internal/service/chunk_ingest.go`](internal/service/chunk_ingest.go)): new batched `vector:chunks` event (≤200 rows or ≤1MB); ingestion failures only log and never block indexing
- **Page-level streaming** (new [`extract/page_stream.go`](internal/plugin/impl/vector/extract/page_stream.go) / [`extract/pdf_cli.go`](internal/plugin/impl/vector/extract/pdf_cli.go)): `ExtractPagesIncremental` emits `PageChunk{PageNum,Text}` in 50-page batches under time/byte budgets; uses `pdftotext` when available (timeout kill, automatic fallback to pure Go)
- **Per-entry zip streaming** (new [`extract/zip_stream.go`](internal/plugin/impl/vector/extract/zip_stream.go)): `WalkOfficeEntries` never unpacks the whole archive and skips `word/media/`, `ppt/media/`, `xl/media/`; limits are now "single entry ≤64MiB + 16MiB of text", exceeding entries are skipped and marked `partial`
- **Progressive indexing with resume** (new [`index_cursor.go`](internal/plugin/impl/vector/index_cursor.go) / [`doc_progressive.go`](internal/plugin/impl/vector/doc_progressive.go)): one JSON cursor per file (atomic `tmp+rename`, invalidated by `size+mtime` fingerprint, dual `NextChunk`/`NextTSMs`), advanced strictly after "text stored → embedded → range written back"; docs run in 50-page/50-chunk batches, full rebuilds merge out-of-order worker completions via a contiguous watermark and persist every 50 chunks; media resumes by timestamp so finished windows skip transcode/ASR and persist about once a minute
- **Media down-scaling** ([`internal/media/ffmpeg.go`](internal/media/ffmpeg.go) / [`media_pipeline.go`](internal/plugin/impl/vector/media_pipeline.go)): embedded subtitle tracks are indexed cue by cue (zero ASR); otherwise 10-minute ASR windows; frame extraction uses scene detection and only fills silent intervals
- **Retrieval backfill** ([`internal/service/ai_search.go`](internal/service/ai_search.go) / [`internal/service/ai_material.go`](internal/service/ai_material.go) / [`internal/service/chunk_reader.go`](internal/service/chunk_reader.go)): `search_files` returns the matching `page N · snippet` directly and only falls back to parsing the file when no chunk exists; KB placeholder chunks and the FTS fallback query the chunk store first; text/frame chunks of the same file within 30s merge into one source
- **Index progress events** ([`internal/event/topics.go`](internal/event/topics.go) / [`frontend/src/composables/vector/useVectorIndexControl.ts`](frontend/src/composables/vector/useVectorIndexControl.ts)): new `index:progress` event (`queued|probing|extracting|indexing|done|partial|failed` + `k/n` + percent), throttled to 200ms, with polling kept as a fallback
- **KB import feeds `file_chunks`** (new [`rag/chunk_sink.go`](internal/plugin/impl/vector/rag/chunk_sink.go)): `ParseDocumentWithPages` records per-page line ranges for PDFs, and KB chunks are uploaded as `source=text` with page numbers

### ⚡ Performance

- **Size gates moved inward** ([`extract/doc_extract.go`](internal/plugin/impl/vector/extract/doc_extract.go) / [`extract/doc_preview.go`](internal/plugin/impl/vector/extract/doc_preview.go) / [`embed/embed_text.go`](internal/plugin/impl/vector/embed/embed_text.go) / [`rag/chunk_service.go`](internal/plugin/impl/vector/rag/chunk_service.go)): `MaxOfficeDocRawBytes` now only guards whole-file entry points; PDF/OOXML parsing and KB import are no longer rejected by total file size
- **Relevance circuit breaker** trims the long tail when semantic scores drop off a cliff
- **Media intent short-circuit**: new `isMediaQuery` makes long plain-text queries skip media vector comparison entirely

### 🐞 Fixes

- Unified office-document support between `ParseDocument` and the incremental pipeline (KB import previously rejected PDF/Word/Excel/PPT)
- Fixed Windows process memory/IO stats missing a handle wrapper (`currentProcessHandle()`)

### ✅ Verification

- `go build -p 1 ./internal/plugin/impl/vector/... ./internal/search/... ./internal/service/...` passes; `gofmt -l` reports nothing for all touched files
- Large-file fixture tests (`P0_LARGE=1`, peak RSS < 1.5GB via `K32GetProcessMemoryInfo` on Windows): 500MB PDF first 50 pages in **49ms**, all 200 pages in **284ms**; 2GB PPTX text extraction in **16ms**, **0MB** read from disk, `ppt/media` **never decompressed**
- New unit tests cover cursor persistence/invalidation/resume clamping/out-of-order watermarks, 50-page and 50-chunk batching, and KB chunk upload with page mapping; `go test` hit a linker OOM on this machine, so execution results are pending a restart
- ⚠️ Real-video acceptance (zero whisper with subtitles / 10-minute windows without) still needs a real `exe` run; no package was rebuilt in this release

### 📦 Dependencies

- Smart Workshop v0.3.32: resumable cursors, KB chunk upload, whole-file gate removal (not repackaged)

## [v0.9.22] - 2026-11-01

> Four plugin-stability and log-observability fixes: no more Markdown refresh spin, traceable media cleanup, no more killing the old plugin during a local-import upgrade, and no hard rejection while a plugin is still starting

### 🐞 Fixes

- **Markdown refresh spin** ([`md_refresh.go`](internal/plugin/impl/vector/md_refresh.go)): failures were decided solely by `cur.Exists` and the same files were re-queued forever, spamming `0/8 file(s) re-indexed this round, 8 re-queued`. Each miss now logs `file not re-indexed: <path> | reason=<why>` (stat failed / directory / zero-byte / not indexable / rejected by content check / skipped while parsing-embedding), a file is dropped after 3 consecutive failures with an `error` entry, and the summary reads `%d/%d re-indexed, %d re-queued, %d abandoned`
- **Silent media cleanup** ([`processor.go`](internal/plugin/impl/holomedia/processor.go)): `discardMissing` now records the absolute path and reason (`stat 失败（文件已被删除或移动）: ...`) into the aggregate, and `flushTaskLog` emits one debug line per item; the 5-second window keeps a single summary line so logs stay quiet
- **Local-import upgrade killed the running plugin** ([`local_import.go`](internal/plugin/local_import.go) / [`remote_process.go`](internal/plugin/remote_process.go)): import used to `taskkill /F /IM` any matching binary unconditionally, so a running plugin exited with `exit status 1` and was reported as `Plugin process exited unexpectedly`. Leftovers are now cleaned only for unregistered plugins, registered ones stop gracefully: `Stop()` closes RPC, waits up to 3 seconds (`waitProcessExit`) and only then cancels/kills, with `stopRequested` separating a requested stop from a crash
- **Plugin-side stop guard** ([`host.go`](internal/plugin/host.go)): `Stop` is wrapped in `stopPluginSafely()` (panic → `error` log, returns `nil`), and `Serve` has an outer recover, guaranteeing exit code 0 on a stop request
- **Search rejected while the plugin was starting** ([`manager_hooks.go`](internal/plugin/manager_hooks.go) / [`manager_lifecycle.go`](internal/plugin/manager_lifecycle.go) / [`manager_circuit_breaker.go`](internal/plugin/manager_circuit_breaker.go)): `QuickCheck` only accepted `StateRunning`, so during model loading (`StateLoaded`) it answered `rag.search_all call rejected: plugin not alive or heartbeat expired`. A startup timestamp plus `waitPluginStartup` (up to 5 s, 250 ms polling, heartbeat refreshed once `StartLoadedPlugin` succeeds) keeps the call waiting instead of rejecting, and the fallback message is now "智能引擎正在启动中，请稍候重试（模型加载需要数秒）"

### 📦 Dependencies

- **智能工坊 v0.3.30**: Markdown refresh backoff plus stop-time panic guard; the full variant bundles BGE / CLIP / ggml models with FFmpeg and whisper.cpp, the lite variant ships only the plugin and `onnxruntime.dll`
- **全息媒体库 v0.1.10**: cleanup of deleted media now logs absolute paths and reasons

### ✅ Verification

- `go build ./...` passes; `go test ./internal/plugin/...` all green (`plugin` 77.8 s, `impl/vector` 39 s, `impl/holomedia`, `impl/album`, `embedrules`, `impl/vector/{index,llm,rag,embed}`)
- Write-up: [`docs/插件稳定性与日志可观测性四项修复_v1.0.md`](docs/插件稳定性与日志可观测性四项修复_v1.0.md)
- Artifacts: `release-test/hechugui-xunji-v0.9.22-test-portable.zip` (18,846,501 B; main app 32,694,784 B + `onnxruntime.dll` 14,677,528 B); vector `chajian/vector-v0.3.30.zip` (896,949,467 B, 16 entries) and `chajian/vector-v0.3.30-lite.zip` (11,482,117 B); holomedia `chajian/holomedia-v0.1.10.zip` (3,470,515 B)

## [v0.9.21] - 2026-11-01

> Marketplace now accepts large plugin packages: 智能工坊 v0.3.29 bundles BGE / CLIP models (~1.1 GB), so the 512 MB install cap is lifted

### ✨ Features

- **Large plugin package install** ([`marketplace.go`](internal/plugin/marketplace.go) / [`marketplace_verify.go`](internal/plugin/marketplace_verify.go) / [`marketplace_extract.go`](internal/plugin/marketplace_extract.go)): new `maxPluginZipSize` (2 GB) decoupled from the extraction limits (512 MB per file / 2 GB total), so download and signature verification no longer reject model-bundled packages; the marketplace HTTP client timeout is raised from 5 to 30 minutes to avoid false timeouts on slow links
- **智能工坊 v0.3.29** (shipped alongside): bundles `models/bge` (BGE-small-zh-v1.5 int8) and `models/clip` (CLIP ViT-B/32), text and image vectors work right after install

### ✅ Verification

- `go build ./...` passes; `go test ./internal/plugin/`, `./internal/plugin/impl/vector/...`, `./internal/media/` all green
- Plugin-side check: bundled directories load BGE (512-d) and CLIP (512-d normalized image/text) directly, no download needed
- Artifacts: `release/hechugui-xunji-v0.9.21-portable.zip` (18,834,348 B, main app 32,663,040 B + `onnxruntime.dll`); vector plugin `chajian/vector-v0.3.29.zip` (896,946,826 B, 16 entries, ~1177 MB extracted, largest file 487.6 MB — within the extraction limits)

## [v0.9.20] - 2026-11-01

> Audio/video vectorization wrap-up: chunk IDs restored to real paths everywhere, search results show the matched time range; 智能工坊 v0.3.28 bundles FFmpeg / whisper.cpp / ggml model

### ✨ Features

- **Matched time range** ([`chunkid.go`](internal/media/chunkid.go) / [`semantic_search.go`](internal/execution/search/semantic_search.go) / [`FileResultList.vue`](frontend/src/components/search/FileResultList.vue)): when a semantic hit comes from a chunk in `hechugui_multimodal`, the result card appends "Matched segment 03:15-03:45". The range travels through `SemanticSearchOutcome.Chunks` → hybrid-search cache → `FileInfo.MediaChunk`, leaving the `VectorStore` map contract untouched
- **Chunk ID canonicalization**: `media.CanonicalFileID` is now the single exit point on the retrieval side (pure-vector fallback, hybrid search, plugin RAG `searchMainIndex`), fixing chunk IDs (`<path>#av#a#3#90000-120000`) leaking into the UI as non-existent paths
- **Frame timeline fix** ([`ffmpeg.go`](internal/media/ffmpeg.go)): the `fps=1/N` filter numbers its first output frame from 1, so the start offset is now `(idx-1)×N` seconds instead of mislabelling the first frame as second N
- **ASR model resolution** ([`transcriber.go`](internal/media/transcriber.go)): new `ResolveASRModel` probes "explicit config → plugin `models/` → plugin `bin/` → `_asr` download dir"; the transcriber dropped `-np` (unsupported by whisper.cpp v1.5.4) and passes `-l auto` explicitly, since the default `en` would decode Chinese audio as English
- **Media temp cleanup** ([`manager_lifecycle.go`](internal/plugin/impl/vector/manager_lifecycle.go)): plugin startup removes leftover PCM / frame files from an unclean exit

### 📦 Dependencies

- The 智能工坊 package now ships `bin/ffmpeg.exe` (6.1.1 GPL static build), `bin/whisper-cli.exe` + `bin/whisper.dll` (whisper.cpp v1.5.4), `models/ggml-small.bin` (465 MB) and `LICENSES/` (GPLv3, MIT, third-party notices) — no external tooling required from users

### ✅ Verification

- `go build ./...` passes; `go test ./internal/media/ ./internal/execution/search/` green
- Manual check with the bundled binaries: `ffmpeg.exe` produced a 16 kHz mono PCM (12 s → 384,152 B) and `fps=1/5` frames at 0 s / 5 s; `whisper-cli.exe` + `ggml-small.bin` transcribed successfully with the exact arguments the plugin uses
- Artifacts: `release/hechugui-xunji-v0.9.20-portable.zip` (main app + `onnxruntime.dll`); vector plugin `chajian/vector-v0.3.28.zip` (466 MB)

## [v0.9.19] - 2026-11-01

> "Save to Wiki" for AI replies: one-click knowledge base write with incremental indexing; dead-code and unused-import cleanup

### ✨ Features

- **Save to Wiki** ([`useWikiSink.ts`](frontend/src/composables/useWikiSink.ts) / [`wiki_sink.go`](internal/service/wiki_sink.go)): a ghost button at the bottom of each AI answer (next to references) calls `AIService.SinkWiki` → `WikiSinkService`, which runs a Top-1 RAG duplicate check (threshold 0.85). On a hit it returns a conflict summary and the UI offers Overwrite / Append / New; otherwise it creates a knowledge base document directly
- **Automatic title derivation**: skips fenced code blocks, pure-symbol lines and filler openers ("Sure", "Here is", …), truncates the first valid line at 30 characters with an ellipsis, and falls back to `Wiki_20261101_1030`
- **Index linkage**: writes go through the idempotent `doc_id` upsert of `rag.create_document`, so the plugin deletes the document's old chunks and re-chunks + re-embeds only that document — effectively "incrementally index the new article immediately". `vector.sync` is intentionally not sent: it targets the main file index (`hechugui_files`, keyed by disk path) and would create a ghost entry for a knowledge base document
- **Feedback loop**: success toast "Saved to knowledge base [xxx]" is clickable; it refreshes the knowledge base list before opening the document. Without a selected knowledge base it shows "Please select a knowledge base first" and aborts (backend `need_kb` fallback). The button switches to a disabled "Saving…" state to prevent duplicate writes

### 🧹 Cleanup

- **Dead-code batches 1/2**: removed 7 file-level orphans and ~73 uncalled functions; fixed the `qdrant_engine.vue` timer leak (missing `onUnmounted` cleanup); dropped unused imports in `App.vue` / `useAIStream.ts`

### ✅ Verification

- `go build ./...`, `go test ./internal/app ./internal/service`, `npm run build` all green
- Artifacts: `release/hechugui-xunji-v0.9.19-portable.zip` (main app + `onnxruntime.dll`); vector plugin `chajian/vector-v0.3.27.zip`

## [v0.9.17] - 2026-11-01

> Vector routing finalized: text → BGE, images → CLIP, EG2 for audio/video only; AI tool `top_k` string parsing fixed

### 🐞 Fixes

- **Text-to-image search 2.2s latency fixed**: with `multimodal_mode=eg2`, the `SearchMedia` image channel was routed to the EG2 text tower via `multimodalImageActive()` (~2.2s per query). Text-to-image search, image-to-image search and image indexing now hard-route to CLIP (ViT-B/32) + `hechugui_images`; EG2 no longer participates in any image path
- **Text path locked to BGE**: `vector.index` / `vector.search` / `vector.sync` no longer divert to EG2 and are fixed to BGE-small-zh-v1.5 + `hechugui_files`
- **EG2 boundary tightened**: `hechugui_multimodal` is reserved for audio/video background indexing only; the vision tower is no longer loaded and any legacy `vision` modality is ignored; the `hechugui_multimodal_image` path is removed (plugin v0.3.26)
- **AI tool `top_k` compatibility**: the `search_media` `top_k` schema is now integer, and a new `flexInt` parser accepts `8` / `"8"` / `8.0`, fixing "参数解析失败" when a model returns a string

### ✅ Verification

- `go build ./...` passes; `go test -p 1 ./internal/plugin/impl/vector/... ./internal/service/... -count=1` all green
- Packaged with vector plugin v0.3.26 and main app v0.9.17 test build

## [v0.9.16] - 2026-10-31

> OpenClaw optional capability removed; AI assistant is fully local again; three core settings UX improvements

### 🔥 Removal

- **OpenClaw removed end-to-end** (backend + frontend + bundled FAQ): the runtime downloader / `npm install openclaw` manager, the `openclaw agent --local` task pipeline, the `openclaw` FC tool with its risk-confirmation flow, the `OpenClawEnabled` switch and its settings section are all gone. The AI assistant core (chat / tool calls) never depended on it, so nothing breaks
- **Files deleted**: `internal/service/openclaw_runtime.go`, `openclaw_model_config.go`, `ai_openclaw_task.go`, `internal/app/faqdata/09-AI助手与OpenClaw/`, `frontend/src/components/OcRiskConfirmDialog.vue`
- **Cleanup**: all `oc*` strings and styles removed from `settingsNav` / `App.vue` / i18n (zh-CN + en-US) / `app-shell.css`; `openclaw_id` dropped from `useModelSettings`; the vector plugin identifier `openClawSystemPrompt` renamed to `assistantSystemPrompt` (historical changelog entries kept)

### 🎨 UI

- **About page centered**: `.about-card` now uses `margin: 0 auto` with `max-width: 680px`, fixing the left-aligned card with a large empty area on wide screens
- **Notification settings merged**: the standalone "Notification settings" sidebar entry is removed; the daily briefing toggle and hints live in "General settings", and the message-center footer button now jumps to General settings
- **Sidebar version removed**: the duplicated "vv0.9.16" (an extra `v` prepended to a version string that already starts with `v`) is gone from the settings sidebar; version info now lives only on the About page
- **LLM grouped by role**: the LLM page is split into "Chat / Reasoning", "Vision / Multimodal (OCR)" and "Base vector models (Rerank / Embedding)" sections with titles and hints; the auto-failover switch sits in the chat group and is explicitly scoped to that group only
- **Add-model dialog**: widened from 560px to 800px with a 3-column adaptive provider grid and `min-height: 0`, so no scrollbar appears at common window sizes
- **Media library directory blacklist**: full-path prefix entries (e.g. `D:\Trae CN`) are now supported, so an app install folder can be pasted to exclude the whole tree; single-segment name matching still works
- **Media library system-level exclusions**: mirroring a phone gallery, app/game install directories (Program Files, AppData, Steam/WeGame/Epic/Blizzard libraries, `rail_apps`), game engine asset folders (`Prefab`, `Paks`, `Cooked`, `StreamingAssets`, …) and UI asset names (logo/icon/sprite) are now non-disableable rules, so bundled textures, sound effects and cutscene videos never enter the library; previously mis-indexed records are re-filtered automatically on plugin start
- **Media filter page compacted** ([`MediaFilterSettings.vue`](frontend/src/components/MediaFilterSettings.vue)): width opened from `max-width: 760px` to `100%` (parent padding governs); "size & volume limits" now sits in a two-column grid; the four rule filters became an accordion (only keywords expanded by default, with configured item counts on each title and the scope select moved onto the title row); textareas lost `rows="4"` and are clamped to 60–150px with `field-sizing: content`; cards use `compact` padding and label/control gaps shrink from 16px to 8px/4px
- **Smart Workshop resources tab state machine fixed** ([`ResourcesTab.vue`](frontend/src/components/plugins/vector/ResourcesTab.vue)): running state now uses the host's `pluginActuallyRunning` as the single source of truth, so the "running on top, not running below" contradiction is gone; the `--status-danger` warning and disabled mode radios appear only when the process truly stops; gear info becomes a "Currently running / Reason" panel on `--bg-muted` separated from the fallback note by a `--border-subtle` dashed divider; gears refresh silently every 5s and show "Waiting to start" while stopped
- **Gear terminology unified**: the four user-facing gears are `Paused → Paused` / `Eco → Eco scheduling` / `Normal → Balanced scheduling` / `Turbo → Performance scheduling`; "Normal scheduling" wording is retired and backend `gear_reason` tokens are translated into human-readable copy (e.g. "You are active (idle 83s), performance mode is in effect, full speed kicks in after 180s away from the computer")
- **i18n**: added `llmGroupChat` / `llmGroupVision` / `llmGroupVector` with hints; added `filterCardLimit` / `filterCardRules` / `filterCardMaintenance` / `filterScopeLabel` / `filterSaveReevaluate` / `filterReevaluating` / `filterCountItems` and `powerModeGearCurrent` / `powerModeGearReasonLabel` / `powerModeReason*` (zh-CN + en-US)

### ✅ Verification

- `go build ./...` passes; `go test -p 1 ./internal/... -count=1` passes for all packages
- `npm run build` succeeds; `npx vitest run` passes 9 files / 99 tests

## [v0.9.15] - 2026-10-30

> Holo Media Library UI aligned with the main app (purple removed) + search now uses the unified media search

### ✨ Features

- **Media library search wired to the unified pipeline** ([`holomedia.vue`](frontend/src/components/plugins/holomedia.vue)): the `holomedia.search` plugin hook and in-memory filtering are gone; pressing Enter now calls the main app's `SearchService.SearchMedia` (`query` / `media_type` / `limit: 40` / `top_k: 24`) and renders the returned `MediaCard` list through [`MediaCardGrid`](frontend/src/components/search/MediaCardGrid.vue). `degraded` / `info` are passed as props so the component's single notice bar is reused instead of duplicated
- **Results stay actionable**: clicks map through `cardToRecord` (`modified_time` ms → `mod_time` s) and reuse the existing lightbox, video/audio player and external-open paths
- **Race handling and loading feedback**: sequence checks drop stale responses; old cards are cleared when a search starts so the grid spinner is visible; `watch(searchQuery)` calls `clearSearch()` as soon as the input becomes empty and restores the timeline

### 🎨 UI

- **Purple hero removed**: the large `linear-gradient(#1b2a4a → #6a3b8f)` banner and oversized gradient search button are gone, replaced by a compact header (18px title + subtitle + 36px input)
- **Shared components and sizing**: the input uses [`UiInput`](frontend/src/components/ui/UiInput.vue) (`var(--control-h)` = 36px) with a 36×36 clear button; timeline / grid / categories / locations and all / photos / videos / audio collapse into a single row of 28px chips, with a divider between view and type groups
- **Full tokenization**: page background `--bg-base`, cards `--bg-surface`, spacing `--space-*`, radius `--radius-pill`; gradients and hex literals on the spinner, badges, AI tag and toast now use `--brand-primary` / `--status-*`
- **i18n**: added `holomedia.searchClear` / `holomedia.searchEmpty` (zh-CN / en-US)

### ✅ Verification

- `npm run build` succeeds (only the existing chunk-size and dynamic-import warnings); `npx vitest run` passes 9 files / 99 tests
- Main-app media search and the "Media" tab are pre-existing (`useSearch.loadMediaResults` + the `SearchComponent` media section) and were not touched

### 🗂 Notes

- [`holomedia.vue`](frontend/src/components/plugins/holomedia.vue) had been ignored by the `.gitignore` `plugins/` rule and was untracked (`vector.vue` / `preview.vue` in the same folder were tracked); it is now added to version control via `git add -f`

## [v0.9.14] - 2026-10-30

> Vector engine S6 wrap-up: 121 hook contracts strongly typed + three governors merged into a single pace source + full regression

### 🏗 Architecture

- **Strongly typed hook contracts** ([`hook_response.go`](internal/plugin/impl/vector/hook_response.go) plus 14 files: `hook_index.go`, `hook_settings.go`, `hook_chat.go`, `hook_model*.go`, `hook_eg2_*.go`, `rag_hooks.go`, `lancedb_runtime.go`, `manager_store_guard.go`): 121 `json.Marshal(map[string]interface{}{...})` responses replaced with structs. Field names, types and presence are byte-for-byte identical to the old contract; `,omitempty` is used only where the old branch omitted the key. Tri-state `failover_enabled` uses `*bool` so an explicit `false` is not dropped. Dynamic-key responses (`health_server.go` SSE delta, dynamic import lists) stay as maps with an explanatory comment
- **Three governors merged** (new [`embed/pace.go`](internal/plugin/impl/vector/embed/pace.go), wired in [`sysload_glue.go`](internal/plugin/impl/vector/sysload_glue.go) / [`rebuild_pipeline.go`](internal/plugin/impl/vector/rebuild_pipeline.go) / [`rebuild_pipeline_worker.go`](internal/plugin/impl/vector/rebuild_pipeline_worker.go)): `ResolvePace` is now the single pacing authority — `Chunk=min(Governor, gear batch)`, `Sleep=max(Governor, gear base sleep)`; gears may only tighten, never relax, the Governor's conclusions. When no gear machine is active it falls back verbatim to `GovStateToChunkTarget` (rollback-safe). `AdaptiveBuildTuner` keeps only flush pacing; tuning is gated solely by the gear's `AllowTuning`
- **S6 regression**: new `embed/pace_test.go` with 6 cases (verbatim fallback, paused zeroing, eco tightening, sleep max, turbo not relaxing, AllowTuning passthrough)

### ✅ Verification

- `go test -p 1 ./internal/... -count=1` all green, 0 FAIL; `go build ./internal/...` passes; `gofmt -l` clean
- Frontend `npm run build` succeeds; `npx vitest run` 9 files / 99 tests pass
- Independent audit compared every old map's key set and omitempty rule against the new structs — no contract drift found

### 📦 Packaging

- Main app v0.9.13 → **v0.9.14** (`VERSION` / `wails.json` / `kernel.go`)
- Test build: `release-test/hechugui-xunji-v0.9.14-test-portable.zip` (18MB, `-tags localimport,devlog`, forward-slash entry self-check passed)
- Vector plugin 0.3.24 → **0.3.25** (`version.go`, `staging/vector-v0.3.25/`, `chajian/vector-v0.3.25.zip` 10.9MB, installed into `release-test/plugins/vector/`; built with `-trimpath -ldflags "-s -w -H windowsgui"`, 15,615,488 bytes)
- Archived: `chajian/_archive/` (vector 0.3.20–0.3.24, holomedia 0.1.1–0.1.8), `release-test/archive/` (v0.9.8–v0.9.13 test packages), `release-test/archive/plugins/vector-v0.3.24/` (previous exe + plugin.json)

## [v0.9.9] - 2026-10-30

> Vector plugin gains the three-level resource mode UI and gear display; main app frontend refactored alongside

### ✨ Features

- **"Resources" tab** ([`vector.vue`](frontend/src/components/plugins/vector.vue), [`ResourcesTab.vue`](frontend/src/components/plugins/vector/ResourcesTab.vue)): three-level switch plus current gear (🚀 turbo / normal / 🟡 eco / ⏸ paused with reason)
- **Inline switch under the first full-index progress bar** ([`IndexComponent.vue`](frontend/src/components/IndexComponent.vue)): change mode during a build without switching tabs
- **Power mode state** ([`useVectorPowerMode.ts`](frontend/src/composables/useVectorPowerMode.ts)): module-level singleton with optimistic update, rollback on failure and reconciliation from the backend reply; degrades silently when the plugin is not running

### ♻️ Refactor

- [`vector.vue`](frontend/src/components/plugins/vector.vue) 2389 → 700 lines, split into text / image / multimodal / resources / import-preview components
- [`useVectorStatus.ts`](frontend/src/composables/useVectorStatus.ts) 1540 → 144-line facade over 7 domain composables, all 109 exported keys unchanged

### 🧪 Tests

- `npm run build` passes; 99 vitest cases across 9 files green (including 17 in `vector.test.ts`)

### 📦 Packaging

- App v0.9.8 → **v0.9.9** (`VERSION` / `internal/kernel/kernel.go` / `wails.json` aligned)
- ⚠️ Ship with **vector plugin v0.3.23**: the mode switch and gear display rely on the new hooks; older plugins simply show empty values

## [v0.9.8] - 2026-10-28

> Unified media search entry: the main program gains `SearchMedia` (image vector + keyword RRF fusion), and the AI "search media" tool now calls the main program instead of the holomedia plugin

### ✨ Features

- **Main-program media aggregate search `SearchService.SearchMedia`** ([`search_media.go`](internal/service/search_media.go), [`media_search.go`](internal/model/media_search.go), [`search_service.go`](internal/app/search_service.go))
  - Single search gateway: text-to-image goes straight from the main program to the vector plugin's image index (`vector.search_image_by_text`), while the keyword channel uses the main program's FTS/prefix three-tier fallback; both channels are fused with RRF (k=60) and paginated once
  - Never returns an error: unavailable dependencies/timeouts/empty indexes surface as `degraded` + `info` and cards are still returned; 1200ms budget for the vector channel, 2s for keyword
  - Video/audio never trigger the vector RPC (the CLIP image index holds no A/V) and are keyword-only without being marked degraded
- **Three edge cases implemented**
  - **Path fallback**: paths returned by the vector channel but absent from the main index are looked up via `repo.GetMany`, then `os.Stat` (8 workers) to fill size/mtime; failed stats still keep the card (path/name/extension are enough to render) — no more dropping unindexed hits
  - **Empty-query fallback**: `query == ""` goes to the main program's recent-file search (`modified desc` + media extension filter); when no type is given it defaults to `media_type=all`, backing the album-style first screen
  - **Frontend URL reuse**: new [`MediaCardGrid.vue`](frontend/src/components/search/MediaCardGrid.vue) reuses the main program AssetServer `/localmedia/<base64url>` preview (`thumb_path` first, `path` fallback) with lazy loading and a placeholder on load failure
- **AI "search media" tool switched to the main program** ([`ai_tool_media.go`](internal/service/ai_tool_media.go), [`ai_tool_defs.go`](internal/service/ai_tool_defs.go))
  - No longer depends on the holomedia `holomedia.search` hook; calls `SearchMedia` with `image/video/audio/all`, `top_k` default 8 / max 20
  - Output marks semantic hits and degradation notices (so users know when the vector plugin is unavailable); the library now only displays and ingests vectors
- **Extension list single source** ([`media_kind.go`](internal/plugin/media_kind.go)): new `plugin.MediaExts(kind)`; the service layer no longer duplicates the media extension table
- **Media section on the global search results page** ([`useSearch.ts`](frontend/src/composables/useSearch.ts), [`SearchComponent.vue`](frontend/src/components/SearchComponent.vue), [`CategoryTabs.vue`](frontend/src/components/search/CategoryTabs.vue), [`MediaCardGrid.vue`](frontend/src/components/search/MediaCardGrid.vue))
  - Search now calls `SearchMedia` in parallel (`media_type=all`, 40 items) without awaiting it, so file results are never blocked; the All view previews the first 8 cards with a "View all media" switch to the new Media tab
  - The media area has its own loading/degraded notice (pass-through `degraded` + `info`); clicking a card opens the original file with the system default app; media hits are excluded from the file total and never trigger the "ask AI" fallback banner
  - Previews reuse `utils/mediaUrl.ts` `localMediaUrl()` (`/localmedia/`) with a modification-time cache version
- **Media card thumbnail enrichment (consumes `holomedia.get_media_meta`, added to unreleased v0.9.8)** ([`search_media.go`](internal/service/search_media.go))
  - Before cards are returned, entries with an empty `thumb_path` are batch-enriched via the plugin hook (thumbnail/dimensions/taken-time; 600ms per-batch budget, 50 paths per batch); a thumbnail is adopted only if it really exists (`os.Stat`), and plugin absence/timeout/parse failure silently falls back to the original-image preview

### 🧪 Tests

- New [`search_media_test.go`](internal/service/search_media_test.go): empty-query album flow/type filter/pagination, keyword channel (image degraded vs video not degraded), RRF fusion order and Match, `os.Stat` fallback with missing files retained, request normalization
- Rewritten [`ai_tool_media_test.go`](internal/service/ai_tool_media_test.go): empty description, service not ready, invalid media type fallback
- `go test ./internal/service/ ./internal/execution/search/ ./internal/plugin/impl/holomedia/ -count=1` all green; `go build ./...` passes; `npx vite build` succeeds
- Frontend: 5 new cases in `useSearch.test.ts` (parallel call params / degradation isolated from main results / thrown error degrades / stale response dropped / media hits suppress the AI fallback banner); 99 tests all green
- New [`search_media_meta_test.go`](internal/service/search_media_meta_test.go): pure merge function (thumb present/missing/directory/existing value not overwritten, zero values not written), silent skip on error and bad JSON, nil manager no-op

### 📦 Packaging

- Main program v0.9.7 → **v0.9.8** (`VERSION` / `internal/kernel/kernel.go` / `wails.json` aligned)
- ⚠️ Upgrade together with **holomedia v0.1.6**: the new main program relies on the plugin to keep pushing image vectors; the old plugin still embeds semantic search (redundant but functional). Without the v0.1.6 hook, cards silently fall back to original-image preview

## [v0.9.7] - 2026-10-28

> Search pipeline, five fixes: async parsing queue for large files ends silent "path-text" degradation, filename-exact hits get absolute rerank priority, RAG citation score floor with explicit refusal, single-character FTS fallback for multi-word queries, and low-priority background rebuild of legacy degraded documents

### 🐞 Bug Fixes

- **Large PDFs "indexed successfully but body unsearchable"** (vector plugin [`doc_async_queue.go`](internal/plugin/impl/vector/doc_async_queue.go), [`hook_index.go`](internal/plugin/impl/vector/hook_index.go), [`embed_text.go`](internal/plugin/impl/vector/embed/embed_text.go))
  - Root cause: incremental sync extracted large-file text inline inside the watcher callback; the 2MB read cap truncated content, and failed extraction silently degraded to a "path-only text" vector — the body could never be retrieved
  - Fix: files with no content that are .pdf/.docx or >2MB now go to an async queue (cap=64, single worker, 90s extraction timeout, 30s/2min/8min backoff, max 3 attempts); **silent degradation is forbidden** — final failure logs an Error and writes no vector; read limit raised by type (pdf/docx 200MB)
- **Holomedia showed "not vectorized" for images that were vectorized, and the library was polluted by software assets** (holomedia plugin [`vector.go`](internal/plugin/impl/holomedia/vector.go), [`filter.go`](internal/plugin/impl/holomedia/filter.go), [`plugin.go`](internal/plugin/impl/holomedia/plugin.go))
  - Root cause: the vector plugin returns `status=exists` for images already in its image index (a dedupe fast path that skips redundant CLIP inference); the old holomedia code treated anything other than `ok` as failure, so images that were actually indexed were flagged as unvectorized with an error message
  - Fix: `exists` and `ok` both count as vectorized, `skipped` means the format is not embeddable (not a failure); on startup the plugin re-pushes the vector hook once to correct legacy records (`VectorOnly` tasks — vector only, no metadata/thumbnail recomputation)
  - Directory blacklist now covers install/system/temp segments: `Program Files` / `Program Files (x86)` / `ProgramData` / `Windows` / `WindowsApps` / `AppData` / `Temp` / `Installer` / `$Recycle.Bin` / `System Volume Information` / `SteamApps` and more, so installer icons, splash screens, skins and cache fragments no longer flood the library; existing records are re-evaluated on startup
  - New "preferred" directories (素材/相册/照片/图片/项目/作品/录音/音乐/歌曲/视频 plus `assets`/`Pictures`/`DCIM`/`Music`/`Videos` etc.) are stably enqueued first, so a full-disk scan surfaces the user's own media before download clutter; overridable via `prefer_keywords`
- **Holomedia "not vectorized" persisted because image vector pushes were rate-limited** (holomedia plugin [`vector.go`](internal/plugin/impl/holomedia/vector.go), [`processor.go`](internal/plugin/impl/holomedia/processor.go))
  - Root cause: `vector.index_image` is rate-limited to 10 QPS by the HookManager on both the parent and the vector plugin side; with 8 workers pushing in bulk it always exceeds the cap, and the `{"error":"rate limited"}` response was treated as a dependency failure — flagged "not vectorized", never retried (the next startup resync hit the same limit)
  - Fix: rate limiting now has its own sentinel (`errVectorRateLimited`) with 250ms × 3 inline backoff; if still limited, a `VectorOnly` task is requeued after 2s (sharing the 3-attempt budget); rate limiting is no longer written as a user-visible error and the record stays successful
- **Semantic backfill outranked exact filename hits** (frontend [`filenameTier.ts`](frontend/src/utils/filenameTier.ts), [`useSearch.ts`](frontend/src/composables/useSearch.ts))
  - The synchronous hybrid search already promoted filename tiers, but async backfill (semantic results arriving past the grace window) was prepended on the client, losing tier order
  - Fix: ported `ranker.FilenameTier` normalization to the frontend (lowercase, strip `-_.·—–` and whitespace, strip matching extension); after augment merges, results are stably re-sorted by tier (order preserved within a tier)
- **AI answered from weakly relevant recall** ([`ai_relevance.go`](internal/service/ai_relevance.go), [`ai_search.go`](internal/service/ai_search.go), [`ai_context_rules.go`](internal/service/ai_context_rules.go))
  - New RAG citation score floor 0.6: hits with `0<score<0.6` are never fed to the model (FTS exact hits with score==0 are exempt)
  - When no channel yields usable material, a `[BELOW_CITATION_FLOOR]` signal is injected and the AI answers "no relevant document found" instead of falling back to general knowledge or fabricating sources
- **Multi-word queries returned 0 results due to tokenizer boundaries** ([`fts.go`](internal/search/fts.go))
  - When jieba segmentation clashed with unicode61 token boundaries, AND semantics always came up empty; new third-tier fallback: after both primary stages miss, split into single characters (CJK) / whole words (non-CJK runs) and retry with OR prefix matching, re-ranking by per-unit coverage
- **Legacy degraded PDFs stayed unsearchable forever** (vector plugin [`doc_refresh.go`](internal/plugin/impl/vector/doc_refresh.go), [`lancedb_index_probe.go`](internal/plugin/impl/vector/index/lancedb_index_probe.go))
  - .pdf/.docx files degraded in the past (single path-text vector) are rebuilt by a low-priority background loop: 4 files per round, only when idle ≥10min or within 22:00-07:00, pauses after 6 consecutive failed rounds, journaled for resumable progress — never blocking startup or foreground search

### ✅ Tests

- Go: new P4 unit tests in `internal/search` (fallback-unit splitting / multi-word zero-hit degradation / coverage ordering); `go test ./internal/...` all green
- Frontend: new `filenameTier.test.ts` (normalization / tiers 0-2 / stable sort) plus a useSearch case "backfill must not outrank exact filename hits"; 94 tests all green

### 📦 Packaging

- App v0.9.6 → **v0.9.7** ([`kernel.go`](internal/kernel/kernel.go) / `wails.json` / `VERSION`)
- **Vector plugin v0.3.18 → v0.3.19**: `chajian/vector-v0.3.19.zip` (`plugin.json` / `vector-plugin.exe` / `onnxruntime.dll`)
  - ⚠️ The P1/P5 fixes live inside the plugin process, so **the plugin must be upgraded together**; with only the new app, the old plugin still silently degrades large files and never rebuilds legacy degraded documents
- **Holomedia plugin v0.1.2 → v0.1.4**: `chajian/holomedia-v0.1.4.zip` (`plugin.json` / `holomedia-plugin.exe`)
  - ⚠️ The "not vectorized" misjudgement, the rate-limit false failure and the directory filtering all run inside the plugin process, so **the plugin must be upgraded together**; after upgrading, the first launch corrects legacy vector flags and re-evaluates history under the new rules — no full rescan needed

## [v0.9.6] - 2026-10-27

> Media library governance: fix abnormal timeline dates, 0-byte/cache-dir records leaking into views, and silent open buttons; add a "clean up stale records now" entry

### 🐞 Bug Fixes

- **Timeline showed year-58610 dates** ([`parent_rpc.go`](internal/plugin/parent_rpc.go), [`filter.go`](internal/plugin/impl/holomedia/filter.go))
  - Root cause: the file index stores `ModifiedTime` in Unix milliseconds and `GetMediaFiles` forwarded it as-is; records whose processing failed (e.g. missing source file) kept the millisecond value, which the frontend renders as seconds — inflated by a thousand years
  - Contract unified: `MediaFileEntry.ModTime` is now always converted to seconds at the RPC boundary, matching the incremental ingest path; the plugin also normalizes legacy millisecond records at startup
- **0-byte files appeared in media views** ([`processor.go`](internal/plugin/impl/holomedia/processor.go))
  - Stale index sizes (non-zero in index, zero on disk) bypassed the pre-queue filter and ended up visible as failed records after retry exhaustion; they are now marked as filtered directly without consuming retries
- **Stale records (missing source files) flooding views** ([`query.go`](internal/plugin/impl/holomedia/query.go))
  - Timeline/list/search now hide failed records by default (explicit state queries still work, keeping the manual retry entry); retention physically removes them in the background
- **Cache directories indexed by both media library and file index** ([`filter.go`](internal/plugin/impl/holomedia/filter.go), [`scanner.go`](internal/file_source/scanner.go), [`strategy.go`](internal/service/strategy.go))
  - Directory-segment blacklist adds `cache`/`caches`/`.cache`/`code cache`/`gpucache`/`cache2`/`shadercache` (exact segment match, case-insensitive; `mycachefiles` is not affected)
  - Config migration: a persisted dir list identical to the old defaults is auto-upgraded to the new defaults; user-customized lists are kept intact
  - Existing file index entries take effect after a manual "rebuild index"
- **"Open file / Open folder" buttons gave no feedback** ([`holomedia.vue`](frontend/src/components/plugins/holomedia.vue))
  - Failures (file missing or moved) now show a visible toast instead of being silently swallowed

### ✨ Added

- **"Clean up stale records now" entry** (bottom of Settings → Media filter rules, [`MediaFilterSettings.vue`](frontend/src/components/MediaFilterSettings.vue), `holomedia.prune` hook)
  - One-click removal of records whose source files are gone, stale filtered records, and orphan thumbnails — same semantics as the scheduled sweep, without the 5-minute startup delay; recommended once after migrating portable data from another computer

### ✅ Tests

- 8 new Go test cases: contract seconds conversion / legacy millisecond normalization (incl. idempotency) / 0-byte marked filtered / failed hidden by default / explicit state query pass-through / cache dir-segment matching & false-positive guards / legacy default-set migration & custom-set preservation / manual prune hook

### 📦 Packaging

- App v0.9.5 → **v0.9.6** ([`kernel.go`](internal/kernel/kernel.go) / `wails.json` / `VERSION`)
- **Holo Media plugin v0.1.1 → v0.1.2**: `chajian/holomedia-v0.1.2.zip`
  - ⚠️ All fixes live inside the plugin process (filters / 0-byte / view hiding / prune hook), so **the plugin must be upgraded together**; with only the new app, the old plugin still registers 17 hooks and "Clean up stale records now" returns `hook not found` (shown as "target does not exist or has been removed")
- Vector plugin unchanged; keep using `chajian/vector-v0.3.18.zip`

## [v0.9.5] - 2026-10-26

> References are no longer collapsed into a side drawer: the pill stays as a caption and the cited snippets render inline right below the answer

### 🎨 UX Changes

- **References expanded inline** ([`AIChatPanel.vue`](frontend/src/components/AIChatPanel.vue))
  - The `📎 Referenced N file(s)` pill remains at the bottom of the answer bubble as a caption; the reference cards render directly beneath it — no collapse, no click, no side drawer
  - The drawer (mask, Esc handling, Teleport) is removed, so sources sit in the same view as the answer
  - Clicking an inline `[来源N]` tag now scrolls to and highlights the matching card within the same turn (scoped per turn, so repeated indices across turns never jump to the wrong card)
  - Card interactions unchanged: click opens the source file, right-click previews / opens its folder; the hint is now a permanent line of small text under the list
  - i18n: `aiRefDrawerTitle` removed, `aiRefDrawerHint` renamed to `aiRefHint`

### ✅ Tests

- `AIChatPanel.test.ts` reference cases rewritten (3): pill is a caption with cards expanded inline (no drawer/mask) / no reference section without refs / clicking [来源N] scrolls to and highlights the card
- Regression: `npx vitest run` 8 files / **86 tests** PASS

### 📦 Packaging

- App v0.9.4 → **v0.9.5** ([`kernel.go`](internal/kernel/kernel.go) / `wails.json` / `VERSION`)
- Plugin unchanged; keep using `chajian/vector-v0.3.18.zip`

## [v0.9.4] - 2026-10-26

> Fix missing "referenced files" under AI answers: retrieved material is no longer dropped when the model omits `[来源N]` footnotes, and reference backfill is driven by the single stream state

### 🐞 Bug Fixes

- **No reference pill under answers** ([`ai_stream.go`](internal/service/ai_stream.go))
  - New `selectReferences`: answers with `[来源N]` / `[N]` footnotes keep only the cited entries; answers without footnotes keep the retrieved material list so the `📎 Referenced N file(s)` pill still shows
  - When retrieval itself finds nothing, `refs` is empty, so no fake references appear
  - Previously any answer without footnotes had `references` cleared, so the pill vanished whenever the model paraphrased or skipped citations
- **Reference backfill via a single listener** ([`useAIConversation.ts`](frontend/src/composables/useAIConversation.ts))
  - Removed the extra `ai-stream-done` listener in favour of `watch(streamState.references)`, eliminating the race with `EventsOff` cleanup that could drop references

### ✅ Tests

- Added `ai_stream_refs_test.go` (4 cases: no match / cite source 1 / cite sources 2 and 3 / no footnote keeps material list)
- Regression: `go test ./... -count=1` green; `npx vitest run` 8 files / **86 tests** PASS

### 📦 Packaging

- App v0.9.3 → **v0.9.4** ([`kernel.go`](internal/kernel/kernel.go) / `wails.json` / `VERSION`)
- Plugin unchanged; keep using `chajian/vector-v0.3.18.zip`

## [v0.9.3] - 2026-10-26

> AI chat becomes a waterfall: full-width search bar, content-driven panel height that grows downward as the answer streams, and page-level follow-scroll (no sticky header, no height cap)

### ✨ Features

- **Full-width search bar** ([`SearchLayout.vue`](frontend/src/layouts/SearchLayout.vue)): the `split` view changes from "each column owns half" to "row 1 search across both columns + row 2 results/AI" (`grid-template-areas: "search search" / "main ai"`), so the search bar spans the page and both columns start from the same line beneath it
- **Content-driven panel height** ([`AIChatPanel.vue`](frontend/src/components/AIChatPanel.vue)): removed `max-height: min(46vh, 460px)` and the inner scroll of `.ai-panel-body`; the panel height equals its content and keeps growing downward while streaming instead of collapsing into a small scrolled window
- **Page-level follow-scroll** ([`scrollFollow.ts`](frontend/src/utils/scrollFollow.ts)): new bottom-stick predicate `isPageAtBottom` (120px slack); the page only follows new content when it is already at the bottom, stops as soon as the user scrolls up to read history, and resumes when they return to the bottom
- **One experience everywhere**: the classic home page, Nova home page and search page share the panel and all drop the height cap

### 🎨 Styles

- The right column is **not sticky** (`align-items: start`); the panel simply grows downward, avoiding a sticky header turning it back into a fixed-height window
- `stack` / `minimal` views keep the original document order (search → AI → results), visually identical to before

### ✅ Tests

- Added `scrollFollow.test.ts` (5 cases: at bottom / slack boundary / scrolled up 300px / content shorter than viewport / custom slack)
- Added `SearchLayout.test.ts` (4 cases: stack order, split search row spanning both columns with AI in the aside, no empty aside without an AI slot, minimal renders no AI)
- `AIChatPanel.test.ts` gained 2 cases: follows when at bottom, does not steal scroll when reading history
- Regression: `npx vitest run` 8 files / **86 tests** PASS; `npx vite build` succeeded

### 📦 Packaging

- App v0.9.2 → **v0.9.3** ([`kernel.go`](internal/kernel/kernel.go) / `wails.json` / `VERSION`)
- Plugin unchanged; keep using `chajian/vector-v0.3.18.zip`
- Design doc: [`.trae/documents/AI对话瀑布流布局_v0.9.3.md`](.trae/documents/AI对话瀑布流布局_v0.9.3.md)

## [v0.9.2] - 2026-10-26

> AI chat UI rework: one block per Q&A turn, user prompts right-aligned in a brand bubble, answers with an avatar anchor, and reference details tucked into a drawer

### ✨ Features

- **Turn-based blocks** ([`AIChatPanel.vue`](frontend/src/components/AIChatPanel.vue) / [`aiTurns.ts`](frontend/src/utils/aiTurns.ts))
  - Each "user prompt + AI answer" pair is wrapped in its own card (subtle background + hairline border) with a **32px** gap between turns, so scrolling makes the boundary between questions unmistakable
  - Grouping is a pure function `groupMessagesIntoTurns`: a `user` message opens a turn, the first following `assistant` joins it, and `system` (error notices) occupies its own block and truncates the current turn
- **Split bubbles**: prompts right-aligned (brand background + white text, `max-width: 75%`, tight top-right corner as a tail); answers left-aligned (white/light background + dark text, `max-width: 95%`, fixed 🤖 avatar anchor on the left)
- **References collapsed into a pill** (`📎 Referenced N file(s)`): clicking opens a right drawer with all snippets, where items can be opened and right-clicked for preview / open folder; inline `[来源N]` tags open the drawer and highlight that entry; the drawer and context menu are `Teleport`-ed to body so the panel's `backdrop-filter` fixed containing block does not constrain them
- **Thinking bubble**: before the first token, a three-dot animation plus the stage text (reusing P6's `onStatus` "deep retrieval in progress…") shows on the left and yields to the real answer as soon as content arrives

### 🎨 Styles

- Markdown adapts inside the bubble: `pre` scrolls horizontally instead of overflowing, `table` uses `table-layout: fixed` with forced wrapping, line height unified at `1.6`
- A systematic inverted-color rule for the user bubble (body/headings/code/tables/ref tags all white), with Nova dark theme parity (teal gradient user bubble + translucent AI bubble)

### ✅ Tests

- Added `aiTurns.test.ts` (7 cases: single turn / multiple turns / answer pending / system truncation / consecutive assistants / empty list / streaming object passthrough)
- Added `AIChatPanel.test.ts` (9 cases: block isolation, left/right bubbles, thinking bubble hand-off, reference pill, drawer open/close)
- Regression: `npx vitest run` 6 files / **75 tests** PASS; `npx vite build` succeeded

### 📦 Packaging

- App v0.9.1 → **v0.9.2** ([`kernel.go`](internal/kernel/kernel.go) / `wails.json` / `VERSION`)
- Plugin unchanged; keep using `chajian/vector-v0.3.18.zip`

## [v0.9.1] - 2026-10-25

> Retrieval quality and stability fixes: exact filename matches return to Top1, Markdown tables/code blocks stay intact, line numbers leave the prompt, the vector plugin no longer spikes to 2.2GB, short queries use hybrid retrieval again, and retrieval timeouts degrade to keyword search with an honest disclaimer

### 🔥 Major Features

- **P1 filename tier first** ([`ranker.go`](internal/execution/ranker.go) / [`fts.go`](internal/search/fts.go) / [`keyword_search.go`](internal/execution/search/keyword_search.go) / [`hybrid_search.go`](internal/execution/search/hybrid_search.go))
  - Single source `execution.FilenameTier(query, path)`: normalized basename (extension/separators stripped, lowercased) → `2 = full hit/substring`, `1 = partial token hit`, `0 = miss`; symbol-only names (`C++`, `C#`) are not broken
  - `SortByFilenameTier` applies a stable tier-first pass after fusion scoring, preserving score order within a tier
  - Fixed `SortByWeight(files, "")` passing an empty query on the short-query path, which disabled filename weighting entirely; FTS5 `bm25()` now weights `name` high and `path`/`ext` low
- **P2 Markdown-aware chunking** ([`rag/chunk_service.go`](internal/plugin/impl/vector/rag/chunk_service.go) / [`embed/embed_text.go`](internal/plugin/impl/vector/embed/embed_text.go))
  - All counting switched to `utf8.RuneCountInString` (byte counting over-split CJK text by 3×)
  - Tables split on row boundaries with the **header repeated in every piece**; code blocks ≤4000 runes kept whole, longer ones split by line with ``` fences re-emitted; absolute line numbers come from `mdSourceLine.lineNo`, and trailing blank lines no longer inflate `LineEnd`
- **P4 memory governance and rebuild rate limiting** ([`cmd/plugins/vector/main.go`](cmd/plugins/vector/main.go) / [`utils/memory_limit.go`](internal/utils/memory_limit.go) / [`rebuild_limiter.go`](internal/plugin/impl/vector/rebuild_limiter.go) / [`index/lancedb_index_query.go`](internal/plugin/impl/vector/index/lancedb_index_query.go))
  - `debug.SetMemoryLimit` is called once at the very top of the plugin `main()`, set to 70% of host available memory clamped to `[1024MB, 8192MB]`, so low-memory hosts no longer thrash GC
  - `CountDuplicateRows` now pages and hashes; `selectPaged` forces pagination for column queries without `limit` (page cap 20000); `probeK ≤ 400`, `topK ≤ 100`
  - Token-bucket rate adapts to the machine: 10 chunk/s on low-end, 40 chunk/s on high-end (reusing `ResourcePolicy`), shared by auto and manual rebuilds
  - Phase 3 validation and auto-rebuild are serialized behind one heavy-work lock; legacy indexes are re-embedded only for `.md/.markdown`, triggered when the user has been idle ≥10 minutes **or** between 22:00–07:00
- **P6 timeouts and graceful degradation** ([`ai_search.go`](internal/service/ai_search.go) / [`ai_context_rules.go`](internal/service/ai_context_rules.go) / [`ai_tool_ui.go`](internal/service/ai_tool_ui.go) / [`manager_hooks.go`](internal/plugin/manager_hooks.go))
  - Soft deadline **15s** (emits `onStatus` "still deep-searching local docs", keeps waiting) and hard deadline **30s** (abandon semantics, switch to FTS5)
  - Three-tier state machine: semantic OK → hybrid material; semantic timeout/unavailable → FTS5 + `[RETRIEVAL_FALLBACK]`; both channels failing → `[RETRIEVAL_UNAVAILABLE]`; genuine no-match stays `[NO_LOCAL_MATCH]`
  - The hard deadline stops waiting, not the search: the retrieval goroutine runs under `context.WithoutCancel`, and a late result is cached with `[RETRIEVAL_ASYNC]` for the **next** turn without overwriting this turn's references or confidence
  - System prompt gains degradation rules requiring the model to state "results come from keyword matching" up front; HTTP direct timeout 180s / RPC fallback 120s

### 🐞 Bug Fixes

- **P3 line numbers leaked into the prompt**: removed `行x-y` in both `appendMaterialEntry` and the plugin-side `ContextAssembler`; `Reference.LineStart/LineEnd` remain for frontend navigation and `read_file`
- **Search result count disagrees with the list** ([`useSearch.ts`](frontend/src/composables/useSearch.ts)): when semantic retrieval exceeds the grace window it is backfilled asynchronously via `search:results-augment`; the cards were inserted but `total` was never incremented, so a single semantic hit still showed "Found 0 results" (and 0 pages). The count now increments by the deduplicated number of newly added files, and repeated backfills do not double-count
- **P5 short-query threshold**: `MinSemanticQueryLen` default `5 → 2` (2-rune core terms like 架构/支付/登录 use hybrid retrieval again) plus a `ConfigVersion 2→3` migration that only cleans the old default 5 / unset 0 and leaves custom 7 or 1 untouched
- **Legacy index not rebuilt**: tiering and chunking only take effect on existing documents after the targeted `.md/.markdown` rebuild

### 📖 Docs

- `.trae/documents/检索质量与稳定性修复_v0.9.1.md`: P1–P6 changes, affected files (internal / masked paths), verification, and the finalized parameters in section 9

### ✅ Tests

- Added `ranker_test.go` (tiers / tier-first), `hybrid_search_test.go` (RRF tier priority), `chunk_service_p2_test.go` (13 cases: repeated table headers / intact code blocks / rune budget / absolute line numbers), `embed_text_p2_test.go` (4 cases), `config_migration_test.go` (5 subcases), `ai_search_p6_test.go` (9 cases: signal wording / three-tier degradation / async prefix / reference copy), `p4_memory_guard_test.go`
- Regression: `go test ./... -count=1` all green; `npx vitest run` 4 files / 58 tests PASS

### 📦 Packaging

- App v0.9.0 → **v0.9.1** ([`kernel.go`](internal/kernel/kernel.go) / `wails.json` / `VERSION`)
- Test build: `release-test/hechugui-xunji-v0.9.1-test-portable.zip` (`scripts/build-test.ps1`, `-tags localimport,devlog`)
- Vector plugin v0.3.17 → **v0.3.18**: `chajian/vector-v0.3.18.zip` (`plugin.json` / `vector-plugin.exe` / `onnxruntime.dll`)

## [v0.9.0] - 2026-10-25

> AI Q&A moves from a straight-through pipeline to a gated one: an intent gate decides general vs. project path, a relevance gate decides what enters context, and an ambiguity gate decides whether to clarify first — removing retrieval narration, memory echo, fake precision, and "clarify after answering"

### 🔥 Major Features

- **Intent gate (rule-based, no extra calls)** ([`ai_intent_gate.go`](internal/service/ai_intent_gate.go) / [`ai_prompt.go`](internal/service/ai_prompt.go))
  - `classifyQueryIntent` returns `general / project / ambiguous`: project signals win; arch keywords + general phrasing become ambiguous; pure general phrasing becomes general
  - Each turn injects a "current intent" hint: general answers without retrieval, project searches first via `search_files`, ambiguous explains then answers both readings
  - LLM hard routing stays disabled pending soft-rule evaluation
- **Tighter arch mode entry** ([`archassist/search.go`](internal/service/archassist/search.go)): `IsArchQuery` now requires arch keyword **and** project signal; "how to design an architecture" no longer forces project docs
- **Relevance gate (rule-based)** ([`ai_relevance.go`](internal/service/ai_relevance.go) / [`ai_search.go`](internal/service/ai_search.go)): `score ≥ 0.4` kept; `0.3–0.4` must match query keywords in path/title; `< 0.3` dropped; KB path filters `chunks ↔ references` in order and renumbers references
- **Fusion rules and material injection** ([`ai_context_rules.go`](internal/service/ai_context_rules.go)): neutral header ("reference material, use at your discretion, never describe retrieval"); entries normalized to `[来源N] 《file》` plus a separate path line; removed `相关度 92%` and the trailing `参考文件:` list
- **Arch mode de-echo** ([`archassist/context.go`](internal/service/archassist/context.go) / [`ai_prompt.go`](internal/service/ai_prompt.go)): confidence values and `▸ 证据` removed from prose; pending confirmations moved before fields; output order now clarifies blockers first
- **Short-query rewrite** ([`ai_tool_exec.go`](internal/service/ai_tool_exec.go)): `search_files` strips interrogatives for queries ≤8 runes (`怎么设计架构` → `设计架构`), affecting retrieval input only

### 🐞 Bug Fixes

- **General questions forced into project context**: intent gate + tighter `IsArchQuery`
- **Opening narration about matched files**: removed "must tell which files were selected / full path / mtime" and neutralized injection format
- **Confidence/evidence repeated three times**: no longer rendered in prose; fields retained for internal logs/audit
- **Blockers raised after the answer**: pending items moved first and the prompt requires clarification before answering
- **Long no-match boilerplate**: tool result is now the single-line `[NO_LOCAL_MATCH]` signal

### 📖 Docs

- `.trae/documents/AI问答门控管线_v0.9.0.md`: P0–P3 changes, affected files (internal / masked paths), verification and follow-ups

### ✅ Tests

- Added `ai_intent_gate_test.go` / `ai_relevance_test.go` / `archassist/intent_test.go` / `ai_qa_regression_test.go`; updated `ai_prompt_test.go`
- Four-case regression set: general / project / ambiguous / no-match
- Regression: `go test ./... -count=1` all green; `npx vitest run` 4 files / 58 tests PASS

### 📦 Packaging

- App v0.8.3 → **v0.9.0** ([`kernel.go`](internal/kernel/kernel.go) / `wails.json` / `VERSION`)
- Test build: `release-test/hechugui-xunji-v0.9.0-test-portable.zip` (`scripts/build-test.ps1`, `-tags localimport,devlog`)
- Vector plugin v0.3.16 → **v0.3.17**: `chajian/vector-v0.3.17.zip` (`plugin.json` / `vector-plugin.exe` / `onnxruntime.dll`)

## [v0.8.3] - 2026-10-24

> Unified preview pipeline: the five parallel preview paths — search results (files / knowledge base / notes), the knowledge base page, and AI reference files — collapse into "one controller + one host component + one Markdown renderer + one backend exit", so the same document looks identical from any entry point

### 🔥 Major Features

- **App-wide unified preview** ([`usePreview.ts`](frontend/src/composables/usePreview.ts) / [`PreviewHost.vue`](frontend/src/components/PreviewHost.vue) / [`markdownRender.ts`](frontend/src/utils/markdownRender.ts) / [`preview_knowledge.go`](internal/service/preview_knowledge.go))
  - **Controller**: `usePreview()` is a module-level singleton; targets collapse into the `file` / `kb-doc` / `note` / `text` discriminated union with unified `open/close` and `visible/loading/data/error/title/filePath`; a request sequence number discards stale responses after switching targets, preventing cross-talk
  - **Host**: `PreviewHost` is mounted once in `App.vue`; `FilePreview.vue` is deleted (zero references left); a new `markdown` branch means Markdown no longer renders as plain text from search and formatted from the KB page
  - **Rendering**: `renderMarkdownHtml()` is the single implementation (marked → normalizeMediaHtml → sanitizeHtml), shared by the KB page and unified preview
  - **Backend exit**: `PreviewService.GetKnowledgePreview(kbId, docId)` / `GetNotePreview(noteId)` — the "original file first, otherwise body" decision moves into the main process; note preview reads via `FetchAppPluginJSON("notes", "/app/note?id=...")` and **does not spawn the plugin window**
  - **Entry points**: note results gain a right-click menu (open / preview) that is mutually exclusive with the file and KB menus and shares `ContextMenuShell`; AI reference files use the same overlay
- **`PreviewData` gains `media_base_dir`** ([`model.go`](internal/model/model.go)): relative image paths inside Markdown bodies resolve correctly (KB manual documents use the `OriginPath` directory; notes keep the relative `media/` root)

### 🐞 Bug Fixes

- **The same screen offered several different preview styles** ([`useSearch.ts`](frontend/src/composables/useSearch.ts) / [`AIChatPanel.vue`](frontend/src/components/AIChatPanel.vue) / [`KnowledgeBasePage.vue`](frontend/src/components/KnowledgeBasePage.vue)): `useSearch` drops the four local refs `previewVisible/previewFilePath/previewFileName/previewTextLoader` in favour of the singleton; the KB page drops its inline `marked` call and reuses the shared renderer

### 📖 Docs

- `.trae/documents/预览链路统一管理_v1.0.md`: before/after comparison of the five preview paths, four design trade-offs (singleton vs local state, decision moved to the backend, keeping the `text` target, fetching notes without spawning the plugin) and known risks
- `.trae/documents/知识库与文件搜索结果预览链路修复_v1.0.md`: appended a "later evolution: full preview unification" chapter pointing to the new document

### ✅ Tests

- New [`preview_knowledge_test.go`](internal/service/preview_knowledge_test.go) with 9 case groups (rich original first / body fallback / source not ready / plugin not running / document missing / empty body / business error / untitled note fallback / note endpoint error) and [`usePreview.test.ts`](frontend/src/composables/usePreview.test.ts) with 4 cases (text target, KB error surfaced, file API throwing, stale response discarded after close); the preview-entry group in [`useSearch.test.ts`](frontend/src/composables/useSearch.test.ts) was rewritten into 5 cases
- Regression: `go build ./...` exit 0; `go test ./...` all green, 0 FAIL; `npx vitest run` 4 files / 58 tests PASS; `npm run build` passed

### 📦 Packaging

- App v0.8.2 → **v0.8.3** ([`kernel.go`](internal/kernel/kernel.go) / `wails.json` / `VERSION`)
- Release `release/hechugui-xunji-v0.8.3-portable.zip` (18,273,907 B; entries `hechugui-xunji.exe` 31,336,448 B + `onnxruntime.dll`; built via `scripts/build.ps1` → `wails build -clean`, PE subsystem 2 — no console — version string v0.8.3)
- Startup smoke passed in a temp directory: process alive, `data/logs` created, production log format (no `level=debug`, paths masked as `[安装目录]`), `localimport`/`devlog` features off, first-run auto indexing started normally
- No plugin changes this round, nothing rebuilt

## [v0.8.2] - 2026-10-24

> Search result preview fix: both file results and knowledge base results are now previewable — the former no longer depends on the preview plugin process being alive, and the latter gains a preview entry following "original file first, otherwise document body"

### 🐞 Bug Fixes

- **The "Preview file" context-menu item appeared only intermittently** ([`FileContextMenu.vue`](frontend/src/components/search/FileContextMenu.vue) / [`useSearch.ts`](frontend/src/composables/useSearch.ts)): the item was gated by `previewPluginRunning` (preview plugin process state), but builtin plugins are installed with `Enabled:false` and never started, and `release-test/plugins/` has no preview directory at all → the entry never showed. Fix: gate on the main-process preview registry `CanPreview(path)` (preview is rendered by [`preview_registry.go`](internal/service/preview_registry.go), unrelated to the plugin process), and drop the 5s poll; the async context-menu check now guards against "menu closed / file switched" races
- **Knowledge base result items could not be previewed** ([`model.go`](internal/model/model.go) / [`search_knowledge_augment.go`](internal/service/search_knowledge_augment.go) / [`KnowledgeResultList.vue`](frontend/src/components/search/KnowledgeResultList.vue) / [`FilePreview.vue`](frontend/src/components/FilePreview.vue)): items carried only `kbId|docId` with no preview target and no UI entry. Fix: `SearchItem` gains `preview_path`, filled by `buildKnowledgeItem` from the chunk's `Metadata.SourceFile` — the original file for file-imported documents, the KB body txt for manual/pushed documents, which naturally yields "original first, otherwise body"; items now use the same **right-click menu** as file results (shared `ContextMenuShell`, with "Open document / Preview document") instead of a hover eye button; `FilePreview` gains `textFallback` rendering `getDocumentContent(kbId, docId)` when the original is missing/unsupported, and hides "Open file / Open folder" when there is no path

### 📖 Docs

- `.trae/documents/知识库与文件搜索结果预览链路修复_v1.0.md`: triple-defect root-cause chain, clarification of preview ownership (main-process registry, not the plugin), and the dual-end contract changes

### ✅ Tests

- [`search_knowledge_title_test.go`](internal/service/search_knowledge_title_test.go) +2 cases (`PreviewPath` from chunk source / empty source yields no preview target); [`useSearch.test.ts`](frontend/src/composables/useSearch.test.ts) +3 cases (original-first / body fallback / context-menu availability with race guard), mock updated with `getDocumentContent` and the obsolete `getPreviewPluginStatus` removed; `go build ./...` exit 0, `go test ./...` all green, frontend 24/24 PASS, `npm run build` passed

### 📦 Packaging

- App v0.8.1 → **v0.8.2** ([`kernel.go`](internal/kernel/kernel.go) / `wails.json` / `VERSION`)
- Vector Workshop **v0.3.15 → v0.3.16** ([`version.go`](internal/plugin/version.go) / `staging/vector-v0.3.16/plugin.json`): bundles the plugin-side work that landed after the 0.3.15 package — `contentcheck.CheckFile` authenticity check at index time (blocks cache blobs / encrypted data masquerading as documents), `embed.ReadText` no longer degrading to filename-only vectors when no body is extractable, index directory scope narrowing, and pipeline observer cleanup; artifact `chajian/vector-v0.3.16.zip` (11,047,210 B; entries `plugin.json` / `vector-plugin.exe` 14,851,584 B / `onnxruntime.dll`; `-trimpath -ldflags "-s -w -H windowsgui"`), old 0.3.15 archived to `chajian/_archive/`, `release-test/plugins/vector` synced
- Other plugins (clipboard 0.1.9 / screenshot 0.1.11 / nav 0.3.7 / notes 0.2.21 / preview 0.2.1 / album 0.1.1 / holomedia 0.1.1) have no source changes after their own package time and were not rebuilt
- Test build `release-test/hechugui-xunji-v0.8.2-test-portable.zip` (18,269,257 B; entries `hechugui-xunji.exe` + `onnxruntime.dll`; built with `wails build -clean -tags "localimport,devlog" -ldflags "-s -w -H windowsgui"`); temp-dir startup smoke passed (process alive, `data/logs/themes` created, `level=debug` active, Vector Workshop registered as v0.3.16 with migration marker `to_version=0.3.16` written)

## [v0.8.1] - 2026-10-24

> Knowledge base title fix: search results and AI references no longer show the internal `notes-<timestamp>` path — the note title is stored alongside each chunk and legacy indexes are backfilled at retrieval time (no rebuild needed)

### 🐞 Bug Fixes

- **Knowledge base results / AI references showed `notes-<timestamp>` instead of the note title** ([`model.go`](internal/model/model.go) / [`rag_service_index.go`](internal/plugin/impl/vector/rag/rag_service_index.go) / [`rag_service_retrieve.go`](internal/plugin/impl/vector/rag/rag_service_retrieve.go) / [`context_assembler.go`](internal/plugin/impl/vector/rag/context_assembler.go) / [`ai_search.go`](internal/service/ai_search.go) / [`search_knowledge_augment.go`](internal/service/search_knowledge_augment.go)): the title only lived on `KnowledgeDocument.FileName`, while the indexed chunks carried just a Markdown heading and the internal KB path `docs/notes-<noteID>.txt`; without a `#` heading the UI fell back to the file name, and `applyOriginSourceFile` rewrote references to the mirror path `notes/<id>.md`. Fix: new `doc_title` on `ChunkMeta` (filled with the pusher's title for manual docs) and `title` on `Reference`, with the UI falling back `DocTitle > heading > file name`; a new `fillDocTitleFallback` backfills legacy chunks at retrieval time, so **no index rebuild is required**

### 📖 Docs

- `.trae/documents/知识库搜索结果与AI参考文件标题显示笔记原标题修复_v1.0.md`: root-cause chain and dual-end field changes for the knowledge base title issue

### ✅ Tests

- New [`doc_title_test.go`](internal/plugin/impl/vector/rag/doc_title_test.go) with 4 cases (manual chunks carry `doc_title` / `fillDocTitleFallback` backfills legacy chunks / file documents keep no `doc_title` / `Reference.Title` passthrough) and [`search_knowledge_title_test.go`](internal/service/search_knowledge_title_test.go) with 4 sub-cases (`knowledgeItemTitle` priority); `go build ./...` exit 0, `go test ./internal/plugin/impl/vector/... ./internal/service/... -count=1` all green, `npm run build` passed

### 📦 Packaging

- App v0.8.0 → **v0.8.1** ([`kernel.go`](internal/kernel/kernel.go) / `wails.json` / `VERSION`)
- Vector Workshop **v0.3.15**: `chajian/vector-v0.3.15.zip` (11.0 MB; entries `plugin.json` / `vector-plugin.exe` 14,831,616 B / `onnxruntime.dll`; built with `-trimpath -ldflags "-s -w -H windowsgui"`, PE subsystem GUI); old 0.3.14 moved to `chajian/_archive/`; `release-test/plugins/vector` synced
- Release `release/hechugui-xunji-v0.8.1-portable.zip` (18,262,372 B; entries `hechugui-xunji.exe` 31,296,512 B + `onnxruntime.dll`; `-ldflags "-s -w -H windowsgui"` with no console, PE subsystem 2, version string v0.8.1; temp-dir startup smoke passed)

## [v0.8.0] - 2026-10-22

> Three search experience upgrades: 4-layer search module refactor (assembly / logic / dumb-component / service separation), result view switching (stack / split 6:4) + AI toggle, and a Raycast/Spotlight-style command palette (Ctrl/Cmd+K global summon, live AI streaming preview, Tab focus switching, Esc clears back to minimal) — with `useSearch` untouched as the single business brain, the same search logic gains a second presentation form

### 🔥 Major Features

- **4-layer search module refactor** ([`SearchComponent.vue`](frontend/src/components/SearchComponent.vue) slimmed down + new `frontend/src/composables/useSearch.ts` et al.)
  - The assembly layer only wires components; business logic sinks into the `useSearch` logic layer (independent composables for submit / AI conversation / history / file opening); presentation dumb components take props and emit events only
  - `useSearch` is the single business brain: intent routing (URL / path / action / AI) and the AI fallback chain are fully preserved, laying the groundwork for the second presentation form (command palette) with zero changes
  - Design doc: `docs/知识库/前端/搜索模块四层架构重构_方案_v1.0.md`
- **Result view switching + AI toggle** (new [`SearchLayout.vue`](frontend/src/components/search/SearchLayout.vue) et al.)
  - stack (single-column list) / split (results + preview 6:4) dual views, user choice persisted
  - Independent AI toggle, persisted; when off the search page shows no AI answer and fires no AI request
  - Design doc: `docs/知识库/前端/搜索结果视图切换与AI开关_v1.0.md`
- **Command palette (Raycast / Spotlight mode)** (new [`useCommandPalette.ts`](frontend/src/composables/useCommandPalette.ts) / [`CommandPalette.vue`](frontend/src/components/search/CommandPalette.vue), wired globally in [`App.vue`](frontend/src/App.vue))
  - **Ctrl/Cmd+K global summon**: App layer owns the shortcut (in-panel keys are handled by the state machine in capture phase, no overlapping listeners); non-search pages switch to search first, then open; leaving the search page resets the toggle
  - **Centered floating palette**: overlay + panel via Teleport to body; left pane "Files & Results" (recent searches before the first query), right pane "AI Answer" streaming live — renders the last assistant message from `aiMessages` (reusing the existing `useAIStream` channel, zero extra requests) with auto-scroll
  - **Enter dual semantics**: `isPendingSubmit()` (non-empty query ≠ last submitted) → submit the search (`handleSearchSubmit` intent routing / AI fallback preserved); otherwise activate the highlighted entry; with no entries, fall back to submitting; the marker is refreshed after activation to avoid misjudgment
  - **Tab switches focus** between the "AI chat" and "file list" panes (the input keeps focus; pane focus is a visual marker + keyboard-navigation scope); ↑↓ wraps only within the file pane
  - **Esc clears back to minimal**: closes the palette + cancels AI streaming (`cancelAIAnswer`) + clears the conversation and input; key listeners attach/detach synchronously with `open` (`watch flush:'sync'`, no microtask gap) with an `onScopeDispose` fallback
  - State machine (`useCommandPalette`) and dumb component (`CommandPalette.vue`) are separated; entry behavior closures are built in the assembly layer (reusing existing `openFile` / `openPluginItem` / `openKnowledgeItem` / `useHistory` chains); ≤720px stacks the two panes vertically
  - i18n zh/en 13 keys each (`search.palette*`); design doc: `docs/知识库/前端/命令面板Spotlight模式_v1.0.md`

### 🐞 Bug Fixes

- **Knowledge base lost after plugin upgrade** ([`marketplace_rollback.go`](internal/plugin/marketplace_rollback.go)): `restorePluginUserData` now falls back to restoring any subdirectory present in `.bak` that is not listed in `pluginUserDataDirs`, as long as the new package does not ship the same directory; prevents silent data loss when a plugin adds a persistent directory before the main app's whitelist is updated (field case: app v0.7.4 missed `runtime_cache_rag`, wiping the Vector Workshop knowledge base on upgrade)
- **Trash backups never shrank** ([`manager_startup.go`](internal/plugin/manager_startup.go) / [`marketplace_rollback.go`](internal/plugin/marketplace_rollback.go)): archived backups are directories (whole plugin dir renamed), but cleanup filtered with `e.IsDir()` and skipped every one of them — now recognized by the `.bak` suffix; added `trashMaxAge = 7 days` alongside the existing "keep 3 per plugin" rule (delete when either limit is exceeded) with the reason logged; `latestTrashBackup` fixed as well (it previously never found a rollback candidate)
- **Notes upgrade reported success but stayed on the old version** ([`marketplace_install.go`](internal/plugin/marketplace_install.go)): the actual version now comes from the package's `plugin.json` (`cfg.Version`) and is compared with store metadata; on mismatch a warning is logged and returned to the UI via `setInstallWarning` (toast: "package version vX differs from store version vY"), and the success log prints the actual version
- **Notes plugin version aligned** ([`internal/pickup/runtime.go`](internal/pickup/runtime.go) `AppVersion` + `staging/notes-v0.2.21/plugin.json`): source and package version bumped from 0.2.10 to **0.2.21** (via 0.2.20) and rebuilt, fixing the endless upgrade loop caused by "store advertises a newer version, package still 0.2.10"

### 📖 Docs

- Three delivery docs under `docs/知识库/前端/`: search 4-layer refactor v1.0, view switching & AI toggle v1.0, command palette Spotlight mode v1.0

### ✅ Tests

- New [`useCommandPalette.test.ts`](frontend/src/composables/useCommandPalette.test.ts) with 11 cases (vitest + jsdom `mount(Harness)` + real window keyboard events): Esc close & listener detach / Ctrl+K ownership boundary / Enter dual semantics both branches & no-entry fallback / activation closure forwarding / Tab bidirectional switching / ↑↓ wrap with AI pane inert / entry reset / visibleEntries truncation
- Regression: `npx vitest run` 3 files **49/49** passing; `npm run build` succeeded
- Key pitfall: the default async flush of `watch(open)` dropped same-tick keystrokes right after `openPalette()` (exposed by 8/11 failing tests); switching to `{ flush: 'sync' }` benefits production too
- New [`marketplace_retention_test.go`](internal/plugin/marketplace_retention_test.go) with 2 cases: trash "keep 3 + expire after 7 days" (including directory-form backups) and upgrade restore fallback (whitelisted dirs / unlisted dirs restored, new-package dirs never overwritten); `go test ./internal/plugin/... -count=1` all green

### 📦 Packaging

- App v0.7.12 → **v0.8.0** ([`kernel.go`](internal/kernel/kernel.go) / [`wails.json`](wails.json) / [`VERSION`](VERSION))
- Vector Workshop **v0.3.14**: LLM config hot reload + multi-model automatic failover (`chajian/vector-v0.3.14.zip`)
- Notes **v0.2.21**: rebuilt and packaged as `chajian/notes-v0.2.21.zip` (with plugin.json, 8.4 MB) / `notes-v0.2.21-standalone.zip` (`-tags "desktop,production" -trimpath -ldflags "-s -w -H windowsgui"`, PE subsystem GUI, symbols stripped); the old 0.2.10 / 0.2.20 packages moved to `chajian/_archive/`
- Test build `release-test/hechugui-xunji-v0.8.0-test-portable.zip` (`-tags localimport,devlog`, zip entries all forward-slash, self-check passed)
- Release build `release/hechugui-xunji-v0.8.0-portable.zip` (18.3 MB, entries `hechugui-xunji.exe` + `onnxruntime.dll`; built with `-ldflags "-s -w -H windowsgui"` so no console window; `validate.ps1` all green; startup smoke test passed from a temp directory)

## [v0.7.12] - 2026-10-21

> Hot/cold data separation phase 2 (hot/cold vector tables) plus phase 3 (heat tie-breaking, master-data aging): frequently searched files stay in the hot table while the long tail moves to the cold table and gets an ANN index on demand; search heat only breaks ties within the same coverage; notifications / clipboard history / media library now age on a schedule instead of growing forever

### 🔥 Major Features

- **Phase 2: hot/cold vector tables** (new [`hot_cold_router.go`](internal/plugin/impl/vector/index/hot_cold_router.go))
  - `vectors` (hot) + `vectors_cold`; the cold table uses an **independent `*lanceFFI` handle** — rejecting the original `withTable` single-pointer design (a single pointer makes hot queries queue behind cold IO)
  - Fixed lock order `flushMu → rebuildMu → coldOpenMu → coldWriteMu → mu`; migration order `write cold → record coldIDs → delete hot row → record diskIDs` is not interchangeable (an interruption leaves at most duplicates, never a lost row)
  - Resume without cursors: reconciles the watermark in `migration_state.json` against actual row state
  - Admission: fewer than 30k indexable files never enter hot/cold mode, 30k–50k only warns, ≥50k proceeds; requires a non-empty hot list and ≥60s user idle so foreground work is never starved
  - Builds `ivf_flat` automatically once the cold table reaches 20k rows (P0: brute force on 50k rows is 90.5ms, but ~5 segments per file extrapolates to ~450ms at 250k rows, so an index is mandatory; `ivf_pq` takes 35s to build for only 1.4× speedup and is rejected)
  - Merge fallback, idle close of the cold table, and `Delete()` removes cold rows first to avoid ghost rows
- **Phase 3 §2.6: heat tie-breaking in search** (new [`heat_provider.go`](internal/execution/heat_provider.go))
  - `execution.HeatProvider` decouples `execution` from `repository`; `HeatScores` returns normalized scores for the top 20% of the candidate set only
  - `applyRelevanceRanking` sorts with `w × (1 + 0.3 × heat)` **within the same coverage tier**; with heat off or no hits the order is byte-identical to phase 2
- **Phase 3 §2.7: master-data aging**
  - Notifications ([`notification_store.go`](internal/service/notification_store.go)): read messages are pruned after 30 days on `Load`, `Push`, and a daily sweep; **unread messages are never auto-deleted**
  - Clipboard ([`history.go`](internal/pickup/history.go) / [`clipboard.go`](internal/pickup/clipboard.go)): deleting rows, capacity trimming, and day-based cleanup now also delete `history/images/*.png`; a 6-hour sweep applies `clean_days` and reclaims orphan PNGs (1-hour grace)
  - Holo media library (new [`retention.go`](internal/plugin/impl/holomedia/retention.go)): records whose source is gone (only `os.IsNotExist`; an offline USB drive does not count), `filtered` records older than 30 days, and orphan thumbnails (24-hour grace); first sweep 5 minutes after start, then daily
  - Logs keep the existing 7-day archive / 90-day delete (`utils/log_maintenance.go`) — no change needed

### 🐞 Bug Fixes

- **Clipboard delete/clear removed only DB rows, leaving PNGs forever** ([`history.go`](internal/pickup/history.go)): `Delete`, `Clear`, `PruneOlderThan`, and capacity trimming all used to delete rows only, so `runtime_cache/history/images/` grew without bound. Files are now reclaimed together with rows, and only paths inside `images` are eligible (`content` historically held arbitrary strings, so out-of-tree paths are skipped).
- **Notification center had no TTL** ([`notification_store.go`](internal/service/notification_store.go)): only the 200-item cap squeezed old messages out, so the file never shrank. Read messages older than 30 days are now pruned and written back on `Load`.
- **Media index only ever grew** (new [`retention.go`](internal/plugin/impl/holomedia/retention.go)): deleted sources stayed at success/failed, `filtered` records were kept forever, and thumbnails were only removed when a record was re-classified as noise. A scheduled sweep now handles all three.

### 📖 Docs

- `docs/01-架构设计/系统架构/数据冷热分离方案_v1.2.md`: §2.7 gained an aging table with grace periods; §3 marks both §2.6 and §2.7 as delivered; §4 lists 6 additional files

### ✅ Tests

- Phase 2: [`hot_cold_router_test.go`](internal/plugin/impl/vector/index/hot_cold_router_test.go) (6 gating + 2 DLL integration), [`migration_state_test.go`](internal/plugin/impl/vector/index/migration_state_test.go) (5)
- §2.6: [`keyword_search_rank_test.go`](internal/execution/search/keyword_search_rank_test.go) (5), [`heat_service_test.go`](internal/service/heat_service_test.go) with 4 new `HeatScores` cases
- §2.7: [`notification_store_test.go`](internal/service/notification_store_test.go) (1), [`history_test.go`](internal/pickup/history_test.go) (4), [`retention_test.go`](internal/plugin/impl/holomedia/retention_test.go) (4)
- Verified: `go build ./internal/...` exit 0; full `go test ./... -short` 0 FAIL

### 📦 Packaging

- App v0.7.11 → **v0.7.12** ([`kernel.go`](internal/kernel/kernel.go) / [`wails.json`](wails.json) / [`VERSION`](VERSION))
- Vector Workshop stays at **v0.3.9**: this round's plugin-side changes (phase-2 index layer) ship with the next plugin packaging so the version never diverges from `chajian/vector-v0.3.9.zip`

## [v0.7.11] - 2026-10-21

> Phase 1 of hot/cold data separation: the app derives a hot list from real access heat and Vector Workshop loads vectors from that list in batches — fixes "an old file searched every day never becomes hot"; the heat switch is off by default, and behavior with it off is identical to v0.7.10

### 🔥 Major Features

- **Heat layer (app-side Pebble `heat:c:<hash>` table)**
  - **CanonicalKey** ([`heat_repo.go`](internal/repository/heat_repo.go)): `TrimSpace → strip \\?\ → / to \ → Clean → ToLower`, then the first 16 bytes of SHA-256 (32 hex chars); each entry keeps every raw variant in `paths[]` (max 8) — LanceDB's `file_id` stores raw paths and is case/slash sensitive, so storing only the hash silently misses variant rows (confirmed by P0 probes)
  - **LRU-K & scoring** ([`heat_service.go`](internal/service/heat_service.go)): events store timestamp + weight (exposure 0.1 / open 1.0), K=10; `score = Σw / max(last−first, 60s) / (1 + age/7d)`
  - **Admission**: P80 quantile (top 20% only) with `hot_list_limit` 5000 as the cap; fewer than 200 samples are all treated as hot so the hot zone is never empty at cold start
  - **Persistence**: dirty ≥500 / every 300s / on shutdown, single Batch + Sync; **zero Pebble writes on the search path** (heat is only flushed in the background)
  - **VolumeSerial remap**: on startup, keys are recomputed from `volume_serial + relative path` and migrated (heat survives a drive-letter change); offline volumes are only flagged, never cleared
  - **Config**: `AppConfig.search_heat` (12 fields, `enabled=false` by default, normalized), persisted through `ConfigService` into Pebble — not `app_config.json`
- **Instrumentation** ([`search_service.go`](internal/service/search_service.go)): exposure records the top 5 results including the cache-hit branch (cached results are still seen by users); opens are recorded only after `openFile` succeeds and carry the volumeSerial; semantic-search merged results go through the same `Search()` exposure path
- **Hot list delivery & plugin loading (phase-1 read path)**
  - [`parent_rpc.go`](internal/plugin/parent_rpc.go) adds `GetHotFiles` (session-token auth + 10s timeout) returning `{id, paths[], score}`
  - [`plugin.go`](internal/plugin/impl/vector/plugin.go): pulls the list at cold start and refreshes every 5 minutes; on failure the previous list is kept, never falling back to "heat reset"
  - [`hot_vector_cache.go`](internal/plugin/impl/vector/index/hot_vector_cache.go): `LoadFromIndex` now uses route A — 500 ids per `where file_id IN (...)` query, `limit = files × 8`, results merged by canonical key; an empty list falls back to the old mtime + search-history scan
  - `isHotFile` now also checks the list; `ReleaseToMinimal` keeps list hits (otherwise an idle release 2 minutes later throws the hot list away)

### 🐞 Bug Fixes

- **Background sync events were wrongly folded into management events and bypassed the liveness pre-check** ([`manager_circuit_breaker.go`](internal/plugin/manager_circuit_breaker.go) / [`manager_hooks.go`](internal/plugin/manager_hooks.go)): v0.7.9 added `.sync` / `.sync_delete` to `isManagementEvent` so in-flight sync failures right after a manual stop would not count toward the circuit breaker, but that predicate also drives management-channel routing — when `mgmtServer` is unavailable the call degrades to plain RPC and skips the liveness check, so `vector.sync` still executed against a stopped plugin (reproduced by the `internal/file_source` E2E test). A separate `isBackgroundSyncEvent` now exempts only breaker counting, not liveness checks.

### 📖 Docs

- Finalized `docs/01-架构设计/系统架构/数据冷热分离方案_v1.2.md`: P0 measurements backfilled (IN list of 32000 still parses in 224ms; case/forward-slash variants return no rows; `file_id`-only projection 161ms vs 8.75s for all columns; single-row exact query p95 4.68ms → route B rejected), `paths[]` variant expansion, VolumeSerial remap in the phase-1 flow, year sharding explicitly out of phase 2, semantic-search exposure ownership, P80 quantile admission
- Delivery archive `docs/01-架构设计/系统架构/数据冷热分离_阶段一落地_v1.0.md`

### ✅ Tests

- New [`heat_repo_test.go`](internal/repository/heat_repo_test.go) (normalization equivalence / variant cap / batch read-write-delete / missing returns nil), [`heat_service_test.go`](internal/service/heat_service_test.go) (LRU-K window truncation, P80 keeps 60 of 300, reload after shutdown flush, idle when disabled), [`hot_list_test.go`](internal/plugin/impl/vector/index/hot_list_test.go) (list dedup / hot detection / idle retention / empty-list fallback)
- New P0 probe [`p0_probe_test.go`](internal/plugin/impl/vector/index/p0_probe_test.go): `file_id IN` with 500/1000/2000/4000/8000/16000/32000 all parse
- Verified: `go build ./...` exit 0; full `go test ./...` 0 FAIL

### 📦 Packaging

- App v0.7.10 → **v0.7.11** ([`kernel.go`](internal/kernel/kernel.go) / [`wails.json`](wails.json) / [`VERSION`](VERSION))
- Vector Workshop 0.3.8 → **v0.3.9** ([`version.go`](internal/plugin/version.go) + `release-test/plugins/vector/plugin.json` + the three-file `staging/vector-v0.3.9/` set + `chajian/vector-v0.3.9.zip`; exe built with `-trimpath -ldflags "-s -w -H windowsgui"`)

## [v0.7.10] - 2026-10-21

> Model switching is now rejected while vectorization is in progress (backend `set_mode` busy guard + error code 10114 + three-layer frontend protection) — fixes the concurrent-inference crash risk and corrupted retrieval caused by "switching models while running"

### 🐞 Bug Fixes

- **Model switching was allowed while vectorization / index building was in progress (no busy check in backend `handleSetMode`)** ([`hook_model.go`](internal/plugin/impl/vector/hook_model.go) / [`manager_state.go`](internal/plugin/impl/vector/manager_state.go)): the entire `set_mode` path (validate → cancel downloads → close old embedder → switch mode/config → createEmbedder → persistConfig) had no "vectorization in progress" check at all. Switching closes the old ONNX embedder and rebuilds it, conflicting with the vectorization pipeline's concurrent inference (Cgo crash risk; the existing comment "avoid old/new sessions coexisting causing Cgo deadlock" documents the same risk domain). Worse, switching changes the vector space while in-flight batches keep producing embeddings with the old model, and the text index is not rebuilt automatically → corrupted retrieval. The frontend's three "Save" entries (online key / custom config / image online config) also send `mode`/`image_mode` — even same-mode saves trigger an embedder rebuild.
  - **Backend guard**: new `vectorBusyPhase()` helper (`rebuilding` structural change → `vector_status` initializing/building/merging (same semantics as hook_embedding's busy) → image building, "" when idle); `handleSetMode` rejects with error 10114 (`Infof` logs the phase) when `mode`/`image_mode` is non-empty while busy — same-mode saves are blocked too; pure config requests (both empty) pass through
  - **New error code 10114 `ErrModeSwitchBusy`** "Vectorization in progress, model switching is disabled. Please wait until it completes" ([`codes.go`](internal/errors/codes.go) + frozen in [`contract_test.go`](internal/errors/contract_test.go) + regenerated [`errorCodes.ts`](frontend/src/generated/errorCodes.ts), 69 codes)
  - **Three-layer frontend protection** ([`vector.vue`](frontend/src/components/plugins/vector.vue)): reads `get_status.vector_status` into `vectorBusy`; `handleTextModeChange` / `handleImageModeChange` intercept at entry with a warning; all mode cards disabled with a "Vectorizing" badge; the three save buttons (`saveOnlineKey` / `saveCustomConfig` / `saveImageOnlineConfig`) get the same `disabled` extension; 2 new i18n strings each in zh-CN / en-US (`modeSwitchBlockedBusy` / `vectorizingBusyBadge`)
- **Version alignment**: app v0.7.9 → **v0.7.10** ([`kernel.go`](internal/kernel/kernel.go) / [`wails.json`](wails.json) / [`VERSION`](VERSION)); Vector Workshop 0.3.7 → **v0.3.8** ([`internal/plugin/version.go`](internal/plugin/version.go) + `release-test/plugins/vector/plugin.json` + `staging/vector-v0.3.8/` + `chajian/vector-v0.3.8.zip`; this round changed plugin-side `hook_model.go` / `manager_state.go`, see the plugin-side [`CHANGELOG.md`](internal/plugin/impl/vector/CHANGELOG.md))

## [v0.7.9] - 2026-10-21

> Plugin circuit-breaker & "reload" semantics fixed (manual stop no longer trips the breaker + successful start clears the breaker + reload only restores what was actually running, respecting a manual stop)

### 🐞 Bug Fixes

- **The act of manually stopping a plugin tripped the circuit breaker itself (error 20104, 5-minute cooldown lockout)** ([`manager_hooks.go`](internal/plugin/manager_hooks.go)): the instant a plugin is stopped, the frontend's 3s status polls (`get_status` / `llm_health` / `sync`) fail in flight by definition, and those management-event failures were counted toward the call-side circuit breaker — 3 strikes triggered a 5-minute cooldown, so right after reloading and restarting the plugin every call was still rejected (logs showed `rejected 100+ calls (in cooldown period)`). Management events were meant to be the "query & repair while the plugin is half-broken" channel, yet they became the breaker's trigger source.
  - **Fix**: `TriggerHook` now exempts management events (`isManagementEvent`) from call-side failure counting; the exemption list now also covers `.sync` / `.sync_delete` (file-watcher-driven background sync tasks, same nature as polling failures right after a manual stop); business events (`.search` etc.) still count, with patrol / crash-recovery backstops unchanged
- **Plugin showed "running" while calls reported "unavailable (circuit-breaker cooldown)"** ([`manager_lifecycle.go`](internal/plugin/manager_lifecycle.go)): `StartLoadedPlugin` neither checked nor cleared the circuit-breaker record on success while the registry state was already `StateRunning` — the UI said running, every call was rejected by the cooldown, two data sources out of sync.
  - **Fix**: a successful start now calls `ResetCircuit` to clear the breaker (user actions take precedence over system automation; a no-op when no breaker record exists)
- **"Reload plugin" auto-started a manually stopped plugin based on `enabled` (overriding the user)** ([`vector.vue`](frontend/src/components/plugins/vector.vue)): the old logic was `wasRunning || wasEnabled`, but `enabled` is the persisted "auto-load on next app start" intent (a manual stop does not clear it), so clicking "Reload" after a manual stop had the system start the plugin on its own.
  - **Fix**: reload now only restarts plugins that were actually running before the reload (`shouldStart = wasRunning`); a manually stopped plugin stays in the loaded state after reload, waiting for the user to start it
- **New unit tests**: [`circuit_breaker_call_test.go`](internal/plugin/circuit_breaker_call_test.go) covers management-event failures not counted / no breaker, background sync failures not counted, business-event failures still counted, and breaker cleared on successful start
- **Version alignment**: app v0.7.8 → **v0.7.9** ([`kernel.go`](internal/kernel/kernel.go) / [`wails.json`](wails.json) / [`VERSION`](VERSION)); Vector Workshop stays at v0.3.7 (no plugin code changes this round)

## [v0.7.8] - 2026-10-21

> "Keep data" no longer silently loses data on uninstall (knowledge-base directory added to the retention whitelist + retention failure aborts the uninstall and rolls back) + file monitor excludes the app's own data root (no more self-indexing or held handles) + uninstall copy now mentions knowledge bases + Vector Workshop bumped to v0.3.7

### 🐞 Bug Fixes

- **Vector index and knowledge base still lost after uninstalling with "keep data" checked (two defects in the retention chain)** ([`plugin_retirement.go`](internal/plugin/plugin_retirement.go) / [`store.go`](internal/plugin/store.go)): logs confirmed the move of `vector_storage` failed with `Access is denied`, the code only logged a warning and `continue`d, and `configManager.Delete` then `RemoveAll`-ed the **whole plugin directory** (including the not-yet-retained vector store); meanwhile the whitelist only had `vector_storage`/`model` and **missed `runtime_cache_rag` (where knowledge-base documents / chunks / vector_index.json actually live)**, so the knowledge base was deleted even when the move succeeded. After reinstalling only the model came back.
  - **Whitelist completed**: `retiredDataWhitelist` now includes `runtime_cache_rag`, also added to the `retiredExclusiveDirOwner` ownership fallback (legacy entries without metadata can still be matched)
  - **Fail closed, never delete silently**: `retirePluginData` now returns `(destDir, moved, error)`; any failed move rolls back already-moved directories and propagates the error, and `UninstallPlugin` **aborts the uninstall** with a readable message ("could not retain plugin data (files may be in use), uninstall aborted, local data was not deleted") instead of deleting the directory
  - **Kill leftover process before moving**: resolves `binary` from registry info / `plugin.json` and reuses `killLeftoverPluginProcess`, waiting until the process actually disappears so the rename no longer hits `Access is denied`
  - **Longer retry window**: `moveDirRetry` raised from 3×300ms to 10×500ms (large LanceDB directories and AV scans commonly hold handles for seconds)
  - **Rollback on unregister failure**: if `Unregister` fails after retention, data is moved back to avoid a "still registered but data missing" half-broken state
  - **New unit tests**: [`plugin_retirement_test.go`](internal/plugin/plugin_retirement_test.go) covers moving all three whitelisted directories, no leftover staging dir when there is no data, and the retain → reinstall → restore round trip (both knowledge base and vector index come back)

- **File monitor indexed the app's own data directory (self-indexing + long-held plugin data handles)** ([`internal/file_source/filter.go`](internal/file_source/filter.go) / [`internal/service/watcher_service.go`](internal/service/watcher_service.go)): when monitoring a whole drive (e.g. `D:\`), `data/` (index DBs), `plugins/<id>/vector_storage` and `plugins/_retired` were not excluded, so the app kept re-indexing its own data (logs showed `Vector sync-delete ... count=83683`) — polluting the index and continuously holding plugin data handles, which amplified the `Access denied` during retention.
  - Added `PathFilter.SetSkipRoots`: excludes the app data root (`utils.GetAppDataRoot()`) by **absolute path-segment prefix**, without false positives on look-alike directories (`D:\hechugui backup`, `.../database`); empty strings and drive roots (`D:\`) are ignored so a bad config cannot disable indexing for the whole drive
  - The watcher service injects this root at construction; event entry and recursive directory traversal share the same filter

- **Uninstall dialog copy completed** ([`zh-CN/pluginUninstall.json`](frontend/src/i18n/locales/zh-CN/pluginUninstall.json) / [`en-US/pluginUninstall.json`](frontend/src/i18n/locales/en-US/pluginUninstall.json)): the checkbox and warning now say "vector data, **knowledge bases** and models" to match what is actually retained

- **Version alignment**: app v0.7.7 → **v0.7.8** ([`kernel.go`](internal/kernel/kernel.go) / [`wails.json`](wails.json) / [`VERSION`](VERSION)); Vector Workshop 0.3.6 → **v0.3.7** ([`internal/plugin/version.go`](internal/plugin/version.go) + `release-test/plugins/vector/plugin.json` + `staging/vector-v0.3.7/` + `chajian/vector-v0.3.7.zip`)

## [v0.7.7] - 2026-10-20

> Image-vector switch failure fixed end to end (corrupt-model detection and self-healing + user choice preserved + download entry unblocked) + circuit-breaker messages split by event type (management events no longer wrongly report "switched to local search") + Vector Workshop bumped to v0.3.6

### 🐞 Bug Fixes

- **Image vectors permanently stuck on "initialisation failed, downgraded to none" (v0.7.6 P1-2 leftover path)** (vector plugin [`hook_model.go`](internal/plugin/impl/vector/hook_model.go) / [`manager_lifecycle.go`](internal/plugin/impl/vector/manager_lifecycle.go) / [`manager_embedder.go`](internal/plugin/impl/vector/manager_embedder.go) / [`hook_model_download.go`](internal/plugin/impl/vector/hook_model_download.go) / [`plugin_download.go`](internal/plugin/impl/vector/plugin_download.go)): v0.7.6 only stopped the silent rewrite on the `recreateEmbedder` path, while `vector.set_mode` still wrote `image_mode=none` and immediately persisted it when CLIP init failed; model integrity in the scan/download paths still compared file sizes only, so a truncated `visual.onnx` left by a crash was forever "valid" → load failed on every start → downgraded every time → no self-healing path.
  - **Failures no longer rewrite the user's choice**: when image init fails, `set_mode` only clears the runtime `imageEmbedder`, keeping `p.imageMode` and the stored config; an actionable `warning` is returned and the next start retries the user's `clip` choice
  - **Corrupt models are detected**: the startup path calls the new `removeCorruptClipModelFiles()` on `Protobuf parsing failed` / `create session` errors, removing `visual.onnx` / `text.onnx` (including `.part` leftovers) while keeping `tokenizer.json`
  - **Actionable failure reasons**: new `describeImageInitFailure()` distinguishes "model corrupted (auto-cleaned, please re-download)", "missing model files (listed)" and "ONNX Runtime error", replacing the misleading "check ONNX Runtime or switch to online image mode" fallback
  - **Download entry no longer gated by mode**: `vector.download_clip_model` now skips only in online-image mode (previously anything but `clip`), so users in `none` mode can still repair by re-downloading
  - **Auto rebuild after download**: `startAutoImageRebuild()` is triggered once the CLIP trio is ready, so no extra manual mode switch is needed
  - **New unit tests**: [`clip_model_repair_test.go`](internal/plugin/impl/vector/clip_model_repair_test.go) covers corrupt cleanup (including `.part`, keeping tokenizer), corruption wording, non-corruption leaving files untouched, and missing-file enumeration

- **Misleading circuit-breaker message: management events reused the search-degradation wording (error 20104)** ([`internal/plugin/manager_circuit_breaker.go`](internal/plugin/manager_circuit_breaker.go)): rejections during cooldown / `StateError` in `TriggerHook` all returned the `ErrSearchPluginDown` text "vector plugin temporarily unavailable, switched to local search", so switching the image-vector mode showed "switched to local search" even though no search degradation happened. New `unavailableMessage(event)` routes by event type: management events (`.set_mode` / `.download_clip_model` / `.scan_models`, ...) return "plugin currently unavailable (not running, or in circuit-breaker cooldown); retry later, and if it persists start the plugin manually in plugin management", while business events (`.search`, ...) keep the original text
- **Version alignment**: main app v0.7.6 → **v0.7.7** ([`kernel.go`](internal/kernel/kernel.go) / [`wails.json`](wails.json) / [`VERSION`](VERSION)); Vector Workshop 0.3.5 → **v0.3.6** ([`internal/plugin/version.go`](internal/plugin/version.go) + `release-test/plugins/vector/plugin.json` + `staging/vector-v0.3.6/` + `chajian/vector-v0.3.6.zip`)

## [v0.7.6] - 2026-10-20

> Vector-Workshop stability fixed at the root (three-way concurrency crash + atomic image-vector download) + bounded self-healing restart for fatal plugin crashes + upgrade-downgrade notice surfaced in the UI + the full four-ladder intelligence chain (intent routing / public AI services / action confirmation gate / smart briefing) + stage-1 stop-the-bleeding and stage-2 structural governance

### 🔥 Major Features

- **Ladder 1: search intent routing `IntentRouter` (pure-local pre-orchestration classification, ~1µs per decision)** (new [`internal/execution/search/intent_router.go`](internal/execution/search/intent_router.go) + tests; changed [`internal/service/search_service.go`](internal/service/search_service.go)): package-level precompiled regexes plus prefix matching classify queries into `Unknown/URL/Path/Action` with a `SkipSemantic` flag — **zero network / zero IO / zero large model**. The orchestration gate merges intent-skip and the existing short-word short-circuit into one `skipSemantic` switch (URL/path skips behave exactly like the short-word path), while plugin aggregated search still runs; bare domains must pass a 22-entry trusted-TLD whitelist (prefer misses over false positives); `Action` is only tagged, never executed. Measured **1.03µs/call with 0 heap allocations**, abnormal inputs recover to `Unknown`
- **Ladder 2: public AI services namespace `ai.*`** (new [`internal/plugin/parent_rpc_ai.go`](internal/plugin/parent_rpc_ai.go) + [`internal/service/ai_public_service.go`](internal/service/ai_public_service.go); changed [`manager.go`](internal/plugin/manager.go) / [`manager_access.go`](internal/plugin/manager_access.go) / [`internal/pickup/ocr_engine.go`](internal/pickup/ocr_engine.go) / [`internal/kernel/background.go`](internal/kernel/background.go)): five new net/rpc methods (`AISummarize` / `AIExtractTags` / `AIClassify` / `AIOCRImage` / `AIEmbed`), each token-checked; the token budget is enforced at the main-process entry (`TruncateTextBudget`, rune-safe 500 chars, with `reply.Truncated`); summarize/tags/classify reuse `vector.chat` single-turn completion (deterministic short output, no FC tool rounds), OCR reuses `pickup.RecognizeCloudImage` (path instead of base64), embeddings go through `vector.generate_embeddings`; any failure returns a plain error for the caller to degrade — **never bubbling up as a search/core-function failure**; wiring uses `Manager.SetAIPublicHandler` + interface inversion because `plugin` cannot import `service`
- **Ladder 3: natural-language-to-action with user-confirmation gate `ActionGate`** (new [`internal/service/action_gate.go`](internal/service/action_gate.go) + [`ai_tool_ui.go`](internal/service/ai_tool_ui.go) + [`frontend/src/components/AIActionConfirm.vue`](frontend/src/components/AIActionConfirm.vue); changed [`internal/service/ai_service.go`](internal/service/ai_service.go) / [`ai_tool_defs.go`](internal/service/ai_tool_defs.go) / [`frontend/src/App.vue`](frontend/src/App.vue)): the gate sits on the FC loop's only backbone `chatViaPluginHTTP` **before** tool execution, covering `Chat` / `ChatStream`; all write-class actions in one round (`create_file` / `delete_file` / `openclaw`) merge into a single `ActionPlan` previewed once, so one user decision covers the batch; **fail-closed** — emitter missing / user rejection / 3-minute timeout / ctx cancel all mean "not approved": no action runs and nothing is written, only a rejection notice is fed back to the LLM; `actionGate == nil` skips confirmation so existing unit tests keep working; a new `open_ui` tool (7→8) only accepts whitelisted actions (`uiActionAllowlist`, currently `knowledge.create`) and reuses `handlePluginUIAction`; an existing `create_file` target appends "⚠️ A file with the same name already exists (overwrite risk)" and raises risk medium→high
- **Ladder 4: smart briefing + related recommendations (zero large model / zero cloud, collapsed sidebar, never a popup)** (new [`internal/service/activity_ledger.go`](internal/service/activity_ledger.go) + [`internal/service/briefing_service.go`](internal/service/briefing_service.go) + [`frontend/src/components/SearchBriefingPanel.vue`](frontend/src/components/SearchBriefingPanel.vue); changed [`internal/file_source/collector.go`](internal/file_source/collector.go) / [`internal/service/watcher_service.go`](internal/service/watcher_service.go) / [`internal/kernel/kernel.go`](internal/kernel/kernel.go) / [`main.go`](main.go)): events are collected at the collector's `flushBatch` (deduplicated after path merging + 500ms batching) via a non-blocking `batchHook` that never blocks persistence; the ledger accumulates today/yesterday adds/modifies/deletes/renames plus directory and extension distributions in memory, writes daily JSON snapshots (30-day rolling, capped entries, flushed every 5 minutes and on exit, ~1KB/day) with **no new instrumentation, no DB writes, no touching index/vector paths**; the briefing is in-memory aggregation, and recommendations are FTS5 keyword search → exclude current-page paths → re-rank by **position weight × time freshness** (`<7d ×1.3` / `<30d ×1.1`, aligned with `Ranker.CalcFileWeight`), fully offline with a single query ≤5ms; the search page becomes "results + right collapsed panel" (40px strip collapsed, 260px card expanded), **no popup, no toast**

### 🐞 Bug Fixes

- **Vector-Workshop build-time crash root cause: index rebuild / data validation / model download ran concurrently with no mutual exclusion (P0-1~P0-3)** (vector plugin [`rebuild_engine.go`](internal/plugin/impl/vector/rebuild_engine.go) / [`rebuild_core.go`](internal/plugin/impl/vector/rebuild_core.go) / [`manager_state.go`](internal/plugin/impl/vector/manager_state.go) / [`manager_store_guard.go`](internal/plugin/impl/vector/manager_store_guard.go) / [`internal/plugin/context.go`](internal/plugin/context.go)): logs proved it was **three-way concurrency**, not "upgrade overwrite + index inconsistency" — startup self-heal, settings save and manual rebuild could each launch `autoRebuildIndex` while the validation goroutine and model download also touched LanceDB, hitting a Go `fatal error` (exit code 2).
  - **Rebuild single-flight**: new `rebuildRunning atomic.Bool` shared by all three entry points via `CompareAndSwap`; duplicate scheduling is skipped and logged
  - **Index lifecycle mutex**: new `indexOpMu` serializing `RebuildSidecarFromTable` / `DeduplicateRows` / `remediateLanceIndex` / `Close`; lock order is fixed as `indexOpMu → p.mu → index-internal locks` (never reversed), **only state changes inside the lock, IO outside**, embedding inference and downloads are never locked; the validation goroutine yields and retries in 30s when `rebuilding=true`
  - **Shared cache locked**: `PluginContext`'s vector-list cache gains a `sync.RWMutex` (fields were read/written raw), and Phase 1 now calls `GetVectorDataPair()` once for both the file list and keywords, removing the duplicate RPC pull of a 77k-entry list and its memory peak
  - **Phase 1 defensive validation**: empty paths and paths over 4096 bytes are skipped; `tryAutoRebuild` gains an outer `recover` turning panics into "this round failed + state failed" instead of killing the process (the mutex fix is the real root-cause remedy; recover is only a backstop)

- **Image vectors "download failed" root cause: CLIP download was not atomic, unverified, and errors were swallowed (P1-1~P1-3)** (vector plugin [`plugin_download.go`](internal/plugin/impl/vector/plugin_download.go) / [`hook_model_download.go`](internal/plugin/impl/vector/hook_model_download.go) / [`hook_model_import.go`](internal/plugin/impl/vector/hook_model_import.go) / [`manager_embedder.go`](internal/plugin/impl/vector/manager_embedder.go) / [`rebuild_image_full.go`](internal/plugin/impl/vector/rebuild_image_full.go)): downloads wrote straight to the target file, so an interrupted run left a truncated model that "exists → skip" never repaired; and embedder creation failures were swallowed by `return nil`, so the UI only saw "image vectors unavailable".
  - **Atomic download**: `.part` temp file + `Content-Length` comparison + `Sync()` + `os.Rename`; cancel / failure / size mismatch all clean up the `.part`, and leftovers are swept at startup
  - **Integrity check upgraded**: from "file exists" to "size OK **and** an ONNX session can be created"; any of the three artifacts (`visual.onnx` / `text.onnx` / `tokenizer.json`) failing the check is deleted and re-downloaded
  - **Errors surfaced**: `recreateEmbedder` now propagates the image embedder error; `imageMode` is no longer silently rewritten to `ModeImageNone` — instead runtime `imageReady=false` plus a readable reason, keeping the user's choice and allowing a retry on the next start
  - **Image rebuild gate**: new `CanInfer()` check — when CLIP is not ready the rebuild is skipped with "download the image-vector model first"; `not ready / Protobuf / session` global errors now fail fast for the whole round instead of "batch failed → retry one by one"

- **Bounded self-healing restart for fatal plugin crashes + circuit-breaker rejection logs aggregated over 30s (P2-1)** ([`internal/plugin/remote.go`](internal/plugin/remote.go) / [`remote_process.go`](internal/plugin/remote_process.go) / [`manager.go`](internal/plugin/manager.go) / [`manager_startup.go`](internal/plugin/manager_startup.go) / [`manager_circuit_breaker.go`](internal/plugin/manager_circuit_breaker.go) / [`manager_lifecycle.go`](internal/plugin/manager_lifecycle.go) / [`manager_hooks.go`](internal/plugin/manager_hooks.go)): a fatal child-process death used to only set `StateError` and wait for the 60s patrol, so a crash during rebuild voided the whole round.
  - **Self-heal chain**: `monitorProcess` detects `exit code 2` (Go fatal error) and fires `onCrash` → at most 3 attempts with **5s / 15s / 30s backoff**, each Unload → 2s → Load → Start; the counter only resets after **60s of stable running** (preventing a "crash on start" loop); when exhausted the plugin is set to `StateError` and the user is told to restart it manually
  - **Manual control outranks automation**: `EnablePlugin` / `DisablePlugin` / `ResetCircuit` bump an epoch to **invalidate any in-flight self-heal**; a new `shuttingDown` flag responds within 200ms so no plugin is started during exit; the patrol's `restarting` flag is reused so the 60s patrol does not restart again inside the self-heal window
  - **Log flood control**: cooldown / `StateError` rejections in `TriggerHook` now go through `logCircuitReject` with a 30s window — the first rejection prints immediately, the rest only count, and the next window's first entry reports `rejected N calls`

- **No rollback notice when an upgrade degrades to in-place overwrite (P2-2)** ([`marketplace_extract.go`](internal/plugin/marketplace_extract.go) / [`marketplace_install.go`](internal/plugin/marketplace_install.go) / [`local_import.go`](internal/plugin/local_import.go) / [`internal/app/plugin_store_service.go`](internal/app/plugin_store_service.go) / [`internal/app/plugin_install_service.go`](internal/app/plugin_install_service.go) / [`frontend/src/components/PluginStorePage.vue`](frontend/src/components/PluginStorePage.vue)): when the old plugin directory is locked, the backup rename fails repeatedly and the upgrade silently degrades to an in-place overwrite that was only logged, so users discovered the missing `.bak` only when they wanted to roll back.
  - The overwrite branch now returns a `warning`; all **four paths** (store install / store upgrade / local zip import / local zip upgrade) record it after the install fully succeeds (10-minute TTL, one-shot consumption)
  - The frontend shows an orange warning toast (6s): "this upgrade was an in-place overwrite with no .bak rollback point"; without a downgrade the normal success toast is unchanged

- **Version alignment**: main app v0.7.5 → **v0.7.6** ([`kernel.go`](internal/kernel/kernel.go) / [`wails.json`](wails.json) / [`VERSION`](VERSION)); Vector Workshop 0.3.4 → **v0.3.5** ([`version.go`](internal/plugin/version.go) + deployed `release-test/plugins/vector/plugin.json` + `staging/vector-v0.3.5/` + `chajian/vector-v0.3.5.zip`)

- **Stage-1 stop-the-bleeding N-1 + P1-10: circuit-breaker wiring** ([`semantic_search.go`](internal/execution/search/semantic_search.go) + [`hybrid_search.go`](internal/execution/search/hybrid_search.go) + [`manager_hooks.go`](internal/plugin/manager_hooks.go)): empty results, parse failures and **transport-level `resp.Error` (previously swallowed)** were not counted into `CircuitBreaker`, so a degrading semantic plugin never broke; now they record failures (ctx cancellation exempt), the caller-side duplicate `RecordFailure` is removed to avoid double counting, and `TriggerHook` counts three transport signatures (`hook execution timeout` / `panic:` / `plugin not running|not initialized`) while exempting business errors and pre-execution rejections
- **Silent `mgmt.port` deletion (N-2)** ([`app_plugin.go`](internal/plugin/app_plugin.go)): `_ = os.Remove(...)` replaced by `removeMgmtPortFile()` with 3 retries (100ms apart) on transient Windows locks and a Warn if it still fails; false readiness is backstopped by the `waitAppMgmtPort` HTTP health probe
- **Three swallowed errors in clipboard-history DB writes (N-3)** ([`internal/pickup/history.go`](internal/pickup/history.go) + [`runtime.go`](internal/pickup/runtime.go)): optional logger injection; both touch errors become Warn; `pruneLocked` now returns an error and its two call sites log a Warn
- **Vector plugin version drift (N-4)** ([`internal/plugin/version.go`](internal/plugin/version.go)): the constant lagged the shipped package and could misjudge upgrades; aligned with the distribution
- **Unbounded `context.Background()` (N-5)** ([`search_service.go`](internal/service/search_service.go) + [`watcher_service.go`](internal/service/watcher_service.go)): `IterateAllFiles` / `IterateAllFileInfo` get `WithTimeout(5min)` (a full 860k+ index walk legitimately exceeds 30s); `watcher_service.Start` uses `WithCancel` stored on the struct and `Stop` cancels first (a fixed timeout would kill monitoring 30s after start); the two lancedb sites (init / Flush) are **deliberately untouched** because Flush is the data-loss-sensitive area just fixed in v0.3.1
- **Activity-ledger distribution map silently lost** ([`internal/service/activity_ledger.go`](internal/service/activity_ledger.go)): a new day's `Dirs` / `Exts` were nil maps and `incrCapped` returned silently; `Record` now lazily initializes them (also covering nil maps from snapshot deserialization)

### 🧹 Refactoring

- **Stage-2 governance ①: the 963-line God function `tryAutoRebuild` split** ([`rebuild_core.go`](internal/plugin/impl/vector/rebuild_core.go) + new [`rebuild_pipeline.go`](internal/plugin/impl/vector/rebuild_pipeline.go) + [`rebuild_stage_test.go`](internal/plugin/impl/vector/rebuild_stage_test.go)): a **56-line state-machine orchestrator** plus five stage functions (`rebuildPrerequisites` / `gatherIndexableFiles` / `capBatchFiles` / `resolveBuildSettings` / `persistBatchResult`); the Phase 2 parallel pipeline (20+ locals: atomics / mutex / channels) became a `phase2Pipeline` struct mapping the original locals one-to-one. **Tests first**: five stage-level tests were green on the original code and had to stay green after the split
- **Stage-2 governance ②: three over-long files moved by responsibility (function bodies and comments kept verbatim, zero logic change)**: [`internal/pickup/ocr.go`](internal/pickup/ocr.go) 1331 → 475 lines (split into `ocr_detect.go` / `ocr_split.go` / `ocr_recognize.go` / `ocr_retry.go`); [`internal/plugin/manager_marketplace.go`](internal/plugin/manager_marketplace.go) 931 → 237 lines (split into `marketplace_install.go` / `marketplace_download.go` / `marketplace_rollback.go`); [`internal/plugin/remote.go`](internal/plugin/remote.go) 864 → 98 lines (split into `remote_process.go` / `remote_rpc.go` / `remote_log.go`). Cross-group shared definitions stay put (`releasePluginContext` / `textBox` / `recStats` / `RemotePlugin`); the OCR split passed a "non-empty line multiset" plus position-level line-by-line double equivalence check with **0 differences**

## [v0.7.5] - 2026-10-20

> Search experience fixed at the root (AI-intent passthrough + hang root-cause fix in result filtering + bounded 30s→5s timeout) + plugin search-data sync channel (nav bookmarks in global search) + desktop-notes knowledge-base authorization (idempotent push / privacy revoke / delete-linked cleanup) + async knowledge augmentation for normal search + video tutorial in Help

### 🔥 Major Features

- **Plugin search-data auto-sync channel: standalone `plugin_items_fts` FTS5 table + nav bookmarks in global search** (new [`internal/search/fts_plugin.go`](internal/search/fts_plugin.go) + [`fts_plugin_test.go`](internal/search/fts_plugin_test.go) + [`internal/pickup/nav_sync.go`](internal/pickup/nav_sync.go); changed [`internal/search/fts.go`](internal/search/fts.go) / [`internal/plugin/parent_rpc.go`](internal/plugin/parent_rpc.go) / [`manager.go`](internal/plugin/manager.go) / [`manager_access.go`](internal/plugin/manager_access.go) / [`manager_lifecycle.go`](internal/plugin/manager_lifecycle.go) / [`internal/pickup/nav_check.go`](internal/pickup/nav_check.go) / [`nav_store.go`](internal/pickup/nav_store.go) / [`frontend-nav/src/components/NavSettingsDialog.vue`](frontend-nav/src/components/NavSettingsDialog.vue)): plugin data is physically isolated from `files_fts` and can only enter via the whitelisted `ParentRPC.SyncPluginSearchItems/RemovePluginSearchItems` channel (session token + factory-id whitelist; the source is fixed server-side from the caller identity and cannot be forged); rowid = hash(source+payload) gives natural idempotent upsert; capacity is capped (100/batch, 20k/plugin, 2048-rune field truncation); uninstalling/deactivating a plugin clears its pushed data by source, eliminating "ghost entries" in global search. Nav plugin sync policy: delayed full reconciliation 5s after boot (idempotent upsert), single-item push on add/edit, full reconciliation after delete/import/auto-cleanup of invalid URLs, full clear when the user turns the sync switch off; `NavSettings.SyncEnabled` is a pointer type defaulting to on, so old settings files keep their behavior after upgrade
- **Desktop-notes knowledge-base authorization: private ↔ kb state machine + idempotent doc_id push** (changed [`internal/pickup/notes.go`](internal/pickup/notes.go) / [`notes_service.go`](internal/pickup/notes_service.go) / [`host_service.go`](internal/pickup/host_service.go) / [`kb_push.go`](internal/pickup/kb_push.go) / [`internal/plugin/impl/vector/rag/rag_service_index.go`](internal/plugin/impl/vector/rag/rag_service_index.go) / [`rag_hooks.go`](internal/plugin/impl/vector/rag_hooks.go) + desktop-notes frontend [`cmd/notes/assets/app.js`](cmd/notes/assets/app.js)): `NotesJoinKB` = push to RAG first, persist only on success (doc_id = `notes-<noteID>` deterministically bound to the business key, so retries are naturally idempotent); `NotesMarkPrivate` / move to trash / delete forever / empty trash = call `rag.remove_documents` to clear documents and vectors first, then persist — any failure aborts and leaves the state unchanged, so no RAG vectors linger; the RAG side adds `CreateDocumentWithID` + `ErrDocNotFound` discrimination for upsert semantics (repeated pushes converge to the same document); `KBPushDocumentWithID` / `KBRemoveDocuments` RPC wrappers; legacy DBs get the `kb_state/kb_id/doc_id` columns auto-added via PRAGMA probing; authorized notes re-push asynchronously after every save to keep RAG content in sync
- **Async knowledge augmentation for normal search (f5)** (new [`internal/service/search_knowledge_augment.go`](internal/service/search_knowledge_augment.go); changed [`internal/service/search_service.go`](internal/service/search_service.go) / [`internal/kernel/kernel.go`](internal/kernel/kernel.go) / [`main.go`](main.go) / [`frontend/src/components/KnowledgeBasePage.vue`](frontend/src/components/KnowledgeBasePage.vue)): Vector-Workshop RAG hits complete **in the background** (1.5s budget, TopK 12, at most 3 aggregated, 60s cooldown, queries ≥2 chars) and are pushed via the `search:results-augment` Wails event; the frontend merges items into the "Knowledge" category only while the query is unchanged — fully decoupled from file search; plugin not running / empty index / timeout all degrade silently and never slow the main search path
- **Video tutorial in Help** (changed [`frontend/src/App.vue`](frontend/src/App.vue) + i18n [`app.json`](frontend/src/i18n/locales/zh-CN/app.json)): a "Video Tutorial" entry sits at the top of the Help sidebar and is the default Help page, embedding the official Bilibili external player (**full https URL** — inside the WebView a `//` protocol-relative URL resolves to `wails://` and breaks the player); if playback fails, one click opens it in the system browser (avoiding the 412 risk control when the WebView connects to Bilibili directly); zh/en i18n included

### 🐞 Bug Fixes

- **Search hang root-cause fix: unbounded serial `os.Stat` in result filtering now bounded by a two-layer 800ms budget** ([`internal/service/search_service.go`](internal/service/search_service.go)): `filterAndRemapSearchResults` used to run **inside** the result branch of the 30s-timeout select — outside the timeout umbrella — and `os.Stat`ed each result file **serially** with no ctx guard; a disconnected SMB share / half-dead USB drive blocks for seconds to tens of seconds per Stat, accumulating into minute-scale "true hangs". Fix: an in-loop soft budget (remaining files skip validation and are returned as-is once exhausted) plus a hard 800ms goroutine cap as a second layer; on timeout it logs a Warn and results still appear
- **Search timeout 30s → 5s bounded + index-rebuild root-cause hint** ([`frontend/src/components/SearchComponent.vue`](frontend/src/components/SearchComponent.vue) + i18n [`search.json`](frontend/src/i18n/locales/zh-CN/search.json)): desktop search must land within 3–5s, so the timeout is clamped to 5s with request cancellation; the watchdog drops from 45s to 6.5s and only covers true Wails-bridge hangs; on timeout the UI shows a root-cause message based on `rebuild_status` (index rebuilding / index loading) instead of leaving the user waiting
- **AI-intent passthrough: zero-threshold hard question words + skip local FTS once classified** ([`internal/execution/search/intent_router.go`](internal/execution/search/intent_router.go) + [`intent_router_test.go`](internal/execution/search/intent_router_test.go) + [`internal/model/model.go`](internal/model/model.go) + [`internal/service/search_service.go`](internal/service/search_service.go)): the old `n<=6` length gate short-circuited **before** the question-word check and missed short questions like "怎么设计架构"; now any query containing 怎么/如何/什么/为什么/为何 is classified IntentAI **regardless of length** (the filename guard "怎么使用.docx" still takes precedence); once classified as AI intent, the normal search returns empty results with an `Intent` field and skips FTS / plugin aggregation / cache writes (AI's internal RAG fallback retrieval is unaffected)
- **AI-intent UI timing: no more flashing "no files found"** ([`frontend/src/components/SearchComponent.vue`](frontend/src/components/SearchComponent.vue)): a new `aiRouted` state keeps the skeleton during loading; when the response carries an AI intent, the empty state and fallback banner yield directly to the AI panel and the query is sent automatically — eliminating "empty state below, spinner above" at the root
- **Plugin user data lost on upgrade: `runtime_cache_rag` added to the preserved list** ([`internal/plugin/marketplace_rollback.go`](internal/plugin/marketplace_rollback.go)): the user-data directories preserved during upgrade/duplicate-registration cleanup are now the named `pluginUserDataDirs` list, which gains `runtime_cache_rag` (the Vector Workshop knowledge-base store), fixing knowledge bases being wiped after an upgrade

## [v0.7.4] - 2026-10-16

> The full **four-ladder intelligence chain** (search intent routing / public AI services / natural-language-to-action / smart briefing) plus **Stage-1 stop-the-bleeding** (circuit-breaker wiring and six small fixes) and **Stage-2 structural governance** (God-function and three over-long files split). Everything stays **pure-local and lightweight** — no large model for routing, no new database writes, and any AI failure degrades gracefully **without affecting core search**. This release is only the **test build** for on-device smoke testing; the stable portable package is packed in a later release window.

### 🔥 Major Features

- **Ladder 1: search intent routing `IntentRouter` (pure-local pre-orchestration classification before the search gate, ~1µs per decision)** ([`internal/execution/search/intent_router.go`](internal/execution/search/intent_router.go) + [`intent_router_test.go`](internal/execution/search/intent_router_test.go) + [`internal/service/intent_route_test.go`](internal/service/intent_route_test.go); changed [`internal/service/search_service.go`](internal/service/search_service.go)): `IntentRouter.Classify` uses package-level precompiled regexes plus prefix matching to output four intents `Unknown/URL/Path/Action` and a `SkipSemantic` routing flag, with **zero network / zero IO / zero large model** (architectural rule: the large model must not do intent routing). The orchestration gate merges "intent skip" and the existing "short-word short-circuit" into one `skipSemantic` three-branch switch — a URL/path skip is exactly equivalent to the short-word path (no SetSearching, no vector-index interruption, no coverage RPC), while plugin aggregated search (500ms) still runs (nav/browser plugins still hit URLs); the hybrid gate adds `!skipSemantic`.
  - **Prefer misses over false positives**: a bare domain must pass a 22-entry trusted-TLD whitelist (`report.txt` / `v1.0` / `draft_backup.com` are not misread as URLs); Chinese domains (ASCII-only charset) fall back to `Unknown` fusion
  - **Action is only tagged, never executed** (execution belongs to Ladder 3): the `Action` class falls back to fusion search, which can still surface the target file
  - **No new standalone switch**, reusing the existing short-circuit path — consistent with "fall back to status quo on failure" and the master-switch mindset
  - **Performance rule as measured**: average **1.03µs/call, 0 heap allocations** (`AllocsPerRun=0`); abnormal inputs (million-char / control chars / over-long backslashes) recover to `Unknown` without panic

- **Ladder 2: public AI services namespace `ai.*` (child-process plugins gain unified main-app AI capability with no duplication)** ([`internal/plugin/parent_rpc_ai.go`](internal/plugin/parent_rpc_ai.go) + [`internal/service/ai_public_service.go`](internal/service/ai_public_service.go) + [`internal/plugin/parent_rpc_ai_test.go`](internal/plugin/parent_rpc_ai_test.go) + [`internal/service/ai_public_service_test.go`](internal/service/ai_public_service_test.go); changed [`internal/plugin/manager.go`](internal/plugin/manager.go) / [`manager_access.go`](internal/plugin/manager_access.go) / [`internal/pickup/ocr_engine.go`](internal/pickup/ocr_engine.go) / [`internal/kernel/background.go`](internal/kernel/background.go)): the protocol layer gains 5 net/rpc methods (`AISummarize` / `AIExtractTags` / `AIClassify` / `AIOCRImage` / `AIEmbed`), following the existing `GetLLMConfigs` pattern, each doing a token check up front.
  - **Token budget enforced at the main-process entry**: `TruncateTextBudget` rune-safe truncation to 500 chars (a plugin cannot bypass even by passing a whole document); the truncation fact is transparently returned via `reply.Truncated` for the caller to surface
  - **Capability layer reuses existing channels**: summarize/tags/classify go through `vector.chat` single-turn plain completion (**not the FC tool channel**, ensuring deterministic short output and no tool-round latency); OCR reuses `pickup.RecognizeCloudImage` (OpenAI-compatible vision, **path instead of base64**, keeping the RPC payload at KB scale); embeddings go through the `vector.generate_embeddings` hook
  - **Degradation discipline**: any failure returns a plain error for the calling plugin to degrade itself, **never bubbling up as a search/core-function failure**
  - **Dependency direction**: the plugin package cannot import service, so the wiring uses `Manager.SetAIPublicHandler` + `plugin.AIPublicHandler` interface inversion (same precedent as `mainUIAction` / `fileIterator`)
  - **Channel trade-off**: per the "Channel Convergence Routing Rules" the ideal home for `ai.*` is the HTTP data plane (gap G-1), but a 500-char small payload fits in ParentRPC (control plane), so **no new HTTP endpoint** to avoid stacking double work with the G-1 migration

- **Ladder 3: natural-language-to-action with user-confirmation gate `ActionGate`** ([`internal/service/action_gate.go`](internal/service/action_gate.go) + [`ai_tool_ui.go`](internal/service/ai_tool_ui.go) + [`action_gate_test.go`](internal/service/action_gate_test.go) + [`frontend/src/components/AIActionConfirm.vue`](frontend/src/components/AIActionConfirm.vue) + i18n [`aiAction.json`](frontend/src/i18n/locales/zh-CN/aiAction.json); changed [`internal/service/ai_service.go`](internal/service/ai_service.go) / [`ai_tool_defs.go`](internal/service/ai_tool_defs.go) / [`ai_tool_defs_test.go`](internal/service/ai_tool_defs_test.go) / [`internal/app/ai_service.go`](internal/app/ai_service.go) / [`internal/kernel/background.go`](internal/kernel/background.go) / [`frontend/src/App.vue`](frontend/src/App.vue) / [`frontend/wailsjs/go/app/AIService.{d.ts,js}`](frontend/wailsjs/go/app/AIService.d.ts)): the FC tool chain gains cross-plugin action orchestration — **any action the AI proposes lands in front of the user and only runs after a nod**.
  - **Single funnel**: the gate is installed on the FC loop's only backbone `chatViaPluginHTTP`, **before** tool execution, covering `Chat` / `ChatStream` (including the true-streaming fallback path); the path-safety red line `ai_tool_exec.go` is **untouched** (authorization and safety validation are separated by responsibility)
  - **Whole-batch preview, one decision**: all write-class actions in a single FC round (`create_file` / `delete_file` / `openclaw`) merge into one `ActionPlan` pushed to a frontend dialog once; a single user "confirm/reject" covers the whole batch, satisfying "preview the whole action sequence before execution"
  - **fail-closed**: confirmation channel unavailable (emitter not injected) / user rejected / 3-minute timeout / goroutine ctx cancelled — all four cases are treated as "not approved": no action runs, nothing is written to disk, and only "the user rejected; explain the original plan and ask for guidance" is fed back to the LLM to adjust
  - **Skips confirmation when `actionGate == nil`**: only the standard `NewAIService` constructor installs the gate, avoiding breaking existing unit tests that construct `&AIService{}` directly; production paths are unaffected
  - **UI actions go through a whitelist and reuse RequestMainUI**: a new `open_ui` tool (FC tool count 7→8), the action name must hit `uiActionAllowlist` (currently only `knowledge.create`), and execution reuses the Kernel's existing `handlePluginUIAction` (same action semantics as the plugin-side `RequestMainUI`), **not a second UI-control logic**; `open_ui` has no file side effects so it is not gated
  - **Overwrite risk surfaced up front**: when a `create_file` target already exists, the summary appends "⚠️ A file with the same name already exists (overwrite risk)" and raises risk medium→high, so the user sees the risk **at confirmation time** instead of failing at execution

- **Ladder 4: smart briefing + related recommendations (zero large model / zero cloud, sidebar collapsed by default, never a popup)** ([`internal/service/activity_ledger.go`](internal/service/activity_ledger.go) + [`internal/service/briefing_service.go`](internal/service/briefing_service.go) + [`internal/app/briefing_service.go`](internal/app/briefing_service.go) + [`frontend/src/components/SearchBriefingPanel.vue`](frontend/src/components/SearchBriefingPanel.vue) + i18n [`briefing.json`](frontend/src/i18n/locales/zh-CN/briefing.json); changed [`internal/file_source/collector.go`](internal/file_source/collector.go) / [`internal/service/watcher_service.go`](internal/service/watcher_service.go) / [`internal/kernel/kernel.go`](internal/kernel/kernel.go) / [`init.go`](internal/kernel/init.go) / [`background.go`](internal/kernel/background.go) / [`internal/model/model.go`](internal/model/model.go) / [`frontend/src/components/SearchComponent.vue`](frontend/src/components/SearchComponent.vue) / [`main.go`](main.go)):
  - **Collection point is the collector's `flushBatch`** (the **deduplicated event** after per-path merge + 500ms batching), not the watcher's `watcher:change` (which is 200ms-throttled and badly undercounts dense writes such as unzipping a thousand files); a new optional `batchHook` (`SetBatchHook` / forwarded via `WatcherService.SetActivityHook`) with a non-blocking callback that **never blocks persistence**
  - **Activity ledger**: **O(1) in-memory accumulation** on final events (today/yesterday adds, modifies, deletes, renames + directory distribution + extension distribution), daily JSON snapshots (30-day rolling, hard cap on distribution entries), flushed on a 5-minute timer plus a final flush on Kernel exit; **no new instrumentation, no database writes, no touching index/vector channels** (~1KB/day)
  - **Briefing** = in-memory ledger aggregation (zero index scan, zero IO); when today has no activity it falls back to yesterday's distribution to fill the body; **related recommendations** = FTS5 keyword search → exclude current-page paths → re-rank by **position weight × time freshness** (freshness tiers `<7d ×1.3` / `<30d ×1.1` aligned with the existing `Ranker.CalcFileWeight`, avoiding a second freshness standard), fully offline and explainable, single query ≤5ms
  - **Frontend**: the search page changes from single column to a "results + right collapsed panel" two-column layout; collapsed state is a 40px vertical strip (briefing icon + vertical title), expanded state a 260px card showing today/yesterday counts, active directories, file types, related files (double-click opens the file); **no popup, no toast**

### 🐞 Bug Fixes

- **Stage-1 stop-the-bleeding N-1 + P1-10: circuit-breaker wiring (semantic-search failures not counted into the business breaker / business hooks not wired to caller-side breaking)** ([`semantic_search.go`](internal/execution/search/semantic_search.go) + [`hybrid_search.go`](internal/execution/search/hybrid_search.go) + [`manager_hooks.go`](internal/plugin/manager_hooks.go)): `semantic_search.go` still had 3 leftover TODOs "caller must RecordFailure itself", so empty results / parse failures / **transport-level error responses (the `resp.Error` that was silently swallowed)** all failed to count into `CircuitBreaker`, so a continuously degrading semantic plugin would never break and every search waited out the timeout window. Fix: empty result `RecordFailure("empty result ...")`, parse failure `RecordFailure("parse error: ...")`, plus new `resp.Error` detection (transient errors `IsTransientError` are exempted with a Warn, and ctx cancellation keeps the P0-3 contract of not counting); **count funneling to avoid double counting** — the `hybrid_search.go` caller side drops the duplicate `RecordFailure` and just logs; `manager_hooks.go`'s `TriggerHook` RPC final result is counted via the new `isCallSideFailure` judging three transport signatures (`hook execution timeout` / `panic:` / `plugin not running|not initialized`), while business errors (rate limited / hook not found) and pre-execution rejections (cooldown / StateError / QuickCheck interception) are exempted to avoid polluting the breaker threshold

- **Silent `mgmt.port` deletion (false-readiness rule broken, N-2)** ([`app_plugin.go`](internal/plugin/app_plugin.go)): `_ = os.Remove(...)` replaced by `removeMgmtPortFile()` — retries 3 times (100ms apart) on transient Windows file locks, logging a Warn if it still fails instead of staying silent; final false-readiness is backstopped by the `waitAppMgmtPort` HTTP health probe

- **Three swallowed errors in clipboard-history DB writes (N-3)** ([`internal/pickup/history.go`](internal/pickup/history.go) + [`runtime.go`](internal/pickup/runtime.go)): `HistoryStore` takes an optional logger (`Runtime.Init` injects it via `SetLogger`, silent when nil to keep tests safe); two touch (timestamp-refresh) errors become Warn; `pruneLocked` now returns an error and its two call sites in `Add` / `SetMaxKeep` log a Warn (the entry is stored / the cap is applied, so pruning failure is not misreported as the main operation failing)

- **Vector Workshop plugin version drift (N-4)** ([`internal/plugin/version.go`](internal/plugin/version.go)): the `VersionVectorPlugin` constant lingered at `0.3.0` while the actual distributed package (`release-test/plugins/vector/plugin.json` + `chajian/vector-v0.3.2.zip`) had advanced to `0.3.2`, two beats behind, causing version comparison / update-hint misjudgement; the constant is aligned to `0.3.2`

- **Unbounded `context.Background()` (N-5)** ([`search_service.go`](internal/service/search_service.go) + [`watcher_service.go`](internal/service/watcher_service.go)): production uses of bare `context.Background()` are actually 5 (the report said 7, with some timing drift), and they are bounded by scenario rather than a blanket 30s — `IterateAllFiles` / `IterateAllFileInfo` get `WithTimeout(5min)` (a full traversal of 860k+ index entries can legitimately exceed 30s, which would false-kill); `watcher_service.Start` switches to `WithCancel` stored on the struct, with `Stop` cancelling first (monitoring is a long-lived service, so a fixed timeout would false-kill file monitoring 30s after startup); the 2 lancedb sites (init / Flush write path) are **deliberately left alone** (Flush is the data-loss-sensitive area just fixed in v0.3.1, and stop-the-bleeding must not introduce new variables)

- **Activity-ledger distribution map silently lost** ([`internal/service/activity_ledger.go`](internal/service/activity_ledger.go)): when creating the day's data bucket, `Dirs` / `Exts` were nil maps, so `incrCapped` silently returned on nil → "counts are right but active directories are always blank", with no error and no panic; `Record` now lazily initialises `Dirs` / `Exts` (also covering the nil-map case from snapshot deserialization)

### 🧹 Refactoring

- **Stage-2 structural governance ①: 963-line God function `tryAutoRebuild` split** ([`rebuild_core.go`](internal/plugin/impl/vector/rebuild_core.go) + new [`rebuild_pipeline.go`](internal/plugin/impl/vector/rebuild_pipeline.go) + [`rebuild_stage_test.go`](internal/plugin/impl/vector/rebuild_stage_test.go)): split into a "**56-line main-scheduler state-machine orchestration** + `rebuildPrerequisites` / `gatherIndexableFiles` / `capBatchFiles` / `resolveBuildSettings` / `persistBatchResult` 5 stage sub-functions", with the Phase 2 parallel pipeline (20+ local variables: atomic / mutex / channel) extracted wholesale into a `phase2Pipeline` struct mapped one-to-one to the original locals plus a `workerBatchState` carrying one worker's accumulated state, so equivalence can be verified line by line. **Test-first, then split**: 5 stage-level unit tests go green on the original code before the split, and the same group must still be green after, turning "behavioral equivalence" from a slogan into an executable assertion

- **Stage-2 structural governance ②: three over-long files mechanically moved by responsibility (function bodies and comments preserved verbatim, 0 logic changes)**:
  - [`internal/pickup/ocr.go`](internal/pickup/ocr.go) 1331 → 475 lines, split into [`ocr_detect.go`](internal/pickup/ocr_detect.go) / [`ocr_split.go`](internal/pickup/ocr_split.go) / [`ocr_recognize.go`](internal/pickup/ocr_recognize.go) / [`ocr_retry.go`](internal/pickup/ocr_retry.go)
  - [`internal/plugin/manager_marketplace.go`](internal/plugin/manager_marketplace.go) 931 → 237 lines, split into [`marketplace_install.go`](internal/plugin/marketplace_install.go) / [`marketplace_download.go`](internal/plugin/marketplace_download.go) / [`marketplace_rollback.go`](internal/plugin/marketplace_rollback.go)
  - [`internal/plugin/remote.go`](internal/plugin/remote.go) 864 → 98 lines, split into [`remote_process.go`](internal/plugin/remote_process.go) / [`remote_rpc.go`](internal/plugin/remote_rpc.go) / [`remote_log.go`](internal/plugin/remote_log.go)
  - **Cross-group shared definitions stay in the original file rather than being force-moved** (`releasePluginContext` / `textBox` / `recStats` / `RemotePlugin`); the OCR split is double-checked against the git original via "non-empty-line multiset" plus position-level line-by-line equivalence with **0 differences**

### ✅ Tests

- New unit tests: `intent_router_test.go` (37 classification cases + panic / timing / allocations), `intent_route_test.go` (2 nil-fallback cases at the wiring layer), `parent_rpc_ai_test.go` (6 cases + `TestTruncateTextBudget`), `ai_public_service_test.go` (3 cases), `action_gate_test.go` (15 cases), `ai_tool_defs_test.go` (tool count 7→8, validating `open_ui`), `activity_ledger_test.go` (9 cases), `briefing_service_test.go` (9 cases), `collector_hook_test.go` (2 cases: only the final event fires after per-path merge / missing hook does not affect persistence), `rebuild_stage_test.go` (5 stage-level cases: breakpoint resume / model-change clear-and-rebuild / final flush persists to disk / tuner profile persistence, etc.)
- `metadata_writer_test.go`: `mockIndexStore` gains a `sync.Mutex` (the collector persists on its own goroutine while the test main goroutine reads, which always trips `-race`)
- `go build ./...` 0 errors; `go test ./... -short -count=1` → **all 21 packages ok, 0 FAIL**; `-race` clean

### 📦 Packaging

- **Version synced in three places**: v0.7.3 → **v0.7.4** ([`kernel.go`](internal/kernel/kernel.go) `AppVersion` / [`wails.json`](wails.json) / [`VERSION`](VERSION))
- **This release builds the test version only** (`scripts/build-test.ps1`, `-tags "localimport,devlog"`) for Ladder-4 on-device smoke testing; **the stable portable package is packed in a later release window**
- The Vector Workshop plugin only had its constant version aligned this time (`internal/plugin/version.go` 0.3.0→0.3.2), **its package was not rebuilt**, so the existing `chajian/vector-v0.3.2.zip` needs no re-import

## [v0.7.3] - 2026-10-15

> Stable release. This version adds the **end-to-end troubleshooting log upload pipeline** (user-initiated → on-device redaction / filtering / truncation → bundle upload) and **"Recommend to Knowledge Base" in the Pickup plugins (Clipboard / Notes)**, and fixes **auto-update aborting with "abnormal path" caused by backslash zip entries**; the Clipboard (v0.1.6) and Notes (v0.2.3) plugins must be re-imported.

### 🔥 Major Features

- **End-to-end troubleshooting log upload** ([`log_upload_service.go`](internal/app/log_upload_service.go) + [`log_redact.go`](internal/app/log_redact.go) + [`log_filter.go`](internal/app/log_filter.go) + [`log_truncate.go`](internal/app/log_truncate.go) + [`marketplace_logs.go`](internal/plugin/marketplace_logs.go) + [`LogUploadSettings.vue`](frontend/src/components/LogUploadSettings.vue)): a new "Log Upload" section in Settings — pick logs → on-device redaction (user-directory / email / phone / IPv4-segment masking) → level + timestamp filtering (error & stack lines always kept) → truncation sampling (files over 20k lines keep the most recent N plus key error lines) → bundle (`files/NNNN-*.log` + `manifest.json` with sha256 / line / error counts / is_truncated) → upload to the marketplace (anonymous: main-app logs ≤2MB; signed-in: plugin logs ≤20MB; 413 / 401 / 429 mapped to user-friendly messages). **Plaintext never leaves the device.**

### 🆕 New Features

- **"Recommend to Knowledge Base" for the Pickup plugins (Clipboard / Notes)** ([`kb_push.go`](internal/pickup/kb_push.go) + [`parent_rpc.go`](internal/plugin/parent_rpc.go) + [`background.go`](internal/kernel/background.go) + [`App.vue`](frontend/src/App.vue)): one-click push a single clipboard entry or note into the Vector Workshop knowledge base; a new generic cross-process "plugin → main UI action" channel `ParentRPC.RequestMainUI(action, params)` (token-validated) lets the main app foreground its window and jump to the "Create Knowledge Base" dialog when none exists; the payload is unified as plain-text `rag.create_document` (images use their OCR text), degrading gracefully with a hint when a plugin runs standalone
- **Embedding model configuration (text / multimodal embedding) in Settings → LLM** ([`embedding_settings.go`](internal/config/embedding_settings.go)): two new cards (default SiliconFlow presets, custom OpenAI-compatible `/embeddings` endpoints), the "Add model" type tabs expanded to 5, AES-GCM-encrypted key storage and connectivity test

### 🐞 Bug Fixes

- **Auto-update aborted with "abnormal path" because of backslash zip entries** ([`update_service.go`](internal/app/update_service.go) + [`build.ps1`](scripts/build.ps1)): `build.ps1` now writes zip entries one by one via `CreateEntryFromFile` instead of `Compress-Archive` (which emitted backslash entries), and the main app adds `normalizeZipEntryName` to normalize before validating (`..` / drive / absolute paths still blocked); also fixed the extra `v` in the update dialog version label
- **OCR / rerank model picker hid preset models** ([`App.vue`](frontend/src/App.vue)): the model field switched to a `<select>` that lists all preset models for preset providers (custom providers keep free input)

### ⚡️ Performance

- **Screenshot plugin v0.1.7**: long-line OCR segmentation ("three-stage rocket") so dark log lines are no longer decoded as all-"2"; det input 960→1280, rec retry width 800→1280

### 🛠 Tooling

- New tests: [`log_redact_test.go`](internal/app/log_redact_test.go), [`log_truncate_test.go`](internal/app/log_truncate_test.go), `TestNormalizeZipEntryName` / `TestDownloadUpdateAcceptsBackslashEntries`; the binding contract test now covers `LogUploadService`

### 📦 Packaging

- **Version synced in three places**: v0.7.2 → **v0.7.3** ([`kernel.go`](internal/kernel/kernel.go) `AppVersion` / [`wails.json`](wails.json) / [`VERSION`](VERSION))
- **Main app artifact**: `release/hechugui-xunji-v0.7.3-portable.zip` (17.2MB, built by `build.ps1`, no localimport / devlog tags; the zip contains exe 29.3MB + onnxruntime.dll + two marketplace public-key files, all entries use forward slashes, binary version string verified as v0.7.3)
- **Plugin artifacts**: `chajian/clipboard-v0.1.6.zip` (7.2MB) + `chajian/notes-v0.2.3.zip` (8.3MB), **re-import required** (new "Recommend to Knowledge Base" entry)

## [v0.6.3] - 2026-10-09

### 🔥 Major Features

- **Cross-plugin unified aggregated search** ([`search_provider.go`](internal/plugin/search_provider.go) + [`search_aggregator.go`](internal/plugin/search_aggregator.go) + [`search_service.go`](internal/service/search_service.go) + [`SearchComponent.vue`](frontend/src/components/SearchComponent.vue)): a new optional `SearchProvider` plugin interface plus a main-app aggregator fan out searches to running plugins concurrently — app plugins via mgmt HTTP `GET /app/search`, service plugins via RPC `method="search"` — with a 500ms per-plugin hard timeout, in-flight results dropped on parent-ctx cancellation, and `(Type,Payload)` dedup (URLs lowercased); local search and plugin aggregation start concurrently, so a slow plugin only drops its own arm without affecting file results. The search page gains category tabs (All/Files/URLs/Notes) and result activation (`OpenURL`/`open_file`/`open_note`); app plugins implement nav/notes providers and `POST /app/open-item`
- **Holo Media Library configurable filter rules + video container detection** ([`holomedia/filter.go`](internal/plugin/impl/holomedia/filter.go) + [`config_hook.go`](internal/plugin/impl/holomedia/config_hook.go) + [`video.go`](internal/plugin/impl/holomedia/video.go) + [`MediaFilterSettings.vue`](frontend/src/components/MediaFilterSettings.vue)): filters expanded into four path blacklists (keyword / suffix / filename regex / directory segment) plus two thresholds (min edge / min size), each rule carrying a scope (all/image/video/audio); a new `{pluginID}.set_config` config-write contract (whitelist validation + invalid-regex receipt) re-evaluates the existing index on save; new video container magic-number detection (mp4/webm/ogg/ts/mkv/avi/flv/asf/mpg/rm) flags pseudo-videos and in-app playability, with existing videos validated on start; a new "Media Filtering" section in Settings
- **Windows Smart App Control (SAC) interception detection & hints** ([`sac_windows.go`](internal/utils/sac_windows.go) + [`sac_warning.go`](internal/app/sac_warning.go)): cross-platform SAC status read and error-signature detection (Win32 codes 225/226, NTSTATUS, HRESULT, text), a one-time popup after a delayed startup check, and self-recovery guidance (instead of "corrupted binary") when a plugin launch is blocked by SAC

### 🆕 New Features

- **Pickup family split into independent apps**: removed the `cmd/pickup` all-in-one entry and added [`cmd/screenshot`](cmd/screenshot/) (standalone screenshot + text-extraction window); [`host_service.go`](internal/pickup/host_service.go) now enables capabilities (clipboard monitoring, OCR download) per plugin ID
- **WeChat-style HTML overlay screenshot** ([`shot_wechat.go`](internal/pickup/shot_wechat.go)): hide window → capture full screen → topmost overlay → canvas selection → save/copy/OCR, replacing the native GDI overlay
- **Manual recovery entry for retained uninstall data** ([`plugin_retirement.go`](internal/plugin/plugin_retirement.go)): `_retired_meta.json` ownership metadata, registration-key alias matching and directory fallback inference; a "Restore historical data" button in the plugin manager
- **Local zip import supports in-place upgrade** ([`local_import.go`](internal/plugin/local_import.go)): version negotiation → stop old process → atomic replace (`.bak` backup) → migrate user data → re-register with the previous enabled state; `InstallFromLocalZip` returns `plugin_id`, and the store page asks whether to restore retained data

### 🐞 Bug Fixes

- **OpenClaw model-status probe always failed** ([`openclaw_model_config.go`](internal/service/openclaw_model_config.go)): setting `cmd.Stdout` then calling `cmd.Output()` raised `exec: Stdout already set` and the command never ran; switched to `cmd.Run()` + reading the buffer
- **Watcher exclusion rules not persisted (lost on restart)** ([`model.go`](internal/model/model.go) + [`config_service.go`](internal/service/config_service.go)): added the `AppConfig.WatcherExcludes` field and `watcher_excludes` read/write + `toStringSlice` normalization, fixing silent drops caused by a failed Wails `[]interface{}` assertion
- **AI Markdown `[source N]` placeholder leak** ([`aiMarkdown.ts`](frontend/src/utils/aiMarkdown.ts)): `__REFTAG_0__` was treated as bold by marked; changed to `@@REFTAG_0@@`
- **LanceDB small-table index build KMeans failure** ([`lancedb_ffi.go`](internal/plugin/impl/vector/index/lancedb_ffi.go)): partitions changed from a fixed 256 to a row-count-adaptive `min(256, max(1, rows/64))`, avoiding "centroids > vectors" forcing permanently degraded brute-force search
- **Plugin patrol false restarts** ([`patrol.go`](internal/plugin/patrol.go)): plugins that don't support HTTP `/health` and register no `health` hook (e.g. holomedia) are now treated as healthy
- **Existing holomedia videos not validated**: container validation added on start to hide pseudo-videos and backfill playability
- **Image preprocessing warning spam** ([`image_preprocess.go`](internal/plugin/impl/vector/embed/image_preprocess.go)): dropped `.ico/.svg` which Go cannot decode

### ⚡️ Performance

- Aggregated-search bulkhead isolation (500ms total / per-plugin budget; plugin jitter doesn't propagate to the main search)
- Per-plugin-ID on-demand clipboard monitoring and OCR download, reducing unrelated process overhead and stale history
- Vector rebuild noise reduction (fallback list capped at 20 entries; `plugin not ready (preparing)` downgraded from warning to debug)
- Log-noise reductions: [`config.go`](internal/plugin/config.go) missing-residual-dir Warn→Debug, [`manager_lifecycle.go`](internal/plugin/manager_lifecycle.go) uninstalled-plugin ops Error→Warn
- **AI confidence chain removed** end to end (fields, UI, i18n)

### 🛠 Tooling

- New build target `cmd/screenshot`; new/extended tests: [`sac_test.go`](internal/utils/sac_test.go), [`video_test.go`](internal/plugin/impl/holomedia/video_test.go), [`filter_test.go`](internal/plugin/impl/holomedia/filter_test.go) (scoped rules / scope isolation / invalid-regex skip)

### 📖 Documentation

- New FAQ category "AI Assistant & OpenClaw" ([`faqdata/09-AI助手与OpenClaw/`](internal/app/faqdata/)); updated 03-vector-workshop (OpenClaw moved out), 04-plugin system, 05-holomedia (filter table + video opening Q15) and the README index

### 🗑 Removals & Refactoring

- Removed the `cmd/pickup` all-in-one entry; removed the native overlay / color picker ([`colorpicker.go`](internal/pickup/colorpicker.go) / [`shotoverlay.go`](internal/pickup/shotoverlay.go)) and the color-picker / bookmark bindings

### 📦 Packaging

- **Version synced in three places**: main app v0.6.2 → **v0.6.3** ([`kernel.go`](internal/kernel/kernel.go) `AppVersion` / [`wails.json`](wails.json) / [`VERSION`](VERSION))

## [v0.6.1] - 2026-10-08

### 🔥 Major Features

- **Holo Media Library plugin (holomedia)** ([`internal/plugin/impl/holomedia/`](internal/plugin/impl/holomedia/) + [`media_kind.go`](internal/plugin/media_kind.go) + [`local_media.go`](internal/app/local_media.go)): unified ingestion for images/videos/audio (in-memory store + JSON snapshot, avoiding frequent DB operations); thumbnail generation, EXIF metadata (camera/GPS/taken-time), image vectors pushed to the vector plugin (search images by text); hybrid "keyword + semantic" search with automatic degradation; bounded queue + memory guard + worker pool against OOM; pulls the media manifest from the main app on start (via parent RPC as the single source of truth); three-tier noise filtering (0B files always filtered, images <10KB filtered, sticker/WeChat-WorkWork chat-image directory keywords), applied to existing records on restart; frontend UI with zh/en i18n (holomedia.json) + a holomedia FAQ
- **Watcher event filtering subsystem** ([`internal/file_source/filter.go`](internal/file_source/filter.go) + [`watcher.go`](internal/file_source/watcher.go)): tames IM cache event storms (WXWork/Profiles/Cookies-journal high-frequency MODIFIED spam) — a built-in blacklist (wxwork/cefcache/webstorage/appdata/WeChat/QQ/DingTalk/Steam/system dirs/dev dependencies + .journal/.exe/.dll suffixes) intercepts at the first line of the event callback, and blacklisted directories are skipped at watch-mount time; user-defined exclusion rules (`*` wildcards, configurable in Settings, effective immediately while running, persisted as `watcher_excludes`); files >200MB skipped; filtered events aggregated into one `FILTERED` summary line per 10s
- **Desktop notes plugin (notes)** ([`cmd/notes/`](cmd/notes/) + [`internal/pickup/notes*.go`](internal/pickup/)): standalone window GUI plugin, with FAQ and i18n updates

### 🆕 New Features

- **AI assistant media semantic search tool `search_media`** ([`ai_tool_media.go`](internal/service/ai_tool_media.go) + [`ai_tool_defs.go`](internal/service/ai_tool_defs.go)): ask the AI assistant "find me a photo of a sunset at the beach" and it searches the Holo Media Library (semantic for images, filename keywords for video/audio), returning results with path/dimensions/taken-date; clear fallback copy when the plugin isn't running or the query is empty; FC tool count 6 → 7
- **Invalid index cleanup** ([`watcher_service.go`](internal/service/watcher_service.go) `CleanupInvalidIndexes`): walks the existing index and moves records matching the filter rules through the same chain as incremental deletion (tombstone soft delete + vector delete hook + search-cache invalidation), idempotent; a "Clean Up Invalid Index" button with a confirmation dialog and scanned/cleaned/failed counters added to Settings
- **Nav plugin joins the parent RPC** ([`runtime.go`](internal/pickup/runtime.go) + [`app_plugin.go`](internal/plugin/app_plugin.go)): the main app hands `--parent-rpc` + a session token to the pickup host on launch (env-var transport to avoid cmdline snooping, revoked on exit); the host reads LLM config via RPC first and falls back to the config file when running standalone — the same config authority as the vector plugin
- **LLM settings UI rework** ([`App.vue`](frontend/src/App.vue) + [`llm_settings.go`](internal/config/llm_settings.go)): model list layout rework + guided form rework, API key show/hide toggle, configuration moved to a standalone service

### 🐞 Bug Fixes

- **Vector plugin LLM config "save not taking effect"** ([`parent_rpc.go`](internal/plugin/parent_rpc.go) + [`context.go`](internal/plugin/context.go)): root cause — the plugin child-process context never received the main app's config manager, so `getGlobalLLMByID` was always empty and the frontend showed `configured=false`; fix — the bidirectional RPC gains `GetLLMConfigs` (main app as the single source of truth, pushing all models incl. decrypted keys + the default model), consumed on the plugin side via `List/Find/GetGlobalLLMConfig`, consistent with the v0.6.0 bidirectional-RPC architecture (the "child process reads the config file directly" approach was rejected)
- **Frontend XSS sanitization & AI Markdown rendering hardening** ([`sanitize.ts`](frontend/src/utils/sanitize.ts) + [`aiMarkdown.ts`](frontend/src/utils/aiMarkdown.ts))
- **Wails binding contract regressions**: all new bound methods keep ≤2 return values (the cleanup API returns `map[string]int`); contract tests green

### 🛠 Tooling

- App icon update ([`build/appicon.png`](build/appicon.png) + [`build/windows/icon.ico`](build/windows/icon.ico)); build script adjustments ([`scripts/build.ps1`](scripts/build.ps1) / `build-test.ps1`); FAQ data updates (plugin system / troubleshooting; the album FAQ was replaced by the holomedia FAQ)

### 📦 Packaging

- **Version synced in three places**: main app v0.6.0 → **v0.6.1** ([`kernel.go`](internal/kernel/kernel.go) `AppVersion` / [`wails.json`](wails.json) / [`VERSION`](VERSION), also fixing a duplicated BOM in VERSION); plugin versions unchanged (vector 0.3.0 / holomedia 0.1.0 / notes 0.2.0)
- **Full regression**: `go build ./...` passes; `go test ./...` all green except the legacy `TestWailsBindContract/WindowService`; `npm run build` passes

## [v0.6.0] - 2026-10-04

### 🔥 Major Features

- **Nav (URL-bookmark) plugin, end to end** ([`cmd/nav/`](cmd/nav/) + [`frontend-nav/`](frontend-nav/) + [`internal/pickup/nav_*.go`](internal/pickup/)): nav-plugin.exe runs as an independent window process (double-click the exe for standalone mode; launched from the main app it runs in managed mode, with data directories isolated per mode); Netscape bookmark HTML import ([`netscape.go`](internal/pickup/netscape.go)); AI smart classification with a three-level LLM source priority (user-defined → auto-read from the vector plugin's llm_api_url/llm_model/encrypted key → domain-rule fallback; a failed batch falls back for that batch only without blocking the import, with the fallback count reported); real-time import progress (x/y + current LLM source); LLM settings support custom API URL/key/model with connectivity testing, the key is encrypted at rest (empty keeps the original value); closing the window exits, optional tray persistence; the v0.2.0 hot-list & layout plan iterates alongside. See knowledge-base articles《网址导航插件一期实现_v0.1.0》《网址导航v0.2.0方案_热点榜单与布局收揽》
- **OpenClaw subsystem removed entirely** (-15 sites / ~10k lines): deleted the cmd/openclaw standalone proxy, internal/service/openclaw_manager.go and ai_openclaw.go, internal/kernel/openclaw.go, the album bridge (openclaw_bridge), vector act skill hooks (openclaw.go / openclaw_exec / openclaw_skill / hook_skill) and the frontend OpenClawService bindings; LLM model configuration moved to a standalone service ([`llm_settings.go`](internal/config/llm_settings.go) + [`openclaw_model_config.go`](internal/service/openclaw_model_config.go)); the AI assistant's FC tool chain (search_files/read_file/create_file/delete_file/list_directory/ask_user) now reaches tools directly without a proxy process

### 🆕 New Features

- **Frontend i18n EN support** ([`frontend/src/i18n/`](frontend/src/i18n/)): i18n infrastructure and English locale wiring; see knowledge-base article《前端国际化EN支持_v1.0》
- **Clipboard pickup extension** ([`cmd/clipboard/`](cmd/clipboard/) + [`internal/pickup/`](internal/pickup/history.go)): clipboard history capture and hot-topic aggregation (hot.go), with clipboard/history/hot/runtime unit tests
- **Log mode split & tracing** ([`logmode_dev.go`](internal/utils/logmode_dev.go) / [`logmode_release.go`](internal/utils/logmode_release.go) / [`logtrace.go`](internal/utils/logtrace.go)): compile-time dev/release log modes + trace utilities
- **Frontend test infrastructure**: vitest config migration ([`vitest.config.ts`](frontend/vitest.config.ts) + [`frontend/src/test/`](frontend/src/test/)) and an `.npmrc` pinning legacy peer resolution (avoids an npm 10.9.3 crash parsing vitest 4.x optional peers)

### 🐞 Bug Fixes

- **Vector (智能工坊) plugin stability quartet (v0.2.22 → v0.3.0)**:
  - **Qdrant 30109 "collection already exists" idempotent probing** (host-side GET probe before createCollection; first start against an upgraded legacy plugin library no longer misreports unavailability)
  - **Self-healing chain, three defects fixed** ([`manager_lifecycle.go`](internal/plugin/manager_lifecycle.go) / [`manager_circuit_breaker.go`](internal/plugin/manager_circuit_breaker.go) / [`manager_hooks.go`](internal/plugin/manager_hooks.go)): after a process death, state=loaded with a dead RPC client made Start fail unconditionally and the circuit breaker lock the plugin → new `NeedsReinit()` self-heal reload; Patrol restart mistakenly used the breaker cooldown (5min) as the restart delay → fixed to 2s, restart time 5:06 → ~7s; QuickCheck rejection logs throttled per plugin to 30s (previously one line per second)
  - **Index-build memory-peak OOM mitigation** ([`embedrules/`](internal/plugin/embedrules/) shared rules package + omitempty protocol slimming + batch-surplus reuse + dispose-after-use cache): RPC frame 130MB → ~19MB, dual-process instantaneous peak cut ~95%, transfer for 868k files -81% (non-indexable files pre-filtered without Stat), fetch rounds 17 → 1
  - **Host-side death forensics** ([`remote_forensics.go`](internal/plugin/remote_forensics.go), new): exit codes logged unconditionally with NTSTATUS verdict translation (OOM 0xC0000017 / access violation 0xC0000005 / stack overflow, etc.) + psapi memory sampling curve (10s, ring of 180) + 80-line stderr tail → a crash forensics report is synthesized within 1s of death at `plugins/<id>/logs/crash-*-host.log`; live-verified: after a taskkill kill the plugin self-heals back in 94s
  - MkdirAll before writing `.migration_done` (a missing vector_storage directory previously re-ran the migration scan on every start)
  - **Related plugin repo**: qdrant_engine 0.1.7 auto-falls back when its port is taken and writes the new port back to plugin.json (shipped alongside from the separate Qdrant repo)
- **Plugin uninstall chain, second round of fixes**: App uninstall deadlock & retention-determination fix ([`plugin_retirement_test.go`](internal/plugin/plugin_retirement_test.go) adds HasRetirableData regressions); misleading vector copy in the uninstall confirmation dialog corrected ([`PluginUninstallConfirm.vue`](frontend/src/components/PluginUninstallConfirm.vue)); see knowledge-base articles《App插件卸载死锁与留存判定二次修复_v1.0》《插件卸载确认框向量文案误导修复_v1.0》

### 📖 Documentation

- 9 new knowledge-base articles (`.trae/documents/`): arch-assist P0, Qdrant idempotent probing, vector self-healing chain, memory-peak OOM mitigation, death forensics, uninstall deadlock second fix, uninstall dialog copy, frontend i18n EN, nav plugin phase 1/2 plans

### 📦 Packaging

- **Version alignment**: main app v0.5.21 → **v0.6.0** ([`kernel.go`](internal/kernel/kernel.go) / [`wails.json`](wails.json) / [`VERSION`](VERSION) three-way sync, also fixing the stale v0.5.25 in VERSION); vector plugin v0.2.25 → **v0.3.0** ([`version.go`](internal/plugin/version.go) + deployed plugin.json sync + `staging/vector-v0.3.0/` package)
- **Full regression**: `go build ./...` + `go test ./...` all 20 packages green (plugin 41.7s / vector 37.6s); live smoke: plugin registered as `智能工坊 v0.3.0`, migration marker `(to_version=0.3.0)` written, forensics report on disk within 1s, self-heal revival in 94s; test main exe 27.3MB + vector-plugin.exe 14.5MB (`-ldflags "-s -w"`) deployed to release-test

## [v0.5.21] - 2026-09-28

### 🤖 Architecture Assist P0 (Fast Mode, End to End)

- **archassist subpackage** ([`internal/service/archassist/`](internal/service/archassist/)): schema (types / scoring formula / EstimateTokens), context (whitelist extractor + docStore cache + arch_context JSON parsing/degradation), validate (confidence backend validation matrix + origin_check rolling-window audit + verbatim Quote location with a first-20-rune prefix fallback), refcheck (four-step reference pipeline: strip fences/inline code/links → parse [n]/[1-3]/[Gn] → drop unreferenced sources and renumber by first occurrence → re-render; pure functions), search (two-tier retrieval strategy with token budgets)
- **Trust chain** ([`ai_stream.go`](internal/service/ai_stream.go) `postProcessArchReply`): model output is validated before adoption — an invalid arch_context JSON retries once with the concrete parse error attached, then falls back to `DegradeReply`; explicit-mode three-condition failures degrade item by item (Evidence set to Invalid without clearing; out-of-whitelist sources forced to missing); inferred confidence is hard-capped at 0.6; ≥3 systematic fabrications inside the origin_check window append a warning to the rendered reply; ref_fix change trails are written to a JSONL audit
- **V2 true-streaming bypass**: arch mode is skipped when `isStreamV2Enabled() && lastArch == nil` (token-by-token push cannot be post-processed as a whole), routing through the FC path with the existing simulated streaming chunking, transparent to users
- **Reference protocol untouched**: the re-ranked source list flows through `BuildArchReferences` ([`schema.go`](internal/service/archassist/schema.go)) into the existing `lastKbReferences` and ships with the done event; the frontend reference cards render directly with `[n]` ↔ list index alignment
- **Frontend tag rendering** ([`aiMarkdown.ts`](frontend/src/utils/aiMarkdown.ts) + [`SidebarAIAssistant.vue`](frontend/src/components/SidebarAIAssistant.vue)): amber (to be confirmed) / gray (general knowledge) pill tags (`:deep(.arch-tag-*)`); claims not covered by retrieved material now degrade explicitly instead of blending in silently
- **3 implementation defects fixed during development** (exposed by unit tests): `resolveRoots` held the `rootsMu` write lock while `detectRoots` re-acquired an RLock → non-reentrant RWMutex deadlock (test hung), fixed via `detectRootsLocked` with a caller-holds-lock contract; `RefCheckResult.Changes` assigned to a local and lost; range reference `[1-3]` rendered out of ascending order after renumbering (§5.2 step 3) — render() now allocates after `sort.Ints`
- **Verification**: 19 archassist unit tests green (scoring formula 6 / confidence matrix 8 / refcheck 9 / reference assembly); `go build ./...` + `go vet` pass; full-repo `go test ./... -count=1` green (incl. the `tests` regression suite); frontend vitest 17/17; see knowledge-base article《架构辅助助手P0实施_v1.0》

### 📦 Packaging

- **Version sync**: main app v0.5.20 → v0.5.21 ([`VERSION`](VERSION) / [`wails.json`](wails.json) / [`kernel.go`](internal/kernel/kernel.go#L22))
- Official main app package: `release/hechugui-xunji-v0.5.21-portable.zip` (19,799,008 bytes, 2026-09-28; contains `hechugui-xunji.exe` 36,557,824 bytes + `onnxruntime.dll` 14,677,528 bytes; `wails build -tags=desktop,wv2runtime.download,production -ldflags "-s -w -H windowsgui"`, `go version -m` verified tags/ldflags embedded and the binary contains `v0.5.21` with no stale version strings, zip SHA256 `D9D7366F…79C6FD`)

## [v0.5.20] - 2026-09-27

### 🩹 AI Error Card "[object Object]" & Search Recall Fix

- **`[object Object]` root-cause fix** ([`useAIStream.ts`](frontend/src/composables/useAIStream.ts) / [`useErrorHandler.ts`](frontend/src/composables/useErrorHandler.ts)): the streaming error event wrapped backend strings into a `{ message: ... }` object; `String(plain object)` produced `"[object Object]"`, so all seven error branches (rounds / OpenClaw / timeout / API key / balance / streaming / loading) never matched and every failure fell to the generic "AI assistant unavailable" fallback card, losing the real error type. Fix: pass strings through directly at call sites + `handleAIError` now normalizes three input shapes (Error / object with `message`|`error` fields / plain string); Wails promise string-rejects are covered as well
- **Error guidance correction** ([`App.vue`](frontend/src/App.vue)): the streaming-error watcher no longer prepends the misleading "AI 通信失败：" prefix (the error card carries its own title, so non-communication errors such as max-rounds exhaustion are no longer labeled as communication failures); hardened error extraction on the catch path (`err instanceof Error` check instead of `(err as Error).message`, which is always undefined for string rejects)
- **FTS5 special-character escaping** ([`fts.go`](internal/search/fts.go)): `escapeFTS` only escaped double quotes; tokens containing `-` (e.g. `SEC-`) were concatenated raw, triggering `fts5: syntax error near "*"` and zeroing the whole query. Fixed by wrapping tokens containing `" - + : ^ * ( )` in double quotes as phrase queries (prefix-match semantics unchanged); added `TestEscapeFTS` with 6 cases + a hyphen-query case
- **Semantic grace window 200→1200ms** ([`hybrid_search.go`](internal/execution/search/hybrid_search.go)): comments claimed semantic search finished in 40~200ms, but measured plugin ONNX embedding + vector retrieval takes 0.5~1.35s, so the old grace window always timed out and hybrid search permanently degraded to keyword-only. Changing the constant covers existing users out of the box (`DefaultConfig` leaves `SemanticWaitMs` zero → falls back to the constant); the 5s background timeout stays unchanged
- **Semantic threshold floor 0.7→0.3, unified end to end** (reverses the earlier "leave it alone" decision): an absolute threshold of 0.70 is an "always-empty" cut for `bge-small-zh-v1.5` (short-query vs long-document cosine ceiling 0.50~0.68; measured top scores 0.59~0.68 were all rejected → the semantic path returned 0 hits forever). Lowered to a floor of 0.3 that only blocks cross-topic noise; effective ranking is left to top_k + RRF rank fusion (P3-9, merges by rank only and never compares the two heterogeneous score domains BM25 vs cosine, so low-scoring semantic hits cannot perturb the keyword list). Six sync points: exported `SemanticMinScoreFloor=0.3` in [`semantic_search.go`](internal/execution/search/semantic_search.go), both AI-search sites in [`ai_search.go`](internal/service/ai_search.go) (HookVectorSearch / HookRAGSearchAll) reference it cross-package, plugin fallback in [`hook_index.go`](internal/plugin/impl/vector/hook_index.go), `ragDefaultMinScore=0.3` in [`rag_service.go`](internal/plugin/impl/vector/rag/rag_service.go), and the keyword cross-validation in [`rag_service_retrieve.go`](internal/plugin/impl/vector/rag/rag_service_retrieve.go) now references the constant to prevent future drift
- **Verification**: full-repo `go test ./... -count=1` (20 packages green, incl. the `tests` regression suite) + vitest 17/17; official build & verification in the 📦 Packaging section below (built 2026-09-27 19:53, SHA256 `FEC11E48…21F60`, includes all fixes in this section); details in the knowledge-base article《AI对话错误卡objectObject与搜索召回异常修复_v1.0》

### 🤖 AI Chat Max-Rounds Fix & Error Guidance Correction

- **Default tool rounds 3→8** ([`ai_service.go`](internal/service/ai_service.go) `getMaxToolRounds` + [`model.go`](internal/model/model.go) `DefaultStreamConfig`): a single semantic search can take 12-16s (index-rebuild local fallback), so with the old default of 3 rounds the LLM's multi-round retrieval frequently hit the cap and failed outright; also fixed two stale "default 2" comments and 3 test assertions
- **Soft landing on exhausted rounds** (after the `chatViaPluginHTTP` loop): instead of throwing `tool calling exceeded max rounds (N)`, a wrap-up instruction is appended and `/chat/tools` is called once more with an **empty tool set** (the plugin side tags `Tools` with `omitempty`, so the LLM request carries no tools → forced plain-text answer), letting the LLM compose a summary from the information already gathered; only a final failure returns the user-readable error "AI 处理轮数已达上限（N 轮）且未能生成总结回答，请重试或简化问题"
- **Frontend error guidance correction** ([`useErrorHandler.ts`](frontend/src/composables/useErrorHandler.ts)): `handleAIError` gained a max-rounds branch at the top (matches `轮数`/`max rounds`; guides "retry / split the question / feedback" instead of the misleading "check plugin startup / API key" fallback); `parseBackendError`/`getShortErrorMessage` now also match `'AI 助手暂不可用'` (previously matched `'AI 助手暂时不可用'` — one character off from the actual backend copy, so the branch never hit)
- **Verification**: `go build ./...` passed; `go test ./internal/service/... ./internal/model/...` green; frontend `npm run build` succeeded

### 🗃 Plugin Uninstall Data Retirement & Restore

- **Uninstall confirmation dialog** ([`PluginUninstallConfirm.vue`](frontend/src/components/PluginUninstallConfirm.vue) new, shared by manager page / detail page): pops before uninstalling with a "keep vector data and models" checkbox **unchecked by default (full delete by default)**; unchecked shows a red warning "permanently deletes all local data (incl. vector index and downloaded models), unrecoverable", checked notes retained data stays on this machine only (no upload, no network)
- **Data retirement on uninstall** ([`plugin_retirement.go`](internal/plugin/plugin_retirement.go) new): `UninstallPlugin` gains a `keepData` parameter; when keep is checked, whitelisted data directories (`vector_storage`/`model`) are first moved via `moveDirRetry` (3 attempts × 300ms, tolerating Windows file locks) into `plugins/_retired/<plugin-id>_<timestamp>[_n]/`, everything else is deleted as before; `plugin.json` and other configs are always deleted with the uninstall, preventing stale configs from polluting reinstalls
- **Restore on reinstall** ([`PluginStorePage.vue`](frontend/src/components/PluginStorePage.vue)): after a successful install the store auto-detects retired data for that plugin under `_retired` and, if found, asks "retired data detected" — **restore data** (moved back into the plugin directory within the "loaded but NOT started" safety window; restore is refused if the target already exists to prevent overwriting) or **discard retired data**; an existing vector index works immediately after reinstall, no rebuild needed
- **Scan isolation** ([`config.go`](internal/plugin/config.go)): the plugin scanner skips `_`-prefixed system directories, so `_retired` is never mistaken for a plugin; interfaces extended with `CheckRetiredData` / `RestoreRetiredData` / `DiscardRetiredData` ([`plugin_install_service.go`](internal/app/plugin_install_service.go) Wails passthrough)
- **Privacy copy sync** ([`PluginManagerPage.vue`](frontend/src/components/PluginManagerPage.vue)): "Uninstall plugin: local plugin data is fully cleared by default with no background residue; only when you explicitly check 'keep' is the data staged on this machine, restorable after reinstall or discardable at any time"
- **Verification**: `go test ./internal/app/ ./internal/plugin/...` green (incl. Wails binding contract tests); frontend `npm run build` passed

### 📦 Packaging

- **Version sync**: main app v0.5.19 → v0.5.20 ([`VERSION`](VERSION) / [`wails.json`](wails.json) / [`kernel.go`](internal/kernel/kernel.go#L22))
- Official build: `release/hechugui-xunji-v0.5.20-portable.zip` (19,674,594 bytes, 2026-09-27 19:53; contains `hechugui-xunji.exe` 36,166,144 bytes + `onnxruntime.dll` 14,677,528 bytes; built with `wails build -tags=desktop,wv2runtime.download,production -ldflags "-s -w -H windowsgui"`, `go version -m` confirms tags/ldflags baked in and the binary carries `v0.5.20` with no stale version strings, exe SHA256 `FEC11E48…21F60`)

## [v0.5.15] - 2026-09-07

### 🔥 Vector Resume Without Full Rebuild After Interrupted Exit

- **Root cause**: the real resume baseline is the index data itself (LanceDB table + `lance_ids.json` sidecar; `vector_index.json` in local mode), while `phase2_checkpoint.json` holds counters for logging only. Two defects stacked into a full rebuild on restart — ① `Stop()` waits only 2 seconds before force-closing, so ONNX final-batch inference + LanceDB FFI Flush (tens of seconds) usually never lands; a hard kill skips all teardown. ② Flush persistence is not atomic: window A (`deleteChunks` done, `addRecords` pending) leaves table rows < sidecar ids (MISMATCH); window B (`addRecords` done, `saveSidecar` pending) leaves the sidecar stale → after restart `Exists=false` duplicates writes, producing `(file_id, chunk_index)` duplicate rows. Startup validation's old remedy for both was "backup + drop sidecar + rebuild empty table", **amplifying a small tail loss into a full rebuild**
- **Lossless repair first (the table is the biggest asset)** ([`lancedb_index_write.go`](internal/plugin/impl/vector/index/lancedb_index_write.go) / [`manager_state.go`](internal/plugin/impl/vector/manager_state.go)): MISMATCH → `RebuildSidecarFromTable()` rebuilds the sidecar from actual table data, tail loss resumes incrementally; duplicate rows → `DeduplicateRows()` removes whole files containing duplicates for partial re-indexing; only unreadable tables fall back to full remediation
- **Atomic writes end to end** ([`lancedb_index.go`](internal/plugin/impl/vector/index/lancedb_index.go) / [`vector_index.go`](internal/plugin/impl/vector/index/vector_index.go) / [`rebuild_engine.go`](internal/plugin/impl/vector/rebuild_engine.go)): `saveSidecar` / local `save()` / `savePhase2Checkpoint` all use tmp+rename, eliminating window B; corrupted local index files are backed up as `.corrupted` before starting fresh
- **Verification**: `go build` + `go test ./internal/plugin/impl/vector/... -count=1` all green

### 🐞 Batch-Switch ETA Fix + Notice Interlude Removal

- **ETA disappearance** ([`rebuild_core.go`](internal/plugin/impl/vector/rebuild_core.go) / [`StatusBar.vue`](frontend/src/components/StatusBar.vue)): during batch switching the speed estimate is unset (`EtaSeconds=-1`) and the remaining time vanished entirely, looking like a missing feature; the frontend now handles -1/0/positive as three branches (-1 renders a placeholder instead of nothing), displaying normally once speed samples accumulate
- **Interlude removal** ([`App.vue`](frontend/src/App.vue)): the notice interlude mechanism is fully removed along with residual `animationiteration` listeners; grep confirms `interlude|marqueeRounds|INTERLUDE` are all cleared

### ⚡ Vector-First Scheduling + Incremental FTS Startup

- **CPU contention yield** ([`fts_builder.go`](internal/execution/index/fts_builder.go) / [`search_service.go`](internal/service/search_service.go)): at startup the app's FTS build (250k files, jieba tokenization + FTS5 writes) ran fully concurrent with vector rebuilding with zero coordination, inflating the vector ETA to 6.7 hours in testing. FTS now checks vector status after each batch flush (busy = initializing/building/merging, matching the plugin's own criteria) and yields the CPU for 2 seconds while rebuilding (cancellable); FTS is a compensatory background task (reconcile sweep backstops it), so finishing later has no business impact
- **Incremental FTS startup build** ([`fts_builder.go`](internal/execution/index/fts_builder.go) / [`search_repo.go`](internal/repository/search_repo.go)): the persisted `FTSIndexed` flag was never consumed by the builder, so every restart re-tokenized and re-wrote all 250k files. Mode is now chosen by FTS5 row count — data present → incremental, skipping `FTSIndexed=true` (normal restarts finish in seconds with zero writes); empty table (first run / corruption) → full rebuild as the fallback; new `IterateAllWithFTSStatus` iteration carries the flag, and the completion log gains `skipped`/`fullRebuild` observability fields
- **Verification**: `go build ./...` + `go test ./internal/service/... ./internal/execution/... -count=1` all green

### 📦 Packaging

- Vector Studio v0.2.13: `chajian/vector-v0.2.13.zip` (plugin.json version=0.2.13 / vector-plugin.exe 13.7MB built with `-trimpath -ldflags "-s -w -H windowsgui"` / onnxruntime.dll, min_app_version=0.5.0); details in plugin-side [`CHANGELOG.md`](internal/plugin/impl/vector/CHANGELOG.md) v0.2.13 entry
- Test build: `release-test/hechugui-xunji-v0.5.15-test-portable.zip`
- **Version sync**: main app v0.5.14 → v0.5.15 ([`VERSION`](VERSION) / [`wails.json`](wails.json) / [`kernel.go`](internal/kernel/kernel.go#L22))

## [v0.5.14] - 2026-08-29

### 🧠 Plugin Update: Vector Studio v0.2.11 Smart Inference Scheduler

- **EP×workers×threads runtime observation closed-loop auto-tuning** (plugin-side changes, shipped separately via `chajian/vector-v0.2.11.zip`, zero main-app code changes): SmartInferTuner uses a sliding TPS EMA as the single source of truth and hill-climbs over DirectML EP / parallel workers / ONNX threads with deterministic neighborhood traversal (paired probes + step doubling + convergence on both-sides-out-of-range); an EP change automatically re-opens the parallel axes; converged results persist across processes via InferProfile keyed by model fingerprint — 4-core vs 40-core, GPU vs CPU naturally converge to different params, zero hardcoding
- **DirectML probe/fallback** ([`onnx.go`](internal/plugin/impl/vector/embed/onnx.go)): probes EP in `cpu → dml` order at startup, auto-falls back to CPU if DirectML session creation fails; param application is serialized by `runMu` with measured-throughput arbitration, rejected probes revert
- **Verification**: 10 plugin unit tests green + full regression PASS; end-to-end testing in `release-test/` (plugin binaries overlaid, preserving existing model/index runtime data)
- **Details**: see plugin-side [`CHANGELOG.md`](internal/plugin/impl/vector/CHANGELOG.md) v0.2.11 entry
- **Qdrant scale-suggestion false positive fix** ([`status_notice_service.go`](internal/app/status_notice_service.go#L274)): the trigger threshold for the "over 500k vectors — consider Qdrant" notice was still the legacy P3-9b value of **5000** (title/comment had been updated to 500k but the threshold wasn't), so 7545 vectors triggered a self-contradictory "over 500k" notice; threshold now **500000**, matching the copy — users below 500k vectors are no longer bothered; the two-orders-of-magnitude gap between indexed-file count (870k-level) and actual vector count (thousands-level) is documented in a comment to prevent regression

### 🖼 Preview Plugin SOLID Refactor + Mindmap / Adobe Preview

- **Preview service split** ([`preview_service.go`](internal/service/preview_service.go) → `preview_registry.go` / `preview_basic.go` / `preview_office.go` / `preview_zipxml.go` / `preview_adobe.go` / `preview_mindmap.go`): one file per format category, declarative `registerSingle` registration, new formats plug in with one line
- **Mindmap preview** ([`preview_mindmap.go`](internal/service/preview_mindmap.go) / [`MindNode.vue`](frontend/src/components/MindNode.vue)): .xmind / .mm / .opml → JSON tree (`{title, children?}`) + recursive rendering
- **Adobe preview** ([`preview_adobe.go`](internal/service/preview_adobe.go)): .psd → embedded JPEG thumbnail; .ai → PDF-compatible stream via iframe
- **FilePreview.vue completed** ([`FilePreview.vue`](frontend/src/components/FilePreview.vue)): mindmap / adobe branches restored (template / MindNode import / JSON parse in loadPreview / formatCategory mapping)
- **Plugin metadata refresh on upgrade** ([`manager.go`](internal/plugin/manager.go#L396-L440)): `ensurePluginJSON` refreshes metadata incrementally and **preserves user-enabled state** (fixes stale v1.0.0 description never updating on disk; the old full rewrite reset enabled state to false)
- **Store built-in catalog updated** ([`store.go`](internal/plugin/store.go#L97)): preview plugin description now mentions mindmap / Adobe

### 🤖 Vector Studio LLM: Test / Self-Check / Model Expansion

- **Removed sk- prefix false alarm** ([`hook_settings.go`](internal/plugin/impl/vector/hook_settings.go)): key formats differ across providers (Zhipu `ec7b...`, SiliconFlow/DeepSeek `sk-...`); static validation was misleading and meaningless — real verification now comes from the connectivity test
- **LLM connectivity test** ([`llm.go`](internal/plugin/impl/vector/llm.go) `Ping()` / [`hook_chat.go`](internal/plugin/impl/vector/hook_chat.go) `vector.llm_test`): minimal request ("hi" + max_tokens=16) + independent 20s timeout, no chat history pollution; errors classified
- **Chat timeout feedback** ([`vector.vue`](frontend/src/components/plugins/vector.vue)): 90s frontend timeout (previously a silent 120s backend timeout that looked like a freeze), immediate prompt on timeout
- **Background async self-check** ([`llm_setup.go`](internal/plugin/impl/vector/llm_setup.go) `startLLMSelfCheck` / `vector.llm_health`): preset providers self-check **asynchronously after startup without blocking it**; failure only marks status + frontend warning bar + one-time dialog, **the plugin keeps running**; custom providers are prompted to test manually after startup (no auto self-check)
- **Zhipu model added** ([`providers.go`](internal/plugin/impl/vector/providers.go#L39)): GLM-5.3-Flash (128K context / 4096 output / tool-call support) + invite link replaced

### ⚙️ Adaptive Index Build Tuning

- **Dead params parameterized** ([`embed_config.go`](internal/plugin/impl/vector/embed_config.go)): flush interval (100) / LanceDB batch (1000) / ANN optimize threshold (3000) moved from compile-time constants to config + UI fallback
- **Runtime observation closed loop** ([`adaptive_tuner.go`](internal/plugin/impl/vector/adaptive_tuner.go)): hardware is only the initial seed (log-scaled capability index, continuous differentiation); after every Flush it measures "per-file write time + build throughput", applies EMA-smoothed feedback with clamped bounds — **8/16/32-core machines naturally converge to different params**
- **Decision chain**: tuner current value → Governor load scaling → scheduler pressure backoff → user manual fallback; re-derived and applied at every Flush (busy→idle without restart)
- **Plugin-level persistence** ([`plugin.go`](internal/plugin/impl/vector/plugin.go)): resume builds inherit the previous converged values
- **12 unit tests** ([`adaptive_tuner_test.go`](internal/plugin/impl/vector/adaptive_tuner_test.go) / `embed_config_test.go`): slow/fast disk convergence, bound clamping, 8-core vs 32-core divergence, cross-build persistence, Governor/pressure/user override

### ⚡ Quantized Model Priority

- bge-small-zh-v1.5 now prefers the **int8 quantized variant** (~24MB, 2-3× faster CPU inference, <1% retrieval accuracy loss); fp32 (~90MB) only as fallback; `pickModelVariant` loading side prefers the quantized variant too

### 📦 Packaging

- Vector Studio plugin repackaged: `chajian/vector-v0.2.9.zip` (plugin.json / vector-plugin.exe / onnxruntime.dll)
- Preview plugin packaged: `chajian/preview-v0.2.0.zip` (plugin.json / preview-plugin.exe)
- Test build: `release-test/` (source version now v0.5.14)
- **Version sync**: app v0.5.13 → v0.5.14 ([`VERSION`](VERSION) / [`wails.json`](wails.json) / [`kernel.go`](internal/kernel/kernel.go#L22))

## [v0.5.13] - 2026-08-26

### 🔥 OpenClaw Role Refactor: Keep Tools, Drop the Proxy, Three-Level Security

- **Kept**: OpenClaw tool execution (file ops / commands / skill execution, `OpenClawExecutor` runs inside the plugin process, independent of the proxy process)
- **Removed**: chat/proxy/forwarding — LLM request passthrough and SSE forwarding are disabled; the OpenClaw proxy process (localhost:18789) is no longer started/released (code retained for rollback)
- **LLM chat connects upstream directly** ([`ai_service.go`](internal/service/ai_service.go) / [`ai_stream.go`](internal/service/ai_stream.go)): the main app chat goes through the plugin `LLMClient` straight to the upstream API (api.siliconflow.cn); `chatViaOpenClaw` / `chatStreamViaOpenClaw` fallback chains removed
- **Skills opt-in by default** ([`openclaw_skill.go`](internal/plugin/impl/vector/openclaw_skill.go)): imported custom skills (JSON/URL/Markdown) / newly created ones default to `Enabled=false`; users must activate them manually in "Vector Studio → Skill Management"; built-in skills are unaffected
- **Three-level security mode** ([`security.go`](internal/plugin/security.go) / [`ai_security.go`](internal/service/ai_security.go)): safe (built-in skills only) / advanced (custom skills need a native Wails confirm dialog before execution) / developer (no confirmation, debug-only, hidden in the UI by default); validated on both the main app and the plugin side (defense in depth against direct RPC bypass)
- **Hard-coded path whitelist** ([`ai_tool_exec.go`](internal/service/ai_tool_exec.go)): every file operation goes through `isSafePath` / `isSafeManagedPath`; the whitelist excludes drive roots and rejects `..` traversal
- **Auditable execution log** ([`audit.go`](internal/audit/audit.go)): standalone JSONL (`<data-dir>/logs/skill_audit.jsonl`) with atomic appends, recording time/user/skill/action/path/result/duration; write failures stay silent and never block business

### 🔒 Full Security Hardening (260826 Review Batch, Phase 1-2)

- **Exit/tray behavior inversion fixed** (S-01): the three `OnBeforeClose` branches rewritten per the official semantics (exit→true, tray→true+hide, dialog→true)
- **AI file-tool privilege escalation** (S-02): create/delete now enforce `isSafeManagedPath` (managed dir only)
- **Weak crypto fail-open** (S-03/S-07): DPAPI + `dpapi:` prefix + fail-closed (empty on failure); API keys no longer stored in plaintext (`openclaw_config.json`)
- **Frontend XSS** (S-10): dependency-free `sanitize.ts` sanitizer (tags/events/protocols/style); marked output no longer goes straight into v-html
- **Debug log leakage** (V-01): 10 `[ai-dump]` Printf calls in rag_hooks removed
- **Command-injection dead code** (A-06): PowerShell-based `copyToClipboard` (no call sites) removed
- **Plugin-import path traversal** (S-04): plugin ID whitelist `^[a-zA-Z0-9_-]+$` + in-binary-dir check (defense in depth)
- **Skill-import SSRF** (S-05): `downloadSkillMarkdown` double-checks pre-download and on redirect (blocks internal/private networks)
- **Dual command parser** (S-06): the cmd.exe branch removed; echo/dir/type implemented natively in Go
- **Unbounded marketplace download** (S-08): `LimitReader(maxZipEntrySize+1)` + Stat pre-check before signature verification
- **Index failure faked as success** (L-01): `indexBuilt` set only on success; retryable on failure
- **Over-broad AI sandbox** (V-05): whitelist narrowed to workDir + managed dir + Desktop/Documents/Downloads
- **Semantic threshold drift** (V-04): 0.7 / topK=5 extracted into shared constants
- **Embedder lost on mode-switch failure** (V-03): embedder rebuilt per prevMode on rollback; failures reported explicitly

### 🐞 Stability Fixes (Phase 3 + Today)

- **Index double-write** (3.1): ExecuteIndex entry mutex (isIndexing + indexingMu + deferred release)
- **Cancel false-tripping the breaker** (3.2): `errors.Is(context.Canceled/DeadlineExceeded)` — cancellations/timeouts no longer count
- **Orphan processes** (3.3): Unload stops idempotently from any state (cancel→RPC→kill process tree→wait)
- **Half-open breaker ineffective** (3.4): cooldown now admits a single probe; failure re-opens immediately
- **AI streaming panic** (3.5): ChatStream goroutine deferred recover + stack log + ai-stream-error push
- **Drive enumeration blocked startup** ([`drive.go`](internal/utils/drive.go) / [`background.go`](internal/kernel/background.go)): `GetAllDrives` now probes all 26 letters in parallel with a 5s global timeout (serial probing was stalled 50s+ by unresponsive devices); `driveMonitor.Start` runs async — the status bar "Initializing index service" no longer hangs for ~1 minute
- **Minimize-to-tray had no icon** ([`tray.go`](internal/tray/tray.go) new / [`main.go`](main.go)): a persistent `getlantern/systray` tray now starts with the app (icon embedded via `//go:embed build/windows/icon.ico`), with "Show main window / Quit" (quit uses `runtime.Quit` for full cleanup) — fixing the stuck-resident process with no tray icon to recover from

### 🛠 Architecture & Observability (Phase 4-5)

- **God-file split** (4.1): `manager_lifecycle.go` 1844 lines → 5 files all <800 lines (whole-function moves)
- **TriggerHook table-driven** (4.2): 3 if-branches → declarative routeTable policy routing
- **Cache consolidation** (4.3): three-layer cache responsibilities documented + semCache hit-rate atomic counter
- **EventBus event-driven** (4.4): strongly-typed topics (SearchCompleted/IndexCompleted/PluginStateChanged)
- **Metrics integration** (5.1): event-driven Collector (lock-free atomics) + Prometheus text + Wails binding ([`metrics_service.go`](internal/app/metrics_service.go))
- **Protocol versioning** (5.2): `ProtocolVersion=1` + per-message Proto field (sent by requests / echoed in responses / omitempty-compatible)
- **Performance baselines** (5.3): 3 benchmark groups — cache hit 704.9ns (≈2800× headroom vs the ≤2ms target), zero-subscriber publish 27.87ns, etc.
- **Contract tests** (5.4): 4 end-to-end suites (event/metrics/protocol/app bindings) **caught 3 real bugs**: `CallWithTimeout` silently missing the Proto field, `PluginService.ListHooks` leaking a func-typed field (new HookInfo DTO), and a nil-crash in vector `tryAutoRebuild` (product-layer nil guard)

### 📦 Packaging

- Main app rebuilt: `release/hechugui-xunji-v0.5.13-portable.zip` (portable, 28.7MB)
- Vector plugin rebuilt: `chajian/vector-v0.2.6.zip` (three files: plugin.json / vector-plugin.exe / onnxruntime.dll; **openclaw proxy binary removed**)

- **Version sync**: app v0.5.12 → v0.5.13 ([`VERSION`](VERSION) / [`wails.json`](wails.json) / [`kernel.go`](internal/kernel/kernel.go#L22))

## [v0.5.12] - 2026-08-22

### ⚡️ Search Priority: Short-Query Bypasses Vector Plugin

- **Background**: while the vector index is building, ONNX inference saturates the CPU (4 workers × 2 threads) and CGO blocks OS threads; even a short query that skips semantic search still synchronously called the vector plugin RPCs (`set_searching` / `get_vector_status`), dragging a single search to 600ms+. Worse, the short-query check ran **after** "inspect plugin / auto-enable hybrid search", so short queries still triggered plugin interaction
- **Short-query front shortcut (core decision)** ([`search_service.go`](internal/service/search_service.go)): queries with ≤4 chars are decided at the very front of the hybrid path — plugin interaction is fully skipped (no plugin check, no auto-enable hybrid, no RPC at all), pure FTS5 in milliseconds (3~30ms); longer queries (>4 chars) still use hybrid search unchanged
- **SetSearching made async** ([`remote.go`](internal/plugin/remote.go)): moved to a background goroutine with a latest-value-coalescing queue — no longer blocks the search main path
- **get_vector_status timeout**: previously had no timeout; now 2s so a busy child process cannot stall the search path
- **busy detection fix** ([`hook_embedding.go`](internal/plugin/impl/vector/hook_embedding.go) / [`manager_lifecycle.go`](internal/plugin/impl/vector/manager_lifecycle.go)): the old `busy := status=="building" && indexEntries==0` became permanently false once 1 entry was stored; now any in-progress build (building/initializing/merging) is busy → `IsAvailable` correctly degrades to keyword-only search during indexing
- **Coverage diagnostics async**: `logVectorCoverageIfNeeded` no longer blocks the search main path
- **Verification**: `go build ./...` passes; during index building short-query search returns to FTS5 milliseconds (no plugin RPC); hybrid search auto-restores after the index completes

### 🔥 System Status Notice UX

- **Detail modal with close button** ([`App.vue`](frontend/src/App.vue)): clicking a notice bar item opens a modal detail dialog (title colored by priority + message + impact + "Got it / Go handle" + × close button), replacing the native tooltip (not closable) and direct navigation; info layering: one-line title in the bar → full detail in the modal → jump to the handling page
- **De-duplicated with the bottom status bar** ([`status_notice_service.go`](internal/app/status_notice_service.go)): in-progress notices (vector/search indexing) live in the bottom status bar; the notice bar keeps only anomalies (plugin error/not-ready, vector failed, model download, resource pressure)
- **Vector progress percentage in the status bar** ([`StatusBar.vue`](frontend/src/components/StatusBar.vue)): `Vector indexing · x/y (z%)` / `Vector done · n items`, refreshed by polling
- **Notice navigation targets the specific plugin**: `StatusNotice` now carries `pluginId`; clicking plugin-error/model-download notices goes straight to that plugin's detail page (start/stop/uninstall/download progress visible) instead of the default store page
- **Ad slot loading race fixed** ([`App.vue`](frontend/src/App.vue)): `onMounted` called `loadPrivacyStatus()` without `await`, so `global_consented` was still the initial `false` → consented users saw notices/ads **never load** after restart; fixed by awaiting
- **Index page rebuilt** ([`IndexComponent.vue`](frontend/src/components/IndexComponent.vue)): now a themed "dual-index status center" — semantic (vector) + keyword (FTS5) cards, 1.5s progress polling, working Update/Rebuild buttons (with confirm dialog), replacing the legacy fixed dark page
- **Verification**: `go build ./...` and `npm run build` pass; during vector build the notice bar no longer repeats the status (percentage shown in the bottom bar), clicking a notice opens a closable modal, ad slot displays normally

### 🛠 Vector Index Progress Data-Source Fix

- **Root cause** ([`manager_lifecycle.go`](internal/plugin/impl/vector/manager_lifecycle.go)): with batched builds (`maxFilesPerBatch=10000`), `setVectorProgress` set `total` to the **current batch** `len(files)` (after truncation) while `count` was the LanceDB **global accumulation** — across batches `count > total` was inevitable, yielding progress >100% (e.g. `34960/10000`)
- **Fix**: `total` is now the global target `existingCount + Phase-1 all-to-index files` (captured before truncation); `count` is `existingCount + in-batch processed` — `count ≤ total` always holds across batches
- **Frontend fallback** ([`StatusBar.vue`](frontend/src/components/StatusBar.vue) / [`IndexComponent.vue`](frontend/src/components/IndexComponent.vue)): even with abnormal backend data, `count>total` renders only "processed N files" — no absurd progress
- **Verification**: `go build ./...` passes; batched builds show `Vector indexing · x/total (z%)` with x≤total and z≤100%

### 🔧 Plugin Install Atomic-Swap Access-Denied Fallback

- **Root cause** ([`marketplace.go`](internal/plugin/marketplace.go)): on Windows, antivirus/search services can hold handles on freshly extracted files for a long time, so directory `rename` keeps failing with `Access denied` and the install fails outright
- **Fix**: after `renameDirRetry` fails (retries 10→15), **fall back to per-file copy** (`copyDirContents`: reading the source does not depend on a movable directory handle), then clean up the temp dir so the install works; only if that also fails restore the `.bak` backup and report the error
- **Verification**: `go build ./...` passes; install log shows `Atomic rename failed ... fell back to directory copy` followed by a successful install

### 🆕 FAQ Help Docs Service

- ([`faq_service.go`](internal/app/faq_service.go)): FAQ docs are embedded into the app as markdown via `go:embed`, browsable by category; the frontend fetches the raw md and renders it itself; registered as `FAQService` in `main.go`

### 🆕 App Update Check

- ([`update_service.go`](internal/app/update_service.go)): checks the app (id=1) for a newer version against the marketplace (`chajian.hechugui.top`), returning current/latest version, download URL and release notes; registered as `UpdateService` in `main.go`

- **Version sync**: app v0.5.11 → v0.5.12 ([`VERSION`](VERSION) / [`wails.json`](wails.json) / [`kernel.go`](internal/kernel/kernel.go#L21))

## [v0.5.11] - 2026-08-21

### 🛡️ LanceDB Data Format Guard & Plugin Readiness State Machine

- **Accident-A root cause**: in v0.5.9 and earlier, when `lancedb_go.dll` was missing/not ready the vector plugin directly degraded to `local` JSON — the LanceDB persisted data was "present but unread", so the index was rebuilt from scratch and users saw their vector knowledge base "silently lost" (silent full rebuild). v0.5.11 introduces the data format guard to cure this at the root
- **Data format guard (core decision)** ([`manager_config.go`](internal/plugin/impl/vector/manager_config.go)): `getVectorStoreConfigWithGuard()` detects lance persisted data with the LanceDB runtime not ready and **blocks the local fallback**, setting the `dependency_missing` state and returning lance — old data must be read. The background rate-limited download goroutine (5min interval, `startLanceGuardRecovery`) calls `reinitVectorIndexAfterGuard()` to **immediately** rebuild the LanceDB index and unlock business once the dependency is ready — no waiting for the next poll (`tryResolveGuardImmediately` triggers right after manual/chained downloads)
- **Manual override wins**: an explicit `vector_store` config (`hasExplicitStoreConfig`) is always honored and never guarded; a fresh install (no lance data) with a missing DLL still degrades to local with the `degraded` marker — new users are never locked out
- **Readiness state machine** ([`manager_state.go`](internal/plugin/impl/vector/manager_state.go)): new `pluginStateMachine` (`preparing(1/4)→(2/4)→(3/4)→ready` / `dependency_missing` / `degraded` / `needs_rebuild`), orthogonal to the existing vectorStatus (index-build progress); `/status` exposes `prepStage` for transparent frontend display
- **Interface status gate (P1.4)** ([`hook_index.go`](internal/plugin/impl/vector/hook_index.go) / [`hook_embedding.go`](internal/plugin/impl/vector/hook_embedding.go) / [`hook_chat.go`](internal/plugin/impl/vector/hook_chat.go)): every business hook (index / semantic search / image search / chat / file sync) calls `gateService()` up front — non-servable states are **explicitly rejected with a reason** instead of silently returning empty results
- **Async data validation (P1.3)**: a background pass 5s after startup compares lance table row counts vs the `lance_ids.json` sidecar and local JSON disk counts vs in-memory counts; on mismatch it backs up the corrupt data (`lance_backup_<ts>`), removes the stale sidecar, recreates an empty table and sets `needs_rebuild` for automatic rebuild — validation never blocks startup (business unlocks with `ready` first)
- **Verification**: `go build ./...` passes; `go test ./internal/plugin/impl/vector/ -short` all PASS; no DLL + lance data present → `dependency_missing` hang without local fallback; DLL ready → immediate unlock & index rebuild

### 🗑️ Plugin Trash & Upgrade Residue Sweep

- **Old-version backup archiving (P0.4)** ([`manager_marketplace.go`](internal/plugin/manager_marketplace.go)): after a **fully successful** upgrade the `.bak` is archived to `plugins/_trash/<id>_<ts>.bak` (`archivePluginBackup`); `cleanTrashDir` keeps only the newest 3 backups per plugin, so old version dirs no longer linger in `plugins/` as "twin directories" that disturb discovery/startup
- **Failure protection**: if an upgrade fails midway (restore/register/load), the `.bak` stays in place for automatic rollback; `RollbackPlugin` first reads the in-place `.bak`, otherwise pulls the newest archived backup from the trash (`latestTrashBackup`)
- **Startup sweep** ([`manager.go`](internal/plugin/manager.go)): `sweepPluginResidue()` removes interrupted-extraction artifacts `*.tmp` and rollback intermediates `*.old`; `discoverPlugins` skips `.tmp/.old/.bak/_trash` dirs
- **Verification**: `go build ./...` passes; upgrade log shows `Archived plugin <id> backup to trash` and no `.bak` residue under `plugins/`; rollback from the trash succeeds

- **Version sync**: app v0.5.9 → v0.5.11 ([`VERSION`](VERSION) / [`wails.json`](wails.json) / [`kernel.go`](internal/kernel/kernel.go#L21)); vector plugin 0.2.5 → 0.2.6 ([`version.go`](internal/plugin/version.go#L4)); repacked `chajian/vector-v0.2.6.zip` and `release/hechugui-xunji-v0.5.11-portable.zip`

### 📦 Local Plugin Import (Test Build Only)

- **Background**: the store catalog is fully served by the cloud `FetchPluginList()`, so a plugin that is not uploaded to the marketplace can never be installed from the store page — the only workaround was a manual unzip plus restart with the plugin disabled by default. This feature adds a "Local Import" entry for local distribution while keeping the official release closed
- **Build-tag switch (core decision)** ([`feature_localimport.go`](internal/plugin/feature_localimport.go) / [`feature_localimport_stub.go`](internal/plugin/feature_localimport_stub.go)): `LocalImportEnabled` is a **compile-time constant** — `wails build -tags localimport` (test build) sets `true`, the default build (release) sets `false`; the methods are always compiled in (identical frontend bindings in both builds), the release build only returns a friendly "not available" error and hides the button — config tampering cannot bypass it
- **Local import reuses the marketplace chain** ([`local_import.go`](internal/plugin/local_import.go)): `InstallFromLocalZip` reads `plugin.json` from the zip → atomic extraction (`.tmp` → validation → swap) → key alignment → registered as a remote plugin (process isolation) → loaded but not started; shares the extraction/protection logic with marketplace installs (`ExtractPlugin`/`ExtractPluginAtomic` refactored into package-level functions)
- **Frontend entry** ([`PluginStorePage.vue`](frontend/src/components/PluginStorePage.vue)): a "📦 Local Import" toolbar button rendered only when `IsLocalImportSupported()` returns true; `ImportPluginFromLocalZip()` opens the native file dialog (filter `*.zip`) and prompts to enable the plugin in the manager page on success
- **Build script** ([`build-test.ps1`](scripts/build-test.ps1)): test packaging outputs to a separate `release-test/` dir, never touching the official `release/`
- **Verification**: `go build ./...` (release) and `go build -tags localimport ./...` (test) both pass; `go test ./internal/plugin/... -short` all PASS; the test build shows the Local Import button and importing `chajian/vector-v0.2.6.zip` succeeds and can be enabled in the manager page

## [v0.5.9] - 2026-08-20

### 📂 Vector Storage Path Migration to Independent `vector_storage`

- **Directory responsibility split (core decision)** ([`storage_paths.go`](internal/plugin/impl/vector/storage_paths.go)): v0.5.8 and earlier placed all **persistent vector data** — LanceDB store (`lance/`), ID mapping (`lance_ids.json`), index progress (`index_progress.json`), Phase 2 checkpoint (`phase2_checkpoint.json`), and the local JSON index (`vector_index.json`) — under `runtime_cache`, whose name suggests a disposable runtime cache. Deleting it wiped the whole vector knowledge base, requiring a full re-import. Starting v0.5.9 a dedicated `vector_storage/` directory (sibling of `runtime_cache`, with `files/` and `images/` subdirs) holds the persistent data
- **Idempotent migration on startup** ([`storage_paths.go`](internal/plugin/impl/vector/storage_paths.go#L49-L99)): `migrateLegacyData()` runs before index creation in `Start()`, moving old-directory data to the new location; skipped when source is absent or destination exists, and per-file failures only warn without blocking startup
- **Unified read/write paths** ([`manager_lifecycle.go`](internal/plugin/impl/vector/manager_lifecycle.go)): scheduler progress (`initProgress`) and Phase 2 checkpoint (`getCheckpointPath`) switched from `GetCacheDir()` to `filesStorageDir()`, matching the migration target; true temp caches (`logs`/`skills`/`openclaw` under `runtime_cache`, plus `runtime_cache_rag`) remain cleanable
- **Regression tests** ([`storage_paths_test.go`](internal/plugin/impl/vector/storage_paths_test.go)): layout / migration / idempotency / preserve-existing-target
- **Verification**: `go build ./...` passes; `go test ./internal/plugin/impl/vector/ -short` all PASS
- **Version sync**: main app v0.5.8 → v0.5.9 ([`VERSION`](VERSION) / [`wails.json`](wails.json) / [`kernel.go`](internal/kernel/kernel.go#L21)); vector plugin 0.2.4 → 0.2.5 ([`version.go`](internal/plugin/version.go#L4))

### 🔧 Plugin Upgrade Backup Access Denied Fix

- **Root cause** ([`manager_marketplace.go`](internal/plugin/manager_marketplace.go)): the upgrade path only called `StopLoadedPlugin` + `Unregister` and never closed `PluginEntry.Ctx` — its logger keeps a handle on the plugin's `runtime_cache/logs` log file. When `ExtractPluginAtomic` backs up the old version, `rename plugins/<id> → plugins/<id>.bak` always fails with `Access is denied`, and `renameDirRetry` is useless for an "unreleased handle" (retrying never frees it)
- **Fix (generic at Manager level, applies to all plugins)**: new `releasePluginContext()` (closes and nils `entry.Ctx`, same semantics as `UnloadPlugin`); both the upgrade path and `RollbackPlugin` release the log handle before replacing/rolling back the directory; `ExtractPluginAtomic` backup/replace rename retry window widened to 10×500ms as a fallback for AV scans and other transient locks
- **Verification**: `go build ./...` passes; upgrade log shows `Released plugin context (log file handle) for <id>` then directory swap succeeds; consecutive upgrades (the second relying on the `.bak`) no longer hit Access denied

### 🔧 Restore Plugin Root-Dir Runtime Dependencies After Upgrade

- **Problem**: after the Access denied fix the upgrade flow completes, but the plugin falls back to `local` and rebuilds the whole vector store — `lancedb_go.dll` (the LanceDB runtime dependency) lives in the **plugin root dir** (next to `vector-plugin.exe`). On upgrade the old directory is backed up as `.bak` and `restorePluginUserData` only restores the five subdirs `model/plugin_config/runtime_cache/vector_storage/logs`; root-dir dependencies are left in `.bak` → `isLanceDBDLLAvailable()` returns false → fallback to `local` JSON mode → the `lance/` data is never read → full rebuild (data looks "lost", in fact "present but unread")
- **Fix (generic)** ([`manager_marketplace.go`](internal/plugin/manager_marketplace.go#L259-L280)): `restorePluginUserData` now also walks the `.bak` root and **copies** every file missing from the new dir back (copy, not move, keeping `.bak` intact for rollback; existing files such as `vector-plugin.exe`/`plugin.json` are skipped, the new package wins). Any root-dir runtime dependency (DLLs etc.) is auto-restored, no re-download needed
- **Verification**: `go build ./...` passes; upgrade log shows `Restored runtime file lancedb_go.dll for <id>` and the plugin log returns to `Using vector store: lance` with no rebuild

## [v0.5.8] - 2026-08-20

### 🔥 Pebble Source-of-Truth & Secondary-Index Eventual Consistency

- **Architecture decision**: **Pebble is the single source of truth**; FTS5 (SQLite) and LanceDB vectors are only secondary indexes holding fileIDs. The write order is fixed as "Pebble persists first → then indexes", with no cross-store transaction underneath; eventual consistency is converged via read-side re-query + async reconciliation
- **Tombstone (soft delete)** ([`index_repo.go`](internal/repository/index_repo.go#L120-L137) / [`file_indexer.go`](internal/execution/index/file_indexer.go)): delete no longer does a physical `Delete()` up front; it first writes a `deleted:true + timestamp` tombstone, and physically removes the record only after FTS5/LanceDB have cleaned up by ID. Read-side discards any tombstoned record. This lets reconciliation tell apart "ghost IDs (in index but not in Pebble → clean index)" from "deleting in progress (tombstone → don't re-index)"
- **Index status bits** ([`model.go`](internal/model/model.go#L40-L44)): Pebble records embed `FTSIndexed / LanceDBIndexed / IndexVersion`; reconciliation only re-indexes records flagged `false`, no blind full scans
- **Batch read-side re-query (the key read path)** ([`database.go`](internal/database/database.go#L152-L197) / [`search_repo.go`](internal/repository/search_repo.go)): new concurrent Pebble `GetMany` (fixed worker pool); `GetFilesByPaths`/`fetchResults`/semantic `mergeResults` all now **batch re-query Pebble to filter ghost IDs**, replacing the per-item serial `Get` loop
- **Idempotent index writes**: FTS5 stays `INSERT OR REPLACE`, status-bit batch writes are idempotent — repeated consumption/retries produce no dirty data
- **Startup full reconciliation** ([`reconcile_service.go`](internal/service/reconcile_service.go)): new `ReconcileService` runs 30s after startup then every 6h — three jobs: backfill indexes (in Pebble but not in index → `BatchIndexFiles` + set bit), clean ghosts (cursor-paged FTS full set diffed against Pebble → `DeleteFile`), purge tombstones (older than a 7-day grace period → physical delete). It doubles as the persistent fallback for a lost in-memory async queue and as prompt post-crash repair
- **FTS incremental gap closed** ([`index_service.go`](internal/service/index_service.go)): watcher-added files previously only went to Pebble, not FTS; `UpdateIndex` now syncs `ftsIndex.IndexFile` and sets `FTSIndexed`; `RemoveFromIndex`/`cleanupStaleEntries` are tombstone-based with FTS cleanup
- **FTS full build sets status bits** ([`fts_builder.go`](internal/execution/index/fts_builder.go)): after a successful dual write, batches of `FTSIndexed=true` are written back so reconciliation doesn't re-index
- **Verification**: `go build ./...` passes; related package unit tests all PASS; reads/counts/iteration (`GetFileCount`/`Search`/`IterateAll`) uniformly filter tombstones

### 🎨 Theme System Fix & Rename

- **"Baidu-like" theme renamed to "简约2026"** ([`manager.go`](internal/theme/manager.go#L206-L214)): the built-in `baidu` theme's `Name` changed from "默认主题" to "简约2026", with an idempotent rename migration in `ensureBuiltinThemes` (legacy `theme.json` files are renamed & rewritten on restart via the new `saveThemeFile` helper)
- **Fix result-page ← back button not responding** ([`App.vue`](frontend/src/App.vue#L793-L798)): the template referenced `onSearchNavigate` which was **never defined**, so clicking back threw a TypeError; the function is now implemented
- **Fix Nova theme magnifier black screen / stuck away from home** ([`App.vue`](frontend/src/App.vue#L70-L72)): the drawer template called `novaDrawerQuery.trim()` on an **undeclared ref**; clicking the magnifier crashed App render into a black screen with all interactions dead; `const novaDrawerQuery = ref('')` added
- **Verification**: `go build ./...` exit 0; `npm run build` (vite) passes; `npm test` 17/17 pass; full re-scan of template v-model/event bindings shows no other undefined references
- **Version sync**: app v0.5.7 → v0.5.8 ([`VERSION`](VERSION) / [`wails.json`](wails.json) / [`kernel.go`](internal/kernel/kernel.go#L21))

## [v0.5.7] - 2026-08-17

### 🚀 LanceDB Default Vector Database

- **LanceDB becomes the default vector database**: after the text-embedding model (bge-small-zh-v1.5) finishes downloading, the plugin automatically chains-downloads the LanceDB runtime package (`lancedb-go-windows-x64-0.1.2.zip`, containing `lancedb_go.dll` + arrow dlls); no manual install needed. The package is pending marketplace upload; the URL is a placeholder for now
- **Dynamic loading (core architecture decision)** ([`lancedb_ffi.go`](internal/plugin/impl/vector/lancedb_ffi.go)): dropped compile-time CGO binding (which hard-wired `lancedb_go.dll` into the import table and crashed the process with 0xC0000135 when missing) in favor of runtime `syscall.LoadLibrary` + `GetProcAddress`. A missing DLL now only disables LanceDB; the plugin starts normally and falls back to local JSON storage
- **IVF-FLAT ANN index**: created automatically on first flush; on real BGE data Recall@10=1.0, P95=7.35ms (meets the P95≤30ms target); unindexed incremental data automatically falls back to brute-force scan for correctness
- **Incremental sync + low memory** ([`lancedb_index.go`](internal/plugin/impl/vector/lancedb_index.go)): Flush only AddRecords new/updated data (clearing the memory cache after sync); low memory footprint even at 500k vectors; `lance_ids.json` sidecar persists the in-table fileID set so restart needs no full vector load
- **Dimension-change self-healing**: embedding-model switches (e.g. light 384 → BGE 512) are detected and the stale table is dropped & recreated automatically, avoiding a stuck indexing flow
- **Storage selection & fallback** ([`manager_config.go`](internal/plugin/impl/vector/manager_config.go)): with no explicit config, `isLanceDBDLLAvailable()` prefers Lance; a missing/failed DLL falls back to local JSON without affecting core functions
- **Vector plugin v0.2.4**: `chajian/vector-v0.2.4.zip` rebuilt (`plugin.json` / `vector-plugin.exe` / `onnxruntime.dll` / `openclaw\openclaw.exe`, `min_app_version=0.5.0`)
- **Verification**: import table contains only KERNEL32/msvcrt (no lancedb_go.dll); no-DLL startup exits with code 1 (not 0xC0000135); CRUD/Search/RestartRecovery unit tests all PASS
- **Version sync**: app v0.5.6 → v0.5.7 ([`VERSION`](VERSION) / [`kernel.go`](internal/kernel/kernel.go#L21)); vector plugin 0.2.3 → 0.2.4 ([`version.go`](internal/plugin/version.go#L4))

## [v0.5.6] - 2026-08-16

### 🧬 Chinese Semantic Search Fix

- **Constant-vector Chinese queries (core fix)** ([`tokenizer.go`](internal/plugin/impl/vector/tokenizer.go) / [`tokenizer_test.go`](internal/plugin/impl/vector/tokenizer_test.go)): `BPETokenizer.processToken` pre-concatenated adjacent Chinese characters, so the bge-small-zh-v1.5 single-character vocabulary lookups failed and all Chinese queries degraded to `[CLS, UNK, SEP]` with a constant vector (identical top-3 for different queries). Switching to per-character splitting restores distinct tokens/vectors and working semantic search
- **⚠️ Deployment note**: existing index (~35705 docs) was built by the old tokenizer with degraded vectors; rebuild the index after upgrading
- **Version sync**: app v0.5.5 → v0.5.6 ([`VERSION`](VERSION) / [`kernel.go`](internal/kernel/kernel.go#L21)); vector plugin 0.2.2 → 0.2.3 ([`version.go`](internal/plugin/version.go#L4))

## [v0.5.5] - 2026-08-16

### 🏠 This Release (smart idle-aware scheduler + model download on enable only + search skips disabled plugins + text/image & image/image search + generic plugin config schema)

- **Smart idle-aware scheduler**: vector-index building no longer grabs resources unconditionally — four-dimension sensing (keyboard/mouse idle, system CPU, foreground-window blacklist, full-screen) + three-state governor (🟢 idle full-speed / 🟡 light medium / 🔴 busy yield), debounced by a 10-sample majority vote with a 30s cooldown, auto full-speed at night, and the frontend index-status area shows the current gear live
- **Model download moved from install-time to enable-time**: installing a plugin only unpacks files; enabling (local mode) with a missing model triggers an async download (non-blocking startup), and index building waits until the model is ready — fixing "index build fails after install+enable because the model is missing"
- **Search skips disabled plugins**: when the vector plugin is disabled, search skips it outright without any HTTP/RPC health check; `StateRunning` uses the O(1) patrol-cache fast path, so search adds zero extra requests while the plugin is healthy
- **Text-to-image + image search**: the search bar gains an image button that lets you pick a local image for image-based search; a new `vector.search_image_by_text` hook provides text-to-image search (CLIP multimodal mode)
- **Generic plugin config schema**: third-party plugins only need to register three hooks (`{pluginID}.config_schema/get_config/set_config`) to get the host app's generic config form (PluginSchemaForm, pure-data rendering with no code execution), with no need to ship their own frontend

### ⚡ Smart Idle-Aware Scheduler

- **Four-dimension sensing** ([`scheduler.go`](internal/plugin/impl/vector/scheduler.go)): `GetLastInputInfo` keyboard/mouse idle + `GetSystemTimes` system CPU + `GetForegroundWindow`/`QueryFullProcessImageName` foreground-window blacklist (PS/Office/browser/player) + `GetMonitorInfo` full-screen detection + `GlobalMemoryStatusEx` memory-pressure fallback
- **Three states + two emergency states**: 🟢 Idle (batch=128 full-speed) / 🟡 Light (batch=64 medium) / 🔴 Busy (batch=16 + 500ms pause); MemLow (batch=8 + 3s maximum yield), Paused (user-manual, human override first)
- **Debounced state machine**: gear switches only after a 10-sample majority vote plus a 30s cooldown, preventing fast/slow oscillation; emergency states (low memory / manual pause) take effect immediately without debounce
- **Night mode**: 23:00~07:00 with keyboard/mouse idle > 10min → forced full speed (skipping other checks)
- **Design trade-offs**: no process/thread priority changes (the local embedder runs inside the main process; changing priority would slow down UI and search), worker count unchanged (yield via batch+interval), and the CPU high-load threshold is 80% (to avoid the index's own load triggering a "full-speed→slow-down" self-lock)
- **UI gear display** ([`hook_embedding.go`](internal/plugin/impl/vector/hook_embedding.go) / [`vector.vue`](frontend/src/components/plugins/vector.vue)): `get_status` now returns `scheduler_state/scheduler_reason`, and the frontend index-status area shows gears such as `🟢 Index accelerating (system idle)` with the reason

### 🧬 Model Download Timing

- **Download on enable** ([`manager_lifecycle.go`](internal/plugin/impl/vector/manager_lifecycle.go) / [`hook_model.go`](internal/plugin/impl/vector/hook_model.go)): `Start()` and `handleSetMode` call the new `autoDownloadModelIfNeeded()` after switching to local; when in local mode with a missing BGE model an async download is triggered (reusing the original chain: multi-mirror fallback + onnxruntime.dll parallel download + recreateEmbedder after download); the install path itself only unpacks
- **Index build waits for the model**: `autoRebuildIndex` first checks `isLocalModelReady()`, and if not ready waits via `waitForLocalModelReady(10min)` (exit on stopCh, early return on download failure, timeout return with a manual-rebuild hint), so an embedder that can't infer isn't misjudged as "zero progress" and abandoned early

### 🔍 Search Path Optimization

- **Skip disabled plugins** ([`semantic_search.go`](internal/execution/search/semantic_search.go)): `IsAvailable()` now checks `entry.Info.Enabled`; a disabled plugin returns `vector plugin disabled` directly — **no HTTP/RPC health check is sent**
- **StateRunning fast path**: when a plugin is `StateRunning` and `IsPluginQuickAlive` (O(1) patrol cache), it's treated as available without a real-time health check per search; `IsPluginBusy` prefers the patrol busy cache ([`patrol.go`](internal/plugin/patrol.go), with the `Manager.patrolBusy` field completed) — zero extra network overhead for search while the plugin is healthy
- **Hybrid-search auto-enable wording** ([`App.vue`](frontend/src/App.vue)): home subtitle updated to "AI知识管家"

### 🧬 Vector Index Performance

- **Multi-worker parallel inference without over-subscription** ([`onnx.go`](internal/plugin/impl/vector/onnx.go) / [`manager_lifecycle.go`](internal/plugin/impl/vector/manager_lifecycle.go)): `indexWorkerCount()` adjusts dynamically by `cores/2` (max 4), each worker's ONNX `IntraOpNumThreads = NumCPU/workerCount`, keeping total threads = NumCPU with no over-subscription (8 cores → 4 workers × 2 threads), while overlapping disk reads with inference
- **FTS5 sync-delete on file removal** ([`index_service.go`](internal/service/index_service.go)): `RemoveFromIndex` now also deletes the FTS5 record; a new `SetFTSIndex` injection ([`init.go`](internal/kernel/init.go)) keeps FTS records consistent with the index after a file is deleted

### 🖼️ Image Search

- **Search-bar entry** ([`SearchComponent.vue`](frontend/src/components/SearchComponent.vue)): an image button next to the search box invokes `WatcherService.SelectFile` to pick a local image and trigger image-based search; results show as a similar-image grid (thumbnail + similarity percentage + double-click to open the original)
- **Text-to-image hook** ([`hook_index.go`](internal/plugin/impl/vector/hook_index.go)): `vector.search_image_by_text` retrieves the image index with a text vector (CLIP multimodal mode)
- **Frontend service wrapper** ([`knowledgeBaseService.ts`](frontend/src/services/knowledgeBaseService.ts)): `searchImageByText` / `searchImageByImage` (topK + minScore params)

### 🧩 Generic Plugin Config Schema

- **Three-hook contract** ([`interface.go`](internal/plugin/interface.go) / [`plugin_service.go`](internal/app/plugin_service.go)): `{pluginID}.config_schema` (returns a JSON Schema) / `{pluginID}.get_config` / `{pluginID}.set_config`; on hook-not-found / circuit-broken / component-unavailable it degrades to "no config items" without blocking the frontend
- **Generic form rendering** ([`PluginSchemaForm.vue`](frontend/src/components/PluginSchemaForm.vue) / [`PluginManagerPage.vue`](frontend/src/components/PluginManagerPage.vue)): third-party plugins without a dedicated config component get a generic Schema form fallback in the plugin-manager detail area — pure data, no code execution

### 🛠️ Error Handling & Marketplace

- **Install/upgrade error-code translation** ([`errors/codes.go`](internal/errors/codes.go) / [`errors.go`](internal/errors/errors.go)): new user-readable codes `ErrPluginInstallFail/UpgradeFail/UninstallFail/BinaryBroken` (10107~10110); `NewUserFacing` marks readable business errors for direct pass-through (e.g. "store client not configured"), while technical errors (RPC EOF / standalone failure) are only logged and returned to the frontend as a unified error-code message ([`manager_marketplace.go`](internal/plugin/manager_marketplace.go))
- **Frontend error copy** ([`useErrorHandler.ts`](frontend/src/composables/useErrorHandler.ts)): when the backend already returns a complete readable Chinese message, show it directly (avoiding the "install failed: plugin install failed" duplicate prefix); technical errors (multi-line stacks / panic / EOF signatures) are never shown raw — only logged to console plus a generic hint
- **Desktop embedded clean store** ([`PluginStorePage.vue`](frontend/src/components/PluginStorePage.vue)): the `USE_EMBED_ROUTE` toggle loads the store's `/plugin-market/embed` clean embedded route (no web Header/Footer); a browser still opens the full homepage

### 🛠️ Version Sync

- **VERSION file**: v0.5.4 → v0.5.5 ([`VERSION`](VERSION))
- **kernel.go AppVersion**: v0.5.4 → v0.5.5 ([`internal/kernel/kernel.go`](internal/kernel/kernel.go#L21))
- **wails.json version**: v0.5.4 → v0.5.5 ([`wails.json`](wails.json#L4))

---

## [v0.5.4] - 2026-08-14

### 🏠 This Release (marketplace plugin upgrade + vector-index trailing-file fix + OpenClaw startup timing fix + hybrid search auto-enable)

- **Marketplace plugin upgrade**: the web store's "Upgrade" drives an overlay install of an already-installed plugin through the desktop bridge — the old process is stopped first, then an atomic replace runs, and user data (models/config/cache) is migrated back from the backup so upgrades never lose local models or settings; the store catalog reports the locally-installed version for upgrade comparison
- **Vector-index trailing-file fix**: Phase 2 no longer silently drops files that fail to read or are empty — they fall back to "filename+dirname" path-based embedding (same as binary files); a batch ends as soon as all workers exit, so a handful of trailing files are never misjudged as a hang and waited out for 183s+63s
- **OpenClaw startup timing fix**: the embedded binary is now extracted before kernel initialization, so the background OpenClaw path resolution never runs against a not-yet-extracted binary (which previously left `binPath` permanently empty); an empty `binPath` can now be re-resolved on demand
- **Hybrid search auto-enable**: once the 智能工坊 vector index is available the system enables hybrid search automatically and persists the setting — no manual toggle needed
- **Remote plugin binary init auto-fallback**: when a standalone plugin binary's init fails (old build missing defense code → child crash → EOF), the main executable's `--plugin-host` mode is retried once automatically

### 🔄 Marketplace Plugin Upgrade

- **Upgrade path** ([`manager_marketplace.go`](internal/plugin/manager_marketplace.go)): new `UpgradePlugin(authToken, pluginID)` / `UpgradeFromStore(pluginID)` (auto-reads the persisted store token), both funneling into `installFromMarketplace(forceUpgrade=true)`:
  - Installed plugins are no longer skipped: `StopLoadedPlugin` stops the old process first to release file handles, then `registry.Unregister` removes the old registration, avoiding `Access denied` during atomic replace
  - After the upgrade, `restorePluginUserData()` migrates the `model` / `plugin_config` / `runtime_cache` / `logs` user-data directories back from the `.bak` backup (via `renameDirRetry` with retries), so local models and settings survive
- **Frontend bridge** ([`PluginStorePage.vue`](frontend/src/components/PluginStorePage.vue)): new `upgrade-plugin` message and `upgrade-result` receipt; after upgrading, `installed-changed` is pushed incrementally so the web UI refreshes the version badge immediately; new Wails binding `PluginService.UpgradeFromStore` ([`plugin_service.go`](internal/app/plugin_service.go))
- **Store catalog version reporting** ([`store.go`](internal/plugin/store.go)): installed plugins now report their local actual version (uninstalled ones still show the cloud latest); when the marketplace DB id misses, matching falls back to the builtin factory id — enabling upgrade comparison on the store side

### 🧬 Vector Index Trailing-File Fix

- **Read-failure/empty files are no longer silently dropped** ([`manager_lifecycle.go`](internal/plugin/impl/vector/manager_lifecycle.go)): Phase 2 logs the reason and falls back to "filename+dirname" path-based embedding (`buildFallbackText`, matching binary-file behavior) so trailing files can finish; the cumulative dropped count is warned once at batch end
- **End batch when all workers exit**: a new `workersDone` channel ends the batch immediately when all workers have exited but `count` hasn't reached `len(files)`, instead of the supervisor misjudging a hang and waiting 183s+63s; `tryAutoRebuild` return semantics fixed (only "interrupted with 0 indexed" is flagged as needing manual intervention)

### 🤖 OpenClaw Startup Fix

- **Binary extraction timing fix** ([`main.go`](main.go)): `extractOpenClawBinary()` now runs before `k.Initialize()` — InitializeBackground resolves the OpenClaw binary path as its first step, and if the binary isn't extracted yet the resolution fails, leaving `binPath` empty forever and the OpenClaw process unstartable
- **On-demand binary resolution** ([`openclaw_manager.go`](internal/service/openclaw_manager.go) / [`init.go`](internal/kernel/init.go)): new `SetBinaryResolver()` callback re-locates the binary on demand when `binPath` is empty; an unconfigured binary now records a clear error (`lastError`) instead of silently skipping
- **Init fallback retry in remote.go** ([`remote.go`](internal/plugin/remote.go)): `Init` refactored into `startProcessAndInit()`; when a standalone plugin binary's init fails (old/corrupt → child crash → parent reads EOF), it automatically retries once using the main executable's `--plugin-host` mode, avoiding "installing one plugin errors out every time"; `client` is reset on failure to avoid stale state

### 🔍 Hybrid Search Auto-Enable

- **Auto-enable** ([`search_service.go`](internal/service/search_service.go)): when the vector plugin becomes available the system enables hybrid search automatically and persists it (`SetHybridConfig`) — no manual setting required; while the vector is available but not yet enabled, search results show a neutral hint: "关键词搜索（智能工坊向量索引完成后将自动启用语义搜索）"
- **Frontend help copy sync** ([`App.vue`](frontend/src/App.vue)): the hybrid-search description now reads "智能工坊插件完成向量索引后自动开启，无需手动设置"

### 🛠️ Version Sync

- **VERSION file**: v0.5.3 → v0.5.4 ([`VERSION`](VERSION))
- **kernel.go AppVersion**: v0.5.3 → v0.5.4 ([`internal/kernel/kernel.go`](internal/kernel/kernel.go#L21))
- **wails.json version**: v0.5.3 → v0.5.4 ([`wails.json`](wails.json#L4))
- **Builtin vector plugin version**: 0.1.0 → 0.2.2 ([`internal/plugin/version.go`](internal/plugin/version.go))

### 📚 Misc

- **CHANGELOG archive**: historical versions moved to [`CHANGELOG_ARCHIVE.md`](CHANGELOG_ARCHIVE.md); [`CHANGELOG.md`](CHANGELOG.md) keeps the latest 3 versions for easy tracing

---

## [v0.5.3] - 2026-08-12

### 🏠 This Release (plugin identifier dual-key resolution + uninstall/reinstall file-lock fix + stop/disable semantics separation)

- **Plugin identifier dual-key resolution (core fix)**: marketplace-installed plugins use the **marketplace row id** (e.g. `4`) as the registry key while the builtin factory id (e.g. `vector`) is preserved in `internal_id`; many call sites looked up the registry by the factory id, causing `plugin not found: vector`, `plugin not running: 4`, `插件通信未就绪` and "智能工坊/文件预览 not working after startup". A **dual-key resolution** is now applied at the bottom of the registry and Manager (falling back to the canonical key by matching `InternalID` when the requested key misses), covering query / lifecycle / liveness / rollback / uninstall paths with zero business-code changes:
  - [`registry.go`](internal/plugin/registry.go) adds `ResolveKey`/`resolveKeyLocked`; `Get`/`Unregister`/`SetStateWithReason`/`SetConfig` normalize the key on entry
  - [`manager.go`](internal/plugin/manager.go) adds `resolvePluginID`; Load/Start/Unload/Enable/Disable/Stop all normalize; `RollbackPlugin`/`UninstallPlugin` too
  - [`manager_hooks.go`](internal/plugin/manager_hooks.go) `isPluginQuickAlive` checks heartbeat/patrol caches under **both keys** (alive if either is fresh)
- **Stop vs. disable semantics separated**: `StopLoadedPlugin` no longer persists `enabled=false` — manual "Stop" means a temporary pause and the plugin still auto-starts after app restart; a hard disable goes through "Disable plugin". Fixes "plugin no longer auto-starts after app restart when manually stopped (智能工坊 not working after startup)"
- **Uninstall leftover & reinstall Access denied fix (Windows file locks)**:
  - [`remote.go`](internal/plugin/remote.go) `Stop()` waits for the child process to **fully exit** after killing it (releases the exe file handle)
  - [`store.go`](internal/plugin/store.go) uninstall directory deletion retried 5 times
  - [`marketplace.go`](internal/plugin/marketplace.go) atomic extraction retries tmp-dir cleanup / stale-backup cleanup / backup rename / atomic replace
  - Fixes "plugin package not deleted after uninstall; reinstall fails with `备份旧版本失败: rename ... Access is denied`"
- **Child-process robustness**: [`protocol.go`](internal/plugin/protocol.go) converts RPC handler panics into standard error responses (child process no longer crashes, parent no longer reads EOF); [`host.go`](internal/plugin/host.go) falls back to the plugin.json `id` and returns a clear error when the factory lookup is nil, instead of a nil-pointer crash
- **Parent RPC args passed in all modes**: [`remote.go`](internal/plugin/remote.go) moves `--parent-rpc/--session-token` out of the `--plugin-host` fallback `if` block so standalone plugin binaries can also pull the parent file list — one root cause of the always-empty vector index
- **Patrol no longer mistakes manual stop for a zombie**: [`patrol.go`](internal/plugin/patrol.go) treats a user-stopped plugin (`running=false`) with a gone process as expected, not a zombie to auto-unload, preserving the manual-intervention path
- **Builtin plugin version alignment**: [`version.go`](internal/plugin/version.go) aligns vector/album/preview internal versions to the baseline `0.1.0`

### 🛠️ Version Sync

- **VERSION file**: v0.5.2 → v0.5.3 ([`VERSION`](VERSION))
- **kernel.go AppVersion**: v0.5.2 → v0.5.3 ([`internal/kernel/kernel.go`](internal/kernel/kernel.go#L21))
- **wails.json version**: v0.5.2 → v0.5.3 ([`wails.json`](wails.json#L4))

---

## [v0.5.2] - 2026-08-10

### 🏠 This Release (plugin registry-key alignment + patrol readiness probe convergence + remote plugin binary resolution)

- **Plugin registry-key alignment (core)**: marketplace-installed plugins now uniformly use the **marketplace row id** (numeric) as the desktop registry key and directory name, with the builtin (factory) id preserved via a new `internal_id` field — fixing registration/load/unload chaos caused by mismatched builtin ids (e.g. `preview`) vs. marketplace row ids (e.g. `2`):
  - [`PluginConfigFile`](internal/plugin/config.go) gains `InternalID` (factory id) and `Binary` (relative path to the executable inside the zip, the marketplace package contract)
  - [`PluginInfo`](internal/plugin/interface.go) mirrors `internal_id` / `binary`
  - Child-process `PluginHost.handleInit` factory lookup prefers `internal_id`, falling back to the `id` in plugin.json ([`host.go`](internal/plugin/host.go))
  - `discoverPlugins` loads plugin.json by directory name from disk on cache miss (compatible with old packages whose id differs from the dir name); when `cfg.ID != dir name`, aligns the registry key and persists `internal_id`; all plugins are registered regardless of `enabled` (only enabled ones are loaded/started) ([`manager.go`](internal/plugin/manager.go))
  - Post-install alignment of builtin id with marketplace row id, persisted ([`manager_marketplace.go`](internal/plugin/manager_marketplace.go))
  - `MarketplacePluginInfo.ID` changed to `int64` (marketplace row id is numeric) and `IsBuiltin` to `int` (0/1), matching the marketplace MySQL column types ([`marketplace.go`](internal/plugin/marketplace.go))
- **Patrol readiness probe optimization (manual intervention preserved)**: process liveness is now the precondition for classifying a "true zombie" — a plugin past the loaded timeout but with a live process is "awaiting manual start" and is **never auto-unloaded**; a live process whose HTTP channel is not ready accrues no failure count and no penalty ([`patrol.go`](internal/plugin/patrol.go))
- **Remote plugin binary resolution upgraded to a four-tier strategy**: manifest-declared `binary` → `plugins/{id}/{id}-plugin.exe` → `plugins/{id}/vector-plugin.exe` (legacy compat) → main executable `--plugin-host` fallback (transition period); startup always passes `--plugin-id/--plugins-dir`, with `--plugin-host` and parent RPC args appended only in the main-executable fallback mode ([`remote.go`](internal/plugin/remote.go))

### 🐞 Bug Fixes

- **app_config ghost-entry cleanup**: registry entries whose directory exists but contains no `plugin.json` (e.g. a template dir like `pkg` that was wrongly back-filled) are removed directly; directory back-fill now only recognizes directories containing `plugin.json` ([`app_config.go`](internal/config/app_config.go))
- **`GetPluginStatus` robustness**: returns `internal_id`; returns a real error instead of empty data when `Info` is nil ([`plugin_service.go`](internal/app/plugin_service.go))
- **Frontend plugin-list ghost-entry filtering**: `App.vue` filters out entries without an id ([`App.vue`](frontend/src/App.vue))
- **Frontend config-component matching fix**: `PluginDetailPage.vue` matches config components by `internal_id` (factory id), so builtin config UIs still render when the registry key is the marketplace row id; query failures now show the real error message ([`PluginDetailPage.vue`](frontend/src/components/PluginDetailPage.vue))
- **Error-hint matching enhancement**: `useErrorHandler.ts` adds keywords such as "plugin not correctly loaded" ([`useErrorHandler.ts`](frontend/src/composables/useErrorHandler.ts))

### 🛠️ Tooling

- **Wails bindings updated**: `models.ts` gains an `app` namespace (`HomeOverviewData` and other home-overview types); `PluginInfo` gains `internal_id` / `binary` fields ([`models.ts`](frontend/wailsjs/go/models.ts))

### 🛠️ Version Sync

- **VERSION file**: v0.5.1 → v0.5.2 ([`VERSION`](VERSION))
- **kernel.go AppVersion**: v0.5.1 → v0.5.2 ([`internal/kernel/kernel.go`](internal/kernel/kernel.go#L21))
- **wails.json version**: v0.5.1 → v0.5.2 ([`wails.json`](wails.json#L4))

---

## [v0.5.1] - 2026-08-09

### 🏠 This Release (Home notices & ads on both platforms + desktop marketplace cleanup)

- **Home notice bar & text ads now displayed on desktop**:
  - Native **notice bar (seamless marquee) + text ad grid (1 row × N columns)** added below the desktop home search box; data sourced from the marketplace ops center `/api/home/overview?platform=desktop` ([`App.vue`](frontend/src/App.vue))
  - New Wails binding `PluginService.GetHomeOverview()`: **Go-side direct fetch** of the marketplace API, completely bypassing WebView2 cross-origin fetch constraints (Origin serialized as `null`, CSP, CORP); degrades to empty data with a log on failure without affecting core functions ([`plugin_service.go`](internal/app/plugin_service.go))
  - Relies on the marketplace side returning ads for both platforms (see chajianshop v0.0.1)
- **Embedded web-store iframe removed from the desktop home page**: no longer embeds `/home-overview` below the search box; **marketplace address is no longer configurable after build** (`SetMarketplaceURL` removed), and the "Address" config UI was removed from the store page ([`PluginStorePage.vue`](frontend/src/components/PluginStorePage.vue))
- **User-center dropdown occlusion fixed**: `/user` pages no longer nest the `ShopLayout` double-header; only `CommonLayout` remains, so the avatar dropdown is no longer clipped

### 🔥 Major Features

- **Marketplace login state & paid-plugin licensing loop**:
  - New `StoreLogin` / `StoreLogout` / `GetStoreLoginStatus` marketplace login management; token AES-GCM encrypted and persisted to the `MarketplaceStore` field in `app_config.json` ([`app_config.go`](internal/config/app_config.go) / [`manager.go`](internal/plugin/manager.go) / [`main.go`](main.go))
  - `MarketplaceClient.Login` added (`POST /api/auth/login`) ([`marketplace.go`](internal/plugin/marketplace.go))
  - Paid plugins require a valid login + license check before installation ([`store.go`](internal/plugin/store.go))
  - `VerifyInstalledLicenses`: revoked/expired plugins are NOT auto-disabled; surfaced to the upper layer for user prompts
  - Store page login UI: account status, login/logout form, paid badge, and login-required install guard ([`PluginStorePage.vue`](frontend/src/components/PluginStorePage.vue))
  - Uninstalling a plugin now also cleans its registry entry and API key from `app_config` and persists immediately (2-11)
- **Manual override of plugin circuit breaker (manual control > automation)**:
  - New `ForceEnablePlugin` (force-enable past cooldown), `ResetCircuit` (manual reset), `GetCircuitStatus` (state + remaining cooldown ms) ([`manager.go`](internal/plugin/manager.go) / [`main.go`](main.go))
  - When plugin start fails with a "cooldown" hint, the UI shows a "Force Enable" button (2-10) ([`PluginManagerPage.vue`](frontend/src/components/PluginManagerPage.vue))

### 🆕 New Features

- **OpenClaw local-port token auth**: Config adds `APIToken` (config file + `OPENCLAW_API_TOKEN` env); `/v1/models` and `/v1/chat/completions` are protected by a `withAuth` middleware checking `Authorization: Bearer <token>`; skipped when unset; `/health` stays open ([`cmd/openclaw/main.go`](cmd/openclaw/main.go))
- **Search cache ↔ index consistency (2-9)**: index data changes (rebuild/update/delete/clear) now fire a cache-invalidation hook ([`index_service.go`](internal/service/index_service.go)); `search_cache.go` cache key changed to a variadic signature supporting weight params; `search_service.go` adds `InvalidateSearchCache`
- **AI tool-failure status push (2-13)**: on tool execution failure, push `onStatus` "tool failed, asking model to retry" + `onFCStatus` `Step="tool_error"` instead of failing silently ([`ai_service.go`](internal/service/ai_service.go) / [`ai_tool_exec.go`](internal/service/ai_tool_exec.go))

### 🐞 Bug Fixes

- **Hybrid search weight logic corrected (1-8)**: removed the logic that auto-overrode the user's 50% weights by query length; uses configured Alpha/Beta directly; supports pure-semantic (alpha≤0) and pure-keyword (beta≤0) modes ([`hybrid_search.go`](internal/execution/search/hybrid_search.go))
- **Search flow respects the hybrid-search switch (2-12)**: no longer force-enables `hc.Enabled` when vectors are available; cache key now includes Alpha/Beta to avoid stale hits ([`search_service.go`](internal/service/search_service.go))
- **AI empty-message validation (2-13)**: `Chat` / `ChatStream` validate non-empty input and return a real error instead of succeeding silently ([`ai_service.go`](internal/service/ai_service.go) / [`ai_stream.go`](internal/service/ai_stream.go) / [`ai_tool_exec.go`](internal/service/ai_tool_exec.go))
- **Config read concurrency safety (2-17)**: `ConfigService.GetAll` returns a JSON deep copy and `watcher_paths` a deep-copied slice, preventing external concurrent mutation ([`config_service.go`](internal/service/config_service.go))
- **Frontend ghost-binding fix**: onnxruntime download & CGO env fix now use `TriggerHook('vector', 'vector.download_onnxruntime' / 'vector.fix_cgo_env')` with full hook names, removing references to the non-existent `WatcherService.CallPluginHook` ([`vector.vue`](frontend/src/components/plugins/vector.vue))
- **Frontend version hardcode cleanup**: App.vue / StatusBar.vue version initial value changed from hardcoded `'v0.2.8'` to empty (fetched from backend)

### ⚡️ Refactoring

- **Circuit-breaker consolidation (2-16)**: the two hand-written breakers in semantic search and AI plugin chat now compose `infra/health.CircuitBreaker` (independent instances/thresholds preserved; half-open probe and cooldown behavior unchanged); the generic breaker went from dead code to actually reused ([`semantic_search.go`](internal/execution/search/semantic_search.go) / [`ai_circuit_breaker.go`](internal/service/ai_circuit_breaker.go) / [`ai_service.go`](internal/service/ai_service.go))
- **Single config source (2-16)**: API keys are stripped from plugin.json on save (keys live only in `app_config.json`; fallback keeps them intact if the config manager is unavailable) ([`context.go`](internal/plugin/context.go))
- **Semantic threshold unified end-to-end (1-9)**: default `min_score` 0.3 → 0.7 ([`semantic_search.go`](internal/execution/search/semantic_search.go) / [`hook_index.go`](internal/plugin/impl/vector/hook_index.go) / [`rag_service.go`](internal/plugin/impl/vector/rag_service.go))
- **OpenClaw command-execution hardening (0-5)**: `hasShellSyntax` blocks pipes/redirection/command chaining/var substitution; execution uses argv array directly; Windows runs only whitelisted built-ins (echo/dir/type) via `cmd /D /S /C`; blacklist matches lowercase ([`openclaw.go`](internal/plugin/impl/vector/openclaw.go))
- **Kernel wiring hardening**: `DriveMonitor` lifecycle wired into Shutdown; IndexService cache-invalidation hook mounted; Shutdown uses `sync.Once` to prevent duplicate exit ([`kernel.go`](internal/kernel/kernel.go))
- **Semantic weight slider semantics fixed (1-8)**: slider directly controls "semantic weight"; saved as `alpha = 1 − semantic weight`, `beta = semantic weight` (sum always 1, WYSIWYG) ([`ConfigComponent.vue`](frontend/src/components/ConfigComponent.vue))

### 🗑 Dead Code Cleanup

- Removed `internal/execution/task_scheduler.go` (884 lines, priority task scheduler, unreferenced) (2-15)
- Removed `internal/service/trie.go` (78 lines, trie prefix-search structure, unreferenced; search now uses FTS5 + vector hybrid) (2-15)

### 🛠 Tests

- `ai_circuit_breaker_test.go` adapted to the generic breaker (real failures + short cooldown verify open state, half-open probe & recovery)
- `fts_test.go` assertions aligned with implementation (`hello* AND world* AND test*` prefix matching)
- New `openclaw_exec_test.go`: unit tests for `splitCommand` / `hasShellSyntax` / `validateCommand`
- `process_isolation_test.go` references aligned to `builtinCatalog`

### 📖 Documentation

- Knowledge base: circuit-breaker & config-source consolidation, frontend ghost-binding fix (`docs/知识库/`)

### 🛠️ Version Sync

- **VERSION file**: v0.5.0 → v0.5.1 ([`VERSION`](VERSION))
- **kernel.go AppVersion**: v0.5.0 → v0.5.1 ([`internal/kernel/kernel.go`](internal/kernel/kernel.go#L21))
- **wails.json version**: v0.5.0 → v0.5.1 ([`wails.json`](wails.json#L4))

---

## [v0.5.0] - 2026-08-07

### 🔥 Major Features

- **Cloud Plugin Marketplace Integration (install/update/license plugins from the cloud)**:
  - New `MarketplaceClient` ([`marketplace.go`](internal/plugin/marketplace.go)):
    - Ed25519 public-key retrieval with local caching (`marketplace_public_key.pem` + fingerprint), reading cache first to reduce network dependency
    - Plugin zip download, reading `X-Plugin-Signature` / `X-Plugin-Version` / `X-Plugin-Hash` response headers
    - Dual verification via Ed25519 signature + SHA-256 file hash to prevent package tampering
    - Atomic extraction `ExtractPluginAtomic`: extract to `.tmp` → require `plugin.json` → backup old version → atomic rename, auto-restore backup on failure, eliminating registry/file inconsistency
    - Update check `CheckUpdates`: queries `/api/plugins/check` for newer versions of installed plugins
    - License verification `VerifyLicense`: checks paid-plugin license status via `/api/license/verify`
  - Merged store catalog ([`store.go`](internal/plugin/store.go)): `GetStoreCatalog()` merges builtin plugins + cloud marketplace list (dedup by ID; cloud items flagged `is_cloud` / `price_type`)
  - Install routing: `InstallFromStore` installs builtin plugins locally; cloud plugins follow the full "download → verify → atomic extract → register → load" flow. Installed plugins are NOT auto-started (consistent with existing spec, user enables manually)
  - Configurable marketplace URL: [`app_config.go`](internal/config/app_config.go) adds `marketplace_url` field (default `https://chajian.hechugui.top`), persisted to `app_config.json`
  - Frontend store page ([`PluginStorePage.vue`](frontend/src/components/PluginStorePage.vue)) adds a marketplace-URL config section: view / edit / save, auto-refreshing the plugin list after save
  - New Wails bindings: `PluginService.GetMarketplaceURL()` / `SetMarketplaceURL()` ([`main.go`](main.go))

- **Standalone Plugin Binaries (full decoupling of plugins from the main program)**:
  - New `cmd/plugins/{album,preview,vector}/main.go` standalone plugin entries compiled to independent executables (`{pluginID}-plugin.exe`), loaded by the main program as child processes — build fully separated from the main program
  - `locatePluginBinary()` ([`remote.go`](internal/plugin/remote.go)) three-tier binary lookup: ① standard `{pluginID}-plugin.exe` ② legacy `vector-plugin.exe` ③ main executable `--plugin-host` fallback (dev/migration)
  - `discoverStandaloneBinaries()` ([`manager.go`](internal/plugin/manager.go)) scans `plugins/` on startup, auto-registering existing plugin binaries (not auto-started); installers can pre-seed binaries for a "drop-in" experience
  - Removed compile-time references to `internal/plugin/builtin` and `internal/plugin/impl/all` from [main.go](main.go)
  - Added [`plugins/build-plugins.bat`](plugins/build-plugins.bat) one-click build script for the three plugins + [`plugins/plugin_registry.json`](plugins/plugin_registry.json) plugin registry

- **Plugin Crash Rollback & Version Backup**:
  - `RecordPluginCrash()` / `ResetCrashCounter()`: crash counting; auto-triggers rollback after consecutive crashes reach the threshold
  - `RollbackPlugin()`: rolls a plugin back to its backed-up version
  - `BackupCurrentVersion()`: auto-packs the current version to a zip in `backups/{pluginID}/` before installing a new version or uninstalling

### 🆕 New Features

- **Resource-Aware Task Scheduler** ([`task_scheduler.go`](internal/execution/task_scheduler.go)):
  - Priority queue built on `container/heap` with 5 priority levels (CRITICAL > HIGH > NORMAL > LOW > BACKGROUND)
  - Deep integration with ResourceManager: auto-pauses low-priority tasks and adjusts concurrency limits under resource pressure, auto-resumes once pressure is relieved
  - Supports task dependency chains (multi-level serialization), context-based timeouts, full cancel/pause/resume lifecycle, and runtime status snapshots

### 🐞 Bug Fixes

- **Build error fix**: after `store.go` renamed `storeCatalog` → `builtinCatalog`, 4 stale references in `manager.go` broke `go build`; all replaced with `builtinCatalog`
- **Wails bindings sync**: regenerated frontend bindings — `PluginService.d.ts/.js` now export `GetMarketplaceURL` / `SetMarketplaceURL`; `models.ts` `StoreItem` gains `price_type` / `is_cloud` fields

### 📖 Documentation

- Plugin marketplace implementation details: see `docs/知识库/插件商城/` series

### 🛠 Version Sync

- **VERSION file**: v0.4.22 → v0.5.0
- **kernel.go AppVersion**: v0.4.22 → v0.5.0
- **wails.json version**: v0.4.22 → v0.5.0

---

## [v0.4.21] - 2026-08-03

### 🔥 Major Features

- **Plugin Health Probe Layering & Graceful Stop Overhaul**:
  - Preview plugin: split into `/live` (liveness) / `/ready` (readiness) / `/health` (compat) three-tier health endpoints following K8s probe semantics; HTTP starts first then marks ready, eliminating Patrol false-kills within 2 minutes
  - Vector plugin: `Stop()` rewritten as a 4-phase timeout pipeline (stop workers → wait 2s → close resources → Qdrant cleanup → GC), each phase independently timed to prevent graceful shutdown from being blocked by a single slow operation
  - Remote Stop RPC timeout extended from 3s to 8s, giving vector plugin ample time for phased shutdown
  - Unified Patrol: added `checkHTTPEndpoint()` / `checkHTTPReady()` triple readiness probes with diagnostic logging `process=%v live=%v ready=%v`

- **Vector Mode Switching Resilience + Breakpoint Resume**:
  - Fixed UI lock-up from `hook not found: vector.set_mode`: frontend now shows a "Restart Plugin" button + smart error hints (distinguishes "plugin not started" / "mode unchanged" / "unknown error"), switching failure no longer locks the UI
  - Breakpoint resume mechanism fully operational: `autoRebuildIndex` checks for incomplete checkpoints via `loadPhase2Checkpoint` on startup, automatically resuming interrupted vector indexing after software restart
  - Core design principle enforced: manual intervention priority supersedes automated system scheduling logic

### 🐞 Bug Fixes

- **FC Chain API Compliance Fix (DeepSeek/OpenAI compatibility)**:
  - Fixed missing `tool_calls.type` field causing API request rejection (defensive `type` fill with `"function"`)
  - `sanitizeToolName()`: Chinese tool names converted to English (e.g., `写周报` → `write_weekly_report`), strictly conforming to `^[a-zA-Z0-9_-]+$` spec
  - Tool name dedup three-tier strategy: English ID first → sanitized name → sequence number fallback, with `usedNames` set for collision detection
  - Added 8 new FC compliance unit tests ([`ai_fc_compliance_test.go`](internal/service/ai_fc_compliance_test.go))

### ⚡️ Performance Improvements

- **Worker Loop Interrupt Granularity Optimization**:
  - `batchInferSize` reduced from 128 to 16, single ONNX inference from ~7s to ~0.9s, ensuring Workers can complete current batch and respond to stopCh within 2s shutdown timeout
  - Pipe buffer size proportionally reduced (`workerCount * 16`), lowering memory footprint

- **Search Pipeline Reranker Removal**:
  - Completely removed Reranker re-ranking from `hybrid_search.go` and `ai_search.go`, now: query → FTS5 + vector hybrid search → direct results, reducing search latency

### 🛠 Tooling Improvements

- **Stop() Resource Cleanup Timeout Protection**:
  - Added `closeWithTimeout` helper wrapping `embedder.Close()`, `imageEmbedder.Close()`, and `cleanupTempCache()` with 1s timeout each, preventing Close() from blocking indefinitely due to residual Worker read locks

### 📖 Documentation

- `docs/知识库/智能工坊/向量模式切换容错与断点续传落地_v1.0.md`
- `docs/知识库/搜索服务/移除重排序简化搜索链路_v1.0.md`
- `docs/知识库/插件系统/插件健康探针分层与优雅停止改造_v1.0.md`
- `docs/知识库/插件系统/Worker中断粒度优化与资源关闭超时保护_v1.0.md`

### 🛠 Version Sync

- **VERSION file**: v0.4.20 → v0.4.21
- **kernel.go AppVersion**: v0.4.20 → v0.4.21
- **wails.json version**: v0.4.20 → v0.4.21

---

## [v0.4.19] - 2026-07-30

### 🔥 Major Features

- **Removable Drive Indexing Hardened (3 fixes — no crash on eject, drive-letter dedup, stale path cleanup)**:
  - Issue 1: Pulling a removable drive mid-indexing crashes directory traversal → Fix: Per-file error isolation in `scanner.go` / `file_indexer.go`. Failed `os.Stat` / `os.Open` skip the file without blocking the rest of the batch; drive path errors auto-downgrade.
  - Issue 2: Search shows stale entries after drive removal (clicking opens "file not found") → Fix: `search_service.go` filters results through `utils.PathOnAvailableDrive()` before returning, validating **both** VolumeSerial + drive-letter presence.
  - Issue 3: Same drive remounted as different letter (H: → I:) causes duplicate indices → Fix: `model.VolumeSerial` + new `utils/drive.go` + `index_repo` serial-number tracking; paths normalized under the same VolumeSerial to avoid duplicates.
  - New files: [`internal/utils/drive.go`](internal/utils/drive.go), [`internal/service/drive_monitor.go`](internal/service/drive_monitor.go)

### 🆕 New Features

- **Real-time Watcher: incremental file index + incremental vector sync end-to-end**:
  - Toggling watcher ON in Settings now auto-adds Desktop/Documents/Pictures/Videos + custom paths to Watcher. File create/update/delete triggers incremental index write + vector upsert in real time.
  - New hook `HookVectorSync` (incremental file vector sync) fired by `MetadataWriter.afterWriteFn`. `handleFileSync` embeds **file contents** (reads ≤1MB original file, otherwise falls back to filename).
  - 4 new Wails bindings for well-known folder resolution: `WatcherService.GetDesktopPath / GetDocumentsPath / GetPicturesPath / GetVideosPath`.
  - Touched: [`ConfigComponent.vue`](frontend/src/components/ConfigComponent.vue#L291-L337), [`kernel.go`](internal/kernel/kernel.go#L278-L303), [`main.go`](main.go#L509-L531), [`plugin/interface.go`](internal/plugin/interface.go#L42), [`hook_index.go`](internal/plugin/impl/vector/hook_index.go#L25+L493-L538)

### 🐞 Bug Fixes

- **Vector incremental sync missing file contents (P0)**: `kernel.go` passed only `path` to `HookVectorSync`, so `handleFileSync` was forced to embed the filename only → semantic search could not match **file body**. Fix: `os.ReadFile(path)` loads ≤1MB of text and ships both `path` + `content` to the Hook; large files fall back to filename.

- **Watcher toggle did not seed watch-paths (P1)**: Enabling file monitoring only started `WatcherService`, never `AddWatch()`ed user-checked Desktop / Documents / … folders. Fix: on Settings save, iterate all 4 standard dir buckets + custom array, check existing-set, `AddWatch` missing ones individually.

- **Wrong framework import (non-existent Tauri in Wails project)**: Frontend accidentally referenced `@tauri-apps/api/path` (Tauri ≠ Wails project). Fix: Call the new `watcherMain.GetDesktopPath()` etc. Go-exposed Wails methods; `try/catch` swallows invalid-path errors.

- **`internal/service` test compile errors (7 items)**:
  - 3 duplicate `TestFCUnsupportedError` / `TestMatchesSourceLine` / `TestExecuteTool_CreateFile_EmptyContent` declarations: keep the copy with more test cases, drop the duplicate.
  - 2 unused imports: remove `fmt/strings` from `ai_openclaw_test.go`, remove `strings` from `ai_tool_defs_test.go`.
  - Missing `fmt` in `ai_filter_test.go` resolved automatically by dropping the duplicate `TestFCUnsupportedError`.

### 💻 Testability Refactor

- **`MetadataWriter` interfaced + unit tests (5/5 passing)**:
  - New `IndexStore` / `SearchCache` interfaces. `MetadataWriter` no longer hard-depends on `*repository.IndexRepo` PebbleDB; tests use pure in-memory mock.
  - 5 unit tests: VolumeSerial persisted, AfterWriteHook invoked correctly, DeleteFile round-trip, graceful non-existent-file handling, both WriteFile/DeleteFile invalidate SearchCache.
  - Touched: [`metadata_writer.go`](internal/file_source/metadata_writer.go#L13-L40), [`metadata_writer_test.go`](internal/file_source/metadata_writer_test.go)

### 📖 Documentation

- Removable drive indexing solution doc: `docs/知识库/索引服务/移动盘索引问题解决方案_v1.0.md`
- MetadataWriter testability refactor doc: [`docs/知识库/监控服务/MetadataWriter可测试性重构与单元测试修复_v1.0.md`](docs/知识库/监控服务/MetadataWriter可测试性重构与单元测试修复_v1.0.md)

### 🛠 Version Sync

- `kernel.go AppVersion`: v0.4.18 → v0.4.19
  - [`internal/kernel/kernel.go`](internal/kernel/kernel.go#L25)
- `VERSION` file: v0.4.18 → v0.4.19
  - [`VERSION`](VERSION)
- `wails.json version`: v0.4.18 → v0.4.19
  - [`wails.json`](wails.json#L4)

### ✅ Verification

| Dimension | Result |
|-----------|--------|
| `go build .` (project-wide) | ✅ Passed |
| `go test ./internal/file_source/...` (5 new tests) | ✅ 5/5 passed |
| `go test ./internal/service/...` (service package) | ✅ Compiled OK |
| Duck-typing from `watcher_service.go` → `MetadataWriter` interfaces | ✅ No call-site changes needed |

## [v0.4.18] - 2026-07-27

### 🐞 Bug Fixes

- **OpenClaw path-safe-check fix (drive-root matching)**: `isSafePath()` failed on drive-roots because `listDriveRoots()` returns `D:\` with trailing separator; prefix match after concatenating became `D:\\`. Fix: strip trailing separator before prefix comparison.
  - Touched: [`internal/plugin/impl/vector/openclaw.go`](internal/plugin/impl/vector/openclaw.go)

### 📝 Logging Refactor

- `OpenClawExecutor` now takes a `utils.Logger` via constructor injection (was standalone function writing to stderr).
- Added detailed path-resolution logs to `resolvePath()` / `isSafePath()`: print every candidate, allow-list and per-directory match result.
- Added OpenClaw proxy request logs to `cmd/openclaw/main.go handleChat()`: size, content-type, model, streaming, message count, last message preview.

### 📖 Documentation

- OpenClaw path-safe fix doc: `docs/知识库/AI服务/OpenClaw路径安全检查修复_v1.0.md`

### 🛠 Version Sync

- `kernel.go AppVersion` v0.4.17 → v0.4.18; `VERSION` v0.4.17 → v0.4.18; `wails.json` v0.4.17 → v0.4.18.

### 📋 Technical Debt

| Priority | Item | Notes |
|----------|------|-------|
| 🟡 Low | Re-ranker heartbeat recovery | Tune heartbeat timeout or add exemption list |
| 🟢 Very low | Shutdown child-process cleanup failure | `taskkill` exit 128, benign. Next release |
