param([string]$ClientPath = "$PSScriptRoot\..\..\ExperienceAI\bin\Release\net10.0-windows10.0.19041.0\ExperienceAI.exe",
      [switch]$Uninstall, [switch]$BuildExtension, [ValidateSet('Chrome','Edge','Brave','Chromium','Vivaldi','Opera')][string[]]$Browsers=@('Chrome','Edge','Brave','Chromium','Vivaldi','Opera'))
$ErrorActionPreference='Stop'
$paths=@{Chrome='Google\Chrome';Edge='Microsoft\Edge';Brave='BraveSoftware\Brave-Browser';Chromium='Chromium';Vivaldi='Vivaldi';Opera='Opera Software\Opera Stable'}
$settings='HKCU:\Software\ExperienceAI\EXPaiBr'
$folder=Join-Path $env:LOCALAPPDATA 'ExperienceAI\EXPaiBr'
$manifest=Join-Path $folder 'com.experienceai.expaibr.json'
if (!$Uninstall) {
    if ($BuildExtension) {
        Push-Location "$PSScriptRoot\.."
        try {
            npm.cmd ci --include=dev --no-audit --no-fund
            if ($LASTEXITCODE) { throw 'Extension dependency install failed' }
            npm.cmd run build
            if ($LASTEXITCODE) { throw 'Extension build failed' }
        } finally { Pop-Location }
    }
    $client=(Resolve-Path -LiteralPath $ClientPath).Path
    dotnet publish "$PSScriptRoot\EXPaiBr.Host.csproj" -c Release -o $folder --no-self-contained
    if ($LASTEXITCODE) { throw 'Host publish failed' }
    $exe=(Resolve-Path -LiteralPath "$folder\EXPaiBr.Host.exe").Path
    $data=@{name='com.experienceai.expaibr';description='EXPaiBr';path=$exe;type='stdio';allowed_origins=@('chrome-extension://nkjnkkpibenkbdadagcoakomaklaebei/')}
    [IO.File]::WriteAllText($manifest,($data | ConvertTo-Json))
    New-Item -Path $settings -Force | Out-Null
    Set-ItemProperty -LiteralPath $settings -Name Host -Value $exe
    Set-ItemProperty -LiteralPath $settings -Name Client -Value $client
}
foreach ($name in $Browsers) {
    $key="HKCU:\Software\$($paths[$name])\NativeMessagingHosts\com.experienceai.expaibr"
    if ($Uninstall) {
        if ((Test-Path -LiteralPath $key) -and (Get-Item -LiteralPath $key).GetValue('') -eq $manifest) {Remove-Item -LiteralPath $key}
    } else {
        New-Item -Path $key -Force | Out-Null
        Set-Item -LiteralPath $key -Value $manifest
    }
}
if ($Uninstall -and (Test-Path -LiteralPath $settings)) {Remove-Item -LiteralPath $settings}
