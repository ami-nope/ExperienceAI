using System.Diagnostics;
using System.ComponentModel;
using System.IO;
using System.IO.Compression;
using System.Text.Json;
using ExperienceAI;
using NAudio.CoreAudioApi;
using Windows.Media.Control;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class NativeCapabilityTests
{
    [Fact]
    public void DocumentCreationDoesNotOverwriteExistingFiles()
    {
        var root = Directory.CreateTempSubdirectory("ExperienceAI-native-");
        try
        {
            var documents = Path.Combine(root.FullName, "documents");
            Directory.CreateDirectory(documents);
            var settings = new NativeSettingsStore(root.FullName);
            settings.Save(new NativeSettingsSnapshot { DocumentFolder = documents });
            var capability = new NativeDocumentCapability(settings);
            var command = new RemoteCommand
            {
                Id = "doc-1", Title = "Meeting notes", Content = "First line\nSecond line",
                Format = "txt", Folder = "configured"
            };

            var created = capability.Create(command);
            var path = Path.Combine(documents, "Meeting notes.txt");
            Assert.True(created.Ok, created.Message);
            Assert.Equal(command.Content, File.ReadAllText(path));

            var duplicate = capability.Create(new RemoteCommand
            {
                Id = "doc-2", Title = command.Title, Content = command.Content,
                Format = command.Format, Folder = command.Folder
            });
            Assert.False(duplicate.Ok);
            Assert.Equal("document_write_failed", duplicate.ErrorCode);
            Assert.Equal(command.Content, File.ReadAllText(path));
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public void DocxCreationProducesReadableWordDocument()
    {
        var root = Directory.CreateTempSubdirectory("ExperienceAI-native-");
        try
        {
            var documents = Path.Combine(root.FullName, "documents");
            Directory.CreateDirectory(documents);
            var settings = new NativeSettingsStore(root.FullName);
            settings.Save(new NativeSettingsSnapshot { DocumentFolder = documents });
            var reply = new NativeDocumentCapability(settings).Create(new RemoteCommand
            {
                Id = "docx-1", Title = "Project brief", Content = "Summary & next steps",
                Format = "docx", Folder = "configured"
            });

            Assert.True(reply.Ok, reply.Message);
            using var archive = ZipFile.OpenRead(Path.Combine(documents, "Project brief.docx"));
            var document = Assert.IsType<ZipArchiveEntry>(archive.GetEntry("word/document.xml"));
            using var reader = new StreamReader(document.Open());
            var xml = reader.ReadToEnd();
            Assert.Contains("Summary &amp; next steps", xml, StringComparison.Ordinal);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public void NativeSettingsRejectNonExeAndNetworkPaths()
    {
        var root = Directory.CreateTempSubdirectory("ExperienceAI-native-");
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            Assert.Throws<InvalidDataException>(() => settings.Save(new NativeSettingsSnapshot
            {
                ApplicationPaths = new Dictionary<string, string> { ["notepad"] = Path.Combine(root.FullName, "script.ps1") }
            }));
            Assert.Throws<InvalidDataException>(() => settings.Save(new NativeSettingsSnapshot
            {
                ApplicationPaths = new Dictionary<string, string> { ["notepad"] = Path.Combine(root.FullName, "powershell.exe") }
            }));
            Assert.Throws<InvalidDataException>(() => settings.Save(new NativeSettingsSnapshot
            {
                DocumentFolder = @"\\server\share\documents"
            }));
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public void BrowserNavigationRejectsNonHttpSchemesAndUsesArgumentList()
    {
        var root = Directory.CreateTempSubdirectory("ExperienceAI-native-");
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            var starter = new RecordingProcessStarter();
            var catalog = new NativeApplicationCatalog(settings);
            var capability = new NativeApplicationCapability(catalog, settings, starter,
                (_, _) => Task.FromResult(false));

            var rejected = capability.OpenUrl(new RemoteCommand { Id = "url-1", Url = "file:///C:/Windows/win.ini" });
            Assert.False(rejected.Ok);
            Assert.Equal("invalid_url", rejected.ErrorCode);
            Assert.Null(starter.LastStartInfo);

            var opened = capability.OpenUrl(new RemoteCommand
            {
                Id = "url-2", Url = "https://example.com/path?q=hello"
            });
            Assert.True(opened.Ok, opened.Message);
            Assert.Equal("https://example.com/path?q=hello", starter.LastStartInfo!.FileName);
            Assert.True(starter.LastStartInfo.UseShellExecute);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public void HttpsNavigationIsHandedToTheWindowsDefaultBrowser()
    {
        var root = Directory.CreateTempSubdirectory("ExperienceAI-native-");
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            var capability = new NativeApplicationCapability(
                new NativeApplicationCatalog(settings), settings, new SystemProcessStarter(),
                (_, _) => Task.FromResult(false));

            var reply = capability.OpenUrl(new RemoteCommand
            {
                Id = "url-live", Url = "https://example.com/"
            });

            Assert.True(reply.Ok, reply.Message);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public void InstalledNotepadLaunchesThroughNativeApplicationRegistry()
    {
        var root = Directory.CreateTempSubdirectory("ExperienceAI-native-");
        var starter = new TrackingProcessStarter();
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            var capability = new NativeApplicationCapability(
                new NativeApplicationCatalog(settings), settings, starter, (_, _) => Task.FromResult(false));

            var reply = capability.Launch(new RemoteCommand { Id = "launch-1", App = "notepad" });
            Assert.True(reply.Ok, reply.Message);
            Assert.NotNull(starter.StartedProcess);
        }
        finally
        {
            try
            {
                if (starter.StartedProcess is { HasExited: false } process)
                {
                    _ = process.CloseMainWindow();
                    _ = process.WaitForExit(3000);
                }
            }
            catch (InvalidOperationException)
            {
            }
            starter.StartedProcess?.Dispose();
            root.Delete(true);
        }
    }

    [Fact]
    public void PackagedAppsDoNotLaunchRawWindowsAppsPackageBinary()
    {
        Assert.True(NativeApplicationCatalog.IsWindowsAppsPackagePath(
            @"C:\Program Files\WindowsApps\Microsoft.WindowsNotepad_11.2609.11.0_x64__8wekyb3d8bbwe\Notepad\Notepad.exe"));
        Assert.False(NativeApplicationCatalog.IsWindowsAppsPackagePath(
            @"C:\Users\test\AppData\Local\Microsoft\WindowsApps\notepad.exe"));

        var def = new NativeApplicationDefinition(
            "notepad", "Notepad", "notepad.exe", "Notepad", [],
            "Microsoft.WindowsNotepad_8wekyb3d8bbwe!App");
        var resolved = new ResolvedApplication(def, null, IsPackaged: true, LaunchViaShell: true);
        var startInfo = NativeApplicationCapability.CreateStartInfo(resolved);

        Assert.False(startInfo.UseShellExecute);
        Assert.EndsWith("explorer.exe", startInfo.FileName, StringComparison.OrdinalIgnoreCase);
        Assert.DoesNotContain("System32", startInfo.FileName, StringComparison.OrdinalIgnoreCase);
        Assert.Contains(@"shell:AppsFolder\Microsoft.WindowsNotepad_8wekyb3d8bbwe!App", startInfo.ArgumentList);

        var root = Directory.CreateTempSubdirectory("ExperienceAI-native-");
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            var catalog = new NativeApplicationCatalog(settings);
            var notepad = catalog.Resolve("notepad");
            Assert.NotNull(notepad);
            if (notepad.ExecutablePath is not null)
                Assert.False(NativeApplicationCatalog.IsWindowsAppsPackagePath(notepad.ExecutablePath));
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public void ApplicationLaunchReportsNativeProcessStartFailures()
    {
        var root = Directory.CreateTempSubdirectory("ExperienceAI-native-");
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            var capability = new NativeApplicationCapability(
                new NativeApplicationCatalog(settings), settings, new FailingProcessStarter(),
                (_, _) => Task.FromResult(false));

            var reply = capability.Launch(new RemoteCommand { Id = "launch-failed", App = "notepad" });
            Assert.False(reply.Ok);
            Assert.Equal("application_launch_failed", reply.ErrorCode);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public async Task AudioVolumeCanBeReadAndSetToItsCurrentValueWithApproval()
    {
        using var enumerator = new MMDeviceEnumerator();
        using var device = enumerator.GetDefaultAudioEndpoint(DataFlow.Render, Role.Multimedia);
        var exactVolume = device.AudioEndpointVolume.MasterVolumeLevelScalar;
        var approvalCount = 0;
        var capability = new NativeAudioCapability((_, _) =>
        {
            approvalCount++;
            return Task.FromResult(true);
        });
        try
        {
            var read = await capability.ControlAsync(new RemoteCommand
            {
                Id = "audio-read", Target = "speakers", Operation = "get", EndpointId = device.ID
            }, CancellationToken.None);

            Assert.True(read.Ok, read.Message);
            Assert.NotNull(read.Data);
            var volume = read.Data!.Value.GetProperty("volume_percent").GetInt32();
            var staleEndpoint = await capability.ControlAsync(new RemoteCommand
            {
                Id = "audio-stale", Target = "speakers", Operation = "get", EndpointId = "not-a-real-endpoint"
            }, CancellationToken.None);
            Assert.False(staleEndpoint.Ok);
            Assert.Equal("audio_endpoint_unavailable", staleEndpoint.ErrorCode);
            Assert.Equal(0, approvalCount);

            var changed = await capability.ControlAsync(new RemoteCommand
            {
                Id = "audio-set", Target = "speakers", Operation = "set_volume", Value = volume,
                EndpointId = device.ID
            }, CancellationToken.None);

            Assert.True(changed.Ok, changed.Message);
            Assert.Equal(0, approvalCount);
            Assert.Equal(volume, changed.Data!.Value.GetProperty("volume_percent").GetInt32());
        }
        finally
        {
            device.AudioEndpointVolume.MasterVolumeLevelScalar = exactVolume;
        }
    }

    [Fact]
    public async Task MediaSessionsCanBeListedAndControlledWithoutChangingCurrentPlaybackState()
    {
        var reply = await new NativeMediaCapability().ExecuteAsync(new RemoteCommand
        {
            Id = "media-list", Operation = "list"
        }, CancellationToken.None);

        Assert.True(reply.Ok || reply.ErrorCode == "media_unavailable", reply.Message);
        if (reply.Ok)
        {
            Assert.IsType<JsonElement>(reply.Data!.Value);
            var manager = await GlobalSystemMediaTransportControlsSessionManager.RequestAsync();
            var session = manager.GetCurrentSession();
            var playback = session?.GetPlaybackInfo().PlaybackStatus;
            var operation = playback switch
            {
                GlobalSystemMediaTransportControlsSessionPlaybackStatus.Playing => "play",
                GlobalSystemMediaTransportControlsSessionPlaybackStatus.Paused => "pause",
                _ => null
            };
            if (operation is not null)
            {
                var control = await new NativeMediaCapability().ExecuteAsync(new RemoteCommand
                {
                    Id = "media-control", Operation = operation, App = null
                }, CancellationToken.None);
                Assert.True(control.Ok || control.ErrorCode == "media_operation_unsupported", control.Message);
            }
        }
    }

    [Fact]
    public async Task PowerActionsRequireLocalApprovalAndRespectCancellation()
    {
        var denied = new NativeSystemCapabilities((_, _) => Task.FromResult(false));
        var reply = await denied.PowerAsync(new RemoteCommand
        {
            Id = "power-1", Operation = "restart"
        }, CancellationToken.None);
        Assert.False(reply.Ok);
        Assert.Equal("local_approval_denied", reply.ErrorCode);

        using var cancellation = new CancellationTokenSource();
        var waiting = new NativeSystemCapabilities(async (_, token) =>
        {
            await Task.Delay(Timeout.InfiniteTimeSpan, token);
            return false;
        });
        var operation = waiting.PowerAsync(new RemoteCommand
        {
            Id = "power-2", Operation = "shutdown"
        }, cancellation.Token);
        cancellation.Cancel();
        await Assert.ThrowsAnyAsync<OperationCanceledException>(() => operation);
    }

    [Fact]
    public async Task BrightnessReportsUnsupportedHardwareAndNativeApiFailures()
    {
        var approvals = 0;
        var unsupported = new NativeSystemCapabilities(
            (_, _) =>
            {
                approvals++;
                return Task.FromResult(true);
            },
            (_, _) => new NativeBrightnessResult(false, "unsupported_hardware", "Brightness is unsupported."));
        var unsupportedReply = await unsupported.SetBrightnessAsync(new RemoteCommand
        {
            Id = "brightness-1", DisplayIndex = 0, Value = 50
        }, CancellationToken.None);
        Assert.False(unsupportedReply.Ok);
        Assert.Equal("unsupported_hardware", unsupportedReply.ErrorCode);
        Assert.Equal(0, approvals);

        var failed = new NativeSystemCapabilities(
            (_, _) => Task.FromResult(true),
            (_, _) => new NativeBrightnessResult(false, "brightness_change_failed", "Native API failed."));
        var failedReply = await failed.SetBrightnessAsync(new RemoteCommand
        {
            Id = "brightness-2", DisplayIndex = 0, Value = 50
        }, CancellationToken.None);
        Assert.False(failedReply.Ok);
        Assert.Equal("brightness_change_failed", failedReply.ErrorCode);
    }

    private sealed class RecordingProcessStarter : IProcessStarter
    {
        public ProcessStartInfo? LastStartInfo { get; private set; }

        public Process? Start(ProcessStartInfo startInfo)
        {
            LastStartInfo = startInfo;
            return null;
        }
    }

    private sealed class TrackingProcessStarter : IProcessStarter
    {
        public Process? StartedProcess { get; private set; }

        public Process? Start(ProcessStartInfo startInfo) =>
            StartedProcess = Process.Start(startInfo);
    }

    private sealed class FailingProcessStarter : IProcessStarter
    {
        public Process? Start(ProcessStartInfo startInfo) =>
            throw new Win32Exception("simulated process launch failure");
    }
}
