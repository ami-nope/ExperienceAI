using System.IO;
using System.Reflection;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;
using System.Text.RegularExpressions;

namespace ExperienceAI;

public sealed class InspectorStepRecord
{
    [JsonPropertyName("label")] public string Label { get; set; } = string.Empty;
    [JsonPropertyName("operation")] public string Operation { get; set; } = string.Empty;
    [JsonPropertyName("ok")] public bool Ok { get; set; }
    [JsonPropertyName("duration_ms")] public long DurationMs { get; set; }
    [JsonPropertyName("network_ms")] public long NetworkMs { get; set; }
    [JsonPropertyName("dom_ms")] public long DomMs { get; set; }
    [JsonPropertyName("page_wait_ms")] public long PageWaitMs { get; set; }
    [JsonPropertyName("verify_ms")] public long VerifyMs { get; set; }
    [JsonPropertyName("route_reason")] public string? RouteReason { get; set; }
    [JsonPropertyName("fallback_reason")] public string? FallbackReason { get; set; }
    [JsonPropertyName("expected_outcome")] public string? ExpectedOutcome { get; set; }
    [JsonPropertyName("observed_outcome")] public string? ObservedOutcome { get; set; }
    [JsonPropertyName("repeated")] public bool Repeated { get; set; }
    [JsonPropertyName("timestamp")] public DateTimeOffset Timestamp { get; set; }
}

public sealed class InspectorAICallRecord
{
    [JsonPropertyName("provider")] public string Provider { get; set; } = string.Empty;
    [JsonPropertyName("model")] public string Model { get; set; } = string.Empty;
    [JsonPropertyName("tier")] public string? Tier { get; set; }
    [JsonPropertyName("latency_ms")] public long LatencyMs { get; set; }
    [JsonPropertyName("prompt_tokens")] public int PromptTokens { get; set; }
    [JsonPropertyName("candidate_tokens")] public int CandidateTokens { get; set; }
    [JsonPropertyName("total_tokens")] public int TotalTokens { get; set; }
    [JsonPropertyName("estimated_cost_inr")] public double EstimatedCostInr { get; set; }
    [JsonPropertyName("input_summary")] public string? InputSummary { get; set; }
    [JsonPropertyName("output_summary")] public string? OutputSummary { get; set; }
    [JsonPropertyName("parse_outcome")] public string? ParseOutcome { get; set; }
    [JsonPropertyName("fallback_reason")] public string? FallbackReason { get; set; }
    [JsonPropertyName("wasted")] public bool Wasted { get; set; }
    [JsonPropertyName("timestamp")] public DateTimeOffset Timestamp { get; set; }
}

public sealed class InspectorTaskTrace
{
    [JsonPropertyName("task_id")] public string TaskId { get; set; } = string.Empty;
    [JsonPropertyName("device_id")] public string? DeviceId { get; set; }
    [JsonPropertyName("version")] public string Version { get; set; } = "local";
    [JsonPropertyName("objective")] public string Objective { get; set; } = string.Empty;
    [JsonPropertyName("status")] public string Status { get; set; } = "completed";
    [JsonPropertyName("routing_decision")] public string? RoutingDecision { get; set; }
    [JsonPropertyName("escalation_tier")] public string? EscalationTier { get; set; }
    [JsonPropertyName("execution_backend")] public string? ExecutionBackend { get; set; }
    [JsonPropertyName("fallback_reasons")] public List<string> FallbackReasons { get; set; } = [];
    [JsonPropertyName("started_at")] public DateTimeOffset StartedAt { get; set; }
    [JsonPropertyName("finished_at")] public DateTimeOffset FinishedAt { get; set; }
    [JsonPropertyName("duration_ms")] public long DurationMs { get; set; }
    [JsonPropertyName("total_network_ms")] public long TotalNetworkMs { get; set; }
    [JsonPropertyName("total_operation_ms")] public long TotalOperationMs { get; set; }
    [JsonPropertyName("total_ai_ms")] public long TotalAiMs { get; set; }
    [JsonPropertyName("total_ai_calls")] public int TotalAiCalls { get; set; }
    [JsonPropertyName("prompt_tokens")] public int PromptTokens { get; set; }
    [JsonPropertyName("candidate_tokens")] public int CandidateTokens { get; set; }
    [JsonPropertyName("total_tokens")] public int TotalTokens { get; set; }
    [JsonPropertyName("wasted_tokens")] public int WastedTokens { get; set; }
    [JsonPropertyName("estimated_cost_inr")] public double EstimatedCostInr { get; set; }
    [JsonPropertyName("repeated_actions")] public int RepeatedActions { get; set; }
    [JsonPropertyName("steps")] public List<InspectorStepRecord> Steps { get; set; } = [];
    [JsonPropertyName("ai_calls")] public List<InspectorAICallRecord> AiCalls { get; set; } = [];
    [JsonPropertyName("summary")] public string? Summary { get; set; }
}

internal sealed record VersionPerfSummary(
    string Version,
    int Tasks,
    double SuccessRatePct,
    double AvgDurationMs,
    double P50DurationMs,
    double AvgAiCalls,
    double AvgTokens,
    double WastedTokenPct,
    double RepeatedActionRate,
    double AvgCostInr);

internal sealed record VersionComparisonResult(
    VersionPerfSummary VersionA,
    VersionPerfSummary VersionB,
    double DeltaDurationMs,
    double DeltaTokens,
    double DeltaAiCalls,
    double DeltaSuccessRatePct,
    double DeltaCostInr);

internal sealed class AgentInspectorStore
{
    private const int MaxInMemory = 200;
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web) { WriteIndented = false };
    private static readonly Regex BearerRe = new(@"Bearer\s+[A-Za-z0-9._\-+/=]{8,}", RegexOptions.IgnoreCase | RegexOptions.Compiled);
    private static readonly Regex ApiKeyRe = new(@"\b(?:AIza[0-9A-Za-z\-_]{20,}|sk-[0-9A-Za-z\-_]{16,}|gh[pousr]_[0-9A-Za-z]{20,})\b", RegexOptions.Compiled);
    private static readonly Regex PasswordRe = new(@"(password|passcode|api[_-]?key|secret|token)\s*[:=]\s*[""']?[^\s""',;]{3,}[""']?", RegexOptions.IgnoreCase | RegexOptions.Compiled);
    private static readonly Regex EmailRe = new(@"[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}", RegexOptions.Compiled);
    private static readonly Regex HexTokenRe = new(@"\b[0-9a-fA-F]{32,}\b", RegexOptions.Compiled);
    private static readonly Regex CardRe = new(@"\b(?:\d[ -]?){13,19}\b", RegexOptions.Compiled);

    private readonly object _sync = new();
    private readonly string _baseDir;
    private readonly string _tracesPath;
    private readonly List<InspectorTaskTrace> _traces = [];
    internal string AppVersion { get; }

    internal AgentInspectorStore(string? baseDir = null)
    {
        _baseDir = baseDir ?? Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "ExperienceAI",
            "inspector");
        Directory.CreateDirectory(_baseDir);
        _tracesPath = Path.Combine(_baseDir, "traces.jsonl");
        AppVersion = DetectAppVersion();
        LoadHistory();
    }

    private static string DetectAppVersion()
    {
        var envVer = Environment.GetEnvironmentVariable("EXPERIENCEAI_VERSION");
        if (!string.IsNullOrWhiteSpace(envVer))
            return envVer.Trim()[..Math.Min(envVer.Trim().Length, 24)];
        var info = Assembly.GetExecutingAssembly().GetCustomAttribute<AssemblyInformationalVersionAttribute>()?.InformationalVersion;
        if (!string.IsNullOrWhiteSpace(info))
        {
            var plus = info.IndexOf('+');
            return plus > 0 && plus + 9 <= info.Length ? info[..(plus + 9)] : info;
        }
        return Assembly.GetExecutingAssembly().GetName().Version?.ToString() ?? "local";
    }

    internal static string Sanitize(string? text, int maxLen = 240)
    {
        if (string.IsNullOrWhiteSpace(text))
            return string.Empty;
        var s = text.Trim();
        s = BearerRe.Replace(s, "Bearer [redacted]");
        s = ApiKeyRe.Replace(s, "[redacted_key]");
        s = PasswordRe.Replace(s, "$1=[redacted]");
        s = EmailRe.Replace(s, "[email]");
        s = HexTokenRe.Replace(s, "[token]");
        s = CardRe.Replace(s, "[redacted_number]");
        s = Regex.Replace(s, @"\s+", " ");
        return maxLen > 0 && s.Length > maxLen ? s[..maxLen] : s;
    }

    internal static string StatusDot(string? status) => (status ?? "").ToLowerInvariant() switch
    {
        "completed" => "🟢",
        "partially_completed" or "running" => "🟡",
        _ => "🔴"
    };

    internal static string FormatCompactMeta(InspectorTaskTrace trace)
    {
        var dur = trace.DurationMs >= 1000 ? $"{trace.DurationMs / 1000.0:F1}s" : $"{trace.DurationMs}ms";
        return $"{dur} · {trace.TotalAiCalls} AI · {trace.TotalTokens} tok";
    }

    internal void RecordTrace(InspectorTaskTrace trace)
    {
        if (string.IsNullOrWhiteSpace(trace.TaskId))
            trace.TaskId = "trace-" + Guid.NewGuid().ToString("N")[..10];
        if (string.IsNullOrWhiteSpace(trace.Version))
            trace.Version = AppVersion;
        trace.Objective = Sanitize(trace.Objective, 240);
        trace.Summary = Sanitize(trace.Summary, 320);

        foreach (var s in trace.Steps)
        {
            s.Label = Sanitize(s.Label, 120);
            s.ExpectedOutcome = Sanitize(s.ExpectedOutcome, 120);
            s.ObservedOutcome = Sanitize(s.ObservedOutcome, 180);
            s.FallbackReason = Sanitize(s.FallbackReason, 80);
        }
        foreach (var c in trace.AiCalls)
        {
            c.InputSummary = Sanitize(c.InputSummary, 240);
            c.OutputSummary = Sanitize(c.OutputSummary, 240);
            c.FallbackReason = Sanitize(c.FallbackReason, 80);
        }

        lock (_sync)
        {
            _traces.RemoveAll(t => t.TaskId == trace.TaskId);
            _traces.Insert(0, trace);
            if (_traces.Count > MaxInMemory)
                _traces.RemoveRange(MaxInMemory, _traces.Count - MaxInMemory);
            try
            {
                File.AppendAllText(_tracesPath, JsonSerializer.Serialize(trace, JsonOptions) + Environment.NewLine);
            }
            catch
            {
            }
        }
    }

    internal IReadOnlyList<InspectorTaskTrace> ListTraces(int limit = 50)
    {
        lock (_sync)
            return _traces.Take(Math.Max(1, limit)).ToArray();
    }

    internal static string FormatTimelineSummary(InspectorTaskTrace t)
    {
        var sb = new StringBuilder();
        sb.AppendLine($"{StatusDot(t.Status)} {t.Objective}");
        sb.AppendLine($"   Duration       {(t.DurationMs >= 1000 ? $"{t.DurationMs / 1000.0:F2}s" : $"{t.DurationMs}ms")}  (net {t.TotalNetworkMs}ms · AI {t.TotalAiMs}ms)");
        sb.AppendLine($"   AI calls       {t.TotalAiCalls}   (tier: {t.EscalationTier ?? "-"} · backend: {t.ExecutionBackend ?? "-"})");
        sb.AppendLine($"   Tokens         {t.TotalTokens}  (in {t.PromptTokens} / out {t.CandidateTokens} / wasted {t.WastedTokens})  ·  ₹{t.EstimatedCostInr:F4}");
        sb.AppendLine($"   Version        {t.Version}  ·  Repeated ops: {t.RepeatedActions}");
        if (t.FallbackReasons.Count > 0)
            sb.AppendLine($"   Fallbacks      {string.Join(", ", t.FallbackReasons)}");

        if (t.Steps.Count > 0)
        {
            sb.AppendLine();
            foreach (var st in t.Steps)
            {
                var mark = st.Ok ? "✓" : "✗";
                var net = st.NetworkMs > 0 ? $" (net {st.NetworkMs}ms)" : "";
                var flags = new List<string>();
                if (st.Repeated) flags.Add("REPEATED");
                if (!string.IsNullOrEmpty(st.FallbackReason)) flags.Add("fallback:" + st.FallbackReason);
                var flagTxt = flags.Count > 0 ? $" [{string.Join(", ", flags)}]" : "";
                sb.AppendLine($"   {mark} {st.Label,-22} {st.DurationMs,5}ms{net}{flagTxt}");
                if (!string.IsNullOrEmpty(st.ExpectedOutcome) || !string.IsNullOrEmpty(st.ObservedOutcome))
                    sb.AppendLine($"       exp: {st.ExpectedOutcome ?? "—"}  |  obs: {st.ObservedOutcome ?? "—"}");
            }
        }

        if (t.AiCalls.Count > 0)
        {
            sb.AppendLine();
            sb.AppendLine("   AI Calls:");
            foreach (var c in t.AiCalls)
            {
                var wasted = c.Wasted ? " [WASTED]" : "";
                sb.AppendLine($"     • {c.Provider}/{c.Model}  {c.LatencyMs}ms  {c.TotalTokens} tok (₹{c.EstimatedCostInr:F4}){wasted}");
                if (!string.IsNullOrEmpty(c.InputSummary))
                    sb.AppendLine($"       in : {c.InputSummary}");
                if (!string.IsNullOrEmpty(c.OutputSummary))
                    sb.AppendLine($"       out: {c.OutputSummary}");
            }
        }
        return sb.ToString().TrimEnd();
    }

    internal static string ExportTraceToMarkdown(InspectorTaskTrace t)
    {
        var sb = new StringBuilder();
        sb.AppendLine("# ExperienceAI Agent Inspector Export");
        sb.AppendLine();
        sb.AppendLine(FormatTraceMarkdownSection(t));
        return sb.ToString();
    }

    internal static string ExportAllToMarkdown(IReadOnlyList<InspectorTaskTrace> traces, VersionComparisonResult? cmp = null)
    {
        var sb = new StringBuilder();
        sb.AppendLine("# ExperienceAI Agent Inspector Report");
        sb.AppendLine();
        sb.AppendLine($"Generated: {DateTimeOffset.Now:yyyy-MM-dd HH:mm:ss zzz}  |  Tasks: {traces.Count}");
        sb.AppendLine();
        if (cmp is not null)
        {
            sb.AppendLine(RenderComparisonMarkdown(cmp));
            sb.AppendLine();
        }
        foreach (var t in traces)
        {
            sb.AppendLine(FormatTraceMarkdownSection(t));
            sb.AppendLine("---");
            sb.AppendLine();
        }
        return sb.ToString();
    }

    private static string FormatTraceMarkdownSection(InspectorTaskTrace t)
    {
        var sb = new StringBuilder();
        sb.AppendLine($"## {StatusDot(t.Status)} {Sanitize(t.Objective, 240)}");
        sb.AppendLine();
        sb.AppendLine("```text");
        sb.AppendLine(FormatTimelineSummary(t));
        sb.AppendLine("```");
        sb.AppendLine();

        if (t.Steps.Count > 0)
        {
            sb.AppendLine("### Steps (Expected vs Observed)");
            sb.AppendLine();
            sb.AppendLine("| # | Step | OK | Latency | Net | Expected | Observed | Flags |");
            sb.AppendLine("|---:|---|---:|---:|---:|---|---|---|");
            for (var i = 0; i < t.Steps.Count; i++)
            {
                var s = t.Steps[i];
                var fl = new List<string>();
                if (s.Repeated) fl.Add("repeated");
                if (!string.IsNullOrEmpty(s.FallbackReason)) fl.Add("fallback:" + s.FallbackReason);
                if (!string.IsNullOrEmpty(s.RouteReason)) fl.Add(s.RouteReason);
                sb.AppendLine($"| {i + 1} | {Cell(s.Label)} | {(s.Ok ? "✓" : "✗")} | {s.DurationMs}ms | {s.NetworkMs}ms | {Cell(s.ExpectedOutcome)} | {Cell(s.ObservedOutcome)} | {Cell(string.Join(", ", fl))} |");
            }
            sb.AppendLine();
        }

        if (t.AiCalls.Count > 0)
        {
            sb.AppendLine("### AI Calls");
            sb.AppendLine();
            sb.AppendLine("| # | Provider / Model | Latency | Tokens (in/out/tot) | Cost | Wasted | Input | Output |");
            sb.AppendLine("|---:|---|---:|---|---:|---:|---|---|");
            for (var i = 0; i < t.AiCalls.Count; i++)
            {
                var c = t.AiCalls[i];
                sb.AppendLine($"| {i + 1} | {Cell(c.Provider + "/" + c.Model)} | {c.LatencyMs}ms | {c.PromptTokens}/{c.CandidateTokens}/{c.TotalTokens} | ₹{c.EstimatedCostInr:F4} | {(c.Wasted ? "YES" : "no")} | {Cell(c.InputSummary)} | {Cell(c.OutputSummary)} |");
            }
            sb.AppendLine();
        }
        return sb.ToString();
    }

    internal VersionComparisonResult CompareVersions(string? versionA = null, string? versionB = null)
    {
        List<InspectorTaskTrace> snapshot;
        lock (_sync)
            snapshot = _traces.ToList();

        var groups = snapshot
            .GroupBy(t => string.IsNullOrWhiteSpace(t.Version) ? "unknown" : t.Version, StringComparer.OrdinalIgnoreCase)
            .OrderBy(g => g.Min(x => x.StartedAt))
            .ToList();

        if (string.IsNullOrWhiteSpace(versionA) && string.IsNullOrWhiteSpace(versionB))
        {
            if (groups.Count >= 2)
            {
                versionA = groups[^2].Key;
                versionB = groups[^1].Key;
            }
            else if (groups.Count == 1)
            {
                versionA = groups[0].Key;
                versionB = groups[0].Key;
            }
            else
            {
                versionA = AppVersion;
                versionB = AppVersion;
            }
        }
        else if (string.IsNullOrWhiteSpace(versionB))
        {
            versionB = AppVersion;
        }

        var listA = snapshot.Where(t => string.Equals(t.Version, versionA, StringComparison.OrdinalIgnoreCase)).ToList();
        var listB = snapshot.Where(t => string.Equals(t.Version, versionB, StringComparison.OrdinalIgnoreCase)).ToList();

        var sumA = Summarize(versionA ?? AppVersion, listA);
        var sumB = Summarize(versionB ?? AppVersion, listB);
        return new VersionComparisonResult(
            sumA, sumB,
            Math.Round(sumB.AvgDurationMs - sumA.AvgDurationMs, 1),
            Math.Round(sumB.AvgTokens - sumA.AvgTokens, 1),
            Math.Round(sumB.AvgAiCalls - sumA.AvgAiCalls, 2),
            Math.Round(sumB.SuccessRatePct - sumA.SuccessRatePct, 1),
            Math.Round(sumB.AvgCostInr - sumA.AvgCostInr, 4));
    }

    internal static string RenderComparisonMarkdown(VersionComparisonResult cmp)
    {
        var sb = new StringBuilder();
        sb.AppendLine("## Version Performance Comparison");
        sb.AppendLine();
        sb.AppendLine($"| Metric | {Cell(cmp.VersionA.Version)} | {Cell(cmp.VersionB.Version)} | Delta (B − A) |");
        sb.AppendLine("|---|---:|---:|---:|");
        sb.AppendLine($"| Tasks | {cmp.VersionA.Tasks} | {cmp.VersionB.Tasks} | {cmp.VersionB.Tasks - cmp.VersionA.Tasks:+0;-0;0} |");
        sb.AppendLine($"| Success rate | {cmp.VersionA.SuccessRatePct:F1}% | {cmp.VersionB.SuccessRatePct:F1}% | {cmp.DeltaSuccessRatePct:+0.0;-0.0;0.0}% |");
        sb.AppendLine($"| Avg duration | {cmp.VersionA.AvgDurationMs:F0}ms | {cmp.VersionB.AvgDurationMs:F0}ms | {cmp.DeltaDurationMs:+0;-0;0}ms |");
        sb.AppendLine($"| P50 duration | {cmp.VersionA.P50DurationMs:F0}ms | {cmp.VersionB.P50DurationMs:F0}ms | {cmp.VersionB.P50DurationMs - cmp.VersionA.P50DurationMs:+0;-0;0}ms |");
        sb.AppendLine($"| Avg AI calls | {cmp.VersionA.AvgAiCalls:F2} | {cmp.VersionB.AvgAiCalls:F2} | {cmp.DeltaAiCalls:+0.00;-0.00;0.00} |");
        sb.AppendLine($"| Avg tokens | {cmp.VersionA.AvgTokens:F0} | {cmp.VersionB.AvgTokens:F0} | {cmp.DeltaTokens:+0;-0;0} |");
        sb.AppendLine($"| Wasted token % | {cmp.VersionA.WastedTokenPct:F1}% | {cmp.VersionB.WastedTokenPct:F1}% | {cmp.VersionB.WastedTokenPct - cmp.VersionA.WastedTokenPct:+0.0;-0.0;0.0}% |");
        sb.AppendLine($"| Repeated action % | {cmp.VersionA.RepeatedActionRate:F1}% | {cmp.VersionB.RepeatedActionRate:F1}% | {cmp.VersionB.RepeatedActionRate - cmp.VersionA.RepeatedActionRate:+0.0;-0.0;0.0}% |");
        sb.AppendLine($"| Avg cost | ₹{cmp.VersionA.AvgCostInr:F4} | ₹{cmp.VersionB.AvgCostInr:F4} | ₹{cmp.DeltaCostInr:+0.0000;-0.0000;0.0000} |");
        return sb.ToString();
    }

    internal string SaveExportFile(string content, string fileName, string? targetDir = null)
    {
        var dir = targetDir ?? Path.Combine(_baseDir, "exports");
        Directory.CreateDirectory(dir);
        var path = Path.Combine(dir, fileName);
        File.WriteAllText(path, content, Encoding.UTF8);
        return path;
    }

    internal string SaveBundle(string? targetDir = null)
    {
        var stamp = DateTime.Now.ToString("yyyyMMdd-HHmmss");
        var dir = targetDir ?? Path.Combine(_baseDir, "exports");
        Directory.CreateDirectory(dir);
        var traces = ListTraces(200);
        var cmp = CompareVersions();
        var mdPath = Path.Combine(dir, $"inspector-{stamp}.md");
        var txtPath = Path.Combine(dir, $"summary-{stamp}.txt");
        var jsonlPath = Path.Combine(dir, $"inspector-{stamp}.jsonl");

        File.WriteAllText(mdPath, ExportAllToMarkdown(traces, cmp), Encoding.UTF8);

        var txt = new StringBuilder();
        foreach (var t in traces)
        {
            txt.AppendLine(FormatTimelineSummary(t));
            txt.AppendLine(new string('-', 60));
        }
        File.WriteAllText(txtPath, txt.ToString(), Encoding.UTF8);

        var jsonl = new StringBuilder();
        foreach (var t in traces)
            jsonl.AppendLine(JsonSerializer.Serialize(t, JsonOptions));
        File.WriteAllText(jsonlPath, jsonl.ToString(), Encoding.UTF8);
        return mdPath;
    }

    private static VersionPerfSummary Summarize(string version, List<InspectorTaskTrace> traces)
    {
        if (traces.Count == 0)
            return new VersionPerfSummary(version, 0, 0, 0, 0, 0, 0, 0, 0, 0);
        var durations = traces.Select(t => t.DurationMs).OrderBy(x => x).ToList();
        var n = (double)traces.Count;
        var sumTok = traces.Sum(t => (long)t.TotalTokens);
        var sumWasted = traces.Sum(t => (long)t.WastedTokens);
        return new VersionPerfSummary(
            version,
            traces.Count,
            Math.Round(traces.Count(t => t.Status == "completed") / n * 100.0, 1),
            Math.Round(traces.Average(t => t.DurationMs), 1),
            durations[durations.Count / 2],
            Math.Round(traces.Average(t => t.TotalAiCalls), 2),
            Math.Round(traces.Average(t => t.TotalTokens), 1),
            sumTok > 0 ? Math.Round(sumWasted / (double)sumTok * 100.0, 1) : 0,
            Math.Round(traces.Count(t => t.RepeatedActions > 0) / n * 100.0, 1),
            Math.Round(traces.Average(t => t.EstimatedCostInr), 4));
    }

    private static string Cell(string? raw)
    {
        if (string.IsNullOrWhiteSpace(raw)) return "—";
        return raw.Replace("|", "\\|").Replace("\r", "").Replace("\n", " ");
    }

    private void LoadHistory()
    {
        try
        {
            if (!File.Exists(_tracesPath)) return;
            var lines = File.ReadAllLines(_tracesPath);
            for (var i = lines.Length - 1; i >= 0 && _traces.Count < MaxInMemory; i--)
            {
                var line = lines[i].Trim();
                if (line.Length == 0) continue;
                try
                {
                    var t = JsonSerializer.Deserialize<InspectorTaskTrace>(line, JsonOptions);
                    if (t is not null && !string.IsNullOrWhiteSpace(t.TaskId))
                        _traces.Add(t);
                }
                catch
                {
                }
            }
        }
        catch
        {
        }
    }
}
