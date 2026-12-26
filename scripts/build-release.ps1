[CmdletBinding()]
param(
    [switch]$SkipChecks,
    [string]$Version = '',
    [string]$FFmpegPath = '',
    [string]$FFmpegNoticesDir = ''
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'lib/distribution.ps1')
$root = [IO.Path]::GetFullPath((Split-Path $PSScriptRoot -Parent))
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
if ($Version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+$') { throw 'Version must be major.minor.patch' }
if ($FFmpegPath -or $FFmpegNoticesDir) {
    throw 'Public build currently uses user-supplied FFmpeg only; binary bundling is disabled until its exact corresponding source and licenses are approved.'
}
$versionTag = "v$Version"
$releasesRoot = Join-Path $root 'releases'
$releaseDir = Join-Path $releasesRoot $versionTag
$buildDir = Join-Path (Join-Path $root '.build') ('release-' + [guid]::NewGuid().ToString('N'))
if (Test-Path -LiteralPath $releaseDir) { throw 'Release destination already exists; choose a new version or independent checkout.' }
New-Item -ItemType Directory -Force -Path $releasesRoot, $releaseDir, $buildDir | Out-Null

$savedEnv = @{}
foreach ($key in @('GOCACHE','GOMODCACHE','GOPATH','CGO_ENABLED','GOOS','GOARCH')) { $savedEnv[$key] = [Environment]::GetEnvironmentVariable($key, 'Process') }
try {
$env:GOCACHE = Join-Path $root '.tools/go-cache'
$env:GOMODCACHE = Join-Path $root '.tools/go-mod'
$env:GOPATH = Join-Path $root '.tools/go-path'
$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'; $env:GOARCH = 'amd64'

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
    & $go build -mod=readonly -trimpath -ldflags '-s -w -H windowsgui' -o (Join-Path $buildDir 'kamiyadown.exe') .
    if ($LASTEXITCODE -ne 0) { throw 'Windows 主程序编译失败' }

    $env:GOOS = 'darwin'; $env:GOARCH = 'arm64'
    & $go build -mod=readonly -trimpath -ldflags '-s -w' -o (Join-Path $buildDir 'kamiyadown-darwin-arm64') .
    if ($LASTEXITCODE -ne 0) { throw 'macOS arm64 编译失败' }

    $env:GOOS = 'darwin'; $env:GOARCH = 'amd64'
    & $go build -mod=readonly -trimpath -ldflags '-s -w' -o (Join-Path $buildDir 'kamiyadown-darwin-amd64') .
    if ($LASTEXITCODE -ne 0) { throw 'macOS amd64 编译失败' }
    foreach ($target in @(
        @{ os = 'windows'; arch = 'amd64'; name = 'kdown-windows-amd64.exe' },
        @{ os = 'darwin'; arch = 'arm64'; name = 'kdown-darwin-arm64' },
        @{ os = 'linux'; arch = 'amd64'; name = 'kdown-linux-amd64' }
    )) {
        $env:GOOS = $target.os; $env:GOARCH = $target.arch
        & $go build -mod=readonly -trimpath -ldflags '-s -w' -o (Join-Path $buildDir $target.name) ./cmd/kdown
        if ($LASTEXITCODE -ne 0) { throw "kdown build failed: $($target.name)" }
    }

} finally { Pop-Location }

$verifyArgs = @('--go', $go)
foreach ($rel in @('kamiyadown.exe','kamiyadown-darwin-arm64','kamiyadown-darwin-amd64','kdown-windows-amd64.exe','kdown-darwin-arm64','kdown-linux-amd64')) {
    $verifyArgs += @('--binary', (Join-Path $buildDir $rel))
}
& python (Join-Path $PSScriptRoot 'verify-third-party.py') @verifyArgs
if ($LASTEXITCODE -ne 0) { throw 'Actual compiled dependency/notice verification failed.' }

# Download pinned packaging-tool sources too, so the corresponding-source
# companion can include all recorded source modules without mutable lookups.
Push-Location (Join-Path $root 'source/installer/dmgbuild')
try {
    & $go mod download
    if ($LASTEXITCODE -ne 0) { throw 'Build-tool source cache incomplete.' }
} finally { Pop-Location }
$sourceOffer = Join-Path $releaseDir "kamiyadown-$versionTag-corresponding-source.zip"
& python (Join-Path $PSScriptRoot 'prepare-source-offer.py') --tree HEAD --go-cache $env:GOMODCACHE --npm-cache (Join-Path $root '.tools/npm-cache') --out $sourceOffer
if ($LASTEXITCODE -ne 0) { throw 'Corresponding source generation failed; do not distribute binaries.' }
$sourceOfferHash = (Get-FileHash -LiteralPath $sourceOffer -Algorithm SHA256).Hash.ToLowerInvariant()
$sourceNote = Join-Path $buildDir 'SOURCE-OFFER.txt'
@(
    "Corresponding source: $(Split-Path -Leaf $sourceOffer)",
    "SHA256: $sourceOfferHash",
    "Download the companion source archive from the same release page at no charge.",
    "Desktop and LAN server packages also include the source archive at /corresponding-source.zip."
) | Set-Content -LiteralPath $sourceNote -Encoding utf8

Write-Host '=== 3. Assemble isolated Windows portable payload ==='
$payloadStage = Join-Path $buildDir 'win-payload'
$winInstDir = Join-Path $buildDir 'windows-installer'
$winInstSrc = Join-Path $root 'source/installer/windows'
New-Item -ItemType Directory -Path $payloadStage, $winInstDir | Out-Null
Copy-Item -LiteralPath (Join-Path $buildDir 'kamiyadown.exe') -Destination $payloadStage
Copy-Item -LiteralPath (Join-Path $buildDir 'kdown-windows-amd64.exe') -Destination (Join-Path $payloadStage 'kdown.exe')
Copy-Item -LiteralPath (Join-Path $root 'source/server/static') -Destination (Join-Path $payloadStage 'static') -Recurse
Copy-DistributionNotices -Root $root -Destination $payloadStage
Copy-Item -LiteralPath $sourceOffer -Destination (Join-Path $payloadStage 'static/corresponding-source.zip')
Copy-Item -LiteralPath $sourceNote -Destination $payloadStage
Copy-Item -LiteralPath $sourceNote -Destination (Join-Path $payloadStage 'static/SOURCE-OFFER.txt')
foreach ($doc in @('MODIFICATIONS.md', 'docs/CLI.md', 'docs/HOST_SERVICE.md', 'docs/development/AUDIT_REPORT.md', 'docs/design/FRONTEND_DESIGN.md', 'docs/design/MOTION_DESIGN.md')) {
    Copy-Item -LiteralPath (Join-Path $root $doc) -Destination $payloadStage
}
Get-ChildItem -LiteralPath $winInstSrc -File | Where-Object { $_.Extension -eq '.go' -or $_.Name -in @('go.mod','go.sum') } | Copy-Item -Destination $winInstDir
Copy-Item -LiteralPath (Join-Path $root 'docs/INSTALLATION.md') -Destination (Join-Path $payloadStage 'README.md')
$payloadZip = Join-Path $winInstDir 'payload.zip'
Compress-Archive -Path "$payloadStage\*" -DestinationPath $payloadZip -CompressionLevel Optimal

$portableZipOut = Join-Path $releaseDir "kamiyadown-$versionTag-portable-win-x64.zip"
Copy-Item $payloadZip $portableZipOut -Force
Copy-Item (Join-Path $root 'source/server/app_windows_amd64.syso') (Join-Path $winInstDir 'app_windows_amd64.syso') -Force

$winSetupOut = Join-Path $releaseDir "kamiyadown-$versionTag-setup-win-x64.exe"
Push-Location $winInstDir
try {
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
    & $go mod download
    if ($LASTEXITCODE -ne 0) { throw 'Windows Setup 依赖拉取失败' }
    & $go test ./... -timeout 60s
    if ($LASTEXITCODE -ne 0) { throw 'Windows Setup 测试失败' }
    & $go build -mod=readonly -trimpath -ldflags '-s -w -H windowsgui' -o $winSetupOut .
    if ($LASTEXITCODE -ne 0) { throw 'Windows Setup 编译失败' }
} finally { Pop-Location }
& python (Join-Path $PSScriptRoot 'verify-third-party.py') --go $go --binary $winSetupOut
if ($LASTEXITCODE -ne 0) { throw 'Windows Setup dependency/notice verification failed.' }

Write-Host '=== 5. 打包 macOS Setup (.dmg) ==='
$macStage = Join-Path $buildDir 'macos-dmg-stage'
& python (Join-Path $PSScriptRoot 'build-macos-assets.py') `
    --arm64 (Join-Path $buildDir 'kamiyadown-darwin-arm64') `
    --amd64 (Join-Path $buildDir 'kamiyadown-darwin-amd64') `
    --stage $macStage `
    --source-offer $sourceOffer `
    --version $Version
if ($LASTEXITCODE -ne 0) { throw 'macOS 资源组装失败' }

# Windows cannot supply reliable POSIX execute bits to go-dmg-writer.
# Preserve an intermediate stage archive; complete the actual DMG on a POSIX host.
$macStageZip = Join-Path $buildDir "macos-stage-$versionTag.zip"
Compress-Archive -Path "$macStage\*" -DestinationPath $macStageZip -CompressionLevel Optimal
Write-Host "macOS intermediate stage (NOT a release artifact): $macStageZip"
Write-Host 'Finalize on macOS/Linux with scripts/finalize-macos-dmg.py and verify signing/notarization.'

Write-Host '=== 6. 生成版本校验文件与清单 ==='
$artifacts = @(
    @{ path = $winSetupOut; platform = 'windows-x64'; type = 'setup' },
    @{ path = $portableZipOut; platform = 'windows-x64'; type = 'portable' },
    @{ path = $sourceOffer; platform = 'all'; type = 'corresponding-source' }
)
foreach ($target in @(
    @{ platform = 'windows-amd64'; name = 'kdown-windows-amd64.exe'; script = 'install-kdown.ps1' },
    @{ platform = 'darwin-arm64'; name = 'kdown-darwin-arm64'; script = 'install-kdown.sh' },
    @{ platform = 'linux-amd64'; name = 'kdown-linux-amd64'; script = 'install-kdown.sh' }
)) {
    $cliStage = Join-Path $buildDir ('cli-' + $target.platform)
    New-Item -ItemType Directory -Path $cliStage | Out-Null
    Copy-DistributionNotices -Root $root -Destination $cliStage
    Copy-Item -LiteralPath $sourceNote -Destination $cliStage
    Copy-Item -LiteralPath (Join-Path $buildDir $target.name) -Destination $cliStage
    $cliScripts = Join-Path $cliStage 'scripts'
    New-Item -ItemType Directory -Path $cliScripts | Out-Null
    Copy-Item -LiteralPath (Join-Path $root ('scripts/' + $target.script)) -Destination $cliScripts
    Copy-Item -LiteralPath (Join-Path $root 'docs/CLI.md') -Destination $cliStage
    $cliOut = Join-Path $releaseDir ("kamiyadown-$versionTag-cli-" + $target.platform + ".zip")
    Compress-Archive -Path "$cliStage\*" -DestinationPath $cliOut -CompressionLevel Optimal
    $artifacts += @{ path = $cliOut; platform = $target.platform; type = 'cli' }
}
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
    license = 'AGPL-3.0-only'
    macos_finalization_required = $true
    ffmpeg = 'external-user-provided'
    corresponding_source_sha256 = $sourceOfferHash
    author = 'KamiyaShizumi'
    version = $Version
    tag = $versionTag
    built_at = (Get-Date).ToUniversalTime().ToString('o')
    artifacts = $manifestItems
} | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $releaseDir 'RELEASE-MANIFEST.json') -Encoding utf8
Write-Host 'LATEST.txt unchanged until POSIX DMG finalization and release acceptance.'
Get-ChildItem $releaseDir | Select-Object Name, Length | Format-Table -AutoSize
} finally {
    foreach ($key in $savedEnv.Keys) { [Environment]::SetEnvironmentVariable($key, $savedEnv[$key], 'Process') }
}
