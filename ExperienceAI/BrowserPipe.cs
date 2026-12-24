using System.Diagnostics;
using System.IO;
using System.IO.Pipes;
using System.Runtime.InteropServices;
using System.Text.Json;
using Microsoft.Win32;
using Microsoft.Win32.SafeHandles;

namespace ExperienceAI;

internal static class BrowserPipe
{
    internal const string Name = "ExperienceAI.EXPaiBr.v1";
    private const int Max = 900_000;

    [DllImport("kernel32.dll")]
    private static extern bool GetNamedPipeClientProcessId(SafePipeHandle pipe, out int pid);
    [DllImport("kernel32.dll")]
    private static extern bool GetNamedPipeServerProcessId(SafePipeHandle pipe, out int pid);

    // Pipe ACL checks the Windows identity. Also pin both executable paths at setup.
    internal static void Authenticate(PipeStream stream, bool host)
    {
        int pid;
        if (!(host ? GetNamedPipeServerProcessId(stream.SafePipeHandle, out pid)
                   : GetNamedPipeClientProcessId(stream.SafePipeHandle, out pid)))
            throw new UnauthorizedAccessException();
        using var process = Process.GetProcessById(pid);
        var path = Registry.GetValue(@"HKEY_CURRENT_USER\Software\ExperienceAI\EXPaiBr",
            host ? "Client" : "Host", null) as string;
        var actual = process.MainModule?.FileName;
        if (string.IsNullOrEmpty(path) || !string.Equals(actual, path, StringComparison.OrdinalIgnoreCase))
        {
            Debug.WriteLine($"EXPaiBr pipe auth failed: expected='{path}' actual='{actual}'");
            throw new UnauthorizedAccessException($"EXPaiBr executable mismatch (expected {path ?? "unregistered"}).");
        }
    }

    internal static async Task<byte[]> Read(Stream input, CancellationToken token)
    {
        var header = new byte[4];
        await input.ReadExactlyAsync(header, token);
        var length = BitConverter.ToInt32(header);
        if (length is < 2 or > Max) throw new InvalidDataException();
        var body = new byte[length];
        await input.ReadExactlyAsync(body, token);
        using var json = JsonDocument.Parse(body, new JsonDocumentOptions { MaxDepth = 16 });
        if (!json.RootElement.TryGetProperty("v", out var v) || v.GetInt32() != 1)
            throw new InvalidDataException("Unsupported EXPaiBr protocol");
        return body;
    }

    internal static async Task Write(Stream output, byte[] body, CancellationToken token)
    {
        if (body.Length > Max) throw new InvalidDataException();
        await output.WriteAsync(BitConverter.GetBytes(body.Length), token);
        await output.WriteAsync(body, token);
        await output.FlushAsync(token);
    }
}
