using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Interop;

namespace ExperienceAI;

public partial class NativeActionHud : Window
{
    private const int GwlExStyle = -20;
    private const int WsExToolWindow = 0x00000080;
    private const int WsExNoActivate = 0x08000000;
    private const int WmMouseActivate = 0x0021;
    private const int MaNoActivate = 3;

    public event Action? CancelRequested;

    public NativeActionHud()
    {
        InitializeComponent();
        SourceInitialized += (_, _) => ApplyNoActivateStyle();
        SizeChanged += (_, _) => PositionBottomRight();
    }

    public void UpdateStatus(NativeActionStatus status)
    {
        if (!Dispatcher.CheckAccess())
        {
            _ = Dispatcher.BeginInvoke(() => UpdateStatus(status));
            return;
        }

        if (!status.Active)
        {
            Hide();
            return;
        }

        ActionText.Text = status.Action;
        TargetText.Text = status.Target;
        TargetText.Visibility = string.IsNullOrWhiteSpace(status.Target) ? Visibility.Collapsed : Visibility.Visible;
        PositionBottomRight();
        if (!IsVisible)
            Show();
    }

    private void PositionBottomRight()
    {
        var area = SystemParameters.WorkArea;
        Left = Math.Max(area.Left + 8, area.Right - ActualWidth - 16);
        Top = Math.Max(area.Top + 8, area.Bottom - ActualHeight - 16);
    }

    private void Cancel_Click(object sender, RoutedEventArgs e) => CancelRequested?.Invoke();

    private void ApplyNoActivateStyle()
    {
        var hwnd = new WindowInteropHelper(this).Handle;
        if (hwnd == 0) return;
        var style = GetWindowLong(hwnd, GwlExStyle);
        _ = SetWindowLong(hwnd, GwlExStyle, style | WsExToolWindow | WsExNoActivate);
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
}
