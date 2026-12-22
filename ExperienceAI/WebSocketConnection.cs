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
    private readonly Action<string> _setStatus;
    private ClientWebSocket? _socket;

    public WebSocketConnection(
        RestrictedCommandDispatcher dispatcher,
        Action<string> log,
        Action<string> setStatus)
    {
        _dispatcher = dispatcher;
        _log = log;
        _setStatus = setStatus;
    }

    public async Task ConnectAsync(Uri endpoint, string bearerToken, CancellationToken cancellationToken)
    {
        if (endpoint.Scheme != "wss")
        {
            throw new ArgumentException("Only secure wss:// endpoints are supported.", nameof(endpoint));
        }

        var socket = new ClientWebSocket();
        socket.Options.SetRequestHeader("Authorization", $"Bearer {bearerToken}");
        try
        {
            await socket.ConnectAsync(endpoint, cancellationToken);
        }
        finally
        {
            if (socket.State != WebSocketState.Open)
            {
                socket.Dispose();
            }
        }

        _socket = socket;
        _setStatus($"Connected: {endpoint.Host}");
        _ = ReceiveLoopAsync(socket, cancellationToken);
    }

    public void Stop()
    {
        _socket?.Abort();
    }

    private async Task ReceiveLoopAsync(ClientWebSocket socket, CancellationToken cancellationToken)
    {
        try
        {
            while (socket.State == WebSocketState.Open && !cancellationToken.IsCancellationRequested)
            {
                var payload = await ReceiveMessageAsync(socket, cancellationToken);
                if (payload is null)
                {
                    break;
                }

                await ProcessMessageAsync(socket, payload, cancellationToken);
            }
        }
        catch (OperationCanceledException)
        {
            _log("WebSocket receive loop stopped.");
        }
        catch (WebSocketException ex)
        {
            _log("WebSocket connection ended: " + ex.Message);
            _setStatus("Disconnected: " + ex.Message);
        }
        finally
        {
            socket.Dispose();
            if (ReferenceEquals(_socket, socket))
            {
                _socket = null;
                _setStatus("Disconnected");
            }
        }
    }

    private async Task ProcessMessageAsync(
        ClientWebSocket socket,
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

        var reply = _dispatcher.Dispatch(command);
        _log($"Command '{command.Command ?? "(missing)"}' completed: {(reply.Ok ? "allowed" : "rejected")}.");
        var response = JsonSerializer.SerializeToUtf8Bytes(reply, JsonOptions);
        await socket.SendAsync(response, WebSocketMessageType.Text, true, cancellationToken);
    }

    private static async Task<byte[]?> ReceiveMessageAsync(
        ClientWebSocket socket,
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
