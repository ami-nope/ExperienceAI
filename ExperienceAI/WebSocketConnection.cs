using System.IO;
using System.Net.WebSockets;
using System.Text.Json;

namespace ExperienceAI;

public sealed class WebSocketConnection
{
    private const int MaxMessageBytes = 64 * 1024;
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web);

    private readonly RestrictedCommandDispatcher _dispatcher;
    private readonly Action<string> _log;
    private readonly string _deviceId;

    public WebSocketConnection(RestrictedCommandDispatcher dispatcher, Action<string> log, string deviceId)
    {
        _dispatcher = dispatcher;
        _log = log;
        _deviceId = deviceId;
    }

    public async Task RunAsync(Uri endpoint, string bearerToken, Action onConnected, CancellationToken cancellationToken)
    {
        if (endpoint.Scheme != "wss")
        {
            throw new ArgumentException("Only secure wss:// endpoints are supported.", nameof(endpoint));
        }

        using var socket = new ClientWebSocket();
        socket.Options.SetRequestHeader("Authorization", $"Bearer {bearerToken}");
        socket.Options.SetRequestHeader("X-Device-ID", _deviceId);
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
        onConnected();
        await Task.Run(() => ReceiveLoopAsync(socket, cancellationToken), cancellationToken);
    }

    private async Task ReceiveLoopAsync(WebSocket socket, CancellationToken cancellationToken)
    {
        while (socket.State == WebSocketState.Open && !cancellationToken.IsCancellationRequested)
        {
            var payload = await ReceiveMessageAsync(socket, cancellationToken);
            if (payload is null)
            {
                await socket.CloseOutputAsync(WebSocketCloseStatus.NormalClosure, null, cancellationToken);
                break;
            }
            await ProcessMessageAsync(socket, payload, cancellationToken);
        }
    }

    private async Task ProcessMessageAsync(
        WebSocket socket,
        byte[] payload,
        CancellationToken cancellationToken)
    {
        RemoteCommand? command;
        try
        {
            command = JsonSerializer.Deserialize<RemoteCommand>(payload, JsonOptions);
        }
        catch (JsonException ex)
        {
            _log("Rejected malformed command message: " + ex.Message);
            return;
        }

        if (command is null)
        {
            _log("Rejected empty command message.");
            return;
        }

        cancellationToken.ThrowIfCancellationRequested();
        var reply = _dispatcher.Dispatch(command);
        _log($"Command '{command.Command ?? "(missing)"}' completed: {(reply.Ok ? "allowed" : "rejected")}.");
        var response = JsonSerializer.SerializeToUtf8Bytes(reply, JsonOptions);
        await socket.SendAsync(response, WebSocketMessageType.Text, true, cancellationToken);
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
                throw new WebSocketException("Command message exceeded the 64 KiB limit.");
            }

            buffer.Write(chunk, 0, result.Count);
            if (result.EndOfMessage)
            {
                return buffer.ToArray();
            }
        }
    }
}
