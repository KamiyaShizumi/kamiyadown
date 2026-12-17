[CmdletBinding()]
param([int]$Port = 18098, [string]$Release = 'kamiyadown')
$ErrorActionPreference = 'Stop'
$projectRoot = [IO.Path]::GetFullPath((Split-Path $PSScriptRoot -Parent))
$releasePath = [IO.Path]::GetFullPath((Join-Path $projectRoot $Release))
$runtimePath = Join-Path $projectRoot '.validation/ui-runtime'
$runtimeExe = Join-Path $runtimePath 'kamiyadown.exe'
New-Item -ItemType Directory -Force -Path $runtimePath | Out-Null
Copy-Item -LiteralPath (Join-Path $releasePath 'kamiyadown.exe') -Destination $runtimeExe -Force
Copy-Item -LiteralPath (Join-Path $releasePath 'static') -Destination $runtimePath -Recurse -Force
New-Item -ItemType Directory -Force -Path (Join-Path $runtimePath 'bin') | Out-Null
Copy-Item -LiteralPath (Join-Path $releasePath 'bin/ffmpeg.exe') -Destination (Join-Path $runtimePath 'bin/ffmpeg.exe') -Force
$expectedEntryHash = (Get-FileHash -LiteralPath (Join-Path $releasePath 'static/index.html') -Algorithm SHA256).Hash
if ((Get-FileHash -LiteralPath (Join-Path $runtimePath 'static/index.html') -Algorithm SHA256).Hash -ne $expectedEntryHash) { throw '测试副本的资源与发行包不一致。' }
$oldTestUrl = $env:KAMIYADOWN_TEST_URL
$oldJsonOutput = $env:PLAYWRIGHT_JSON_OUTPUT_NAME
$testProcess = $null
try {
    $env:KAMIYADOWN_TEST_URL = "http://127.0.0.1:$Port"
    $env:PLAYWRIGHT_JSON_OUTPUT_NAME = Join-Path $projectRoot '.validation/ui-tests.json'
    $testProcess = Start-Process -FilePath $runtimeExe -ArgumentList '--headless','--background','--port',([string]$Port) -WorkingDirectory $projectRoot -WindowStyle Hidden -PassThru
    $ready = $false
    for ($attempt = 0; $attempt -lt 30; $attempt++) {
        if ($testProcess.HasExited) { throw '测试服务未启动，请确认测试端口未被占用。' }
        try {
            $response = Invoke-WebRequest -Uri "$env:KAMIYADOWN_TEST_URL/" -TimeoutSec 2 -UseBasicParsing
            if ($response.StatusCode -eq 200) { $ready = $true; break }
        } catch { Start-Sleep -Milliseconds 250 }
    }
    if (-not $ready) { throw '测试服务启动超时。' }
    Push-Location (Join-Path $projectRoot 'source/client')
    try {
        & npm.cmd test -- --reporter=list,json
        if ($LASTEXITCODE -ne 0) { throw '界面测试失败，请查看 .validation/playwright。' }
        [ordered]@{ checked_at=(Get-Date -Format o); release=$releasePath; entry_sha256=$expectedEntryHash.ToLowerInvariant(); passed=$true } | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $projectRoot '.validation/ui-test-release.json') -Encoding utf8
    } finally { Pop-Location }
} finally {
    if ($null -ne $testProcess -and -not $testProcess.HasExited) { Stop-Process -Id $testProcess.Id }
    $env:KAMIYADOWN_TEST_URL = $oldTestUrl
    $env:PLAYWRIGHT_JSON_OUTPUT_NAME = $oldJsonOutput
}
