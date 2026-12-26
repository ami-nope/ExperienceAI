using Microsoft.ML.OnnxRuntime;
using Microsoft.ML.OnnxRuntime.Tensors;
using System.IO;

namespace ExperienceAI.LocalAI;

internal interface ITextEmbedder : IDisposable
{
    bool IsReady { get; }
    int Dimensions { get; }
    float[] Embed(string text);
}

internal sealed class NullTextEmbedder : ITextEmbedder
{
    internal static readonly NullTextEmbedder Instance = new();
    private NullTextEmbedder() { }
    public bool IsReady => false;
    public int Dimensions => 0;
    public float[] Embed(string text) => [];
    public void Dispose() { }
}

internal sealed class MiniLmEmbedder : ITextEmbedder
{
    private const int DefaultDimensions = 384;
    private const int MaxCacheEntries = 2048;

    private readonly InferenceSession? _session;
    private readonly WordPieceTokenizer? _tokenizer;
    private readonly bool _hasTokenTypeIds;
    private readonly string _outputName;
    private readonly object _sync = new();
    private readonly Dictionary<string, float[]> _cache = new(StringComparer.Ordinal);
    private readonly Queue<string> _cacheOrder = new();
    private bool _disposed;

    public bool IsReady => _session is not null && _tokenizer is not null && !_disposed;
    public int Dimensions => DefaultDimensions;
    internal string? LoadError { get; private set; }

    private MiniLmEmbedder(InferenceSession? session, WordPieceTokenizer? tokenizer, bool hasTokenTypeIds, string outputName, string? loadError)
    {
        _session = session;
        _tokenizer = tokenizer;
        _hasTokenTypeIds = hasTokenTypeIds;
        _outputName = outputName;
        LoadError = loadError;
    }

    internal static MiniLmEmbedder TryCreate(LocalAiAssetPaths paths, int maxLength = 128)
    {
        if (!paths.HasMiniLm)
            return new MiniLmEmbedder(null, null, false, string.Empty, $"MiniLM assets not found under {paths.RootDirectory}");

        try
        {
            var opts = new SessionOptions
            {
                GraphOptimizationLevel = GraphOptimizationLevel.ORT_ENABLE_ALL,
                IntraOpNumThreads = Math.Clamp(Environment.ProcessorCount / 2, 2, 6),
                InterOpNumThreads = 1,
                ExecutionMode = ExecutionMode.ORT_SEQUENTIAL
            };
            var session = new InferenceSession(paths.MiniLmModelPath, opts);
            var tokenizer = WordPieceTokenizer.LoadFromVocabFile(paths.MiniLmVocabPath, maxLength);
            var hasTypeIds = session.InputMetadata.ContainsKey("token_type_ids");
            var outputName = session.OutputMetadata.ContainsKey("last_hidden_state")
                ? "last_hidden_state"
                : session.OutputMetadata.Keys.First();

            return new MiniLmEmbedder(session, tokenizer, hasTypeIds, outputName, null);
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or OnnxRuntimeException or InvalidOperationException or DllNotFoundException)
        {
            return new MiniLmEmbedder(null, null, false, string.Empty, ex.Message);
        }
    }

    public float[] Embed(string text)
    {
        if (!IsReady)
            return [];

        var key = (text ?? string.Empty).Trim();
        lock (_sync)
        {
            if (_cache.TryGetValue(key, out var cached))
                return cached;
        }

        var (inputIds, attentionMask, tokenTypeIds) = _tokenizer!.Encode(key);
        var seqLen = inputIds.Length;
        var dims = new[] { 1, seqLen };

        var inputs = new List<NamedOnnxValue>(3)
        {
            NamedOnnxValue.CreateFromTensor("input_ids", new DenseTensor<long>(inputIds, dims)),
            NamedOnnxValue.CreateFromTensor("attention_mask", new DenseTensor<long>(attentionMask, dims))
        };
        if (_hasTokenTypeIds)
            inputs.Add(NamedOnnxValue.CreateFromTensor("token_type_ids", new DenseTensor<long>(tokenTypeIds, dims)));

        using var results = _session!.Run(inputs);
        var outputTensor = results.First(r => r.Name == _outputName).AsTensor<float>();
        var shape = outputTensor.Dimensions;

        float[] vector;
        if (shape.Length == 3)
        {
            // Mean pool over attention-masked tokens: [1, seqLen, hidden]
            var actualSeq = Math.Min(seqLen, shape[1]);
            var hidden = shape[2];
            vector = new float[hidden];
            var activeCount = 0;

            for (var s = 0; s < actualSeq; s++)
            {
                if (attentionMask[s] == 0)
                    continue;
                activeCount++;
                for (var h = 0; h < hidden; h++)
                    vector[h] += outputTensor[0, s, h];
            }

            if (activeCount > 0)
            {
                var inv = 1.0f / activeCount;
                for (var h = 0; h < hidden; h++)
                    vector[h] *= inv;
            }
        }
        else if (shape.Length == 2)
        {
            var hidden = shape[1];
            vector = new float[hidden];
            for (var h = 0; h < hidden; h++)
                vector[h] = outputTensor[0, h];
        }
        else
        {
            return [];
        }

        NormalizeInPlace(vector);

        lock (_sync)
        {
            if (!_cache.ContainsKey(key))
            {
                if (_cache.Count >= MaxCacheEntries && _cacheOrder.TryDequeue(out var oldest))
                    _cache.Remove(oldest);
                _cache[key] = vector;
                _cacheOrder.Enqueue(key);
            }
        }

        return vector;
    }

    internal static void NormalizeInPlace(Span<float> vector)
    {
        double sumSq = 0;
        for (var i = 0; i < vector.Length; i++)
            sumSq += vector[i] * vector[i];
        var norm = Math.Sqrt(sumSq);
        if (norm < 1e-12)
            return;
        var inv = (float)(1.0 / norm);
        for (var i = 0; i < vector.Length; i++)
            vector[i] *= inv;
    }

    internal static double CosineSimilarity(ReadOnlySpan<float> a, ReadOnlySpan<float> b)
    {
        if (a.Length == 0 || a.Length != b.Length)
            return 0.0;
        double dot = 0, normA = 0, normB = 0;
        for (var i = 0; i < a.Length; i++)
        {
            dot += a[i] * b[i];
            normA += a[i] * a[i];
            normB += b[i] * b[i];
        }
        var denom = Math.Sqrt(normA * normB);
        return denom < 1e-12 ? 0.0 : dot / denom;
    }

    internal static List<(T Item, double Score)> RankCandidates<T>(
        ITextEmbedder embedder,
        string query,
        IReadOnlyList<T> items,
        Func<T, string> textSelector,
        int topK)
    {
        var results = new List<(T Item, double Score)>(items.Count);
        if (items.Count == 0 || topK <= 0)
            return results;

        if (!embedder.IsReady)
        {
            var qTokens = query.ToLowerInvariant().Split(' ', StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries);
            foreach (var item in items)
            {
                var label = textSelector(item).ToLowerInvariant();
                var hits = 0;
                foreach (var t in qTokens)
                    if (label.Contains(t, StringComparison.Ordinal)) hits++;
                results.Add((item, qTokens.Length == 0 ? 0 : (double)hits / qTokens.Length));
            }
            return results.OrderByDescending(x => x.Score).Take(topK).ToList();
        }

        var queryVec = embedder.Embed(query);
        foreach (var item in items)
        {
            var text = textSelector(item);
            if (string.IsNullOrWhiteSpace(text))
            {
                results.Add((item, 0.0));
                continue;
            }
            var itemVec = embedder.Embed(text);
            results.Add((item, CosineSimilarity(queryVec, itemVec)));
        }

        return results.OrderByDescending(x => x.Score).Take(topK).ToList();
    }

    public void Dispose()
    {
        if (_disposed) return;
        _disposed = true;
        _session?.Dispose();
    }
}
