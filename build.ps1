$ErrorActionPreference = 'Stop'

$root = $PSScriptRoot
$output = Join-Path $root 'BorrowMic.exe'
$uiOutput = Join-Path $root 'BorrowMicUI.exe'

# 保存并恢复当前会话的 Go 环境变量，避免构建脚本影响用户后续终端。
$oldCGO = $env:CGO_ENABLED
$oldGOOS = $env:GOOS
$oldGOARCH = $env:GOARCH
$code = 0
try {
    $env:CGO_ENABLED = '0'
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'

    $code = 0
    & go build -trimpath -ldflags '-H windowsgui -s -w' -o $output ./cmd/borrowmic
    $code = $LASTEXITCODE
    if ($code -eq 0) {
        Write-Host "已构建：$output"
        & go build -tags production -trimpath -ldflags '-H windowsgui -s -w' -o $uiOutput ./cmd/borrowmic-ui
        $code = $LASTEXITCODE
        if ($code -eq 0) {
            Write-Host "已构建：$uiOutput"
        }
    }
} finally {
    if ($null -eq $oldCGO) { Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $oldCGO }
    if ($null -eq $oldGOOS) { Remove-Item Env:GOOS -ErrorAction SilentlyContinue } else { $env:GOOS = $oldGOOS }
    if ($null -eq $oldGOARCH) { Remove-Item Env:GOARCH -ErrorAction SilentlyContinue } else { $env:GOARCH = $oldGOARCH }
}
exit $code