using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text.Json;
using System.Windows.Automation;

namespace ExperienceAI;

internal sealed record BrowserElementInfo(
    string Name,
    string Role,
    string AutomationId,
    bool Enabled,
    string? Group = null,
    string? Landmark = null,
    string? Layer = null,
    string? Description = null,
    string? Kind = null,
    bool? IsNew = null,
    JsonElement? State = null,
    string? Link = null,
    string? SearchScope = null,
    string? Region = null,
    string? ElementIdentity = null);

internal sealed record BrowserHeadingInfo(int Level, string Text);

internal sealed record BrowserTabInfo(int Id, string Title, string Origin, bool Active);

internal sealed record BrowserPlaybackInfo(
    bool Playing,
    bool Paused,
    int ReadyState,
    double CurrentTime,
    double Duration,
    bool Advancing,
    bool SrcPresent,
    double? PlaybackRate = null);

internal sealed record BrowserFrameInfo(
    string CaptureID,
    int Width,
    int Height,
    string Hash,
    string Image);

internal sealed record BrowserDomResult(
    bool Success,
    string Message,
    string? PageTitle = null,
    string? VisibleText = null,
    IReadOnlyList<BrowserElementInfo>? Elements = null,
    string? PageURL = null,
    string? ErrorCode = null,
    long? WindowActivationMs = null,
    IReadOnlyList<BrowserHeadingInfo>? Headings = null,
    string? SectionText = null,
    IReadOnlyList<BrowserTabInfo>? Tabs = null,
    IReadOnlyDictionary<string, double>? Timings = null,
    bool Loading = false,
    string? ExecutionBackend = null,
    bool? ExtensionConnected = null,
    bool? BrowserAuthorized = null,
    int? TabId = null,
    long? TransportMs = null,
    long? DomExecutionMs = null,
    long? PageWaitMs = null,
    long? VerificationMs = null,
    string? FallbackReason = null,
    BrowserPlaybackInfo? Playback = null,
    string? ActiveProfile = null,
    BrowserFrameInfo? Frame = null,
    string? ObservationId = null,
    int? ObservationVersion = null,
    string? SemanticStateVersion = null,
    int? NavigationGeneration = null,
    JsonElement? Awareness = null,
    string? DocumentId = null,
    int? Generation = null,
    JsonElement? World = null,
    JsonElement? Landmarks = null,
    JsonElement? Viewport = null,
    string? DialogText = null,
    JsonElement? Inspected = null,
    bool? Changed = null,
    string? OutcomeSummary = null,
    bool AlreadyCompleted = false,
    string? ReadinessState = null,
    string? ReadinessBlocker = null,
    IReadOnlyList<string>? LoadingIndicators = null,
    bool? ObservationComplete = null,
    string? ObservedQuery = null,
    JsonElement? ScrollInfo = null,
    JsonElement? StructuredData = null,
    int? RawElementCount = null,
    int? FilteredElementCount = null,
    int? ContentOffset = null,
    int? ContentTotalLength = null,
    bool? ContentTruncated = null);

internal interface IBrowserAutomationBackend
{
    Task<BrowserDomResult> ExecuteAsync(RemoteCommand command, CancellationToken cancellationToken);
}

internal sealed class Win32BrowserAutomationBackend(
    NativeWindowManager windowManager,
    NativeApplicationCapability apps) : IBrowserAutomationBackend
{
    private static readonly string[] SupportedBrowsers = ["chrome", "edge", "brave", "vivaldi", "opera", "chromium", "arc", "firefox"];
    private static readonly string[] CredentialKeywords =
        ["password", "passcode", "cookie", "secret", "token", "otp", "2fa", "cvv", "credit card", "api key"];

    public async Task<BrowserDomResult> ExecuteAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var op = command.Operation?.Trim().ToLowerInvariant() ?? string.Empty;
        if (op == "navigate")
            return await NavigateAsync(command, cancellationToken).ConfigureAwait(false);

        var browserWindow = await EnsureBrowserFocusedAsync(command.Browser, cancellationToken).ConfigureAwait(false);
        if (browserWindow.Window is null)
        {
            return new BrowserDomResult(false, "No supported browser window is available.",
                ErrorCode: "browser_window_unavailable", WindowActivationMs: browserWindow.ActivationMs);
        }

        var hwnd = browserWindow.Window.Root.Handle;
        var initialTitle = browserWindow.Window.Title;

        var result = op switch
        {
            "find_elements" => FindElements(hwnd, initialTitle, browserWindow.ActivationMs),
            "click_element" => await ClickElementAsync(hwnd, initialTitle, command.ElementName ?? command.Target ?? "", browserWindow.ActivationMs, cancellationToken).ConfigureAwait(false),
            "select_profile" => await SelectProfileAsync(hwnd, initialTitle, command.Target ?? command.ElementName ?? "", browserWindow.ActivationMs, cancellationToken).ConfigureAwait(false),
            "search" => await SearchAsync(hwnd, initialTitle, command.Query ?? command.Text ?? "", browserWindow.ActivationMs, cancellationToken).ConfigureAwait(false),
            "wait_transition" => await WaitForTransitionAsync(hwnd, initialTitle, browserWindow.ActivationMs, cancellationToken).ConfigureAwait(false),
            "read_visible_text" => ReadVisibleText(hwnd, initialTitle, browserWindow.ActivationMs),
            _ => new BrowserDomResult(false, "Unsupported browser_dom_action operation.", ErrorCode: "invalid_browser_operation")
        };
        return result with { PageURL = ReadCurrentUrl(hwnd) };
    }

    private async Task<BrowserDomResult> NavigateAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var openReply = await apps.OpenUrlAsync(new RemoteCommand
        {
            Id = command.Id,
            Command = "open_url",
            Url = command.Url,
            Browser = command.Browser ?? "default"
        }, cancellationToken).ConfigureAwait(false);
        if (!openReply.Ok)
            return new BrowserDomResult(false, openReply.Message, ErrorCode: openReply.ErrorCode);

        var browserWindow = await EnsureBrowserFocusedAsync(command.Browser, cancellationToken).ConfigureAwait(false);
        if (browserWindow.Window is null)
            return new BrowserDomResult(true, "Opened URL; waiting for browser window.", ErrorCode: null, WindowActivationMs: browserWindow.ActivationMs);

        var transitioned = await WaitForTransitionAsync(
            browserWindow.Window.Root.Handle, browserWindow.Window.Title, browserWindow.ActivationMs, cancellationToken).ConfigureAwait(false);
        return transitioned with
        {
            Success = true,
            Message = $"Navigated browser to {command.Url}.",
            PageURL = ReadCurrentUrl(browserWindow.Window.Root.Handle)
        };
    }

    private async Task<WindowActivationResult> EnsureBrowserFocusedAsync(string? preferredBrowser, CancellationToken cancellationToken)
    {
        var candidates = !string.IsNullOrWhiteSpace(preferredBrowser) &&
                         !string.Equals(preferredBrowser, "default", StringComparison.OrdinalIgnoreCase)
            ? new[] { preferredBrowser.Trim().ToLowerInvariant() }
            : SupportedBrowsers;

        foreach (var app in candidates)
        {
            var win = windowManager.FindMatchingWindow(app, null);
            if (win is not null)
                return await windowManager.ActivateAndVerifyAsync(win, TimeSpan.FromMilliseconds(900), cancellationToken).ConfigureAwait(false);
        }
        return new WindowActivationResult(false, 0, null, "browser_window_unavailable", "No browser window open.");
    }

    private static BrowserDomResult FindElements(nint hwnd, string title, long? activationMs)
    {
        var elements = CollectSemanticElements(hwnd, maxCount: 60);
        return new BrowserDomResult(true, $"Found {elements.Count} semantic browser elements.",
            title, Elements: elements, WindowActivationMs: activationMs);
    }

    private static async Task<BrowserDomResult> ClickElementAsync(
        nint hwnd, string initialTitle, string targetLabel, long? activationMs, CancellationToken cancellationToken)
    {
        if (string.IsNullOrWhiteSpace(targetLabel) || ContainsCredentialKeyword(targetLabel))
            return new BrowserDomResult(false, "Target label is missing or sensitive.", ErrorCode: "sensitive_field_blocked");

        var el = FindMatchingElement(hwnd, targetLabel);
        if (el is null)
            return new BrowserDomResult(false, $"Could not find browser control '{targetLabel}'.",
                initialTitle, ErrorCode: "element_not_found", WindowActivationMs: activationMs);

        if (!TryActivateElement(el))
            return new BrowserDomResult(false, $"Control '{targetLabel}' could not be activated.",
                initialTitle, ErrorCode: "element_activation_failed", WindowActivationMs: activationMs);

        var transitioned = await WaitForTransitionAsync(hwnd, initialTitle, activationMs, cancellationToken, maxWaitMs: 3500)
            .ConfigureAwait(false);
        return new BrowserDomResult(true, $"Activated '{targetLabel}'.",
            transitioned.PageTitle ?? initialTitle, WindowActivationMs: activationMs);
    }

    private static async Task<BrowserDomResult> SelectProfileAsync(
        nint hwnd, string initialTitle, string profileName, long? activationMs, CancellationToken cancellationToken)
    {
        if (string.IsNullOrWhiteSpace(profileName))
            return new BrowserDomResult(false, "Profile name is required.", ErrorCode: "invalid_target");

        // Wait briefly if the profile selection page is still loading.
        AutomationElement? match = null;
        var waitDeadline = Stopwatch.GetTimestamp() + (long)(4.0 * Stopwatch.Frequency);
        while (Stopwatch.GetTimestamp() < waitDeadline)
        {
            cancellationToken.ThrowIfCancellationRequested();
            match = FindMatchingElement(hwnd, profileName);
            if (match is not null)
                break;
            await Task.Delay(150, cancellationToken).ConfigureAwait(false);
        }

        if (match is null)
            return new BrowserDomResult(false, $"Profile '{profileName}' was not found on the current page.",
                initialTitle, ErrorCode: "profile_not_found", WindowActivationMs: activationMs);

        if (!TryActivateElement(match))
            return new BrowserDomResult(false, $"Could not select profile '{profileName}'.",
                initialTitle, ErrorCode: "element_activation_failed", WindowActivationMs: activationMs);

        var transitioned = await WaitForTransitionAsync(hwnd, initialTitle, activationMs, cancellationToken, maxWaitMs: 5000)
            .ConfigureAwait(false);
        return new BrowserDomResult(true, $"Selected profile '{profileName}'.",
            transitioned.PageTitle ?? initialTitle, WindowActivationMs: activationMs);
    }

    private static async Task<BrowserDomResult> SearchAsync(
        nint hwnd, string initialTitle, string query, long? activationMs, CancellationToken cancellationToken)
    {
        if (string.IsNullOrWhiteSpace(query) || ContainsCredentialKeyword(query))
            return new BrowserDomResult(false, "Search query is empty or sensitive.", ErrorCode: "invalid_search_query");

        var searchInput = FindSearchElement(hwnd);
        if (searchInput is null)
            return new BrowserDomResult(false, "Could not locate a search input on the current page.",
                initialTitle, ErrorCode: "search_input_not_found", WindowActivationMs: activationMs);

        try
        {
            if (searchInput.TryGetCurrentPattern(ValuePattern.Pattern, out var vpObj) &&
                vpObj is ValuePattern vp && !vp.Current.IsReadOnly)
            {
                searchInput.SetFocus();
                vp.SetValue(query.Trim());
            }
            else
            {
                searchInput.SetFocus();
                System.Windows.Forms.SendKeys.SendWait(EscapeSendKeys(query.Trim()));
            }
            await Task.Delay(60, cancellationToken).ConfigureAwait(false);
            System.Windows.Forms.SendKeys.SendWait("{ENTER}");
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
        {
            return new BrowserDomResult(false, "Failed to enter search query: " + ex.Message,
                initialTitle, ErrorCode: "search_failed", WindowActivationMs: activationMs);
        }

        var transitioned = await WaitForTransitionAsync(hwnd, initialTitle, activationMs, cancellationToken, maxWaitMs: 4000)
            .ConfigureAwait(false);
        return new BrowserDomResult(true, $"Searched for '{query.Trim()}'.",
            transitioned.PageTitle ?? initialTitle, WindowActivationMs: activationMs);
    }

    private static async Task<BrowserDomResult> WaitForTransitionAsync(
        nint hwnd, string initialTitle, long? activationMs, CancellationToken cancellationToken, int maxWaitMs = 6000)
    {
        var deadline = Stopwatch.GetTimestamp() + (long)(maxWaitMs / 1000.0 * Stopwatch.Frequency);
        while (Stopwatch.GetTimestamp() < deadline)
        {
            cancellationToken.ThrowIfCancellationRequested();
            var currentTitle = DesktopWindows.Title(hwnd);
            if (!string.IsNullOrWhiteSpace(currentTitle) &&
                !string.Equals(currentTitle, initialTitle, StringComparison.Ordinal))
            {
                return new BrowserDomResult(true, "Page transition detected.", currentTitle, WindowActivationMs: activationMs);
            }
            await Task.Delay(150, cancellationToken).ConfigureAwait(false);
        }
        return new BrowserDomResult(true, "Wait window elapsed.", DesktopWindows.Title(hwnd), WindowActivationMs: activationMs);
    }

    private static BrowserDomResult ReadVisibleText(nint hwnd, string title, long? activationMs)
    {
        var elements = CollectSemanticElements(hwnd, maxCount: 60, includeText: true);
        var parts = elements
            .Select(e => e.Name)
            .Where(n => !string.IsNullOrWhiteSpace(n) && !ContainsCredentialKeyword(n))
            .Distinct(StringComparer.OrdinalIgnoreCase)
            .ToArray();
        var joined = string.Join(" | ", parts);
        if (joined.Length > 1200)
            joined = joined[..1200];
        return new BrowserDomResult(true, string.IsNullOrWhiteSpace(joined) ? "No visible text extracted." : "Read visible page text.",
            title, VisibleText: joined, Elements: elements, WindowActivationMs: activationMs);
    }

    private static string? ReadCurrentUrl(nint hwnd)
    {
        try
        {
            var root = AutomationElement.FromHandle(hwnd);
            var all = root?.FindAll(TreeScope.Descendants,
                new PropertyCondition(AutomationElement.ControlTypeProperty, ControlType.Edit));
            if (all is null) return null;
            foreach (AutomationElement element in all)
            {
                var value = element.Current.IsPassword ? "" : element.Current.Name?.Trim() ?? "";
                if (value.Length is < 8 or > 2048 || ContainsCredentialKeyword(value) ||
                    !Uri.TryCreate(value, UriKind.Absolute, out var uri) ||
                    (uri.Scheme != Uri.UriSchemeHttp && uri.Scheme != Uri.UriSchemeHttps) ||
                    !string.IsNullOrEmpty(uri.UserInfo)) continue;
                return uri.GetLeftPart(UriPartial.Path);
            }
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
        {
        }
        return null;
    }

    private static List<BrowserElementInfo> CollectSemanticElements(nint hwnd, int maxCount, bool includeText = false)
    {
        var list = new List<BrowserElementInfo>();
        try
        {
            var root = AutomationElement.FromHandle(hwnd);
            if (root is null) return list;
            var all = root.FindAll(TreeScope.Descendants,
                new PropertyCondition(AutomationElement.IsEnabledProperty, true));
            foreach (AutomationElement el in all)
            {
                if (list.Count >= maxCount) break;
                try
                {
                    var cur = el.Current;
                    if (cur.IsPassword) continue;
                    var role = cur.ControlType?.ProgrammaticName ?? string.Empty;
                    var allowedRole = role is "ControlType.Button" or "ControlType.Hyperlink" or "ControlType.Edit" or
                        "ControlType.ListItem" or "ControlType.TabItem" or "ControlType.MenuItem" ||
                        (includeText && role == "ControlType.Text");
                    if (!allowedRole) continue;
                    var name = cur.Name?.Trim() ?? string.Empty;
                    if (name.Length == 0 || ContainsCredentialKeyword(name) || ContainsCredentialKeyword(cur.AutomationId ?? string.Empty))
                        continue;
                    list.Add(new BrowserElementInfo(name, role, cur.AutomationId ?? string.Empty, cur.IsEnabled));
                }
                catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
                {
                }
            }
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
        {
        }
        return list;
    }

    private static AutomationElement? FindMatchingElement(nint hwnd, string label)
    {
        try
        {
            var root = AutomationElement.FromHandle(hwnd);
            if (root is null) return null;
            var needle = label.Trim();
            AutomationElement? partial = null;
            var all = root.FindAll(TreeScope.Descendants,
                new PropertyCondition(AutomationElement.IsEnabledProperty, true));
            foreach (AutomationElement el in all)
            {
                try
                {
                    var cur = el.Current;
                    if (cur.IsPassword) continue;
                    var name = cur.Name?.Trim() ?? string.Empty;
                    if (name.Length == 0 || ContainsCredentialKeyword(name)) continue;
                    if (string.Equals(name, needle, StringComparison.OrdinalIgnoreCase))
                        return el;
                    if (partial is null && name.Contains(needle, StringComparison.OrdinalIgnoreCase))
                        partial = el;
                }
                catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
                {
                }
            }
            return partial;
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
        {
            return null;
        }
    }

    private static AutomationElement? FindSearchElement(nint hwnd)
    {
        try
        {
            var root = AutomationElement.FromHandle(hwnd);
            if (root is null) return null;
            var edits = root.FindAll(TreeScope.Descendants,
                new AndCondition(
                    new PropertyCondition(AutomationElement.ControlTypeProperty, ControlType.Edit),
                    new PropertyCondition(AutomationElement.IsEnabledProperty, true),
                    new PropertyCondition(AutomationElement.IsPasswordProperty, false)));
            foreach (AutomationElement el in edits)
            {
                var cur = el.Current;
                var label = (cur.Name ?? "") + " " + (cur.AutomationId ?? "");
                if (label.Contains("search", StringComparison.OrdinalIgnoreCase))
                    return el;
            }
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
        {
        }
        return null;
    }

    private static bool TryActivateElement(AutomationElement el)
    {
        try
        {
            if (el.TryGetCurrentPattern(InvokePattern.Pattern, out var invObj) && invObj is InvokePattern inv)
            {
                inv.Invoke();
                return true;
            }
            if (el.TryGetCurrentPattern(SelectionItemPattern.Pattern, out var selObj) && selObj is SelectionItemPattern sel)
            {
                sel.Select();
                return true;
            }
            el.SetFocus();
            return true;
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
        {
            return false;
        }
    }

    private static bool ContainsCredentialKeyword(string value)
    {
        if (string.IsNullOrEmpty(value)) return false;
        foreach (var k in CredentialKeywords)
        {
            if (value.Contains(k, StringComparison.OrdinalIgnoreCase))
                return true;
        }
        return false;
    }

    private static string EscapeSendKeys(string text) =>
        string.Concat(text.Select(ch => ch is '+' or '^' or '%' or '~' or '(' or ')' or '{' or '}' or '[' or ']' ? $"{{{ch}}}" : ch.ToString()));
}

internal sealed class NativeBrowserAutomationCapability(
    NativeWindowManager windowManager,
    NativeApplicationCapability apps,
    IBrowserAutomationBackend? backend = null)
{
    private static readonly string[] BlockedCredentialTerms =
        ["password", "passcode", "cookie", "secret", "token", "otp", "2fa", "cvv", "api key"];
    private static readonly JsonSerializerOptions WebJson = new(JsonSerializerDefaults.Web)
    {
        DefaultIgnoreCondition = System.Text.Json.Serialization.JsonIgnoreCondition.WhenWritingNull
    };
    private readonly IBrowserAutomationBackend _backend = backend ?? new Win32BrowserAutomationBackend(windowManager, apps);
    private string? _lastFocusedTaskKey;
    private long _lastFocusTick;
    private static readonly string[] InteractiveForegroundOps =
    [
        "navigate", "switch_tab", "search", "click_element", "select_profile",
        "play_media", "set_playback_rate", "insert_text", "find_in_page", "capture_tab"
    ];
    private static readonly string[] ChromiumWindowNames =
        ["brave", "chrome", "edge", "vivaldi", "opera", "chromium", "arc"];

    internal async Task<CommandReply> ExecuteAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var op = command.Operation?.Trim().ToLowerInvariant();
        if (op is not (
            "navigate" or "find_elements" or "click_element" or "select_profile" or "search" or "wait_transition" or "read_visible_text" or
            "read_article" or "read_title" or "read_headings" or "find_section" or "list_tabs" or "switch_tab" or "open_tab" or
            "scroll" or "select_option" or "insert_text" or "go_back" or "go_forward" or "read_tables" or "read_links" or
            "check_playback" or "play_media" or "set_playback_rate" or "capture_tab" or "find_in_page" or
            "observe" or "find_controls" or "inspect_element" or "read_content" or "read_section" or
            "hover_element" or "expand_element" or "focus_element" or "press_allowed_key" or "wait_for_condition" or
            "extract_structured" or "scroll_to" or "read_tab" or "close_tab" or
            "awareness_snapshot" or "capture_region"))
        {
            return Failure(command,
                "operation is not on the browser_dom_action allowlist.",
                "invalid_browser_operation");
        }

        if (op == "set_playback_rate" && (command.Rate is not double rate || !double.IsFinite(rate) || rate < .25 || rate > 4))
            return Failure(command, "Playback speed must be between 0.25 and 4.", "invalid_browser_operation");
        if (op is "navigate" or "open_tab")
        {
            if (!Uri.TryCreate(command.Url, UriKind.Absolute, out var uri) ||
                uri.Scheme is not ("http" or "https") || !string.IsNullOrEmpty(uri.UserInfo))
                return Failure(command, "url must be an absolute HTTP/HTTPS address without credentials.", "invalid_url");
        }
        if (op == "search" && ContainsCredentialTerm(command.Query ?? command.Text))
            return Failure(command, "Credential-related queries are blocked.", "sensitive_field_blocked");
        if (op == "find_in_page")
        {
            var findQuery = command.Query ?? command.Target;
            if (string.IsNullOrWhiteSpace(findQuery) || ContainsCredentialTerm(findQuery))
                return Failure(command, "find_in_page requires a non-sensitive query.", "sensitive_field_blocked");
        }
        if (op is "click_element" or "select_profile" or "find_section" or "switch_tab" && ContainsCredentialTerm(command.ElementName ?? command.Target))
            return Failure(command, "Interacting with credential fields is blocked.", "sensitive_field_blocked");
        if (op is "insert_text" or "select_option" &&
            (ContainsCredentialTerm(command.ElementName ?? command.Target) || ContainsCredentialTerm(command.Text ?? command.Query)))
            return Failure(command, "Credential-related text or option inputs are blocked.", "sensitive_field_blocked");

        BrowserDomResult res;
        if (_backend is Win32BrowserAutomationBackend)
        {
            if (BrowserCompanion.ExecuteOverride is null)
                await EnsureInteractiveBrowserForegroundAsync(command, op, cancellationToken).ConfigureAwait(false);
            res = await BrowserCompanion.ExecuteAsync(command, cancellationToken).ConfigureAwait(false);
            // NO silent fallback. Only fall back to legacy Win32 when explicitly authorized and safe.
            var canExplicitFallback = !res.Success &&
                                      command.AllowLegacyFallback == true &&
                                      res.ErrorCode is "extension_disconnected" or "unsupported_operation";
            if (canExplicitFallback)
            {
                var fallbackReason = res.ErrorCode ?? "extension_unavailable";
                var legacy = await _backend.ExecuteAsync(command, cancellationToken).ConfigureAwait(false);
                res = legacy with
                {
                    ExecutionBackend = "legacy_win32",
                    ExtensionConnected = res.ExtensionConnected,
                    BrowserAuthorized = res.BrowserAuthorized,
                    FallbackReason = fallbackReason
                };
            }
        }
        else
        {
            var custom = await _backend.ExecuteAsync(command, cancellationToken).ConfigureAwait(false);
            res = custom with { ExecutionBackend = custom.ExecutionBackend ?? "custom_backend" };
        }

        var data = JsonSerializer.SerializeToElement(new
        {
            operation = op,
            execution_backend = res.ExecutionBackend ?? "expaibr_dom",
            extension_connected = res.ExtensionConnected,
            browser_authorized = res.BrowserAuthorized,
            tab_id = res.TabId,
            transport_ms = res.TransportMs,
            dom_execution_ms = res.DomExecutionMs,
            page_wait_ms = res.PageWaitMs,
            verification_ms = res.VerificationMs,
            fallback_reason = res.FallbackReason,
            page_title = res.PageTitle,
            page_url = res.PageURL,
            navigation_status = res.Message,
            visible_text = res.VisibleText,
            section_text = res.SectionText,
            headings = res.Headings,
            tabs = res.Tabs,
            playback = res.Playback,
            active_profile = res.ActiveProfile,
            frame = res.Frame,
            observation_id = res.ObservationId,
            observation_version = res.ObservationVersion,
            semantic_state_version = res.SemanticStateVersion,
            navigation_generation = res.NavigationGeneration,
            awareness = res.Awareness,
            document_id = res.DocumentId,
            generation = res.Generation,
            world = res.World,
            landmarks = res.Landmarks,
            viewport = res.Viewport,
            dialog_text = res.DialogText,
            inspected = res.Inspected,
            changed = res.Changed,
            outcome_summary = res.OutcomeSummary,
            already_completed = res.AlreadyCompleted,
            timings = res.Timings,
            loading = res.Loading,
            readiness_state = res.ReadinessState,
            readiness_blocker = res.ReadinessBlocker,
            loading_indicators = res.LoadingIndicators,
            observation_complete = res.ObservationComplete,
            observed_query = res.ObservedQuery,
            scroll_info = res.ScrollInfo,
            structured_data = res.StructuredData,
            raw_element_count = res.RawElementCount,
            filtered_element_count = res.FilteredElementCount,
            content_offset = res.ContentOffset,
            content_total_length = res.ContentTotalLength,
            content_truncated = res.ContentTruncated,
            elements = res.Elements
        }, WebJson);

        if (!res.Success)
        {
            return new CommandReply(command.Id, false, res.Message, data,
                ErrorCode: res.ErrorCode ?? "browser_dom_failed",
                WindowActivationMs: res.WindowActivationMs);
        }

        return new CommandReply(command.Id, true, res.Message, data,
            WindowActivationMs: res.WindowActivationMs);
    }

    private async Task EnsureInteractiveBrowserForegroundAsync(RemoteCommand command, string op, CancellationToken cancellationToken)
    {
        if (command.TabId is > 0 || op is "open_tab" or "close_tab" or "read_tab")
            return;
        if (!InteractiveForegroundOps.Contains(op))
            return;
        var taskKey = string.IsNullOrEmpty(command.TaskId) ? null : command.TaskId;
        var now = Environment.TickCount64;
        var force = op == "capture_tab";
        if (!force && taskKey is not null && string.Equals(_lastFocusedTaskKey, taskKey, StringComparison.Ordinal))
            return;
        if (!force && taskKey is null && _lastFocusTick > 0 && now - _lastFocusTick < 6000)
            return;
        try
        {
            var candidates = !string.IsNullOrWhiteSpace(command.Browser) &&
                             !string.Equals(command.Browser, "default", StringComparison.OrdinalIgnoreCase) &&
                             !string.Equals(command.Browser, "firefox", StringComparison.OrdinalIgnoreCase)
                ? new[] { command.Browser.Trim().ToLowerInvariant() }
                : ChromiumWindowNames;
            foreach (var app in candidates)
            {
                var win = windowManager.FindMatchingWindow(app, null);
                if (win is null) continue;
                await windowManager.ActivateAndVerifyAsync(win, TimeSpan.FromMilliseconds(350), cancellationToken).ConfigureAwait(false);
                _lastFocusedTaskKey = taskKey;
                _lastFocusTick = Environment.TickCount64;
                return;
            }
        }
        catch (Exception ex) when (ex is not OutOfMemoryException and not OperationCanceledException)
        {
            // Foreground activation is best-effort for EXPaiBr; never block DOM dispatch if Windows resists focus.
        }
    }

    private static bool ContainsCredentialTerm(string? text)
    {
        if (string.IsNullOrWhiteSpace(text)) return false;
        foreach (var term in BlockedCredentialTerms)
        {
            if (text.Contains(term, StringComparison.OrdinalIgnoreCase))
                return true;
        }
        return false;
    }

    private static CommandReply Failure(RemoteCommand command, string message, string code) =>
        new(command.Id, false, message, ErrorCode: code);
}
