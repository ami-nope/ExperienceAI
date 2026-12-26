using System.Text.Json.Serialization;

namespace ExperienceAI.LocalAI;

public sealed record LocalEscalationContext(
    [property: JsonPropertyName("reason")] string Reason,
    [property: JsonPropertyName("preferred_tier")] string PreferredTier, // "luna" | "terra"
    [property: JsonPropertyName("completed_steps")] IReadOnlyList<string> CompletedSteps,
    [property: JsonPropertyName("world_summary")] string WorldSummary,
    [property: JsonPropertyName("foreground_app")] string? ForegroundApp = null,
    [property: JsonPropertyName("foreground_title")] string? ForegroundTitle = null);

internal interface ICloudEscalationSink
{
    Task<bool> EscalateAsync(string requestId, string goal, LocalEscalationContext context, CancellationToken cancellationToken);
}

internal sealed class WebSocketCloudEscalationSink : ICloudEscalationSink
{
    private readonly WebSocketConnection _connection;

    internal WebSocketCloudEscalationSink(WebSocketConnection connection)
    {
        _connection = connection;
    }

    public async Task<bool> EscalateAsync(string requestId, string goal, LocalEscalationContext context, CancellationToken cancellationToken)
    {
        if (!_connection.IsConnected)
            return false;
        return await _connection.SendAppTaskAsync(requestId, "run", message: goal, cancellationToken: cancellationToken, escalation: context)
            .ConfigureAwait(false);
    }
}
