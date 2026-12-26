using System.ComponentModel;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using System.Windows.Media.Animation;

namespace ExperienceAI;

public partial class AnimatedLogo : System.Windows.Controls.UserControl
{
    public static readonly DependencyProperty IsOrchestratingProperty =
        DependencyProperty.Register(
            nameof(IsOrchestrating),
            typeof(bool),
            typeof(AnimatedLogo),
            new PropertyMetadata(false, OnStateChanged));

    public bool IsOrchestrating
    {
        get => (bool)GetValue(IsOrchestratingProperty);
        set => SetValue(IsOrchestratingProperty, value);
    }

    public AnimatedLogo()
    {
        InitializeComponent();
        Loaded += (_, _) => UpdateAnimation();
        Unloaded += (_, _) => StopAnimations();
        IsVisibleChanged += (_, _) => UpdateAnimation();
        SystemParameters.StaticPropertyChanged += OnMotionPreferenceChanged;
    }

    private static void OnStateChanged(DependencyObject d, DependencyPropertyChangedEventArgs e)
    {
        if (d is AnimatedLogo logo)
            logo.UpdateAnimation();
    }

    private void OnMotionPreferenceChanged(object? sender, PropertyChangedEventArgs e)
    {
        if (e.PropertyName == nameof(SystemParameters.ClientAreaAnimation))
            Dispatcher.InvokeAsync(UpdateAnimation);
    }

    public void EnsureAnimating() => UpdateAnimation();

    public void PauseAnimations() => StopAnimations();

    private void UpdateAnimation()
    {
        StopAnimations();
        if (!IsLoaded || !IsVisible || !SystemParameters.ClientAreaAnimation)
            return;

        var active = IsOrchestrating;
        var rotateDuration = TimeSpan.FromSeconds(active ? 2.2 : 14);
        var spin = new DoubleAnimation(0, 360, rotateDuration)
        {
            RepeatBehavior = RepeatBehavior.Forever
        };
        Timeline.SetDesiredFrameRate(spin, active ? 30 : 20);
        VortexRotation.BeginAnimation(RotateTransform.AngleProperty, spin);

        var pulseDuration = TimeSpan.FromSeconds(active ? 0.9 : 2.8);
        var starPulse = new DoubleAnimation(active ? 0.86 : 0.96, active ? 1.18 : 1.04, pulseDuration)
        {
            AutoReverse = true,
            RepeatBehavior = RepeatBehavior.Forever,
            EasingFunction = new SineEase { EasingMode = EasingMode.EaseInOut }
        };
        Timeline.SetDesiredFrameRate(starPulse, active ? 30 : 20);
        StarScale.BeginAnimation(ScaleTransform.ScaleXProperty, starPulse);
        StarScale.BeginAnimation(ScaleTransform.ScaleYProperty, starPulse);

        var haloOpacity = new DoubleAnimation(active ? 0.65 : 0.55, active ? 1.0 : 0.78, pulseDuration)
        {
            AutoReverse = true,
            RepeatBehavior = RepeatBehavior.Forever,
            EasingFunction = new SineEase { EasingMode = EasingMode.EaseInOut }
        };
        Halo.BeginAnimation(OpacityProperty, haloOpacity);

        if (active)
        {
            var starTwist = new DoubleAnimation(-14, 14, TimeSpan.FromSeconds(1.8))
            {
                AutoReverse = true,
                RepeatBehavior = RepeatBehavior.Forever,
                EasingFunction = new SineEase { EasingMode = EasingMode.EaseInOut }
            };
            Timeline.SetDesiredFrameRate(starTwist, 30);
            StarTwist.BeginAnimation(RotateTransform.AngleProperty, starTwist);

            var haloBreath = new DoubleAnimation(0.95, 1.16, pulseDuration)
            {
                AutoReverse = true,
                RepeatBehavior = RepeatBehavior.Forever,
                EasingFunction = new SineEase { EasingMode = EasingMode.EaseInOut }
            };
            HaloScale.BeginAnimation(ScaleTransform.ScaleXProperty, haloBreath);
            HaloScale.BeginAnimation(ScaleTransform.ScaleYProperty, haloBreath);

            OrbitCanvas.Opacity = 1;
            var orbit = new DoubleAnimation(360, 0, TimeSpan.FromSeconds(1.6))
            {
                RepeatBehavior = RepeatBehavior.Forever
            };
            Timeline.SetDesiredFrameRate(orbit, 30);
            OrbitRotation.BeginAnimation(RotateTransform.AngleProperty, orbit);
        }
        else
        {
            OrbitCanvas.Opacity = 0;
        }
    }

    private void StopAnimations()
    {
        VortexRotation.BeginAnimation(RotateTransform.AngleProperty, null);
        OrbitRotation.BeginAnimation(RotateTransform.AngleProperty, null);
        StarScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
        StarScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);
        StarTwist.BeginAnimation(RotateTransform.AngleProperty, null);
        HaloScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
        HaloScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);
        Halo.BeginAnimation(OpacityProperty, null);
    }
}
