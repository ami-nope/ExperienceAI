using System.ComponentModel;
using System.IO;
using System.Net.NetworkInformation;
using System.Runtime.InteropServices;
using System.Text.Json;
using System.Windows.Forms;

namespace ExperienceAI;

internal sealed record NativeBrightnessResult(
    bool Success,
    string? ErrorCode = null,
    string? Message = null,
    int? Brightness = null,
    string? Backend = null,
    string? DisplayId = null);

internal sealed class NativeSystemCapabilities
{
    private readonly Func<string, CancellationToken, Task<bool>> _approve;
    private readonly Func<int, int, NativeBrightnessResult>? _setBrightnessOverride;
    private readonly NativeDisplayBrightnessController _brightnessController;
    private readonly Func<string, bool> _executePowerAction;

    internal NativeSystemCapabilities(
        Func<string, CancellationToken, Task<bool>> approve,
        Func<int, int, NativeBrightnessResult>? setBrightness = null,
        NativeDisplayBrightnessController? brightnessController = null,
        Func<string, bool>? executePowerAction = null)
    {
        _approve = approve;
        _setBrightnessOverride = setBrightness;
        _brightnessController = brightnessController ?? new NativeDisplayBrightnessController();
        _executePowerAction = executePowerAction ?? ExecuteWindowsPowerAction;
    }

    internal async Task<CommandReply> GetStatusAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        try
        {
            if (!GetSystemTimes(out var idleBefore, out var kernelBefore, out var userBefore))
                throw new Win32Exception(Marshal.GetLastWin32Error());
            await Task.Delay(80, cancellationToken).ConfigureAwait(false);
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
            if (networks.Length > 0)
            {
                var primaryNet = networks[0];
                parts.Add($"{primaryNet.name} {FormatSpeed(primaryNet.speed_bps)}");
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
        var displays = _brightnessController.ListDisplays().Select(item => new
        {
            index = item.Hardware.Index,
            name = item.Hardware.DeviceName,
            display_id = item.Hardware.DisplayId,
            friendly_name = item.Hardware.FriendlyName,
            item.Hardware.Bounds.X,
            item.Hardware.Bounds.Y,
            item.Hardware.Bounds.Width,
            item.Hardware.Bounds.Height,
            item.Hardware.Primary,
            bits_per_pixel = item.Hardware.BitsPerPixel,
            work_area = new
            {
                x = item.Hardware.WorkArea.X,
                y = item.Hardware.WorkArea.Y,
                width = item.Hardware.WorkArea.Width,
                height = item.Hardware.WorkArea.Height
            },
            backend = item.Backend,
            supports_brightness = item.SupportsBrightness,
            current_brightness = item.CurrentBrightness
        }).ToArray();
        return new CommandReply(command.Id, true, $"{displays.Length} display(s) listed.", Json(displays));
    }

    internal Task<CommandReply> GetBrightnessAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        cancellationToken.ThrowIfCancellationRequested();
        var displayIndex = command.DisplayIndex ?? 0;
        if (displayIndex is < 0 or >= 16)
            return Task.FromResult(Failure(command, "display_index must be 0-15.", "invalid_brightness_request"));

        var result = _brightnessController.GetBrightness(displayIndex);
        if (!result.Success)
            return Task.FromResult(Failure(command, result.Message ?? "Brightness control is unsupported for this display.",
                result.ErrorCode ?? "unsupported_hardware"));

        var backendLabel = FormatBackend(result.Backend);
        return Task.FromResult(new CommandReply(
            command.Id,
            true,
            $"Display {displayIndex + 1} brightness is {result.Brightness}% ({backendLabel}).",
            Json(new
            {
                display_index = displayIndex,
                display_id = result.DisplayId,
                brightness = result.Brightness,
                backend = result.Backend
            })));
    }

    internal async Task<CommandReply> SetBrightnessAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        cancellationToken.ThrowIfCancellationRequested();
        if (command.DisplayIndex is not (>= 0 and < 16) || command.Value is not (>= 0 and <= 100))
            return Failure(command, "display_index must be 0-15 and value must be 0-100.", "invalid_brightness_request");

        var displayIndex = command.DisplayIndex.Value;
        var targetValue = command.Value.Value;

        if (_setBrightnessOverride is not null)
        {
            var screens = Screen.AllScreens;
            if (displayIndex >= screens.Length)
                return Failure(command, "The requested display is not connected.", "display_unavailable");
            var overridden = _setBrightnessOverride(displayIndex, targetValue);
            if (!overridden.Success)
                return Failure(command, overridden.Message ?? "Brightness control is unsupported for this display.",
                    overridden.ErrorCode ?? "unsupported_hardware");
            return new CommandReply(command.Id, true, $"Display {displayIndex + 1} brightness set to {targetValue}%.",
                Json(new { display_index = displayIndex, value = targetValue, brightness = targetValue }));
        }

        // Brightness runs automatically in V3; only critical power actions require local approval.
        var result = await _brightnessController.SetBrightnessAsync(displayIndex, targetValue, cancellationToken)
            .ConfigureAwait(false);
        if (!result.Success)
            return Failure(command, result.Message ?? "Brightness control is unsupported for this display.",
                result.ErrorCode ?? "unsupported_hardware");

        var actual = result.Brightness ?? targetValue;
        var backendLabel = FormatBackend(result.Backend);
        return new CommandReply(
            command.Id,
            true,
            $"Display {displayIndex + 1} brightness set to {actual}% via {backendLabel}.",
            Json(new
            {
                display_index = displayIndex,
                display_id = result.DisplayId,
                value = targetValue,
                brightness = actual,
                backend = result.Backend,
                verified = true
            }));
    }

    internal async Task<CommandReply> AdjustBrightnessAsync(RemoteCommand command, bool increase, CancellationToken cancellationToken)
    {
        cancellationToken.ThrowIfCancellationRequested();
        var displayIndex = command.DisplayIndex ?? 0;
        var step = command.Value ?? 10;
        if (displayIndex is < 0 or >= 16)
            return Failure(command, "display_index must be 0-15.", "invalid_brightness_request");
        if (step is < 1 or > 100)
            return Failure(command, "value must be 1-100 for brightness_up/brightness_down.", "invalid_brightness_request");

        var delta = increase ? step : -step;
        var result = await _brightnessController.AdjustBrightnessAsync(displayIndex, delta, cancellationToken)
            .ConfigureAwait(false);
        if (!result.Success)
            return Failure(command, result.Message ?? "Brightness control is unsupported for this display.",
                result.ErrorCode ?? "unsupported_hardware");

        var backendLabel = FormatBackend(result.Backend);
        return new CommandReply(
            command.Id,
            true,
            $"Display {displayIndex + 1} brightness set to {result.Brightness}% via {backendLabel}.",
            Json(new
            {
                display_index = displayIndex,
                display_id = result.DisplayId,
                brightness = result.Brightness,
                backend = result.Backend,
                verified = true
            }));
    }

    private static string FormatBackend(string? backend) => backend switch
    {
        "wmi" => "WMI",
        "ddc_ci" => "DDC/CI",
        _ => "native"
    };

    internal async Task<CommandReply> PowerAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var action = command.Operation?.ToLowerInvariant();
        if (action is not ("lock" or "sleep" or "restart" or "shutdown"))
            return Failure(command, "operation must be lock, sleep, restart, or shutdown.", "invalid_power_action");

        // Only restart and shutdown require explicit local approval; lock and sleep run automatically.
        if (action is "restart" or "shutdown")
        {
            var approved = await _approve(
                $"Confirm the Windows {action} action. Unsaved work may be interrupted.",
                cancellationToken).ConfigureAwait(false);
            cancellationToken.ThrowIfCancellationRequested();
            if (!approved)
                return Failure(command, "The local user did not approve the power action.", "local_approval_denied");
        }
        else
        {
            cancellationToken.ThrowIfCancellationRequested();
        }

        var succeeded = _executePowerAction(action);
        if (!succeeded)
            return Failure(command, "Windows declined the power action: " + new Win32Exception(Marshal.GetLastWin32Error()).Message,
                "power_action_failed");
        return new CommandReply(command.Id, true, $"Windows accepted the {action} request.");
    }

    private static bool ExecuteWindowsPowerAction(string action) => action switch
    {
        "lock" => LockWorkStation(),
        "sleep" => SetSuspendState(false, false, false),
        "restart" => InitiateSystemShutdownEx(null, null, 0, false, true, 0x80000000),
        "shutdown" => InitiateSystemShutdownEx(null, null, 0, false, false, 0x80000000),
        _ => false
    };

    internal static string FormatSpeed(long bitsPerSecond)
    {
        if (bitsPerSecond >= 1_000_000_000)
            return $"{bitsPerSecond / 1_000_000_000.0:0.#} Gbps";
        if (bitsPerSecond >= 1_000_000)
            return $"{bitsPerSecond / 1_000_000.0:0.#} Mbps";
        if (bitsPerSecond >= 1_000)
            return $"{bitsPerSecond / 1_000.0:0.#} Kbps";
        return $"{Math.Max(0, bitsPerSecond)} bps";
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
