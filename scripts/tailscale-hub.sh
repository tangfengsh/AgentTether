#!/usr/bin/env bash
set -euo pipefail
repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
[[ $# == 0 ]] || { echo 'Usage: ./install.sh hub tailscale' >&2; exit 1; }
# Serve uses the hostname assigned to this node by the tailnet.
domain=$(tailscale status --json | python3 -c '
import json, sys
node = json.load(sys.stdin)
if node.get("BackendState") != "Running" or not node.get("Self", {}).get("DNSName"):
    sys.exit("Join the tailnet and enable MagicDNS and HTTPS before installation.")
print(node["Self"]["DNSName"].rstrip(".").lower())
')
settings=${AGENTTETHER_SETUP_DIR:-"$repo/.agenttether/hub"}/hub.env
port=${AGENTTETHER_SETUP_PROXY_PORT:-}
if [[ -f $settings ]]; then
  previous=$(sed -n 's/^AGENTTETHER_MOBILE_WEB_URL=//p' "$settings")
  [[ $previous == "https://$domain" ]] || { echo "Keep the existing Hub address in $settings." >&2; exit 1; }
  port=${port:-$(sed -n 's/^AGENTTETHER_SETUP_PROXY_PORT=//p' "$settings")}
fi
target="http://127.0.0.1:${port:-18081}"
# Leave other Serve sites and public Funnel routes intact.
tailscale serve status --json | python3 -c '
import json, sys
config = json.load(sys.stdin) or {}
site, target = sys.argv[1] + ":443", sys.argv[2]
handlers = (config.get("Web") or {}).get(site, {}).get("Handlers", {})
tcp = (config.get("TCP") or {}).get("443")
if (config.get("AllowFunnel") or {}).get(site) or (tcp and
    (tcp != {"HTTPS": True} or handlers != {"/": {"Proxy": target}})):
    sys.exit("Tailscale port 443 already serves a different site. Keep its existing configuration.")
' "$domain" "$target"
AGENTTETHER_SETUP_EXTERNAL_PROXY=1 AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=443 \
  "$repo/scripts/self-host.sh" public "$domain" "$domain"
tailscale serve --bg --https=443 "$target"
printf 'Phone and Worker address (tailnet): https://%s\n' "$domain"
