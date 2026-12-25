# EXPaiBr Verification Report

## Browser efficiency checks on 2026-12-25

The VPS trace stopped immediately after a successful title click on a search page. The offline Chromium test in `tests/dynamic.mjs` now keeps that URL, opens a title dialog with a playing preview, and delays the primary action. It checks Next Episode, Resume and Watch Now, advancing playback at 2×, and zero provider calls. A different title or a refreshed preview alone must leave the task incomplete. This fixture does not verify a signed-in Netflix session.

The stale-result regression replaces the matching link between search and click, inserting a decoy at the old position. In Chromium the extension obtained a new observation and control ID, delivered one click to the intended link, skipped the decoy and verified advancing 2× playback in 1,529 ms with zero AI requests. The Go tests separately reject a changed destination, a second stale reference and unknown dispatch outcomes. Both parsers tested the spoken suffix “play it into X” as 2×. Six extension unit tests and all six Chromium suites passed after this change.

The exact command `open netflix and select any profile and search for breakin bad and play in 2x` completed in 1,512 ms in one headless Chromium 161.0.8219.4 run with zero AI requests. Playwright intercepted the service origin in an offline disposable profile and served the controlled StreamLab fixture. The test used a silent recorded clip, delayed profile and search rendering, the literal query, a corrected title on the result card, and real media time advancement at 2×. This is a local measurement. Live Netflix latency, account access, DRM behavior, paid model usage and rupee savings remain unmeasured.

The Go executor test exercised seven browser operations with no inference, or six with an active profile. Additional cases cover wrong rates, stalled playback, denied profile access, mismatched queries, stale results and missing titles. A mock Decisions endpoint tests ambiguity separately. Windows dispatch tests cover 2× and reject invalid speeds.

The Windows Release app and native host built successfully, with 120 .NET tests passing. All 213 Go tests, race detection, vet, and Linux and Windows server builds passed. Five extension unit tests passed. Run `npm run build`, `npm test`, then `node tests/dynamic.mjs` from this folder to reproduce the media checks after installing Playwright Chromium.

## Earlier verification on 2026-12-24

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

## Navigation Lifecycle & Search Intent Regression Fix (After `9d75d3a`)

### Root Causes Fixed

1. **BFCache / full-page navigation channel closure (`EXPaiBr/src/browser/observe.ts`, `EXPaiBr/src/content/index.ts`, `EXPaiBr/src/background/index.ts`)**:
   - Navigation-triggering actions (`click`, `search`, `select`, `select_profile`, SPA Search toggle) previously depended on the originating document's content-script response staying open. When Chromium moved the page into BFCache (without disabling BFCache), the message channel closed with `"The page keeping the extension port is moved into back/forward cache, so the message channel is closed."`
   - Added `DocumentSnapshot` / `snapshotDocument` (tracking `tabId`, `frameId`, `documentId`, `url`, and monotonic `generation`) and `dispatchNavigationSafe(...)` which attaches `webNavigation` and `tabs.onUpdated` listeners before dispatch, detects BFCache/port closure via `isNavChannelClosure(...)`, waits for document settlement, reconnects to the new document via fresh `status` observation, verifies postconditions without blindly retrying, and returns `action_outcome_unknown` if ambiguous.
   - Added a `pageshow` listener (`if (e.persisted)`) in `EXPaiBr/src/content/index.ts` to clear stale `refs` on BFCache restore while keeping BFCache enabled.
   - Prevented `handle('get')` and `tabs.onUpdated` from clearing `p.tab` during transient navigation loads while a task is running.
2. **Chromium History Manipulation Intervention on `back` / `forward` (`EXPaiBr/src/background/index.ts`, `EXPaiBr/src/browser/observe.ts`)**:
   - In a 5/5 local repro, `chrome.tabs.goBack()` skipped script-initiated workflow entries (`/wiki/Artificial_intelligence` → `/search` → `/`) and landed on `about:blank`, where `matches()` returned `false` and `transition()` waited 15 seconds.
   - Updated `back`/`forward` to execute `history.back()`/`history.forward()` via `chrome.scripting.executeScript` on authorized tabs (falling back to `chrome.tabs.goBack/goForward` if script injection fails), and added `failIfNonWeb()` in `transition()` so leaving authorized web pages fails fast instead of hanging 15s.
   - Fixed same-origin `navigate` skipping: only skips with `alreadyCompleted` when origin, normalized pathname, and search query all match (so navigating from `/wiki/Artificial_intelligence` to `/` actually navigates), and passes `previousUrl` when the URL changes.
3. **Malformed multi-step search intent parsing & verification (`server/classifier.go`, `server/browser_executor.go`, `server/orchestrator.go`)**:
   - Extracted clean search queries (`extractSearchQuery`) so follow-up clauses like `"open the article and find the history section"` are never included in the query sent to Wikipedia.
   - Added `TargetSection` / `extractTargetSection` (picking the tightest/last match excluding `"and"`/`"then"`), extended `browserShowPattern` for article selection phrases, and verified article vs search-results pages (`isSearchResultsPage`, `isMatchingDestinationPage`) before reporting success.

### Measured Local Multi-Document Fixture Results (`EXPaiBr/tests/multidoc.mjs`)

Real HTTP multi-document server with `Cache-Control: public, max-age=60` (BFCache kept enabled) and server-side `searchSubmissions` counter — **2 consecutive runs, Chromium `161.0.8219.4`, exit `0`**:

| Scenario | Run 1 | Run 2 | Verification |
| --- | --- | --- | --- |
| Full-page form search (BFCache channel closure) | `122 ms` | `103 ms` | `searchSubmissions === 1` (no duplicate) |
| Search results → article full-page click | `113 ms` | `188 ms` | Landed on `/wiki/Artificial_intelligence` |
| Follow-up DOM section read (`find the history section`) | `9 ms` | `9 ms` | Returned `1956` on new document |
| History `back` (BFCache restore) | `25 ms` | `25 ms` | Landed on `/search?`, `searchSubmissions === 1` |
| `read page title` after `back` | `7 ms` | `8 ms` | Matched `Search results` |
| History `forward` (BFCache restore) | `86 ms` | `35 ms` | Landed on `/wiki/Artificial_intelligence` |
| Follow-up `find the history section` after `forward` | `8 ms` | `9 ms` | Returned `1956` |
| HTTP 302 redirect link (`/redirect-ai`) | `119 ms` | `40 ms` | Verified final article URL & title |
| Direct search HTTP 302 redirect (`/search?search=direct`) | `46 ms` | `331 ms` | `searchSubmissions === 1`, verified article |
| Cancel slow full-page navigation (1.6s server delay) | `Cancelled` | `Cancelled` | Clean recovery (`read page title` `9 ms` / `11 ms`) |

### Additional Suites Executed for This Fix

- **EXPaiBr build & unit tests**: `npm run build` (`0` errors, `dist/worker.js` `35.27 kB`, `dist/content.js` `102.46 kB`) & `npm test` (`4 pass, 0 fail`).
- **EXPaiBr SPA Chromium regression**: `node tests/chromium.mjs` — `PASS 161.0.8219.4` (`rAF Hz 59.8`).
- **Go VPS constraints**: `GOMAXPROCS=1 CGO_ENABLED=0 go test -C server -p 1 -count=1 ./...` — `PASS` (`1.751s`); `go vet -C server -p 1 ./...` — `0` issues; `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -C server` — `PASS`.
- **Go race detector**: `CGO_ENABLED=1 go test -C server -race -count=1 ./...` — `PASS` (`5.556s`), including `TestSearchIntentParsingExcludesFollowupInstructions` and `TestWikipediaMultiStepArticleAndHistorySectionWorkflow` (4 subtests).
- **.NET unit tests**: `dotnet test ExperienceAI.Tests\ExperienceAI.Tests.csproj -c Debug --nologo` — `115 passed, 0 failed`.

### Fixture Verification vs Live Production Verification

- **Verified locally**: Real multi-document HTTP fixture with BFCache-eligible caching headers, full-page form submissions, HTTP 302 redirects, `back`/`forward`, slow-navigation cancellation, Go server unit/race tests under VPS constraints, and `.NET` tests.
- **Not yet verified in live production**: Live Wikipedia in your signed-in Chrome profile, the deployed Ubuntu 24.04 VPS binary, and an end-to-end iPhone Siri request (`"Open Wikipedia, search for artificial intelligence, open the article and find the history section."`) have not been run against this commit. Deploy `server/` to the VPS, restart `experienceai-bridge`, and reload `EXPaiBr/dist` in Chrome before running the live Siri test.

## Dynamic Control Discovery, Recovery Ladder, Profile Verification & Service-Aware Routing (After `00637c5`)

### Changes Implemented

1. **Robust DOM control discovery & expandable search** (`EXPaiBr/src/browser/schema.ts`, `EXPaiBr/src/content/index.ts`, `EXPaiBr/src/background/index.ts`, `EXPaiBr/src/intelligence/plan.ts`):
   - Expanded discovery selector to cover icon-only buttons, SVG-parent controls, custom React controls, comboboxes/textboxes/menu items, `[aria-haspopup]`, `[tabindex="0"]`, and `[data-uia]`.
   - Required non-zero bounding rects and added ordered accessible-name resolution (`aria-labelledby`, `aria-label`, `<label>`, `placeholder`, `innerText`, `title`, `svg title`, child `aria-label`/`img[alt]`, `.sr-only`, humanized `data-uia`/`data-testid`/`name`/`id` skipping sensitive/opaque tokens).
   - Filtered duplicate outer wrappers and prioritized `search_input`, `search_trigger`, `play`, `profile`, and non-link controls within a 64-control inventory cap so grids of title cards cannot crowd out search/play controls.
   - Added MutationObserver-driven `a.op === 'search'` handling in `EXPaiBr/src/content/index.ts`: waits for hydration (4.5s bound), clicks icon-only expandable search triggers, waits for dynamic inputs (even placeholders like `"Titles, people, genres"` without `"search"` keywords), dispatches `InputEvent` + `change`, preserves BFCache form submissions, and handles SPA live results.
   - Added media playback transition detection to generic `click` post-verification (detects newly playing `<video>`/`<audio>` elements).
2. **5-stage recovery ladder for confirmed pre-dispatch `dom_element_not_found`** (`server/browser_executor.go`):
   - **A.** Refresh DOM inventory (`find_elements`).
   - **B.** Semantic control matching (search inputs/triggers or target labels; zero AI calls).
   - **C.** Luna Decisions (`b.decide(...)`) for ambiguous candidate controls (2–12).
   - **D.** Luna Responses (`reasonControlWithLuna`, tool-free, `store=false`, target validated verbatim against DOM inventory).
   - **E.** Scoped browser tab screenshot (`capture_tab`) + `frameRead` (Luna → optional Terra escalation within budget) only when DOM evidence is insufficient; never calls desktop `capture_screen`.
   - Strictly skipped on `action_outcome_unknown`, `transport_timeout`, `permission_denied`, `extension_disconnected`, and `browser_authorization_missing`.
   - **Chrome permission boundary note**: `chrome.tabs.captureVisibleTab` requires either an `activeTab` click grant or `<all_urls>`. Production `manifest.json` keeps `optional_host_permissions: ["https://*/*","http://*/*"]` (least privilege), and `EXPaiBr/src/browser/observe.ts` maps Chrome's permission error cleanly to `BrowserActionError('permission_denied', ...)`.
3. **Active profile verification & browse hydration wait** (`EXPaiBr/src/content/index.ts`, `EXPaiBr/src/background/index.ts`, `server/browser_executor.go`):
   - Added `detectActiveProfile()` (status badges and account/profile header controls) and `waitBrowseReady()` (waits bounded up to 4.5s for search trigger/input hydration after profile selection instead of stopping on the first header button).
   - Stopped treating `/browse` alone as proof that the requested profile is active; verifies `activeProfile` on both sides and reports `"Active profile is \"X\", not \"Y\"."` on mismatch (wrapping optional account-menu switcher clicks cleanly).
4. **Service-aware routing & goal-based completion milestones** (`server/native_intents.go`, `server/classifier.go`, `server/expaibr.go`, `server/siri.go`, `server/chat.go`, `server/ai.go`, `server/orchestrator.go`, `server/browser_executor.go`, `ExperienceAI/NativeBrowserAutomation.cs`):
   - Added `browserServiceContext` (15-minute TTL per device, updated from `expaibr` `state` URLs and verified `browser_dom_action` navigation/tab switches).
   - `"Open Netflix"` / `"Open Wikipedia"` / `"Open Prime Video"` / `"Open Disney+"` / `"Open Hotstar"` / `"Open Hulu"` route to browser `navigate` instead of `launch_application`; explicit `"Play <title> on Netflix"` and active-context `"Play <title>"` route to the browser service workflow instead of Spotify, while explicit `"Play <song> on Spotify"` still overrides to `spotify_play`.
   - Added `Milestones` (`site_opened`, `profile_active`, `search_ready`, `search_submitted`, `match_identified`, `destination_opened`, `playback_started`, `section_found`) to `taskCheckpoint` and gated `completeTask(...)` (and updated `replayBrowserWorkflow` to mark replayed milestones verified).
   - Forwarded `active_profile`, `frame`, and `capture_tab` through `EXPaiBr/src/bridge/native.ts`, `ExperienceAI/NativeBrowserAutomation.cs`, `server/main.go`, and `server/ai.go`.

### Measured Local Results (Simulated Fixtures & Automated Tests)

- **EXPaiBr production build & unit tests**: `npm run build` (`0` errors; `dist/worker.js` `38.94 kB`, `dist/content.js` `109.95 kB`), `npm test` (`4 pass, 0 fail`).
- **EXPaiBr SPA Chromium regression** (`node tests/chromium.mjs`): `PASS 161.0.8219.4` (`rAF Hz 60.0`).
- **EXPaiBr multi-document BFCache regression** (`node tests/multidoc.mjs`): `MULTIDOC PASS 161.0.8219.4` (form search `79 ms`, article click `49 ms`, history section `7 ms`, `back` `24 ms`, `forward` `18 ms`, 302 redirect `27 ms`, direct search 302 `58 ms`, cancel slow nav + recovery `6 ms`).
- **EXPaiBr dynamic Netflix-style Chromium fixture** (`node tests/dynamic.mjs`, `<all_urls>` in test copy only): `DYNAMIC PASS 161.0.8219.4`:
  - `select profile AMIYA` (delayed browse + delayed icon-only SVG search button + verified `activeProfile`): `690 ms`
  - `select profile Guest` while `AMIYA` active: `Failed` (`Active profile is "AMIYA", not "Guest".`, `action_verification_failed`)
  - `search for Breaking Bad` (expandable icon-only trigger → delayed `"Titles, people, genres"` input → SPA results): `262 ms`
  - `click Breaking Bad`: `81 ms`
  - `check playback` (paused): `621 ms` (`playing=false`)
  - `click Play`: `86 ms`
  - `check playback` (advancing): `231 ms` (`playing=true, advancing=true`)
  - `capture_tab` (filled search input): `Failed` (`Capture blocked on private or changed page`)
  - `capture_tab` (`/safe`, no inputs): `Completed` (`28 ms`, real JPEG frame returned)
  - `capture_tab` (`/login`, password input): `Failed` (`Capture blocked on private or changed page`)
- **Go VPS constraints**: `GOMAXPROCS=1 CGO_ENABLED=0 go test -C server -p 1 -count=1 ./...` — `PASS` (`1.560s`); `go vet -C server -p 1 ./...` — `0` issues; `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -C server` — `PASS`.
- **Go race detector**: `CGO_ENABLED=1 go test -C server -race -count=1 ./...` — `PASS` (`4.294s`), including all 8 new tests (`StageA+B`, `StageC Luna Decisions`, `StageD Luna Responses`, `StageE scoped capture_tab`, `unknown outcome no recovery`, `active profile mismatch`, `service-aware routing`, `goal-based milestones`) and existing workflow-memory replay.
- **.NET tests & Release build**: `dotnet test ExperienceAI.Tests\ExperienceAI.Tests.csproj -c Debug --nologo` — `115 passed, 0 failed`; `dotnet build ExperienceAI\ExperienceAI.csproj -c Release --nologo` — `0 Warning(s), 0 Error(s)`.

### Simulated Verification vs Live Production Verification

- **Verified locally (simulated/fixture)**: All EXPaiBr Chromium fixtures (`chromium.mjs`, `multidoc.mjs`, `dynamic.mjs`), Go mock/provider tests under VPS constraints and `-race`, and `.NET` unit tests + Release build.
- **Not yet verified in live production**: Signed-in live Netflix (real DOM, icon-only search expansion, profile switcher, DRM playback), deployed Ubuntu 24.04 VPS binary for `b71deed`, and live iPhone Siri requests (`"Open Netflix, select my AMIYA profile, search for Breaking Bad, and play the requested show."`) were not run from this workspace. Deploy `server/`, restart `experienceai-bridge`, reload `EXPaiBr/dist` in Chrome, and restart `ExperienceAI.exe` before testing live.

## Generalized Browser Intelligence Architecture & Benchmark (After `b71deed`)

See [BROWSER_ARCHITECTURE.md](../BROWSER_ARCHITECTURE.md) for the full reference-project audit (Freefall, OpenSky, Browser Use, Skydive), `BrowserWorldState` design, CDP AX-tree evaluation, unified Observe-Plan-Act-Verify loop (`BROWSER_AGENT_V2_ENABLED=true`, `< 3 min` ceiling, `3` approaches), feature-flag rollback path, and remaining limitations.

- **EXPaiBr randomized unfamiliar-site benchmark (`node tests/benchmark.mjs`)**: **`12/12 PASS (100%)`** on Chromium `161.0.8219.4` — `wrongTargetActions: 0`, `duplicateActions: 0`, `staleRecoveries: 1`, `medianLatencyMs: 98 ms`, `p95LatencyMs: 284 ms`, `avgObservationBytes: 2,256`, `cancelLatencyMs: 7 ms`.
- **EXPaiBr existing suites**: `npm run build` (`0` errors; `dist/worker.js` `41.73 kB`, `dist/content.js` `120.69 kB`), `npm test` (`4 pass, 0 fail`), `tests/chromium.mjs` (`PASS 161.0.8219.4`, `59.9 Hz`), `tests/multidoc.mjs` (`MULTIDOC PASS 161.0.8219.4`), `tests/dynamic.mjs` (`DYNAMIC PASS 161.0.8219.4`).
- **Go server**: VPS constraints (`GOMAXPROCS=1 CGO_ENABLED=0`) `PASS` (`1.626s`), `go vet` `0` issues, `linux/amd64` build `PASS`, `-race` `PASS` (`5.404s`), including new `server/browser_agent_test.go` (unfamiliar site discovery without literal matching, 3-approach recovery, prompt-injection origin block + unknown-outcome reconciliation, follow-up context + feature-flag rollback, injection sanitization).
- **.NET**: `115/115` Debug tests passed; Release build `0 Warning(s), 0 Error(s)`.
- **Live-provider evaluation**: NOT executed locally because `VISUAL_AI_API_KEY`, `GEMINI_API_KEY`, and `AZURE_AI_API_KEY` are unset in this environment (`BROWSER_BENCH_LIVE=1` hook provided in `server/browser_agent_test.go`).
