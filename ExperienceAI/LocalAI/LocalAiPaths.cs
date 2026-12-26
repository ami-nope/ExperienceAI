using System.IO;

namespace ExperienceAI.LocalAI;

internal sealed record LocalAiAssetPaths(
    string RootDirectory,
    string MiniLmModelPath,
    string MiniLmVocabPath,
    string LlamaServerPath,
    string QwenModelPath)
{
    internal bool HasMiniLm => File.Exists(MiniLmModelPath) && File.Exists(MiniLmVocabPath);
    internal bool HasQwenLlama => File.Exists(LlamaServerPath) && File.Exists(QwenModelPath);

    internal static LocalAiAssetPaths Resolve()
    {
        var candidates = new List<string>(3);
        var envDir = Environment.GetEnvironmentVariable("EXPERIENCEAI_LOCAL_AI_DIR");
        if (!string.IsNullOrWhiteSpace(envDir))
            candidates.Add(envDir.Trim());

        candidates.Add(Path.Combine(AppContext.BaseDirectory, "local_ai"));
        candidates.Add(Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "ExperienceAI",
            "local_ai"));

        string? bestRoot = null;
        foreach (var dir in candidates)
        {
            if (Directory.Exists(dir))
            {
                var probe = BuildForRoot(dir);
                if (probe.HasMiniLm || probe.HasQwenLlama)
                    return probe;
                bestRoot ??= dir;
            }
        }

        return BuildForRoot(bestRoot ?? candidates[^1]);
    }

    internal static LocalAiAssetPaths BuildForRoot(string root) => new(
        root,
        Path.Combine(root, "minilm", "model_int8.onnx"),
        Path.Combine(root, "minilm", "vocab.txt"),
        Path.Combine(root, "llama", "llama-server.exe"),
        Path.Combine(root, "qwen3", "Qwen3-0.6B-Q4_K_M.gguf"));
}
