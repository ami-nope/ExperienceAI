# ExperienceAI Phase 2.1 — Core Architecture

ExperienceAI Phase 2.1 consolidates desktop and browser execution behind one provider-neutral orchestration path without replacing the existing Go VPS bridge, C#/.NET WPF client, Siri endpoint, or EXPaiBr Chromium extension.

## 1. Unified Entry Points

All four user entry points call `bridge.routeRequest(deviceID, message)` ([unified_orchestrator.go](server/unified_orchestrator.go)):

- **Siri (`POST /siri`)** — [siri.go](server/siri.go)
- **Chat API (`POST /chat`)** — [chat.go](server/chat.go)
- **ExperienceAI Windows App (`app_task` WebSocket)** — [app_task.go](server/app_task.go)
- **Authenticated Tasks API (`POST /api/visual/tasks`)** — [visual.go](server/visual.go)

Level-0 deterministic commands (`launch_application`, `window_action`, `list_applications`, `calculator_action`, `audio_control`, `display_action`, `media_control`, `take_screenshot`, `open_folder`, `document_action`, `type_text`, safe `browser_dom_action` navigations) execute with **zero AI requests** across all entry points, including `runVisualTask()`.

## 2. Routing Levels vs Execution Methods

AI provider selection (Level 0–3) is decoupled from execution method:

| Level | Provider / Strategy | Purpose |
| --- | --- | --- |
| Level 0 | Native deterministic router | Unambiguous desktop, window, calculator, audio, media, screenshot, and direct site commands (0 AI calls). |
| Level 1 | Luna Decisions (`POST /decisions`) | Fast bounded choice between observed validated controls/candidates (0 reasoning output tokens). |
| Level 2 | Luna Responses / Gemini Flash Lite | General intent interpretation, semantic planning, multi-step research, unfamiliar workflows. |
| Level 3 | Terra escalation | Hard visual grounding or unresolved recovery where lower levels are insufficient. |

Available execution methods (`executionMethod`):
- `native_windows`
- `ui_automation`
- `browser_dom`
- `visual_pointer`
- `read_only_observe`
- `workflow_replay`

## 3. Typed Capability Registry

`defaultCapabilityRegistry()` ([unified_orchestrator.go](server/unified_orchestrator.go)) declares metadata for every allowed capability:
- `name`, `operation`, `supported_args`
- `backend` (`executionMethod`)
- `required_auth` (`device_token`, `browser_autopilot`, `local_visual_authorization`, `local_owner_approval`)
- `preconditions`, `expected_postconditions`
- `mutates_state`, `retry_allowed`, `timeout`, `cancellation_behavior`, `verification_method`

Unrestricted shell execution, arbitrary code execution, and credential extraction are excluded.

## 4. Shared Failure Recovery

Every execution result is classified into one of 11 `outcomeClass` states:
- `verified_success`
- `pre_dispatch_failure`
- `stale_observation`
- `missing_target`
- `ambiguous_target`
- `loading_unavailable`
- `postcondition_unsatisfied`
- `unknown_execution`
- `permission_failure`
- `cancelled`
- `budget_exhausted`

`canRecoverOutcome()` strictly blocks retrying `unknown_execution`, `permission_failure`, `cancelled`, and `budget_exhausted`. When deterministic media/browser steps fail with a recoverable outcome (for example, Netflix playback control discovery failing after profile and search succeeded), `runUnifiedBrowserAgent()` transitions to `recovering`, refreshes observation, preserves completed milestones, attempts bounded playback control recovery (using Decisions when ambiguous), and continues directly from current state without restarting navigation or search.

## 5. Shared Observation Envelope

`unifiedObservation` provides one representation for Windows UI Automation, visual frame diagnostics, and EXPaiBr DOM observations (`backend`, `app_name`, `window_title`, `foreground`, `tab_id`, `document_id`, `page_url`, `page_title`, `observation_id`, `captured_at`, `fresh`, `state_hash`, `delta_count`, `changed`, `loading`, `readiness_state`, `readiness_blocker`, `accessible_elements`, `semantic_controls`, `geometry`, `content`, `structured_items`). `IsStale()` rejects mismatched `observation_id` or `document_id` before any mutating action.

## 6. Lifecycle States & Result Delivery

Consistent task phases:
`queued` → `planning` → `observing` → `executing` → `verifying` → `recovering` → `waiting_for_user` → `completed` / `partially_completed` / `failed` / `cancelled`.

`MainWindow.xaml.cs` treats all active states (including `planning`, `observing`, `executing`, `verifying`, `recovering`, and `waiting_for_user`) as running in the in-app HUD. Terminal tasks produce `unifiedTaskResult` containing concise `siri_reply`, detailed `windows_reply`, `verified_results`, `incomplete_milestones`, `failure_reason`, `outcome`, and `unified_telemetry` alongside `completion_semantics` (`native_launch_confirmed`, `state_change_verified`, `read_only_verified`, `compound_verified`).

## 7. Execution Roadmap

### Agent intelligence

Before enabling continuous voice interaction, verify these execution requirements.

| Capability | Acceptance criteria |
| --- | --- |
| Working memory | Keep the objective, constraints, verified steps and pending work per task. Resume without repeating completed steps. |
| Parallel execution | Read two independent, authorized tabs concurrently. Keep results tied to each tab and serialize writes and focus changes. |
| Self-correction | If a step makes no progress, refresh the observation and try a different safe strategy. Never replay an action whose outcome is unknown. |
| Predictive context | While interpreting a command, prefetch relevant authorized tab metadata. Discard it if the tab or document changes. |
| Adaptive reasoning | Use zero model calls for deterministic commands. Use a costlier model only when cheaper methods fall short, respect existing budgets and log the reason. |
| Interruption handling | On a correction, pause new actions, reconcile any in-flight action and replan only the affected steps. Cancel stops the task. |
| Outcome verification | Check the requested result with a fresh, independent observation. For playback, confirm the requested title and advancing playhead. Report any unverified steps. |

### Continuous voice interaction

[live_session.go](server/live_session.go) defines the provider-neutral `liveSession`, `liveSessionConfig`, `liveTurnInput`, `liveTurnEvent`, `liveOverlayHint`, and `liveSessionHost` interfaces for future Gemini Live, continuous voice, streaming STT, interruptible TTS, on-demand/change-gated screen observations (`max_fps` ≤ 2), and Guide Mode overlays. All Live sessions reuse `defaultCapabilityRegistry()` and `bridge.routeRequest()`. Full Live streaming runtime is deferred to a future phase.

## 8. Preserved Budgets & Security Boundaries

Existing limits remain unchanged:
- `VISUAL_MAX_INPUT_TOKENS=40000`
- `VISUAL_MAX_TOTAL_TOKENS=50000`
- `VISUAL_MAX_MODEL_REQUESTS=25`
- `VISUAL_MAX_TOOL_CALLS=40`
- `VISUAL_AI_DAILY_BUDGET_INR=20`

Device authentication, Siri bearer auth, Browser Autopilot host permissions, Emergency Stop, cancellation propagation (`native_action_cancel`), local owner approvals for shutdown/restart, and prompt-injection guards are preserved intact.
