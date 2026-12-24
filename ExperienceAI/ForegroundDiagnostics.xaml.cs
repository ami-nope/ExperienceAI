using System.IO;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Media.Imaging;
using System.Windows.Threading;

namespace ExperienceAI;

public partial class ForegroundDiagnostics : Window
{
    private readonly VisualDesktopController _desktop;
    private readonly VisualAutopilotGate _gate;
    private readonly DispatcherTimer _timer = new() { Interval = TimeSpan.FromMilliseconds(400) };
    private string? _taskId;
    private DesktopWindow? _previewTarget;
    private CancellationTokenSource? _capture;
    private VisualGroundingSnapshot? _latestGrounding;

    internal ForegroundDiagnostics(VisualDesktopController desktop, VisualAutopilotGate gate)
    {
        InitializeComponent();
        _desktop = desktop;
        _gate = gate;
        _desktop.GroundingDiagnosticChanged += OnGroundingDiagnosticChanged;
        _timer.Tick += (_, _) => RefreshState();
        Loaded += (_, _) => { RefreshState(); _timer.Start(); };
        Closed += (_, _) =>
        {
            _timer.Stop();
            _desktop.GroundingDiagnosticChanged -= OnGroundingDiagnosticChanged;
            Reset();
        };
    }

    internal void SetTask(string? id)
    {
        if (_taskId != id) Reset();
        _taskId = id;
        RefreshState();
    }

    internal void Reset()
    {
        _capture?.Cancel();
        _previewTarget = null;
        _latestGrounding = null;
        Preview.Source = null;
        GroundingDetails.Text = "No pointer dispatch recorded yet.";
        Notice.Text = "";
    }

    private void OnGroundingDiagnosticChanged(VisualGroundingSnapshot? snapshot)
    {
        Dispatcher.BeginInvoke(() =>
        {
            _latestGrounding = snapshot;
            RenderGroundingSnapshot();
        });
    }

    private void GroundingOverlayToggle_Changed(object sender, RoutedEventArgs e)
    {
        RenderGroundingSnapshot();
    }

    private void RenderGroundingSnapshot()
    {
        var snapshot = _latestGrounding;
        if (snapshot is null)
        {
            GroundingDetails.Text = "No pointer dispatch recorded yet.";
            return;
        }
        GroundingDetails.Text =
            $"Image ({snapshot.ImageX}, {snapshot.ImageY}) -> Desktop ({snapshot.DesktopX}, {snapshot.DesktopY}) -> Cursor ({snapshot.CursorX}, {snapshot.CursorY})\n" +
            $"Resolved control: {(string.IsNullOrEmpty(snapshot.ControlName) ? "(unnamed)" : snapshot.ControlName)} · {snapshot.ControlType} · AutoId={snapshot.AutomationId}\n" +
            $"DPI: {snapshot.DpiX}x{snapshot.DpiY} · Capture: {snapshot.CaptureId} · {snapshot.CapturedAt.ToLocalTime():T}";

        if (GroundingOverlayToggle.IsChecked == true)
        {
            try
            {
                var pngBytes = VisualDesktopController.RenderEphemeralGroundingOverlay(snapshot);
                using var stream = new MemoryStream(pngBytes);
                var image = new BitmapImage();
                image.BeginInit();
                image.CacheOption = BitmapCacheOption.OnLoad;
                image.StreamSource = stream;
                image.EndInit();
                image.Freeze();
                Preview.Source = image;
            }
            catch (Exception ex) when (ex is InvalidOperationException or ExternalException or IOException)
            {
                Notice.Text = "Could not render grounding overlay: " + ex.Message;
            }
        }
    }

    private void RefreshState()
    {
        var raw = DesktopWindows.RawForeground;
        var foreground = DesktopWindows.Read(raw);
        ForegroundDetails.Text = foreground?.Details ?? (raw == 0 ? "No foreground window." :
            $"{DesktopWindows.Title(raw)}\n{DesktopWindows.Identify(raw)?.Description ?? $"HWND 0x{raw:X}"}");
        if (foreground is not null && raw != foreground.Root.Handle)
            ForegroundDetails.Text = $"{DesktopWindows.Title(raw)}\n{DesktopWindows.Identify(raw)?.Description}\nTop level: {foreground.Details}";

        var taskTarget = _taskId is null ? _previewTarget : _desktop.Selected(_taskId);
        var requested = _taskId is null ? "" : _desktop.RequestedTitle(_taskId);
        TaskTarget.Text = taskTarget?.Details ?? "No window bound.";
        if (taskTarget is not null)
            TaskTarget.Text += taskTarget.SameWindow(foreground) ? "\nMatches foreground." : "\nDifferent foreground window.";
        if (requested.Length > 0) TaskTarget.Text += $"\nRequested title: {requested}";

        PreviewButton.IsEnabled = _taskId is null && _capture is null;
        CancelButton.IsEnabled = _capture is not null;
        if (_taskId is not null && _gate.WaitingForForeground(_taskId))
            TaskTarget.Text += "\nWaiting for Windows to activate this target.";
    }

    private async void Preview_Click(object sender, RoutedEventArgs e)
    {
        if (_taskId is not null || _capture is not null) return;
        Reset();
        var windows = DesktopWindows.List().Where(w => w.IsCalculator).ToArray();
        var target = windows.Length == 1 ? windows[0] : windows.FirstOrDefault(DesktopWindows.IsForeground);
        if (target is null)
        {
            Notice.Text = windows.Length == 0 ? "Open Calculator to preview it." : "Multiple Calculator windows are open. A unique target is required.";
            return;
        }

        using var captureCancellation = new CancellationTokenSource(TimeSpan.FromSeconds(30));
        _previewTarget = target;
        _capture = captureCancellation;
        var token = captureCancellation.Token;
        Notice.Text = $"Waiting for Calculator, HWND 0x{target.Root.Handle:X}";
        RefreshState();
        try
        {
            VisualDesktopController.TryActivate(target, token);
            while (!DesktopWindows.IsForeground(target)) await Task.Delay(200, token);
            var capture = await Task.Run(() => VisualDesktopController.CaptureVerified(target, token), token);
            token.ThrowIfCancellationRequested();
            using var stream = new MemoryStream(Convert.FromBase64String(capture.ImageBase64));
            var image = new BitmapImage();
            image.BeginInit();
            image.CacheOption = BitmapCacheOption.OnLoad;
            image.StreamSource = stream;
            image.EndInit();
            image.Freeze();
            Preview.Source = image;
            Notice.Text = $"Local Calculator preview · {capture.ImageWidth} × {capture.ImageHeight} · DPI {capture.DpiX}×{capture.DpiY} · HWND 0x{target.Root.Handle:X} · {DateTime.Now:T}";
        }
        catch (Exception ex) when (ex is InvalidOperationException or ExternalException or OperationCanceledException)
        {
            if (!token.IsCancellationRequested) Notice.Text = ex.Message;
        }
        finally
        {
            _capture = null;
            if (token.IsCancellationRequested && Notice.Text.Length > 0) Notice.Text = "Preview wait ended.";
            RefreshState();
        }
    }

    private void Cancel_Click(object sender, RoutedEventArgs e) => Reset();
}
