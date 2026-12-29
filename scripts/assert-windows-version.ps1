[CmdletBinding()]
param([Parameter(Mandatory)][string]$Path,[Parameter(Mandatory)][string]$Version,[Parameter(Mandatory)][string]$OriginalFilename)
$ErrorActionPreference='Stop'
$v=[System.Diagnostics.FileVersionInfo]::GetVersionInfo((Resolve-Path -LiteralPath $Path).Path)
$parts = @($Version.Split('.') | ForEach-Object { [int]$_ }) + 0
$fixedFile=@($v.FileMajorPart,$v.FileMinorPart,$v.FileBuildPart,$v.FilePrivatePart) -join '.'
$fixedProduct=@($v.ProductMajorPart,$v.ProductMinorPart,$v.ProductBuildPart,$v.ProductPrivatePart) -join '.'
if($v.FileVersion -ne $Version -or $v.ProductVersion -ne $Version -or
   $fixedFile -ne ($parts -join '.') -or $fixedProduct -ne ($parts -join '.') -or
   $v.OriginalFilename -ne $OriginalFilename) {
    throw ("Windows version mismatch for {0}: string {1}/{2}, fixed {3}/{4}, identity {5}" -f $Path,$v.FileVersion,$v.ProductVersion,$fixedFile,$fixedProduct,$v.OriginalFilename)
}
Write-Output "$OriginalFilename : $Version (fixed: $fixedFile)"
