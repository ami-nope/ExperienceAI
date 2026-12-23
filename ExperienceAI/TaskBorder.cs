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
            var fade = new DoubleAnimation(0, TimeSpan.FromMilliseconds(300))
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

    private void Rebuild()
    {
        CloseEdges();
        if (_mode == Mode.Off) return;
        try
        {
            var depth = _mode == Mode.Orchestrating ? 26 : 18;
            foreach (var screen in Screen.AllScreens)
            {
                var b = screen.Bounds;
                AddEdge(new Rectangle(b.Left, b.Top, b.Width, depth), true, false);
                AddEdge(new Rectangle(b.Left, b.Bottom - depth, b.Width, depth), true, true);
                AddEdge(new Rectangle(b.Left, b.Top, depth, b.Height), false, false);
                AddEdge(new Rectangle(b.Right - depth, b.Top, depth, b.Height), false, true);
            }
        }
        catch (Exception ex) when (ex is InvalidOperationException or Win32Exception)
        {
            CloseEdges();
            Failed?.Invoke();
        }
    }

    internal event Action? Failed;

    private void AddEdge(Rectangle bounds, bool horizontal, bool reverse)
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
            var duration = _mode == Mode.Orchestrating ? 3.2 : 10.0;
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
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(250, 0, 0, 0), 0));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(215, 0, 0, 0), .12));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(92, 0, 0, 0), .35));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(0, 0, 0, 0), 1));
        }
        else
        {
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(245, 0, 0, 0), 0));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(205, 0, 0, 0), .10));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(80, 0, 0, 0), .21));
            fade.GradientStops.Add(new GradientStop(Color.FromArgb(0, 0, 0, 0), 1));
        }

        var borderContent = new System.Windows.Controls.Border
        {
            Background = spectrum,
            OpacityMask = fade,
            Opacity = _mode == Mode.Orchestrating && SystemParameters.ClientAreaAnimation ? 0 : 1
        };
        var edge = new Window
        {
            WindowStyle = WindowStyle.None, ResizeMode = ResizeMode.NoResize,
            AllowsTransparency = true, Background = System.Windows.Media.Brushes.Transparent,
            ShowActivated = false, ShowInTaskbar = false, Focusable = false, IsHitTestVisible = false,
            Width = 1, Height = 1, Topmost = true,
            Content = borderContent
        };
        _edges.Add(edge);
        var hwnd = new WindowInteropHelper(edge).EnsureHandle();
        const int extendedStyle = -20;
        const int transparent = 0x20, toolWindow = 0x80, noActivate = 0x08000000;
        var flags = GetWindowLong(hwnd, extendedStyle) | transparent | toolWindow | noActivate;
        SetWindowLong(hwnd, extendedStyle, flags);
        if ((GetWindowLong(hwnd, extendedStyle) & flags) != flags)
            throw new Win32Exception("Could not make the activity border click-through.");
        edge.Show();
        if (!SetWindowPos(hwnd, -1, bounds.X, bounds.Y, bounds.Width, bounds.Height, 0x0010))
            throw new Win32Exception(Marshal.GetLastWin32Error());
        if (_mode == Mode.Orchestrating && SystemParameters.ClientAreaAnimation)
        {
            borderContent.BeginAnimation(UIElement.OpacityProperty,
                new DoubleAnimation(0, 1, TimeSpan.FromMilliseconds(220))
                {
                    EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
                });
        }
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

    [DllImport("user32.dll", EntryPoint = "GetWindowLongW")] private static extern int GetWindowLong(nint hwnd, int index);
    [DllImport("user32.dll", EntryPoint = "SetWindowLongW")] private static extern int SetWindowLong(nint hwnd, int index, int value);
    [DllImport("user32.dll", SetLastError = true)] private static extern bool SetWindowPos(nint hwnd, nint after, int x, int y, int width, int height, int flags);
}
