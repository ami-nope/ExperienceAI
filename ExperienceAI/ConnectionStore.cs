using System.IO;
using System.Security.Cryptography;
using System.Text.Json;

namespace ExperienceAI;

internal sealed class ConnectionProfile
{
    public required string Endpoint { get; init; }
    public required string Token { get; init; }

    internal bool Matches(string text) => string.Equals(Endpoint, text.Trim(), StringComparison.Ordinal);
}

internal sealed class ConnectionStore(string directory)
{
    private readonly string _file = Path.Combine(directory, "connection.dat");

    internal ConnectionProfile? Load()
    {
        if (!File.Exists(_file)) return null;
        var clear = ProtectedData.Unprotect(File.ReadAllBytes(_file), null, DataProtectionScope.CurrentUser);
        try
        {
            var profile = JsonSerializer.Deserialize<ConnectionProfile>(clear);
            if (profile is null || string.IsNullOrWhiteSpace(profile.Token) ||
                !Uri.TryCreate(profile.Endpoint, UriKind.Absolute, out var endpoint) ||
                endpoint.Scheme != "wss" || endpoint.Host.Length == 0 ||
                endpoint.UserInfo.Length != 0 || endpoint.Fragment.Length != 0)
                throw new InvalidDataException("Saved connection is invalid.");
            return profile;
        }
        finally { CryptographicOperations.ZeroMemory(clear); }
    }

    internal void Save(ConnectionProfile profile)
    {
        var clear = JsonSerializer.SerializeToUtf8Bytes(profile);
        byte[] encrypted;
        try { encrypted = ProtectedData.Protect(clear, null, DataProtectionScope.CurrentUser); }
        finally { CryptographicOperations.ZeroMemory(clear); }

        Directory.CreateDirectory(directory);
        var temporary = _file + "." + Guid.NewGuid().ToString("N");
        try
        {
            File.WriteAllBytes(temporary, encrypted);
            File.Move(temporary, _file, overwrite: true);
        }
        finally { File.Delete(temporary); }
    }

    internal void Forget()
    {
        if (Directory.Exists(directory)) File.Delete(_file);
    }
}
