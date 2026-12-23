# ExperienceAI Go bridge

This VPS-ready bridge serves `GET /healthz`, an authenticated WebSocket at `/ws`, and authenticated HTTP command endpoints. The desktop initiates an outbound WSS connection; the bridge validates its bearer token and `X-Device-ID` UUID, then sends a `ping`. It keeps the connection open so an API request can be relayed to the connected desktop and its reply returned. The bridge writes connection, command, and AI request metrics to rotating JSON Lines logs.

Commands are restricted to the WPF app's existing allowlist: `ping`, `get_status`, and `launch_approved_app` for Notepad or Calculator only. There is no shell, arbitrary process execution, screen capture, or desktop-input control. The authenticated AI chat endpoint uses Google's Generative Language REST API and dispatches only these same allowlisted functions through the existing WebSocket command path. The voice endpoint remains deterministic and accepts only exact, already-transcribed phrases, including during AI provider outages.

## Configuration

Copy `.env.example` to `/etc/experienceai-bridge.env` on the VPS and generate two different secrets:

```sh
openssl rand -hex 32
openssl rand -hex 32
```

Use the first value for `BRIDGE_TOKEN` and enter it in the Windows app. Use the second value for `BRIDGE_API_TOKEN`; keep this server-side for your voice/AI API client. Configuration:

| Variable | Default | Description |
| --- | --- | --- |
| `BRIDGE_ADDR` | `127.0.0.1:8080` | HTTP listener; keep loopback when using a TLS reverse proxy |
| `BRIDGE_TOKEN` | required | Desktop WebSocket credential; at least 32 printable, non-space ASCII characters |
| `BRIDGE_API_TOKEN` | required | Separate HTTP API credential; same format, must differ from `BRIDGE_TOKEN` |
| `BRIDGE_LOG_DIR` | `./logs` | Directory for `bridge.jsonl` and rotated backups |
| `BRIDGE_LOG_MAX_BYTES` | `10485760` | Maximum active log size before rotation; at least 1024 |
| `BRIDGE_LOG_BACKUPS` | `5` | Number of retained rotated files, from 1 to 100 |
| `GOOGLE_AI_API_KEY` | unset | Google Generative Language API key; AI chat returns 503 when unset |
| `GOOGLE_AI_MODEL` | `gemini-3.1-flash-lite` | Primary model name |
| `GOOGLE_AI_FALLBACK_MODEL` | unset | Optional fallback; disabled by default and used only after primary 429/503 retries fail |
| `AI_REQUEST_TIMEOUT_SECONDS` | `35` | Overall chat/provider timeout, from 5 to 120 seconds |
| `AI_MAX_CONCURRENT_REQUESTS` | `2` | Concurrent AI requests, from 1 to 32 |
| `AI_HISTORY_TURNS` | `8` | Maximum retained turns per conversation, from 1 to 100 |
| `AI_SESSION_TTL_MINUTES` | `60` | Idle session expiration, from 1 to 1440 minutes |
| `AI_MAX_SESSIONS` | `64` | Maximum in-memory conversations, from 1 to 256 |
| `AI_RATE_LIMIT_PER_MINUTE` | `20` | Requests per minute per authenticated API token |
| `AI_MAX_TOOL_CALLS` | `3` | Maximum tool calls per chat request, from 1 to 10 |

Set `GOOGLE_AI_API_KEY` only in the protected service environment file; do not commit it. The bridge does not require the key to start, so existing HTTP commands and deterministic voice commands continue to work if AI is disabled. A configured fallback is an explicit operator choice. The actual model used is returned by chat and recorded in the request metrics.

AI sessions and request-idempotency results are held in memory only. They are bounded by the session, history, and cache limits and are isolated by API-token fingerprint, device UUID, and session ID. Each session retains up to 64 completed request results for one hour; once full, that session returns HTTP 429 until entries expire, so idempotency records are never silently evicted while still valid. Restarting the process clears them. A session ID and stable request ID are required. Reuse the same request ID when retrying the same request; a request ID reused with different content returns HTTP 409. This prevents a completed action from being dispatched again during client retries while the process remains running.

JSONL AI records contain latency, model, token counts, tool-call count, and action outcome names only. Chat message text, API keys, bearer tokens, tool arguments, and Gemini thought signatures are not logged. Gemini response parts are retained in the in-memory conversation so function call IDs and `thoughtSignature` values are preserved when sending function responses back to the model; they are never returned to the caller.

## API for AI and voice clients

The HTTP API requires `Authorization: Bearer $BRIDGE_API_TOKEN` and JSON content. It can only forward the allowlisted actions to an online device, waiting up to 15 seconds for the desktop reply:

```sh
curl -X POST https://your-domain.example/api/v1/devices/DEVICE-UUID/commands \
  -H "Authorization: Bearer $BRIDGE_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"command":"launch_approved_app","app":"notepad"}'
```

For voice integrations, send speech-to-text output to the transcript endpoint. Only these exact phrases (case-insensitive) are recognized: `ping`, `check connection`, `status`, `check status`, `open notepad`, and `open calculator`. Other text is rejected; it is never interpreted as a shell command.

```sh
curl -X POST https://your-domain.example/api/v1/devices/DEVICE-UUID/voice \
  -H "Authorization: Bearer $BRIDGE_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"text":"open notepad"}'
```

Configure the AI API/tool or voice service to call one of these endpoints with the target device UUID. Do not expose `BRIDGE_API_TOKEN` to a browser or untrusted client; put an authenticated application backend between those clients and this API.

## AI chat API

`POST /api/v1/chat` requires `Authorization: Bearer $BRIDGE_API_TOKEN` and JSON containing:

```json
{
  "message": "Open Notepad and tell me when it is ready.",
  "session_id": "chat-2026-01",
  "request_id": "req-unique-001",
  "device_id": "DEVICE-UUID"
}
```

`session_id` identifies a bounded in-memory conversation. `request_id` (or the `Idempotency-Key` header) must be stable across retries of the same request and unique for each new request in that session. `device_id` must be a UUID. Messages are limited to 8 KiB; the complete JSON request is limited to 16 KiB.

Example:

```sh
export BRIDGE_API_TOKEN='your-server-side-api-token'
curl --silent --show-error --fail-with-body \
  -X POST 'https://experienceai.amii.lol/api/v1/chat' \
  -H "Authorization: Bearer $BRIDGE_API_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "message": "Open Notepad and tell me when it is ready.",
    "session_id": "chat-2026-01",
    "request_id": "req-unique-001",
    "device_id": "DEVICE-UUID"
  }'
```

The JSON response includes `reply`, `actions`, `session_id`, `request_id`, actual `model`, `latency_ms`, and `token_usage`. Action outcomes are `executed`, `failed`, `unknown`, `not_executed`, `rejected`, or `deduplicated`. A tool action is reported as successful only when the Windows agent replies with `ok: true`. If delivery may have occurred but the reply is lost, the action is reported as `unknown` and is not automatically retried. The AI receives this actual result as a Gemini `functionResponse` before composing its final reply.

Only native `ping`, `get_status`, and `launch_approved_app` declarations are supplied. The bridge independently validates every function and argument against the same server-side command allowlist; Notepad and Calculator are the only launch targets. Arbitrary model output is never executed as code. General conversation does not require a connected device; if the model requests a tool while the device is offline, the model receives a not-executed result.

HTTP 401 indicates missing/invalid bridge authentication; 400 indicates invalid JSON, IDs, or message; 404 is used by existing device command routes; 409 indicates an idempotency conflict; 429 indicates rate limiting; 502 indicates invalid/provider failure; 503 indicates unavailable AI capacity/provider or an unconfigured AI key; 504 indicates a timeout. Provider 429/503 responses honor `Retry-After` and are retried once before an explicitly configured fallback is considered. Desktop actions are never automatically retried after an ambiguous execution result.

## VPS setup (Ubuntu/Debian example)

Install Go 1.22 or newer and a TLS reverse proxy such as Nginx. Build and install the server binary:

```sh
cd server
go test ./...
go vet ./...
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bridge .
sudo useradd --system --home /nonexistent --shell /usr/sbin/nologin experienceai
sudo install -d -o root -g root -m 0755 /opt/experienceai-bridge
sudo install -o root -g root -m 0755 bridge /opt/experienceai-bridge/bridge
sudo install -o root -g root -m 0644 experienceai-bridge.service /etc/systemd/system/experienceai-bridge.service
sudo install -o root -g root -m 0600 .env.example /etc/experienceai-bridge.env
sudoedit /etc/experienceai-bridge.env
```

Replace the example token before starting the service. Then enable and check it:

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now experienceai-bridge
sudo systemctl status experienceai-bridge
curl http://127.0.0.1:8080/healthz
```

Configure the existing TLS reverse proxy to forward `/ws` with WebSocket upgrade headers and `/healthz` to `127.0.0.1:8080`. For Nginx, the WebSocket location needs `proxy_http_version 1.1`, `proxy_set_header Upgrade $http_upgrade`, and `proxy_set_header Connection "upgrade"`; allow a long read timeout for the persistent connection. Do not expose port 8080 publicly. Permit inbound HTTPS (443) in the VPS firewall and retain valid TLS certificates.

On Windows, run `dotnet run --project .\ExperienceAI\ExperienceAI.csproj`, enter `wss://your-domain.example/ws` and `BRIDGE_TOKEN`, then select **Connect**. The app creates a stable per-user device ID under `%LOCALAPPDATA%\ExperienceAI\device-id` and sends it in the `X-Device-ID` header. Use that UUID in API paths. Confirm the UI activity shows `Command 'ping' completed: allowed` and the server's `bridge.jsonl` contains a `ping_reply` for that device.

## Local checks

```sh
go test ./...
go run .
```

The local listener is plain HTTP/WebSocket and bound to loopback by default. The Windows app intentionally only accepts `wss://`; use a trusted local TLS proxy/certificate for an interactive local desktop test.
