# Trace — Changelog Archive (English)

> **International distribution name**: **Trace** (Chinese edition: 合橱瑰・寻迹). Artifact filenames below keep their original `hechugui-xunji` names.
>
> **Historical versions**: the latest 3 releases (v0.6.3 / v0.6.1 / v0.6.0) stay in [CHANGELOG.en-US.md](CHANGELOG.en-US.md); all older versions are archived here for traceability.

---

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
