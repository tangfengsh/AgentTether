#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'EOF'
Usage
  ./scripts/self-host.sh local
  ./scripts/self-host.sh public PHONE_DOMAIN [WORKER_DOMAIN]
  ./scripts/self-host.sh relay PHONE_DOMAIN
  ./scripts/self-host.sh connect RELAY_INVITE_FILE

Run local, public, or connect on a machine hosting a Hub.
Run relay on a public machine and transfer its relay.invite privately to the Hub.

Optional environment settings
  AGENTTETHER_SETUP_PRIVATE_IP    Bind the private console to localhost or a LAN IPv4
  AGENTTETHER_SETUP_ADMIN_PORT    Private HTTPS port, default 8443 (18443 with an external proxy)
  AGENTTETHER_SETUP_DIR           Directory for deployment settings
  AGENTTETHER_SETUP_PROJECT       Docker Compose project name
  AGENTTETHER_SETUP_PUBLIC_IP     IPv4 bind address for public traffic
  AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT   Public Hub HTTPS port, default 443
  AGENTTETHER_SETUP_PUBLIC_CERT         Public certificate chain in PEM format
  AGENTTETHER_SETUP_PUBLIC_KEY          Private key for the public certificate
  AGENTTETHER_SETUP_EXTERNAL_PROXY      Set to 1 when an existing HTTPS proxy serves a public Hub
  AGENTTETHER_SETUP_PROXY_PORT          Loopback HTTP port for the external proxy, default 18081
  AGENTTETHER_SETUP_WORKER_PROXY_PORT   Loopback HTTP port for a separate Worker hostname, default 18082
  AGENTTETHER_HUB_IMAGE           Use a prebuilt Hub image
  AGENTTETHER_CLUSTER_ENV_FILE     Hub pair settings file for public or connect mode
EOF
}

fail() {
  printf '%s\n' "$*" >&2
  exit 1
}

is_ipv4() {
  [[ $1 =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || return 1
  local IFS=. part
  for part in $1; do
    (( 10#$part < 256 )) || return 1
    [[ $part == 0 || $part != 0* ]] || return 1
  done
}

is_domain() {
  local IFS=. label
  [[ ${#1} -le 253 && $1 =~ ^[a-z0-9.-]+$ && $1 == *.* && $1 != .* && $1 != *. && $1 != *..* ]] || return 1
  for label in $1; do
    [[ $label =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]] || return 1
  done
  [[ $label =~ [a-z] ]]
}

read_token() {
  local file=$1 token
  if [[ ! -f $file ]]; then
    openssl rand -base64 32 | tr '/+' '_-' | tr -d '=\r\n' > "$file.tmp"
    mv -f "$file.tmp" "$file"
  fi
  token=$(cat "$file")
  [[ $token =~ ^[a-zA-Z0-9_-]{43}$ ]] || fail "Invalid token file at $file"
  printf '%s' "$token"
}

valid_port() {
  [[ $1 =~ ^[1-9][0-9]{0,4}$ ]] && (( $1 <= 65535 ))
}

set_public_origins() {
  local suffix=
  valid_port "$public_port" || fail "Use a public HTTPS port from 1 to 65535"
  if [[ $public_port != 443 ]]; then
    suffix=:$public_port
  fi
  phone_origin=https://$phone_domain$suffix
  worker_origin=${worker_domain:+https://$worker_domain$suffix}
}

save_public_tls() {
  local cert=$1 key=$2 dest=$3 cert_pub key_pub
  [[ -f $cert && -r $cert && -f $key && -r $key ]] || fail "Provide both a readable public certificate chain and private key"
  cert_pub=$(openssl x509 -in "$cert" -noout -pubkey) || fail "Cannot read the public certificate"
  key_pub=$(openssl pkey -in "$key" -passin pass: -pubout) || fail "Cannot read the public certificate's private key"
  [[ -n $cert_pub && $cert_pub == "$key_pub" ]] || fail "The public certificate and private key do not match"
  openssl x509 -in "$cert" -noout -checkend 0 >/dev/null || fail "The public certificate has expired"
  mkdir -p "$(dirname -- "$dest")"
  # Keep the certificate and its key together when replacing the PEM file.
  {
    cat "$cert"
    printf '\n'
    cat "$key"
  } > "$dest.tmp"
  chmod 600 "$dest.tmp"
  mv -f "$dest.tmp" "$dest"
}

mode=${1:-local}
phone_domain=
worker_domain=
relay_token=
case "$mode" in
  -h|--help|help)
    usage
    exit 0
    ;;
  local)
    [[ $# -le 1 ]] || fail "Usage: ./scripts/self-host.sh local"
    ;;
  public|relay|check-public)
    [[ $# -ge 2 && $# -le 3 && ( $mode == public || ( $mode == relay && $# == 2 ) ||
      ( $mode == check-public && $# == 3 && -n $3 ) ) ]] || {
      usage >&2
      exit 1
    }
    phone_domain=$2
    worker_domain=${3:-}
    ;;
  connect)
    [[ $# == 2 && -f $2 ]] || fail "Usage: ./scripts/self-host.sh connect RELAY_INVITE_FILE"
    {
      IFS= read -r phone_domain && IFS= read -r relay_token
    } < "$2" || fail "Invalid relay invitation"
    [[ $relay_token =~ ^[a-zA-Z0-9_-]{43}$ ]] || fail "Invalid relay invitation token"
    ;;
  *)
    usage >&2
    exit 1
    ;;
esac
if [[ $mode != local ]]; then
  is_domain "$phone_domain" || fail "Use a lowercase DNS name for the phone entrance"
fi
if [[ -n $worker_domain ]]; then
  is_domain "$worker_domain" || fail "Use a lowercase DNS name for the Worker entrance"
fi
public_port=${AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT:-}
phone_origin=${phone_domain:+https://$phone_domain}
worker_origin=
if [[ $mode == check-public ]]; then
  public_port=${public_port:-443}
  set_public_origins
  printf '%s\n%s\n' "$phone_origin" "$worker_origin"
  exit 0
fi
repo_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)
hub_image=${AGENTTETHER_HUB_IMAGE:-}
image_source=
if [[ -z $hub_image && -f $repo_dir/hub-image ]]; then
  {
    IFS= read -r hub_image || [[ -n $hub_image ]] || fail "Missing Hub image reference in the setup package"
    IFS= read -r image_source || true
  } < "$repo_dir/hub-image"
  [[ -z $image_source || $image_source == archive ]] || fail "Invalid Hub image source in the setup package"
fi
[[ -z $hub_image || $hub_image =~ ^[a-zA-Z0-9][a-zA-Z0-9._:/@-]*$ ]] || fail "Invalid Hub image reference"
cluster_config=${AGENTTETHER_CLUSTER_ENV_FILE:-}
if [[ -n $cluster_config ]]; then
  [[ -r $cluster_config && -f $cluster_config ]] || fail "Cannot read the Hub pair settings file"
fi

if [[ $mode == relay ]]; then
  role=relay
else
  role=hub
fi
project=${AGENTTETHER_SETUP_PROJECT:-agenttether-selfhost-$role}
[[ $project =~ ^[a-z0-9][a-z0-9_-]*$ ]] || fail "Invalid Docker Compose project name"
command -v openssl >/dev/null || fail "Install OpenSSL first"
docker compose version >/dev/null || fail "Install Docker Compose v2.24.4 or later"
docker info >/dev/null || fail "Start Docker before running setup"
umask 077
state_dir=${AGENTTETHER_SETUP_DIR:-"$repo_dir/.agenttether/$role"}
mkdir -p "$state_dir"
state_dir=$(cd -- "$state_dir" && pwd -P)
mkdir "$state_dir/.setup-lock" || fail "Setup is already running for $state_dir"
trap 'rmdir "$state_dir/.setup-lock"' EXIT
if [[ -f $state_dir/project && $(cat "$state_dir/project") != "$project" ]]; then
  fail "Use the original Compose project for this deployment"
fi
if [[ ! -f $state_dir/project ]]; then
  existing_containers=$(docker ps -aq --filter "label=com.docker.compose.project=$project")
  existing_volumes=$(docker volume ls -q --filter "label=com.docker.compose.project=$project")
  if [[ -n $existing_containers || -n $existing_volumes ]]; then
    fail "That Compose project already exists. Use its original setup directory or choose another project name."
  fi
fi
printf '%s\n' "$project" > "$state_dir/project"

export AGENTTETHER_SETUP_DIR=$state_dir
export AGENTTETHER_SETUP_PUBLIC_IP=${AGENTTETHER_SETUP_PUBLIC_IP:-0.0.0.0}
is_ipv4 "$AGENTTETHER_SETUP_PUBLIC_IP" || fail "Use an IPv4 address for the public bind"

external_proxy=${AGENTTETHER_SETUP_EXTERNAL_PROXY:-}
if [[ -f $state_dir/external-proxy ]]; then
  [[ ${external_proxy:-1} == 1 ]] || fail "Use the original external proxy mode for this deployment"
  external_proxy=1
fi
external_proxy=${external_proxy:-0}
[[ $external_proxy == 0 || $external_proxy == 1 ]] || fail "Set AGENTTETHER_SETUP_EXTERNAL_PROXY to 0 or 1"
if [[ $external_proxy == 1 ]]; then
  [[ $mode == public ]] || fail "Use public mode with an external HTTPS proxy"
  [[ ! -f $state_dir/Caddyfile ]] || fail "This setup directory uses Caddy. Use a separate setup directory and project for a new external proxy deployment."
  touch "$state_dir/external-proxy"
fi

public_site_tls=
if [[ $mode == public ]]; then
  if [[ -z $public_port && -f $state_dir/public-https-port ]]; then
    public_port=$(cat "$state_dir/public-https-port")
  fi
  public_port=${public_port:-443}
  set_public_origins
  export AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=$public_port
  public_cert=${AGENTTETHER_SETUP_PUBLIC_CERT:-}
  public_key=${AGENTTETHER_SETUP_PUBLIC_KEY:-}
  public_pem=$state_dir/public-tls/bundle.pem
  if [[ $external_proxy == 1 ]]; then
    [[ -z $public_cert && -z $public_key ]] || fail "Configure the public certificate in your existing HTTPS proxy"
  else
    if [[ -n $public_cert || -n $public_key ]]; then
      save_public_tls "$public_cert" "$public_key" "$public_pem"
    fi
    if [[ -f $public_pem ]]; then
      public_site_tls=$'  tls /run/agenttether-public-tls/bundle.pem /run/agenttether-public-tls/bundle.pem\n'
    elif [[ $public_port != 443 ]]; then
      fail "Set AGENTTETHER_SETUP_PUBLIC_CERT and AGENTTETHER_SETUP_PUBLIC_KEY for public HTTPS on port $public_port"
    fi
  fi
fi

compose=(docker compose --project-name "$project" --env-file "$state_dir/hub.env")
if [[ -z $cluster_config && -f $state_dir/hub-pair.env ]]; then
  cluster_config=$state_dir/hub-pair.env
fi
if [[ -n $cluster_config ]]; then
  if [[ $mode != connect && ( $mode != public || -z $worker_domain ) ]]; then
    fail "Use public with a Worker domain, or connect, for Hub pair setup"
  fi
  compose+=(--env-file "$cluster_config")
fi
hub_start=(--build)
if [[ $mode != relay && -n $hub_image ]]; then
  if [[ $image_source == archive ]]; then
    docker_platform=$(docker info --format '{{.OSType}}/{{.Architecture}}')
    case "$docker_platform" in
      linux/x86_64|linux/amd64) arch=amd64 ;;
      linux/aarch64|linux/arm64) arch=arm64 ;;
      *) fail "The bundled Hub image needs a Linux Docker engine on x64 or arm64. Found $docker_platform." ;;
    esac
    hub_image="$hub_image-$arch"
    if ! docker image inspect "$hub_image" >/dev/null 2>&1; then
      archive="$repo_dir/images/hub-$arch.tar"
      [[ -f $archive && -r $archive ]] || fail "The Hub image archive is missing. Extract the full setup ZIP."
      docker load -i "$archive"
    fi
    [[ $(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$hub_image") == "linux/$arch" ]] ||
      fail "The setup package did not provide the expected Hub image for linux/$arch"
  elif ! docker image inspect "$hub_image" >/dev/null 2>&1; then
    docker pull "$hub_image"
  fi
  hub_start=(--no-build)
fi
if [[ $mode != relay ]]; then
  private_ip=${AGENTTETHER_SETUP_PRIVATE_IP:-127.0.0.1}
  is_ipv4 "$private_ip" || fail "Use a private IPv4 address for the console"
  case "$private_ip" in
    127.0.0.1) private_host=localhost ;;
    10.*|192.168.*|172.1[6-9].*|172.2[0-9].*|172.3[01].*) private_host=$private_ip ;;
    *) fail "Bind the private console to localhost or an RFC 1918 LAN address" ;;
  esac
  saved_admin_origin=
  if [[ -f $state_dir/hub-origin ]]; then
    saved_admin_origin=$(cat "$state_dir/hub-origin")
  fi
  default_admin_port=8443
  if [[ $external_proxy == 1 ]]; then
    default_admin_port=18443
  fi
  saved_admin_port=${saved_admin_origin##*:}
  admin_port=${AGENTTETHER_SETUP_ADMIN_PORT:-${saved_admin_port:-$default_admin_port}}
  valid_port "$admin_port" || fail "Use an administrator port from 1 to 65535"
  [[ $external_proxy == 1 || ( $admin_port != 443 && ( $mode != public || $admin_port != "$public_port" ) ) ]] ||
    fail "Use a distinct port for the private console"
  admin_origin=https://$private_host:$admin_port
  if [[ $external_proxy == 1 ]]; then
    saved_proxy_port=
    saved_worker_proxy_port=
    if [[ -f $state_dir/hub.env ]]; then
      saved_proxy_port=$(sed -n 's/^AGENTTETHER_SETUP_PROXY_PORT=//p' "$state_dir/hub.env")
      saved_worker_proxy_port=$(sed -n 's/^AGENTTETHER_SETUP_WORKER_PROXY_PORT=//p' "$state_dir/hub.env")
    fi
    proxy_port=${AGENTTETHER_SETUP_PROXY_PORT:-${saved_proxy_port:-18081}}
    worker_proxy_port=${AGENTTETHER_SETUP_WORKER_PROXY_PORT:-${saved_worker_proxy_port:-18082}}
    valid_port "$proxy_port" && [[ $proxy_port != "$admin_port" ]] ||
      fail "Choose a valid reverse proxy port distinct from the local private console port"
    if [[ -n $worker_domain && $worker_domain != "$phone_domain" ]]; then
      valid_port "$worker_proxy_port" && [[ $worker_proxy_port != "$proxy_port" && $worker_proxy_port != "$admin_port" ]] ||
        fail "Choose a distinct valid reverse proxy port for the separate Worker hostname"
    else
      worker_proxy_port=
    fi
    export AGENTTETHER_SETUP_PROXY_PORT=$proxy_port AGENTTETHER_SETUP_WORKER_PROXY_PORT=$worker_proxy_port
  fi
  if [[ -f $state_dir/hub-origin && $saved_admin_origin != "$admin_origin" ]]; then
    fail "Use the original private HTTPS origin to keep paired Workers connected"
  fi
  printf '%s\n' "$admin_origin" > "$state_dir/hub-origin"
  export AGENTTETHER_SETUP_PRIVATE_IP=$private_ip AGENTTETHER_SETUP_ADMIN_PORT=$admin_port
fi
if [[ $external_proxy == 0 ]]; then
  {
    printf '{\n  admin off\n  skip_install_trust\n'
    if [[ -n $public_site_tls ]]; then
      printf '  auto_https disable_redirects\n'
    fi
    printf '}\n'
    if [[ $mode != relay ]]; then
      printf '\nhttps://%s:8443 {\n  tls internal\n  reverse_proxy hub:8080\n}\n' "$private_host"
    fi
    if [[ $mode == public ]]; then
      printf '\nhttps://%s {\n%s  reverse_proxy unix//run/agenttether-mobile/web.sock\n}\n' "$phone_domain" "$public_site_tls"
      if [[ -n $worker_domain && $worker_domain != "$phone_domain" ]]; then
        printf '\nhttps://%s {\n%s  reverse_proxy unix//run/agenttether-mobile/worker.sock\n}\n' "$worker_domain" "$public_site_tls"
      fi
    elif [[ $mode == relay ]]; then
      printf '\nhttps://%s {\n  handle /~!frp {\n    reverse_proxy relay-server:7000\n  }\n  handle {\n    reverse_proxy relay-server:7080\n  }\n}\n' "$phone_domain"
    fi
  } > "$state_dir/Caddyfile.tmp"
  mv -f "$state_dir/Caddyfile.tmp" "$state_dir/Caddyfile"
fi

if [[ $mode == relay ]]; then
  relay_token=$(read_token "$state_dir/relay-token")
  cat > "$state_dir/frps.toml.tmp" <<EOF
bindPort = 7000
allowPorts = [{ single = 7080 }]
auth.method = "token"
auth.token = "$relay_token"
EOF
  mv -f "$state_dir/frps.toml.tmp" "$state_dir/frps.toml"
  printf '%s\n%s\n' "$phone_domain" "$relay_token" > "$state_dir/relay.invite"
  touch "$state_dir/hub.env"
  "${compose[@]}" -f "$repo_dir/compose.relay.yaml" -f "$repo_dir/compose.public.yaml" \
    up -d --wait --wait-timeout 60 --force-recreate
  printf 'Public relay: https://%s\nPrivate invitation file: %s\n' "$phone_domain" "$state_dir/relay.invite"
  printf 'On the private Hub host, run ./scripts/self-host.sh connect with a copy of that invitation.\n'
  exit 0
fi

admin_token=$(read_token "$state_dir/admin-token")
export AGENTTETHER_PUBLIC_URL=$admin_origin AGENTTETHER_ADMIN_TOKEN=$admin_token
export AGENTTETHER_MOBILE_WEB_URL=$phone_origin AGENTTETHER_WORKER_TUNNEL_URL=$worker_origin AGENTTETHER_WORKER_LAN_URL=
cat > "$state_dir/hub.env.tmp" <<EOF
AGENTTETHER_PUBLIC_URL=$AGENTTETHER_PUBLIC_URL
AGENTTETHER_ADMIN_TOKEN=$AGENTTETHER_ADMIN_TOKEN
AGENTTETHER_MOBILE_WEB_URL=$AGENTTETHER_MOBILE_WEB_URL
AGENTTETHER_WORKER_TUNNEL_URL=$AGENTTETHER_WORKER_TUNNEL_URL
AGENTTETHER_SETUP_PRIVATE_IP=$AGENTTETHER_SETUP_PRIVATE_IP
AGENTTETHER_SETUP_ADMIN_PORT=$AGENTTETHER_SETUP_ADMIN_PORT
AGENTTETHER_SETUP_PUBLIC_IP=$AGENTTETHER_SETUP_PUBLIC_IP
AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=$public_port
AGENTTETHER_HUB_IMAGE=$hub_image
EOF
if [[ $external_proxy == 1 ]]; then
  printf 'AGENTTETHER_SETUP_PROXY_PORT=%s\nAGENTTETHER_SETUP_WORKER_PROXY_PORT=%s\n' "$proxy_port" "$worker_proxy_port" >> "$state_dir/hub.env.tmp"
fi
mv -f "$state_dir/hub.env.tmp" "$state_dir/hub.env"

compose+=(-f "$repo_dir/compose.yaml")
if [[ $external_proxy == 1 ]]; then
  compose+=(-f "$repo_dir/compose.external-proxy.yaml")
  if [[ -z $worker_domain || $worker_origin == "$phone_origin" ]]; then
    compose+=(-f "$repo_dir/compose.external-proxy-single-domain.yaml")
  fi
else
  compose+=(-f "$repo_dir/compose.self-host.yaml")
fi
if [[ -n $hub_image ]]; then
  compose+=(-f "$repo_dir/compose.image.yaml")
fi
if [[ $mode == public && $external_proxy == 0 ]]; then
  if [[ -n $public_site_tls ]]; then
    compose+=(-f "$repo_dir/compose.public-cert.yaml")
  else
    compose+=(-f "$repo_dir/compose.public.yaml")
  fi
elif [[ $mode == connect ]]; then
  cat > "$state_dir/frpc.toml.tmp" <<EOF
serverAddr = "$phone_domain"
serverPort = 443
auth.method = "token"
auth.token = "$relay_token"
transport.protocol = "wss"
transport.tls.enable = true
transport.tls.useSystemCa = true
loginFailExit = false

[[proxies]]
name = "agenttether-mobile"
type = "tcp"
remotePort = 7080

[proxies.plugin]
type = "unix_domain_socket"
unixPath = "/run/agenttether-mobile/web.sock"
EOF
  mv -f "$state_dir/frpc.toml.tmp" "$state_dir/frpc.toml"
  compose+=(-f "$repo_dir/compose.relay-client.yaml")
fi
if [[ -n $cluster_config ]]; then
  compose+=(-f "$repo_dir/compose.cluster.yaml")
  "${compose[@]}" config --quiet
fi

mkdir -p "$state_dir/trust"
chmod 755 "$state_dir/trust"
root_cert=$state_dir/trust/root.crt
if [[ $external_proxy == 1 ]]; then
  "${compose[@]}" up -d "${hub_start[@]}" --wait --wait-timeout 90 hub
  "${compose[@]}" exec -T hub cat /data/admin-tls/root.crt > "$root_cert.tmp"
else
  "${compose[@]}" up -d --no-deps --force-recreate edge
  for ((attempt = 1; attempt <= 20; attempt++)); do
    if "${compose[@]}" exec -T edge cat /data/caddy/pki/authorities/local/root.crt > "$root_cert.tmp" 2>/dev/null; then
      break
    fi
    sleep 1
  done
fi
openssl x509 -in "$root_cert.tmp" -noout >/dev/null 2>&1 ||
  fail "The private HTTPS CA is unavailable. Check the deployment logs."
if [[ -f $root_cert ]] && ! cmp -s "$root_cert" "$root_cert.tmp"; then
  fail "The private CA has changed. Restore the original CA's Docker volume before continuing."
fi
chmod 644 "$root_cert.tmp"
mv -f "$root_cert.tmp" "$root_cert"
if [[ $external_proxy == 0 ]]; then
  "${compose[@]}" up -d "${hub_start[@]}" --wait --wait-timeout 90 hub
fi
if [[ $mode == connect ]]; then
  "${compose[@]}" up -d --no-deps --force-recreate relay-client
fi
curl --noproxy '*' --cacert "$root_cert" --fail --silent --show-error --max-time 10 \
  "$admin_origin/healthz" >/dev/null || fail "The private HTTPS endpoint is not ready"
if [[ -n $cluster_config && ! $cluster_config -ef $state_dir/hub-pair.env ]]; then
  cat "$cluster_config" > "$state_dir/hub-pair.env.tmp"
  mv -f "$state_dir/hub-pair.env.tmp" "$state_dir/hub-pair.env"
fi
printf 'Private console: %s\nPrivate CA certificate: %s\nAdministrator token file: %s\n' \
  "$admin_origin" "$root_cert" "$state_dir/admin-token"
if [[ $mode == public ]]; then
  printf '%s\n' "$public_port" > "$state_dir/public-https-port"
fi
if [[ -n $phone_origin ]]; then
  if [[ $worker_origin == "$phone_origin" ]]; then
    printf 'Public Hub HTTPS address: %s\n' "$phone_origin"
  else
    printf 'Phone HTTPS address: %s\n' "$phone_origin"
  fi
  printf 'Open it from an external network after DNS and public TLS are ready.\n'
fi
if [[ -n $worker_origin && $worker_origin != "$phone_origin" ]]; then
  printf 'Worker HTTPS address: %s\n' "$worker_origin"
fi
if [[ $external_proxy == 1 ]]; then
  if [[ $worker_origin == "$phone_origin" ]]; then
    printf 'Hub reverse proxy target: http://127.0.0.1:%s\n' "$proxy_port"
  else
    printf 'Phone reverse proxy target: http://127.0.0.1:%s\n' "$proxy_port"
  fi
  if [[ -n $worker_origin && $worker_origin != "$phone_origin" ]]; then
    printf 'Worker reverse proxy target: http://127.0.0.1:%s\n' "$worker_proxy_port"
  fi
fi
