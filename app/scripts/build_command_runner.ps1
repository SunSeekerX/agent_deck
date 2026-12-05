$ErrorActionPreference='Stop'
$appDir=Split-Path -Parent $PSScriptRoot
$output=Join-Path $appDir 'lib\command_runner.exe'
[IO.Directory]::CreateDirectory((Split-Path -Parent $output))|Out-Null
$previousCGO=$env:CGO_ENABLED
Push-Location $appDir
try {
    $env:CGO_ENABLED='0'
    & go.exe build -buildvcs=false -trimpath -ldflags '-s -w -H=windows' -o $output ./cmd/command_runner
    if($LASTEXITCODE -ne 0){throw 'Command runner build failed'}
    Write-Host ('[command_runner] Windows console worker: '+$output)
} finally {
    $env:CGO_ENABLED=$previousCGO
    Pop-Location
}
