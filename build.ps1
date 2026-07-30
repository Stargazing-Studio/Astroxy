# ProxyPool one-shot build: Next.js frontend -> embed dir -> Go dist binary.
# Produces bin\proxypool.exe with the SPA embedded. Re-runnable; skips the
# frontend rebuild only when -SkipWeb is passed.

[CmdletBinding()]
param(
    [switch]$SkipWeb   # skip the frontend build (reuse existing web\out)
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
        }
        npm run build | Out-Null
    } finally { Pop-Location }
} elseif (-not (Test-Path "$root\web\out")) {
    throw '-SkipWeb set but web\out is missing. Run the full build first.'
}

# --- 2. Mirror web/out -> internal/web/dist --------------------------------
Step 'Mirroring web\out -> internal\web\dist'
$dist = "$root\internal\web\dist"
if (Test-Path $dist) { Remove-Item $dist -Recurse -Force }
Copy-Item "$root\web\out" $dist -Recurse

# --- 3. Go build with the dist tag -----------------------------------------
Step 'Building Go binary (tags: dist)'
if (-not (Test-Path "$root\bin")) { New-Item -ItemType Directory "$root\bin" | Out-Null }
go build -tags dist -o "$root\bin\proxypool.exe" "$root\cmd\proxypool"
if ($LASTEXITCODE -ne 0) { throw "go build failed (exit $LASTEXITCODE)" }

Write-Host ""
Write-Host "Done. Binary: bin\proxypool.exe" -ForegroundColor Green
Write-Host "Run with:    .\start.ps1" -ForegroundColor Green
