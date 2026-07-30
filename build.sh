#!/usr/bin/env bash
# ProxyPool one-shot build: Next.js frontend -> embed dir -> Go dist binary.
# Produces bin/proxypool with the SPA embedded. Re-runnable.
#
# Usage: ./build.sh            # full build
#        ./build.sh --skip-web # reuse existing web/out, rebuild Go only
set -euo pipefail

cd "$(dirname "$0")"
SKIP_WEB=0
for arg in "$@"; do
  case "$arg" in
    --skip-web) SKIP_WEB=1 ;;
    *) echo "unknown arg: $arg" >&2; exit 2 ;;
  esac
done

# --- 1. Frontend static export -> web/out --------------------------------
if [ "$SKIP_WEB" -ne 1 ]; then
  echo "==> Building frontend (npm ci + next build)"
  ( cd web && npm ci --no-audit --no-fund && npm run build )
elif [ ! -d web/out ]; then
  echo "--skip-web set but web/out is missing. Run the full build first." >&2
  exit 1
fi

# --- 2. Mirror web/out -> internal/web/dist ------------------------------
echo "==> Mirroring web/out -> internal/web/dist"
rm -rf internal/web/dist
mkdir -p internal/web/dist
cp -r web/out/. internal/web/dist/

# --- 3. Go build with the dist tag ---------------------------------------
echo "==> Building Go binary (tags: dist)"
mkdir -p bin
go build -tags dist -o bin/proxypool ./cmd/proxypool

echo ""
echo "Done. Binary: bin/proxypool"
echo "Run with:    ./start.sh"
