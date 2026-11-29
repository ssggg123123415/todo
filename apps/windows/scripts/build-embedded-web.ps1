# Build apps/web and copy its dist output into the Windows shell embed directory.
# Usage (from the repository root):
#   powershell -NoProfile -ExecutionPolicy Bypass -File apps/windows/scripts/build-embedded-web.ps1
# Or run `go generate ./...` inside apps/windows/internal/webapp.
$ErrorActionPreference = 'Stop'

$scriptDir = $PSScriptRoot
$windowsDir = Split-Path -Parent $scriptDir
$repoRoot = Split-Path -Parent (Split-Path -Parent $windowsDir)
$webDir = Join-Path $repoRoot 'apps/web'
$source = Join-Path $webDir 'dist'
$dest = Join-Path $windowsDir 'internal/webapp/dist'

Write-Host "Building web app: $webDir"
Push-Location $webDir
try {
    npm run build
    if ($LASTEXITCODE -ne 0) { throw "npm run build failed with exit code $LASTEXITCODE" }
} finally {
    Pop-Location
}

if (-not (Test-Path $source)) { throw "Web build output not found: $source" }

Write-Host "Copying to shell embed dir: $dest"
New-Item -ItemType Directory -Path $dest -Force | Out-Null
# Do not remove the directory itself: a running client or scanner may briefly lock index.html.
Copy-Item (Join-Path $source '*') $dest -Recurse -Force
# Remove stale files from previous builds (including old hand-written assets).
Get-ChildItem $dest -Recurse -File | ForEach-Object {
    $relative = $_.FullName.Substring($dest.Length).TrimStart([char[]]'\')
    if (-not (Test-Path (Join-Path $source $relative))) {
        Remove-Item $_.FullName -Force -ErrorAction SilentlyContinue
    }
}

$index = Join-Path $dest 'index.html'
if (-not (Test-Path $index)) { throw "index.html missing after copy" }
Write-Host "Done."
