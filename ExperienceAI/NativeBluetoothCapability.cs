using System.Runtime.InteropServices;
using System.Text.Json;
using Windows.Devices.Bluetooth;
using Windows.Devices.Enumeration;
using Windows.Devices.Radios;

namespace ExperienceAI;

internal sealed record BluetoothDeviceInfo(
    string Name,
    string Address,
    bool Connected,
    bool Remembered,
    bool Authenticated,
    string DeviceType,
    string Transport,
    DateTimeOffset? LastSeen);

internal sealed record BluetoothStatusSnapshot(
    string RadioState,
    IReadOnlyList<BluetoothDeviceInfo> Devices,
    string? ErrorCode = null,
    string? ErrorMessage = null);

internal sealed record BluetoothActionResult(
    bool Success,
    string Message,
    string? ErrorCode = null,
    string? RadioState = null);

internal interface IBluetoothBackend
{
    Task<BluetoothStatusSnapshot> GetStatusAsync(CancellationToken cancellationToken);
    Task<BluetoothActionResult> SetRadioStateAsync(bool enable, CancellationToken cancellationToken);
    Task<BluetoothActionResult> DisconnectDeviceAsync(string targetName, CancellationToken cancellationToken);
}

internal sealed class Win32BluetoothBackend : IBluetoothBackend
{
    private static readonly Guid[] DisconnectServiceGuids =
    [
        new("0000110B-0000-1000-8000-00805F9B34FB"), // AudioSink (A2DP)
        new("0000111E-0000-1000-8000-00805F9B34FB"), // HandsFree
        new("00001108-0000-1000-8000-00805F9B34FB"), // Headset
        new("00001124-0000-1000-8000-00805F9B34FB")  // HID
    ];

    public async Task<BluetoothStatusSnapshot> GetStatusAsync(CancellationToken cancellationToken)
    {
        cancellationToken.ThrowIfCancellationRequested();
        var radioState = await GetRadioStateAsync(cancellationToken).ConfigureAwait(false);
        var devices = new List<BluetoothDeviceInfo>();
        var seenAddresses = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
        var seenNames = new HashSet<string>(StringComparer.OrdinalIgnoreCase);

        foreach (var classic in EnumerateClassicDevices())
        {
            devices.Add(classic);
            if (!string.IsNullOrWhiteSpace(classic.Address))
                seenAddresses.Add(classic.Address);
            if (!string.IsNullOrWhiteSpace(classic.Name))
                seenNames.Add(classic.Name);
        }

        // Supplement with paired BLE devices; ignore errors so Classic enumeration still succeeds.
        try
        {
            var selector = BluetoothLEDevice.GetDeviceSelectorFromPairingState(true);
            var bleItems = await DeviceInformation.FindAllAsync(
                selector,
                ["System.Devices.Aep.IsConnected", "System.Devices.Aep.DeviceAddress"]);
            foreach (var item in bleItems)
            {
                cancellationToken.ThrowIfCancellationRequested();
                var name = item.Name?.Trim();
                if (string.IsNullOrWhiteSpace(name))
                    continue;
                var address = item.Properties.TryGetValue("System.Devices.Aep.DeviceAddress", out var addrObj)
                    ? NormalizeMac(addrObj?.ToString())
                    : string.Empty;
                var connected = item.Properties.TryGetValue("System.Devices.Aep.IsConnected", out var connObj) &&
                                connObj is bool isConn && isConn;
                if ((!string.IsNullOrEmpty(address) && seenAddresses.Contains(address)) || seenNames.Contains(name))
                    continue;

                devices.Add(new BluetoothDeviceInfo(
                    name,
                    address,
                    connected,
                    Remembered: true,
                    Authenticated: true,
                    DeviceType: "BLE",
                    Transport: "ble",
                    LastSeen: null));
                if (!string.IsNullOrEmpty(address))
                    seenAddresses.Add(address);
                seenNames.Add(name);
            }
        }
        catch (Exception ex) when (ex is COMException or InvalidOperationException or UnauthorizedAccessException)
        {
        }

        devices.Sort((a, b) =>
        {
            var byConn = b.Connected.CompareTo(a.Connected);
            return byConn != 0 ? byConn : string.Compare(a.Name, b.Name, StringComparison.OrdinalIgnoreCase);
        });

        return new BluetoothStatusSnapshot(radioState, devices);
    }

    public async Task<BluetoothActionResult> SetRadioStateAsync(bool enable, CancellationToken cancellationToken)
    {
        try
        {
            cancellationToken.ThrowIfCancellationRequested();
            var radios = await Radio.GetRadiosAsync();
            var btRadio = radios.FirstOrDefault(r => r.Kind == RadioKind.Bluetooth);
            if (btRadio is null)
                return new BluetoothActionResult(false, "No Bluetooth radio is available on this PC.", "bluetooth_unavailable", "unavailable");

            var desired = enable ? RadioState.On : RadioState.Off;
            var status = await btRadio.SetStateAsync(desired);
            if (status != RadioAccessStatus.Allowed)
                return new BluetoothActionResult(false, $"Windows denied Bluetooth toggle ({status}).", "bluetooth_access_denied", btRadio.State.ToString().ToLowerInvariant());

            var finalState = btRadio.State == RadioState.On ? "on" : btRadio.State == RadioState.Off ? "off" : btRadio.State.ToString().ToLowerInvariant();
            return new BluetoothActionResult(true, enable ? "Bluetooth turned on." : "Bluetooth turned off.", RadioState: finalState);
        }
        catch (Exception ex) when (ex is COMException or UnauthorizedAccessException or InvalidOperationException)
        {
            return new BluetoothActionResult(false, "Windows could not change Bluetooth state: " + ex.Message, "bluetooth_toggle_failed");
        }
    }

    public Task<BluetoothActionResult> DisconnectDeviceAsync(string targetName, CancellationToken cancellationToken)
    {
        cancellationToken.ThrowIfCancellationRequested();
        var needle = targetName.Trim();
        var matched = EnumerateClassicDevicesRaw().FirstOrDefault(d =>
            !string.IsNullOrWhiteSpace(d.szName) &&
            d.szName.Contains(needle, StringComparison.OrdinalIgnoreCase));

        if (matched.Address == 0)
            return Task.FromResult(new BluetoothActionResult(false, $"No paired Bluetooth device matched '{needle}'.", "bluetooth_device_not_found"));

        if (matched.fConnected == 0)
            return Task.FromResult(new BluetoothActionResult(true, $"{matched.szName} is already disconnected."));

        var radioParams = new BluetoothFindRadioParams { dwSize = (uint)Marshal.SizeOf<BluetoothFindRadioParams>() };
        var findRadio = BluetoothFindFirstRadio(ref radioParams, out var radioHandle);
        if (findRadio == 0 || radioHandle == 0)
            return Task.FromResult(new BluetoothActionResult(false, "No local Bluetooth radio handle is available.", "bluetooth_unavailable"));

        try
        {
            var disabledAny = false;
            var deviceCopy = matched;
            foreach (var guid in DisconnectServiceGuids)
            {
                var service = guid;
                var result = BluetoothSetServiceState(radioHandle, ref deviceCopy, ref service, 0); // BLUETOOTH_SERVICE_DISABLE
                if (result == 0)
                    disabledAny = true;
            }

            if (!disabledAny)
                return Task.FromResult(new BluetoothActionResult(false,
                    $"Windows could not disconnect services for {matched.szName}.", "bluetooth_disconnect_unsupported"));

            var after = EnumerateClassicDevicesRaw().FirstOrDefault(d => d.Address == matched.Address);
            var stillConnected = after.Address != 0 && after.fConnected != 0;
            return stillConnected
                ? Task.FromResult(new BluetoothActionResult(false,
                    $"Requested disconnect for {matched.szName}, but it is still connected.", "bluetooth_still_connected"))
                : Task.FromResult(new BluetoothActionResult(true, $"Disconnected {matched.szName}."));
        }
        finally
        {
            _ = CloseHandle(radioHandle);
            _ = BluetoothFindRadioClose(findRadio);
        }
    }

    private static async Task<string> GetRadioStateAsync(CancellationToken cancellationToken)
    {
        try
        {
            cancellationToken.ThrowIfCancellationRequested();
            var radios = await Radio.GetRadiosAsync();
            var btRadio = radios.FirstOrDefault(r => r.Kind == RadioKind.Bluetooth);
            if (btRadio is null)
                return "unavailable";
            return btRadio.State switch
            {
                RadioState.On => "on",
                RadioState.Off => "off",
                RadioState.Disabled => "disabled",
                _ => "unknown"
            };
        }
        catch (Exception ex) when (ex is COMException or UnauthorizedAccessException or InvalidOperationException)
        {
            return "unknown";
        }
    }

    private static List<BluetoothDeviceInfo> EnumerateClassicDevices()
    {
        var list = new List<BluetoothDeviceInfo>();
        foreach (var raw in EnumerateClassicDevicesRaw())
        {
            var name = raw.szName?.Trim() ?? string.Empty;
            if (name.Length == 0)
                continue;
            list.Add(new BluetoothDeviceInfo(
                name,
                FormatAddress(raw.Address),
                raw.fConnected != 0,
                raw.fRemembered != 0,
                raw.fAuthenticated != 0,
                ClassifyDevice(raw.ulClassofDevice),
                "classic",
                ToDateTimeOffset(raw.stLastSeen)));
        }
        return list;
    }

    private static List<BluetoothDeviceInfoNative> EnumerateClassicDevicesRaw()
    {
        var results = new List<BluetoothDeviceInfoNative>();
        var search = new BluetoothDeviceSearchParams
        {
            dwSize = (uint)Marshal.SizeOf<BluetoothDeviceSearchParams>(),
            fReturnAuthenticated = 1,
            fReturnRemembered = 1,
            fReturnUnknown = 0,
            fReturnConnected = 1,
            fIssueInquiry = 0,
            cTimeoutMultiplier = 0,
            hRadio = 0
        };
        var device = new BluetoothDeviceInfoNative
        {
            dwSize = (uint)Marshal.SizeOf<BluetoothDeviceInfoNative>()
        };
        var handle = BluetoothFindFirstDevice(ref search, ref device);
        if (handle == 0)
            return results;
        try
        {
            do
            {
                results.Add(device);
                device = new BluetoothDeviceInfoNative
                {
                    dwSize = (uint)Marshal.SizeOf<BluetoothDeviceInfoNative>()
                };
            } while (BluetoothFindNextDevice(handle, ref device));
        }
        finally
        {
            _ = BluetoothFindDeviceClose(handle);
        }
        return results;
    }

    private static string FormatAddress(ulong address)
    {
        if (address == 0) return string.Empty;
        var bytes = BitConverter.GetBytes(address);
        return $"{bytes[5]:X2}:{bytes[4]:X2}:{bytes[3]:X2}:{bytes[2]:X2}:{bytes[1]:X2}:{bytes[0]:X2}";
    }

    private static string NormalizeMac(string? raw)
    {
        if (string.IsNullOrWhiteSpace(raw)) return string.Empty;
        return raw.Trim().Replace('-', ':').ToUpperInvariant();
    }

    private static string ClassifyDevice(uint cod)
    {
        var major = (cod >> 8) & 0x1F;
        return major switch
        {
            1 => "Computer",
            2 => "Phone",
            4 => ((cod >> 2) & 0x3F) switch
            {
                1 or 2 or 6 => "Headphones",
                _ => "Audio"
            },
            5 => ((cod >> 6) & 0x03) switch
            {
                1 => "Keyboard",
                2 => "Mouse",
                _ => "Peripheral"
            },
            _ => "Bluetooth"
        };
    }

    private static DateTimeOffset? ToDateTimeOffset(SystemTime st)
    {
        if (st.Year < 2000 || st.Month is < 1 or > 12 || st.Day is < 1 or > 31)
            return null;
        try
        {
            return new DateTimeOffset(st.Year, st.Month, st.Day, st.Hour, st.Minute, st.Second, TimeSpan.Zero);
        }
        catch (ArgumentOutOfRangeException)
        {
            return null;
        }
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct SystemTime
    {
        public ushort Year, Month, DayOfWeek, Day, Hour, Minute, Second, Milliseconds;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct BluetoothFindRadioParams
    {
        public uint dwSize;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct BluetoothDeviceSearchParams
    {
        public uint dwSize;
        public int fReturnAuthenticated;
        public int fReturnRemembered;
        public int fReturnUnknown;
        public int fReturnConnected;
        public int fIssueInquiry;
        public byte cTimeoutMultiplier;
        public nint hRadio;
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct BluetoothDeviceInfoNative
    {
        public uint dwSize;
        public ulong Address;
        public uint ulClassofDevice;
        public int fConnected;
        public int fRemembered;
        public int fAuthenticated;
        public SystemTime stLastSeen;
        public SystemTime stLastUsed;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 248)]
        public string szName;
    }

    [DllImport("BluetoothAPIs.dll", SetLastError = true)]
    private static extern nint BluetoothFindFirstDevice(ref BluetoothDeviceSearchParams pbtsp, ref BluetoothDeviceInfoNative pbtdi);

    [DllImport("BluetoothAPIs.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool BluetoothFindNextDevice(nint hFind, ref BluetoothDeviceInfoNative pbtdi);

    [DllImport("BluetoothAPIs.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool BluetoothFindDeviceClose(nint hFind);

    [DllImport("BluetoothAPIs.dll", SetLastError = true)]
    private static extern nint BluetoothFindFirstRadio(ref BluetoothFindRadioParams pbtfrp, out nint phRadio);

    [DllImport("BluetoothAPIs.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool BluetoothFindRadioClose(nint hFind);

    [DllImport("BluetoothAPIs.dll", SetLastError = true)]
    private static extern uint BluetoothSetServiceState(nint hRadio, ref BluetoothDeviceInfoNative pbtdi, ref Guid pGuidService, uint dwServiceFlags);

    [DllImport("kernel32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool CloseHandle(nint hObject);
}

internal sealed class NativeBluetoothCapability(IBluetoothBackend? backend = null)
{
    private readonly IBluetoothBackend _backend = backend ?? new Win32BluetoothBackend();

    internal async Task<CommandReply> ExecuteAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var operation = command.Operation?.Trim().ToLowerInvariant();
        if (string.IsNullOrEmpty(operation))
            operation = "status";

        switch (operation)
        {
            case "status":
            case "list":
                return await GetStatusReplyAsync(command, cancellationToken).ConfigureAwait(false);
            case "device_status":
                return await GetDeviceStatusReplyAsync(command, cancellationToken).ConfigureAwait(false);
            case "enable":
            case "on":
                return ToReply(command, await _backend.SetRadioStateAsync(true, cancellationToken).ConfigureAwait(false));
            case "disable":
            case "off":
                return ToReply(command, await _backend.SetRadioStateAsync(false, cancellationToken).ConfigureAwait(false));
            case "disconnect":
                if (string.IsNullOrWhiteSpace(command.Target))
                    return Failure(command, "target must name a paired Bluetooth device.", "invalid_bluetooth_target");
                return ToReply(command, await _backend.DisconnectDeviceAsync(command.Target, cancellationToken).ConfigureAwait(false));
            default:
                return Failure(command,
                    "operation must be status, list, device_status, enable, disable, or disconnect.",
                    "invalid_bluetooth_operation");
        }
    }

    private async Task<CommandReply> GetStatusReplyAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var snapshot = await _backend.GetStatusAsync(cancellationToken).ConfigureAwait(false);
        if (!string.IsNullOrEmpty(snapshot.ErrorCode))
            return Failure(command, snapshot.ErrorMessage ?? "Bluetooth status unavailable.", snapshot.ErrorCode);

        var connected = snapshot.Devices.Where(d => d.Connected).ToArray();
        var disconnected = snapshot.Devices.Where(d => !d.Connected).ToArray();

        string summary;
        if (string.Equals(snapshot.RadioState, "unavailable", StringComparison.OrdinalIgnoreCase))
        {
            summary = "No Bluetooth radio is available on this PC.";
        }
        else if (string.Equals(snapshot.RadioState, "off", StringComparison.OrdinalIgnoreCase))
        {
            summary = disconnected.Length > 0
                ? $"Bluetooth is off. {disconnected.Length} paired device(s) disconnected."
                : "Bluetooth is off.";
        }
        else if (connected.Length > 0)
        {
            var names = string.Join(", ", connected.Take(3).Select(d => d.Name));
            if (connected.Length > 3)
                names += $" +{connected.Length - 3} more";
            summary = disconnected.Length > 0
                ? $"Bluetooth is {snapshot.RadioState}. Connected: {names}. {disconnected.Length} disconnected."
                : $"Bluetooth is {snapshot.RadioState}. Connected: {names}.";
        }
        else
        {
            summary = snapshot.Devices.Count > 0
                ? $"Bluetooth is {snapshot.RadioState}. No devices connected ({snapshot.Devices.Count} paired)."
                : $"Bluetooth is {snapshot.RadioState}. No paired devices.";
        }

        return new CommandReply(
            command.Id,
            true,
            summary,
            JsonSerializer.SerializeToElement(new
            {
                radio_state = snapshot.RadioState,
                connected_count = connected.Length,
                disconnected_count = disconnected.Length,
                total_paired = snapshot.Devices.Count,
                connected_devices = connected.Select(d => d.Name).ToArray(),
                disconnected_devices = disconnected.Select(d => d.Name).ToArray(),
                devices = snapshot.Devices
            }));
    }

    private async Task<CommandReply> GetDeviceStatusReplyAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var target = command.Target?.Trim();
        if (string.IsNullOrWhiteSpace(target))
            return Failure(command, "target must name a paired Bluetooth device.", "invalid_bluetooth_target");

        var snapshot = await _backend.GetStatusAsync(cancellationToken).ConfigureAwait(false);
        if (!string.IsNullOrEmpty(snapshot.ErrorCode))
            return Failure(command, snapshot.ErrorMessage ?? "Bluetooth status unavailable.", snapshot.ErrorCode);

        var match = snapshot.Devices.FirstOrDefault(d =>
            d.Name.Contains(target, StringComparison.OrdinalIgnoreCase));
        if (match is null)
            return Failure(command, $"No paired Bluetooth device matched '{target}'.", "bluetooth_device_not_found");

        var message = match.Connected
            ? $"{match.Name} is connected."
            : $"{match.Name} is disconnected.";
        return new CommandReply(
            command.Id,
            true,
            message,
            JsonSerializer.SerializeToElement(new
            {
                radio_state = snapshot.RadioState,
                device = match
            }));
    }

    private static CommandReply ToReply(RemoteCommand command, BluetoothActionResult result) =>
        result.Success
            ? new CommandReply(command.Id, true, result.Message,
                result.RadioState is null ? null : JsonSerializer.SerializeToElement(new { radio_state = result.RadioState }))
            : Failure(command, result.Message, result.ErrorCode ?? "bluetooth_action_failed");

    private static CommandReply Failure(RemoteCommand command, string message, string code) =>
        new(command.Id, false, message, ErrorCode: code);
}
