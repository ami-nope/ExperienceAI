using System.Collections.Concurrent;
using System.IO;
using System.IO.Pipes;
using System.Text.Json;

namespace ExperienceAI;

internal sealed record BrowserHealthSnapshot(
    bool LocalConnected,
    bool VpsConnected,
    bool VpsProtocolCompatible,
    bool ServerAssistanceAvailable,
    int ProtocolVersion,
    JsonElement? Providers,
    string Diagnostic,
    long VpsLatencyMs);

internal static class BrowserCompanion
{
    internal const int ExpectedProtocolVersion = 2;

    private static readonly SemaphoreSlim Writer = new(1);
    private static readonly ConcurrentDictionary<string, TaskCompletionSource<BrowserDomResult>> Pending = new();
    private static readonly JsonSerializerOptions Json = new(JsonSerializerDefaults.Web)
    {
        DefaultIgnoreCondition = System.Text.Json.Serialization.JsonIgnoreCondition.WhenWritingNull
    };
    private static readonly object HealthSync = new();

    private static volatile NamedPipeServerStream? _peer;
    private static volatile bool _armed;
    private static volatile bool _autopilot;
    private static volatile Func<byte[], Task>? _forward;
    private static volatile bool _vpsProtocolCompatible;
    private static volatile bool _serverAssistanceAvailable;
    private static int _vpsProtocolVersion;
    private static JsonElement? _providers;
    private static string _diagnostic = "Not connected to ExperienceAI server.";
    private static long _vpsLatencyMs;
    private static string? _activeProbeId;
    private static long _probeStartedTicks;
    private static CancellationTokenSource? _probeCts;
    private static CancellationTokenSource? _sampling;

    internal static event Action<string, bool>? Status;
    internal static event Action<BrowserHealthSnapshot>? HealthChanged;
    internal static Func<bool>? CanSample;

    internal static BrowserHealthSnapshot GetHealth()
    {
        lock (HealthSync)
        {
            var localConnected = _peer != null;
            var vpsConnected = _forward != null;
            return new BrowserHealthSnapshot(
                localConnected,
                vpsConnected,
                vpsConnected && _vpsProtocolCompatible,
                vpsConnected && _vpsProtocolCompatible && _serverAssistanceAvailable,
                _vpsProtocolVersion,
                _providers,
                _diagnostic,
                _vpsLatencyMs);
        }
    }

    internal static void ClearVpsForward(Func<byte[], Task> expected)
    {
        if (ReferenceEquals(_forward, expected))
            SetVpsForward(null);
    }

    internal static void SetVpsForward(Func<byte[], Task>? forward)
    {
        _forward = forward;
        _probeCts?.Cancel();
        if (forward is null)
        {
            lock (HealthSync)
            {
                _vpsProtocolCompatible = false;
                _serverAssistanceAvailable = false;
                _vpsProtocolVersion = 0;
                _providers = null;
                _vpsLatencyMs = 0;
                _activeProbeId = null;
                _diagnostic = "ExperienceAI Windows client is offline from the VPS.";
            }
            PublishHealth();
            return;
        }

        lock (HealthSync)
        {
            _vpsProtocolCompatible = false;
            _serverAssistanceAvailable = false;
            _diagnostic = "Checking VPS EXPaiBr protocol compatibility...";
        }
        PublishHealth();
        _ = Task.Run(ProbeVpsCapabilitiesAsync);
    }

    internal static async Task ProbeVpsCapabilitiesAsync()
    {
        var forward = _forward;
        if (forward is null)
            return;

        _probeCts?.Cancel();
        using var cts = new CancellationTokenSource(TimeSpan.FromSeconds(3));
        _probeCts = cts;
        var probeId = Guid.NewGuid().ToString("D");
        lock (HealthSync)
        {
            _activeProbeId = probeId;
            _probeStartedTicks = Environment.TickCount64;
        }

        try
        {
            var payload = JsonSerializer.SerializeToUtf8Bytes(new
            {
                v = 1,
                kind = "probe",
                id = probeId,
                protocolVersion = ExpectedProtocolVersion
            }, Json);
            await forward(payload).ConfigureAwait(false);
            await Task.Delay(Timeout.Infinite, cts.Token).ConfigureAwait(false);
        }
        catch (OperationCanceledException)
        {
            // Either cancelled because capabilities arrived or the 3s probe window elapsed.
            var timedOut = false;
            lock (HealthSync)
            {
                if (_activeProbeId == probeId && _forward == forward && !_vpsProtocolCompatible)
                {
                    _activeProbeId = null;
                    _serverAssistanceAvailable = false;
                    _diagnostic = "VPS is running an older server version without EXPaiBr v2 support. Deploy the updated Go server.";
                    timedOut = true;
                }
            }
            if (timedOut)
                PublishHealth();
        }
        catch (Exception ex) when (ex is IOException or InvalidOperationException or System.Net.WebSockets.WebSocketException)
        {
            lock (HealthSync)
            {
                if (_activeProbeId == probeId)
                {
                    _activeProbeId = null;
                    _vpsProtocolCompatible = false;
                    _serverAssistanceAvailable = false;
                    _diagnostic = "Could not probe VPS capabilities: " + ex.Message;
                }
            }
            PublishHealth();
        }
        finally
        {
            if (ReferenceEquals(_probeCts, cts))
                _probeCts = null;
        }
    }

    internal static async Task ReceiveFromVpsAsync(JsonElement message)
    {
        var kind = message.TryGetProperty("kind", out var k) ? k.GetString() : null;
        if (kind == "capabilities")
        {
            var id = message.TryGetProperty("id", out var idEl) ? idEl.GetString() : null;
            var proto = message.TryGetProperty("protocolVersion", out var pEl) && pEl.TryGetInt32(out var pv) ? pv : 0;
            var assist = message.TryGetProperty("serverAssistance", out var aEl) && aEl.ValueKind == JsonValueKind.True;
            JsonElement? providers = message.TryGetProperty("providers", out var provEl) ? provEl.Clone() : null;

            lock (HealthSync)
            {
                if (_activeProbeId == null || _activeProbeId == id)
                {
                    _vpsLatencyMs = _probeStartedTicks > 0 ? Math.Max(0, Environment.TickCount64 - _probeStartedTicks) : 0;
                    _activeProbeId = null;
                }
                _vpsProtocolVersion = proto;
                _providers = providers;
                _vpsProtocolCompatible = proto >= ExpectedProtocolVersion;
                _serverAssistanceAvailable = _vpsProtocolCompatible && assist;
                _diagnostic = !_vpsProtocolCompatible
                    ? $"VPS EXPaiBr protocol v{proto} is incompatible (requires v{ExpectedProtocolVersion}). Deploy the updated Go server."
                    : _serverAssistanceAvailable
                        ? ""
                        : "VPS connected, but no AI assistance provider key is configured.";
            }
            _probeCts?.Cancel();
            PublishHealth();
            return;
        }

        await Send(message).ConfigureAwait(false);
    }

    private static void PublishHealth()
    {
        var snap = GetHealth();
        HealthChanged?.Invoke(snap);
        if (_peer != null)
        {
            _ = Send(new
            {
                v = 1,
                kind = "health",
                id = Guid.NewGuid().ToString("D"),
                online = snap.ServerAssistanceAvailable,
                vpsConnected = snap.VpsConnected,
                vpsProtocolCompatible = snap.VpsProtocolCompatible,
                serverAssistance = snap.ServerAssistanceAvailable,
                protocolVersion = snap.ProtocolVersion,
                providers = snap.Providers,
                diagnostic = snap.Diagnostic,
                vpsMs = snap.VpsLatencyMs
            });
        }
    }

    internal static async Task ListenAsync(CancellationToken token)
    {
        while (!token.IsCancellationRequested)
        {
            try
            {
                using var pipe = new NamedPipeServerStream(BrowserPipe.Name, PipeDirection.InOut, 1,
                    PipeTransmissionMode.Byte, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
                await pipe.WaitForConnectionAsync(token);
                BrowserPipe.Authenticate(pipe, false);
                _peer = pipe;
                var greeted = false;
                PublishHealth();
                while (true)
                {
                    using var deadline = CancellationTokenSource.CreateLinkedTokenSource(token);
                    deadline.CancelAfter(TimeSpan.FromSeconds(55));
                    var data = await BrowserPipe.Read(pipe, deadline.Token);
                    using var doc = JsonDocument.Parse(data);
                    var msg = doc.RootElement;
                    var kind = msg.GetProperty("kind").GetString();
                    var id = msg.GetProperty("id").GetString()!;
                    if (id.Length > 64 || (!greeted && kind != "hello")) break;
                    if (kind is "hello" or "ping")
                    {
                        greeted = true;
                        _armed = msg.TryGetProperty("armed", out var armEl) && armEl.ValueKind == JsonValueKind.True;
                        _autopilot = msg.TryGetProperty("autopilot", out var autoEl) && autoEl.ValueKind == JsonValueKind.True;
                        if (kind == "hello" && _forward != null && !_vpsProtocolCompatible)
                            _ = Task.Run(ProbeVpsCapabilitiesAsync);
                        var snap = GetHealth();
                        await Send(new
                        {
                            v = 1,
                            kind = "pong",
                            id,
                            online = snap.ServerAssistanceAvailable,
                            vpsConnected = snap.VpsConnected,
                            vpsProtocolCompatible = snap.VpsProtocolCompatible,
                            serverAssistance = snap.ServerAssistanceAvailable,
                            protocolVersion = snap.ProtocolVersion,
                            providers = snap.Providers,
                            diagnostic = snap.Diagnostic,
                            vpsMs = snap.VpsLatencyMs
                        });
                    }
                    else if (kind == "probe")
                    {
                        await ProbeVpsCapabilitiesAsync().ConfigureAwait(false);
                    }
                    else if (kind == "burst" && _armed && _sampling == null)
                    {
                        var title = msg.GetProperty("title").GetString()!;
                        var sample = new CancellationTokenSource(TimeSpan.FromSeconds(4));
                        _sampling = sample;
                        _ = Task.Run(() => Sample(title, id, sample));
                    }
                    else if (kind == "halt") _sampling?.Cancel();
                    else if (kind == "reply" && Pending.TryRemove(id, out var source))
                    {
                        var res = msg.GetProperty("result").Deserialize<BrowserDomResult>(Json);
                        source.TrySetResult(res ?? new BrowserDomResult(false, "Malformed reply from EXPaiBr."));
                    }
                    else if (kind is "state" or "assist" or "cancelAI" or "learn")
                    {
                        if (kind == "state")
                        {
                            var state = msg.GetProperty("phase").GetString()!;
                            if (msg.TryGetProperty("autopilot", out var autoState))
                                _autopilot = autoState.ValueKind == JsonValueKind.True;
                            if (state.Length < 32 && state.All(c => char.IsAsciiLetter(c) || c == ' '))
                                Status?.Invoke(state, msg.GetProperty("running").GetBoolean());
                        }
                        var forward = _forward;
                        if (forward != null)
                        {
                            await forward(data);
                        }
                        else if (kind == "assist")
                        {
                            await Send(new
                            {
                                v = 1,
                                kind = "answer",
                                id,
                                error_code = "vps_offline",
                                error = "ExperienceAI Windows client is not connected to the VPS."
                            });
                        }
                    }
                }
            }
            catch (Exception e) when (e is not OutOfMemoryException)
            {
                System.Diagnostics.Debug.WriteLine($"EXPaiBr disconnected ({e.GetType().Name}: {e.Message})");
            }
            finally
            {
                _peer = null;
                _sampling?.Cancel();
                _armed = false;
                _autopilot = false;
                foreach (var entry in Pending)
                    entry.Value.TrySetResult(new(false, "EXPaiBr disconnected"));
                Status?.Invoke("Disconnected", false);
                HealthChanged?.Invoke(GetHealth());
            }
            await Task.Delay(500, token);
        }
    }

    internal static async Task Send(object payload)
    {
        var pipe = _peer;
        if (pipe == null) return;
        using var timeout = new CancellationTokenSource(3000);
        try
        {
            await Writer.WaitAsync(timeout.Token);
            try { await BrowserPipe.Write(pipe, JsonSerializer.SerializeToUtf8Bytes(payload, Json), timeout.Token); }
            finally { Writer.Release(); }
        }
        catch (Exception e) when (e is IOException or OperationCanceledException or InvalidOperationException)
        {
            pipe.Dispose();
        }
    }

    internal static void Stop()
    {
        _sampling?.Cancel();
        _armed = false;
        _autopilot = false;
        _ = Send(new { v = 1, kind = "stop" });
    }

    // Upper bound of four local samples. No pixels or window titles leave the client.
    private static async Task Sample(string title, string id, CancellationTokenSource sample)
    {
        try
        {
            var window = DesktopWindows.Read(DesktopWindows.RawForeground);
            if (window == null || window.Root.ProcessName.ToLowerInvariant() is not ("chrome" or "msedge" or "brave")
                || title.Length is < 1 or > 100 || !window.Title.StartsWith(title + " - ", StringComparison.Ordinal))
                throw new InvalidOperationException();
            string? previous = null;
            var frames = new List<object>();
            for (int i = 0; i < 4; i++)
            {
                if (i > 0) await Task.Delay(300, sample.Token);
                if (!_armed || CanSample?.Invoke() != true ||
                    DesktopWindows.Read(DesktopWindows.RawForeground)?.Title != window.Title)
                    throw new InvalidOperationException();
                var frame = VisualDesktopController.CaptureVerified(window, sample.Token);
                if (frame.ImageBase64 != previous)
                    frames.Add(new { frame.CaptureId, frame.ImageWidth, frame.ImageHeight });
                previous = frame.ImageBase64;
            }
            sample.Token.ThrowIfCancellationRequested();
            await Send(new { v = 1, kind = "answer", id, text = $"{frames.Count} distinct local samples of 4", frames });
        }
        catch (Exception e) when (e is not OutOfMemoryException)
        {
            await Send(new { v = 1, kind = "answer", id, error = "Local observation stopped. Enable Visual Autopilot and keep the authorized browser in front." });
        }
        finally { _sampling = null; }
    }

    internal static async Task<BrowserDomResult?> TryExecute(RemoteCommand command, CancellationToken token)
    {
        if ((!_armed && !_autopilot) || _peer == null || command.Browser is "firefox") return null;
        var id = Guid.NewGuid().ToString("N");
        var source = new TaskCompletionSource<BrowserDomResult>(TaskCreationOptions.RunContinuationsAsynchronously);
        Pending[id] = source;
        try
        {
            token.ThrowIfCancellationRequested();
            await Send(new
            {
                v = 1,
                kind = "execute",
                id,
                operation = command.Operation,
                target = command.ElementName ?? command.Target,
                query = command.Query ?? command.Text,
                url = command.Url,
                browser = command.Browser,
                direction = command.Direction,
                value = command.Value
            });
            return await source.Task.WaitAsync(TimeSpan.FromSeconds(45), token);
        }
        catch (TimeoutException) { return new(false, "EXPaiBr verification timed out", ErrorCode: "browser_timeout"); }
        finally
        {
            if (Pending.TryRemove(id, out _)) await Send(new { v = 1, kind = "cancel", id });
        }
    }
}
