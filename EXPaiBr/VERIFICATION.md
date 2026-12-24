# EXPaiBr Verification Report

Date: 2026-12-24

This document strictly distinguishes **automated tests**, **real local Chromium + native messaging host tests**, and **unverified live VPS / iPhone Siri checks**.

## Verification Matrix

| # | Requirement | Test Scope | Status | Evidence |
| --- | --- | --- | --- | --- |
| 1 | Extension installation & ID pinning | Real Chromium 161.0.8219.4 (`tests/chromium.mjs`) | Verified | Loaded `chrome-extension://nkjnkkpibenkbdadagcoakomaklaebei/worker.js` |
| 2 | Native messaging registration & host build | Windows HKCU + `EXPaiBr.Host.exe` (`tests/Native.ps1`) | Verified | `native messaging pong ms 1`; registry backed up & restored cleanly |
| 3 | Windows client connectivity & pipe pinning | Windows `BrowserCompanion` + `Peer.exe` (`tests/Native.ps1`) | Verified | `read_headings`, `find_section`, disconnect & reconnect passed (`NATIVE_E2E=0`) |
| 4 | VPS communication & protocol v2 probe | Go WebSocket test (`TestBrowserCapabilitiesProbeV2`) + C# `BrowserCompanionTests` | Verified (simulated) | Verified `probe` -> `capabilities` v2 handshake and older-v1 mismatch diagnostic |
| 5 | Server assistance (Gemini, Luna Decisions, fenced JSON, timeout reply) | Go tests (`expaibr_test.go`) | Verified (simulated) | Verified `choose`, `classify_state`, markdown-fence stripping, and correlated replies |
| 6 | Persistent Browser Autopilot permission | Unit (`core.test.mjs`) + Chromium (`chromium.mjs`) | Verified | Persisted in `chrome.storage.local`, reconciled against `chrome.permissions.contains`, survived tab close/open |
| 7 | Direct DOM reading (title + headings + glossary + article + tables) | Real Chromium (`site.html`) + Go Siri router tests | Verified | `read section headings` (46 ms), `find the glossary section` (9 ms), `read article` (7 ms), `tables` (6 ms) |
| 8 | Background tab navigation & switch | Real Chromium (`chromium.mjs`) | Verified | `open /more` (55 ms) kept Autopilot armed; `switch to tab` (6 ms) |
| 9 | Search execution (SPA form + results) | Real Chromium (`chromium.mjs`) | Verified | `search for Breaking Bad` (246 ms) updated `#results` |
| 10 | Delayed SPA loading & transitions | Real Chromium (`chromium.mjs`) | Verified | `click Choose AMIYA then wait for Search` (325 ms, `aria-busy` cleared, 0 dialogs) |
| 11 | Dynamic DOM transition (`history.pushState`) | Real Chromium (`chromium.mjs`) | Verified | `click Breaking Bad Show Page` (24 ms) updated `main h1` |
| 12 | Cancellation & pause/resume | Real Chromium (`chromium.mjs`) | Verified | `wait for Absent` -> pause -> resume -> cancel -> `Cancelled` |
| 13 | Emergency stop | Real Chromium (`chromium.mjs`) | Verified | `stop` cancelled task and disarmed immediately |
| 14 | Website permission revocation | Real Chromium (`chromium.mjs`) + unit test | Verified | `revoke` cleared `armed=false`, `mode=Restricted`, storage, and history |
| 15 | Siri-compatible remote browser task execution | Go `TestRemoteSiriBrowserReadsAndConcreteMultiStepPlans` | Verified (simulated) | Zero-AI `read_headings` & `find_section` verbatim replies; concrete multi-step Netflix & Wikipedia plans |
| 16 | Reconnection after component restart | C# `ClearVpsForward` delegate fix + `Native.ps1` | Verified | Stale disconnect no longer clears reconnected socket |
| 17 | Stale element rejection | Real Chromium (`chromium.mjs`) | Verified | Checked against live DOM `refs` validity before dispatch |
| 18 | Smooth ~60 FPS animated orb | Real Chromium (`chromium.mjs`) | Verified | Measured `rAF Hz 59.8` with GPU-composited transforms |

## Automated Suites Executed

- **EXPaiBr unit tests**: `npm test` — `4 pass, 0 fail`
- **EXPaiBr production build**: `npm run build` (`tsc --noEmit && vite build && node bundle.mjs`) — `0 errors`, output in `EXPaiBr/dist/`
- **EXPaiBr real Chromium integration**: `node tests/chromium.mjs` — `PASS 161.0.8219.4`
- **End-to-end Windows Native Messaging Host + Chromium**: `EXPaiBr\tests\Native.ps1` — `NATIVE_E2E=0` (`pong 1 ms`, remote `read_headings` & `find_section`, reconnect verified; also caught & fixed `"providers": null` Zod rejection!)
- **Go server test suite with race detector**: `go test -C server -race -count=1 ./...` — `PASS` (`5.095s`)
- **Go vet & build**: `go vet -C server ./...` and `go build` — `PASS`
- **.NET test suite**: `dotnet test ExperienceAI.Tests\ExperienceAI.Tests.csproj -c Debug` — `112 passed, 0 failed`
- **Windows Release build**: `dotnet build ExperienceAI\ExperienceAI.csproj -c Release` — `0 Warnings, 0 Errors`
- **Native Messaging Host build**: `dotnet build EXPaiBr\native-host\EXPaiBr.Host.csproj -c Release` — `0 Warnings, 0 Errors`

## Not Yet Verified Live

- **Live deployed VPS WebSocket & AI providers** (Gemini, Luna Decisions, GPT-6 Luna, GPT-6.1 Terra, Azure): provider API keys and the production VPS service are not hosted on this Windows development machine. Deploy `server/` to the VPS first and re-probe from EXPaiBr's **Advanced diagnostics** panel.
- **Live iPhone Siri Shortcut invocation**: must be executed from the iPhone after deploying the updated Go server and restarting `ExperienceAI.exe`.
