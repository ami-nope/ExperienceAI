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
npm ci
npm test
npm run build
```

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
| Read-only (0 mutations) | `read_visible_text`, `read_article`, `read_headings`, `find_section`, `read_tables`, `read_links`, `find_elements`, `list_tabs`, `wait_transition` |
| Navigation & tabs | `navigate`, `open_tab`, `switch_tab`, `go_back`, `go_forward` |
| Interaction | `click_element`, `select_profile`, `search`, `insert_text`, `select_option`, `scroll` |

Deterministic Siri examples (0 AI calls, verbatim observed results):
- `"Read the current webpage and report its title and first three section headings."`
- `"Find the glossary section of the current page."`
- `"Read the article on this page."`
- `"List open browser tabs."`
