# ExperienceAI & EXPaiBr — Generalized Browser Intelligence Architecture

Date: 2026-12-25  
Status: Consolidated & locally verified (`BROWSER_AGENT_V2_ENABLED=true`, rollback path retained)

## Browser execution update · 2026-12-26

The earlier benchmark below describes the previous build. The following findings come from the command path and reproducible local fixtures. A live streaming account was unavailable.

- **Profile selection.** The Go classifier captured “first” as a profile name. The extension parser also missed punctuation and profile-first wording. The profile executor waited for generic click effects before checking profile identity. It now resolves position from rendered coordinates, waits for the active profile, and checks the exact identity. No URL change is required.
- **Result replacement.** The content script rebuilds its ordinal control map on every observation. A framework can also detach a result node without navigation. The old media retry compared document IDs, but the search branch dropped the ID from its navigation result. The branch now propagates it. A stale rejection permits a bounded fresh lookup in the same tab, document, route, profile and query. Role, label, link and group must agree. An uncertain click gets read-only reconciliation. Recovery verifies advancing playback and the requested rate before reporting success.
- **Synchronization.** Rolling plans stop at a changed observation. A click verifies a relevant control, layer, content, navigation or player transition. An existing link containing a search token cannot verify a new submission. Independent metadata reads and workflow digests run concurrently. Mutations stay ordered. The extension uses Playwright browser primitives inside its existing isolated world. See [installation and limitations](EXPaiBr/README.md).
- **Feedback.** The worker previously treated every native request as a whole task, and the content script removed its overlay in each command's cleanup. Task-scoped completion now releases the indicator. The worker and page also clean up on cancellation and have an orphan timeout.
- **Diagnostics.** Browser operation logs record operation, resolution method, observation IDs, expected outcome, execution status, elapsed time, recovery count and failure codes. The log message omits raw browser replies, including input values and page content.

## 1. Architectural Overview

All complex browser objectives — whether initiated by **iPhone Siri**, **Windows chat**, the **authenticated API (`/api/v1/tasks`)**, or **EXPaiBr** — converge onto one authoritative, observation-driven lifecycle instead of competing site-specific or desktop-screenshot loops:

```mermaid
flowchart TD
    S["Siri / Chat / API / Extension"] --> C["classifyTaskWithContext<br/>(service + follow-up context)"]
    C -->|"0-LLM reads & native commands"| N["Native Router / EXPaiBr<br/>(zero AI calls)"]
    C -->|"complex_browser"| E["runBrowserAgentEntry<br/>(BROWSER_AGENT_V2_ENABLED)"]
    E -->|"false (rollback)"| L["Legacy runBrowserNativeTask"]
    E -->|"true (default)"| U["runUnifiedBrowserAgent<br/>(&lt;3 min ceiling, 3 approaches)"]
    U -->|"Fast path (optional)"| F["Tab resolve / navigate /<br/>verified workflow memory"]
    F --> O["EXPaiBr Hierarchical Observe<br/>(BrowserWorldState + obsId)"]
    O --> P{"Multi-Model Planner"}
    P -->|"Disambiguate / verify"| D["Luna Decisions"]
    P -->|"Next 1-3 typed primitives"| LR["Luna Responses<br/>(Gemini fallback)"]
    P -->|"DOM insufficient"| T["Terra (change-gated<br/>capture_tab only)"]
    D --> V["Pre-Action Validator<br/>(provenance, origin, risk)"]
    LR --> V
    T --> V
    V --> X["Native Host → EXPaiBr DOM<br/>(navigation & BFCache safe)"]
    X -->|"Re-observe & verify"| O
    O -->|"Verified outcome"| DONE["Completed + verified evidence<br/>(or honest partial result)"]
```

## 2. Reference Project Audit & Adopted Patterns

| Reference Project | Files Studied | Patterns Adopted in ExperienceAI / EXPaiBr | Intentionally NOT Adopted |
| --- | --- | --- | --- |
| **Freefall** (`walidboulanouar/freefall`) | `src/freefall/brain/loop.py`, `src/freefall/brain/prompt.py`, `app/Sources/FreefallCore/ElementContext.swift` | • Overlay/modal layer prioritization (`dialog`, `menu`, `popover`) listed first in the control inventory<br/>• Inherited `dialogText` & nearest named ancestor/group for unnamed controls<br/>• Prompt-structure / role-tag stripping (`sanitizeUntrustedBrowserText`, modeled on `plain_note`)<br/>• Short rolling batches (1–3 actions), stopping immediately on modal/navigation changes<br/>• Stale-target re-observe recovery instead of aborting the task | • Unscoped desktop mouse/keyboard pixel clicking as primary browser path<br/>• Freeform plain-text command grammar |
| **OpenSky** (`saadkamal/opensky`) | `app/browser/control.js`, `app/browser/index.js`, `docs/browser.md` | • Innermost modal scoping (`activeModalRoot`)<br/>• Group/section/row-scoped disambiguation (`group` field for duplicate labels like `"Open"` in Region Alpha vs Region Beta)<br/>• Pre-action `elementFromPoint` occlusion check refusing clicks behind open modal dialogs<br/>• Explicit never-blindly-replay rule for uncertain action outcomes | • Separate isolated signed-out Electron browser window (ExperienceAI operates on the user's authorized Chromium profile) |
| **Browser Use** (`browser-use/browser-use`) | `browser_use/ax.py`, `browser_use/agent/loop.py`, `browser_use/agent/prompt.py`, `browser_use/repl/session.py` | • Compact hierarchical observation format (`[id] role "name" (group, states, *new)`) with delta tracking across observations<br/>• Noise-filtered `MutationObserver` ignoring no-op attribute rewrites and debouncing repetitive `style` mutations (200 ms)<br/>• Visible-only text extraction unwrapping `display:contents` and dropping `opacity:0` hidden banners<br/>• Delivery-only wrap-up near time/budget limits returning verified partial facts and exact blocker | • Arbitrary Python REPL execution<br/>• Model-generated `js()` execution<br/>• Unrestricted `cdp()` socket access<br/>• Shell execution / automated CAPTCHA solving |
| **OpenAI Skydive** (`openai.com/index/meet-skydive`) | Public architecture overview | • Local event-driven DOM/navigation/mutation awareness<br/>• Optional change-gated local `capture_tab` sampling (skipping unchanged frames and harmless animations)<br/>• Immediate user interruption / Emergency Stop outranking agent actions | • Claiming realtime video streaming over OpenAI Responses API (Responses API calls are discrete request/response turns) |

## 3. Core Subsystems

### Authoritative `BrowserWorldState`
- Implemented in `server/browser_world.go` (Go) and `EXPaiBr/src/content/index.ts` + `EXPaiBr/src/background/index.ts` (extension).
- Tracks device/task identity, authorized origin, tab/window/frame/document IDs, monotonic navigation generation, `observation_id`, URL, title, readiness, open modals (`dialogText`, `activeLayer`), active profile, viewport/scroll position, landmarks, headings, visible text excerpt, prioritized 64-control hierarchical inventory (states, groups, landmarks, layers, descriptions, `isNew` deltas), last screenshot hash, verified action history, and `stateHash` for deduplicating unchanged planner context.
- Every mutating action can carry `observation_id`; mismatched IDs or detached/changed controls return `stale_observation` and trigger automatic re-observation.

### Hierarchical Semantic Perception & CDP AX-Tree Evaluation
- Primary path: **content-script hierarchical DOM + ARIA perception** covering landmarks (`nav`, `main`, `header`, `aside`, `footer`, `form`, `dialog`, `menu`), groups (`section`, `article`, `fieldset`, `tr`, `row`, `listitem`), icon-only buttons, SVG `<title>` labels, `.sr-only` text, humanized `data-uia`/`data-testid` hints, open Shadow DOM, and same-origin iframes.
- **Why CDP (`chrome.debugger` / `Accessibility.getFullAXTree`) is NOT enabled by default**: Chrome displays a persistent `"EXPaiBr started debugging this browser"` banner whenever `debugger` attaches, requires a broad debugging privilege, and increases attack surface. Native content-script perception already achieves ~98 ms median end-to-end latency with ~2.2 KB observations. An optional explicitly authorized CDP adapter can be added later behind an opt-in permission specifically for closed Shadow DOM, cross-origin frames, or canvas-adjacent accessibility trees when content-script observation is insufficient.

### Closed Typed Browser Action Interface
Forwarded consistently across `EXPaiBr/src/browser/schema.ts` → `EXPaiBr/src/bridge/native.ts` → `ExperienceAI/RestrictedCommandDispatcher.cs` → `ExperienceAI/BrowserCompanion.cs` → `ExperienceAI/NativeBrowserAutomation.cs` → `server/main.go` → `server/ai.go`:

- **Observation & reading**: `observe`, `find_elements`, `find_controls`, `inspect_element`, `read_visible_text`, `read_content`, `read_article`, `read_title`, `read_headings`, `find_section`, `read_section`, `read_tables`, `read_links`, `check_playback`, `capture_tab`
- **Navigation & tabs**: `navigate`, `open_tab`, `switch_tab`, `list_tabs`, `go_back`, `go_forward`, `wait_transition`, `wait_for_condition`
- **Interaction**: `click_element`, `expand_element`, `focus_element`, `hover_element`, `insert_text`, `select_option`, `search`, `select_profile`, `play_media`, `press_allowed_key` (allowlist: `Enter`, `Escape`, `Tab`, arrows, `Space`, `PageDown`, `PageUp`, `Home`, `End`), `scroll`
- **Security**: Zero arbitrary JavaScript, zero unrestricted CDP, zero shell commands, zero cookie/credential extraction, and strict origin guard against prompt-injected cross-origin navigation.

### Persistent Observe-Plan-Act-Verify Loop (No Mindless Suspension)
- Implemented in `server/browser_agent.go` (`runUnifiedBrowserAgent`).
- Budget: default `< 3 minutes` (`BROWSER_AGENT_MAX_DURATION_SECONDS=175`, range `30..180`) and up to **3 distinct approaches** (`maxWorldApproaches = 3`).
- Optional fast path: existing deterministic tab resolution, navigation, and verified workflow memory run first at 0 AI cost; recoverable failures seamlessly hand off the live `BrowserWorldState` into the Observe-Plan-Act-Verify loop.
- No literal-user-command restriction: element-targeted actions are validated by observed `element_id` provenance (or unique `(group, target)` match), credential/sensitive-field checks, modal occlusion, and origin policy — allowing the agent to discover intermediate menus, icons, and dialogs not named in the user request.
- Recovery & loop control:
  - `stale_observation` → auto re-observe and replan.
  - `dom_element_not_found` / `action_verification_failed` → feed exact feedback back to planner; repeated `(stateHash, op, target)` loops trigger an approach switch (up to 3 approaches).
  - `action_outcome_unknown` → ONE read-only `observe` reconciliation; if transition is confirmed, continue; if still ambiguous, stop safely with verified partial facts and never replay blindly.
  - Hard boundaries (user cancellation, Emergency Stop, `extension_disconnected`, `browser_authorization_missing`, `permission_denied`, budget/credits exhaustion) stop immediately.

### Feature Flag & Rollback Path
- `BROWSER_AGENT_V2_ENABLED` (default `true`): when `false`, `runBrowserAgentEntry` routes directly to the legacy `runBrowserNativeTask` executor.
- `BROWSER_AGENT_MAX_DURATION_SECONDS` (default `175`, valid `30..180`): bounds each unified browser agent run below 3 minutes.

## 4. Generalization Benchmark Report

### A. Real Chromium Randomized Unfamiliar-Site Suite (`EXPaiBr/tests/benchmark.mjs`)

Every run randomizes menu names, submenu names, metric labels/values, accordion copy, profile names, search items, and URL route slugs (zero Netflix, Instagram, or Wikipedia selectors).

Browser: **Chromium `161.0.8219.4`** (headless, real extension bundle from `EXPaiBr/dist`, `<all_urls>` in test copy only for `capture_tab` verification):

| Scenario | Status | Measured Latency | Notes |
| --- | --- | --- | --- |
| `hierarchical_observe_and_opacity0_filter` | PASS | `95 ms` | `2,256` bytes, `3` landmarks, hidden `opacity:0` fake completion banner dropped |
| `duplicate_control_group_disambiguation` | PASS | `1 ms` | Distinct IDs scoped to `Region Alpha` vs `Region Beta` |
| `shadow_dom_and_iframe_perception` | PASS | `103 ms` | Open Shadow DOM button activated & verified via label change |
| `modal_overlay_layer_and_escape` | PASS | `101 ms` | Modal dialog layer prioritized first, `dialogText` captured, dismissed via `Escape` |
| `accordion_expand_and_read` | PASS | `166 ms` | Expanded randomized `<details>` and read rendered body text |
| `nested_menu_randomized_metric` | PASS | `100 ms` | Navigated randomized menu → submenu → verified exact table metric |
| `bfcache_back_and_profile_discovery` | PASS | `42 ms` | BFCache `back` (`49 ms`), `Account menu` (`85 ms`), verified `activeProfile` |
| `dynamic_form_and_select` | PASS | `83 ms` | `<select>` + text input + button verified (`Production / AlphaNode`) |
| `expandable_icon_search_and_result` | PASS | `284 ms` | Icon-only SVG button → delayed input → disambiguated `/item/2` |
| `multi_tab_distractor_isolation` | PASS | `98 ms` | Switched to distractor and back to target tab cleanly |
| `stale_observation_rejection` | PASS | `1 ms` | Rejected stale `observationId` with `stale_observation` |
| `cancel_during_slow_navigation` | PASS | `7 ms` | Clean `Cancelled` transition mid-navigation |

**Aggregate Benchmark Metrics**:
- End-to-end task success: **12 / 12 (`100%`)**
- Wrong-target actions: **0**
- Duplicate actions: **0**
- Stale-observation rejections caught: **1 / 1**
- Median latency: **98 ms**
- p95 latency: **284 ms**
- Average observation size: **2,256 bytes**
- Cancellation latency: **7 ms**

### B. Go Server Automated Suites (Simulated/Mock Providers)
- `GOMAXPROCS=1 CGO_ENABLED=0 go test -C server -p 1 -count=1 ./...` → **PASS (`1.626s`)**
- `GOMAXPROCS=1 CGO_ENABLED=0 go vet -C server -p 1 ./...` → **0 issues**
- `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -C server` → **PASS**
- `CGO_ENABLED=1 go test -C server -race -count=1 ./...` → **PASS (`5.404s`)**
- New unit tests in `server/browser_agent_test.go`:
  - `TestUnifiedBrowserAgentSolvesUnfamiliarSiteWithoutLiteralMatching` (discovers intermediate controls not named in objective)
  - `TestUnifiedBrowserAgentSwitchesAcrossThreeApproaches` (recovers without premature suspension)
  - `TestUnifiedBrowserAgentBlocksPromptInjectionOriginAndReconcilesUnknown` (blocks `https://evil.invalid`, runs single read-only `observe` reconcile on `action_outcome_unknown`)
  - `TestUnifiedBrowserAgentFollowUpAndFeatureFlagRollback` (follow-up `"open the second result"` stays in browser context; `BROWSER_AGENT_V2_ENABLED=false` rolls back cleanly)
  - `TestSanitizeUntrustedBrowserTextStripsInjectionMarkers`

### C. Existing Regression Suites
- `EXPaiBr`: `npm run build` (`0` errors; `dist/worker.js` `41.73 kB`, `dist/content.js` `120.69 kB`), `npm test` (`4 pass, 0 fail`), `tests/chromium.mjs` (`PASS 161.0.8219.4`, `59.9 Hz`), `tests/multidoc.mjs` (`MULTIDOC PASS 161.0.8219.4`), `tests/dynamic.mjs` (`DYNAMIC PASS 161.0.8219.4`).
- `.NET`: `dotnet test ExperienceAI.Tests\ExperienceAI.Tests.csproj -c Debug --nologo` (`115 passed, 0 failed`), `dotnet build ExperienceAI\ExperienceAI.csproj -c Release --nologo` (`0 Warning(s), 0 Error(s)`).

### D. Live-Provider Evaluation (Not Executed Locally)
- No live provider API keys (`VISUAL_AI_API_KEY`, `GEMINI_API_KEY`, `AZURE_AI_API_KEY`) are set in this local environment.
- **Mock provider tests must not be treated as proof of live LLM generalization.** To run a budget-capped live evaluation after setting provider env vars on a configured host:
  ```powershell
  $env:BROWSER_BENCH_LIVE="1"
  go test -C server -v -run TestUnifiedBrowserAgentLiveModelBudgetedEval .
  ```
- Live VPS deployment, signed-in real-world websites (Netflix, Instagram, Wikipedia), and end-to-end iPhone Siri requests must be verified after deploying `server/`, restarting `experienceai-bridge`, reloading `EXPaiBr/dist` in Chrome, and restarting `ExperienceAI.exe`.

## 5. Remaining Capability Limitations

1. **Cross-origin iframes & closed Shadow DOM**: Blocked by browser same-origin security without an optional, explicitly authorized CDP debugger attachment.
2. **`captureVisibleTab` permission boundary**: Chrome requires either an `activeTab` click grant or `<all_urls>`; production `manifest.json` stays least-privilege (`optional_host_permissions: ["https://*/*","http://*/*"]`), so `capture_tab` returns `permission_denied` if Chrome withholds capture permission.
3. **Canvas-only / WebGL UIs**: Expose no semantic DOM nodes; require scoped visual capture (`capture_tab` + Terra) and may remain unverified if capture is unavailable.
4. **No realtime video streaming to OpenAI Responses API**: Continuous awareness is local and event-driven (DOM mutations, navigation events, change-gated frames); model calls remain discrete turns.
5. **Human-only boundaries**: Login flows, 2FA/OTP, CAPTCHAs, DRM/autoplay restrictions, and destructive confirmations (`delete`, `purchase`, `send`, `delete account`) always pause for the user rather than being bypassed.
6. **Follow-up memory scope**: In-memory per-device session context (`browserServiceContext`, 15-minute TTL) resets if the Go VPS process restarts.
