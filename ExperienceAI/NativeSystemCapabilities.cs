using System.ComponentModel;
using System.IO;
using System.Net.NetworkInformation;
using System.Runtime.InteropServices;
using System.Text.Json;
using System.Windows.Forms;

namespace ExperienceAI;

internal sealed record NativeBrightnessResult(bool Success, string? ErrorCode = null, string? Message = null);

internal sealed class NativeSystemCapabilities
{
    private readonly Func<string, CancellationToken, Task<bool>> _approve;
    private readonly Func<int, int, NativeBrightnessResult> _setBrightness;

    internal NativeSystemCapabilities(
        Func<string, CancellationToken, Task<bool>> approve,
        Func<int, int, NativeBrightnessResult>? setBrightness = null)
    {
        _approve = approve;
        _setBrightness = setBrightness ?? SetHardwareBrightness;
    }

    internal async Task<CommandReply> GetStatusAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        try
        {
            if (!GetSystemTimes(out var idleBefore, out var kernelBefore, out var userBefore))
                throw new Win32Exception(Marshal.GetLastWin32Error());
            await Task.Delay(150, cancellationToken).ConfigureAwait(false);
            if (!GetSystemTimes(out var idleAfter, out var kernelAfter, out var userAfter))
                throw new Win32Exception(Marshal.GetLastWin32Error());
            cancellationToken.ThrowIfCancellationRequested();

            var memory = new MemoryStatus { Length = (uint)Marshal.SizeOf<MemoryStatus>() };
            if (!GlobalMemoryStatusEx(ref memory))
                throw new Win32Exception(Marshal.GetLastWin32Error());
            if (!GetSystemPowerStatus(out var power))
                throw new Win32Exception(Marshal.GetLastWin32Error());
            var networks = NetworkInterface.GetAllNetworkInterfaces()
                .Where(network => network.OperationalStatus == OperationalStatus.Up &&
                    network.NetworkInterfaceType is not (NetworkInterfaceType.Loopback or NetworkInterfaceType.Tunnel))
                .Select(network => new { name = network.Name, type = network.NetworkInterfaceType.ToString(), speed_bps = network.Speed })
                .ToArray();
            var adapters = GetDisplayAdapters();
            var drives = GetDrives();

            var idle = FileTimeValue(idleAfter) - FileTimeValue(idleBefore);
            var total = (FileTimeValue(kernelAfter) - FileTimeValue(kernelBefore)) +
                (FileTimeValue(userAfter) - FileTimeValue(userBefore));
            var cpuPercent = total == 0
                ? (double?)null
                : Math.Clamp(Math.Round(100d * (1d - (double)idle / total), 1), 0.0, 100.0);
            var batteryPercent = power.BatteryLifePercent == 255 ? (byte?)null : power.BatteryLifePercent;
            var batteryStatus = GetBatteryStatus(power);
            var batterySeconds = power.BatteryLifeTime == uint.MaxValue ? (uint?)null : power.BatteryLifeTime;
            var usedBytes = memory.TotalPhysical >= memory.AvailablePhysical
                ? memory.TotalPhysical - memory.AvailablePhysical
                : 0UL;
            var memoryUsedPercent = memory.TotalPhysical == 0
                ? (double?)null
                : Math.Round(100d * usedBytes / memory.TotalPhysical, 1);
            var memUsedDisplay = FormatBytes(usedBytes);
            var memAvailDisplay = FormatBytes(memory.AvailablePhysical);
            var memTotalDisplay = FormatBytes(memory.TotalPhysical);
            var data = new
            {
                os_version = Environment.OSVersion.Version.ToString(),
                cpu_percent = cpuPercent,
                memory_total_bytes = memory.TotalPhysical,
                memory_available_bytes = memory.AvailablePhysical,
                memory_used_bytes = usedBytes,
                memory_used_percent = memoryUsedPercent,
                memory_used_display = memUsedDisplay,
                memory_available_display = memAvailDisplay,
                memory_total_display = memTotalDisplay,
                gpu_adapters = adapters,
                gpu_status = adapters.Length == 0 ? "unsupported" : "available",
                battery_percent = batteryPercent,
                battery_status = batteryStatus,
                battery_seconds_remaining = batterySeconds,
                on_ac_power = power.ACLineStatus switch { 0 => false, 1 => true, _ => (bool?)null },
                drives,
                network_interfaces = networks
            };
            var parts = new List<string>
            {
                cpuPercent.HasValue ? $"CPU {cpuPercent.Value:0.#}%" : "CPU unavailable",
                memoryUsedPercent.HasValue
                    ? $"RAM {memUsedDisplay} / {memTotalDisplay} ({memoryUsedPercent.Value:0.#}%)"
                    : $"RAM {memUsedDisplay} / {memTotalDisplay}"
            };
            if (batteryPercent.HasValue && batteryStatus != "no_battery")
                parts.Add($"Battery {batteryPercent.Value}% ({batteryStatus})");
            if (drives.Length > 0)
            {
                var first = drives[0];
                parts.Add($"{first.name.TrimEnd('\\')} {first.free_display} free");
            }
            var summary = string.Join(", ", parts) + ".";
            return new CommandReply(command.Id, true, summary, Json(data));
        }
        catch (OperationCanceledException)
        {
            throw;
        }
        catch (Exception ex) when (ex is Win32Exception or NetworkInformationException)
        {
            return Failure(command, "Windows could not collect system status: " + ex.Message, "system_status_failed");
        }
    }

    internal CommandReply ListDisplays(RemoteCommand command)
    {
        var displays = Screen.AllScreens.Select((screen, index) => new
        {
            index,
            name = screen.DeviceName,
            screen.Bounds.X,
            screen.Bounds.Y,
            screen.Bounds.Width,
            screen.Bounds.Height,
            screen.Primary,
            bits_per_pixel = screen.BitsPerPixel,
            work_area = new
            {
                x = screen.WorkingArea.X,
                y = screen.WorkingArea.Y,
                width = screen.WorkingArea.Width,
                height = screen.WorkingArea.Height
            }
        }).ToArray();
        return new CommandReply(command.Id, true, "Displays listed.", Json(displays));
    }

    internal Task<CommandReply> SetBrightnessAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        cancellationToken.ThrowIfCancellationRequested();
        if (command.DisplayIndex is not (>= 0 and < 16) || command.Value is not (>= 0 and <= 100))
            return Task.FromResult(Failure(command, "display_index must be 0-15 and value must be 0-100.", "invalid_brightness_request"));

        var screens = Screen.AllScreens;
        if (command.DisplayIndex >= screens.Length)
            return Task.FromResult(Failure(command, "The requested display is not connected.", "display_unavailable"));

        // Brightness runs automatically in V3; only critical power actions require local approval.
        var result = _setBrightness(command.DisplayIndex.Value, command.Value.Value);
        if (!result.Success)
            return Task.FromResult(Failure(command, result.Message ?? "Brightness control is unsupported for this display.",
                result.ErrorCode ?? "unsupported_hardware"));
        return Task.FromResult(new CommandReply(command.Id, true, "Display brightness changed.",
            Json(new { display_index = command.DisplayIndex, value = command.Value })));
    }

    internal async Task<CommandReply> PowerAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var action = command.Operation?.ToLowerInvariant();
        if (action is not ("lock" or "sleep" or "restart" or "shutdown"))
            return Failure(command, "operation must be lock, sleep, restart, or shutdown.", "invalid_power_action");
        var approved = await _approve(
            $"Confirm the Windows {action} action. Unsaved work may be interrupted for restart or shutdown.",
            cancellationToken).ConfigureAwait(false);
        cancellationToken.ThrowIfCancellationRequested();
        if (!approved)
            return Failure(command, "The local user did not approve the power action.", "local_approval_denied");

        var succeeded = action switch
        {
            "lock" => LockWorkStation(),
            "sleep" => SetSuspendState(false, false, false),
            "restart" => InitiateSystemShutdownEx(null, null, 0, false, true, 0x80000000),
            "shutdown" => InitiateSystemShutdownEx(null, null, 0, false, false, 0x80000000),
            _ => false
        };
        if (!succeeded)
            return Failure(command, "Windows declined the power action: " + new Win32Exception(Marshal.GetLastWin32Error()).Message,
                "power_action_failed");
        return new CommandReply(command.Id, true, $"Windows accepted the {action} request.");
    }

    private static string GetBatteryStatus(PowerStatus power)
    {
        if ((power.BatteryFlag & 128) != 0 || power.BatteryLifePercent == 255)
            return "no_battery";
        if ((power.BatteryFlag & 8) != 0)
            return "charging";
        if (power.ACLineStatus == 1 && power.BatteryLifePercent >= 99)
            return "full";
        if (power.ACLineStatus == 1)
            return "charging";
        return "discharging";
    }

    internal static string FormatBytes(ulong bytes)
    {
        const double GiB = 1024.0 * 1024.0 * 1024.0;
        const double MiB = 1024.0 * 1024.0;
        if (bytes >= (ulong)GiB)
            return $"{bytes / GiB:0.#} GB";
        if (bytes >= (ulong)MiB)
            return $"{bytes / MiB:0} MB";
        return $"{Math.Max(1.0, bytes / 1024.0):0} KB";
    }

    internal static string FormatBytes(long bytes) =>
        bytes <= 0 ? "0 KB" : FormatBytes((ulong)bytes);

    private sealed record DriveSummary(
        string name,
        string label,
        string format,
        long total_bytes,
        long free_bytes,
        long used_bytes,
        string total_display,
        string free_display,
        string used_display,
        double used_percent);

    private static DriveSummary[] GetDrives()
    {
        var result = new List<DriveSummary>();
        foreach (var drive in DriveInfo.GetDrives())
        {
            try
            {
                if (drive.DriveType != DriveType.Fixed || !drive.IsReady)
                    continue;
                var total = drive.TotalSize;
                var free = drive.AvailableFreeSpace;
                var used = total >= free ? total - free : 0L;
                var usedPercent = total <= 0 ? 0.0 : Math.Round(100d * used / total, 1);
                result.Add(new DriveSummary(
                    drive.Name,
                    drive.VolumeLabel,
                    drive.DriveFormat,
                    total,
                    free,
                    used,
                    FormatBytes(total),
                    FormatBytes(free),
                    FormatBytes(used),
                    usedPercent));
            }
            catch (Exception ex) when (ex is IOException or UnauthorizedAccessException)
            {
            }
        }
        return result.ToArray();
    }

    private static string[] GetDisplayAdapters()
    {
        var adapters = new List<string>();
        for (uint index = 0; index < 32; index++)
        {
            var device = new DisplayDevice { Size = Marshal.SizeOf<DisplayDevice>() };
            if (!EnumDisplayDevices(null, index, ref device, 0))
                break;
            if (!string.IsNullOrWhiteSpace(device.DeviceString) &&
                !adapters.Contains(device.DeviceString, StringComparer.OrdinalIgnoreCase))
                adapters.Add(device.DeviceString.Trim());
        }
        return adapters.ToArray();
    }

    private static NativeBrightnessResult SetHardwareBrightness(int displayIndex, int value)
    {
        var screens = Screen.AllScreens;
        if (displayIndex < 0 || displayIndex >= screens.Length)
            return new NativeBrightnessResult(false, "display_unavailable", "The requested display is not connected.");
        var screen = screens[displayIndex];
        var center = new Point(
            screen.Bounds.Left + screen.Bounds.Width / 2,
            screen.Bounds.Top + screen.Bounds.Height / 2);
        var monitor = MonitorFromPoint(center, 2);
        if (monitor == 0 || !GetNumberOfPhysicalMonitorsFromHMONITOR(monitor, out var count) || count == 0)
            return new NativeBrightnessResult(false, "unsupported_hardware",
                "Brightness control is unsupported for this display.");

        var physicalMonitors = new PhysicalMonitor[count];
        try
        {
            if (!GetPhysicalMonitorsFromHMONITOR(monitor, count, physicalMonitors))
                return BrightnessFailure();
            var physical = physicalMonitors[0].Handle;
            if (!GetMonitorBrightness(physical, out var minimum, out _, out var maximum))
                return BrightnessFailure();
            if (maximum <= minimum)
                return new NativeBrightnessResult(false, "unsupported_hardware",
                    "This display does not expose a supported brightness control.");
            var level = minimum + (uint)Math.Round((maximum - minimum) * value / 100d);
            return SetMonitorBrightness(physical, level)
                ? new NativeBrightnessResult(true)
                : BrightnessFailure();
        }
        finally
        {
            FreePhysicalMonitors(count, physicalMonitors);
        }
    }

    private static NativeBrightnessResult BrightnessFailure()
    {
        var error = Marshal.GetLastWin32Error();
        return error is 1 or 50
            ? new NativeBrightnessResult(false, "unsupported_hardware",
                "Brightness control is unsupported by this display.")
            : new NativeBrightnessResult(false, "brightness_change_failed",
                "Windows could not change display brightness: " + new Win32Exception(error).Message);
    }

    private static ulong FileTimeValue(System.Runtime.InteropServices.ComTypes.FILETIME value) =>
        ((ulong)(uint)value.dwHighDateTime << 32) | (uint)value.dwLowDateTime;

    private static JsonElement Json<T>(T value) => JsonSerializer.SerializeToElement(value);

    private static CommandReply Failure(RemoteCommand command, string message, string code) =>
        new(command.Id, false, message, ErrorCode: code);

    [StructLayout(LayoutKind.Sequential)]
    private struct MemoryStatus
    {
        public uint Length;
        public uint MemoryLoad;
        public ulong TotalPhysical;
        public ulong AvailablePhysical;
        public ulong TotalPageFile;
        public ulong AvailablePageFile;
        public ulong TotalVirtual;
        public ulong AvailableVirtual;
        public ulong AvailableExtendedVirtual;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct PowerStatus
    {
        public byte ACLineStatus;
        public byte BatteryFlag;
        public byte BatteryLifePercent;
        public byte SystemStatusFlag;
        public uint BatteryLifeTime;
        public uint BatteryFullLifeTime;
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

    [DllImport("kernel32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetSystemTimes(
        out System.Runtime.InteropServices.ComTypes.FILETIME idle,
        out System.Runtime.InteropServices.ComTypes.FILETIME kernel,
        out System.Runtime.InteropServices.ComTypes.FILETIME user);

    [DllImport("kernel32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GlobalMemoryStatusEx(ref MemoryStatus status);

    [DllImport("kernel32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetSystemPowerStatus(out PowerStatus status);

    [DllImport("user32.dll", CharSet = CharSet.Auto, SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool EnumDisplayDevices(string? device, uint deviceNumber, ref DisplayDevice displayDevice, uint flags);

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

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool LockWorkStation();

    [DllImport("powrprof.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetSuspendState([MarshalAs(UnmanagedType.Bool)] bool hibernate,
        [MarshalAs(UnmanagedType.Bool)] bool forceCritical, [MarshalAs(UnmanagedType.Bool)] bool disableWakeEvent);

    [DllImport("advapi32.dll", CharSet = CharSet.Unicode, SetLastError = true, EntryPoint = "InitiateSystemShutdownExW")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool InitiateSystemShutdownEx(string? machineName, string? message, uint timeout,
        [MarshalAs(UnmanagedType.Bool)] bool forceAppsClosed, [MarshalAs(UnmanagedType.Bool)] bool rebootAfterShutdown,
        uint reason);
}
