using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Threading;
using Microsoft.Win32;

namespace ExperienceAI;

public partial class NativeActionHud : Window
{
    private const int GwlExStyle = -20;
    private const int WsExToolWindow = 0x00000080;
    private const int WsExNoActivate = 0x08000000;
    private const int WmMouseActivate = 0x0021;
    private const int MaNoActivate = 3;
    private const uint WdaExcludeFromCapture = 0x00000011;

    private readonly DispatcherTimer _holdTimer;
    private bool _animating;
    private int _hideGeneration;

    public event Action? CancelRequested;

    public NativeActionHud()
    {
        InitializeComponent();
        _holdTimer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(1350) };
        _holdTimer.Tick += (_, _) =>
        {
            _holdTimer.Stop();
            HideSmooth();
        };
        SourceInitialized += (_, _) => ApplyNoActivateStyle();
        SizeChanged += (_, _) => PositionTopCenter();
        SystemEvents.DisplaySettingsChanged += OnDisplaySettingsChanged;
        Closed += (_, _) => SystemEvents.DisplaySettingsChanged -= OnDisplaySettingsChanged;
    }

    internal static (double Left, double Top) ComputeTopCenterPosition(
        Rect workArea, double width, double height, double topMargin = 10.0)
    {
        _ = height;
        var left = workArea.Left + Math.Max(8, (workArea.Width - width) / 2.0);
        var top = workArea.Top + topMargin;
        return (left, top);
    }

    public void UpdateStatus(NativeActionStatus status, bool immediateHide = false)
    {
        if (!Dispatcher.CheckAccess())
        {
            _ = Dispatcher.BeginInvoke(() => UpdateStatus(status, immediateHide));
            return;
        }

        if (!status.Active)
        {
            if (immediateHide)
            {
                _holdTimer.Stop();
                StopMotion();
                Hide();
                return;
            }
            if (IsVisible)
            {
                _holdTimer.Stop();
                _holdTimer.Start();
            }
            return;
        }

        _holdTimer.Stop();
        _hideGeneration++;
        ActionText.Text = status.Action;
        TargetText.Text = status.Target;
        TargetText.Visibility = string.IsNullOrWhiteSpace(status.Target) ? Visibility.Collapsed : Visibility.Visible;
        PositionTopCenter();

        if (!IsVisible)
        {
            Show();
            UpdateLayout();
            PositionTopCenter();
            StartMotion();
        }
        else
        {
            OuterFrame.BeginAnimation(OpacityProperty, null);
            OuterFrame.Opacity = 1;
            SlideTransform.BeginAnimation(TranslateTransform.YProperty, null);
            SlideTransform.Y = 0;
            if (!_animating)
                StartMotion();
            else
                Logo.EnsureAnimating();
        }
    }

    private void OnDisplaySettingsChanged(object? sender, EventArgs e)
    {
        if (!Dispatcher.CheckAccess())
        {
            _ = Dispatcher.BeginInvoke(PositionTopCenter);
            return;
        }
        PositionTopCenter();
    }

    private void StartMotion()
    {
        Logo.IsOrchestrating = true;
        Logo.EnsureAnimating();
        if (!SystemParameters.ClientAreaAnimation)
        {
            OuterFrame.Opacity = 1;
            SlideTransform.Y = 0;
            _animating = false;
            return;
        }

        _animating = true;
        OuterFrame.BeginAnimation(OpacityProperty,
            new DoubleAnimation(0, 1, TimeSpan.FromMilliseconds(200))
            {
                EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
            });
        SlideTransform.BeginAnimation(TranslateTransform.YProperty,
            new DoubleAnimation(-14, 0, TimeSpan.FromMilliseconds(220))
            {
                EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
            });

        var borderFlow = new DoubleAnimation(0, -2, TimeSpan.FromSeconds(2.8))
        {
            RepeatBehavior = RepeatBehavior.Forever
        };
        Timeline.SetDesiredFrameRate(borderFlow, 30);
        BorderShift.BeginAnimation(TranslateTransform.XProperty, borderFlow);

        var sweepFlow = new DoubleAnimation(-1, 2, TimeSpan.FromSeconds(1.8))
        {
            RepeatBehavior = RepeatBehavior.Forever
        };
        Timeline.SetDesiredFrameRate(sweepFlow, 30);
        SweepShift.BeginAnimation(TranslateTransform.XProperty, sweepFlow);
    }

    private void HideSmooth()
    {
        var generation = ++_hideGeneration;
        if (!SystemParameters.ClientAreaAnimation)
        {
            StopMotion();
            Hide();
            return;
        }

        var fade = new DoubleAnimation(0, TimeSpan.FromMilliseconds(220))
        {
            EasingFunction = new CubicEase { EasingMode = EasingMode.EaseIn }
        };
        var slideOut = new DoubleAnimation(-8, TimeSpan.FromMilliseconds(220))
        {
            EasingFunction = new CubicEase { EasingMode = EasingMode.EaseIn }
        };
        fade.Completed += (_, _) =>
        {
            if (_hideGeneration == generation && !_holdTimer.IsEnabled && OuterFrame.Opacity <= 0.01)
            {
                StopMotion();
                Hide();
            }
        };
        OuterFrame.BeginAnimation(OpacityProperty, fade);
        SlideTransform.BeginAnimation(TranslateTransform.YProperty, slideOut);
    }

    private void StopMotion()
    {
        _animating = false;
        BorderShift.BeginAnimation(TranslateTransform.XProperty, null);
        SweepShift.BeginAnimation(TranslateTransform.XProperty, null);
        OuterFrame.BeginAnimation(OpacityProperty, null);
        SlideTransform.BeginAnimation(TranslateTransform.YProperty, null);
        Logo.PauseAnimations();
    }

    private void PositionTopCenter()
    {
        var (left, top) = ComputeTopCenterPosition(SystemParameters.WorkArea, ActualWidth, ActualHeight, 10.0);
        Left = left;
        Top = top;
    }

    private void Cancel_Click(object sender, RoutedEventArgs e)
    {
        _holdTimer.Stop();
        CancelRequested?.Invoke();
    }

    private void ApplyNoActivateStyle()
    {
        var hwnd = new WindowInteropHelper(this).Handle;
        if (hwnd == 0) return;
        var style = GetWindowLong(hwnd, GwlExStyle);
        _ = SetWindowLong(hwnd, GwlExStyle, style | WsExToolWindow | WsExNoActivate);
        _ = SetWindowDisplayAffinity(hwnd, WdaExcludeFromCapture);
        HwndSource.FromHwnd(hwnd)?.AddHook(WndProc);
    }

    private static nint WndProc(nint hwnd, int msg, nint wParam, nint lParam, ref bool handled)
    {
        if (msg == WmMouseActivate)
        {
            handled = true;
            return MaNoActivate;
        }
        return 0;
    }

    [DllImport("user32.dll")]
    private static extern int GetWindowLong(nint hwnd, int index);

    [DllImport("user32.dll")]
    private static extern int SetWindowLong(nint hwnd, int index, int newStyle);

    [DllImport("user32.dll")]
    private static extern bool SetWindowDisplayAffinity(nint hwnd, uint affinity);
}
