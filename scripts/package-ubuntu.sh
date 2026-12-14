#!/usr/bin/env bash
# Build separate local packages so the existing architecture-independent client
# can still be installed without running a Hub or granting Worker access.
set -euo pipefail
cd "$(dirname "$0")/.."
code=$1
out=$(cd "$2" && pwd)
[[ "$code" =~ ^[1-9][0-9]*$ ]]
tmp=$(mktemp -d "$out/.ubuntu.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
unzip -q "$out/AgentTether-Setup.zip" 'AgentTether-Setup/hub-native/web/*' \
  'AgentTether-Setup/hub-native/AgentTether-Windows-x64.zip' \
  'AgentTether-Setup/hub-native/agenttether-hub-linux-*' -d "$tmp"
AGENTTETHER_WORKER_OUTPUT_DIR="$tmp/workers" AGENTTETHER_BUILD_VERSION="0.3.$code" \
  bash scripts/build-workers.sh linux/amd64 linux/arm64
pkg="$tmp/pkg"
app="$pkg/usr/lib/agenttether-local"
assets="$tmp/AgentTether-Setup/hub-native"
mkdir -p "$pkg/DEBIAN" "$pkg/usr/share/applications" "$pkg/usr/share/pixmaps" \
  "$pkg/usr/share/doc/agenttether-local" "$app/hub-native" "$app/workers"
cp -R "$assets/web" "$assets/AgentTether-Windows-x64.zip" "$app/hub-native/"
cp scripts/quick-start.command "$app/start"
cp LICENSE "$pkg/usr/share/doc/agenttether-local/copyright"
cp cmd/agenttether-desktop/icon.png "$pkg/usr/share/pixmaps/agenttether-local.png"
cat > "$pkg/usr/share/applications/agenttether-local.desktop" <<'DESKTOP'
[Desktop Entry]
Type=Application
Name=AgentTether Local
Exec=/usr/lib/agenttether-local/start
Icon=agenttether-local
Terminal=true
Categories=Development;Network;
DESKTOP
for arch in amd64 arm64; do
  cat > "$pkg/DEBIAN/control" <<CONTROL
Package: agenttether-local
Version: 0.3.$code
Architecture: $arch
Maintainer: tangfs <tangfengsh@qq.com>
Depends: bash, ca-certificates, curl, lsof, python3, xdg-utils, gnome-keyring
Description: AgentTether local Hub and foreground Worker for Ubuntu desktops
CONTROL
  hub=agenttether-hub-linux-$arch
  worker=agenttether-worker-linux-$arch
  cp "$assets/$hub" "$app/hub-native/"
  cp "$tmp/workers/$worker" "$app/workers/"
  chmod -R u=rwX,go=rX "$pkg"
  chmod 755 "$app/start" "$app/hub-native/$hub" "$app/workers/$worker"
  docker run --rm --network none -v "$tmp:/work" ubuntu:24.04 \
    dpkg-deb --root-owner-group -Zgzip --build /work/pkg /work/local.deb
  mv "$tmp/local.deb" "$out/AgentTether-Start-Ubuntu-$arch-$code.deb"
  rm "$app/hub-native/$hub" "$app/workers/$worker"
done
