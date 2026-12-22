# ExperienceAI

Windows-only WPF starter for an outbound, authenticated `wss://` connection to a VPS. The agent runs in the current Windows user's session and has no inbound listener.

## Run

```powershell
dotnet run --project .\ExperienceAI\ExperienceAI.csproj
```

Enter the VPS WebSocket URL and bearer token, then select **Connect**. The token is sent in the WebSocket `Authorization` header, held in memory only, and cleared from the UI after connecting. The app rejects non-`wss://` endpoints.

## Restricted command protocol

The VPS sends a single JSON object per text WebSocket message:

```json
{"id":"request-1","command":"ping"}
```

Supported commands:

- `ping`
- `get_status`
- `launch_approved_app` with `"app":"notepad"` or `"app":"calculator"`

The reply is JSON with `id`, `ok`, and `message` fields. Unknown commands and apps are rejected. There is no shell, arbitrary process launch, file access, screenshot capture, or desktop input handler. Messages are limited to 64 KiB.

## Safety and planned extensions

The permission selector keeps **Restricted** active. **Full Access** is deliberately unavailable in this starter: there is no local authentication or unrestricted operation implementation, and remote messages cannot switch modes. The activity log is appended under `%LOCALAPPDATA%\\ExperienceAI\\activity.log`; logging failures are shown in the UI. **Emergency stop** aborts the WebSocket.

Screen sharing, AI-provider integration (including Gemini/Gemma), and agent-driven clicking are not implemented. If added later, they should be separate opt-in capabilities with local consent and visible capture/control state; they must not be exposed through the restricted command protocol.

Closing the window hides the app to the notification area. Use the tray icon's **Exit** menu item to stop the app.
