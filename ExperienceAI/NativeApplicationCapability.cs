using System.IO;
using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text.Json;
using Microsoft.Win32;

namespace ExperienceAI;

internal sealed class NativeApplicationCapability(
    NativeApplicationCatalog catalog,
    NativeSettingsStore settings,
    IProcessStarter processStarter,
    Func<string, CancellationToken, Task<bool>> approve,
    NativeWindowManager? windowManager = null)
{
    private readonly NativeWindowManager _windowManager = windowManager ?? new NativeWindowManager();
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

        var shouldTrackWindow = process is not null || (application!.IsPackaged && _usesLiveProcessStarter);
        process?.Dispose();
        if (!shouldTrackWindow)
            return new CommandReply(command.Id, true, $"Windows accepted the launch request for {application!.Definition.DisplayName}.");

        var activation = await _windowManager.WaitForAndFocusAppAsync(
            application!.Definition.Id, TimeSpan.FromMilliseconds(2500), cancellationToken).ConfigureAwait(false);
        var message = activation.Focused
            ? $"{application.Definition.DisplayName} launched and focused."
            : $"Windows accepted the launch request for {application.Definition.DisplayName}.";
        return new CommandReply(command.Id, true, message,
            Json(new { app = application.Definition.Id, window_focused = activation.Focused }),
            WindowActivationMs: activation.ActivationMs);
    }

    private CommandReply? StartApplicationForCommand(
        RemoteCommand command,
        out ResolvedApplication? application,
        out Process? started)
    {
        application = null;
        started = null;
        if (string.IsNullOrWhiteSpace(command.App) || !NativeApplicationCatalog.AppIds.Contains(command.App))
            return Failure(command, "app must name a supported application.", "invalid_application");
        application = catalog.Resolve(command.App);
        if (application is null)
            return Failure(command, "The application is not installed or its configured executable is unavailable.",
                "application_unavailable");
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
        var app = command.App?.ToLowerInvariant();
        var operation = command.Operation?.ToLowerInvariant();
        if (app is null || !NativeApplicationCatalog.AppIds.Contains(app))
            return Failure(command, "app must name a supported application.", "invalid_application");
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
            var startInfo = new ProcessStartInfo(Path.Combine(Environment.SystemDirectory, "explorer.exe"))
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
            var startInfo = new ProcessStartInfo(Path.Combine(Environment.SystemDirectory, "explorer.exe"))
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

    private static ProcessStartInfo CreateStartInfo(ResolvedApplication application)
    {
        if (application.IsPackaged)
        {
            var packageInfo = new ProcessStartInfo(Path.Combine(Environment.SystemDirectory, "explorer.exe"))
            {
                UseShellExecute = true
            };
            packageInfo.ArgumentList.Add("shell:AppsFolder\\" + application.Definition.AppUserModelId);
            return packageInfo;
        }

        var executable = application.ExecutablePath
            ?? throw new FileNotFoundException("No executable is configured for this application.");
        var startInfo = new ProcessStartInfo(executable)
        {
            UseShellExecute = false,
            WorkingDirectory = Path.GetDirectoryName(executable) ?? Environment.SystemDirectory
        };
        if (application.Definition.Arguments is not null)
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
