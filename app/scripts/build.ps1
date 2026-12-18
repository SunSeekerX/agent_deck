param(
    [switch]$Debug,
    [switch]$SkipTest,
    [switch]$WithTest,
    [switch]$VerboseLog
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)

$appDir = Split-Path -Parent $PSScriptRoot
$rootDir = Split-Path -Parent $appDir
$logDir = Join-Path $rootDir '.agent_tmp\build_logs'
New-Item -ItemType Directory -Path $logDir -Force | Out-Null
$logFile = Join-Path $logDir 'app_build.log'
$outputExe = Join-Path $appDir 'agent_deck.exe'

$manifest = Get-Content -LiteralPath (Join-Path $rootDir 'package.json') -Raw | ConvertFrom-Json
$appVersion = ([string]$manifest.version).Trim().TrimStart('v')
if ([string]::IsNullOrWhiteSpace($appVersion)) { $appVersion = '1' }
$buildTime = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')

$sw = [Diagnostics.Stopwatch]::StartNew()
$goVer = (& go version) -join ''

Write-Host "[agent_deck] 目标: windows/amd64 v$appVersion (MyGo GPU UI + Turso/DuckDB 2.0/Pebble/Zvec)"
Write-Host "[agent_deck] 工具链: $goVer"

# 0. 确保 app/lib 下正式运行所需原生动态库就绪（跳过仅开发态使用的 DuckDB 共享库，Release 强制静态链接）
& (Join-Path $PSScriptRoot 'fetch_native_libs.ps1') -SkipDuckDBDev
& (Join-Path $PSScriptRoot 'build_command_runner.ps1')

$sysoFile = Join-Path $appDir 'rsrc_windows_amd64.syso'
$prevGoFlags = $env:GOFLAGS
$prevCgoLdflags = $env:CGO_LDFLAGS
Push-Location $appDir
try {
    $env:CGO_ENABLED = '1'
    $env:GOFLAGS = ''
    if ($env:CGO_LDFLAGS -and ($env:CGO_LDFLAGS -match 'duckdb_dev')) {
        $env:CGO_LDFLAGS = ''
    }
    $env:ZVEC_LIBRARY_PATH = Join-Path $appDir 'lib'
    $testTags = 'purego,sqlite_fts5'

    if ($WithTest -and -not $SkipTest) {
        Write-Host '[1/3] 静态检查与全量单元测试 (go vet / go test)...'
        $prevPref = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        $vetOut = & go vet -tags $testTags ./... 2>&1
        $vetExit = $LASTEXITCODE
        $ErrorActionPreference = $prevPref
        if ($vetExit -ne 0) {
            $vetOut | Set-Content -LiteralPath $logFile -Encoding UTF8
            $vetOut | ForEach-Object { Write-Host $_ }
            throw "静态检查失败，详情见 $logFile"
        }
        $ErrorActionPreference = 'Continue'
        $testOut = & go test -count=1 -tags $testTags -timeout 180s ./... 2>&1
        $testExit = $LASTEXITCODE
        $ErrorActionPreference = $prevPref
        if ($testExit -ne 0) {
            $testOut | Set-Content -LiteralPath $logFile -Encoding UTF8
            $testOut | ForEach-Object { Write-Host $_ }
            throw "单元测试失败，详情见 $logFile"
        }
        if ($VerboseLog) { $testOut | ForEach-Object { Write-Host $_ } }
    } else {
        Write-Host '[1/3] 快速构建模式（跳过单测；如需发布前跑全量测试请加 -WithTest 或执行 npm run pkg:verify）'
    }

    Write-Host '[2/3] 生成临时 Windows 版本/图标资源并编译可执行文件...'
    $cacheDir = Join-Path $rootDir '.agent_tmp\build_cache'
    New-Item -ItemType Directory -Path $cacheDir -Force | Out-Null
    $genIconExe = Join-Path $cacheDir 'genicon.exe'
    $genIconSrc = Join-Path $appDir 'cmd\genicon\main.go'
    $appIconSrc = Join-Path $appDir 'internal\kit\appicon\icon.go'
    $iconAsset = if ($Debug) { Join-Path $appDir 'assets\icon-dev.png' } else { Join-Path $appDir 'assets\icon.png' }

    $getMtimeTicks = {
        param([string]$p)
        if (Test-Path -LiteralPath $p) { return (Get-Item -LiteralPath $p).LastWriteTimeUtc.Ticks }
        return 0
    }

    $genIconExeTicks = & $getMtimeTicks $genIconExe
    $genIconSrcTicks = & $getMtimeTicks $genIconSrc
    $appIconSrcTicks = & $getMtimeTicks $appIconSrc
    $iconAssetTicks = & $getMtimeTicks $iconAsset

    $needGenBuild = (-not (Test-Path -LiteralPath $genIconExe)) -or ($genIconSrcTicks -gt $genIconExeTicks) -or ($appIconSrcTicks -gt $genIconExeTicks)
    if ($needGenBuild) {
        & go build -buildvcs=false -o $genIconExe ./cmd/genicon
        if ($LASTEXITCODE -ne 0) { throw "编译 genicon 工具失败" }
        $genIconExeTicks = & $getMtimeTicks $genIconExe
    }

    $sysoProfile = if ($Debug) { 'dev' } else { 'release' }
    $sysoCacheKey = "v=$appVersion|profile=$sysoProfile|icon=$iconAssetTicks|appicon=$appIconSrcTicks|genicon_src=$genIconSrcTicks|genicon_exe=$genIconExeTicks"
    $cachedSyso = Join-Path $cacheDir "rsrc_windows_amd64_${sysoProfile}.syso"
    $cachedSysoKeyFile = Join-Path $cacheDir "rsrc_windows_amd64_${sysoProfile}.key"
    $sysoCacheHit = (Test-Path -LiteralPath $cachedSyso) -and
        ((Get-Item -LiteralPath $cachedSyso).Length -gt 0) -and
        (Test-Path -LiteralPath $cachedSysoKeyFile) -and
        (([System.IO.File]::ReadAllText($cachedSysoKeyFile)).Trim() -eq $sysoCacheKey)

    if ($sysoCacheHit) {
        Copy-Item -LiteralPath $cachedSyso -Destination $sysoFile -Force
        Write-Host "      [cache] 复用缓存 Windows 资源 .syso ($sysoProfile v$appVersion)"
    } else {
        $genArgs = @('-syso', '-syso-only', '-version', $appVersion)
        if ($Debug) { $genArgs += '-dev-syso' }
        & $genIconExe @genArgs
        if ($LASTEXITCODE -ne 0) { throw "生成临时 Windows 资源 .syso 失败" }
        Copy-Item -LiteralPath $sysoFile -Destination $cachedSyso -Force
        [System.IO.File]::WriteAllText($cachedSysoKeyFile, $sysoCacheKey, [Text.UTF8Encoding]::new($false))
    }

    $buildProfile = if ($Debug) { 'debug' } else { 'release' }
    $buildTags = if ($Debug) { 'mygo_nowebview,purego,sqlite_fts5' } else { 'mygo_nowebview,mygo_noinspector,purego,sqlite_fts5' }
    $buildCommit = ''
    if ((Test-Path -LiteralPath (Join-Path $rootDir '.git')) -and (Get-Command git -ErrorAction SilentlyContinue)) {
        try {
            $gitOut = (& git -C $rootDir rev-parse --short HEAD 2>$null)
            if ($LASTEXITCODE -eq 0 -and $gitOut) {
                $buildCommit = ([string]($gitOut | Select-Object -First 1)).Trim()
            }
        } catch {}
    }
    $buildCompiler = ''
    if (Get-Command gcc -ErrorAction SilentlyContinue) {
        try {
            $gccVer = (& gcc -dumpfullversion -dumpversion 2>$null)
            if ($LASTEXITCODE -eq 0 -and $gccVer) {
                $buildCompiler = 'GCC ' + ([string]($gccVer | Select-Object -First 1)).Trim() + ' (MinGW-w64 UCRT)'
            }
        } catch {}
    }

    $verLdflags = "-X agent_deck/internal/core/updater.BuildVersion=$appVersion -X agent_deck/internal/core/updater.BuildTime=$buildTime -X agent_deck/internal/core/updater.BuildProfile=$buildProfile -X agent_deck/internal/core/updater.BuildTags=$buildTags"
    $pubKeyVal = ''
    if (-not [string]::IsNullOrWhiteSpace($env:AGENT_DECK_UPDATE_PUBLIC_KEY)) {
        $pubKeyVal = $env:AGENT_DECK_UPDATE_PUBLIC_KEY.Trim()
    } else {
        $pubKeyFile = Join-Path $appDir 'update_public.key'
        if (Test-Path -LiteralPath $pubKeyFile -PathType Leaf) {
            $pubKeyVal = ([System.IO.File]::ReadAllText($pubKeyFile)).Trim()
        }
    }
    if (-not [string]::IsNullOrWhiteSpace($pubKeyVal)) {
        $verLdflags += " -X agent_deck/internal/core/updater.BuildUpdatePublicKey=$pubKeyVal"
    }
    if ($buildCommit) {
        $verLdflags += " -X agent_deck/internal/core/updater.BuildCommit=$buildCommit"
    }
    if ($buildCompiler) {
        $verLdflags += " -X 'agent_deck/internal/core/updater.BuildCompiler=$buildCompiler'"
    }
    $buildArgs = @('build', '-buildvcs=false', '-o', $outputExe)
    if ($Debug) {
        $buildArgs += @('-tags', $buildTags, '-ldflags', "-X main.buildDevMode=1 $verLdflags", '.')
    } else {
        $buildArgs += @(
            '-tags', $buildTags,
            '-ldflags', "-s -w -H=windowsgui -X github.com/egoist/mygo.production=1 $verLdflags",
            '.'
        )
    }

    $buildOut = $null
    $buildExit = 1
    for ($attempt = 1; $attempt -le 2; $attempt++) {
        $prevPref = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        $buildOut = & go @buildArgs 2>&1
        $buildExit = $LASTEXITCODE
        $ErrorActionPreference = $prevPref
        if ($buildExit -eq 0) { break }
        $errText = ($buildOut | Out-String)
        if ($attempt -eq 1 -and $errText -match 'mygo_windows_amd64\.syso') {
            Write-Host '[build] 检测到 mygo dev 临时 .syso 竞争，等待 400ms 后自动重试...'
            Start-Sleep -Milliseconds 400
            continue
        }
        break
    }
    $buildOut | Set-Content -LiteralPath $logFile -Encoding UTF8
    if ($buildExit -ne 0) {
        $buildOut | ForEach-Object { Write-Host $_ }
        throw "编译失败，完整日志见 $logFile"
    }
    if ($VerboseLog -and $buildOut) { $buildOut | ForEach-Object { Write-Host $_ } }

    # 校验静态链接纯净度：绝不意外引入 MinGW 外部运行库 DLL 或开发态 duckdb.dll
    if (Get-Command objdump -ErrorAction SilentlyContinue) {
        $imports = (& objdump -p $outputExe | Select-String 'DLL Name:') -join "`n"
        foreach ($forbidden in @('libstdc++', 'libgcc_s', 'libwinpthread', 'duckdb.dll')) {
            if ($imports -match [regex]::Escape($forbidden)) {
                throw "检测到未静态链接的外部运行库依赖 ($forbidden)，请在无 MinGW 机器发布前修复链接参数"
            }
        }
    }

    $item = Get-Item -LiteralPath $outputExe
    $sizeMb = [Math]::Round($item.Length / 1MB, 2)
    $elapsed = [Math]::Round($sw.Elapsed.TotalSeconds, 2)

    Write-Host "[3/3] 构建完成，耗时 ${elapsed}s"
    Write-Host "      产物: $outputExe (${sizeMb} MB)"
    Write-Host "      原生库目录: $(Join-Path $appDir 'lib')"
    foreach ($dll in (Get-ChildItem -LiteralPath (Join-Path $appDir 'lib') -Filter '*.dll' -File -ErrorAction SilentlyContinue)) {
        $dllMb = [Math]::Round($dll.Length / 1MB, 2)
        Write-Host "        - lib\$($dll.Name) (${dllMb} MB)"
    }
    Write-Host "      日志: $logFile"
} finally {
    # 始终清理构建期临时 .syso，确保 mygo dev 自动使用 mygo.json 与 icon-dev.png 生成 AgentDeck Dev 资源
    Remove-Item -LiteralPath $sysoFile -Force -ErrorAction SilentlyContinue
    $env:GOFLAGS = $prevGoFlags
    $env:CGO_LDFLAGS = $prevCgoLdflags
    Pop-Location
}
