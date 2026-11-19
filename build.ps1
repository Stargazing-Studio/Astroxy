# Astroxy one-shot build: Next.js frontend -> embed dir -> Go dist binary.
# Produces bin\astroxy.exe with the SPA embedded. Re-runnable; skips the
# frontend rebuild only when -SkipWeb is passed.

[CmdletBinding()]
param(
    [switch]$SkipWeb,
    [ValidatePattern('^[A-Za-z0-9][A-Za-z0-9._+-]*$')]
    [string]$Version = '0.2.0-dev'
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $root

function Step($msg) { Write-Host "==> $msg" -ForegroundColor Cyan }

# --- 1. Frontend static export -> web/out --------------------------------
if (-not $SkipWeb) {
    Step 'Building frontend (npm ci + next build)'
    Push-Location "$root\web"
    try {
        if (-not (Test-Path node_modules)) {
            npm ci --no-audit --no-fund
            if ($LASTEXITCODE -ne 0) { throw "npm ci failed (exit $LASTEXITCODE)" }
        }
        npm run build | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "frontend build failed (exit $LASTEXITCODE)" }
    } finally { Pop-Location }
} elseif (-not (Test-Path "$root\web\out")) {
    throw '-SkipWeb set but web\out is missing. Run the full build first.'
}
if (-not (Test-Path -LiteralPath "$root\web\out\index.html" -PathType Leaf)) {
    throw 'web\out\index.html is missing. Run a successful frontend build first.'
}

# --- 2. Mirror web/out -> internal/web/dist --------------------------------
Step 'Mirroring web\out -> internal\web\dist'
$dist = [System.IO.Path]::GetFullPath((Join-Path $root 'internal\web\dist'))
$workspacePrefix = [System.IO.Path]::GetFullPath($root).TrimEnd('\') + '\'
if (-not $dist.StartsWith($workspacePrefix, [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Frontend destination is outside the project.'
}
New-Item -ItemType Directory -Path $dist -Force | Out-Null
Get-ChildItem -LiteralPath $dist -Force | Where-Object Name -ne '.gitkeep' | ForEach-Object {
    Remove-Item -LiteralPath $_.FullName -Recurse -Force
}
Copy-Item "$root\web\out\*" -Destination $dist -Recurse -Force

# --- 3. Go build with the dist tag -----------------------------------------
Step 'Building Go binary (tags: dist)'
if (-not (Test-Path "$root\bin")) { New-Item -ItemType Directory "$root\bin" | Out-Null }
$revision = git rev-parse --short HEAD
if ($LASTEXITCODE -ne 0) { $revision = 'unknown' }
$ldflags = "-s -w -X main.version=$Version -X github.com/Stargazing-Studio/Astroxy/internal/api.version=$Version -X github.com/Stargazing-Studio/Astroxy/internal/api.build=$revision"
go build -tags dist -trimpath -ldflags $ldflags -o "$root\bin\astroxy.exe" "$root\cmd\astroxy"
if ($LASTEXITCODE -ne 0) { throw "go build failed (exit $LASTEXITCODE)" }

Write-Host ""
Write-Host "Done. Binary: bin\astroxy.exe" -ForegroundColor Green
Write-Host "Run with:    .\start.ps1" -ForegroundColor Green
