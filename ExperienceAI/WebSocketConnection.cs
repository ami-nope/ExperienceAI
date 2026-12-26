using System.IO;
using System.Net.WebSockets;
using System.Text.Json;
using System.Text.Json.Serialization;
using System.Threading.Channels;

namespace ExperienceAI;

public sealed record AppTaskUpdate(
    [property: JsonPropertyName("task_id")] string TaskId,
    [property: JsonPropertyName("phase")] string Phase,
    [property: JsonPropertyName("objective")] string? Objective = null,
    [property: JsonPropertyName("progress")] string? Progress = null,
    [property: JsonPropertyName("result")] string? Result = null,
    [property: JsonPropertyName("backend")] string? Backend = null);

public sealed record AppTaskReply(
    [property: JsonPropertyName("request_id")] string RequestId,
    [property: JsonPropertyName("ok")] bool Ok,
    [property: JsonPropertyName("queued")] bool Queued = false,
    [property: JsonPropertyName("task_id")] string? TaskId = null,
    [property: JsonPropertyName("backend")] string? Backend = null,
    [property: JsonPropertyName("reply")] string? Reply = null,
    [property: JsonPropertyName("error")] string? Error = null,
    [property: JsonPropertyName("elapsed_ms")] long ElapsedMs = 0);

public sealed class WebSocketConnection
{
    private const int MaxMessageBytes = 1024 * 1024;
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web);

    private readonly RestrictedCommandDispatcher _dispatcher;
    private readonly Action<string> _log;
    private readonly Action<RemoteCommand, CommandReply>? _onCommandCompleted;
    private Func<byte[], CancellationToken, Task<bool>>? _sendRaw;

    public event Action<AppTaskUpdate>? AppTaskUpdated;
    public event Action<AppTaskReply>? AppTaskReplied;
    public event Action<InspectorTaskTrace>? InspectorTraceReceived;

    public bool IsConnected => Volatile.Read(ref _sendRaw) is not null;

    public async Task<bool> SendAppTaskAsync(
        string requestId,
        string action,
        string? message = null,
        string? taskId = null,
        CancellationToken cancellationToken = default,
        ExperienceAI.LocalAI.LocalEscalationContext? escalation = null)
    {
        var sender = Volatile.Read(ref _sendRaw);
        if (sender is null) return false;
        var payload = JsonSerializer.SerializeToUtf8Bytes(new
        {
            app_task = new
            {
                request_id = requestId,
                action,
                message,
                task_id = taskId,
                escalation
            }
        }, JsonOptions);
        return await sender(payload, cancellationToken).ConfigureAwait(false);
    }

    public WebSocketConnection(
        RestrictedCommandDispatcher dispatcher,
        Action<string> log,
        Action<RemoteCommand, CommandReply>? onCommandCompleted = null)
    {
        _dispatcher = dispatcher;
        _log = log;
        _onCommandCompleted = onCommandCompleted;
    }

    public async Task RunAsync(
        Uri endpoint,
        string bearerToken,
        string deviceId,
        Action onConnected,
        CancellationToken cancellationToken)
    {
        if (endpoint.Scheme != "wss")
        {
            throw new ArgumentException("Only secure wss:// endpoints are supported.", nameof(endpoint));
        }
        if (!Guid.TryParseExact(deviceId, "D", out _))
        {
            throw new ArgumentException("A valid device ID is required.", nameof(deviceId));
        }

        using var socket = new ClientWebSocket();
        socket.Options.SetRequestHeader("Authorization", $"Bearer {bearerToken}");
        using var stop = cancellationToken.Register(socket.Abort);
        using (var handshake = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken))
        {
            handshake.CancelAfter(TimeSpan.FromSeconds(20));
            try
            {
                await socket.ConnectAsync(endpoint, handshake.Token);
            }
            catch (Exception ex) when (handshake.IsCancellationRequested && !cancellationToken.IsCancellationRequested &&
                                       ex is OperationCanceledException or WebSocketException)
            {
                throw new TimeoutException("The endpoint did not respond within 20 seconds.", ex);
            }
        }

        cancellationToken.ThrowIfCancellationRequested();
        var registration = JsonSerializer.SerializeToUtf8Bytes(
            new { type = "register", device_id = deviceId }, JsonOptions);
        await socket.SendAsync(registration, WebSocketMessageType.Text, true, cancellationToken);
        onConnected();
        await Task.Run(() => ReceiveLoopAsync(socket, cancellationToken), cancellationToken);
    }

    internal async Task ReceiveLoopAsync(WebSocket socket, CancellationToken cancellationToken)
    {
        using var dispatchCancellation = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken);
        using var sendLock = new SemaphoreSlim(1, 1);
        using var readOnlySlots = new SemaphoreSlim(6, 6);
        var readOnlyTasks = new List<Task>();
        var dispatchQueue = Channel.CreateBounded<RemoteCommand>(new BoundedChannelOptions(8)
        {
            SingleReader = true,
            SingleWriter = true,
            FullMode = BoundedChannelFullMode.Wait
        });
        var dispatchWorker = DispatchQueueAsync(
            socket, dispatchQueue.Reader, dispatchCancellation.Token, sendLock);
        Func<byte[], Task> forwardBrowser = async data =>
        {
            if (socket.State != WebSocketState.Open || dispatchCancellation.IsCancellationRequested)
                return;
            var locked = false;
            try
            {
                using var doc = JsonDocument.Parse(data);
                var body = JsonSerializer.SerializeToUtf8Bytes(new { expaibr = doc.RootElement });
                await sendLock.WaitAsync(dispatchCancellation.Token).ConfigureAwait(false);
                locked = true;
                if (socket.State != WebSocketState.Open) return;
                await socket.SendAsync(body, WebSocketMessageType.Text, true, dispatchCancellation.Token).ConfigureAwait(false);
            }
            catch (Exception ex) when (ex is OperationCanceledException or WebSocketException or ObjectDisposedException)
            {
            }
            finally
            {
                if (locked) sendLock.Release();
            }
        };
        BrowserCompanion.SetVpsForward(forwardBrowser);
        Func<byte[], CancellationToken, Task<bool>> sendRaw = async (data, ct) =>
        {
            if (socket.State != WebSocketState.Open || dispatchCancellation.IsCancellationRequested)
                return false;
            var locked = false;
            try
            {
                using var linked = CancellationTokenSource.CreateLinkedTokenSource(ct, dispatchCancellation.Token);
                await sendLock.WaitAsync(linked.Token).ConfigureAwait(false);
                locked = true;
                if (socket.State != WebSocketState.Open) return false;
                await socket.SendAsync(data, WebSocketMessageType.Text, true, linked.Token).ConfigureAwait(false);
                return true;
            }
            catch (Exception ex) when (ex is OperationCanceledException or WebSocketException or ObjectDisposedException)
            {
                return false;
            }
            finally
            {
                if (locked) sendLock.Release();
            }
        };
        Volatile.Write(ref _sendRaw, sendRaw);
        try
        {
            while (socket.State == WebSocketState.Open && !cancellationToken.IsCancellationRequested)
            {
                var payload = await ReceiveMessageAsync(socket, cancellationToken);
                if (payload is null)
                {
                    dispatchCancellation.Cancel();
                    if (socket.State == WebSocketState.CloseReceived)
                    {
                        try
                        {
                            await socket.CloseOutputAsync(WebSocketCloseStatus.NormalClosure, null, cancellationToken);
                        }
                        catch (Exception ex) when (ex is OperationCanceledException or WebSocketException or ObjectDisposedException)
                        {
                        }
                    }
                    break;
                }

                using (var envelope = JsonDocument.Parse(payload))
                {
                    if (envelope.RootElement.TryGetProperty("expaibr", out var answer))
                    {
                        await BrowserCompanion.ReceiveFromVpsAsync(answer.Clone());
                        continue;
                    }
                    if (envelope.RootElement.TryGetProperty("app_task_update", out var updateEl))
                    {
                        var update = JsonSerializer.Deserialize<AppTaskUpdate>(updateEl.GetRawText(), JsonOptions);
                        if (update is not null) AppTaskUpdated?.Invoke(update);
                        continue;
                    }
                    if (envelope.RootElement.TryGetProperty("app_task_reply", out var replyEl))
                    {
                        var appReply = JsonSerializer.Deserialize<AppTaskReply>(replyEl.GetRawText(), JsonOptions);
                        if (appReply is not null) AppTaskReplied?.Invoke(appReply);
                        continue;
                    }
                    if (envelope.RootElement.TryGetProperty("inspector_trace", out var traceEl))
                    {
                        var trace = JsonSerializer.Deserialize<InspectorTaskTrace>(traceEl.GetRawText(), JsonOptions);
                        if (trace is not null) InspectorTraceReceived?.Invoke(trace);
                        continue;
                    }
                }
                var command = DeserializeCommand(payload);
                if (command is null)
                    continue;

                if (string.Equals(command.Command, "visual_task_cancel", StringComparison.OrdinalIgnoreCase) ||
                    string.Equals(command.Command, "native_action_cancel", StringComparison.OrdinalIgnoreCase))
                {
                    await ProcessCommandAsync(socket, command, dispatchCancellation.Token, sendLock);
                    continue;
                }

                if (RestrictedCommandDispatcher.IsConcurrentReadOnlyCommand(command))
                {
                    readOnlyTasks.RemoveAll(task => task.IsCompleted);
                    var task = ProcessReadOnlyCommandAsync(
                        socket, command, dispatchCancellation.Token, sendLock, readOnlySlots);
                    readOnlyTasks.Add(task);
                    continue;
                }

                if (!dispatchQueue.Writer.TryWrite(command))
                    throw new WebSocketException("Too many commands are waiting for local execution.");
            }
        }
        finally
        {
            Interlocked.CompareExchange(ref _sendRaw, null, sendRaw);
            BrowserCompanion.ClearVpsForward(forwardBrowser);
            dispatchCancellation.Cancel();
            dispatchQueue.Writer.TryComplete();
            try
            {
                await dispatchWorker;
            }
            catch (OperationCanceledException) when (dispatchCancellation.IsCancellationRequested)
            {
            }
            catch (WebSocketException) when (dispatchCancellation.IsCancellationRequested || socket.State != WebSocketState.Open)
            {
            }
            if (readOnlyTasks.Count > 0)
            {
                try { await Task.WhenAll(readOnlyTasks); }
                catch (OperationCanceledException) { }
                catch (WebSocketException) when (dispatchCancellation.IsCancellationRequested || socket.State != WebSocketState.Open) { }
            }
        }
    }

    private async Task ProcessReadOnlyCommandAsync(
        WebSocket socket,
        RemoteCommand command,
        CancellationToken cancellationToken,
        SemaphoreSlim sendLock,
        SemaphoreSlim readOnlySlots)
    {
        await readOnlySlots.WaitAsync(cancellationToken).ConfigureAwait(false);
        try
        {
            await ProcessCommandAsync(socket, command, cancellationToken, sendLock).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
        }
        finally
        {
            readOnlySlots.Release();
        }
    }

    private async Task DispatchQueueAsync(
        WebSocket socket,
        ChannelReader<RemoteCommand> commands,
        CancellationToken cancellationToken,
        SemaphoreSlim sendLock)
    {
        try
        {
            await foreach (var command in commands.ReadAllAsync(cancellationToken))
                await ProcessCommandAsync(socket, command, cancellationToken, sendLock);
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
        }
        catch (WebSocketException) when (cancellationToken.IsCancellationRequested || socket.State != WebSocketState.Open)
        {
        }
    }

    private RemoteCommand? DeserializeCommand(byte[] payload)
    {
        try
        {
            var command = JsonSerializer.Deserialize<RemoteCommand>(payload, JsonOptions);
            if (command is null)
                _log("Rejected empty command message.");
            return command;
        }
        catch (JsonException ex)
        {
            _log("Rejected malformed command message: " + ex.Message);
            return null;
        }
    }

    private async Task ProcessCommandAsync(
        WebSocket socket,
        RemoteCommand command,
        CancellationToken cancellationToken,
        SemaphoreSlim sendLock)
    {
        cancellationToken.ThrowIfCancellationRequested();
        var reply = await _dispatcher.DispatchAsync(command, cancellationToken);
        if (_onCommandCompleted is not null)
            _onCommandCompleted(command, reply);
        else
            _log(ActivityEntryFormatter.FormatCommandActivity(command, reply).LogLine);
        var response = JsonSerializer.SerializeToUtf8Bytes(reply, JsonOptions);
        await sendLock.WaitAsync(cancellationToken);
        try
        {
            await socket.SendAsync(response, WebSocketMessageType.Text, true, cancellationToken);
        }
        finally
        {
            sendLock.Release();
        }
    }

    private static async Task<byte[]?> ReceiveMessageAsync(
        WebSocket socket,
        CancellationToken cancellationToken)
    {
        using var buffer = new MemoryStream();
        var chunk = new byte[4096];

        while (true)
        {
            var result = await socket.ReceiveAsync(chunk, cancellationToken);
            if (result.MessageType == WebSocketMessageType.Close)
            {
                return null;
            }

            if (result.MessageType != WebSocketMessageType.Text)
            {
                throw new WebSocketException("Only text command messages are accepted.");
            }

            if (buffer.Length + result.Count > MaxMessageBytes)
            {
                throw new WebSocketException("WebSocket message exceeded the 1 MiB limit.");
            }

            buffer.Write(chunk, 0, result.Count);
            if (result.EndOfMessage)
            {
                return buffer.ToArray();
            }
        }
    }
}
