param(
    [switch]$SkipTest,
    [switch]$WithTest,
    [switch]$Ultra,
    [string]$OutDir = '',
    [string]$BaseDownloadURL = '',
    [string]$Notes = ''
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)

$appDir = Split-Path -Parent $PSScriptRoot
$rootDir = Split-Path -Parent $appDir
$manifest = Get-Content -LiteralPath (Join-Path $rootDir 'package.json') -Raw | ConvertFrom-Json
$version = ([string]$manifest.version).Trim().TrimStart('v')
if ([string]::IsNullOrWhiteSpace($version)) {
    throw 'package.json 缺少有效的 version 字段'
}

$watch = [Diagnostics.Stopwatch]::StartNew()
$taskName = (Get-Date -Format 'yyyyMMdd') + '_release_package_' + [Guid]::NewGuid().ToString('N').Substring(0, 8)
$taskDir = Join-Path $rootDir ('.agent_tmp\' + $taskName)
$stageInstall = Join-Path $taskDir 'stage_install'
$stagePortableRoot = Join-Path $taskDir 'stage_portable'
$stagePortable = Join-Path $stagePortableRoot 'agent_deck'
$distDir = if ([string]::IsNullOrWhiteSpace($OutDir)) { Join-Path $rootDir 'dist' } else { $OutDir }
New-Item -ItemType Directory -Path $stageInstall, $stagePortable, $distDir -Force | Out-Null

$portableZipName = "agent_deck_v${version}_windows_amd64_portable.zip"
$installerExeName = "agent_deck_v${version}_windows_amd64_setup.exe"
$portableZipPath = Join-Path $distDir $portableZipName
$installerExePath = Join-Path $distDir $installerExeName
$sumsPath = Join-Path $distDir 'SHA256SUMS.txt'
$updateJsonPath = Join-Path $distDir 'update-windows-amd64.json'

$modeLabel = if ($Ultra) { '极限压缩模式 (LZMA Solid)' } else { '极速并行模式 (Zlib + 并行 ZIP)' }
Write-Host "[package] AgentDeck v$version | 双产物构建 [$modeLabel]"
Write-Host "          输出目录: $distDir"

function Copy-FastFile([string]$Src, [string]$Dst) {
    if (Test-Path -LiteralPath $Dst) { Remove-Item -LiteralPath $Dst -Force }
    try {
        New-Item -ItemType HardLink -Path $Dst -Target $Src -ErrorAction Stop | Out-Null
    } catch {
        Copy-Item -LiteralPath $Src -Destination $Dst -Force
    }
}

function Copy-FastDir([string]$SrcDir, [string]$DstDir, [string[]]$ExcludeNames = @()) {
    New-Item -ItemType Directory -Path $DstDir -Force | Out-Null
    foreach ($item in (Get-ChildItem -LiteralPath $SrcDir -Force -ErrorAction SilentlyContinue)) {
        if ($ExcludeNames -and ($ExcludeNames -contains $item.Name)) {
            continue
        }
        $target = Join-Path $DstDir $item.Name
        if ($item.PSIsContainer) {
            Copy-FastDir $item.FullName $target $ExcludeNames
        } else {
            Copy-FastFile $item.FullName $target
        }
    }
}

function Get-Sha256Hex([string]$FilePath) {
    $sha = [System.Security.Cryptography.SHA256]::Create()
    try {
        $fs = [System.IO.File]::OpenRead($FilePath)
        try {
            $bytes = $sha.ComputeHash($fs)
            return ([BitConverter]::ToString($bytes) -replace '-', '').ToLowerInvariant()
        } finally {
            $fs.Dispose()
        }
    } finally {
        $sha.Dispose()
    }
}

try {
    # 1. 编译 Release 可执行文件并准备 app/lib 与 app/resources（默认直编不跑单测，传 -WithTest 才执行测试门禁）
    $buildScript = Join-Path $PSScriptRoot 'build.ps1'
    if ($WithTest -and -not $SkipTest) {
        & $buildScript -WithTest
    } else {
        & $buildScript -SkipTest
    }

    $packWatch = [Diagnostics.Stopwatch]::StartNew()
    $exeSrc = Join-Path $appDir 'agent_deck.exe'
    $libSrc = Join-Path $appDir 'lib'
    $resSrc = Join-Path $appDir 'resources'

    # 2. 零拷贝 NTFS 硬链接组装双暂存目录（<10ms，避免重复拷贝 320MB+）
    #    严格排除仅开发/测试用的 duckdb_dev/ 与任何 DuckDB 动态库，确保正式产物 100% 静态单文件
    $releaseLibExcludes = @('duckdb_dev', 'duckdb.dll', 'duckdb.lib', 'libduckdb.dll', 'libduckdb.dll.a')
    foreach ($dst in @($stageInstall, $stagePortable)) {
        Copy-FastFile $exeSrc (Join-Path $dst 'agent_deck.exe')
        New-Item -ItemType Directory -Path (Join-Path $dst 'lib'), (Join-Path $dst 'resources') -Force | Out-Null
        if (Test-Path -LiteralPath $libSrc) {
            Copy-FastDir $libSrc (Join-Path $dst 'lib') $releaseLibExcludes
        }
        if (Test-Path -LiteralPath $resSrc) {
            Copy-FastDir $resSrc (Join-Path $dst 'resources')
        }
        $leakedDuck = Get-ChildItem -LiteralPath (Join-Path $dst 'lib') -Recurse -Force -ErrorAction SilentlyContinue |
            Where-Object { $_.Name -ieq 'duckdb_dev' -or $_.Name -ieq 'duckdb.dll' -or $_.Name -ieq 'duckdb.lib' } |
            Select-Object -First 1
        if ($leakedDuck) {
            throw "发布暂存目录意外包含开发态 DuckDB 文件 ($($leakedDuck.FullName))，已中止打包"
        }
    }

    # 便携版根目录放置 portable.flag 并预建 .\data 目录（解压双击即把全部数据保存在便携版所在目录 .\data\ 下，严格无 BOM UTF-8）
    $utf8NoBom = [System.Text.UTF8Encoding]::new($false)
    New-Item -ItemType Directory -Path (Join-Path $stagePortable 'data') -Force | Out-Null
    [System.IO.File]::WriteAllText(
        (Join-Path $stagePortable 'portable.flag'),
        "AgentDeck Portable Mode v$version`n全部配置、数据库、日志、业务缓存、临时文件、快照、备份、索引与托管运行时均保存在本目录 .\\data\\ 下；仅 MyGo GPU 着色器缓存使用 Windows 系统缓存目录。删除此文件将切换为标准安装模式 (%APPDATA%\\agent_deck)。`n",
        $utf8NoBom
    )

    # 3. 并行执行：后台线程打包便携 ZIP + 前台进程执行 NSIS 安装包构建
    $makensis = $null
    if ($cmd = Get-Command makensis -ErrorAction SilentlyContinue) {
        $makensis = $cmd.Source
    } else {
        foreach ($p in @('C:\Program Files (x86)\NSIS\makensis.exe', 'C:\Program Files\NSIS\makensis.exe')) {
            if (Test-Path -LiteralPath $p) { $makensis = $p; break }
        }
    }
    if (-not $makensis) {
        throw '未找到 NSIS (makensis.exe)，请安装 NSIS 后重新执行打包'
    }

    if (Test-Path -LiteralPath $portableZipPath) { Remove-Item -LiteralPath $portableZipPath -Force }
    if (Test-Path -LiteralPath $installerExePath) { Remove-Item -LiteralPath $installerExePath -Force }

    Write-Host "[1/2] 并行打包便携 ZIP 与 NSIS 安装包..."
    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem

    $zipLevel = if ($Ultra) { [System.IO.Compression.CompressionLevel]::Optimal } else { [System.IO.Compression.CompressionLevel]::Fastest }
    $zipRunspace = [PowerShell]::Create()
    $null = $zipRunspace.AddScript({
        param($srcRoot, $dstZip, $level)
        Add-Type -AssemblyName System.IO.Compression
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        [System.IO.Compression.ZipFile]::CreateFromDirectory($srcRoot, $dstZip, $level, $false)
    }).AddArgument($stagePortableRoot).AddArgument($portableZipPath).AddArgument($zipLevel)
    $zipAsync = $zipRunspace.BeginInvoke()

    $nsiScript = Join-Path $PSScriptRoot 'installer.nsi'
    $nsisLog = Join-Path $taskDir 'nsis.log'
    $nsisArgs = @('/INPUTCHARSET', 'UTF8', "/DAPP_VERSION=$version", "/DSTAGE_DIR=$stageInstall", "/DOUT_FILE=$installerExePath")
    if ($Ultra) {
        $nsisArgs += '/DCOMP_ULTRA=1'
    }
    $nsisArgs += $nsiScript

    $prevPref = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & $makensis @nsisArgs *> $nsisLog
    $nsisExit = $LASTEXITCODE
    $ErrorActionPreference = $prevPref

    # 等待并行 ZIP 线程完成并检查错误
    try {
        $null = $zipRunspace.EndInvoke($zipAsync)
        if ($zipRunspace.HadErrors) {
            $errMsg = ($zipRunspace.Streams.Error | ForEach-Object { $_.ToString() }) -join '; '
            throw "便携 ZIP 打包失败: $errMsg"
        }
    } finally {
        $zipRunspace.Dispose()
    }

    if ($nsisExit -ne 0) {
        Get-Content -LiteralPath $nsisLog -Tail 30 | ForEach-Object { Write-Host $_ }
        throw "NSIS 安装包编译失败（退出码 $nsisExit），完整日志: $nsisLog"
    }

    # 4. 生成 SHA256SUMS.txt 与应用内更新清单 update-windows-amd64.json（直调 .NET SHA256，严格无 BOM UTF-8）
    Write-Host '[2/2] 生成 SHA256 校验清单与自动更新元信息...'
    $zipHash = Get-Sha256Hex $portableZipPath
    $setupHash = Get-Sha256Hex $installerExePath
    $sumsContent = "$zipHash  $portableZipName`n$setupHash  $installerExeName`n"
    [System.IO.File]::WriteAllText($sumsPath, $sumsContent, $utf8NoBom)

    $zipSizeBytes = (Get-Item -LiteralPath $portableZipPath).Length
    $setupSizeBytes = (Get-Item -LiteralPath $installerExePath).Length
    $base = $BaseDownloadURL.TrimEnd('/')
    $portableURL = if ($base) { "$base/$portableZipName" } else { $portableZipName }
    $installerURL = if ($base) { "$base/$installerExeName" } else { $installerExeName }
    $releaseNotes = if ([string]::IsNullOrWhiteSpace($Notes)) {
        "AgentDeck v$version：五层本地高性能数据底座（Otter/FastCache + Turso MVCC + Pebble v2 + DuckDB 2.0 LTS + Zvec Proxima）与平滑双形态升级体系。"
    } else {
        $Notes.Trim()
    }

    $updateFeed = [ordered]@{
        version            = $version
        channel            = 'stable'
        publishedAt        = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
        notes              = $releaseNotes
        portableUrl        = $portableURL
        portableSha256     = $zipHash
        portableSizeBytes  = $zipSizeBytes
        installerUrl       = $installerURL
        installerSha256    = $setupHash
        installerSizeBytes = $setupSizeBytes
    }
    $feedJson = ($updateFeed | ConvertTo-Json -Depth 4) + "`n"
    [System.IO.File]::WriteAllText($updateJsonPath, $feedJson, $utf8NoBom)

    $zipMB = [Math]::Round($zipSizeBytes / 1MB, 2)
    $setupMB = [Math]::Round($setupSizeBytes / 1MB, 2)
    $packSec = [Math]::Round($packWatch.Elapsed.TotalSeconds, 2)
    $totalSec = [Math]::Round($watch.Elapsed.TotalSeconds, 2)
    Write-Host "[package] 双产物打包完成！打包阶段 ${packSec}s | 总耗时 ${totalSec}s"
    Write-Host "          输出目录 : $distDir"
    Write-Host "          便携 ZIP : $portableZipPath (${zipMB} MB) [sha256: $($zipHash.Substring(0,12))...]"
    Write-Host "          安装包   : $installerExePath (${setupMB} MB) [sha256: $($setupHash.Substring(0,12))...]"
    Write-Host "          校验清单 : $sumsPath"
    Write-Host "          更新清单 : $updateJsonPath"
} finally {
    if (Test-Path -LiteralPath $taskDir) {
        Remove-Item -LiteralPath $taskDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
