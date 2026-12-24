using System.Drawing;
using System.Windows;
using Forms = System.Windows.Forms;

namespace ExperienceAI;

public partial class App : System.Windows.Application
{
    private Forms.NotifyIcon? _trayIcon;
    private Icon? _customTrayIcon;
    private MainWindow? _mainWindow;

    protected override void OnStartup(StartupEventArgs e)
    {
        VisualDesktopController.EnablePerMonitorDpiAwareness();
        base.OnStartup(e);

        ShutdownMode = ShutdownMode.OnExplicitShutdown;
        _mainWindow = new MainWindow();
        _mainWindow.Show();
        _ = Task.Run(() => BrowserCompanion.ListenAsync(CancellationToken.None));

        var menu = new Forms.ContextMenuStrip();
        menu.Items.Add("Open", null, (_, _) => ShowMainWindow());
        menu.Items.Add("Emergency stop", null, (_, _) => _mainWindow?.EmergencyStopFromTray());
        menu.Items.Add("Exit", null, (_, _) => ExitApplication());

        _customTrayIcon = LoadTrayIcon();
        _trayIcon = new Forms.NotifyIcon
        {
            Icon = _customTrayIcon ?? SystemIcons.Application,
            Text = "ExperienceAI",
            ContextMenuStrip = menu,
            Visible = true
        };
        _trayIcon.DoubleClick += (_, _) => ShowMainWindow();
    }

    private static Icon? LoadTrayIcon()
    {
        try
        {
            var resource = GetResourceStream(new Uri("pack://application:,,,/ExperienceAI.ico"));
            if (resource?.Stream is { } stream)
            {
                using (stream)
                    return new Icon(stream);
            }
        }
        catch
        {
        }

        try
        {
            if (!string.IsNullOrEmpty(Environment.ProcessPath))
                return Icon.ExtractAssociatedIcon(Environment.ProcessPath);
        }
        catch
        {
        }
        return null;
    }

    protected override void OnExit(ExitEventArgs e)
    {
        if (_trayIcon is not null)
        {
            _trayIcon.Visible = false;
            _trayIcon.Dispose();
        }
        _customTrayIcon?.Dispose();

        base.OnExit(e);
    }

    private void ShowMainWindow()
    {
        if (_mainWindow is null)
        {
            return;
        }

        _mainWindow.Show();
        _mainWindow.WindowState = WindowState.Normal;
        _mainWindow.Activate();
    }

    private void ExitApplication()
    {
        _mainWindow?.CloseFromTray();
        Shutdown();
    }
}
