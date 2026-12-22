using System.Diagnostics;
using System.ComponentModel;
using System.Text.Json.Serialization;

namespace ExperienceAI;

public sealed class RemoteCommand
{
    [JsonPropertyName("id")]
    public string? Id { get; set; }

    [JsonPropertyName("command")]
    public string? Command { get; set; }

    [JsonPropertyName("app")]
    public string? App { get; set; }
}

public sealed record CommandReply(string? Id, bool Ok, string Message);

public sealed class RestrictedCommandDispatcher
{
    private static readonly IReadOnlyDictionary<string, string> ApprovedApps =
        new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase)
        {
            ["notepad"] = "notepad.exe",
            ["calculator"] = "calc.exe"
        };

    public CommandReply Dispatch(RemoteCommand command)
    {
        if (string.IsNullOrWhiteSpace(command.Id) || command.Id.Length > 128)
        {
            return new CommandReply(null, false, "A command id of 1-128 characters is required.");
        }

        return command.Command?.ToLowerInvariant() switch
        {
            "ping" => new CommandReply(command.Id, true, "pong"),
            "get_status" => new CommandReply(
                command.Id,
                true,
                $"Restricted mode; Windows {Environment.OSVersion.Version}."),
            "launch_approved_app" => LaunchApprovedApp(command),
            _ => new CommandReply(command.Id, false, "Command is not allowlisted.")
        };
    }

    private static CommandReply LaunchApprovedApp(RemoteCommand command)
    {
        if (string.IsNullOrWhiteSpace(command.App) || !ApprovedApps.TryGetValue(command.App, out var executable))
        {
            return new CommandReply(command.Id, false, "App is not on the approved app list.");
        }

        try
        {
            var path = System.IO.Path.Combine(Environment.SystemDirectory, executable);
            using var process = Process.Start(new ProcessStartInfo(path) { UseShellExecute = false });
            return new CommandReply(command.Id, true, $"Started approved app: {command.App}.");
        }
        catch (Win32Exception ex)
        {
            return new CommandReply(command.Id, false, $"Could not start approved app: {ex.Message}");
        }
        catch (InvalidOperationException ex)
        {
            return new CommandReply(command.Id, false, $"Could not start approved app: {ex.Message}");
        }
    }
}
