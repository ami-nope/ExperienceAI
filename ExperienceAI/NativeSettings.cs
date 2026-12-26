using System.IO;
using System.Runtime.InteropServices;
using System.Text.Json;
using System.Text.RegularExpressions;

namespace ExperienceAI;

internal sealed record NativeRoutineStep
{
    public string Command { get; init; } = string.Empty;
    public string? App { get; init; }
    public string? Operation { get; init; }
    public string? Browser { get; init; }
    public string? Url { get; init; }
    public string? Engine { get; init; }
    public string? Query { get; init; }
    public string? Target { get; init; }
    public int? Value { get; init; }
    public int? DisplayIndex { get; init; }
    public string? Folder { get; init; }
    public string? Title { get; init; }
    public string? Format { get; init; }
    public string? Position { get; init; }
    public int? Width { get; init; }
    public int? Height { get; init; }
    public string? Direction { get; init; }
    public string? Shortcut { get; init; }
    public string? WindowTitle { get; init; }
}

internal sealed record NativeSettingsSnapshot
{
    public Dictionary<string, string> ApplicationPaths { get; init; } = new(StringComparer.OrdinalIgnoreCase);
    public string DocumentFolder { get; init; } = NativeSettingsStore.DefaultDocumentFolder;
    public string ScreenshotFolder { get; init; } = NativeSettingsStore.DefaultScreenshotFolder;
    public bool BrowserAccessAuthorized { get; init; } = true;
    public Dictionary<string, List<NativeRoutineStep>> Routines { get; init; } = new(StringComparer.OrdinalIgnoreCase);
}

internal sealed class NativeSettingsStore
{
    private const int MaxSettingsBytes = 64 * 1024;
    private const int MaxRoutines = 20;
    private const int MaxRoutineSteps = 10;
    private static readonly Guid FolderIdDownloads = new("374DE290-123F-4565-9164-39C4925E467B");
    private static readonly Regex RoutineNamePattern = new("^[A-Za-z0-9 _-]{1,64}$", RegexOptions.Compiled);
    private static readonly HashSet<string> AllowedRoutineCommands = new(StringComparer.OrdinalIgnoreCase)
    {
        "launch_application", "manage_application", "window_action", "open_url", "search_web",
        "open_website", "spotify_search", "open_folder", "audio_control", "media_control",
        "display_action", "browser_action", "keyboard_shortcut", "document_action", "take_screenshot", "bluetooth_action", "calculator_action", "browser_dom_action"
    };
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web)
    {
        WriteIndented = true
    };

    private readonly object _sync = new();
    private readonly string _path;
    private NativeSettingsSnapshot? _current;

    internal event Action? Changed;

    internal NativeSettingsStore(string directory)
    {
        _path = Path.Combine(directory, "native-settings.json");
    }

    internal static string DefaultDocumentFolder
    {
        get
        {
            var documents = Environment.GetFolderPath(Environment.SpecialFolder.MyDocuments);
            if (string.IsNullOrWhiteSpace(documents))
                documents = Environment.GetFolderPath(Environment.SpecialFolder.UserProfile);
            return Path.Combine(documents, "ExperienceAI");
        }
    }

    internal static string DefaultScreenshotFolder
    {
        get
        {
            if (SHGetKnownFolderPath(FolderIdDownloads, 0, 0, out var ptr) == 0 && ptr != 0)
            {
                try
                {
                    var path = Marshal.PtrToStringUni(ptr);
                    if (!string.IsNullOrWhiteSpace(path))
                        return path;
                }
                finally
                {
                    Marshal.FreeCoTaskMem(ptr);
                }
            }
            var profile = Environment.GetFolderPath(Environment.SpecialFolder.UserProfile);
            return Path.Combine(profile, "Downloads");
        }
    }

    internal NativeSettingsSnapshot Current
    {
        get
        {
            lock (_sync)
                return Clone(_current ??= LoadFromDisk());
        }
    }

    internal void Save(NativeSettingsSnapshot settings)
    {
        var validated = Validate(settings);
        var json = JsonSerializer.SerializeToUtf8Bytes(validated, JsonOptions);
        if (json.Length > MaxSettingsBytes)
            throw new InvalidDataException("Native settings exceed the size limit.");

        lock (_sync)
        {
            var directory = Path.GetDirectoryName(_path)
                ?? throw new IOException("Could not resolve the native settings directory.");
            Directory.CreateDirectory(directory);
            var temporary = _path + "." + Guid.NewGuid().ToString("N");
            try
            {
                File.WriteAllBytes(temporary, json);
                File.Move(temporary, _path, overwrite: true);
                _current = validated;
            }
            finally
            {
                if (File.Exists(temporary))
                    File.Delete(temporary);
            }
        }
        Changed?.Invoke();
    }

    private NativeSettingsSnapshot LoadFromDisk()
    {
        if (!File.Exists(_path))
            return Validate(new NativeSettingsSnapshot());
        var info = new FileInfo(_path);
        if (info.Length > MaxSettingsBytes)
            throw new InvalidDataException("Native settings exceed the size limit.");
        var settings = JsonSerializer.Deserialize<NativeSettingsSnapshot>(File.ReadAllBytes(_path), JsonOptions)
            ?? throw new InvalidDataException("Native settings are empty.");
        return Validate(settings);
    }

    private static NativeSettingsSnapshot Validate(NativeSettingsSnapshot settings)
    {
        ArgumentNullException.ThrowIfNull(settings);
        if (settings.ApplicationPaths is null || settings.ApplicationPaths.Count > NativeApplicationCatalog.AppIds.Count)
            throw new InvalidDataException("The application registry is invalid.");

        var paths = new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase);
        foreach (var (id, path) in settings.ApplicationPaths)
        {
            if (!NativeApplicationCatalog.AppIds.Contains(id) || string.IsNullOrWhiteSpace(path))
                throw new InvalidDataException("The application registry contains an unsupported entry.");
            var executable = ValidateLocalPath(path);
            var definition = NativeApplicationCatalog.Definitions.First(item =>
                string.Equals(item.Id, id, StringComparison.OrdinalIgnoreCase));
            if (!string.Equals(Path.GetFileName(executable), definition.Executable, StringComparison.OrdinalIgnoreCase))
                throw new InvalidDataException($"The configured path for {definition.DisplayName} must end in {definition.Executable}.");
            paths[id] = executable;
        }

        var routines = new Dictionary<string, List<NativeRoutineStep>>(StringComparer.OrdinalIgnoreCase);
        if (settings.Routines is not null)
        {
            if (settings.Routines.Count > MaxRoutines)
                throw new InvalidDataException($"At most {MaxRoutines} routines are supported.");
            foreach (var (rawName, steps) in settings.Routines)
            {
                var name = rawName?.Trim() ?? string.Empty;
                if (!RoutineNamePattern.IsMatch(name))
                    throw new InvalidDataException($"Routine name '{rawName}' must be 1-64 letters, digits, spaces, underscores, or hyphens.");
                if (steps is null || steps.Count is < 1 or > MaxRoutineSteps)
                    throw new InvalidDataException($"Routine '{name}' must contain 1-{MaxRoutineSteps} steps.");
                var validatedSteps = new List<NativeRoutineStep>(steps.Count);
                foreach (var step in steps)
                {
                    if (step is null || string.IsNullOrWhiteSpace(step.Command) ||
                        !AllowedRoutineCommands.Contains(step.Command.Trim()))
                        throw new InvalidDataException($"Routine '{name}' contains an unsupported command '{step?.Command}'.");
                    validatedSteps.Add(step with { Command = step.Command.Trim().ToLowerInvariant() });
                }
                routines[name] = validatedSteps;
            }
        }

        var screenshotFolder = string.IsNullOrWhiteSpace(settings.ScreenshotFolder)
            ? DefaultScreenshotFolder
            : ValidateLocalPath(settings.ScreenshotFolder);

        return new NativeSettingsSnapshot
        {
            ApplicationPaths = paths,
            DocumentFolder = ValidateLocalPath(settings.DocumentFolder),
            ScreenshotFolder = screenshotFolder,
            BrowserAccessAuthorized = settings.BrowserAccessAuthorized,
            Routines = routines
        };
    }

    private static string ValidateLocalPath(string path)
    {
        var fullPath = Path.GetFullPath(path.Trim());
        if (fullPath.StartsWith(@"\\", StringComparison.Ordinal))
            throw new InvalidDataException("Network paths are not supported for native application or document settings.");
        return fullPath;
    }

    private static NativeSettingsSnapshot Clone(NativeSettingsSnapshot settings) =>
        new()
        {
            ApplicationPaths = new Dictionary<string, string>(settings.ApplicationPaths, StringComparer.OrdinalIgnoreCase),
            DocumentFolder = settings.DocumentFolder,
            ScreenshotFolder = settings.ScreenshotFolder,
            BrowserAccessAuthorized = settings.BrowserAccessAuthorized,
            Routines = settings.Routines.ToDictionary(
                pair => pair.Key,
                pair => new List<NativeRoutineStep>(pair.Value),
                StringComparer.OrdinalIgnoreCase)
        };

    [DllImport("shell32.dll")]
    private static extern int SHGetKnownFolderPath([MarshalAs(UnmanagedType.LPStruct)] Guid rfid, uint flags, nint token, out nint path);
}
