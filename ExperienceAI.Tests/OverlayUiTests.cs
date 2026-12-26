using System.Windows;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class OverlayUiTests
{
    [Theory]
    [InlineData("Orchestrating", 12)]
    [InlineData("Active", 6)]
    [InlineData("Waiting", 6)]
    [InlineData("Approval", 6)]
    public void TaskBorder_UsesQuarterSizedDepthDips(string modeName, int expected)
    {
        var mode = Enum.Parse<TaskBorder.Mode>(modeName);
        Assert.Equal(expected, TaskBorder.ComputeDepthDips(mode));
    }

    [Theory]
    [InlineData(6, 1.0, 6)]
    [InlineData(6, 1.5, 9)]
    [InlineData(12, 1.25, 15)]
    [InlineData(2, 1.0, 4)]
    public void TaskBorder_ComputesScaledEdgePixelDepthWithFloor(int depthDips, double scale, int expected)
    {
        Assert.Equal(expected, TaskBorder.ComputeEdgePixelDepth(depthDips, scale));
    }

    [Fact]
    public void NativeActionHud_CentersAtTopWithTenPixelOffset()
    {
        var (left, top) = NativeActionHud.ComputeTopCenterPosition(new Rect(0, 0, 1920, 1080), 360, 64);
        Assert.Equal(780, left, 3);
        Assert.Equal(10, top, 3);
    }

    [Fact]
    public void NativeActionHud_CentersOnSecondaryMonitorWorkArea()
    {
        var (left, top) = NativeActionHud.ComputeTopCenterPosition(new Rect(1920, 40, 1280, 720), 280, 60);
        Assert.Equal(2420, left, 3);
        Assert.Equal(50, top, 3);
    }

    [Fact]
    public void NativeActionHud_RespectsCustomTopMarginAndLeftPaddingClamp()
    {
        var (left, top) = NativeActionHud.ComputeTopCenterPosition(new Rect(0, 0, 200, 500), 300, 60, 12);
        Assert.Equal(8, left, 3);
        Assert.Equal(12, top, 3);
    }

    [Fact]
    public void AgentCursorMath_ComputesClampedGlideDuration()
    {
        Assert.Equal(0, AgentCursorMath.ComputeGlideDurationMs(0));
        Assert.Equal(0, AgentCursorMath.ComputeGlideDurationMs(1.5));
        Assert.InRange(AgentCursorMath.ComputeGlideDurationMs(10), 120, 280);
        Assert.Equal(280, AgentCursorMath.ComputeGlideDurationMs(5000));
    }

    [Fact]
    public void AgentCursorMath_EvaluatesCurvedArcWithExactEndpoints()
    {
        var start = AgentCursorMath.EvaluateArcPoint(100, 100, 500, 100, 0.0);
        var mid = AgentCursorMath.EvaluateArcPoint(100, 100, 500, 100, 0.5);
        var end = AgentCursorMath.EvaluateArcPoint(100, 100, 500, 100, 1.0);

        Assert.Equal(100, start.X, 3);
        Assert.Equal(100, start.Y, 3);
        Assert.Equal(500, end.X, 3);
        Assert.Equal(100, end.Y, 3);
        Assert.True(Math.Abs(mid.Y - 100) > 5.0, "Midpoint should bow smoothly off the straight line.");
    }

    [Theory]
    [InlineData(-100, 0, -12)]
    [InlineData(0, 10, 0)]
    [InlineData(100, 0, 12)]
    public void AgentCursorMath_ClampsVelocityTilt(double dx, double dy, double expected)
    {
        Assert.Equal(expected, AgentCursorMath.ComputeTiltDegrees(dx, dy), 3);
    }

    [Fact]
    public void AgentCursorMath_PolitelyDodgesWhenUserCursorIsClose()
    {
        var far = AgentCursorMath.ComputePoliteDodgeTarget(500, 500, 700, 700);
        Assert.False(far.ShouldDodge);

        var close = AgentCursorMath.ComputePoliteDodgeTarget(500, 500, 480, 500);
        Assert.True(close.ShouldDodge);
        Assert.True(close.NewX > 500);
        Assert.Equal(500, close.NewY, 3);
    }
}
