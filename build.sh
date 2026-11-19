#!/usr/bin/env bash
# Astroxy one-shot build: Next.js frontend -> embed dir -> Go dist binary.
# Produces bin/astroxy with the SPA embedded. Re-runnable.
#
# Usage: ./build.sh            # full build
#        ./build.sh --skip-web # reuse existing web/out, rebuild Go only
set -euo pipefail

cd "$(dirname "$0")"
SKIP_WEB=0
VERSION="${VERSION:-0.2.0-dev}"
if [[ ! "$VERSION" =~ ^[A-Za-z0-9][A-Za-z0-9._+-]*$ ]]; then
  echo 'Invalid VERSION' >&2
  exit 2
fi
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
if [ ! -f web/out/index.html ]; then
  echo "web/out/index.html is missing. Run a successful frontend build first." >&2
  exit 1
fi

# --- 2. Mirror web/out -> internal/web/dist ------------------------------
echo "==> Mirroring web/out -> internal/web/dist"
mkdir -p internal/web/dist
find internal/web/dist -mindepth 1 -maxdepth 1 ! -name .gitkeep -exec rm -rf -- {} +
cp -r web/out/. internal/web/dist/

# --- 3. Go build with the dist tag ---------------------------------------
echo "==> Building Go binary (tags: dist)"
mkdir -p bin
revision="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
go build -tags dist -trimpath \
  -ldflags "-s -w -X main.version=$VERSION -X github.com/Stargazing-Studio/Astroxy/internal/api.version=$VERSION -X github.com/Stargazing-Studio/Astroxy/internal/api.build=$revision" \
  -o bin/astroxy ./cmd/astroxy

echo ""
echo "Done. Binary: bin/astroxy"
echo "Run with:    ./start.sh"
