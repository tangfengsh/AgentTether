#!/bin/bash
# Run a private, foreground Hub and Worker. Do not change an installed service.
set -euo pipefail
umask 077
export PATH="/usr/bin:/bin:/usr/sbin:/sbin:$PATH"
cd "$(dirname "$0")"
case "$(uname -s)" in
  Darwin)
    platform=darwin
    root="$HOME/Library/Application Support/AgentTetherQuickStart"
    browser=open
    pairingCode() { plutil -extract code raw -o - -; }
    ;;
  Linux)
    if [[ $EUID == 0 || -z ${DBUS_SESSION_BUS_ADDRESS:-} ]]; then
      echo "Launch as a regular user from an Ubuntu desktop session with an unlocked keyring." >&2
      exit 1
    fi
    platform=linux
    root="${XDG_DATA_HOME:-$HOME/.local/share}/AgentTetherQuickStart"
    browser=xdg-open
    pairingCode() { python3 -I -c 'import json,sys; print(json.load(sys.stdin)["code"])'; }
    ;;
  *) echo "Requires macOS or Linux." >&2; exit 1 ;;
esac
case "$(uname -m)" in
  arm64|aarch64) arch=arm64 ;;
  x86_64) arch=amd64 ;;
  *) echo "Requires ARM64 or x86-64." >&2; exit 1 ;;
esac
hub="hub-native/agenttether-hub-$platform-$arch"
worker="workers/agenttether-worker-$platform-$arch"
state="$root/data"
ca="$state/admin-tls/root.crt"
url=https://localhost:19443
if [[ ! -x "$hub" || ! -x "$worker" ]]; then
  echo "Extract the entire ZIP before running Start.command." >&2
  exit 1
fi
if lsof -nP -iTCP:19443 -sTCP:LISTEN >/dev/null; then
  echo "Port 19443 is already in use. Check the existing Hub window." >&2
  exit 1
fi
mkdir -p "$root"
if [[ -f "$state/hub.env" ]] && ! grep -Fxq 'AGENTTETHER_LISTEN=127.0.0.1:19443' "$state/hub.env"; then
  echo "This launcher only supports a local Hub on port 19443." >&2
  exit 1
fi
for variable in "${!AGENTTETHER_@}"; do unset "$variable"; done
cleanup() {
  if [[ -n ${jar:-} ]]; then rm -f "$jar"; fi
  for pid in "${worker_pid:-}" "${hub_pid:-}"; do
    if [[ -n "$pid" ]]; then kill "$pid" 2>/dev/null || true; fi
  done
  wait || true
}
trap cleanup EXIT
trap 'exit 0' INT HUP TERM

"$hub" local -port 19443 -dir "$state" &
hub_pid=$!
request() {
  curl -q --silent --show-error --fail --max-time 5 --noproxy '*' --cacert "$ca" "$@"
}
for ((i=0; i<120; i++)); do
  kill -0 "$hub_pid" 2>/dev/null || { echo "Hub startup failed." >&2; exit 1; }
  if [[ -s "$ca" ]] && lsof -nP -a -p "$hub_pid" -iTCP@127.0.0.1:19443 -sTCP:LISTEN >/dev/null &&
      request "$url/" >/dev/null 2>&1; then break; fi
  sleep 0.25
done
if (( i == 120 )); then echo "Hub startup timed out." >&2; exit 1; fi

# Pair once. A failed enrollment can leave a config, so record success separately.
if [[ ! -f "$root/paired" ]]; then
  jar=$(mktemp "$root/session.XXXXXXXX")
  post() {
    request -H "Origin: $url" -H 'Content-Type: application/json' -b "$jar" -c "$jar" \
      --data-binary @- "$url/v1/app/$1"
  }
  sed -n 's/^AGENTTETHER_ADMIN_TOKEN=\([A-Za-z0-9_-]*\)$/{"token":"\1"}/p' "$state/hub.env" |
    post login >/dev/null
  code=$(post worker-codes <<<'{}' | pairingCode)
  post logout <<<'{}' >/dev/null
  rm -f "$jar"
  unset jar
  echo "正在配对本机 Worker。如果系统提示，请确认钥匙串访问。"
  echo "Pairing this computer. Check for a Keychain prompt if this takes a while."
  "$worker" pair -config "$root/worker.json" -hub "$url" -tls-cert "$ca" <<<"$code" &
  worker_pid=$!
  unset code
  wait "$worker_pid"
  unset worker_pid
  touch "$root/paired"
fi
"$worker" run -config "$root/worker.json" &
worker_pid=$!
echo "本机控制台 / Local console    $url"
echo "管理员令牌 / Admin token     $state/hub.env"
echo "本机证书 / Local CA         $ca"
echo "保留本窗口，按 Ctrl+C 停止本机 Hub 和 Worker。Keep this window open. Ctrl+C stops both."
if [[ -t 0 ]]; then "$browser" "$url" || echo "Open $url in your browser."; fi
while kill -0 "$hub_pid" 2>/dev/null && kill -0 "$worker_pid" 2>/dev/null; do sleep 1; done
echo "Hub or Worker stopped. See the error above." >&2
exit 1
