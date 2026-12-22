# ExperienceAI

Windows-only WPF starter for an outbound, authenticated `wss://` connection to a VPS. The agent runs in the current Windows user's session and has no inbound listener.

## Run

```powershell
dotnet run --project .\ExperienceAI\ExperienceAI.csproj
```

Enter the VPS WebSocket URL (for example `wss://your-domain.example/ws`) and bearer token, then select **Connect**. The token is sent in the WebSocket `Authorization` header, held in memory only, and cleared from the UI after connecting. The app rejects non-`wss://` endpoints. A stable per-user device ID is created under `%LOCALAPPDATA%\ExperienceAI\device-id` and sent in the `X-Device-ID` header.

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

The Go bridge in [`server/`](server/README.md) authenticates the connection, sends a `ping` on connect, and exposes a separate-token HTTP API for the existing allowlisted actions. Voice integrations can submit recognized text to its restricted transcript endpoint; microphone capture and speech-to-text are provided by the caller. It also provides `/healthz` and bounded rotating JSONL logs, with no screen capture or full-access automation.

## Desktop controls

The connection map shows a dashed route while offline and a solid route when the WebSocket connects. **PC access** lists the commands available to the agent. **Emergency stop** cancels a pending connection or aborts an active session. Already launched apps stay open.

**Recent activity** shows the latest 200 events in local time, newest first. The full log is appended to `%LOCALAPPDATA%\ExperienceAI\activity.log`. The window displays any log-write failures.

Closing the window hides the app to the notification area. Use the tray icon's **Exit** menu item to stop the app.
