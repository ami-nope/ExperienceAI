using ExperienceAI;
using System.Drawing;
using System.IO;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class VisualAutopilotGateTests
{
    [Fact]
    public void ReadbackMustBeAnObservedUniqueSafeTextControl()
    {
        var result = new AccessibleElement("Output", "ControlType.Text", 0, 0, 10, 10,
            true, false, "OutputText", [], Actionable: false);
        Assert.True(VisualDesktopController.IsSafeReadbackTarget([result], "OutputText"));
        Assert.False(VisualDesktopController.IsSafeReadbackTarget([result], "Unobserved"));
        Assert.False(VisualDesktopController.IsSafeReadbackTarget([result, result], "OutputText"));
        Assert.False(VisualDesktopController.IsSafeReadbackTarget([result with { IsPassword = true }], "OutputText"));
        Assert.False(VisualDesktopController.IsSafeReadbackTarget([result with { Name = "Password" }], "OutputText"));
        Assert.False(VisualDesktopController.IsSafeReadbackTarget([result with { Actionable = true }], "OutputText"));
    }

    [Theory]
    [InlineData("browser_dom_action")]
    [InlineData("calculator_action")]
    [InlineData("calculator_read_display")]
    public async Task TaskScopedNativeOperationsRequireLocalAuthorization(string capability)
    {
        var dispatcher = new RestrictedCommandDispatcher();
        var reply = await dispatcher.DispatchAsync(new RemoteCommand
        {
            Id = "blocked", Command = capability, TaskId = "no-active-session"
        }, CancellationToken.None);
        Assert.False(reply.Ok);
        Assert.Equal("task_cancelled", reply.ErrorCode);
    }

    [Fact]
    public void ForegroundRecoveryUsesBoundedTwoPointFiveSecondDeadline()
    {
        Assert.Equal(2500, VisualDesktopController.ForegroundActivationRecoveryTimeoutMs);
    }

    [Fact]
    public async Task VisualChromeLaunchUsesNativeApplicationResolver()
    {
        var root = Directory.CreateTempSubdirectory("experienceai-visual-chrome-");
        try
        {
            var executable = Path.Combine(root.FullName, "resolved", "chrome.exe");
            Directory.CreateDirectory(Path.GetDirectoryName(executable)!);
            await File.WriteAllTextAsync(executable, "test executable placeholder");
            var settings = new NativeSettingsStore(root.FullName);
            var catalog = new NativeApplicationCatalog(settings, definitions:
            [new NativeApplicationDefinition("chrome", "Google Chrome", "chrome-test-unique.exe", "chrome", [executable])]);
            var starter = new RecordingStarter();
            var applications = new NativeApplicationCapability(catalog, settings, starter, (_, _) => Task.FromResult(false));
            var gate = new VisualAutopilotGate();
            Assert.True(gate.Enable());
            var taskId = Guid.NewGuid().ToString("D");
            Assert.True(gate.StartTask(taskId, "Open Chrome.", out _));
            var desktop = new VisualDesktopController(gate, (_, _) => Task.FromResult(false), applications.LaunchAsync);

            var reply = await desktop.DispatchAsync(new RemoteCommand
            {
                Id = "chrome-visual", Command = "launch_visual_app", App = "chrome", TaskId = taskId
            }, CancellationToken.None);

            Assert.True(reply.Ok, reply.Message);
            Assert.Equal(executable, starter.LastFileName);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public async Task RemoteCannotEnableVisualAutopilot()
    {
        var gate = new VisualAutopilotGate();
        var dispatcher = new RestrictedCommandDispatcher(gate);
        var reply = await dispatcher.DispatchAsync(new RemoteCommand
        {
            Id = "start-1",
            Command = "visual_task_start",
            TaskId = Guid.NewGuid().ToString("D"),
            Objective = "Open Notepad."
        }, CancellationToken.None);

        Assert.False(reply.Ok);
        Assert.False(gate.IsEnabled);
    }

    private sealed class RecordingStarter : IProcessStarter
    {
        public string? LastFileName { get; private set; }
        public System.Diagnostics.Process? Start(System.Diagnostics.ProcessStartInfo startInfo)
        {
            LastFileName = startInfo.FileName;
            return null;
        }
    }

    [Fact]
    public Task EmergencyStopCancelsActiveTaskAndRequiresLocalReenable()
    {
        var gate = new VisualAutopilotGate();
        Assert.True(gate.Enable());
        var taskId = Guid.NewGuid().ToString("D");
        Assert.True(gate.StartTask(taskId, "Open Notepad.", out var token));
        Assert.True(gate.TryGetTaskToken(taskId, out _));

        gate.EmergencyStop();

        Assert.True(token.IsCancellationRequested);
        Assert.False(gate.IsEnabled);
        Assert.False(gate.TryGetTaskToken(taskId, out _));
        Assert.True(gate.Enable());
        return Task.CompletedTask;
    }

    [Fact]
    public async Task ManualInputPausesTaskUntilLocalResume()
    {
        var gate = new VisualAutopilotGate();
        Assert.True(gate.Enable());
        var taskId = Guid.NewGuid().ToString("D");
        Assert.True(gate.StartTask(taskId, "Use Calculator.", out var taskToken));
        var activeActionToken = await gate.WaitForActionTokenAsync(taskId, taskToken);

        Assert.True(gate.PauseForManualInput());
        Assert.True(gate.IsTaskPaused(taskId));
        Assert.True(gate.IsEnabled);
        Assert.True(activeActionToken.IsCancellationRequested);
        Assert.False(gate.UpdateTask(taskId, "Remote progress must not override local pause."));

        var waitingForResume = gate.WaitForActionTokenAsync(taskId, taskToken);
        Assert.False(waitingForResume.IsCompleted);
        Assert.False(gate.ResumeTask(Guid.NewGuid().ToString(), () => true));
        Assert.False(gate.ResumeTask(taskId, () => false));
        Assert.True(gate.IsTaskPaused(taskId));
        Assert.True(gate.ResumeTask(taskId, () => true));
        var resumedActionToken = await waitingForResume;

        Assert.False(gate.IsTaskPaused(taskId));
        Assert.False(resumedActionToken.IsCancellationRequested);
        gate.EmergencyStop();
    }

    [Fact]
    public async Task EmergencyStopCancelsAnActionWaitingForLocalResume()
    {
        var gate = new VisualAutopilotGate();
        Assert.True(gate.Enable());
        var taskId = Guid.NewGuid().ToString("D");
        Assert.True(gate.StartTask(taskId, "Wait for local resume.", out var taskToken));
        Assert.True(gate.PauseForManualInput());
        var waitingForResume = gate.WaitForActionTokenAsync(taskId, taskToken);

        gate.EmergencyStop();

        await Assert.ThrowsAnyAsync<OperationCanceledException>(async () => await waitingForResume);
    }

    [Fact]
    public void HostedCalculatorRequiresMatchingFrameAndContent()
    {
        var frame = new WindowIdentity(100, 1, "ApplicationFrameHost", "ApplicationFrameWindow", "");
        var content = new WindowIdentity(200, 2, "CalculatorApp", "Windows.UI.Core.CoreWindow",
            "Microsoft.WindowsCalculator_8wekyb3d8bbwe");
        var calculator = new DesktopWindow("Calculator", frame, content);
        var impostor = calculator with { Content = content with { Package = "" } };
        var second = calculator with { Root = frame with { Handle = 101 } };

        Assert.True(calculator.SameWindow(calculator with { Title = "New title" }));
        Assert.False(calculator.SameWindow(second));
        Assert.False(calculator.SameWindow(calculator with { Content = content with { Pid = 3 } }));
        Assert.Null(VisualDesktopController.UniqueTitle([impostor], "Calculator"));
        Assert.Same(calculator, VisualDesktopController.UniqueTitle([impostor, calculator], "calculator"));
        Assert.Null(VisualDesktopController.UniqueTitle([calculator, second], "Calculator"));
        Assert.Null(VisualDesktopController.UniqueTitle([calculator, second], "Calc"));
    }

    [Fact]
    public async Task AutomaticRecoveryRequiresFreshObservationAndYieldsToManualInput()
    {
        var gate = new VisualAutopilotGate();
        gate.Enable();
        var id = Guid.NewGuid().ToString();
        Assert.True(gate.StartTask(id, "Observe Calculator.", out var token));
        Assert.True(gate.Pause(id, "Waiting for foreground."));
        var pending = gate.WaitForActionTokenAsync(id, token);
        Assert.False(gate.ResumeTask(id, () => false, automatic: true));
        Assert.False(pending.IsCompleted);
        Assert.True(gate.ResumeTask(id, () => true, automatic: true));
        Assert.False((await pending).IsCancellationRequested);
        Assert.True(gate.Pause(id, "Waiting for foreground."));
        Assert.True(gate.PauseForManualInput());
        Assert.False(gate.WaitingForForeground(id));
        Assert.False(gate.ResumeTask(id, () => true, automatic: true));
        Assert.True(gate.IsTaskPaused(id));
        gate.EmergencyStop();
        Assert.True(token.IsCancellationRequested);
    }

    [Fact]
    public async Task MissingTargetWaitIsInterruptedByRemoteCancellation()
    {
        var gate = new VisualAutopilotGate();
        var dispatcher = new RestrictedCommandDispatcher(gate);
        gate.Enable();
        var id = Guid.NewGuid().ToString();
        Assert.True(gate.StartTask(id, "Observe a missing window.", out _));
        var pending = dispatcher.DispatchAsync(new RemoteCommand
        {
            Id = "wait", TaskId = id, Command = "capture_screen", Action = "window", WindowTitle = Guid.NewGuid().ToString()
        }, CancellationToken.None);
        Assert.True(gate.WaitingForForeground(id));
        Assert.False(pending.IsCompleted);
        var cancel = await dispatcher.DispatchAsync(new RemoteCommand
        {
            Id = "cancel", TaskId = id, Command = "visual_task_cancel"
        }, CancellationToken.None);
        Assert.True(cancel.Ok);
        Assert.Equal("task_cancelled", (await pending.WaitAsync(TimeSpan.FromSeconds(2))).ErrorCode);
        Assert.Null(dispatcher.Desktop.Selected(id));
    }

    [Theory]
    [InlineData(100, 1600, 900)]
    [InlineData(125, 2000, 1125)]
    [InlineData(150, 2400, 1350)]
    [InlineData(200, 3200, 1800)]
    public void ScreenshotCoordinatesMapAcrossDpiScales(int dpiPercent, int screenWidth, int screenHeight)
    {
        Assert.Equal(1600 * dpiPercent / 100, screenWidth);
        Assert.Equal(900 * dpiPercent / 100, screenHeight);
        var region = new Rectangle(-screenWidth, 0, screenWidth, screenHeight);
        var image = new Size(1600, 900);

        Assert.True(VisualDesktopController.TryMapScreenshotPoint(
            region, image, image.Width / 2, image.Height / 2, out var x, out var y));

        Assert.Equal(-screenWidth / 2, x);
        Assert.Equal(screenHeight / 2, y);
    }

    [Fact]
    public void ScreenshotMappingRejectsOutOfBoundsAndHandlesResizedImages()
    {
        var region = new Rectangle(-1920, -200, 3840, 2160);
        var image = new Size(1600, 900);

        Assert.True(VisualDesktopController.TryMapScreenshotPoint(
            region, image, 1599, 899, out var x, out var y));
        Assert.Equal(1917, x);
        Assert.Equal(1957, y);
        Assert.False(VisualDesktopController.TryMapScreenshotPoint(
            region, image, 1600, 899, out _, out _));
    }

    [Fact]
    public void ScreenshotMappingAppliesCropOffsetsAndPhysicalMixedMonitorOrigin()
    {
        var physicalDesktopBounds = new Rectangle(-2560, -200, 5120, 1640);
        var cropInSourcePixels = new Rectangle(300, 120, 3600, 1200);
        var deliveredImage = new Size(1600, 533);

        Assert.True(VisualDesktopController.TryMapScreenshotPoint(
            physicalDesktopBounds, cropInSourcePixels, deliveredImage, 800, 266, out var x, out var y));

        Assert.Equal(-460, x);
        Assert.Equal(518, y);
        Assert.False(VisualDesktopController.TryMapScreenshotPoint(
            physicalDesktopBounds, cropInSourcePixels, deliveredImage, 1600, 266, out _, out _));
        Assert.False(VisualDesktopController.TryMapScreenshotPoint(
            physicalDesktopBounds, new Rectangle(0, 0, 6000, 100), deliveredImage, 10, 10, out _, out _));
    }

    [Theory]
    [InlineData(100, 1600)]
    [InlineData(125, 2000)]
    [InlineData(150, 2400)]
    [InlineData(200, 3200)]
    public void ScreenshotMappingUsesPhysicalPixelsAtEachDpiScale(int dpiPercent, int physicalWidth)
    {
        var bounds = new Rectangle(-physicalWidth, 0, physicalWidth, physicalWidth / 2);
        var image = new Size(1600, 800);
        Assert.True(VisualDesktopController.TryMapScreenshotPoint(bounds, image, 800, 400, out var x, out var y));
        Assert.Equal(-physicalWidth / 2, x);
        Assert.Equal(physicalWidth / 4, y);
        Assert.Equal(dpiPercent, physicalWidth * 100 / 1600);
    }

    [Fact]
    public void StaleOrChangedWindowObservationsAreRejected()
    {
        var capturedAt = DateTimeOffset.UtcNow;
        var maxAge = TimeSpan.FromSeconds(30);

        Assert.True(VisualDesktopController.IsObservationFresh(
            capturedAt, capturedAt.AddSeconds(29), maxAge, true, true, true));
        Assert.False(VisualDesktopController.IsObservationFresh(
            capturedAt, capturedAt.AddSeconds(31), maxAge, true, true, true));
        Assert.False(VisualDesktopController.IsObservationFresh(
            capturedAt, capturedAt.AddSeconds(1), maxAge, true, false, true));
        Assert.False(VisualDesktopController.IsObservationFresh(
            capturedAt, capturedAt.AddSeconds(1), maxAge, true, true, false));
    }

    [Fact]
    public void AccessibleObservationRequiresFreshMatchingForegroundTarget()
    {
        var capturedAt = DateTimeOffset.UtcNow;
        var maxAge = TimeSpan.FromSeconds(30);

        Assert.True(VisualDesktopController.IsAccessibleObservationFresh(
            capturedAt, capturedAt.AddSeconds(29), maxAge, true, true, true));
        Assert.False(VisualDesktopController.IsAccessibleObservationFresh(
            capturedAt, capturedAt.AddSeconds(1), maxAge, true, false, true));
        Assert.False(VisualDesktopController.IsAccessibleObservationFresh(
            capturedAt, capturedAt.AddSeconds(1), maxAge, true, true, false));
        Assert.False(VisualDesktopController.IsAccessibleObservationFresh(
            capturedAt, capturedAt.AddSeconds(31), maxAge, true, true, true));
    }

    [Theory]
    [InlineData("activate_accessible_control", false, true, true)]
    [InlineData("activate_accessible_control", false, false, false)]
    [InlineData("click", false, true, false)]
    [InlineData("click", true, false, true)]
    public void OnlyAccessibleActionsCanUseFreshAccessibilityState(
        string action,
        bool screenshotCurrent,
        bool accessibleObservationCurrent,
        bool expected)
    {
        Assert.Equal(expected, VisualDesktopController.IsActionObservationCurrent(
            action, screenshotCurrent, accessibleObservationCurrent));
    }

    [Theory]
    [InlineData("focus_window", false)]
    [InlineData("capture_screen", true)]
    [InlineData("click", true)]
    [InlineData("type_text", true)]
    public void OnlyWindowSelectionCanBootstrapWithoutAnObservation(string action, bool expected)
    {
        Assert.Equal(expected, VisualDesktopController.RequiresCurrentObservation(action));
    }

    [Fact]
    public async Task RemoteCannotFocusOrCaptureWithoutLocalTaskAuthorization()
    {
        var dispatcher = new RestrictedCommandDispatcher();
        var taskId = Guid.NewGuid().ToString("D");

        var focus = await dispatcher.DispatchAsync(new RemoteCommand
        {
            Id = "focus-1",
            Command = "visual_action",
            Action = "focus_window",
            WindowTitle = "Calculator",
            TaskId = taskId
        }, CancellationToken.None);
        var capture = await dispatcher.DispatchAsync(new RemoteCommand
        {
            Id = "capture-1",
            Command = "capture_screen",
            Action = "window",
            WindowTitle = "Calculator",
            TaskId = taskId
        }, CancellationToken.None);

        Assert.False(focus.Ok);
        Assert.False(capture.Ok);
        Assert.Equal("local_authorization_required", focus.ErrorCode);
        Assert.Equal("local_authorization_required", capture.ErrorCode);
    }

    [Fact]
    public async Task FocusBootstrapReturnsActionableValidationCode()
    {
        var gate = new VisualAutopilotGate();
        var dispatcher = new RestrictedCommandDispatcher(gate);
        Assert.True(gate.Enable());
        var taskId = Guid.NewGuid().ToString("D");
        Assert.True(gate.StartTask(taskId, "Use Calculator.", out _));

        var reply = await dispatcher.DispatchAsync(new RemoteCommand
        {
            Id = "focus-1",
            Command = "visual_action",
            Action = "focus_window",
            WindowTitle = "",
            TaskId = taskId
        }, CancellationToken.None);

        Assert.False(reply.Ok);
        Assert.Equal("invalid_window_title", reply.ErrorCode);
        gate.EmergencyStop();
    }

    [Fact]
    public async Task RemoteCancellationCommandCancelsActiveTaskToken()
    {
        var gate = new VisualAutopilotGate();
        var dispatcher = new RestrictedCommandDispatcher(gate);
        Assert.True(gate.Enable());
        var taskId = Guid.NewGuid().ToString("D");
        Assert.True(gate.StartTask(taskId, "Wait for local approval.", out var token));

        var reply = await dispatcher.DispatchAsync(new RemoteCommand
        {
            Id = "cancel-1",
            Command = "visual_task_cancel",
            TaskId = taskId
        }, CancellationToken.None);

        Assert.True(reply.Ok);
        Assert.True(token.IsCancellationRequested);
        Assert.False(gate.TryGetTaskToken(taskId, out _));
    }

    [Fact]
    public async Task OnlyOneLocallyAuthorisedTaskCanBeActive()
    {
        var gate = new VisualAutopilotGate();
        var dispatcher = new RestrictedCommandDispatcher(gate);
        Assert.True(gate.Enable());
        var firstTask = Guid.NewGuid().ToString("D");
        var secondTask = Guid.NewGuid().ToString("D");

        var first = await dispatcher.DispatchAsync(new RemoteCommand
        {
            Id = "start-1",
            Command = "visual_task_start",
            TaskId = firstTask,
            Objective = "Inspect the current window."
        }, CancellationToken.None);
        var second = await dispatcher.DispatchAsync(new RemoteCommand
        {
            Id = "start-2",
            Command = "visual_task_start",
            TaskId = secondTask,
            Objective = "Open Calculator."
        }, CancellationToken.None);

        Assert.True(first.Ok);
        Assert.False(second.Ok);
        Assert.True(gate.CancelTask(firstTask));
    }

    [Fact]
    public async Task RestrictedCommandsRemainAvailableAndShellRemainsDenied()
    {
        var dispatcher = new RestrictedCommandDispatcher();

        var ping = await dispatcher.DispatchAsync(new RemoteCommand { Id = "ping-1", Command = "ping" }, CancellationToken.None);
        var shell = await dispatcher.DispatchAsync(new RemoteCommand { Id = "shell-1", Command = "run_shell" }, CancellationToken.None);

        Assert.True(ping.Ok);
        Assert.Equal("pong", ping.Message);
        Assert.False(shell.Ok);
    }

    [Theory]
    [InlineData("click", "Delete", null, true)]
    [InlineData("click", "Purchase now", null, true)]
    [InlineData("click", "Pay", null, true)]
    [InlineData("close_window", "Notepad", null, true)]
    [InlineData("key_press", "Notepad", "ALT+F4", true)]
    [InlineData("key_press", "Notepad", "DELETE", true)]
    [InlineData("click", "Continue", null, false)]
    [InlineData("click", "Button", null, false)]
    [InlineData("click", "", null, false)]
    [InlineData("key_press", "Message", "ENTER", false)]
    [InlineData("click", "Calculator", null, false)]
    [InlineData("type_text", "Message", null, false)]
    public void ConsequentialOrUnclearActionsRequireApproval(
        string action,
        string target,
        string? key,
        bool expected)
    {
        var requiresApproval = VisualDesktopController.RequiresApproval(
            new RemoteCommand { Action = action, Key = key },
            target);

        Assert.Equal(expected, requiresApproval);
    }

    [Theory]
    [InlineData("ControlType.Button", false)]
    [InlineData("ControlType.Hyperlink", false)]
    [InlineData("ControlType.Text", false)]
    public void ActionControlsRequireApprovalAfterTextEntry(string controlType, bool expected)
    {
        var requiresApproval = VisualDesktopController.RequiresApproval(
            new RemoteCommand { Action = "click" },
            "Message",
            controlType,
            afterTextEntry: true);

        Assert.Equal(expected, requiresApproval);
    }

    [Fact]
    public void DeepNonPasswordAncestorTreeIsNotBlockedAsPassword()
    {
        Assert.False(VisualDesktopController.HasPasswordAncestor(Enumerable.Repeat(false, 12)));
        Assert.True(VisualDesktopController.HasPasswordAncestor([false, false, false, false, false, false, true]));
    }

    [Fact]
    public void OrdinaryNamedButtonClickDoesNotRequireApprovalBeforeTextEntry()
    {
        Assert.False(VisualDesktopController.RequiresApproval(
            new RemoteCommand { Action = "click" },
            "Message",
            "ControlType.Button"));
    }

    [Fact]
    public void VisualGateEmitsProgressWaitingPausedAndCancelUpdatesForHud()
    {
        var gate = new VisualAutopilotGate();
        var updates = new List<VisualTaskUpdate>();
        gate.TaskChanged += updates.Add;

        Assert.True(gate.Enable());
        var taskId = Guid.NewGuid().ToString("D");
        Assert.True(gate.StartTask(taskId, "Operate UI", out var token));
        Assert.True(gate.UpdateTask(taskId, "Revalidating workflow selector."));
        Assert.True(gate.Pause(taskId, "Waiting for foreground."));
        Assert.True(gate.WaitingForForeground(taskId));
        Assert.True(gate.CancelTask(taskId));
        Assert.True(token.IsCancellationRequested);

        Assert.Contains(updates, u => u.Active && u.Progress == "Revalidating workflow selector.");
        Assert.Contains(updates, u => u.Active && u.Progress == "Waiting for foreground.");
        Assert.Contains(updates, u => !u.Active);
    }
}
