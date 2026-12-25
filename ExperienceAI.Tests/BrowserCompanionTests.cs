using System.IO;
using System.Text.Json;
using ExperienceAI;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class BrowserCompanionTests
{
    [Theory]
    [InlineData(2, true)]
    [InlineData(0, false)]
    [InlineData(5, false)]
    public async Task PlaybackSpeedReachesExtensionOnlyWithinBounds(double rate, bool valid)
    {
        var calls = 0;
        BrowserCompanion.ExecuteOverride = (cmd, _) =>
        {
            calls++;
            Assert.Equal(rate, cmd.Rate);
            return Task.FromResult(new BrowserDomResult(true, "Speed observed",
                Playback: new BrowserPlaybackInfo(true, false, 4, 2, 60, true, true, rate)));
        };
        try
        {
            var reply = await new RestrictedCommandDispatcher().DispatchAsync(new RemoteCommand
            {
                Id = "media-speed", Command = "browser_dom_action", Operation = "set_playback_rate", Rate = rate
            }, default);
            Assert.Equal(valid, reply.Ok);
            Assert.Equal(valid ? 1 : 0, calls);
            if (valid) Assert.Equal(rate, reply.Data!.Value.GetProperty("playback").GetProperty("playbackRate").GetDouble());
        }
        finally { BrowserCompanion.ExecuteOverride = null; }
    }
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
    public async Task DisconnectedExtensionDoesNotSilentlyFallBackToWin32()
    {
        var root = Directory.CreateTempSubdirectory("exp-browser-nofb-");
        try
        {
            BrowserCompanion.ExecuteOverride = null;
            BrowserCompanion.Stop();
            var settings = new NativeSettingsStore(root.FullName);
            var wm = new NativeWindowManager();
            var catalog = new NativeApplicationCatalog(settings);
            var apps = new NativeApplicationCapability(catalog, settings, new SystemProcessStarter(), (_, _) => Task.FromResult(false), wm);
            var cap = new NativeBrowserAutomationCapability(wm, apps); // default Win32BrowserAutomationBackend

            var reply = await cap.ExecuteAsync(new RemoteCommand
            {
                Id = "nf-1", Command = "browser_dom_action", Operation = "read_title"
            }, CancellationToken.None);

            Assert.False(reply.Ok);
            Assert.Equal("extension_disconnected", reply.ErrorCode);
            Assert.NotNull(reply.Data);
            Assert.Equal("expaibr_dom", reply.Data!.Value.GetProperty("execution_backend").GetString());
            Assert.False(reply.Data!.Value.GetProperty("extension_connected").GetBoolean());
            Assert.False(reply.Data!.Value.GetProperty("browser_authorized").GetBoolean());
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public async Task BrowserDomActionRunsIndependentlyWhenDesktopVisualAutopilotDisabled()
    {
        var gate = new VisualAutopilotGate();
        Assert.False(gate.IsEnabled);

        BrowserCompanion.ExecuteOverride = (cmd, _) => Task.FromResult(new BrowserDomResult(
            true,
            "Title: EXPaiBr Lab",
            PageTitle: "EXPaiBr Lab",
            PageURL: "https://example.test/",
            ExecutionBackend: "expaibr_dom",
            ExtensionConnected: true,
            BrowserAuthorized: true,
            TabId: 12,
            TransportMs: 4,
            DomExecutionMs: 3,
            PageWaitMs: 0,
            VerificationMs: 1));
        try
        {
            var root = Directory.CreateTempSubdirectory("exp-browser-indep-");
            try
            {
                var dispatcher = new RestrictedCommandDispatcher(gate, (_, _) => Task.FromResult(false), _ => { }, new NativeSettingsStore(root.FullName));
                var reply = await dispatcher.DispatchAsync(new RemoteCommand
                {
                    Id = "ind-1",
                    TaskId = "browser-task-1234",
                    Command = "browser_dom_action",
                    Operation = "read_title"
                }, CancellationToken.None);

                Assert.True(reply.Ok, reply.Message);
                Assert.Equal("expaibr_dom", reply.Data!.Value.GetProperty("execution_backend").GetString());
                Assert.Equal(12, reply.Data!.Value.GetProperty("tab_id").GetInt32());
                Assert.True(reply.Data!.Value.GetProperty("browser_authorized").GetBoolean());

                var formatted = ActivityEntryFormatter.FormatCommandActivity(new RemoteCommand
                {
                    Id = "ind-1", Command = "browser_dom_action", Operation = "read_title"
                }, reply);
                Assert.Contains("Backend: expaibr_dom", formatted.Details);
                Assert.Contains("Backend: expaibr_dom", formatted.LogLine);
            }
            finally
            {
                root.Delete(true);
            }
        }
        finally
        {
            BrowserCompanion.ExecuteOverride = null;
        }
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
                Id = "h1", Command = "browser_dom_action", Operation = "read_headings", Limit = 3
            }, CancellationToken.None);
            Assert.True(hReply.Ok);
            Assert.True(hReply.Data!.Value.TryGetProperty("headings", out _));

            var tReply = await cap.ExecuteAsync(new RemoteCommand
            {
                Id = "t1", Command = "browser_dom_action", Operation = "read_title"
            }, CancellationToken.None);
            Assert.True(tReply.Ok);
            Assert.Equal("Test", tReply.Data!.Value.GetProperty("page_title").GetString());

            var sReply = await cap.ExecuteAsync(new RemoteCommand
            {
                Id = "s1", Command = "browser_dom_action", Operation = "find_section", Target = "glossary"
            }, CancellationToken.None);
            Assert.True(sReply.Ok);
            Assert.Contains("Glossary", sReply.Data!.Value.GetProperty("section_text").GetString());

            var swReply = await cap.ExecuteAsync(new RemoteCommand
            {
                Id = "sw1", Command = "browser_dom_action", Operation = "switch_tab", Target = "Netflix"
            }, CancellationToken.None);
            Assert.True(swReply.Ok);

            var blocked = await cap.ExecuteAsync(new RemoteCommand
            {
                Id = "b1", Command = "browser_dom_action", Operation = "insert_text", Target = "Password", Text = "secret123"
            }, CancellationToken.None);
            Assert.False(blocked.Ok);
            Assert.Equal("sensitive_field_blocked", blocked.ErrorCode);

            var blockedTab = await cap.ExecuteAsync(new RemoteCommand
            {
                Id = "b2", Command = "browser_dom_action", Operation = "switch_tab", Target = "password manager"
            }, CancellationToken.None);
            Assert.False(blockedTab.Ok);
            Assert.Equal("sensitive_field_blocked", blockedTab.ErrorCode);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public async Task ActionOutcomeUnknownIsFormattedAndNotLost()
    {
        BrowserCompanion.ExecuteOverride = (_, _) => Task.FromResult(new BrowserDomResult(
            false,
            "EXPaiBr timed out after dispatching the action; outcome is unknown and will not be retried.",
            ErrorCode: "action_outcome_unknown",
            ExecutionBackend: "expaibr_dom",
            ExtensionConnected: true,
            BrowserAuthorized: true));
        try
        {
            var root = Directory.CreateTempSubdirectory("exp-browser-unk-");
            try
            {
                var dispatcher = new RestrictedCommandDispatcher(new VisualAutopilotGate(), (_, _) => Task.FromResult(false), _ => { }, new NativeSettingsStore(root.FullName));
                var cmd = new RemoteCommand { Id = "u1", Command = "browser_dom_action", Operation = "click_element", Target = "AMIYA" };
                var reply = await dispatcher.DispatchAsync(cmd, CancellationToken.None);
                Assert.False(reply.Ok);
                Assert.Equal("action_outcome_unknown", reply.ErrorCode);
                var fmt = ActivityEntryFormatter.FormatCommandActivity(cmd, reply);
                Assert.Contains("action_outcome_unknown", fmt.Details);
                Assert.Contains("Backend: expaibr_dom", fmt.Details);
            }
            finally
            {
                root.Delete(true);
            }
        }
        finally
        {
            BrowserCompanion.ExecuteOverride = null;
        }
    }

    [Fact]
    public async Task NativeActionCancelMatchesTaskIdAndIgnoresOtherTasks()
    {
        var started = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        BrowserCompanion.ExecuteOverride = async (cmd, token) =>
        {
            started.TrySetResult();
            await Task.Delay(Timeout.Infinite, token);
            return new BrowserDomResult(true, "unreachable");
        };
        try
        {
            var root = Directory.CreateTempSubdirectory("exp-browser-cancel-");
            try
            {
                var dispatcher = new RestrictedCommandDispatcher(new VisualAutopilotGate(), (_, _) => Task.FromResult(false), _ => { }, new NativeSettingsStore(root.FullName));
                var runTask = dispatcher.DispatchAsync(new RemoteCommand
                {
                    Id = "cmd-req-1",
                    TaskId = "browser-task-42",
                    Command = "browser_dom_action",
                    Operation = "search",
                    Query = "Breaking Bad"
                }, CancellationToken.None);

                await started.Task.WaitAsync(TimeSpan.FromSeconds(2));

                var wrongCancel = await dispatcher.DispatchAsync(new RemoteCommand
                {
                    Id = "cancel-wrong",
                    TaskId = "other-task-99",
                    Command = "native_action_cancel"
                }, CancellationToken.None);
                Assert.False(wrongCancel.Ok);
                Assert.False(runTask.IsCompleted);

                var rightCancel = await dispatcher.DispatchAsync(new RemoteCommand
                {
                    Id = "cancel-right",
                    TaskId = "browser-task-42",
                    Command = "native_action_cancel"
                }, CancellationToken.None);
                Assert.True(rightCancel.Ok);

                var finalReply = await runTask.WaitAsync(TimeSpan.FromSeconds(2));
                Assert.False(finalReply.Ok);
                Assert.Equal("cancelled", finalReply.ErrorCode);
            }
            finally
            {
                root.Delete(true);
            }
        }
        finally
        {
            BrowserCompanion.ExecuteOverride = null;
        }
    }

    private sealed class RecordingBrowserBackend : IBrowserAutomationBackend
    {
        public Task<BrowserDomResult> ExecuteAsync(RemoteCommand command, CancellationToken cancellationToken) =>
            Task.FromResult(command.Operation switch
            {
                "read_title" => new BrowserDomResult(true, "Test", "Test"),
                "read_headings" => new BrowserDomResult(true, "Title: Test", "Test", "Title: Test\nH2: Overview",
                    Headings: [new BrowserHeadingInfo(2, "Overview")]),
                "find_section" => new BrowserDomResult(true, "Found Glossary", "Test", "Glossary definitions",
                    SectionText: "Glossary: Agent definition."),
                "switch_tab" => new BrowserDomResult(true, "Switched to Netflix", "Netflix", TabId: 4),
                _ => new BrowserDomResult(true, "ok")
            });
    }
}
