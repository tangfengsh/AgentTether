#!/usr/bin/env bash
set -euo pipefail
umask 077

if [[ $# -lt 1 || $# -gt 2 || ! $1 =~ ^https://([a-zA-Z0-9.-]+|\[[a-fA-F0-9:]+\])(:[0-9]+)?/?$ ]]; then
  printf 'Usage: package-windows-desktop.sh https://hub.example.com[:port] [SERVER_CERTIFICATE_PEM]\n' >&2
  exit 1
fi

if [[ $# == 2 ]]; then
  certificate=$(openssl x509 -in "$2" -outform PEM)
fi
repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
cd "$repo"
version=${AGENTTETHER_DESKTOP_VERSION:-0.1.4}
release_key=${AGENTTETHER_DESKTOP_RELEASE_PUBLIC_KEY:-}
if [[ ! $version =~ ^(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})$ ]] ||
   [[ -n $release_key && ! $release_key =~ ^[A-Za-z0-9_-]{43}$ ]]; then
  printf 'Invalid desktop version or release public key.\n' >&2
  exit 1
fi
desktop_flags="-s -w -H=windowsgui -X main.desktopVersion=$version -X main.desktopReleaseKey=$release_key"
repair_flags="-s -w -X main.desktopVersion=$version -X main.desktopReleaseKey=$release_key -X main.desktopRepair=true"
mkdir -p dist
stage=$(mktemp -d "$repo/dist/.windows-desktop.XXXXXX")
trap 'rm -rf -- "$stage"' EXIT
bundle="$stage/AgentTether-Windows-Desktop"
launcher="$stage/launcher"
mkdir "$bundle" "$launcher"

cp cmd/agenttether-desktop/*.go cmd/agenttether-desktop/voice.js cmd/agenttether-desktop/hubs.js cmd/agenttether-desktop/icon.png cmd/agenttether-desktop/winres.json "$launcher/"
(
  cd "$launcher"
  go run github.com/tc-hib/go-winres@v0.3.3 make --in winres.json --arch 386,amd64,arm64 --file-version "$version.0" --product-version "$version.0"
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="$desktop_flags" -o "$bundle/AgentTether.exe" .
  CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -trimpath -ldflags="$desktop_flags" -o "$bundle/AgentTether-arm64.exe" .
  if [[ -n $release_key ]]; then
    CGO_ENABLED=0 GOOS=windows GOARCH=386 go build -trimpath -ldflags="$repair_flags" -o "$stage/AgentTether-Upgrade.exe" .
  fi
)
printf '%s\r\n' "${1%/}" > "$bundle/hub-url.txt"
if [[ $# == 2 ]]; then
  printf '%s\n' "$certificate" > "$bundle/hub-cert.pem"
fi
cat > "$stage/README.txt" <<'EOF'
AgentTether for Windows

Extract the entire folder. Run AgentTether.exe on x64 Windows or
AgentTether-arm64.exe on ARM64 Windows. Keep hub-url.txt next to the executable.
The app opens maximized using Microsoft WebView2 Runtime. On a Hub with desktop
pairing, open Settings → Pair the desktop app in a signed-in Hub management
page. Copy the one-time link, paste it into the desktop app and confirm sign-in.
The desktop app remembers that login. The Hub management address also supports
password login. The public mobile address uses mobile QR sign-in.
Choose the current space at the top right to switch or create spaces.
Add or rename Hubs in Settings → Manage saved Hubs. Click the Hub name next to
AgentTether or press Ctrl+Shift+H to switch. Restarting reopens the last Hub.
If the page is unavailable, press Alt+Space and choose 切换到其他 Hub.
If supplied, keep hub-cert.pem with hub-url.txt for the private Hub connection.
If installation fails, download AgentTether-Upgrade.exe from Settings → Desktop,
close all desktop windows, run it and select the original app. For a manual
update, replace only the matching .exe. Keep hub-url.txt and hub-cert.pem.

解压整个文件夹。普通 Intel 或 AMD 电脑双击 AgentTether.exe，ARM64 电脑双击
AgentTether-arm64.exe。请让 hub-url.txt 和程序放在一起。
桌面版打开时自动最大化。首次连接时，在已登录且支持桌面配对的 Hub 管理网页中
打开「设置 → 配对桌面版」，复制一次性链接并粘贴到桌面版确认登录。之后会记住登录。
Hub 管理地址也可使用密码登录。公网手机入口使用手机扫码登录。
打开后登录，点网页右上方当前空间名称，即可切换、创建或管理空间。
在「设置 → 管理 Hub 列表」添加或改名。点左上角 Hub 名称或按 Ctrl+Shift+H 切换。
重启后恢复上次使用的 Hub。页面打不开时，按 Alt+空格并选择「切换到其他 Hub」。
hub-url.txt 中的启动地址始终排在首位。
程序使用 Microsoft WebView2 Runtime 显示 Hub 界面。
如果包中包含 hub-cert.pem，请和 hub-url.txt 一起保留以便连接内网 Hub。
安装更新失败时，在「设置 → 桌面版」下载 AgentTether-Upgrade.exe。关闭所有桌面版
窗口后运行修复工具，选择原程序。手动更新时只替换对应的 .exe，保留原地址和证书。
EOF
# UTF-8 with a BOM and CRLF keeps both languages readable in Windows editors.
{ printf '\357\273\277'; sed 's/$/\r/' "$stage/README.txt"; } > "$bundle/README.txt"

cd "$stage"
zip -qr AgentTether-Windows-Desktop.zip AgentTether-Windows-Desktop
mv -f AgentTether-Windows-Desktop.zip "$repo/dist/AgentTether-Windows-Desktop.zip"
printf '%s\n' "$repo/dist/AgentTether-Windows-Desktop.zip"
if [[ -f AgentTether-Upgrade.exe ]]; then
  mv -f AgentTether-Upgrade.exe "$repo/dist/AgentTether-Upgrade.exe"
  printf '%s\n' "$repo/dist/AgentTether-Upgrade.exe"
fi
