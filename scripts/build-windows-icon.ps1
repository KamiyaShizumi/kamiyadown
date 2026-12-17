[CmdletBinding()]
param()
$ErrorActionPreference = 'Stop'
$projectRoot = Split-Path $PSScriptRoot -Parent
$icon = Join-Path $projectRoot 'source/client/public/favicon.ico'
$source = Join-Path $projectRoot 'source/server/app_windows.rc'
$object = Join-Path $projectRoot 'source/server/app_windows_amd64.syso'
$manifestPath = Join-Path $projectRoot 'source/branding/windows-resource.json'
$iconHash = (Get-FileHash -LiteralPath $icon).Hash.ToLowerInvariant()
$sourceHash = (Get-FileHash -LiteralPath $source).Hash.ToLowerInvariant()
if ((Test-Path -LiteralPath $object) -and (Test-Path -LiteralPath $manifestPath)) {
    $manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
    if ($manifest.icon_sha256 -eq $iconHash -and $manifest.source_sha256 -eq $sourceHash -and $manifest.object_sha256 -eq (Get-FileHash -LiteralPath $object).Hash.ToLowerInvariant()) {
        Write-Host 'Windows 图标资源已校验。'
        return
    }
}
$compiler = Join-Path $projectRoot '.tools/compiler/llvm-mingw-20261020-ucrt-x86_64/bin/x86_64-w64-mingw32-windres.exe'
if (-not (Test-Path -LiteralPath $compiler)) {
    $compiler = (Get-Command x86_64-w64-mingw32-windres -ErrorAction SilentlyContinue).Source
}
if (-not $compiler) { throw '请安装 LLVM MinGW 的 x86_64-w64-mingw32-windres，或恢复与 ICO 一致的 Windows 图标资源。' }
Push-Location (Join-Path $projectRoot 'source/server')
try {
    & $compiler --target=pe-x86-64 --input=app_windows.rc --output=app_windows_amd64.syso --output-format=coff
    if ($LASTEXITCODE -ne 0) { throw 'Windows 图标资源编译失败。' }
} finally { Pop-Location }
[ordered]@{ icon_sha256=$iconHash; source_sha256=$sourceHash; object_sha256=(Get-FileHash -LiteralPath $object).Hash.ToLowerInvariant(); architecture='windows/amd64' } | ConvertTo-Json | Set-Content -LiteralPath $manifestPath -Encoding utf8
Write-Host 'Windows 图标资源已生成。'
