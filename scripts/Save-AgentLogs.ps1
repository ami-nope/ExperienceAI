param(
    [string]$OutputDir = "",
    [string]$FromLogFile = "",
    [switch]$Compare,
    [string]$VersionA = "",
    [string]$VersionB = "",
    [int]$Limit = 50
)

$ErrorActionPreference = "Stop"

$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
if ([string]::IsNullOrWhiteSpace($OutputDir)) {
    $OutputDir = Join-Path $RepoRoot "logs\inspector"
}
New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null

function Sanitize-Text {
    param([string]$Text, [int]$MaxLen = 240)
    if ([string]::IsNullOrWhiteSpace($Text)) { return "" }
    $s = $Text.Trim()
    $s = [regex]::Replace($s, '(?i)Bearer\s+[A-Za-z0-9._\-+/=]{8,}', 'Bearer [redacted]')
    $s = [regex]::Replace($s, '\b(?:AIza[0-9A-Za-z\-_]{20,}|sk-[0-9A-Za-z\-_]{16,}|gh[pousr]_[0-9A-Za-z]{20,})\b', '[redacted_key]')
    $s = [regex]::Replace($s, '(?i)(password|passcode|api[_-]?key|secret|token)\s*[:=]\s*["'']?[^\s"'',;]{3,}["'']?', '$1=[redacted]')
    $s = [regex]::Replace($s, '[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}', '[email]')
    $s = [regex]::Replace($s, '\b[0-9a-fA-F]{32,}\b', '[token]')
    $s = [regex]::Replace($s, '\b(?:\d[ -]?){13,19}\b', '[redacted_number]')
    $s = [regex]::Replace($s, '\s+', ' ')
    if ($MaxLen -gt 0 -and $s.Length -gt $MaxLen) { $s = $s.Substring(0, $MaxLen) }
    return $s
}

function Get-FriendlyLabel {
    param([string]$Op, [string]$Route)
    switch ($Op) {
        "list_tabs" { return "Resolve browser tab" }
        "switch_tab" { return "Resolve browser tab" }
        "navigate" { return "Navigate page" }
        "observe" { return "Observe page" }
        "find_controls" { return "Find controls" }
        "search" { return "Search title" }
        "click_element" { if ($Route -like "*play*") { return "Start playback" } return "Select result" }
        "check_playback" { return "Verify playback" }
        "play_media" { return "Start playback" }
        "insert_text" { return "Insert text" }
        "wait_for_condition" { return "Wait for state" }
        "capture_tab" { return "Capture tab frame" }
        "capture_region" { return "Capture region" }
        "read_content" { return "Read page content" }
        "read_title" { return "Read title" }
        "read_links" { return "Read links" }
        "go_back" { return "Go back" }
        "go_forward" { return "Go forward" }
        default { if ($Op) { return $Op.Replace('_', ' ') } return "Step" }
    }
}

function Parse-RawJsonlToTraces {
    param([string]$FilePath)
    if (-not (Test-Path -LiteralPath $FilePath)) { return @() }
    $currentVersion = "raw-log"
    $groups = [ordered]@{}
    foreach ($line in Get-Content -LiteralPath $FilePath -Encoding UTF8) {
        $trimmed = $line.Trim()
        if ($trimmed -match '^After\s*:\s*([0-9a-fA-F]{7,40})') {
            $currentVersion = $Matches[1].Substring(0, [Math]::Min(8, $Matches[1].Length))
            continue
        }
        if (-not $trimmed.StartsWith('{')) { continue }
        try {
            $obj = $trimmed | ConvertFrom-Json
        } catch { continue }

        $tid = if ($obj.task_id) { [string]$obj.task_id } else { continue }
        if (-not $groups.Contains($tid)) {
            $groups[$tid] = [ordered]@{
                task_id = $tid
                version = $currentVersion
                objective = "Browser task $($tid.Substring(0, [Math]::Min(8, $tid.Length)))"
                status = "completed"
                routing_decision = ""
                escalation_tier = "L2/L3"
                execution_backend = "expaibr_dom"
                fallback_reasons = New-Object System.Collections.Generic.List[string]
                duration_ms = 0
                total_network_ms = 0
                total_ai_ms = 0
                total_ai_calls = 0
                prompt_tokens = 0
                candidate_tokens = 0
                total_tokens = 0
                wasted_tokens = 0
                estimated_cost_inr = 0.0
                repeated_actions = 0
                steps = New-Object System.Collections.Generic.List[object]
                ai_calls = New-Object System.Collections.Generic.List[object]
                seen_keys = @{}
            }
        }
        $g = $groups[$tid]
        $ev = [string]$obj.event
        if ($ev -eq "browser_operation") {
            $op = [string]$obj.operation
            $route = [string]$obj.route_reason
            $label = Get-FriendlyLabel -Op $op -Route $route
            $dur = if ($obj.latency_ms) { [int64]$obj.latency_ms } else { 0 }
            $net = if ($obj.transport_ms) { [int64]$obj.transport_ms } else { 0 }
            $ok = [bool]$obj.ok
            $exp = Sanitize-Text ([string]$obj.expected_outcome) 120
            $obs = Sanitize-Text ([string]$obj.message) 160
            $fb = Sanitize-Text ([string]$obj.fallback_reason) 80
            $key = ("{0}|{1}|{2}" -f $op, $label, $exp).ToLowerInvariant()
            $rep = $false
            if ($g.seen_keys.ContainsKey($key) -and ($g.seen_keys[$key] -eq $obs -or -not $ok)) {
                $rep = $true
                $g.repeated_actions++
            }
            $g.seen_keys[$key] = $obs
            if ($fb -and -not $g.fallback_reasons.Contains($fb)) { $g.fallback_reasons.Add($fb) }
            $g.total_network_ms += $net
            $g.steps.Add([pscustomobject]@{
                label = $label
                operation = $op
                ok = $ok
                duration_ms = $dur
                network_ms = $net
                route_reason = $route
                fallback_reason = $fb
                expected_outcome = $exp
                observed_outcome = $obs
                repeated = $rep
            })
        } elseif ($ev -eq "browser_planner_attempt" -or $ev -eq "browser_decision_attempt") {
            $ok = [bool]$obj.ok
            $tot = if ($obj.total_tokens) { [int]$obj.total_tokens } else { 0 }
            $pr = if ($obj.prompt_tokens) { [int]$obj.prompt_tokens } else { 0 }
            $ca = if ($obj.candidate_tokens) { [int]$obj.candidate_tokens } else { 0 }
            $lat = if ($obj.latency_ms) { [int64]$obj.latency_ms } else { 0 }
            $fb = Sanitize-Text ([string]$obj.provider_error_code) 80
            if (-not $fb -and $obj.fallback_reason) { $fb = Sanitize-Text ([string]$obj.fallback_reason) 80 }
            $wasted = (-not $ok) -or ($fb -ne "")
            $g.total_ai_calls++
            $g.total_ai_ms += $lat
            $g.prompt_tokens += $pr
            $g.candidate_tokens += $ca
            $g.total_tokens += $tot
            if ($wasted) { $g.wasted_tokens += $tot }
            if ($fb -and -not $g.fallback_reasons.Contains($fb)) { $g.fallback_reasons.Add($fb) }
            $g.ai_calls.Add([pscustomobject]@{
                provider = [string]$obj.provider
                model = [string]$obj.model
                latency_ms = $lat
                prompt_tokens = $pr
                candidate_tokens = $ca
                total_tokens = $tot
                estimated_cost_inr = 0.0
                input_summary = Sanitize-Text ("dom=$($obj.raw_dom_elements) filtered=$($obj.filtered_elements)") 180
                output_summary = Sanitize-Text ([string]$obj.response_shape) 180
                parse_outcome = [string]$obj.parse_outcome
                fallback_reason = $fb
                wasted = $wasted
            })
        } elseif ($ev -eq "visual_task") {
            $g.status = if ($obj.outcome) { [string]$obj.outcome } else { $g.status }
            $g.duration_ms = if ($obj.latency_ms) { [int64]$obj.latency_ms } else { $g.duration_ms }
            $g.execution_backend = if ($obj.model) { [string]$obj.model } else { $g.execution_backend }
            if ($obj.termination_reason -and [string]$obj.termination_reason -ne "completed") {
                $tr = Sanitize-Text ([string]$obj.termination_reason) 80
                if (-not $g.fallback_reasons.Contains($tr)) { $g.fallback_reasons.Add($tr) }
            }
        }
    }

    $result = New-Object System.Collections.Generic.List[object]
    foreach ($val in $groups.Values) {
        if ($val.duration_ms -eq 0) {
            $sum = 0
            foreach ($st in $val.steps) { $sum += [int64]$st.duration_ms }
            $val.duration_ms = $sum + $val.total_ai_ms
        }
        $val.Remove('seen_keys') | Out-Null
        $result.Add([pscustomobject]$val)
    }
    return $result
}

function Get-VersionSummary {
    param([string]$Ver, [object[]]$Items)
    if ($Items.Count -eq 0) {
        return [pscustomobject]@{ Version=$Ver; Tasks=0; SuccessPct=0; AvgDur=0; P50Dur=0; AvgAI=0; AvgTok=0; WastedPct=0; RepPct=0 }
    }
    $durs = @($Items | ForEach-Object { [double]$_.duration_ms } | Sort-Object)
    $ok = @($Items | Where-Object { $_.status -eq 'completed' }).Count
    $totTok = ($Items | Measure-Object -Property total_tokens -Sum).Sum
    $wTok = ($Items | Measure-Object -Property wasted_tokens -Sum).Sum
    $repCount = @($Items | Where-Object { [int]$_.repeated_actions -gt 0 }).Count
    return [pscustomobject]@{
        Version = $Ver
        Tasks = $Items.Count
        SuccessPct = [math]::Round(($ok / $Items.Count) * 100, 1)
        AvgDur = [math]::Round(($Items | Measure-Object -Property duration_ms -Average).Average, 0)
        P50Dur = [math]::Round($durs[[math]::Floor($durs.Count / 2)], 0)
        AvgAI = [math]::Round(($Items | Measure-Object -Property total_ai_calls -Average).Average, 2)
        AvgTok = [math]::Round(($Items | Measure-Object -Property total_tokens -Average).Average, 0)
        WastedPct = if ($totTok -gt 0) { [math]::Round(($wTok / $totTok) * 100, 1) } else { 0 }
        RepPct = [math]::Round(($repCount / $Items.Count) * 100, 1)
    }
}

$traces = New-Object System.Collections.Generic.List[object]
$localTracesPath = Join-Path $env:LOCALAPPDATA "ExperienceAI\inspector\traces.jsonl"
if (Test-Path -LiteralPath $localTracesPath) {
    foreach ($line in Get-Content -LiteralPath $localTracesPath -Encoding UTF8) {
        $t = $line.Trim()
        if ($t.StartsWith('{')) {
            try { $traces.Add(($t | ConvertFrom-Json)) } catch {}
        }
    }
}

$parseSource = $FromLogFile
if ([string]::IsNullOrWhiteSpace($parseSource) -and $traces.Count -eq 0) {
    $candidate = Join-Path $RepoRoot "latestlogs.md"
    if (Test-Path -LiteralPath $candidate) { $parseSource = $candidate }
}
if (-not [string]::IsNullOrWhiteSpace($parseSource)) {
    foreach ($pt in (Parse-RawJsonlToTraces -FilePath $parseSource)) {
        $traces.Add($pt)
    }
}

$selected = @($traces | Select-Object -Last $Limit)
$stamp = Get-Date -Format "yyyyMMdd-HHmmss"
$mdPath = Join-Path $OutputDir "inspector-$stamp.md"
$jsonlPath = Join-Path $OutputDir "inspector-$stamp.jsonl"
$txtPath = Join-Path $OutputDir "summary-$stamp.txt"

$mdLines = New-Object System.Collections.Generic.List[string]
$txtLines = New-Object System.Collections.Generic.List[string]
$jsonlLines = New-Object System.Collections.Generic.List[string]

$mdLines.Add("# ExperienceAI Agent Inspector Report")
$mdLines.Add("")
$mdLines.Add("Generated: $(Get-Date -Format 'yyyy-MM-dd HH:mm:ss zzz')  |  Tasks: $($selected.Count)")
$mdLines.Add("")

foreach ($t in $selected) {
    $dot = switch ($t.status) { "completed" { "🟢" } "partially_completed" { "🟡" } "running" { "🟡" } default { "🔴" } }
    $durStr = if ([double]$t.duration_ms -ge 1000) { "{0:F2}s" -f ([double]$t.duration_ms / 1000.0) } else { "$($t.duration_ms)ms" }
    $block = New-Object System.Collections.Generic.List[string]
    $block.Add("$dot $(Sanitize-Text $t.objective 200)")
    $block.Add("   Duration       $durStr  (net $($t.total_network_ms)ms · AI $($t.total_ai_ms)ms)")
    $block.Add("   AI calls       $($t.total_ai_calls)  (version: $($t.version) · backend: $($t.execution_backend))")
    $block.Add("   Tokens         $($t.total_tokens)  (in $($t.prompt_tokens) / out $($t.candidate_tokens) / wasted $($t.wasted_tokens))")
    $block.Add("   Repeated ops   $($t.repeated_actions)")
    if ($t.fallback_reasons -and $t.fallback_reasons.Count -gt 0) {
        $block.Add("   Fallbacks      $($t.fallback_reasons -join ', ')")
    }
    $block.Add("")
    foreach ($st in $t.steps) {
        $mk = if ($st.ok) { "✓" } else { "✗" }
        $fl = New-Object System.Collections.Generic.List[string]
        if ($st.repeated) { $fl.Add("REPEATED") }
        if ($st.fallback_reason) { $fl.Add("fallback:$($st.fallback_reason)") }
        $flTxt = if ($fl.Count -gt 0) { " [$($fl -join ', ')]" } else { "" }
        $netTxt = if ([int64]$st.network_ms -gt 0) { " (net $($st.network_ms)ms)" } else { "" }
        $block.Add(("   {0} {1,-22} {2,5}ms{3}{4}" -f $mk, $st.label, $st.duration_ms, $netTxt, $flTxt))
    }

    $mdLines.Add("## $dot $(Sanitize-Text $t.objective 200)")
    $mdLines.Add("")
    $mdLines.Add('```text')
    $mdLines.AddRange($block)
    $mdLines.Add('```')
    $mdLines.Add("")
    $txtLines.AddRange($block)
    $txtLines.Add(("-" * 60))
    $jsonlLines.Add(($t | ConvertTo-Json -Depth 8 -Compress))
}

[System.IO.File]::WriteAllLines($mdPath, $mdLines, [System.Text.Encoding]::UTF8)
[System.IO.File]::WriteAllLines($txtPath, $txtLines, [System.Text.Encoding]::UTF8)
[System.IO.File]::WriteAllLines($jsonlPath, $jsonlLines, [System.Text.Encoding]::UTF8)

$versions = @($selected | Group-Object -Property version)
$comparePath = ""
if ($Compare -or $versions.Count -ge 2) {
    $va = if ($VersionA) { $VersionA } elseif ($versions.Count -ge 2) { $versions[$versions.Count - 2].Name } elseif ($versions.Count -eq 1) { $versions[0].Name } else { "none" }
    $vb = if ($VersionB) { $VersionB } elseif ($versions.Count -ge 1) { $versions[$versions.Count - 1].Name } else { "none" }
    $sA = Get-VersionSummary -Ver $va -Items @($selected | Where-Object { $_.version -eq $va })
    $sB = Get-VersionSummary -Ver $vb -Items @($selected | Where-Object { $_.version -eq $vb })
    $cmpMd = @(
        "# Version Performance Comparison",
        "",
        "| Metric | $va | $vb | Delta (B - A) |",
        "|---|---:|---:|---:|",
        "| Tasks | $($sA.Tasks) | $($sB.Tasks) | $($sB.Tasks - $sA.Tasks) |",
        "| Success rate | $($sA.SuccessPct)% | $($sB.SuccessPct)% | $([math]::Round($sB.SuccessPct - $sA.SuccessPct, 1))% |",
        "| Avg duration | $($sA.AvgDur)ms | $($sB.AvgDur)ms | $($sB.AvgDur - $sA.AvgDur)ms |",
        "| P50 duration | $($sA.P50Dur)ms | $($sB.P50Dur)ms | $($sB.P50Dur - $sA.P50Dur)ms |",
        "| Avg AI calls | $($sA.AvgAI) | $($sB.AvgAI) | $([math]::Round($sB.AvgAI - $sA.AvgAI, 2)) |",
        "| Avg tokens | $($sA.AvgTok) | $($sB.AvgTok) | $($sB.AvgTok - $sA.AvgTok) |",
        "| Wasted token % | $($sA.WastedPct)% | $($sB.WastedPct)% | $([math]::Round($sB.WastedPct - $sA.WastedPct, 1))% |",
        "| Repeated action % | $($sA.RepPct)% | $($sB.RepPct)% | $([math]::Round($sB.RepPct - $sA.RepPct, 1))% |"
    )
    $comparePath = Join-Path $OutputDir "version-compare-$stamp.md"
    [System.IO.File]::WriteAllLines($comparePath, $cmpMd, [System.Text.Encoding]::UTF8)
}

Write-Host "=== Saved Agent Inspector Logs ===" -ForegroundColor Green
Write-Host "Tasks exported : $($selected.Count)"
Write-Host "Markdown report: $mdPath"
Write-Host "Plain summary  : $txtPath"
Write-Host "JSONL archive  : $jsonlPath"
if ($comparePath) {
    Write-Host "Version compare: $comparePath" -ForegroundColor Cyan
}
