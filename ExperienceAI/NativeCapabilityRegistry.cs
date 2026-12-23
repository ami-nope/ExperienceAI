using System.Text.Json;

namespace ExperienceAI;

internal sealed class NativeCapabilityRegistry
{
    private readonly NativeSettingsStore _settings;
    private readonly NativeWindowManager _windows;
    private readonly NativeTextInputCapability _textInput;
    private readonly NativeApplicationCapability _applications;
    private readonly NativeAudioCapability _audio;
    private readonly NativeDocumentCapability _documents;
    private readonly NativeMediaCapability _media = new();
    private readonly NativeScreenshotCapability _screenshot;
    private readonly NativeBluetoothCapability _bluetooth;
    private readonly NativeCalculatorCapability _calculator;
    private readonly NativeBrowserAutomationCapability _browserAutomation;
    private readonly NativeSystemCapabilities _system;

    internal NativeCapabilityRegistry(
        NativeSettingsStore settings,
        Func<string, CancellationToken, Task<bool>> approve,
        IProcessStarter? processStarter = null,
        IWindowBackend? windowBackend = null,
        IFocusedInputBackend? inputBackend = null,
        ISpotifyPlaybackBackend? spotifyPlayback = null,
        IScreenshotBackend? screenshotBackend = null,
        Func<string, bool>? executePowerAction = null,
        IBluetoothBackend? bluetoothBackend = null,
        ICalculatorBackend? calculatorBackend = null,
        IBrowserAutomationBackend? browserBackend = null)
    {
        _settings = settings;
        _windows = new NativeWindowManager(windowBackend);
        _textInput = new NativeTextInputCapability(_windows, inputBackend);
        var starter = processStarter ?? new SystemProcessStarter();
        var catalog = new NativeApplicationCatalog(settings);
        _applications = new NativeApplicationCapability(catalog, settings, starter, approve, _windows, spotifyPlayback);
        _audio = new NativeAudioCapability(approve);
        _documents = new NativeDocumentCapability(settings, starter);
        _screenshot = new NativeScreenshotCapability(settings, _windows, screenshotBackend);
        _bluetooth = new NativeBluetoothCapability(bluetoothBackend);
        _calculator = new NativeCalculatorCapability(_windows, calculatorBackend);
        _browserAutomation = new NativeBrowserAutomationCapability(_windows, _applications, browserBackend);
        _system = new NativeSystemCapabilities(approve, executePowerAction: executePowerAction);
    }

    internal Task<CommandReply?> DispatchAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        Task<CommandReply?>? result = command.Command?.ToLowerInvariant() switch
        {
            "get_status" => Wrap(_system.GetStatusAsync(command, cancellationToken)),
            "list_applications" => Task.FromResult<CommandReply?>(_applications.ListApplications(command)),
            "launch_application" => Wrap(_applications.LaunchAsync(command, cancellationToken)),
            "manage_application" => Wrap(_applications.ManageAsync(command, cancellationToken)),
            "window_action" => Wrap(_windows.ExecuteActionAsync(command, cancellationToken)),
            "type_text" => Wrap(_textInput.TypeTextAsync(command, cancellationToken)),
            "keyboard_shortcut" => Wrap(_textInput.ExecuteShortcutAsync(command, cancellationToken)),
            "browser_action" => Wrap(_textInput.ExecuteBrowserActionAsync(command, cancellationToken)),
            "open_url" => Wrap(_applications.OpenUrlAsync(command, cancellationToken)),
            "search_web" => Wrap(_applications.SearchWebAsync(command, cancellationToken)),
            "open_website" => Wrap(_applications.OpenWebsiteAsync(command, cancellationToken)),
            "spotify_search" => Task.FromResult<CommandReply?>(_applications.SpotifySearch(command)),
            "spotify_play" => Wrap(_applications.SpotifyPlayAsync(command, cancellationToken)),
            "open_folder" => Wrap(_applications.OpenFolderAsync(command, cancellationToken)),
            "list_audio_devices" => Task.FromResult<CommandReply?>(_audio.ListDevices(command)),
            "audio_control" => Wrap(_audio.ControlAsync(command, cancellationToken)),
            "media_control" => Wrap(_media.ExecuteAsync(command, cancellationToken)),
            "display_action" => command.Operation?.ToLowerInvariant() switch
            {
                "list" => Task.FromResult<CommandReply?>(_system.ListDisplays(command)),
                "get_brightness" => Wrap(_system.GetBrightnessAsync(command, cancellationToken)),
                "set_brightness" => Wrap(_system.SetBrightnessAsync(command, cancellationToken)),
                "brightness_up" => Wrap(_system.AdjustBrightnessAsync(command, increase: true, cancellationToken)),
                "brightness_down" => Wrap(_system.AdjustBrightnessAsync(command, increase: false, cancellationToken)),
                _ => Task.FromResult<CommandReply?>(new CommandReply(command.Id, false,
                    "operation must be list, get_brightness, set_brightness, brightness_up, or brightness_down.",
                    ErrorCode: "invalid_display_operation"))
            },
            "create_document" => Task.FromResult<CommandReply?>(_documents.Create(command)),
            "document_action" => Wrap(_documents.ExecuteActionAsync(command, _windows, _textInput, cancellationToken)),
            "list_routines" => Task.FromResult<CommandReply?>(ListRoutines(command)),
            "run_routine" => Wrap(RunRoutineAsync(command, cancellationToken)),
            "take_screenshot" => Wrap(_screenshot.CaptureAsync(command, cancellationToken)),
            "bluetooth_action" => Wrap(_bluetooth.ExecuteAsync(command, cancellationToken)),
            "calculator_action" => Wrap(_calculator.EvaluateAsync(command, cancellationToken)),
            "calculator_read_display" => Wrap(_calculator.ReadDisplayAsync(command, cancellationToken)),
            "browser_dom_action" => Wrap(_browserAutomation.ExecuteAsync(command, cancellationToken)),
            "power_action" => Wrap(_system.PowerAsync(command, cancellationToken)),
            _ => null
        };
        return result ?? Task.FromResult<CommandReply?>(null);
    }

    internal Task<CommandReply> LaunchVisualAppAsync(RemoteCommand command, CancellationToken cancellationToken) =>
        _applications.LaunchAsync(command, cancellationToken);

    internal CommandReply ListRoutines(RemoteCommand command)
    {
        var routines = _settings.Current.Routines
            .OrderBy(pair => pair.Key, StringComparer.OrdinalIgnoreCase)
            .Select(pair => new
            {
                name = pair.Key,
                step_count = pair.Value.Count,
                commands = pair.Value.Select(step => step.Command).ToArray()
            })
            .ToArray();
        return new CommandReply(command.Id, true, $"{routines.Length} routines configured.",
            JsonSerializer.SerializeToElement(routines));
    }

    internal async Task<CommandReply> RunRoutineAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var name = command.Target?.Trim();
        if (string.IsNullOrWhiteSpace(name))
            return new CommandReply(command.Id, false, "target must name a configured routine.",
                ErrorCode: "invalid_routine");

        var routines = _settings.Current.Routines;
        if (!routines.TryGetValue(name, out var steps) || steps.Count == 0)
            return new CommandReply(command.Id, false, $"Routine '{name}' is not configured.",
                ErrorCode: "routine_not_found");

        var results = new List<object>(steps.Count);
        long totalActivationMs = 0;
        var hasActivation = false;

        for (var i = 0; i < steps.Count; i++)
        {
            cancellationToken.ThrowIfCancellationRequested();
            var step = steps[i];
            var stepCommand = new RemoteCommand
            {
                Id = $"{command.Id}-step-{i + 1}",
                Command = step.Command,
                App = step.App,
                Operation = step.Operation,
                Browser = step.Browser,
                Url = step.Url,
                Engine = step.Engine,
                Query = step.Query,
                Target = step.Target,
                Value = step.Value,
                DisplayIndex = step.DisplayIndex,
                Folder = step.Folder,
                Title = step.Title,
                Format = step.Format,
                Position = step.Position,
                Width = step.Width,
                Height = step.Height,
                Direction = step.Direction,
                Shortcut = step.Shortcut,
                WindowTitle = step.WindowTitle
            };

            var reply = await DispatchAsync(stepCommand, cancellationToken).ConfigureAwait(false);
            if (reply is null)
                reply = new CommandReply(stepCommand.Id, false, $"Unsupported routine command '{step.Command}'.",
                    ErrorCode: "command_not_allowlisted");

            if (reply.WindowActivationMs is { } actMs)
            {
                totalActivationMs += actMs;
                hasActivation = true;
            }
            results.Add(new { step = i + 1, command = step.Command, ok = reply.Ok, message = reply.Message, error_code = reply.ErrorCode });

            if (!reply.Ok)
            {
                return new CommandReply(command.Id, false,
                    $"Routine '{name}' stopped at step {i + 1} ({step.Command}): {reply.Message}",
                    JsonSerializer.SerializeToElement(new { routine = name, completed = i, failed_step = i + 1, steps = results }),
                    ErrorCode: reply.ErrorCode ?? "routine_step_failed",
                    WindowActivationMs: hasActivation ? totalActivationMs : null);
            }
        }

        return new CommandReply(command.Id, true,
            $"Routine '{name}' completed ({steps.Count} steps).",
            JsonSerializer.SerializeToElement(new { routine = name, completed = steps.Count, steps = results }),
            WindowActivationMs: hasActivation ? totalActivationMs : null);
    }

    private static async Task<CommandReply?> Wrap(Task<CommandReply> operation) =>
        await operation.ConfigureAwait(false);
}
