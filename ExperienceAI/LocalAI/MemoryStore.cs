using System.IO;
using System.Text.Json;

namespace ExperienceAI.LocalAI;

internal sealed record WorkingMemoryState(
    string CurrentObjective,
    string ActiveApp,
    string ActiveWindowTitle,
    string ActiveTabUrl,
    string SemanticStateVersion,
    int NavigationGeneration,
    string HoveredControl,
    string SelectedText,
    string NextAction,
    DateTimeOffset UpdatedAt);

internal sealed record SessionActionEntry(
    DateTimeOffset Timestamp,
    string RawPrompt,
    RemoteCommand Command,
    bool Ok,
    string Summary,
    string App,
    string TabUrl);

internal sealed record ProceduralStrategy(
    string IntentKey,
    List<RemoteCommand> Steps,
    List<string> ElementIdentities,
    int SuccessCount,
    DateTimeOffset LastUsedAt);

/// <summary>
/// Four-tier local memory store:
/// 1. Working memory: live current objective, active surface, and next step.
/// 2. Session memory: bounded action history supporting "do that again" / "go back" / ordinal references.
/// 3. Procedural memory: persisted successful interaction strategies.
/// 4. Preference memory: persisted explicitly saved user preferences.
/// </summary>
internal sealed class MemoryStore
{
    private const int MaxSessionEntries = 32;
    private const int MaxProceduralEntries = 64;
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web) { WriteIndented = false };

    private static readonly HashSet<string> NonRepeatableCommands = new(StringComparer.OrdinalIgnoreCase)
    {
        "power_action", "take_screenshot", "native_action_cancel"
    };

    private static readonly HashSet<string> NonRepeatableOps = new(StringComparer.OrdinalIgnoreCase)
    {
        "close", "close_tab", "delete", "shutdown", "restart", "sleep", "lock", "logoff"
    };

    private readonly object _sync = new();
    private readonly string _proceduralPath;
    private readonly string _preferencesPath;

    private WorkingMemoryState _working = new(
        string.Empty, string.Empty, string.Empty, string.Empty,
        string.Empty, 0, string.Empty, string.Empty, string.Empty,
        DateTimeOffset.MinValue);
    private readonly List<SessionActionEntry> _session = [];
    private List<string> _lastOrdinalItems = [];
    private readonly Dictionary<string, ProceduralStrategy> _procedural = new(StringComparer.OrdinalIgnoreCase);
    private readonly Dictionary<string, string> _preferences = new(StringComparer.OrdinalIgnoreCase);

    internal MemoryStore(string? baseDir = null)
    {
        var root = baseDir ?? Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "ExperienceAI");
        Directory.CreateDirectory(root);
        _proceduralPath = Path.Combine(root, "procedural_memory.json");
        _preferencesPath = Path.Combine(root, "preferences.json");
        LoadPersisted();
    }

    // ---- 1. Working Memory ----
    internal void UpdateWorking(
        string? currentObjective = null,
        string? activeApp = null,
        string? activeWindowTitle = null,
        string? activeTabUrl = null,
        string? semanticStateVersion = null,
        int? navigationGeneration = null,
        string? hoveredControl = null,
        string? selectedText = null,
        string? nextAction = null)
    {
        lock (_sync)
        {
            _working = _working with
            {
                CurrentObjective = currentObjective ?? _working.CurrentObjective,
                ActiveApp = activeApp ?? _working.ActiveApp,
                ActiveWindowTitle = activeWindowTitle ?? _working.ActiveWindowTitle,
                ActiveTabUrl = activeTabUrl ?? _working.ActiveTabUrl,
                SemanticStateVersion = semanticStateVersion ?? _working.SemanticStateVersion,
                NavigationGeneration = navigationGeneration ?? _working.NavigationGeneration,
                HoveredControl = hoveredControl ?? _working.HoveredControl,
                SelectedText = selectedText ?? _working.SelectedText,
                NextAction = nextAction ?? _working.NextAction,
                UpdatedAt = DateTimeOffset.UtcNow
            };
        }
    }

    internal WorkingMemoryState GetWorking()
    {
        lock (_sync)
            return _working;
    }

    // ---- 2. Session Memory ----
    internal void RecordSessionAction(string rawPrompt, RemoteCommand command, bool ok, string summary, string app = "", string tabUrl = "")
    {
        lock (_sync)
        {
            _session.Add(new SessionActionEntry(
                DateTimeOffset.UtcNow,
                rawPrompt ?? string.Empty,
                command,
                ok,
                summary ?? string.Empty,
                app ?? string.Empty,
                tabUrl ?? string.Empty));
            if (_session.Count > MaxSessionEntries)
                _session.RemoveAt(0);
        }
    }

    internal IReadOnlyList<SessionActionEntry> GetSessionHistory()
    {
        lock (_sync)
            return _session.ToArray();
    }

    internal void SetLastOrdinalItems(IReadOnlyList<string> items)
    {
        lock (_sync)
            _lastOrdinalItems = items.Take(20).ToList();
    }

    internal string? GetOrdinalItem(int oneBasedIndex)
    {
        if (oneBasedIndex <= 0) return null;
        lock (_sync)
            return oneBasedIndex <= _lastOrdinalItems.Count ? _lastOrdinalItems[oneBasedIndex - 1] : null;
    }

    internal static bool IsRepeatable(RemoteCommand cmd)
    {
        var name = cmd.Command ?? string.Empty;
        if (NonRepeatableCommands.Contains(name))
            return false;
        var op = cmd.Operation ?? string.Empty;
        if (!string.IsNullOrEmpty(op) && NonRepeatableOps.Contains(op))
            return false;
        return true;
    }

    internal SessionActionEntry? GetLastRepeatableAction()
    {
        lock (_sync)
        {
            for (var i = _session.Count - 1; i >= 0; i--)
            {
                var entry = _session[i];
                if (entry.Ok && IsRepeatable(entry.Command))
                    return entry;
            }
            return null;
        }
    }

    // ---- 3. Procedural Memory ----
    internal void RecordStrategy(string intentKey, IReadOnlyList<RemoteCommand> steps, IReadOnlyList<string>? elementIdentities = null)
    {
        var norm = NormalizeKey(intentKey);
        if (string.IsNullOrEmpty(norm) || steps.Count == 0)
            return;

        lock (_sync)
        {
            var ids = elementIdentities?.Where(s => !string.IsNullOrWhiteSpace(s)).ToList() ?? [];
            if (_procedural.TryGetValue(norm, out var existing))
            {
                _procedural[norm] = existing with
                {
                    Steps = steps.ToList(),
                    ElementIdentities = ids.Count > 0 ? ids : existing.ElementIdentities,
                    SuccessCount = existing.SuccessCount + 1,
                    LastUsedAt = DateTimeOffset.UtcNow
                };
            }
            else
            {
                if (_procedural.Count >= MaxProceduralEntries)
                {
                    var oldest = _procedural.OrderBy(kv => kv.Value.LastUsedAt).FirstOrDefault().Key;
                    if (!string.IsNullOrEmpty(oldest))
                        _procedural.Remove(oldest);
                }
                _procedural[norm] = new ProceduralStrategy(norm, steps.ToList(), ids, 1, DateTimeOffset.UtcNow);
            }
            SaveAtomic(_proceduralPath, _procedural);
        }
    }

    internal ProceduralStrategy? GetStrategy(string intentKey)
    {
        var norm = NormalizeKey(intentKey);
        if (string.IsNullOrEmpty(norm))
            return null;
        lock (_sync)
            return _procedural.GetValueOrDefault(norm);
    }

    // ---- 4. Preference Memory ----
    internal void SetPreference(string key, string value)
    {
        var normKey = NormalizeKey(key);
        if (string.IsNullOrEmpty(normKey))
            return;
        lock (_sync)
        {
            _preferences[normKey] = value?.Trim() ?? string.Empty;
            SaveAtomic(_preferencesPath, _preferences);
        }
    }

    internal string? GetPreference(string key)
    {
        var normKey = NormalizeKey(key);
        if (string.IsNullOrEmpty(normKey))
            return null;
        lock (_sync)
            return _preferences.TryGetValue(normKey, out var value) ? value : null;
    }

    internal IReadOnlyDictionary<string, string> GetAllPreferences()
    {
        lock (_sync)
            return new Dictionary<string, string>(_preferences, StringComparer.OrdinalIgnoreCase);
    }

    private static string NormalizeKey(string raw) =>
        string.Join(' ', (raw ?? string.Empty).Trim().ToLowerInvariant().Split([' ', '\t', '\r', '\n'], StringSplitOptions.RemoveEmptyEntries));

    private void LoadPersisted()
    {
        try
        {
            if (File.Exists(_proceduralPath))
            {
                var data = JsonSerializer.Deserialize<Dictionary<string, ProceduralStrategy>>(File.ReadAllText(_proceduralPath), JsonOptions);
                if (data is not null)
                {
                    foreach (var (k, v) in data)
                        _procedural[k] = v;
                }
            }
        }
        catch
        {
        }

        try
        {
            if (File.Exists(_preferencesPath))
            {
                var data = JsonSerializer.Deserialize<Dictionary<string, string>>(File.ReadAllText(_preferencesPath), JsonOptions);
                if (data is not null)
                {
                    foreach (var (k, v) in data)
                        _preferences[k] = v;
                }
            }
        }
        catch
        {
        }
    }

    private static void SaveAtomic<T>(string path, T value)
    {
        try
        {
            var dir = Path.GetDirectoryName(path);
            if (!string.IsNullOrEmpty(dir))
                Directory.CreateDirectory(dir);
            var tmp = path + ".tmp";
            File.WriteAllText(tmp, JsonSerializer.Serialize(value, JsonOptions));
            File.Move(tmp, path, overwrite: true);
        }
        catch
        {
        }
    }
}
