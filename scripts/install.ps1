# herald one-liner installer (Windows).
#   irm https://raw.githubusercontent.com/Dvorinka/herald/main/scripts/install.ps1 | iex
# Params: -Version v1.2.3 -DryRun    Env: HERALD_VERSION
[CmdletBinding()]
param([string]$Version = $env:HERALD_VERSION, [switch]$DryRun)
$ErrorActionPreference = 'Stop'
$Repo = 'Dvorinka/herald'

$arch = switch ($env:PROCESSOR_ARCHITECTURE) {
    'AMD64' { 'amd64' }
    'ARM64' { 'arm64' }
    default { throw "unsupported architecture '$env:PROCESSOR_ARCHITECTURE' (AMD64/ARM64 only)" }
}
if (-not $Version) {
    if ($DryRun) { Write-Host 'dry-run: no version pinned (set HERALD_VERSION or -Version vX.Y.Z); skipping latest lookup'; $Version = 'vX.Y.Z' }
    else {
        try { $Version = (Invoke-WebRequest -Uri "https://github.com/$Repo/releases/latest" -MaximumRedirection 0 -ErrorAction Stop).Headers.Location -replace '.*/tag/', '' }
        catch { $Version = $_.Exception.Response.Headers.Location -replace '.*/tag/', '' }
        if (-not $Version) { throw 'could not resolve the latest herald release — pin one: -Version v1.2.3' }
    }
}
$vnum = $Version.TrimStart('v'); if ($Version -notlike 'v*') { $Version = "v$Version" }
$asset = "herald_${vnum}_windows_${arch}.zip"
$url = "https://github.com/$Repo/releases/download/$Version/$asset"
$sumUrl = "https://github.com/$Repo/releases/download/$Version/checksums.txt"
$binDir = Join-Path $env:LOCALAPPDATA 'Programs\herald'

if ($DryRun) {
    Write-Host "dry-run: $url"; Write-Host "dry-run: checksums $sumUrl"
    Write-Host "dry-run: os=windows arch=$arch asset=$asset"; return
}

$tmp = Join-Path $env:TEMP "herald-install-$PID"
New-Item -ItemType Directory -Force $tmp | Out-Null
try {
    Write-Host "herald $Version (windows/$arch) -> $url"
    try { Invoke-WebRequest -Uri $url -OutFile (Join-Path $tmp $asset) }
    catch { throw "download failed (404? this release may publish no binary assets yet: https://github.com/$Repo/releases/tag/$Version)" }
    try {
        Invoke-WebRequest -Uri $sumUrl -OutFile (Join-Path $tmp 'checksums.txt')
        $line = (Get-Content (Join-Path $tmp 'checksums.txt') | Where-Object { $_ -match [regex]::Escape($asset) } | Select-Object -First 1)
        if (-not $line) { throw "checksums.txt has no entry for $asset" }
        $expected = ($line -split '\s+')[0]
        $actual = (Get-FileHash (Join-Path $tmp $asset) -Algorithm SHA256).Hash.ToLower()
        if ($actual -ne $expected.ToLower()) { throw "checksum mismatch for $asset" }
        Write-Host 'checksum OK'
    } catch {
        if ($_.Exception.Message -like '*checksum*') { throw }
        Write-Warning "no checksums.txt for $Version — skipping checksum verification"
    }
    Expand-Archive -Path (Join-Path $tmp $asset) -DestinationPath $tmp -Force
    $exe = Join-Path $tmp 'herald.exe'
    if (-not (Test-Path $exe)) { throw "$asset did not contain herald.exe" }
    New-Item -ItemType Directory -Force $binDir | Out-Null
    Copy-Item $exe (Join-Path $binDir 'herald.exe') -Force
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (($userPath -split ';') -notcontains $binDir) {
        [Environment]::SetEnvironmentVariable('Path', ($userPath.TrimEnd(';') + ';' + $binDir), 'User')
        Write-Host "added $binDir to your user PATH (open a new terminal to use it)"
    }
    Write-Host "installed $(Join-Path $binDir 'herald.exe') ($Version)"
    Write-Host "next: herald needs Postgres (see docker-compose.yml), then 'herald init <slug>' — docs/first-send.md"
} finally { Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue }
