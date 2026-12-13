#!/usr/bin/env bash
# Package the three console clients separately from the Hub and Worker installer.
set -euo pipefail
cd "$(dirname "$0")/.."
code=$1
out=$(cd "$2" && pwd)
[[ "$code" =~ ^[1-9][0-9]{0,4}$ && "$code" -le 65535 ]]
tmp=$(mktemp -d "$out/.desktops.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
version=0.1.$code
AGENTTETHER_DESKTOP_VERSION="$version" bash scripts/package-windows-desktop.sh https://localhost:8443
for exe in AgentTether.exe AgentTether-arm64.exe; do
  unzip -tq dist/AgentTether-Windows-Desktop.zip "AgentTether-Windows-Desktop/$exe"
done
cp dist/AgentTether-Windows-Desktop.zip "$out/AgentTether-Windows-$code.zip"

icon=cmd/agenttether-desktop/icon.png
app="$tmp/AgentTether.app/Contents"
mkdir -p "$app/MacOS" "$app/Resources" "$tmp/AppIcon.iconset"
for size in 16 32 128 256 512; do
  sips -z "$size" "$size" "$icon" --out "$tmp/AppIcon.iconset/icon_${size}x$size.png" >/dev/null
  sips -z "$((size*2))" "$((size*2))" "$icon" --out "$tmp/AppIcon.iconset/icon_${size}x$size@2x.png" >/dev/null
done
iconutil -c icns "$tmp/AppIcon.iconset" -o "$app/Resources/AppIcon.icns"
cat >"$app/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.agenttether.desktop</string>
<key>CFBundleName</key><string>AgentTether</string>
<key>CFBundleExecutable</key><string>AgentTether</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleIconFile</key><string>AppIcon</string>
<key>CFBundleVersion</key><string>$code</string>
<key>CFBundleShortVersionString</key><string>$version</string>
<key>LSMinimumSystemVersion</key><string>13.0</string>
<key>NSHighResolutionCapable</key><true/>
</dict></plist>
PLIST
for arch in arm64 x86_64; do
  swiftc -swift-version 6 -O -target "$arch-apple-macosx13.0" desktop/main.swift -o "$tmp/$arch"
done
lipo -create "$tmp/arm64" "$tmp/x86_64" -output "$app/MacOS/AgentTether"
lipo "$app/MacOS/AgentTether" -verify_arch x86_64 arm64
codesign --force --sign - --timestamp=none "$tmp/AgentTether.app"
codesign --verify --strict --deep "$tmp/AgentTether.app"
"$app/MacOS/AgentTether" --self-test
(cd "$tmp" && zip -qr "AgentTether-macOS-$code.zip" AgentTether.app)
mv "$tmp/AgentTether-macOS-$code.zip" "$out/"

pkg="$tmp/pkg"
mkdir -p "$pkg/DEBIAN" "$pkg/usr/bin" "$pkg/usr/share/applications" "$pkg/usr/share/pixmaps" "$pkg/usr/share/doc/agenttether-desktop"
cat > "$pkg/DEBIAN/control" <<CONTROL
Package: agenttether-desktop
Version: $version
Architecture: all
Maintainer: tangfs <tangfengsh@qq.com>
Depends: python3 (>= 3.9), python3-gi, gir1.2-gtk-3.0, gir1.2-webkit2-4.1, ca-certificates
Description: AgentTether desktop console for an HTTPS Hub
CONTROL
cat > "$pkg/usr/share/applications/agenttether.desktop" <<'LAUNCHER'
[Desktop Entry]
Type=Application
Name=AgentTether
Exec=agenttether-desktop
Icon=agenttether
Terminal=false
Categories=Development;Network;
LAUNCHER
cp LICENSE "$pkg/usr/share/doc/agenttether-desktop/copyright"
cp "$icon" "$pkg/usr/share/pixmaps/agenttether.png"
cp desktop/linux.py "$pkg/usr/bin/agenttether-desktop"
chmod -R u=rwX,go=rX "$pkg"
chmod 755 "$pkg/usr/bin/agenttether-desktop"
docker run --rm --network none -v "$tmp:/work" ubuntu:24.04 dpkg-deb --root-owner-group --build /work/pkg /work/client.deb
mv "$tmp/client.deb" "$out/AgentTether-Linux-$code.deb"
