# ExperienceAI Go bridge

This VPS-ready bridge serves `GET /healthz`, an authenticated WebSocket at `/ws`, and authenticated HTTP command endpoints. The desktop initiates an outbound WSS connection; the bridge validates its bearer token and `X-Device-ID` UUID, then sends a `ping`. It keeps the connection open so an API request can be relayed to the connected desktop and its reply returned. The bridge writes connection and command results to rotating JSON Lines logs.

Commands are restricted to the WPF app's existing allowlist: `ping`, `get_status`, and `launch_approved_app` for Notepad or Calculator only. There is no shell, arbitrary process execution, screen capture, or desktop-input control. The generic API is provider-neutral; an AI API/orchestrator can call it with its own tool mapping. The voice endpoint accepts already-transcribed text, so microphone capture and speech-to-text remain with the voice/AI client.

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

JSONL records contain a UTC timestamp, event, device ID, and ping result. The bearer token is never logged.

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

## VPS setup (Ubuntu/Debian example)

Install Go 1.22 or newer and a TLS reverse proxy such as Nginx. Build and install the server binary:

```sh
cd server
go test ./...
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
