using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Animation;
using Microsoft.Win32;
using Color = System.Windows.Media.Color;
using Point = System.Windows.Point;
using Rectangle = System.Drawing.Rectangle;
using Screen = System.Windows.Forms.Screen;

namespace ExperienceAI;

// Narrow surfaces keep the animated area proportional to the perimeter, even on 4K screens.
internal sealed class TaskBorder : IDisposable
{
    internal enum Mode { Off, Active, Orchestrating, Waiting, Approval }
    private readonly List<Window> _edges = [];
    private Mode _mode;
    private int _fadeGeneration;

    internal void Show(Mode mode)
    {
        if (mode == _mode) return;
        _fadeGeneration++;
        if (_mode == Mode.Off && mode != Mode.Off)
        {
            SystemEvents.DisplaySettingsChanged += OnDisplayChanged;
            SystemParameters.StaticPropertyChanged += OnMotionChanged;
        }
        _mode = mode;
        if (mode == Mode.Off)
        {
            FadeOutAndDispose(_fadeGeneration);
            return;
        }
        Rebuild();
    }

    private void FadeOutAndDispose(int generation)
    {
        if (_edges.Count == 0 || !SystemParameters.ClientAreaAnimation)
        {
            Dispose();
            return;
        }
        var completed = false;
        foreach (var edge in _edges)
        {
            if (edge.Content is not FrameworkElement content) continue;
            var fade = new DoubleAnimation(0, TimeSpan.FromMilliseconds(320))
            {
                EasingFunction = new CubicEase { EasingMode = EasingMode.EaseIn }
            };
            if (!completed)
            {
                completed = true;
                fade.Completed += (_, _) =>
                {
                    if (_fadeGeneration == generation && _mode == Mode.Off)
                        Dispose();
                };
            }
            content.BeginAnimation(UIElement.OpacityProperty, fade);
        }
    }

    private void OnDisplayChanged(object? sender, EventArgs args) =>
        System.Windows.Application.Current?.Dispatcher.InvokeAsync(Rebuild);

    private void OnMotionChanged(object? sender, PropertyChangedEventArgs args)
    {
        if (args.PropertyName == nameof(SystemParameters.ClientAreaAnimation)) OnDisplayChanged(sender, args);
    }

    internal static int ComputeDepthDips(Mode mode) => mode == Mode.Orchestrating ? 12 : 6;
    internal static int ComputeEdgePixelDepth(int depthDips, double scale) => Math.Max(4, (int)Math.Round(depthDips * scale));

    private void Rebuild()
    {
        CloseEdges();
        if (_mode == Mode.Off) return;
        try
        {
            var depthDips = ComputeDepthDips(_mode);
            foreach (var screen in Screen.AllScreens)
            {
                var b = screen.Bounds;
                var (scaleX, scaleY) = GetMonitorScale(b);
                var depthX = ComputeEdgePixelDepth(depthDips, scaleX);
                var depthY = ComputeEdgePixelDepth(depthDips, scaleY);
                AddEdge(new Rectangle(b.Left, b.Top, b.Width, depthY), scaleX, scaleY, true, false);
                AddEdge(new Rectangle(b.Left, b.Bottom - depthY, b.Width, depthY), scaleX, scaleY, true, true);
                AddEdge(new Rectangle(b.Left, b.Top, depthX, b.Height), scaleX, scaleY, false, false);
                AddEdge(new Rectangle(b.Right - depthX, b.Top, depthX, b.Height), scaleX, scaleY, false, true);
            }
        }
        catch (Exception ex) when (ex is InvalidOperationException or Win32Exception)
        {
            CloseEdges();
            Failed?.Invoke();
        }
    }

    internal event Action? Failed;

    private void AddEdge(Rectangle bounds, double scaleX, double scaleY, bool horizontal, bool reverse)
    {
        var along = horizontal ? new Point(1, 0) : new Point(0, 1);
        var inward = horizontal ? new Point(0, 1) : new Point(1, 0);
        var spectrum = new LinearGradientBrush
        {
            StartPoint = new Point(),
            EndPoint = along,
            SpreadMethod = GradientSpreadMethod.Reflect
        };
        if (_mode == Mode.Orchestrating)
        {
            spectrum.GradientStops.Add(new GradientStop(Rgb(0x4EEBFF), 0.00));
            spectrum.GradientStops.Add(new GradientStop(Rgb(0x9E8CFF), 0.25));
            spectrum.GradientStops.Add(new GradientStop(Rgb(0xF08CE8), 0.50));
            spectrum.GradientStops.Add(new GradientStop(Rgb(0x63F0E3), 0.75));
            spectrum.GradientStops.Add(new GradientStop(Rgb(0x887BFF), 1.00));
        }
        else
        {
            var (start, middle, end) = _mode switch
            {
                Mode.Waiting => (0xF6AA51, 0xFFE1AB, 0xF3A174),
                Mode.Approval => (0xFF926B, 0xFFF6C2, 0xFF7292),
                _ => (0x32D5FF, 0x8C9BFF, 0xDE8CFF)
            };
            spectrum.GradientStops.Add(new GradientStop(Rgb(start), 0));
            spectrum.GradientStops.Add(new GradientStop(Rgb(middle), .47));
            spectrum.GradientStops.Add(new GradientStop(Rgb(end), 1));
        }
        if (_mode is Mode.Active or Mode.Orchestrating && SystemParameters.ClientAreaAnimation)
        {
            var shift = new TranslateTransform();
            var duration = _mode == Mode.Orchestrating ? 2.4 : 10.0;
            var motion = new DoubleAnimation(0, reverse ? 2 : -2, TimeSpan.FromSeconds(duration))
            {
                RepeatBehavior = RepeatBehavior.Forever
            };
            Timeline.SetDesiredFrameRate(motion, _mode == Mode.Orchestrating ? 30 : 24);
            shift.BeginAnimation(horizontal ? TranslateTransform.XProperty : TranslateTransform.YProperty, motion);
            spectrum.RelativeTransform = shift;
        }

        var fade = new LinearGradientBrush
        {
            StartPoint = reverse ? inward : new Point(),
            EndPoint = reverse ? new Point() : inward
        };
        if (_mode == Mode.Orchestrating)
        {
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(255, 0, 0, 0), 0.00));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(215, 0, 0, 0), 0.28));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(100, 0, 0, 0), 0.62));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(0, 0, 0, 0), 1.00));
        }
        else
        {
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(235, 0, 0, 0), 0.00));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(185, 0, 0, 0), 0.24));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(80, 0, 0, 0), 0.58));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(0, 0, 0, 0), 1.00));
        }

        var animateOrchestrating = _mode == Mode.Orchestrating && SystemParameters.ClientAreaAnimation;
        var borderContent = new System.Windows.Controls.Border
        {
            Background = spectrum,
            OpacityMask = fade,
            Opacity = animateOrchestrating ? 0 : 1
        };
        var edge = new Window
        {
            WindowStyle = WindowStyle.None,
            ResizeMode = ResizeMode.NoResize,
            WindowStartupLocation = WindowStartupLocation.Manual,
            AllowsTransparency = true,
            Background = System.Windows.Media.Brushes.Transparent,
            ShowActivated = false,
            ShowInTaskbar = false,
            Focusable = false,
            IsHitTestVisible = false,
            Topmost = true,
            Left = bounds.X / scaleX,
            Top = bounds.Y / scaleY,
            Width = Math.Max(1, bounds.Width / scaleX),
            Height = Math.Max(1, bounds.Height / scaleY),
            Content = borderContent
        };
        _edges.Add(edge);
        var hwnd = new WindowInteropHelper(edge).EnsureHandle();
        _ = SetWindowDisplayAffinity(hwnd, 0x00000011); // WDA_EXCLUDEFROMCAPTURE
        const int extendedStyle = -20;
        const int transparent = 0x20, toolWindow = 0x80, noActivate = 0x08000000;
        var required = transparent | toolWindow | noActivate;
        var flags = GetWindowLong(hwnd, extendedStyle) | required;
        SetWindowLong(hwnd, extendedStyle, flags);
        if ((GetWindowLong(hwnd, extendedStyle) & required) != required)
            throw new Win32Exception("Could not make the activity border click-through.");
        edge.Show();
        if (!SetWindowPos(hwnd, -1, bounds.X, bounds.Y, bounds.Width, bounds.Height, 0x0010))
            throw new Win32Exception(Marshal.GetLastWin32Error());

        if (animateOrchestrating)
        {
            var fadeIn = new DoubleAnimation(0, 1, TimeSpan.FromMilliseconds(180))
            {
                EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
            };
            var generation = _fadeGeneration;
            fadeIn.Completed += (_, _) =>
            {
                if (_fadeGeneration != generation || _mode != Mode.Orchestrating) return;
                var pulse = new DoubleAnimation(1.0, 0.80, TimeSpan.FromSeconds(1.1))
                {
                    AutoReverse = true,
                    RepeatBehavior = RepeatBehavior.Forever,
                    EasingFunction = new SineEase { EasingMode = EasingMode.EaseInOut }
                };
                Timeline.SetDesiredFrameRate(pulse, 24);
                borderContent.BeginAnimation(UIElement.OpacityProperty, pulse);
            };
            borderContent.BeginAnimation(UIElement.OpacityProperty, fadeIn);
        }
    }

    private static (double ScaleX, double ScaleY) GetMonitorScale(Rectangle bounds)
    {
        try
        {
            var point = new NativePoint
            {
                X = bounds.Left + Math.Max(1, bounds.Width / 2),
                Y = bounds.Top + Math.Max(1, bounds.Height / 2)
            };
            var monitor = MonitorFromPoint(point, 2); // MONITOR_DEFAULTTONEAREST
            if (monitor != 0 && GetDpiForMonitor(monitor, 0, out var dpiX, out var dpiY) == 0 && dpiX > 0 && dpiY > 0)
                return (dpiX / 96.0, dpiY / 96.0);
        }
        catch (Exception ex) when (ex is DllNotFoundException or EntryPointNotFoundException)
        {
        }
        return (1.0, 1.0);
    }

    private static Color Rgb(int value) => Color.FromRgb((byte)(value >> 16), (byte)(value >> 8), (byte)value);

    private void CloseEdges()
    {
        foreach (var edge in _edges) edge.Close();
        _edges.Clear();
    }

    public void Dispose()
    {
        _mode = Mode.Off;
        SystemEvents.DisplaySettingsChanged -= OnDisplayChanged;
        SystemParameters.StaticPropertyChanged -= OnMotionChanged;
        CloseEdges();
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct NativePoint
    {
        public int X;
        public int Y;
    }

    [DllImport("user32.dll", EntryPoint = "GetWindowLongW")] private static extern int GetWindowLong(nint hwnd, int index);
    [DllImport("user32.dll", EntryPoint = "SetWindowLongW")] private static extern int SetWindowLong(nint hwnd, int index, int value);
    [DllImport("user32.dll", SetLastError = true)] private static extern bool SetWindowPos(nint hwnd, nint after, int x, int y, int width, int height, int flags);
    [DllImport("user32.dll")] private static extern nint MonitorFromPoint(NativePoint pt, uint flags);
    [DllImport("user32.dll")] private static extern bool SetWindowDisplayAffinity(nint hwnd, uint affinity);
    [DllImport("shcore.dll")] private static extern int GetDpiForMonitor(nint hmonitor, int dpiType, out uint dpiX, out uint dpiY);
}
