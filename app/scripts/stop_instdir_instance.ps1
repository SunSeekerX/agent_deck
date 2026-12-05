param(
    [string]$TargetExePath = '',
    [int]$GraceSeconds = 10,
    [int]$ForceOnTimeout = 0
)
$ErrorActionPreference = 'SilentlyContinue'

if ([string]::IsNullOrWhiteSpace($TargetExePath)) { exit 0 }
$targetNorm = [System.IO.Path]::GetFullPath($TargetExePath)
$exeName = [System.IO.Path]::GetFileName($targetNorm)
if ([string]::IsNullOrWhiteSpace($exeName)) { exit 0 }

$matched = @(
    Get-CimInstance Win32_Process -Filter ("Name='" + ($exeName -replace "'", "''") + "'") |
    Where-Object {
        $_.ExecutablePath -and ([System.IO.Path]::GetFullPath($_.ExecutablePath) -ieq $targetNorm)
    }
)
if ($matched.Count -eq 0) { exit 0 }

$targetPids = @($matched | ForEach-Object { [int]$_.ProcessId })

# 1. Request graceful close so the target instance can flush config and close databases cleanly.
foreach ($id in $targetPids) {
    $p = Get-Process -Id $id -ErrorAction SilentlyContinue
    if ($p -and -not $p.HasExited) {
        $null = $p.CloseMainWindow()
    }
}

$deadline = (Get-Date).AddSeconds([Math]::Max(1, $GraceSeconds))
while ((Get-Date) -lt $deadline) {
    $stillRunning = @()
    foreach ($id in $targetPids) {
        $p = Get-Process -Id $id -ErrorAction SilentlyContinue
        if ($p -and -not $p.HasExited) {
            $stillRunning += $id
        }
    }
    if ($stillRunning.Count -eq 0) { exit 0 }
    Start-Sleep -Milliseconds 250
}

# 2. By default NEVER force-kill remaining instances (e.g. Close-to-Tray enabled or unsaved config prompt).
#    Return exit code 2 so installer can safely abort (/S) or prompt user to exit from tray and retry.
if ($ForceOnTimeout -eq 0) {
    exit 2
}

foreach ($id in $targetPids) {
    $p = Get-Process -Id $id -ErrorAction SilentlyContinue
    if ($p -and -not $p.HasExited) {
        Stop-Process -Id $id -Force -ErrorAction SilentlyContinue
    }
}
exit 0
