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
    bool IsPackaged);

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
    private readonly object _sync = new();
    private DateTimeOffset _discoveredAt;
    private IReadOnlyList<NativeApplicationInfo> _discovery = [];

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
            [Path.Combine(Environment.SystemDirectory, "notepad.exe")]),
        new("calculator", "Calculator", "calc.exe", "CalculatorApp",
            [Path.Combine(Environment.SystemDirectory, "calc.exe")],
            "Microsoft.WindowsCalculator_8wekyb3d8bbwe!App")
    ];

    internal NativeApplicationCatalog(NativeSettingsStore settings)
    {
        _settings = settings;
        _settings.Changed += InvalidateDiscovery;
    }

    internal IReadOnlyList<NativeApplicationInfo> DiscoverInstalled(bool forceRefresh = false)
    {
        lock (_sync)
        {
            if (!forceRefresh && DateTimeOffset.UtcNow - _discoveredAt < TimeSpan.FromMinutes(5))
                return _discovery;
            _discovery = Definitions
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
        var definition = Definitions.FirstOrDefault(candidate =>
            string.Equals(candidate.Id, id, StringComparison.OrdinalIgnoreCase));
        if (definition is null)
            return null;
        return Resolve(definition);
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
                return new ResolvedApplication(definition, candidate, false);
        }
        return definition.AppUserModelId is not null && IsPackagedAppInstalled(definition.AppUserModelId)
            ? new ResolvedApplication(definition, null, true)
            : null;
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
                return Path.GetFullPath(path);
        }
        return null;
    }
}
