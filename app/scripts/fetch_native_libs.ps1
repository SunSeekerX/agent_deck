param(
    [string]$ZvecVersion = 'v0.8.0',
    [string]$DuckDBVersion = 'v2.0.1',
    [switch]$SkipDuckDBDev,
    [switch]$Force
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)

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

$appDir = Split-Path -Parent $PSScriptRoot
$rootDir = Split-Path -Parent $appDir
$libDir = Join-Path $appDir 'lib'
$resDir = Join-Path $appDir 'resources'
New-Item -ItemType Directory -Path $libDir, $resDir -Force | Out-Null

# 1. 同步 MyGo 原生终端库 ghostty-vt.dll 至 app/lib/
$targetGhostty = Join-Path $libDir 'ghostty-vt.dll'
if ($Force -or -not (Test-Path -LiteralPath $targetGhostty)) {
    $candidates = @(
        (Join-Path $appDir 'ghostty-vt.dll'),
        (Join-Path $appDir 'dist\ghostty-vt.dll')
    )
    if ($env:LOCALAPPDATA) {
        $cacheRoot = Join-Path $env:LOCALAPPDATA 'mygo\natives'
        if (Test-Path -LiteralPath $cacheRoot) {
            $found = Get-ChildItem -LiteralPath $cacheRoot -Filter 'ghostty-vt.dll' -Recurse -File -ErrorAction SilentlyContinue | Select-Object -First 1
            if ($found) { $candidates += $found.FullName }
        }
    }
    foreach ($c in $candidates) {
        if ($c -and (Test-Path -LiteralPath $c)) {
            Copy-Item -LiteralPath $c -Destination $targetGhostty -Force
            Write-Host "[native_libs] 已就绪: lib\ghostty-vt.dll"
            break
        }
    }
    if (-not (Test-Path -LiteralPath $targetGhostty)) {
        Write-Warning '[native_libs] 未在本地缓存找到 ghostty-vt.dll（首次运行内嵌终端或 mygo dev 时会自动生成）'
    }
}

# 2. 同步或按固定版本 + SHA256 拉取 Alibaba Zvec Proxima 库 zvec_c_api.dll 至 app/lib/
$targetZvec = Join-Path $libDir 'zvec_c_api.dll'
if ($Force -or -not (Test-Path -LiteralPath $targetZvec)) {
    $localCandidates = @(
        (Join-Path $appDir 'zvec_c_api.dll'),
        (Join-Path $rootDir '.agent_tmp\20261203_engine_probe\zvec_libs\windows_amd64\zvec_c_api.dll')
    )
    foreach ($c in $localCandidates) {
        if (Test-Path -LiteralPath $c) {
            Copy-Item -LiteralPath $c -Destination $targetZvec -Force
            Write-Host "[native_libs] 已从本地缓存复用: lib\zvec_c_api.dll"
            break
        }
    }
}

if ($Force -or -not (Test-Path -LiteralPath $targetZvec)) {
    $tmpDir = Join-Path $rootDir ('.agent_tmp\native_libs_' + $ZvecVersion)
    New-Item -ItemType Directory -Path $tmpDir -Force | Out-Null
    $zipUrl = "https://github.com/zvec-ai/zvec-go/releases/download/$ZvecVersion/zvec-libs-windows-x64.zip"
    $shaUrl = "$zipUrl.sha256"
    $zipFile = Join-Path $tmpDir 'zvec-libs-windows-x64.zip'
    $shaFile = Join-Path $tmpDir 'zvec-libs-windows-x64.zip.sha256'

    Write-Host "[native_libs] 正在下载 Alibaba Zvec ($ZvecVersion) Windows x64 原生引擎..."
    Invoke-WebRequest -Uri $zipUrl -OutFile $zipFile -TimeoutSec 120
    Invoke-WebRequest -Uri $shaUrl -OutFile $shaFile -TimeoutSec 30

    $expectedSha = ((Get-Content -LiteralPath $shaFile -Raw).Trim() -split '\s+')[0].ToLowerInvariant()
    $actualSha = Get-Sha256Hex $zipFile
    if ($expectedSha -and $expectedSha -ne $actualSha) {
        Remove-Item -LiteralPath $zipFile -Force -ErrorAction SilentlyContinue
        throw "zvec-libs-windows-x64.zip SHA256 校验失败: 期望 $expectedSha 实际 $actualSha"
    }

    $extractDir = Join-Path $tmpDir 'extracted'
    if (Test-Path -LiteralPath $extractDir) { Remove-Item -LiteralPath $extractDir -Recurse -Force }
    Expand-Archive -LiteralPath $zipFile -DestinationPath $extractDir -Force
    $dll = Get-ChildItem -LiteralPath $extractDir -Filter 'zvec_c_api.dll' -Recurse -File | Select-Object -First 1
    if (-not $dll) {
        throw "压缩包中未找到 zvec_c_api.dll"
    }
    Copy-Item -LiteralPath $dll.FullName -Destination $targetZvec -Force
    Write-Host "[native_libs] SHA256 校验通过并已部署: lib\zvec_c_api.dll"
}

# 3. 同步微软官方现代 ConPTY（conpty.dll + OpenConsole.exe）至 app/lib/conpty/
#    解决 Win10 旧版系统 conhost.exe (19041) 吞掉 Bracketed Paste (\x1b[200~...\x1b[201~) 造成的大段粘贴“打字机效果”与 WSL codex Ctrl+C 异常。
$conptyDir = Join-Path $libDir 'conpty'
$targetConptyDll = Join-Path $conptyDir 'conpty.dll'
$targetOpenConsole = Join-Path $conptyDir 'OpenConsole.exe'
$needConpty = $Force -or (-not (Test-Path -LiteralPath $targetConptyDll)) -or (-not (Test-Path -LiteralPath $targetOpenConsole))
if ($needConpty) {
    New-Item -ItemType Directory -Path $conptyDir -Force | Out-Null
    $verifyMicrosoftSigned = {
        param([string]$FilePath)
        if (-not (Test-Path -LiteralPath $FilePath)) { return $false }
        try {
            $sig = Get-AuthenticodeSignature -LiteralPath $FilePath -ErrorAction Stop
            return ($sig.Status -eq 'Valid' -and $sig.SignerCertificate -and $sig.SignerCertificate.Subject -match 'Microsoft Corporation')
        } catch {
            return $false
        }
    }

    $localConptyDirs = @()
    if ($env:LOCALAPPDATA) {
        $prog = Join-Path $env:LOCALAPPDATA 'Programs'
        foreach ($editor in @('Microsoft VS Code', 'Microsoft VS Code Insiders', 'cursor', 'Kiro', 'Windsurf')) {
            $base = Join-Path $prog $editor
            if (-not (Test-Path -LiteralPath $base)) { continue }
            $rel = 'resources\app\node_modules.asar.unpacked\node-pty\build\Release\conpty'
            $direct = Join-Path $base $rel
            if (Test-Path -LiteralPath (Join-Path $direct 'conpty.dll')) { $localConptyDirs += $direct }
            foreach ($sub in (Get-ChildItem -LiteralPath $base -Directory -ErrorAction SilentlyContinue)) {
                $cand = Join-Path $sub.FullName $rel
                if (Test-Path -LiteralPath (Join-Path $cand 'conpty.dll')) { $localConptyDirs += $cand }
            }
        }
    }
    if ($env:ProgramFiles) {
        foreach ($editor in @('Microsoft VS Code', 'Microsoft VS Code Insiders')) {
            $base = Join-Path $env:ProgramFiles $editor
            if (-not (Test-Path -LiteralPath $base)) { continue }
            $rel = 'resources\app\node_modules.asar.unpacked\node-pty\build\Release\conpty'
            $direct = Join-Path $base $rel
            if (Test-Path -LiteralPath (Join-Path $direct 'conpty.dll')) { $localConptyDirs += $direct }
            foreach ($sub in (Get-ChildItem -LiteralPath $base -Directory -ErrorAction SilentlyContinue)) {
                $cand = Join-Path $sub.FullName $rel
                if (Test-Path -LiteralPath (Join-Path $cand 'conpty.dll')) { $localConptyDirs += $cand }
            }
        }
    }

    $copiedConpty = $false
    foreach ($candDir in $localConptyDirs) {
        $srcDll = Join-Path $candDir 'conpty.dll'
        $srcHost = Join-Path $candDir 'OpenConsole.exe'
        if ((& $verifyMicrosoftSigned $srcDll) -and (& $verifyMicrosoftSigned $srcHost)) {
            Copy-Item -LiteralPath $srcDll -Destination $targetConptyDll -Force
            Copy-Item -LiteralPath $srcHost -Destination $targetOpenConsole -Force
            $ver = (Get-Item -LiteralPath $targetConptyDll).VersionInfo.FileVersion
            Write-Host "[native_libs] 已复用本机微软签名现代 ConPTY ($ver): lib\conpty\"
            $copiedConpty = $true
            break
        }
    }

    if (-not $copiedConpty) {
        try {
            $conptyPkgVer = '1.23.251216001'
            $tmpConpty = Join-Path $rootDir ('.agent_tmp\conpty_nuget_' + $conptyPkgVer)
            New-Item -ItemType Directory -Path $tmpConpty -Force | Out-Null
            $nupkgUrl = "https://api.nuget.org/v3-flatcontainer/microsoft.windows.console.conpty/$conptyPkgVer/microsoft.windows.console.conpty.$conptyPkgVer.nupkg"
            $nupkgZip = Join-Path $tmpConpty 'conpty.zip'
            Write-Host "[native_libs] 正在从微软官方 NuGet 拉取 Microsoft.Windows.Console.ConPTY ($conptyPkgVer)..."
            Invoke-WebRequest -Uri $nupkgUrl -OutFile $nupkgZip -TimeoutSec 120
            $extractConpty = Join-Path $tmpConpty 'extracted'
            if (Test-Path -LiteralPath $extractConpty) { Remove-Item -LiteralPath $extractConpty -Recurse -Force }
            Expand-Archive -LiteralPath $nupkgZip -DestinationPath $extractConpty -Force
            $srcDll = Join-Path $extractConpty 'runtimes\win-x64\native\conpty.dll'
            $srcHost = Join-Path $extractConpty 'build\native\runtimes\win-x64\OpenConsole.exe'
            if (-not (Test-Path -LiteralPath $srcHost)) {
                $foundHost = Get-ChildItem -LiteralPath $extractConpty -Filter 'OpenConsole.exe' -Recurse -File | Where-Object { $_.FullName -match 'x64' } | Select-Object -First 1
                if ($foundHost) { $srcHost = $foundHost.FullName }
            }
            if (-not (Test-Path -LiteralPath $srcDll)) {
                $foundDll = Get-ChildItem -LiteralPath $extractConpty -Filter 'conpty.dll' -Recurse -File | Where-Object { $_.FullName -match 'x64' } | Select-Object -First 1
                if ($foundDll) { $srcDll = $foundDll.FullName }
            }
            if ((& $verifyMicrosoftSigned $srcDll) -and (& $verifyMicrosoftSigned $srcHost)) {
                Copy-Item -LiteralPath $srcDll -Destination $targetConptyDll -Force
                Copy-Item -LiteralPath $srcHost -Destination $targetOpenConsole -Force
                Write-Host "[native_libs] 微软数字签名校验通过并已部署: lib\conpty\"
            } else {
                Write-Warning '[native_libs] 下载的 ConPTY 组件未通过微软签名校验，将回退系统内置 ConPTY'
            }
        } catch {
            Write-Warning "[native_libs] 自动获取现代 ConPTY 失败（将回退系统内置 ConPTY）: $($_.Exception.Message)"
        }
    }
}

# 4. 可选：缓存开发/测试专用 DuckDB Windows x64 共享库至 app/lib/duckdb_dev/
#    仅用于 dev/test 的 -tags duckdb_use_lib 动态链接提速（Release 构建与打包绝不引用、绝不打入 duckdb_dev/）
if (-not $SkipDuckDBDev) {
    $duckDbPinnedShas = @{
        'v2.0.1' = 'd51f23831423b82418ee1d5bae324484f9fbe4a2c2424fa5b6be3392453c62ce'
    }
    $duckDevDir = Join-Path $libDir 'duckdb_dev'
    $targetDuckDll = Join-Path $duckDevDir 'duckdb.dll'
    $targetDuckLib = Join-Path $duckDevDir 'duckdb.lib'
    $targetDuckStamp = Join-Path $duckDevDir 'duckdb_dev.sha256'
    $expectedDuckSha = if ($duckDbPinnedShas.ContainsKey($DuckDBVersion)) { $duckDbPinnedShas[$DuckDBVersion] } else { '' }
    $expectedStamp = ("$DuckDBVersion $expectedDuckSha").Trim()
    $currentStamp = if (Test-Path -LiteralPath $targetDuckStamp) { ([System.IO.File]::ReadAllText($targetDuckStamp)).Trim() } else { '' }
    $needDuckDev = $Force -or
        (-not (Test-Path -LiteralPath $targetDuckDll)) -or
        (-not (Test-Path -LiteralPath $targetDuckLib)) -or
        ($expectedStamp -and $currentStamp -ne $expectedStamp)

    if ($needDuckDev) {
        $tmpDuckDir = Join-Path $rootDir ('.agent_tmp\native_libs_duckdb_' + $DuckDBVersion)
        New-Item -ItemType Directory -Path $tmpDuckDir -Force | Out-Null
        $tarGzFile = Join-Path $tmpDuckDir 'duckdb-shared-libs-windows-amd64.tar.gz'
        $duckUrl = "https://github.com/duckdb/duckdb/releases/download/$DuckDBVersion/duckdb-shared-libs-windows-amd64.tar.gz"

        $haveArchive = $false
        if (-not $Force -and (Test-Path -LiteralPath $tarGzFile)) {
            $cachedSha = Get-Sha256Hex $tarGzFile
            if (-not $expectedDuckSha -or $cachedSha -eq $expectedDuckSha) {
                $haveArchive = $true
            } else {
                Remove-Item -LiteralPath $tarGzFile -Force -ErrorAction SilentlyContinue
            }
        }

        if (-not $haveArchive) {
            $partialArchive = "$tarGzFile.partial"
            Remove-Item -LiteralPath $partialArchive -Force -ErrorAction SilentlyContinue
            Write-Host "[native_libs] 正在下载 DuckDB ($DuckDBVersion) Windows x64 开发态共享库（仅 dev/test 动态链接加速）..."
            $downloadOk = $true
            try {
                Invoke-WebRequest -Uri $duckUrl -OutFile $partialArchive -TimeoutSec 180
            } catch {
                $downloadOk = $false
                Remove-Item -LiteralPath $partialArchive -Force -ErrorAction SilentlyContinue
                Write-Warning "[native_libs] DuckDB ($DuckDBVersion) 开发态共享库下载失败（dev/test 将自动回退静态链接）: $($_.Exception.Message)"
            }
            if ($downloadOk) {
                $actualDuckSha = Get-Sha256Hex $partialArchive
                if ($expectedDuckSha -and $actualDuckSha -ne $expectedDuckSha) {
                    Remove-Item -LiteralPath $partialArchive -Force -ErrorAction SilentlyContinue
                    throw "duckdb-shared-libs-windows-amd64.tar.gz SHA256 校验失败: 期望 $expectedDuckSha 实际 $actualDuckSha"
                }
                Move-Item -LiteralPath $partialArchive -Destination $tarGzFile -Force
                $haveArchive = $true
            }
        }

        if ($haveArchive) {
            $extractDuckDir = Join-Path $tmpDuckDir 'extracted'
            if (Test-Path -LiteralPath $extractDuckDir) { Remove-Item -LiteralPath $extractDuckDir -Recurse -Force }
            New-Item -ItemType Directory -Path $extractDuckDir -Force | Out-Null

            $sysTar = Join-Path $env:SystemRoot 'System32\tar.exe'
            $prevPref = $ErrorActionPreference
            $ErrorActionPreference = 'Continue'
            if (Test-Path -LiteralPath $sysTar) {
                & $sysTar -xzf $tarGzFile -C $extractDuckDir
            } elseif ($tarCmd = Get-Command tar -ErrorAction SilentlyContinue) {
                & $tarCmd.Source --force-local -xzf ($tarGzFile -replace '\\', '/') -C ($extractDuckDir -replace '\\', '/')
            } else {
                $ErrorActionPreference = $prevPref
                throw '未找到 tar.exe，无法解压 duckdb-shared-libs-windows-amd64.tar.gz'
            }
            $tarExit = $LASTEXITCODE
            $ErrorActionPreference = $prevPref
            if ($tarExit -ne 0) {
                throw "解压 duckdb-shared-libs-windows-amd64.tar.gz 失败（退出码 $tarExit）"
            }

            $srcDuckDll = Get-ChildItem -LiteralPath $extractDuckDir -Filter 'duckdb.dll' -Recurse -File | Select-Object -First 1
            $srcDuckLib = Get-ChildItem -LiteralPath $extractDuckDir -Filter 'duckdb.lib' -Recurse -File | Select-Object -First 1
            if (-not $srcDuckDll -or -not $srcDuckLib) {
                throw 'DuckDB 共享库压缩包中缺少 duckdb.dll 或 duckdb.lib'
            }
            New-Item -ItemType Directory -Path $duckDevDir -Force | Out-Null
            Copy-Item -LiteralPath $srcDuckDll.FullName -Destination $targetDuckDll -Force
            Copy-Item -LiteralPath $srcDuckLib.FullName -Destination $targetDuckLib -Force
            $srcDuckHeader = Get-ChildItem -LiteralPath $extractDuckDir -Filter 'duckdb.h' -Recurse -File | Select-Object -First 1
            if ($srcDuckHeader) {
                Copy-Item -LiteralPath $srcDuckHeader.FullName -Destination (Join-Path $duckDevDir 'duckdb.h') -Force
            }
            $stampValue = if ($expectedStamp) { $expectedStamp } else { "$DuckDBVersion $(Get-Sha256Hex $tarGzFile)" }
            [System.IO.File]::WriteAllText($targetDuckStamp, "$stampValue`n", [Text.UTF8Encoding]::new($false))
            Write-Host "[native_libs] SHA256 校验通过并已部署 DuckDB ($DuckDBVersion) 开发态共享库: lib\duckdb_dev\"
        }
    }
}

# 清理旧版散落在 app 根目录的重复 DLL，保持根目录整洁
foreach ($legacy in @('ghostty-vt.dll', 'zvec_c_api.dll')) {
    $legacyPath = Join-Path $appDir $legacy
    $libPath = Join-Path $libDir $legacy
    if ((Test-Path -LiteralPath $legacyPath) -and (Test-Path -LiteralPath $libPath)) {
        Remove-Item -LiteralPath $legacyPath -Force -ErrorAction SilentlyContinue
    }
}
