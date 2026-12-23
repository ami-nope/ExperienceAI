# ExperienceAI

Windows-only WPF agent targeting Windows 10 version 2004 (build 19041) or later. It opens an outbound, authenticated `wss://` connection to a VPS, runs in the current Windows user's session, and has no inbound listener.

## Run

```powershell
dotnet run --project .\ExperienceAI\ExperienceAI.csproj
```

Enter the VPS WebSocket URL (for example `wss://your-domain.example/ws`) and bearer token, then select **Connect**. The token is sent in the WebSocket `Authorization` header and cleared from the input after connecting. **Remember on this PC** saves the URL and token together after connection using Windows data protection for the current user. Reuse requires an exact address match. **Forget saved sign-in** removes the saved profile. The app rejects non-`wss://` endpoints. A stable per-user device ID is created under `%LOCALAPPDATA%\ExperienceAI\device-id` and sent in the first authenticated JSON registration message.

## Restricted command protocol

The VPS sends a single JSON object per text WebSocket message:

```json
{"id":"request-1","command":"ping"}
```

The legacy direct-command endpoint supports:

- `ping`
- `get_status`
- `launch_approved_app` with `"app":"notepad"` or `"app":"calculator"`

The reply is JSON with `id`, `ok`, and `message` fields. Authenticated AI chat can also dispatch the typed native capabilities described below; the bridge and Windows agent validate them independently. Unknown commands and apps are rejected. Restricted mode has no shell or arbitrary code execution. WebSocket messages are limited to 1 MiB to accommodate size-capped compressed screenshot responses in Visual Autopilot.

The Go bridge in [`server/`](server/README.md) authenticates the connection, sends a `ping` on connect, and exposes a separate-token HTTP API for allowlisted actions, AI chat, and bounded asynchronous Visual Autopilot tasks. Voice integrations can submit recognized text to its restricted transcript endpoint; microphone capture and speech-to-text are provided by the caller.

## V3 Native Desktop Automation

ExperienceAI V3 expands the native capability pipeline while preserving Siri integration, the Gemini personality engine, the Go VPS bridge, authenticated WebSockets, and experimental Visual Autopilot:

- **Event-driven window management (`window_action`)**: lists visible windows with state/bounds/monitor index, detects newly launched app/document windows via UI Automation events, activates and verifies foreground focus gracefully (reporting `foreground_unavailable` when Windows blocks activation), and supports `focus`, `restore`, `minimize`, `maximize`, `close`, `resize`, `snap` (9 positions clamped to monitor work area), and `switch`.
- **Direct text input (`type_text`) & safe shortcuts (`keyboard_shortcut`, `browser_action`)**: anything starting with `"type "` deterministically types the exact literal text that follows, and `"Generate <topic> and type"` (optionally `in <app>`) generates plain single-line text via Gemini and types it into the focused editable control. Prefers UIA `ValuePattern` on empty fields, falling back to surrogate-safe chunked `SendInput` with per-chunk focus checks. Rejects control characters (`\r`, `\n`, `\t`), password/credential fields, terminals, sensitive system windows, secure desktops, and ExperienceAI's own window. Editing and browser tab shortcuts use strict allowlists.
- **Expanded native capabilities**: installed app discovery (plus safe dynamic Start Menu/`.exe` lookup for apps like Obsidian while blocking shells/admin tools), Spotify launch and playback (`spotify_play`), fullscreen and app-wise screenshots (`take_screenshot`, saved as PNG to the configurable Downloads/screenshots folder and copied to the clipboard), native Bluetooth status/device connection info/toggle/disconnect (`bluetooth_action`), document management (`create_document` no-overwrite + `document_action`: `list`, `read`, `open`, `append`, `replace`, `save` strictly inside the authorized folder), folder open/list, audio `volume_up`/`volume_down`, display listing with work area, enriched system status (CPU %, RAM in MB/GB, drives in GB, battery status, active network speed), and locally configured multi-action routines (`list_routines`, `run_routine`).
- **Automatic vs. critical-only approvals**: ordinary native actions (including volume/mute, brightness, graceful window close, window management, text input, shortcuts, browser tabs, screenshots, Bluetooth, documents, routines, `lock`, and `sleep`) execute automatically. Explicit local approval is required only for `restart`, `shutdown`, and sensitive Visual Autopilot controls.
- **Instant cached routing & 80/20 5-word Siri replies**: the Go bridge normalizes polite/conversational phrasing (while preserving exact raw text after `"type "`), caches repeatable deterministic intent resolutions, and serves instant 5-word Gen Z/gamer/streamer confirmation lines with zero Gemini calls for cached tasks. Data queries (CPU/RAM/battery/storage/Wi-Fi/brightness/Bluetooth status) always return live values verbatim with zero Gemini calls. Dynamic commands use an 80% cached / 20% fresh Gemini ratio (`SIRI_FRESH_REPLY_PERCENT=20`) and refresh the reply pool in the background every 4 hours (`SIRI_REPLY_CACHE_TTL_HOURS=4`). Also supports `execute_action_plan` (1–6 dependency-verified steps, concurrent read-only waves, sequential mutating/focus steps), prevents false confirmations when only read-only discovery runs, forwards structured `reply.Data` into Gemini tool responses, and logs separate latency breakdowns without leaking private text.
- **AI orchestration animation & animated logo**: a reusable `AnimatedLogo` recreates the ExperienceAI vortex with smooth ambient and active orchestration motion. When an action runs, a Windows "Click to Do"-style iridescent perimeter glow (`TaskBorder.Mode.Orchestrating`) and non-activating translucent glass HUD pill with sweeping light bar display the current action or live Visual Autopilot task progress, target app, and a **Cancel** control (zero idle CPU, animations, or screenshots). Emergency Stop cancels both active native actions and Visual Autopilot tasks.
- **Hybrid AI & GPT-6.1 Terra Visual Autopilot V2**: explicit task classification separates single native commands (`5s`), native routines (`30s`), verified Calculator arithmetic (`calculator_action`, `12s`, 0 AI calls), ordinary Gemini reasoning (`60s`, 0 Terra credits), complex browser workflows (`browser_dom_action` semantic UIA automation without accessing cookies/passwords, then Terra), and Visual Autopilot GUI tasks (`300s`, extended up to `900s`). **AICredits `openai/gpt-6.1-terra`** (streaming OpenAI Responses API at `https://api.aicredits.in/v1`, with `computer_use_preview` + automatic typed-tool fallback, compact shared `taskCheckpoint` state, bounded multi-action batches, live INR balance/cost ledger, and daily/per-task INR budget limits) is used strictly for unfamiliar visual/UI reasoning. Siri acknowledges async tasks immediately with `task_id` and decouples execution from the Siri HTTP request context. Saved sanitized **workflow memory** revalidates semantic selectors before replaying (reducing repeat Terra calls to zero), and the optional authenticated `/dashboard` displays live status, completed/remaining steps, provider, elapsed time, tokens, INR cost, and Pause/Resume/Cancel controls (`DASHBOARD_ENABLED=true`, separate `DASHBOARD_TOKEN`).

## Desktop controls

The connection map shows a dashed route while offline and a solid route when the WebSocket connects. **PC access** lists Restricted commands and provides a local opt-in for Visual Autopilot. Enabling it requires confirmation and displays a persistent warning because screenshots may be sent to Gemini and desktop input is enabled. The Autopilot toolset is limited to on-demand compressed screenshots, visible-window/UI Automation inspection, an approved app list, and bounded mouse/keyboard/window actions; it has no shell or arbitrary process execution. For startup or target changes, an authorized task can focus an exact visible window before its initial screenshot; all further input requires a fresh observation of the selected foreground window. UI Automation activation is preferred for unique controls; screenshot coordinates are checked against the current window, observations are invalidated after actions, and repeated identical tool failures stop the task. Pointer motion alone lets a task continue. Physical clicks, scrolling and typing pause it until local resume. A click-through animated border marks an active task, turning amber during a pause and coral while approval is pending. Sensitive controls, form-submission actions, generic or unlabeled targets, and potentially destructive shortcuts require local approval, password fields are never typed into, and UAC is not bypassed. The active objective/progress and local approval prompt appear in the dashboard. **Emergency stop** is also available from the tray menu; it cancels the active task, disables Autopilot locally, and closes the WebSocket session.

**Foreground diagnostics** shows the raw foreground HWND, title, process, PID and class alongside the target and any hosted content. **Preview Calculator locally** automatically finds Windows Calculator and displays a one-time, in-memory image without connecting to Gemini. The preview is available when no task is active.

The Windows client binds a task to the verified window identity and rejects ambiguous titles. If Windows declines activation, the pending request waits up to 60 seconds for the target to become foreground. A new screenshot is required before continuing. Manual input takes priority over automatic recovery and requires **Resume task**. Interrupted input is never replayed automatically.

**Recent activity** shows the latest 200 events in local time, newest first. The full log is appended to `%LOCALAPPDATA%\ExperienceAI\activity.log`. The window displays any log-write failures.

Closing the window hides the app to the notification area. Use the tray icon's **Exit** menu item to stop the app.
