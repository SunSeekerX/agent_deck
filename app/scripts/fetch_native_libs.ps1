param(
    [string]$ZvecVersion = 'v0.8.0',
    [switch]$Force
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)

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
    $actualSha = (Get-FileHash -LiteralPath $zipFile -Algorithm SHA256).Hash.ToLowerInvariant()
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

# 清理旧版散落在 app 根目录的重复 DLL，保持根目录整洁
foreach ($legacy in @('ghostty-vt.dll', 'zvec_c_api.dll')) {
    $legacyPath = Join-Path $appDir $legacy
    $libPath = Join-Path $libDir $legacy
    if ((Test-Path -LiteralPath $legacyPath) -and (Test-Path -LiteralPath $libPath)) {
        Remove-Item -LiteralPath $legacyPath -Force -ErrorAction SilentlyContinue
    }
}
