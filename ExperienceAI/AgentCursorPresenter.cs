namespace ExperienceAI;

internal interface IAgentCursorPresenter : IDisposable
{
    void ShowAt(int screenX, int screenY);
    int MoveTo(int screenX, int screenY);
    void AnimateClick(int screenX, int screenY, string kind);
    void AnimateDrag(int fromX, int fromY, int toX, int toY, int durationMs);
    void AnimateScroll(int screenX, int screenY, int horizontal, int vertical);
    void SetTyping(bool active, int? screenX = null, int? screenY = null);
    void Hide(bool immediate = false);
}

internal sealed class NullAgentCursorPresenter : IAgentCursorPresenter
{
    internal static readonly NullAgentCursorPresenter Instance = new();

    private NullAgentCursorPresenter() { }

    public void ShowAt(int screenX, int screenY) { }
    public int MoveTo(int screenX, int screenY) => 0;
    public void AnimateClick(int screenX, int screenY, string kind) { }
    public void AnimateDrag(int fromX, int fromY, int toX, int toY, int durationMs) { }
    public void AnimateScroll(int screenX, int screenY, int horizontal, int vertical) { }
    public void SetTyping(bool active, int? screenX = null, int? screenY = null) { }
    public void Hide(bool immediate = false) { }
    public void Dispose() { }
}

internal static class AgentCursorMath
{
    internal static int ComputeGlideDurationMs(double distancePx)
    {
        if (distancePx < 2.0)
            return 0;
        var scaled = 100.0 + distancePx * 0.28;
        return (int)Math.Round(Math.Clamp(scaled, 120.0, 280.0));
    }

    internal static (double X, double Y) EvaluateArcPoint(
        double x0, double y0, double x1, double y1, double t)
    {
        var clamped = Math.Clamp(t, 0.0, 1.0);
        // Smooth cubic ease-out so the cursor arrives softly.
        var eased = 1.0 - Math.Pow(1.0 - clamped, 3.0);

        var dx = x1 - x0;
        var dy = y1 - y0;
        var dist = Math.Sqrt(dx * dx + dy * dy);
        if (dist < 1e-3)
            return (x1, y1);

        var bow = Math.Min(32.0, dist * 0.14);
        var perpX = -dy / dist;
        var perpY = dx / dist;
        var cx = (x0 + x1) * 0.5 + perpX * bow;
        var cy = (y0 + y1) * 0.5 + perpY * bow;

        var u = 1.0 - eased;
        var x = u * u * x0 + 2.0 * u * eased * cx + eased * eased * x1;
        var y = u * u * y0 + 2.0 * u * eased * cy + eased * eased * y1;
        return (x, y);
    }

    internal static double ComputeTiltDegrees(double dx, double dy)
    {
        _ = dy;
        return Math.Clamp(dx * 0.55, -12.0, 12.0);
    }

    internal static (bool ShouldDodge, double NewX, double NewY) ComputePoliteDodgeTarget(
        double agentX,
        double agentY,
        double userX,
        double userY,
        double triggerRadius = 46.0,
        double dodgeDistance = 58.0)
    {
        var dx = agentX - userX;
        var dy = agentY - userY;
        var dist = Math.Sqrt(dx * dx + dy * dy);
        if (dist >= triggerRadius)
            return (false, agentX, agentY);

        double nx, ny;
        if (dist < 1e-3)
        {
            nx = 0.70710678;
            ny = -0.70710678;
        }
        else
        {
            nx = dx / dist;
            ny = dy / dist;
        }

        return (true, agentX + nx * dodgeDistance, agentY + ny * dodgeDistance);
    }
}
