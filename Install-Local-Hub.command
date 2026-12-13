#!/usr/bin/env bash
set -eu
cd -- "$(dirname -- "$0")"
# A desktop shortcut must never repurpose a public or paired deployment.
state=${AGENTTETHER_SETUP_DIR:-"$PWD/.agenttether/hub"}
if [[ -f "$state/hub-pair.env" || -f "$state/external-proxy" || -f "$state/frpc.toml" ]] ||
   { [[ -f "$state/hub.env" ]] && ! grep -qx 'AGENTTETHER_MOBILE_WEB_URL=' "$state/hub.env"; }; then
  echo "This directory already has a different Hub setup. Use its original installation command." >&2
  exit 1
fi
export AGENTTETHER_SETUP_PRIVATE_IP=127.0.0.1
exec bash ./install.sh hub local
