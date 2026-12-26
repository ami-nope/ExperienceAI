using System.IO;
using System.Text;

namespace ExperienceAI.LocalAI;

internal sealed class WordPieceTokenizer
{
    private readonly Dictionary<string, long> _vocab;
    private readonly long _unkId;
    private readonly long _clsId;
    private readonly long _sepId;
    private readonly long _padId;

    internal int MaxLength { get; }

    internal WordPieceTokenizer(Dictionary<string, long> vocab, int maxLength = 128)
    {
        _vocab = vocab;
        MaxLength = Math.Clamp(maxLength, 8, 512);
        _unkId = vocab.TryGetValue("[UNK]", out var u) ? u : 100;
        _clsId = vocab.TryGetValue("[CLS]", out var c) ? c : 101;
        _sepId = vocab.TryGetValue("[SEP]", out var s) ? s : 102;
        _padId = vocab.TryGetValue("[PAD]", out var p) ? p : 0;
    }

    internal static WordPieceTokenizer LoadFromVocabFile(string vocabPath, int maxLength = 128)
    {
        var vocab = new Dictionary<string, long>(32000, StringComparer.Ordinal);
        long id = 0;
        foreach (var raw in File.ReadLines(vocabPath, Encoding.UTF8))
        {
            var token = raw.TrimEnd('\r', '\n');
            if (!vocab.ContainsKey(token))
                vocab[token] = id;
            id++;
        }
        return new WordPieceTokenizer(vocab, maxLength);
    }

    internal (long[] InputIds, long[] AttentionMask, long[] TokenTypeIds) Encode(string text)
    {
        var inputIds = new long[MaxLength];
        var attentionMask = new long[MaxLength];
        var tokenTypeIds = new long[MaxLength];

        var idx = 0;
        inputIds[idx] = _clsId;
        attentionMask[idx] = 1;
        idx++;

        if (!string.IsNullOrWhiteSpace(text))
        {
            var normalized = text.Trim().ToLowerInvariant();
            var basicTokens = SplitBasicTokens(normalized);
            var maxContent = MaxLength - 1; // Reserve [SEP]

            foreach (var word in basicTokens)
            {
                if (idx >= maxContent)
                    break;
                foreach (var subId in TokenizeWordPiece(word))
                {
                    if (idx >= maxContent)
                        break;
                    inputIds[idx] = subId;
                    attentionMask[idx] = 1;
                    idx++;
                }
            }
        }

        inputIds[idx] = _sepId;
        attentionMask[idx] = 1;
        idx++;

        if (_padId != 0)
        {
            for (var i = idx; i < MaxLength; i++)
                inputIds[i] = _padId;
        }

        return (inputIds, attentionMask, tokenTypeIds);
    }

    private IEnumerable<long> TokenizeWordPiece(string word)
    {
        if (word.Length == 0)
            yield break;
        if (word.Length > 64)
        {
            yield return _unkId;
            yield break;
        }
        if (_vocab.TryGetValue(word, out var exact))
        {
            yield return exact;
            yield break;
        }

        var subTokens = new List<long>(4);
        var start = 0;
        while (start < word.Length)
        {
            var end = word.Length;
            long found = -1;
            while (start < end)
            {
                var slice = start == 0
                    ? word[start..end]
                    : "##" + word[start..end];
                if (_vocab.TryGetValue(slice, out var id))
                {
                    found = id;
                    break;
                }
                end--;
            }

            if (found < 0)
            {
                yield return _unkId;
                yield break;
            }
            subTokens.Add(found);
            start = end;
        }

        foreach (var id in subTokens)
            yield return id;
    }

    private static List<string> SplitBasicTokens(string text)
    {
        var tokens = new List<string>(16);
        var sb = new StringBuilder(24);
        foreach (var ch in text)
        {
            if (char.IsWhiteSpace(ch))
            {
                if (sb.Length > 0)
                {
                    tokens.Add(sb.ToString());
                    sb.Clear();
                }
            }
            else if (char.IsPunctuation(ch) || char.IsSymbol(ch))
            {
                if (sb.Length > 0)
                {
                    tokens.Add(sb.ToString());
                    sb.Clear();
                }
                tokens.Add(ch.ToString());
            }
            else
            {
                sb.Append(ch);
            }
        }
        if (sb.Length > 0)
            tokens.Add(sb.ToString());
        return tokens;
    }
}
