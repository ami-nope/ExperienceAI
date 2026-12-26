using System.Diagnostics;
using System.Drawing;
using System.Drawing.Imaging;
using System.IO;
using ExperienceAI.LocalAI;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class AwarenessAndMemoryTests
{
    [Fact]
    public void MemoryStore_SupportsAllFourTiersAndSkipsDestructiveRepeat()
    {
        var dir = Directory.CreateTempSubdirectory("ExperienceAI-mem-");
        try
        {
            var store = new MemoryStore(dir.FullName);

            // 1. Working memory
            store.UpdateWorking(currentObjective: "Test task", activeApp: "chrome", activeTabUrl: "https://github.com/", semanticStateVersion: "sem-1", navigationGeneration: 2, hoveredControl: "Search");
            var w = store.GetWorking();
            Assert.Equal("Test task", w.CurrentObjective);
            Assert.Equal("sem-1", w.SemanticStateVersion);
            Assert.Equal(2, w.NavigationGeneration);

            // 2. Session memory repeat skips destructive/non-repeatable commands
            store.RecordSessionAction("status", new RemoteCommand { Command = "get_status" }, true, "ok");
            store.RecordSessionAction("lock", new RemoteCommand { Command = "power_action", Operation = "lock" }, true, "locked");
            store.RecordSessionAction("close tab", new RemoteCommand { Command = "browser_dom_action", Operation = "close_tab" }, true, "closed");
            var last = store.GetLastRepeatableAction();
            Assert.NotNull(last);
            Assert.Equal("get_status", last.Command.Command);

            // 3. Procedural memory persists
            store.RecordStrategy("open calc and add", [new RemoteCommand { Command = "launch_application", App = "calculator" }], ["el-abc"]);
            // 4. Preference memory persists
            store.SetPreference("browser", "brave");

            var reloaded = new MemoryStore(dir.FullName);
            var strat = reloaded.GetStrategy("open calc and add");
            Assert.NotNull(strat);
            Assert.Equal(1, strat.SuccessCount);
            Assert.Equal("el-abc", strat.ElementIdentities[0]);
            Assert.Equal("brave", reloaded.GetPreference("Browser"));
        }
        finally
        {
            dir.Delete(true);
        }
    }

    [Fact]
    public void DesktopWorldState_CachedAwarenessLookupUnder5Ms()
    {
        using var ws = new DesktopWorldState(persistencePath: Path.Combine(Path.GetTempPath(), $"ws-{Guid.NewGuid():N}.json"));
        ws.UpdateBrowserAwareness(new BrowserAwarenessCache(
            "https://github.com/", "GitHub", 42, 3, "sem-123", 2,
            "Issues", "link", "Search", true, "rust", 0, false, DateTimeOffset.UtcNow));

        // Warmup
        _ = ws.GetCachedAwarenessSnapshot();

        var sw = Stopwatch.StartNew();
        for (var i = 0; i < 100; i++)
            _ = ws.GetCachedAwarenessSnapshot();
        sw.Stop();

        var avgMs = sw.Elapsed.TotalMilliseconds / 100.0;
        Assert.True(avgMs < 5.0, $"Cached awareness lookup averaged {avgMs:F3} ms (target < 5 ms)");
        var snap = ws.GetCachedAwarenessSnapshot();
        Assert.NotNull(snap.Browser);
        Assert.Equal("sem-123", snap.Browser.SemanticStateVersion);
        Assert.Equal(2, snap.Browser.NavigationGeneration);
    }

    [Fact]
    public void LocalIntentRouter_L0ReflexesRouteUnder10MsWithZeroAICalls()
    {
        var router = new LocalIntentRouter(new NullEmbedder());

        // Warmup JIT
        _ = router.Route("status");

        var cases = new[]
        {
            ("click this", "browser_dom_action", "click_element", "this"),
            ("go back", "browser_dom_action", "go_back", (string?)null),
            ("go forward", "browser_dom_action", "go_forward", (string?)null),
            ("open the second one", "browser_dom_action", "click_element", "ordinal:2")
        };

        // Warmup compiled regexes / JIT (matches running ExperienceAI app)
        foreach (var (prompt, _, _, _) in cases)
            _ = router.Route(prompt);

        foreach (var (prompt, cmdName, op, target) in cases)
        {
            var sw = Stopwatch.StartNew();
            var match = router.Route(prompt);
            sw.Stop();

            Assert.True(match.Matched, prompt);
            Assert.Equal("level0_regex", match.Tier);
            Assert.NotNull(match.Command);
            Assert.Equal(cmdName, match.Command.Command);
            Assert.Equal(op, match.Command.Operation);
            Assert.Equal(target, match.Command.Target);
            Assert.True(sw.Elapsed.TotalMilliseconds < 10.0, $"'{prompt}' routed in {sw.Elapsed.TotalMilliseconds:F2} ms (target < 10 ms)");
        }

        Assert.True(LocalIntentRouter.TryParseRepeatIntent("do that again"));
        Assert.True(LocalIntentRouter.TryParseSetPreference("remember my preferred browser is brave", out var k, out var v));
        Assert.Equal("browser", k);
        Assert.Equal("brave", v);
        Assert.True(LocalIntentRouter.TryParseGetPreference("what is my preferred browser", out var gk));
        Assert.Equal("browser", gk);
    }

    [Fact]
    public async Task LocalOcrService_ExtractsTextFromSynthesizedBitmap()
    {
        var ocr = new LocalOcrService();
        using var bmp = new Bitmap(420, 90, PixelFormat.Format32bppArgb);
        using (var g = Graphics.FromImage(bmp))
        {
            g.Clear(Color.White);
            using var font = new Font("Segoe UI", 24, FontStyle.Bold);
            g.DrawString("EXPERIENCE 2026", font, Brushes.Black, new PointF(16, 20));
        }

        var result = await ocr.RecognizeBitmapAsync(bmp);
        if (result.Available)
        {
            Assert.Contains("EXPERIENCE", result.Text, StringComparison.OrdinalIgnoreCase);
            Assert.Contains("2026", result.Text, StringComparison.OrdinalIgnoreCase);
        }
    }

    [Fact]
    public void EmergencyCancellation_CompletesUnder100Ms()
    {
        var sw = Stopwatch.StartNew();
        _ = BrowserCompanion.CancelAllInFlight();
        sw.Stop();
        Assert.True(sw.Elapsed.TotalMilliseconds < 100.0, $"Emergency cancel took {sw.Elapsed.TotalMilliseconds:F2} ms (target < 100 ms)");
    }

    [Fact]
    public void IsConcurrentReadOnlyCommand_AllowsParallelReadsAndExplicitTabMutations()
    {
        Assert.True(RestrictedCommandDispatcher.IsConcurrentReadOnlyCommand(new RemoteCommand { Command = "browser_dom_action", Operation = "observe" }));
        Assert.True(RestrictedCommandDispatcher.IsConcurrentReadOnlyCommand(new RemoteCommand { Command = "browser_dom_action", Operation = "list_tabs" }));
        Assert.True(RestrictedCommandDispatcher.IsConcurrentReadOnlyCommand(new RemoteCommand { Command = "browser_dom_action", Operation = "read_tab", Value = 12 }));
        Assert.True(RestrictedCommandDispatcher.IsConcurrentReadOnlyCommand(new RemoteCommand { Command = "browser_dom_action", Operation = "open_tab", Url = "https://github.com" }));
        Assert.True(RestrictedCommandDispatcher.IsConcurrentReadOnlyCommand(new RemoteCommand { Command = "browser_dom_action", Operation = "close_tab", Value = 12 }));
        Assert.True(RestrictedCommandDispatcher.IsConcurrentReadOnlyCommand(new RemoteCommand { Command = "browser_dom_action", Operation = "search", TabId = 42, Query = "rust" }));
        Assert.False(RestrictedCommandDispatcher.IsConcurrentReadOnlyCommand(new RemoteCommand { Command = "browser_dom_action", Operation = "click_element", Target = "Submit" }));
    }

    private sealed class NullEmbedder : ITextEmbedder
    {
        public bool IsReady => false;
        public int Dimensions => 0;
        public float[] Embed(string text) => [];
        public void Dispose() { }
    }
}
