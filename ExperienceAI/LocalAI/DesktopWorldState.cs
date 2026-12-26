using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using System.Windows.Automation;

namespace ExperienceAI.LocalAI;

internal sealed record DesktopWindowSummary(
    long Handle,
    string Process,
    string Title,
    string State,
    int X,
    int Y,
    int Width,
    int Height);

internal sealed record DesktopControlItem(
    string ElementId,
    string Name,
    string ControlType,
    string AutomationId,
    string Value,
    int X,
    int Y,
    int Width,
    int Height,
    bool Enabled,
    string[] Patterns);

internal sealed record DesktopActionMemory(
    DateTimeOffset At,
    string App,
    string Action,
    string Target,
    bool Ok,
    string Summary);

internal sealed record DesktopAppMemory(
    string Process,
    string LastTitle,
    int SuccessCount,
    int FailureCount,
    List<string> KnownControls,
    DateTimeOffset LastSeenAt);

internal sealed record BrowserAwarenessCache(
    string PageUrl,
    string PageTitle,
    int TabId,
    int ObservationVersion,
    string SemanticStateVersion,
    int NavigationGeneration,
    string HoveredName,
    string HoveredRole,
    string FocusedName,
    bool FocusedEditable,
    string SelectedText,
    int Dialogs,
    bool Loading,
    DateTimeOffset UpdatedAt);

internal sealed record UnifiedAwarenessSnapshot(
    DateTimeOffset CapturedAt,
    string ActiveApp,
    string ActiveWindowTitle,
    int MouseX,
    int MouseY,
    string HoveredControl,
    string FocusedControl,
    bool FocusedEditable,
    string SelectedText,
    int Dialogs,
    bool Loading,
    BrowserAwarenessCache? Browser);

internal sealed record DesktopWorldSnapshot(
    DateTimeOffset CapturedAt,
    string StateHash,
    DesktopWindowSummary? ForegroundWindow,
    List<DesktopWindowSummary> OpenWindows,
    List<DesktopControlItem> ActiveControls,
    List<string> FocusHistory,
    List<DesktopActionMemory> RecentActions);

internal sealed class PersistedDesktopWorldData
{
    public List<string> FocusHistory { get; set; } = [];
    public List<DesktopActionMemory> RecentActions { get; set; } = [];
    public Dictionary<string, DesktopAppMemory> AppMemories { get; set; } = new(StringComparer.OrdinalIgnoreCase);
    public DateTimeOffset SavedAt { get; set; }
}

internal sealed class DesktopWorldState : IDisposable
{
    private const int MaxFocusHistory = 16;
    private const int MaxRecentActions = 32;
    private const int MaxKnownControlsPerApp = 24;
    private const int MaxAppMemories = 40;
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web) { WriteIndented = false };

    private readonly IWindowBackend _windows;
    private readonly string? _persistencePath;
    private readonly object _sync = new();
    private readonly List<string> _focusHistory = [];
    private readonly List<DesktopActionMemory> _recentActions = [];
    private readonly Dictionary<string, DesktopAppMemory> _appMemories = new(StringComparer.OrdinalIgnoreCase);

    private IDisposable? _windowSub;
    private IDisposable? _focusSub;
    private CancellationTokenSource? _debounceCts;
    private DesktopWindowSummary? _lastForeground;
    private List<DesktopWindowSummary> _lastOpenWindows = [];
    private List<DesktopControlItem> _lastControls = [];
    private string _lastStateHash = string.Empty;
    private DateTimeOffset _lastCapturedAt = DateTimeOffset.MinValue;
    private UnifiedAwarenessSnapshot _cachedAwareness = new(
        DateTimeOffset.MinValue, string.Empty, string.Empty, 0, 0,
        string.Empty, string.Empty, false, string.Empty, 0, false, null);
    private BrowserAwarenessCache? _browserAwareness;
    private DateTimeOffset _lastHoverProbeAt = DateTimeOffset.MinValue;
    private bool _dirty;
    private bool _disposed;

    internal DesktopWorldState(IWindowBackend? windows = null, string? persistencePath = null)
    {
        _windows = windows ?? new Win32WindowBackend();
        _persistencePath = persistencePath ?? Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "ExperienceAI",
            "desktop_world_state.json");
        LoadFromDisk();
    }

    internal void StartWatching()
    {
        if (_disposed || _windowSub is not null) return;
        _windowSub = _windows.SubscribeWindowEvents(ScheduleRefresh);
        _focusSub = _windows.SubscribeFocusEvents(ScheduleRefresh);
    }

    private void ScheduleRefresh()
    {
        if (_disposed) return;
        lock (_sync)
        {
            _debounceCts?.Cancel();
            _debounceCts?.Dispose();
            var cts = new CancellationTokenSource();
            _debounceCts = cts;
            _ = Task.Run(async () =>
            {
                try
                {
                    await Task.Delay(120, cts.Token).ConfigureAwait(false);
                    RefreshWindowSnapshot();
                }
                catch (OperationCanceledException)
                {
                }
            }, cts.Token);
        }
    }

    internal DesktopWorldSnapshot RefreshWindowSnapshot()
    {
        DesktopWindow? fgRaw = null;
        List<DesktopWindow> openRaw = [];
        try
        {
            fgRaw = _windows.Read(_windows.RawForeground);
            openRaw = _windows.List();
        }
        catch
        {
        }

        var selfPid = (uint)Environment.ProcessId;
        var fg = fgRaw is not null && fgRaw.Root.Pid != selfPid ? ToSummary(fgRaw) : null;
        var open = openRaw
            .Where(w => w.Root.Pid != selfPid && !string.IsNullOrWhiteSpace(w.Title))
            .Take(20)
            .Select(ToSummary)
            .ToList();

        lock (_sync)
        {
            _lastForeground = fg;
            _lastOpenWindows = open;
            if (fg is not null)
            {
                var entry = $"{fg.Process}: {fg.Title}";
                if (_focusHistory.Count == 0 || !string.Equals(_focusHistory[^1], entry, StringComparison.Ordinal))
                {
                    _focusHistory.Add(entry);
                    if (_focusHistory.Count > MaxFocusHistory)
                        _focusHistory.RemoveAt(0);
                    _dirty = true;
                }
                UpsertAppMemory(fg.Process, fg.Title, null, null);
            }
            _lastStateHash = ComputeStateHash(fg, open, _lastControls);
            _lastCapturedAt = DateTimeOffset.UtcNow;
            return BuildSnapshotUnsafe();
        }
    }

    internal DesktopWorldSnapshot CaptureWithControls(CancellationToken cancellationToken = default, int maxControls = 40)
    {
        RefreshWindowSnapshot();
        var controls = new List<DesktopControlItem>();
        nint targetHandle;
        lock (_sync)
            targetHandle = _lastForeground is not null ? (nint)_lastForeground.Handle : 0;

        if (targetHandle != 0)
            controls = ReadForegroundControls(targetHandle, maxControls, cancellationToken);

        lock (_sync)
        {
            _lastControls = controls;
            if (_lastForeground is not null && controls.Count > 0)
                UpsertAppMemory(_lastForeground.Process, _lastForeground.Title, controls.Select(c => c.Name).Take(8), null);
            _lastStateHash = ComputeStateHash(_lastForeground, _lastOpenWindows, _lastControls);
            _lastCapturedAt = DateTimeOffset.UtcNow;
            return BuildSnapshotUnsafe();
        }
    }

    internal DesktopWorldSnapshot GetSnapshot()
    {
        lock (_sync)
            return BuildSnapshotUnsafe();
    }

    internal void UpdateBrowserAwareness(BrowserAwarenessCache? browser)
    {
        lock (_sync)
        {
            _browserAwareness = browser;
            _cachedAwareness = _cachedAwareness with
            {
                Browser = browser,
                CapturedAt = DateTimeOffset.UtcNow
            };
        }
    }

    /// <summary>
    /// Zero-allocation-friendly in-memory cached awareness lookup (sub-millisecond, target &lt; 5 ms).
    /// </summary>
    internal UnifiedAwarenessSnapshot GetCachedAwarenessSnapshot()
    {
        lock (_sync)
            return _cachedAwareness;
    }

    internal UnifiedAwarenessSnapshot RefreshInteractiveAwareness(bool includeHover = true)
    {
        var fg = _lastForeground;
        var mx = 0;
        var my = 0;
        if (GetCursorPos(out var pt))
        {
            mx = pt.X;
            my = pt.Y;
        }
        var hovered = string.Empty;
        var focused = string.Empty;
        var focusedEditable = false;
        var selectedText = string.Empty;

        var now = DateTimeOffset.UtcNow;
        if (includeHover && (now - _lastHoverProbeAt).TotalMilliseconds >= 150)
        {
            _lastHoverProbeAt = now;
            try
            {
                var hEl = AutomationElement.FromPoint(new System.Windows.Point(mx, my));
                if (hEl is not null && !hEl.Current.IsPassword)
                    hovered = Trunc(hEl.Current.Name ?? string.Empty, 80);
            }
            catch
            {
            }
            try
            {
                var fEl = AutomationElement.FocusedElement;
                if (fEl is not null && !fEl.Current.IsPassword)
                {
                    focused = Trunc(fEl.Current.Name ?? string.Empty, 80);
                    var ct = fEl.Current.ControlType;
                    focusedEditable = (ct == ControlType.Edit || ct == ControlType.Document || ct == ControlType.ComboBox) && fEl.Current.IsEnabled;
                    if (fEl.TryGetCurrentPattern(TextPattern.Pattern, out var tpObj) && tpObj is TextPattern tp)
                    {
                        var sel = tp.GetSelection();
                        if (sel is { Length: > 0 })
                            selectedText = Trunc(sel[0].GetText(200) ?? string.Empty, 200);
                    }
                }
            }
            catch
            {
            }
        }

        lock (_sync)
        {
            _cachedAwareness = new UnifiedAwarenessSnapshot(
                now,
                fg?.Process ?? _cachedAwareness.ActiveApp,
                fg?.Title ?? _cachedAwareness.ActiveWindowTitle,
                mx, my,
                string.IsNullOrEmpty(hovered) ? _cachedAwareness.HoveredControl : hovered,
                string.IsNullOrEmpty(focused) ? _cachedAwareness.FocusedControl : focused,
                focusedEditable,
                selectedText,
                _browserAwareness?.Dialogs ?? 0,
                _browserAwareness?.Loading ?? false,
                _browserAwareness);
            return _cachedAwareness;
        }
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct NativePoint { public int X; public int Y; }

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetCursorPos(out NativePoint lpPoint);

    internal bool TryGetControl(string elementId, out DesktopControlItem? item)
    {
        lock (_sync)
        {
            item = _lastControls.FirstOrDefault(c => string.Equals(c.ElementId, elementId, StringComparison.OrdinalIgnoreCase));
            return item is not null;
        }
    }

    internal void RecordAction(string app, string action, string target, bool ok, string summary)
    {
        lock (_sync)
        {
            _recentActions.Add(new DesktopActionMemory(
                DateTimeOffset.UtcNow,
                app ?? string.Empty,
                action ?? string.Empty,
                target ?? string.Empty,
                ok,
                summary ?? string.Empty));
            if (_recentActions.Count > MaxRecentActions)
                _recentActions.RemoveAt(0);
            if (!string.IsNullOrWhiteSpace(app))
                UpsertAppMemory(app, null, null, ok);
            _dirty = true;
        }
    }

    internal string BuildCompactPromptSummary(string goal, ITextEmbedder? embedder, int maxControls = 12)
    {
        DesktopWorldSnapshot snap;
        lock (_sync)
            snap = BuildSnapshotUnsafe();

        var sb = new StringBuilder(512);
        if (snap.ForegroundWindow is { } fg)
            sb.AppendLine($"Foreground: {fg.Process} | \"{Trunc(fg.Title, 80)}\" [{fg.State}]");
        else
            sb.AppendLine("Foreground: none");

        if (snap.OpenWindows.Count > 0)
        {
            var wins = string.Join(", ", snap.OpenWindows.Take(6).Select(w => $"{w.Process}(\"{Trunc(w.Title, 32)}\")"));
            sb.AppendLine($"OpenWindows: {wins}");
        }

        if (snap.ActiveControls.Count > 0)
        {
            var ranked = embedder is { IsReady: true }
                ? MiniLmEmbedder.RankCandidates(embedder, goal, snap.ActiveControls, c => $"{c.ControlType} {c.Name} {c.AutomationId}", maxControls)
                    .Select(x => x.Item)
                    .ToList()
                : snap.ActiveControls.Take(maxControls).ToList();

            sb.AppendLine("Controls:");
            foreach (var c in ranked)
            {
                var pats = c.Patterns.Length > 0 ? string.Join(",", c.Patterns) : "none";
                sb.AppendLine($"- {c.ElementId}: {c.ControlType} \"{Trunc(c.Name, 48)}\" [{pats}]");
            }
        }
        else
        {
            sb.AppendLine("Controls: none_uia");
        }

        return sb.ToString().TrimEnd();
    }

    internal void SaveToDisk()
    {
        if (string.IsNullOrWhiteSpace(_persistencePath)) return;
        PersistedDesktopWorldData data;
        lock (_sync)
        {
            if (!_dirty && File.Exists(_persistencePath))
                return;
            data = new PersistedDesktopWorldData
            {
                FocusHistory = [.. _focusHistory],
                RecentActions = [.. _recentActions],
                AppMemories = new Dictionary<string, DesktopAppMemory>(_appMemories, StringComparer.OrdinalIgnoreCase),
                SavedAt = DateTimeOffset.UtcNow
            };
            _dirty = false;
        }

        try
        {
            var dir = Path.GetDirectoryName(_persistencePath);
            if (!string.IsNullOrEmpty(dir))
                Directory.CreateDirectory(dir);
            var tmp = _persistencePath + ".tmp";
            File.WriteAllText(tmp, JsonSerializer.Serialize(data, JsonOptions), Encoding.UTF8);
            File.Move(tmp, _persistencePath, overwrite: true);
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException)
        {
        }
    }

    private void LoadFromDisk()
    {
        if (string.IsNullOrWhiteSpace(_persistencePath) || !File.Exists(_persistencePath))
            return;
        try
        {
            var json = File.ReadAllText(_persistencePath, Encoding.UTF8);
            var data = JsonSerializer.Deserialize<PersistedDesktopWorldData>(json, JsonOptions);
            if (data is null) return;
            lock (_sync)
            {
                _focusHistory.Clear();
                _focusHistory.AddRange(data.FocusHistory.TakeLast(MaxFocusHistory));
                _recentActions.Clear();
                _recentActions.AddRange(data.RecentActions.TakeLast(MaxRecentActions));
                _appMemories.Clear();
                foreach (var (k, v) in data.AppMemories.Take(MaxAppMemories))
                    _appMemories[k] = v;
            }
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or JsonException)
        {
        }
    }

    private void UpsertAppMemory(string process, string? title, IEnumerable<string>? controls, bool? ok)
    {
        if (string.IsNullOrWhiteSpace(process)) return;
        if (!_appMemories.TryGetValue(process, out var existing))
        {
            if (_appMemories.Count >= MaxAppMemories)
            {
                var oldest = _appMemories.OrderBy(p => p.Value.LastSeenAt).First().Key;
                _appMemories.Remove(oldest);
            }
            existing = new DesktopAppMemory(process, title ?? string.Empty, 0, 0, [], DateTimeOffset.UtcNow);
        }

        var known = new List<string>(existing.KnownControls);
        if (controls is not null)
        {
            foreach (var c in controls)
            {
                var clean = c.Trim();
                if (clean.Length is > 0 and <= 64 && !known.Contains(clean, StringComparer.OrdinalIgnoreCase))
                {
                    known.Add(clean);
                    if (known.Count > MaxKnownControlsPerApp)
                        known.RemoveAt(0);
                }
            }
        }

        _appMemories[process] = existing with
        {
            LastTitle = string.IsNullOrWhiteSpace(title) ? existing.LastTitle : Trunc(title, 100),
            SuccessCount = ok == true ? existing.SuccessCount + 1 : existing.SuccessCount,
            FailureCount = ok == false ? existing.FailureCount + 1 : existing.FailureCount,
            KnownControls = known,
            LastSeenAt = DateTimeOffset.UtcNow
        };
        _dirty = true;
    }

    private DesktopWorldSnapshot BuildSnapshotUnsafe() => new(
        _lastCapturedAt,
        _lastStateHash,
        _lastForeground,
        [.. _lastOpenWindows],
        [.. _lastControls],
        [.. _focusHistory],
        [.. _recentActions]);

    internal static string ComputeStateHash(
        DesktopWindowSummary? fg,
        IReadOnlyList<DesktopWindowSummary> openWindows,
        IReadOnlyList<DesktopControlItem> controls)
    {
        var sb = new StringBuilder(256);
        if (fg is not null)
            sb.Append(fg.Handle).Append('|').Append(fg.Process).Append('|').Append(fg.Title).Append('|').Append(fg.State).Append('\n');
        foreach (var w in openWindows.Take(12))
            sb.Append(w.Handle).Append(':').Append(w.Process).Append(':').Append(w.Title).Append(';');
        sb.Append('\n');
        foreach (var c in controls.Take(24))
            sb.Append(c.ElementId).Append(':').Append(c.ControlType).Append(':').Append(c.Name).Append(':').Append(c.Value).Append(';');
        var hash = SHA256.HashData(Encoding.UTF8.GetBytes(sb.ToString()));
        return Convert.ToHexString(hash)[..16].ToLowerInvariant();
    }

    private static List<DesktopControlItem> ReadForegroundControls(nint handle, int maxControls, CancellationToken ct)
    {
        var items = new List<DesktopControlItem>(maxControls);
        try
        {
            var root = AutomationElement.FromHandle(handle);
            if (root is null) return items;

            var walker = TreeWalker.ControlViewWalker;
            var queue = new Queue<(AutomationElement El, int Depth)>();
            queue.Enqueue((root, 0));
            var visited = 0;

            while (queue.Count > 0 && items.Count < maxControls && visited < 280)
            {
                ct.ThrowIfCancellationRequested();
                var (el, depth) = queue.Dequeue();
                visited++;

                AutomationElement.AutomationElementInformation cur;
                try
                {
                    cur = el.Current;
                }
                catch (Exception ex) when (ex is ElementNotAvailableException or InvalidOperationException or COMException)
                {
                    continue;
                }

                if (cur.IsOffscreen || cur.IsPassword)
                    continue;

                if (depth > 0 && IsActionableControl(cur.ControlType))
                {
                    var name = (cur.Name ?? string.Empty).ReplaceLineEndings(" ").Trim();
                    var patterns = ReadPatterns(el);
                    if (name.Length > 0 || patterns.Length > 0 || cur.ControlType == ControlType.Edit)
                    {
                        var val = string.Empty;
                        if (el.TryGetCurrentPattern(ValuePattern.Pattern, out var vpObj) && vpObj is ValuePattern vp)
                            val = Trunc(vp.Current.Value ?? string.Empty, 48);
                        var rect = cur.BoundingRectangle;
                        var id = $"el_{items.Count + 1}";
                        items.Add(new DesktopControlItem(
                            id,
                            Trunc(name, 80),
                            cur.ControlType.ProgrammaticName.Replace("ControlType.", ""),
                            Trunc(cur.AutomationId ?? string.Empty, 48),
                            val,
                            rect.IsEmpty ? 0 : (int)Math.Round(rect.X),
                            rect.IsEmpty ? 0 : (int)Math.Round(rect.Y),
                            rect.IsEmpty ? 0 : (int)Math.Round(rect.Width),
                            rect.IsEmpty ? 0 : (int)Math.Round(rect.Height),
                            cur.IsEnabled,
                            patterns));
                    }
                }

                if (depth < 6)
                {
                    try
                    {
                        var child = walker.GetFirstChild(el);
                        while (child is not null && queue.Count < 240)
                        {
                            queue.Enqueue((child, depth + 1));
                            child = walker.GetNextSibling(child);
                        }
                    }
                    catch (Exception ex) when (ex is ElementNotAvailableException or InvalidOperationException or COMException)
                    {
                    }
                }
            }
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or InvalidOperationException or COMException or OperationCanceledException)
        {
        }
        return items;
    }

    private static bool IsActionableControl(ControlType ct) =>
        ct == ControlType.Button ||
        ct == ControlType.Edit ||
        ct == ControlType.Document ||
        ct == ControlType.ComboBox ||
        ct == ControlType.CheckBox ||
        ct == ControlType.RadioButton ||
        ct == ControlType.TabItem ||
        ct == ControlType.MenuItem ||
        ct == ControlType.ListItem ||
        ct == ControlType.Hyperlink;

    private static string[] ReadPatterns(AutomationElement el)
    {
        var list = new List<string>(4);
        if (el.TryGetCurrentPattern(InvokePattern.Pattern, out _)) list.Add("Invoke");
        if (el.TryGetCurrentPattern(ValuePattern.Pattern, out _)) list.Add("Value");
        if (el.TryGetCurrentPattern(TogglePattern.Pattern, out _)) list.Add("Toggle");
        if (el.TryGetCurrentPattern(SelectionItemPattern.Pattern, out _)) list.Add("Select");
        if (el.TryGetCurrentPattern(ExpandCollapsePattern.Pattern, out _)) list.Add("Expand");
        return list.ToArray();
    }

    private static DesktopWindowSummary ToSummary(DesktopWindow w)
    {
        var b = w.Bounds;
        var proc = (w.Content ?? w.Root).ProcessName;
        return new DesktopWindowSummary((long)w.Root.Handle, proc, w.Title, w.State, b.X, b.Y, b.Width, b.Height);
    }

    private static string Trunc(string s, int maxLen) =>
        s.Length <= maxLen ? s : s[..maxLen];

    public void Dispose()
    {
        if (_disposed) return;
        _disposed = true;
        _windowSub?.Dispose();
        _focusSub?.Dispose();
        lock (_sync)
        {
            _debounceCts?.Cancel();
            _debounceCts?.Dispose();
            _debounceCts = null;
        }
        SaveToDisk();
    }
}
