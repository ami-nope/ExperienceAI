using System.Diagnostics;
using System.Globalization;
using System.Runtime.InteropServices;
using System.Text.Json;
using System.Text.RegularExpressions;
using System.Windows.Automation;

namespace ExperienceAI;

internal sealed record CalculatorExecutionResult(
    bool Success,
    string? DisplayedResult,
    string? ExpectedResult,
    string? ErrorCode = null,
    string? Message = null,
    long? WindowActivationMs = null);

internal interface ICalculatorBackend
{
    Task<CalculatorExecutionResult> EvaluateAsync(string expression, CancellationToken cancellationToken);
    Task<CalculatorExecutionResult> ReadDisplayAsync(CancellationToken cancellationToken);
}

internal sealed class Win32CalculatorBackend(NativeWindowManager windowManager) : ICalculatorBackend
{
    private static readonly Dictionary<char, string> ButtonAutomationIds = new()
    {
        ['0'] = "num0Button",
        ['1'] = "num1Button",
        ['2'] = "num2Button",
        ['3'] = "num3Button",
        ['4'] = "num4Button",
        ['5'] = "num5Button",
        ['6'] = "num6Button",
        ['7'] = "num7Button",
        ['8'] = "num8Button",
        ['9'] = "num9Button",
        ['.'] = "decimalSeparatorButton",
        ['+'] = "plusButton",
        ['-'] = "minusButton",
        ['*'] = "multiplyButton",
        ['/'] = "divideButton",
        ['%'] = "percentButton",
        ['('] = "openParenthesisButton",
        [')'] = "closeParenthesisButton"
    };

    public async Task<CalculatorExecutionResult> EvaluateAsync(string expression, CancellationToken cancellationToken)
    {
        var calcWindow = windowManager.FindMatchingWindow("calculator", null);
        long? activationMs = null;

        if (calcWindow is null)
        {
            try
            {
                using var _ = Process.Start(new ProcessStartInfo("calc.exe") { UseShellExecute = true });
            }
            catch (Exception ex) when (ex is System.ComponentModel.Win32Exception or InvalidOperationException)
            {
                return new CalculatorExecutionResult(false, null, null, "calculator_launch_failed",
                    "Windows could not start Calculator: " + ex.Message);
            }

            var launched = await windowManager.WaitForAndFocusAppAsync(
                "calculator", TimeSpan.FromMilliseconds(4000), cancellationToken).ConfigureAwait(false);
            activationMs = launched.ActivationMs;
            if (!launched.Focused || launched.Window is null)
            {
                return new CalculatorExecutionResult(false, null, null,
                    launched.ErrorCode ?? "waiting_for_application",
                    "Calculator launched but its window was not ready in time.",
                    activationMs);
            }
            calcWindow = launched.Window;
        }
        else
        {
            var focused = await windowManager.ActivateAndVerifyAsync(
                calcWindow, TimeSpan.FromMilliseconds(800), cancellationToken).ConfigureAwait(false);
            activationMs = focused.ActivationMs;
            if (!focused.Focused)
            {
                return new CalculatorExecutionResult(false, null, null,
                    "foreground_unavailable", "Could not focus Calculator window.", activationMs);
            }
        }

        // Event-driven readiness wait for CalculatorResults UIA element.
        AutomationElement? root = null;
        AutomationElement? resultsElement = null;
        var readyDeadline = Stopwatch.GetTimestamp() + (long)(2.5 * Stopwatch.Frequency);
        while (Stopwatch.GetTimestamp() < readyDeadline)
        {
            cancellationToken.ThrowIfCancellationRequested();
            try
            {
                root = AutomationElement.FromHandle(calcWindow.Root.Handle);
                resultsElement = root?.FindFirst(TreeScope.Descendants,
                    new PropertyCondition(AutomationElement.AutomationIdProperty, "CalculatorResults"));
                if (resultsElement is not null)
                    break;
            }
            catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
            {
            }
            await Task.Delay(40, cancellationToken).ConfigureAwait(false);
        }

        if (root is null || resultsElement is null)
        {
            return new CalculatorExecutionResult(false, null, null,
                "calculator_not_ready", "Calculator UI did not become ready in time.", activationMs);
        }

        // Clear any previous value.
        _ = TryInvokeById(root, "clearButton") || TryInvokeById(root, "clearEntryButton");
        await Task.Delay(30, cancellationToken).ConfigureAwait(false);

        // Press each button deterministically via UIA AutomationId.
        foreach (var ch in expression)
        {
            if (char.IsWhiteSpace(ch))
                continue;
            cancellationToken.ThrowIfCancellationRequested();
            if (!ButtonAutomationIds.TryGetValue(ch, out var autoId) || !TryInvokeById(root, autoId))
            {
                return new CalculatorExecutionResult(false, null, null,
                    "calculator_button_unavailable",
                    $"Calculator button for '{ch}' is unavailable in the current mode.",
                    activationMs);
            }
        }

        // ALWAYS press Equals and verify the displayed result.
        if (!TryInvokeById(root, "equalButton"))
        {
            return new CalculatorExecutionResult(false, null, null,
                "calculator_equals_unavailable", "Could not invoke Calculator Equals (=) button.", activationMs);
        }

        string? expectedText = null;
        if (NativeCalculatorCapability.TryComputeExpected(expression, out var expectedVal))
            expectedText = expectedVal.ToString("G12", CultureInfo.InvariantCulture);

        string parsedDisplay = string.Empty;
        var verifyDeadline = Stopwatch.GetTimestamp() + (long)(0.6 * Stopwatch.Frequency);
        while (Stopwatch.GetTimestamp() < verifyDeadline)
        {
            cancellationToken.ThrowIfCancellationRequested();
            try
            {
                var rawName = resultsElement.Current.Name ?? string.Empty;
                parsedDisplay = NativeCalculatorCapability.ParseCalculatorDisplay(rawName);
                if (!string.IsNullOrEmpty(parsedDisplay))
                {
                    if (NativeCalculatorCapability.IsErrorDisplay(parsedDisplay))
                    {
                        return new CalculatorExecutionResult(false, parsedDisplay, expectedText,
                            "calculator_math_error", $"Calculator reported: {parsedDisplay}.", activationMs);
                    }
                    if (expectedText is null || NumericCloseEnough(parsedDisplay, expectedVal))
                        break;
                }
            }
            catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
            {
            }
            await Task.Delay(40, cancellationToken).ConfigureAwait(false);
        }

        if (string.IsNullOrEmpty(parsedDisplay))
        {
            return new CalculatorExecutionResult(false, null, expectedText,
                "calculator_result_unverified", "Calculator did not display a verifiable result.", activationMs);
        }

        if (expectedText is not null && !NumericCloseEnough(parsedDisplay, expectedVal))
        {
            return new CalculatorExecutionResult(false, parsedDisplay, expectedText,
                "calculator_result_mismatch",
                $"Calculator displayed {parsedDisplay}, expected {expectedText}.",
                activationMs);
        }

        return new CalculatorExecutionResult(true, parsedDisplay, expectedText,
            Message: $"{expression} = {parsedDisplay}", WindowActivationMs: activationMs);
    }

    public Task<CalculatorExecutionResult> ReadDisplayAsync(CancellationToken cancellationToken)
    {
        cancellationToken.ThrowIfCancellationRequested();
        var window = windowManager.FindMatchingWindow("calculator", null);
        if (window is null)
            return Task.FromResult(new CalculatorExecutionResult(false, null, null,
                "calculator_window_unavailable", "Calculator is not open."));
        try
        {
            var root = AutomationElement.FromHandle(window.Root.Handle);
            var result = root?.FindFirst(TreeScope.Descendants,
                new PropertyCondition(AutomationElement.AutomationIdProperty, "CalculatorResults"));
            if (result is null || result.Current.IsPassword)
                return Task.FromResult(new CalculatorExecutionResult(false, null, null,
                    "calculator_display_unavailable", "Calculator display is not available."));
            var display = NativeCalculatorCapability.ParseCalculatorDisplay(result.Current.Name ?? string.Empty);
            return Task.FromResult(new CalculatorExecutionResult(true, display, null,
                Message: string.IsNullOrWhiteSpace(display) ? "Calculator display is empty." : $"Calculator displays {display}."));
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
        {
            return Task.FromResult(new CalculatorExecutionResult(false, null, null,
                "calculator_display_unavailable", "Calculator display could not be read."));
        }
    }

    private static bool TryInvokeById(AutomationElement root, string automationId)
    {
        try
        {
            var el = root.FindFirst(TreeScope.Descendants,
                new PropertyCondition(AutomationElement.AutomationIdProperty, automationId));
            if (el is not null && el.TryGetCurrentPattern(InvokePattern.Pattern, out var pat) && pat is InvokePattern inv)
            {
                inv.Invoke();
                return true;
            }
        }
        catch (Exception ex) when (ex is ElementNotAvailableException or COMException or InvalidOperationException)
        {
        }
        return false;
    }

    private static bool NumericCloseEnough(string displayed, double expected)
    {
        var normalized = displayed.Replace(",", "", StringComparison.Ordinal).Trim();
        if (!double.TryParse(normalized, NumberStyles.Float, CultureInfo.InvariantCulture, out var actual))
            return false;
        var tolerance = Math.Max(1e-6, Math.Abs(expected) * 1e-6);
        return Math.Abs(actual - expected) <= tolerance;
    }
}

internal sealed class NativeCalculatorCapability(
    NativeWindowManager windowManager,
    ICalculatorBackend? backend = null)
{
    private static readonly Regex ValidExprRegex = new(@"^[0-9.\s+\-*/%()]+$", RegexOptions.Compiled);
    private readonly ICalculatorBackend _backend = backend ?? new Win32CalculatorBackend(windowManager);

    internal static bool IsValidExpression(string? expression)
    {
        if (string.IsNullOrWhiteSpace(expression))
            return false;
        var trimmed = expression.Trim();
        if (trimmed.Length > 64 || !ValidExprRegex.IsMatch(trimmed))
            return false;
        return trimmed.Any(char.IsDigit);
    }

    internal static string ParseCalculatorDisplay(string rawDisplayName)
    {
        var text = (rawDisplayName ?? string.Empty).Trim();
        const string prefix = "Display is ";
        if (text.StartsWith(prefix, StringComparison.OrdinalIgnoreCase))
            text = text[prefix.Length..].Trim();
        return text;
    }

    internal static bool IsErrorDisplay(string display) =>
        display.Contains("divide by zero", StringComparison.OrdinalIgnoreCase) ||
        display.Contains("overflow", StringComparison.OrdinalIgnoreCase) ||
        display.Contains("invalid input", StringComparison.OrdinalIgnoreCase);

    internal static bool TryComputeExpected(string expression, out double result)
    {
        result = 0;
        if (!IsValidExpression(expression) || expression.Contains('%'))
            return false;
        var parser = new ArithmeticParser(expression);
        if (!parser.TryParseExpression(out result) || !parser.AtEnd || double.IsNaN(result) || double.IsInfinity(result))
            return false;
        return true;
    }

    internal async Task<CommandReply> EvaluateAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var raw = (command.Query ?? command.Text ?? string.Empty)
            .Replace("×", "*", StringComparison.Ordinal)
            .Replace("÷", "/", StringComparison.Ordinal)
            .Trim();
        if (!IsValidExpression(raw))
        {
            return new CommandReply(command.Id, false,
                "expression must contain only numbers and arithmetic operators (+, -, *, /, %, parentheses).",
                ErrorCode: "invalid_expression");
        }

        var outcome = await _backend.EvaluateAsync(raw, cancellationToken).ConfigureAwait(false);
        if (!outcome.Success)
        {
            return new CommandReply(command.Id, false,
                outcome.Message ?? "Calculator evaluation failed.",
                outcome.DisplayedResult is null ? null : JsonSerializer.SerializeToElement(new
                {
                    expression = raw,
                    displayed_result = outcome.DisplayedResult,
                    expected_result = outcome.ExpectedResult
                }),
                ErrorCode: outcome.ErrorCode ?? "calculator_failed",
                WindowActivationMs: outcome.WindowActivationMs);
        }

        var msg = outcome.Message ?? $"{raw} = {outcome.DisplayedResult}";
        return new CommandReply(
            command.Id,
            true,
            msg,
            JsonSerializer.SerializeToElement(new
            {
                expression = raw,
                result = outcome.DisplayedResult,
                expected = outcome.ExpectedResult,
                verified = true
            }),
            WindowActivationMs: outcome.WindowActivationMs);
    }

    internal async Task<CommandReply> ReadDisplayAsync(RemoteCommand command, CancellationToken cancellationToken)
    {
        var outcome = await _backend.ReadDisplayAsync(cancellationToken).ConfigureAwait(false);
        if (!outcome.Success)
            return new CommandReply(command.Id, false, outcome.Message ?? "Calculator display could not be read.",
                ErrorCode: outcome.ErrorCode ?? "calculator_display_unavailable",
                WindowActivationMs: outcome.WindowActivationMs);
        return new CommandReply(command.Id, true, outcome.Message ?? $"Calculator displays {outcome.DisplayedResult}.",
            JsonSerializer.SerializeToElement(new { displayed_result = outcome.DisplayedResult, observed = true }),
            WindowActivationMs: outcome.WindowActivationMs);
    }

    private sealed class ArithmeticParser(string input)
    {
        private int _pos;
        public bool AtEnd
        {
            get
            {
                SkipSpaces();
                return _pos >= input.Length;
            }
        }

        public bool TryParseExpression(out double value)
        {
            if (!TryParseTerm(out value)) return false;
            while (true)
            {
                SkipSpaces();
                if (_pos >= input.Length) break;
                var op = input[_pos];
                if (op is not ('+' or '-')) break;
                _pos++;
                if (!TryParseTerm(out var rhs)) return false;
                value = op == '+' ? value + rhs : value - rhs;
            }
            return true;
        }

        private bool TryParseTerm(out double value)
        {
            if (!TryParseFactor(out value)) return false;
            while (true)
            {
                SkipSpaces();
                if (_pos >= input.Length) break;
                var op = input[_pos];
                if (op is not ('*' or '/')) break;
                _pos++;
                if (!TryParseFactor(out var rhs)) return false;
                if (op == '/')
                {
                    if (Math.Abs(rhs) < 1e-15) return false;
                    value /= rhs;
                }
                else
                {
                    value *= rhs;
                }
            }
            return true;
        }

        private bool TryParseFactor(out double value)
        {
            SkipSpaces();
            value = 0;
            if (_pos >= input.Length) return false;
            if (input[_pos] == '+')
            {
                _pos++;
                return TryParseFactor(out value);
            }
            if (input[_pos] == '-')
            {
                _pos++;
                if (!TryParseFactor(out var inner)) return false;
                value = -inner;
                return true;
            }
            if (input[_pos] == '(')
            {
                _pos++;
                if (!TryParseExpression(out value)) return false;
                SkipSpaces();
                if (_pos >= input.Length || input[_pos] != ')') return false;
                _pos++;
                return true;
            }

            var start = _pos;
            while (_pos < input.Length && (char.IsDigit(input[_pos]) || input[_pos] == '.'))
                _pos++;
            if (_pos == start) return false;
            return double.TryParse(input[start.._pos], NumberStyles.Float, CultureInfo.InvariantCulture, out value);
        }

        private void SkipSpaces()
        {
            while (_pos < input.Length && char.IsWhiteSpace(input[_pos]))
                _pos++;
        }
    }
}
