using System.Diagnostics;
using System.Drawing;
using System.Runtime.InteropServices;
using System.Text;
using System.Windows.Forms;

namespace ExperienceAI;

internal sealed record WindowBounds(int X, int Y, int Width, int Height);

internal sealed record WindowIdentity(nint Handle, uint Pid, string ProcessName, string ClassName, string Package)
{
    public string Description => $"HWND 0x{Handle:X}  ·  PID {Pid}  ·  {ProcessName}  ·  {ClassName}";
}

internal sealed record DesktopWindow(string Title, WindowIdentity Root, WindowIdentity? Content)
{
    public string Label => $"{Title}  ·  {Content?.ProcessName ?? Root.ProcessName}  ·  0x{Root.Handle:X}";
    public override string ToString() => Label;
    public string Details => $"{Title}\n{Root.Description}" +
        (Content is null ? "" : $"\nHosted content: {Content.Description}");
    public string State => DesktopWindows.GetWindowState(Root.Handle);
    public WindowBounds Bounds => DesktopWindows.GetBounds(Root.Handle);
    public bool SameWindow(DesktopWindow? other) =>
        other is not null && Root == other.Root && Content == other.Content;
    public bool IsCalculator => string.Equals((Content ?? Root).Package,
        "Microsoft.WindowsCalculator_8wekyb3d8bbwe", StringComparison.OrdinalIgnoreCase);
}

internal static class DesktopWindows
{
    internal static nint RawForeground => GetForegroundWindow();

    internal static bool IsInputDesktopAccessible()
    {
        try
        {
            return GetForegroundWindow() != 0;
        }
        catch
        {
            return false;
        }
    }

    internal static bool IsMaximized(nint hwnd) => hwnd != 0 && IsZoomed(hwnd);

    internal static bool IsMinimized(nint hwnd) => hwnd != 0 && IsIconic(hwnd);

    internal static string GetWindowState(nint hwnd)
    {
        if (hwnd == 0) return "normal";
        if (IsIconic(hwnd)) return "minimized";
        if (IsZoomed(hwnd)) return "maximized";
        return "normal";
    }

    internal static WindowBounds GetBounds(nint hwnd)
    {
        if (hwnd == 0 || !GetWindowRect(hwnd, out var rect))
            return new WindowBounds(0, 0, 0, 0);
        return new WindowBounds(rect.Left, rect.Top, Math.Max(0, rect.Right - rect.Left), Math.Max(0, rect.Bottom - rect.Top));
    }

    internal static int GetMonitorIndex(nint hwnd)
    {
        try
        {
            var screens = Screen.AllScreens;
            if (screens.Length == 0 || hwnd == 0) return 0;
            var current = Screen.FromHandle(hwnd);
            for (var i = 0; i < screens.Length; i++)
            {
                if (string.Equals(screens[i].DeviceName, current.DeviceName, StringComparison.OrdinalIgnoreCase))
                    return i;
            }
            return 0;
        }
        catch
        {
            return 0;
        }
    }

    internal static WindowBounds GetWorkArea(nint hwnd)
    {
        try
        {
            var area = hwnd != 0 ? Screen.FromHandle(hwnd).WorkingArea : Screen.PrimaryScreen?.WorkingArea ?? new Rectangle(0, 0, 1920, 1080);
            return new WindowBounds(area.X, area.Y, area.Width, area.Height);
        }
        catch
        {
            return new WindowBounds(0, 0, 1920, 1080);
        }
    }

    internal static WindowIdentity? Identify(nint hwnd)
    {
        if (hwnd == 0 || GetWindowThreadProcessId(hwnd, out var pid) == 0) return null;
        var cls = new StringBuilder(256);
        if (GetClassName(hwnd, cls, cls.Capacity) == 0) return null;
        string name = "(unavailable)", package = "";
        try
        {
            using var process = Process.GetProcessById((int)pid);
            name = process.ProcessName;
            using var handle = OpenProcess(0x1000, false, pid); // PROCESS_QUERY_LIMITED_INFORMATION
            var family = new StringBuilder(256);
            int size = family.Capacity;
            if (!handle.IsInvalid && GetPackageFamilyName(handle, ref size, family) == 0)
                package = family.ToString();
        }
        catch (Exception ex) when (ex is ArgumentException or InvalidOperationException or System.ComponentModel.Win32Exception) { }
        return new WindowIdentity(hwnd, pid, name, cls.ToString(), package);
    }

    internal static string Title(nint hwnd)
    {
        var title = new StringBuilder(1024);
        GetWindowText(hwnd, title, title.Capacity);
        return title.ToString();
    }

    internal static DesktopWindow? Read(nint hwnd)
    {
        if (hwnd == 0) return null;
        var root = GetAncestor(hwnd, 2); // GA_ROOT follows parents, never owner/dialog relationships.
        var identity = Identify(root);
        if (identity is null) return null;
        WindowIdentity? content = null;
        if (identity.ClassName == "ApplicationFrameWindow")
        {
            bool ambiguousContent = false;
            EnumChildWindows(root, (child, _) =>
            {
                var cls = new StringBuilder(256);
                GetClassName(child, cls, cls.Capacity);
                if (cls.ToString() != "Windows.UI.Core.CoreWindow" || !IsWindowVisible(child)) return true;
                if (content is not null) { ambiguousContent = true; return false; }
                content = Identify(child);
                return true;
            }, 0);
            if (ambiguousContent) return null;
        }
        return new DesktopWindow(Title(root), identity, content);
    }

    internal static bool Selectable(nint hwnd) =>
        IsWindowVisible(hwnd) && GetAncestor(hwnd, 2) == hwnd &&
        DwmGetWindowAttribute(hwnd, 14, out int cloaked, sizeof(int)) == 0 && cloaked == 0;

    internal static bool IsForeground(DesktopWindow selected) =>
        !IsIconic(selected.Root.Handle) && Selectable(selected.Root.Handle) &&
        selected.SameWindow(Read(RawForeground));

    /// <summary>
    /// Three-stage Windows foreground activation mirroring desktop automation agents
    /// (standard Win32 -> AttachThreadInput bridge -> neutral injected Alt key-up unlock).
    /// </summary>
    internal static bool TryBringToForeground(DesktopWindow window)
    {
        var hwnd = window.Root.Handle;
        if (hwnd == 0 || !window.SameWindow(Read(hwnd)) || !Selectable(hwnd))
            return false;

        // Stage 1: Standard Win32 restore + foreground request.
        if (IsIconic(hwnd))
            _ = ShowWindow(hwnd, 9); // SW_RESTORE
        _ = AllowSetForegroundWindow(window.Root.Pid);
        _ = BringWindowToTop(hwnd);
        _ = SetForegroundWindow(hwnd);
        if (IsForeground(window))
            return true;

        // Stage 2: AttachThreadInput bridge between foreground, current, and target threads.
        var fgHwnd = GetForegroundWindow();
        var fgThread = fgHwnd != 0 ? GetWindowThreadProcessId(fgHwnd, out _) : 0;
        var targetThread = GetWindowThreadProcessId(hwnd, out _);
        var currentThread = GetCurrentThreadId();
        var attachedFg = false;
        var attachedTarget = false;
        try
        {
            if (fgThread != 0 && fgThread != currentThread)
                attachedFg = AttachThreadInput(currentThread, fgThread, true);
            if (targetThread != 0 && targetThread != currentThread && targetThread != fgThread)
                attachedTarget = AttachThreadInput(currentThread, targetThread, true);

            _ = BringWindowToTop(hwnd);
            _ = ShowWindow(hwnd, 5); // SW_SHOW
            _ = SetForegroundWindow(hwnd);
            _ = SetActiveWindow(hwnd);
        }
        finally
        {
            if (attachedTarget)
                _ = AttachThreadInput(currentThread, targetThread, false);
            if (attachedFg)
                _ = AttachThreadInput(currentThread, fgThread, false);
        }
        if (IsForeground(window))
            return true;

        // Stage 3: Neutral injected Alt key-up unlock (does not activate menu bars; ignored by ManualInputMonitor).
        var altUp = new Input
        {
            Type = 1, // INPUT_KEYBOARD
            Union = new InputUnion
            {
                Keyboard = new KeyboardInput
                {
                    VirtualKey = 0x12, // VK_MENU
                    Flags = 0x0001 | 0x0002 // KEYEVENTF_EXTENDEDKEY | KEYEVENTF_KEYUP
                }
            }
        };
        _ = SendInput(1, [altUp], Marshal.SizeOf<Input>());
        _ = BringWindowToTop(hwnd);
        _ = SetForegroundWindow(hwnd);
        return IsForeground(window);
    }

    internal static List<DesktopWindow> List()
    {
        var windows = new List<DesktopWindow>();
        EnumWindows((hwnd, _) =>
        {
            if (Selectable(hwnd) && Title(hwnd).Length > 0 && Read(hwnd) is {} window &&
                window.Root.Pid != Environment.ProcessId) windows.Add(window);
            return true;
        }, 0);
        return windows;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct Rect
    {
        public int Left;
        public int Top;
        public int Right;
        public int Bottom;
    }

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

    private delegate bool EnumProc(nint hwnd, nint context);
    [DllImport("kernel32.dll")] private static extern uint GetCurrentThreadId();
    [DllImport("user32.dll")] private static extern nint GetForegroundWindow();
    [DllImport("user32.dll")] private static extern nint GetAncestor(nint hwnd, uint flags);
    [DllImport("user32.dll")] private static extern uint GetWindowThreadProcessId(nint hwnd, out uint pid);
    [DllImport("user32.dll")] private static extern bool AttachThreadInput(uint idAttach, uint idAttachTo, bool fAttach);
    [DllImport("user32.dll")] private static extern bool AllowSetForegroundWindow(uint processId);
    [DllImport("user32.dll")] private static extern bool BringWindowToTop(nint hwnd);
    [DllImport("user32.dll")] private static extern bool SetForegroundWindow(nint hwnd);
    [DllImport("user32.dll")] private static extern nint SetActiveWindow(nint hwnd);
    [DllImport("user32.dll")] private static extern bool ShowWindow(nint hwnd, int command);
    [DllImport("user32.dll", SetLastError = true)] private static extern uint SendInput(uint count, Input[] inputs, int size);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern int GetClassName(nint hwnd, StringBuilder name, int count);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern int GetWindowText(nint hwnd, StringBuilder text, int count);
    [DllImport("user32.dll")] private static extern bool IsWindowVisible(nint hwnd);
    [DllImport("user32.dll")] private static extern bool IsIconic(nint hwnd);
    [DllImport("user32.dll")] private static extern bool IsZoomed(nint hwnd);
    [DllImport("user32.dll")] private static extern bool GetWindowRect(nint hwnd, out Rect rect);
    [DllImport("user32.dll")] private static extern bool EnumWindows(EnumProc callback, nint context);
    [DllImport("user32.dll")] private static extern bool EnumChildWindows(nint parent, EnumProc callback, nint context);
    [DllImport("dwmapi.dll")] private static extern int DwmGetWindowAttribute(nint hwnd, int attribute, out int value, int size);
    [DllImport("kernel32.dll")] private static extern Microsoft.Win32.SafeHandles.SafeProcessHandle OpenProcess(uint access, bool inherit, uint pid);
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode)] private static extern int GetPackageFamilyName(Microsoft.Win32.SafeHandles.SafeProcessHandle process, ref int size, StringBuilder name);
}
