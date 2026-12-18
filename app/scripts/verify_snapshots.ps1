param(
    [string]$OutDir = ""
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$app = "$root\app"

if ([string]::IsNullOrWhiteSpace($OutDir)) {
    $OutDir = Join-Path $root ".agent_tmp\verify_snapshots"
} elseif (-not [IO.Path]::IsPathRooted($OutDir)) {
    $OutDir = Join-Path $root $OutDir
}
$OutDir = [IO.Path]::GetFullPath($OutDir)
[void][IO.Directory]::CreateDirectory($OutDir)

$expectedFiles = @(
    "shell_agents_zh_light.png",
    "shell_sessions_zh_light.png",
    "shell_wintweak_zh_light.png",
    "shell_agents_en_light.png",
    "shell_agents_ar_rtl.png",
    "01_sessions_zh_beijing_light.png",
    "02_sessions_zh_beijing_dark.png",
    "03_sessions_en_utc_dark.png"
)

# 仅精准清理本次验证预期的 8 个输出文件，严禁通配删除目录中其他无关 PNG
foreach ($name in $expectedFiles) {
    $old = Join-Path $OutDir $name
    if (Test-Path -LiteralPath $old) {
        Remove-Item -LiteralPath $old -Force -ErrorAction Stop
    }
}

$env:CGO_ENABLED = "1"
$env:CGO_LDFLAGS = "-L" + ($app.Replace('\', '/')) + "/lib/duckdb_dev"
$env:PATH = "$app\lib\duckdb_dev;$app\lib;$env:PATH"
$env:ZVEC_LIBRARY_PATH = "$app\lib"
$env:MYGO_GHOSTTY_VT = "$app\lib\ghostty-vt.dll"
$env:CAPTURE_UI_DIR = $OutDir
$env:CAPTURE_SESSIONS_UI_DIR = $OutDir

$argsList = @(
    "test",
    "-v",
    "-count=1",
    "-p=1",
    "-timeout=180s",
    "-tags=purego,sqlite_fts5,duckdb_use_lib",
    "-run=^(TestFullBootstrapAllFeaturesDemoRender|TestSessionsHeadlessMultiLocaleAndOptionalSnapshots)$",
    ".",
    "./internal/modules/sessions/ui"
)

$spec = @{
    filePath         = "go.exe"
    workingDirectory = $app
    timeoutSec       = 240
    args             = $argsList
}
$env:AGENTDECK_JOB_SPEC_B64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes(($spec | ConvertTo-Json -Compress)))

$output = & "$app\scripts\run_in_job.ps1" 2>&1
$exitCode = $LASTEXITCODE
$text = ($output | Out-String)
Write-Output $text

if ($exitCode -ne 0) {
    throw "Snapshot verification go test failed with exit code $exitCode"
}
if ($text -match '\[no tests to run\]') {
    throw "Snapshot verification matched zero tests ([no tests to run] detected)"
}

$missing = @()
foreach ($name in $expectedFiles) {
    $full = Join-Path $OutDir $name
    if (-not (Test-Path $full)) {
        $missing += "$name (missing)"
    } else {
        $len = (Get-Item $full).Length
        if ($len -lt 1024) {
            $missing += "$name (too small: $len bytes)"
        }
    }
}

if ($missing.Count -gt 0) {
    throw ("Snapshot verification missing expected PNG outputs: " + ($missing -join ", "))
}

Write-Output ("Snapshot verification PASSED: " + $expectedFiles.Count + " PNG files verified in " + $OutDir)
