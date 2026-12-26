# ExperienceAI Real Windows Benchmark Results

- **Timestamp:** 2026-12-26 14:35:06 +05:30
- **Machine:** `AMI` (16 logical CPUs)
- **MiniLM INT8 ONNX:** Installed & Active
- **Qwen3-0.6B (`llama.cpp`):** Installed & Active

| Benchmark | Tier | Result | Latency | Details |
| --- | --- | --- | ---: | --- |
| L0 get_status (live hardware) | `L0` | **PASS** | 224 ms | CPU 13.5%, RAM 29.5 GB / 31.3 GB (94.3%), Battery 100% (full), C: 3.2 GB free, p |
| L0 window_action:list (live desktop) | `L0` | **PASS** | 38 ms | 13 visible windows listed. |
| L0 list_applications (installed) | `L0` | **PASS** | 25 ms | Supported installed applications listed. |
| L0 audio_control:get (live endpoint) | `L0` | **PASS** | 152 ms | Audio endpoint get completed. |
| MiniLM ONNX warmup + prototypes | `L0.5` | **PASS** | 216 ms | 384-dim INT8 |
| MiniLM fuzzy routing (10/12 hit) | `L0.5` | **PASS** | 8 ms | p50=7.6ms p95=151.0ms |
| Real Calculator: launch + 247*18 | `Real App` | **PASS** | 5880 ms | 247 * 18 = 4,446 |
| Real Notepad: launch + WorldState + UIA | `Real App` | **FAIL** | 6312 ms | open=False fg=ExperienceAI controls=19 (level0_regex) |
| Real Notepad: snap left + max + restore | `Real App` | **FAIL** | 2 ms | snap=False max=False restore=False |
| Real Notepad: type text + Ctrl+A + Backspace | `Real App` | **FAIL** | 1 ms | No visible window matched the requested application or title. |
| Real Explorer: open Downloads + WorldState | `Real App` | **PASS** | 3694 ms | tier=level0_regex reply=Windows accepted the File Explorer request open=14 |
| Qwen3 llama-server startup | `L1 Qwen3` | **PASS** | 947 ms | 127.0.0.1 loopback |
| Qwen3 JSON action planning | `L1 Qwen3` | **PASS** | 1701 ms | action=escalate cmd=- 43.5 tok/s (74 tok) |
| Escalation: browser goal -> Luna | `Escalation` | **PASS** | 13 ms | tier=luna payload=browser_task |
| DesktopWorldState persistence | `State` | **PASS** | 1 ms | 1990 bytes saved |
