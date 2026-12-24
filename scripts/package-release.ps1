[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$Version,

    [string]$ScrcpyZip
)

$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression.FileSystem

$versionClean = $Version.Trim()
if ($versionClean -match '^[vV](.+)$') { $versionClean = $Matches[1] }
if ($versionClean -notmatch '^\d+\.\d+\.\d+$') {
    throw "版本号格式应为 X.Y.Z（可带 v 前缀）：$Version"
}

$root = Split-Path -Parent $PSScriptRoot
$dist = Join-Path $root 'dist'
$buildScript = Join-Path $root 'build.ps1'
$exePath = Join-Path $root 'BorrowMic.exe'
$uiExePath = Join-Path $root 'BorrowMicUI.exe'
$scrcpyDir = Join-Path $root 'scrcpy'
$lockPath = Join-Path $PSScriptRoot 'scrcpy.lock.json'
$pwshExe = (Get-Process -Id $PID).Path

if (Test-Path -LiteralPath $dist) { Remove-Item -LiteralPath $dist -Recurse -Force }
New-Item -ItemType Directory -Path $dist | Out-Null

Write-Host '==> 构建 BorrowMic.exe'
& $pwshExe -NoProfile -ExecutionPolicy Bypass -File $buildScript
if ($LASTEXITCODE -ne 0) { throw "build.ps1 失败，退出码 $LASTEXITCODE" }
if (-not (Test-Path -LiteralPath $exePath -PathType Leaf)) { throw "构建未生成 $exePath" }
if (-not (Test-Path -LiteralPath $uiExePath -PathType Leaf)) { throw "构建未生成 $uiExePath" }

$versionOutput = (& $exePath --version 2>&1 | Out-String).Trim()
if ($LASTEXITCODE -ne 0) { throw "BorrowMic.exe --version 失败，退出码 $LASTEXITCODE" }
$expectedVersion = "BorrowMic $versionClean (Go)"
if ($versionOutput -notmatch [regex]::Escape($expectedVersion)) {
    throw "版本不匹配：期望 [$expectedVersion]，实际 [$versionOutput]。请先更新 internal/app/app.go 的 Version。"
}

$lock = Get-Content -Raw -LiteralPath $lockPath | ConvertFrom-Json
$scrcpyVersion = [string]$lock.version
$scrcpyAssetName = [string]$lock.asset
$scrcpyAssetUrl = [string]$lock.url
$scrcpyAssetSha256 = ([string]$lock.sha256).ToLowerInvariant()

foreach ($name in @('scrcpy.exe', 'adb.exe', 'scrcpy-server', 'LICENSE.txt')) {
    if (-not (Test-Path -LiteralPath (Join-Path $scrcpyDir $name) -PathType Leaf)) {
        throw "scrcpy 目录缺少 $name"
    }
}
$scrcpyVersionOutput = (& (Join-Path $scrcpyDir 'scrcpy.exe') --version 2>&1 | Select-Object -First 1 | Out-String).Trim()
if ($scrcpyVersionOutput -notmatch "scrcpy\s+$([regex]::Escape($scrcpyVersion))") {
    throw "scrcpy 目录版本与 scripts/scrcpy.lock.json 不一致：实际 [$scrcpyVersionOutput]，期望 $scrcpyVersion"
}

$scrcpyAssetPath = Join-Path $dist $scrcpyAssetName
if ($ScrcpyZip) {
    $resolvedZip = (Resolve-Path -LiteralPath $ScrcpyZip).Path
    Copy-Item -LiteralPath $resolvedZip -Destination $scrcpyAssetPath
} else {
    Write-Host "==> 下载 scrcpy 官方包：$scrcpyAssetUrl"
    Invoke-WebRequest -Uri $scrcpyAssetUrl -OutFile $scrcpyAssetPath
}
$actualScrcpySha256 = (Get-FileHash -LiteralPath $scrcpyAssetPath -Algorithm SHA256).Hash.ToLowerInvariant()
if ($actualScrcpySha256 -ne $scrcpyAssetSha256) {
    throw "scrcpy 官方包 SHA-256 不匹配：实际 $actualScrcpySha256，期望 $scrcpyAssetSha256"
}

Write-Host '==> 组装便携包'
$folderName = "BorrowMic-$versionClean-win-x64"
$stageRoot = Join-Path $dist '.stage'
$stageDir = Join-Path $stageRoot $folderName
New-Item -ItemType Directory -Path $stageDir | Out-Null

Copy-Item -LiteralPath $exePath -Destination $stageDir
Copy-Item -LiteralPath $uiExePath -Destination $stageDir
foreach ($name in @('启动无线ADB配对.cmd', '恢复默认音频设备.cmd', 'README.md', 'LICENSE')) {
    Copy-Item -LiteralPath (Join-Path $root $name) -Destination $stageDir
}
Copy-Item -LiteralPath $scrcpyDir -Destination $stageDir -Recurse

$stageDocs = Join-Path $stageDir 'Docs'
New-Item -ItemType Directory -Path $stageDocs | Out-Null
foreach ($name in @('使用说明.md', '第三方许可.md')) {
    Copy-Item -LiteralPath (Join-Path $root "Docs\$name") -Destination $stageDocs
}

$portableZipName = "$folderName-portable.zip"
$portableZipPath = Join-Path $dist $portableZipName
Compress-Archive -LiteralPath $stageDir -DestinationPath $portableZipPath -CompressionLevel Optimal

$zip = [System.IO.Compression.ZipFile]::OpenRead($portableZipPath)
try {
    $entries = @($zip.Entries | ForEach-Object { $_.FullName -replace '\\', '/' })
} finally {
    $zip.Dispose()
}
foreach ($required in @(
    "$folderName/BorrowMic.exe",
    "$folderName/BorrowMicUI.exe",
    "$folderName/启动无线ADB配对.cmd",
    "$folderName/恢复默认音频设备.cmd",
    "$folderName/README.md",
    "$folderName/LICENSE",
    "$folderName/Docs/使用说明.md",
    "$folderName/Docs/第三方许可.md",
    "$folderName/scrcpy/scrcpy.exe",
    "$folderName/scrcpy/adb.exe",
    "$folderName/scrcpy/scrcpy-server",
    "$folderName/scrcpy/LICENSE.txt"
)) {
    if ($entries -notcontains $required) { throw "便携包缺少：$required" }
}
if ($entries | Where-Object { $_ -match '(^|/)config\.json$|(^|/)bin/|验收记录\.md$|\.lnk$' }) {
    throw '便携包包含不应发布的文件（config.json、bin/、验收记录或 .lnk）'
}

Remove-Item -LiteralPath $stageRoot -Recurse -Force
Copy-Item -LiteralPath $exePath -Destination (Join-Path $dist 'BorrowMic.exe') -Force
Copy-Item -LiteralPath $uiExePath -Destination (Join-Path $dist 'BorrowMicUI.exe') -Force

$assetNames = @('BorrowMic.exe', 'BorrowMicUI.exe', $scrcpyAssetName, $portableZipName)
$checksumLines = foreach ($name in $assetNames) {
    $hash = (Get-FileHash -LiteralPath (Join-Path $dist $name) -Algorithm SHA256).Hash.ToLowerInvariant()
    "$hash  $name"
}
$checksumPath = Join-Path $dist 'SHA256SUMS.txt'
[System.IO.File]::WriteAllText($checksumPath, (($checksumLines -join "`r`n") + "`r`n"), [System.Text.UTF8Encoding]::new($false))

Write-Host "==> 完成：$dist"
Get-ChildItem -LiteralPath $dist -File | ForEach-Object { Write-Host ("  {0} ({1:N0} 字节)" -f $_.Name, $_.Length) }