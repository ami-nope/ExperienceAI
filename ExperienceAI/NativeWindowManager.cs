using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text.Json;
using System.Windows.Automation;

namespace ExperienceAI;

internal sealed record WindowActivationResult(
    bool Focused,
    long ActivationMs,
    DesktopWindow? Window,
    string? ErrorCode = null,
    string? Message = null);

internal interface IWindowBackend
{
    List<DesktopWindow> List();
    DesktopWindow? Read(nint hwnd);
    nint RawForeground { get; }
    bool IsForeground(DesktopWindow window);
    bool IsMinimized(nint hwnd);
    bool IsMaximized(nint hwnd);
    WindowBounds GetBounds(nint hwnd);
    WindowBounds GetWorkArea(nint hwnd);
    int GetMonitorIndex(nint hwnd);
    bool ShowWindow(nint hwnd, int command);
    bool AllowSetForegroundWindow(uint pid);
    bool BringWindowToTop(nint hwnd);
    bool SetForegroundWindow(nint hwnd);
    bool TryForceForeground(DesktopWindow window);
    bool SetWindowPos(nint hwnd, int x, int y, int width, int height);
    bool PostClose(nint hwnd);
    IDisposable? SubscribeWindowEvents(Action onChanged);
    IDisposable? SubscribeFocusEvents(Action onChanged);
}

internal sealed class Win32WindowBackend : IWindowBackend
{
    private const uint SwpNoZOrder = 0x0004;
    private const uint SwpNoActivate = 0x0010;
    private const uint WmClose = 0x0010;

    public List<DesktopWindow> List() => DesktopWindows.List();
    public DesktopWindow? Read(nint hwnd) => DesktopWindows.Read(hwnd);
    public nint RawForeground => DesktopWindows.RawForeground;
    public bool IsForeground(DesktopWindow window) => DesktopWindows.IsForeground(window);
    public bool IsMinimized(nint hwnd) => DesktopWindows.IsMinimized(hwnd);
    public bool IsMaximized(nint hwnd) => DesktopWindows.IsMaximized(hwnd);
    public WindowBounds GetBounds(nint hwnd) => DesktopWindows.GetBounds(hwnd);
    public WindowBounds GetWorkArea(nint hwnd) => DesktopWindows.GetWorkArea(hwnd);
    public int GetMonitorIndex(nint hwnd) => DesktopWindows.GetMonitorIndex(hwnd);
    public bool ShowWindow(nint hwnd, int command) => ShowWindowNative(hwnd, command);
    public bool AllowSetForegroundWindow(uint pid) => AllowSetForegroundWindowNative(pid);
    public bool BringWindowToTop(nint hwnd) => BringWindowToTopNative(hwnd);
    public bool SetForegroundWindow(nint hwnd) => SetForegroundWindowNative(hwnd);
    public bool TryForceForeground(DesktopWindow window) => DesktopWindows.TryBringToForeground(window);
    public bool SetWindowPos(nint hwnd, int x, int y, int width, int height) =>
        SetWindowPosNative(hwnd, 0, x, y, width, height, SwpNoZOrder | SwpNoActivate);
    public bool PostClose(nint hwnd) => PostMessageNative(hwnd, WmClose, 0, 0);

    public IDisposable? SubscribeWindowEvents(Action onChanged)
    {
        try
        {
            AutomationEventHandler handler = (_, _) => onChanged();
            Automation.AddAutomationEventHandler(
                WindowPattern.WindowOpenedEvent,
                AutomationElement.RootElement,
                TreeScope.Children,
                handler);
            return new ActionDisposable(() =>
            {
                try
                {
                    Automation.RemoveAutomationEventHandler(
                        WindowPattern.WindowOpenedEvent,
                        AutomationElement.RootElement,
                        handler);
                }
                catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException or ArgumentException)
                {
                }
            });
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException or ArgumentException)
        {
            return null;
        }
    }

    public IDisposable? SubscribeFocusEvents(Action onChanged)
    {
        try
        {
            AutomationFocusChangedEventHandler handler = (_, _) => onChanged();
            Automation.AddAutomationFocusChangedEventHandler(handler);
            return new ActionDisposable(() =>
            {
                try
                {
                    Automation.RemoveAutomationFocusChangedEventHandler(handler);
                }
                catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException or ArgumentException)
                {
                }
            });
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException or ArgumentException)
        {
            return null;
        }
    }

    private sealed class ActionDisposable(Action dispose) : IDisposable
    {
        private Action? _dispose = dispose;
        public void Dispose() => Interlocked.Exchange(ref _dispose, null)?.Invoke();
    }

    [DllImport("user32.dll", EntryPoint = "ShowWindow")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool ShowWindowNative(nint hwnd, int command);

    [DllImport("user32.dll", EntryPoint = "AllowSetForegroundWindow")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool AllowSetForegroundWindowNative(uint processId);

    [DllImport("user32.dll", EntryPoint = "BringWindowToTop")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool BringWindowToTopNative(nint hwnd);

    [DllImport("user32.dll", EntryPoint = "SetForegroundWindow", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetForegroundWindowNative(nint hwnd);

    [DllImport("user32.dll", EntryPoint = "SetWindowPos", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetWindowPosNative(nint hwnd, nint insertAfter, int x, int y, int cx, int cy, uint flags);

    [DllImport("user32.dll", EntryPoint = "PostMessage", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool PostMessageNative(nint hwnd, uint message, nint wParam, nint lParam);
}

internal sealed class NativeWindowManager(IWindowBackend? backend = null)
{
    private const int SwMaximize = 3;
    private const int SwShow = 5;
    private const int SwMinimize = 6;
    private const int SwRestore = 9;
    private const int PollIntervalMs = 35;
    private static readonly TimeSpan DefaultLaunchTimeout = TimeSpan.FromMilliseconds(2500);
    private static readonly TimeSpan DefaultActivationTimeout = TimeSpan.FromMilliseconds(600);

    private readonly IWindowBackend _backend = backend ?? new Win32WindowBackend();

    internal bool IsMinimized(nint hwnd) => _backend.IsMinimized(hwnd);

    internal static bool MatchesApplication(DesktopWindow window, string app)
    {
        var normalized = app.Trim().ToLowerInvariant();
        var definition = NativeApplicationCatalog.Definitions.FirstOrDefault(item =>
            string.Equals(item.Id, normalized, StringComparison.OrdinalIgnoreCase));
        var process = window.Content ?? window.Root;
        if (definition is null)
        {
            if (string.IsNullOrWhiteSpace(normalized))
                return false;
            var compactTarget = normalized.Replace(" ", "").Replace("_", "").Replace("-", "");
            var compactProc = (process.ProcessName ?? string.Empty).ToLowerInvariant().Replace(" ", "").Replace("_", "").Replace("-", "");
            if (string.Equals(compactProc, compactTarget, StringComparison.OrdinalIgnoreCase) ||
                (compactTarget.Length >= 3 && compactProc.Contains(compactTarget, StringComparison.OrdinalIgnoreCase)))
                return true;
            return window.Title.Contains(app.Trim(), StringComparison.OrdinalIgnoreCase);
        }

        if (string.Equals(process.ProcessName, definition.ProcessName, StringComparison.OrdinalIgnoreCase))
            return true;

        return normalized switch
        {
            "calculator" => string.Equals(process.Package, "Microsoft.WindowsCalculator_8wekyb3d8bbwe",
                StringComparison.OrdinalIgnoreCase),
            "spotify" => process.Package.Contains("Spotify", StringComparison.OrdinalIgnoreCase),
            "valorant" => string.Equals(process.ProcessName, "VALORANT-Win64-Shipping", StringComparison.OrdinalIgnoreCase) ||
                          string.Equals(process.ProcessName, "RiotClientUx", StringComparison.OrdinalIgnoreCase) ||
                          string.Equals(process.ProcessName, "RiotClientServices", StringComparison.OrdinalIgnoreCase),
            "riot_client" => string.Equals(process.ProcessName, "RiotClientUx", StringComparison.OrdinalIgnoreCase) ||
                             string.Equals(process.ProcessName, "RiotClientServices", StringComparison.OrdinalIgnoreCase),
            _ => false
        };
    }

    internal static string? ResolveAppId(DesktopWindow window)
    {
        foreach (var definition in NativeApplicationCatalog.Definitions)
        {
            if (MatchesApplication(window, definition.Id))
                return definition.Id;
        }
        return null;
    }

    internal DesktopWindow? FindMatchingWindow(string? app, string? windowTitle)
    {
        var windows = _backend.List();
        return windows.FirstOrDefault(window => MatchesCriteria(window, app, windowTitle));
    }

    internal static bool MatchesCriteria(DesktopWindow window, string? app, string? windowTitle)
    {
        if (!string.IsNullOrWhiteSpace(app) && !MatchesApplication(window, app))
            return false;
        if (!string.IsNullOrWhiteSpace(windowTitle) &&
            !window.Title.Contains(windowTitle.Trim(), StringComparison.OrdinalIgnoreCase))
            return false;
        return !string.IsNullOrWhiteSpace(app) || !string.IsNullOrWhiteSpace(windowTitle);
    }

    internal async Task<DesktopWindow?> WaitForWindowAsync(
        Func<DesktopWindow, bool> predicate,
        TimeSpan timeout,
        CancellationToken cancellationToken)
    {
        var existing = _backend.List().FirstOrDefault(predicate);
        if (existing is not null)
            return existing;

        var signal = new TaskCompletionSource<bool>(TaskCreationOptions.RunContinuationsAsynchronously);
        using var subscription = _backend.SubscribeWindowEvents(() => signal.TrySetResult(true));
        var deadline = Stopwatch.GetTimestamp() + (long)(timeout.TotalSeconds * Stopwatch.Frequency);

        while (true)
        {
            cancellationToken.ThrowIfCancellationRequested();
            var match = _backend.List().FirstOrDefault(predicate);
            if (match is not null)
                return match;

            var remainingMs = RemainingMilliseconds(deadline);
            if (remainingMs <= 0)
                return null;

            var waitMs = Math.Min(PollIntervalMs, remainingMs);
            var completed = await Task.WhenAny(signal.Task, Task.Delay(waitMs, cancellationToken))
                .ConfigureAwait(false);
            if (completed == signal.Task)
                signal = new TaskCompletionSource<bool>(TaskCreationOptions.RunContinuationsAsynchronously);
        }
    }

    internal async Task<bool> WaitForForegroundAsync(
        DesktopWindow target,
        TimeSpan timeout,
        CancellationToken cancellationToken)
    {
        if (_backend.IsForeground(target))
            return true;

        var signal = new TaskCompletionSource<bool>(TaskCreationOptions.RunContinuationsAsynchronously);
        using var subscription = _backend.SubscribeFocusEvents(() => signal.TrySetResult(true));
        var deadline = Stopwatch.GetTimestamp() + (long)(timeout.TotalSeconds * Stopwatch.Frequency);

        while (true)
        {
            cancellationToken.ThrowIfCancellationRequested();
            if (_backend.IsForeground(target))
                return true;

            var remainingMs = RemainingMilliseconds(deadline);
            if (remainingMs <= 0)
                return false;

            var waitMs = Math.Min(PollIntervalMs, remainingMs);
            var completed = await Task.WhenAny(signal.Task, Task.Delay(waitMs, cancellationToken))
                .ConfigureAwait(false);
            if (completed == signal.Task)
                signal = new TaskCompletionSource<bool>(TaskCreationOptions.RunContinuationsAsynchronously);
        }
    }

    internal async Task<WindowActivationResult> ActivateAndVerifyAsync(
        DesktopWindow target,
        TimeSpan? timeout = null,
        CancellationToken cancellationToken = default)
    {
        var stopwatch = Stopwatch.StartNew();
        var budget = timeout ?? DefaultActivationTimeout;
        var hwnd = target.Root.Handle;

        if (_backend.IsForeground(target))
        {
            stopwatch.Stop();
            return new WindowActivationResult(true, stopwatch.ElapsedMilliseconds, target);
        }

        if (_backend.IsMinimized(hwnd))
            _ = _backend.ShowWindow(hwnd, SwRestore);

        _ = _backend.AllowSetForegroundWindow(target.Root.Pid);
        _ = _backend.BringWindowToTop(hwnd);
        _ = _backend.SetForegroundWindow(hwnd);

        var firstBudget = TimeSpan.FromMilliseconds(Math.Max(50, budget.TotalMilliseconds / 2));
        if (await WaitForForegroundAsync(target, firstBudget, cancellationToken).ConfigureAwait(false))
        {
            stopwatch.Stop();
            return new WindowActivationResult(true, stopwatch.ElapsedMilliseconds, target);
        }

        // Stage 2/3 escalation when Windows foreground lock delayed activation.
        _ = _backend.TryForceForeground(target);
        var elapsed = stopwatch.Elapsed;
        var remaining = budget - elapsed;
        if (_backend.IsForeground(target) ||
            (remaining > TimeSpan.Zero &&
             await WaitForForegroundAsync(target, remaining, cancellationToken).ConfigureAwait(false)))
        {
            stopwatch.Stop();
            return new WindowActivationResult(true, stopwatch.ElapsedMilliseconds, target);
        }

        stopwatch.Stop();
        return new WindowActivationResult(
            false,
            stopwatch.ElapsedMilliseconds,
            target,
            "foreground_unavailable",
            "Windows refused foreground activation; no input was sent.");
    }

    internal async Task<WindowActivationResult> WaitForAndFocusAppAsync(
        string app,
        TimeSpan? timeout = null,
        CancellationToken cancellationToken = default)
    {
        var stopwatch = Stopwatch.StartNew();
        var budget = timeout ?? DefaultLaunchTimeout;
        var window = await WaitForWindowAsync(w => MatchesApplication(w, app), budget, cancellationToken)
            .ConfigureAwait(false);
        if (window is null)
        {
            stopwatch.Stop();
            return new WindowActivationResult(false, stopwatch.ElapsedMilliseconds, null,
                "window_not_found", $"Launched {app}, but no visible window appeared in time.");
        }

        var remaining = budget - stopwatch.Elapsed;
        if (remaining < TimeSpan.FromMilliseconds(250))
            remaining = TimeSpan.FromMilliseconds(250);
        var activation = await ActivateAndVerifyAsync(window, remaining, cancellationToken)
            .ConfigureAwait(false);
        stopwatch.Stop();
        return activation with { ActivationMs = stopwatch.ElapsedMilliseconds };
    }

    internal async Task<WindowActivationResult> WaitForAndFocusTitleAsync(
        string titleFragment,
        TimeSpan? timeout = null,
        CancellationToken cancellationToken = default)
    {
        var stopwatch = Stopwatch.StartNew();
        var budget = timeout ?? DefaultLaunchTimeout;
        var window = await WaitForWindowAsync(
            w => w.Title.Contains(titleFragment, StringComparison.OrdinalIgnoreCase),
            budget,
            cancellationToken).ConfigureAwait(false);
        if (window is null)
        {
            stopwatch.Stop();
            return new WindowActivationResult(false, stopwatch.ElapsedMilliseconds, null,
                "window_not_found", "No matching visible window appeared in time.");
        }

        var remaining = budget - stopwatch.Elapsed;
        if (remaining < TimeSpan.FromMilliseconds(250))
            remaining = TimeSpan.FromMilliseconds(250);
        var activation = await ActivateAndVerifyAsync(window, remaining, cancellationToken)
            .ConfigureAwait(false);
        stopwatch.Stop();
        return activation with { ActivationMs = stopwatch.ElapsedMilliseconds };
    }

    internal async Task<CommandReply> ExecuteActionAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var operation = command.Operation?.ToLowerInvariant();
        switch (operation)
        {
            case "list":
                return ListWindows(command);
            case "focus":
            case "restore":
            case "minimize":
            case "minimise":
            case "maximize":
            case "close":
            case "resize":
            case "snap":
            case "switch":
                break;
            default:
                return Failure(command,
                    "operation must be list, focus, restore, minimize, maximize, close, resize, snap, or switch.",
                    "invalid_window_operation");
        }

        if (operation == "switch")
            return await SwitchWindowAsync(command, cancellationToken).ConfigureAwait(false);

        var target = ResolveTarget(command, out var error);
        if (target is null)
            return Failure(command, error!, "window_unavailable");

        var hwnd = target.Root.Handle;
        switch (operation)
        {
            case "focus":
            {
                var activation = await ActivateAndVerifyAsync(target, DefaultActivationTimeout, cancellationToken)
                    .ConfigureAwait(false);
                if (!activation.Focused)
                    return new CommandReply(command.Id, false, activation.Message!,
                        ErrorCode: activation.ErrorCode, WindowActivationMs: activation.ActivationMs);
                return new CommandReply(command.Id, true, $"{DisplayTarget(target)} is foreground.",
                    Json(WindowSummary(target, true)), WindowActivationMs: activation.ActivationMs);
            }
            case "restore":
                _ = _backend.ShowWindow(hwnd, SwRestore);
                return new CommandReply(command.Id, true, $"{DisplayTarget(target)} was restored.",
                    Json(WindowSummary(target, _backend.IsForeground(target))));
            case "minimize":
            case "minimise":
                _ = _backend.ShowWindow(hwnd, SwMinimize);
                return new CommandReply(command.Id, true, $"{DisplayTarget(target)} was minimized.",
                    Json(WindowSummary(target, false)));
            case "maximize":
                _ = _backend.ShowWindow(hwnd, SwMaximize);
                return new CommandReply(command.Id, true, $"{DisplayTarget(target)} was maximized.",
                    Json(WindowSummary(target, _backend.IsForeground(target))));
            case "close":
                if (!_backend.PostClose(hwnd))
                    return Failure(command, "Windows refused the close request.", "window_close_failed");
                return new CommandReply(command.Id, true, $"A graceful close was requested for {DisplayTarget(target)}.");
            case "resize":
                return ResizeWindow(command, target);
            case "snap":
                return await SnapWindowAsync(command, target, cancellationToken).ConfigureAwait(false);
            default:
                return Failure(command, "Unsupported window operation.", "invalid_window_operation");
        }
    }

    private CommandReply ListWindows(RemoteCommand command)
    {
        var foreground = _backend.RawForeground;
        var items = _backend.List().Select(window => new
        {
            title = window.Title,
            app_id = ResolveAppId(window),
            process_name = (window.Content ?? window.Root).ProcessName,
            state = GetWindowState(window.Root.Handle),
            is_foreground = window.Root.Handle == foreground || _backend.IsForeground(window),
            monitor_index = _backend.GetMonitorIndex(window.Root.Handle),
            bounds = _backend.GetBounds(window.Root.Handle),
            hwnd = $"0x{window.Root.Handle:X}"
        }).ToArray();
        return new CommandReply(command.Id, true, $"{items.Length} visible windows listed.", Json(items));
    }

    private CommandReply ResizeWindow(RemoteCommand command, DesktopWindow target)
    {
        if (command.Width is not (>= 200 and <= 7680) || command.Height is not (>= 150 and <= 4320))
            return Failure(command, "width must be 200-7680 and height must be 150-4320.", "invalid_window_size");

        var hwnd = target.Root.Handle;
        if (_backend.IsMinimized(hwnd) || _backend.IsMaximized(hwnd))
            _ = _backend.ShowWindow(hwnd, SwRestore);

        var workArea = _backend.GetWorkArea(hwnd);
        var current = _backend.GetBounds(hwnd);
        var width = Math.Min(command.Width.Value, workArea.Width);
        var height = Math.Min(command.Height.Value, workArea.Height);
        var x = Math.Clamp(current.X, workArea.X, workArea.X + Math.Max(0, workArea.Width - width));
        var y = Math.Clamp(current.Y, workArea.Y, workArea.Y + Math.Max(0, workArea.Height - height));

        if (!_backend.SetWindowPos(hwnd, x, y, width, height))
            return Failure(command, "Windows refused to resize the window.", "window_resize_failed");

        return new CommandReply(command.Id, true, $"{DisplayTarget(target)} resized to {width}x{height}.",
            Json(new { bounds = new WindowBounds(x, y, width, height), title = target.Title }));
    }

    private async Task<CommandReply> SnapWindowAsync(
        RemoteCommand command,
        DesktopWindow target,
        CancellationToken cancellationToken)
    {
        var position = command.Position?.ToLowerInvariant();
        var hwnd = target.Root.Handle;
        var workArea = _backend.GetWorkArea(hwnd);
        if (!TryCalculateSnapBounds(workArea, position, out var bounds))
            return Failure(command,
                "position must be left, right, top, bottom, top_left, top_right, bottom_left, bottom_right, or center.",
                "invalid_snap_position");

        if (_backend.IsMinimized(hwnd) || _backend.IsMaximized(hwnd))
            _ = _backend.ShowWindow(hwnd, SwRestore);

        if (!_backend.SetWindowPos(hwnd, bounds.X, bounds.Y, bounds.Width, bounds.Height))
            return Failure(command, "Windows refused to move or resize the window.", "window_snap_failed");

        var activation = await ActivateAndVerifyAsync(target, DefaultActivationTimeout, cancellationToken)
            .ConfigureAwait(false);
        var message = activation.Focused
            ? $"{DisplayTarget(target)} snapped {position}."
            : $"{DisplayTarget(target)} snapped {position}, but Windows kept focus elsewhere.";
        return new CommandReply(command.Id, true, message,
            Json(new { position, bounds, focused = activation.Focused, title = target.Title }),
            WindowActivationMs: activation.ActivationMs);
    }

    private async Task<CommandReply> SwitchWindowAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var windows = _backend.List();
        if (windows.Count == 0)
            return Failure(command, "No visible windows are available to switch to.", "window_unavailable");

        DesktopWindow? target = null;
        if (!string.IsNullOrWhiteSpace(command.App) || !string.IsNullOrWhiteSpace(command.WindowTitle))
        {
            target = windows.FirstOrDefault(window => MatchesCriteria(window, command.App, command.WindowTitle));
            if (target is null)
                return Failure(command, "No visible window matched the requested application or title.", "window_unavailable");
        }
        else
        {
            var direction = string.IsNullOrWhiteSpace(command.Direction) ? "next" : command.Direction.ToLowerInvariant();
            if (direction is not ("next" or "previous"))
                return Failure(command, "direction must be next or previous.", "invalid_window_direction");

            var foreground = _backend.RawForeground;
            var currentIndex = windows.FindIndex(window => window.Root.Handle == foreground);
            if (currentIndex < 0)
                target = direction == "next" ? windows[0] : windows[^1];
            else if (windows.Count == 1)
                target = windows[0];
            else if (direction == "next")
                target = windows[(currentIndex + 1) % windows.Count];
            else
                target = windows[(currentIndex - 1 + windows.Count) % windows.Count];
        }

        var activation = await ActivateAndVerifyAsync(target, DefaultActivationTimeout, cancellationToken)
            .ConfigureAwait(false);
        if (!activation.Focused)
            return new CommandReply(command.Id, false, activation.Message!,
                ErrorCode: activation.ErrorCode, WindowActivationMs: activation.ActivationMs);

        return new CommandReply(command.Id, true, $"Switched to {DisplayTarget(target)}.",
            Json(WindowSummary(target, true)), WindowActivationMs: activation.ActivationMs);
    }

    internal static bool TryCalculateSnapBounds(WindowBounds workArea, string? position, out WindowBounds result)
    {
        var halfW = workArea.Width / 2;
        var halfH = workArea.Height / 2;
        var rightW = workArea.Width - halfW;
        var bottomH = workArea.Height - halfH;
        var centerW = Math.Max(200, (int)Math.Round(workArea.Width * 0.7));
        var centerH = Math.Max(150, (int)Math.Round(workArea.Height * 0.7));

        result = position?.ToLowerInvariant() switch
        {
            "left" => new WindowBounds(workArea.X, workArea.Y, halfW, workArea.Height),
            "right" => new WindowBounds(workArea.X + halfW, workArea.Y, rightW, workArea.Height),
            "top" => new WindowBounds(workArea.X, workArea.Y, workArea.Width, halfH),
            "bottom" => new WindowBounds(workArea.X, workArea.Y + halfH, workArea.Width, bottomH),
            "top_left" => new WindowBounds(workArea.X, workArea.Y, halfW, halfH),
            "top_right" => new WindowBounds(workArea.X + halfW, workArea.Y, rightW, halfH),
            "bottom_left" => new WindowBounds(workArea.X, workArea.Y + halfH, halfW, bottomH),
            "bottom_right" => new WindowBounds(workArea.X + halfW, workArea.Y + halfH, rightW, bottomH),
            "center" => new WindowBounds(
                workArea.X + (workArea.Width - centerW) / 2,
                workArea.Y + (workArea.Height - centerH) / 2,
                centerW,
                centerH),
            _ => default!
        };
        return result is not null;
    }

    private DesktopWindow? ResolveTarget(RemoteCommand command, out string? error)
    {
        error = null;
        if (!string.IsNullOrWhiteSpace(command.App) && !NativeApplicationCatalog.IsSafeAppName(command.App))
        {
            error = "app must name a supported application.";
            return null;
        }
        if (!string.IsNullOrWhiteSpace(command.App) || !string.IsNullOrWhiteSpace(command.WindowTitle))
        {
            var match = FindMatchingWindow(command.App, command.WindowTitle);
            if (match is null)
                error = "No visible window matched the requested application or title.";
            return match;
        }

        var foreground = _backend.Read(_backend.RawForeground);
        if (foreground is null || foreground.Root.Pid == Environment.ProcessId)
        {
            error = "No active target window is available.";
            return null;
        }
        return foreground;
    }

    private string GetWindowState(nint hwnd)
    {
        if (_backend.IsMinimized(hwnd)) return "minimized";
        if (_backend.IsMaximized(hwnd)) return "maximized";
        return "normal";
    }

    private object WindowSummary(DesktopWindow window, bool isForeground) => new
    {
        title = window.Title,
        app_id = ResolveAppId(window),
        process_name = (window.Content ?? window.Root).ProcessName,
        state = GetWindowState(window.Root.Handle),
        is_foreground = isForeground,
        monitor_index = _backend.GetMonitorIndex(window.Root.Handle),
        bounds = _backend.GetBounds(window.Root.Handle),
        hwnd = $"0x{window.Root.Handle:X}"
    };

    private static string DisplayTarget(DesktopWindow window)
    {
        var appId = ResolveAppId(window);
        if (appId is not null)
            return NativeApplicationCatalog.Definitions.First(d => d.Id == appId).DisplayName;
        return string.IsNullOrWhiteSpace(window.Title) ? (window.Content ?? window.Root).ProcessName : window.Title;
    }

    private static int RemainingMilliseconds(long deadlineTimestamp)
    {
        var remainingTicks = deadlineTimestamp - Stopwatch.GetTimestamp();
        if (remainingTicks <= 0) return 0;
        return (int)Math.Ceiling(remainingTicks * 1000.0 / Stopwatch.Frequency);
    }

    private static JsonElement Json<T>(T value) => JsonSerializer.SerializeToElement(value);

    private static CommandReply Failure(RemoteCommand command, string message, string code) =>
        new(command.Id, false, message, ErrorCode: code);
}
