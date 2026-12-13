#!/usr/bin/env bash
set -euo pipefail

root=$(cd -- "$(dirname -- "$0")" && pwd -P)

usage() {
  cat <<'EOF'
Usage
  ./install.sh hub [local|public PHONE_DOMAIN [WORKER_DOMAIN]]
  ./install.sh hub native [-dir DIRECTORY] [-port PORT]
  ./install.sh hub tailscale
  ./install.sh hub relay PHONE_DOMAIN
  ./install.sh hub connect RELAY_INVITE_FILE
  ./install.sh worker
  ./install.sh dual-hub [install [--hub-only] [EXISTING_HUB_FILE [PUBLIC_DOMAIN [WORKER_DOMAIN]]]]
  ./install.sh dual-hub prepare [COMPOSE_PROJECT]
  ./install.sh dual-hub join PRIMARY_HTTPS_URL [COMPOSE_PROJECT]
  ./install.sh dual-hub activate ACTIVATION_FILE [COMPOSE_PROJECT]
  ./install.sh dual-hub package [COMPOSE_PROJECT]
EOF
}

case "${1:-}" in
  hub)
    shift
    case "${1:-}" in
      native)
        shift
        case "$(uname -s)" in Linux) os=linux ;; Darwin) os=darwin ;; *) echo 'Use the Windows native .exe in hub-native.' >&2; exit 1 ;; esac
        case "$(uname -m)" in x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; *) echo 'Unsupported CPU.' >&2; exit 1 ;; esac
        binary="$root/hub-native/agenttether-hub-$os-$arch"
        [[ -x $binary ]] || { echo 'Extract AgentTether-Setup.zip to use the native launcher.' >&2; exit 1; }
        cd "$root"
        exec "$binary" local "$@"
        ;;
      tailscale) shift; exec "$root/scripts/tailscale-hub.sh" "$@" ;;
    esac
    exec bash "$root/scripts/self-host.sh" "$@"
    ;;
  worker)
    [[ $# == 1 ]] || { usage >&2; exit 1; }
    exec "$root/scripts/install-worker.sh"
    ;;
  dual-hub)
    shift
    if [[ $# == 0 ]]; then
      set -- install
    fi
    exec "$root/scripts/dual-hub.sh" "$@"
    ;;
  -h|--help|help|'') usage ;;
  *) usage >&2; exit 1 ;;
esac
