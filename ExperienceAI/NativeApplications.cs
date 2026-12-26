using System.IO;
using System.Diagnostics;
using Microsoft.Win32;

namespace ExperienceAI;

internal sealed record NativeApplicationDefinition(
    string Id,
    string DisplayName,
    string Executable,
    string ProcessName,
    IReadOnlyList<string> Candidates,
    string? AppUserModelId = null,
    IReadOnlyList<string>? Arguments = null);

internal sealed record NativeApplicationInfo(string Id, string DisplayName, string? ExecutablePath, bool Installed);

internal sealed record ResolvedApplication(
    NativeApplicationDefinition Definition,
    string? ExecutablePath,
    bool IsPackaged,
    bool LaunchViaShell = false,
    string? ProtocolUri = null,
    bool IsDynamic = false);

internal interface IProcessStarter
{
    Process? Start(ProcessStartInfo startInfo);
}

internal sealed class SystemProcessStarter : IProcessStarter
{
    public Process? Start(ProcessStartInfo startInfo) => Process.Start(startInfo);
}

internal sealed class NativeApplicationCatalog
{
    private static readonly string ProgramFiles = Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles);
    private static readonly string ProgramFilesX86 = Environment.GetFolderPath(Environment.SpecialFolder.ProgramFilesX86);
    private static readonly string LocalAppData = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
    private static readonly string RoamingAppData = Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData);
    private readonly NativeSettingsStore _settings;
    private readonly IReadOnlyList<string> _extraStartMenuDirs;
    private readonly IReadOnlyList<NativeApplicationDefinition> _definitions;
    private readonly object _sync = new();
    private DateTimeOffset _discoveredAt;
    private IReadOnlyList<NativeApplicationInfo> _discovery = [];

    private static readonly HashSet<string> BlockedAppNames = new(StringComparer.OrdinalIgnoreCase)
    {
        "cmd", "cmd.exe", "powershell", "powershell.exe", "pwsh", "pwsh.exe",
        "conhost", "conhost.exe", "wt", "wt.exe", "windowsterminal", "windowsterminal.exe",
        "terminal", "windows terminal", "bash", "bash.exe", "wsl", "wsl.exe",
        "regedit", "regedit.exe", "mmc", "mmc.exe", "taskmgr", "taskmgr.exe", "task manager",
        "mshta", "mshta.exe", "wscript", "wscript.exe", "cscript", "cscript.exe",
        "rundll32", "rundll32.exe", "msiexec", "msiexec.exe", "ssh", "ssh.exe",
        "control", "control panel", "shutdown", "restart", "format", "diskpart"
    };

    internal static IReadOnlySet<string> AppIds { get; } = new HashSet<string>(
        ["chrome", "brave", "edge", "firefox", "valorant", "riot_client", "spotify", "obs",
            "discord", "vscode", "antigravity", "word", "notepad", "calculator"],
        StringComparer.OrdinalIgnoreCase);

    internal static IReadOnlyList<NativeApplicationDefinition> Definitions { get; } =
    [
        new("chrome", "Google Chrome", "chrome.exe", "chrome",
            [Path.Combine(ProgramFiles, "Google", "Chrome", "Application", "chrome.exe"),
             Path.Combine(ProgramFilesX86, "Google", "Chrome", "Application", "chrome.exe"),
             Path.Combine(LocalAppData, "Google", "Chrome", "Application", "chrome.exe")]),
        new("brave", "Brave", "brave.exe", "brave",
            [Path.Combine(ProgramFiles, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
             Path.Combine(ProgramFilesX86, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
             Path.Combine(LocalAppData, "BraveSoftware", "Brave-Browser", "Application", "brave.exe")]),
        new("edge", "Microsoft Edge", "msedge.exe", "msedge",
            [Path.Combine(ProgramFiles, "Microsoft", "Edge", "Application", "msedge.exe"),
             Path.Combine(ProgramFilesX86, "Microsoft", "Edge", "Application", "msedge.exe")]),
        new("firefox", "Mozilla Firefox", "firefox.exe", "firefox",
            [Path.Combine(ProgramFiles, "Mozilla Firefox", "firefox.exe"),
             Path.Combine(ProgramFilesX86, "Mozilla Firefox", "firefox.exe")]),
        new("valorant", "VALORANT", "RiotClientServices.exe", "RiotClientServices",
            [Path.Combine(ProgramFilesX86, "Riot Games", "Riot Client", "RiotClientServices.exe"),
             Path.Combine(ProgramFiles, "Riot Games", "Riot Client", "RiotClientServices.exe")],
            Arguments: ["--launch-product=valorant", "--launch-patchline=live"]),
        new("riot_client", "Riot Client", "RiotClientServices.exe", "RiotClientServices",
            [Path.Combine(ProgramFilesX86, "Riot Games", "Riot Client", "RiotClientServices.exe"),
             Path.Combine(ProgramFiles, "Riot Games", "Riot Client", "RiotClientServices.exe")]),
        new("spotify", "Spotify", "Spotify.exe", "Spotify",
            [Path.Combine(RoamingAppData, "Spotify", "Spotify.exe"),
             Path.Combine(LocalAppData, "Microsoft", "WindowsApps", "Spotify.exe")],
            "SpotifyAB.SpotifyMusic_zpdnekdrzrea0!Spotify"),
        new("obs", "OBS Studio", "obs64.exe", "obs64",
            [Path.Combine(ProgramFiles, "obs-studio", "bin", "64bit", "obs64.exe"),
             Path.Combine(ProgramFilesX86, "obs-studio", "bin", "64bit", "obs64.exe")]),
        new("discord", "Discord", "Discord.exe", "Discord",
            [Path.Combine(LocalAppData, "Discord", "Discord.exe")]),
        new("vscode", "Visual Studio Code", "Code.exe", "Code",
            [Path.Combine(ProgramFiles, "Microsoft VS Code", "Code.exe"),
             Path.Combine(ProgramFilesX86, "Microsoft VS Code", "Code.exe"),
             Path.Combine(LocalAppData, "Programs", "Microsoft VS Code", "Code.exe")]),
        new("antigravity", "Antigravity", "Antigravity.exe", "Antigravity",
            [Path.Combine(LocalAppData, "Programs", "Antigravity", "Antigravity.exe"),
             Path.Combine(ProgramFiles, "Antigravity", "Antigravity.exe")]),
        new("word", "Microsoft Word", "WINWORD.EXE", "WINWORD",
            [Path.Combine(ProgramFiles, "Microsoft Office", "root", "Office16", "WINWORD.EXE"),
             Path.Combine(ProgramFilesX86, "Microsoft Office", "root", "Office16", "WINWORD.EXE"),
             Path.Combine(ProgramFiles, "Microsoft Office", "Office16", "WINWORD.EXE")]),
        new("notepad", "Notepad", "notepad.exe", "Notepad",
            [Path.Combine(LocalAppData, "Microsoft", "WindowsApps", "notepad.exe"),
             Path.Combine(Environment.SystemDirectory, "notepad.exe")],
            "Microsoft.WindowsNotepad_8wekyb3d8bbwe!App"),
        new("calculator", "Calculator", "calc.exe", "CalculatorApp",
            [Path.Combine(Environment.SystemDirectory, "calc.exe")],
            "Microsoft.WindowsCalculator_8wekyb3d8bbwe!App")
    ];

    internal NativeApplicationCatalog(
        NativeSettingsStore settings,
        IReadOnlyList<string>? extraStartMenuDirs = null,
        IReadOnlyList<NativeApplicationDefinition>? definitions = null)
    {
        _settings = settings;
        _extraStartMenuDirs = extraStartMenuDirs ?? [];
        _definitions = definitions ?? Definitions;
        _settings.Changed += InvalidateDiscovery;
    }

    internal static bool IsBlockedAppName(string name)
    {
        var trimmed = name.Trim();
        if (BlockedAppNames.Contains(trimmed))
            return true;
        var stem = Path.GetFileNameWithoutExtension(trimmed);
        return BlockedAppNames.Contains(stem);
    }

    internal static bool IsSafeAppName(string name)
    {
        var trimmed = name.Trim();
        if (trimmed.Length is 0 or > 64 || IsBlockedAppName(trimmed))
            return false;
        if (AppIds.Contains(trimmed))
            return true;
        foreach (var ch in trimmed)
        {
            if (!(char.IsLetterOrDigit(ch) || ch is ' ' or '.' or '_' or '-' or '+'))
                return false;
        }
        return true;
    }

    internal IReadOnlyList<NativeApplicationInfo> DiscoverInstalled(bool forceRefresh = false)
    {
        lock (_sync)
        {
            if (!forceRefresh && DateTimeOffset.UtcNow - _discoveredAt < TimeSpan.FromMinutes(5))
                return _discovery;
            _discovery = _definitions
                .Select(definition =>
                {
                    var resolved = Resolve(definition);
                    return new NativeApplicationInfo(
                        definition.Id, definition.DisplayName, resolved?.ExecutablePath,
                        resolved is not null);
                })
                .ToArray();
            _discoveredAt = DateTimeOffset.UtcNow;
            return _discovery;
        }
    }

    internal ResolvedApplication? Resolve(string id)
    {
        var definition = _definitions.FirstOrDefault(candidate =>
            string.Equals(candidate.Id, id, StringComparison.OrdinalIgnoreCase));
        if (definition is null)
            return null;
        return Resolve(definition);
    }

    internal ResolvedApplication? ResolveInstalledByName(string appName)
    {
        if (string.IsNullOrWhiteSpace(appName))
            return null;
        var trimmed = appName.Trim();
        if (trimmed.Length > 64 || trimmed.Contains('/') || trimmed.Contains('\\') ||
            trimmed.Contains(':') || trimmed.Contains("..", StringComparison.Ordinal))
            return null;
        if (IsBlockedAppName(trimmed))
            return null;

        // 1. Registry App Paths for <name>.exe
        var exeName = trimmed.EndsWith(".exe", StringComparison.OrdinalIgnoreCase) ? trimmed : trimmed + ".exe";
        if (!exeName.Contains(' '))
        {
            var fromRegistry = FindAppPath(exeName);
            if (fromRegistry is not null && !IsNetworkPath(fromRegistry) && !IsBlockedAppName(Path.GetFileName(fromRegistry)))
            {
                var def = new NativeApplicationDefinition(trimmed.ToLowerInvariant(), trimmed, Path.GetFileName(fromRegistry),
                    Path.GetFileNameWithoutExtension(fromRegistry), []);
                return new ResolvedApplication(def, fromRegistry, false, IsDynamic: true);
            }
        }

        // 2. Common per-user install folders (e.g. Obsidian, Telegram, Notion, Slack)
        var compact = trimmed.Replace(" ", "", StringComparison.Ordinal);
        foreach (var root in new[] { Path.Combine(LocalAppData, "Programs"), LocalAppData })
        {
            foreach (var folderName in new[] { trimmed, compact })
            {
                var dir = Path.Combine(root, folderName);
                if (!Directory.Exists(dir)) continue;
                var candidate = Path.Combine(dir, folderName + ".exe");
                if (File.Exists(candidate) && !IsNetworkPath(candidate) && !IsBlockedAppName(Path.GetFileName(candidate)))
                {
                    var def = new NativeApplicationDefinition(trimmed.ToLowerInvariant(), trimmed, Path.GetFileName(candidate),
                        Path.GetFileNameWithoutExtension(candidate), []);
                    return new ResolvedApplication(def, candidate, false, IsDynamic: true);
                }
            }
        }

        // 3. Start Menu shortcuts (.lnk)
        var shortcutDirs = new List<string>(_extraStartMenuDirs);
        if (_extraStartMenuDirs.Count == 0)
        {
            shortcutDirs.Add(Path.Combine(RoamingAppData, "Microsoft", "Windows", "Start Menu", "Programs"));
            shortcutDirs.Add(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.CommonApplicationData),
                "Microsoft", "Windows", "Start Menu", "Programs"));
        }

        string? exactMatch = null;
        string? prefixMatch = null;
        foreach (var dir in shortcutDirs)
        {
            if (!Directory.Exists(dir)) continue;
            SearchShortcuts(dir, trimmed, 0, ref exactMatch, ref prefixMatch);
            if (exactMatch is not null) break;
        }
        var shortcut = exactMatch ?? prefixMatch;
        if (shortcut is not null && !IsNetworkPath(shortcut))
        {
            var displayName = Path.GetFileNameWithoutExtension(shortcut);
            if (IsBlockedAppName(displayName))
                return null;
            var def = new NativeApplicationDefinition(trimmed.ToLowerInvariant(), displayName,
                Path.GetFileName(shortcut), displayName, []);
            return new ResolvedApplication(def, shortcut, false, LaunchViaShell: true, IsDynamic: true);
        }

        return null;
    }

    private static void SearchShortcuts(string directory, string target, int depth, ref string? exactMatch, ref string? prefixMatch)
    {
        if (depth > 4 || exactMatch is not null)
            return;
        try
        {
            foreach (var file in Directory.EnumerateFiles(directory, "*.lnk"))
            {
                var name = Path.GetFileNameWithoutExtension(file);
                if (IsBlockedAppName(name)) continue;
                if (string.Equals(name, target, StringComparison.OrdinalIgnoreCase))
                {
                    exactMatch = file;
                    return;
                }
                if (prefixMatch is null &&
                    (name.StartsWith(target + " ", StringComparison.OrdinalIgnoreCase) ||
                     name.StartsWith(target + "-", StringComparison.OrdinalIgnoreCase)))
                {
                    prefixMatch = file;
                }
            }
            foreach (var sub in Directory.EnumerateDirectories(directory))
            {
                SearchShortcuts(sub, target, depth + 1, ref exactMatch, ref prefixMatch);
                if (exactMatch is not null) return;
            }
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException)
        {
        }
    }

    private static bool IsNetworkPath(string path) =>
        path.StartsWith(@"\\", StringComparison.Ordinal);

    internal static bool IsWindowsAppsPackagePath(string path) =>
        path.Contains(@"\Program Files\WindowsApps\", StringComparison.OrdinalIgnoreCase);

    private static bool IsProtocolRegistered(string scheme)
    {
        try
        {
            using var key = Registry.ClassesRoot.OpenSubKey(scheme);
            return key is not null;
        }
        catch (Exception)
        {
            return false;
        }
    }

    internal void InvalidateDiscovery()
    {
        lock (_sync)
            _discoveredAt = DateTimeOffset.MinValue;
    }

    private ResolvedApplication? Resolve(NativeApplicationDefinition definition)
    {
        var configured = _settings.Current.ApplicationPaths.GetValueOrDefault(definition.Id);
        if (configured is not null)
            return File.Exists(configured)
                ? new ResolvedApplication(definition, configured, false)
                : null;

        if (definition.AppUserModelId is not null && IsPackagedAppInstalled(definition.AppUserModelId))
            return new ResolvedApplication(definition, null, true, LaunchViaShell: true);

        var fromRegistry = FindAppPath(definition.Executable);
        if (fromRegistry is not null)
            return new ResolvedApplication(definition, fromRegistry, false);

        if (definition.Id == "discord")
        {
            var discordRoot = Path.Combine(LocalAppData, "Discord");
            if (Directory.Exists(discordRoot))
            {
                var versioned = Directory.GetDirectories(discordRoot, "app-*")
                    .OrderByDescending(path => path, StringComparer.OrdinalIgnoreCase)
                    .Select(path => Path.Combine(path, "Discord.exe"))
                    .FirstOrDefault(File.Exists);
                if (versioned is not null)
                    return new ResolvedApplication(definition, versioned, false);
            }
        }
        foreach (var candidate in definition.Candidates)
        {
            if (File.Exists(candidate))
            {
                var isAlias = candidate.Contains(@"\Microsoft\WindowsApps\", StringComparison.OrdinalIgnoreCase);
                return new ResolvedApplication(definition, candidate, false, LaunchViaShell: isAlias);
            }
        }
        if (definition.Id == "spotify" && IsProtocolRegistered("spotify"))
            return new ResolvedApplication(definition, null, false, LaunchViaShell: true, ProtocolUri: "spotify:");
        return null;
    }

    private static bool IsPackagedAppInstalled(string appUserModelId)
    {
        var separator = appUserModelId.IndexOf('!');
        if (separator <= 0)
            return false;
        var packageName = appUserModelId[..separator];
        return Directory.Exists(Path.Combine(LocalAppData, "Packages", packageName));
    }

    private static string? FindAppPath(string executable)
    {
        foreach (var hive in new[] { RegistryHive.CurrentUser, RegistryHive.LocalMachine })
        foreach (var view in new[] { RegistryView.Registry64, RegistryView.Registry32 })
        {
            using var root = RegistryKey.OpenBaseKey(hive, view);
            using var key = root.OpenSubKey($@"SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\{executable}");
            var path = key?.GetValue(null) as string;
            if (!string.IsNullOrWhiteSpace(path) && File.Exists(path) &&
                string.Equals(Path.GetFileName(path), executable, StringComparison.OrdinalIgnoreCase))
            {
                var fullPath = Path.GetFullPath(path);
                if (IsWindowsAppsPackagePath(fullPath))
                    continue;
                return fullPath;
            }
        }
        return null;
    }
}
