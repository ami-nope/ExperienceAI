# EXPaiBr — ExperienceAI Browser Execution Engine

EXPaiBr is the Chromium browser-native execution engine for **ExperienceAI**. It is **not** an independent chatbot; it gives ExperienceAI's existing agents (Siri, ChatGPT, Go VPS bridge, Windows client) direct, permissioned DOM execution without fragile pixel clicking.

```
Siri / ChatGPT
    -> Go VPS bridge (native router / Gemini / Luna Decisions / Luna / Terra)
    -> Authenticated Windows WebSocket
    -> ExperienceAI Windows client (BrowserCompanion)
    -> Native Messaging host (EXPaiBr.Host.exe)
    -> EXPaiBr extension (chrome-extension://nkjnkkpibenkbdadagcoakomaklaebei/)
    -> Browser DOM execution & SPA transition verification
    -> Verified structured result -> ExperienceAI & Siri
```

## Direct commands and task feedback

With a web page authorized, try “click on the Reports button on this page” or “hover over Settings on this page” in ExperienceAI. For “click on this”, keep the pointer over one control in the focused, authorized tab while giving the command. Moving the pointer or switching focus before dispatch can cancel the click. A control that requires confirmation is still subject to local approval.

The page overlay shows a small cursor at the click point. The extension and desktop use the browser task ID to keep the activity indicator running across observation, execution, planning and recovery. A full document replacement removes the old page overlay until the next authorized content request. The desktop indicator remains active. Disable the cursor and page glow together in Permissions & privacy.

## Efficient media requests

With Browser Autopilot authorized, try `open netflix and select any profile and search for breakin bad and play in 2x`. The extension can parse this locally. The Go bridge also handles structured media requests from ExperienceAI. Both preserve the literal search query. A unique whole-title match takes priority over related movies, trailers, and profile controls. A missing final “g” in one word of a multiword title is accepted when the rest matches. An active profile can satisfy “any profile”.

“Select the first profile from the left” uses the leftmost eligible choice on the top row. “Select the profile AMIYA” uses the named choice. The active profile must be verifiable. If a profile picker is unavailable, use a named profile or open the chooser first.

The bridge can ask Luna Decisions to choose between matching candidates. If a page requires sign-in, profile approval, or a trusted playback gesture, handle that step in the tab. Check the player when the site refuses a speed change. The agent requires fresh evidence of advancing playback at the requested rate.

The browser budget is capped at 50,000 tokens per task. Lower configured input, total, request and spending limits still apply. Direct DOM operations use no provider tokens. Rebuild the Windows app and Go bridge and reload `EXPaiBr/dist` together to enable the updated speed command end to end.

## Installed Extension ID

```
nkjnkkpibenkbdadagcoakomaklaebei
```

Pinned via the manifest `key` in `EXPaiBr/manifest.json` and allowlisted inside `EXPaiBr/native-host/Program.cs` and `com.experienceai.expaibr.json`.

---

## Permission Modes

| Mode | Scope | Confirmation Behavior | Persistence |
| --- | --- | --- | --- |
| **Browser Autopilot** *(recommended)* | All HTTP/HTTPS sites (`http://*/*`, `https://*/*`) | Routine low-risk actions (read, headings, glossary/section, navigate, tabs, search, select, scroll, profile click) run automatically. High-risk actions (`delete`, `buy`, `pay`, `transfer`, `checkout`, `close`) still ask once. | Persisted in `chrome.storage.local` and reconciled on startup against Chrome's actual granted host permissions. Closing tabs or opening `chrome://newtab` does **not** disarm it. |
| **Trusted sites** | Explicitly added origins only | Routine actions allowed on trusted origins; remote mutating actions ask unless Autopilot is enabled. | Persisted in `chrome.storage.local`. |
| **Restricted** | Single pinned tab and origin | Remote and mutating actions require confirmation. | Disarmed when tab closes or navigates away. |

Security boundaries enforced in **every** mode:
- No arbitrary remote JavaScript / `eval` / cookie or credential extraction.
- Passwords, OTP/2FA, credit cards, billing, and secret fields are blocked in schema, content script, Windows dispatcher, and Go server.
- Incognito tabs are blocked (`"incognito": "not_allowed"`).
- Emergency stop: `Alt+Shift+X`, the **Stop** button, or ExperienceAI's Windows Emergency Stop disarms immediately.
- Revocable at any time via **Revoke all sites & clear history** in the extension UI.

---

## Connection Health & Protocol v2

EXPaiBr exposes each layer separately instead of reporting a misleading `"Online"`:

- **Local** (`Connected (X ms)` / `Disconnected`): Native messaging host <-> ExperienceAI Windows named pipe (`ExperienceAI.EXPaiBr.v1`).
- **VPS** (`Connected (X ms)` / `Disconnected`): ExperienceAI Windows client <-> Go VPS authenticated WebSocket.
- **AI Assist** (`Available` / `Server update required` / `Unavailable`): Verified via `probe` -> `capabilities` handshake (`protocolVersion: 2`). If the VPS runs older server code that does not answer the v2 probe within 3 seconds, EXPaiBr displays `"VPS is running an older server version without EXPaiBr v2 support. Deploy the updated Go server."`
- **Permission**: `Autopilot Authorized` / `Trusted sites` / `Restricted` / `Disabled`.
- **Current tab**: `Authorized` / `Not a web page` / `Incognito blocked` / `Restricted` / `Permission required`.

Open the side panel -> **Advanced diagnostics** to inspect protocol version, configured providers (`gemini`, `decisions`, `luna`, `terra`, `azure`), latency metrics, token/cost usage, and trigger a manual **Re-probe VPS capabilities**.

---

## Build & Install (Windows PowerShell)

### 1. Build EXPaiBr extension into `EXPaiBr/dist/`
```powershell
cd C:\Users\amiya\Desktop\Experience\EXPaiBr
npm ci --include=dev
npm test
npm run build
```

The build pins Playwright and uses Acorn at build time to extract browser primitives from its generated injected script. The extension bundles accessible names, roles, visibility, hit testing and event dispatch with the Playwright license and notices. It preserves the authorized session and existing tab permissions. It sends synthetic DOM events. Sites that require trusted input may need a manual gesture. Upgrading Playwright requires checking the internal bundle layout and rerunning the Chromium fixtures.

The native-host installer accepts `-BuildExtension` to install the locked build dependencies and build the extension before registration. Run `npx playwright install chromium` once on a new test machine, then `npm run test:browser` for the offline media and randomized fixtures. Browser tests use disposable profiles. The installed extension does not launch a separate browser.

Load `C:\Users\amiya\Desktop\Experience\EXPaiBr\dist` as an unpacked extension at `chrome://extensions/` (Developer mode). Confirm its ID is `nkjnkkpibenkbdadagcoakomaklaebei`.

### 2. Build ExperienceAI Windows Client (Release)
```powershell
cd C:\Users\amiya\Desktop\Experience
dotnet build ExperienceAI\ExperienceAI.csproj -c Release
```

### 3. Register Native Messaging Host
```powershell
powershell -ExecutionPolicy Bypass -File C:\Users\amiya\Desktop\Experience\EXPaiBr\native-host\Install.ps1 `
  -ClientPath "C:\Users\amiya\Desktop\Experience\ExperienceAI\bin\Release\net10.0-windows10.0.19041.0\ExperienceAI.exe" `
  -Browsers Chrome,Edge
```

To uninstall:
```powershell
powershell -ExecutionPolicy Bypass -File C:\Users\amiya\Desktop\Experience\EXPaiBr\native-host\Install.ps1 -Uninstall -Browsers Chrome,Edge
```

### 4. Enable Browser Autopilot
1. Open ExperienceAI (`ExperienceAI.exe`) and verify it connects to your VPS WebSocket.
2. Click the **EXPaiBr** toolbar icon in Chrome -> open **Permissions & privacy**.
3. Select **Browser Autopilot** and click **Enable & Authorize Browser Autopilot**.
4. Approve Chrome's HTTP/HTTPS host permission dialog once.
5. Verify the status card reads:
   - `Local: Connected`
   - `VPS: Connected`
   - `AI Assist: Available`
   - `Permission: Autopilot Authorized`

---

## VPS Server Configuration & Deployment

### Environment Variables (`server/.env`)
Existing credentials and Siri configuration remain unchanged. EXPaiBr v2 reuses:
- `GOOGLE_AI_API_KEY`, `GOOGLE_AI_MODEL` (Gemini planning & reasoning)
- `VISUAL_AI_API_KEY`, `VISUAL_AI_BASE_URL` (AICredits gateway)
- `DECISIONS_ENABLED=true` (Luna Decisions for ambiguous choices & page-state classification)
- `LUNA_ENABLED=true` (GPT-6 Luna economical visual fallback)
- `ESCALATION_ENABLED=true` (GPT-6.1 Terra escalation when justified)
- `AZURE_AI_ENABLED`, `AZURE_AI_API_KEY`, `AZURE_AI_BASE_URL`, `AZURE_AI_MODEL` (optional alternative)

### Exact VPS Deployment Commands
```bash
# On your VPS inside the repository root:
git pull origin main
cd server
go test -race -count=1 ./...
go vet ./...
go build -o experienceai-bridge .
sudo systemctl restart experienceai-bridge
sudo systemctl status experienceai-bridge --no-pager
```

*(Note: this repo does not push automatically — push your local `main` branch only when ready to deploy.)*

---

## Native Host Troubleshooting

1. **`Local: Disconnected` in EXPaiBr**:
   - Confirm `ExperienceAI.exe` is running from the **exact path** pinned in `HKCU:\Software\ExperienceAI\EXPaiBr` (`Client` value). Running via `dotnet run` (Debug build) while `Client` points to Release will fail executable pinning by design.
   - Re-run `Install.ps1 -ClientPath <path-to-exe>` to update the pinned path.
   - Confirm only one instance of `ExperienceAI.exe` is running (the named pipe `ExperienceAI.EXPaiBr.v1` allows one server instance).
2. **`AI Assist: Server update required`**:
   - The Windows client is connected to a VPS running older Go server code without the EXPaiBr v2 `probe`/`capabilities` handler. Deploy the updated `server/` binary and restart the service.
3. **Check registry entries quickly (PowerShell)**:
   ```powershell
   Get-ItemProperty 'HKCU:\Software\ExperienceAI\EXPaiBr'
   Get-ItemProperty 'HKCU:\Software\Google\Chrome\NativeMessagingHosts\com.experienceai.expaibr'
   ```
4. **Reset extension state completely**:
   - Click **Revoke all sites & clear history** in Permissions & privacy, then reload the extension at `chrome://extensions/`.

---

## Supported Remote `browser_dom_action` Operations

| Category | Operations |
| --- | --- |
| Read-only (0 mutations) | `read_title`, `read_visible_text`, `read_article`, `read_headings` (optional `limit`), `find_section`, `read_tables`, `read_links`, `find_elements`, `list_tabs`, `wait_transition`, `check_playback` |
| Navigation & tabs | `navigate`, `open_tab`, `switch_tab` (by numeric tab ID or title/origin), `go_back`, `go_forward` |
| Interaction | `click_element`, `select_profile` (skips cleanly if already selected), `search` (handles hidden SPA search toggles), `insert_text`, `select_option`, `scroll`, `play_media` (verifies real `<video>` playback) |

Deterministic Siri examples (0 AI calls, verbatim observed results):
- `"What is the title of the current webpage?"`
- `"Read the first three headings."`
- `"Find the glossary section."`
- `"Read this article."`
- `"List my browser tabs."`
- `"Switch to the Netflix tab."`

## Dedicated Browser-Native Architecture & Observability

Complex browser tasks (`taskKindComplexBrowser`) run through `server/browser_executor.go` (`runBrowserNativeTask`) — completely independent of desktop Visual Autopilot (`visual_task_start`), `list_windows`, physical foreground focus, and desktop screenshots:

- **No silent fallback**: `BrowserCompanion.ExecuteAsync` returns explicit error codes (`extension_disconnected`, `browser_authorization_missing`, `target_tab_unavailable`, `unsupported_operation`, `permission_denied`, `dom_element_not_found`, `page_loading`, `action_verification_failed`, `transport_timeout`, `action_outcome_unknown`, `sensitive_field_blocked`). `legacy_win32` is never invoked silently.
- **No retry after unknown outcomes**: Timed-out or mid-flight disconnected mutating operations return `action_outcome_unknown` and halt immediately without retrying.
- **Structured JSONL logs** (`event: "browser_operation"`): `task_id`, `request_id`, `execution_backend`, `route_reason`, `extension_connected`, `browser_authorized`, `operation`, `tab_id`, `transport_ms`, `dom_execution_ms`, `page_wait_ms`, `verification_ms`, `inference_requests`, `provider`, `total_tokens`, `fallback_reason`, `termination_reason`.
- **Backends distinguished**: `expaibr_dom`, `legacy_win32`, `desktop_uia`, `desktop_visual`, `luna_decisions`, `luna`, `terra`.
- ExperienceAI's activity log displays `Backend: expaibr_dom` (and any `fallback_reason` / `error_code`), and EXPaiBr's error notice & **Advanced diagnostics** panel show `execution_backend` and `lastErrorCode`.
