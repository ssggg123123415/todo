# Package the Windows client as a portable zip release.
# Artifact: todo-windows_<version>_win-x64.zip
# Contents: todo-windows.exe, README.txt, SHA256SUMS
#
# Version sources (first match wins):
#   1. -Version 1.2.3
#   2. $env:TODO_VERSION
#   3. $env:GITHUB_REF_NAME (tag name, leading "v" removed)
#
# Usage (repo root):
#   powershell -NoProfile -ExecutionPolicy Bypass -File apps/windows/scripts/package-release.ps1 -Version 1.0.0
#   powershell -NoProfile -ExecutionPolicy Bypass -File apps/windows/scripts/package-release.ps1 -SmokeLaunch
param(
    [string]$Version = '',
    [switch]$SkipWebBuild,
    [switch]$SmokeLaunch
)

$ErrorActionPreference = 'Stop'

$scriptDir = $PSScriptRoot
$windowsDir = Split-Path -Parent $scriptDir
$repoRoot = Split-Path -Parent (Split-Path -Parent $windowsDir)

function Resolve-ReleaseVersion {
    param([string]$Requested)
    $value = $Requested
    if ([string]::IsNullOrWhiteSpace($value)) { $value = $env:TODO_VERSION }
    if ([string]::IsNullOrWhiteSpace($value)) { $value = $env:GITHUB_REF_NAME }
    if ([string]::IsNullOrWhiteSpace($value)) {
        throw "Version is required. Pass -Version, TODO_VERSION, or GITHUB_REF_NAME."
    }
    $value = $value.Trim()
    if ($value.StartsWith('v') -or $value.StartsWith('V')) { $value = $value.Substring(1) }
    if ($value -notmatch '^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$') {
        throw "Invalid version '$value'; expected MAJOR.MINOR.PATCH[-rc.N]."
    }
    return $value
}

$releaseVersion = Resolve-ReleaseVersion -Requested $Version
$buildStartedUtc = [DateTime]::UtcNow
$distDir = Join-Path $windowsDir 'dist'
$stageDir = Join-Path $distDir "stage-$releaseVersion"
$zipName = "todo-windows_${releaseVersion}_win-x64.zip"
$zipPath = Join-Path $distDir $zipName
$exeName = 'todo-windows.exe'
$readmeSource = Join-Path $scriptDir 'README-portable.txt'

Write-Host "Version: $releaseVersion"
Write-Host "Repo: $repoRoot"

if (-not $SkipWebBuild) {
    $webScript = Join-Path $scriptDir 'build-embedded-web.ps1'
    Write-Host "Building embedded web UI..."
    & powershell -NoProfile -ExecutionPolicy Bypass -File $webScript
    if ($LASTEXITCODE -ne 0) { throw "embedded web build failed: $LASTEXITCODE" }
}

if (-not (Test-Path $readmeSource)) { throw "README template not found: $readmeSource" }

if (Test-Path $stageDir) { Remove-Item $stageDir -Recurse -Force }
New-Item -ItemType Directory -Path $stageDir -Force | Out-Null

Push-Location $windowsDir
try {
    Write-Host "Building $exeName..."
    $ldflags = "-H windowsgui -s -w -X todo/windows/internal/version.Version=$releaseVersion"
    go build -trimpath -ldflags $ldflags -o (Join-Path $stageDir $exeName) .
    if ($LASTEXITCODE -ne 0) { throw "go build failed: $LASTEXITCODE" }
} finally {
    Pop-Location
}

Copy-Item $readmeSource (Join-Path $stageDir 'README.txt') -Force

$exePath = Join-Path $stageDir $exeName
$readmePath = Join-Path $stageDir 'README.txt'
$exeHash = (Get-FileHash -Algorithm SHA256 -Path $exePath).Hash.ToLower()
$readmeHash = (Get-FileHash -Algorithm SHA256 -Path $readmePath).Hash.ToLower()
$sumsPath = Join-Path $stageDir 'SHA256SUMS'
$sumsLines = @(
    "$exeHash  $exeName",
    "$readmeHash  README.txt"
)
[System.IO.File]::WriteAllLines($sumsPath, $sumsLines, (New-Object System.Text.UTF8Encoding($false)))

if (Test-Path $zipPath) { Remove-Item $zipPath -Force }
Write-Host "Compressing $zipName..."
Compress-Archive -Path (Join-Path $stageDir '*') -DestinationPath $zipPath -CompressionLevel Optimal
if (-not (Test-Path $zipPath)) { throw "zip was not created: $zipPath" }

$zipSize = (Get-Item $zipPath).Length
$exeSize = (Get-Item $exePath).Length
$zipHash = (Get-FileHash -Algorithm SHA256 -Path $zipPath).Hash.ToLower()

$buildTimeUtc = $buildStartedUtc.ToString('yyyy-MM-ddTHH:mm:ssZ')
$buildTimeLocal = [DateTimeOffset]::Now.ToString('yyyy-MM-dd HH:mm:ss zzz')
$commit = ''
try {
    $commit = (& git -C $repoRoot rev-parse HEAD 2>$null)
    if ($LASTEXITCODE -ne 0) { $commit = '' }
} catch {
    $commit = ''
}
$embedDir = Join-Path $windowsDir 'internal/webapp/dist'
$embeddedAssets = @()
if (Test-Path $embedDir) {
    $embeddedAssets = @(Get-ChildItem $embedDir -Recurse -File | ForEach-Object {
        $_.FullName.Substring($embedDir.Length).TrimStart([char[]]'\').Replace('\', '/')
    } | Sort-Object)
}
$infoPath = Join-Path $distDir 'BUILD-INFO.txt'
$infoLines = @(
    "version=$releaseVersion",
    "commit=$commit",
    "built_at_utc=$buildTimeUtc",
    "built_at_local=$buildTimeLocal",
    "artifact=$zipName",
    "zip_bytes=$zipSize",
    "zip_sha256=$zipHash",
    "exe_bytes=$exeSize",
    "exe_sha256=$exeHash",
    "embedded_assets=$($embeddedAssets -join ', ')"
)
[System.IO.File]::WriteAllLines($infoPath, $infoLines, (New-Object System.Text.UTF8Encoding($false)))

# Verify the archive by extracting it and checking contents.
$verifyDir = Join-Path $env:TEMP ("todo-release-verify-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $verifyDir -Force | Out-Null
try {
    Expand-Archive -Path $zipPath -DestinationPath $verifyDir -Force
    $required = @($exeName, 'README.txt', 'SHA256SUMS')
    foreach ($name in $required) {
        if (-not (Test-Path (Join-Path $verifyDir $name))) { throw "missing in zip: $name" }
    }
    $extractedHash = (Get-FileHash -Algorithm SHA256 -Path (Join-Path $verifyDir $exeName)).Hash.ToLower()
    $sumsText = [System.IO.File]::ReadAllText((Join-Path $verifyDir 'SHA256SUMS'))
    if (-not $sumsText.Contains($extractedHash)) {
        throw "SHA256SUMS does not match extracted executable"
    }
    Write-Host "Extract verification: OK"

    if ($SmokeLaunch) {
        $existing = Get-Process -Name 'todo-windows' -ErrorAction SilentlyContinue
        if ($existing) {
            Write-Host "Smoke launch skipped: todo-windows.exe already running (pid $($existing[0].Id))"
        } else {
            $smokeData = Join-Path $verifyDir 'smoke-data'
            $env:TODO_WINDOWS_DATA_DIR = $smokeData
            $process = Start-Process -FilePath (Join-Path $verifyDir $exeName) -PassThru
            Start-Sleep -Seconds 5
            $process.Refresh()
            if ($process.HasExited) {
                throw "smoke launch failed: process exited with code $($process.ExitCode)"
            }
            Write-Host "Smoke launch: running pid $($process.Id)"
            Stop-Process -Id $process.Id -Force
            Start-Sleep -Milliseconds 500
            Remove-Item Env:\TODO_WINDOWS_DATA_DIR -ErrorAction SilentlyContinue
        }
    }
} finally {
    Remove-Item $verifyDir -Recurse -Force -ErrorAction SilentlyContinue
    if (Test-Path $stageDir) { Remove-Item $stageDir -Recurse -Force -ErrorAction SilentlyContinue }
}

Write-Host "BUILD_TIME_UTC $buildTimeUtc"
Write-Host "BUILD_TIME_LOCAL $buildTimeLocal"
Write-Host "ARTIFACT $zipPath"
Write-Host "VERSION $releaseVersion"
Write-Host "EXE_BYTES $exeSize"
Write-Host "ZIP_BYTES $zipSize"
Write-Host "EXE_SHA256 $exeHash"
Write-Host "ZIP_SHA256 $zipHash"
Write-Host "PACKAGE_OK"
