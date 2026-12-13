#!/usr/bin/env bash
set -euo pipefail
umask 077

if [[ $# != 1 || ! $1 =~ ^[a-zA-Z0-9][a-zA-Z0-9._:/@-]*$ ]]; then
  printf 'Usage: package-release.sh HUB_IMAGE\n' >&2
  exit 1
fi

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
cd "$repo"
mkdir -p dist
stage=$(mktemp -d "$repo/dist/.release.XXXXXX")
trap 'rm -rf -- "$stage"' EXIT
bundle="$stage/AgentTether-Setup"
mkdir -p "$bundle/scripts"
cp LICENSE compose*.yaml README*.md install.sh Install-Local-Hub.cmd Install-Local-Hub.command Install-Dual-Hub.cmd Install-Dual-Hub.command Install-Worker.cmd Install-Primary-Hub.cmd "$bundle/"
cp scripts/self-host.sh scripts/tailscale-hub.sh scripts/dual-hub.sh scripts/install-worker.sh scripts/install-primary-hub.ps1 "$bundle/scripts/"
if [[ -n ${AGENTTETHER_BETA_CONTEXT:-} ]]; then
  # Only the clean build context archived by publish-beta.py goes in the ZIP.
  tar -xf "$AGENTTETHER_BETA_CONTEXT" -C "$bundle"
  sed "s/AGENTTETHER_BUILD_VERSION:-}/AGENTTETHER_BUILD_VERSION:-${AGENTTETHER_BUILD_VERSION:?}}/" compose.yaml > "$bundle/compose.yaml"
else
  printf '%s\n' "$1" > "$bundle/hub-image"
fi
platform=$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}')
bash ./scripts/package-native-hubs.sh "$bundle/hub-native" "$1" "$platform" \
  linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64
AGENTTETHER_WORKER_OUTPUT_DIR="$bundle/workers" ./scripts/build-workers.sh
cd "$stage"
zip -qr AgentTether-Setup.zip AgentTether-Setup
mv -f AgentTether-Setup.zip "$repo/dist/AgentTether-Setup.zip"
printf 'Installer: %s\n' "$repo/dist/AgentTether-Setup.zip"
