[CmdletBinding()]
param(
    [switch]$SignedRelease,
    [switch]$WithSeeds,
    [switch]$SkipTests
)

$ErrorActionPreference = 'Stop'
if ($SignedRelease) {
    $WithSeeds = $true
}
$signingKey = $env:QUAILCRATE_UPDATE_SIGNING_KEY
try {
    & (Join-Path $PSScriptRoot 'build.ps1') -TestNative -Installer -SignedRelease:$SignedRelease -WithSeeds:$WithSeeds -SkipTests:$SkipTests
    Remove-Item Env:QUAILCRATE_UPDATE_SIGNING_KEY -ErrorAction SilentlyContinue
    & (Join-Path $PSScriptRoot 'test-installer.ps1') -ExpectSeeds:$WithSeeds
} finally {
    if ($null -ne $signingKey) { $env:QUAILCRATE_UPDATE_SIGNING_KEY = $signingKey }
}
