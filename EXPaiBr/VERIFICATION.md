# EXPaiBr Verification Report

Date: 2026-12-24

This document strictly distinguishes **automated mock tests**, **real local Chromium + native messaging host tests**, and **unverified live VPS / signed-in Netflix / iPhone Siri checks**.

## Root Causes Fixed After `e4bf9e7`

1. **Complex browser tasks entered desktop Visual Autopilot**: `taskKindComplexBrowser` routed into `runHybridVisualTask`, sending `visual_task_start`, calling `list_windows`, focusing Chrome, capturing desktop screenshots, and spending 5 Luna turns. Replaced with dedicated `runBrowserNativeTask` in `server/browser_executor.go`.
2. **Desktop Visual Autopilot gated `browser_dom_action`**: `RestrictedCommandDispatcher.cs` rejected task-scoped `browser_dom_action` when `_visualGate.IsEnabled == false`. Removed `"browser_dom_action"` from the desktop visual gate check so Browser Autopilot operates independently.
3. **Ambiguous `null`-based silent fallback & missing provenance**: Replaced `BrowserCompanion.TryExecute` returning `null` with explicit `BrowserCompanion.ExecuteAsync` returning `execution_backend`, `extension_connected`, `browser_authorized`, explicit error codes (including `action_outcome_unknown` vs `transport_timeout`), and phase timings. `NativeBrowserAutomation.cs` never silently falls back to `Win32BrowserAutomationBackend`.
4. **JSON camelCase serialization mismatch**: `NativeBrowserAutomation.cs` used default PascalCase `JsonSerializer.SerializeToElement` instead of `JsonSerializerDefaults.Web`; caught by `Native.ps1` and fixed with `WebJson`.
5. **SPA Search toggle transition bug**: In `EXPaiBr/src/content/index.ts`, replacing `<button aria-label="Search">` with `<input aria-label="Search">` fooled the post-click check `find(label).length === 0`. Fixed with `!el.isConnected || (!visible(el) && !find(label).some(c => role(c) === origRole))`.
6. **Spurious `native_action_cancel` on task completion**: In `server/browser_executor.go`, calling `task.finish` cancelled `ctx`, triggering the cancel watcher goroutine after completion. Guarded with `stopWatch()` before `finish`.
7. **Omitted `inference_requests: 0` in JSONL**: Changed `logRecord.InferenceRequests` to `*int` so `"inference_requests":0` is emitted on every `browser_operation` record.

## Measured Local Performance vs Targets

| Operation | Target | Measured (Real Chromium + `EXPaiBr.Host.exe`) | AI Calls | Screenshots |
| --- | --- | --- | --- | --- |
| Native messaging ping/pong | — | `2 ms` | 0 | 0 |
| `read_title` (warm) | < 1,000 ms | `13 ms` | 0 | 0 |
| `read_headings` (`limit: 3`, incl. Shadow DOM + same-origin iframe) | < 1,000 ms | `8 ms` | 0 | 0 |
| `find_section` (`glossary`) | < 1,000 ms | `8 ms` | 0 | 0 |
| `read_article` | < 1,000 ms | `8 ms` | 0 | 0 |
| `list_tabs` | < 1,000 ms | `2 ms` | 0 | 0 |
| `switch_tab` (by title) | < 1,000 ms | `11 ms` | 0 | 0 |
| `select_profile` (`AMIYA`, 220 ms SPA load) | — | `322 ms` | 0 | 0 |
| `select_profile` (already selected skip) | — | `ok=true, already_completed=true` | 0 | 0 |
| `search` (hidden Search toggle → input → submit, 160 ms SPA load) | — | `314 ms` | 0 | 0 |
| `click_element` (show page transition) | — | `25 ms` | 0 | 0 |
| `play_media` (real `<video>` playing & advancing) | — | `801 ms` (`transport_ms: 12`, `dom_execution_ms: 790`, `readyState: 4`) | 0 | 0 |
| UI orb animation | ~60 FPS | `59.8 Hz` | 0 | 0 |

## Automated & Local Integration Suites Executed

- **EXPaiBr unit tests**: `npm test` — `4 pass, 0 fail`
- **EXPaiBr production build**: `npm run build` (`tsc --noEmit && vite build && node bundle.mjs`) — `0 errors`, output in `EXPaiBr/dist/`
- **Real Chromium integration**: `node tests/chromium.mjs` — `PASS 161.0.8219.4` (Shadow DOM, same-origin iframe, SPA Search toggle, profile→search→show transition, background tab open, title-based tab switch, pause/resume/cancel, Emergency Stop, permission revocation)
- **Real Windows Native Messaging Host + Chromium (`EXPaiBr\tests\Native.ps1`)**: **PASS** (exit `0`), with desktop Visual Autopilot **OFF**: verified `read_title`, `read_headings(limit=3)`, `find_section`, `switch_tab`, `dom_element_not_found`, `select_profile`, already-selected `select_profile`, hidden-toggle `search`, `click_element`, `play_media` (`playback.playing=true, advancing=true`), camelCase JSON provenance (`execution_backend: "expaibr_dom"`), and disconnect/reconnect.
- **Go server test suite with race detector**: `go test -C server -race -count=1 ./...` — `PASS` (`5.100s`), including `server/browser_executor_test.go` covering: no desktop fallback, skipped already-selected profile, rejected paused playback, `action_outcome_unknown` no-retry stop, disconnected actionable failure, all 6 natural-language 0-LLM reads/tab switches, Luna Decisions disambiguation on ambiguous results, `native_action_cancel` propagation, auth state sync, and 17-field JSONL observability logs.
- **Go vet & build**: `go vet -C server ./...` (`0 issues`) & `go build -C server` (`0 errors`).
- **.NET unit tests**: `dotnet test ExperienceAI.Tests\ExperienceAI.Tests.csproj -c Debug` — `114 passed, 0 failed` (plus re-run of `BrowserCompanionTests` `5/5 passed` after `WebJson` fix).
- **Windows Release build**: `dotnet build ExperienceAI\ExperienceAI.csproj -c Release` — `0 Warnings, 0 Errors`.
- **Native Messaging Host Release build & install**: `EXPaiBr.Host.exe` rebuilt and registered via `Install.ps1` pointing to `ExperienceAI\bin\Release\net10.0-windows10.0.19041.0\ExperienceAI.exe`.

## Not Yet Verified Against Live Production Services

- **Live VPS deployment & remote WebSocket/Siri chain**: `https://experienceai.amii.lol/healthz` responded `200 {"status":"ok"}`, but SSH deployment access and the production Siri bearer token are not present in this workspace. Deploy `server/` from this commit to the VPS and restart `experienceai-bridge` before running a live iPhone Siri request.
- **Live signed-in Chrome Netflix session**: This environment only ran headless Chromium against the deterministic local SPA fixture (`EXPaiBr/tests/site.html`). After deploying the updated VPS binary and reloading `EXPaiBr/dist` in Chrome, test `"Open Netflix, select my AMIYA profile, search for Breaking Bad, and play the requested show."` on your real signed-in Chrome Netflix session (note: DRM/autoplay prompts remain respected and will report `partially_completed` / `action_verification_failed` rather than faking playback).
