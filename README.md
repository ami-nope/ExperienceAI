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

## Native Windows capabilities

The authenticated chat API can select typed native actions, with a matching allowlist enforced again by the Go bridge and the Windows agent. Available app IDs are Chrome, Brave, Edge, Firefox, VALORANT/Riot Client, Spotify, OBS, Discord, VS Code, Antigravity, Word, Notepad, and Calculator. Installed-app discovery is cached; locally selected executable paths and the document destination are configured from **Configure app paths and document folder**.

Native actions include application launch/window management, validated HTTP(S) navigation and Google/YouTube search, Spotify search, Windows media-session controls, audio endpoint queries and volume/mute operations, display enumeration and supported monitor brightness, File Explorer locations, system status, and TXT/DOCX creation. Documents are created only in the locally configured destination or its default ExperienceAI documents folder, and existing files are never overwritten. Browser addresses and app IDs are validated locally; arbitrary paths and shell commands are not native capabilities.

Local approval is required before changing audio or brightness settings, closing an app, or requesting lock/sleep/restart/shutdown. Declined approvals are reported as failures. Brightness returns an unsupported result when the monitor does not expose a compatible control. Audio endpoint IDs select the endpoint for an individual operation; ExperienceAI does not change Windows' system-wide default audio device. Spotify search and playback remain subject to Spotify sign-in, account, and session restrictions. Visual Autopilot remains separate and experimental; ordinary native commands do not capture screenshots.

## Desktop controls

The connection map shows a dashed route while offline and a solid route when the WebSocket connects. **PC access** lists Restricted commands and provides a local opt-in for Visual Autopilot. Enabling it requires confirmation and displays a persistent warning because screenshots may be sent to Gemini and desktop input is enabled. The Autopilot toolset is limited to on-demand compressed screenshots, visible-window/UI Automation inspection, an approved app list, and bounded mouse/keyboard/window actions; it has no shell or arbitrary process execution. For startup or target changes, an authorized task can focus an exact visible window before its initial screenshot; all further input requires a fresh observation of the selected foreground window. UI Automation activation is preferred for unique controls; screenshot coordinates are checked against the current window, observations are invalidated after actions, and repeated identical tool failures stop the task. Pointer motion alone lets a task continue. Physical clicks, scrolling and typing pause it until local resume. A click-through animated border marks an active task, turning amber during a pause and coral while approval is pending. Sensitive controls, form-submission actions, generic or unlabeled targets, and potentially destructive shortcuts require local approval, password fields are never typed into, and UAC is not bypassed. The active objective/progress and local approval prompt appear in the dashboard. **Emergency stop** is also available from the tray menu; it cancels the active task, disables Autopilot locally, and closes the WebSocket session.

**Foreground diagnostics** shows the raw foreground HWND, title, process, PID and class alongside the target and any hosted content. **Preview Calculator locally** automatically finds Windows Calculator and displays a one-time, in-memory image without connecting to Gemini. The preview is available when no task is active.

The Windows client binds a task to the verified window identity and rejects ambiguous titles. If Windows declines activation, the pending request waits up to 60 seconds for the target to become foreground. A new screenshot is required before continuing. Manual input takes priority over automatic recovery and requires **Resume task**. Interrupted input is never replayed automatically.

**Recent activity** shows the latest 200 events in local time, newest first. The full log is appended to `%LOCALAPPDATA%\ExperienceAI\activity.log`. The window displays any log-write failures.

Closing the window hides the app to the notification area. Use the tray icon's **Exit** menu item to stop the app.
