using System.IO;
using System.Text.Json;
using ExperienceAI;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class NativeAutomationV3Tests
{
    private static DesktopWindow MakeWindow(nint hwnd, uint pid, string process, string title, string className = "WindowClass", string package = "") =>
        new(title, new WindowIdentity(hwnd, pid, process, className, package), null);

    [Fact]
    public async Task WindowManagerSupportsListFocusRestoreMinimizeMaximizeCloseResizeSnapAndSwitch()
    {
        var notepad = MakeWindow(0x101, 2001, "Notepad", "notes.txt - Notepad");
        var chrome = MakeWindow(0x202, 2002, "chrome", "Docs - Google Chrome");
        var backend = new FakeWindowBackend([notepad, chrome], workArea: new WindowBounds(0, 0, 1920, 1080))
        {
            ForegroundHandle = chrome.Root.Handle
        };
        var manager = new NativeWindowManager(backend);

        var listed = await manager.ExecuteActionAsync(new RemoteCommand { Id = "w-list", Command = "window_action", Operation = "list" }, CancellationToken.None);
        Assert.True(listed.Ok, listed.Message);
        Assert.Equal(2, listed.Data!.Value.GetArrayLength());

        var focused = await manager.ExecuteActionAsync(new RemoteCommand { Id = "w-focus", Command = "window_action", Operation = "focus", App = "notepad" }, CancellationToken.None);
        Assert.True(focused.Ok, focused.Message);
        Assert.NotNull(focused.WindowActivationMs);
        Assert.Equal(notepad.Root.Handle, backend.ForegroundHandle);

        var minimized = await manager.ExecuteActionAsync(new RemoteCommand { Id = "w-min", Command = "window_action", Operation = "minimize", App = "notepad" }, CancellationToken.None);
        Assert.True(minimized.Ok);
        Assert.True(backend.IsMinimized(notepad.Root.Handle));

        var restored = await manager.ExecuteActionAsync(new RemoteCommand { Id = "w-res", Command = "window_action", Operation = "restore", App = "notepad" }, CancellationToken.None);
        Assert.True(restored.Ok);
        Assert.False(backend.IsMinimized(notepad.Root.Handle));

        var maximized = await manager.ExecuteActionAsync(new RemoteCommand { Id = "w-max", Command = "window_action", Operation = "maximize", App = "notepad" }, CancellationToken.None);
        Assert.True(maximized.Ok);
        Assert.True(backend.IsMaximized(notepad.Root.Handle));

        var resized = await manager.ExecuteActionAsync(new RemoteCommand { Id = "w-size", Command = "window_action", Operation = "resize", App = "notepad", Width = 2500, Height = 900 }, CancellationToken.None);
        Assert.True(resized.Ok, resized.Message);
        Assert.Equal(1920, backend.GetBounds(notepad.Root.Handle).Width);
        Assert.Equal(900, backend.GetBounds(notepad.Root.Handle).Height);

        foreach (var position in new[] { "left", "right", "top", "bottom", "top_left", "top_right", "bottom_left", "bottom_right", "center" })
        {
            var snapped = await manager.ExecuteActionAsync(new RemoteCommand
            {
                Id = "w-snap-" + position, Command = "window_action", Operation = "snap", App = "notepad", Position = position
            }, CancellationToken.None);
            Assert.True(snapped.Ok, $"{position}: {snapped.Message}");
            Assert.True(NativeWindowManager.TryCalculateSnapBounds(new WindowBounds(0, 0, 1920, 1080), position, out var expected));
            Assert.Equal(expected, backend.GetBounds(notepad.Root.Handle));
        }

        backend.ForegroundHandle = notepad.Root.Handle;
        var switched = await manager.ExecuteActionAsync(new RemoteCommand { Id = "w-sw", Command = "window_action", Operation = "switch", Direction = "next" }, CancellationToken.None);
        Assert.True(switched.Ok, switched.Message);
        Assert.Equal(chrome.Root.Handle, backend.ForegroundHandle);

        var closed = await manager.ExecuteActionAsync(new RemoteCommand { Id = "w-close", Command = "window_action", Operation = "close", App = "notepad" }, CancellationToken.None);
        Assert.True(closed.Ok);
        Assert.Contains(notepad.Root.Handle, backend.ClosedHandles);
    }

    [Fact]
    public async Task WindowManagerHandlesForegroundLockGracefully()
    {
        var notepad = MakeWindow(0x111, 2101, "Notepad", "Locked - Notepad");
        var other = MakeWindow(0x222, 2202, "chrome", "Other - Chrome");
        var backend = new FakeWindowBackend([notepad, other], new WindowBounds(0, 0, 1920, 1080))
        {
            ForegroundHandle = other.Root.Handle,
            AllowForegroundChanges = false
        };
        var manager = new NativeWindowManager(backend);

        var result = await manager.ExecuteActionAsync(new RemoteCommand
        {
            Id = "w-lock", Command = "window_action", Operation = "focus", App = "notepad"
        }, CancellationToken.None);

        Assert.False(result.Ok);
        Assert.Equal("foreground_unavailable", result.ErrorCode);
        Assert.NotNull(result.WindowActivationMs);
    }

    [Fact]
    public async Task WindowManagerReturnsImmediatelyWhenTargetIsAlreadyForeground()
    {
        var calculator = MakeWindow(0x113, 2113, "Calculator", "Calculator");
        var backend = new FakeWindowBackend([calculator], new WindowBounds(0, 0, 1920, 1080))
        {
            ForegroundHandle = calculator.Root.Handle,
            AllowForegroundChanges = false
        };
        var manager = new NativeWindowManager(backend);

        var result = await manager.ActivateAndVerifyAsync(calculator, TimeSpan.FromSeconds(3));

        Assert.True(result.Focused);
        Assert.Equal(0, result.ActivationMs);
        Assert.Equal(0, backend.ForceForegroundCalls);
    }

    [Fact]
    public async Task WindowManagerForegroundWaitHonorsCancellationPromptly()
    {
        var calculator = MakeWindow(0x114, 2114, "Calculator", "Calculator");
        var backend = new FakeWindowBackend([calculator], new WindowBounds(0, 0, 1920, 1080));
        var manager = new NativeWindowManager(backend);
        using var cancellation = new CancellationTokenSource(TimeSpan.FromMilliseconds(20));
        var started = System.Diagnostics.Stopwatch.StartNew();

        await Assert.ThrowsAnyAsync<OperationCanceledException>(() =>
            manager.WaitForForegroundAsync(calculator, TimeSpan.FromSeconds(3), cancellation.Token));

        Assert.True(started.Elapsed < TimeSpan.FromMilliseconds(500), $"wait took {started.Elapsed}");
    }

    [Fact]
    public async Task WindowManagerForegroundWaitReturnsAtItsDeadline()
    {
        var calculator = MakeWindow(0x115, 2115, "Calculator", "Calculator");
        var backend = new FakeWindowBackend([calculator], new WindowBounds(0, 0, 1920, 1080));
        var manager = new NativeWindowManager(backend);
        var timeout = TimeSpan.FromMilliseconds(80);
        var started = System.Diagnostics.Stopwatch.StartNew();

        Assert.False(await manager.WaitForForegroundAsync(calculator, timeout, CancellationToken.None));

        Assert.InRange(started.Elapsed, timeout, TimeSpan.FromMilliseconds(500));
    }

    [Fact]
    public void WindowManagerMatchesValorantAndUwpPackages()
    {
        var val = MakeWindow(0x301, 3001, "VALORANT-Win64-Shipping", "VALORANT");
        var calc = new DesktopWindow("Calculator",
            new WindowIdentity(0x302, 3002, "ApplicationFrameHost", "ApplicationFrameWindow", ""),
            new WindowIdentity(0x303, 3003, "CalculatorApp", "Windows.UI.Core.CoreWindow", "Microsoft.WindowsCalculator_8wekyb3d8bbwe"));

        Assert.True(NativeWindowManager.MatchesApplication(val, "valorant"));
        Assert.True(NativeWindowManager.MatchesApplication(calc, "calculator"));
        Assert.Equal("valorant", NativeWindowManager.ResolveAppId(val));
        Assert.Equal("calculator", NativeWindowManager.ResolveAppId(calc));
    }

    [Fact]
    public async Task TextInputPreservesUnicodePrefersValuePatternAndBlocksUnsafeTargets()
    {
        var notepad = MakeWindow(0x401, 4001, "Notepad", "draft.txt - Notepad");
        var winBackend = new FakeWindowBackend([notepad], new WindowBounds(0, 0, 1920, 1080))
        {
            ForegroundHandle = notepad.Root.Handle
        };
        var inputBackend = new FakeFocusedInputBackend
        {
            Target = new FocusedTargetSnapshot(notepad, true, true, false, "ControlType.Edit", "Editor", "txt", "", true, false, "", false, [])
        };
        var capability = new NativeTextInputCapability(new NativeWindowManager(winBackend), inputBackend);

        const string exactText = "Hello, 世界! 🚀 Café";
        var uiaReply = await capability.TypeTextAsync(new RemoteCommand { Id = "t-uia", Command = "type_text", Text = exactText }, CancellationToken.None);
        Assert.True(uiaReply.Ok, uiaReply.Message);
        Assert.Equal(exactText, inputBackend.LastValueSet);
        Assert.Equal("uia_value_pattern", uiaReply.Data!.Value.GetProperty("method").GetString());

        var newlineReply = await capability.TypeTextAsync(new RemoteCommand { Id = "t-nl", Command = "type_text", Text = "hello\nworld" }, CancellationToken.None);
        Assert.False(newlineReply.Ok);
        Assert.Equal("invalid_text", newlineReply.ErrorCode);

        inputBackend.Target = new FocusedTargetSnapshot(notepad, true, true, true, "ControlType.Edit", "Secret", "", "", false, false, "", true, []);
        var pwReply = await capability.TypeTextAsync(new RemoteCommand { Id = "t-pw", Command = "type_text", Text = "abc" }, CancellationToken.None);
        Assert.False(pwReply.Ok);
        Assert.Equal("sensitive_field_blocked", pwReply.ErrorCode);

        var terminal = MakeWindow(0x501, 5001, "WindowsTerminal", "PowerShell", "CASCADIA_HOSTING_WINDOW_CLASS");
        inputBackend.Target = new FocusedTargetSnapshot(terminal, true, true, false, "ControlType.Edit", "", "", "", false, false, "", true, []);
        var termReply = await capability.TypeTextAsync(new RemoteCommand { Id = "t-term", Command = "type_text", Text = "dir" }, CancellationToken.None);
        Assert.False(termReply.Ok);
        Assert.Equal("sensitive_context_blocked", termReply.ErrorCode);

        var selfWin = MakeWindow(0x601, (uint)Environment.ProcessId, "ExperienceAI", "ExperienceAI");
        inputBackend.Target = new FocusedTargetSnapshot(selfWin, true, true, false, "ControlType.Edit", "", "", "", false, false, "", true, []);
        var selfReply = await capability.TypeTextAsync(new RemoteCommand { Id = "t-self", Command = "type_text", Text = "hi" }, CancellationToken.None);
        Assert.False(selfReply.Ok);
        Assert.Equal("self_target_blocked", selfReply.ErrorCode);

        inputBackend.Target = new FocusedTargetSnapshot(notepad, true, true, false, "ControlType.Button", "Submit", "", "", false, false, "", false, []);
        var btnReply = await capability.TypeTextAsync(new RemoteCommand { Id = "t-btn", Command = "type_text", Text = "hi" }, CancellationToken.None);
        Assert.False(btnReply.Ok);
        Assert.Equal("non_editable_target", btnReply.ErrorCode);

        // Calculator accepts keyboard math input even when focused control is Text/Button/Group.
        var calcFrame = new WindowIdentity(0x910, 9100, "ApplicationFrameHost", "ApplicationFrameWindow", "");
        var calcContent = new WindowIdentity(0x911, 9101, "CalculatorApp", "Windows.UI.Core.CoreWindow",
            "Microsoft.WindowsCalculator_8wekyb3d8bbwe");
        var calcWindow = new DesktopWindow("Calculator", calcFrame, calcContent);
        winBackend = new FakeWindowBackend([notepad, calcWindow], new WindowBounds(0, 0, 1920, 1080))
        {
            ForegroundHandle = calcWindow.Root.Handle
        };
        capability = new NativeTextInputCapability(new NativeWindowManager(winBackend), inputBackend);
        inputBackend.Target = new FocusedTargetSnapshot(calcWindow, true, true, false, "ControlType.Text", "Display is 0", "", "", false, false, "", false, []);
        var calcReply = await capability.TypeTextAsync(new RemoteCommand { Id = "t-calc", Command = "type_text", Text = "12+34" }, CancellationToken.None);
        Assert.True(calcReply.Ok, calcReply.Message);

        // Modern web/Electron keyboard-focusable Pane/Custom surface is allowed when not read-only.
        var chrome = MakeWindow(0x920, 9200, "chrome", "Docs - Google Chrome");
        winBackend = new FakeWindowBackend([chrome, notepad], new WindowBounds(0, 0, 1920, 1080))
        {
            ForegroundHandle = chrome.Root.Handle
        };
        capability = new NativeTextInputCapability(new NativeWindowManager(winBackend), inputBackend);
        inputBackend.Target = new FocusedTargetSnapshot(chrome, true, true, false, "ControlType.Pane", "Canvas", "", "", false, false, "", false, []);
        var paneReply = await capability.TypeTextAsync(new RemoteCommand { Id = "t-pane", Command = "type_text", Text = "hello" }, CancellationToken.None);
        Assert.True(paneReply.Ok, paneReply.Message);

        // Non-editable chrome retries once by auto-focusing an editable child control.
        inputBackend.Target = new FocusedTargetSnapshot(notepad, true, true, false, "ControlType.Button", "Menu", "", "", false, false, "", false, []);
        inputBackend.AfterAutoFocusTarget = new FocusedTargetSnapshot(notepad, true, true, false, "ControlType.Edit", "Editor", "", "", true, false, "", false, []);
        var autoFocusReply = await capability.TypeTextAsync(new RemoteCommand { Id = "t-autofocus", Command = "type_text", Text = "auto!" }, CancellationToken.None);
        Assert.True(autoFocusReply.Ok, autoFocusReply.Message);
        Assert.True(inputBackend.AutoFocusChildCalls >= 1);
    }

    [Fact]
    public async Task WindowManagerEscalatesToTryForceForegroundWhenStandardFocusFails()
    {
        var notepad = MakeWindow(0xA01, 10001, "Notepad", "draft.txt - Notepad");
        var backend = new FakeWindowBackend([notepad], new WindowBounds(0, 0, 1920, 1080))
        {
            AllowForegroundChanges = false,
            AllowForceForegroundChanges = true
        };
        var manager = new NativeWindowManager(backend);

        var result = await manager.ActivateAndVerifyAsync(notepad, TimeSpan.FromMilliseconds(200), CancellationToken.None);
        Assert.True(result.Focused);
        Assert.Equal(1, backend.ForceForegroundCalls);
    }

    [Fact]
    public async Task TextInputStopsImmediatelyWhenFocusChangesMidTyping()
    {
        var notepad = MakeWindow(0x701, 7001, "Notepad", "draft.txt - Notepad");
        var winBackend = new FakeWindowBackend([notepad], new WindowBounds(0, 0, 1920, 1080))
        {
            ForegroundHandle = notepad.Root.Handle
        };
        var inputBackend = new FakeFocusedInputBackend
        {
            Target = new FocusedTargetSnapshot(notepad, true, true, false, "ControlType.Document", "Body", "", "", false, false, "", true, []),
            ChangeFocusAfterChunks = 1
        };
        var capability = new NativeTextInputCapability(new NativeWindowManager(winBackend), inputBackend);

        var longText = new string('A', 40);
        var reply = await capability.TypeTextAsync(new RemoteCommand { Id = "t-shift", Command = "type_text", Text = longText }, CancellationToken.None);
        Assert.False(reply.Ok);
        Assert.Equal("focus_changed", reply.ErrorCode);
        Assert.True(inputBackend.TypedText.Length < longText.Length);
    }

    [Fact]
    public async Task KeyboardShortcutsAndBrowserActionsRespectAllowlistAndTargetWindow()
    {
        var chrome = MakeWindow(0x801, 8001, "chrome", "Home - Google Chrome");
        var winBackend = new FakeWindowBackend([chrome], new WindowBounds(0, 0, 1920, 1080))
        {
            ForegroundHandle = chrome.Root.Handle
        };
        var inputBackend = new FakeFocusedInputBackend
        {
            Target = new FocusedTargetSnapshot(chrome, true, true, false, "ControlType.Document", "Page", "", "", false, false, "", false, [])
        };
        var capability = new NativeTextInputCapability(new NativeWindowManager(winBackend), inputBackend);

        var badShortcut = await capability.ExecuteShortcutAsync(new RemoteCommand { Id = "k-bad", Command = "keyboard_shortcut", Shortcut = "alt_f4" }, CancellationToken.None);
        Assert.False(badShortcut.Ok);
        Assert.Equal("invalid_shortcut", badShortcut.ErrorCode);

        var copyReply = await capability.ExecuteShortcutAsync(new RemoteCommand { Id = "k-copy", Command = "keyboard_shortcut", Shortcut = "copy" }, CancellationToken.None);
        Assert.True(copyReply.Ok, copyReply.Message);
        Assert.NotEmpty(inputBackend.SentShortcuts);

        var tabReply = await capability.ExecuteBrowserActionAsync(new RemoteCommand { Id = "b-tab", Command = "browser_action", Operation = "new_tab" }, CancellationToken.None);
        Assert.True(tabReply.Ok, tabReply.Message);

        var terminal = MakeWindow(0x802, 8002, "powershell", "Windows PowerShell");
        inputBackend.Target = new FocusedTargetSnapshot(terminal, true, true, false, "ControlType.Document", "", "", "", false, false, "", false, []);
        var termShortcut = await capability.ExecuteShortcutAsync(new RemoteCommand { Id = "k-term", Command = "keyboard_shortcut", Shortcut = "paste" }, CancellationToken.None);
        Assert.False(termShortcut.Ok);
        Assert.Equal("sensitive_context_blocked", termShortcut.ErrorCode);
    }

    [Fact]
    public async Task DocumentActionsSupportListReadAppendReplaceAndRejectTraversal()
    {
        var root = Directory.CreateTempSubdirectory("ExperienceAI-v3-docs-");
        try
        {
            var docs = Path.Combine(root.FullName, "docs");
            Directory.CreateDirectory(docs);
            var settings = new NativeSettingsStore(root.FullName);
            settings.Save(new NativeSettingsSnapshot { DocumentFolder = docs });
            var capability = new NativeDocumentCapability(settings);
            var manager = new NativeWindowManager(new FakeWindowBackend([], new WindowBounds(0, 0, 1920, 1080)));
            var input = new NativeTextInputCapability(manager, new FakeFocusedInputBackend());

            Assert.True(capability.Create(new RemoteCommand
            {
                Id = "d-create", Title = "Log", Content = "Line 1", Format = "txt", Folder = "configured"
            }).Ok);
            Assert.True(capability.Create(new RemoteCommand
            {
                Id = "d-create-docx", Title = "Report", Content = "Alpha", Format = "docx", Folder = "configured"
            }).Ok);

            var listed = await capability.ExecuteActionAsync(new RemoteCommand { Id = "d-list", Operation = "list", Folder = "configured" }, manager, input, CancellationToken.None);
            Assert.True(listed.Ok);
            Assert.Equal(2, listed.Data!.Value.GetArrayLength());

            var appended = await capability.ExecuteActionAsync(new RemoteCommand { Id = "d-app", Operation = "append", Title = "Log", Content = "Line 2", Format = "txt", Folder = "configured" }, manager, input, CancellationToken.None);
            Assert.True(appended.Ok, appended.Message);

            var readTxt = await capability.ExecuteActionAsync(new RemoteCommand { Id = "d-read", Operation = "read", Title = "Log", Format = "txt", Folder = "configured" }, manager, input, CancellationToken.None);
            Assert.True(readTxt.Ok);
            Assert.Equal("Line 1\nLine 2", readTxt.Data!.Value.GetProperty("content").GetString());

            var replacedDocx = await capability.ExecuteActionAsync(new RemoteCommand { Id = "d-rep", Operation = "replace", Title = "Report", Content = "Beta\nGamma", Format = "docx", Folder = "configured" }, manager, input, CancellationToken.None);
            Assert.True(replacedDocx.Ok, replacedDocx.Message);

            var readDocx = await capability.ExecuteActionAsync(new RemoteCommand { Id = "d-read-docx", Operation = "read", Title = "Report", Format = "docx", Folder = "configured" }, manager, input, CancellationToken.None);
            Assert.True(readDocx.Ok);
            Assert.Equal("Beta\nGamma", readDocx.Data!.Value.GetProperty("content").GetString());

            var traversal = await capability.ExecuteActionAsync(new RemoteCommand { Id = "d-trav", Operation = "read", Title = "../secret", Format = "txt", Folder = "configured" }, manager, input, CancellationToken.None);
            Assert.False(traversal.Ok);
            Assert.Equal("invalid_document_title", traversal.ErrorCode);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public async Task SystemStatusIncludesStorageAndBatteryFields()
    {
        var reply = await new NativeSystemCapabilities((_, _) => Task.FromResult(false))
            .GetStatusAsync(new RemoteCommand { Id = "sys-1", Command = "get_status" }, CancellationToken.None);

        Assert.True(reply.Ok, reply.Message);
        var data = reply.Data!.Value;
        Assert.True(data.TryGetProperty("memory_used_percent", out _));
        Assert.True(data.TryGetProperty("memory_total_bytes", out var memTotal));
        Assert.True(memTotal.GetUInt64() > 0);
        Assert.True(data.TryGetProperty("memory_used_display", out var memUsed));
        Assert.True(data.TryGetProperty("memory_total_display", out var memTotalDisplay));
        Assert.Matches("(MB|GB)$", memUsed.GetString()!);
        Assert.Matches("(MB|GB)$", memTotalDisplay.GetString()!);
        Assert.Contains("CPU", reply.Message);
        Assert.Contains("RAM", reply.Message);
        Assert.True(data.TryGetProperty("battery_status", out _));
        Assert.True(data.TryGetProperty("drives", out var drives));
        Assert.Equal(JsonValueKind.Array, drives.ValueKind);

        Assert.Equal("512 KB", NativeSystemCapabilities.FormatBytes(512UL * 1024));
        Assert.Equal("256 MB", NativeSystemCapabilities.FormatBytes(256UL * 1024 * 1024));
        Assert.Equal("16 GB", NativeSystemCapabilities.FormatBytes(16UL * 1024 * 1024 * 1024));
        Assert.Equal("7.5 GB", NativeSystemCapabilities.FormatBytes((ulong)(7.5 * 1024 * 1024 * 1024)));
    }

    [Fact]
    public async Task SpotifyPlayOpensSearchAndInvokesPlaybackBackend()
    {
        var root = Directory.CreateTempSubdirectory("ExperienceAI-v3-spotify-");
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            var catalog = new NativeApplicationCatalog(settings);
            var starter = new RecordingProcessStarter();
            var playback = new FakeSpotifyPlaybackBackend { SearchStarted = true, ResumeStarted = true };
            var capability = new NativeApplicationCapability(
                catalog, settings, starter, (_, _) => Task.FromResult(false),
                new NativeWindowManager(new FakeWindowBackend([], new WindowBounds(0, 0, 1920, 1080))),
                playback);

            var reply = await capability.SpotifyPlayAsync(new RemoteCommand
            {
                Id = "sp-1", Command = "spotify_play", Query = "blinding lights"
            }, CancellationToken.None);

            Assert.True(reply.Ok, reply.Message);
            Assert.Equal("spotify:search:blinding%20lights", starter.LastFileName);
            Assert.True(starter.LastUseShellExecute);
            Assert.Equal("blinding lights", playback.LastQuery);
            Assert.True(reply.Data!.Value.GetProperty("playing").GetBoolean());

            var failingCap = new NativeApplicationCapability(
                catalog, settings, new FailingWin32Starter(), (_, _) => Task.FromResult(false),
                new NativeWindowManager(new FakeWindowBackend([], new WindowBounds(0, 0, 1920, 1080))),
                playback);
            var unavailable = await failingCap.SpotifyPlayAsync(new RemoteCommand
            {
                Id = "sp-fail", Command = "spotify_play", Query = "starboy"
            }, CancellationToken.None);
            Assert.False(unavailable.Ok);
            Assert.Equal("spotify_unavailable", unavailable.ErrorCode);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public async Task DynamicAppDiscoveryResolvesStartMenuShortcutBlocksShellAndReportsMissingApps()
    {
        var root = Directory.CreateTempSubdirectory("ExperienceAI-v3-apps-");
        try
        {
            var startMenu = Path.Combine(root.FullName, "StartMenu");
            Directory.CreateDirectory(startMenu);
            var obsidianShortcut = Path.Combine(startMenu, "Obsidian.lnk");
            File.WriteAllText(obsidianShortcut, "stub");

            var settings = new NativeSettingsStore(root.FullName);
            var catalog = new NativeApplicationCatalog(settings, [startMenu]);
            var resolved = catalog.ResolveInstalledByName("obsidian");
            Assert.NotNull(resolved);
            Assert.Equal(obsidianShortcut, resolved!.ExecutablePath);
            Assert.True(resolved.LaunchViaShell);

            Assert.Null(catalog.ResolveInstalledByName("powershell"));
            Assert.Null(catalog.ResolveInstalledByName("cmd"));

            var starter = new RecordingProcessStarter();
            var capability = new NativeApplicationCapability(
                catalog, settings, starter, (_, _) => Task.FromResult(false),
                new NativeWindowManager(new FakeWindowBackend([], new WindowBounds(0, 0, 1920, 1080))));

            var launched = await capability.LaunchAsync(new RemoteCommand
            {
                Id = "app-obs", Command = "launch_application", App = "obsidian"
            }, CancellationToken.None);
            Assert.True(launched.Ok, launched.Message);
            Assert.Equal(obsidianShortcut, starter.LastFileName);
            Assert.True(starter.LastUseShellExecute);

            var missing = await capability.LaunchAsync(new RemoteCommand
            {
                Id = "app-missing", Command = "launch_application", App = "NonExistentAppXYZ123"
            }, CancellationToken.None);
            Assert.False(missing.Ok);
            Assert.Equal("application_unavailable", missing.ErrorCode);
            Assert.Contains("not installed", missing.Message, StringComparison.OrdinalIgnoreCase);

            var blocked = await capability.LaunchAsync(new RemoteCommand
            {
                Id = "app-blocked", Command = "launch_application", App = "powershell"
            }, CancellationToken.None);
            Assert.False(blocked.Ok);
            Assert.Equal("invalid_application", blocked.ErrorCode);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public void ActivityFormatterShowsDetailedErrorsSupportsExpandAndProtectsTypedText()
    {
        var brightnessCmd = new RemoteCommand { Id = "b-1", Command = "display_action", Operation = "set_brightness", Value = 60 };
        var brightnessReply = new CommandReply("b-1", false, "Monitor does not support DDC/CI brightness control.",
            ErrorCode: "unsupported_hardware", ExecutionMs: 14);
        var failed = ActivityEntryFormatter.FormatCommandActivity(brightnessCmd, brightnessReply);

        Assert.Equal("FAILED", failed.StatusLabel);
        Assert.False(failed.Passed);
        Assert.Contains("Display brightness", failed.Title);
        Assert.Contains("Reason: Monitor does not support DDC/CI brightness control.", failed.Details);
        Assert.Contains("Error: unsupported_hardware", failed.Details);
        Assert.Contains("14 ms", failed.Details);
        Assert.Contains("FAILED", failed.LogLine);
        Assert.Contains("Monitor does not support DDC/CI brightness control.", failed.LogLine);
        Assert.Contains("unsupported_hardware", failed.LogLine);
        Assert.DoesNotContain("rejected", failed.LogLine, StringComparison.OrdinalIgnoreCase);

        var passCmd = new RemoteCommand { Id = "s-1", Command = "get_status" };
        var passReply = new CommandReply("s-1", true, "CPU 12%, RAM 8 GB / 16 GB (50%).", ExecutionMs: 155);
        var passed = ActivityEntryFormatter.FormatCommandActivity(passCmd, passReply);
        Assert.Equal("PASS", passed.StatusLabel);
        Assert.True(passed.Passed);
        Assert.Contains("Result: CPU 12%, RAM 8 GB / 16 GB (50%).", passed.Details);
        Assert.Contains("155 ms", passed.Details);

        const string secretText = "super-private-message-123";
        var typeCmd = new RemoteCommand { Id = "t-1", Command = "type_text", Text = secretText, App = "notepad" };
        var typeReply = new CommandReply("t-1", true, "Typed 25 characters.", ExecutionMs: 9);
        var typed = ActivityEntryFormatter.FormatCommandActivity(typeCmd, typeReply);
        Assert.DoesNotContain(secretText, typed.Title);
        Assert.DoesNotContain(secretText, typed.Details);
        Assert.DoesNotContain(secretText, typed.LogLine);

        var entry = new ActivityEntry("17:40:00", failed.Title, failed.StatusLabel, failed.Passed, failed.Details);
        var changedProps = new List<string>();
        entry.PropertyChanged += (_, args) => changedProps.Add(args.PropertyName ?? string.Empty);
        Assert.Equal(System.Windows.Visibility.Collapsed, entry.DetailsVisibility);
        Assert.Equal("▸", entry.ChevronText);
        entry.IsExpanded = true;
        Assert.Equal(System.Windows.Visibility.Visible, entry.DetailsVisibility);
        Assert.Equal("▾", entry.ChevronText);
        Assert.Contains(nameof(ActivityEntry.IsExpanded), changedProps);
        Assert.Contains(nameof(ActivityEntry.DetailsVisibility), changedProps);
        Assert.Contains(nameof(ActivityEntry.ChevronText), changedProps);
    }

    [Fact]
    public async Task HybridBrightnessAssociatesWmiAndDdcCiAndVerifiesReadback()
    {
        var internalDisp = new DisplayHardwareInfo(0, @"\\.\DISPLAY1",
            NativeDisplayBrightnessController.NormalizeDisplayId(@"\\?\DISPLAY#IVOB429#5&2615a3d6&0&UID256#{e6f07b5f-ee97-4a90-b076-33f57bf4eaa7}"),
            "Internal Panel", true, 32, new DisplayBoundsInfo(0, 0, 1920, 1080), new DisplayBoundsInfo(0, 0, 1920, 1040));
        var externalDdc = new DisplayHardwareInfo(1, @"\\.\DISPLAY2",
            @"DISPLAY\DELA0FF\5&2615a3d6&0&UID257", "Dell External", false, 32,
            new DisplayBoundsInfo(1920, 0, 2560, 1440), new DisplayBoundsInfo(1920, 0, 2560, 1400));
        var externalUnsupported = new DisplayHardwareInfo(2, @"\\.\DISPLAY3",
            @"DISPLAY\UNK0001\5&2615a3d6&0&UID258", "Old TV", false, 32,
            new DisplayBoundsInfo(4480, 0, 1920, 1080), new DisplayBoundsInfo(4480, 0, 1920, 1040));

        Assert.Equal(@"DISPLAY\IVOB429\5&2615a3d6&0&UID256", internalDisp.DisplayId);
        Assert.Equal(@"DISPLAY\IVOB429\5&2615a3d6&0&UID256",
            NativeDisplayBrightnessController.NormalizeDisplayId(@"DISPLAY\IVOB429\5&2615a3d6&0&UID256_0"));

        var wmi = new FakeWmiBackend(@"DISPLAY\IVOB429\5&2615a3d6&0&UID256_0", 80, [0, 20, 40, 60, 80, 100]);
        var ddc = new FakeDdcCiBackend(new Dictionary<string, int> { [externalDdc.DisplayId] = 50 });
        var controller = new NativeDisplayBrightnessController(
            new FakeDisplayEnumerator([internalDisp, externalDdc, externalUnsupported]), wmi, ddc, verifyDelayMs: 0);
        var system = new NativeSystemCapabilities((_, _) => Task.FromResult(false), brightnessController: controller);

        var listed = system.ListDisplays(new RemoteCommand { Id = "d-list", Command = "display_action", Operation = "list" });
        Assert.True(listed.Ok, listed.Message);
        var arr = listed.Data!.Value;
        Assert.Equal("wmi", arr[0].GetProperty("backend").GetString());
        Assert.Equal(80, arr[0].GetProperty("current_brightness").GetInt32());
        Assert.Equal("ddc_ci", arr[1].GetProperty("backend").GetString());
        Assert.Equal(50, arr[1].GetProperty("current_brightness").GetInt32());
        Assert.Equal("unsupported", arr[2].GetProperty("backend").GetString());
        Assert.False(arr[2].GetProperty("supports_brightness").GetBoolean());

        // Internal laptop display routes strictly to WMI (never DDC/CI) and snaps to closest WMI level.
        var setWmi = await system.SetBrightnessAsync(new RemoteCommand
        {
            Id = "b-wmi", Command = "display_action", Operation = "set_brightness", DisplayIndex = 0, Value = 62
        }, CancellationToken.None);
        Assert.True(setWmi.Ok, setWmi.Message);
        Assert.Equal("wmi", setWmi.Data!.Value.GetProperty("backend").GetString());
        Assert.Equal(60, setWmi.Data!.Value.GetProperty("brightness").GetInt32());
        Assert.Equal(0, ddc.CallsFor(internalDisp.DisplayId));

        // Increase & decrease brightness (including clamping).
        var up = await system.AdjustBrightnessAsync(new RemoteCommand
        {
            Id = "b-up", Command = "display_action", Operation = "brightness_up", DisplayIndex = 0, Value = 20
        }, increase: true, CancellationToken.None);
        Assert.True(up.Ok, up.Message);
        Assert.Equal(80, up.Data!.Value.GetProperty("brightness").GetInt32());

        var down = await system.AdjustBrightnessAsync(new RemoteCommand
        {
            Id = "b-down", Command = "display_action", Operation = "brightness_down", DisplayIndex = 1, Value = 80
        }, increase: false, CancellationToken.None);
        Assert.True(down.Ok, down.Message);
        Assert.Equal("ddc_ci", down.Data!.Value.GetProperty("backend").GetString());
        Assert.Equal(0, down.Data!.Value.GetProperty("brightness").GetInt32());

        // Unsupported monitor returns actionable error.
        var bad = await system.SetBrightnessAsync(new RemoteCommand
        {
            Id = "b-bad", Command = "display_action", Operation = "set_brightness", DisplayIndex = 2, Value = 50
        }, CancellationToken.None);
        Assert.False(bad.Ok);
        Assert.Equal("unsupported_hardware", bad.ErrorCode);
        Assert.Contains("DDC/CI", bad.Message);

        // Verification failure when hardware ignores write.
        wmi.IgnoreWrites = true;
        var unverified = await system.SetBrightnessAsync(new RemoteCommand
        {
            Id = "b-verify", Command = "display_action", Operation = "set_brightness", DisplayIndex = 0, Value = 20
        }, CancellationToken.None);
        Assert.False(unverified.Ok);
        Assert.Equal("brightness_verification_failed", unverified.ErrorCode);
    }

    [Fact]
    public void LiveWmiBrightnessReadWorksOnInternalDisplay()
    {
        var controller = new NativeDisplayBrightnessController();
        var displays = controller.ListDisplays();
        Assert.NotEmpty(displays);
        var wmiDisplay = displays.FirstOrDefault(d => d.Backend == "wmi");
        if (wmiDisplay is not null)
        {
            var reading = controller.GetBrightness(wmiDisplay.Hardware.Index);
            Assert.True(reading.Success, reading.Message);
            Assert.Equal("wmi", reading.Backend);
            Assert.InRange(reading.Brightness!.Value, 0, 100);
        }
    }

    private sealed class FakeDisplayEnumerator(IReadOnlyList<DisplayHardwareInfo> displays) : IDisplayEnumerator
    {
        public IReadOnlyList<DisplayHardwareInfo> EnumerateDisplays() => displays;
    }

    private sealed class FakeWmiBackend(string instanceName, int current, byte[] levels) : IWmiBrightnessBackend
    {
        public bool IgnoreWrites { get; set; }
        public IReadOnlyList<WmiMonitorInfo> ListActiveMonitors() => [new WmiMonitorInfo(instanceName, current, levels)];
        public NativeBrightnessResult GetBrightness(string name) =>
            string.Equals(name, instanceName, StringComparison.OrdinalIgnoreCase)
                ? new NativeBrightnessResult(true, Brightness: current, Backend: "wmi", DisplayId: instanceName)
                : new NativeBrightnessResult(false, "unsupported_hardware", "Missing", Backend: "wmi");
        public NativeBrightnessResult SetBrightness(string name, int percent, byte[]? lvls)
        {
            var snapped = NativeDisplayBrightnessController.SnapToWmiLevel(percent, lvls);
            if (!IgnoreWrites) current = snapped;
            return new NativeBrightnessResult(true, Brightness: snapped, Backend: "wmi", DisplayId: instanceName);
        }
    }

    private sealed class FakeDdcCiBackend(Dictionary<string, int> supported) : IDdcCiBrightnessBackend
    {
        private readonly Dictionary<string, int> _calls = new(StringComparer.OrdinalIgnoreCase);
        public int CallsFor(string displayId) => _calls.GetValueOrDefault(displayId);

        public NativeBrightnessResult GetBrightness(DisplayHardwareInfo display)
        {
            _calls[display.DisplayId] = _calls.GetValueOrDefault(display.DisplayId) + 1;
            return supported.TryGetValue(display.DisplayId, out var val)
                ? new NativeBrightnessResult(true, Brightness: val, Backend: "ddc_ci", DisplayId: display.DisplayId)
                : new NativeBrightnessResult(false, "unsupported_hardware",
                    "Monitor does not support DDC/CI brightness control (or DDC/CI is disabled in monitor settings).",
                    Backend: "ddc_ci", DisplayId: display.DisplayId);
        }

        public NativeBrightnessResult SetBrightness(DisplayHardwareInfo display, int percent)
        {
            _calls[display.DisplayId] = _calls.GetValueOrDefault(display.DisplayId) + 1;
            if (!supported.ContainsKey(display.DisplayId))
                return new NativeBrightnessResult(false, "unsupported_hardware",
                    "Monitor does not support DDC/CI brightness control (or DDC/CI is disabled in monitor settings).",
                    Backend: "ddc_ci", DisplayId: display.DisplayId);
            supported[display.DisplayId] = Math.Clamp(percent, 0, 100);
            return new NativeBrightnessResult(true, Brightness: supported[display.DisplayId], Backend: "ddc_ci", DisplayId: display.DisplayId);
        }
    }

    private sealed class RecordingProcessStarter : IProcessStarter
    {
        public string? LastFileName { get; private set; }
        public bool LastUseShellExecute { get; private set; }

        public System.Diagnostics.Process? Start(System.Diagnostics.ProcessStartInfo startInfo)
        {
            LastFileName = startInfo.FileName;
            LastUseShellExecute = startInfo.UseShellExecute;
            return null;
        }
    }

    private sealed class FailingWin32Starter : IProcessStarter
    {
        public System.Diagnostics.Process? Start(System.Diagnostics.ProcessStartInfo startInfo) =>
            throw new System.ComponentModel.Win32Exception("URI not registered");
    }

    private sealed class FakeSpotifyPlaybackBackend : ISpotifyPlaybackBackend
    {
        public bool SearchStarted { get; set; }
        public bool ResumeStarted { get; set; }
        public string? LastQuery { get; private set; }

        public Task<bool> TryStartSearchPlaybackAsync(nint spotifyHwnd, string query, CancellationToken cancellationToken)
        {
            LastQuery = query;
            return Task.FromResult(SearchStarted);
        }

        public Task<bool> TryResumeSpotifyAsync(CancellationToken cancellationToken) =>
            Task.FromResult(ResumeStarted);
    }

    [Fact]
    public async Task RoutinesValidateAndStopOnFailureAndDispatcherReportsTelemetry()
    {
        var root = Directory.CreateTempSubdirectory("ExperienceAI-v3-routines-");
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            Assert.Throws<InvalidDataException>(() => settings.Save(new NativeSettingsSnapshot
            {
                Routines = new Dictionary<string, List<NativeRoutineStep>>
                {
                    ["bad"] = [new NativeRoutineStep { Command = "power_action", Operation = "shutdown" }]
                }
            }));

            settings.Save(new NativeSettingsSnapshot
            {
                Routines = new Dictionary<string, List<NativeRoutineStep>>
                {
                    ["mixed"] =
                    [
                        new NativeRoutineStep { Command = "window_action", Operation = "list" },
                        new NativeRoutineStep { Command = "window_action", Operation = "focus", App = "obs" }
                    ]
                }
            });

            var statuses = new List<NativeActionStatus>();
            var winBackend = new FakeWindowBackend([MakeWindow(0x901, 9001, "Notepad", "One")], new WindowBounds(0, 0, 1920, 1080));
            var dispatcher = new RestrictedCommandDispatcher(null, (_, _) => Task.FromResult(false), _ => { }, settings, null, winBackend, new FakeFocusedInputBackend());
            dispatcher.NativeActionChanged += statuses.Add;

            var listReply = await dispatcher.DispatchAsync(new RemoteCommand { Id = "r-list", Command = "list_routines" }, CancellationToken.None);
            Assert.True(listReply.Ok, listReply.Message);
            Assert.NotNull(listReply.ExecutionMs);
            Assert.Equal(1, listReply.Data!.Value.GetArrayLength());

            var runReply = await dispatcher.DispatchAsync(new RemoteCommand { Id = "r-run", Command = "run_routine", Target = "mixed" }, CancellationToken.None);
            Assert.False(runReply.Ok);
            Assert.Equal(2, runReply.Data!.Value.GetProperty("failed_step").GetInt32());
            Assert.NotNull(runReply.ExecutionMs);
            Assert.Contains(statuses, s => s.Active && s.Target == "mixed");
            Assert.Contains(statuses, s => !s.Active);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public async Task ScreenshotFullscreenAndAppWiseSavePngAndCopyClipboard()
    {
        var root = Directory.CreateTempSubdirectory("experienceai-shot-");
        try
        {
            var customFolder = Path.Combine(root.FullName, "Shots");
            var settings = new NativeSettingsStore(root.FullName);
            settings.Save(new NativeSettingsSnapshot { ScreenshotFolder = customFolder });

            // Missing ScreenshotFolder in legacy JSON falls back to DefaultScreenshotFolder.
            var legacyDir = Path.Combine(root.FullName, "legacy");
            Directory.CreateDirectory(legacyDir);
            File.WriteAllText(Path.Combine(legacyDir, "native-settings.json"), "{\"documentFolder\":\"" +
                root.FullName.Replace("\\", "\\\\") + "\"}");
            var legacySettings = new NativeSettingsStore(legacyDir);
            Assert.Equal(NativeSettingsStore.DefaultScreenshotFolder, legacySettings.Current.ScreenshotFolder);

            var chrome = MakeWindow(0x401, 4001, "chrome", "ExperienceAI - Google Chrome");
            var winBackend = new FakeWindowBackend([chrome], new WindowBounds(0, 0, 1920, 1080));
            var shotBackend = new FakeScreenshotBackend();
            var dispatcher = new RestrictedCommandDispatcher(
                null, (_, _) => Task.FromResult(false), _ => { }, settings, null, winBackend, new FakeFocusedInputBackend(), null, shotBackend);

            var full1 = await dispatcher.DispatchAsync(new RemoteCommand { Id = "s-1", Command = "take_screenshot" }, CancellationToken.None);
            Assert.True(full1.Ok, full1.Message);
            var file1 = full1.Data!.Value.GetProperty("file_path").GetString()!;
            Assert.True(File.Exists(file1));
            Assert.Equal(customFolder, Path.GetDirectoryName(file1));
            Assert.True(full1.Data!.Value.GetProperty("copied_to_clipboard").GetBoolean());
            Assert.Equal(1, shotBackend.ClipboardCopies);

            // Second rapid capture must never overwrite the first file.
            var full2 = await dispatcher.DispatchAsync(new RemoteCommand { Id = "s-2", Command = "take_screenshot" }, CancellationToken.None);
            Assert.True(full2.Ok, full2.Message);
            var file2 = full2.Data!.Value.GetProperty("file_path").GetString()!;
            Assert.NotEqual(file1, file2);
            Assert.True(File.Exists(file2));

            // App-wise capture activates Chrome and captures its window bounds.
            var appReply = await dispatcher.DispatchAsync(new RemoteCommand { Id = "s-3", Command = "take_screenshot", App = "chrome" }, CancellationToken.None);
            Assert.True(appReply.Ok, appReply.Message);
            Assert.Equal("window", appReply.Data!.Value.GetProperty("mode").GetString());
            Assert.Equal(chrome.Root.Handle, shotBackend.LastCapturedHwnd);
            Assert.Equal(800, appReply.Data!.Value.GetProperty("width").GetInt32());
            Assert.Equal(600, appReply.Data!.Value.GetProperty("height").GetInt32());

            // Missing app returns window_unavailable.
            var missing = await dispatcher.DispatchAsync(new RemoteCommand { Id = "s-4", Command = "take_screenshot", App = "obsidian" }, CancellationToken.None);
            Assert.False(missing.Ok);
            Assert.Equal("window_unavailable", missing.ErrorCode);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public async Task PowerOnlyRequiresApprovalForRestartAndShutdown()
    {
        var approvalPrompts = new List<string>();
        var executed = new List<string>();
        var system = new NativeSystemCapabilities(
            (prompt, _) =>
            {
                approvalPrompts.Add(prompt);
                return Task.FromResult(false);
            },
            executePowerAction: action =>
            {
                executed.Add(action);
                return true;
            });

        var lockReply = await system.PowerAsync(new RemoteCommand { Id = "p-1", Command = "power_action", Operation = "lock" }, CancellationToken.None);
        var sleepReply = await system.PowerAsync(new RemoteCommand { Id = "p-2", Command = "power_action", Operation = "sleep" }, CancellationToken.None);
        Assert.True(lockReply.Ok, lockReply.Message);
        Assert.True(sleepReply.Ok, sleepReply.Message);
        Assert.Empty(approvalPrompts);
        Assert.Equal(["lock", "sleep"], executed);

        var restartReply = await system.PowerAsync(new RemoteCommand { Id = "p-3", Command = "power_action", Operation = "restart" }, CancellationToken.None);
        var shutdownReply = await system.PowerAsync(new RemoteCommand { Id = "p-4", Command = "power_action", Operation = "shutdown" }, CancellationToken.None);
        Assert.False(restartReply.Ok);
        Assert.Equal("local_approval_denied", restartReply.ErrorCode);
        Assert.False(shutdownReply.Ok);
        Assert.Equal("local_approval_denied", shutdownReply.ErrorCode);
        Assert.Equal(2, approvalPrompts.Count);
        Assert.Equal(["lock", "sleep"], executed);
    }

    [Fact]
    public async Task DispatcherEmitsAnimationStatusForStatusAndMutatingButNotPing()
    {
        var root = Directory.CreateTempSubdirectory("experienceai-anim-");
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            var statuses = new List<NativeActionStatus>();
            var dispatcher = new RestrictedCommandDispatcher(null, (_, _) => Task.FromResult(false), _ => { }, settings);
            dispatcher.NativeActionChanged += statuses.Add;

            var ping = await dispatcher.DispatchAsync(new RemoteCommand { Id = "a-ping", Command = "ping" }, CancellationToken.None);
            Assert.True(ping.Ok);
            Assert.Empty(statuses);

            var status = await dispatcher.DispatchAsync(new RemoteCommand { Id = "a-status", Command = "get_status" }, CancellationToken.None);
            Assert.True(status.Ok, status.Message);
            Assert.Contains(statuses, s => s.Active && s.CommandId == "a-status");
            Assert.Contains(statuses, s => !s.Active);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public void SpotifyPlayScoringFiltersSidebarQueueBottomBarAndStaleTrack()
    {
        var window = new System.Windows.Rect(0, 0, 1400, 900);

        // Bottom player bar must be rejected even if the button name says Play.
        Assert.Equal(0, Win32SpotifyPlaybackBackend.ScorePlayCandidate(
            new SpotifyPlayCandidate("Play Starboy by The Weeknd", "", new System.Windows.Rect(680, 820, 40, 40), window),
            "starboy", null, allowUnmatchedFallback: true));

        // Left Library sidebar must be rejected.
        Assert.Equal(0, Win32SpotifyPlaybackBackend.ScorePlayCandidate(
            new SpotifyPlayCandidate("Play Starboy", "", new System.Windows.Rect(40, 300, 40, 40), window),
            "starboy", null, allowUnmatchedFallback: true));

        // Right Queue / Now Playing sidebar must be rejected.
        Assert.Equal(0, Win32SpotifyPlaybackBackend.ScorePlayCandidate(
            new SpotifyPlayCandidate("Play Starboy by The Weeknd", "", new System.Windows.Rect(1200, 300, 40, 40), window),
            "starboy", null, allowUnmatchedFallback: true));

        // Queue button must be rejected.
        Assert.Equal(0, Win32SpotifyPlaybackBackend.ScorePlayCandidate(
            new SpotifyPlayCandidate("Add to queue Starboy", "", new System.Windows.Rect(500, 300, 40, 40), window),
            "starboy", null, allowUnmatchedFallback: true));

        // Stale previous song must be rejected while searching for a new song.
        Assert.Equal(0, Win32SpotifyPlaybackBackend.ScorePlayCandidate(
            new SpotifyPlayCandidate("Play Blinding Lights by The Weeknd", "", new System.Windows.Rect(500, 300, 40, 40), window),
            "starboy", "Blinding Lights", allowUnmatchedFallback: true));

        // Matching center song row scores highest.
        var exactRowScore = Win32SpotifyPlaybackBackend.ScorePlayCandidate(
            new SpotifyPlayCandidate("Play Starboy by The Weeknd", "", new System.Windows.Rect(520, 320, 40, 40), window),
            "starboy", "Blinding Lights", allowUnmatchedFallback: false);
        var topResultScore = Win32SpotifyPlaybackBackend.ScorePlayCandidate(
            new SpotifyPlayCandidate("Play", "Starboy Song The Weeknd", new System.Windows.Rect(420, 260, 48, 48), window),
            "starboy", "Blinding Lights", allowUnmatchedFallback: false);
        Assert.True(exactRowScore > 0);
        Assert.True(topResultScore > 0);
        Assert.True(exactRowScore > topResultScore);

        // Unmatched song row is rejected early, allowed only after fallback window.
        var unmatched = new SpotifyPlayCandidate("Play Other Song by Artist", "", new System.Windows.Rect(520, 320, 40, 40), window);
        Assert.Equal(0, Win32SpotifyPlaybackBackend.ScorePlayCandidate(unmatched, "starboy", "Blinding Lights", allowUnmatchedFallback: false));
        Assert.True(Win32SpotifyPlaybackBackend.ScorePlayCandidate(unmatched, "starboy", "Blinding Lights", allowUnmatchedFallback: true) > 0);
    }

    [Fact]
    public void SpotifyTrackVerificationDetectsNewTrackAndRejectsStuckPreviousTrack()
    {
        var previous = new SpotifyTrackSnapshot("Blinding Lights", "The Weeknd", IsPlaying: true);
        var stillOld = new SpotifyTrackSnapshot("Blinding Lights", "The Weeknd", IsPlaying: true);
        var pausedNew = new SpotifyTrackSnapshot("Starboy", "The Weeknd", IsPlaying: false);
        var playingNew = new SpotifyTrackSnapshot("Starboy", "The Weeknd", IsPlaying: true);
        var playingDifferent = new SpotifyTrackSnapshot("Save Your Tears", "The Weeknd", IsPlaying: true);

        Assert.False(Win32SpotifyPlaybackBackend.DidTrackSwitchToQuery(previous, stillOld, "starboy"));
        Assert.False(Win32SpotifyPlaybackBackend.DidTrackSwitchToQuery(previous, pausedNew, "starboy"));
        Assert.True(Win32SpotifyPlaybackBackend.DidTrackSwitchToQuery(previous, playingNew, "starboy"));
        Assert.True(Win32SpotifyPlaybackBackend.DidTrackSwitchToQuery(previous, playingDifferent, "starboy"));
    }

    [Fact]
    public async Task BluetoothStatusToggleDeviceCheckAndDisconnectWorkNatively()
    {
        var btBackend = new FakeBluetoothBackend();
        var root = Directory.CreateTempSubdirectory("experienceai-bt-");
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            var dispatcher = new RestrictedCommandDispatcher(
                null, (_, _) => Task.FromResult(false), _ => { }, settings,
                null, null, null, null, null, null, btBackend);

            var status = await dispatcher.DispatchAsync(new RemoteCommand { Id = "bt-1", Command = "bluetooth_action", Operation = "status" }, CancellationToken.None);
            Assert.True(status.Ok, status.Message);
            Assert.Equal("on", status.Data!.Value.GetProperty("radio_state").GetString());
            Assert.Equal(1, status.Data!.Value.GetProperty("connected_count").GetInt32());
            Assert.Equal(1, status.Data!.Value.GetProperty("disconnected_count").GetInt32());
            Assert.Contains("AirPods Pro", status.Message);

            var checkConn = await dispatcher.DispatchAsync(new RemoteCommand { Id = "bt-2", Command = "bluetooth_action", Operation = "device_status", Target = "airpods" }, CancellationToken.None);
            Assert.True(checkConn.Ok, checkConn.Message);
            Assert.Contains("connected", checkConn.Message, StringComparison.OrdinalIgnoreCase);

            var missing = await dispatcher.DispatchAsync(new RemoteCommand { Id = "bt-3", Command = "bluetooth_action", Operation = "device_status", Target = "Unknown" }, CancellationToken.None);
            Assert.False(missing.Ok);
            Assert.Equal("bluetooth_device_not_found", missing.ErrorCode);

            var disc = await dispatcher.DispatchAsync(new RemoteCommand { Id = "bt-4", Command = "bluetooth_action", Operation = "disconnect", Target = "AirPods Pro" }, CancellationToken.None);
            Assert.True(disc.Ok, disc.Message);

            var off = await dispatcher.DispatchAsync(new RemoteCommand { Id = "bt-5", Command = "bluetooth_action", Operation = "disable" }, CancellationToken.None);
            Assert.True(off.Ok, off.Message);
            Assert.Equal("off", off.Data!.Value.GetProperty("radio_state").GetString());

            var statusOff = await dispatcher.DispatchAsync(new RemoteCommand { Id = "bt-6", Command = "bluetooth_action", Operation = "status" }, CancellationToken.None);
            Assert.True(statusOff.Ok);
            Assert.Contains("Bluetooth is off", statusOff.Message);
        }
        finally
        {
            root.Delete(true);
        }
    }

    [Fact]
    public async Task CalculatorEvaluatesExpressionAndVerifiesDisplayedResult()
    {
        Assert.True(NativeCalculatorCapability.IsValidExpression("245 * 18"));
        Assert.False(NativeCalculatorCapability.IsValidExpression("2 + 2; rm -rf /"));
        Assert.True(NativeCalculatorCapability.TryComputeExpected("245 * 18", out var expected));
        Assert.Equal(4410, expected);
        Assert.Equal("4,410", NativeCalculatorCapability.ParseCalculatorDisplay("Display is 4,410"));

        var manager = new NativeWindowManager(new FakeWindowBackend([], new WindowBounds(0, 0, 1920, 1080)));
        var okBackend = new FakeCalculatorBackend((expr) =>
            new CalculatorExecutionResult(true, "4,410", "4410", Message: $"{expr} = 4,410"));
        var cap = new NativeCalculatorCapability(manager, okBackend);

        var okReply = await cap.EvaluateAsync(new RemoteCommand { Id = "c-1", Command = "calculator_action", Query = "245 * 18" }, CancellationToken.None);
        Assert.True(okReply.Ok, okReply.Message);
        Assert.True(okReply.Data!.Value.GetProperty("verified").GetBoolean());
        Assert.Equal("4,410", okReply.Data!.Value.GetProperty("result").GetString());

        var badExpr = await cap.EvaluateAsync(new RemoteCommand { Id = "c-2", Command = "calculator_action", Query = "calc()" }, CancellationToken.None);
        Assert.False(badExpr.Ok);
        Assert.Equal("invalid_expression", badExpr.ErrorCode);

        var mismatchCap = new NativeCalculatorCapability(manager, new FakeCalculatorBackend((_) =>
            new CalculatorExecutionResult(false, "4,400", "4410", "calculator_result_mismatch", "Mismatch.")));
        var mismatchReply = await mismatchCap.EvaluateAsync(new RemoteCommand { Id = "c-3", Command = "calculator_action", Query = "245 * 18" }, CancellationToken.None);
        Assert.False(mismatchReply.Ok);
        Assert.Equal("calculator_result_mismatch", mismatchReply.ErrorCode);

        var readCap = new NativeCalculatorCapability(manager, new FakeCalculatorBackend(_ =>
            throw new Xunit.Sdk.XunitException("Calculator observation must not evaluate an expression.")));
        var observation = await readCap.ReadDisplayAsync(new RemoteCommand { Id = "c-read", Command = "calculator_read_display" }, CancellationToken.None);
        Assert.True(observation.Ok, observation.Message);
        Assert.Equal("123", observation.Data!.Value.GetProperty("displayed_result").GetString());
        Assert.True(observation.Data!.Value.GetProperty("observed").GetBoolean());
    }

    [Fact]
    public async Task BrowserDomAutomationSupportsNavigateProfileSelectAndBlocksCredentials()
    {
        var root = Directory.CreateTempSubdirectory("experienceai-bdom-");
        try
        {
            var settings = new NativeSettingsStore(root.FullName);
            var catalog = new NativeApplicationCatalog(settings);
            var manager = new NativeWindowManager(new FakeWindowBackend([], new WindowBounds(0, 0, 1920, 1080)));
            var apps = new NativeApplicationCapability(catalog, settings, new RecordingProcessStarter(), (_, _) => Task.FromResult(false), manager);
            var backend = new FakeBrowserAutomationBackend();
            var cap = new NativeBrowserAutomationCapability(manager, apps, backend);

            var nav = await cap.ExecuteAsync(new RemoteCommand { Id = "b-1", Command = "browser_dom_action", Operation = "navigate", Url = "https://www.netflix.com/" }, CancellationToken.None);
            Assert.True(nav.Ok, nav.Message);

            var prof = await cap.ExecuteAsync(new RemoteCommand { Id = "b-2", Command = "browser_dom_action", Operation = "select_profile", Target = "Ami" }, CancellationToken.None);
            Assert.True(prof.Ok, prof.Message);
            Assert.Equal("Home - Netflix", prof.Data!.Value.GetProperty("page_title").GetString());

            var blockedCred = await cap.ExecuteAsync(new RemoteCommand { Id = "b-3", Command = "browser_dom_action", Operation = "search", Query = "password reset" }, CancellationToken.None);
            Assert.False(blockedCred.Ok);
            Assert.Equal("sensitive_field_blocked", blockedCred.ErrorCode);

            var blockedUrl = await cap.ExecuteAsync(new RemoteCommand { Id = "b-4", Command = "browser_dom_action", Operation = "navigate", Url = "file:///C:/Windows/win.ini" }, CancellationToken.None);
            Assert.False(blockedUrl.Ok);
            Assert.Equal("invalid_url", blockedUrl.ErrorCode);
        }
        finally
        {
            root.Delete(true);
        }
    }

    private sealed class FakeCalculatorBackend(Func<string, CalculatorExecutionResult> handler) : ICalculatorBackend
    {
        public Task<CalculatorExecutionResult> EvaluateAsync(string expression, CancellationToken cancellationToken) =>
            Task.FromResult(handler(expression));
        public Task<CalculatorExecutionResult> ReadDisplayAsync(CancellationToken cancellationToken) =>
            Task.FromResult(new CalculatorExecutionResult(true, "123", null));
    }

    private sealed class FakeBrowserAutomationBackend : IBrowserAutomationBackend
    {
        public Task<BrowserDomResult> ExecuteAsync(RemoteCommand command, CancellationToken cancellationToken) =>
            Task.FromResult(command.Operation?.ToLowerInvariant() switch
            {
                "navigate" => new BrowserDomResult(true, "Navigated.", "Who's watching? - Netflix"),
                "select_profile" => new BrowserDomResult(true, $"Selected {command.Target}.", "Home - Netflix"),
                "find_elements" => new BrowserDomResult(true, "Listed.", "Who's watching?", Elements: [new("Ami", "ControlType.Button", "", true)]),
                _ => new BrowserDomResult(true, "Done.", "Netflix")
            });
    }

    private sealed class FakeBluetoothBackend : IBluetoothBackend
    {
        private string _radio = "on";
        private readonly List<BluetoothDeviceInfo> _devices =
        [
            new("AirPods Pro", "AA:BB:CC:DD:EE:01", true, true, true, "Headphones", "classic", DateTimeOffset.UtcNow),
            new("Keychron K2", "AA:BB:CC:DD:EE:02", false, true, true, "Keyboard", "ble", null)
        ];

        public Task<BluetoothStatusSnapshot> GetStatusAsync(CancellationToken cancellationToken) =>
            Task.FromResult(new BluetoothStatusSnapshot(_radio, _devices.ToArray()));

        public Task<BluetoothActionResult> SetRadioStateAsync(bool enable, CancellationToken cancellationToken)
        {
            _radio = enable ? "on" : "off";
            return Task.FromResult(new BluetoothActionResult(true, enable ? "Bluetooth turned on." : "Bluetooth turned off.", RadioState: _radio));
        }

        public Task<BluetoothActionResult> DisconnectDeviceAsync(string targetName, CancellationToken cancellationToken)
        {
            var idx = _devices.FindIndex(d => d.Name.Contains(targetName, StringComparison.OrdinalIgnoreCase));
            if (idx < 0)
                return Task.FromResult(new BluetoothActionResult(false, $"No paired Bluetooth device matched '{targetName}'.", "bluetooth_device_not_found"));
            var dev = _devices[idx];
            if (!dev.Connected)
                return Task.FromResult(new BluetoothActionResult(true, $"{dev.Name} is already disconnected."));
            _devices[idx] = dev with { Connected = false };
            return Task.FromResult(new BluetoothActionResult(true, $"Disconnected {dev.Name}."));
        }
    }

    private sealed class FakeScreenshotBackend : IScreenshotBackend
    {
        private static readonly byte[] FakePng = [137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 0];
        public nint LastCapturedHwnd { get; private set; }
        public int ClipboardCopies { get; private set; }

        public WindowBounds GetFullscreenBounds() => new(0, 0, 1920, 1080);

        public WindowBounds GetWindowCaptureBounds(nint hwnd)
        {
            LastCapturedHwnd = hwnd;
            return new WindowBounds(100, 100, 800, 600);
        }

        public byte[] CaptureRegionPng(WindowBounds bounds) => FakePng;

        public bool CopyPngToClipboard(byte[] pngBytes)
        {
            ClipboardCopies++;
            return true;
        }
    }

    private sealed class FakeWindowBackend(List<DesktopWindow> windows, WindowBounds workArea) : IWindowBackend
    {
        private readonly Dictionary<nint, WindowBounds> _bounds = windows.ToDictionary(w => w.Root.Handle, _ => new WindowBounds(100, 100, 800, 600));
        private readonly HashSet<nint> _minimized = [];
        private readonly HashSet<nint> _maximized = [];

        public nint ForegroundHandle { get; set; }
        public bool AllowForegroundChanges { get; set; } = true;
        public bool AllowForceForegroundChanges { get; set; }
        public int ForceForegroundCalls { get; private set; }
        public List<nint> ClosedHandles { get; } = [];

        public List<DesktopWindow> List() => windows.ToList();
        public DesktopWindow? Read(nint hwnd) => windows.FirstOrDefault(w => w.Root.Handle == hwnd);
        public nint RawForeground => ForegroundHandle;
        public bool IsForeground(DesktopWindow window) => ForegroundHandle == window.Root.Handle && !_minimized.Contains(window.Root.Handle);
        public bool IsMinimized(nint hwnd) => _minimized.Contains(hwnd);
        public bool IsMaximized(nint hwnd) => _maximized.Contains(hwnd);
        public WindowBounds GetBounds(nint hwnd) => _bounds.GetValueOrDefault(hwnd, new WindowBounds(0, 0, 800, 600));
        public WindowBounds GetWorkArea(nint hwnd) => workArea;
        public int GetMonitorIndex(nint hwnd) => 0;

        public bool ShowWindow(nint hwnd, int command)
        {
            if (command == 6) { _minimized.Add(hwnd); _maximized.Remove(hwnd); }
            else if (command == 3) { _maximized.Add(hwnd); _minimized.Remove(hwnd); }
            else if (command == 9) { _minimized.Remove(hwnd); _maximized.Remove(hwnd); }
            return true;
        }

        public bool AllowSetForegroundWindow(uint pid) => true;
        public bool BringWindowToTop(nint hwnd) => true;
        public bool SetForegroundWindow(nint hwnd)
        {
            if (AllowForegroundChanges)
                ForegroundHandle = hwnd;
            return AllowForegroundChanges;
        }

        public bool TryForceForeground(DesktopWindow window)
        {
            ForceForegroundCalls++;
            if (AllowForceForegroundChanges)
            {
                ForegroundHandle = window.Root.Handle;
                return true;
            }
            return false;
        }

        public bool SetWindowPos(nint hwnd, int x, int y, int width, int height)
        {
            _bounds[hwnd] = new WindowBounds(x, y, width, height);
            return true;
        }

        public bool PostClose(nint hwnd)
        {
            ClosedHandles.Add(hwnd);
            return true;
        }

        public IDisposable? SubscribeWindowEvents(Action onChanged) => null;
        public IDisposable? SubscribeFocusEvents(Action onChanged) => null;
    }

    private sealed class FakeFocusedInputBackend : IFocusedInputBackend
    {
        private int _chunksSent;
        public FocusedTargetSnapshot? Target { get; set; }
        public FocusedTargetSnapshot? AfterAutoFocusTarget { get; set; }
        public int AutoFocusChildCalls { get; private set; }
        public string? LastValueSet { get; private set; }
        public string TypedText { get; private set; } = string.Empty;
        public List<IReadOnlyList<ushort>> SentShortcuts { get; } = [];
        public int ChangeFocusAfterChunks { get; set; }

        public bool IsInputDesktopAccessible() => true;
        public nint GetForegroundHandle() => ChangeFocusAfterChunks > 0 && _chunksSent >= ChangeFocusAfterChunks
            ? 0xDEAD
            : Target?.Window.Root.Handle ?? 0;

        public FocusedTargetSnapshot? CaptureFocusedTarget() => Target;

        public bool TryFocusEditableChild(nint windowHandle)
        {
            AutoFocusChildCalls++;
            if (AfterAutoFocusTarget is null)
                return false;
            Target = AfterAutoFocusTarget;
            return true;
        }
        public bool SetElementValue(FocusedTargetSnapshot target, string text)
        {
            LastValueSet = text;
            return true;
        }

        public bool SendUnicodeChunk(string chunk, CancellationToken cancellationToken)
        {
            cancellationToken.ThrowIfCancellationRequested();
            _chunksSent++;
            TypedText += chunk;
            return true;
        }

        public bool SendShortcut(IReadOnlyList<ushort> virtualKeys, CancellationToken cancellationToken)
        {
            cancellationToken.ThrowIfCancellationRequested();
            SentShortcuts.Add(virtualKeys);
            return true;
        }
    }
}
