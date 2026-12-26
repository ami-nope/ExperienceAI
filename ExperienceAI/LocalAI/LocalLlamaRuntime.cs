using System.Diagnostics;
using System.IO;
using System.Net;
using System.Net.Http;
using System.Net.Sockets;
using System.Text;
using System.Text.Json;

namespace ExperienceAI.LocalAI;

internal sealed record LocalLlmResult(
    bool Ok,
    string Content,
    int PromptTokens,
    int CompletionTokens,
    long LatencyMs,
    double TokensPerSecond,
    string? Error = null);

internal sealed class LocalLlamaRuntime : IDisposable
{
    private readonly LocalAiAssetPaths _paths;
    private readonly HttpClient _http;
    private readonly SemaphoreSlim _lifecycleLock = new(1, 1);
    private readonly SemaphoreSlim _requestLock = new(1, 1);

    private Process? _serverProcess;
    private int _port;
    private bool _disposed;

    internal bool IsReady => _serverProcess is { HasExited: false } && _port > 0;
    internal long StartupMs { get; private set; }
    internal string? LastError { get; private set; }
    internal string BaseUrl => _port > 0 ? $"http://127.0.0.1:{_port}" : string.Empty;

    internal LocalLlamaRuntime(LocalAiAssetPaths paths)
    {
        _paths = paths;
        _http = new HttpClient { Timeout = TimeSpan.FromSeconds(30) };
    }

    internal async Task<bool> EnsureReadyAsync(CancellationToken cancellationToken = default)
    {
        if (_disposed) return false;
        if (IsReady && await CheckHealthAsync(cancellationToken).ConfigureAwait(false))
            return true;

        await _lifecycleLock.WaitAsync(cancellationToken).ConfigureAwait(false);
        try
        {
            if (_disposed) return false;
            if (IsReady && await CheckHealthAsync(cancellationToken).ConfigureAwait(false))
                return true;

            if (!_paths.HasQwenLlama)
            {
                LastError = $"Qwen3 or llama-server.exe not found under {_paths.RootDirectory}";
                return false;
            }

            StopProcess();
            var sw = Stopwatch.StartNew();
            _port = PickFreeLoopbackPort();
            var threads = Math.Clamp(Environment.ProcessorCount / 2, 2, 6);

            var psi = new ProcessStartInfo
            {
                FileName = _paths.LlamaServerPath,
                WorkingDirectory = Path.GetDirectoryName(_paths.LlamaServerPath)!,
                UseShellExecute = false,
                CreateNoWindow = true,
                RedirectStandardOutput = true,
                RedirectStandardError = true
            };
            psi.ArgumentList.Add("--host");
            psi.ArgumentList.Add("127.0.0.1");
            psi.ArgumentList.Add("--port");
            psi.ArgumentList.Add(_port.ToString());
            psi.ArgumentList.Add("-m");
            psi.ArgumentList.Add(_paths.QwenModelPath);
            psi.ArgumentList.Add("-c");
            psi.ArgumentList.Add("2048");
            psi.ArgumentList.Add("-t");
            psi.ArgumentList.Add(threads.ToString());
            psi.ArgumentList.Add("--parallel");
            psi.ArgumentList.Add("1");
            psi.ArgumentList.Add("--reasoning-budget");
            psi.ArgumentList.Add("0");
            psi.ArgumentList.Add("--no-webui");

            var proc = Process.Start(psi);
            if (proc is null)
            {
                LastError = "Could not start llama-server.exe";
                return false;
            }

            // Drain stdout/stderr asynchronously so buffers never deadlock.
            proc.OutputDataReceived += (_, _) => { };
            proc.ErrorDataReceived += (_, _) => { };
            proc.BeginOutputReadLine();
            proc.BeginErrorReadLine();
            _serverProcess = proc;

            var deadline = Environment.TickCount64 + 30_000;
            while (Environment.TickCount64 < deadline)
            {
                cancellationToken.ThrowIfCancellationRequested();
                if (proc.HasExited)
                {
                    LastError = $"llama-server exited early with code {proc.ExitCode}";
                    StopProcess();
                    return false;
                }
                if (await CheckHealthAsync(cancellationToken).ConfigureAwait(false))
                {
                    StartupMs = sw.ElapsedMilliseconds;
                    LastError = null;
                    return true;
                }
                await Task.Delay(120, cancellationToken).ConfigureAwait(false);
            }

            LastError = "Timed out waiting for llama-server /health";
            StopProcess();
            return false;
        }
        catch (Exception ex) when (ex is not OperationCanceledException)
        {
            LastError = ex.Message;
            StopProcess();
            return false;
        }
        finally
        {
            _lifecycleLock.Release();
        }
    }

    internal async Task<LocalLlmResult> CompleteJsonAsync(
        string systemPrompt,
        string userPrompt,
        int maxTokens = 160,
        double temperature = 0.1,
        CancellationToken cancellationToken = default)
    {
        if (!await EnsureReadyAsync(cancellationToken).ConfigureAwait(false))
            return new LocalLlmResult(false, string.Empty, 0, 0, 0, 0, LastError ?? "llama-server unavailable");

        await _requestLock.WaitAsync(cancellationToken).ConfigureAwait(false);
        var sw = Stopwatch.StartNew();
        try
        {
            var payload = JsonSerializer.Serialize(new
            {
                model = "qwen3-0.6b",
                temperature,
                max_tokens = maxTokens,
                response_format = new { type = "json_object" },
                chat_template_kwargs = new { enable_thinking = false },
                messages = new[]
                {
                    new { role = "system", content = systemPrompt },
                    new { role = "user", content = userPrompt }
                }
            });

            using var content = new StringContent(payload, Encoding.UTF8, "application/json");
            using var resp = await _http.PostAsync($"{BaseUrl}/v1/chat/completions", content, cancellationToken).ConfigureAwait(false);
            var body = await resp.Content.ReadAsStringAsync(cancellationToken).ConfigureAwait(false);
            var elapsedMs = sw.ElapsedMilliseconds;

            if (!resp.IsSuccessStatusCode)
                return new LocalLlmResult(false, string.Empty, 0, 0, elapsedMs, 0, $"HTTP {(int)resp.StatusCode}");

            using var doc = JsonDocument.Parse(body);
            var root = doc.RootElement;
            var text = string.Empty;
            if (root.TryGetProperty("choices", out var choices) && choices.GetArrayLength() > 0 &&
                choices[0].TryGetProperty("message", out var msg) &&
                msg.TryGetProperty("content", out var cEl))
            {
                text = cEl.GetString() ?? string.Empty;
            }

            int promptTokens = 0, completionTokens = 0;
            if (root.TryGetProperty("usage", out var usage))
            {
                if (usage.TryGetProperty("prompt_tokens", out var pt)) promptTokens = pt.GetInt32();
                if (usage.TryGetProperty("completion_tokens", out var ct)) completionTokens = ct.GetInt32();
            }

            var tps = elapsedMs > 0 ? completionTokens / (elapsedMs / 1000.0) : 0.0;
            return new LocalLlmResult(true, text, promptTokens, completionTokens, elapsedMs, Math.Round(tps, 1));
        }
        catch (Exception ex) when (ex is not OperationCanceledException)
        {
            return new LocalLlmResult(false, string.Empty, 0, 0, sw.ElapsedMilliseconds, 0, ex.Message);
        }
        finally
        {
            _requestLock.Release();
        }
    }

    private async Task<bool> CheckHealthAsync(CancellationToken ct)
    {
        try
        {
            using var cts = CancellationTokenSource.CreateLinkedTokenSource(ct);
            cts.CancelAfter(TimeSpan.FromMilliseconds(600));
            using var resp = await _http.GetAsync($"{BaseUrl}/health", cts.Token).ConfigureAwait(false);
            return resp.IsSuccessStatusCode;
        }
        catch
        {
            return false;
        }
    }

    private static int PickFreeLoopbackPort()
    {
        using var listener = new TcpListener(IPAddress.Loopback, 0);
        listener.Start();
        var port = ((IPEndPoint)listener.LocalEndpoint).Port;
        listener.Stop();
        return port;
    }

    private void StopProcess()
    {
        var proc = Interlocked.Exchange(ref _serverProcess, null);
        _port = 0;
        if (proc is null) return;
        try
        {
            if (!proc.HasExited)
                proc.Kill(entireProcessTree: true);
        }
        catch
        {
        }
        finally
        {
            proc.Dispose();
        }
    }

    public void Dispose()
    {
        if (_disposed) return;
        _disposed = true;
        StopProcess();
        _http.Dispose();
        _lifecycleLock.Dispose();
        _requestLock.Dispose();
    }
}
