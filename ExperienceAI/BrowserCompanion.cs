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
    private static readonly ConcurrentDictionary<string, (TaskCompletionSource<BrowserDomResult> Source, bool Mutating)> Pending = new();
    private static readonly JsonSerializerOptions Json = new(JsonSerializerDefaults.Web)
    {
        DefaultIgnoreCondition = System.Text.Json.Serialization.JsonIgnoreCondition.WhenWritingNull
    };
    private static readonly object HealthSync = new();

    private static volatile NamedPipeServerStream? _peer;
    private static volatile bool _appBrowserAuthorized = true;
    private static volatile bool _armed = true;
    private static volatile bool _autopilot = true;
    private static volatile string _mode = "Browser Autopilot";
    private static volatile Func<byte[], Task>? _forward;
    internal static Func<RemoteCommand, CancellationToken, Task<BrowserDomResult>>? ExecuteOverride;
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
    internal static event Action<BrowserDomResult>? AwarenessUpdated;
    internal static Func<bool>? CanSample;

    internal static bool IsAppBrowserAuthorized => _appBrowserAuthorized;

    internal static void SetAppBrowserAuthorization(bool authorized)
    {
        _appBrowserAuthorized = authorized;
        _armed = authorized;
        _autopilot = authorized;
        _mode = authorized ? "Browser Autopilot" : "Restricted";
        if (_peer != null)
        {
            _ = Send(new
            {
                v = 1,
                kind = "auth",
                id = Guid.NewGuid().ToString("D"),
                authorized
            });
        }
        PublishHealth();
        _ = PushBrowserStateToVpsAsync(authorized ? "Idle" : "Disabled");
    }

    internal static (bool Connected, bool Armed, bool Autopilot, string Mode) GetAuthorizationState() =>
        (_peer != null, _appBrowserAuthorized, _appBrowserAuthorized, _appBrowserAuthorized ? "Browser Autopilot" : "Restricted");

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

    private static void CancelProbe()
    {
        CancellationTokenSource? cts;
        lock (HealthSync)
        {
            cts = _probeCts;
            _probeCts = null;
        }
        if (cts is null)
            return;
        try
        {
            cts.Cancel();
        }
        catch (ObjectDisposedException)
        {
        }
    }

    internal static void SetVpsForward(Func<byte[], Task>? forward)
    {
        _forward = forward;
        CancelProbe();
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

        CancelProbe();
        using var cts = new CancellationTokenSource(TimeSpan.FromSeconds(3));
        lock (HealthSync)
        {
            _probeCts = cts;
        }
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
            lock (HealthSync)
            {
                if (ReferenceEquals(_probeCts, cts))
                    _probeCts = null;
            }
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
            CancelProbe();
            PublishHealth();
            _ = PushBrowserStateToVpsAsync("Ready");
            return;
        }

        await Send(message).ConfigureAwait(false);
    }

    private static async Task PushBrowserStateToVpsAsync(string phase)
    {
        var forward = _forward;
        if (forward is null)
            return;
        try
        {
            var connected = _peer != null;
            var payload = JsonSerializer.SerializeToUtf8Bytes(new
            {
                v = 1,
                kind = "state",
                id = Guid.NewGuid().ToString("D"),
                phase = connected ? phase : "Disconnected",
                mode = _mode,
                connected,
                armed = connected && _appBrowserAuthorized,
                autopilot = connected && _appBrowserAuthorized,
                running = false
            }, Json);
            await forward(payload).ConfigureAwait(false);
        }
        catch (Exception ex) when (ex is IOException or InvalidOperationException or System.Net.WebSockets.WebSocketException)
        {
        }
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
                vpsMs = snap.VpsLatencyMs,
                browserAuthorized = _appBrowserAuthorized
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
                        var extArmed = msg.TryGetProperty("armed", out var armEl) && armEl.ValueKind == JsonValueKind.True;
                        var wasAuthorized = _armed && _autopilot;
                        greeted = true;
                        _armed = _appBrowserAuthorized;
                        _autopilot = _appBrowserAuthorized;
                        _mode = _appBrowserAuthorized ? "Browser Autopilot" : "Restricted";
                        if (kind == "hello" || extArmed != _appBrowserAuthorized)
                        {
                            await Send(new
                            {
                                v = 1,
                                kind = "auth",
                                id = Guid.NewGuid().ToString("D"),
                                authorized = _appBrowserAuthorized
                            });
                        }
                        if (kind == "hello" || wasAuthorized != _appBrowserAuthorized)
                            _ = PushBrowserStateToVpsAsync(_appBrowserAuthorized ? "Idle" : "Disabled");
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
                            vpsMs = snap.VpsLatencyMs,
                            browserAuthorized = _appBrowserAuthorized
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
                    else if (kind == "reply" && Pending.TryRemove(id, out var pendingEntry))
                    {
                        var res = msg.GetProperty("result").Deserialize<BrowserDomResult>(Json);
                        if (res is not null)
                            AwarenessUpdated?.Invoke(res);
                        pendingEntry.Source.TrySetResult(res ?? new BrowserDomResult(false, "Malformed reply from EXPaiBr.",
                            ErrorCode: "action_verification_failed", ExecutionBackend: "expaibr_dom",
                            ExtensionConnected: true, BrowserAuthorized: _armed || _autopilot));
                    }
                    else if (kind is "state" or "assist" or "cancelAI" or "learn")
                    {
                        if (kind == "state")
                        {
                            var state = msg.GetProperty("phase").GetString()!;
                            _armed = _appBrowserAuthorized;
                            _autopilot = _appBrowserAuthorized;
                            _mode = _appBrowserAuthorized ? "Browser Autopilot" : "Restricted";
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
                _mode = "Restricted";
                foreach (var entry in Pending)
                {
                    if (Pending.TryRemove(entry.Key, out var pending))
                    {
                        var code = pending.Mutating ? "action_outcome_unknown" : "extension_disconnected";
                        var text = pending.Mutating
                            ? "EXPaiBr disconnected after dispatching the action; outcome is unknown and will not be retried."
                            : "EXPaiBr disconnected before completing the read.";
                        pending.Source.TrySetResult(new(false, text, ErrorCode: code,
                            ExecutionBackend: "expaibr_dom", ExtensionConnected: false, BrowserAuthorized: false));
                    }
                }
                _ = PushBrowserStateToVpsAsync("Disconnected");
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
        _ = Send(new { v = 1, kind = "stop", disarm = false });
        _ = PushBrowserStateToVpsAsync("Cancelled");
    }

    // Upper bound of four local samples. No pixels or window titles leave the client.
    private static async Task Sample(string title, string id, CancellationTokenSource sample)
    {
        try
        {
            var window = DesktopWindows.Read(DesktopWindows.RawForeground);
            if (window == null || window.Root.ProcessName.ToLowerInvariant() is not ("chrome" or "msedge" or "brave" or "vivaldi" or "opera" or "chromium" or "arc")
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

    internal static int CancelAllInFlight()
    {
        _sampling?.Cancel();
        var cancelled = 0;
        foreach (var kv in Pending)
        {
            if (Pending.TryRemove(kv.Key, out var entry))
            {
                entry.Source.TrySetResult(new BrowserDomResult(false, "Cancelled locally.",
                    ErrorCode: "task_cancelled", ExecutionBackend: "expaibr_dom",
                    ExtensionConnected: _peer != null, BrowserAuthorized: _appBrowserAuthorized));
                cancelled++;
            }
        }
        if (_peer != null)
            _ = Send(new { v = 1, kind = "stop", disarm = false });
        return cancelled;
    }

    private static bool IsMutatingOperation(string? operation) =>
        operation?.Trim().ToLowerInvariant() is
            "click_element" or "select_profile" or "search" or "insert_text" or
            "select_option" or "play_media" or "set_playback_rate" or "navigate" or "open_tab" or
            "go_back" or "go_forward" or "scroll" or "switch_tab" or
            "hover_element" or "expand_element" or "focus_element" or "press_allowed_key" or
            "scroll_to" or "close_tab";

    internal static async Task<BrowserDomResult> ExecuteAsync(RemoteCommand command, CancellationToken token)
    {
        if (ExecuteOverride is { } overrideFn)
            return await overrideFn(command, token).ConfigureAwait(false);

        if (_peer == null)
        {
            return new BrowserDomResult(false,
                "EXPaiBr extension is disconnected. Open your browser with EXPaiBr running.",
                ErrorCode: "extension_disconnected",
                ExecutionBackend: "expaibr_dom",
                ExtensionConnected: false,
                BrowserAuthorized: false);
        }
        if (!_appBrowserAuthorized)
        {
            return new BrowserDomResult(false,
                "Browser automation is turned off in ExperienceAI. Enable 'Allow browser automation' in the ExperienceAI app.",
                ErrorCode: "browser_authorization_missing",
                ExecutionBackend: "expaibr_dom",
                ExtensionConnected: true,
                BrowserAuthorized: false);
        }
        if (string.Equals(command.Browser, "firefox", StringComparison.OrdinalIgnoreCase))
        {
            return new BrowserDomResult(false,
                "EXPaiBr only supports Chromium browsers; Firefox is not supported.",
                ErrorCode: "unsupported_operation",
                ExecutionBackend: "expaibr_dom",
                ExtensionConnected: true,
                BrowserAuthorized: true);
        }

        var id = Guid.NewGuid().ToString("N");
        var mutating = IsMutatingOperation(command.Operation);
        var source = new TaskCompletionSource<BrowserDomResult>(TaskCreationOptions.RunContinuationsAsynchronously);
        Pending[id] = (source, mutating);
        var sw = System.Diagnostics.Stopwatch.StartNew();
        try
        {
            token.ThrowIfCancellationRequested();
            await Send(new
            {
                v = 1,
                kind = "execute",
                id,
                taskId = command.TaskId,
                tabId = command.TabId,
                operation = command.Operation,
                target = command.ElementName ?? command.Target,
                query = command.Query ?? command.Text,
                url = command.Url,
                browser = command.Browser,
                direction = command.Direction,
                value = command.Value,
                rate = command.Rate,
                limit = command.Limit,
                offset = command.Offset,
                elementId = command.ElementId,
                elementIdentity = command.ElementIdentity,
                group = command.Group,
                key = command.Key,
                condition = command.Condition,
                observationId = command.ObservationId,
                semanticStateVersion = command.SemanticStateVersion,
                navigationGeneration = command.NavigationGeneration,
                timeoutMs = command.TimeoutMs
            }).ConfigureAwait(false);
            var raw = await source.Task.WaitAsync(TimeSpan.FromSeconds(45), token).ConfigureAwait(false);
            sw.Stop();
            long? domMs = null, waitMs = null, verifyMs = null;
            if (raw.Timings is { } t)
            {
                double action = t.TryGetValue("actionMs", out var a) ? a : 0;
                double query = t.TryGetValue("queryMs", out var q) ? q : 0;
                double ready = t.TryGetValue("readyMs", out var r) ? r : 0;
                double trans = t.TryGetValue("transitionMs", out var tr) ? tr : 0;
                double verify = t.TryGetValue("verifyMs", out var v) ? v : 0;
                domMs = (long)Math.Round(Math.Max(0, action + query));
                waitMs = (long)Math.Round(Math.Max(0, ready + trans));
                verifyMs = (long)Math.Round(Math.Max(0, verify));
            }
            var transportMs = Math.Max(0, sw.ElapsedMilliseconds - (domMs ?? 0) - (waitMs ?? 0) - (verifyMs ?? 0));
            return raw with
            {
                ExecutionBackend = "expaibr_dom",
                ExtensionConnected = true,
                BrowserAuthorized = true,
                TransportMs = transportMs,
                DomExecutionMs = domMs,
                PageWaitMs = waitMs,
                VerificationMs = verifyMs
            };
        }
        catch (TimeoutException)
        {
            sw.Stop();
            return mutating
                ? new BrowserDomResult(false,
                    "EXPaiBr timed out after dispatching the action; outcome is unknown and will not be retried.",
                    ErrorCode: "action_outcome_unknown",
                    ExecutionBackend: "expaibr_dom",
                    ExtensionConnected: _peer != null,
                    BrowserAuthorized: _appBrowserAuthorized,
                    TransportMs: sw.ElapsedMilliseconds)
                : new BrowserDomResult(false,
                    "EXPaiBr timed out waiting for DOM observation.",
                    ErrorCode: "transport_timeout",
                    ExecutionBackend: "expaibr_dom",
                    ExtensionConnected: _peer != null,
                    BrowserAuthorized: _appBrowserAuthorized,
                    TransportMs: sw.ElapsedMilliseconds);
        }
        finally
        {
            if (Pending.TryRemove(id, out _)) await Send(new { v = 1, kind = "cancel", id }).ConfigureAwait(false);
        }
    }
}
