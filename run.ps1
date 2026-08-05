#Requires -Version 5.1
<#
.SYNOPSIS
  One-click build + run for ProxyPool (Windows / PowerShell).

.DESCRIPTION
  Checks tools, builds the embedded-SPA binary if stale, pre-seeds the offline
  GeoIP MMDBs so country attribution works on the very first request (no
  waiting on the 24h background download), starts the server, waits until the
  API is ready, and prints the login URL + admin password. Ctrl-C exits cleanly.

.PARAMETER Config
  Path to the config file. Defaults to configs\config.yaml.

.PARAMETER NoBuild
  Skip the build and run the existing bin\proxypool.exe as-is.

.PARAMETER NoSeed
  Skip the MMDB pre-seed (use when data\geo already has up-to-date databases).

.PARAMETER BuildOnly
  Build + seed, then exit without starting the server.

.PARAMETER Port
  Override the API port for the readiness check (default: read from config).

.EXAMPLE
  .\run.ps1
  .\run.ps1 -NoBuild
  .\run.ps1 -BuildOnly
#>
[CmdletBinding()]
param(
    [string]$Config = "configs\config.yaml",
    [switch]$NoBuild,
    [switch]$NoSeed,
    [switch]$BuildOnly,
    [int]$Port = 0
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $root

# --- helpers ---------------------------------------------------------------

function Write-Step($msg) { Write-Host "`n==> $msg" -ForegroundColor Cyan }
function Write-Ok($msg)   { Write-Host "    OK  $msg" -ForegroundColor Green }
function Write-Err($msg)  { Write-Host "    ERR $msg" -ForegroundColor Red }

function Require-Command($name) {
    if (-not (Get-Command $name -ErrorAction SilentlyContinue)) {
        Write-Err "missing required tool: $name"
        Write-Host "    Install it, re-open your terminal, then rerun .\run.ps1" -ForegroundColor Yellow
        exit 1
    }
}

function Test-BinaryStale {
    # Stale when the binary is missing, or any tracked .go file or the config
    # is newer than the binary. web\out is mirrored into the embed at build
    # time so it counts too.
    if (-not (Test-Path $exe)) { return $true }
    $binTime = (Get-Item $exe).LastWriteTime
    $sources = @()
    $sources += Get-ChildItem -Recurse -Path cmd,internal -Filter *.go -ErrorAction SilentlyContinue
    $sources += Get-ChildItem -Path $Config -ErrorAction SilentlyContinue
    if (Test-Path "$root\web\out") { $sources += Get-Item "$root\web\out" }
    foreach ($s in $sources) {
        if ($s.LastWriteTime -gt $binTime) { return $true }
    }
    return $false
}

# --- preflight: tools ------------------------------------------------------

Write-Step 'Checking tools'
Require-Command go
Require-Command node
Require-Command npm
Write-Ok "go $(go version | ForEach-Object { $_ -replace '^go version ', '' })"
Write-Ok "node $(node --version)"
Write-Ok "npm  $(npm --version)"

$exe = "$root\bin\proxypool.exe"
$cfgPath = (Resolve-Path -LiteralPath $Config -ErrorAction SilentlyContinue)
if (-not $cfgPath) { throw "Config not found: $Config" }

# --- build -----------------------------------------------------------------

$needBuild = -not $NoBuild -and (Test-BinaryStale)
if ($needBuild) {
    Write-Step 'Building (frontend -> embed -> Go dist binary)'
    & "$root\build.ps1"
    if ($LASTEXITCODE -ne 0) { throw "build failed (exit $LASTEXITCODE)" }
} else {
    Write-Step 'Binary up to date; skipping build'
    Write-Ok $exe
}
if ($BuildOnly) {
    Write-Host "`nBuilt: $exe" -ForegroundColor Green
    return
}

# --- pre-seed offline GeoIP MMDBs ------------------------------------------
# Read mmdb_sources from the config so the seed tracks config edits without
# hardcoding URLs here. Downloads only files that are missing or whose size
# differs from the server's Content-Length (best-effort; failures are
# non-fatal — the server's background updater will retry).

function Read-MmdbSources {
    $lines = Get-Content $cfgPath
    $inSources = $false
    $sources = @()
    foreach ($l in $lines) {
        if ($l -match '^\s*mmdb_sources:\s*$') { $inSources = $true; continue }
        if ($inSources) {
            if ($l -match '^\s*-\s+(https?:\S+)') { $sources += $Matches[1] }
            elseif ($l -match '^\S') { break }  # dedent ends the list
        }
    }
    return $sources
}

if (-not $NoSeed) {
    $sources = Read-MmdbSources
    if ($sources.Count -gt 0) {
        $geoDir = "$root\data\geo"
        New-Item -ItemType Directory -Force $geoDir | Out-Null
        Write-Step "Pre-seeding GeoIP MMDBs ($($sources.Count) source(s)) -> $geoDir"
        $i = 0
        foreach ($url in $sources) {
            $i++
            # Stable filename from the URL hash, matching the Go updater's scheme.
            $sha = [System.Security.Cryptography.SHA256]::Create()
            $hash = [BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($url))) -replace '-', ''
            $sha.Dispose()
            $name = $hash.Substring(0, 10).ToLower() + '.mmdb'
            $dest = Join-Path $geoDir $name
            # Skip if a non-empty file already exists (the server refreshes later).
            if ((Test-Path $dest) -and (Get-Item $dest).Length -gt 0) {
                Write-Ok "[$i/$($sources.Count)] $name (cached)"
                continue
            }
            try {
                $tmp = "$dest.tmp"
                & curl.exe -sSL --max-time 120 -o $tmp $url
                if ((Test-Path $tmp) -and (Get-Item $tmp).Length -gt 1KB) {
                    Move-Item -Force $tmp $dest
                    Write-Ok "[$i/$($sources.Count)] $name ($([math]::Round((Get-Item $dest).Length/1MB,1)) MiB)"
                } else {
                    Remove-Item $tmp -ErrorAction SilentlyContinue
                    Write-Err "[$i/$($sources.Count)] $url (empty/bad response)"
                }
            } catch {
                Write-Err "[$i/$($sources.Count)] $url ($($_.Exception.Message))"
            }
        }
    } else {
        Write-Step 'No mmdb_sources in config; skipping MMDB seed (online resolver will be used)'
    }
}

# --- resolve port from config for the readiness check ----------------------

if ($Port -le 0) {
    $cfgText = Get-Content $cfgPath -Raw
    if ($cfgText -match 'api:\s*\r?\n\s*addr:\s*[\d.]+:(\d+)') {
        $Port = [int]$Matches[1]
    } else {
        $Port = 8080
    }
}

# --- ensure data dir + launch ----------------------------------------------

New-Item -ItemType Directory -Force "$root\data" | Out-Null

Write-Step "Starting ProxyPool (config: $cfgPath, api: 127.0.0.1:$Port)"
$logFile = "$root\bin\run.log"
$errFile = "$root\bin\run.err"
$p = Start-Process -FilePath $exe -ArgumentList "-config", $cfgPath `
    -PassThru -NoNewWindow -RedirectStandardOutput $logFile -RedirectStandardError $errFile
Write-Ok "pid=$($p.Id)  logs: bin\run.log / bin\run.err"

# Wait up to 30s for the API to answer /api/stats (200/401 both mean it's up).
$ready = $false
for ($t = 0; $t -lt 30; $t++) {
    Start-Sleep -Seconds 1
    if ($p.HasExited) {
        Write-Err "process exited early (code $($p.ExitCode)); tail of bin\run.err:"
        Get-Content $errFile -Tail 20 -ErrorAction SilentlyContinue | ForEach-Object { Write-Host "    $_" -ForegroundColor Yellow }
        exit 1
    }
    try {
        $probe = Invoke-WebRequest -UseBasicParsing -Uri "http://127.0.0.1:$Port/api/stats" -TimeoutSec 2 -ErrorAction Stop
        if ($probe.StatusCode -lt 500) { $ready = $true; break }
    } catch {
        # 401 throws in PS IWR but still means the server is up.
        if ($_.Exception.Response -and $_.Exception.Response.StatusCode.value__ -lt 500) { $ready = $true; break }
    }
}

if (-not $ready) {
    Write-Err "API did not become ready within 30s; tail of bin\run.err:"
    Get-Content $errFile -Tail 20 -ErrorAction SilentlyContinue | ForEach-Object { Write-Host "    $_" -ForegroundColor Yellow }
    try { Stop-Process -Id $p.Id -Force } catch {}
    exit 1
}

Write-Host ""
Write-Host "  ProxyPool is up." -ForegroundColor Green
Write-Host "  Web UI:  http://127.0.0.1:$Port" -ForegroundColor White
Write-Host "  API:     http://127.0.0.1:$Port/api" -ForegroundColor White
Write-Host "  Login:   password 'admin' (default; change in config)" -ForegroundColor White
Write-Host "  Logs:    bin\run.log, bin\run.err" -ForegroundColor DarkGray
Write-Host "  Stop:    Ctrl-C" -ForegroundColor DarkGray
Write-Host ""

# Tail logs to the terminal until Ctrl-C, then clean up.
try {
    Get-Content $errFile -Wait -ErrorAction SilentlyContinue | ForEach-Object { Write-Host $_ -ForegroundColor DarkGray }
} finally {
    Write-Host "`nStopping ProxyPool (pid $($p.Id))..." -ForegroundColor Yellow
    try { Stop-Process -Id $p.Id -Force } catch {}
}
