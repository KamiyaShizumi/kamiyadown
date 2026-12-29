[CmdletBinding()]
param(
    [switch]$SkipChecks,
    [string]$Version = '',
    [string]$OutDir = '',
    [string]$GoBin = '',
    [string]$GoModCache = '',
    [string]$NpmCache = '',
    [string]$FFmpegPath = '',
    [string]$FFmpegNoticesDir = ''
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'lib/distribution.ps1')
$root = [IO.Path]::GetFullPath((Split-Path $PSScriptRoot -Parent))
$safeDir = "safe.directory=$($root.Replace('\', '/'))"

$go = $GoBin
if (-not $go) { $go = Join-Path $root '.tools/go/bin/go.exe' }
if (-not (Test-Path -LiteralPath $go)) { $go = (Get-Command go -ErrorAction Stop).Source }

if (-not $Version) {
    $verFile = Join-Path $root 'source/server/common/version.go'
    if (Test-Path -LiteralPath $verFile) {
        $verGo = Get-Content -LiteralPath $verFile -Raw -Encoding utf8
        if ($verGo -match 'Version\s*=\s*"v?([0-9]+\.[0-9]+\.[0-9]+)"') {
            $Version = $Matches[1]
        }
    }
    if (-not $Version) {
        $mainGo = Get-Content -LiteralPath (Join-Path $root 'source/server/main.go') -Raw -Encoding utf8
        if ($mainGo -match 'VERSION\s*=\s*"v?([0-9]+\.[0-9]+\.[0-9]+)"') {
            $Version = $Matches[1]
        } else {
            throw 'Cannot parse version from source/server/common/version.go or main.go'
        }
    }
}
if ($Version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+$') { throw 'Version must be major.minor.patch' }
if ($FFmpegPath -or $FFmpegNoticesDir) {
    throw 'Public build uses external user-supplied FFmpeg only; binary bundling is disabled.'
}

& (Join-Path $PSScriptRoot 'build-windows-icon.ps1')
$versionTag = "v$Version"
if ($OutDir) {
    $releaseDir = [IO.Path]::GetFullPath($OutDir)
    $releaseParent = Split-Path $releaseDir -Parent
    New-Item -ItemType Directory -Force -Path $releaseParent | Out-Null
} else {
    $releasesRoot = Join-Path $root 'releases'
    $releaseDir = Join-Path $releasesRoot $versionTag
    New-Item -ItemType Directory -Force -Path $releasesRoot | Out-Null
}
if (Test-Path -LiteralPath $releaseDir) {
    throw "Release destination already exists: $releaseDir"
}
$buildDir = Join-Path ([IO.Path]::GetTempPath()) ('kamiyadown-build-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $releaseDir, $buildDir | Out-Null

$effectiveGoModCache = $GoModCache
if (-not $effectiveGoModCache) { $effectiveGoModCache = Join-Path $root '.tools/go-mod' }
$effectiveNpmCache = $NpmCache
if (-not $effectiveNpmCache) { $effectiveNpmCache = Join-Path $root '.tools/npm-cache' }

$savedEnv = @{}
foreach ($key in @('GOCACHE','GOMODCACHE','GOPATH','CGO_ENABLED','GOOS','GOARCH')) {
    $savedEnv[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
}
try {
    $env:GOCACHE = Join-Path $buildDir 'go-cache'
    $env:GOMODCACHE = $effectiveGoModCache
    $env:GOPATH = Join-Path $buildDir 'go-path'
    $env:CGO_ENABLED = '0'

    Write-Host "=== 1. Frontend check & production build ($versionTag) ==="
    Push-Location (Join-Path $root 'source/client')
    try {
        if (-not $SkipChecks) {
            & npm.cmd run typecheck
            if ($LASTEXITCODE -ne 0) { throw 'Frontend typecheck failed' }
        }
        & npm.cmd run build
        if ($LASTEXITCODE -ne 0) { throw 'Frontend build failed' }
    } finally { Pop-Location }

    Write-Host '=== 2. Backend check & unified cross-platform build ==='
    Push-Location (Join-Path $root 'source/server')
    try {
        if (-not $SkipChecks) {
            & $go vet ./...
            if ($LASTEXITCODE -ne 0) { throw 'go vet failed' }
            & $go test -count=1 ./... -timeout 120s
            if ($LASTEXITCODE -ne 0) { throw 'Backend tests failed' }
        }
        $targets = @(
            @{ os = 'windows'; arch = 'amd64'; pkg = '.';          name = 'kamiyadown.exe';           ldflags = '-s -w -H windowsgui' },
            @{ os = 'windows'; arch = 'amd64'; pkg = './cmd/kdown'; name = 'kdown.exe';               ldflags = '-s -w' },
            @{ os = 'linux';   arch = 'amd64'; pkg = '.';          name = 'kamiyadown-linux-amd64';   ldflags = '-s -w' },
            @{ os = 'linux';   arch = 'amd64'; pkg = './cmd/kdown'; name = 'kdown-linux-amd64';       ldflags = '-s -w' },
            @{ os = 'darwin';  arch = 'arm64'; pkg = '.';          name = 'kamiyadown-darwin-arm64';  ldflags = '-s -w' },
            @{ os = 'darwin';  arch = 'arm64'; pkg = './cmd/kdown'; name = 'kdown-darwin-arm64';      ldflags = '-s -w' }
        )
        foreach ($t in $targets) {
            $env:GOOS = $t.os
            $env:GOARCH = $t.arch
            & $go build -buildvcs=false -mod=readonly -trimpath -ldflags $t.ldflags -o (Join-Path $buildDir $t.name) $t.pkg
            if ($LASTEXITCODE -ne 0) { throw "Build failed: $($t.name)" }
            if ($t.os -eq 'windows') {
                & (Join-Path $PSScriptRoot 'assert-windows-version.ps1') -Path (Join-Path $buildDir $t.name) -Version $Version -OriginalFilename $t.name
            }
        }
    } finally { Pop-Location }

    $verifyArgs = @('--go', $go)
    foreach ($rel in @('kamiyadown.exe','kdown.exe','kamiyadown-linux-amd64','kdown-linux-amd64','kamiyadown-darwin-arm64','kdown-darwin-arm64')) {
        $verifyArgs += @('--binary', (Join-Path $buildDir $rel))
    }
    & python (Join-Path $PSScriptRoot 'verify-third-party.py') @verifyArgs
    if ($LASTEXITCODE -ne 0) { throw 'Third-party dependency/notice verification failed.' }

    Write-Host '=== 3. External corresponding-source archive ==='
    $sourceOffer = Join-Path $releaseDir "kamiyadown-$versionTag-corresponding-source.zip"
    & python (Join-Path $PSScriptRoot 'prepare-source-offer.py') --tree HEAD --go-cache $effectiveGoModCache --npm-cache $effectiveNpmCache --out $sourceOffer
    if ($LASTEXITCODE -ne 0) { throw 'Corresponding source generation failed.' }
    $sourceOfferHash = (Get-FileHash -LiteralPath $sourceOffer -Algorithm SHA256).Hash.ToLowerInvariant()
    $sourceNote = Join-Path $buildDir 'SOURCE-OFFER.txt'
    @(
        "Corresponding source: $(Split-Path -Leaf $sourceOffer)",
        "SHA256: $sourceOfferHash",
        "License: AGPL-3.0-only (upstream Apache-2.0 preserved)",
        "External FFmpeg required (not bundled).",
        "Published alongside the installers as a separate download at no charge."
    ) | Set-Content -LiteralPath $sourceNote -Encoding utf8

    $noticesStage = Join-Path $buildDir 'notices'
    Copy-DistributionNotices -Root $root -Destination $noticesStage
    Copy-Item -LiteralPath $sourceNote -Destination $noticesStage
    foreach ($doc in @('MODIFICATIONS.md', 'docs/CLI.md', 'docs/INSTALLATION.md', 'docs/HOST_SERVICE.md')) {
        $dp = Join-Path $root $doc
        if (Test-Path -LiteralPath $dp) { Copy-Item -LiteralPath $dp -Destination $noticesStage }
    }

    Write-Host '=== 4. Unified Windows x64 Setup EXE ==='
    $payloadStage = Join-Path $buildDir 'win-payload'
    $winInstDir = Join-Path $buildDir 'windows-installer'
    $winInstSrc = Join-Path $root 'source/installer/windows'
    New-Item -ItemType Directory -Path $payloadStage, $winInstDir | Out-Null
    Copy-Item -LiteralPath (Join-Path $buildDir 'kamiyadown.exe') -Destination $payloadStage
    Copy-Item -LiteralPath (Join-Path $buildDir 'kdown.exe') -Destination $payloadStage
    Copy-Item -LiteralPath (Join-Path $root 'source/server/static') -Destination (Join-Path $payloadStage 'static') -Recurse
    Copy-Item -Path "$noticesStage\*" -Destination $payloadStage -Recurse -Force
    Copy-Item -LiteralPath $sourceNote -Destination (Join-Path $payloadStage 'static/SOURCE-OFFER.txt') -Force
    $payloadZip = Join-Path $winInstDir 'payload.zip'
    Compress-Archive -Path "$payloadStage\*" -DestinationPath $payloadZip -CompressionLevel Optimal

    Get-ChildItem -LiteralPath $winInstSrc -File | Where-Object { $_.Extension -in @('.go','.syso') -or $_.Name -in @('go.mod','go.sum') } | Copy-Item -Destination $winInstDir
    $winSetupOut = Join-Path $releaseDir "kamiyadown-$versionTag-setup-win-x64.exe"
    Push-Location $winInstDir
    try {
        $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
        if (-not $SkipChecks) {
            & $go test -count=1 ./... -timeout 60s
            if ($LASTEXITCODE -ne 0) { throw 'Windows Setup tests failed' }
        }
        & $go build -buildvcs=false -mod=readonly -trimpath -ldflags '-s -w -H windowsgui' -o $winSetupOut .
        if ($LASTEXITCODE -ne 0) { throw 'Windows Setup build failed' }
        & (Join-Path $PSScriptRoot 'assert-windows-version.ps1') -Path $winSetupOut -Version $Version -OriginalFilename 'kamiyadown-setup.exe'
    } finally { Pop-Location }
    & python (Join-Path $PSScriptRoot 'verify-third-party.py') --go $go --binary $winSetupOut
    if ($LASTEXITCODE -ne 0) { throw 'Windows Setup third-party verification failed.' }

    Write-Host '=== 5. Unified Linux amd64 Debian package (.deb) ==='
    $linuxDebOut = Join-Path $releaseDir "kamiyadown_${Version}_amd64.deb"
    & python (Join-Path $PSScriptRoot 'build-linux-deb.py') `
        --version $Version `
        --gui-bin (Join-Path $buildDir 'kamiyadown-linux-amd64') `
        --cli-bin (Join-Path $buildDir 'kdown-linux-amd64') `
        --static-dir (Join-Path $root 'source/server/static') `
        --notices-dir $noticesStage `
        --icon (Join-Path $root 'source/client/public/app-icon-512.png') `
        --out $linuxDebOut
    if ($LASTEXITCODE -ne 0) { throw 'Linux .deb build failed' }

    Write-Host '=== 6. Unified macOS arm64 .pkg stage (PENDING_NATIVE_MACOS) ==='
    $macStageOut = Join-Path $releaseDir "kamiyadown-$versionTag-macos-arm64-pkg-stage.tar.gz"
    & python (Join-Path $PSScriptRoot 'build-macos-stage.py') `
        --version $Version `
        --gui-bin (Join-Path $buildDir 'kamiyadown-darwin-arm64') `
        --cli-bin (Join-Path $buildDir 'kdown-darwin-arm64') `
        --static-dir (Join-Path $root 'source/server/static') `
        --notices-dir $noticesStage `
        --finalizer-script (Join-Path $PSScriptRoot 'build-macos-pkg.sh') `
        --out $macStageOut
    if ($LASTEXITCODE -ne 0) { throw 'macOS .pkg stage build failed' }

    Write-Host '=== 7. Generate SHA256SUMS.txt & RELEASE-MANIFEST.json ==='
    $artifacts = @(
        @{ path = $winSetupOut;    platform = 'windows-x64';  type = 'unified-setup';         status = 'BUILT' },
        @{ path = $linuxDebOut;    platform = 'linux-amd64';  type = 'unified-deb';           status = 'BUILT' },
        @{ path = $macStageOut;    platform = 'darwin-arm64'; type = 'macos-pkg-stage';       status = 'PENDING_NATIVE_MACOS' },
        @{ path = $sourceOffer;    platform = 'all';          type = 'corresponding-source';  status = 'BUILT' }
    )
    $sums = @()
    $manifestItems = @()
    foreach ($a in $artifacts) {
        $h = (Get-FileHash -LiteralPath $a.path -Algorithm SHA256).Hash.ToLowerInvariant()
        $leaf = Split-Path $a.path -Leaf
        $len = (Get-Item -LiteralPath $a.path).Length
        $mib = [Math]::Round($len / 1MB, 2)
        $sums += "$h  $leaf"
        $manifestItems += [ordered]@{
            name = $leaf
            platform = $a.platform
            type = $a.type
            status = $a.status
            size_bytes = $len
            size_mib = $mib
            sha256 = $h
        }
    }
    $sums | Set-Content -LiteralPath (Join-Path $releaseDir 'SHA256SUMS.txt') -Encoding utf8
    $headSha = (& git -c $safeDir -C $root rev-parse HEAD).Trim()
    [ordered]@{
        name = 'kamiyadown'
        version = $Version
        tag = $versionTag
        commit = $headSha
        license = 'AGPL-3.0-only'
        author = 'KamiyaShizumi'
        ffmpeg = 'external-user-provided-not-bundled'
        standalone_cli_packages = $false
        lan_features = 'removed'
        macos_finalization_status = 'PENDING_NATIVE_MACOS'
        corresponding_source_sha256 = $sourceOfferHash
        built_at = (Get-Date).ToUniversalTime().ToString('o')
        artifacts = $manifestItems
    } | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $releaseDir 'RELEASE-MANIFEST.json') -Encoding utf8

    Get-ChildItem -LiteralPath $releaseDir | Select-Object Name, Length | Format-Table -AutoSize
} finally {
    foreach ($key in $savedEnv.Keys) { [Environment]::SetEnvironmentVariable($key, $savedEnv[$key], 'Process') }
    if (Test-Path -LiteralPath $buildDir) { Remove-Item -LiteralPath $buildDir -Recurse -Force -ErrorAction SilentlyContinue }
}
