using System.IO;
using ExperienceAI.LocalAI;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class LocalAiPipelineTests
{
    [Fact]
    public void WordPieceTokenizer_HandlesExactAndSubwordTokens()
    {
        var vocab = new Dictionary<string, long>
        {
            ["[PAD]"] = 0,
            ["[UNK]"] = 100,
            ["[CLS]"] = 101,
            ["[SEP]"] = 102,
            ["open"] = 10,
            ["play"] = 11,
            ["##ing"] = 12,
            ["!"] = 13
        };
        var tok = new WordPieceTokenizer(vocab, maxLength: 16);
        var (ids, mask, typeIds) = tok.Encode("Open playing!");

        Assert.Equal(101, ids[0]); // [CLS]
        Assert.Equal(10, ids[1]);  // open
        Assert.Equal(11, ids[2]);  // play
        Assert.Equal(12, ids[3]);  // ##ing
        Assert.Equal(13, ids[4]);  // !
        Assert.Equal(102, ids[5]); // [SEP]
        Assert.Equal(0, ids[6]);   // [PAD]
        Assert.Equal(1, mask[5]);
        Assert.Equal(0, mask[6]);
        Assert.All(typeIds, t => Assert.Equal(0, t));
    }

    [Fact]
    public void MiniLmEmbedder_CosineAndNormalizeWork()
    {
        float[] a = [3f, 4f];
        MiniLmEmbedder.NormalizeInPlace(a);
        Assert.Equal(0.6f, a[0], 3);
        Assert.Equal(0.8f, a[1], 3);
        Assert.Equal(1.0, MiniLmEmbedder.CosineSimilarity(a, a), 3);

        float[] b = [-4f, 3f];
        MiniLmEmbedder.NormalizeInPlace(b);
        Assert.Equal(0.0, MiniLmEmbedder.CosineSimilarity(a, b), 3);
    }

    [Fact]
    public void LocalIntentRouter_RoutesLevel0AndDefersBrowserTasks()
    {
        var router = new LocalIntentRouter(NullTextEmbedder.Instance);

        var status = router.Route("how's my pc status?");
        Assert.True(status.Matched);
        Assert.Equal("level0_regex", status.Tier);
        Assert.Equal("get_status", status.Command?.Command);

        var compound = router.Route("open calculator and calculate 12 * 34");
        Assert.True(compound.Matched);
        Assert.NotNull(compound.CompoundSteps);
        Assert.Equal(2, compound.CompoundSteps!.Count);

        var browser = router.Route("play breaking bad on netflix");
        Assert.False(browser.Matched);
        Assert.Equal("browser_task", browser.Reason);
    }

    [Fact]
    public void LocalQwenPlanner_ParsesJsonAndStripsThinkTags()
    {
        var raw = "<think>reasoning step</think>\n```json\n{\"action\":\"native_command\",\"command\":\"window_action\",\"operation\":\"snap\",\"app\":\"notepad\",\"position\":\"left\",\"confidence\":0.92,\"reason\":\"snap left\"}\n```";
        var step = LocalQwenPlanner.ParseStepJson(raw);
        Assert.Equal("native_command", step.Action);
        Assert.Equal("window_action", step.Command);
        Assert.Equal("snap", step.Operation);
        Assert.Equal("notepad", step.App);
        Assert.Equal("left", step.Position);
        Assert.Equal(0.92, step.Confidence, 2);
    }

    [Fact]
    public void DesktopWorldState_PersistsAndReloadsAtomically()
    {
        var tmpFile = Path.Combine(Path.GetTempPath(), $"expai_world_{Guid.NewGuid():N}.json");
        try
        {
            using (var ws = new DesktopWorldState(new FakeWindowBackend(), tmpFile))
            {
                ws.RecordAction("notepad", "type_text", "Editor", true, "Typed hello");
                ws.SaveToDisk();
            }

            using var reloaded = new DesktopWorldState(new FakeWindowBackend(), tmpFile);
            var snap = reloaded.GetSnapshot();
            Assert.Single(snap.RecentActions);
            Assert.Equal("notepad", snap.RecentActions[0].App);
            Assert.Equal("Typed hello", snap.RecentActions[0].Summary);
        }
        finally
        {
            if (File.Exists(tmpFile))
                File.Delete(tmpFile);
        }
    }

    [Fact]
    public void DesktopWorldState_ComputesDistinctHashesForDifferentStates()
    {
        var h1 = DesktopWorldState.ComputeStateHash(
            new DesktopWindowSummary(1, "notepad", "Doc1", "normal", 0, 0, 800, 600),
            [],
            []);
        var h2 = DesktopWorldState.ComputeStateHash(
            new DesktopWindowSummary(1, "notepad", "Doc2", "normal", 0, 0, 800, 600),
            [],
            []);
        Assert.NotEqual(h1, h2);
    }

    [Fact]
    public async Task LocalGoalExecutor_ExecutesLocalPlanAndEscalatesToLunaOrTerra()
    {
        var dispatcher = new RestrictedCommandDispatcher();
        var tmpFile = Path.Combine(Path.GetTempPath(), $"expai_goal_{Guid.NewGuid():N}.json");
        try
        {
            using var ws = new DesktopWorldState(new FakeWindowBackend(), tmpFile);
            var sink = new RecordingEscalationSink();

            // 1. Browser goal escalates straight to Luna
            var exec = new LocalGoalExecutor(dispatcher, ws, NullTextEmbedder.Instance, new FakePlanner("done"), escalationSink: sink);
            var browserRes = await exec.ExecuteAsync("play vampire diaries on netflix", CancellationToken.None);
            Assert.True(browserRes.Escalated);
            Assert.Equal("luna", browserRes.EscalateTier);
            Assert.Equal("luna", sink.LastContext?.PreferredTier);

            // 2. Terra escalation when Qwen3 requests visual grounding
            var terraExec = new LocalGoalExecutor(dispatcher, ws, NullTextEmbedder.Instance, new FakePlanner("escalate", "terra"), escalationSink: sink);
            var terraRes = await terraExec.ExecuteAsync("click the custom canvas icon", CancellationToken.None);
            Assert.True(terraRes.Escalated);
            Assert.Equal("terra", terraRes.EscalateTier);
            Assert.Equal("terra", sink.LastContext?.PreferredTier);

            // 3. Level 0 local execution succeeds with zero cloud calls
            var localRes = await exec.ExecuteAsync("list windows", CancellationToken.None);
            Assert.True(localRes.Ok);
            Assert.True(localRes.CompletedLocally);
            Assert.Equal("level0_regex", localRes.TierUsed);
        }
        finally
        {
            if (File.Exists(tmpFile))
                File.Delete(tmpFile);
        }
    }

    [Fact]
    public void MiniLmEmbedder_LiveOnnxInferenceWhenInstalled()
    {
        var paths = LocalAiAssetPaths.Resolve();
        if (!paths.HasMiniLm)
            return;

        using var embedder = MiniLmEmbedder.TryCreate(paths);
        Assert.True(embedder.IsReady, embedder.LoadError);
        var v1 = embedder.Embed("check my computer battery level");
        var v2 = embedder.Embed("what is the battery percentage on my laptop");
        var v3 = embedder.Embed("open file explorer downloads folder");

        Assert.Equal(384, v1.Length);
        var simSame = MiniLmEmbedder.CosineSimilarity(v1, v2);
        var simDiff = MiniLmEmbedder.CosineSimilarity(v1, v3);
        Assert.True(simSame > simDiff + 0.25, $"Expected same-intent similarity ({simSame:F3}) >> different-intent ({simDiff:F3})");
    }

    [Fact]
    public async Task NativeTextInputCapability_MultilineSendsEnterOnlyWhenOptedIn()
    {
        var window = new DesktopWindow(
            "Untitled - Notepad",
            new WindowIdentity(0x1234, 99999, "Notepad", "Notepad", ""),
            null);
        var backend = new FakeInputBackend(window);
        var wm = new NativeWindowManager(new FakeWindowBackend());
        var cap = new NativeTextInputCapability(wm, backend);

        var defaultReply = await cap.TypeTextAsync(new RemoteCommand { Id = "t1", Command = "type_text", Text = "Line 1\nLine 2" }, CancellationToken.None);
        Assert.False(defaultReply.Ok);
        Assert.Equal("invalid_text", defaultReply.ErrorCode);

        var multiReply = await cap.TypeTextAsync(new RemoteCommand { Id = "t2", Command = "type_text", Operation = "multiline", Text = "Line 1\r\nLine 2" }, CancellationToken.None);
        Assert.True(multiReply.Ok, multiReply.Message);
        Assert.Equal(["Line 1", "Line 2"], backend.Chunks);
        Assert.Equal(1, backend.EnterCount);
    }

    [Fact]
    public async Task NativeTextInputCapability_MultilineAndLongTextPreferClipboardPasteWithFallback()
    {
        var notepad = new DesktopWindow(
            "Untitled - Notepad",
            new WindowIdentity(0x1234, 99999, "Notepad", "Notepad", ""),
            null);
        var wm = new NativeWindowManager(new FakeWindowBackend());

        // Multiline uses clipboard paste when supported.
        var pasteBackend = new FakeInputBackend(notepad) { PasteResult = true };
        var pasteCap = new NativeTextInputCapability(wm, pasteBackend);
        var multiReply = await pasteCap.TypeTextAsync(new RemoteCommand
        {
            Id = "p1", Command = "type_text", Operation = "multiline", Text = "Line 1\nLine 2"
        }, CancellationToken.None);
        Assert.True(multiReply.Ok, multiReply.Message);
        Assert.Equal("clipboard_paste", multiReply.Data!.Value.GetProperty("method").GetString());
        Assert.Equal(1, pasteBackend.PasteCalls);
        Assert.Empty(pasteBackend.Chunks);

        // Long single-line text (> 48 chars) uses clipboard paste.
        var longText = new string('x', 60);
        var longReply = await pasteCap.TypeTextAsync(new RemoteCommand
        {
            Id = "p2", Command = "type_text", Text = longText
        }, CancellationToken.None);
        Assert.True(longReply.Ok, longReply.Message);
        Assert.Equal("clipboard_paste", longReply.Data!.Value.GetProperty("method").GetString());
        Assert.Equal(2, pasteBackend.PasteCalls);
        Assert.Empty(pasteBackend.Chunks);

        // Short single-line text (<= 48 chars) skips clipboard paste.
        var shortReply = await pasteCap.TypeTextAsync(new RemoteCommand
        {
            Id = "p3", Command = "type_text", Text = "short text"
        }, CancellationToken.None);
        Assert.True(shortReply.Ok, shortReply.Message);
        Assert.Equal("unicode_send_input", shortReply.Data!.Value.GetProperty("method").GetString());
        Assert.Equal(2, pasteBackend.PasteCalls);
        Assert.Equal(["short text"], pasteBackend.Chunks);

        // Calculator windows never use clipboard paste.
        var calc = new DesktopWindow(
            "Calculator",
            new WindowIdentity(0x5678, 88888, "CalculatorApp", "ApplicationFrameWindow", "Microsoft.WindowsCalculator_8wekyb3d8bbwe"),
            null);
        var calcBackend = new FakeInputBackend(calc) { PasteResult = true };
        var calcCap = new NativeTextInputCapability(wm, calcBackend);
        var calcReply = await calcCap.TypeTextAsync(new RemoteCommand
        {
            Id = "p4", Command = "type_text", Text = new string('1', 60)
        }, CancellationToken.None);
        Assert.True(calcReply.Ok, calcReply.Message);
        Assert.Equal(0, calcBackend.PasteCalls);
        Assert.NotEmpty(calcBackend.Chunks);

        // When clipboard paste returns false, falls back cleanly to SendUnicodeChunk + Enter.
        var fallbackBackend = new FakeInputBackend(notepad) { PasteResult = false };
        var fallbackCap = new NativeTextInputCapability(wm, fallbackBackend);
        var fallbackReply = await fallbackCap.TypeTextAsync(new RemoteCommand
        {
            Id = "p5", Command = "type_text", Operation = "multiline", Text = "Alpha\nBeta"
        }, CancellationToken.None);
        Assert.True(fallbackReply.Ok, fallbackReply.Message);
        Assert.Equal("unicode_send_input", fallbackReply.Data!.Value.GetProperty("method").GetString());
        Assert.Equal(1, fallbackBackend.PasteCalls);
        Assert.Equal(["Alpha", "Beta"], fallbackBackend.Chunks);
        Assert.Equal(1, fallbackBackend.EnterCount);
    }

    [Fact]
    public void LocalIntentRouter_DetectsGenerateAndWriteToApp()
    {
        Assert.True(LocalIntentRouter.LooksGenerateAndWriteToApp("write 5 things about AI in 2026 in notepad"));
        Assert.True(LocalIntentRouter.LooksGenerateAndWriteToApp("open notepad and write a short poem"));
        Assert.False(LocalIntentRouter.LooksGenerateAndWriteToApp("open notepad"));
    }

    private sealed class FakeInputBackend(DesktopWindow window) : IFocusedInputBackend
    {
        public List<string> Chunks { get; } = [];
        public int EnterCount { get; private set; }
        public bool PasteResult { get; set; }
        public int PasteCalls { get; private set; }
        public bool IsInputDesktopAccessible() => true;
        public nint GetForegroundHandle() => window.Root.Handle;
        public FocusedTargetSnapshot? CaptureFocusedTarget() => new(
            window, true, true, false, "ControlType.Document", "Text editor", "", "", false, false, "", true, []);
        public bool TryFocusEditableChild(nint windowHandle) => false;
        public bool SetElementValue(FocusedTargetSnapshot target, string text) => false;
        public Task<bool> TryPasteTextAsync(nint expectedHwnd, string text, CancellationToken cancellationToken)
        {
            PasteCalls++;
            return Task.FromResult(PasteResult);
        }
        public bool SendUnicodeChunk(string chunk, CancellationToken cancellationToken)
        {
            Chunks.Add(chunk);
            return true;
        }
        public bool SendShortcut(IReadOnlyList<ushort> virtualKeys, CancellationToken cancellationToken)
        {
            if (virtualKeys.Count == 1 && virtualKeys[0] == 0x0D)
                EnterCount++;
            return true;
        }
    }

    private sealed class FakePlanner(string action, string? tier = null) : ILocalActionPlanner
    {
        public bool IsReady => true;
        public Task<LocalPlanStep> PlanNextStepAsync(LocalPlanRequest request, CancellationToken cancellationToken) =>
            Task.FromResult(new LocalPlanStep(action, Confidence: 0.9, Reason: "fake", EscalateTier: tier));
    }

    private sealed class RecordingEscalationSink : ICloudEscalationSink
    {
        public LocalEscalationContext? LastContext { get; private set; }
        public Task<bool> EscalateAsync(string requestId, string goal, LocalEscalationContext context, CancellationToken cancellationToken)
        {
            LastContext = context;
            return Task.FromResult(true);
        }
    }

    private sealed class FakeWindowBackend : IWindowBackend
    {
        public List<DesktopWindow> List() => [];
        public DesktopWindow? Read(nint hwnd) => null;
        public nint RawForeground => 0;
        public bool IsForeground(DesktopWindow window) => false;
        public bool IsMinimized(nint hwnd) => false;
        public bool IsMaximized(nint hwnd) => false;
        public WindowBounds GetBounds(nint hwnd) => new(0, 0, 800, 600);
        public WindowBounds GetWorkArea(nint hwnd) => new(0, 0, 1920, 1080);
        public int GetMonitorIndex(nint hwnd) => 0;
        public bool ShowWindow(nint hwnd, int command) => true;
        public bool AllowSetForegroundWindow(uint pid) => true;
        public bool BringWindowToTop(nint hwnd) => true;
        public bool SetForegroundWindow(nint hwnd) => true;
        public bool TryForceForeground(DesktopWindow window) => true;
        public bool SetWindowPos(nint hwnd, int x, int y, int width, int height) => true;
        public bool PostClose(nint hwnd) => true;
        public IDisposable? SubscribeWindowEvents(Action onChanged) => null;
        public IDisposable? SubscribeFocusEvents(Action onChanged) => null;
    }
}
