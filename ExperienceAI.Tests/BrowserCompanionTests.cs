using System.IO;
using System.Text.Json;
using ExperienceAI;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class BrowserCompanionTests
{
    [Fact]
    public async Task CapabilitiesProbeMarksCompatibleAndOlderVpsSeparately()
    {
        Func<byte[], Task> forward = data =>
        {
            using var doc = JsonDocument.Parse(data);
            var id = doc.RootElement.GetProperty("id").GetString()!;
            _ = Task.Run(async () =>
            {
                await Task.Delay(20);
                var reply = JsonSerializer.SerializeToElement(new
                {
                    v = 1,
                    kind = "capabilities",
                    id,
                    protocolVersion = 2,
                    serverAssistance = true,
                    providers = new { gemini = true, decisions = true, luna = false, terra = false, azure = true }
                });
                await BrowserCompanion.ReceiveFromVpsAsync(reply);
            });
            return Task.CompletedTask;
        };

        BrowserCompanion.SetVpsForward(forward);
        await Task.Delay(150);
        var snap = BrowserCompanion.GetHealth();
        Assert.True(snap.VpsConnected);
        Assert.True(snap.VpsProtocolCompatible);
        Assert.True(snap.ServerAssistanceAvailable);
        Assert.Equal(2, snap.ProtocolVersion);

        // Simulate older VPS replying with incompatible v1 protocol.
        var oldReply = JsonSerializer.SerializeToElement(new
        {
            v = 1,
            kind = "capabilities",
            id = "old",
            protocolVersion = 1,
            serverAssistance = true
        });
        await BrowserCompanion.ReceiveFromVpsAsync(oldReply);
        var oldSnap = BrowserCompanion.GetHealth();
        Assert.False(oldSnap.VpsProtocolCompatible);
        Assert.False(oldSnap.ServerAssistanceAvailable);
        Assert.Contains("Deploy the updated Go server", oldSnap.Diagnostic);

        BrowserCompanion.ClearVpsForward(forward);
        Assert.False(BrowserCompanion.GetHealth().VpsConnected);
    }

    [Fact]
    public async Task NativeBrowserAutomationSupportsExpandedOperationsAndBlocksCredentials()
    {
        var fake = new RecordingBrowserBackend();
        var root = Directory.CreateTempSubdirectory("exp-browser-test-");
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            var wm = new NativeWindowManager();
            var catalog = new NativeApplicationCatalog(settings);
            var apps = new NativeApplicationCapability(catalog, settings, new SystemProcessStarter(), (_, _) => Task.FromResult(false), wm);
            var cap = new NativeBrowserAutomationCapability(wm, apps, fake);

            var hReply = await cap.ExecuteAsync(new RemoteCommand
            {
                Id = "h1", Command = "browser_dom_action", Operation = "read_headings"
            }, CancellationToken.None);
            Assert.True(hReply.Ok);
            Assert.True(hReply.Data!.Value.TryGetProperty("headings", out _));

            var sReply = await cap.ExecuteAsync(new RemoteCommand
            {
                Id = "s1", Command = "browser_dom_action", Operation = "find_section", Target = "glossary"
            }, CancellationToken.None);
            Assert.True(sReply.Ok);
            Assert.Contains("Glossary", sReply.Data!.Value.GetProperty("section_text").GetString());

            var blocked = await cap.ExecuteAsync(new RemoteCommand
            {
                Id = "b1", Command = "browser_dom_action", Operation = "insert_text", Target = "Password", Text = "secret123"
            }, CancellationToken.None);
            Assert.False(blocked.Ok);
            Assert.Equal("sensitive_field_blocked", blocked.ErrorCode);
        }
        finally
        {
            root.Delete(true);
        }
    }

    private sealed class RecordingBrowserBackend : IBrowserAutomationBackend
    {
        public Task<BrowserDomResult> ExecuteAsync(RemoteCommand command, CancellationToken cancellationToken) =>
            Task.FromResult(command.Operation switch
            {
                "read_headings" => new BrowserDomResult(true, "Title: Test", "Test", "Title: Test\nH2: Overview",
                    Headings: [new BrowserHeadingInfo(2, "Overview")]),
                "find_section" => new BrowserDomResult(true, "Found Glossary", "Test", "Glossary definitions",
                    SectionText: "Glossary: Agent definition."),
                _ => new BrowserDomResult(true, "ok")
            });
    }
}
