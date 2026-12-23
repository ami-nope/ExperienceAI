using System.ComponentModel;
using System.Management;
using System.Runtime.InteropServices;
using System.Windows.Forms;

namespace ExperienceAI;

internal sealed record DisplayBoundsInfo(int X, int Y, int Width, int Height);

internal sealed record DisplayHardwareInfo(
    int Index,
    string DeviceName,
    string DisplayId,
    string FriendlyName,
    bool Primary,
    int BitsPerPixel,
    DisplayBoundsInfo Bounds,
    DisplayBoundsInfo WorkArea);

internal sealed record WmiMonitorInfo(
    string InstanceName,
    int CurrentBrightness,
    byte[] Levels);

internal sealed record ResolvedDisplayInfo(
    DisplayHardwareInfo Hardware,
    string Backend,
    string? WmiInstanceName,
    bool SupportsBrightness,
    int? CurrentBrightness);

internal interface IDisplayEnumerator
{
    IReadOnlyList<DisplayHardwareInfo> EnumerateDisplays();
}

internal interface IWmiBrightnessBackend
{
    IReadOnlyList<WmiMonitorInfo> ListActiveMonitors();
    NativeBrightnessResult GetBrightness(string instanceName);
    NativeBrightnessResult SetBrightness(string instanceName, int percent, byte[]? levels);
}

internal interface IDdcCiBrightnessBackend
{
    NativeBrightnessResult GetBrightness(DisplayHardwareInfo display);
    NativeBrightnessResult SetBrightness(DisplayHardwareInfo display, int percent);
}

internal sealed class Win32DisplayEnumerator : IDisplayEnumerator
{
    private const uint EddGetDeviceInterfaceName = 0x00000001;

    public IReadOnlyList<DisplayHardwareInfo> EnumerateDisplays()
    {
        var screens = Screen.AllScreens;
        var list = new List<DisplayHardwareInfo>(screens.Length);
        for (var i = 0; i < screens.Length; i++)
        {
            var screen = screens[i];
            var rawDeviceId = string.Empty;
            var friendlyName = screen.DeviceName;

            var monitor = new DisplayDevice { Size = Marshal.SizeOf<DisplayDevice>() };
            if (EnumDisplayDevices(screen.DeviceName, 0, ref monitor, EddGetDeviceInterfaceName))
            {
                rawDeviceId = monitor.DeviceID ?? string.Empty;
                if (!string.IsNullOrWhiteSpace(monitor.DeviceString))
                    friendlyName = monitor.DeviceString.Trim();
            }
            if (string.IsNullOrWhiteSpace(rawDeviceId))
            {
                monitor = new DisplayDevice { Size = Marshal.SizeOf<DisplayDevice>() };
                if (EnumDisplayDevices(screen.DeviceName, 0, ref monitor, 0))
                {
                    rawDeviceId = monitor.DeviceID ?? string.Empty;
                    if (!string.IsNullOrWhiteSpace(monitor.DeviceString))
                        friendlyName = monitor.DeviceString.Trim();
                }
            }

            var displayId = NativeDisplayBrightnessController.NormalizeDisplayId(rawDeviceId);
            if (string.IsNullOrWhiteSpace(displayId))
                displayId = screen.DeviceName;

            list.Add(new DisplayHardwareInfo(
                i,
                screen.DeviceName,
                displayId,
                friendlyName,
                screen.Primary,
                screen.BitsPerPixel,
                new DisplayBoundsInfo(screen.Bounds.X, screen.Bounds.Y, screen.Bounds.Width, screen.Bounds.Height),
                new DisplayBoundsInfo(screen.WorkingArea.X, screen.WorkingArea.Y, screen.WorkingArea.Width, screen.WorkingArea.Height)));
        }
        return list;
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Auto)]
    private struct DisplayDevice
    {
        public int Size;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 32)] public string DeviceName;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 128)] public string DeviceString;
        public int StateFlags;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 128)] public string DeviceID;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 128)] public string DeviceKey;
    }

    [DllImport("user32.dll", CharSet = CharSet.Auto, SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool EnumDisplayDevices(string? device, uint deviceNumber, ref DisplayDevice displayDevice, uint flags);
}

internal sealed class Win32WmiBrightnessBackend : IWmiBrightnessBackend
{
    private const string WmiNamespace = @"\\.\root\wmi";

    public IReadOnlyList<WmiMonitorInfo> ListActiveMonitors()
    {
        var results = new List<WmiMonitorInfo>();
        try
        {
            using var searcher = new ManagementObjectSearcher(
                WmiNamespace,
                "SELECT InstanceName, CurrentBrightness, Level FROM WmiMonitorBrightness WHERE Active = TRUE");
            using var collection = searcher.Get();
            foreach (ManagementBaseObject item in collection)
            {
                using var obj = (ManagementObject)item;
                var instanceName = obj["InstanceName"] as string;
                if (string.IsNullOrWhiteSpace(instanceName))
                    continue;
                var current = Convert.ToInt32(obj["CurrentBrightness"] ?? 0);
                var levels = obj["Level"] as byte[] ?? [];
                results.Add(new WmiMonitorInfo(instanceName, Math.Clamp(current, 0, 100), levels));
            }
        }
        catch (Exception ex) when (ex is ManagementException or COMException or UnauthorizedAccessException)
        {
        }
        return results;
    }

    public NativeBrightnessResult GetBrightness(string instanceName)
    {
        try
        {
            using var searcher = new ManagementObjectSearcher(
                WmiNamespace,
                "SELECT InstanceName, CurrentBrightness FROM WmiMonitorBrightness WHERE Active = TRUE");
            using var collection = searcher.Get();
            foreach (ManagementBaseObject item in collection)
            {
                using var obj = (ManagementObject)item;
                var currentName = obj["InstanceName"] as string;
                if (!string.Equals(currentName, instanceName, StringComparison.OrdinalIgnoreCase))
                    continue;
                var current = Math.Clamp(Convert.ToInt32(obj["CurrentBrightness"] ?? 0), 0, 100);
                return new NativeBrightnessResult(true, Brightness: current, Backend: "wmi", DisplayId: instanceName);
            }
            return new NativeBrightnessResult(false, "unsupported_hardware",
                $"WMI brightness instance '{instanceName}' is no longer active.", Backend: "wmi", DisplayId: instanceName);
        }
        catch (ManagementException ex)
        {
            return MapManagementException(ex, instanceName);
        }
        catch (Exception ex) when (ex is COMException or UnauthorizedAccessException)
        {
            return new NativeBrightnessResult(false, "brightness_access_denied",
                "Windows denied access to WMI brightness control: " + ex.Message, Backend: "wmi", DisplayId: instanceName);
        }
    }

    public NativeBrightnessResult SetBrightness(string instanceName, int percent, byte[]? levels)
    {
        var snapped = NativeDisplayBrightnessController.SnapToWmiLevel(percent, levels);
        try
        {
            using var searcher = new ManagementObjectSearcher(
                WmiNamespace,
                "SELECT * FROM WmiMonitorBrightnessMethods WHERE Active = TRUE");
            using var collection = searcher.Get();
            foreach (ManagementBaseObject item in collection)
            {
                using var obj = (ManagementObject)item;
                var currentName = obj["InstanceName"] as string;
                if (!string.Equals(currentName, instanceName, StringComparison.OrdinalIgnoreCase))
                    continue;
                obj.InvokeMethod("WmiSetBrightness", [(uint)1, (byte)snapped]);
                return new NativeBrightnessResult(true, Brightness: snapped, Backend: "wmi", DisplayId: instanceName);
            }
            return new NativeBrightnessResult(false, "unsupported_hardware",
                $"WMI brightness method instance '{instanceName}' was not found.", Backend: "wmi", DisplayId: instanceName);
        }
        catch (ManagementException ex)
        {
            return MapManagementException(ex, instanceName);
        }
        catch (Exception ex) when (ex is COMException or UnauthorizedAccessException)
        {
            return new NativeBrightnessResult(false, "brightness_access_denied",
                "Windows denied access to WMI brightness control: " + ex.Message, Backend: "wmi", DisplayId: instanceName);
        }
    }

    private static NativeBrightnessResult MapManagementException(ManagementException ex, string instanceName) =>
        ex.ErrorCode switch
        {
            ManagementStatus.AccessDenied => new NativeBrightnessResult(false, "brightness_access_denied",
                "Windows denied permission to change WMI display brightness.", Backend: "wmi", DisplayId: instanceName),
            ManagementStatus.NotSupported or ManagementStatus.InvalidClass or ManagementStatus.InvalidNamespace =>
                new NativeBrightnessResult(false, "unsupported_hardware",
                    "Internal display does not support WMI brightness control.", Backend: "wmi", DisplayId: instanceName),
            _ => new NativeBrightnessResult(false, "brightness_change_failed",
                "WMI brightness control failed: " + ex.Message, Backend: "wmi", DisplayId: instanceName)
        };
}

internal sealed class Win32DdcCiBrightnessBackend : IDdcCiBrightnessBackend
{
    private const uint MonitorDefaultToNearest = 2;

    public NativeBrightnessResult GetBrightness(DisplayHardwareInfo display)
    {
        var center = new Point(
            display.Bounds.X + display.Bounds.Width / 2,
            display.Bounds.Y + display.Bounds.Height / 2);
        var monitor = MonitorFromPoint(center, MonitorDefaultToNearest);
        if (monitor == 0 || !GetNumberOfPhysicalMonitorsFromHMONITOR(monitor, out var count) || count == 0)
            return Unsupported(display);

        var physicalMonitors = new PhysicalMonitor[count];
        try
        {
            if (!GetPhysicalMonitorsFromHMONITOR(monitor, count, physicalMonitors))
                return MapWin32Error(Marshal.GetLastWin32Error(), display);

            var physical = physicalMonitors[0].Handle;
            if (!GetMonitorBrightness(physical, out var minimum, out var current, out var maximum))
                return MapWin32Error(Marshal.GetLastWin32Error(), display);
            if (maximum <= minimum)
                return Unsupported(display);

            var percent = Math.Clamp((int)Math.Round((current - minimum) * 100d / (maximum - minimum)), 0, 100);
            return new NativeBrightnessResult(true, Brightness: percent, Backend: "ddc_ci", DisplayId: display.DisplayId);
        }
        finally
        {
            FreePhysicalMonitors(count, physicalMonitors);
        }
    }

    public NativeBrightnessResult SetBrightness(DisplayHardwareInfo display, int percent)
    {
        var center = new Point(
            display.Bounds.X + display.Bounds.Width / 2,
            display.Bounds.Y + display.Bounds.Height / 2);
        var monitor = MonitorFromPoint(center, MonitorDefaultToNearest);
        if (monitor == 0 || !GetNumberOfPhysicalMonitorsFromHMONITOR(monitor, out var count) || count == 0)
            return Unsupported(display);

        var physicalMonitors = new PhysicalMonitor[count];
        try
        {
            if (!GetPhysicalMonitorsFromHMONITOR(monitor, count, physicalMonitors))
                return MapWin32Error(Marshal.GetLastWin32Error(), display);

            var physical = physicalMonitors[0].Handle;
            if (!GetMonitorBrightness(physical, out var minimum, out _, out var maximum))
                return MapWin32Error(Marshal.GetLastWin32Error(), display);
            if (maximum <= minimum)
                return Unsupported(display);

            var clamped = Math.Clamp(percent, 0, 100);
            var level = minimum + (uint)Math.Round((maximum - minimum) * clamped / 100d);
            if (!SetMonitorBrightness(physical, level))
                return MapWin32Error(Marshal.GetLastWin32Error(), display);

            return new NativeBrightnessResult(true, Brightness: clamped, Backend: "ddc_ci", DisplayId: display.DisplayId);
        }
        finally
        {
            FreePhysicalMonitors(count, physicalMonitors);
        }
    }

    private static NativeBrightnessResult Unsupported(DisplayHardwareInfo display) =>
        new(false, "unsupported_hardware",
            "Monitor does not support DDC/CI brightness control (or DDC/CI is disabled in monitor settings).",
            Backend: "ddc_ci",
            DisplayId: display.DisplayId);

    private static NativeBrightnessResult MapWin32Error(int error, DisplayHardwareInfo display)
    {
        var uError = unchecked((uint)error);
        var isDdcUnsupported = error is 1 or 31 or 50 ||
                               (uError >= 0xC0262580u && uError <= 0xC02625FFu);
        if (isDdcUnsupported)
            return Unsupported(display);

        return new NativeBrightnessResult(false, "brightness_change_failed",
            "Windows could not change DDC/CI display brightness: " + new Win32Exception(error).Message,
            Backend: "ddc_ci",
            DisplayId: display.DisplayId);
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct Point(int x, int y)
    {
        public int X = x;
        public int Y = y;
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Auto)]
    private struct PhysicalMonitor
    {
        public nint Handle;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 128)] public string Description;
    }

    [DllImport("user32.dll", SetLastError = true)]
    private static extern nint MonitorFromPoint(Point point, uint flags);

    [DllImport("dxva2.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetNumberOfPhysicalMonitorsFromHMONITOR(nint monitor, out uint number);

    [DllImport("dxva2.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetPhysicalMonitorsFromHMONITOR(nint monitor, uint count, [Out] PhysicalMonitor[] physicalMonitors);

    [DllImport("dxva2.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetMonitorBrightness(nint monitor, out uint minimum, out uint current, out uint maximum);

    [DllImport("dxva2.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetMonitorBrightness(nint monitor, uint brightness);

    [DllImport("dxva2.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool DestroyPhysicalMonitor(nint monitor);

    private static void FreePhysicalMonitors(uint count, PhysicalMonitor[] monitors)
    {
        for (var index = 0; index < Math.Min(count, (uint)monitors.Length); index++)
            DestroyPhysicalMonitor(monitors[index].Handle);
    }
}

internal sealed class NativeDisplayBrightnessController(
    IDisplayEnumerator? displayEnumerator = null,
    IWmiBrightnessBackend? wmiBackend = null,
    IDdcCiBrightnessBackend? ddcCiBackend = null,
    int verifyDelayMs = 40)
{
    private const int VerificationTolerance = 2;

    private static readonly TimeSpan DisplayCacheTtl = TimeSpan.FromSeconds(5);
    private readonly IDisplayEnumerator _displays = displayEnumerator ?? new Win32DisplayEnumerator();
    private readonly IWmiBrightnessBackend _wmi = wmiBackend ?? new Win32WmiBrightnessBackend();
    private readonly IDdcCiBrightnessBackend _ddcCi = ddcCiBackend ?? new Win32DdcCiBrightnessBackend();
    private readonly object _cacheSync = new();
    private DateTimeOffset _cacheExpires;
    private IReadOnlyList<DisplayHardwareInfo>? _cachedDisplays;
    private IReadOnlyList<WmiMonitorInfo>? _cachedWmiMonitors;

    private (IReadOnlyList<DisplayHardwareInfo> Displays, IReadOnlyList<WmiMonitorInfo> WmiMonitors) GetHardwareSnapshot(bool forceRefresh = false)
    {
        lock (_cacheSync)
        {
            if (!forceRefresh && _cachedDisplays is not null && _cachedWmiMonitors is not null &&
                DateTimeOffset.UtcNow < _cacheExpires)
            {
                return (_cachedDisplays, _cachedWmiMonitors);
            }
        }

        var displays = _displays.EnumerateDisplays();
        var wmiMonitors = _wmi.ListActiveMonitors();
        lock (_cacheSync)
        {
            _cachedDisplays = displays;
            _cachedWmiMonitors = wmiMonitors;
            _cacheExpires = DateTimeOffset.UtcNow + DisplayCacheTtl;
        }
        return (displays, wmiMonitors);
    }

    private void InvalidateHardwareCache()
    {
        lock (_cacheSync)
        {
            _cacheExpires = DateTimeOffset.MinValue;
            _cachedDisplays = null;
            _cachedWmiMonitors = null;
        }
    }

    internal static string NormalizeDisplayId(string? raw)
    {
        if (string.IsNullOrWhiteSpace(raw))
            return string.Empty;

        var value = raw.Trim();
        if (value.StartsWith(@"\\?\", StringComparison.Ordinal))
            value = value[4..];

        // Interface path format: DISPLAY#IVOB429#5&2615a3d6&0&UID256#{guid}
        var guidIndex = value.IndexOf("#{", StringComparison.Ordinal);
        if (guidIndex > 0)
            value = value[..guidIndex];

        value = value.Replace('#', '\\');

        // WMI instance suffix format: DISPLAY\IVOB429\5&2615a3d6&0&UID256_0
        var lastSlash = value.LastIndexOf('\\');
        if (lastSlash >= 0 && lastSlash < value.Length - 1)
        {
            var tail = value[(lastSlash + 1)..];
            var underscore = tail.LastIndexOf('_');
            if (underscore > 0 && int.TryParse(tail[(underscore + 1)..], out _))
                value = value[..(lastSlash + 1 + underscore)];
        }

        return value.TrimEnd('\\');
    }

    internal static string ExtractHardwareId(string normalizedDisplayId)
    {
        var parts = normalizedDisplayId.Split('\\', StringSplitOptions.RemoveEmptyEntries);
        return parts.Length >= 2 && string.Equals(parts[0], "DISPLAY", StringComparison.OrdinalIgnoreCase)
            ? parts[1]
            : string.Empty;
    }

    internal static int SnapToWmiLevel(int percent, byte[]? levels)
    {
        var clamped = Math.Clamp(percent, 0, 100);
        if (levels is null || levels.Length == 0)
            return clamped;

        var best = (int)levels[0];
        var bestDiff = Math.Abs(best - clamped);
        for (var i = 1; i < levels.Length; i++)
        {
            var candidate = (int)levels[i];
            var diff = Math.Abs(candidate - clamped);
            if (diff < bestDiff)
            {
                best = candidate;
                bestDiff = diff;
            }
        }
        return best;
    }

    internal IReadOnlyList<ResolvedDisplayInfo> ListDisplays()
    {
        var (displays, wmiMonitors) = GetHardwareSnapshot(forceRefresh: true);
        return ResolveAssociations(displays, wmiMonitors, probeDdcCi: true);
    }

    internal NativeBrightnessResult GetBrightness(int displayIndex)
    {
        var (displays, wmiMonitors) = GetHardwareSnapshot();
        if (displayIndex < 0 || displayIndex >= displays.Count)
        {
            InvalidateHardwareCache();
            return new NativeBrightnessResult(false, "display_unavailable", "The requested display is not connected.");
        }

        var resolved = ResolveAssociations(displays, wmiMonitors, probeDdcCi: false)[displayIndex];

        if (resolved.WmiInstanceName is not null)
        {
            var wmiResult = _wmi.GetBrightness(resolved.WmiInstanceName);
            if (wmiResult.Success)
                return wmiResult with { DisplayId = resolved.Hardware.DisplayId };
            InvalidateHardwareCache();
        }

        var ddcResult = _ddcCi.GetBrightness(resolved.Hardware);
        if (ddcResult.Success)
            return ddcResult;

        if (resolved.WmiInstanceName is null && resolved.Hardware.Primary && wmiMonitors.Count == 1)
        {
            var fallbackWmi = _wmi.GetBrightness(wmiMonitors[0].InstanceName);
            if (fallbackWmi.Success)
                return fallbackWmi with { DisplayId = resolved.Hardware.DisplayId };
        }

        InvalidateHardwareCache();
        return ddcResult;
    }

    internal async Task<NativeBrightnessResult> SetBrightnessAsync(
        int displayIndex,
        int targetPercent,
        CancellationToken cancellationToken)
    {
        var clamped = Math.Clamp(targetPercent, 0, 100);
        var (displays, wmiMonitors) = GetHardwareSnapshot();
        if (displayIndex < 0 || displayIndex >= displays.Count)
        {
            InvalidateHardwareCache();
            return new NativeBrightnessResult(false, "display_unavailable", "The requested display is not connected.");
        }

        var resolved = ResolveAssociations(displays, wmiMonitors, probeDdcCi: false)[displayIndex];

        // 1. Prefer WMI for associated internal laptop displays.
        if (resolved.WmiInstanceName is not null)
        {
            var wmiInfo = wmiMonitors.FirstOrDefault(m =>
                string.Equals(m.InstanceName, resolved.WmiInstanceName, StringComparison.OrdinalIgnoreCase));
            var wmiSet = await SetAndVerifyWmiAsync(resolved.Hardware, resolved.WmiInstanceName, wmiInfo?.Levels, clamped, cancellationToken)
                .ConfigureAwait(false);
            if (!wmiSet.Success)
                InvalidateHardwareCache();
            return wmiSet;
        }

        // 2. Try DDC/CI for external monitors (and unassociated displays).
        var ddcProbe = _ddcCi.SetBrightness(resolved.Hardware, clamped);
        if (ddcProbe.Success)
        {
            var verified = await VerifyReadbackAsync(
                () => _ddcCi.GetBrightness(resolved.Hardware), clamped, cancellationToken).ConfigureAwait(false);
            if (verified.Success)
                return verified with { Backend = "ddc_ci", DisplayId = resolved.Hardware.DisplayId };
            InvalidateHardwareCache();
            return verified;
        }

        // 3. Primary-display fallback when DDC/CI fails and exactly one unmatched WMI panel exists.
        if (resolved.Hardware.Primary && wmiMonitors.Count == 1)
        {
            var claimed = ResolveAssociations(displays, wmiMonitors, probeDdcCi: false)
                .Any(d => string.Equals(d.WmiInstanceName, wmiMonitors[0].InstanceName, StringComparison.OrdinalIgnoreCase));
            if (!claimed)
            {
                var fallbackSet = await SetAndVerifyWmiAsync(
                    resolved.Hardware, wmiMonitors[0].InstanceName, wmiMonitors[0].Levels, clamped, cancellationToken)
                    .ConfigureAwait(false);
                if (!fallbackSet.Success)
                    InvalidateHardwareCache();
                return fallbackSet;
            }
        }

        InvalidateHardwareCache();
        return ddcProbe;
    }

    internal async Task<NativeBrightnessResult> AdjustBrightnessAsync(
        int displayIndex,
        int delta,
        CancellationToken cancellationToken)
    {
        var current = GetBrightness(displayIndex);
        if (!current.Success || current.Brightness is null)
            return current;

        var target = Math.Clamp(current.Brightness.Value + delta, 0, 100);
        return await SetBrightnessAsync(displayIndex, target, cancellationToken).ConfigureAwait(false);
    }

    private async Task<NativeBrightnessResult> SetAndVerifyWmiAsync(
        DisplayHardwareInfo hardware,
        string instanceName,
        byte[]? levels,
        int targetPercent,
        CancellationToken cancellationToken)
    {
        var expected = SnapToWmiLevel(targetPercent, levels);
        var setResult = _wmi.SetBrightness(instanceName, targetPercent, levels);
        if (!setResult.Success)
            return setResult with { DisplayId = hardware.DisplayId };

        var verified = await VerifyReadbackAsync(
            () => _wmi.GetBrightness(instanceName), expected, cancellationToken).ConfigureAwait(false);
        return verified.Success
            ? verified with { Backend = "wmi", DisplayId = hardware.DisplayId }
            : verified with { DisplayId = hardware.DisplayId };
    }

    private async Task<NativeBrightnessResult> VerifyReadbackAsync(
        Func<NativeBrightnessResult> readActual,
        int expected,
        CancellationToken cancellationToken)
    {
        var actual = readActual();
        if (actual.Success && actual.Brightness is { } first && Math.Abs(first - expected) <= VerificationTolerance)
            return actual;

        if (verifyDelayMs > 0)
            await Task.Delay(verifyDelayMs, cancellationToken).ConfigureAwait(false);

        actual = readActual();
        if (!actual.Success)
            return actual;

        if (actual.Brightness is { } confirmed && Math.Abs(confirmed - expected) <= VerificationTolerance)
            return actual;

        return new NativeBrightnessResult(
            false,
            "brightness_verification_failed",
            $"Expected brightness {expected}%, but display reported {actual.Brightness?.ToString() ?? "unknown"}% after update.",
            Brightness: actual.Brightness,
            Backend: actual.Backend,
            DisplayId: actual.DisplayId);
    }

    private List<ResolvedDisplayInfo> ResolveAssociations(
        IReadOnlyList<DisplayHardwareInfo> displays,
        IReadOnlyList<WmiMonitorInfo> wmiMonitors,
        bool probeDdcCi)
    {
        var matchedWmi = new string?[displays.Count];
        var usedWmi = new HashSet<string>(StringComparer.OrdinalIgnoreCase);

        // Pass 1: exact normalized instance path match.
        for (var i = 0; i < displays.Count; i++)
        {
            var normDisplay = NormalizeDisplayId(displays[i].DisplayId);
            if (normDisplay.Length == 0) continue;
            var hit = wmiMonitors.FirstOrDefault(w =>
                !usedWmi.Contains(w.InstanceName) &&
                string.Equals(NormalizeDisplayId(w.InstanceName), normDisplay, StringComparison.OrdinalIgnoreCase));
            if (hit is not null)
            {
                matchedWmi[i] = hit.InstanceName;
                usedWmi.Add(hit.InstanceName);
            }
        }

        // Pass 2: unique PnP hardware ID match among remaining unmatched WMI monitors.
        for (var i = 0; i < displays.Count; i++)
        {
            if (matchedWmi[i] is not null) continue;
            var hwId = ExtractHardwareId(NormalizeDisplayId(displays[i].DisplayId));
            if (hwId.Length == 0) continue;
            var candidates = wmiMonitors
                .Where(w => !usedWmi.Contains(w.InstanceName) &&
                            string.Equals(ExtractHardwareId(NormalizeDisplayId(w.InstanceName)), hwId, StringComparison.OrdinalIgnoreCase))
                .ToArray();
            if (candidates.Length == 1)
            {
                matchedWmi[i] = candidates[0].InstanceName;
                usedWmi.Add(candidates[0].InstanceName);
            }
        }

        var results = new List<ResolvedDisplayInfo>(displays.Count);
        for (var i = 0; i < displays.Count; i++)
        {
            var display = displays[i];
            if (matchedWmi[i] is { } wmiName)
            {
                var info = wmiMonitors.First(w => string.Equals(w.InstanceName, wmiName, StringComparison.OrdinalIgnoreCase));
                results.Add(new ResolvedDisplayInfo(display, "wmi", wmiName, true, info.CurrentBrightness));
                continue;
            }

            if (probeDdcCi)
            {
                var ddc = _ddcCi.GetBrightness(display);
                if (ddc.Success)
                {
                    results.Add(new ResolvedDisplayInfo(display, "ddc_ci", null, true, ddc.Brightness));
                    continue;
                }
                // Pass 3 (probe mode only): primary display fallback if single unmatched WMI panel exists.
                var remainingWmi = wmiMonitors.Where(w => !usedWmi.Contains(w.InstanceName)).ToArray();
                if (display.Primary && remainingWmi.Length == 1)
                {
                    usedWmi.Add(remainingWmi[0].InstanceName);
                    results.Add(new ResolvedDisplayInfo(display, "wmi", remainingWmi[0].InstanceName, true, remainingWmi[0].CurrentBrightness));
                    continue;
                }
                results.Add(new ResolvedDisplayInfo(display, "unsupported", null, false, null));
            }
            else
            {
                results.Add(new ResolvedDisplayInfo(display, "ddc_ci", null, true, null));
            }
        }
        return results;
    }
}
