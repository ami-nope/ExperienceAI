using ExperienceAI;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class VisualAutopilotGateTests
{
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
    [InlineData("click", "Continue", null, true)]
    [InlineData("click", "Button", null, true)]
    [InlineData("click", "", null, true)]
    [InlineData("key_press", "Message", "ENTER", true)]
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
    [InlineData("ControlType.Button", true)]
    [InlineData("ControlType.Hyperlink", true)]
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
    public void OrdinaryNamedButtonClickDoesNotRequireApprovalBeforeTextEntry()
    {
        Assert.False(VisualDesktopController.RequiresApproval(
            new RemoteCommand { Action = "click" },
            "Message",
            "ControlType.Button"));
    }
}
