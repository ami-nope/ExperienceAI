using System.Drawing;
using System.Drawing.Imaging;
using System.IO;
using System.Runtime.InteropServices;
using System.Text.Json;
using System.Text.RegularExpressions;
using System.Windows;
using System.Windows.Forms;

namespace ExperienceAI;

internal interface IScreenshotBackend
{
    WindowBounds GetFullscreenBounds();
    WindowBounds GetWindowCaptureBounds(nint hwnd);
    byte[] CaptureRegionPng(WindowBounds bounds);
    bool CopyPngToClipboard(byte[] pngBytes);
}

internal sealed class Win32ScreenshotBackend : IScreenshotBackend
{
    private const int DwmwaExtendedFrameBounds = 9;

    public WindowBounds GetFullscreenBounds()
    {
        var bounds = Screen.PrimaryScreen?.Bounds ?? SystemInformation.VirtualScreen;
        return new WindowBounds(bounds.X, bounds.Y, Math.Max(0, bounds.Width), Math.Max(0, bounds.Height));
    }

    public WindowBounds GetWindowCaptureBounds(nint hwnd)
    {
        WindowBounds raw;
        if (hwnd != 0 &&
            DwmGetWindowAttribute(hwnd, DwmwaExtendedFrameBounds, out var dwmRect, Marshal.SizeOf<RectNative>()) == 0 &&
            dwmRect.Right > dwmRect.Left && dwmRect.Bottom > dwmRect.Top)
        {
            raw = new WindowBounds(
                dwmRect.Left,
                dwmRect.Top,
                dwmRect.Right - dwmRect.Left,
                dwmRect.Bottom - dwmRect.Top);
        }
        else
        {
            raw = DesktopWindows.GetBounds(hwnd);
        }

        var virtualScreen = SystemInformation.VirtualScreen;
        var rect = Rectangle.Intersect(
            new Rectangle(raw.X, raw.Y, raw.Width, raw.Height),
            virtualScreen);
        return new WindowBounds(rect.X, rect.Y, Math.Max(0, rect.Width), Math.Max(0, rect.Height));
    }

    public byte[] CaptureRegionPng(WindowBounds bounds)
    {
        if (bounds.Width <= 0 || bounds.Height <= 0)
            throw new InvalidOperationException("Capture area has invalid dimensions.");

        using var bitmap = new Bitmap(bounds.Width, bounds.Height, PixelFormat.Format32bppArgb);
        using (var graphics = Graphics.FromImage(bitmap))
        {
            graphics.CopyFromScreen(
                bounds.X,
                bounds.Y,
                0,
                0,
                new System.Drawing.Size(bounds.Width, bounds.Height),
                CopyPixelOperation.SourceCopy);
        }

        using var stream = new MemoryStream();
        bitmap.Save(stream, ImageFormat.Png);
        return stream.ToArray();
    }

    public bool CopyPngToClipboard(byte[] pngBytes)
    {
        try
        {
            var dispatcher = System.Windows.Application.Current?.Dispatcher;
            if (dispatcher is not null && !dispatcher.CheckAccess())
            {
                return dispatcher.Invoke(() => SetClipboardImage(pngBytes));
            }
            if (Thread.CurrentThread.GetApartmentState() == ApartmentState.STA)
            {
                return SetClipboardImage(pngBytes);
            }

            var copied = false;
            Exception? error = null;
            var sta = new Thread(() =>
            {
                try
                {
                    copied = SetClipboardImage(pngBytes);
                }
                catch (Exception ex)
                {
                    error = ex;
                }
            })
            {
                IsBackground = true
            };
            sta.SetApartmentState(ApartmentState.STA);
            sta.Start();
            sta.Join(TimeSpan.FromSeconds(3));
            return error is null && copied;
        }
        catch (Exception ex) when (ex is ExternalException or InvalidOperationException or ThreadStateException)
        {
            return false;
        }
    }

    private static bool SetClipboardImage(byte[] pngBytes)
    {
        using var stream = new MemoryStream(pngBytes);
        using var image = Image.FromStream(stream);
        using var bitmap = new Bitmap(image);
        System.Windows.Forms.Clipboard.SetImage(bitmap);
        return true;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct RectNative
    {
        public int Left;
        public int Top;
        public int Right;
        public int Bottom;
    }

    [DllImport("dwmapi.dll")]
    private static extern int DwmGetWindowAttribute(nint hwnd, int attribute, out RectNative rect, int size);
}

internal sealed class NativeScreenshotCapability(
    NativeSettingsStore settings,
    NativeWindowManager windows,
    IScreenshotBackend? backend = null)
{
    private static readonly Regex SafeFileToken = new("[^A-Za-z0-9_-]+", RegexOptions.Compiled);
    private readonly IScreenshotBackend _backend = backend ?? new Win32ScreenshotBackend();

    internal async Task<CommandReply> CaptureAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        cancellationToken.ThrowIfCancellationRequested();
        var hasApp = !string.IsNullOrWhiteSpace(command.App);
        var hasTitle = !string.IsNullOrWhiteSpace(command.WindowTitle);
        var isAppWise = hasApp || hasTitle;

        WindowBounds bounds;
        string? capturedApp = null;
        string? capturedTitle = null;
        string mode;
        long? activationMs = null;

        if (isAppWise)
        {
            mode = "window";
            var target = windows.FindMatchingWindow(command.App, command.WindowTitle);
            if (target is null)
            {
                var label = command.App?.Trim() ?? command.WindowTitle?.Trim() ?? "application";
                return Failure(command, $"No visible window found for {label}.", "window_unavailable");
            }

            var wasMinimized = windows.IsMinimized(target.Root.Handle);
            var activation = await windows.ActivateAndVerifyAsync(
                target, TimeSpan.FromMilliseconds(800), cancellationToken).ConfigureAwait(false);
            activationMs = activation.ActivationMs;
            if (!activation.Focused)
            {
                return new CommandReply(
                    command.Id,
                    false,
                    activation.Message ?? "Could not bring target window to the foreground.",
                    ErrorCode: activation.ErrorCode ?? "foreground_unavailable",
                    WindowActivationMs: activationMs);
            }

            if (wasMinimized || activationMs > 10)
                await Task.Delay(60, cancellationToken).ConfigureAwait(false);

            bounds = _backend.GetWindowCaptureBounds(target.Root.Handle);
            capturedApp = NativeWindowManager.ResolveAppId(target) ?? (target.Content ?? target.Root).ProcessName;
            capturedTitle = target.Title;
            if (bounds.Width <= 0 || bounds.Height <= 0)
                return Failure(command, $"Could not read screen area for {capturedApp}.", "screenshot_bounds_invalid");
        }
        else
        {
            mode = "fullscreen";
            bounds = _backend.GetFullscreenBounds();
            if (bounds.Width <= 0 || bounds.Height <= 0)
                return Failure(command, "Windows reported invalid screen bounds.", "screenshot_bounds_invalid");
        }

        cancellationToken.ThrowIfCancellationRequested();

        byte[] pngBytes;
        try
        {
            pngBytes = _backend.CaptureRegionPng(bounds);
        }
        catch (Exception ex) when (ex is System.ComponentModel.Win32Exception or InvalidOperationException or ExternalException)
        {
            return Failure(command, "Could not capture screenshot: " + ex.Message, "screenshot_failed");
        }

        var folder = settings.Current.ScreenshotFolder;
        string filePath;
        try
        {
            Directory.CreateDirectory(folder);
            filePath = GetUniqueScreenshotPath(folder, isAppWise ? (command.App ?? capturedApp) : null);
            await File.WriteAllBytesAsync(filePath, pngBytes, cancellationToken).ConfigureAwait(false);
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or ArgumentException)
        {
            return Failure(command, "Could not save screenshot to folder: " + ex.Message, "screenshot_save_failed");
        }

        var copied = _backend.CopyPngToClipboard(pngBytes);
        var fileName = Path.GetFileName(filePath);
        var targetLabel = isAppWise ? (command.App?.Trim() ?? capturedApp ?? "app") : "fullscreen";
        var message = isAppWise
            ? (copied
                ? $"Saved {targetLabel} screenshot ({fileName}) and copied to clipboard."
                : $"Saved {targetLabel} screenshot ({fileName}); clipboard copy failed.")
            : (copied
                ? $"Saved fullscreen screenshot ({fileName}) and copied to clipboard."
                : $"Saved fullscreen screenshot ({fileName}); clipboard copy failed.");

        return new CommandReply(
            command.Id,
            true,
            message,
            JsonSerializer.SerializeToElement(new
            {
                mode,
                app = capturedApp,
                window_title = capturedTitle,
                file_path = filePath,
                file_name = fileName,
                folder,
                width = bounds.Width,
                height = bounds.Height,
                copied_to_clipboard = copied
            }),
            WindowActivationMs: activationMs);
    }

    internal static string GetUniqueScreenshotPath(string folder, string? appLabel, DateTimeOffset? now = null)
    {
        var stamp = (now ?? DateTimeOffset.Now).ToString("yyyyMMdd_HHmmss");
        var stem = string.IsNullOrWhiteSpace(appLabel)
            ? $"ExperienceAI_{stamp}"
            : $"ExperienceAI_{SanitizeToken(appLabel)}_{stamp}";

        var candidate = Path.Combine(folder, stem + ".png");
        var suffix = 2;
        while (File.Exists(candidate))
        {
            candidate = Path.Combine(folder, $"{stem}_{suffix}.png");
            suffix++;
        }
        return candidate;
    }

    private static string SanitizeToken(string value)
    {
        var cleaned = SafeFileToken.Replace(value.Trim(), "_").Trim('_');
        if (cleaned.Length == 0) return "app";
        return cleaned.Length > 32 ? cleaned[..32] : cleaned;
    }

    private static CommandReply Failure(RemoteCommand command, string message, string code) =>
        new(command.Id, false, message, ErrorCode: code);
}
