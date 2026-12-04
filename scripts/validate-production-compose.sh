#!/usr/bin/env bash
# Renders the production compose overlays with deterministic non-secret
# validation values, validates the resulting Compose model, and validates the
# production internal Caddyfile with the exact pinned Caddy image.
set -euo pipefail

cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

env_file="$tmp/production-compose.env"
key_file="$tmp/AuthKey_VALIDATIONONLY.p8"
printf '%s\n' 'validation-only placeholder; not a real Apple private key' > "$key_file"

cat > "$env_file" <<ENVEOF
POSTGRES_PASSWORD=compose-validation-postgres
LENA_DB_PASSWORD=compose-validation-lena-app
LENA_GOOGLE_CLIENT_ID=compose-validation.apps.googleusercontent.com
LENA_AUTH_AUDIENCES=compose-validation.apps.googleusercontent.com
NEXT_PUBLIC_GOOGLE_CLIENT_ID=compose-validation.apps.googleusercontent.com
LENA_SESSION_SECRET=compose-validation-session-secret-0123456789
LENA_CORS_ALLOWED_ORIGINS=https://lenaskitchen.app
LENA_API_IMAGE=ghcr.io/jradams472/lena2-api:e9b6cd1
LENA_WEB_IMAGE=ghcr.io/jradams472/lena2-web:e9b6cd1
LENA_EDGE_OUTER_PROXY_IP=192.168.48.2
LENA_EDGE_CADDY_IP=192.168.48.10
LENA_APP_CADDY_IP=172.31.1.10
LENA_APP_SUBNET=172.31.1.0/24
LENA_APPLE_PRIVATE_KEY_SOURCE=$key_file
ENVEOF

validate_model() {
  # Native Windows Go binaries can be blocked or slow-scanned in local desktop
  # environments. CI runs Linux and uses the toolchain directly; Git Bash uses
  # the same source tree inside the Go container instead.
  if [[ "${OSTYPE:-}" == msys* || "${OSTYPE:-}" == cygwin* ]]; then
    local root
    root=$(pwd -W 2>/dev/null || pwd)
    MSYS_NO_PATHCONV=1 docker run --rm -i \
      -v "$root:/src" -w /src \
      golang:1.26.11-bookworm \
      go run ./tools/prodcomposevalidate < "$1"
  else
    go run ./tools/prodcomposevalidate < "$1"
  fi
}

render_and_validate() {
  local name=$1
  shift
  echo "==> render and validate $name production compose model"
  docker compose --env-file "$env_file" \
    -f docker-compose.yml -f docker-compose.prod.yml "$@" \
    config --format json > "$tmp/$name.json"
  validate_model "$tmp/$name.json"
}

render_and_validate base
render_and_validate apple -f docker-compose.apple.yml

echo "==> validate production internal Caddyfile"
root=$(pwd -W 2>/dev/null || pwd)
MSYS_NO_PATHCONV=1 docker run --rm \
  -e LENA_OUTER_PROXY_CIDRS=192.168.48.2/32 \
  -v "$root/deploy/caddy/Caddyfile.production:/etc/caddy/Caddyfile:ro" \
  caddy:2.11.9-alpine@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0 \
  caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile

for required in \
  'trusted_proxies static {$LENA_OUTER_PROXY_CIDRS}' \
  'trusted_proxies_strict' \
  'header_up X-Forwarded-Proto https'; do
  if ! grep -Fq "$required" deploy/caddy/Caddyfile.production; then
    echo "production Caddyfile is missing required directive: $required" >&2
    exit 1
  fi
done
if grep -v '^[[:space:]]*#' deploy/caddy/Caddyfile.production | grep -Fq 'private_ranges'; then
  echo 'production Caddyfile must not trust private_ranges' >&2
  exit 1
fi

echo 'production compose validation passed'
