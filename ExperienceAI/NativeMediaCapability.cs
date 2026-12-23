using System.Runtime.InteropServices;
using System.Text.Json;
using Windows.Media.Control;

namespace ExperienceAI;

internal sealed class NativeMediaCapability
{
    internal async Task<CommandReply> ExecuteAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var operation = command.Operation?.ToLowerInvariant();
        if (operation is not ("list" or "play" or "pause" or "toggle" or "next" or "previous"))
            return Failure(command, "operation must be list, play, pause, toggle, next, or previous.", "invalid_media_operation");
        if (command.App is { Length: > 32 } || command.App is not null &&
            command.App.ToLowerInvariant() is not ("spotify" or "chrome" or "brave" or "edge" or "firefox"))
            return Failure(command, "app must be a supported media source.", "invalid_media_app");

        try
        {
            cancellationToken.ThrowIfCancellationRequested();
            var manager = await GlobalSystemMediaTransportControlsSessionManager.RequestAsync();
            var sessions = manager.GetSessions().ToArray();
            if (operation == "list")
            {
                var available = sessions.Select(session => new
                {
                    app = session.SourceAppUserModelId,
                    current = ReferenceEquals(manager.GetCurrentSession(), session)
                }).ToArray();
                return new CommandReply(command.Id, true, "Media sessions listed.", Json(available));
            }

            var session = SelectSession(manager, sessions, command.App);
            if (session is null)
                return Failure(command, "No matching active Windows media session is available.", "media_session_unavailable");

            cancellationToken.ThrowIfCancellationRequested();
            var succeeded = operation switch
            {
                "play" => await session.TryPlayAsync(),
                "pause" => await session.TryPauseAsync(),
                "toggle" => await session.TryTogglePlayPauseAsync(),
                "next" => await session.TrySkipNextAsync(),
                "previous" => await session.TrySkipPreviousAsync(),
                _ => false
            };
            return succeeded
                ? new CommandReply(command.Id, true, $"Media {operation} requested for {session.SourceAppUserModelId}.")
                : Failure(command, $"The selected media session does not support {operation}.", "media_operation_unsupported");
        }
        catch (COMException)
        {
            return Failure(command, "Windows could not access media sessions.", "media_unavailable");
        }
        catch (InvalidOperationException ex)
        {
            return Failure(command, "Windows could not control the media session: " + ex.Message, "media_operation_failed");
        }
    }

    private static GlobalSystemMediaTransportControlsSession? SelectSession(
        GlobalSystemMediaTransportControlsSessionManager manager,
        IReadOnlyList<GlobalSystemMediaTransportControlsSession> sessions,
        string? app)
    {
        if (string.IsNullOrWhiteSpace(app))
            return manager.GetCurrentSession() ?? sessions.FirstOrDefault();
        return sessions.FirstOrDefault(session =>
            session.SourceAppUserModelId.Contains(app, StringComparison.OrdinalIgnoreCase));
    }

    private static JsonElement Json<T>(T value) => JsonSerializer.SerializeToElement(value);

    private static CommandReply Failure(RemoteCommand command, string message, string code) =>
        new(command.Id, false, message, ErrorCode: code);
}
