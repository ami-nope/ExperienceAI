using System.ComponentModel;
using System.IO;
using System.Net.Http;
using System.Net.WebSockets;
using System.Windows;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Threading;
using MediaBrush = System.Windows.Media.Brush;

namespace ExperienceAI;

public partial class MainWindow : Window
{
    private readonly ConnectionStore _store = new(Path.Combine(
        Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "ExperienceAI"));
    private readonly NativeSettingsStore _nativeSettings;
    private string? _savedEndpoint;
    private readonly ActivityLogger _activityLogger = new();
    private readonly TaskBorder _taskBorder = new();
    private readonly NativeActionHud _actionHud = new();
    private readonly AgentCursorOverlay _agentCursor = new();
    private readonly ExperienceAI.LocalAI.DesktopWorldState _desktopWorld = new();
    private readonly ExperienceAI.LocalAI.MemoryStore _memoryStore = new();
    private readonly AgentInspectorStore _inspectorStore = new();
    private readonly ExperienceAI.LocalAI.MiniLmEmbedder _miniLm;
    private readonly ExperienceAI.LocalAI.LocalLlamaRuntime _llamaRuntime;
    private readonly ExperienceAI.LocalAI.LocalGoalExecutor _localGoalExecutor;
    private CancellationTokenSource? _localGoalCts;
    private readonly DispatcherTimer _borderHoldTimer;
    private bool _nativeActionActive;
    private readonly RestrictedCommandDispatcher _dispatcher;
    private readonly VisualAutopilotGate _visualGate = new();
    private readonly ManualInputMonitor _manualInputMonitor;
    private readonly WebSocketConnection _connection;
    private readonly string _deviceId;
    private readonly VisualDesktopController _desktop;
    private ForegroundDiagnostics? _diagnostics;
    private string? _activeTask;
    private string? _activeBrowserTaskId;
    private CancellationTokenSource? _session;
    private TaskCompletionSource<bool>? _pendingApproval;
    private bool _allowClose;
    private bool _initializingBrowserAccess = true;
    private enum ConnectionState { Disconnected, Connecting, Connected, Stopping }
    private ConnectionState _state = ConnectionState.Disconnected;

    public MainWindow()
    {
        InitializeComponent();
        _nativeSettings = new NativeSettingsStore(Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "ExperienceAI"));
        _deviceId = DeviceIdentity.GetOrCreate();
        EndpointTextBox.TextChanged += (_, _) => UpdateSavedHint();
        TokenBox.PasswordChanged += (_, _) => UpdateSavedHint();
        RestoreConnection();
        try
        {
            var browserAuthorized = _nativeSettings.Current.BrowserAccessAuthorized;
            BrowserAccessCheckBox.IsChecked = browserAuthorized;
            BrowserCompanion.SetAppBrowserAuthorization(browserAuthorized);
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or InvalidDataException or
                                   System.Text.Json.JsonException or ArgumentException)
        {
            BrowserAccessCheckBox.IsChecked = true;
            BrowserCompanion.SetAppBrowserAuthorization(true);
            ShowFeedback("Native capability settings could not be loaded. Open Native settings to repair them.");
            LogActivity("Native capability settings could not be loaded: " + ex.Message);
        }
        finally
        {
            _initializingBrowserAccess = false;
        }
        _manualInputMonitor = new ManualInputMonitor(_visualGate, () => IsActive, LogActivity);
        DeviceNameText.Text = $"{Environment.MachineName} · {_deviceId[..8]}";
        DeviceNameText.ToolTip = _deviceId;
        _borderHoldTimer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(1350) };
        _borderHoldTimer.Tick += (_, _) =>
        {
            _borderHoldTimer.Stop();
            if (!_nativeActionActive && _activeTask is null)
                UpdateTaskBorder();
        };
        _dispatcher = new RestrictedCommandDispatcher(
            _visualGate, RequestSensitiveApprovalAsync, LogActivity, _nativeSettings);
        _dispatcher.SetCursorPresenter(_agentCursor);
        var localAiPaths = ExperienceAI.LocalAI.LocalAiAssetPaths.Resolve();
        _miniLm = ExperienceAI.LocalAI.MiniLmEmbedder.TryCreate(localAiPaths);
        _llamaRuntime = new ExperienceAI.LocalAI.LocalLlamaRuntime(localAiPaths);
        _desktopWorld.StartWatching();
        _ = Task.Run(async () =>
        {
            if (localAiPaths.HasQwenLlama)
                await _llamaRuntime.EnsureReadyAsync().ConfigureAwait(false);
        });
        _dispatcher.NativeActionChanged += status => Dispatcher.BeginInvoke(() =>
        {
            _nativeActionActive = status.Active;
            if (_activeBrowserTaskId is not null || _activeTask is not null) return;
            _actionHud.UpdateStatus(status);
            if (status.Active)
            {
                _borderHoldTimer.Stop();
                if (_activeTask is null)
                    _taskBorder.Show(TaskBorder.Mode.Orchestrating);
            }
            else if (_activeTask is null)
            {
                _borderHoldTimer.Stop();
                _borderHoldTimer.Start();
            }
            if (_activeTask is null)
            {
                TaskStateText.Text = status.Active ? status.Action : "No active task";
                TaskObjectiveText.Text = status.Active ? status.Target : "No objective is running.";
                TaskProgressText.Text = status.Active ? "Running native desktop action…" : "";
            }
        });
        var browserActive = false;
        BrowserCompanion.CanSample = () => _visualGate.IsEnabled;
        BrowserCompanion.Status += (state, running) => Dispatcher.BeginInvoke(() =>
        {
            if (_activeBrowserTaskId is null && !_nativeActionActive && _activeTask is null && (running || browserActive))
                _actionHud.UpdateStatus(new NativeActionStatus(running, "EXPaiBr", state));
            browserActive = running;
        });
        BrowserCompanion.AwarenessUpdated += res =>
        {
            try
            {
                string hoveredName = "", hoveredRole = "", focusedName = "", selectedText = "";
                var focusedEditable = false;
                var dialogs = 0;
                if (res.Awareness is { ValueKind: System.Text.Json.JsonValueKind.Object } aw)
                {
                    if (aw.TryGetProperty("hovered", out var h) && h.ValueKind == System.Text.Json.JsonValueKind.Object)
                    {
                        hoveredName = h.TryGetProperty("name", out var hn) ? hn.GetString() ?? "" : "";
                        hoveredRole = h.TryGetProperty("role", out var hr) ? hr.GetString() ?? "" : "";
                    }
                    if (aw.TryGetProperty("focused", out var f) && f.ValueKind == System.Text.Json.JsonValueKind.Object)
                    {
                        focusedName = f.TryGetProperty("name", out var fn) ? fn.GetString() ?? "" : "";
                        focusedEditable = f.TryGetProperty("editable", out var fe) && fe.GetBoolean();
                    }
                    selectedText = aw.TryGetProperty("selectedText", out var st) ? st.GetString() ?? "" : "";
                    dialogs = aw.TryGetProperty("dialogs", out var dg) && dg.TryGetInt32(out var dv) ? dv : 0;
                }
                _desktopWorld.UpdateBrowserAwareness(new ExperienceAI.LocalAI.BrowserAwarenessCache(
                    res.PageURL ?? "", res.PageTitle ?? "", res.TabId ?? 0,
                    res.ObservationVersion ?? 0, res.SemanticStateVersion ?? "", res.NavigationGeneration ?? 0,
                    hoveredName, hoveredRole, focusedName, focusedEditable, selectedText, dialogs, res.Loading,
                    DateTimeOffset.UtcNow));
            }
            catch
            {
            }
        };
        _actionHud.CancelRequested += () =>
        {
            _localGoalCts?.Cancel();
            BrowserCompanion.CancelAllInFlight();
            if (_activeBrowserTaskId is { } id)
            {
                if (_connection?.IsConnected == true)
                    _ = _connection.SendAppTaskAsync(Guid.NewGuid().ToString("N"), "cancel", taskId: id);
                EndBrowserActivity(id, "cancelled");
            }
            else if (browserActive) BrowserCompanion.Stop();
            _borderHoldTimer.Stop();
            _nativeActionActive = false;
            _agentCursor.Hide(immediate: true);
            _actionHud.UpdateStatus(new NativeActionStatus(false, string.Empty, string.Empty), immediateHide: true);
            if (_activeTask is { } activeTaskId && _visualGate.CancelTask(activeTaskId))
                LogActivity("Active visual task cancelled from feedback overlay.");
            _localGoalCts?.Cancel();
            if (_dispatcher.CancelActiveNativeAction())
                LogActivity("Active native action cancelled from feedback overlay.");
            UpdateTaskBorder();
        };
        _desktop = _dispatcher.Desktop;
        _connection = new WebSocketConnection(
            _dispatcher,
            LogActivity,
            LogCommandActivity);
        _localGoalExecutor = new ExperienceAI.LocalAI.LocalGoalExecutor(
            _dispatcher,
            _desktopWorld,
            _miniLm,
            new ExperienceAI.LocalAI.LocalQwenPlanner(_llamaRuntime),
            _agentCursor,
            new ExperienceAI.LocalAI.WebSocketCloudEscalationSink(_connection),
            status => Dispatcher.BeginInvoke(() =>
            {
                if (_activeTask is null && _activeBrowserTaskId is null && !_nativeActionActive)
                {
                    _actionHud.UpdateStatus(status);
                    _taskBorder.Show(status.Active ? TaskBorder.Mode.Orchestrating : TaskBorder.Mode.Off);
                }
            }),
            _memoryStore);
        _connection.AppTaskUpdated += update => Dispatcher.BeginInvoke(() => HandleAppTaskUpdate(update));
        _connection.AppTaskReplied += reply => Dispatcher.BeginInvoke(() => HandleAppTaskReply(reply));
        _connection.InspectorTraceReceived += trace => Dispatcher.BeginInvoke(() => HandleInspectorTrace(trace));
        _taskBorder.Failed += () => LogActivity("Windows could not display the task border.");
        _visualGate.EnabledChanged += enabled => Dispatcher.BeginInvoke(() =>
        {
            if (!enabled) _manualInputMonitor.Stop();
            ModeHeading.Text = enabled ? "Available in this session" : "Available while restricted";
            VisualModeText.Text = enabled ? "Visual Autopilot" : "Restricted";
            VisualModeWarning.Visibility = enabled ? Visibility.Visible : Visibility.Collapsed;
            EnableVisualButton.IsEnabled = !enabled;
            StopButton.IsEnabled = enabled || _session is not null;
        });
        _visualGate.TaskChanged += update => Dispatcher.BeginInvoke(() =>
        {
            _activeTask = update.Active ? update.TaskId : null;
            UpdateTaskBorder();
            _diagnostics?.SetTask(_activeTask);
            if (!update.Active && _activeBrowserTaskId is not null) return;
            var paused = update.Active && _visualGate.IsTaskPaused(update.TaskId);
            var waiting = update.Active && _visualGate.WaitingForForeground(update.TaskId);
            var stateLabel = !update.Active ? "No active task" :
                waiting ? "Waiting for focus" :
                paused ? "Task paused" : "Visual Autopilot";
            TaskStateText.Text = stateLabel;
            TaskObjectiveText.Text = update.Active ? update.Objective : "No objective is running.";
            TaskProgressText.Text = update.Progress;
            TaskObjectiveText.ToolTip = update.Active ? update.Objective : null;
            ResumeTaskButton.Visibility = paused && !waiting
                ? Visibility.Visible
                : Visibility.Collapsed;
            if (update.Active)
            {
                _borderHoldTimer.Stop();
                if (paused)
                    _agentCursor.Hide();
                var hudTarget = string.IsNullOrWhiteSpace(update.Progress) ? update.Objective : update.Progress;
                _actionHud.UpdateStatus(new NativeActionStatus(true, stateLabel, hudTarget, update.TaskId));
            }
            else if (!_nativeActionActive)
            {
                _agentCursor.Hide();
                _actionHud.UpdateStatus(new NativeActionStatus(false, string.Empty, string.Empty));
            }
        });
        Loaded += (_, _) => UpdateMapMotion();
        IsVisibleChanged += (_, _) => UpdateMapMotion();
        StateChanged += (_, _) => UpdateMapMotion();
        SystemParameters.StaticPropertyChanged += MotionPreferenceChanged;
        Closed += (_, _) =>
        {
            SystemParameters.StaticPropertyChanged -= MotionPreferenceChanged;
            _actionHud.Close();
            _agentCursor.Dispose();
            _localGoalCts?.Cancel();
            _localGoalCts?.Dispose();
            _desktopWorld.Dispose();
            _miniLm.Dispose();
            _llamaRuntime.Dispose();
            _taskBorder.Dispose();
            _manualInputMonitor.Dispose();
        };
        LogActivity("Agent ready in Restricted mode.");
    }

    public void CloseFromTray()
    {
        _allowClose = true;
        EmergencyStop();
        Close();
    }

    public void EmergencyStopFromTray() => EmergencyStop();

    private static bool StorageError(Exception ex) => ex is IOException or UnauthorizedAccessException or
        System.Security.Cryptography.CryptographicException or System.Text.Json.JsonException or InvalidDataException;

    private void RestoreConnection()
    {
        try
        {
            _savedEndpoint = _store.Load()?.Endpoint;
            if (_savedEndpoint is not null) EndpointTextBox.Text = _savedEndpoint;
            ForgetButton.Visibility = _savedEndpoint is null ? Visibility.Collapsed : Visibility.Visible;
            UpdateSavedHint();
        }
        catch (Exception ex) when (StorageError(ex))
        {
            ForgetButton.Visibility = Visibility.Visible;
            ShowFeedback("Saved sign-in is unreadable. Enter it again or forget it.");
        }
    }

    private void UpdateSavedHint()
    {
        using var secret = TokenBox.SecurePassword;
        SavedHint.Visibility = _savedEndpoint == EndpointTextBox.Text.Trim() && secret.Length == 0
            ? Visibility.Visible : Visibility.Collapsed;
    }

    private void Forget_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            _store.Forget();
            _savedEndpoint = null;
            ForgetButton.Visibility = SavedHint.Visibility = InputFeedback.Visibility = Visibility.Collapsed;
            TokenBox.Clear();
            if (_session is null) EndpointTextBox.Text = "wss://";
            RememberConnection.IsChecked = false;
            LogActivity("Saved sign-in removed.");
        }
        catch (Exception ex) when (StorageError(ex)) { ShowFeedback("Could not remove the saved sign-in."); }
    }

    private async void Connect_Click(object sender, RoutedEventArgs e)
    {
        if (_session is not null) return;

        InputFeedback.Visibility = Visibility.Collapsed;
        if (!Uri.TryCreate(EndpointTextBox.Text.Trim(), UriKind.Absolute, out var endpoint) ||
            endpoint.Scheme != "wss" || string.IsNullOrEmpty(endpoint.Host) ||
            endpoint.UserInfo.Length > 0 || endpoint.Fragment.Length > 0)
        {
            ShowFeedback("Enter a wss:// address with a host and no embedded credentials or fragment.");
            EndpointTextBox.Focus();
            return;
        }

        var address = EndpointTextBox.Text.Trim();
        var token = TokenBox.Password;
        if (token.Length == 0 && _savedEndpoint == address)
        {
            try
            {
                var profile = _store.Load();
                if (profile?.Matches(address) == true) token = profile.Token;
            }
            catch (Exception ex) when (StorageError(ex))
            {
                ShowFeedback("Could not unlock the saved token. Enter a new token.");
                return;
            }
        }
        if (string.IsNullOrWhiteSpace(token) || token.Any(c => c < '!' || c > '~'))
        {
            ShowFeedback("Enter a bearer token without spaces or control characters.");
            TokenBox.Focus();
            return;
        }

        using var session = new CancellationTokenSource();
        _session = session;
        EndpointTextBox.IsEnabled = TokenBox.IsEnabled = ConnectButton.IsEnabled = false;
        RememberConnection.IsEnabled = ForgetButton.IsEnabled = false;
        StopButton.IsEnabled = true;
        ConnectButton.Content = "Connecting…";
        SetState(ConnectionState.Connecting, "Opening a secure connection…");
        LogActivity($"Connecting to {endpoint.Host}.");
        try
        {
            await _connection.RunAsync(endpoint, token, _deviceId, () =>
            {
                try
                {
                    if (RememberConnection.IsChecked == true)
                    {
                        _store.Save(new ConnectionProfile { Endpoint = address, Token = token });
                        _savedEndpoint = address;
                    }
                    else
                    {
                        _store.Forget();
                        _savedEndpoint = null;
                    }
                    ForgetButton.Visibility = _savedEndpoint is null ? Visibility.Collapsed : Visibility.Visible;
                }
                catch (Exception ex) when (StorageError(ex))
                {
                    ShowFeedback("Connected, but Windows could not update the saved sign-in.");
                }
                token = string.Empty;
                TokenBox.Clear();
                UpdateSavedHint();
                ForgetButton.IsEnabled = true;
                ConnectButton.Content = "Connected";
                SetState(ConnectionState.Connected, $"Connected to {endpoint.Host}.");
                LogActivity("Secure connection established.");
            }, session.Token);

            if (!session.IsCancellationRequested) LogActivity("The agent endpoint closed the connection.");
        }
        catch (Exception ex) when (session.IsCancellationRequested &&
                                   ex is OperationCanceledException or WebSocketException or HttpRequestException)
        {
            // The local stop already recorded the session ending.
        }
        catch (Exception ex) when (ex is WebSocketException or HttpRequestException or ArgumentException or TimeoutException)
        {
            ShowFeedback(ex.Message);
            LogActivity("Connection error: " + ex.Message);
        }
        catch (OperationCanceledException)
        {
            ShowFeedback("The connection was cancelled unexpectedly.");
            LogActivity("The connection was cancelled unexpectedly.");
        }
        catch (Exception ex)
        {
            ShowFeedback("Connection ended unexpectedly: " + ex.Message);
            LogActivity("Connection error: " + ex.Message);
        }
        finally
        {
            _visualGate.EmergencyStop();
            _session = null;
            EndpointTextBox.IsEnabled = TokenBox.IsEnabled = ConnectButton.IsEnabled = true;
            RememberConnection.IsEnabled = ForgetButton.IsEnabled = true;
            StopButton.IsEnabled = false;
            ConnectButton.Content = "_Connect";
            SetState(ConnectionState.Disconnected, "Connect this PC to your agent.");
        }
    }

    private void ShowFeedback(string message)
    {
        InputFeedback.Text = message;
        InputFeedback.Visibility = Visibility.Visible;
    }

    private void SetState(ConnectionState state, string summary)
    {
        _state = state;
        var brushKey = state switch
        {
            ConnectionState.Disconnected => "OfflineBrush",
            ConnectionState.Connected => "OnlineBrush",
            _ => "PendingBrush"
        };
        ConnectionStatus.Text = state.ToString();
        ConnectionStatusDot.Fill = (MediaBrush)FindResource(brushKey);
        RouteSummary.Text = summary;
        StopButton.IsEnabled = _visualGate.IsEnabled || state is ConnectionState.Connecting or ConnectionState.Connected;
        var connected = state == ConnectionState.Connected;
        InAppTaskInput.IsEnabled = connected;
        RunInAppTaskButton.IsEnabled = connected;
        if (state == ConnectionState.Disconnected)
        {
            if (_activeBrowserTaskId is { } id) EndBrowserActivity(id, "cancelled");
            CancelInAppTaskButton.Visibility = Visibility.Collapsed;
        }
        RouteLine.StrokeDashArray = connected ? null : new DoubleCollection { 3, 3 };
        AgentNode.Fill = (MediaBrush)FindResource(connected ? "OnlineBrush" : "MapIdleNode");
        UpdateMapMotion();
    }

    private void MotionPreferenceChanged(object? sender, PropertyChangedEventArgs e)
    {
        if (e.PropertyName == nameof(SystemParameters.ClientAreaAnimation))
            Dispatcher.InvokeAsync(UpdateMapMotion);
    }

    private void UpdateMapMotion()
    {
        CoreRotation.BeginAnimation(RotateTransform.AngleProperty, null);
        RouteLine.BeginAnimation(System.Windows.Shapes.Shape.StrokeDashOffsetProperty, null);
        SignalPosition.BeginAnimation(MatrixTransform.MatrixProperty, null);
        Signal.Visibility = Visibility.Collapsed;
        if (!IsLoaded || !IsVisible || WindowState == WindowState.Minimized ||
            !SystemParameters.ClientAreaAnimation) return;

        var connecting = _state == ConnectionState.Connecting;
        var rotation = new DoubleAnimation(0, 360, TimeSpan.FromSeconds(connecting ? 12 : 36))
        {
            RepeatBehavior = RepeatBehavior.Forever
        };
        Timeline.SetDesiredFrameRate(rotation, 30);
        CoreRotation.BeginAnimation(RotateTransform.AngleProperty, rotation);

        if (connecting)
        {
            var dashes = new DoubleAnimation(0, -6, TimeSpan.FromSeconds(1.2))
            {
                RepeatBehavior = RepeatBehavior.Forever
            };
            Timeline.SetDesiredFrameRate(dashes, 30);
            RouteLine.BeginAnimation(System.Windows.Shapes.Shape.StrokeDashOffsetProperty, dashes);
        }
        else if (_state == ConnectionState.Connected)
        {
            var travel = new MatrixAnimationUsingPath
            {
                PathGeometry = (PathGeometry)RouteLine.Data,
                Duration = TimeSpan.FromSeconds(3.5),
                RepeatBehavior = RepeatBehavior.Forever
            };
            Timeline.SetDesiredFrameRate(travel, 30);
            SignalPosition.BeginAnimation(MatrixTransform.MatrixProperty, travel);
            Signal.Visibility = Visibility.Visible;
        }
    }

    private void UpdateTaskBorder()
    {
        if (_activeTask is null || !_visualGate.TryGetTaskToken(_activeTask, out _))
            _taskBorder.Show(_activeBrowserTaskId is not null || _nativeActionActive
                ? TaskBorder.Mode.Orchestrating : TaskBorder.Mode.Off);
        else if (_visualGate.IsTaskPaused(_activeTask))
            _taskBorder.Show(TaskBorder.Mode.Waiting);
        else
            _taskBorder.Show(_pendingApproval is null ? TaskBorder.Mode.Active : TaskBorder.Mode.Approval);
    }

    private void EmergencyStop_Click(object sender, RoutedEventArgs e) => EmergencyStop();

    private void EmergencyStop()
    {
        BrowserCompanion.Stop();
        if (_activeBrowserTaskId is { } activeBrowserId && _connection.IsConnected)
        {
            _ = _connection.SendAppTaskAsync(Guid.NewGuid().ToString("N"), "cancel", taskId: activeBrowserId);
            EndBrowserActivity(activeBrowserId, "cancelled");
        }
        _diagnostics?.Reset();
        var wasEnabled = _visualGate.IsEnabled;
        _visualGate.EmergencyStop();
        _borderHoldTimer.Stop();
        _nativeActionActive = false;
        _dispatcher.CancelActiveNativeAction();
        _localGoalCts?.Cancel();
        _agentCursor.Hide(immediate: true);
        _actionHud.UpdateStatus(new NativeActionStatus(false, string.Empty, string.Empty), immediateHide: true);
        _taskBorder.Show(TaskBorder.Mode.Off);
        ResolveSensitiveApproval(false);
        if (_session is not null && !_session.IsCancellationRequested)
        {
            StopButton.IsEnabled = false;
            SetState(ConnectionState.Stopping, "Stopping the task and connection…");
            _session.Cancel();
        }
        if (wasEnabled || _session is not null)
            LogActivity("Emergency stop activated; Visual Autopilot is disabled.");
    }

    private void EnableVisual_Click(object sender, RoutedEventArgs e)
    {
        var consent = System.Windows.MessageBox.Show(
            this,
            "Visual Autopilot can send desktop screenshots to the configured AI provider and use mouse, keyboard, and window controls for an authorized task. It cannot run shell commands, and some sensitive actions will ask you first. Enable it for this app session?",
            "Enable Visual Autopilot",
            MessageBoxButton.YesNo,
            MessageBoxImage.Warning);
        if (consent != MessageBoxResult.Yes) return;

        try
        {
            _manualInputMonitor.Start();
        }
        catch (Win32Exception ex)
        {
            ShowFeedback("Visual Autopilot could not start the manual-input safety monitor: " + ex.Message);
            LogActivity("Visual Autopilot was not enabled because its manual-input monitor could not start.");
            return;
        }

        if (_visualGate.Enable())
            LogActivity("Visual Autopilot enabled locally; screenshot and desktop actions are authorized for this session.");
    }

    private async void ResumeTask_Click(object sender, RoutedEventArgs e)
    {
        if (_activeTask is not { } id) return;
        ResumeTaskButton.IsEnabled = false;
        try
        {
            if (!await _desktop.ResumeManuallyAsync(id) && _activeTask == id)
                TaskProgressText.Text = "Waiting for the original target. Resume when it is available.";
        }
        catch (OperationCanceledException) { }
        catch (Exception ex) when (ex is InvalidOperationException or System.Runtime.InteropServices.ExternalException)
        {
            if (_activeTask == id) TaskProgressText.Text = ex.Message;
        }
        finally { ResumeTaskButton.IsEnabled = true; }
    }

    private void Diagnostics_Click(object sender, RoutedEventArgs e)
    {
        if (_diagnostics is null)
        {
            _diagnostics = new ForegroundDiagnostics(_desktop, _visualGate) { Owner = this };
            _diagnostics.Closed += (_, _) => _diagnostics = null;
            _diagnostics.Show();
        }
        _diagnostics.SetTask(_activeTask);
        _diagnostics.Activate();
    }

    private void BrowserAccessCheckBox_Changed(object sender, RoutedEventArgs e)
    {
        if (_initializingBrowserAccess) return;
        var authorized = BrowserAccessCheckBox.IsChecked == true;
        BrowserCompanion.SetAppBrowserAuthorization(authorized);
        try
        {
            _nativeSettings.Save(_nativeSettings.Current with { BrowserAccessAuthorized = authorized });
            LogActivity(authorized
                ? "Browser automation enabled (always allowed across tabs)."
                : "Browser automation disabled in ExperienceAI.");
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or InvalidDataException or
                                   System.Text.Json.JsonException or ArgumentException)
        {
            ShowFeedback("Could not save browser automation setting: " + ex.Message);
            LogActivity("Could not save browser automation setting: " + ex.Message);
        }
    }

    private void ConfigureNative_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            var settings = new NativeSettingsWindow(_nativeSettings) { Owner = this };
            if (settings.ShowDialog() == true)
                LogActivity("Native capability settings saved.");
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or InvalidDataException or
                                   System.Text.Json.JsonException or ArgumentException)
        {
            ShowFeedback("Native capability settings could not be opened: " + ex.Message);
            LogActivity("Native capability settings could not be opened: " + ex.Message);
        }
    }

    private async Task<bool> RequestSensitiveApprovalAsync(string description, CancellationToken cancellationToken)
    {
        if (cancellationToken.IsCancellationRequested)
            return false;

        var completion = new TaskCompletionSource<bool>(TaskCreationOptions.RunContinuationsAsynchronously);
        await Dispatcher.InvokeAsync(() =>
        {
            if (cancellationToken.IsCancellationRequested || _pendingApproval is not null)
            {
                completion.TrySetResult(false);
                return;
            }

            _pendingApproval = completion;
            UpdateTaskBorder();
            ApprovalDescription.Text = description;
            SensitiveApprovalPanel.Visibility = Visibility.Visible;
            LogActivity("A native or desktop action is awaiting local approval.");
        });
        if (completion.Task.IsCompleted) return await completion.Task;
        using var registration = cancellationToken.Register(() =>
            Dispatcher.BeginInvoke(() => ResolveSensitiveApproval(false)));
        return await completion.Task.ConfigureAwait(false);
    }

    private void ApproveSensitiveAction_Click(object sender, RoutedEventArgs e)
    {
        LogActivity("A local action was approved.");
        ResolveSensitiveApproval(true);
    }

    private void DenySensitiveAction_Click(object sender, RoutedEventArgs e)
    {
        LogActivity("A local action was denied.");
        ResolveSensitiveApproval(false);
    }

    private void ResolveSensitiveApproval(bool approved)
    {
        if (!Dispatcher.CheckAccess())
        {
            _ = Dispatcher.BeginInvoke(() => ResolveSensitiveApproval(approved));
            return;
        }

        SensitiveApprovalPanel.Visibility = Visibility.Collapsed;
        ApprovalDescription.Text = string.Empty;
        var completion = _pendingApproval;
        _pendingApproval = null;
        UpdateTaskBorder();
        completion?.TrySetResult(approved);
    }

    private void InAppTaskInput_TextChanged(object sender, System.Windows.Controls.TextChangedEventArgs e)
    {
        InAppTaskPlaceholder.Visibility = string.IsNullOrEmpty(InAppTaskInput.Text)
            ? Visibility.Visible
            : Visibility.Collapsed;
    }

    private void InAppTaskInput_KeyDown(object sender, System.Windows.Input.KeyEventArgs e)
    {
        if (e.Key == System.Windows.Input.Key.Enter)
        {
            e.Handled = true;
            _ = SubmitInAppTaskAsync();
        }
    }

    private async void RunInAppTask_Click(object sender, RoutedEventArgs e) => await SubmitInAppTaskAsync();

    private async Task SubmitInAppTaskAsync()
    {
        var text = InAppTaskInput.Text.Trim();
        if (string.IsNullOrEmpty(text)) return;
        InAppTaskInput.Clear();
        RunInAppTaskButton.IsEnabled = false;
        _localGoalCts?.Cancel();
        _localGoalCts?.Dispose();
        var cts = new CancellationTokenSource();
        _localGoalCts = cts;
        try
        {
            var now = DateTimeOffset.Now;
            if (_activeBrowserTaskId is { } activeTaskId && _connection.IsConnected)
            {
                var lowerText = text.Trim().ToLowerInvariant();
                if (lowerText is "stop" or "cancel" or "abort" or "nevermind" or "never mind")
                {
                    await _connection.SendAppTaskAsync(Guid.NewGuid().ToString("N"), "cancel", taskId: activeTaskId);
                    PrependActivity(now, "Cancellation requested for active task.",
                        new ActivityEntry(now.ToString("HH:mm:ss"), "Cancel task", "STOP", true, "Sent cancel request."));
                    return;
                }
                var steered = await _connection.SendAppTaskAsync(Guid.NewGuid().ToString("N"), "correct", message: text, taskId: activeTaskId);
                if (steered)
                {
                    PrependActivity(now, "Mid-task correction: " + text,
                        new ActivityEntry(now.ToString("HH:mm:ss"), "Steer: " + text, "STEER", true, "Applied correction to running task."));
                    TaskProgressText.Text = "Steering: " + text;
                    return;
                }
            }
            var localResult = await _localGoalExecutor.ExecuteAsync(text, cts.Token);
            if (localResult.CompletedLocally)
            {
                var localTrace = new InspectorTaskTrace
                {
                    TaskId = "local-" + Guid.NewGuid().ToString("N")[..10],
                    Version = _inspectorStore.AppVersion,
                    Objective = text,
                    Status = localResult.Ok ? "completed" : "failed",
                    RoutingDecision = localResult.TierUsed,
                    EscalationTier = localResult.TierUsed.StartsWith("L0", StringComparison.OrdinalIgnoreCase) || localResult.TierUsed.StartsWith("level0", StringComparison.OrdinalIgnoreCase) ? "L0" : "L1",
                    ExecutionBackend = localResult.TierUsed,
                    StartedAt = now,
                    FinishedAt = DateTimeOffset.Now,
                    DurationMs = localResult.TotalMs,
                    TotalAiMs = localResult.LlmMs,
                    TotalAiCalls = localResult.LlmMs > 0 ? 1 : 0,
                    TotalOperationMs = localResult.ExecutionMs,
                    Summary = localResult.Reply,
                    Steps =
                    [
                        new InspectorStepRecord { Label = "Intent routing", Operation = "intent_routing", Ok = true, DurationMs = localResult.EmbedMs, ExpectedOutcome = "local_route", ObservedOutcome = localResult.TierUsed, Timestamp = now },
                        new InspectorStepRecord { Label = "Local execution", Operation = localResult.TierUsed, Ok = localResult.Ok, DurationMs = localResult.ExecutionMs, ExpectedOutcome = "action_executed", ObservedOutcome = localResult.Reply, Timestamp = DateTimeOffset.Now }
                    ]
                };
                _inspectorStore.RecordTrace(localTrace);
                var details = AgentInspectorStore.FormatTimelineSummary(localTrace);
                PrependActivity(now, $"Local [{localResult.TierUsed}]: {localResult.Reply}",
                    new ActivityEntry(now.ToString("HH:mm:ss"), text, "LOCAL", true, details, localTrace));
                TaskStateText.Text = "Completed locally";
                TaskObjectiveText.Text = text;
                TaskProgressText.Text = $"{localResult.Reply} · {localResult.TotalMs} ms";
                return;
            }
            if (localResult.Escalated)
            {
                PrependActivity(now, $"Escalated [{localResult.EscalateTier}]: {text}",
                    new ActivityEntry(now.ToString("HH:mm:ss"), text, (localResult.EscalateTier ?? "LUNA").ToUpperInvariant(), true, localResult.Reply));
                return;
            }
            if (!_connection.IsConnected)
            {
                LogActivity("Could not send command — connection is not active.");
                return;
            }
            var sent = await _connection.SendAppTaskAsync(Guid.NewGuid().ToString("N"), "run", message: text);
            if (!sent)
                LogActivity("Could not send command — connection is not active.");
            else
                PrependActivity(now, "In-app task: " + text,
                    new ActivityEntry(now.ToString("HH:mm:ss"), "In-app: " + text, "RUN", true, "Sent to ExperienceAI bridge."));
        }
        catch (OperationCanceledException)
        {
            LogActivity("Local task cancelled.");
        }
        catch (Exception ex)
        {
            LogActivity("Could not send command: " + ex.Message);
        }
        finally
        {
            RunInAppTaskButton.IsEnabled = _state == ConnectionState.Connected || _miniLm.IsReady || _llamaRuntime.IsReady;
        }
    }

    private async void CancelInAppTask_Click(object sender, RoutedEventArgs e)
    {
        var taskId = _activeBrowserTaskId;
        _localGoalCts?.Cancel();
        BrowserCompanion.CancelAllInFlight();
        CancelInAppTaskButton.IsEnabled = false;
        try
        {
            if (!string.IsNullOrEmpty(taskId) && _connection.IsConnected)
                await _connection.SendAppTaskAsync(Guid.NewGuid().ToString("N"), "cancel", taskId: taskId);
        }
        catch (Exception ex)
        {
            LogActivity("Could not cancel browser task: " + ex.Message);
        }
        finally
        {
            CancelInAppTaskButton.IsEnabled = true;
        }
    }

    private void HandleInspectorTrace(InspectorTaskTrace trace)
    {
        _inspectorStore.RecordTrace(trace);
        var now = DateTimeOffset.Now;
        var passed = string.Equals(trace.Status, "completed", StringComparison.OrdinalIgnoreCase);
        var badge = passed ? "PASS" : trace.Status.ToUpperInvariant().Replace('_', ' ');
        if (badge.Length > 10) badge = badge[..10];
        var summary = AgentInspectorStore.FormatTimelineSummary(trace);
        PrependActivity(now, $"Inspector [{trace.Status}]: {trace.Objective}",
            new ActivityEntry(now.ToString("HH:mm:ss"), trace.Objective, badge, passed, summary, trace));
    }

    private void ShowInspectorBanner(string text)
    {
        InspectorBannerText.Text = text;
        InspectorBanner.Visibility = Visibility.Visible;
    }

    private void DismissInspectorBanner_Click(object sender, RoutedEventArgs e)
    {
        InspectorBanner.Visibility = Visibility.Collapsed;
    }

    private void ExportSingleTrace_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: ActivityEntry { Trace: { } trace } })
        {
            var md = AgentInspectorStore.ExportTraceToMarkdown(trace);
            var safeId = new string(trace.TaskId.Where(c => char.IsLetterOrDigit(c) || c == '-' || c == '_').Take(24).ToArray());
            var path = _inspectorStore.SaveExportFile(md, $"inspector-{safeId}-{DateTime.Now:yyyyMMdd-HHmmss}.md");
            ShowInspectorBanner($"Exported sanitized task Markdown to:\n{path}");
        }
    }

    private void ExportInspectorMarkdown_Click(object sender, RoutedEventArgs e)
    {
        var traces = _inspectorStore.ListTraces(50);
        if (traces.Count == 0)
        {
            ShowInspectorBanner("No inspector traces recorded yet. Run a command or task first.");
            return;
        }
        var cmp = _inspectorStore.CompareVersions();
        var md = AgentInspectorStore.ExportAllToMarkdown(traces, cmp);
        var path = _inspectorStore.SaveExportFile(md, $"inspector-report-{DateTime.Now:yyyyMMdd-HHmmss}.md");
        ShowInspectorBanner($"Exported {traces.Count} sanitized task(s) to:\n{path}");
    }

    private void CompareInspectorVersions_Click(object sender, RoutedEventArgs e)
    {
        var cmp = _inspectorStore.CompareVersions();
        ShowInspectorBanner(AgentInspectorStore.RenderComparisonMarkdown(cmp).TrimEnd());
    }

    private void SaveAllInspectorLogs_Click(object sender, RoutedEventArgs e)
    {
        var mdPath = _inspectorStore.SaveBundle();
        ShowInspectorBanner($"Saved .md + .txt + .jsonl inspector bundle to:\n{System.IO.Path.GetDirectoryName(mdPath)}");
    }

    private void HandleAppTaskReply(AppTaskReply reply)
    {
        var now = DateTimeOffset.Now;
        var time = now.ToString("HH:mm:ss");
        if (reply.Queued && !string.IsNullOrEmpty(reply.TaskId))
        {
            if (reply.Backend != "expaibr_dom" || _lastFinishedTask == reply.TaskId) return;
            _activeBrowserTaskId = reply.TaskId;
            UpdateTaskBorder();
            CancelInAppTaskButton.Visibility = Visibility.Visible;
            TaskStateText.Text = reply.Backend == "expaibr_dom" ? "Browser Agent" : "Visual Autopilot";
            TaskProgressText.Text = reply.Reply ?? "Running…";
            return;
        }
        var label = reply.Ok ? "PASS" : "FAILED";
        var summary = reply.Ok ? (reply.Reply ?? "Done.") : (reply.Error ?? "Command failed.");
        var details = $"Backend: {reply.Backend ?? "bridge"} · {reply.ElapsedMs} ms\n{summary}";
        PrependActivity(now, $"In-app [{label}]: {summary}", new ActivityEntry(time, summary, label, reply.Ok, details));
        if (_activeTask is null && _activeBrowserTaskId is null)
        {
            TaskStateText.Text = reply.Ok ? "Completed" : "Failed";
            TaskObjectiveText.Text = summary;
            TaskProgressText.Text = $"{reply.Backend ?? "bridge"} · {reply.ElapsedMs} ms";
        }
    }

    private string? _lastFinishedTask;

    private void EndBrowserActivity(string id, string phase)
    {
        _lastFinishedTask = id;
        _ = BrowserCompanion.Send(new { v = 1, kind = "task_end", id, phase });
        if (_activeBrowserTaskId != id) return;
        _activeBrowserTaskId = null;
        CancelInAppTaskButton.Visibility = Visibility.Collapsed;
        _borderHoldTimer.Stop();
        UpdateTaskBorder();
        if (_activeTask is null && !_nativeActionActive)
            _actionHud.UpdateStatus(new NativeActionStatus(false, string.Empty, string.Empty), immediateHide: true);
    }

    private void HandleAppTaskUpdate(AppTaskUpdate update)
    {
        var now = DateTimeOffset.Now;
        var time = now.ToString("HH:mm:ss");
        var isRunning = update.Phase is "queued" or "running" or "planning" or "observing" or "executing" or "verifying" or "recovering" or "waiting" or "waiting_for_user" or "paused";
        if (isRunning)
        {
            if (update.TaskId == _lastFinishedTask || update.Backend == "visual_autopilot") return;
            _borderHoldTimer.Stop();
            _activeBrowserTaskId = update.TaskId;
            CancelInAppTaskButton.Visibility = Visibility.Visible;
            if (_activeTask is null)
            {
                TaskStateText.Text = "Browser Agent";
                if (!string.IsNullOrEmpty(update.Objective))
                {
                    TaskObjectiveText.Text = update.Objective;
                    TaskObjectiveText.ToolTip = update.Objective;
                }
                var progress = (update.Progress ?? update.Phase).Replace("Browser: ", "").Replace('_', ' ');
                TaskProgressText.Text = progress;
                _actionHud.UpdateStatus(new NativeActionStatus(true, "Browser Agent", progress, update.TaskId));
                _taskBorder.Show(TaskBorder.Mode.Orchestrating);
            }
            return;
        }

        EndBrowserActivity(update.TaskId, update.Phase);
        var passed = update.Phase == "completed";
        var label = passed ? "PASS" : update.Phase.ToUpperInvariant().Replace('_', ' ');
        if (label.Length > 12) label = label[..12];
        var summary = !string.IsNullOrEmpty(update.Result) ? update.Result : (update.Progress ?? update.Objective ?? update.Phase);
        var details = $"Task ID: {update.TaskId}\nBackend: {update.Backend ?? "expaibr_dom"}\nStatus: {update.Phase}\nObjective: {update.Objective}\nResult: {summary}";
        PrependActivity(now, $"Browser task [{update.Phase}]: {summary}", new ActivityEntry(time, update.Objective ?? summary, label, passed, details));
        if (_activeTask is null && _activeBrowserTaskId is null)
        {
            TaskStateText.Text = passed ? "Completed" : "Stopped (" + update.Phase.Replace('_', ' ') + ")";
            TaskObjectiveText.Text = update.Objective ?? "No objective is running.";
            TaskProgressText.Text = summary;
        }
    }

    private void Window_Closing(object? sender, CancelEventArgs e)
    {
        if (_allowClose) return;
        e.Cancel = true;
        Hide();
    }

    private void ActivityRow_Click(object sender, RoutedEventArgs e)
    {
        if (sender is FrameworkElement { Tag: ActivityEntry entry } && entry.HasDetails)
            entry.IsExpanded = !entry.IsExpanded;
    }

    private void LogCommandActivity(RemoteCommand command, CommandReply reply)
    {
        var now = DateTimeOffset.Now;
        var time = now.ToString("HH:mm:ss");
        var formatted = ActivityEntryFormatter.FormatCommandActivity(command, reply);
        var entry = new ActivityEntry(time, formatted.Title, formatted.StatusLabel, formatted.Passed, formatted.Details);
        PrependActivity(now, formatted.LogLine, entry);
    }

    private void LogActivity(string message)
    {
        var now = DateTimeOffset.Now;
        var time = now.ToString("HH:mm:ss");
        var clean = message.ReplaceLineEndings(" ");
        PrependActivity(now, clean, new ActivityEntry(time, clean));
    }

    private void PrependActivity(DateTimeOffset now, string logText, ActivityEntry entry)
    {
        ActivityEntry? failure = null;
        try
        {
            _activityLogger.Write($"{now:yyyy-MM-dd HH:mm:ss zzz}  {logText}");
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException)
        {
            failure = new ActivityEntry(now.ToString("HH:mm:ss"), "Could not write the activity log. " + ex.Message, "FAILED", false, ex.Message);
        }

        Dispatcher.BeginInvoke(() =>
        {
            ActivityList.Items.Insert(0, entry);
            if (failure is not null) ActivityList.Items.Insert(0, failure);
            while (ActivityList.Items.Count > 200) ActivityList.Items.RemoveAt(ActivityList.Items.Count - 1);
        }, DispatcherPriority.Background);
    }
}
