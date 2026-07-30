#!/usr/bin/env bash
# ProxyPool launcher: builds if needed, then runs the server.
# Usage:
#   ./start.sh                 # build (if stale) + run with configs/config.yaml
#   ./start.sh --no-build       # skip the build, run the existing binary
#   ./start.sh --config path/to/config.yaml
#   ./start.sh --build-only    # just build, don't run
set -euo pipefail

cd "$(dirname "$0")"

CONFIG="configs/config.yaml"
NO_BUILD=0
BUILD_ONLY=0
while [ $# -gt 0 ]; do
  case "$1" in
    --no-build)    NO_BUILD=1 ;;
    --build-only)  BUILD_ONLY=1 ;;
    --config)      CONFIG="$2"; shift ;;
    --config=*)    CONFIG="${1#--config=}" ;;
    *) echo "unknown arg: $1" >&2; exit 2 ;;
  esac
  shift
done

[ -f "$CONFIG" ] || { echo "Config not found: $CONFIG" >&2; exit 1; }

EXE="bin/proxypool"
NEED_BUILD=0
[ "$NO_BUILD" -eq 1 ] || [ -f "$EXE" ] || NEED_BUILD=1
[ "$BUILD_ONLY" -eq 1 ] && NEED_BUILD=1

if [ "$NEED_BUILD" -eq 1 ]; then
  ./build.sh
fi

if [ "$BUILD_ONLY" -eq 1 ]; then
  echo "Built: $EXE"; exit 0
fi

mkdir -p data
echo "Starting ProxyPool with $CONFIG"
exec "$EXE" -config "$CONFIG"
