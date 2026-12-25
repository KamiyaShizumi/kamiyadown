<#
.SYNOPSIS
  Per-user install / verify / uninstall helper for kdown on Windows.
  Never modifies System PATH; only modifies User PATH when explicitly requested.

.EXAMPLE
  # Install and verify without touching PATH (safe for temp dirs / isolated checks)
  .\scripts\install-kdown.ps1 -Binary .\kdown-windows-amd64.exe -InstallDir "$env:TEMP\kdown-test\bin" -Verify

.EXAMPLE
  # Optional per-user install and add to User PATH
  .\scripts\install-kdown.ps1 -Binary .\kdown-windows-amd64.exe -AddToUserPath -Verify

.EXAMPLE
  # Uninstall and remove only this install dir from User PATH
  .\scripts\install-kdown.ps1 -InstallDir "$env:LOCALAPPDATA\kamiyadown\bin" -RemoveFromUserPath -Uninstall
#>
[CmdletBinding()]
param(
    [string]$Binary = "",
    [string]$InstallDir = "$env:LOCALAPPDATA\kamiyadown\bin",
    [switch]$AddToUserPath,
    [switch]$RemoveFromUserPath,
    [switch]$Verify,
    [switch]$Uninstall
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$targetExe = Join-Path $InstallDir "kdown.exe"

function Normalize-PathEntry([string]$p) {
    return $p.Trim().TrimEnd('\')
}

function Update-UserPath([string]$dir, [bool]$add) {
    $normDir = Normalize-PathEntry $dir
    $raw = [Environment]::GetEnvironmentVariable("Path", "User")
    if ($null -eq $raw) { $raw = "" }
    $parts = @($raw -split ';' | Where-Object { $_.Trim() -ne "" })
    if ($add) {
        $exists = $false
        foreach ($p in $parts) {
            if ((Normalize-PathEntry $p) -ieq $normDir) {
                $exists = $true
                break
            }
        }
        if (-not $exists) {
            $parts += $dir
            [Environment]::SetEnvironmentVariable("Path", ($parts -join ';'), "User")
            Write-Output "Added to User PATH: $dir"
        } else {
            Write-Output "Already in User PATH: $dir"
        }
    } else {
        $filtered = @($parts | Where-Object { (Normalize-PathEntry $_) -ine $normDir })
        if ($filtered.Count -ne $parts.Count) {
            [Environment]::SetEnvironmentVariable("Path", ($filtered -join ';'), "User")
            Write-Output "Removed from User PATH: $dir"
        } else {
            Write-Output "Not present in User PATH: $dir"
        }
    }
}

if ($Uninstall) {
    if (Test-Path -LiteralPath $targetExe) {
        Remove-Item -LiteralPath $targetExe -Force
        Write-Output "Removed: $targetExe"
    } else {
        Write-Output "Not installed: $targetExe"
    }
    if (Test-Path -LiteralPath $InstallDir) {
        $remaining = @(Get-ChildItem -LiteralPath $InstallDir -Force)
        if ($remaining.Count -eq 0) {
            Remove-Item -LiteralPath $InstallDir -Force
            Write-Output "Removed empty dir: $InstallDir"
        }
    }
    if ($RemoveFromUserPath) {
        Update-UserPath -dir $InstallDir -add $false
    }
    exit 0
}

if ($Binary -ne "") {
    if (-not (Test-Path -LiteralPath $Binary -PathType Leaf)) {
        throw "Source binary not found: $Binary"
    }
    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    $tmpExe = Join-Path $InstallDir (".kdown-" + [Guid]::NewGuid().ToString("N") + ".tmp")
    try {
        Copy-Item -LiteralPath $Binary -Destination $tmpExe -Force
        Move-Item -LiteralPath $tmpExe -Destination $targetExe -Force
    } finally {
        if (Test-Path -LiteralPath $tmpExe) {
            Remove-Item -LiteralPath $tmpExe -Force -ErrorAction SilentlyContinue
        }
    }
    Write-Output "Installed: $targetExe"
}

if ($AddToUserPath) {
    Update-UserPath -dir $InstallDir -add $true
} elseif ($RemoveFromUserPath) {
    Update-UserPath -dir $InstallDir -add $false
}

if ($Verify -or $Binary -ne "") {
    if (-not (Test-Path -LiteralPath $targetExe -PathType Leaf)) {
        throw "Installed binary missing: $targetExe"
    }
    $verOut = & $targetExe --version
    if ($LASTEXITCODE -ne 0) {
        throw "kdown --version exited with code $LASTEXITCODE"
    }
    $parsed = $verOut | ConvertFrom-Json
    if (-not $parsed.ok -or $parsed.data.name -ne "kdown") {
        throw "Unexpected kdown --version payload: $verOut"
    }
    Write-Output "Verified: $targetExe ($($parsed.data.version))"
}
