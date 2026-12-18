[CmdletBinding(PositionalBinding = $false)]
param(
    [ValidateSet('dev', 'test', 'vet')]
    [string]$Mode = 'dev',
    [switch]$UseRealData,
    [switch]$Background,
    [switch]$DemoMode,
    [ValidateSet('', 'light', 'dark')]
    [string]$DemoTheme = '',
    [switch]$TestVerbose,
    [switch]$StaticDuckDB,
    [Parameter(ValueFromRemainingArguments = $true)]
    [string[]]$ExtraArgs = @()
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)

$appDir = Split-Path -Parent $PSScriptRoot
$duckDevDir = Join-Path $appDir 'lib\duckdb_dev'
$duckDll = Join-Path $duckDevDir 'duckdb.dll'
$useDynamicDuckDB = (-not $StaticDuckDB) -and ($env:AGENT_DECK_STATIC_DUCKDB -ne '1') -and (Test-Path -LiteralPath $duckDll)

$prevCgo = $env:CGO_ENABLED
$prevCgoLdflags = $env:CGO_LDFLAGS
$prevPath = $env:PATH
$prevGoFlags = $env:GOFLAGS
$prevRealData = $env:AGENT_DECK_USE_REAL_DATA
$prevDemo = $env:AGENT_DECK_DEMO
$prevTheme = $env:AGENT_DECK_THEME
$prevZvec = $env:ZVEC_LIBRARY_PATH
$prevLinkX = $env:MYGO_DEV_LINK_X
$prevCC = $env:CC
$prevCXX = $env:CXX
$prevRealCC = $env:MYGO_DEV_REAL_CC
$prevRealCXX = $env:MYGO_DEV_REAL_CXX

function Resolve-MyGoDevToolexec {
    if ($env:MYGO_DEV_THROTTLE -eq '0') { return '' }
    if (-not [string]::IsNullOrWhiteSpace($env:MYGO_DEV_TOOLEXEC)) {
        $p = $env:MYGO_DEV_TOOLEXEC.Trim()
        if (($p -notmatch '\s') -and (Test-Path -LiteralPath $p -PathType Leaf)) { return $p }
    }
    $cmd = Get-Command 'mygo_dev_exec.exe' -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($cmd -and $cmd.Source -and ($cmd.Source -notmatch '\s')) { return $cmd.Source }
    foreach ($key in @('GOBIN', 'GOPATH')) {
        $val = ((& go env $key 2>$null) -join '').Trim()
        if ([string]::IsNullOrWhiteSpace($val)) { continue }
        $first = ($val -split ';')[0].Trim()
        if ([string]::IsNullOrWhiteSpace($first)) { continue }
        $candidate = if ($key -eq 'GOBIN') { Join-Path $first 'mygo_dev_exec.exe' } else { Join-Path $first 'bin\mygo_dev_exec.exe' }
        if (($candidate -notmatch '\s') -and (Test-Path -LiteralPath $candidate -PathType Leaf)) { return $candidate }
    }
    return ''
}

$exitCode = 1
Push-Location $appDir
try {
    if ($Mode -eq 'dev') {
        & (Join-Path $PSScriptRoot 'build_command_runner.ps1')
    }

    $env:CGO_ENABLED = '1'
    $env:ZVEC_LIBRARY_PATH = Join-Path $appDir 'lib'
    $tagList = if ($Mode -eq 'dev') {
        @('mygo_nowebview', 'purego', 'sqlite_fts5')
    } else {
        @('purego', 'sqlite_fts5')
    }

    if ($useDynamicDuckDB) {
        $tagList += 'duckdb_use_lib'
        $duckDirSlash = $duckDevDir -replace '\\', '/'
        $duckLdFlag = if ($duckDirSlash -match '\s') { "`"-L$duckDirSlash`"" } else { "-L$duckDirSlash" }
        if ([string]::IsNullOrWhiteSpace($env:CGO_LDFLAGS)) {
            $env:CGO_LDFLAGS = $duckLdFlag
        } elseif ($env:CGO_LDFLAGS -notlike "*$duckDirSlash*") {
            $env:CGO_LDFLAGS = "$env:CGO_LDFLAGS $duckLdFlag"
        }
        if ($env:PATH -notlike "$duckDevDir;*") {
            $env:PATH = "$duckDevDir;$env:PATH"
        }
        if ($Mode -eq 'dev') {
            Write-Host "[run_go_dev] DuckDB 动态链接已启用 (duckdb_use_lib -> app\lib\duckdb_dev\duckdb.dll)"
        }
    }

    $tags = $tagList -join ','

    $hasPkgArg = $false
    foreach ($a in $ExtraArgs) {
        if ($a -eq '.' -or $a -like './*' -or $a -like '.\*' -or $a -like 'agent_deck*') {
            $hasPkgArg = $true
            break
        }
    }

    if ($Mode -eq 'dev') {
        if ($UseRealData) { $env:AGENT_DECK_USE_REAL_DATA = '1' }
        if ($DemoMode) { $env:AGENT_DECK_DEMO = '1' }
        if ($DemoTheme) { $env:AGENT_DECK_THEME = $DemoTheme }
        $appVersion = ''
        $pkgJsonPath = Join-Path (Split-Path -Parent $appDir) 'package.json'
        if (Test-Path -LiteralPath $pkgJsonPath) {
            try {
                $manifest = Get-Content -LiteralPath $pkgJsonPath -Raw | ConvertFrom-Json
                $appVersion = ([string]$manifest.version).Trim().TrimStart('v')
            } catch {}
        }
        $devGoFlags = "-tags=$tags -buildvcs=false"
        if (-not [string]::IsNullOrWhiteSpace($appVersion) -and ($appVersion -match '^[0-9A-Za-z._-]+$')) {
            # mygo dev 会向 go build 显式传入 -ldflags 从而覆盖 GOFLAGS 里的 -ldflags；
            # 通过 mygo_dev_exec 的 MYGO_DEV_LINK_X 在 link.exe 阶段安全注入 BuildVersion。
            $verEntry = "agent_deck/internal/core/updater.BuildVersion=$appVersion"
            if ([string]::IsNullOrWhiteSpace($env:MYGO_DEV_LINK_X)) {
                $env:MYGO_DEV_LINK_X = $verEntry
            } elseif ($env:MYGO_DEV_LINK_X -notlike "*agent_deck/internal/core/updater.BuildVersion=*") {
                $env:MYGO_DEV_LINK_X = "$($env:MYGO_DEV_LINK_X);$verEntry"
            }
        }
        if ($env:MYGO_DEV_THROTTLE -ne '0') {
            $devP = if ($env:MYGO_DEV_BUILD_P -match '^[1-9][0-9]*$') { $env:MYGO_DEV_BUILD_P } else { '6' }
            $devGoFlags += " -p=$devP"
            $toolexec = Resolve-MyGoDevToolexec
            if ($toolexec) {
                $devGoFlags += " -toolexec=$toolexec"
                $toolDir = Split-Path -Parent $toolexec
                $ccWrap = Join-Path $toolDir 'mygo_dev_cc.exe'
                $cxxWrap = Join-Path $toolDir 'mygo_dev_cxx.exe'
                $ccNote = ''
                if (($ccWrap -notmatch '\s') -and (Test-Path -LiteralPath $ccWrap -PathType Leaf)) {
                    $baseCC = if (-not [string]::IsNullOrWhiteSpace($env:CC)) { $env:CC.Trim() } else { ((& go env CC 2>$null) -join '').Trim() }
                    if ([string]::IsNullOrWhiteSpace($baseCC)) { $baseCC = 'gcc' }
                    if ($baseCC -notmatch 'mygo_dev_cc(\.exe)?$') {
                        $env:MYGO_DEV_REAL_CC = $baseCC
                        $env:CC = $ccWrap
                    }
                    $ccNote = ', CC/CXX=throttled'
                }
                if (($cxxWrap -notmatch '\s') -and (Test-Path -LiteralPath $cxxWrap -PathType Leaf)) {
                    $baseCXX = if (-not [string]::IsNullOrWhiteSpace($env:CXX)) { $env:CXX.Trim() } else { ((& go env CXX 2>$null) -join '').Trim() }
                    if ([string]::IsNullOrWhiteSpace($baseCXX)) { $baseCXX = 'g++' }
                    if ($baseCXX -notmatch 'mygo_dev_cxx(\.exe)?$') {
                        $env:MYGO_DEV_REAL_CXX = $baseCXX
                        $env:CXX = $cxxWrap
                    }
                    $ccNote = ', CC/CXX=throttled'
                }
                Write-Host "[mygo_dev] 编译防卡限流已启用 (-p=$devP, toolexec=$toolexec$ccNote)"
            }
        }
        $env:GOFLAGS = $devGoFlags

        $goArgs = @('tool', 'mygo', 'dev')
        if ($Background) { $goArgs += '-background' }
        if ($ExtraArgs) { $goArgs += $ExtraArgs }
    } elseif ($Mode -eq 'test') {
        $goArgs = @('test')
        if ($TestVerbose) { $goArgs += '-v' }
        $goArgs += @('-count=1', '-tags', $tags)
        if ($ExtraArgs) { $goArgs += $ExtraArgs }
        if (-not $hasPkgArg) { $goArgs += './...' }
    } else {
        $goArgs = @('vet', '-tags', $tags)
        if ($ExtraArgs) { $goArgs += $ExtraArgs }
        if (-not $hasPkgArg) { $goArgs += './...' }
    }

    $prevPref = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & go @goArgs
    $exitCode = $LASTEXITCODE
    $ErrorActionPreference = $prevPref
} finally {
    $env:CGO_ENABLED = $prevCgo
    $env:CGO_LDFLAGS = $prevCgoLdflags
    $env:PATH = $prevPath
    $env:GOFLAGS = $prevGoFlags
    $env:AGENT_DECK_USE_REAL_DATA = $prevRealData
    $env:AGENT_DECK_DEMO = $prevDemo
    $env:AGENT_DECK_THEME = $prevTheme
    $env:ZVEC_LIBRARY_PATH = $prevZvec
    $env:MYGO_DEV_LINK_X = $prevLinkX
    $env:CC = $prevCC
    $env:CXX = $prevCXX
    $env:MYGO_DEV_REAL_CC = $prevRealCC
    $env:MYGO_DEV_REAL_CXX = $prevRealCXX
    Pop-Location
}
exit $exitCode
