function Copy-DistributionNotices {
    param([Parameter(Mandatory=$true)][string]$Root, [Parameter(Mandatory=$true)][string]$Destination)
    $manifest = Get-Content -LiteralPath (Join-Path $Root 'scripts/distribution-notices.json') -Raw -Encoding utf8 | ConvertFrom-Json
    New-Item -ItemType Directory -Force -Path $Destination | Out-Null
    foreach ($file in $manifest.files.PSObject.Properties) {
        if ([IO.Path]::GetFileName($file.Name) -ne $file.Name) { throw "Invalid notice destination" }
        $src = Join-Path $Root ([string]$file.Value)
        if (-not (Test-Path -LiteralPath $src -PathType Leaf)) { throw "Missing required distribution notice: $($file.Name)" }
        Copy-Item -LiteralPath $src -Destination (Join-Path $Destination $file.Name) -Force
    }
    $third = Join-Path $Root 'third_party'
    $thirdOut = Join-Path $Destination 'third_party'
    if (-not (Test-Path -LiteralPath (Join-Path $third 'manifest.json') -PathType Leaf)) { throw 'Missing exact third-party manifest' }
    New-Item -ItemType Directory -Force -Path $thirdOut | Out-Null
    Get-ChildItem -LiteralPath $third | Copy-Item -Destination $thirdOut -Recurse -Force
}
