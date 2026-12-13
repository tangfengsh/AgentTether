#!/usr/bin/env bash
set -euo pipefail
umask 077

fail() {
  printf '%s\n' "$*" >&2
  exit 1
}

root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
case $(uname -s) in
  Darwin) platform=darwin ;;
  Linux)
    command -v wslpath >/dev/null || fail "Worker installation requires macOS or Windows."
    platform=windows
    ;;
  *) fail "Worker installation requires macOS or Windows." ;;
esac
case $(uname -m) in
  arm64|aarch64) arch=arm64 ;;
  x86_64) arch=amd64 ;;
  *) fail "Worker installation supports arm64 and x64." ;;
esac
filename="agenttether-worker-$platform-$arch"
if [[ $platform == windows ]]; then
  filename+=.exe
fi
worker="$root/workers/$filename"
if [[ ! -f $worker ]]; then
  [[ -f $root/go.mod ]] || fail "The Worker binary is missing. Extract the full installation package."
  command -v go >/dev/null || fail "Install Go to build from source, or use the AgentTether setup ZIP."
  if [[ ${1:-} == --check ]]; then
    exit 0
  fi
  mkdir -p "$root/dist"
  temp=$(mktemp -d "$root/dist/.worker-setup.XXXXXX")
  trap 'rm -rf -- "$temp"' EXIT
  printf 'Building the native Worker for %s/%s...\n' "$platform" "$arch"
  AGENTTETHER_WORKER_OUTPUT_DIR="$temp" "$root/scripts/build-workers.sh" "$platform/$arch"
  worker="$temp/$filename"
fi
if [[ ${1:-} == --check ]]; then
  exit 0
fi
[[ -x $worker ]] || chmod u+x "$worker"

if [[ $platform == windows && -t 0 ]]; then
  # WSL can supply a pipe as standard input to Windows executables.
  IFS= read -r -s -e -p 'Paste the Worker installation command (Enter to reuse existing pairing): ' input
  printf '\n' >&2
  printf '%s\n' "$input" | "$worker" setup "$@"
else
  "$worker" setup "$@"
fi
