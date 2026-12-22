using System.ComponentModel;
using System.IO;
using System.Net.WebSockets;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Threading;

namespace ExperienceAI;

public partial class MainWindow : Window
{
    private readonly ActivityLogger _activityLogger = new();
    private readonly RestrictedCommandDispatcher _dispatcher = new();
    private readonly WebSocketConnection _connection;
    private CancellationTokenSource? _connectionCancellation;
    private bool _allowClose;
    private bool _connected;

    public MainWindow()
    {
        InitializeComponent();
        _connection = new WebSocketConnection(_dispatcher, LogActivity, SetConnectionState);
        LogActivity("Agent started in Restricted mode.");
    }

    public void CloseFromTray()
    {
        _allowClose = true;
        EmergencyStop();
        Close();
    }

    private async void Connect_Click(object sender, RoutedEventArgs e)
    {
        if (_connected)
        {
            return;
        }

        if (!Uri.TryCreate(EndpointTextBox.Text.Trim(), UriKind.Absolute, out var endpoint) ||
            endpoint.Scheme != "wss")
        {
            SetConnectionState("Enter a valid wss:// endpoint.");
            LogActivity("Connection refused: endpoint must use wss://.");
            return;
        }

        var token = TokenBox.Password;
        if (string.IsNullOrWhiteSpace(token))
        {
            SetConnectionState("Enter the VPS bearer token.");
            LogActivity("Connection refused: bearer token was empty.");
            return;
        }

        _connectionCancellation = new CancellationTokenSource();
        ConnectButton.IsEnabled = false;
        try
        {
            await _connection.ConnectAsync(endpoint, token, _connectionCancellation.Token);
            _connected = true;
            TokenBox.Clear();
            ConnectButton.Content = "Connected";
            LogActivity("Connected to VPS using secure WebSocket.");
        }
        catch (OperationCanceledException)
        {
            SetConnectionState("Connection stopped.");
            LogActivity("Connection attempt was stopped.");
            ResetConnectionUi();
        }
        catch (WebSocketException ex)
        {
            SetConnectionState("Connection failed: " + ex.Message);
            LogActivity("WebSocket connection failed: " + ex.Message);
            ResetConnectionUi();
        }
        catch (ArgumentException ex)
        {
            SetConnectionState("Connection failed: " + ex.Message);
            LogActivity("Connection settings rejected: " + ex.Message);
            ResetConnectionUi();
        }
    }

    private void EmergencyStop_Click(object sender, RoutedEventArgs e)
    {
        EmergencyStop();
    }

    private void EmergencyStop()
    {
        if (_connectionCancellation is null)
        {
            SetConnectionState("Disconnected");
            return;
        }

        _connectionCancellation.Cancel();
        _connection.Stop();
        LogActivity("Emergency stop activated; the WebSocket was aborted.");
        ResetConnectionUi();
    }

    private void ResetConnectionUi()
    {
        _connected = false;
        ConnectButton.IsEnabled = true;
        ConnectButton.Content = "Connect";
        _connectionCancellation?.Dispose();
        _connectionCancellation = null;
    }

    private void ModeComboBox_SelectionChanged(object sender, SelectionChangedEventArgs e)
    {
        if (ModeComboBox.SelectedIndex == 1)
        {
            ModeComboBox.SelectedIndex = 0;
            System.Windows.MessageBox.Show(
                "Full Access is intentionally unavailable in this starter. No local authentication or unrestricted capabilities are implemented.",
                "Full Access unavailable",
                MessageBoxButton.OK,
                MessageBoxImage.Warning);
        }
    }

    private void Window_Closing(object? sender, CancelEventArgs e)
    {
        if (_allowClose)
        {
            return;
        }

        e.Cancel = true;
        Hide();
    }

    private void LogActivity(string message)
    {
        var entry = $"{DateTimeOffset.Now:yyyy-MM-dd HH:mm:ss zzz}  {message}";
        try
        {
            _activityLogger.Write(entry);
            Dispatcher.BeginInvoke(() =>
            {
                ActivityList.Items.Add(entry);
                ActivityList.ScrollIntoView(entry);
            }, DispatcherPriority.Background);
        }
        catch (IOException ex)
        {
            ShowLogFailure(entry, ex.Message);
        }
        catch (UnauthorizedAccessException ex)
        {
            ShowLogFailure(entry, ex.Message);
        }
    }

    private void ShowLogFailure(string entry, string error)
    {
        Dispatcher.BeginInvoke(() =>
        {
            ActivityList.Items.Add(entry);
            ActivityList.Items.Add($"AUDIT LOG WRITE FAILED: {error}");
            ActivityList.ScrollIntoView(ActivityList.Items[^1]);
        }, DispatcherPriority.Background);
    }

    private void SetConnectionState(string message)
    {
        Dispatcher.BeginInvoke(() =>
        {
            ConnectionStatus.Text = message;
            if (message.StartsWith("Disconnected", StringComparison.Ordinal) && _connected)
            {
                ResetConnectionUi();
            }
        }, DispatcherPriority.Background);
    }
}
