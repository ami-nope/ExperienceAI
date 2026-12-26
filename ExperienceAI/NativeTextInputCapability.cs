using System.Runtime.InteropServices;
using System.Text.Json;
using System.Windows.Automation;
using System.Windows.Input;

namespace ExperienceAI;

internal sealed record FocusedTargetSnapshot(
    DesktopWindow Window,
    bool IsEnabled,
    bool IsKeyboardFocusable,
    bool IsPassword,
    string ControlType,
    string Name,
    string AutomationId,
    string HelpText,
    bool SupportsValuePattern,
    bool IsReadOnly,
    string CurrentValue,
    bool SupportsTextPattern,
    IReadOnlyList<string> AncestorLabels);

internal sealed record TargetValidationResult(bool Allowed, string? ErrorCode = null, string? Message = null);

internal interface IFocusedInputBackend
{
    bool IsInputDesktopAccessible();
    nint GetForegroundHandle();
    FocusedTargetSnapshot? CaptureFocusedTarget();
    bool TryFocusEditableChild(nint windowHandle);
    bool SetElementValue(FocusedTargetSnapshot target, string text);
    Task<bool> TryPasteTextAsync(nint expectedHwnd, string text, CancellationToken cancellationToken) =>
        Task.FromResult(false);
    bool SendUnicodeChunk(string chunk, CancellationToken cancellationToken);
    bool SendShortcut(IReadOnlyList<ushort> virtualKeys, CancellationToken cancellationToken);
}

internal sealed class Win32FocusedInputBackend : IFocusedInputBackend
{
    private const uint InputKeyboard = 1;
    private const uint KeyEventFKeyUp = 0x0002;
    private const uint KeyEventFUnicode = 0x0004;
    private const uint CfUnicodeText = 13;
    private const uint GmemMoveable = 0x0002;
    private const ushort VkLControl = 0xA2;
    private const ushort VkV = 0x56;

    public bool IsInputDesktopAccessible() => DesktopWindows.IsInputDesktopAccessible();

    public nint GetForegroundHandle() => DesktopWindows.RawForeground;

    public FocusedTargetSnapshot? CaptureFocusedTarget()
    {
        var hwnd = DesktopWindows.RawForeground;
        var window = DesktopWindows.Read(hwnd);
        if (window is null)
            return null;

        try
        {
            var focused = AutomationElement.FocusedElement;
            if (focused is null)
                return null;

            var current = focused.Current;
            var supportsValue = focused.TryGetCurrentPattern(ValuePattern.Pattern, out var valueObj);
            var isReadOnly = false;
            var currentValue = string.Empty;
            if (supportsValue && valueObj is ValuePattern valuePattern)
            {
                isReadOnly = valuePattern.Current.IsReadOnly;
                currentValue = valuePattern.Current.Value ?? string.Empty;
            }
            var supportsText = focused.TryGetCurrentPattern(TextPattern.Pattern, out _);

            var ancestorLabels = new List<string>();
            var isPassword = current.IsPassword;
            var walk = TreeWalker.ControlViewWalker.GetParent(focused);
            for (var depth = 0; walk is not null && depth < 16; depth++)
            {
                if (walk.Current.IsPassword)
                    isPassword = true;
                if (!string.IsNullOrWhiteSpace(walk.Current.Name))
                    ancestorLabels.Add(walk.Current.Name);
                if (!string.IsNullOrWhiteSpace(walk.Current.AutomationId))
                    ancestorLabels.Add(walk.Current.AutomationId);
                walk = TreeWalker.ControlViewWalker.GetParent(walk);
            }

            return new FocusedTargetSnapshot(
                window,
                current.IsEnabled,
                current.IsKeyboardFocusable,
                isPassword,
                current.ControlType?.ProgrammaticName ?? string.Empty,
                current.Name ?? string.Empty,
                current.AutomationId ?? string.Empty,
                current.HelpText ?? string.Empty,
                supportsValue,
                isReadOnly,
                currentValue,
                supportsText,
                ancestorLabels);
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or InvalidOperationException or COMException or ExternalException)
        {
            return null;
        }
    }

    public bool TryFocusEditableChild(nint windowHandle)
    {
        if (windowHandle == 0)
            return false;
        try
        {
            var root = AutomationElement.FromHandle(windowHandle);
            var editableCondition = new AndCondition(
                new OrCondition(
                    new PropertyCondition(AutomationElement.ControlTypeProperty, ControlType.Edit),
                    new PropertyCondition(AutomationElement.ControlTypeProperty, ControlType.Document)),
                new PropertyCondition(AutomationElement.IsEnabledProperty, true),
                new PropertyCondition(AutomationElement.IsKeyboardFocusableProperty, true),
                new PropertyCondition(AutomationElement.IsPasswordProperty, false));
            var candidate = root.FindFirst(TreeScope.Descendants, editableCondition);
            if (candidate is null)
                return false;
            candidate.SetFocus();
            return true;
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or InvalidOperationException or COMException or ExternalException)
        {
            return false;
        }
    }

    public bool SetElementValue(FocusedTargetSnapshot target, string text)
    {
        try
        {
            var focused = AutomationElement.FocusedElement;
            if (focused is null || focused.Current.IsPassword)
                return false;
            if (!focused.TryGetCurrentPattern(ValuePattern.Pattern, out var patternObj) ||
                patternObj is not ValuePattern valuePattern ||
                valuePattern.Current.IsReadOnly)
                return false;
            valuePattern.SetValue(text);
            return true;
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or InvalidOperationException or COMException or ExternalException)
        {
            return false;
        }
    }

    public async Task<bool> TryPasteTextAsync(nint expectedHwnd, string text, CancellationToken cancellationToken)
    {
        cancellationToken.ThrowIfCancellationRequested();
        if (GetForegroundHandle() != expectedHwnd)
            return false;

        var clipText = text.Replace("\r\n", "\n").Replace("\r", "\n").Replace("\n", "\r\n");
        if (!await TryOpenClipboardWithRetryAsync(cancellationToken).ConfigureAwait(false))
            return false;

        bool wasEmpty;
        bool hadText;
        string? previousText = null;
        try
        {
            hadText = IsClipboardFormatAvailable(CfUnicodeText);
            var formatCount = CountClipboardFormats();
            wasEmpty = formatCount == 0;
            if (!hadText && formatCount > 0)
                return false;

            if (hadText)
                previousText = ReadClipboardUnicodeText();

            if (!WriteClipboardUnicodeText(clipText))
                return false;
        }
        finally
        {
            _ = CloseClipboard();
        }

        try
        {
            cancellationToken.ThrowIfCancellationRequested();
            if (GetForegroundHandle() != expectedHwnd)
                return false;

            if (!SendPasteShortcut(cancellationToken))
                return false;

            await Task.Delay(120, cancellationToken).ConfigureAwait(false);
            return true;
        }
        finally
        {
            RestoreClipboard(wasEmpty, hadText, previousText);
        }
    }

    public bool SendUnicodeChunk(string chunk, CancellationToken cancellationToken)
    {
        for (var i = 0; i < chunk.Length; i++)
        {
            cancellationToken.ThrowIfCancellationRequested();
            var ch = chunk[i];
            Input[] events;
            if (char.IsHighSurrogate(ch) && i + 1 < chunk.Length && char.IsLowSurrogate(chunk[i + 1]))
            {
                var low = chunk[i + 1];
                events =
                [
                    UnicodeEvent(ch, false),
                    UnicodeEvent(low, false),
                    UnicodeEvent(ch, true),
                    UnicodeEvent(low, true)
                ];
                i++;
            }
            else
            {
                events =
                [
                    UnicodeEvent(ch, false),
                    UnicodeEvent(ch, true)
                ];
            }

            if (SendInput((uint)events.Length, events, Marshal.SizeOf<Input>()) != events.Length)
                return false;

            if (i + 1 < chunk.Length)
                Thread.Sleep(4);
        }
        return true;
    }

    private static async Task<bool> TryOpenClipboardWithRetryAsync(CancellationToken cancellationToken)
    {
        for (var attempt = 0; attempt < 5; attempt++)
        {
            cancellationToken.ThrowIfCancellationRequested();
            if (OpenClipboard(0))
                return true;
            await Task.Delay(15, cancellationToken).ConfigureAwait(false);
        }
        return false;
    }

    private static string? ReadClipboardUnicodeText()
    {
        var handle = GetClipboardData(CfUnicodeText);
        if (handle == 0)
            return null;
        var ptr = GlobalLock(handle);
        if (ptr == 0)
            return null;
        try
        {
            return Marshal.PtrToStringUni(ptr);
        }
        finally
        {
            _ = GlobalUnlock(handle);
        }
    }

    private static bool WriteClipboardUnicodeText(string text)
    {
        if (!EmptyClipboard())
            return false;

        var chars = new char[text.Length + 1];
        text.CopyTo(0, chars, 0, text.Length);
        chars[text.Length] = '\0';

        var byteCount = (nuint)(chars.Length * sizeof(char));
        var hGlobal = GlobalAlloc(GmemMoveable, byteCount);
        if (hGlobal == 0)
            return false;

        var ptr = GlobalLock(hGlobal);
        if (ptr == 0)
        {
            _ = GlobalFree(hGlobal);
            return false;
        }
        try
        {
            Marshal.Copy(chars, 0, ptr, chars.Length);
        }
        finally
        {
            _ = GlobalUnlock(hGlobal);
        }

        if (SetClipboardData(CfUnicodeText, hGlobal) == 0)
        {
            _ = GlobalFree(hGlobal);
            return false;
        }
        return true;
    }

    private static void RestoreClipboard(bool wasEmpty, bool hadText, string? previousText)
    {
        if (!wasEmpty && !hadText)
            return;

        for (var attempt = 0; attempt < 5; attempt++)
        {
            if (OpenClipboard(0))
            {
                try
                {
                    if (hadText && previousText is not null)
                        _ = WriteClipboardUnicodeText(previousText);
                    else if (wasEmpty)
                        _ = EmptyClipboard();
                }
                finally
                {
                    _ = CloseClipboard();
                }
                return;
            }
            Thread.Sleep(15);
        }
    }

    private static bool SendPasteShortcut(CancellationToken cancellationToken)
    {
        var ctrlPressed = false;
        var vPressed = false;
        try
        {
            cancellationToken.ThrowIfCancellationRequested();
            if (SendInput(1, [VirtualKeyEvent(VkLControl, false)], Marshal.SizeOf<Input>()) != 1)
                return false;
            ctrlPressed = true;

            Thread.Sleep(10);
            cancellationToken.ThrowIfCancellationRequested();
            if (SendInput(1, [VirtualKeyEvent(VkV, false)], Marshal.SizeOf<Input>()) != 1)
                return false;
            vPressed = true;
            return true;
        }
        finally
        {
            if (vPressed)
                _ = SendInput(1, [VirtualKeyEvent(VkV, true)], Marshal.SizeOf<Input>());
            if (ctrlPressed)
                _ = SendInput(1, [VirtualKeyEvent(VkLControl, true)], Marshal.SizeOf<Input>());
        }
    }

    public bool SendShortcut(IReadOnlyList<ushort> virtualKeys, CancellationToken cancellationToken)
    {
        var pressed = new List<ushort>(virtualKeys.Count);
        try
        {
            foreach (var vk in virtualKeys)
            {
                cancellationToken.ThrowIfCancellationRequested();
                var down = VirtualKeyEvent(vk, false);
                if (SendInput(1, [down], Marshal.SizeOf<Input>()) != 1)
                    return false;
                pressed.Add(vk);
            }
            return true;
        }
        finally
        {
            for (var i = pressed.Count - 1; i >= 0; i--)
            {
                var up = VirtualKeyEvent(pressed[i], true);
                _ = SendInput(1, [up], Marshal.SizeOf<Input>());
            }
        }
    }

    private static Input UnicodeEvent(char codeUnit, bool keyUp) => new()
    {
        Type = InputKeyboard,
        Union = new InputUnion
        {
            Keyboard = new KeyboardInput
            {
                VirtualKey = 0,
                ScanCode = codeUnit,
                Flags = keyUp ? KeyEventFUnicode | KeyEventFKeyUp : KeyEventFUnicode
            }
        }
    };

    private static Input VirtualKeyEvent(ushort vk, bool keyUp) => new()
    {
        Type = InputKeyboard,
        Union = new InputUnion
        {
            Keyboard = new KeyboardInput
            {
                VirtualKey = vk,
                ScanCode = 0,
                Flags = keyUp ? KeyEventFKeyUp : 0
            }
        }
    };

    [StructLayout(LayoutKind.Sequential)]
    private struct Input
    {
        public uint Type;
        public InputUnion Union;
    }

    [StructLayout(LayoutKind.Explicit)]
    private struct InputUnion
    {
        [FieldOffset(0)] public MouseInput Mouse;
        [FieldOffset(0)] public KeyboardInput Keyboard;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct MouseInput
    {
        public int X;
        public int Y;
        public uint Data;
        public uint Flags;
        public uint Time;
        public nuint ExtraInfo;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct KeyboardInput
    {
        public ushort VirtualKey;
        public ushort ScanCode;
        public uint Flags;
        public uint Time;
        public nuint ExtraInfo;
    }

    [DllImport("user32.dll", SetLastError = true)]
    private static extern uint SendInput(uint count, Input[] inputs, int size);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool OpenClipboard(nint hWndNewOwner);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool CloseClipboard();

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool EmptyClipboard();

    [DllImport("user32.dll", SetLastError = true)]
    private static extern nint GetClipboardData(uint uFormat);

    [DllImport("user32.dll", SetLastError = true)]
    private static extern nint SetClipboardData(uint uFormat, nint hMem);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool IsClipboardFormatAvailable(uint format);

    [DllImport("user32.dll")]
    private static extern int CountClipboardFormats();

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern nint GlobalAlloc(uint uFlags, nuint dwBytes);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern nint GlobalLock(nint hMem);

    [DllImport("kernel32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GlobalUnlock(nint hMem);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern nint GlobalFree(nint hMem);
}

internal sealed class NativeTextInputCapability(
    NativeWindowManager windowManager,
    IFocusedInputBackend? backend = null)
{
    private const int MaxTextLength = 4000;
    private const int UnicodeChunkSize = 16;
    private const int ClipboardPasteThreshold = 48;

    private static readonly HashSet<string> BlockedProcesses = new(StringComparer.OrdinalIgnoreCase)
    {
        "cmd", "powershell", "pwsh", "WindowsTerminal", "conhost", "wt", "mintty",
        "bash", "wsl", "git-bash", "ssh", "putty", "kitty", "alacritty", "wezterm-gui",
        "hyper", "ConEmu", "ConEmu64", "regedit", "mmc", "taskmgr", "Consent",
        "CredentialUIBroker", "LockApp", "LogonUI", "KeePass", "1Password", "Bitwarden", "LastPass"
    };

    private static readonly HashSet<string> BlockedClasses = new(StringComparer.OrdinalIgnoreCase)
    {
        "ConsoleWindowClass",
        "CASCADIA_HOSTING_WINDOW_CLASS",
        "VirtualConsoleClass",
        "Credential Dialog Xaml Host"
    };

    private static readonly string[] CredentialTerms =
    [
        "password", "passcode", "pin", "otp", "secret", "token", "cvv",
        "security code", "two-factor", "2fa", "auth code", "api key", "private key"
    ];

    private static readonly HashSet<string> SupportedBrowserProcesses = new(StringComparer.OrdinalIgnoreCase)
    {
        "chrome", "brave", "msedge", "firefox"
    };

    private static readonly IReadOnlyDictionary<string, Key[]> EditingShortcuts =
        new Dictionary<string, Key[]>(StringComparer.OrdinalIgnoreCase)
        {
            ["copy"] = [Key.LeftCtrl, Key.C],
            ["cut"] = [Key.LeftCtrl, Key.X],
            ["paste"] = [Key.LeftCtrl, Key.V],
            ["undo"] = [Key.LeftCtrl, Key.Z],
            ["redo"] = [Key.LeftCtrl, Key.Y],
            ["select_all"] = [Key.LeftCtrl, Key.A],
            ["save"] = [Key.LeftCtrl, Key.S],
            ["find"] = [Key.LeftCtrl, Key.F],
            ["bold"] = [Key.LeftCtrl, Key.B],
            ["italic"] = [Key.LeftCtrl, Key.I],
            ["underline"] = [Key.LeftCtrl, Key.U],
            ["escape"] = [Key.Escape]
        };

    private static readonly IReadOnlyDictionary<string, Key[]> BrowserShortcuts =
        new Dictionary<string, Key[]>(StringComparer.OrdinalIgnoreCase)
        {
            ["new_tab"] = [Key.LeftCtrl, Key.T],
            ["close_tab"] = [Key.LeftCtrl, Key.W],
            ["reopen_tab"] = [Key.LeftCtrl, Key.LeftShift, Key.T],
            ["next_tab"] = [Key.LeftCtrl, Key.Tab],
            ["previous_tab"] = [Key.LeftCtrl, Key.LeftShift, Key.Tab],
            ["refresh"] = [Key.LeftCtrl, Key.R],
            ["back"] = [Key.LeftAlt, Key.Left],
            ["forward"] = [Key.LeftAlt, Key.Right],
            ["focus_address_bar"] = [Key.LeftCtrl, Key.L]
        };

    private readonly IFocusedInputBackend _backend = backend ?? new Win32FocusedInputBackend();

    internal TargetValidationResult ValidateFocusedTarget(FocusedTargetSnapshot? target, bool requireEditable)
    {
        if (!_backend.IsInputDesktopAccessible())
            return new TargetValidationResult(false, "secure_desktop_blocked",
                "Cannot send input because the Windows input desktop is inaccessible or locked.");

        if (target is null)
            return new TargetValidationResult(false, "elevated_or_inaccessible_target",
                "Could not inspect the focused control. It may be elevated or protected.");

        if (target.Window.Root.Pid == (uint)Environment.ProcessId)
            return new TargetValidationResult(false, "self_target_blocked",
                "ExperienceAI will not send keyboard input to its own window.");

        var process = (target.Window.Content ?? target.Window.Root).ProcessName;
        var rootProcess = target.Window.Root.ProcessName;
        var className = target.Window.Root.ClassName;
        var contentClass = target.Window.Content?.ClassName ?? string.Empty;

        if (BlockedProcesses.Contains(process) || BlockedProcesses.Contains(rootProcess) ||
            BlockedClasses.Contains(className) || BlockedClasses.Contains(contentClass))
            return new TargetValidationResult(false, "sensitive_context_blocked",
                "Keyboard input is blocked in terminals, credential prompts, and sensitive system windows.");

        if (target.IsPassword || ContainsCredentialTerm(target))
            return new TargetValidationResult(false, "sensitive_field_blocked",
                "Keyboard input is blocked on password and credential fields.");

        if (requireEditable)
        {
            if (!target.IsEnabled)
                return new TargetValidationResult(false, "non_editable_target",
                    "The focused control is disabled.");

            if (target.Window.IsCalculator)
                return new TargetValidationResult(true);

            var isEditableType = target.ControlType is "ControlType.Edit" or "ControlType.Document" or "ControlType.ComboBox" or
                                 "Edit" or "Document" or "ComboBox";
            var isFocusableSurface = target.IsKeyboardFocusable &&
                                     !(target.SupportsValuePattern && target.IsReadOnly) &&
                                     target.ControlType is "ControlType.Pane" or "ControlType.Custom" or "ControlType.Group" or
                                         "ControlType.Window" or "ControlType.Text" or
                                         "Pane" or "Custom" or "Group" or "Window" or "Text";
            var isEditable = (target.SupportsValuePattern && !target.IsReadOnly) ||
                             target.SupportsTextPattern ||
                             isEditableType ||
                             isFocusableSurface;
            if (!isEditable)
                return new TargetValidationResult(false, "non_editable_target",
                    "The focused control does not accept editable text input.");
        }

        return new TargetValidationResult(true);
    }

    internal async Task<CommandReply> TypeTextAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var text = command.Text;
        var allowMultiline = string.Equals(command.Operation, "multiline", StringComparison.OrdinalIgnoreCase);
        if (string.IsNullOrEmpty(text))
            return Failure(command, "text must be a non-empty string.", "invalid_text");
        if (allowMultiline)
            text = text.Replace("\r\n", "\n").Replace("\r", "\n");
        if (text.Length > MaxTextLength)
            return Failure(command, $"text must be at most {MaxTextLength} characters.", "invalid_text");
        foreach (var ch in text)
        {
            if (ch < 0x20 && !(allowMultiline && ch == '\n'))
                return Failure(command, "text must not contain control characters, tabs, or newlines.", "invalid_text");
        }

        long? activationMs = null;
        if (!string.IsNullOrWhiteSpace(command.App) || !string.IsNullOrWhiteSpace(command.WindowTitle))
        {
            var focusReply = await windowManager.ExecuteActionAsync(new RemoteCommand
            {
                Id = command.Id,
                Command = "window_action",
                Operation = "focus",
                App = command.App,
                WindowTitle = command.WindowTitle
            }, cancellationToken).ConfigureAwait(false);
            activationMs = focusReply.WindowActivationMs;
            if (!focusReply.Ok)
                return focusReply;
        }

        var target = _backend.CaptureFocusedTarget();
        var validation = ValidateFocusedTarget(target, requireEditable: true);
        if (!validation.Allowed && validation.ErrorCode == "non_editable_target" &&
            target is not null && !target.Window.IsCalculator &&
            _backend.TryFocusEditableChild(target.Window.Root.Handle))
        {
            await Task.Delay(40, cancellationToken).ConfigureAwait(false);
            target = _backend.CaptureFocusedTarget();
            validation = ValidateFocusedTarget(target, requireEditable: true);
        }
        if (!validation.Allowed)
            return new CommandReply(command.Id, false, validation.Message!,
                ErrorCode: validation.ErrorCode, WindowActivationMs: activationMs);

        var initialHwnd = target!.Window.Root.Handle;

        var hasNewlines = allowMultiline && text.Contains('\n');
        if (!hasNewlines && target.SupportsValuePattern && !target.IsReadOnly && string.IsNullOrEmpty(target.CurrentValue))
        {
            cancellationToken.ThrowIfCancellationRequested();
            if (_backend.GetForegroundHandle() != initialHwnd)
                return new CommandReply(command.Id, false, "Focus changed before text could be inserted.",
                    ErrorCode: "focus_changed", WindowActivationMs: activationMs);

            if (_backend.SetElementValue(target, text))
            {
                return new CommandReply(command.Id, true, $"Typed {text.Length} characters.",
                    Json(new { characters = text.Length, method = "uia_value_pattern" }),
                    WindowActivationMs: activationMs);
            }
        }

        if (!target.Window.IsCalculator && (hasNewlines || text.Length > ClipboardPasteThreshold))
        {
            cancellationToken.ThrowIfCancellationRequested();
            if (_backend.GetForegroundHandle() != initialHwnd)
                return new CommandReply(command.Id, false, "Focus changed before text could be inserted.",
                    ErrorCode: "focus_changed", WindowActivationMs: activationMs);

            if (await _backend.TryPasteTextAsync(initialHwnd, text, cancellationToken).ConfigureAwait(false))
            {
                return new CommandReply(command.Id, true, $"Typed {text.Length} characters.",
                    Json(new { characters = text.Length, method = "clipboard_paste" }),
                    WindowActivationMs: activationMs);
            }
        }

        var sentChars = 0;
        var lines = hasNewlines ? text.Split('\n') : [text];
        for (var lineIdx = 0; lineIdx < lines.Length; lineIdx++)
        {
            var line = lines[lineIdx];
            for (var index = 0; index < line.Length;)
            {
                cancellationToken.ThrowIfCancellationRequested();
                if (_backend.GetForegroundHandle() != initialHwnd)
                    return new CommandReply(command.Id, false,
                        $"Focus changed after typing {sentChars} characters; stopped immediately.",
                        ErrorCode: "focus_changed", WindowActivationMs: activationMs);

                var end = Math.Min(index + UnicodeChunkSize, line.Length);
                if (end < line.Length && char.IsHighSurrogate(line[end - 1]))
                    end--;
                if (end == index)
                    end = Math.Min(index + 2, line.Length);

                var chunk = line[index..end];
                if (!_backend.SendUnicodeChunk(chunk, cancellationToken))
                    return new CommandReply(command.Id, false,
                        "Windows blocked keyboard input (target may be elevated or protected).",
                        ErrorCode: "input_blocked", WindowActivationMs: activationMs);

                sentChars += chunk.Length;
                index = end;
            }

            if (lineIdx < lines.Length - 1)
            {
                cancellationToken.ThrowIfCancellationRequested();
                if (_backend.GetForegroundHandle() != initialHwnd)
                    return new CommandReply(command.Id, false,
                        $"Focus changed after typing {sentChars} characters; stopped immediately.",
                        ErrorCode: "focus_changed", WindowActivationMs: activationMs);
                if (!_backend.SendShortcut([0x0D], cancellationToken))
                    return new CommandReply(command.Id, false,
                        "Windows blocked keyboard newline input.",
                        ErrorCode: "input_blocked", WindowActivationMs: activationMs);
                sentChars++;
                await Task.Delay(15, cancellationToken).ConfigureAwait(false);
            }
        }

        return new CommandReply(command.Id, true, $"Typed {sentChars} characters.",
            Json(new { characters = sentChars, method = "unicode_send_input" }),
            WindowActivationMs: activationMs);
    }

    internal async Task<CommandReply> ExecuteShortcutAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var shortcut = command.Shortcut?.ToLowerInvariant();
        if (shortcut is null || !EditingShortcuts.TryGetValue(shortcut, out var keys))
            return Failure(command, "shortcut is not on the safe editing allowlist.", "invalid_shortcut");

        long? activationMs = null;
        if (!string.IsNullOrWhiteSpace(command.App) || !string.IsNullOrWhiteSpace(command.WindowTitle))
        {
            var focusReply = await windowManager.ExecuteActionAsync(new RemoteCommand
            {
                Id = command.Id,
                Command = "window_action",
                Operation = "focus",
                App = command.App,
                WindowTitle = command.WindowTitle
            }, cancellationToken).ConfigureAwait(false);
            activationMs = focusReply.WindowActivationMs;
            if (!focusReply.Ok)
                return focusReply;
        }

        var target = _backend.CaptureFocusedTarget();
        var validation = ValidateFocusedTarget(target, requireEditable: false);
        if (!validation.Allowed)
            return new CommandReply(command.Id, false, validation.Message!,
                ErrorCode: validation.ErrorCode, WindowActivationMs: activationMs);

        var initialHwnd = target!.Window.Root.Handle;
        if (_backend.GetForegroundHandle() != initialHwnd)
            return new CommandReply(command.Id, false, "Focus changed before the shortcut was sent.",
                ErrorCode: "focus_changed", WindowActivationMs: activationMs);

        var virtualKeys = ToVirtualKeys(keys);
        if (!_backend.SendShortcut(virtualKeys, cancellationToken))
            return new CommandReply(command.Id, false, "Windows blocked the keyboard shortcut.",
                ErrorCode: "input_blocked", WindowActivationMs: activationMs);

        return new CommandReply(command.Id, true, $"Executed {shortcut} shortcut.",
            Json(new { shortcut }), WindowActivationMs: activationMs);
    }

    internal async Task<CommandReply> ExecuteBrowserActionAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var operation = command.Operation?.ToLowerInvariant();
        Key[] keys;
        if (operation == "switch_tab")
        {
            if (command.Value is not (>= 1 and <= 9))
                return Failure(command, "value must be 1-9 for switch_tab.", "invalid_tab_index");
            keys = [Key.LeftCtrl, Key.D0 + command.Value.Value];
        }
        else if (operation is not null && BrowserShortcuts.TryGetValue(operation, out var mapped))
        {
            keys = mapped;
        }
        else
        {
            return Failure(command,
                "operation must be new_tab, close_tab, reopen_tab, next_tab, previous_tab, refresh, back, forward, focus_address_bar, or switch_tab.",
                "invalid_browser_operation");
        }

        var requestedBrowser = command.Browser?.ToLowerInvariant();
        if (!string.IsNullOrWhiteSpace(requestedBrowser) && requestedBrowser != "default" &&
            requestedBrowser is not ("chrome" or "brave" or "edge" or "firefox"))
            return Failure(command, "browser must be default, chrome, brave, edge, or firefox.", "invalid_browser");

        long? activationMs = null;
        var current = _backend.CaptureFocusedTarget();
        var currentProcess = current is null ? string.Empty : (current.Window.Content ?? current.Window.Root).ProcessName;
        var needFocus = !SupportedBrowserProcesses.Contains(currentProcess);
        if (!string.IsNullOrWhiteSpace(requestedBrowser) && requestedBrowser != "default" && current is not null)
        {
            needFocus = !NativeWindowManager.MatchesApplication(current.Window, requestedBrowser);
        }

        if (needFocus)
        {
            string? targetBrowserApp = !string.IsNullOrWhiteSpace(requestedBrowser) && requestedBrowser != "default"
                ? requestedBrowser
                : FindFirstRunningBrowserApp();
            if (targetBrowserApp is null)
                return Failure(command, "No supported browser window is currently open.", "browser_window_unavailable");

            var focusReply = await windowManager.ExecuteActionAsync(new RemoteCommand
            {
                Id = command.Id,
                Command = "window_action",
                Operation = "focus",
                App = targetBrowserApp
            }, cancellationToken).ConfigureAwait(false);
            activationMs = focusReply.WindowActivationMs;
            if (!focusReply.Ok)
                return new CommandReply(command.Id, false, "Could not focus the browser window.",
                    ErrorCode: "browser_window_unavailable", WindowActivationMs: activationMs);
        }

        var target = _backend.CaptureFocusedTarget();
        var validation = ValidateFocusedTarget(target, requireEditable: false);
        if (!validation.Allowed)
            return new CommandReply(command.Id, false, validation.Message!,
                ErrorCode: validation.ErrorCode, WindowActivationMs: activationMs);

        var targetProcess = (target!.Window.Content ?? target.Window.Root).ProcessName;
        if (!SupportedBrowserProcesses.Contains(targetProcess))
            return new CommandReply(command.Id, false, "Foreground window is not a supported browser.",
                ErrorCode: "browser_window_unavailable", WindowActivationMs: activationMs);

        if (!_backend.SendShortcut(ToVirtualKeys(keys), cancellationToken))
            return new CommandReply(command.Id, false, "Windows blocked the browser shortcut.",
                ErrorCode: "input_blocked", WindowActivationMs: activationMs);

        return new CommandReply(command.Id, true, $"Browser action {operation} executed.",
            Json(new { operation, value = command.Value }), WindowActivationMs: activationMs);
    }

    private string? FindFirstRunningBrowserApp()
    {
        foreach (var app in new[] { "chrome", "edge", "brave", "firefox" })
        {
            if (windowManager.FindMatchingWindow(app, null) is not null)
                return app;
        }
        return null;
    }

    private static bool ContainsCredentialTerm(FocusedTargetSnapshot target)
    {
        if (MatchesTerm(target.Name) || MatchesTerm(target.AutomationId) || MatchesTerm(target.HelpText))
            return true;
        foreach (var label in target.AncestorLabels)
        {
            if (MatchesTerm(label))
                return true;
        }
        return false;
    }

    private static bool MatchesTerm(string value)
    {
        if (string.IsNullOrEmpty(value))
            return false;
        foreach (var term in CredentialTerms)
        {
            if (value.Contains(term, StringComparison.OrdinalIgnoreCase))
                return true;
        }
        return false;
    }

    private static ushort[] ToVirtualKeys(Key[] keys)
    {
        var result = new ushort[keys.Length];
        for (var i = 0; i < keys.Length; i++)
            result[i] = (ushort)KeyInterop.VirtualKeyFromKey(keys[i]);
        return result;
    }

    private static JsonElement Json<T>(T value) => JsonSerializer.SerializeToElement(value);

    private static CommandReply Failure(RemoteCommand command, string message, string code) =>
        new(command.Id, false, message, ErrorCode: code);
}
