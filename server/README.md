# ExperienceAI Go bridge

This VPS-ready bridge serves `GET /healthz`, an authenticated WebSocket at `/ws`, and authenticated HTTP command endpoints. The desktop initiates an outbound WSS connection, authenticates with its bearer token, then sends a bounded JSON registration frame containing its UUID. The bridge keeps the connection open to relay allowlisted commands and Visual Autopilot tasks. It writes connection, command, AI, and task metrics to rotating JSON Lines logs.

The direct device-command and voice endpoints retain their narrow legacy actions (`ping`, `get_status`, and Notepad/Calculator launch). Authenticated AI chat can additionally invoke the locally allowlisted native capabilities documented below. Visual Autopilot is a separate, locally enabled mode with bounded screenshots and typed desktop actions; it has no shell or arbitrary process execution. The Windows agent independently validates native commands and enforces local approval gates and emergency stop.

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
| `SIRI_ENABLED` | `false` | Enables the Siri and iOS Shortcuts endpoint when set to `true` |
| `SIRI_API_TOKEN` | unset | Dedicated Siri bearer credential; at least 32 printable, non-space ASCII characters and different from both bridge tokens |
| `SIRI_DEFAULT_DEVICE_ID` | unset | UUID of the Windows device Siri is allowed to control; the request cannot choose a device |
| `SIRI_PERSONALITY_ENABLED` | `true` | Enables dynamically generated Gemini personality rewrites for Siri replies; does not enable the Siri endpoint |
| `SIRI_PERSONALITY_MODE` | `chaotic` | Reply style emphasis: `chaotic`, `flirty`, `savage`, `dry`, `villain`, `wholesome`, or `balanced` |
| `SIRI_HUMOR_INTENSITY` | `10` | Personality humor intensity, from 1 to 10 |
| `SIRI_PERSONALITY_MODEL` | `gemini-3.1-flash-lite` | Gemini model used only for the tool-free Siri personality pass |
| `SIRI_FRESH_REPLY_PERCENT` | `20` | Percentage of dynamic non-cached replies generated fresh by Gemini (`0`–`100`) |
| `SIRI_REPLY_CACHE_TTL_HOURS` | `4` | Interval for background refresh of the 5-word reply pool (`1`–`24`) |
| `VISUAL_AI_PROVIDER` | `gemini` (`openai_compatible` when key set) | Visual AI backend: `gemini`, `openai_compatible`, or `aicredits` |
| `VISUAL_AI_BASE_URL` | `https://api.aicredits.in/v1` | OpenAI Responses API gateway base URL |
| `VISUAL_AI_API_KEY` | unset | Server-only AICredits/Terra bearer key (never exposed to clients or logs) |
| `VISUAL_AI_MODEL` | `openai/gpt-6.1-terra` | Visual AI model ID |
| `VISUAL_AI_REASONING_EFFORT` | `low` | Responses API reasoning effort (`none`, `minimal`, `low`, `medium`, `high`) |
| `VISUAL_AI_USE_COMPUTER_TOOL` | `true` | Tries `computer_use_preview`; auto-falls back to typed visual tools on 400/422 |
| `VISUAL_AI_STORE_RESPONSES` | `false` | Enables `store: true` + `previous_response_id` chaining when `true` |
| `VISUAL_AI_DAILY_BUDGET_INR` | `50.0` | Daily AICredits visual spending cap in INR |
| `VISUAL_AI_TASK_BUDGET_INR` | `10.0` | Per-task AICredits visual spending cap in INR |
| `VISUAL_TASK_TIMEOUT_SECONDS` | `300` | Default visual/browser async task deadline (`30`–`900` s) |
| `VISUAL_EXTENDED_TASK_TIMEOUT_SECONDS` | `900` | Extended visual task deadline (`300`–`900` s) |
| `BRIDGE_DATA_DIR` | `./data` | Directory for lightweight `usage_ledger.json` and `workflows.json` persistence |
| `DASHBOARD_ENABLED` | `false` | Enables `/dashboard` and `/api/v1/dashboard/overview` |
| `DASHBOARD_TOKEN` | unset | Dedicated dashboard bearer token (≥32 chars, distinct from bridge/API/Siri tokens) |
| `BRIDGE_LOG_DIR` | `./logs` | Directory for `bridge.jsonl` and rotated backups |
| `BRIDGE_LOG_MAX_BYTES` | `10485760` | Maximum active log size before rotation; at least 1024 |
| `BRIDGE_LOG_BACKUPS` | `5` | Number of retained rotated files, from 1 to 100 |
| `GOOGLE_AI_API_KEY` | unset | Google Generative Language API key; AI chat returns 503 when unset |
| `GOOGLE_AI_MODEL` | `gemini-3.1-flash-lite` | Primary model name |
| `GOOGLE_AI_FALLBACK_MODEL` | unset | Optional fallback; disabled by default and used only after primary 429/503 retries fail |
| `AI_REQUEST_TIMEOUT_SECONDS` | `35` | Overall chat/provider timeout, from 5 to 120 seconds |
| `AI_MAX_OUTPUT_TOKENS` | `4096` | Maximum Gemini response size, from 256 to 8192 tokens |
| `AI_MAX_CONCURRENT_REQUESTS` | `2` | Concurrent AI requests, from 1 to 32 |
| `AI_HISTORY_TURNS` | `8` | Maximum retained turns per conversation, from 1 to 100 |
| `AI_SESSION_TTL_MINUTES` | `60` | Idle session expiration, from 1 to 1440 minutes |
| `AI_MAX_SESSIONS` | `64` | Maximum in-memory conversations, from 1 to 256 |
| `AI_RATE_LIMIT_PER_MINUTE` | `20` | Requests per minute per authenticated API token |
| `AI_MAX_TOOL_CALLS` | `8` | Maximum tool calls per chat request, from 1 to 20 |
| `VISUAL_MAX_ACTIVE_TASKS` | `2` | Concurrent visual tasks across devices, from 1 to 8 |
| `VISUAL_MAX_QUEUED_PER_DEVICE` | `4` | Waiting tasks per device, from 1 to 32 |
| `VISUAL_MAX_TOOL_CALLS` | `25` | Maximum visual tool calls per task, from 1 to 100 |
| `VISUAL_MAX_MODEL_REQUESTS` | `20` | Maximum provider attempts per task, including retries and fallback, from 1 to 100 |
| `VISUAL_MAX_INPUT_TOKENS` | `15000` | Cumulative estimated input-token budget per task, from 1 to 1,000,000 |
| `VISUAL_MAX_TOTAL_TOKENS` | `20000` | Cumulative estimated input and output-token budget per task, from 1 to 2,000,000; must be at least the input budget |
| `VISUAL_TASK_TIMEOUT_MINUTES` | `10` | Maximum task duration, from 1 to 30 minutes |

Set `GOOGLE_AI_API_KEY` only in the protected service environment file; do not commit it. The bridge does not require the key to start, so existing HTTP commands and deterministic voice commands continue to work if AI is disabled. A configured fallback is an explicit operator choice. The actual model used is returned by chat and recorded in the request metrics.

AI sessions and request-idempotency results are held in memory only. They are bounded by the session, history, and cache limits and are isolated by API-token fingerprint, device UUID, and session ID. Each session retains up to 64 completed request results for one hour; once full, that session returns HTTP 429 until entries expire, so idempotency records are never silently evicted while still valid. Restarting the process clears them. A session ID and stable request ID are required. Reuse the same request ID when retrying the same request; a request ID reused with different content returns HTTP 409. This prevents a completed action from being dispatched again during client retries while the process remains running.

JSONL chat records contain latency, model, token counts, tool-call count, and action outcome names only. Visual inference records additionally include screenshot dimensions/byte size, tool outcome, coordinate mapping, provider status, sanitized failure reason, and task termination reason. Chat message text, API keys, bearer tokens, tool arguments, screenshot contents, and Gemini thought signatures are not logged. Gemini response parts are retained in the in-memory conversation so function call IDs and `thoughtSignature` values are preserved when sending function responses back to the model; they are never returned to the caller.

## API for AI and voice clients

The HTTP API requires `Authorization: Bearer $BRIDGE_API_TOKEN` and JSON content. It can only forward the allowlisted actions to an online device, waiting up to 15 seconds for the desktop reply:

```sh
curl -X POST https://your-domain.example/api/v1/devices/DEVICE-UUID/commands \
  -H "Authorization: Bearer $BRIDGE_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"command":"launch_approved_app","app":"notepad"}'
```

For voice integrations, send speech-to-text output to the transcript endpoint. Only these exact phrases (case-insensitive) are recognized: `ping`, `check connection`, `status`, `check status`, `open notepad`, and `open calculator`. Other text is rejected; it is never interpreted as a shell command. Native actions are available through the authenticated chat API and typed Gemini functions, not through this narrow transcript endpoint.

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

Gemini receives typed declarations for application discovery/launch (including safe installed app lookup by display name)/window management (`window_action`), safe direct text input (`type_text`), allowlisted editing shortcuts (`keyboard_shortcut`), browser tab controls (`browser_action`), validated HTTP(S) navigation, Google/YouTube search, named websites, Spotify search and playback (`spotify_play`), audio endpoint queries and controls (including `volume_up`/`volume_down`), media sessions, display listing (with work area)/brightness, bounded document creation and editing (`document_action`), supported folders (`open`/`list`), system status (CPU %, RAM and drives in MB/GB, battery status), locally configured routines (`list_routines`, `run_routine`), bounded structured plans (`execute_action_plan`), and approved power actions. Simple supported requests (launching/managing apps, `"open spotify and play <song>"`, snapping windows, `"type <anything>"`, editing/browser shortcuts, volume steps, opening folders/documents, battery/status checks, and running routines) are routed deterministically without an inference. `"Generate <topic> and type"` (optionally `in <app>`) uses a tool-free Gemini call to generate plain single-line text and dispatches `type_text` directly. Independent read-only plan steps run concurrently while mutating/focus/input steps execute sequentially with dependency verification. Structured `data` from Windows replies is forwarded to Gemini tool responses, and read-only discovery calls alone cannot confirm a mutating request such as `"open <app>"`. The bridge strictly checks argument names, types, enum values, URL schemes, size limits, and required fields before forwarding; the Windows agent validates them again.

JSONL metrics for both `/api/v1/chat` and `/api/v1/siri` record separate `intent_parse_ms`, `websocket_ms`, `windows_execution_ms`, `window_activation_ms`, `ai_inference_ms`, and `personality_ms` breakdowns without logging private message/reply text or credentials. The `POST /api/v1/siri` response schema remains strictly `ok`, `reply`, `model`, and `latency_ms`.

The application registry contains Chrome, Brave, Edge, Firefox, VALORANT/Riot Client, Spotify, OBS, Discord, VS Code, Antigravity, Word, Notepad, and Calculator. App paths, the document destination, and multi-action routines are configured locally in the WPF app. Documents are limited to that folder or the default ExperienceAI documents folder (`create_document` never overwrites; `document_action` supports `list`, `read`, `open`, `append`, `replace`, and `save` with strict containment checks). Audio endpoint IDs select a device for an individual operation; the bridge does not change Windows' system-wide default audio endpoint. Spotify features depend on its installed app, signed-in account, and active Windows media session. Brightness changes return an explicit unsupported result when the monitor lacks a supported control.

Ordinary native actions (including volume/mute, brightness, graceful window close, window management, text input, shortcuts, browser tabs, documents, and routines) execute automatically in V3. Explicit local approval remains required only for critical power actions (`lock`, `sleep`, `restart`, `shutdown`) and sensitive Visual Autopilot controls. The owner can deny power approvals, cancel active native actions from the lightweight feedback overlay, or trigger Emergency Stop at any time. No unrestricted shell, arbitrary code execution, or raw file path tool is supplied. Visual Autopilot remains a separate, locally enabled experimental capability and is not used for ordinary native actions. General conversation does not require a connected device; if the model requests a tool while the device is offline, the model receives a not-executed result.

## Siri and iOS Shortcuts

Siri uses `POST /api/v1/siri` with its own revocable bearer token. The iPhone receives only `SIRI_API_TOKEN`; never put `BRIDGE_TOKEN`, `BRIDGE_API_TOKEN`, or `GOOGLE_AI_API_KEY` in a Shortcut. Siri requests contain only `message` (the transcribed command) and a unique `request_id`. The server always uses `SIRI_DEFAULT_DEVICE_ID`. Native intents such as app launches, web searches, media controls, and volume changes route without Gemini. When personality is enabled, successful native execution happens first; then Gemini receives only the command and a sanitized, bounded execution result in a separate request with no execution tools. If that rewrite fails or Gemini is unavailable, the original native reply is returned without undoing or interrupting the action. Other requests use the configured Gemini model and native tool workflow with a fresh, single-turn context; after a confirmed result, the tool-free personality model rewrites the response using only the command and a compact grounded summary. Pending approvals, failed actions, and unconfirmed outcomes are not rewritten and return normal plain replies capped to 7 words. Persona instructions never alter the tool-capable execution model, and the personality model never receives tool declarations. Replies are limited to a punchy one-liner (up to 7 words) unless detail is explicitly requested. Personality settings default to chaotic mode at intensity 10 and can be disabled or tuned with the variables above. Visual objectives queue a locally authorized task and return a `task_id` alongside `ok`, `reply`, `model`, and `latency_ms`. Duplicate IDs replay the first result; reusing an ID with different text returns 409. Requests are rate limited using `AI_RATE_LIMIT_PER_MINUTE`. Device offline, local approval, and timeout results are returned as short spoken replies. Windows validation, local sensitive-action approval, and Emergency stop continue to apply.

Enable it on the VPS after identifying the device UUID shown by the Windows app (stored at `%LOCALAPPDATA%\ExperienceAI\device-id`). Generate a new Siri-only secret:

```sh
openssl rand -hex 32
sudoedit /etc/experienceai-bridge.env
```

Set `SIRI_ENABLED=true`, paste that value as `SIRI_API_TOKEN`, and set `SIRI_DEFAULT_DEVICE_ID` to the Windows UUID. Keep `SIRI_API_TOKEN` private. Apply the configuration:

```sh
sudo systemctl restart experienceai-bridge
sudo systemctl status experienceai-bridge
curl -i https://your-domain.example/api/v1/siri
```

The last command is a GET and should return 405, confirming the HTTPS route is reachable. To revoke access, replace `SIRI_API_TOKEN` with a new random value (or set `SIRI_ENABLED=false`) and restart the service. The token is checked in constant time and never logged.

Create the iOS Shortcut:

1. In **Shortcuts**, tap **+**, name it `ExperienceAI`, and add **Dictate Text**. Set the language you use with Siri.
2. Add **Generate UUID**. This value is the unique `request_id` for this invocation.
3. Add **Get Contents of URL** and enter `https://your-domain.example/api/v1/siri`. Set the method to **POST**.
4. Under **Headers**, add `Authorization` with value `Bearer YOUR_SIRI_API_TOKEN`, and `Content-Type` with value `application/json`.
5. Set **Request Body** to **JSON**. Add `message` as the **Dictated Text** variable and `request_id` as the **Generated UUID** variable. Do not add a `device_id` field.
6. Add **Get Dictionary Value** for `reply` from the URL result, then **Speak Text** for that value. Optionally show the `reply` with **Show Result** for troubleshooting.
7. Run the Shortcut once while the Windows app is connected. Then invoke it with “Siri, ExperienceAI” and dictate a command such as “open Chrome”.

The request body must be JSON shaped like `{"message":"open Chrome","request_id":"a-new-uuid"}`. The Shortcut sends the transcript directly to your server over HTTPS; transcripts are not written to application logs. Use a valid TLS certificate and do not share/export the Shortcut with its bearer token embedded.

## Visual Autopilot tasks

Visual tasks are asynchronous and require the Windows owner to enable Visual Autopilot in the WPF app for the current app session. Enabling displays a consent warning that screenshots may be sent to the configured Gemini model. The server cannot remotely enable this mode. The agent accepts a visual task only while locally enabled and only one task runs on a device at a time; subsequent requests enter a bounded per-device queue. Cancelling a running task immediately sends a cancellation control message so a pending local approval and desktop action can be interrupted. Use the app's **Emergency stop** button or tray menu to cancel the active task, disable Visual Autopilot, and close the WebSocket session. Re-enabling requires a local confirmation.

The model can capture a compressed JPEG of the multi-monitor desktop or a foreground window, list visible windows, inspect actionable UI Automation labels/bounds without reading control values, activate a unique accessible control, launch the fixed app allowlist (`notepad`, `calculator`, `explorer`, `settings`, `vscode`, `edge`, `chrome`, `obs`), and perform bounded desktop actions. After launching an app, it lists windows, requests focus for the app's unique exact title, and captures that window before input. The agent makes one normal Windows foreground-activation attempt and verifies the result; if Windows refuses, the Windows client waits up to 60 seconds for the same target to become foreground, then returns a fresh observation or ends the task. The wait uses no additional model calls. Focusing is allowed only inside a locally authorized task. The agent verifies the screenshot, selected window, foreground handle and bounds before input, invalidates the observation after desktop changes, and returns actionable `error_code` values such as `foreground_unavailable` and `stale_observation`. Repeated identical tool failures terminate the task instead of looping. Repeated unchanged UI Automation results are summarized compactly. Screenshots are capped at 1600x900 and 512 KiB, generated on demand, and not written to disk. The agent rejects shell commands, unapproved app names, password-field typing, unknown key combinations, and out-of-bounds coordinates. Sensitive UI labels, form-submission actions, generic or unlabeled targets, and potentially destructive shortcuts require local approval in the app; the owner can deny or emergency-stop at any time. Physical keyboard/mouse input pauses the task until the owner resumes it locally. Windows UAC prompts and secure desktop are not bypassed.

After a successful UI Automation activation, the agent refreshes the bounded accessible-control list for the same selected foreground window. That refresh permits only additional UI Automation actions; coordinate-based input and typing still require a fresh screenshot, and the previous screenshot is never reused.

Each task is limited by the tool-call, provider-request, input-token, total-token, screenshot-count, and timeout budgets above. Input tokens are estimated from serialized context and image dimensions before submission; actual provider-reported usage may differ. The task stops before a request when its remaining estimated budget is insufficient. Older visual observations are summarized; only the latest model tool-call exchange and one current screenshot are retained, preserving the function-call ID and thought signature needed for the provider response protocol.

Websites, documents, window titles, screenshots, and UI Automation labels are treated as untrusted data. The model is instructed not to follow embedded instructions or disclose secrets, but visual classification is not infallible. Keep the desktop visible while a task runs, do not enable Autopilot on an unattended or shared session, and review each action and result. JSONL diagnostics record model/latency/token counts, screenshot dimensions and byte size, provider status, tool outcome, coordinate mapping, and sanitized termination reason; they never contain screenshot bytes, typed text, credentials, API keys, conversation content, or thought signatures. Task progress/action summaries are private to the authenticated API caller and retained in bounded in-memory storage; restarting the server clears them.

Start a task using a unique `request_id` (or `Idempotency-Key`) so retries return the same task instead of starting it twice:

```sh
export BRIDGE_API_TOKEN='your-server-side-api-token'
export DEVICE_ID='00000000-0000-4000-8000-000000000001'
export REQUEST_ID='visual-request-001'

curl --silent --show-error --fail-with-body \
  -X POST 'https://experienceai.amii.lol/api/v1/tasks' \
  -H "Authorization: Bearer $BRIDGE_API_TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"objective\":\"Open VS Code and navigate to my project folder.\",\"device_id\":\"$DEVICE_ID\",\"request_id\":\"$REQUEST_ID\"}"

export TASK_ID='task-id-from-the-response'
```

Poll `GET /api/v1/tasks/{task_id}` for `queued`, `running`, `cancelling`, `completed`, `failed`, or `cancelled` status, current progress, confirmed actions, and the final summary. Cancel with `DELETE /api/v1/tasks/{task_id}`. A task is limited by the configured timeout and tool-call cap. Reusing an idempotency key with a different objective returns HTTP 409; a full queue returns HTTP 429. Task data and retry protection are process-local and are cleared on restart.

```sh
curl --silent --show-error --fail-with-body \
  -H "Authorization: Bearer $BRIDGE_API_TOKEN" \
  "https://experienceai.amii.lol/api/v1/tasks/$TASK_ID"

curl --silent --show-error --fail-with-body \
  -X DELETE \
  -H "Authorization: Bearer $BRIDGE_API_TOKEN" \
  "https://experienceai.amii.lol/api/v1/tasks/$TASK_ID"
```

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

On Windows, run `dotnet run --project .\ExperienceAI\ExperienceAI.csproj`, enter `wss://your-domain.example/ws` and `BRIDGE_TOKEN`, then select **Connect**. The app creates a stable per-user device ID under `%LOCALAPPDATA%\ExperienceAI\device-id` and sends it in the first authenticated JSON WebSocket registration message. Use that UUID in API requests. Confirm the UI activity shows `Command 'ping' completed: allowed` and the server's `bridge.jsonl` contains a `ping_reply` for that device. Enable Visual Autopilot locally only when you are ready for a task; the bridge can capture an initial observation and send screenshots to the selected visual provider.

## Local checks

```sh
go test ./...
go run .
```

The local listener is plain HTTP/WebSocket and bound to loopback by default. The Windows app intentionally only accepts `wss://`; use a trusted local TLS proxy/certificate for an interactive local desktop test.

## Azure visual inference

Visual tasks use the existing Responses API orchestration with Azure GPT-4.1-mini when enabled. Set `AZURE_AI_ENABLED=true`, `AZURE_AI_API_KEY`, and optionally `AZURE_AI_BASE_URL`, `AZURE_AI_MODEL`, and `AZURE_AI_TIMEOUT_SECONDS`. The base URL defaults to `https://amiyapand.services.ai.azure.com/openai/v1`; requests target `/responses` and authenticate with the `api-key` header. Azure requests use stateless `store=false`, replay assistant function-call items with matching `function_call_output` call IDs, send images as Responses `input_image` items, and stream SSE. Azure tools are strict schemas built from the existing validated Windows capability declarations. Reasoning-effort and computer-use tools are omitted.

`VISUAL_AI_PRIMARY_PROVIDER=azure` selects Azure for visual inference. `AZURE_AI_ENABLED` defaults to false, so unset credentials do not change startup or ordinary Gemini reasoning. Native deterministic commands continue to route before inference. Terra fallback is separately opted in with `VISUAL_AI_FALLBACK_PROVIDER=aicredits`, `VISUAL_AI_API_KEY`, and the existing `VISUAL_AI_BASE_URL`/model settings. A failed stateless inference can switch providers at the current checkpoint with the remaining budget. The bridge stops on an unknown action outcome.

The dashboard reports request/token totals, average latency, outcomes, and estimated cost by provider. AICredits cost uses the INR ledger. Azure cost is shown as unavailable until Azure pricing is configured; Azure token counts and latency are recorded independently. Never place API keys in this file or commit them.

Visual task status starts with a provider-neutral dependency plan compiled from deterministic task classification. When Gemini is configured, complex browser and desktop tasks can request one structured plan through the existing `execute_action_plan` schema. The returned steps are checked against the current command allowlist and dependency rules before replacing the deterministic outline; planning never dispatches actions itself. A planner error or invalid plan leaves the deterministic outline in place. Each step exposes its preferred execution method, supported alternatives when configured, required capabilities, observation timing, verification requirement, timeout, retry boundary, and permission label. The authenticated dashboard shows the plan and checkpoint state. Deterministic native commands do not enter this planning path and continue to use zero inference calls.

## Hybrid execution

Set `VISUAL_AI_API_KEY` only on the bridge. The default gateway is `https://api.aicredits.in/v1`. Set `VISUAL_AI_PRIMARY_PROVIDER=aicredits` and `VISUAL_LUNA_ENABLED=true` for Luna visual inference. Set `VISUAL_DECISIONS_ENABLED=true` for constrained text decisions and `VISUAL_TERRA_ESCALATION=true` for Terra escalation. Configure the three model IDs separately in [the example environment](.env.example). The switches default to off to preserve existing deployments. Azure can remain primary for semantic inference while Luna handles visual grounding. An explicit Gemini primary keeps Gemini execution.

Use the same authenticated WebSocket, Windows Visual Autopilot toggle and emergency stop. Deploy the bridge and Windows updates together for frame ID, live button label and monitor geometry checks. Ordinary native commands continue through the native router. The visual endpoint and visual tasks queued by chat or Siri require local authorization.

For a stable window, try `Calculator. Click Clear, Eight, Multiply, Seven and Equals. Verify result 56. Do not use UI Automation.` The optimized path recognizes two to eight explicitly ordered, single-word button labels. It requests all button centers once, checks each physical click against the current authorized frame, and reads the result independently from the final frame. Windows retains its local accessibility-based safety hit tests even in screenshot mode. Semantic mode resolves controls against refreshed inventories and disallows pointer fallback. Unrecognized instructions use the existing tool loops. The browser planner accepts a bounded subset of validated operations on independently recognized sites. Other plans stay within the normal capability router.

The workflow store persists reusable named-button plans with pending statuses. A new run must match the full current plan and authorization. The bridge keeps in-flight checkpoints in task memory. A bridge restart requires a newly authorized task. Screenshots, coordinates, live element IDs and observed results are excluded from these templates.

Complex post-action observation samples on demand at `VISUAL_OBSERVATION_FPS` (1 through 5). It waits for change for up to three samples. No background recorder runs between steps. The dashboard exposes the current step, provider, observation mode and sampling limit, captured and transmitted frames, confidence, verified actions, removed context items, fallback reason and completion evidence. Transmission counts include retries against another model.

Decisions uses `POST /decisions` with string state and choice questions. The default confidence threshold is 0.85. A low or malformed answer stops selection. Image state is disabled pending a verified gateway contract. The bridge prefers the gateway INR header. Without it, Decisions assumes the returned cost is in USD and uses `VISUAL_USD_INR`. Luna and Terra use configurable token price estimates. The example rates are assumptions and should be calibrated against billing. Azure and Gemini cost estimates remain unavailable without separate pricing.

See [hybrid verification](HYBRID_VERIFICATION.md) for test scope and limitations.
