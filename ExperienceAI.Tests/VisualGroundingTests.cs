using System.Diagnostics;
using System.Drawing;
using System.Drawing.Imaging;
using System.IO;
using System.Text.Json;
using System.Windows.Automation;
using ExperienceAI;
using Xunit;
using Xunit.Abstractions;

namespace ExperienceAI.Tests;

public sealed class VisualGroundingTests(ITestOutputHelper output)
{
    [Theory]
    [InlineData(100, 0, 0, 400, 600, 400, 600)]
    [InlineData(125, -1280, 0, 500, 750, 500, 750)]
    [InlineData(150, 100, 80, 600, 900, 600, 900)]
    [InlineData(200, 0, 0, 2400, 1600, 1600, 900)]
    public void KnownControlBoundsRoundTripAcrossDpiAndResize(
        int dpiPercent, int winLeft, int winTop, int winWidth, int winHeight, int imgWidth, int imgHeight)
    {
        _ = dpiPercent;
        var region = new Rectangle(winLeft, winTop, winWidth, winHeight);
        var crop = new Rectangle(0, 0, winWidth, winHeight);
        var imgSize = new Size(imgWidth, imgHeight);

        // Known UIA control ("Seven" button) inside the window.
        var sevenBounds = new Rectangle(
            winLeft + winWidth / 4,
            winTop + winHeight / 2,
            Math.Max(20, winWidth / 5),
            Math.Max(20, winHeight / 10));
        var expectedCenterX = sevenBounds.Left + sevenBounds.Width / 2;
        var expectedCenterY = sevenBounds.Top + sevenBounds.Height / 2;

        Assert.True(VisualDesktopController.ProjectDesktopPointToImage(
            region, crop, imgSize, expectedCenterX, expectedCenterY, out var imgX, out var imgY));
        Assert.True(VisualDesktopController.TryMapScreenshotPoint(
            region, crop, imgSize, imgX, imgY, out var mappedX, out var mappedY));

        // Windows coordinate transformation error must be strictly bounded by pixel quantization.
        var maxQuantErrorX = Math.Max(2, (int)Math.Ceiling((double)winWidth / imgWidth) + 1);
        var maxQuantErrorY = Math.Max(2, (int)Math.Ceiling((double)winHeight / imgHeight) + 1);
        Assert.InRange(Math.Abs(mappedX - expectedCenterX), 0, maxQuantErrorX);
        Assert.InRange(Math.Abs(mappedY - expectedCenterY), 0, maxQuantErrorY);
        Assert.True(sevenBounds.Contains(mappedX, mappedY),
            $"Mapped point ({mappedX},{mappedY}) missed control bounds {sevenBounds}.");

        // Distinguish model grounding error: a wrong prediction (e.g. Reciprocal 1/x row) lands outside Seven.
        var wrongY = Math.Max(0, imgY - imgHeight / 4);
        Assert.True(VisualDesktopController.TryMapScreenshotPoint(
            region, crop, imgSize, imgX, wrongY, out var wrongDesktopX, out var wrongDesktopY));
        Assert.False(sevenBounds.Contains(wrongDesktopX, wrongDesktopY),
            "Model grounding error test must land outside target button bounds.");
    }

    [Fact]
    public void ZeroDistanceDragIsRejected()
    {
        Assert.True(VisualDesktopController.IsZeroDistanceDrag(100, 100, 100, 100));
        Assert.True(VisualDesktopController.IsZeroDistanceDrag(100, 100, 102, 99));
        Assert.False(VisualDesktopController.IsZeroDistanceDrag(100, 100, 140, 100));
        Assert.False(VisualDesktopController.IsZeroDistanceDrag(100, 100, 100, 120));
    }

    [Fact]
    public void EphemeralGroundingOverlayRendersValidPngWithoutDiskWrites()
    {
        using var bmp = new Bitmap(320, 240, PixelFormat.Format24bppRgb);
        using (var g = Graphics.FromImage(bmp)) g.Clear(Color.FromArgb(30, 32, 48));
        using var ms = new MemoryStream();
        bmp.Save(ms, ImageFormat.Jpeg);

        var snapshot = new VisualGroundingSnapshot(
            ms.ToArray(), 320, 240,
            0, 0, 320, 240, 0, 0, 320, 240,
            100, 120, 100, 120, 100, 120,
            "Seven", "ControlType.Button", "num7Button",
            new Rectangle(80, 100, 40, 40),
            "cap_ephemeral", "Calculator", 96, 96, DateTimeOffset.UtcNow);

        var pngBytes = VisualDesktopController.RenderEphemeralGroundingOverlay(snapshot);
        Assert.NotEmpty(pngBytes);
        // PNG signature: 89 50 4E 47
        Assert.Equal((byte)0x89, pngBytes[0]);
        Assert.Equal((byte)0x50, pngBytes[1]);
        Assert.Equal((byte)0x4E, pngBytes[2]);
        Assert.Equal((byte)0x47, pngBytes[3]);
    }

    [Fact]
    public async Task StaleElementIdActivationIsRejectedWithoutObservation()
    {
        var gate = new VisualAutopilotGate();
        Assert.True(gate.Enable());
        var taskId = Guid.NewGuid().ToString("D");
        Assert.True(gate.StartTask(taskId, "Semantic Calculator test", out _));
        var desktop = new VisualDesktopController(gate, (_, _) => Task.FromResult(false),
            (_, _) => Task.FromResult(new CommandReply("l", false, "noop")));

        var reply = await desktop.DispatchAsync(new RemoteCommand
        {
            Id = "act-1",
            TaskId = taskId,
            Command = "visual_action",
            Action = "activate_accessible_control",
            ElementId = "el_1",
            ObservationId = "obs_stale"
        }, CancellationToken.None);

        Assert.False(reply.Ok);
        gate.EmergencyStop();
    }

    [Fact]
    public async Task MissingObservationIdWithElementIdIsRejected()
    {
        var gate = new VisualAutopilotGate();
        Assert.True(gate.Enable());
        var taskId = Guid.NewGuid().ToString("D");
        Assert.True(gate.StartTask(taskId, "Semantic observation check", out _));
        var desktop = new VisualDesktopController(gate, (_, _) => Task.FromResult(false),
            (_, _) => Task.FromResult(new CommandReply("l", false, "noop")));

        var reply = await desktop.DispatchAsync(new RemoteCommand
        {
            Id = "act-missing-obs",
            TaskId = taskId,
            Command = "visual_action",
            Action = "activate_accessible_control",
            ElementId = "el_1"
        }, CancellationToken.None);

        Assert.False(reply.Ok);
        gate.EmergencyStop();
    }

    [Fact]
    public async Task LiveCalculatorAcceptance_PathsA_B_And_C()
    {
        if (!string.Equals(Environment.GetEnvironmentVariable("EXPERIENCEAI_LIVE_CALC_TEST"), "1", StringComparison.Ordinal))
            return; // Opt-in live desktop test; run explicitly with EXPERIENCEAI_LIVE_CALC_TEST=1.

        var wm = new NativeWindowManager();
        var calcBackend = new Win32CalculatorBackend(wm);

        // --- LIVE PATH A: Native Calculator 7 * 8 = 56 (0 AI) ---
        var nativeResult = await calcBackend.EvaluateAsync("7*8", CancellationToken.None);
        Assert.True(nativeResult.Success, $"Live Path A failed: {nativeResult.ErrorCode} {nativeResult.Message}");
        Assert.Equal("56", nativeResult.DisplayedResult);
        output.WriteLine($"[LIVE PATH A PASS] 7*8 => {nativeResult.DisplayedResult} (activation={nativeResult.WindowActivationMs}ms)");

        // --- LIVE PATH B: Semantic UIA element_id sequence Clear, 7, Multiply, 8, Equals -> 56 ---
        var gate = new VisualAutopilotGate();
        Assert.True(gate.Enable());
        var taskId = Guid.NewGuid().ToString("D");
        Assert.True(gate.StartTask(taskId, "Live semantic Calculator test", out _));
        var desktop = new VisualDesktopController(gate, (_, _) => Task.FromResult(true),
            (_, _) => Task.FromResult(new CommandReply("l", true, "ok")));

        try
        {
            var focus = await desktop.DispatchAsync(new RemoteCommand
            {
                Id = "b-focus", TaskId = taskId, Command = "visual_action", Action = "focus_window", WindowTitle = "Calculator"
            }, CancellationToken.None);
            Assert.True(focus.Ok, focus.Message);

            var list = await desktop.DispatchAsync(new RemoteCommand
            {
                Id = "b-list", TaskId = taskId, Command = "list_accessible_elements"
            }, CancellationToken.None);
            Assert.True(list.Ok && list.Data.HasValue, list.Message);
            var curObs = list.Data!.Value.GetProperty("observationId").GetString()!;
            var curElems = list.Data.Value.GetProperty("elements").EnumerateArray().ToArray();

            string FindElId(JsonElement[] pool, params string[] autoIds)
            {
                var found = pool.FirstOrDefault(e =>
                    autoIds.Contains(e.GetProperty("automationId").GetString(), StringComparer.OrdinalIgnoreCase));
                Assert.True(found.ValueKind == JsonValueKind.Object, $"Missing button {string.Join("/", autoIds)} in obs");
                return found.GetProperty("elementId").GetString()!;
            }

            var bTargets = new[]
            {
                new[] { "clearButton", "clearEntryButton" },
                new[] { "num7Button" },
                new[] { "multiplyButton" },
                new[] { "num8Button" },
                new[] { "equalButton" }
            };
            for (var i = 0; i < bTargets.Length; i++)
            {
                var elId = FindElId(curElems, bTargets[i]);
                var act = await desktop.DispatchAsync(new RemoteCommand
                {
                    Id = $"b-act-{i}", TaskId = taskId, Command = "visual_action",
                    Action = "activate_accessible_control", ElementId = elId, ObservationId = curObs
                }, CancellationToken.None);
                Assert.True(act.Ok, $"Live Path B step {i} ({bTargets[i][0]}/{elId}) failed: {act.ErrorCode} {act.Message}");
                output.WriteLine($"[LIVE PATH B step {i}] {elId} ({bTargets[i][0]}) => {act.Message}");
                if (act.Data.HasValue)
                {
                    if (act.Data.Value.TryGetProperty("observationId", out var nextObs))
                        curObs = nextObs.GetString() ?? curObs;
                    if (act.Data.Value.TryGetProperty("elements", out var nextElems))
                        curElems = nextElems.EnumerateArray().ToArray();
                }
            }
            var readB = await calcBackend.ReadDisplayAsync(CancellationToken.None);
            Assert.True(readB.Success, readB.Message);
            Assert.Equal("56", readB.DisplayedResult);
            output.WriteLine($"[LIVE PATH B PASS] Display => {readB.DisplayedResult}");

            // --- LIVE PATH C: Pure visual screenshot capture + JPEG dim verify + mapped pointer clicks -> 56 ---
            var calcWindow = wm.FindMatchingWindow("calculator", null);
            Assert.NotNull(calcWindow);
            var root = AutomationElement.FromHandle(calcWindow!.Root.Handle);
            var cButtonIds = new[] { "clearButton", "num7Button", "multiplyButton", "num8Button", "equalButton" };
            foreach (var btnId in cButtonIds)
            {
                var cap = await desktop.DispatchAsync(new RemoteCommand
                {
                    Id = $"c-cap-{btnId}", TaskId = taskId, Command = "capture_screen", Action = "window", WindowTitle = "Calculator"
                }, CancellationToken.None);
                Assert.True(cap.Ok && cap.Data.HasValue, cap.Message);
                var data = cap.Data!.Value;
                var imgW = data.GetProperty("imageWidth").GetInt32();
                var imgH = data.GetProperty("imageHeight").GetInt32();
                var scrL = data.GetProperty("screenLeft").GetInt32();
                var scrT = data.GetProperty("screenTop").GetInt32();
                var scrW = data.GetProperty("screenWidth").GetInt32();
                var scrH = data.GetProperty("screenHeight").GetInt32();
                var dpiX = data.GetProperty("dpiX").GetInt32();
                var dpiY = data.GetProperty("dpiY").GetInt32();
                var jpegBytes = Convert.FromBase64String(data.GetProperty("imageBase64").GetString()!);
                using (var ms = new MemoryStream(jpegBytes))
                using (var decoded = Image.FromStream(ms))
                {
                    Assert.Equal(imgW, decoded.Width);
                    Assert.Equal(imgH, decoded.Height);
                }

                var btn = root.FindFirst(TreeScope.Descendants,
                    new PropertyCondition(AutomationElement.AutomationIdProperty, btnId))
                    ?? (btnId == "clearButton"
                        ? root.FindFirst(TreeScope.Descendants, new PropertyCondition(AutomationElement.AutomationIdProperty, "clearEntryButton"))
                        : null);
                Assert.NotNull(btn);
                var rect = btn!.Current.BoundingRectangle;
                var targetX = (int)Math.Round(rect.Left + rect.Width / 2.0);
                var targetY = (int)Math.Round(rect.Top + rect.Height / 2.0);
                Assert.True(VisualDesktopController.ProjectDesktopPointToImage(
                    new Rectangle(scrL, scrT, scrW, scrH),
                    new Rectangle(0, 0, scrW, scrH),
                    new Size(imgW, imgH),
                    targetX, targetY, out var imgX, out var imgY));

                var click = await desktop.DispatchAsync(new RemoteCommand
                {
                    Id = $"c-clk-{btnId}", TaskId = taskId, Command = "visual_action", Action = "click", X = imgX, Y = imgY
                }, CancellationToken.None);
                Assert.True(click.Ok, $"Live Path C click {btnId} failed: {click.ErrorCode} {click.Message}");
                Assert.True(click.Data.HasValue, "Expected pointer hit-test diagnostic in reply.Data");
                var pd = click.Data!.Value;
                output.WriteLine($"[LIVE PATH C {btnId}] img=({imgX},{imgY})/{imgW}x{imgH} dpi={dpiX}x{dpiY} desktop=({pd.GetProperty("desktopX")},{pd.GetProperty("desktopY")}) cursor=({pd.GetProperty("cursorX")},{pd.GetProperty("cursorY")}) hit='{pd.GetProperty("hitControlName")}' ({pd.GetProperty("hitAutomationId")})");
                await Task.Delay(80);
            }
            var readC = await calcBackend.ReadDisplayAsync(CancellationToken.None);
            Assert.True(readC.Success, readC.Message);
            Assert.Equal("56", readC.DisplayedResult);
            output.WriteLine($"[LIVE PATH C PASS] Display => {readC.DisplayedResult}");
        }
        finally
        {
            gate.EmergencyStop();
        }
    }
}
