using System.IO;

namespace ExperienceAI;

public static class DeviceIdentity
{
    public static string GetOrCreate()
    {
        var directory = Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "ExperienceAI");
        var path = Path.Combine(directory, "device-id");

        Directory.CreateDirectory(directory);
        if (File.Exists(path))
        {
            var storedId = File.ReadAllText(path).Trim();
            if (Guid.TryParseExact(storedId, "D", out var parsedId))
            {
                return parsedId.ToString("D");
            }
        }

        var deviceId = Guid.NewGuid().ToString("D");
        var temporaryPath = Path.Combine(directory, $"device-id.{Guid.NewGuid():N}.tmp");
        File.WriteAllText(temporaryPath, deviceId);
        File.Move(temporaryPath, path, true);
        return deviceId;
    }
}
