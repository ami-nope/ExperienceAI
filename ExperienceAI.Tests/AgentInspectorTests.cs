using System.IO;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class AgentInspectorTests
{
    [Fact]
    public void AgentInspectorStore_SanitizesPersistsExportsAndComparesVersions()
    {
        var dir = Directory.CreateTempSubdirectory("ExperienceAI-insp-");
        try
        {
            var store = new AgentInspectorStore(dir.FullName);

            var v1 = new InspectorTaskTrace
            {
                TaskId = "t-v1",
                Version = "v1",
                Objective = "Open Netflix Bearer supersecrettoken123456",
                Status = "completed",
                DurationMs = 4200,
                TotalNetworkMs = 310,
                TotalAiMs = 920,
                TotalAiCalls = 2,
                PromptTokens = 700,
                CandidateTokens = 140,
                TotalTokens = 840,
                WastedTokens = 300,
                EstimatedCostInr = 0.25,
                RepeatedActions = 1,
                FallbackReasons = ["decision_failed"],
                Steps =
                [
                    new InspectorStepRecord { Label = "Intent routing", Operation = "intent_routing", Ok = true, DurationMs = 12 },
                    new InspectorStepRecord { Label = "Search title", Operation = "search", Ok = true, DurationMs = 420, NetworkMs = 80, ExpectedOutcome = "results_loaded", ObservedOutcome = "Breaking Bad", Repeated = true }
                ],
                AiCalls =
                [
                    new InspectorAICallRecord { Provider = "decisions", Model = "luna-d", LatencyMs = 200, TotalTokens = 300, EstimatedCostInr = 0.05, InputSummary = "api_key=sk-12345678901234567890", OutputSummary = "fail", Wasted = true },
                    new InspectorAICallRecord { Provider = "luna", Model = "luna", LatencyMs = 720, TotalTokens = 540, EstimatedCostInr = 0.20, InputSummary = "alice@example.com", OutputSummary = "click Resume" }
                ]
            };

            var v2 = new InspectorTaskTrace
            {
                TaskId = "t-v2",
                Version = "v2",
                Objective = "Open Netflix and play Breaking Bad",
                Status = "completed",
                DurationMs = 1800,
                TotalAiCalls = 1,
                TotalTokens = 340,
                EstimatedCostInr = 0.08
            };

            store.RecordTrace(v1);
            store.RecordTrace(v2);

            var md = AgentInspectorStore.ExportTraceToMarkdown(v1);
            Assert.DoesNotContain("supersecrettoken123456", md);
            Assert.DoesNotContain("sk-12345678901234567890", md);
            Assert.DoesNotContain("alice@example.com", md);
            Assert.Contains("REPEATED", md);
            Assert.Contains("YES", md);

            var cmp = store.CompareVersions("v1", "v2");
            Assert.Equal(-500, cmp.DeltaTokens);
            Assert.Equal(-1, cmp.DeltaAiCalls);
            Assert.Equal(-2400, cmp.DeltaDurationMs);

            var bundlePath = store.SaveBundle();
            Assert.True(File.Exists(bundlePath));

            var reloaded = new AgentInspectorStore(dir.FullName);
            Assert.Equal(2, reloaded.ListTraces(10).Count);

            var entry = new ActivityEntry("12:00:00", v1.Objective, "PASS", true, AgentInspectorStore.FormatTimelineSummary(v1), v1);
            Assert.True(entry.HasTrace);
            Assert.Contains("4.2s", entry.MetaSummary);
            Assert.Equal("🟢", entry.StatusDot);
        }
        finally
        {
            dir.Delete(true);
        }
    }
}
