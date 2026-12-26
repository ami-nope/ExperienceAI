param(
    [string]$CommitMessage = "",
    [switch]$NoPush,
    [switch]$NoLaunch,
    [switch]$SkipModels
)

$ErrorActionPreference = "Stop"

$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$ExePath = Join-Path $RepoRoot "ExperienceAI\bin\Release\net10.0-windows10.0.19041.0\ExperienceAI.exe"
$CsprojPath = Join-Path $RepoRoot "ExperienceAI\ExperienceAI.csproj"
$ExtensionDir = Join-Path $RepoRoot "EXPaiBr"
$ExtensionDist = Join-Path $ExtensionDir "dist"
$NativeHostScript = Join-Path $ExtensionDir "native-host\Install.ps1"
$InstallModelsScript = Join-Path $RepoRoot "scripts\Install-LocalModels.ps1"
$LocalAiRoot = Join-Path $env:LOCALAPPDATA "ExperienceAI\local_ai"

Push-Location $RepoRoot
try {
    Write-Host "=== ExperienceAI Windows Update ===" -ForegroundColor Cyan
    Write-Host "Repo: $RepoRoot"

    # 1. Stage, commit, rebase, and push (unless -NoPush)
    if (-not $NoPush) {
        Write-Host "[step] Staging changes (excluding latestlogs.md)..." -ForegroundColor Cyan
        git add -A -- . ':!latestlogs.md'
        if ($LASTEXITCODE -ne 0) {
            throw "git add failed with exit code $LASTEXITCODE"
        }

        git diff --cached --quiet
        if ($LASTEXITCODE -ne 0) {
            if ([string]::IsNullOrWhiteSpace($CommitMessage)) {
                $CommitMessage = "Deploy update $(Get-Date -Format 'yyyy-MM-dd HH:mm')"
            }
            Write-Host "[step] Committing: $CommitMessage" -ForegroundColor Cyan
            git commit -m $CommitMessage
            if ($LASTEXITCODE -ne 0) {
                throw "git commit failed with exit code $LASTEXITCODE"
            }
        }
        else {
            Write-Host "[skip] No new changes to commit." -ForegroundColor DarkGray
        }

        Write-Host "[step] Syncing with origin/main..." -ForegroundColor Cyan
        git pull --rebase origin main
        if ($LASTEXITCODE -ne 0) {
            throw "git pull --rebase origin main failed with exit code $LASTEXITCODE"
        }

        git push origin main
        if ($LASTEXITCODE -ne 0) {
            throw "git push origin main failed with exit code $LASTEXITCODE"
        }
    }
    else {
        Write-Host "[skip] Git commit/push skipped (-NoPush)." -ForegroundColor DarkGray
    }

    $commitHash = (git rev-parse --short HEAD).Trim()
    $commitSubject = (git log -1 --pretty=%s).Trim()
    if ($LASTEXITCODE -ne 0) {
        throw "git rev-parse/log failed with exit code $LASTEXITCODE"
    }
    Write-Host "Commit: $commitHash - $commitSubject" -ForegroundColor Green

    # 2. Stop running processes that lock build outputs
    Write-Host "[step] Stopping running ExperienceAI processes..." -ForegroundColor Cyan
    Get-Process -Name "ExperienceAI", "EXPaiBr.Host" -ErrorAction SilentlyContinue |
        Stop-Process -Force -ErrorAction SilentlyContinue

    $normalizedLocalAiRoot = $LocalAiRoot.TrimEnd('\').ToLowerInvariant()
    Get-Process -Name "llama-server" -ErrorAction SilentlyContinue | ForEach-Object {
        try {
            $procPath = $_.Path
            if ($procPath -and $procPath.ToLowerInvariant().StartsWith($normalizedLocalAiRoot)) {
                Write-Host "  Stopping local llama-server (PID $($_.Id))"
                Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue
            }
        }
        catch {
            # Ignore processes whose path cannot be queried
        }
    }

    $deadline = (Get-Date).AddSeconds(5)
    while ((Get-Date) -lt $deadline) {
        $remaining = @(Get-Process -Name "ExperienceAI", "EXPaiBr.Host" -ErrorAction SilentlyContinue)
        if ($remaining.Count -eq 0) {
            break
        }
        Start-Sleep -Milliseconds 250
    }
    $stillRunning = @(Get-Process -Name "ExperienceAI", "EXPaiBr.Host" -ErrorAction SilentlyContinue)
    if ($stillRunning.Count -gt 0) {
        $names = ($stillRunning | ForEach-Object { "$($_.ProcessName)($($_.Id))" }) -join ", "
        throw "Processes failed to exit within 5 seconds: $names"
    }

    # 3. Build ExperienceAI (Release)
    Write-Host "[step] Building ExperienceAI (Release)..." -ForegroundColor Cyan
    dotnet build $CsprojPath -c Release
    if ($LASTEXITCODE -ne 0) {
        throw "dotnet build failed with exit code $LASTEXITCODE"
    }
    if (-not (Test-Path -LiteralPath $ExePath)) {
        throw "Expected executable not found after build: $ExePath"
    }

    # 4. Build EXPaiBr extension
    Write-Host "[step] Building EXPaiBr extension..." -ForegroundColor Cyan
    Push-Location $ExtensionDir
    try {
        if (-not (Test-Path -LiteralPath (Join-Path $ExtensionDir "node_modules"))) {
            Write-Host "  node_modules missing; running npm ci..."
            & npm.cmd ci --include=dev --no-audit --no-fund
            if ($LASTEXITCODE -ne 0) {
                throw "npm ci failed with exit code $LASTEXITCODE"
            }
        }
        & npm.cmd run build
        if ($LASTEXITCODE -ne 0) {
            throw "npm run build failed with exit code $LASTEXITCODE"
        }
    }
    finally {
        Pop-Location
    }

    # 5. Install / refresh Native Messaging Host
    Write-Host "[step] Installing/refreshing EXPaiBr native messaging host..." -ForegroundColor Cyan
    & $NativeHostScript -ClientPath $ExePath
    if ($LASTEXITCODE -ne 0) {
        throw "Native host Install.ps1 failed with exit code $LASTEXITCODE"
    }

    # 6. Ensure local AI models & llama.cpp runtime
    if (-not $SkipModels) {
        if (Test-Path -LiteralPath $InstallModelsScript) {
            Write-Host "[step] Ensuring local AI models and runtime..." -ForegroundColor Cyan
            & $InstallModelsScript
            if ($LASTEXITCODE -ne 0) {
                throw "Install-LocalModels.ps1 failed with exit code $LASTEXITCODE"
            }
        }
        else {
            Write-Host "[warn] $InstallModelsScript not found; skipping local model setup." -ForegroundColor Yellow
        }
    }
    else {
        Write-Host "[skip] Local AI model check skipped (-SkipModels)." -ForegroundColor DarkGray
    }

    # 7. Relaunch ExperienceAI
    $launchStatus = "skipped (-NoLaunch)"
    if (-not $NoLaunch) {
        Write-Host "[step] Launching ExperienceAI..." -ForegroundColor Cyan
        Start-Process -FilePath $ExePath -WorkingDirectory (Split-Path -Parent $ExePath)
        $launchStatus = "launched ($ExePath)"
    }
    else {
        Write-Host "[skip] Relaunch skipped (-NoLaunch)." -ForegroundColor DarkGray
    }

    # 8. Summary
    Write-Host ""
    Write-Host "=== Update Complete ===" -ForegroundColor Green
    Write-Host "Commit : $commitHash - $commitSubject"
    Write-Host "App    : $launchStatus"
    Write-Host ""
    Write-Host "Manual step: Reload EXPaiBr in chrome://extensions (from $ExtensionDist)." -ForegroundColor Yellow
}
finally {
    Pop-Location
}
