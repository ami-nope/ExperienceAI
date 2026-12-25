using System.Text.Json;
using ExperienceAI;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class AppTaskProtocolTests
{
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web);

    [Fact]
    public void AppTaskUpdate_DeserializesSnakeCaseFields()
    {
        const string json = """
            {"task_id":"t-123","phase":"running","objective":"Open GitHub and check issues","progress":"Browser: observe","result":"","backend":"expaibr_dom"}
            """;
        var update = JsonSerializer.Deserialize<AppTaskUpdate>(json, JsonOptions);
        Assert.NotNull(update);
        Assert.Equal("t-123", update.TaskId);
        Assert.Equal("running", update.Phase);
        Assert.Equal("Open GitHub and check issues", update.Objective);
        Assert.Equal("Browser: observe", update.Progress);
        Assert.Equal("expaibr_dom", update.Backend);
    }

    [Fact]
    public void AppTaskReply_DeserializesQueuedAndCompletedShapes()
    {
        const string queuedJson = """
            {"request_id":"r-1","ok":true,"queued":true,"task_id":"t-456","backend":"expaibr_dom","reply":"Running GitHub task in ExperienceAI.","elapsed_ms":12}
            """;
        var queued = JsonSerializer.Deserialize<AppTaskReply>(queuedJson, JsonOptions);
        Assert.NotNull(queued);
        Assert.Equal("r-1", queued.RequestId);
        Assert.True(queued.Ok);
        Assert.True(queued.Queued);
        Assert.Equal("t-456", queued.TaskId);
        Assert.Equal("expaibr_dom", queued.Backend);
        Assert.Equal(12, queued.ElapsedMs);

        const string failJson = """
            {"request_id":"r-2","ok":false,"backend":"native","error":"extension disconnected","elapsed_ms":4}
            """;
        var failed = JsonSerializer.Deserialize<AppTaskReply>(failJson, JsonOptions);
        Assert.NotNull(failed);
        Assert.False(failed.Ok);
        Assert.False(failed.Queued);
        Assert.Equal("extension disconnected", failed.Error);
    }
}
