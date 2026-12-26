using System.Diagnostics;
using System.Text.RegularExpressions;

namespace ExperienceAI.LocalAI;

internal sealed record LocalIntentMatch(
    bool Matched,
    string Tier, // "level0_regex" | "level0_5_minilm" | "none"
    double Confidence,
    RemoteCommand? Command,
    IReadOnlyList<RemoteCommand>? CompoundSteps,
    string Reason,
    long LatencyMs);

internal sealed class LocalIntentRouter
{
    private const double SemanticThreshold = 0.66;
    private const double SemanticMargin = 0.05;

    private sealed record IntentPrototype(string IntentId, string Text, Func<RemoteCommand> BuildCommand);

    private static readonly Regex BrowserKeywordRe = new(
        @"\b(netflix|prime\s*video|disney\+|hotstar|hulu|youtube|twitch|chatgpt|wikipedia|github|reddit|twitter|instagram|https?://|browser|website|webpage|tab\s+with|in\s+chrome|in\s+brave|in\s+edge)\b",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex GenerateAndWriteInAppRe = new(
        @"(?:^(?:write|draft|compose|generate)\s+.+?\s+(?:in|into|on)\s+(?:the\s+)?(?:notepad|word|microsoft\s+word|ms\s+word|vs\s*code|vscode)$|^(?:open|launch|start)\s+(?:the\s+)?(?:notepad|word|microsoft\s+word|ms\s+word|vs\s*code|vscode)\s+(?:and|then)\s+(?:write|draft|compose|generate)\s+.+$)",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex CalcExprRe = new(
        @"(?:calculate|compute|evaluate|solve)\s+([0-9.\s+\-*/%×÷()]+)$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex OpenAndCalcRe = new(
        @"^(?:open|launch|start)\s+(?:the\s+)?(?:calculator|calc)\s+(?:and|then)\s+(?:calculate|compute|evaluate|solve|do)\s+([0-9.\s+\-*/%×÷()]+)$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex OpenAndTypeRe = new(
        @"^(?:open|launch|start)\s+(?:the\s+)?([a-z0-9 _-]+?)\s+(?:and|then)\s+type\s+(.+)$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex NaturalStatusRe = new(
        @"^(?:(?:what(?:'s|s)\s+)?(?:my\s+)?battery(?:\s+at)?|(?:my\s+)?pc(?:\s+(?:doing|status|stats?|health|info))?|computer\s+(?:status|stats?|info)|system\s+info(?:rmation)?|check\s+(?:my\s+|the\s+)?(?:pc|laptop|computer|system)|how\s+much\s+(?:battery|charge|ram|memory|storage|space|disk(?:\s+space)?)\s+(?:do\s+i\s+have|is\s+left|is\s+free|free))$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);
    private static readonly Regex VolumeSetRe = new(
        @"^(?:set\s+(?:the\s+|my\s+)?volume\s+(?:to\s+)?|volume\s+)(\d{1,3})(?:\s*%|percent)?$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex BrightnessSetRe = new(
        @"^(?:set\s+(?:the\s+|my\s+)?(?:screen|display)?\s*brightness\s+(?:to\s+)?|brightness\s+)(\d{1,3})(?:\s*%|percent)?$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex SnapRe = new(
        @"^snap\s+(?:the\s+)?([a-z0-9 _-]+?)\s+(left|right|top|bottom|top_left|top_right|bottom_left|bottom_right|center)$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex LaunchRe = new(
        @"^(?:open|launch|start|bring\s+up|fire\s+up)\s+(?:the\s+|my\s+)?([a-z0-9 _-]+?)(?:\s+app)?$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex WindowOpRe = new(
        @"^(focus|switch\s+to|minimize|minimise|maximize|restore|close|bring)\s+(?:the\s+|my\s+)?([a-z0-9 _-]+?)(?:\s+to\s+(?:the\s+)?front)?$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex FolderRe = new(
        @"^open\s+(?:my\s+|the\s+)?(desktop|documents|downloads|pictures|music|videos)(?:\s+folder)?$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex ClickPointedRe = new(
        @"^(?:click|tap|press)(?:\s+on)?\s+(this|that)(?:\s+(?:button|link|item|one))?$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex OrdinalClickRe = new(
        @"^(?:open|click|select|pick)(?:\s+on)?\s+(?:the\s+)?(first|second|third|fourth|fifth|1st|2nd|3rd|4th|5th)\s+(?:one|result|link|item|option)$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex RepeatLastRe = new(
        @"^(?:do\s+that\s+again|repeat\s+that|repeat\s+last(?:\s+command|\s+action)?|run\s+that\s+again|same\s+again)$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex SetPreferenceRe = new(
        @"^(?:remember\s+(?:that\s+)?(?:my\s+)?(?:preferred\s+)?|set\s+(?:my\s+)?preferred\s+)([a-z0-9 _-]{2,32}?)\s+(?:is|to|=)\s+(.{1,80})$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    private static readonly Regex GetPreferenceRe = new(
        @"^(?:what(?:'s|\s+is)\s+(?:my\s+)?preferred\s+|get\s+(?:my\s+)?preferred\s+)([a-z0-9 _-]{2,32})$",
        RegexOptions.Compiled | RegexOptions.IgnoreCase);

    internal static bool TryParseRepeatIntent(string rawGoal) =>
        !string.IsNullOrWhiteSpace(rawGoal) && RepeatLastRe.IsMatch(Normalize(rawGoal));

    internal static bool TryParseSetPreference(string rawGoal, out string key, out string value)
    {
        var m = SetPreferenceRe.Match(Normalize(rawGoal));
        if (m.Success)
        {
            key = m.Groups[1].Value.Trim();
            value = m.Groups[2].Value.Trim();
            return key.Length >= 2 && value.Length >= 1;
        }
        key = string.Empty;
        value = string.Empty;
        return false;
    }

    internal static bool TryParseGetPreference(string rawGoal, out string key)
    {
        var m = GetPreferenceRe.Match(Normalize(rawGoal));
        if (m.Success)
        {
            key = m.Groups[1].Value.Trim();
            return key.Length >= 2;
        }
        key = string.Empty;
        return false;
    }

    private static int ParseOrdinalWord(string raw) => raw.ToLowerInvariant() switch
    {
        "first" or "1st" => 1,
        "second" or "2nd" => 2,
        "third" or "3rd" => 3,
        "fourth" or "4th" => 4,
        "fifth" or "5th" => 5,
        _ => 0
    };

    private static readonly Dictionary<string, string> KnownApps = new(StringComparer.OrdinalIgnoreCase)
    {
        ["notepad"] = "notepad",
        ["calculator"] = "calculator",
        ["calc"] = "calculator",
        ["chrome"] = "chrome",
        ["google chrome"] = "chrome",
        ["edge"] = "edge",
        ["microsoft edge"] = "edge",
        ["brave"] = "brave",
        ["firefox"] = "firefox",
        ["explorer"] = "explorer",
        ["file explorer"] = "explorer",
        ["settings"] = "settings",
        ["windows settings"] = "settings",
        ["spotify"] = "spotify",
        ["discord"] = "discord",
        ["vscode"] = "vscode",
        ["vs code"] = "vscode",
        ["task manager"] = "taskmgr",
        ["paint"] = "mspaint",
        ["terminal"] = "wt",
        ["windows terminal"] = "wt",
        ["snipping tool"] = "snippingtool"
    };

    private static readonly IntentPrototype[] Prototypes =
    [
        new("system_status", "how is my computer doing right now pc health status cpu ram battery", () => Cmd("get_status")),
        new("system_status", "check my pc status cpu ram memory battery storage disk health", () => Cmd("get_status")),
        new("system_status", "how is my laptop computer doing right now battery percentage", () => Cmd("get_status")),
        new("system_status", "tell me how much free space and memory I have left", () => Cmd("get_status")),
        new("list_windows", "show me all currently open windows on desktop", () => Cmd("window_action", op: "list")),
        new("list_windows", "what apps and windows are running right now", () => Cmd("window_action", op: "list")),
        new("list_apps", "list installed desktop applications on this pc", () => Cmd("list_applications")),
        new("audio_get", "what is my current speaker volume level", () => Cmd("audio_control", op: "get", target: "speakers")),
        new("audio_mute", "mute the sound silence my computer speakers", () => Cmd("audio_control", op: "mute", target: "speakers")),
        new("audio_unmute", "unmute speakers turn sound back on", () => Cmd("audio_control", op: "unmute", target: "speakers")),
        new("audio_up", "turn up the volume make the audio louder raise sound", () => Cmd("audio_control", op: "volume_up", target: "speakers")),
        new("audio_down", "turn down the volume make audio quieter softer", () => Cmd("audio_control", op: "volume_down", target: "speakers")),
        new("brightness_get", "check my current screen brightness level", () => Cmd("display_action", op: "get_brightness", displayIndex: 0)),
        new("brightness_up", "make the screen display brighter increase brightness", () => Cmd("display_action", op: "brightness_up", displayIndex: 0)),
        new("brightness_down", "dim the screen make display darker lower brightness", () => Cmd("display_action", op: "brightness_down", displayIndex: 0)),
        new("screenshot", "take a screenshot capture my desktop screen image", () => Cmd("take_screenshot")),
        new("bluetooth_status", "check bluetooth status and connected devices", () => Cmd("bluetooth_action", op: "status")),
        new("media_pause", "pause the music track playback", () => Cmd("media_control", op: "pause")),
        new("media_play", "resume play music track", () => Cmd("media_control", op: "play")),
        new("media_next", "skip to next song track", () => Cmd("media_control", op: "next")),
        new("window_minimize", "minimize active current window", () => Cmd("window_action", op: "minimize")),
        new("window_maximize", "maximize fullscreen current active window", () => Cmd("window_action", op: "maximize")),
        new("window_restore", "restore active window normal size", () => Cmd("window_action", op: "restore")),
        new("folder_downloads", "open my downloads folder files", () => Cmd("open_folder", op: "open", folder: "downloads")),
        new("folder_documents", "open my documents folder", () => Cmd("open_folder", op: "open", folder: "documents")),
        new("folder_desktop", "open my desktop folder", () => Cmd("open_folder", op: "open", folder: "desktop"))
    ];

    private readonly ITextEmbedder _embedder;
    private readonly List<(IntentPrototype Proto, float[] Vector)> _embeddedPrototypes = [];
    private bool _prototypesReady;
    private readonly object _initSync = new();

    internal LocalIntentRouter(ITextEmbedder embedder)
    {
        _embedder = embedder;
    }

    internal void Warmup()
    {
        if (_embedder.IsReady)
            EnsurePrototypesEmbedded();
    }

    internal static bool LooksBrowserOnly(string goal) =>
        !string.IsNullOrWhiteSpace(goal) && BrowserKeywordRe.IsMatch(goal);

    internal static bool LooksGenerateAndWriteToApp(string goal) =>
        !string.IsNullOrWhiteSpace(goal) && GenerateAndWriteInAppRe.IsMatch(Normalize(goal));

    internal LocalIntentMatch Route(string rawGoal)
    {
        var sw = Stopwatch.StartNew();
        var clean = Normalize(rawGoal);
        if (string.IsNullOrEmpty(clean))
            return new LocalIntentMatch(false, "none", 0, null, null, "empty", sw.ElapsedMilliseconds);

        if (LooksBrowserOnly(clean))
            return new LocalIntentMatch(false, "none", 0, null, null, "browser_task", sw.ElapsedMilliseconds);

        // Level 0: Exact / compound deterministic regex routes (<1ms, 0 AI calls)
        var l0 = TryLevel0(clean);
        if (l0 is not null)
            return l0 with { LatencyMs = sw.ElapsedMilliseconds };

        // Level 0.5: MiniLM ONNX semantic intent classification (~3-10ms, 0 LLM calls)
        if (_embedder.IsReady)
        {
            EnsurePrototypesEmbedded();
            var qVec = _embedder.Embed(clean);
            if (qVec.Length > 0)
            {
                var bestByIntent = new Dictionary<string, (IntentPrototype Proto, double Score)>(StringComparer.Ordinal);
                foreach (var (proto, vec) in _embeddedPrototypes)
                {
                    var score = MiniLmEmbedder.CosineSimilarity(qVec, vec);
                    if (!bestByIntent.TryGetValue(proto.IntentId, out var current) || score > current.Score)
                        bestByIntent[proto.IntentId] = (proto, score);
                }

                var ranked = bestByIntent.Values.OrderByDescending(x => x.Score).Take(2).ToList();
                if (ranked.Count > 0)
                {
                    var top = ranked[0];
                    var margin = ranked.Count > 1 ? top.Score - ranked[1].Score : top.Score;
                    if (top.Score >= SemanticThreshold && margin >= SemanticMargin)
                    {
                        var cmd = top.Proto.BuildCommand();
                        return new LocalIntentMatch(
                            true,
                            "level0_5_minilm",
                            Math.Round(top.Score, 3),
                            cmd,
                            null,
                            $"semantic:{top.Proto.IntentId} (margin={margin:F3})",
                            sw.ElapsedMilliseconds);
                    }
                }
            }
        }

        return new LocalIntentMatch(false, "none", 0, null, null, "no_local_match", sw.ElapsedMilliseconds);
    }

    private static LocalIntentMatch? TryLevel0(string text)
    {
        var low = text.ToLowerInvariant();

        // Direct compound fast paths
        var oc = OpenAndCalcRe.Match(text);
        if (oc.Success)
        {
            var expr = NormalizeCalc(oc.Groups[1].Value);
            return new LocalIntentMatch(true, "level0_regex", 1.0, null,
                [Cmd("launch_application", app: "calculator"), Cmd("calculator_action", target: expr, query: expr)],
                "compound_open_and_calc", 0);
        }

        var ot = OpenAndTypeRe.Match(text);
        if (ot.Success && KnownApps.TryGetValue(ot.Groups[1].Value.Trim(), out var targetApp))
        {
            var payload = ot.Groups[2].Value.Trim().Trim('"');
            if (payload.Length is > 0 and <= 4000)
            {
                return new LocalIntentMatch(true, "level0_regex", 1.0, null,
                    [Cmd("launch_application", app: targetApp), Cmd("type_text", app: targetApp, text: payload)],
                    "compound_open_and_type", 0);
            }
        }

        // Exact quick queries
        switch (low)
        {
            case "status":
            case "pc status":
            case "system status":
            case "check status":
            case "battery":
            case "check battery":
            case "cpu usage":
            case "ram usage":
            case "disk space":
            case "system info":
                return Match0(Cmd("get_status"), "exact_status");
            case "list windows":
            case "show windows":
            case "open windows":
            case "what windows are open":
                return Match0(Cmd("window_action", op: "list"), "exact_list_windows");
            case "list apps":
            case "list applications":
                return Match0(Cmd("list_applications"), "exact_list_apps");
            case "mute":
            case "mute pc":
            case "mute audio":
            case "mute sound":
                return Match0(Cmd("audio_control", op: "mute", target: "speakers"), "exact_mute");
            case "unmute":
            case "unmute pc":
            case "unmute audio":
            case "unmute sound":
                return Match0(Cmd("audio_control", op: "unmute", target: "speakers"), "exact_unmute");
            case "get volume":
            case "check volume":
                return Match0(Cmd("audio_control", op: "get", target: "speakers"), "exact_audio_get");
            case "get brightness":
            case "check brightness":
                return Match0(Cmd("display_action", op: "get_brightness", displayIndex: 0), "exact_brightness_get");
            case "screenshot":
            case "take screenshot":
            case "take a screenshot":
                return Match0(Cmd("take_screenshot"), "exact_screenshot");
            case "bluetooth status":
            case "check bluetooth":
                return Match0(Cmd("bluetooth_action", op: "status"), "exact_bluetooth");
            case "pause":
            case "pause music":
                return Match0(Cmd("media_control", op: "pause"), "exact_pause");
            case "play":
            case "resume":
            case "resume music":
                return Match0(Cmd("media_control", op: "play"), "exact_play");
            case "next":
            case "next song":
            case "skip":
                return Match0(Cmd("media_control", op: "next"), "exact_next");
            case "minimize":
            case "minimize window":
                return Match0(Cmd("window_action", op: "minimize"), "exact_minimize");
            case "maximize":
            case "maximize window":
                return Match0(Cmd("window_action", op: "maximize"), "exact_maximize");
            case "restore":
            case "restore window":
                return Match0(Cmd("window_action", op: "restore"), "exact_restore");
        }

        if (low is "go back" or "back")
            return Match0(Cmd("browser_dom_action", op: "go_back"), "l0_go_back");
        if (low is "go forward" or "forward")
            return Match0(Cmd("browser_dom_action", op: "go_forward"), "l0_go_forward");
        if (ClickPointedRe.IsMatch(text))
            return Match0(Cmd("browser_dom_action", op: "click_element", target: "this"), "l0_click_this");
        if (OrdinalClickRe.Match(text) is { Success: true } om)
        {
            var idx = ParseOrdinalWord(om.Groups[1].Value);
            if (idx > 0)
                return Match0(Cmd("browser_dom_action", op: "click_element", target: $"ordinal:{idx}"), $"l0_ordinal_{idx}");
        }

        if (NaturalStatusRe.IsMatch(text))
            return Match0(Cmd("get_status"), "regex_status");

        if (CalcExprRe.Match(text) is { Success: true } cm)
        {
            var expr = NormalizeCalc(cm.Groups[1].Value);
            return Match0(Cmd("calculator_action", target: expr, query: expr), "regex_calc");
        }

        if (VolumeSetRe.Match(text) is { Success: true } vm && int.TryParse(vm.Groups[1].Value, out var vol) && vol <= 100)
            return Match0(Cmd("audio_control", op: "set_volume", target: "speakers", value: vol), "regex_volume");

        if (BrightnessSetRe.Match(text) is { Success: true } bm && int.TryParse(bm.Groups[1].Value, out var br) && br <= 100)
            return Match0(Cmd("display_action", op: "set_brightness", displayIndex: 0, value: br), "regex_brightness");

        if (FolderRe.Match(text) is { Success: true } fm)
            return Match0(Cmd("open_folder", op: "open", folder: fm.Groups[1].Value.ToLowerInvariant()), "regex_folder");

        if (SnapRe.Match(text) is { Success: true } sm && KnownApps.TryGetValue(sm.Groups[1].Value.Trim(), out var snapApp))
            return Match0(Cmd("window_action", op: "snap", app: snapApp, position: sm.Groups[2].Value.ToLowerInvariant()), "regex_snap");

        if (WindowOpRe.Match(text) is { Success: true } wm && KnownApps.TryGetValue(wm.Groups[2].Value.Trim(), out var winApp))
        {
            var op = wm.Groups[1].Value.ToLowerInvariant();
            if (op is "switch to" or "bring") op = "focus";
            if (op == "minimise") op = "minimize";
            return Match0(Cmd("window_action", op: op, app: winApp), "regex_window_op");
        }

        if (LaunchRe.Match(text) is { Success: true } lm && KnownApps.TryGetValue(lm.Groups[1].Value.Trim(), out var launchApp))
            return Match0(Cmd("launch_application", app: launchApp), "regex_launch");

        return null;
    }

    private void EnsurePrototypesEmbedded()
    {
        if (_prototypesReady) return;
        lock (_initSync)
        {
            if (_prototypesReady) return;
            foreach (var proto in Prototypes)
            {
                var vec = _embedder.Embed(proto.Text);
                if (vec.Length > 0)
                    _embeddedPrototypes.Add((proto, vec));
            }
            _prototypesReady = true;
        }
    }

    private static string Normalize(string raw)
    {
        var s = raw.Trim().TrimEnd('.', '!', '?');
        s = Regex.Replace(s, @"^(?:(?:hey|hi|ok|okay|please|pls|can you|could you|tell me|show me|how's|how is|just)[,\s]+)+", "", RegexOptions.IgnoreCase);
        return Regex.Replace(s.Trim(), @"\s+", " ");
    }

    private static string NormalizeCalc(string raw) =>
        raw.Replace("×", "*").Replace("÷", "/").Trim();

    private static LocalIntentMatch Match0(RemoteCommand cmd, string reason) =>
        new(true, "level0_regex", 1.0, cmd, null, reason, 0);

    private static RemoteCommand Cmd(
        string command,
        string? op = null,
        string? app = null,
        string? target = null,
        int? value = null,
        int? displayIndex = null,
        string? folder = null,
        string? position = null,
        string? text = null,
        string? query = null) => new()
    {
        Id = "local-" + Guid.NewGuid().ToString("N")[..12],
        Command = command,
        Operation = op,
        App = app,
        Target = target,
        Value = value,
        DisplayIndex = displayIndex,
        Folder = folder,
        Position = position,
        Text = text,
        Query = query
    };
}
