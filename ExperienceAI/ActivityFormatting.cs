using System.ComponentModel;
using System.Text.Json;
using System.Windows;
using System.Windows.Media;
using MediaColor = System.Windows.Media.Color;
using MediaBrush = System.Windows.Media.Brush;

namespace ExperienceAI;

public sealed class ActivityEntry : INotifyPropertyChanged
{
    private static readonly MediaBrush PassBackground = Freeze(new SolidColorBrush(MediaColor.FromRgb(0x16, 0x3A, 0x39)));
    private static readonly MediaBrush PassForeground = Freeze(new SolidColorBrush(MediaColor.FromRgb(0x71, 0xE9, 0xD7)));
    private static readonly MediaBrush FailBackground = Freeze(new SolidColorBrush(MediaColor.FromRgb(0x41, 0x24, 0x2D)));
    private static readonly MediaBrush FailForeground = Freeze(new SolidColorBrush(MediaColor.FromRgb(0xFF, 0xA8, 0xB3)));
    private static readonly MediaBrush NeutralAccent = Freeze(new SolidColorBrush(MediaColor.FromRgb(0x61, 0x7A, 0x94)));

    private bool _isExpanded;

    public string Time { get; }
    public string Message { get; }
    public string StatusLabel { get; }
    public bool? Passed { get; }
    public string Details { get; }
    public InspectorTaskTrace? Trace { get; }

    public bool HasDetails => !string.IsNullOrWhiteSpace(Details);
    public bool HasStatus => !string.IsNullOrEmpty(StatusLabel);
    public bool HasTrace => Trace is not null;
    public string StatusDot => Trace is not null ? AgentInspectorStore.StatusDot(Trace.Status) : (Passed switch { true => "🟢", false => "🔴", _ => "⚪" });
    public string MetaSummary => Trace is not null ? AgentInspectorStore.FormatCompactMeta(Trace) : string.Empty;
    public Visibility MetaVisibility => Trace is not null ? Visibility.Visible : Visibility.Collapsed;
    public Visibility ExportVisibility => HasTrace ? Visibility.Visible : Visibility.Collapsed;

    public bool IsExpanded
    {
        get => _isExpanded;
        set
        {
            if (_isExpanded == value) return;
            _isExpanded = value;
            PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(nameof(IsExpanded)));
            PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(nameof(DetailsVisibility)));
            PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(nameof(ChevronText)));
        }
    }

    public Visibility DetailsVisibility => HasDetails && IsExpanded ? Visibility.Visible : Visibility.Collapsed;
    public Visibility BadgeVisibility => HasStatus ? Visibility.Visible : Visibility.Collapsed;
    public Visibility ChevronVisibility => HasDetails ? Visibility.Visible : Visibility.Collapsed;
    public string ChevronText => IsExpanded ? "▾" : "▸";

    public MediaBrush BadgeBackground => Passed == true ? PassBackground : FailBackground;
    public MediaBrush BadgeForeground => Passed == true ? PassForeground : FailForeground;
    public MediaBrush AccentBrush => Passed switch
    {
        true => PassForeground,
        false => FailForeground,
        _ => NeutralAccent
    };

    public event PropertyChangedEventHandler? PropertyChanged;

    public ActivityEntry(string time, string message, string statusLabel = "", bool? passed = null, string details = "", InspectorTaskTrace? trace = null)
    {
        Time = time;
        Message = message;
        StatusLabel = statusLabel;
        Passed = passed;
        Details = details;
        Trace = trace;
    }

    private static SolidColorBrush Freeze(SolidColorBrush brush)
    {
        brush.Freeze();
        return brush;
    }
}

internal sealed record FormattedCommandActivity(
    string Title,
    string StatusLabel,
    bool Passed,
    string Details,
    string LogLine);

internal static class ActivityEntryFormatter
{
    internal static string FriendlyTitle(RemoteCommand command)
    {
        var name = command.Command?.Trim().ToLowerInvariant() ?? string.Empty;
        var op = command.Operation?.Trim().ToLowerInvariant() ?? string.Empty;
        var app = string.IsNullOrWhiteSpace(command.App) ? null : command.App.Trim();

        return name switch
        {
            "ping" => "Ping",
            "get_status" => "System status",
            "launch_approved_app" or "launch_application" => app is null ? "Launch app" : $"Launch {app}",
            "list_applications" => "List applications",
            "manage_application" => app is null ? $"App ({op})" : $"{Capitalize(op)} {app}",
            "window_action" => op switch
            {
                "snap" when !string.IsNullOrWhiteSpace(command.Position) =>
                    app is null ? $"Snap window ({command.Position})" : $"Snap {app} ({command.Position})",
                "list" => "List windows",
                "switch" => "Switch window",
                _ => string.IsNullOrEmpty(op) ? "Window action" : $"Window {op}"
            },
            "type_text" => app is null ? "Type text" : $"Type text in {app}",
            "keyboard_shortcut" => string.IsNullOrWhiteSpace(command.Shortcut)
                ? "Keyboard shortcut"
                : $"Shortcut ({command.Shortcut})",
            "browser_action" => string.IsNullOrEmpty(op) ? "Browser action" : $"Browser ({op.Replace('_', ' ')})",
            "open_url" => "Open URL",
            "search_web" => string.IsNullOrWhiteSpace(command.Engine) ? "Web search" : $"Search {Capitalize(command.Engine)}",
            "open_website" => string.IsNullOrWhiteSpace(command.Target) ? "Open website" : $"Open {Capitalize(command.Target)}",
            "spotify_search" => "Spotify search",
            "spotify_play" => "Spotify play",
            "open_folder" => string.IsNullOrWhiteSpace(command.Folder)
                ? "Folder action"
                : (op == "list" ? $"List {command.Folder} folder" : $"Open {command.Folder} folder"),
            "list_audio_devices" => "List audio devices",
            "audio_control" => op switch
            {
                "set_volume" when command.Value.HasValue => $"Volume ({command.Value}%)",
                "volume_up" => command.Value.HasValue ? $"Volume up (+{command.Value}%)" : "Volume up",
                "volume_down" => command.Value.HasValue ? $"Volume down (-{command.Value}%)" : "Volume down",
                "mute" => $"Mute {command.Target ?? "audio"}",
                "unmute" => $"Unmute {command.Target ?? "audio"}",
                "toggle_mute" => $"Toggle mute ({command.Target ?? "audio"})",
                "get" => $"Audio status ({command.Target ?? "audio"})",
                _ => "Audio control"
            },
            "media_control" => string.IsNullOrEmpty(op) ? "Media control" : $"Media ({op})",
            "display_action" => op switch
            {
                "set_brightness" => command.Value.HasValue ? $"Display brightness ({command.Value}%)" : "Display brightness",
                "get_brightness" => "Display brightness (read)",
                "brightness_up" => command.Value.HasValue ? $"Brightness up (+{command.Value}%)" : "Brightness up",
                "brightness_down" => command.Value.HasValue ? $"Brightness down (-{command.Value}%)" : "Brightness down",
                "list" => "List displays",
                _ => "Display action"
            },
            "create_document" => "Create document",
            "document_action" => string.IsNullOrEmpty(op) ? "Document action" : $"Document ({op})",
            "list_routines" => "List routines",
            "run_routine" => string.IsNullOrWhiteSpace(command.Target) ? "Run routine" : $"Routine ({command.Target})",
            "take_screenshot" => app is null ? "Fullscreen screenshot" : $"Screenshot ({app})",
            "bluetooth_action" => op switch
            {
                "enable" or "on" => "Turn on Bluetooth",
                "disable" or "off" => "Turn off Bluetooth",
                "disconnect" => string.IsNullOrWhiteSpace(command.Target) ? "Disconnect Bluetooth" : $"Disconnect {command.Target}",
                "device_status" => string.IsNullOrWhiteSpace(command.Target) ? "Bluetooth status" : $"Bluetooth ({command.Target})",
                _ => "Bluetooth status"
            },
            "calculator_action" => string.IsNullOrWhiteSpace(command.Query) ? "Calculator" : $"Calculate ({command.Query})",
            "browser_dom_action" => string.IsNullOrEmpty(op) ? "Browser automation" : $"Browser ({op.Replace('_', ' ')})",
            "power_action" => string.IsNullOrEmpty(op) ? "Power action" : $"Power ({op})",
            "native_action_cancel" => "Cancel native action",
            "visual_task_start" => "Visual task start",
            "visual_task_progress" => "Visual task progress",
            "visual_task_cancel" => "Visual task cancel",
            "visual_task_complete" => "Visual task complete",
            "capture_screen" => "Capture screen",
            "list_windows" => "List visual windows",
            "list_accessible_elements" => "Inspect accessible controls",
            "launch_visual_app" => app is null ? "Launch visual app" : $"Launch {app} (visual)",
            "visual_action" => string.IsNullOrWhiteSpace(command.Action)
                ? "Visual action"
                : $"Visual {command.Action.Replace('_', ' ')}",
            "" => "Unknown command",
            _ => name
        };
    }

    internal static FormattedCommandActivity FormatCommandActivity(RemoteCommand command, CommandReply reply)
    {
        var title = FriendlyTitle(command);
        var passed = reply.Ok;
        var statusLabel = passed ? "PASS" : "FAILED";
        var message = string.IsNullOrWhiteSpace(reply.Message)
            ? (passed ? "Completed." : "Command failed.")
            : reply.Message.ReplaceLineEndings(" ").Trim();
        var cmdName = string.IsNullOrWhiteSpace(command.Command) ? "(missing)" : command.Command.Trim();
        var opSuffix = string.IsNullOrWhiteSpace(command.Operation) ? "" : $" ({command.Operation.Trim()})";
        var timing = new List<string>(2);
        if (reply.ExecutionMs is { } execMs)
            timing.Add($"{execMs} ms");
        if (reply.WindowActivationMs is { } actMs && actMs > 0)
            timing.Add($"Focus {actMs} ms");
        var metaLine = $"Command: {cmdName}{opSuffix}" + (timing.Count > 0 ? " · " + string.Join(" · ", timing) : "");

        var detailLines = new List<string>(4);
        string? backend = null;
        string? fallbackReason = null;
        if (reply.Data is { ValueKind: JsonValueKind.Object } dataObj)
        {
            if (dataObj.TryGetProperty("execution_backend", out var beEl) && beEl.ValueKind == JsonValueKind.String)
                backend = beEl.GetString();
            if (dataObj.TryGetProperty("fallback_reason", out var frEl) && frEl.ValueKind == JsonValueKind.String)
                fallbackReason = frEl.GetString();
        }
        var backendSuffix = string.IsNullOrWhiteSpace(backend)
            ? ""
            : (string.IsNullOrWhiteSpace(fallbackReason)
                ? $" · Backend: {backend}"
                : $" · Backend: {backend} (fallback: {fallbackReason})");
        string logLine;
        if (passed)
        {
            detailLines.Add($"Result: {message}");
            detailLines.Add(metaLine + backendSuffix);
            logLine = $"{title}: PASS | Result: {message}{backendSuffix}";
        }
        else
        {
            detailLines.Add($"Reason: {message}");
            if (!string.IsNullOrWhiteSpace(reply.ErrorCode))
                detailLines.Add($"Error: {reply.ErrorCode}");
            detailLines.Add(metaLine + backendSuffix);
            logLine = string.IsNullOrWhiteSpace(reply.ErrorCode)
                ? $"{title}: FAILED | Reason: {message}{backendSuffix}"
                : $"{title}: FAILED | Reason: {message} | Error: {reply.ErrorCode}{backendSuffix}";
        }

        return new FormattedCommandActivity(title, statusLabel, passed, string.Join(Environment.NewLine, detailLines), logLine);
    }

    private static string Capitalize(string value) =>
        string.IsNullOrEmpty(value) ? value : char.ToUpperInvariant(value[0]) + value[1..];
}
