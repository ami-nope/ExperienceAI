using System.IO;
using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text.Json;
using System.Windows.Automation;
using Microsoft.Win32;
using Windows.Media.Control;

namespace ExperienceAI;

internal sealed record SpotifyTrackSnapshot(string Title, string Artist, bool IsPlaying);

internal sealed record SpotifyPlayCandidate(
    string Name,
    string ParentContext,
    System.Windows.Rect Bounds,
    System.Windows.Rect WindowBounds);

internal interface ISpotifyPlaybackBackend
{
    Task<bool> TryStartSearchPlaybackAsync(nint spotifyHwnd, string query, CancellationToken cancellationToken);
    Task<bool> TryResumeSpotifyAsync(CancellationToken cancellationToken);
}

internal sealed class Win32SpotifyPlaybackBackend : ISpotifyPlaybackBackend
{
    private static readonly HashSet<string> QueryFillerWords = new(StringComparer.OrdinalIgnoreCase)
    {
        "by", "song", "track", "music", "the", "on", "in", "spotify", "play", "from", "and", "of", "to"
    };

    private static readonly string[] BlockedButtonTerms =
    [
        "add to queue", "queue", "play queue", "now playing", "play/pause", "pause",
        "shuffle", "repeat", "connect", "previous", "next", "your library", "liked songs", "more options"
    ];

    public Task<bool> TryStartSearchPlaybackAsync(nint spotifyHwnd, string query, CancellationToken cancellationToken) =>
        TryStartSearchPlaybackAsync(spotifyHwnd, query, beforeTrack: null, cancellationToken);

    internal async Task<bool> TryStartSearchPlaybackAsync(
        nint spotifyHwnd,
        string query,
        SpotifyTrackSnapshot? beforeTrack,
        CancellationToken cancellationToken)
    {
        beforeTrack ??= await GetCurrentTrackAsync(cancellationToken).ConfigureAwait(false);

        // Give Spotify a moment to begin navigating to the new search page before reading UIA.
        await Task.Delay(350, cancellationToken).ConfigureAwait(false);

        var startTimestamp = Stopwatch.GetTimestamp();
        var deadline = startTimestamp + (long)(4.5 * Stopwatch.Frequency);
        var attemptedCandidates = new HashSet<string>(StringComparer.OrdinalIgnoreCase);

        while (Stopwatch.GetTimestamp() < deadline)
        {
            cancellationToken.ThrowIfCancellationRequested();
            if (spotifyHwnd != 0)
            {
                var elapsedMs = (Stopwatch.GetTimestamp() - startTimestamp) * 1000.0 / Stopwatch.Frequency;
                var allowFallback = elapsedMs >= 1500;
                var best = FindBestPlayButton(spotifyHwnd, query, beforeTrack?.Title, allowFallback, attemptedCandidates);
                if (best is not null)
                {
                    var key = $"{best.Candidate.Name}|{(int)best.Candidate.Bounds.Left}|{(int)best.Candidate.Bounds.Top}";
                    attemptedCandidates.Add(key);

                    var invoked = TryInvokeButton(best.Element);
                    if (invoked && await WaitForTrackSwitchAsync(beforeTrack, query, 650, cancellationToken).ConfigureAwait(false))
                        return true;

                    // Spotify's CEF/React rows sometimes ignore UIA InvokePattern; fall back to a real click.
                    if (TryClickButtonCenter(spotifyHwnd, best.Candidate.Bounds, cancellationToken) &&
                        await WaitForTrackSwitchAsync(beforeTrack, query, 900, cancellationToken).ConfigureAwait(false))
                        return true;
                }
            }
            await Task.Delay(200, cancellationToken).ConfigureAwait(false);
        }

        // Never resume the previous song when a specific new song query was requested.
        return false;
    }

    internal async Task<SpotifyTrackSnapshot?> GetCurrentTrackAsync(CancellationToken cancellationToken)
    {
        try
        {
            cancellationToken.ThrowIfCancellationRequested();
            var manager = await GlobalSystemMediaTransportControlsSessionManager.RequestAsync();
            var session = manager.GetSessions().FirstOrDefault(s =>
                s.SourceAppUserModelId.Contains("Spotify", StringComparison.OrdinalIgnoreCase));
            if (session is null)
                return null;
            var props = await session.TryGetMediaPropertiesAsync();
            var status = session.GetPlaybackInfo().PlaybackStatus;
            return new SpotifyTrackSnapshot(
                props?.Title?.Trim() ?? string.Empty,
                props?.Artist?.Trim() ?? string.Empty,
                status == GlobalSystemMediaTransportControlsSessionPlaybackStatus.Playing);
        }
        catch (Exception ex) when (ex is COMException or InvalidOperationException)
        {
            return null;
        }
    }

    public async Task<bool> TryResumeSpotifyAsync(CancellationToken cancellationToken)
    {
        try
        {
            cancellationToken.ThrowIfCancellationRequested();
            var manager = await GlobalSystemMediaTransportControlsSessionManager.RequestAsync();
            var session = manager.GetSessions().FirstOrDefault(s =>
                s.SourceAppUserModelId.Contains("Spotify", StringComparison.OrdinalIgnoreCase));
            if (session is null)
                return false;
            var status = session.GetPlaybackInfo().PlaybackStatus;
            if (status == GlobalSystemMediaTransportControlsSessionPlaybackStatus.Playing)
                return true;
            return await session.TryPlayAsync();
        }
        catch (Exception ex) when (ex is COMException or InvalidOperationException)
        {
            return false;
        }
    }

    internal static string[] TokenizeQuery(string query)
    {
        if (string.IsNullOrWhiteSpace(query))
            return [];
        var raw = query.ToLowerInvariant().Split(
            [' ', '\t', '-', '_', ',', '.', '(', ')', '[', ']', '"', '\'', '/', '&', ':'],
            StringSplitOptions.RemoveEmptyEntries);
        var tokens = new List<string>(raw.Length);
        foreach (var token in raw)
        {
            if (token.Length >= 2 && !QueryFillerWords.Contains(token) && !tokens.Contains(token))
                tokens.Add(token);
        }
        return tokens.ToArray();
    }

    internal static int ScorePlayCandidate(
        SpotifyPlayCandidate candidate,
        string query,
        string? previousTitle,
        bool allowUnmatchedFallback)
    {
        var bounds = candidate.Bounds;
        if (bounds.IsEmpty || bounds.Width <= 0 || bounds.Height <= 0)
            return 0;

        var window = candidate.WindowBounds;
        if (!window.IsEmpty && window.Width > 0 && window.Height > 0)
        {
            // Exclude bottom player transport bar.
            var playerBarTop = window.Bottom - 115;
            if (bounds.Bottom > playerBarTop || bounds.Top >= playerBarTop)
                return 0;

            // Exclude left Library sidebar.
            var leftSidebarRight = window.Left + Math.Min(260, window.Width * 0.22);
            if (bounds.Right < leftSidebarRight)
                return 0;

            // Exclude right Now Playing / Queue sidebar when window is wide enough to show it.
            if (window.Width >= 900)
            {
                var rightSidebarLeft = window.Right - Math.Min(280, window.Width * 0.24);
                if (bounds.Left > rightSidebarLeft)
                    return 0;
            }
        }

        var name = candidate.Name.Trim();
        if (name.Length == 0)
            return 0;

        foreach (var blocked in BlockedButtonTerms)
        {
            if (name.Contains(blocked, StringComparison.OrdinalIgnoreCase))
                return 0;
        }

        if (!string.Equals(name, "Play", StringComparison.OrdinalIgnoreCase) &&
            !name.StartsWith("Play ", StringComparison.OrdinalIgnoreCase))
            return 0;

        var tokens = TokenizeQuery(query);
        if (!string.IsNullOrWhiteSpace(previousTitle))
        {
            var prev = previousTitle.Trim();
            var queryMatchesPrevious = prev.Length >= 2 &&
                                       (query.Contains(prev, StringComparison.OrdinalIgnoreCase) ||
                                        (tokens.Length > 0 && tokens.All(t => prev.Contains(t, StringComparison.OrdinalIgnoreCase))));
            if (!queryMatchesPrevious && prev.Length >= 2 && name.Contains(prev, StringComparison.OrdinalIgnoreCase))
                return 0;
        }

        var score = 0;
        var nameMatches = 0;
        var context = candidate.ParentContext ?? string.Empty;
        foreach (var token in tokens)
        {
            if (name.Contains(token, StringComparison.OrdinalIgnoreCase))
            {
                score += 40;
                nameMatches++;
            }
            if (context.Contains(token, StringComparison.OrdinalIgnoreCase))
                score += 25;
        }

        var isSongRow = name.StartsWith("Play ", StringComparison.OrdinalIgnoreCase) &&
                        name.Contains(" by ", StringComparison.OrdinalIgnoreCase);
        if (score > 0)
        {
            if (isSongRow)
                score += 25;
            if (tokens.Length > 0 && nameMatches == tokens.Length)
                score += 20;
            return score;
        }

        if (allowUnmatchedFallback && isSongRow)
            return 10;

        return 0;
    }

    internal static bool DidTrackSwitchToQuery(
        SpotifyTrackSnapshot? before,
        SpotifyTrackSnapshot? after,
        string query)
    {
        if (after is null || !after.IsPlaying)
            return false;

        var combined = $"{after.Title} {after.Artist}".Trim();
        var tokens = TokenizeQuery(query);
        if (tokens.Length > 0 && tokens.Any(t => combined.Contains(t, StringComparison.OrdinalIgnoreCase)))
            return true;
        if (tokens.Length == 0 && !string.IsNullOrWhiteSpace(query) &&
            combined.Contains(query.Trim(), StringComparison.OrdinalIgnoreCase))
            return true;

        if (before is not null && !string.IsNullOrWhiteSpace(after.Title) &&
            !string.Equals(before.Title, after.Title, StringComparison.OrdinalIgnoreCase))
            return true;

        return false;
    }

    private async Task<bool> WaitForTrackSwitchAsync(
        SpotifyTrackSnapshot? beforeTrack,
        string query,
        int timeoutMs,
        CancellationToken cancellationToken)
    {
        var deadline = Stopwatch.GetTimestamp() + (long)(timeoutMs / 1000.0 * Stopwatch.Frequency);
        while (Stopwatch.GetTimestamp() < deadline)
        {
            cancellationToken.ThrowIfCancellationRequested();
            var current = await GetCurrentTrackAsync(cancellationToken).ConfigureAwait(false);
            if (DidTrackSwitchToQuery(beforeTrack, current, query))
                return true;
            await Task.Delay(120, cancellationToken).ConfigureAwait(false);
        }
        return false;
    }

    private sealed record ScoredCandidate(AutomationElement Element, SpotifyPlayCandidate Candidate, int Score);

    private static ScoredCandidate? FindBestPlayButton(
        nint hwnd,
        string query,
        string? previousTitle,
        bool allowUnmatchedFallback,
        HashSet<string> excludedKeys)
    {
        try
        {
            var root = AutomationElement.FromHandle(hwnd);
            if (root is null) return null;
            var windowRect = root.Current.BoundingRectangle;
            var buttons = root.FindAll(TreeScope.Descendants,
                new PropertyCondition(AutomationElement.ControlTypeProperty, ControlType.Button));

            ScoredCandidate? best = null;
            foreach (AutomationElement button in buttons)
            {
                try
                {
                    var current = button.Current;
                    if (!current.IsEnabled) continue;
                    var name = current.Name?.Trim() ?? string.Empty;
                    if (name.Length == 0) continue;
                    var bounds = current.BoundingRectangle;
                    var key = $"{name}|{(int)bounds.Left}|{(int)bounds.Top}";
                    if (excludedKeys.Contains(key)) continue;

                    var parentContext = ReadParentContext(button);
                    var candidate = new SpotifyPlayCandidate(name, parentContext, bounds, windowRect);
                    var score = ScorePlayCandidate(candidate, query, previousTitle, allowUnmatchedFallback);
                    if (score > 0 && (best is null || score > best.Score))
                        best = new ScoredCandidate(button, candidate, score);
                }
                catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
                {
                }
            }
            return best;
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
        {
        }
        return null;
    }

    private static string ReadParentContext(AutomationElement element)
    {
        try
        {
            var parts = new List<string>(6);
            var walker = TreeWalker.ControlViewWalker;
            var parent = walker.GetParent(element);
            for (var depth = 0; parent is not null && depth < 2; depth++)
            {
                if (!string.IsNullOrWhiteSpace(parent.Current.Name))
                    parts.Add(parent.Current.Name.Trim());
                var sibling = walker.GetFirstChild(parent);
                for (var count = 0; sibling is not null && count < 6; count++)
                {
                    if (!string.IsNullOrWhiteSpace(sibling.Current.Name))
                        parts.Add(sibling.Current.Name.Trim());
                    sibling = walker.GetNextSibling(sibling);
                }
                parent = walker.GetParent(parent);
            }
            return string.Join(' ', parts);
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
        {
            return string.Empty;
        }
    }

    private static bool TryInvokeButton(AutomationElement button)
    {
        try
        {
            if (button.TryGetCurrentPattern(InvokePattern.Pattern, out var patternObj) &&
                patternObj is InvokePattern invoke)
            {
                invoke.Invoke();
                return true;
            }
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
        {
        }
        return false;
    }

    private static bool TryClickButtonCenter(nint hwnd, System.Windows.Rect bounds, CancellationToken cancellationToken)
    {
        cancellationToken.ThrowIfCancellationRequested();
        if (bounds.IsEmpty || bounds.Width <= 0 || bounds.Height <= 0)
            return false;

        var window = DesktopWindows.Read(hwnd);
        if (window is null || !DesktopWindows.TryBringToForeground(window))
            return false;

        var x = (int)Math.Round(bounds.Left + bounds.Width / 2.0);
        var y = (int)Math.Round(bounds.Top + bounds.Height / 2.0);
        if (!SetCursorPos(x, y))
            return false;

        var down = new MouseInputEvent { Type = 0, Mouse = new MouseData { Flags = 0x0002 } };
        var up = new MouseInputEvent { Type = 0, Mouse = new MouseData { Flags = 0x0004 } };
        return SendInput(2, [down, up], Marshal.SizeOf<MouseInputEvent>()) == 2;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct MouseInputEvent
    {
        public uint Type;
        public MouseData Mouse;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct MouseData
    {
        public int X;
        public int Y;
        public uint Data;
        public uint Flags;
        public uint Time;
        public nuint ExtraInfo;
    }

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetCursorPos(int x, int y);

    [DllImport("user32.dll", SetLastError = true)]
    private static extern uint SendInput(uint count, MouseInputEvent[] inputs, int size);
}

internal sealed class NativeApplicationCapability(
    NativeApplicationCatalog catalog,
    NativeSettingsStore settings,
    IProcessStarter processStarter,
    Func<string, CancellationToken, Task<bool>> approve,
    NativeWindowManager? windowManager = null,
    ISpotifyPlaybackBackend? spotifyPlayback = null)
{
    private readonly NativeWindowManager _windowManager = windowManager ?? new NativeWindowManager();
    private readonly ISpotifyPlaybackBackend _spotifyPlayback = spotifyPlayback ?? new Win32SpotifyPlaybackBackend();
    private readonly bool _usesLiveProcessStarter = processStarter is SystemProcessStarter;
    private static readonly IReadOnlyDictionary<string, string> Websites =
        new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase)
        {
            ["google"] = "https://www.google.com/",
            ["youtube"] = "https://www.youtube.com/",
            ["twitch"] = "https://www.twitch.tv/",
            ["chatgpt"] = "https://chatgpt.com/"
        };

    internal CommandReply ListApplications(RemoteCommand command) =>
        new(command.Id, true, "Supported installed applications listed.",
            Json(catalog.DiscoverInstalled(command.Refresh == true)));

    internal CommandReply Launch(RemoteCommand command)
    {
        var result = StartApplicationForCommand(command, out var application, out var process);
        if (result is not null)
            return result;
        process?.Dispose();
        return new CommandReply(command.Id, true, $"Windows accepted the launch request for {application!.Definition.DisplayName}.");
    }

    internal async Task<CommandReply> LaunchAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var error = StartApplicationForCommand(command, out var application, out var process);
        if (error is not null)
            return error;

        var shouldTrackWindow = process is not null || ((application!.IsPackaged || application.LaunchViaShell) && _usesLiveProcessStarter);
        process?.Dispose();
        if (!shouldTrackWindow)
            return new CommandReply(command.Id, true, $"Windows accepted the launch request for {application!.Definition.DisplayName}.");

        var activation = application!.IsDynamic
            ? await _windowManager.WaitForAndFocusTitleAsync(
                application.Definition.DisplayName, TimeSpan.FromMilliseconds(2500), cancellationToken).ConfigureAwait(false)
            : await _windowManager.WaitForAndFocusAppAsync(
                application.Definition.Id, TimeSpan.FromMilliseconds(2500), cancellationToken).ConfigureAwait(false);
        var message = activation.Focused
            ? $"{application.Definition.DisplayName} launched and focused."
            : $"Windows accepted the launch request for {application.Definition.DisplayName}.";
        return new CommandReply(command.Id, true, message,
            Json(new { app = application.Definition.Id, display_name = application.Definition.DisplayName, window_focused = activation.Focused }),
            WindowActivationMs: activation.ActivationMs);
    }

    private CommandReply? StartApplicationForCommand(
        RemoteCommand command,
        out ResolvedApplication? application,
        out Process? started)
    {
        application = null;
        started = null;
        var rawApp = command.App?.Trim();
        if (string.IsNullOrWhiteSpace(rawApp) || rawApp.Length > 64 || NativeApplicationCatalog.IsBlockedAppName(rawApp))
            return Failure(command, "app must name a safe installed application.", "invalid_application");

        application = NativeApplicationCatalog.AppIds.Contains(rawApp)
            ? catalog.Resolve(rawApp)
            : catalog.ResolveInstalledByName(rawApp);
        if (application is null)
            return Failure(command, $"{rawApp} is not installed on PC.", "application_unavailable");
        try
        {
            started = processStarter.Start(CreateStartInfo(application));
            return null;
        }
        catch (Win32Exception ex)
        {
            return Failure(command, "Windows could not launch the application: " + ex.Message, "application_launch_failed");
        }
        catch (InvalidOperationException ex)
        {
            return Failure(command, "Windows could not launch the application: " + ex.Message, "application_launch_failed");
        }
        catch (FileNotFoundException)
        {
            return Failure(command, "The configured application executable no longer exists.", "application_unavailable");
        }
    }

    internal async Task<CommandReply> ManageAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var app = command.App?.Trim();
        var operation = command.Operation?.ToLowerInvariant();
        if (string.IsNullOrWhiteSpace(app) || !NativeApplicationCatalog.IsSafeAppName(app))
            return Failure(command, "app must name a supported application.", "invalid_application");
        if (NativeApplicationCatalog.AppIds.Contains(app))
            app = app.ToLowerInvariant();
        if (operation is not ("focus" or "restore" or "minimize" or "minimise" or "maximize" or "close"))
            return Failure(command, "operation must be focus, restore, minimize, maximize, or close.", "invalid_application_operation");

        _ = approve; // Graceful close runs automatically in V3; only critical power actions require local approval.
        return await _windowManager.ExecuteActionAsync(new RemoteCommand
        {
            Id = command.Id,
            Command = "window_action",
            App = app,
            Operation = operation == "minimise" ? "minimize" : operation,
            WindowTitle = command.WindowTitle
        }, cancellationToken).ConfigureAwait(false);
    }

    internal CommandReply OpenUrl(RemoteCommand command)
    {
        if (!TryHttpUrl(command.Url, out var url))
            return Failure(command, "url must be an absolute HTTP or HTTPS address without embedded credentials.", "invalid_url");
        return OpenBrowser(command, command.Browser, url);
    }

    internal CommandReply SearchWeb(RemoteCommand command)
    {
        var engine = command.Engine?.ToLowerInvariant();
        if (engine is not ("google" or "youtube"))
            return Failure(command, "engine must be google or youtube.", "invalid_search_engine");
        if (string.IsNullOrWhiteSpace(command.Query) || command.Query.Length > 512)
            return Failure(command, "query must contain 1-512 characters.", "invalid_search_query");
        var encoded = Uri.EscapeDataString(command.Query.Trim());
        var url = engine == "google"
            ? new Uri("https://www.google.com/search?q=" + encoded)
            : new Uri("https://www.youtube.com/results?search_query=" + encoded);
        return OpenBrowser(command, command.Browser, url);
    }

    internal CommandReply OpenWebsite(RemoteCommand command)
    {
        if (command.Target is null || !Websites.TryGetValue(command.Target, out var address))
            return Failure(command, "target must be google, youtube, twitch, or chatgpt.", "invalid_website");
        return OpenBrowser(command, command.Browser, new Uri(address));
    }

    internal CommandReply SpotifySearch(RemoteCommand command)
    {
        if (string.IsNullOrWhiteSpace(command.Query) || command.Query.Length > 512)
            return Failure(command, "query must contain 1-512 characters.", "invalid_search_query");
        try
        {
            var uri = "spotify:search:" + Uri.EscapeDataString(command.Query.Trim());
            _ = processStarter.Start(new ProcessStartInfo(uri) { UseShellExecute = true });
            return new CommandReply(command.Id, true,
                "Spotify search was handed to the installed Spotify application; its sign-in and playback rules apply.");
        }
        catch (Win32Exception)
        {
            return Failure(command, "Spotify's application URI is not registered. Install or configure Spotify first.",
                "spotify_unavailable");
        }
        catch (InvalidOperationException ex)
        {
            return Failure(command, "Windows could not open Spotify search: " + ex.Message, "spotify_unavailable");
        }
    }

    internal async Task<CommandReply> SpotifyPlayAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var query = command.Query?.Trim() ?? string.Empty;
        if (query.Length > 512)
            return Failure(command, "query must contain at most 512 characters.", "invalid_search_query");

        if (query.Length == 0)
        {
            var launch = await LaunchAsync(new RemoteCommand
            {
                Id = command.Id,
                Command = "launch_application",
                App = "spotify"
            }, cancellationToken).ConfigureAwait(false);
            if (!launch.Ok)
                return Failure(command, "Spotify is not installed or unavailable on PC.", "spotify_unavailable");

            var resumed = await _spotifyPlayback.TryResumeSpotifyAsync(cancellationToken).ConfigureAwait(false);
            return new CommandReply(command.Id, true,
                resumed ? "Playing on Spotify." : "Spotify opened; press play if needed.",
                Json(new { playing = resumed }),
                WindowActivationMs: launch.WindowActivationMs);
        }

        SpotifyTrackSnapshot? beforeTrack = null;
        if (_usesLiveProcessStarter && _spotifyPlayback is Win32SpotifyPlaybackBackend liveBackend)
            beforeTrack = await liveBackend.GetCurrentTrackAsync(cancellationToken).ConfigureAwait(false);

        try
        {
            var uri = "spotify:search:" + Uri.EscapeDataString(query);
            using var started = processStarter.Start(new ProcessStartInfo(uri) { UseShellExecute = true });
        }
        catch (Win32Exception)
        {
            return Failure(command, "Spotify is not installed or URI unregistered.", "spotify_unavailable");
        }
        catch (InvalidOperationException ex)
        {
            return Failure(command, "Windows could not open Spotify: " + ex.Message, "spotify_unavailable");
        }

        long? activationMs = null;
        nint spotifyHwnd = 0;
        if (_usesLiveProcessStarter)
        {
            var activation = await _windowManager.WaitForAndFocusAppAsync(
                "spotify", TimeSpan.FromMilliseconds(4000), cancellationToken).ConfigureAwait(false);
            activationMs = activation.ActivationMs;
            spotifyHwnd = activation.Window?.Root.Handle ?? 0;
        }

        var playing = _spotifyPlayback is Win32SpotifyPlaybackBackend win32Backend
            ? await win32Backend.TryStartSearchPlaybackAsync(spotifyHwnd, query, beforeTrack, cancellationToken).ConfigureAwait(false)
            : await _spotifyPlayback.TryStartSearchPlaybackAsync(spotifyHwnd, query, cancellationToken).ConfigureAwait(false);
        var message = playing
            ? $"Playing {query} on Spotify."
            : $"Opened Spotify search for {query}; could not confirm playback started.";
        return new CommandReply(command.Id, true, message,
            Json(new { query, playing }),
            WindowActivationMs: activationMs);
    }

    internal CommandReply OpenFolder(RemoteCommand command)
    {
        if (!TryFolder(command.Folder, out var folder))
            return Failure(command, "folder must be a supported Windows location or configured.", "invalid_folder");
        if (!Directory.Exists(folder))
            return Failure(command, "The selected folder does not exist.", "folder_unavailable");
        if (string.Equals(command.Operation, "list", StringComparison.OrdinalIgnoreCase))
            return ListFolderContents(command, folder);
        try
        {
            var startInfo = new ProcessStartInfo(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.Windows), "explorer.exe"))
            {
                UseShellExecute = false
            };
            startInfo.ArgumentList.Add(folder);
            using var process = processStarter.Start(startInfo);
            return new CommandReply(command.Id, true, "Windows accepted the File Explorer request.");
        }
        catch (Win32Exception ex)
        {
            return Failure(command, "Windows could not open File Explorer: " + ex.Message, "folder_open_failed");
        }
    }

    internal async Task<CommandReply> OpenFolderAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        if (!TryFolder(command.Folder, out var folder))
            return Failure(command, "folder must be a supported Windows location or configured.", "invalid_folder");
        if (!Directory.Exists(folder))
            return Failure(command, "The selected folder does not exist.", "folder_unavailable");
        var operation = string.IsNullOrWhiteSpace(command.Operation) ? "open" : command.Operation.ToLowerInvariant();
        if (operation == "list")
            return ListFolderContents(command, folder);
        if (operation != "open")
            return Failure(command, "operation must be open or list.", "invalid_folder_operation");
        try
        {
            var startInfo = new ProcessStartInfo(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.Windows), "explorer.exe"))
            {
                UseShellExecute = false
            };
            startInfo.ArgumentList.Add(folder);
            using var process = processStarter.Start(startInfo);
            if (process is null)
                return new CommandReply(command.Id, true, "Windows accepted the File Explorer request.");
            var folderName = Path.GetFileName(folder.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar));
            long? activationMs = null;
            if (!string.IsNullOrWhiteSpace(folderName))
            {
                var activation = await _windowManager.WaitForAndFocusTitleAsync(
                    folderName, TimeSpan.FromMilliseconds(1500), cancellationToken).ConfigureAwait(false);
                activationMs = activation.ActivationMs;
            }
            return new CommandReply(command.Id, true, "Windows accepted the File Explorer request.",
                WindowActivationMs: activationMs);
        }
        catch (Win32Exception ex)
        {
            return Failure(command, "Windows could not open File Explorer: " + ex.Message, "folder_open_failed");
        }
    }

    private static CommandReply ListFolderContents(RemoteCommand command, string folder)
    {
        try
        {
            var entries = Directory.EnumerateFileSystemEntries(folder)
                .Take(100)
                .Select(path =>
                {
                    var isDir = Directory.Exists(path);
                    long? size = null;
                    if (!isDir)
                    {
                        try { size = new FileInfo(path).Length; } catch (IOException) { }
                    }
                    return new { name = Path.GetFileName(path), is_directory = isDir, size_bytes = size };
                })
                .OrderByDescending(item => item.is_directory)
                .ThenBy(item => item.name, StringComparer.OrdinalIgnoreCase)
                .ToArray();
            return new CommandReply(command.Id, true, $"{entries.Length} items listed.", Json(entries));
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException)
        {
            return Failure(command, "Windows could not list the folder: " + ex.Message, "folder_list_failed");
        }
    }

    internal async Task<CommandReply> OpenUrlAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        if (!TryHttpUrl(command.Url, out var url))
            return Failure(command, "url must be an absolute HTTP or HTTPS address without embedded credentials.", "invalid_url");
        return await OpenBrowserAsync(command, command.Browser, url, cancellationToken).ConfigureAwait(false);
    }

    internal async Task<CommandReply> SearchWebAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var engine = command.Engine?.ToLowerInvariant();
        if (engine is not ("google" or "youtube"))
            return Failure(command, "engine must be google or youtube.", "invalid_search_engine");
        if (string.IsNullOrWhiteSpace(command.Query) || command.Query.Length > 512)
            return Failure(command, "query must contain 1-512 characters.", "invalid_search_query");
        var encoded = Uri.EscapeDataString(command.Query.Trim());
        var url = engine == "google"
            ? new Uri("https://www.google.com/search?q=" + encoded)
            : new Uri("https://www.youtube.com/results?search_query=" + encoded);
        return await OpenBrowserAsync(command, command.Browser, url, cancellationToken).ConfigureAwait(false);
    }

    internal async Task<CommandReply> OpenWebsiteAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        if (command.Target is null || !Websites.TryGetValue(command.Target, out var address))
            return Failure(command, "target must be google, youtube, twitch, or chatgpt.", "invalid_website");
        return await OpenBrowserAsync(command, command.Browser, new Uri(address), cancellationToken).ConfigureAwait(false);
    }

    private async Task<CommandReply> OpenBrowserAsync(
        RemoteCommand command,
        string? browser,
        Uri url,
        CancellationToken cancellationToken)
    {
        var reply = OpenBrowser(command, browser, url);
        if (!reply.Ok || !_usesLiveProcessStarter)
            return reply;

        var browserId = string.IsNullOrWhiteSpace(browser) ? "default" : browser.ToLowerInvariant();
        if (browserId is "chrome" or "brave" or "edge" or "firefox")
        {
            var activation = await _windowManager.WaitForAndFocusAppAsync(
                browserId, TimeSpan.FromMilliseconds(1500), cancellationToken).ConfigureAwait(false);
            return reply with { WindowActivationMs = activation.ActivationMs };
        }
        return reply;
    }

    private CommandReply OpenBrowser(RemoteCommand command, string? browser, Uri url)
    {
        var browserId = string.IsNullOrWhiteSpace(browser) ? "default" : browser.ToLowerInvariant();
        if (browserId == "default")
        {
            try
            {
                _ = processStarter.Start(new ProcessStartInfo(url.AbsoluteUri) { UseShellExecute = true });
                return new CommandReply(command.Id, true, "Windows accepted the validated web address.");
            }
            catch (Win32Exception ex)
            {
                return Failure(command, "Windows could not open the default browser: " + ex.Message, "browser_unavailable");
            }
        }
        if (browserId is not ("chrome" or "brave" or "edge" or "firefox"))
            return Failure(command, "browser must be default, chrome, brave, edge, or firefox.", "invalid_browser");
        var application = catalog.Resolve(browserId);
        if (application is null)
            return Failure(command, "The requested browser is not installed or configured.", "browser_unavailable");
        try
        {
            var startInfo = CreateStartInfo(application);
            startInfo.ArgumentList.Add("--new-window");
            startInfo.ArgumentList.Add(url.AbsoluteUri);
            _ = processStarter.Start(startInfo);
            return new CommandReply(command.Id, true, $"Windows accepted the address in {application.Definition.DisplayName}.");
        }
        catch (Win32Exception ex)
        {
            return Failure(command, "Windows could not open the requested browser: " + ex.Message, "browser_launch_failed");
        }
        catch (InvalidOperationException ex)
        {
            return Failure(command, "Windows could not open the requested browser: " + ex.Message, "browser_launch_failed");
        }
    }

    private bool TryFolder(string? requested, out string path)
    {
        var documents = Environment.GetFolderPath(Environment.SpecialFolder.MyDocuments);
        path = requested?.ToLowerInvariant() switch
        {
            "desktop" => Environment.GetFolderPath(Environment.SpecialFolder.DesktopDirectory),
            "documents" => documents,
            "downloads" => Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), "Downloads"),
            "pictures" => Environment.GetFolderPath(Environment.SpecialFolder.MyPictures),
            "music" => Environment.GetFolderPath(Environment.SpecialFolder.MyMusic),
            "videos" => Environment.GetFolderPath(Environment.SpecialFolder.MyVideos),
            "configured" => settings.Current.DocumentFolder,
            _ => ""
        };
        return path.Length > 0;
    }

    private static bool TryHttpUrl(string? value, out Uri url)
    {
        url = null!;
        if (value is not { Length: <= 2048 } ||
            !Uri.TryCreate(value, UriKind.Absolute, out var parsed) ||
            parsed is null ||
            (parsed.Scheme != Uri.UriSchemeHttp && parsed.Scheme != Uri.UriSchemeHttps) ||
            string.IsNullOrWhiteSpace(parsed.Host) || parsed.UserInfo.Length != 0)
            return false;
        url = parsed;
        return true;
    }

    internal static ProcessStartInfo CreateStartInfo(ResolvedApplication application)
    {
        if (!string.IsNullOrWhiteSpace(application.ProtocolUri))
            return new ProcessStartInfo(application.ProtocolUri) { UseShellExecute = true };

        if (application.IsPackaged)
        {
            var packageInfo = new ProcessStartInfo(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.Windows), "explorer.exe"))
            {
                UseShellExecute = false
            };
            packageInfo.ArgumentList.Add("shell:AppsFolder\\" + application.Definition.AppUserModelId);
            return packageInfo;
        }

        var executable = application.ExecutablePath
            ?? throw new FileNotFoundException("No executable is configured for this application.");
        var useShell = application.LaunchViaShell ||
                       executable.EndsWith(".lnk", StringComparison.OrdinalIgnoreCase) ||
                       executable.Contains(@"\Microsoft\WindowsApps\", StringComparison.OrdinalIgnoreCase);
        var startInfo = new ProcessStartInfo(executable)
        {
            UseShellExecute = useShell,
            WorkingDirectory = useShell ? string.Empty : (Path.GetDirectoryName(executable) ?? Environment.SystemDirectory)
        };
        if (!useShell && application.Definition.Arguments is not null)
            foreach (var argument in application.Definition.Arguments)
                startInfo.ArgumentList.Add(argument);
        return startInfo;
    }

    private void StartApplication(ResolvedApplication application) =>
        _ = processStarter.Start(CreateStartInfo(application));

    private static bool MatchesApplication(DesktopWindow window, string app)
    {
        var definition = NativeApplicationCatalog.Definitions.First(item => item.Id == app);
        var process = window.Content ?? window.Root;
        if (string.Equals(process.ProcessName, definition.ProcessName, StringComparison.OrdinalIgnoreCase))
            return true;
        return app switch
        {
            "calculator" => string.Equals(process.Package, "Microsoft.WindowsCalculator_8wekyb3d8bbwe",
                StringComparison.OrdinalIgnoreCase),
            "notepad" => process.Package.Contains("WindowsNotepad", StringComparison.OrdinalIgnoreCase),
            "spotify" => process.Package.Contains("Spotify", StringComparison.OrdinalIgnoreCase),
            _ => false
        };
    }

    private static string GetDisplayName(string app) =>
        NativeApplicationCatalog.Definitions.First(item => item.Id == app).DisplayName;

    private static JsonElement Json<T>(T value) => JsonSerializer.SerializeToElement(value);

    private static CommandReply Failure(RemoteCommand command, string message, string code) =>
        new(command.Id, false, message, ErrorCode: code);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetForegroundWindow(nint hwnd);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool ShowWindow(nint hwnd, int command);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool PostMessage(nint hwnd, uint message, nint wParam, nint lParam);
}
