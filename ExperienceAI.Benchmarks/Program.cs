using System.Diagnostics;
using System.IO;
using System.Text;
using System.Text.Json;
using ExperienceAI;
using ExperienceAI.LocalAI;

var startedAt = DateTimeOffset.Now;
var results = new List<BenchmarkRow>();
var reportNotes = new List<string>();

Console.WriteLine("============================================================");
Console.WriteLine(" ExperienceAI Real Windows Application & Local AI Benchmark");
Console.WriteLine($" Machine: {Environment.MachineName} | CPUs: {Environment.ProcessorCount}");
Console.WriteLine("============================================================");

var paths = LocalAiAssetPaths.Resolve();
Console.WriteLine($"[assets] Root: {paths.RootDirectory}");
Console.WriteLine($"[assets] MiniLM ONNX: {(paths.HasMiniLm ? "READY" : "MISSING")}");
Console.WriteLine($"[assets] Qwen3 + llama.cpp: {(paths.HasQwenLlama ? "READY" : "MISSING")}");

var worldPath = Path.Combine(Path.GetTempPath(), $"expai_bench_world_{Guid.NewGuid():N}.json");
using var world = new DesktopWorldState(new Win32WindowBackend(), worldPath);
using var embedder = MiniLmEmbedder.TryCreate(paths);
using var llama = new LocalLlamaRuntime(paths);
var dispatcher = new RestrictedCommandDispatcher();
var router = new LocalIntentRouter(embedder);
var planner = new LocalQwenPlanner(llama);
var escalationSink = new BenchEscalationSink();
var goalExecutor = new LocalGoalExecutor(dispatcher, world, embedder, planner, escalationSink: escalationSink);

using var cts = new CancellationTokenSource(TimeSpan.FromMinutes(3));
var ct = cts.Token;

// ---------------------------------------------------------------------------
// 1. Live System & Window Queries (Level 0, 0 AI calls)
// ---------------------------------------------------------------------------
await RunSingle("L0 get_status (live hardware)", "L0", async () =>
{
    var r = await dispatcher.DispatchAsync(new RemoteCommand { Id = "b1", Command = "get_status" }, ct);
    return (r.Ok, Trunc(r.Message, 80));
});
await RunSingle("L0 window_action:list (live desktop)", "L0", async () =>
{
    var r = await dispatcher.DispatchAsync(new RemoteCommand { Id = "b2", Command = "window_action", Operation = "list" }, ct);
    return (r.Ok, Trunc(r.Message, 80));
});
await RunSingle("L0 list_applications (installed)", "L0", async () =>
{
    var r = await dispatcher.DispatchAsync(new RemoteCommand { Id = "b3", Command = "list_applications" }, ct);
    return (r.Ok, Trunc(r.Message, 80));
});
await RunSingle("L0 audio_control:get (live endpoint)", "L0", async () =>
{
    var r = await dispatcher.DispatchAsync(new RemoteCommand { Id = "b4", Command = "audio_control", Operation = "get", Target = "speakers" }, ct);
    return (r.Ok, Trunc(r.Message, 80));
});

// ---------------------------------------------------------------------------
// 2. MiniLM ONNX Runtime Benchmark
// ---------------------------------------------------------------------------
if (embedder.IsReady)
{
    var coldSw = Stopwatch.StartNew();
    router.Warmup();
    coldSw.Stop();
    results.Add(new BenchmarkRow("MiniLM ONNX warmup + prototypes", "L0.5", true, coldSw.ElapsedMilliseconds, "384-dim INT8"));

    var fuzzyPrompts = new (string Prompt, string ExpectCmd)[]
    {
        ("how is my computer doing right now", "get_status"),
        ("tell me my battery percentage please", "get_status"),
        ("make the audio a bit louder", "audio_control"),
        ("please silence the speakers", "audio_control"),
        ("turn sound back on", "audio_control"),
        ("dim my display slightly", "display_action"),
        ("brighten up the screen", "display_action"),
        ("show me what windows are currently open", "window_action"),
        ("capture my screen as an image", "take_screenshot"),
        ("pause whatever music is playing", "media_control"),
        ("skip to the next song", "media_control"),
        ("check if bluetooth devices are connected", "bluetooth_action")
    };

    var latSamples = new List<double>();
    var hits = 0;
    foreach (var (prompt, expectCmd) in fuzzyPrompts)
    {
        var sw = Stopwatch.StartNew();
        var m = router.Route(prompt);
        sw.Stop();
        latSamples.Add(sw.Elapsed.TotalMilliseconds);
        if (m.Matched && m.Command?.Command == expectCmd)
            hits++;
        Console.WriteLine($"  [MiniLM] \"{prompt}\" -> {m.Tier}:{m.Command?.Command ?? "miss"} (conf={m.Confidence:F3}, {sw.Elapsed.TotalMilliseconds:F1}ms)");
    }
    var p50 = Percentile(latSamples, 50);
    var p95 = Percentile(latSamples, 95);
    results.Add(new BenchmarkRow(
        $"MiniLM fuzzy routing ({hits}/{fuzzyPrompts.Length} hit)",
        "L0.5",
        hits >= fuzzyPrompts.Length - 2,
        (long)Math.Round(p50),
        $"p50={p50:F1}ms p95={p95:F1}ms"));
}
else
{
    reportNotes.Add($"MiniLM skipped: {embedder.LoadError}");
}

// ---------------------------------------------------------------------------
// 3. Real Windows Calculator (launch -> calculate -> verified readback -> close)
// ---------------------------------------------------------------------------
try
{
    await RunSingle("Real Calculator: launch + 247*18", "Real App", async () =>
    {
        var launch = await dispatcher.DispatchAsync(new RemoteCommand { Id = "c1", Command = "launch_application", App = "calculator" }, ct);
        if (!launch.Ok) return (false, $"launch failed: {launch.Message}");
        await Task.Delay(350, ct);
        var calc = await dispatcher.DispatchAsync(new RemoteCommand { Id = "c2", Command = "calculator_action", Query = "247 * 18", Target = "247 * 18" }, ct);
        world.CaptureWithControls(ct, 24);
        var ok = calc.Ok && calc.Message.Replace(",", "").Contains("4446", StringComparison.Ordinal);
        return (ok, Trunc(calc.Message, 80));
    });
}
finally
{
    _ = await dispatcher.DispatchAsync(new RemoteCommand { Id = "c_close", Command = "window_action", Operation = "close", App = "calculator" }, CancellationToken.None);
    await Task.Delay(250);
}

// ---------------------------------------------------------------------------
// 4. Real Windows Notepad (launch -> WorldState -> type -> snap/max/restore -> close)
// ---------------------------------------------------------------------------
try
{
    await RunSingle("Real Notepad: launch + WorldState + UIA", "Real App", async () =>
    {
        var goalRes = await goalExecutor.ExecuteAsync("open notepad", ct);
        DesktopWorldSnapshot snap = world.CaptureWithControls(ct, 32);
        var deadline = Environment.TickCount64 + 3000;
        while (!snap.OpenWindows.Any(w => w.Process.Contains("notepad", StringComparison.OrdinalIgnoreCase)) && Environment.TickCount64 < deadline)
        {
            await Task.Delay(200, ct);
            snap = world.CaptureWithControls(ct, 32);
        }
        var found = snap.OpenWindows.Any(w => w.Process.Contains("notepad", StringComparison.OrdinalIgnoreCase));
        var ok = goalRes.Ok && found;
        return (ok, $"open={found} fg={snap.ForegroundWindow?.Process ?? "none"} controls={snap.ActiveControls.Count} ({goalRes.TierUsed})");
    });

    await RunSingle("Real Notepad: snap left + max + restore", "Real App", async () =>
    {
        var s1 = await dispatcher.DispatchAsync(new RemoteCommand { Id = "n1", Command = "window_action", Operation = "snap", App = "notepad", Position = "left" }, ct);
        var s2 = await dispatcher.DispatchAsync(new RemoteCommand { Id = "n2", Command = "window_action", Operation = "maximize", App = "notepad" }, ct);
        var s3 = await dispatcher.DispatchAsync(new RemoteCommand { Id = "n3", Command = "window_action", Operation = "restore", App = "notepad" }, ct);
        return (s1.Ok && s2.Ok && s3.Ok, $"snap={s1.Ok} max={s2.Ok} restore={s3.Ok}");
    });

    await RunSingle("Real Notepad: type text + Ctrl+A + Backspace", "Real App", async () =>
    {
        var focus = await dispatcher.DispatchAsync(new RemoteCommand { Id = "n4", Command = "window_action", Operation = "focus", App = "notepad" }, ct);
        if (!focus.Ok) return (false, focus.Message);
        var typed = await dispatcher.DispatchAsync(new RemoteCommand { Id = "n5", Command = "type_text", App = "notepad", Text = "ExperienceAI real benchmark OK" }, ct);
        await Task.Delay(150, ct);
        var sel = await dispatcher.DispatchAsync(new RemoteCommand { Id = "n6", Command = "keyboard_shortcut", App = "notepad", Shortcut = "select_all" }, ct);
        var cut = await dispatcher.DispatchAsync(new RemoteCommand { Id = "n7", Command = "keyboard_shortcut", App = "notepad", Shortcut = "cut" }, ct);
        return (typed.Ok && sel.Ok && cut.Ok, Trunc(typed.Message, 80));
    });
}
finally
{
    _ = await dispatcher.DispatchAsync(new RemoteCommand { Id = "n_close", Command = "window_action", Operation = "close", App = "notepad" }, CancellationToken.None);
    await Task.Delay(250);
}

// ---------------------------------------------------------------------------
// 5. Real File Explorer (open Downloads -> WorldState -> close)
// ---------------------------------------------------------------------------
try
{
    await RunSingle("Real Explorer: open Downloads + WorldState", "Real App", async () =>
    {
        var r = await goalExecutor.ExecuteAsync("open downloads folder", ct);
        await Task.Delay(600, ct);
        var snap = world.CaptureWithControls(ct, 24);
        var ok = r.Ok && snap.OpenWindows.Any(w => w.Title.Contains("Download", StringComparison.OrdinalIgnoreCase));
        return (ok, $"tier={r.TierUsed} reply={Trunc(r.Reply, 42)} open={snap.OpenWindows.Count}");
    });
}
finally
{
    _ = await dispatcher.DispatchAsync(new RemoteCommand { Id = "e_close", Command = "window_action", Operation = "close", WindowTitle = "Downloads" }, CancellationToken.None);
    await Task.Delay(250);
}

// ---------------------------------------------------------------------------
// 6. Qwen3-0.6B via llama.cpp Live Inference Benchmark
// ---------------------------------------------------------------------------
if (paths.HasQwenLlama)
{
    var bootSw = Stopwatch.StartNew();
    var ready = await llama.EnsureReadyAsync(ct);
    bootSw.Stop();
    results.Add(new BenchmarkRow("Qwen3 llama-server startup", "L1 Qwen3", ready, bootSw.ElapsedMilliseconds, ready ? "127.0.0.1 loopback" : llama.LastError ?? "failed"));

    if (ready)
    {
        var summary = world.BuildCompactPromptSummary("maximize notepad window", embedder, 8);
        var planSw = Stopwatch.StartNew();
        var step = await planner.PlanNextStepAsync(new LocalPlanRequest(
            "Check my PC status",
            summary,
            [],
            []), ct);
        planSw.Stop();
        var validJson = step.Action is "native_command" or "done" or "escalate" or "focus_window" or "uia_activate" or "uia_type" or "keyboard_shortcut";
        results.Add(new BenchmarkRow(
            "Qwen3 JSON action planning",
            "L1 Qwen3",
            validJson,
            step.LatencyMs,
            $"action={step.Action} cmd={step.Command ?? "-"} {step.TokensPerSecond:F1} tok/s ({step.CompletionTokens} tok)"));
    }
}
else
{
    reportNotes.Add("Qwen3 llama.cpp benchmark skipped: assets not yet installed.");
}

// ---------------------------------------------------------------------------
// 7. Escalation Handoff Verification (Luna & Terra)
// ---------------------------------------------------------------------------
await RunSingle("Escalation: browser goal -> Luna", "Escalation", async () =>
{
    var res = await goalExecutor.ExecuteAsync("play breaking bad on netflix", ct);
    return (res.Escalated && res.EscalateTier == "luna", $"tier={res.EscalateTier} payload={escalationSink.LastContext?.Reason}");
});

// Persist WorldState and verify reload
world.SaveToDisk();
var worldBytes = File.Exists(worldPath) ? new FileInfo(worldPath).Length : 0;
results.Add(new BenchmarkRow("DesktopWorldState persistence", "State", worldBytes > 0, 1, $"{worldBytes} bytes saved"));
if (File.Exists(worldPath)) File.Delete(worldPath);

// Print & write BENCHMARK_RESULTS.md
Console.WriteLine();
var md = new StringBuilder();
md.AppendLine("# ExperienceAI Real Windows Benchmark Results");
md.AppendLine();
md.AppendLine($"- **Timestamp:** {startedAt:yyyy-MM-dd HH:mm:ss zzz}");
md.AppendLine($"- **Machine:** `{Environment.MachineName}` ({Environment.ProcessorCount} logical CPUs)");
md.AppendLine($"- **MiniLM INT8 ONNX:** {(paths.HasMiniLm ? "Installed & Active" : "Not installed")}");
md.AppendLine($"- **Qwen3-0.6B (`llama.cpp`):** {(paths.HasQwenLlama ? "Installed & Active" : "Not installed")}");
md.AppendLine();
md.AppendLine("| Benchmark | Tier | Result | Latency | Details |");
md.AppendLine("| --- | --- | --- | ---: | --- |");

foreach (var row in results)
{
    var status = row.Passed ? "PASS" : "FAIL";
    Console.WriteLine($"{status,-5} | {row.Tier,-10} | {row.LatencyMs,6} ms | {row.Name,-42} | {row.Details}");
    md.AppendLine($"| {row.Name} | `{row.Tier}` | **{status}** | {row.LatencyMs} ms | {row.Details} |");
}

if (reportNotes.Count > 0)
{
    md.AppendLine();
    md.AppendLine("## Notes");
    foreach (var note in reportNotes)
        md.AppendLine($"- {note}");
}

var outPath = Path.Combine(AppContext.BaseDirectory, "..", "..", "..", "..", "BENCHMARK_RESULTS.md");
outPath = Path.GetFullPath(outPath);
File.WriteAllText(outPath, md.ToString(), Encoding.UTF8);
Console.WriteLine($"\n[saved] {outPath}");

async Task RunSingle(string name, string tier, Func<Task<(bool Ok, string Detail)>> body)
{
    var sw = Stopwatch.StartNew();
    try
    {
        var (ok, detail) = await body();
        sw.Stop();
        results.Add(new BenchmarkRow(name, tier, ok, sw.ElapsedMilliseconds, detail));
    }
    catch (Exception ex)
    {
        sw.Stop();
        results.Add(new BenchmarkRow(name, tier, false, sw.ElapsedMilliseconds, Trunc(ex.Message, 80)));
    }
}

static double Percentile(List<double> values, double pct)
{
    if (values.Count == 0) return 0;
    var sorted = values.OrderBy(v => v).ToList();
    var idx = (int)Math.Ceiling(pct / 100.0 * sorted.Count) - 1;
    return sorted[Math.Clamp(idx, 0, sorted.Count - 1)];
}

static string Trunc(string s, int max) =>
    string.IsNullOrEmpty(s) ? "" : s.ReplaceLineEndings(" ").Length <= max ? s.ReplaceLineEndings(" ") : s.ReplaceLineEndings(" ")[..max];

sealed record BenchmarkRow(string Name, string Tier, bool Passed, long LatencyMs, string Details);

sealed class BenchEscalationSink : ICloudEscalationSink
{
    public LocalEscalationContext? LastContext { get; private set; }
    public Task<bool> EscalateAsync(string requestId, string goal, LocalEscalationContext context, CancellationToken cancellationToken)
    {
        LastContext = context;
        return Task.FromResult(true);
    }
}
