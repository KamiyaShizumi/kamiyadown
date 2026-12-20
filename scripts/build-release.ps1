[CmdletBinding()]
param(
    [switch]$SkipChecks,
    [string]$Version = ''
)
$ErrorActionPreference = 'Stop'
$root = [IO.Path]::GetFullPath((Split-Path $PSScriptRoot -Parent))
$distribution = Get-Content -LiteralPath (Join-Path $PSScriptRoot 'distribution-notices.json') -Raw -Encoding utf8 | ConvertFrom-Json
$go = Join-Path $root '.tools/go/bin/go.exe'
if (-not (Test-Path $go)) { $go = (Get-Command go -ErrorAction Stop).Source }

if (-not $Version) {
    $mainGo = Get-Content (Join-Path $root 'source/server/main.go') -Raw -Encoding utf8
    if ($mainGo -match 'VERSION\s*=\s*"v?([0-9]+\.[0-9]+\.[0-9]+)"') {
        $Version = $Matches[1]
    } else {
        throw '无法从 source/server/main.go 解析版本号'
    }
}
$versionTag = "v$Version"
$releasesRoot = Join-Path $root 'releases'
$releaseDir = Join-Path $releasesRoot $versionTag
$buildDir = Join-Path $root '.build'
New-Item -ItemType Directory -Force -Path $releasesRoot, $releaseDir, $buildDir | Out-Null

$env:GOCACHE = Join-Path $root '.tools/go-cache'
$env:GOMODCACHE = Join-Path $root '.tools/go-mod'
$env:GOPATH = Join-Path $root '.tools/go-path'
$env:CGO_ENABLED = '0'

Write-Host "=== 1. 前端检查与生产构建 ($versionTag) ==="
Push-Location (Join-Path $root 'source/client')
try {
    if (-not $SkipChecks) {
        & npm.cmd run typecheck
        if ($LASTEXITCODE -ne 0) { throw '前端类型检查失败' }
    }
    & npm.cmd run build
    if ($LASTEXITCODE -ne 0) { throw '前端构建失败' }
} finally { Pop-Location }

Write-Host '=== 2. 后端检查与多平台编译 ==='
& (Join-Path $PSScriptRoot 'build-windows-icon.ps1')
Push-Location (Join-Path $root 'source/server')
try {
    if (-not $SkipChecks) {
        & $go vet ./...
        if ($LASTEXITCODE -ne 0) { throw 'go vet 失败' }
        & $go test ./... -timeout 120s
        if ($LASTEXITCODE -ne 0) { throw '后端测试失败' }
    }
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
    & $go build -trimpath -ldflags '-s -w -H windowsgui' -o (Join-Path $buildDir 'kamiyadown.exe') .
    if ($LASTEXITCODE -ne 0) { throw 'Windows 主程序编译失败' }

    $env:GOOS = 'darwin'; $env:GOARCH = 'arm64'
    & $go build -trimpath -ldflags '-s -w' -o (Join-Path $buildDir 'kamiyadown-darwin-arm64') .
    if ($LASTEXITCODE -ne 0) { throw 'macOS arm64 编译失败' }

    $env:GOOS = 'darwin'; $env:GOARCH = 'amd64'
    & $go build -trimpath -ldflags '-s -w' -o (Join-Path $buildDir 'kamiyadown-darwin-amd64') .
    if ($LASTEXITCODE -ne 0) { throw 'macOS amd64 编译失败' }
} finally { Pop-Location }

Write-Host '=== 3. 更新 kamiyadown/ 发行目录 ==='
Get-Process -Name kamiyadown, bilidown -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Milliseconds 300
$distDir = Join-Path $root 'kamiyadown'
New-Item -ItemType Directory -Force -Path $distDir | Out-Null
Copy-Item (Join-Path $buildDir 'kamiyadown.exe') (Join-Path $distDir 'kamiyadown.exe') -Force
$builtStatic = Join-Path $root 'source/server/static'
$distStatic = Join-Path $distDir 'static'
New-Item -ItemType Directory -Force -Path $distStatic | Out-Null
$distArt = Join-Path $distStatic 'art'
if (Test-Path $distArt) { Remove-Item $distArt -Recurse -Force }
Copy-Item "$builtStatic\*" $distStatic -Recurse -Force
Get-ChildItem (Join-Path $distStatic 'assets') -File | Where-Object { -not (Test-Path (Join-Path $builtStatic ("assets/" + $_.Name))) } | Remove-Item -Force
foreach ($notice in $distribution.files.PSObject.Properties) {
    Copy-Item -LiteralPath (Join-Path $root $notice.Value) -Destination (Join-Path $distDir $notice.Name) -Force
}
foreach ($doc in @('MODIFICATIONS.md', 'README.md', 'doc/AUDIT_REPORT.md', 'doc/FRONTEND_DESIGN.md', 'doc/MOTION_DESIGN.md')) {
    $src = Join-Path $root $doc
    if (Test-Path $src) { Copy-Item $src (Join-Path $distDir (Split-Path $src -Leaf)) -Force }
}

Write-Host '=== 4. 打包 Windows Portable (.zip) 与 Setup (.exe) ==='
$winInstDir = Join-Path $root 'source/installer/windows'
$payloadStage = Join-Path $buildDir 'win-payload'
if (Test-Path $payloadStage) { Remove-Item $payloadStage -Recurse -Force }
New-Item -ItemType Directory -Force -Path $payloadStage | Out-Null
Copy-Item (Join-Path $distDir 'kamiyadown.exe') $payloadStage
Copy-Item (Join-Path $distDir 'static') (Join-Path $payloadStage 'static') -Recurse
Copy-Item (Join-Path $distDir 'bin') (Join-Path $payloadStage 'bin') -Recurse
foreach ($notice in $distribution.files.PSObject.Properties) {
    Copy-Item -LiteralPath (Join-Path $distDir $notice.Name) -Destination (Join-Path $payloadStage $notice.Name) -Force
}
foreach ($doc in @('MODIFICATIONS.md', 'README.md', 'AUDIT_REPORT.md', 'FRONTEND_DESIGN.md', 'MOTION_DESIGN.md')) {
    $src = Join-Path $distDir $doc
    if (Test-Path $src) { Copy-Item $src $payloadStage }
}
$payloadZip = Join-Path $winInstDir 'payload.zip'
if (Test-Path $payloadZip) { Remove-Item $payloadZip -Force }
Compress-Archive -Path "$payloadStage\*" -DestinationPath $payloadZip -CompressionLevel Optimal

$portableZipOut = Join-Path $releaseDir "kamiyadown-$versionTag-portable-win-x64.zip"
Copy-Item $payloadZip $portableZipOut -Force
Copy-Item (Join-Path $root 'source/server/app_windows_amd64.syso') (Join-Path $winInstDir 'app_windows_amd64.syso') -Force

$winSetupOut = Join-Path $releaseDir "kamiyadown-$versionTag-setup-win-x64.exe"
Push-Location $winInstDir
try {
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
    & $go mod tidy
    if ($LASTEXITCODE -ne 0) { throw 'Windows Setup 依赖整理失败' }
    & $go test ./... -timeout 60s
    if ($LASTEXITCODE -ne 0) { throw 'Windows Setup 测试失败' }
    & $go build -trimpath -ldflags '-s -w -H windowsgui' -o $winSetupOut .
    if ($LASTEXITCODE -ne 0) { throw 'Windows Setup 编译失败' }
} finally { Pop-Location }

Write-Host '=== 5. 打包 macOS Setup (.dmg) ==='
$macStage = Join-Path $buildDir 'macos-dmg-stage'
& python (Join-Path $PSScriptRoot 'build-macos-assets.py') `
    --arm64 (Join-Path $buildDir 'kamiyadown-darwin-arm64') `
    --amd64 (Join-Path $buildDir 'kamiyadown-darwin-amd64') `
    --stage $macStage `
    --version $Version
if ($LASTEXITCODE -ne 0) { throw 'macOS 资源组装失败' }

$dmgOut = Join-Path $releaseDir "kamiyadown-$versionTag-setup-macos-universal.dmg"
if (Test-Path $dmgOut) { Remove-Item $dmgOut -Force }
Push-Location (Join-Path $root 'source/installer/dmgbuild')
try {
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
    & $go mod tidy
    if ($LASTEXITCODE -ne 0) { throw 'dmgbuild 依赖拉取失败' }
    & $go run . -src $macStage -out $dmgOut -vol "kamiyadown $versionTag"
    if ($LASTEXITCODE -ne 0) { throw 'macOS DMG 生成失败' }
} finally { Pop-Location }

Write-Host '=== 6. 生成版本校验文件与清单 ==='
$artifacts = @(
    @{ path = $winSetupOut; platform = 'windows-x64'; type = 'setup' },
    @{ path = $dmgOut; platform = 'macos-universal'; type = 'setup' },
    @{ path = $portableZipOut; platform = 'windows-x64'; type = 'portable' }
)
$sums = @()
$manifestItems = @()
foreach ($a in $artifacts) {
    $h = (Get-FileHash -LiteralPath $a.path -Algorithm SHA256).Hash.ToLowerInvariant()
    $leaf = Split-Path $a.path -Leaf
    $len = (Get-Item -LiteralPath $a.path).Length
    $sums += "$h  $leaf"
    $manifestItems += [ordered]@{
        name = $leaf
        platform = $a.platform
        type = $a.type
        size = $len
        sha256 = $h
    }
}
$sums | Set-Content -LiteralPath (Join-Path $releaseDir 'SHA256SUMS.txt') -Encoding utf8
[ordered]@{
    name = 'kamiyadown'
    author = 'KamiyaShizumi'
    license = $distribution.license
    version = $Version
    tag = $versionTag
    built_at = (Get-Date).ToUniversalTime().ToString('o')
    artifacts = $manifestItems
} | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $releaseDir 'RELEASE-MANIFEST.json') -Encoding utf8
Set-Content -LiteralPath (Join-Path $releasesRoot 'LATEST.txt') -Value $versionTag -Encoding utf8
Get-ChildItem $releaseDir | Select-Object Name, Length | Format-Table -AutoSize
