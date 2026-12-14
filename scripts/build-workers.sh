#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
output=${AGENTTETHER_WORKER_OUTPUT_DIR:-dist}
mkdir -p "$output"
worker_ldflags=""
if [ -n "${AGENTTETHER_BUILD_VERSION:-}" ]; then
  worker_ldflags="-X agenttether/internal/protocol.ReleaseVersion=$AGENTTETHER_BUILD_VERSION"
fi
if [ -n "${AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY:-}" ]; then
  worker_ldflags="$worker_ldflags -X agenttether/internal/protocol.WorkerReleaseKey=$AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY"
fi
if [ "$#" -eq 0 ]; then
  set -- darwin/arm64 darwin/amd64 windows/amd64 windows/arm64
fi
for target do
  case "$target" in
    darwin/arm64|darwin/amd64|windows/amd64|windows/arm64|linux/amd64|linux/arm64) ;;
    *) printf 'Unsupported Worker target: %s\n' "$target" >&2; exit 1 ;;
  esac
  platform="${target%/*}"
  arch="${target#*/}"
  filename="$output/agenttether-worker-$platform-$arch"
  if [ "$platform" = windows ]; then
    filename="$filename.exe"
  fi
  CGO_ENABLED=0 GOOS="$platform" GOARCH="$arch" go build -trimpath -ldflags "$worker_ldflags" -o "$filename" ./cmd/agenttether-worker
done
