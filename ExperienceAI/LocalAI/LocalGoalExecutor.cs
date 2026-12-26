using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Windows.Automation;

namespace ExperienceAI.LocalAI;

internal sealed record LocalGoalResult(
    bool Ok,
    bool CompletedLocally,
    bool Escalated,
    string? EscalateTier,
    string TierUsed, // "level0_regex" | "level0_5_minilm" | "level1_qwen3" | "escalated_luna" | "escalated_terra"
    string Reply,
    IReadOnlyList<string> Steps,
    long TotalMs,
    long EmbedMs,
    long LlmMs,
    long ExecutionMs,
    int RecoveryCount);

internal sealed class LocalGoalExecutor
{
    private const int MaxLocalSteps = 6;
    private const double MinPlannerConfidence = 0.55;

    private readonly RestrictedCommandDispatcher _dispatcher;
    private readonly DesktopWorldState _worldState;
    private readonly ITextEmbedder _embedder;
    private readonly LocalIntentRouter _router;
    private readonly ILocalActionPlanner _planner;
    private readonly IAgentCursorPresenter _cursor;
    private readonly ICloudEscalationSink? _escalationSink;
    private readonly Action<NativeActionStatus>? _hudStatus;
    private readonly MemoryStore _memory;

    internal LocalGoalExecutor(
        RestrictedCommandDispatcher dispatcher,
        DesktopWorldState worldState,
        ITextEmbedder embedder,
        ILocalActionPlanner planner,
        IAgentCursorPresenter? cursor = null,
        ICloudEscalationSink? escalationSink = null,
        Action<NativeActionStatus>? hudStatus = null,
        MemoryStore? memory = null)
    {
        _dispatcher = dispatcher;
        _worldState = worldState;
        _embedder = embedder;
        _router = new LocalIntentRouter(embedder);
        _planner = planner;
        _cursor = cursor ?? NullAgentCursorPresenter.Instance;
        _escalationSink = escalationSink;
        _hudStatus = hudStatus;
        _memory = memory ?? new MemoryStore();
    }

    internal async Task<LocalGoalResult> ExecuteAsync(string goal, CancellationToken cancellationToken)
    {
        var totalSw = Stopwatch.StartNew();
        long embedMs = 0, llmMs = 0, execMs = 0;
        var recoveries = 0;
        var completed = new List<string>();
        var failed = new List<string>();

        _hudStatus?.Invoke(new NativeActionStatus(true, "ExperienceAI", goal));
        try
        {
            var awareness = _worldState.GetCachedAwarenessSnapshot();
            _memory.UpdateWorking(
                currentObjective: goal,
                activeApp: awareness.ActiveApp,
                activeWindowTitle: awareness.ActiveWindowTitle,
                activeTabUrl: awareness.Browser?.PageUrl ?? string.Empty,
                semanticStateVersion: awareness.Browser?.SemanticStateVersion ?? string.Empty,
                navigationGeneration: awareness.Browser?.NavigationGeneration ?? 0,
                hoveredControl: awareness.Browser?.HoveredName is { Length: > 0 } bh ? bh : awareness.HoveredControl,
                selectedText: awareness.Browser?.SelectedText is { Length: > 0 } bs ? bs : awareness.SelectedText);

            // L0 Preference memory save/recall (< 5 ms, 0 AI calls)
            if (LocalIntentRouter.TryParseSetPreference(goal, out var prefKey, out var prefVal))
            {
                _memory.SetPreference(prefKey, prefVal);
                return new LocalGoalResult(true, true, false, null, "L0_preference",
                    $"Saved preferred {prefKey}: {prefVal}", [$"set_pref({prefKey})"],
                    totalSw.ElapsedMilliseconds, 0, 0, 0, 0);
            }
            if (LocalIntentRouter.TryParseGetPreference(goal, out var lookupKey))
            {
                var found = _memory.GetPreference(lookupKey);
                var msg = found is not null
                    ? $"Your preferred {lookupKey} is {found}."
                    : $"No saved preference for {lookupKey} yet.";
                return new LocalGoalResult(true, true, false, null, "L0_preference",
                    msg, [$"get_pref({lookupKey})"],
                    totalSw.ElapsedMilliseconds, 0, 0, 0, 0);
            }

            // L0 Session memory repeat ("do that again" / "repeat that", 0 AI calls, skips destructive commands)
            if (LocalIntentRouter.TryParseRepeatIntent(goal))
            {
                var last = _memory.GetLastRepeatableAction();
                if (last is not null)
                {
                    var replayCmd = new RemoteCommand
                    {
                        Id = "local-repeat-" + Guid.NewGuid().ToString("N")[..8],
                        Command = last.Command.Command,
                        Operation = last.Command.Operation,
                        App = last.Command.App,
                        Target = last.Command.Target,
                        Url = last.Command.Url,
                        Query = last.Command.Query,
                        Value = last.Command.Value,
                        DisplayIndex = last.Command.DisplayIndex,
                        Folder = last.Command.Folder,
                        Position = last.Command.Position,
                        Text = last.Command.Text
                    };
                    var stepSw = Stopwatch.StartNew();
                    var rep = await _dispatcher.DispatchAsync(replayCmd, cancellationToken).ConfigureAwait(false);
                    execMs += stepSw.ElapsedMilliseconds;
                    _memory.RecordSessionAction(goal, replayCmd, rep.Ok, rep.Message, last.App, last.TabUrl);
                    return new LocalGoalResult(rep.Ok, rep.Ok, false, null, "L0_session_repeat",
                        rep.Message, [$"repeat({replayCmd.Command})"],
                        totalSw.ElapsedMilliseconds, 0, 0, execMs, 0);
                }
            }

            // Browser-only goals go straight to Luna / EXPaiBr in <1ms.
            if (LocalIntentRouter.LooksBrowserOnly(goal))
                return await EscalateAsync(goal, "browser_task", "luna", completed, totalSw, embedMs, llmMs, execMs, recoveries, cancellationToken)
                    .ConfigureAwait(false);

            // "write/draft/compose/generate <topic> in notepad/word/vscode" goes straight to Gemini+native app_task.
            if (LocalIntentRouter.LooksGenerateAndWriteToApp(goal))
                return await EscalateAsync(goal, "generate_and_write", "luna", completed, totalSw, embedMs, llmMs, execMs, recoveries, cancellationToken)
                    .ConfigureAwait(false);

            // Tier 0 (regex/phrase) & Tier 0.5 (MiniLM ONNX semantic match)
            var route = _router.Route(goal);
            embedMs += route.LatencyMs;

            if (route.Matched)
            {
                var steps = route.CompoundSteps ?? (route.Command is not null ? [route.Command] : []);
                string lastMessage = "Done.";
                for (var i = 0; i < steps.Count; i++)
                {
                    cancellationToken.ThrowIfCancellationRequested();
                    var cmd = steps[i];
                    _hudStatus?.Invoke(new NativeActionStatus(true, route.Tier == "level0_regex" ? "Instant" : "MiniLM Local", $"{cmd.Command} {cmd.App ?? cmd.Target ?? cmd.Folder ?? ""}".Trim()));

                    var stepSw = Stopwatch.StartNew();
                    var reply = await _dispatcher.DispatchAsync(cmd, cancellationToken).ConfigureAwait(false);
                    execMs += stepSw.ElapsedMilliseconds;
                    _worldState.RecordAction(cmd.App ?? cmd.Command ?? string.Empty, cmd.Command ?? string.Empty, cmd.Target ?? cmd.App ?? string.Empty, reply.Ok, reply.Message);
                    _memory.RecordSessionAction(goal, cmd, reply.Ok, reply.Message, cmd.App ?? string.Empty, awareness.Browser?.PageUrl ?? string.Empty);

                    if (!reply.Ok && cmd.Command == "type_text" && !string.IsNullOrWhiteSpace(cmd.App))
                    {
                        // Recovery: refocus target app and retry typing once.
                        recoveries++;
                        var refocus = await _dispatcher.DispatchAsync(new RemoteCommand
                        {
                            Id = "local-refocus-" + Guid.NewGuid().ToString("N")[..8],
                            Command = "window_action",
                            Operation = "focus",
                            App = cmd.App
                        }, cancellationToken).ConfigureAwait(false);
                        if (refocus.Ok)
                        {
                            var retrySw = Stopwatch.StartNew();
                            reply = await _dispatcher.DispatchAsync(cmd, cancellationToken).ConfigureAwait(false);
                            execMs += retrySw.ElapsedMilliseconds;
                        }
                    }

                    if (!reply.Ok)
                    {
                        failed.Add($"{cmd.Command}:{reply.Message}");
                        return await EscalateAsync(goal, $"local_step_failed:{reply.ErrorCode ?? cmd.Command}", "luna", completed, totalSw, embedMs, llmMs, execMs, recoveries, cancellationToken)
                            .ConfigureAwait(false);
                    }

                    completed.Add($"{cmd.Command}({cmd.App ?? cmd.Operation ?? cmd.Target ?? "ok"})");
                    lastMessage = reply.Message;
                }

                _worldState.RefreshWindowSnapshot();
                _worldState.SaveToDisk();
                if (steps.Count > 1)
                    _memory.RecordStrategy(goal, steps);
                return new LocalGoalResult(
                    true, true, false, null, route.Tier, lastMessage, completed,
                    totalSw.ElapsedMilliseconds, embedMs, llmMs, execMs, recoveries);
            }

            // Tier 1: Qwen3 (llama.cpp) local goal-driven Windows loop with recovery
            if (!_planner.IsReady)
                return await EscalateAsync(goal, "local_planner_not_ready", "luna", completed, totalSw, embedMs, llmMs, execMs, recoveries, cancellationToken)
                    .ConfigureAwait(false);

            var noProgress = 0;
            var prevHash = string.Empty;

            for (var stepIndex = 0; stepIndex < MaxLocalSteps; stepIndex++)
            {
                cancellationToken.ThrowIfCancellationRequested();
                var snap = _worldState.CaptureWithControls(cancellationToken);
                if (stepIndex > 0 && snap.StateHash == prevHash)
                    noProgress++;
                else
                    noProgress = 0;
                prevHash = snap.StateHash;

                if (noProgress >= 2)
                    return await EscalateAsync(goal, "no_local_progress", "terra", completed, totalSw, embedMs, llmMs, execMs, recoveries, cancellationToken)
                        .ConfigureAwait(false);

                var rankSw = Stopwatch.StartNew();
                var summary = _worldState.BuildCompactPromptSummary(goal, _embedder, maxControls: 12);
                embedMs += rankSw.ElapsedMilliseconds;

                var plan = await _planner.PlanNextStepAsync(new LocalPlanRequest(goal, summary, completed, failed), cancellationToken)
                    .ConfigureAwait(false);
                llmMs += plan.LatencyMs;

                if (string.Equals(plan.Action, "done", StringComparison.OrdinalIgnoreCase))
                {
                    _worldState.SaveToDisk();
                    return new LocalGoalResult(
                        true, true, false, null, "level1_qwen3",
                        string.IsNullOrWhiteSpace(plan.Reason) ? "Completed locally." : plan.Reason,
                        completed, totalSw.ElapsedMilliseconds, embedMs, llmMs, execMs, recoveries);
                }

                if (string.Equals(plan.Action, "escalate", StringComparison.OrdinalIgnoreCase) || plan.Confidence < MinPlannerConfidence)
                {
                    var tier = string.Equals(plan.EscalateTier, "terra", StringComparison.OrdinalIgnoreCase) ? "terra" : "luna";
                    return await EscalateAsync(goal, plan.Reason ?? "low_confidence", tier, completed, totalSw, embedMs, llmMs, execMs, recoveries, cancellationToken)
                        .ConfigureAwait(false);
                }

                _hudStatus?.Invoke(new NativeActionStatus(true, "Local Agent", plan.Reason ?? plan.Action));
                var stepSw = Stopwatch.StartNew();
                var (ok, msg, errorCode) = await ExecutePlanStepAsync(plan, snap, cancellationToken).ConfigureAwait(false);
                execMs += stepSw.ElapsedMilliseconds;

                if (!ok && errorCode == "stale_observation")
                {
                    recoveries++;
                    var freshSnap = _worldState.CaptureWithControls(cancellationToken);
                    (ok, msg, errorCode) = await ExecutePlanStepAsync(plan, freshSnap, cancellationToken).ConfigureAwait(false);
                }
                else if (!ok && errorCode == "window_not_foreground" && !string.IsNullOrWhiteSpace(plan.App))
                {
                    recoveries++;
                    var focusReply = await _dispatcher.DispatchAsync(new RemoteCommand
                    {
                        Id = "local-rec-" + Guid.NewGuid().ToString("N")[..8],
                        Command = "window_action",
                        Operation = "focus",
                        App = plan.App
                    }, cancellationToken).ConfigureAwait(false);
                    if (focusReply.Ok)
                    {
                        var freshSnap = _worldState.CaptureWithControls(cancellationToken);
                        (ok, msg, errorCode) = await ExecutePlanStepAsync(plan, freshSnap, cancellationToken).ConfigureAwait(false);
                    }
                }

                _worldState.RecordAction(snap.ForegroundWindow?.Process ?? plan.App ?? string.Empty, plan.Action, plan.Target ?? plan.ElementId ?? string.Empty, ok, msg);

                if (!ok)
                {
                    failed.Add($"{plan.Action}:{msg}");
                    if (errorCode is "missing_uia_control" or "non_uia_surface")
                        return await EscalateAsync(goal, errorCode, "terra", completed, totalSw, embedMs, llmMs, execMs, recoveries, cancellationToken)
                            .ConfigureAwait(false);
                    continue;
                }

                completed.Add($"{plan.Action}({plan.Target ?? plan.ElementId ?? plan.App ?? plan.Command ?? "ok"})");
            }

            return await EscalateAsync(goal, "max_local_steps_reached", "luna", completed, totalSw, embedMs, llmMs, execMs, recoveries, cancellationToken)
                .ConfigureAwait(false);
        }
        finally
        {
            _cursor.Hide();
            _hudStatus?.Invoke(new NativeActionStatus(false, string.Empty, string.Empty));
        }
    }

    private async Task<(bool Ok, string Message, string? ErrorCode)> ExecutePlanStepAsync(
        LocalPlanStep plan,
        DesktopWorldSnapshot snap,
        CancellationToken cancellationToken)
    {
        switch (plan.Action.ToLowerInvariant())
        {
            case "native_command":
                if (string.IsNullOrWhiteSpace(plan.Command))
                    return (false, "Missing command name.", "invalid_command");
                var reply = await _dispatcher.DispatchAsync(new RemoteCommand
                {
                    Id = "local-" + Guid.NewGuid().ToString("N")[..12],
                    Command = plan.Command,
                    Operation = plan.Operation,
                    App = plan.App,
                    Target = plan.Target,
                    Value = plan.Value,
                    Position = plan.Position,
                    Text = plan.Text,
                    Shortcut = plan.Shortcut
                }, cancellationToken).ConfigureAwait(false);
                return (reply.Ok, reply.Message, reply.ErrorCode);

            case "focus_window":
                var focusReply = await _dispatcher.DispatchAsync(new RemoteCommand
                {
                    Id = "local-" + Guid.NewGuid().ToString("N")[..12],
                    Command = "window_action",
                    Operation = "focus",
                    App = plan.App,
                    WindowTitle = plan.Target
                }, cancellationToken).ConfigureAwait(false);
                return (focusReply.Ok, focusReply.Message, focusReply.ErrorCode);

            case "keyboard_shortcut":
                var skReply = await _dispatcher.DispatchAsync(new RemoteCommand
                {
                    Id = "local-" + Guid.NewGuid().ToString("N")[..12],
                    Command = "keyboard_shortcut",
                    Shortcut = plan.Shortcut,
                    App = plan.App
                }, cancellationToken).ConfigureAwait(false);
                return (skReply.Ok, skReply.Message, skReply.ErrorCode);

            case "uia_type":
                if (string.IsNullOrEmpty(plan.Text))
                    return (false, "Missing text to type.", "invalid_text");
                if (snap.ForegroundWindow is { } fg)
                    _cursor.SetTyping(true, fg.X + Math.Min(fg.Width / 2, 120), fg.Y + Math.Min(fg.Height / 2, 120));
                try
                {
                    var typeReply = await _dispatcher.DispatchAsync(new RemoteCommand
                    {
                        Id = "local-" + Guid.NewGuid().ToString("N")[..12],
                        Command = "type_text",
                        Text = plan.Text,
                        App = plan.App
                    }, cancellationToken).ConfigureAwait(false);
                    return (typeReply.Ok, typeReply.Message, typeReply.ErrorCode);
                }
                finally
                {
                    _cursor.SetTyping(false);
                }

            case "uia_activate":
                if (string.IsNullOrWhiteSpace(plan.ElementId) || !_worldState.TryGetControl(plan.ElementId, out var ctrl) || ctrl is null)
                    return (false, "Control not found in current DesktopWorldState.", "missing_uia_control");
                return ActivateControlCursorless(ctrl, snap.ForegroundWindow);

            default:
                return (false, $"Unsupported local action '{plan.Action}'.", "unsupported_action");
        }
    }

    private (bool Ok, string Message, string? ErrorCode) ActivateControlCursorless(
        DesktopControlItem ctrl,
        DesktopWindowSummary? fg)
    {
        if (fg is null)
            return (false, "No foreground window.", "window_not_foreground");

        try
        {
            var cx = ctrl.X + Math.Max(1, ctrl.Width / 2);
            var cy = ctrl.Y + Math.Max(1, ctrl.Height / 2);
            _cursor.MoveTo(cx, cy);

            var element = AutomationElement.FromPoint(new System.Windows.Point(cx, cy));
            if (element is null || element.Current.IsPassword || !element.Current.IsEnabled)
                return (false, "Control changed or unavailable.", "stale_observation");

            _cursor.AnimateClick(cx, cy, "click");
            if (element.TryGetCurrentPattern(InvokePattern.Pattern, out var p) && p is InvokePattern inv)
            {
                inv.Invoke();
                return (true, $"Invoked '{ctrl.Name}'.", null);
            }
            if (element.TryGetCurrentPattern(TogglePattern.Pattern, out p) && p is TogglePattern tog)
            {
                tog.Toggle();
                return (true, $"Toggled '{ctrl.Name}'.", null);
            }
            if (element.TryGetCurrentPattern(SelectionItemPattern.Pattern, out p) && p is SelectionItemPattern sel)
            {
                sel.Select();
                return (true, $"Selected '{ctrl.Name}'.", null);
            }
            return (false, "Control does not support cursorless UIA pattern.", "non_uia_surface");
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or InvalidOperationException or COMException)
        {
            return (false, ex.Message, "stale_observation");
        }
    }

    private async Task<LocalGoalResult> EscalateAsync(
        string goal,
        string reason,
        string tier,
        List<string> completed,
        Stopwatch totalSw,
        long embedMs,
        long llmMs,
        long execMs,
        int recoveries,
        CancellationToken cancellationToken)
    {
        var includeWorld = reason is not ("browser_task" or "generate_and_write");
        var snap = includeWorld ? _worldState.GetSnapshot() : null;
        var summary = includeWorld ? _worldState.BuildCompactPromptSummary(goal, _embedder, maxControls: 8) : string.Empty;
        var ctx = new LocalEscalationContext(
            reason,
            tier,
            completed,
            summary,
            snap?.ForegroundWindow?.Process,
            snap?.ForegroundWindow?.Title);

        var escalatedSent = false;
        if (_escalationSink is not null)
        {
            escalatedSent = await _escalationSink.EscalateAsync(Guid.NewGuid().ToString("N"), goal, ctx, cancellationToken)
                .ConfigureAwait(false);
        }

        _worldState.SaveToDisk();
        var reply = escalatedSent
            ? $"Escalated to {tier} ({reason})."
            : $"Local escalation prepared for {tier} ({reason}).";

        return new LocalGoalResult(
            escalatedSent,
            false,
            true,
            tier,
            tier == "terra" ? "escalated_terra" : "escalated_luna",
            reply,
            completed,
            totalSw.ElapsedMilliseconds,
            embedMs,
            llmMs,
            execMs,
            recoveries);
    }
}
