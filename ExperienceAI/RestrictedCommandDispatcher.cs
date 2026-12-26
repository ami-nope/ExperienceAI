using System.Diagnostics;
using System.ComponentModel;
using System.IO;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace ExperienceAI;

public sealed class RemoteCommand
{
    [JsonPropertyName("id")]
    public string? Id { get; set; }

    [JsonPropertyName("command")]
    public string? Command { get; set; }

    [JsonPropertyName("app")]
    public string? App { get; set; }

    [JsonPropertyName("operation")]
    public string? Operation { get; set; }

    [JsonPropertyName("browser")]
    public string? Browser { get; set; }

    [JsonPropertyName("url")]
    public string? Url { get; set; }

    [JsonPropertyName("engine")]
    public string? Engine { get; set; }

    [JsonPropertyName("query")]
    public string? Query { get; set; }

    [JsonPropertyName("target")]
    public string? Target { get; set; }

    [JsonPropertyName("value")]
    public int? Value { get; set; }

    [JsonPropertyName("endpoint_id")]
    public string? EndpointId { get; set; }

    [JsonPropertyName("display_index")]
    public int? DisplayIndex { get; set; }

    [JsonPropertyName("folder")]
    public string? Folder { get; set; }

    [JsonPropertyName("title")]
    public string? Title { get; set; }

    [JsonPropertyName("content")]
    public string? Content { get; set; }

    [JsonPropertyName("format")]
    public string? Format { get; set; }

    [JsonPropertyName("task_id")]
    public string? TaskId { get; set; }

    [JsonPropertyName("tab_id")]
    public int? TabId { get; set; }

    [JsonPropertyName("objective")]
    public string? Objective { get; set; }

    [JsonPropertyName("progress")]
    public string? Progress { get; set; }

    [JsonPropertyName("action")]
    public string? Action { get; set; }

    [JsonPropertyName("x")]
    public int X { get; set; }

    [JsonPropertyName("y")]
    public int Y { get; set; }

    [JsonPropertyName("to_x")]
    public int ToX { get; set; }

    [JsonPropertyName("to_y")]
    public int ToY { get; set; }

    [JsonPropertyName("scroll_x")]
    public int ScrollX { get; set; }

    [JsonPropertyName("scroll_y")]
    public int ScrollY { get; set; }

    [JsonPropertyName("text")]
    public string? Text { get; set; }

    [JsonPropertyName("key")]
    public string? Key { get; set; }

    [JsonPropertyName("window_title")]
    public string? WindowTitle { get; set; }

    [JsonPropertyName("element_name")]
    public string? ElementName { get; set; }

    [JsonPropertyName("control_type")]
    public string? ControlType { get; set; }

    [JsonPropertyName("automation_id")]
    public string? AutomationId { get; set; }

    [JsonPropertyName("element_id")]
    public string? ElementId { get; set; }

    [JsonPropertyName("result_automation_id")]
    public string? ResultAutomationId { get; set; }

    [JsonPropertyName("expected_label")]
    public string? ExpectedLabel { get; set; }

    [JsonPropertyName("capture_id")]
    public string? CaptureId { get; set; }

    [JsonPropertyName("observation_id")]
    public string? ObservationId { get; set; }

    [JsonPropertyName("element_identity")]
    public string? ElementIdentity { get; set; }

    [JsonPropertyName("semantic_state_version")]
    public string? SemanticStateVersion { get; set; }

    [JsonPropertyName("navigation_generation")]
    public int? NavigationGeneration { get; set; }

    [JsonPropertyName("interaction")]
    public string? Interaction { get; set; }

    [JsonPropertyName("annotate")]
    public bool? Annotate { get; set; }

    [JsonPropertyName("position")]
    public string? Position { get; set; }

    [JsonPropertyName("width")]
    public int? Width { get; set; }

    [JsonPropertyName("height")]
    public int? Height { get; set; }

    [JsonPropertyName("direction")]
    public string? Direction { get; set; }

    [JsonPropertyName("shortcut")]
    public string? Shortcut { get; set; }

    [JsonPropertyName("refresh")]
    public bool? Refresh { get; set; }

    [JsonPropertyName("limit")]
    public int? Limit { get; set; }

    [JsonPropertyName("rate")]
    public double? Rate { get; set; }

    [JsonPropertyName("offset")]
    public int? Offset { get; set; }

    [JsonPropertyName("group")]
    public string? Group { get; set; }

    [JsonPropertyName("condition")]
    public string? Condition { get; set; }

    [JsonPropertyName("timeout_ms")]
    public int? TimeoutMs { get; set; }

    [JsonPropertyName("allow_legacy_fallback")]
    public bool? AllowLegacyFallback { get; set; }
}

public sealed record NativeActionStatus(bool Active, string Action, string Target, string? CommandId = null);

public sealed record CommandReply(
    string? Id,
    bool Ok,
    string Message,
    JsonElement? Data = null,
    [property: JsonPropertyName("error_code")] string? ErrorCode = null,
    [property: JsonPropertyName("execution_ms"), JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)] long? ExecutionMs = null,
    [property: JsonPropertyName("window_activation_ms"), JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)] long? WindowActivationMs = null);

public sealed class RestrictedCommandDispatcher
{
    private static readonly IReadOnlyDictionary<string, string> ApprovedApps =
        new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase)
        {
            ["notepad"] = "notepad.exe",
            ["calculator"] = "calc.exe"
        };
    private readonly VisualAutopilotGate _visualGate;
    private readonly VisualDesktopController _visualDesktop;
    private readonly NativeCapabilityRegistry _nativeCapabilities;
    private readonly Action<string> _log;
    private readonly object _activeNativeSync = new();
    private CancellationTokenSource? _activeNativeCts;
    private string? _activeNativeId;
    private string? _activeNativeTaskId;
    private int _activeVisualCount;

    internal VisualDesktopController Desktop => _visualDesktop;
    internal void SetCursorPresenter(IAgentCursorPresenter presenter) => _visualDesktop.SetCursorPresenter(presenter);
    public event Action<NativeActionStatus>? NativeActionChanged;

    public RestrictedCommandDispatcher(
        VisualAutopilotGate? visualGate = null,
        Func<string, CancellationToken, Task<bool>>? approve = null,
        Action<string>? log = null)
        : this(visualGate, approve, log, null, null)
    {
    }

    internal RestrictedCommandDispatcher(
        VisualAutopilotGate? visualGate,
        Func<string, CancellationToken, Task<bool>>? approve,
        Action<string>? log,
        NativeSettingsStore? nativeSettings,
        IProcessStarter? processStarter = null,
        IWindowBackend? windowBackend = null,
        IFocusedInputBackend? inputBackend = null,
        ISpotifyPlaybackBackend? spotifyPlayback = null,
        IScreenshotBackend? screenshotBackend = null,
        Func<string, bool>? executePowerAction = null,
        IBluetoothBackend? bluetoothBackend = null,
        ICalculatorBackend? calculatorBackend = null,
        IBrowserAutomationBackend? browserBackend = null,
        IAgentCursorPresenter? cursorPresenter = null)
    {
        _visualGate = visualGate ?? new VisualAutopilotGate();
        _log = log ?? (_ => { });
        var localApproval = approve ?? ((_, _) => Task.FromResult(false));
        var effectiveSettings = nativeSettings ?? new NativeSettingsStore(Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "ExperienceAI"));
        _nativeCapabilities = new NativeCapabilityRegistry(
            effectiveSettings, localApproval, processStarter, windowBackend, inputBackend, spotifyPlayback,
            screenshotBackend, executePowerAction, bluetoothBackend, calculatorBackend, browserBackend);
        _visualDesktop = new VisualDesktopController(
            _visualGate,
            localApproval,
            _nativeCapabilities.LaunchVisualAppAsync,
            cursorPresenter);
    }

    public bool CancelActiveNativeAction(string? commandId = null)
    {
        CancellationTokenSource? cts = null;
        lock (_activeNativeSync)
        {
            if (_activeNativeCts is null)
                return false;
            var matchesId = string.Equals(_activeNativeId, commandId, StringComparison.Ordinal);
            var matchesTask = !string.IsNullOrEmpty(_activeNativeTaskId) &&
                              string.Equals(_activeNativeTaskId, commandId, StringComparison.Ordinal);
            if (!string.IsNullOrEmpty(commandId) && !matchesId && !matchesTask)
                return false;
            cts = _activeNativeCts;
        }
        try
        {
            cts.Cancel();
            return true;
        }
        catch (ObjectDisposedException)
        {
            return false;
        }
    }

    public static bool IsConcurrentReadOnlyCommand(RemoteCommand command)
    {
        var name = command.Command?.ToLowerInvariant();
        var op = command.Operation?.ToLowerInvariant();
        return name switch
        {
            "ping" or "get_status" or "list_applications" or "list_audio_devices" or "list_routines" => true,
            "display_action" => op == "list",
            "audio_control" => op == "get",
            "media_control" => op == "list",
            "window_action" => op == "list",
            "document_action" => op == "list",
            "open_folder" => op == "list",
            "bluetooth_action" => op is "status" or "list" or "device_status" or null or "",
            "browser_dom_action" => op is
                "read_tab" or "list_tabs" or "observe" or "extract_structured" or
                "read_content" or "read_visible_text" or "read_article" or "read_title" or
                "read_headings" or "read_links" or "read_tables" or "read_section" or "find_section" or
                "find_controls" or "find_elements" or "inspect_element" or "awareness_snapshot" or
                "check_playback" or "capture_region" or "capture_tab" or "wait_transition" or
                "wait_for_condition" or "open_tab" or "close_tab" ||
                command.TabId is > 0,
            "calculator_read_display" => true,
            _ => false
        };
    }

    public async Task<CommandReply> DispatchAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        if (string.IsNullOrWhiteSpace(command.Id) || command.Id.Length > 128)
        {
            return new CommandReply(null, false, "A command id of 1-128 characters is required.");
        }

        switch (command.Command?.ToLowerInvariant())
        {
            case "ping":
                return new CommandReply(command.Id, true, "pong", ExecutionMs: 0);
            case "native_action_cancel":
                return CancelActiveNativeAction(command.TaskId)
                    ? new CommandReply(command.Id, true, "Native action cancellation requested.", ExecutionMs: 0)
                    : new CommandReply(command.Id, false, "No matching native action is active.", ExecutionMs: 0);
            case "get_status":
                return await DispatchNativeAsync(command, cancellationToken);
            case "launch_approved_app":
            {
                var (action, target) = DescribeNativeAction(command);
                BeginVisualAction(action, target, command.Id!);
                try
                {
                    return LaunchApprovedApp(command);
                }
                finally
                {
                    EndVisualAction();
                }
            }
            case "visual_task_start":
                return StartVisualTask(command);
            case "visual_task_progress":
                return _visualGate.UpdateTask(command.TaskId ?? "", command.Progress ?? "")
                    ? new CommandReply(command.Id, true, "Task progress updated.")
                    : new CommandReply(command.Id, false, "No locally authorised task is active.");
            case "visual_task_cancel":
                return _visualGate.CancelTask(command.TaskId ?? "")
                    ? new CommandReply(command.Id, true, "Task cancellation requested.")
                    : new CommandReply(command.Id, false, "The task is not active.");
            case "visual_task_complete":
                _visualGate.CompleteTask(command.TaskId ?? "", command.Progress ?? "Task finished.");
                return new CommandReply(command.Id, true, "Task completion recorded.");
            case "capture_screen":
            case "list_windows":
            case "list_accessible_elements":
            case "launch_visual_app":
            case "visual_action":
                try
                {
                    var result = await _visualDesktop.DispatchAsync(command, cancellationToken);
                    if (!result.Ok && command.Action is "click" or "double_click" or "right_click")
                        _log("Click blocked: " + result.Message);
                    return result;
                }
                catch (OperationCanceledException)
                {
                    return new CommandReply(command.Id, false, "Visual action cancelled.", ErrorCode: "task_cancelled");
                }
            case "calculator_action" or "calculator_read_display" when command.TaskId is { Length: > 0 } taskId:
            {
                if (!_visualGate.TryGetTaskToken(taskId, out var taskToken))
                    return new CommandReply(command.Id, false, "Visual task not locally enabled.", ErrorCode: "task_cancelled");
                using var lifetime = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken, taskToken);
                try
                {
                    var pauseToken = await _visualGate.WaitForActionTokenAsync(taskId, lifetime.Token);
                    using var action = CancellationTokenSource.CreateLinkedTokenSource(lifetime.Token, pauseToken);
                    action.Token.ThrowIfCancellationRequested();
                    var result = await DispatchNativeAsync(command, action.Token);
                    action.Token.ThrowIfCancellationRequested();
                    return result;
                }
                catch (OperationCanceledException)
                {
                    return new CommandReply(command.Id, false, "Visual task stopped.", ErrorCode: "task_cancelled");
                }
            }
            default:
                return await DispatchNativeAsync(command, cancellationToken);
        }
    }

    private void BeginVisualAction(string action, string target, string commandId)
    {
        Interlocked.Increment(ref _activeVisualCount);
        NativeActionChanged?.Invoke(new NativeActionStatus(true, action, target, commandId));
    }

    private void EndVisualAction()
    {
        if (Interlocked.Decrement(ref _activeVisualCount) <= 0)
        {
            Interlocked.Exchange(ref _activeVisualCount, 0);
            NativeActionChanged?.Invoke(new NativeActionStatus(false, string.Empty, string.Empty));
        }
    }

    private async Task<CommandReply> DispatchNativeAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var trackActive = !IsConcurrentReadOnlyCommand(command);
        using var linked = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken);
        var stopwatch = Stopwatch.StartNew();
        if (trackActive)
        {
            lock (_activeNativeSync)
            {
                _activeNativeCts = linked;
                _activeNativeId = command.Id;
                _activeNativeTaskId = command.TaskId;
            }
        }
        var (action, target) = DescribeNativeAction(command);
        BeginVisualAction(action, target, command.Id!);

        try
        {
            var result = await _nativeCapabilities.DispatchAsync(command, linked.Token).ConfigureAwait(false);
            stopwatch.Stop();
            if (result is null)
                return new CommandReply(command.Id, false, "Command is not allowlisted.",
                    ErrorCode: "command_not_allowlisted", ExecutionMs: stopwatch.ElapsedMilliseconds);
            return result with { ExecutionMs = stopwatch.ElapsedMilliseconds };
        }
        catch (OperationCanceledException) when (linked.IsCancellationRequested || cancellationToken.IsCancellationRequested)
        {
            stopwatch.Stop();
            return new CommandReply(command.Id, false, "Native action was cancelled.",
                ErrorCode: "cancelled", ExecutionMs: stopwatch.ElapsedMilliseconds);
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or InvalidDataException or
                                   System.Text.Json.JsonException or System.Security.SecurityException)
        {
            stopwatch.Stop();
            _log($"Native capability '{command.Command}' failed: {ex.Message}");
            return new CommandReply(command.Id, false, "Native settings could not be loaded or saved.",
                ErrorCode: "native_settings_error", ExecutionMs: stopwatch.ElapsedMilliseconds);
        }
        finally
        {
            if (trackActive)
            {
                lock (_activeNativeSync)
                {
                    if (ReferenceEquals(_activeNativeCts, linked))
                    {
                        _activeNativeCts = null;
                        _activeNativeId = null;
                        _activeNativeTaskId = null;
                    }
                }
            }
            EndVisualAction();
        }
    }

    private static (string Action, string Target) DescribeNativeAction(RemoteCommand command)
    {
        var app = string.IsNullOrWhiteSpace(command.App) ? (command.WindowTitle ?? "Active window") : command.App;
        return command.Command?.ToLowerInvariant() switch
        {
            "get_status" => ("Reading system stats", "Windows"),
            "launch_approved_app" or "launch_application" => ($"Launching {command.App ?? "app"}", command.App ?? "Windows"),
            "manage_application" => ($"{command.Operation ?? "Managing"} {command.App ?? "app"}", app),
            "list_applications" => ("Listing apps", "Windows"),
            "list_audio_devices" => ("Listing audio devices", "Audio"),
            "list_routines" => ("Listing routines", "ExperienceAI"),
            "take_screenshot" => (string.IsNullOrWhiteSpace(command.App) && string.IsNullOrWhiteSpace(command.WindowTitle)
                ? "Capturing screenshot"
                : $"Capturing {app}", string.IsNullOrWhiteSpace(command.App) && string.IsNullOrWhiteSpace(command.WindowTitle)
                ? "Fullscreen"
                : app),
            "bluetooth_action" => (command.Operation?.ToLowerInvariant() switch
            {
                "enable" or "on" => "Turning on Bluetooth",
                "disable" or "off" => "Turning off Bluetooth",
                "disconnect" => "Disconnecting Bluetooth",
                _ => "Checking Bluetooth"
            }, string.IsNullOrWhiteSpace(command.Target) ? "Windows" : command.Target),
            "calculator_action" => ("Calculating", string.IsNullOrWhiteSpace(command.Query) ? "Calculator" : command.Query),
            "calculator_read_display" => ("Reading Calculator", "Calculator"),
            "browser_dom_action" => ($"Browser: {command.Operation ?? "action"}", command.Target ?? command.ElementName ?? command.Url ?? "Browser"),
            "window_action" => (command.Operation?.ToLowerInvariant() == "snap"
                ? $"Snapping window ({command.Position ?? "position"})"
                : $"Window: {command.Operation ?? "action"}", app),
            "type_text" => ("Typing text", app),
            "keyboard_shortcut" => ($"Shortcut: {command.Shortcut ?? "key"}", app),
            "browser_action" => ($"Browser: {command.Operation ?? "action"}", command.Browser ?? "Browser"),
            "open_url" or "open_website" => ("Opening web page", command.Browser ?? "Browser"),
            "search_web" => ($"Searching {command.Engine ?? "web"}", command.Browser ?? "Browser"),
            "spotify_search" => ("Searching Spotify", "Spotify"),
            "spotify_play" => ("Playing on Spotify", string.IsNullOrWhiteSpace(command.Query) ? "Spotify" : command.Query),
            "open_folder" => ("Opening folder", command.Folder ?? "Explorer"),
            "audio_control" => ($"Audio: {command.Operation ?? "change"}", command.Target ?? "Audio"),
            "media_control" => ($"Media: {command.Operation ?? "control"}", command.App ?? "Media"),
            "display_action" => (command.Operation?.ToLowerInvariant() switch
            {
                "get_brightness" => "Reading brightness",
                "brightness_up" => "Increasing brightness",
                "brightness_down" => "Decreasing brightness",
                "list" => "Listing displays",
                _ => "Setting brightness"
            }, $"Display {(command.DisplayIndex ?? 0) + 1}"),
            "create_document" => ("Creating document", command.Title ?? "Document"),
            "document_action" => ($"Document: {command.Operation ?? "action"}", command.Title ?? "Document"),
            "run_routine" => ($"Running routine", command.Target ?? "Routine"),
            "power_action" => ($"Power: {command.Operation ?? "action"}", "Windows"),
            _ => (command.Command ?? "Working", "Windows")
        };
    }

    private CommandReply StartVisualTask(RemoteCommand command)
    {
        if (string.IsNullOrWhiteSpace(command.TaskId) || string.IsNullOrWhiteSpace(command.Objective) ||
            command.Objective.Length > 4096)
            return new CommandReply(command.Id, false, "A task ID and objective are required.");
        return _visualGate.StartTask(command.TaskId, command.Objective, out _)
            ? new CommandReply(command.Id, true, "Locally authorised Visual Autopilot task started.")
            : new CommandReply(command.Id, false, "Enable Visual Autopilot locally and stop any current task first.");
    }

    private static CommandReply LaunchApprovedApp(RemoteCommand command)
    {
        if (string.IsNullOrWhiteSpace(command.App) || !ApprovedApps.TryGetValue(command.App, out var executable))
        {
            return new CommandReply(command.Id, false, "App is not on the approved app list.");
        }

        try
        {
            var path = System.IO.Path.Combine(Environment.SystemDirectory, executable);
            using var process = Process.Start(new ProcessStartInfo(path) { UseShellExecute = false });
            return new CommandReply(command.Id, true, $"Started approved app: {command.App}.");
        }
        catch (Win32Exception ex)
        {
            return new CommandReply(command.Id, false, $"Could not start approved app: {ex.Message}");
        }
        catch (InvalidOperationException ex)
        {
            return new CommandReply(command.Id, false, $"Could not start approved app: {ex.Message}");
        }
    }
}
