using System.Runtime.InteropServices;
using System.Text.Json;
using NAudio.CoreAudioApi;

namespace ExperienceAI;

internal sealed class NativeAudioCapability(Func<string, CancellationToken, Task<bool>> approve)
{
    private readonly object _cacheSync = new();
    private DateTimeOffset _deviceCacheExpires;
    private JsonElement? _deviceCache;

    internal CommandReply ListDevices(RemoteCommand command)
    {
        lock (_cacheSync)
        {
            if (_deviceCache is { } cached && DateTimeOffset.UtcNow < _deviceCacheExpires)
                return new CommandReply(command.Id, true, "Cached audio endpoints listed.", cached);
        }

        try
        {
            using var enumerator = new MMDeviceEnumerator();
            var devices = new List<object>();
            AddDevices(enumerator, DataFlow.Render, "speakers", devices);
            AddDevices(enumerator, DataFlow.Capture, "microphone", devices);
            var data = Json(devices);
            lock (_cacheSync)
            {
                _deviceCache = data;
                _deviceCacheExpires = DateTimeOffset.UtcNow.AddSeconds(10);
            }
            return new CommandReply(command.Id, true, "Audio endpoints listed.", data);
        }
        catch (COMException)
        {
            return Failure(command, "Windows could not enumerate audio endpoints.", "audio_unavailable");
        }
    }

    internal async Task<CommandReply> ControlAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var flow = command.Target?.ToLowerInvariant() switch
        {
            "speakers" => DataFlow.Render,
            "microphone" => DataFlow.Capture,
            _ => (DataFlow?)null
        };
        if (flow is null)
            return Failure(command, "target must be speakers or microphone.", "invalid_audio_target");

        var operation = command.Operation?.ToLowerInvariant();
        if (operation is not ("get" or "set_volume" or "mute" or "unmute" or "toggle_mute"))
            return Failure(command, "operation must be get, set_volume, mute, unmute, or toggle_mute.", "invalid_audio_operation");
        if (operation == "set_volume" && command.Value is not (>= 0 and <= 100))
            return Failure(command, "value must be an integer from 0 to 100.", "invalid_audio_value");
        if (command.EndpointId is { Length: > 512 })
            return Failure(command, "endpoint_id is too long.", "invalid_audio_endpoint");

        try
        {
            using var enumerator = new MMDeviceEnumerator();
            using var device = ResolveEndpoint(enumerator, flow.Value, command.EndpointId);
            if (device is null)
                return Failure(command, "No active matching audio endpoint is available.", "audio_endpoint_unavailable");

            if (operation != "get")
            {
                var change = operation == "set_volume"
                    ? $"Set the {command.Target} volume on {device.FriendlyName} to {command.Value}%."
                    : $"{operation} the {command.Target} endpoint {device.FriendlyName}.";
                var approved = await approve(change, cancellationToken).ConfigureAwait(false);
                cancellationToken.ThrowIfCancellationRequested();
                if (!approved)
                    return Failure(command, "The local user did not approve this audio-setting change.", "local_approval_denied");

                switch (operation)
                {
                    case "set_volume":
                        device.AudioEndpointVolume.MasterVolumeLevelScalar = command.Value!.Value / 100f;
                        break;
                    case "mute":
                        device.AudioEndpointVolume.Mute = true;
                        break;
                    case "unmute":
                        device.AudioEndpointVolume.Mute = false;
                        break;
                    case "toggle_mute":
                        device.AudioEndpointVolume.Mute = !device.AudioEndpointVolume.Mute;
                        break;
                }
            }

            return new CommandReply(command.Id, true,
                $"Audio endpoint {operation} completed.",
                Json(new
                {
                    endpoint_id = device.ID,
                    endpoint_name = device.FriendlyName,
                    target = command.Target,
                    volume_percent = (int)Math.Round(device.AudioEndpointVolume.MasterVolumeLevelScalar * 100),
                    muted = device.AudioEndpointVolume.Mute
                }));
        }
        catch (COMException)
        {
            return Failure(command, "Windows could not access the requested audio endpoint.", "audio_unavailable");
        }
        catch (InvalidOperationException ex)
        {
            return Failure(command, "Windows could not apply the audio change: " + ex.Message, "audio_operation_failed");
        }
    }

    private static void AddDevices(
        MMDeviceEnumerator enumerator,
        DataFlow flow,
        string target,
        ICollection<object> destination)
    {
        var devices = enumerator.EnumerateAudioEndPoints(flow, DeviceState.Active);
        using var defaultDevice = enumerator.HasDefaultAudioEndpoint(flow, Role.Multimedia)
            ? enumerator.GetDefaultAudioEndpoint(flow, Role.Multimedia)
            : null;
        var defaultId = defaultDevice?.ID;
        for (var index = 0; index < devices.Count; index++)
        {
            using var device = devices[index];
            var isDefault = string.Equals(defaultId, device.ID, StringComparison.OrdinalIgnoreCase);
            destination.Add(new { endpoint_id = device.ID, name = device.FriendlyName, target, is_default = isDefault });
        }
    }

    private static MMDevice? ResolveEndpoint(MMDeviceEnumerator enumerator, DataFlow flow, string? endpointId)
    {
        if (!string.IsNullOrWhiteSpace(endpointId))
        {
            var devices = enumerator.EnumerateAudioEndPoints(flow, DeviceState.Active);
            for (var index = 0; index < devices.Count; index++)
            {
                var device = devices[index];
                if (string.Equals(device.ID, endpointId, StringComparison.OrdinalIgnoreCase))
                    return device;
                device.Dispose();
            }
            return null;
        }
        if (!enumerator.HasDefaultAudioEndpoint(flow, Role.Multimedia))
            return null;
        return enumerator.GetDefaultAudioEndpoint(flow, Role.Multimedia);
    }

    private static JsonElement Json<T>(T value) => JsonSerializer.SerializeToElement(value);

    private static CommandReply Failure(RemoteCommand command, string message, string code) =>
        new(command.Id, false, message, ErrorCode: code);
}
