using System.IO;
using System.Text.Json;

namespace ExperienceAI;

internal sealed record NativeSettingsSnapshot
{
    public Dictionary<string, string> ApplicationPaths { get; init; } = new(StringComparer.OrdinalIgnoreCase);
    public string DocumentFolder { get; init; } = NativeSettingsStore.DefaultDocumentFolder;
}

internal sealed class NativeSettingsStore
{
    private const int MaxSettingsBytes = 64 * 1024;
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

        return new NativeSettingsSnapshot
        {
            ApplicationPaths = paths,
            DocumentFolder = ValidateLocalPath(settings.DocumentFolder)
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
            DocumentFolder = settings.DocumentFolder
        };
}
