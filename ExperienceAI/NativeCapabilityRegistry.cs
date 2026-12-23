namespace ExperienceAI;

internal sealed class NativeCapabilityRegistry
{
    private readonly NativeApplicationCapability _applications;
    private readonly NativeAudioCapability _audio;
    private readonly NativeDocumentCapability _documents;
    private readonly NativeMediaCapability _media = new();
    private readonly NativeSystemCapabilities _system;

    internal NativeCapabilityRegistry(
        NativeSettingsStore settings,
        Func<string, CancellationToken, Task<bool>> approve,
        IProcessStarter? processStarter = null)
    {
        var catalog = new NativeApplicationCatalog(settings);
        _applications = new NativeApplicationCapability(
            catalog, settings, processStarter ?? new SystemProcessStarter(), approve);
        _audio = new NativeAudioCapability(approve);
        _documents = new NativeDocumentCapability(settings);
        _system = new NativeSystemCapabilities(approve);
    }

    internal Task<CommandReply?> DispatchAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        Task<CommandReply?>? result = command.Command?.ToLowerInvariant() switch
        {
            "get_status" => Wrap(_system.GetStatusAsync(command, cancellationToken)),
            "list_applications" => Task.FromResult<CommandReply?>(_applications.ListApplications(command)),
            "launch_application" => Task.FromResult<CommandReply?>(_applications.Launch(command)),
            "manage_application" => Wrap(_applications.ManageAsync(command, cancellationToken)),
            "open_url" => Task.FromResult<CommandReply?>(_applications.OpenUrl(command)),
            "search_web" => Task.FromResult<CommandReply?>(_applications.SearchWeb(command)),
            "open_website" => Task.FromResult<CommandReply?>(_applications.OpenWebsite(command)),
            "spotify_search" => Task.FromResult<CommandReply?>(_applications.SpotifySearch(command)),
            "open_folder" => Task.FromResult<CommandReply?>(_applications.OpenFolder(command)),
            "list_audio_devices" => Task.FromResult<CommandReply?>(_audio.ListDevices(command)),
            "audio_control" => Wrap(_audio.ControlAsync(command, cancellationToken)),
            "media_control" => Wrap(_media.ExecuteAsync(command, cancellationToken)),
            "display_action" => command.Operation?.ToLowerInvariant() switch
            {
                "list" => Task.FromResult<CommandReply?>(_system.ListDisplays(command)),
                "set_brightness" => Wrap(_system.SetBrightnessAsync(command, cancellationToken)),
                _ => Task.FromResult<CommandReply?>(new CommandReply(command.Id, false,
                    "operation must be list or set_brightness.", ErrorCode: "invalid_display_operation"))
            },
            "create_document" => Task.FromResult<CommandReply?>(_documents.Create(command)),
            "power_action" => Wrap(_system.PowerAsync(command, cancellationToken)),
            _ => null
        };
        return result ?? Task.FromResult<CommandReply?>(null);
    }

    private static Task<CommandReply?> Wrap(Task<CommandReply> operation) =>
        WrapAsync(operation);

    private static async Task<CommandReply?> WrapAsync(Task<CommandReply> operation) =>
        await operation.ConfigureAwait(false);
}
