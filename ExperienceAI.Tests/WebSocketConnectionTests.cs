using System.IO;
using System.Net.WebSockets;
using System.Text;
using ExperienceAI;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class WebSocketConnectionTests
{
    private static WebSocketConnection CreateConnection(Action<string>? log = null)
    {
        var dir = Directory.CreateTempSubdirectory("exp-ws-test-");
        var dispatcher = new RestrictedCommandDispatcher(
            new VisualAutopilotGate(),
            (_, _) => Task.FromResult(false),
            log ?? (_ => { }),
            new NativeSettingsStore(dir.FullName));
        return new WebSocketConnection(dispatcher, log ?? (_ => { }));
    }

    [Fact]
    public async Task ReceiveLoopAsync_RemoteCloseFrame_CompletesWithoutThrowingOperationCanceledException()
    {
        var conn = CreateConnection();
        using var socket = new FakeWebSocket(receive: (_, _) =>
            Task.FromResult(new WebSocketReceiveResult(0, WebSocketMessageType.Close, true)));

        await conn.ReceiveLoopAsync(socket, CancellationToken.None).WaitAsync(TimeSpan.FromSeconds(5));

        Assert.False(conn.IsConnected);
    }

    [Fact]
    public async Task ReceiveLoopAsync_RemoteReceiveError_PropagatesWebSocketExceptionInsteadOfCancellation()
    {
        var conn = CreateConnection();
        using var socket = new FakeWebSocket(receive: (_, _) =>
            Task.FromException<WebSocketReceiveResult>(new WebSocketException("Simulated disconnect")));

        var ex = await Assert.ThrowsAsync<WebSocketException>(() =>
            conn.ReceiveLoopAsync(socket, CancellationToken.None).WaitAsync(TimeSpan.FromSeconds(5)));

        Assert.Contains("Simulated disconnect", ex.Message);
        Assert.False(conn.IsConnected);
    }

    [Fact]
    public async Task ReceiveLoopAsync_LocalCancellation_StopsCleanly()
    {
        var conn = CreateConnection();
        var waiting = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        using var cts = new CancellationTokenSource();
        using var socket = new FakeWebSocket(receive: async (_, ct) =>
        {
            waiting.TrySetResult();
            await Task.Delay(Timeout.Infinite, ct);
            return new WebSocketReceiveResult(0, WebSocketMessageType.Close, true);
        });

        var loopTask = conn.ReceiveLoopAsync(socket, cts.Token);
        await waiting.Task.WaitAsync(TimeSpan.FromSeconds(2));
        cts.Cancel();

        await Assert.ThrowsAnyAsync<OperationCanceledException>(() =>
            loopTask.WaitAsync(TimeSpan.FromSeconds(5)));
        Assert.False(conn.IsConnected);
    }

    [Fact]
    public async Task SendAppTaskAsync_WhenDisconnected_ReturnsFalseWithoutThrowing()
    {
        var conn = CreateConnection();
        var sent = await conn.SendAppTaskAsync("req-1", "run", message: "hello", cancellationToken: CancellationToken.None);
        Assert.False(sent);
    }

    [Fact]
    public void BrowserAccessAuthorization_PersistsInNativeSettingsAndControlsBrowserCompanion()
    {
        var dir = Directory.CreateTempSubdirectory("exp-browser-auth-");
        var previous = BrowserCompanion.IsAppBrowserAuthorized;
        try
        {
            var store = new NativeSettingsStore(dir.FullName);
            Assert.True(store.Current.BrowserAccessAuthorized);

            store.Save(store.Current with { BrowserAccessAuthorized = false });
            var reloaded = new NativeSettingsStore(dir.FullName);
            Assert.False(reloaded.Current.BrowserAccessAuthorized);

            BrowserCompanion.SetAppBrowserAuthorization(true);
            Assert.True(BrowserCompanion.IsAppBrowserAuthorized);
            BrowserCompanion.Stop();
            Assert.True(BrowserCompanion.IsAppBrowserAuthorized);

            BrowserCompanion.SetAppBrowserAuthorization(false);
            Assert.False(BrowserCompanion.IsAppBrowserAuthorized);
        }
        finally
        {
            BrowserCompanion.SetAppBrowserAuthorization(previous);
            dir.Delete(true);
        }
    }

    private sealed class FakeWebSocket : WebSocket
    {
        private readonly Func<ArraySegment<byte>, CancellationToken, Task<WebSocketReceiveResult>> _receive;
        private WebSocketState _state = WebSocketState.Open;

        public FakeWebSocket(Func<ArraySegment<byte>, CancellationToken, Task<WebSocketReceiveResult>> receive)
        {
            _receive = receive;
        }

        public override WebSocketCloseStatus? CloseStatus => _state == WebSocketState.CloseReceived ? WebSocketCloseStatus.NormalClosure : null;
        public override string? CloseStatusDescription => null;
        public override WebSocketState State => _state;
        public override string? SubProtocol => null;

        public override void Abort() => _state = WebSocketState.Aborted;

        public override Task CloseAsync(WebSocketCloseStatus closeStatus, string? statusDescription, CancellationToken cancellationToken)
        {
            _state = WebSocketState.Closed;
            return Task.CompletedTask;
        }

        public override Task CloseOutputAsync(WebSocketCloseStatus closeStatus, string? statusDescription, CancellationToken cancellationToken)
        {
            _state = WebSocketState.Closed;
            return Task.CompletedTask;
        }

        public override void Dispose() => _state = WebSocketState.Closed;

        public override async Task<WebSocketReceiveResult> ReceiveAsync(ArraySegment<byte> buffer, CancellationToken cancellationToken)
        {
            var result = await _receive(buffer, cancellationToken).ConfigureAwait(false);
            if (result.MessageType == WebSocketMessageType.Close)
                _state = WebSocketState.CloseReceived;
            return result;
        }

        public override Task SendAsync(ArraySegment<byte> buffer, WebSocketMessageType messageType, bool endOfMessage, CancellationToken cancellationToken) =>
            Task.CompletedTask;
    }
}
