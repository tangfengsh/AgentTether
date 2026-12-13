#!/usr/bin/env bash
set -euo pipefail

# Run from the source root. Reuse the web console and Worker download built
# into the matching image so a native installation serves identical assets.
assets=$1
image=$2
platform=$3
shift 3
mkdir -p "$assets/web"
container=$(docker create --platform "$platform" "$image")
trap 'docker rm "$container" >/dev/null' EXIT
docker cp "$container:/usr/share/agenttether/web/." "$assets/web/"
docker cp "$container:/usr/share/agenttether/installers/AgentTether-Windows-x64.zip" "$assets/"

ldflags="-s -w"
if [[ -n ${AGENTTETHER_PRIMARY_RELEASE_PUBLIC_KEY:-} ]]; then
  ldflags+=" -X agenttether/internal/protocol.PrimaryReleaseKey=$AGENTTETHER_PRIMARY_RELEASE_PUBLIC_KEY"
fi
if [[ -n ${AGENTTETHER_BUILD_VERSION:-} ]]; then
  ldflags+=" -X agenttether/internal/protocol.ReleaseVersion=$AGENTTETHER_BUILD_VERSION"
fi
for target in "$@"; do
  os=${target%/*}
  arch=${target#*/}
  binary="$assets/agenttether-hub-$os-$arch"
  if [[ $os == windows ]]; then binary+=.exe; fi
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "$ldflags" -o "$binary" ./cmd/agenttether-hub
done
