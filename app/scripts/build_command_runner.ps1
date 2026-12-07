param(
    [switch]$Force
)
$ErrorActionPreference = 'Stop'
$appDir = Split-Path -Parent $PSScriptRoot
$output = Join-Path $appDir 'lib\command_runner.exe'
[IO.Directory]::CreateDirectory((Split-Path -Parent $output)) | Out-Null

if (-not $Force -and (Test-Path -LiteralPath $output)) {
    $outItem = Get-Item -LiteralPath $output
    if ($outItem.Length -gt 0) {
        $outMtime = $outItem.LastWriteTimeUtc
        $inputs = @()
        $cmdDir = Join-Path $appDir 'cmd\command_runner'
        if (Test-Path -LiteralPath $cmdDir) {
            $inputs += Get-ChildItem -LiteralPath $cmdDir -Filter '*.go' -Recurse -File -ErrorAction SilentlyContinue
        }
        $pkgDir = Join-Path $appDir 'internal\drivers\terminal\command'
        if (Test-Path -LiteralPath $pkgDir) {
            $inputs += Get-ChildItem -LiteralPath $pkgDir -Filter '*.go' -Recurse -File -ErrorAction SilentlyContinue |
                Where-Object { $_.Name -notlike '*_test.go' }
        }
        foreach ($meta in @('go.mod', 'go.sum')) {
            $metaPath = Join-Path $appDir $meta
            if (Test-Path -LiteralPath $metaPath) {
                $inputs += Get-Item -LiteralPath $metaPath
            }
        }
        $stale = $false
        foreach ($inp in $inputs) {
            if ($inp.LastWriteTimeUtc -gt $outMtime) {
                $stale = $true
                break
            }
        }
        if (-not $stale) {
            return
        }
    }
}

$previousCGO = $env:CGO_ENABLED
$previousGoFlags = $env:GOFLAGS
Push-Location $appDir
try {
    $env:CGO_ENABLED = '0'
    $env:GOFLAGS = ''
    & go.exe build -buildvcs=false -trimpath -ldflags '-s -w -H=windows' -o $output ./cmd/command_runner
    if ($LASTEXITCODE -ne 0) { throw 'Command runner build failed' }
    Write-Host ('[command_runner] Windows console worker: ' + $output)
} finally {
    $env:CGO_ENABLED = $previousCGO
    $env:GOFLAGS = $previousGoFlags
    Pop-Location
}
