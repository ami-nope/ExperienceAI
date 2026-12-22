using System.IO;

namespace ExperienceAI;

public sealed class ActivityLogger
{
    private readonly object _writeLock = new();
    private readonly string _logPath = Path.Combine(
        Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
        "ExperienceAI",
        "activity.log");

    public void Write(string entry)
    {
        var directory = Path.GetDirectoryName(_logPath)
            ?? throw new IOException("Could not resolve the activity log directory.");
        Directory.CreateDirectory(directory);
        lock (_writeLock)
        {
            File.AppendAllText(_logPath, entry + Environment.NewLine);
        }
    }
}
