param(
    [string]$Destination = (Join-Path $env:LOCALAPPDATA "ExperienceAI\local_ai")
)

$ErrorActionPreference = "Stop"

$MiniLmDir = Join-Path $Destination "minilm"
$LlamaDir  = Join-Path $Destination "llama"
$QwenDir   = Join-Path $Destination "qwen3"

New-Item -ItemType Directory -Force -Path $MiniLmDir, $LlamaDir, $QwenDir | Out-Null

function Download-IfMissing {
    param([string]$Url, [string]$OutFile, [long]$MinBytes = 1024)
    if ((Test-Path $OutFile) -and ((Get-Item $OutFile).Length -ge $MinBytes)) {
        Write-Host "[skip] Already present: $OutFile ($([math]::Round((Get-Item $OutFile).Length / 1MB, 2)) MB)"
        return
    }
    Write-Host "[download] $Url -> $OutFile"
    $tmp = "$OutFile.part"
    for ($attempt = 1; $attempt -le 5; $attempt++) {
        & curl.exe -fL -C - --retry 5 --retry-delay 2 --retry-all-errors -o $tmp $Url
        if ($LASTEXITCODE -eq 0 -and (Test-Path $tmp) -and (Get-Item $tmp).Length -ge $MinBytes) {
            break
        }
        Write-Host "[retry $attempt] Resuming $OutFile..."
        Start-Sleep -Seconds 2
    }
    if (-not (Test-Path $tmp) -or (Get-Item $tmp).Length -lt $MinBytes) {
        throw "Failed to download $Url"
    }
    Move-Item -Force $tmp $OutFile
    Write-Host "[done] $OutFile ($([math]::Round((Get-Item $OutFile).Length / 1MB, 2)) MB)"
}

# 1. MiniLM INT8 ONNX + WordPiece vocab
Download-IfMissing `
    -Url "https://huggingface.co/Xenova/all-MiniLM-L6-v2/resolve/main/onnx/model_int8.onnx" `
    -OutFile (Join-Path $MiniLmDir "model_int8.onnx") `
    -MinBytes 5000000

Download-IfMissing `
    -Url "https://huggingface.co/Xenova/all-MiniLM-L6-v2/resolve/main/vocab.txt" `
    -OutFile (Join-Path $MiniLmDir "vocab.txt") `
    -MinBytes 100000

# 2. Qwen3-0.6B Q4_K_M GGUF
Download-IfMissing `
    -Url "https://huggingface.co/unsloth/Qwen3-0.6B-GGUF/resolve/main/Qwen3-0.6B-Q4_K_M.gguf" `
    -OutFile (Join-Path $QwenDir "Qwen3-0.6B-Q4_K_M.gguf") `
    -MinBytes 100000000

# 3. llama.cpp b13718 Windows x64 CPU runtime (keep only llama-server.exe + DLLs to save disk)
$LlamaServer = Join-Path $LlamaDir "llama-server.exe"
if (-not (Test-Path $LlamaServer) -or (Get-Item $LlamaServer).Length -lt 100000) {
    $zipUrl = "https://github.com/ggml-org/llama.cpp/releases/download/b13718/llama-b13718-bin-win-cpu-x64.zip"
    $zipPath = Join-Path $Destination "llama-cpu.zip"
    $extractDir = Join-Path $Destination "llama-extract-tmp"
    Write-Host "[download] $zipUrl -> $zipPath"
    & curl.exe -fL --retry 3 --retry-delay 2 -o $zipPath $zipUrl
    if ($LASTEXITCODE -ne 0) {
        if (Test-Path $zipPath) { Remove-Item $zipPath -Force }
        throw "Failed to download llama.cpp runtime"
    }
    if (Test-Path $extractDir) { Remove-Item $extractDir -Recurse -Force }
    Expand-Archive -Path $zipPath -DestinationPath $extractDir -Force
    Get-ChildItem -Path $extractDir -Recurse -File | Where-Object {
        $_.Name -eq "llama-server.exe" -or $_.Extension -eq ".dll"
    } | ForEach-Object {
        Copy-Item -Path $_.FullName -Destination (Join-Path $LlamaDir $_.Name) -Force
    }
    Remove-Item $extractDir -Recurse -Force
    Remove-Item $zipPath -Force
    Write-Host "[done] Installed llama-server.exe and DLLs in $LlamaDir"
} else {
    Write-Host "[skip] Already present: $LlamaServer"
}

$drive = (Get-Item $Destination).PSDrive
if ($drive) {
    Write-Host "[disk] Drive $($drive.Name): free = $([math]::Round($drive.Free / 1GB, 2)) GB"
}
Write-Host "[ok] Local AI assets ready at $Destination"
