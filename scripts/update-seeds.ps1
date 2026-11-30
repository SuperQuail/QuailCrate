<#
.SYNOPSIS
    Synchronizes plugins/seeds.json with the latest published GitHub Releases.

.PARAMETER Id
    Optional plugin ID to update selectively (updates all entries when omitted).

.PARAMETER IncludePrerelease
    Allow pre-release tags even when the current seed uses a stable tag.

.PARAMETER Check
    Dry-run mode: check for newer seed releases and exit without modifying plugins/seeds.json.
#>
[CmdletBinding()]
param(
    [string]$Id,
    [switch]$IncludePrerelease,
    [switch]$Check
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$seedsPath = Join-Path $root 'plugins/seeds.json'
$seedCacheDir = Join-Path $root 'build/seed-cache'

if (-not (Test-Path -LiteralPath $seedsPath -PathType Leaf)) {
    throw "Missing seed configuration file: $seedsPath"
}

$manifest = Get-Content -LiteralPath $seedsPath -Raw -Encoding UTF8 | ConvertFrom-Json
if ($manifest.schemaVersion -ne 1) {
    throw "Unsupported plugins/seeds.json schemaVersion: $($manifest.schemaVersion)"
}
if (-not $manifest.seeds -or $manifest.seeds.Count -eq 0) {
    Write-Output 'plugins/seeds.json has no seed entries.'
    return
}

[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

function Invoke-GitHubApiJson([string]$Uri) {
    $headers = @{
        'User-Agent' = 'QuailCrate-SeedUpdater'
        'Accept'     = 'application/vnd.github+json'
    }
    if ($env:GITHUB_TOKEN) {
        $headers['Authorization'] = "Bearer $($env:GITHUB_TOKEN)"
    }
    $result = if ($PSVersionTable.PSVersion.Major -lt 6) {
        Invoke-RestMethod -Uri $Uri -Headers $headers -UseBasicParsing
    } else {
        Invoke-RestMethod -Uri $Uri -Headers $headers
    }
    # PowerShell 7's Invoke-RestMethod wraps JSON arrays without enumerating; emit items explicitly.
    if ($result -is [System.Collections.IEnumerable] -and -not ($result -is [string])) {
        foreach ($item in $result) { $item }
        return
    }
    $result
}

function Select-SeedAsset($Assets, [string]$PreferredAsset) {
    $zipAssets = @($Assets | Where-Object {
        $_.name -and $_.name.ToLowerInvariant().EndsWith('.zip') -and
        (-not $_.state -or $_.state -eq 'uploaded')
    })
    if ($zipAssets.Count -eq 0) { return $null }
    if ($PreferredAsset) {
        $exact = @($zipAssets | Where-Object { $_.name -eq $PreferredAsset })
        if ($exact.Count -eq 1) { return $exact[0].name }
    }
    $qc = @($zipAssets | Where-Object { $_.name.ToLowerInvariant().EndsWith('.qcplugin.zip') })
    if ($qc.Count -eq 1) { return $qc[0].name }
    $win = @($zipAssets | Where-Object {
        $n = $_.name.ToLowerInvariant()
        $n.EndsWith('-windows-amd64.zip') -or $n.EndsWith('_windows_amd64.zip')
    })
    if ($win.Count -eq 1) { return $win[0].name }
    if ($zipAssets.Count -eq 1) { return $zipAssets[0].name }
    throw "Ambiguous ZIP assets in release: $(($zipAssets | ForEach-Object { $_.name }) -join ', ')"
}

function Test-PrereleaseTag([string]$Tag, [bool]$ReleaseFlag) {
    if ($ReleaseFlag) { return $true }
    return ($Tag -replace '^v', '') -match '-'
}

$updatedCount = 0
$outSeeds = @()

foreach ($seed in $manifest.seeds) {
    $seedId = [string]$seed.id
    $seedRepo = [string]$seed.repo
    $currentTag = [string]$seed.tag
    $currentAsset = [string]$seed.asset
    $currentHash = ([string]$seed.sha256).Trim().ToLowerInvariant()
    $defaultEnabled = [bool]$seed.defaultEnabled

    if ($Id -and $seedId -cne $Id) {
        $outSeeds += [ordered]@{
            id             = $seedId
            repo           = $seedRepo
            tag            = $currentTag
            asset          = $currentAsset
            sha256         = $currentHash
            defaultEnabled = $defaultEnabled
        }
        continue
    }

    $allowPre = $IncludePrerelease.IsPresent -or (Test-PrereleaseTag $currentTag $false)
    $releases = @(Invoke-GitHubApiJson "https://api.github.com/repos/$seedRepo/releases?per_page=20")
    $chosen = $null
    $chosenAsset = $null
    foreach ($rel in $releases) {
        if ($rel.draft -or -not $rel.tag_name) { continue }
        $isPre = Test-PrereleaseTag ([string]$rel.tag_name) ([bool]$rel.prerelease)
        if (-not $allowPre -and $isPre) { continue }
        $assetName = Select-SeedAsset $rel.assets $currentAsset
        if (-not $assetName) { continue }
        $chosen = $rel
        $chosenAsset = $assetName
        break
    }
    if (-not $chosen) {
        throw "No matching GitHub Release with an installable ZIP asset found for $seedId ($seedRepo)."
    }

    $targetTag = [string]$chosen.tag_name
    if ($Check) {
        if ($targetTag -cne $currentTag -or $chosenAsset -cne $currentAsset) {
            Write-Output "[UPDATE AVAILABLE] ${seedId}: $currentTag ($currentAsset) -> $targetTag ($chosenAsset)"
            $updatedCount++
        } else {
            Write-Output "[UP TO DATE]       ${seedId}: $currentTag"
        }
        continue
    }

    New-Item -Type Directory -Force -Path $seedCacheDir | Out-Null
    $tempZip = Join-Path $seedCacheDir ("_update-$seedId-" + [guid]::NewGuid().ToString('N') + '.zip')
    $downloadUrl = "https://github.com/$seedRepo/releases/download/$targetTag/$chosenAsset"
    $expectedSidecarHash = ''
    $hasSidecar = @($chosen.assets | Where-Object { $_.name -eq "$chosenAsset.sha256" }).Count -gt 0
    try {
        if ($hasSidecar) {
            $sidecarUrl = "$downloadUrl.sha256"
            $sidecarResp = if ($PSVersionTable.PSVersion.Major -lt 6) {
                Invoke-WebRequest -Uri $sidecarUrl -UseBasicParsing
            } else {
                Invoke-WebRequest -Uri $sidecarUrl
            }
            $rawSidecar = if ($sidecarResp.Content -is [byte[]]) {
                [Text.Encoding]::UTF8.GetString($sidecarResp.Content)
            } else {
                [string]$sidecarResp.Content
            }
            $tokens = $rawSidecar.Trim().TrimStart([char]0xFEFF) -split '\s+'
            if ($tokens.Count -gt 0 -and $tokens[0] -match '^[0-9A-Fa-f]{64}$') {
                $expectedSidecarHash = $tokens[0].ToLowerInvariant()
            } else {
                throw "Invalid .sha256 sidecar content for $seedId ($targetTag)."
            }
        }

        for ($attempt = 1; $attempt -le 3; $attempt++) {
            try {
                if (Test-Path -LiteralPath $tempZip) { Remove-Item -LiteralPath $tempZip -Force -ErrorAction SilentlyContinue }
                if ($PSVersionTable.PSVersion.Major -lt 6) {
                    Invoke-WebRequest -Uri $downloadUrl -OutFile $tempZip -UseBasicParsing
                } else {
                    Invoke-WebRequest -Uri $downloadUrl -OutFile $tempZip
                }
                break
            } catch {
                if ($attempt -eq 3) { throw }
                Write-Warning "Download attempt $attempt failed for ${seedId}: $($_.Exception.Message); retrying..."
                Start-Sleep -Seconds (2 * $attempt)
            }
        }
        $actualHash = (Get-FileHash -LiteralPath $tempZip -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($expectedSidecarHash -and $actualHash -ne $expectedSidecarHash) {
            throw "Downloaded ZIP SHA-256 ($actualHash) does not match .sha256 sidecar ($expectedSidecarHash) for $seedId ($targetTag)."
        }

        $safeTag = $targetTag -replace '[^A-Za-z0-9._-]', '_'
        $cachedZip = Join-Path $seedCacheDir "$seedId-$safeTag-$($actualHash.Substring(0, 16)).zip"
        Move-Item -LiteralPath $tempZip -Destination $cachedZip -Force
    } finally {
        if (Test-Path -LiteralPath $tempZip) {
            Remove-Item -LiteralPath $tempZip -Force -ErrorAction SilentlyContinue
        }
    }

    if ($targetTag -cne $currentTag -or $chosenAsset -cne $currentAsset -or $actualHash -ne $currentHash) {
        Write-Output "Updated ${seedId}: $currentTag -> $targetTag ($actualHash)"
        $updatedCount++
    } else {
        Write-Output "Verified ${seedId}: $currentTag ($actualHash) is already up to date."
    }

    $outSeeds += [ordered]@{
        id             = $seedId
        repo           = $seedRepo
        tag            = $targetTag
        asset          = $chosenAsset
        sha256         = $actualHash
        defaultEnabled = $defaultEnabled
    }
}

if ($Check) {
    Write-Output "Checked $($manifest.seeds.Count) seed(s); $updatedCount update(s) available."
    return
}

$outDoc = [ordered]@{
    schemaVersion = 1
    seeds         = @($outSeeds)
} | ConvertTo-Json -Depth 4
[IO.File]::WriteAllText($seedsPath, $outDoc + "`n", [Text.UTF8Encoding]::new($false))
Write-Output "Saved $seedsPath ($updatedCount change(s))."
