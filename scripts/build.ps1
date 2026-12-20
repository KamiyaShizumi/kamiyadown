[CmdletBinding()]
param(
    [switch]$SkipInstall,
    [switch]$SkipChecks,
    [string]$Destination = 'kamiyadown'
)
$ErrorActionPreference = 'Stop'
$projectRoot = [IO.Path]::GetFullPath((Split-Path $PSScriptRoot -Parent))
$distribution = Get-Content -LiteralPath (Join-Path $PSScriptRoot 'distribution-notices.json') -Raw -Encoding utf8 | ConvertFrom-Json
$outputPath = [IO.Path]::GetFullPath((Join-Path $projectRoot $Destination))
if (-not $outputPath.StartsWith($projectRoot + [IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase)) {
    throw '输出目录必须位于当前项目内。'
}
$goPath = Join-Path $projectRoot '.tools/go/bin/go.exe'
if (-not (Test-Path -LiteralPath $goPath)) {
    $goPath = (Get-Command go -ErrorAction Stop).Source
}
$stagingPath = Join-Path $projectRoot '.build'
New-Item -ItemType Directory -Force -Path $stagingPath | Out-Null
$stagedExe = Join-Path $stagingPath 'kamiyadown.exe'
$cacheBefore = $env:GOCACHE
$modulesBefore = $env:GOMODCACHE
$goWorkspaceBefore = $env:GOPATH
$cgoBefore = $env:CGO_ENABLED
try {
    $env:GOCACHE = Join-Path $projectRoot '.tools/go-cache'
    $env:GOMODCACHE = Join-Path $projectRoot '.tools/go-mod'
    $env:GOPATH = Join-Path $projectRoot '.tools/go-path'
    $env:CGO_ENABLED = '0'
    $goTarget = @(& $goPath env GOOS GOARCH)
    if ($goTarget[0] -eq 'windows') {
        if ($goTarget[1] -ne 'amd64') { throw '当前 Windows 图标资源支持 amd64 架构。' }
        & (Join-Path $PSScriptRoot 'build-windows-icon.ps1')
    }
    Push-Location (Join-Path $projectRoot 'source/client')
    try {
        if (-not $SkipInstall) {
            & npm.cmd ci --no-audit --no-fund --cache (Join-Path $projectRoot '.tools/npm-cache')
            if ($LASTEXITCODE -ne 0) { throw '前端依赖安装失败。' }
        }
        if (-not $SkipChecks) {
            & npm.cmd run typecheck
            if ($LASTEXITCODE -ne 0) { throw '前端类型检查失败。' }
        }
        & npm.cmd run build
        if ($LASTEXITCODE -ne 0) { throw '前端构建失败。' }
    } finally { Pop-Location }
    Push-Location (Join-Path $projectRoot 'source/server')
    try {
        if (-not $SkipChecks) {
            & $goPath vet ./...
            if ($LASTEXITCODE -ne 0) { throw 'Go 静态检查失败。' }
            & $goPath test ./... -timeout 120s
            if ($LASTEXITCODE -ne 0) { throw '后端测试失败。' }
        }
        & $goPath build -trimpath -ldflags '-s -w -H windowsgui' -o $stagedExe .
        if ($LASTEXITCODE -ne 0) { throw '后端构建失败。' }
    } finally { Pop-Location }

    $outputExe = Join-Path $outputPath 'kamiyadown.exe'
    $outputStatic = Join-Path $outputPath 'static'
    $ffmpeg = Join-Path $outputPath 'bin/ffmpeg.exe'
    $existingFFmpeg = Join-Path $projectRoot 'kamiyadown/bin/ffmpeg.exe'
    if (-not (Test-Path -LiteralPath $ffmpeg) -and -not (Test-Path -LiteralPath $existingFFmpeg)) {
        throw '请先将 ffmpeg.exe 放入 kamiyadown/bin 文件夹。'
    }
    if ((Test-Path -LiteralPath $outputExe) -or (Test-Path -LiteralPath $outputStatic)) {
        $backupPath = Join-Path $projectRoot ('.backups/kamiyadown-' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
        New-Item -ItemType Directory -Force -Path $backupPath | Out-Null
        if (Test-Path -LiteralPath $outputExe) { Copy-Item -LiteralPath $outputExe -Destination $backupPath }
        if (Test-Path -LiteralPath $outputStatic) { Copy-Item -LiteralPath $outputStatic -Destination (Join-Path $backupPath 'static') -Recurse }
        Write-Host "更新前的程序备份：$backupPath"
    }
    New-Item -ItemType Directory -Force -Path $outputStatic | Out-Null
    # Copy the executable before updating the UI; a running executable fails here
    # without leaving its existing static files changed.
    Copy-Item -LiteralPath $stagedExe -Destination $outputExe -Force
    $builtStatic = Join-Path $projectRoot 'source/server/static'
    $outputArt = Join-Path $outputStatic 'art'
    if (Test-Path -LiteralPath $outputArt) { Remove-Item -LiteralPath $outputArt -Recurse -Force }
    foreach ($entry in (Get-ChildItem -LiteralPath $builtStatic | Where-Object Name -ne 'index.html')) {
        Copy-Item -LiteralPath $entry.FullName -Destination $outputStatic -Recurse -Force
    }
    Copy-Item -LiteralPath (Join-Path $builtStatic 'index.html') -Destination (Join-Path $outputStatic 'index.html') -Force
    # Remove obsolete generated assets after the new entry page is in place.
    $outputAssets = Join-Path $outputStatic 'assets'
    if (Test-Path -LiteralPath $outputAssets) {
        foreach ($asset in (Get-ChildItem -LiteralPath $outputAssets -File)) {
            if (-not (Test-Path -LiteralPath (Join-Path $builtStatic ('assets/' + $asset.Name)))) {
                Remove-Item -LiteralPath $asset.FullName -Force
            }
        }
    }
    if (-not (Test-Path -LiteralPath $ffmpeg)) {
        New-Item -ItemType Directory -Force -Path (Split-Path $ffmpeg -Parent) | Out-Null
        Copy-Item -LiteralPath $existingFFmpeg -Destination $ffmpeg
    }
    foreach ($notice in $distribution.files.PSObject.Properties) {
        Copy-Item -LiteralPath (Join-Path $projectRoot $notice.Value) -Destination (Join-Path $outputPath $notice.Name) -Force
    }
    Copy-Item -LiteralPath (Join-Path $projectRoot 'MODIFICATIONS.md') -Destination (Join-Path $outputPath 'MODIFICATIONS.md') -Force
    if (Test-Path -LiteralPath (Join-Path $projectRoot 'doc/AUDIT_REPORT.md')) {
        Copy-Item -LiteralPath (Join-Path $projectRoot 'doc/AUDIT_REPORT.md') -Destination (Join-Path $outputPath 'AUDIT_REPORT.md') -Force
    }
    if (Test-Path -LiteralPath (Join-Path $projectRoot 'doc/FRONTEND_DESIGN.md')) {
        Copy-Item -LiteralPath (Join-Path $projectRoot 'doc/FRONTEND_DESIGN.md') -Destination (Join-Path $outputPath 'FRONTEND_DESIGN.md') -Force
    }
    if (Test-Path -LiteralPath (Join-Path $projectRoot 'doc/MOTION_DESIGN.md')) {
        Copy-Item -LiteralPath (Join-Path $projectRoot 'doc/MOTION_DESIGN.md') -Destination (Join-Path $outputPath 'MOTION_DESIGN.md') -Force
    }
    Write-Host "构建完成：$outputExe"
    Write-Host '现有 data.db 和 download 文件夹已保留。'
} finally {
    $env:GOCACHE = $cacheBefore
    $env:GOMODCACHE = $modulesBefore
    $env:GOPATH = $goWorkspaceBefore
    $env:CGO_ENABLED = $cgoBefore
}
