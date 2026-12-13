#!/usr/bin/env bash
set -euo pipefail
umask 077

repo=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
metadata="$repo/.agenttether/Existing-Hub.env"

fail() {
  printf '%s\n' "$*" >&2
  exit 1
}

env_value() {
  awk -v key="$2=" -v fallback="${3:-}" '
    index($0, key) == 1 { sub(/\r$/, ""); print substr($0, length(key) + 1); found = 1; exit }
    END { if (!found) print fallback }
  ' <<< "$1"
}

pair_value() {
  local value
  value=$(env_value "$1" "AGENTTETHER_CLUSTER_$2")
  if [[ -z $value ]]; then
    value=$(env_value "$1" "AGENTTETHER_CLUSTER_$3")
  fi
  printf '%s\n' "${value:-${4:-}}"
}

write_pair_settings() {
  local role=$1 key=$2 identity_url=$3 primary_url=$4 primary_web=$5 standby_url=$6 standby_web=$7
  cat <<EOF
AGENTTETHER_CLUSTER_ROLE=$role
AGENTTETHER_CLUSTER_KEY=$key
AGENTTETHER_CLUSTER_HUB_IDENTITY=$identity_url
AGENTTETHER_CLUSTER_PRIMARY_HUB_URL=$primary_url
AGENTTETHER_CLUSTER_STANDBY_HUB_URL=$standby_url
EOF
  if [[ $primary_web != "$primary_url" ]]; then
    printf 'AGENTTETHER_CLUSTER_PRIMARY_WEB_URL=%s\n' "$primary_web"
  fi
  if [[ $standby_web != "$standby_url" ]]; then
    printf 'AGENTTETHER_CLUSTER_STANDBY_WEB_URL=%s\n' "$standby_web"
  fi
}

valid_origin() {
  [[ $1 =~ ^https://([a-zA-Z0-9.-]+|\[[a-fA-F0-9:]+\])(:[0-9]+)?$ ]]
}

read_original() {
  identity=$(env_value "$1" AGENTTETHER_PUBLIC_URL)
  original_web=$(env_value "$1" AGENTTETHER_MOBILE_WEB_URL)
  original_worker=$(env_value "$1" AGENTTETHER_WORKER_TUNNEL_URL)
  valid_origin "$identity" && valid_origin "$original_web" &&
    { [[ -z $original_worker ]] || valid_origin "$original_worker"; } ||
    fail "The existing Hub must have a private HTTPS identity and a phone HTTPS entrance."
}

label() {
  docker inspect --format "{{with index .Config.Labels \"$1\"}}{{.}}{{end}}" "$container"
}

locate_original() {
  local requested=$1
  local filters=(--filter label=com.docker.compose.service=hub)
  if [[ -n $requested ]]; then
    filters+=(--filter "label=com.docker.compose.project=$requested")
  fi
  container=$(docker ps -q "${filters[@]}")
  [[ -n $container && $container != *$'\n'* ]] ||
    fail "Select one running Hub. Pass its Docker Compose project name as the last argument."
  original_env=$(docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$container")
  read_original "$original_env"
  release_key=$(env_value "$original_env" AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY)
  active_role=$(pair_value "$original_env" ROLE NODE)
  if [[ $active_role == office ]]; then
    active_role=standby
  fi
  [[ -z $active_role || $active_role == standby ]] || fail "Run this on the existing Hub that will be the standby."
}

write_original() {
  local certificate_path public_certificate admin_tls_dir
  certificate_path=$(env_value "$original_env" AGENTTETHER_WORKER_INVITE_CERT)
  certificate_path=${certificate_path:-$(env_value "$original_env" AGENTTETHER_TLS_CERT)}
  admin_tls_dir=$(env_value "$original_env" AGENTTETHER_LOCAL_ADMIN_TLS_DIR)
  public_certificate=
  if [[ -z $certificate_path && -n $admin_tls_dir ]]; then
    certificate_path="$admin_tls_dir/root.crt"
  fi
  if [[ -n $certificate_path ]]; then
    public_certificate=$(docker exec "$container" cat -- "$certificate_path" |
      openssl x509 -outform PEM | openssl base64 -A) ||
      fail "Could not read the existing Hub's public Worker certificate."
    [[ -n $public_certificate ]] || fail "The existing Hub's public Worker certificate is empty."
  fi
  printf 'AGENTTETHER_PUBLIC_URL=%s\n' "$identity"
  printf 'AGENTTETHER_MOBILE_WEB_URL=%s\n' "$original_web"
  printf 'AGENTTETHER_WORKER_TUNNEL_URL=%s\n' "$original_worker"
  printf 'AGENTTETHER_WORKER_LAN_URL=%s\n' "$(env_value "$original_env" AGENTTETHER_WORKER_LAN_URL)"
  printf 'AGENTTETHER_WORKER_INVITE_CERT_BASE64=%s\n' "$public_certificate"
}

prepare_original() (
  locate_original "${1:-}"
  mkdir -p "$(dirname -- "$metadata")"
  local staged
  staged=$(mktemp "$metadata.XXXXXX")
  trap 'rm -f -- "$staged"' EXIT
  write_original > "$staged"
  mv -f "$staged" "$metadata"
  printf 'Copy this file to the new Hub setup directory: %s\n' "$metadata"
)

build_package() (
  [[ -f $repo/go.mod ]] || fail "Build the private installer from the source checkout. The release installer can use dual-hub prepare."
  locate_original "${1:-}"
  command -v go >/dev/null || fail "Install Go on the computer that builds the package."
  command -v zip >/dev/null || fail "Install zip on the computer that builds the package."
  docker buildx version >/dev/null || fail "Install Docker Buildx on the computer that builds the package."
  mkdir -p "$repo/dist"
  local stage bundle image arch variant
  stage=$(mktemp -d "$repo/dist/.dual-hub.XXXXXX")
  bundle="$stage/AgentTether-Dual-Hub"
  image="agenttether-hub:setup-${stage##*.}"
  trap 'docker image rm "$image-amd64" "$image-arm64" >/dev/null 2>&1 || true; rm -rf -- "$stage"' EXIT
  mkdir -p "$bundle/.agenttether" "$bundle/images" "$bundle/scripts"
  cd "$repo"
  cp compose*.yaml README*.md install.sh Install-Dual-Hub.cmd Install-Dual-Hub.command Install-Worker.cmd Install-Primary-Hub.cmd "$bundle/"
  cp scripts/self-host.sh scripts/tailscale-hub.sh scripts/dual-hub.sh scripts/install-worker.sh scripts/install-primary-hub.ps1 "$bundle/scripts/"
  write_original > "$bundle/.agenttether/Existing-Hub.env"
  printf '%s\n' "$image" archive > "$bundle/hub-image"
  for arch in amd64 arm64; do
    variant="$image-$arch"
    printf 'Preparing the Hub image for linux/%s...\n' "$arch"
    docker buildx build --platform "linux/$arch" --provenance=false --load --tag "$variant" \
      --build-arg "AGENTTETHER_BUILD_VERSION=${AGENTTETHER_BUILD_VERSION:-}" \
      --build-arg "AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY=$release_key" .
    docker save -o "$bundle/images/hub-$arch.tar" "$variant"
  done
  bash ./scripts/package-native-hubs.sh "$bundle/hub-native" "$image-arm64" linux/arm64 windows/amd64 windows/arm64
  AGENTTETHER_WORKER_OUTPUT_DIR="$bundle/workers" AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY="$release_key" ./scripts/build-workers.sh
  cd "$stage"
  zip -qr installer.zip AgentTether-Dual-Hub
  mv -f installer.zip "$repo/dist/AgentTether-Dual-Hub.zip"
  printf 'Installer: %s\n' "$repo/dist/AgentTether-Dual-Hub.zip"
)

install_new() (
  local install_worker=1
  if [[ ${1:-} == --hub-only ]]; then
    install_worker=0
    shift
  fi
  [[ $# -le 3 ]] ||
    fail "Usage: dual-hub.sh install [--hub-only] [EXISTING_HUB_FILE [PUBLIC_DOMAIN [WORKER_DOMAIN]]]"
  local office_file=${1:-"$repo/Existing-Hub.env"}
  if [[ $# == 0 && ! -f $office_file ]]; then
    office_file=$metadata
  fi
  [[ -f $office_file && -r $office_file ]] || fail "Copy Existing-Hub.env from dual-hub prepare into the setup directory, or extract the private dual-Hub package."
  local office_settings standby_lan standby_certificate
  office_settings=$(cat "$office_file")
  read_original "$office_settings"
  if [[ $install_worker == 1 ]]; then
    "$repo/scripts/install-worker.sh" --check
  fi

  local phone_domain worker_domain pair_env pair_key state settings activation_file
  local saved_phone saved_worker public_port origins phone_origin worker_origin
  state=${AGENTTETHER_SETUP_DIR:-"$repo/.agenttether/hub"}
  mkdir -p "$state"
  state=$(cd -- "$state" && pwd -P)
  mkdir "$state/.dual-hub-lock" || fail "A dual-Hub installation is already running."
  trap 'rmdir "$state/.dual-hub-lock"' EXIT
  pair_env="$state/dual-hub.env"
  if [[ -f $pair_env ]]; then
    settings=$(cat "$pair_env")
    [[ $(pair_value "$settings" HUB_IDENTITY WORKER_IDENTITY) == "$identity" &&
      $(pair_value "$settings" STANDBY_WEB_URL OFFICE_WEB "$original_worker") == "$original_web" &&
      $(pair_value "$settings" STANDBY_HUB_URL OFFICE_WORKER) == "$original_worker" ]] ||
      fail "Use the same existing Hub as this installation."
    pair_key=$(env_value "$settings" AGENTTETHER_CLUSTER_KEY)
    saved_worker=$(pair_value "$settings" PRIMARY_HUB_URL HOME_WORKER)
    saved_phone=$(pair_value "$settings" PRIMARY_WEB_URL HOME_WEB "$saved_worker")
    phone_domain=${saved_phone#https://}
    worker_domain=${saved_worker#https://}
    public_port=443
    if [[ $worker_domain == *:* ]]; then
      public_port=${worker_domain##*:}
    fi
    phone_domain=${phone_domain%%:*}
    worker_domain=${worker_domain%%:*}
    export AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=${AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT:-$public_port}
    [[ $# -lt 2 || ( $2 == "$phone_domain" && ${3:-$2} == "$worker_domain" ) ]] ||
      fail "Use the original public domain settings for this installation."
  else
    settings=
    phone_domain=${2:-}
    if [[ $# -lt 2 ]]; then
      printf 'Point the public DNS name to this computer. Make TCP %s reachable.\n' "${AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT:-443}"
      read -r -p 'Primary Hub public domain: ' phone_domain
    fi
    worker_domain=${3:-$phone_domain}
  fi
  origins=$("$repo/scripts/self-host.sh" check-public "$phone_domain" "$worker_domain")
  phone_origin=${origins%%$'\n'*}
  worker_origin=${origins#*$'\n'}
  if [[ -f $pair_env ]]; then
    [[ $phone_origin == "$saved_phone" && $worker_origin == "$saved_worker" ]] ||
      fail "Use the original public HTTPS port for this installation."
  else
    [[ $phone_origin != "$original_web" && $worker_origin != "$identity" &&
      $worker_origin != "$original_worker" ]] || fail "Choose distinct HTTPS addresses for the primary Hub."
    pair_key=$(openssl rand -base64 32 | tr '/+' '_-' | tr -d '=\r\n')
  fi
  standby_lan=$(env_value "$office_settings" AGENTTETHER_WORKER_LAN_URL "$(pair_value "$settings" STANDBY_LAN_URL OFFICE_LAN)")
  standby_certificate=$(env_value "$office_settings" AGENTTETHER_WORKER_INVITE_CERT_BASE64 \
    "$(pair_value "$settings" STANDBY_CERT_BASE64 OFFICE_CERT_BASE64)")
  [[ -z $standby_lan ]] || valid_origin "$standby_lan" || fail "Invalid standby Hub LAN URL."
  [[ -z $standby_certificate || $standby_certificate =~ ^[a-zA-Z0-9+/=]+$ ]] || fail "Invalid standby Hub certificate."
  {
    write_pair_settings primary "$pair_key" "$identity" "$worker_origin" "$phone_origin" "$original_worker" "$original_web"
    if [[ -n $standby_lan ]]; then
      printf 'AGENTTETHER_CLUSTER_STANDBY_LAN_URL=%s\n' "$standby_lan"
    fi
    if [[ -n $standby_certificate ]]; then
      printf 'AGENTTETHER_CLUSTER_STANDBY_CERT_BASE64=%s\n' "$standby_certificate"
    fi
    if [[ -n $settings ]]; then
      awk '!/^AGENTTETHER_CLUSTER_(ROLE|NODE|KEY|HUB_IDENTITY|WORKER_IDENTITY|PRIMARY_(HUB|WEB)_URL|STANDBY_((HUB|WEB|LAN)_URL|CERT_BASE64)|HOME_(WORKER|WEB)|OFFICE_(WORKER|WEB|LAN|CERT_BASE64))=/' <<< "$settings"
    fi
  } > "$pair_env.tmp"
  mv -f "$pair_env.tmp" "$pair_env"
  AGENTTETHER_SETUP_DIR="$state" AGENTTETHER_CLUSTER_ENV_FILE="$pair_env" \
    "$repo/scripts/self-host.sh" public "$phone_domain" "$worker_domain"
  activation_file="$repo/dist/Dual-Hub-Activation.env"
  mkdir -p "$(dirname -- "$activation_file")"
  cp "$pair_env" "$activation_file"
  chmod 600 "$activation_file"
  printf 'Primary Hub installed. Transfer this private activation file to the standby Hub: %s\n' "$activation_file"
  if [[ $install_worker == 1 ]]; then
    printf 'In the Hub console you want to pair with, open Devices > Add computer and generate an installation command.\n'
    "$repo/scripts/install-worker.sh" -expect-hub "$identity"
  fi
)

activate_original() (
  [[ -f $1 ]] || fail "Pass the activation file generated by the new installer."
  local activation
  activation=$(cat "$1")
  locate_original "${2:-}"
  local primary_web primary_url pair_key workdir project configs environments config_file file
  primary_url=$(pair_value "$activation" PRIMARY_HUB_URL HOME_WORKER)
  primary_web=$(pair_value "$activation" PRIMARY_WEB_URL HOME_WEB "$primary_url")
  pair_key=$(env_value "$activation" AGENTTETHER_CLUSTER_KEY)
  valid_origin "$primary_web" && valid_origin "$primary_url" && [[ $pair_key =~ ^[A-Za-z0-9_-]{43}$ ]] ||
    fail "Invalid dual-Hub activation file."
  [[ $(pair_value "$activation" HUB_IDENTITY WORKER_IDENTITY) == "$identity" &&
    $(pair_value "$activation" STANDBY_WEB_URL OFFICE_WEB "$original_worker") == "$original_web" &&
    $(pair_value "$activation" STANDBY_HUB_URL OFFICE_WORKER) == "$original_worker" ]] ||
    fail "This activation file belongs to a different Hub or its existing addresses changed."
  if [[ $active_role == standby ]]; then
    [[ $(env_value "$original_env" AGENTTETHER_CLUSTER_KEY) == "$pair_key" &&
      $(pair_value "$original_env" PRIMARY_WEB_URL HOME_WEB "$primary_url") == "$primary_web" &&
      $(pair_value "$original_env" PRIMARY_HUB_URL HOME_WORKER) == "$primary_url" ]] ||
      fail "The existing Hub is already paired."
    printf 'Both Hubs are already configured. Open the devices page to check the Worker.\n'
    return
  fi
  local peer_identity
  if ! peer_identity=$(docker exec "$container" wget -qO- -T 10 "$primary_url/v1/workers/identity"); then
    docker exec "$container" true >/dev/null ||
      fail "Docker could not start a check inside the standby container ($container). Inspect its health and process limits before activation."
    fail "The standby container could not fetch $primary_url/v1/workers/identity. Check its DNS, HTTPS and reverse proxy."
  fi
  [[ $peer_identity == *"\"hub\":\"$identity\""* ]] ||
    fail "The primary Hub reports a different Hub identity."

  workdir=$(label com.docker.compose.project.working_dir)
  project=$(label com.docker.compose.project)
  configs=$(label com.docker.compose.project.config_files)
  environments=$(label com.docker.compose.project.environment_file)
  [[ -n $workdir && -n $project && -n $configs ]] || fail "The existing Hub has no Docker Compose deployment information."
  cd "$workdir"
  local compose=(docker compose --project-name "$project")
  local files=()
  local env_files=()
  IFS=, read -r -a files <<< "$configs"
  IFS=, read -r -a env_files <<< "$environments"
  config_file="$workdir/.agenttether/pair-$project.env"
  if [[ -z $environments && -f .env ]]; then
    env_files=(.env)
  fi
  for file in "${env_files[@]+"${env_files[@]}"}"; do
    compose+=(--env-file "$file")
    if [[ $file == */hub.env && -f ${file%/*}/project && $(cat "${file%/*}/project") == "$project" ]]; then
      export AGENTTETHER_SETUP_DIR=${file%/*}
      config_file="$AGENTTETHER_SETUP_DIR/hub-pair.env"
    fi
  done
  mkdir -p "$(dirname -- "$config_file")"
  mkdir "$config_file.lock" || fail "A dual-Hub activation is already running."
  local staged=
  trap '[[ -z $staged ]] || rm -f -- "$staged"; rmdir "$config_file.lock"' EXIT
  if [[ -e $config_file ]]; then
    [[ $(env_value "$(cat "$config_file")" AGENTTETHER_CLUSTER_KEY) == "$pair_key" ]] ||
      fail "A different pair configuration already exists at $config_file."
  fi
  staged=$(mktemp "$config_file.XXXXXX")
  write_pair_settings standby "$pair_key" "$identity" "$primary_url" "$primary_web" "$original_worker" "$original_web" > "$staged"
  for file in "${files[@]}"; do
    compose+=(-f "$file")
  done
  compose+=(-f "$repo/compose.cluster.yaml")
  "${compose[@]}" --env-file "$staged" config --quiet
  if ! docker exec "$container" /usr/local/bin/agenttether-hub --supports-hub-roles >/dev/null 2>&1; then
    local candidate
    printf 'Preparing the standby Hub image for the current pair settings.\n'
    "${compose[@]}" --env-file "$staged" build hub
    candidate=$("${compose[@]}" --env-file "$staged" config --images hub)
    docker run --rm --network none --pull never --entrypoint /usr/local/bin/agenttether-hub "$candidate" \
      --supports-hub-roles >/dev/null 2>&1 ||
      fail "Upgrade the standby Hub image to a build that accepts the current pair settings before activating."
  fi
  mv -f "$staged" "$config_file"
  staged=
  "${compose[@]}" --env-file "$config_file" up -d --no-build --no-deps --wait hub
  printf 'Dual Hub enabled. The standby Hub will synchronize sessions and device registrations.\n'
)

join_original() (
  local primary=$1 requested=${2:-}
  locate_original "$requested"

  local os arch candidate temp
  case "$(uname -s)" in Linux) os=linux ;; Darwin) os=darwin ;; *) fail "Run join from the Docker Hub host (macOS, Linux or WSL)." ;; esac
  case "$(uname -m)" in arm64|aarch64) arch=arm64 ;; x86_64|amd64) arch=amd64 ;; *) fail "Unsupported CPU." ;; esac
  candidate="$repo/hub-native/agenttether-hub-$os-$arch"
  temp=$(mktemp -d)
  trap 'rm -rf -- "$temp"' EXIT
  if [[ ! -x $candidate ]]; then
    [[ -f $repo/go.mod ]] && command -v go >/dev/null ||
      fail "Use the new AgentTether Setup release or install Go to join from source."
    candidate="$temp/agenttether-hub"
    (cd "$repo" && go build -o "$candidate" ./cmd/agenttether-hub)
  fi
  if [[ $active_role == standby ]]; then
    local existing_worker existing_web
    existing_worker=$(pair_value "$original_env" PRIMARY_HUB_URL HOME_WORKER)
    existing_web=$(pair_value "$original_env" PRIMARY_WEB_URL HOME_WEB "$existing_worker")
    [[ ${primary%/} == "$existing_web" || ${primary%/} == "$existing_worker" ]] ||
      fail "This standby already belongs to a different primary Hub."
    printf 'AGENTTETHER_CLUSTER_KEY=%s\n' "$(env_value "$original_env" AGENTTETHER_CLUSTER_KEY)" > "$temp/settings"
    "$candidate" pair-status "$existing_web" "$original_web" "$temp/settings"
    printf 'The existing Hub pair is synchronized.\n'
    return
  fi
  "$candidate" pair-join -primary "$primary" -output "$temp/settings" -name "$(hostname)" \
    -identity "$identity" -web "$original_web" -worker "$original_worker" \
    -lan "$(env_value "$original_env" AGENTTETHER_WORKER_LAN_URL)"
  activate_original "$temp/settings" "$requested"
  "$candidate" pair-status "$(pair_value "$(cat "$temp/settings")" PRIMARY_WEB_URL HOME_WEB)" "$original_web" "$temp/settings"
  printf 'Primary and standby Hub roles verified. The primary confirmed its first synchronization.\n'
)

case "${1:-}" in
  package) [[ $# -le 2 ]] || fail "Usage: dual-hub.sh package [COMPOSE_PROJECT]"; build_package "${2:-}" ;;
  prepare) [[ $# -le 2 ]] || fail "Usage: dual-hub.sh prepare [COMPOSE_PROJECT]"; prepare_original "${2:-}" ;;
  install)
    shift
    install_new "$@"
    ;;
  join) [[ $# -ge 2 && $# -le 3 ]] || fail "Usage: dual-hub.sh join PRIMARY_HTTPS_URL [COMPOSE_PROJECT]"; join_original "$2" "${3:-}" ;;
  activate) [[ $# -ge 2 && $# -le 3 ]] || fail "Usage: dual-hub.sh activate FILE [COMPOSE_PROJECT]"; activate_original "$2" "${3:-}" ;;
  *) fail "Usage: dual-hub.sh {prepare [COMPOSE_PROJECT]|package [COMPOSE_PROJECT]|install [--hub-only] [EXISTING_HUB_FILE [PUBLIC_DOMAIN [WORKER_DOMAIN]]]|join PRIMARY_HTTPS_URL [COMPOSE_PROJECT]|activate FILE [COMPOSE_PROJECT]}" ;;
esac
