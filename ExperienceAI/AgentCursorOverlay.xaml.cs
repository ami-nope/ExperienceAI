using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Threading;
using MediaColor = System.Windows.Media.Color;
using MediaSolidColorBrush = System.Windows.Media.SolidColorBrush;
using DrawingScreen = System.Windows.Forms.Screen;

namespace ExperienceAI;

public partial class AgentCursorOverlay : Window, IAgentCursorPresenter
{
    private const int OverlaySizeDips = 120;
    private const int HotspotDipsX = 40;
    private const int HotspotDipsY = 40;

    private const int GwlExStyle = -20;
    private const int WsExTransparent = 0x00000020;
    private const int WsExToolWindow = 0x00000080;
    private const int WsExNoActivate = 0x08000000;
    private const int WsExLayered = 0x00080000;
    private const uint SwpNoActivate = 0x0010;
    private const uint SwpNoOwnerZOrder = 0x0200;
    private const uint WdaExcludeFromCapture = 0x00000011;

    private static readonly MediaColor PrimaryClickColor = MediaColor.FromRgb(0xC4, 0x9B, 0xFF);
    private static readonly MediaColor RightClickColor = MediaColor.FromRgb(0xF0, 0x8C, 0xE8);

    private readonly DispatcherTimer _frameTimer;
    private readonly Stopwatch _clock = Stopwatch.StartNew();

    private nint _hwnd;
    private bool _disposed;
    private bool _styleApplied;
    private bool _hasPosition;
    private bool _isTyping;
    private bool _isDragging;
    private int _hideGeneration;

    private double _currentX;
    private double _currentY;
    private double _glideStartX;
    private double _glideStartY;
    private double _glideTargetX;
    private double _glideTargetY;
    private long _glideStartMs;
    private int _glideDurationMs;
    private bool _gliding;
    private double _prevRenderX;
    private long _lastDodgeCheckMs;
    private long _lastClickAnimMs;

    public AgentCursorOverlay()
    {
        InitializeComponent();
        _frameTimer = new DispatcherTimer(DispatcherPriority.Render)
        {
            Interval = TimeSpan.FromMilliseconds(16)
        };
        _frameTimer.Tick += OnFrameTick;
        SourceInitialized += (_, _) => EnsureWindowStyles();
    }

    public void ShowAt(int screenX, int screenY)
    {
        if (_disposed) return;
        if (!Dispatcher.CheckAccess())
        {
            _ = Dispatcher.BeginInvoke(() => ShowAt(screenX, screenY));
            return;
        }
        if (_disposed) return;

        _hideGeneration++;
        _gliding = false;
        _isDragging = false;
        _currentX = _prevRenderX = screenX;
        _currentY = screenY;
        _hasPosition = true;
        EnsureShown();
        ApplyPhysicalPosition(screenX, screenY);
        FadeInIfNeeded();
        StartFrameLoop();
    }

    public int MoveTo(int screenX, int screenY)
    {
        if (_disposed) return 0;

        if (!Dispatcher.CheckAccess())
        {
            var dx = _hasPosition ? screenX - _currentX : 0;
            var dy = _hasPosition ? screenY - _currentY : 0;
            var planned = _hasPosition ? AgentCursorMath.ComputeGlideDurationMs(Math.Sqrt(dx * dx + dy * dy)) : 0;
            _ = Dispatcher.BeginInvoke(() => _ = MoveToInternal(screenX, screenY));
            return planned;
        }

        return MoveToInternal(screenX, screenY);
    }

    private int MoveToInternal(int screenX, int screenY, int? overrideDurationMs = null)
    {
        if (_disposed) return 0;
        _hideGeneration++;

        if (!_hasPosition || !IsVisible)
        {
            _currentX = _prevRenderX = screenX;
            _currentY = screenY;
            _hasPosition = true;
            _gliding = false;
            EnsureShown();
            ApplyPhysicalPosition(screenX, screenY);
            FadeInIfNeeded();
            StartFrameLoop();
            return 0;
        }

        var dx = screenX - _currentX;
        var dy = screenY - _currentY;
        var dist = Math.Sqrt(dx * dx + dy * dy);
        var duration = overrideDurationMs ?? AgentCursorMath.ComputeGlideDurationMs(dist);

        EnsureShown();
        FadeInIfNeeded();
        StartFrameLoop();

        if (duration <= 0 || !SystemParameters.ClientAreaAnimation)
        {
            _gliding = false;
            _currentX = _prevRenderX = screenX;
            _currentY = screenY;
            CursorTilt.Angle = 0;
            ApplyPhysicalPosition(screenX, screenY);
            return 0;
        }

        _glideStartX = _currentX;
        _glideStartY = _currentY;
        _glideTargetX = screenX;
        _glideTargetY = screenY;
        _glideStartMs = _clock.ElapsedMilliseconds;
        _glideDurationMs = duration;
        _gliding = true;
        return duration;
    }

    public void AnimateClick(int screenX, int screenY, string kind)
    {
        if (_disposed) return;
        if (!Dispatcher.CheckAccess())
        {
            _ = Dispatcher.BeginInvoke(() => AnimateClick(screenX, screenY, kind));
            return;
        }
        if (_disposed) return;

        _hideGeneration++;
        _isDragging = false;
        _lastClickAnimMs = _clock.ElapsedMilliseconds;

        var dx = screenX - _currentX;
        var dy = screenY - _currentY;
        if (!_hasPosition || !IsVisible || Math.Sqrt(dx * dx + dy * dy) > 4)
        {
            _gliding = false;
            _currentX = _prevRenderX = screenX;
            _currentY = screenY;
            _hasPosition = true;
            EnsureShown();
            ApplyPhysicalPosition(screenX, screenY);
            FadeInIfNeeded();
            StartFrameLoop();
        }

        if (!SystemParameters.ClientAreaAnimation) return;

        var isRight = string.Equals(kind, "right_click", StringComparison.OrdinalIgnoreCase);
        var isDouble = string.Equals(kind, "double_click", StringComparison.OrdinalIgnoreCase);

        var squish = new DoubleAnimationUsingKeyFrames { Duration = TimeSpan.FromMilliseconds(240) };
        squish.KeyFrames.Add(new EasingDoubleKeyFrame(0.82, KeyTime.FromTimeSpan(TimeSpan.FromMilliseconds(70))));
        squish.KeyFrames.Add(new EasingDoubleKeyFrame(1.06, KeyTime.FromTimeSpan(TimeSpan.FromMilliseconds(155))));
        squish.KeyFrames.Add(new EasingDoubleKeyFrame(1.0, KeyTime.FromTimeSpan(TimeSpan.FromMilliseconds(240))));
        CursorScale.BeginAnimation(ScaleTransform.ScaleXProperty, squish);
        CursorScale.BeginAnimation(ScaleTransform.ScaleYProperty, squish);

        RipplePrimary.Stroke = new MediaSolidColorBrush(isRight ? RightClickColor : PrimaryClickColor);
        TriggerRipple(RipplePrimary, RipplePrimaryScale, TimeSpan.Zero);
        if (isDouble)
            TriggerRipple(RippleSecondary, RippleSecondaryScale, TimeSpan.FromMilliseconds(110));
    }

    public void AnimateDrag(int fromX, int fromY, int toX, int toY, int durationMs)
    {
        if (_disposed) return;
        if (!Dispatcher.CheckAccess())
        {
            _ = Dispatcher.BeginInvoke(() => AnimateDrag(fromX, fromY, toX, toY, durationMs));
            return;
        }
        if (_disposed) return;

        _hideGeneration++;
        _isDragging = true;
        _currentX = _prevRenderX = fromX;
        _currentY = fromY;
        _hasPosition = true;
        EnsureShown();
        ApplyPhysicalPosition(fromX, fromY);
        FadeInIfNeeded();

        if (SystemParameters.ClientAreaAnimation)
        {
            var hold = new DoubleAnimation(0.90, TimeSpan.FromMilliseconds(120))
            {
                EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
            };
            CursorScale.BeginAnimation(ScaleTransform.ScaleXProperty, hold);
            CursorScale.BeginAnimation(ScaleTransform.ScaleYProperty, hold);
        }

        _ = MoveToInternal(toX, toY, Math.Max(120, durationMs));
    }

    public void AnimateScroll(int screenX, int screenY, int horizontal, int vertical)
    {
        if (_disposed) return;
        if (!Dispatcher.CheckAccess())
        {
            _ = Dispatcher.BeginInvoke(() => AnimateScroll(screenX, screenY, horizontal, vertical));
            return;
        }
        if (_disposed) return;

        _hideGeneration++;
        _gliding = false;
        _isDragging = false;
        _currentX = _prevRenderX = screenX;
        _currentY = screenY;
        _hasPosition = true;
        EnsureShown();
        ApplyPhysicalPosition(screenX, screenY);
        FadeInIfNeeded();
        StartFrameLoop();

        if (!SystemParameters.ClientAreaAnimation) return;

        var nudgeX = horizontal == 0 ? 0 : (horizontal > 0 ? 10 : -10);
        var nudgeY = vertical == 0 ? 0 : (vertical > 0 ? -10 : 10);

        ScrollPulseShift.BeginAnimation(TranslateTransform.XProperty,
            new DoubleAnimation(0, nudgeX, TimeSpan.FromMilliseconds(260))
            {
                EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
            });
        ScrollPulseShift.BeginAnimation(TranslateTransform.YProperty,
            new DoubleAnimation(0, nudgeY, TimeSpan.FromMilliseconds(260))
            {
                EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
            });

        var pulseOpacity = new DoubleAnimationUsingKeyFrames { Duration = TimeSpan.FromMilliseconds(320) };
        pulseOpacity.KeyFrames.Add(new EasingDoubleKeyFrame(0.9, KeyTime.FromTimeSpan(TimeSpan.FromMilliseconds(70))));
        pulseOpacity.KeyFrames.Add(new EasingDoubleKeyFrame(0.0, KeyTime.FromTimeSpan(TimeSpan.FromMilliseconds(320))));
        ScrollPulse.BeginAnimation(OpacityProperty, pulseOpacity);
    }

    public void SetTyping(bool active, int? screenX = null, int? screenY = null)
    {
        if (_disposed) return;
        if (!Dispatcher.CheckAccess())
        {
            _ = Dispatcher.BeginInvoke(() => SetTyping(active, screenX, screenY));
            return;
        }
        if (_disposed) return;

        _isTyping = active;
        if (active)
        {
            _hideGeneration++;
            if (screenX.HasValue && screenY.HasValue)
                _ = MoveToInternal(screenX.Value, screenY.Value);
            else if (_hasPosition)
            {
                EnsureShown();
                FadeInIfNeeded();
                StartFrameLoop();
            }

            if (SystemParameters.ClientAreaAnimation)
            {
                TypingPill.BeginAnimation(OpacityProperty,
                    new DoubleAnimation(1, TimeSpan.FromMilliseconds(160))
                    {
                        EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
                    });
                StartDotBounce(TypingDot1, 0);
                StartDotBounce(TypingDot2, 110);
                StartDotBounce(TypingDot3, 220);
            }
            else
            {
                TypingPill.Opacity = 1;
            }
        }
        else
        {
            StopDotBounces();
            if (SystemParameters.ClientAreaAnimation)
            {
                TypingPill.BeginAnimation(OpacityProperty,
                    new DoubleAnimation(0, TimeSpan.FromMilliseconds(180))
                    {
                        EasingFunction = new CubicEase { EasingMode = EasingMode.EaseIn }
                    });
            }
            else
            {
                TypingPill.BeginAnimation(OpacityProperty, null);
                TypingPill.Opacity = 0;
            }
        }
    }

    public void Hide(bool immediate = false)
    {
        if (_disposed) return;
        if (!Dispatcher.CheckAccess())
        {
            _ = Dispatcher.BeginInvoke(() => Hide(immediate));
            return;
        }
        if (_disposed) return;

        var generation = ++_hideGeneration;
        _gliding = false;
        _isDragging = false;
        _isTyping = false;
        StopDotBounces();
        TypingPill.BeginAnimation(OpacityProperty, null);
        TypingPill.Opacity = 0;

        if (immediate || !IsVisible || !SystemParameters.ClientAreaAnimation)
        {
            _frameTimer.Stop();
            RootCanvas.BeginAnimation(OpacityProperty, null);
            RootCanvas.Opacity = 0;
            base.Hide();
            return;
        }

        var fade = new DoubleAnimation(0, TimeSpan.FromMilliseconds(180))
        {
            EasingFunction = new CubicEase { EasingMode = EasingMode.EaseIn }
        };
        fade.Completed += (_, _) =>
        {
            if (_hideGeneration == generation && !_disposed)
            {
                _frameTimer.Stop();
                base.Hide();
            }
        };
        RootCanvas.BeginAnimation(OpacityProperty, fade);
    }

    public void Dispose()
    {
        if (_disposed) return;
        _disposed = true;
        if (!Dispatcher.CheckAccess())
        {
            _ = Dispatcher.BeginInvoke(CloseSafe);
            return;
        }
        CloseSafe();
    }

    private void CloseSafe()
    {
        _frameTimer.Stop();
        StopDotBounces();
        try
        {
            Close();
        }
        catch (InvalidOperationException)
        {
        }
    }

    private void OnFrameTick(object? sender, EventArgs e)
    {
        if (_disposed || !IsVisible)
        {
            _frameTimer.Stop();
            return;
        }

        var nowMs = _clock.ElapsedMilliseconds;

        if (_gliding)
        {
            var elapsed = nowMs - _glideStartMs;
            var t = _glideDurationMs <= 0 ? 1.0 : Math.Clamp((double)elapsed / _glideDurationMs, 0.0, 1.0);
            var (nx, ny) = AgentCursorMath.EvaluateArcPoint(_glideStartX, _glideStartY, _glideTargetX, _glideTargetY, t);
            var vx = nx - _prevRenderX;
            _prevRenderX = nx;
            _currentX = nx;
            _currentY = ny;
            ApplyPhysicalPosition(nx, ny);
            CursorTilt.Angle = AgentCursorMath.ComputeTiltDegrees(vx, 0);
            CursorBob.Y = 0;

            if (t >= 1.0)
            {
                _gliding = false;
                CursorTilt.Angle = 0;
                if (_isDragging)
                {
                    _isDragging = false;
                    var release = new DoubleAnimation(1.0, TimeSpan.FromMilliseconds(140))
                    {
                        EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
                    };
                    CursorScale.BeginAnimation(ScaleTransform.ScaleXProperty, release);
                    CursorScale.BeginAnimation(ScaleTransform.ScaleYProperty, release);
                }
            }
            return;
        }

        // Subtle idle bob when stationary
        if (SystemParameters.ClientAreaAnimation)
            CursorBob.Y = Math.Sin(nowMs / 360.0) * 2.0;
        else
            CursorBob.Y = 0;

        // Smoothly settle tilt back to neutral
        if (Math.Abs(CursorTilt.Angle) > 0.1)
            CursorTilt.Angle *= 0.82;
        else
            CursorTilt.Angle = 0;

        // Polite dodge when idle and the real user cursor approaches
        if (!_isTyping && !_isDragging && nowMs - _lastClickAnimMs > 420 && nowMs - _lastDodgeCheckMs >= 120)
        {
            _lastDodgeCheckMs = nowMs;
            if (GetCursorPos(out var userPt))
            {
                var (shouldDodge, dodgeX, dodgeY) = AgentCursorMath.ComputePoliteDodgeTarget(
                    _currentX, _currentY, userPt.X, userPt.Y);
                if (shouldDodge)
                {
                    var bounds = DrawingScreen.FromPoint(new System.Drawing.Point((int)_currentX, (int)_currentY)).WorkingArea;
                    var clampedX = Math.Clamp(dodgeX, bounds.Left + 24, Math.Max(bounds.Left + 24, bounds.Right - 24));
                    var clampedY = Math.Clamp(dodgeY, bounds.Top + 24, Math.Max(bounds.Top + 24, bounds.Bottom - 24));
                    if (Math.Abs(clampedX - _currentX) > 2 || Math.Abs(clampedY - _currentY) > 2)
                        _ = MoveToInternal((int)Math.Round(clampedX), (int)Math.Round(clampedY), 160);
                }
            }
        }
    }

    private static void TriggerRipple(UIElement ring, ScaleTransform scale, TimeSpan beginTime)
    {
        var scaleAnim = new DoubleAnimation(0.25, 1.35, TimeSpan.FromMilliseconds(380))
        {
            BeginTime = beginTime,
            EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
        };
        var opacityAnim = new DoubleAnimation(0.9, 0.0, TimeSpan.FromMilliseconds(380))
        {
            BeginTime = beginTime,
            EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
        };
        scale.BeginAnimation(ScaleTransform.ScaleXProperty, scaleAnim);
        scale.BeginAnimation(ScaleTransform.ScaleYProperty, scaleAnim);
        ring.BeginAnimation(OpacityProperty, opacityAnim);
    }

    private static void StartDotBounce(TranslateTransform target, int delayMs)
    {
        var bounce = new DoubleAnimationUsingKeyFrames
        {
            Duration = TimeSpan.FromMilliseconds(680),
            BeginTime = TimeSpan.FromMilliseconds(delayMs),
            RepeatBehavior = RepeatBehavior.Forever
        };
        bounce.KeyFrames.Add(new EasingDoubleKeyFrame(-3.5, KeyTime.FromTimeSpan(TimeSpan.FromMilliseconds(180)),
            new SineEase { EasingMode = EasingMode.EaseOut }));
        bounce.KeyFrames.Add(new EasingDoubleKeyFrame(0, KeyTime.FromTimeSpan(TimeSpan.FromMilliseconds(380)),
            new SineEase { EasingMode = EasingMode.EaseIn }));
        bounce.KeyFrames.Add(new LinearDoubleKeyFrame(0, KeyTime.FromTimeSpan(TimeSpan.FromMilliseconds(680))));
        target.BeginAnimation(TranslateTransform.YProperty, bounce);
    }

    private void StopDotBounces()
    {
        TypingDot1.BeginAnimation(TranslateTransform.YProperty, null);
        TypingDot2.BeginAnimation(TranslateTransform.YProperty, null);
        TypingDot3.BeginAnimation(TranslateTransform.YProperty, null);
        TypingDot1.Y = TypingDot2.Y = TypingDot3.Y = 0;
    }

    private void EnsureShown()
    {
        if (_hwnd == 0)
            _hwnd = new WindowInteropHelper(this).EnsureHandle();
        EnsureWindowStyles();
        if (!IsVisible)
            Show();
    }

    private void FadeInIfNeeded()
    {
        if (!SystemParameters.ClientAreaAnimation)
        {
            RootCanvas.BeginAnimation(OpacityProperty, null);
            RootCanvas.Opacity = 1;
            return;
        }
        if (RootCanvas.Opacity >= 0.99 && !RootCanvas.HasAnimatedProperties)
            return;
        RootCanvas.BeginAnimation(OpacityProperty,
            new DoubleAnimation(1, TimeSpan.FromMilliseconds(140))
            {
                EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
            });
    }

    private void StartFrameLoop()
    {
        if (!_frameTimer.IsEnabled)
            _frameTimer.Start();
    }

    private void EnsureWindowStyles()
    {
        if (_styleApplied) return;
        _hwnd = new WindowInteropHelper(this).EnsureHandle();
        if (_hwnd == 0) return;
        var required = WsExTransparent | WsExToolWindow | WsExNoActivate | WsExLayered;
        var current = GetWindowLong(_hwnd, GwlExStyle);
        _ = SetWindowLong(_hwnd, GwlExStyle, current | required);
        _ = SetWindowDisplayAffinity(_hwnd, WdaExcludeFromCapture);
        _styleApplied = true;
    }

    private void ApplyPhysicalPosition(double screenX, double screenY)
    {
        if (_hwnd == 0) return;
        var (scaleX, scaleY) = GetMonitorScale((int)Math.Round(screenX), (int)Math.Round(screenY));
        var width = Math.Max(1, (int)Math.Round(OverlaySizeDips * scaleX));
        var height = Math.Max(1, (int)Math.Round(OverlaySizeDips * scaleY));
        var left = (int)Math.Round(screenX - HotspotDipsX * scaleX);
        var top = (int)Math.Round(screenY - HotspotDipsY * scaleY);
        _ = SetWindowPos(_hwnd, -1, left, top, width, height, SwpNoActivate | SwpNoOwnerZOrder);
    }

    private static (double ScaleX, double ScaleY) GetMonitorScale(int x, int y)
    {
        try
        {
            var pt = new NativePoint { X = x, Y = y };
            var monitor = MonitorFromPoint(pt, 2); // MONITOR_DEFAULTTONEAREST
            if (monitor != 0 && GetDpiForMonitor(monitor, 0, out var dpiX, out var dpiY) == 0 && dpiX > 0 && dpiY > 0)
                return (dpiX / 96.0, dpiY / 96.0);
        }
        catch (Exception ex) when (ex is DllNotFoundException or EntryPointNotFoundException)
        {
        }
        return (1.0, 1.0);
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct NativePoint
    {
        public int X;
        public int Y;
    }

    [DllImport("user32.dll", EntryPoint = "GetWindowLongW")] private static extern int GetWindowLong(nint hwnd, int index);
    [DllImport("user32.dll", EntryPoint = "SetWindowLongW")] private static extern int SetWindowLong(nint hwnd, int index, int value);
    [DllImport("user32.dll")] private static extern bool SetWindowPos(nint hwnd, nint after, int x, int y, int width, int height, uint flags);
    [DllImport("user32.dll")] private static extern bool SetWindowDisplayAffinity(nint hwnd, uint affinity);
    [DllImport("user32.dll")] private static extern bool GetCursorPos(out NativePoint point);
    [DllImport("user32.dll")] private static extern nint MonitorFromPoint(NativePoint pt, uint flags);
    [DllImport("shcore.dll")] private static extern int GetDpiForMonitor(nint hmonitor, int dpiType, out uint dpiX, out uint dpiY);
}
