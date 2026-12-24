$ErrorActionPreference='Stop'
Set-Location "$PSScriptRoot\.."
$settings='HKCU:\Software\ExperienceAI\EXPaiBr'
$keys=@('Google\Chrome','Google\Chrome for Testing','Chromium') | ForEach-Object {"HKCU:\Software\$_\NativeMessagingHosts\com.experienceai.expaibr"}
$backup=@{}
foreach ($key in @($settings)+$keys) {
    if (Test-Path -LiteralPath $key) {
        $props=Get-ItemProperty -LiteralPath $key
        $entry=@{}
        foreach ($p in $props.PSObject.Properties) {
            if ($p.Name -notlike 'PS*') { $entry[$p.Name]=$p.Value }
        }
        $backup[$key]=$entry
    }
}
$dir=Join-Path (Get-Location) 'artifacts'
New-Item -ItemType Directory -Path $dir -Force | Out-Null
dotnet build tests/Peer -c Release -p:BaseOutputPath="$dir\build\" -v:q
if ($LASTEXITCODE) {throw 'Build failed'}
$exe=(Resolve-Path -LiteralPath "$dir\build\Release\net10.0-windows10.0.19041.0\Peer.exe").Path
$original=$env:LOCALAPPDATA
try {
    $env:LOCALAPPDATA=$dir
    & .\native-host\Install.ps1 -ClientPath $exe -Browsers Chrome
    $env:LOCALAPPDATA=$original
    foreach ($key in $keys[1..2]) {
        New-Item -Path $key -Force | Out-Null
        Set-Item -LiteralPath $key -Value (Get-Item -LiteralPath $keys[0]).GetValue('')
    }
    $peer=Start-Process -FilePath $exe -WindowStyle Hidden -PassThru -RedirectStandardOutput "$dir\peer.log" -RedirectStandardError "$dir\peer-error.log"
    $env:EXPAIBR_HOST='1'
    node tests/chromium.mjs
    if ($LASTEXITCODE) {throw 'Integration failed'}
} finally {
    $env:LOCALAPPDATA=$original
    $env:EXPAIBR_HOST=$null
    if ($peer -and !$peer.HasExited) {Stop-Process -Id $peer.Id}
    foreach ($key in @($settings)+$keys) {
        if (Test-Path -LiteralPath $key) {Remove-Item -LiteralPath $key}
        if ($backup.ContainsKey($key)) {
            New-Item -Path $key -Force | Out-Null
            foreach ($pair in $backup[$key].GetEnumerator()) {
                Set-ItemProperty -LiteralPath $key -Name $pair.Key -Value $pair.Value
            }
        }
    }
    Get-Content "$dir\peer*.log" -ErrorAction SilentlyContinue
}
