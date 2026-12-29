[CmdletBinding()]
param([string]$Windres = '')
$ErrorActionPreference='Stop'
$script = Join-Path $PSScriptRoot 'windows-version-resources.py'
if ($Windres) { & python $script --regenerate $Windres } else { & python $script }
if ($LASTEXITCODE -ne 0) { throw 'Windows version resources did not match the runtime version.' }
