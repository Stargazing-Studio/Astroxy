# ProxyPool launcher: builds if needed, then runs the server.
# Usage:
#   .\start.ps1                 # build (if stale) + run with configs\config.yaml
#   .\start.ps1 -NoBuild        # skip the build, run the existing binary
#   .\start.ps1 -Config path\to\config.yaml
#   .\start.ps1 -BuildOnly      # just build, don't run

[CmdletBinding()]
param(
    [string]$Config = "configs\config.yaml",
    [switch]$NoBuild,
    [switch]$BuildOnly
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $root

$exe = "$root\bin\proxypool.exe"
$cfgPath = (Resolve-Path -LiteralPath $Config -ErrorAction SilentlyContinue)
if (-not $cfgPath) { throw "Config not found: $Config" }

# Build when the binary is missing, or when not explicitly skipped.
$needBuild = -not $NoBuild -and -not (Test-Path $exe)
if ($BuildOnly) { $needBuild = $true }

if ($needBuild) {
    & "$root\build.ps1"
    if ($LASTEXITCODE -ne 0) { throw "build failed (exit $LASTEXITCODE)" }
}

if ($BuildOnly) {
    Write-Host "Built: $exe" -ForegroundColor Green
    return
}

# Ensure the data dir exists so the bbolt store opens cleanly on first run.
$dataDir = "$root\data"
if (-not (Test-Path $dataDir)) { New-Item -ItemType Directory $dataDir | Out-Null }

Write-Host "Starting ProxyPool with $cfgPath" -ForegroundColor Cyan
& $exe -config $cfgPath
