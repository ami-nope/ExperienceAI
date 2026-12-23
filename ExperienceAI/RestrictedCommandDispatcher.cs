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
}

public sealed record CommandReply(
    string? Id,
    bool Ok,
    string Message,
    JsonElement? Data = null,
    [property: JsonPropertyName("error_code")] string? ErrorCode = null);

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

    internal VisualDesktopController Desktop => _visualDesktop;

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
        IProcessStarter? processStarter = null)
    {
        _visualGate = visualGate ?? new VisualAutopilotGate();
        _log = log ?? (_ => { });
        var localApproval = approve ?? ((_, _) => Task.FromResult(false));
        _visualDesktop = new VisualDesktopController(
            _visualGate,
            localApproval);
        _nativeCapabilities = new NativeCapabilityRegistry(
            nativeSettings ?? new NativeSettingsStore(Path.Combine(
                Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "ExperienceAI")),
            localApproval,
            processStarter);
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
                return new CommandReply(command.Id, true, "pong");
            case "get_status":
                return await DispatchNativeAsync(command, cancellationToken);
            case "launch_approved_app":
                return LaunchApprovedApp(command);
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
                    return new CommandReply(command.Id, false, "Visual action cancelled.");
                }
            default:
                var nativeReply = await DispatchNativeAsync(command, cancellationToken);
                if (nativeReply.ErrorCode != "command_not_allowlisted")
                    return nativeReply;
                _log($"Rejected command '{command.Command ?? "(missing)"}'.");
                return nativeReply;
        }
    }

    private async Task<CommandReply> DispatchNativeAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        try
        {
            var result = await _nativeCapabilities.DispatchAsync(command, cancellationToken);
            return result ?? new CommandReply(command.Id, false, "Command is not allowlisted.",
                ErrorCode: "command_not_allowlisted");
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            return new CommandReply(command.Id, false, "Native capability was cancelled.", ErrorCode: "cancelled");
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or InvalidDataException or
                                   System.Text.Json.JsonException or System.Security.SecurityException)
        {
            _log($"Native capability '{command.Command}' failed: {ex.Message}");
            return new CommandReply(command.Id, false, "Native settings could not be loaded or saved.",
                ErrorCode: "native_settings_error");
        }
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
