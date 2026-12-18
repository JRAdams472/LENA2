#!/usr/bin/env bash
# vps-verify-production.sh — read-only production rehearsal verification for
# the lenaskitchen.app VPS deployment. Run on the VPS after the production
# compose stack has started. The script inspects Docker state and performs
# small HTTP probes; it never mutates deployment state.
set -u

cd "$(dirname "$0")/.." || exit 1

PASS=0
FAIL=0
PROJECT="${LENA_COMPOSE_PROJECT:-lena2}"
EXPECT_SEED="${EXPECT_SEED:-0}"
EDGE_NETWORK="${LENA_EDGE_NETWORK:-lena2-edge}"
EDGE_SUBNET="${LENA_EDGE_SUBNET:-192.168.48.0/24}"
OUTER_IP="${LENA_EDGE_OUTER_PROXY_IP:-192.168.48.2}"
EDGE_CADDY_IP="${LENA_EDGE_CADDY_IP:-192.168.48.10}"
APP_NETWORK="${LENA_APP_NETWORK:-${PROJECT}_app}"
APP_SUBNET="${LENA_APP_SUBNET:-172.31.1.0/24}"
APP_CADDY_IP="${LENA_APP_CADDY_IP:-172.31.1.10}"
DEFAULT_NETWORK="${LENA_DEFAULT_NETWORK:-${PROJECT}_default}"
SMOKE_IMAGE="alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf"

ok()  { PASS=$((PASS+1)); printf 'PASS  %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf 'FAIL  %s\n' "$1"; }
info() { printf 'INFO  %s\n' "$1"; }
check() { # check <label> <expected> <actual>
  if [ "$2" = "$3" ]; then ok "$1"; else bad "$1 — expected [$2] got [$3]"; fi
}

if docker info >/dev/null 2>&1; then
  DOCKER=(docker)
elif sudo docker info >/dev/null 2>&1; then
  DOCKER=(sudo docker)
else
  echo 'FAIL  docker is not available to this user (even with sudo)'
  exit 1
fi

service_container() { # service_container <compose-service> -> one container name
  local service=$1 matches count
  matches=$("${DOCKER[@]}" ps -a \
    --filter "label=com.docker.compose.project=$PROJECT" \
    --filter "label=com.docker.compose.service=$service" \
    --format '{{.Names}}' 2>/dev/null || true)
  count=$(printf '%s\n' "$matches" | sed '/^$/d' | wc -l | tr -d ' ')
  [ "$count" = '1' ] || return 1
  printf '%s\n' "$matches" | sed '/^$/d' | head -1
}

container_networks() {
  local format="{{range \$name, \$_ := .NetworkSettings.Networks}}{{println \$name}}{{end}}"
  "${DOCKER[@]}" inspect "$1" --format "$format" 2>/dev/null || true
}

container_has_network() {
  container_networks "$1" | grep -Fxq "$2"
}

container_ip_on_network() {
  "${DOCKER[@]}" inspect "$1" --format "{{with index .NetworkSettings.Networks \"$2\"}}{{.IPAddress}}{{end}}" 2>/dev/null || true
}

env_value() { # env_value <container> <key>; never print secret values at call sites
  "${DOCKER[@]}" inspect "$1" --format '{{range .Config.Env}}{{println .}}{{end}}' 2>/dev/null \
    | awk -F= -v key="$2" '$1 == key {sub(/^[^=]*=/, ""); print; exit}'
}

db_scalar() { # db_scalar <db-container> <sql>; query output only, never credentials
  local remote_cmd="export PGPASSWORD=\"\$POSTGRES_PASSWORD\"; psql -h 127.0.0.1 -U \"\$POSTGRES_USER\" -d \"\$POSTGRES_DB\" -Atc \"\$VERIFY_SQL\""
  "${DOCKER[@]}" exec -e VERIFY_SQL="$2" "$1" sh -c "$remote_cmd" 2>/dev/null
}

immutable_image_ref() {
  printf '%s' "$1" | grep -Eq '^ghcr\.io/jradams472/lena2-(api|web)(@sha256:[a-f0-9]{64}|:[0-9a-f]{7,40})$'
}

echo "== lena2 production rehearsal verification: project $PROJECT =="

declare -A CID=()
for svc in db api web caddy; do
  if c=$(service_container "$svc"); then
    CID[$svc]=$c
    ok "$svc container exists ($c)"
  else
    bad "$svc container missing or not exactly one replica"
  fi
done

for svc in db api web caddy; do
  c=${CID[$svc]:-}
  [ -n "$c" ] || continue
  status=$("${DOCKER[@]}" inspect "$c" --format '{{.State.Status}}' 2>/dev/null || echo unknown)
  check "$svc container status" 'running' "$status"
  health=$("${DOCKER[@]}" inspect "$c" --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' 2>/dev/null || echo unknown)
  case "$svc" in
    db|api|caddy) check "$svc health" 'healthy' "$health" ;;
    web)
      if [ "$health" = 'none' ] || [ "$health" = 'healthy' ]; then
        ok "web health state acceptable ($health)"
      else
        bad "web health state — expected none/healthy got [$health]"
      fi
      ;;
  esac
done

for svc in db-migrate db-grant; do
  if c=$(service_container "$svc"); then
    exit_code=$("${DOCKER[@]}" inspect "$c" --format '{{.State.ExitCode}}' 2>/dev/null || echo unknown)
    check "$svc completed successfully" '0' "$exit_code"
  else
    bad "$svc container missing or not exactly one instance"
  fi
done

if c=$(service_container db-seed); then
  exit_code=$("${DOCKER[@]}" inspect "$c" --format '{{.State.ExitCode}}' 2>/dev/null || echo unknown)
  check 'db-seed completed successfully when present' '0' "$exit_code"
elif [ "$EXPECT_SEED" = '1' ]; then
  bad 'db-seed is required for this rehearsal but was not found'
else
  info 'db-seed not present; set EXPECT_SEED=1 when reference seed is required'
fi

db_cid=${CID[db]:-}
if [ -n "$db_cid" ]; then
  migration_files=(migrations/*.up.sql)
  expected_migration=$(printf '%s\n' "${migration_files[@]}" | awk -F/ '{n=$NF; sub(/_.*/, "", n); n += 0; if (n > max) max=n} END {print max}')
  migration_state=$(db_scalar "$db_cid" 'SELECT version::text || '\''/'\'' || dirty::text FROM public.schema_migrations LIMIT 1' 2>/dev/null || echo unavailable)
  check "database schema migration $expected_migration is clean" "$expected_migration/false" "$migration_state"

  if [ "$EXPECT_SEED" = '1' ]; then
    seed_files=(migrations/seed/*.sql)
    expected_seed=${#seed_files[@]}
    actual_seed=$(db_scalar "$db_cid" 'SELECT count(*) FROM public.schema_seed' 2>/dev/null || echo unavailable)
    check 'reference seed rows match migration seed files' "$expected_seed" "$actual_seed"
  fi
fi

for svc in api web; do
  c=${CID[$svc]:-}
  [ -n "$c" ] || continue
  ref=$("${DOCKER[@]}" inspect "$c" --format '{{.Config.Image}}' 2>/dev/null || echo unknown)
  info "$svc image reference: $ref"
  if immutable_image_ref "$ref"; then
    ok "$svc uses an immutable commit-tag or digest image reference"
  else
    bad "$svc image reference is mutable or unexpected: $ref"
  fi
done

# == Deploy correctness (LEN-243) ==
# The health checks above pass on a half-applied deploy — containers can be
# perfectly healthy running last release's images. These checks catch the
# failure chain an actual production deploy hit: stale checkout -> wrong or
# partially-updated pins -> containers never recreated -> migrations that
# correctly report "no change" because the new files are not in the
# checkout. Verification ordering mirrors the deploy ordering: checkout
# first, pins second, running images third.
echo "== deploy correctness: checkout, .env pins, image provenance =="

# 1. Checkout freshness. ls-remote is read-only — no fetch mutation, no
# reliance on possibly-stale local refs. A deploy verification runs
# immediately after the deploy, when HEAD must equal origin/main exactly.
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  ok 'deploy root is a git work tree'
  head_branch=$(git symbolic-ref --short -q HEAD 2>/dev/null || true)
  if [ -z "$head_branch" ]; then
    bad 'deploy checkout is on a detached HEAD — run: git checkout main && git branch --set-upstream-to=origin/main main'
  else
    upstream=$(git rev-parse --abbrev-ref --symbolic-full-name '@{upstream}' 2>/dev/null || true)
    if [ -z "$upstream" ]; then
      bad "deploy checkout branch '$head_branch' has no upstream — plain git pull fails with 'no tracking information'; run: git branch --set-upstream-to=origin/main $head_branch"
    else
      ok "deploy checkout tracks $upstream"
    fi
  fi

  remote_sha=$(git ls-remote origin main 2>/dev/null | awk 'NR==1 {print $1}')
  head_sha=$(git rev-parse HEAD 2>/dev/null || echo unknown)
  if [ -z "$remote_sha" ]; then
    bad 'could not reach origin to compare the checkout — network or credentials problem'
  else
    if [ "$head_sha" = "$remote_sha" ]; then
      ok 'deploy checkout matches origin/main'
    else
      bad "deploy checkout is stale — HEAD $head_sha != origin/main $remote_sha; the git pull never happened (or main moved since the deploy started). Run: git fetch origin && git merge --ff-only origin/main, then redeploy"
    fi
  fi

  dirty=$(git status --porcelain --untracked-files=no 2>/dev/null || true)
  if [ -z "$dirty" ]; then
    ok 'deploy checkout has no modified tracked files'
  else
    bad "deploy checkout has local modifications that can block the next pull: $dirty"
  fi
else
  bad 'deploy root is not a git work tree — deploy correctness cannot be verified'
fi

# 2. Pin coherence: the .env image pins must equal the image references the
# running containers were actually created from. This single comparison
# catches both halves of the classic failure — a pin edited wrong AND a
# correct pin the containers were never recreated for.
env_file=.env
if [ -f "$env_file" ]; then
  ok '.env exists in the deploy checkout'
  for svc in api web; do
    c=${CID[$svc]:-}
    [ -n "$c" ] || continue
    upper=$(printf '%s' "$svc" | tr '[:lower:]' '[:upper:]')
    pin=$(awk -F= -v key="LENA_${upper}_IMAGE" '$1 == key {sub(/^[^=]*=/, ""); print; exit}' "$env_file" 2>/dev/null | tr -d '' | xargs 2>/dev/null || true)
    running=$("${DOCKER[@]}" inspect "$c" --format '{{.Config.Image}}' 2>/dev/null || echo unknown)
    if [ -z "$pin" ]; then
      bad ".env has no LENA_${upper}_IMAGE pin — compose falls back to a mutable or wrong reference"
      continue
    fi
    if [ "$pin" = "$running" ]; then
      ok "$svc running container matches the .env pin"
    else
      bad "$svc pin/running mismatch — .env pins [$pin] but the container runs [$running]: either the pin is wrong or the container was never recreated after the pin was fixed. Run the compose pull + up sequence for $svc"
    fi
  done
else
  bad '.env missing from the deploy checkout — pins cannot be verified'
fi

# 3. Image provenance: published images carry the OCI revision label (the
# commit sha they were built from, via docker/metadata-action). A coherent
# deploy runs images built from the same commit the checkout sits on.
for svc in api web; do
  c=${CID[$svc]:-}
  [ -n "$c" ] || continue
  img=$("${DOCKER[@]}" inspect "$c" --format '{{.Image}}' 2>/dev/null || echo unknown)
  revision=$("${DOCKER[@]}" inspect "$img" --format '{{index .Config.Labels "org.opencontainers.image.revision"}}' 2>/dev/null || true)
  if [ -z "$revision" ]; then
    info "$svc image carries no revision label — provenance cannot be compared (pre-label build?)"
    continue
  fi
  if [ -n "${head_sha:-}" ] && [ "$head_sha" != 'unknown' ]; then
    if [ "$revision" = "$head_sha" ]; then
      ok "$svc image was built from the checkout commit"
    else
      bad "$svc image provenance mismatch — image built from $revision but the checkout is at $head_sha: pins and checkout belong to different releases"
    fi
  fi
done

optional=$( \
  "${DOCKER[@]}" ps -a \
    --filter "label=com.docker.compose.project=$PROJECT" \
    --format '{{.Names}}' 2>/dev/null \
    | grep -E '(^|[-_])(ocr|ollama|ollama-pull|seq|jaeger)([-_]|$)' 2>/dev/null || true \
)
if [ -z "$optional" ]; then
  ok 'no optional OCR/Ollama/Seq/Jaeger containers exist in the production project'
else
  bad "optional containers present: $optional"
fi

for svc in db api web caddy db-migrate db-grant; do
  c=$(service_container "$svc" 2>/dev/null || true)
  [ -n "$c" ] || continue
  bindings=$("${DOCKER[@]}" inspect "$c" --format '{{json .HostConfig.PortBindings}}' 2>/dev/null || echo unknown)
  if [ "$bindings" = 'null' ] || [ "$bindings" = '{}' ]; then
    ok "$svc publishes no host ports"
  else
    bad "$svc publishes host ports: $bindings"
  fi
done

listeners=$(ss -tlnp 2>/dev/null | awk 'NR>1 {print $4}' | grep -vE '^(127\.|\[::1\]|::1)' || true)
unexpected_listeners=''
while IFS= read -r line; do
  [ -z "$line" ] && continue
  port="${line##*:}"
  case "$port" in
    22|80|443) ;;
    *) unexpected_listeners="$unexpected_listeners $line" ;;
  esac
done <<< "$listeners"
if [ -z "$unexpected_listeners" ]; then
  ok 'only ssh/80/443 listen externally on the VPS'
else
  bad "unexpected external listeners:$unexpected_listeners"
fi

if "${DOCKER[@]}" network inspect "$EDGE_NETWORK" >/dev/null 2>&1; then
  ok "$EDGE_NETWORK exists"
  subnets=$("${DOCKER[@]}" network inspect "$EDGE_NETWORK" --format '{{range .IPAM.Config}}{{.Subnet}} {{end}}' 2>/dev/null | xargs 2>/dev/null || true)
  case " $subnets " in
    *" $EDGE_SUBNET "*) ok "$EDGE_NETWORK subnet is $EDGE_SUBNET" ;;
    *) bad "$EDGE_NETWORK subnet — expected $EDGE_SUBNET got [$subnets]" ;;
  esac

  edge_members_file=$(mktemp)
  trap 'rm -f "$edge_members_file"' EXIT
  "${DOCKER[@]}" network inspect "$EDGE_NETWORK" --format '{{range .Containers}}{{.Name}} {{.IPv4Address}}{{println}}{{end}}' 2>/dev/null | sed '/^$/d' > "$edge_members_file"

  unexpected_edge=$(awk '{base=$1; sub(/-[0-9]+$/, "", base); if ($1 != "adams-caddy" && base != "lena2-caddy") print $1}' "$edge_members_file" | xargs 2>/dev/null || true)
  if [ -z "$unexpected_edge" ]; then
    ok 'only adams-caddy and lena2-caddy are lena2-edge members'
  else
    bad "unexpected lena2-edge members: $unexpected_edge"
  fi

  for forbidden in lena2-api lena2-web lena2-db lena2-db-migrate lena2-db-grant lena2-db-seed; do
    if awk -v n="$forbidden" '{base=$1; sub(/-[0-9]+$/, "", base); if (base == n) found=1} END {exit !found}' "$edge_members_file"; then
      bad "$forbidden must not join $EDGE_NETWORK"
    else
      ok "$forbidden is not on $EDGE_NETWORK"
    fi
  done

  if "${DOCKER[@]}" inspect adams-caddy >/dev/null 2>&1; then
    outer_actual=$(container_ip_on_network adams-caddy "$EDGE_NETWORK")
    check 'adams-caddy fixed lena2-edge address' "$OUTER_IP" "$outer_actual"
  else
    bad 'adams-caddy container is not running/found'
  fi

  c=${CID[caddy]:-}
  if [ -n "$c" ]; then
    inner_edge_ip=$(container_ip_on_network "$c" "$EDGE_NETWORK")
    check 'lena2-caddy fixed lena2-edge address' "$EDGE_CADDY_IP" "$inner_edge_ip"
  fi
else
  bad "$EDGE_NETWORK does not exist"
fi

if "${DOCKER[@]}" network inspect "$APP_NETWORK" >/dev/null 2>&1; then
  ok "$APP_NETWORK exists"
  app_subnets=$("${DOCKER[@]}" network inspect "$APP_NETWORK" --format '{{range .IPAM.Config}}{{.Subnet}} {{end}}' 2>/dev/null | xargs 2>/dev/null || true)
  case " $app_subnets " in
    *" $APP_SUBNET "*) ok "$APP_NETWORK subnet is $APP_SUBNET" ;;
    *) bad "$APP_NETWORK subnet — expected $APP_SUBNET got [$app_subnets]" ;;
  esac
else
  bad "$APP_NETWORK does not exist"
fi

for svc in api web caddy; do
  c=${CID[$svc]:-}
  [ -n "$c" ] || continue
  if container_has_network "$c" "$APP_NETWORK"; then
    ok "$svc joins $APP_NETWORK"
  else
    bad "$svc does not join $APP_NETWORK"
  fi
done

c=${CID[db]:-}
if [ -n "$c" ]; then
  if container_has_network "$c" "$APP_NETWORK"; then
    bad "db must not join $APP_NETWORK"
  else
    ok "db does not join $APP_NETWORK"
  fi
  if container_has_network "$c" "$DEFAULT_NETWORK"; then
    ok "db joins $DEFAULT_NETWORK"
  else
    bad "db does not join $DEFAULT_NETWORK"
  fi
fi

c=${CID[api]:-}
if [ -n "$c" ]; then
  if container_has_network "$c" "$DEFAULT_NETWORK"; then
    ok "api joins $DEFAULT_NETWORK for database access"
  else
    bad "api does not join $DEFAULT_NETWORK"
  fi
fi

for svc in web caddy; do
  c=${CID[$svc]:-}
  [ -n "$c" ] || continue
  if container_has_network "$c" "$DEFAULT_NETWORK"; then
    bad "$svc must not join $DEFAULT_NETWORK"
  else
    ok "$svc does not join $DEFAULT_NETWORK"
  fi
done

c=${CID[caddy]:-}
if [ -n "$c" ]; then
  app_ip=$(container_ip_on_network "$c" "$APP_NETWORK")
  check 'lena2-caddy fixed app-network address' "$APP_CADDY_IP" "$app_ip"
fi

# Runtime caps must match the committed production envelope. Values are bytes
# and nanocpus as exposed by Docker inspect.
check_runtime_cap() { # service memoryBytes nanoCPUs pids
  local svc=$1 want_mem=$2 want_cpu=$3 want_pids=$4 c actual_mem actual_cpu actual_pids
  c=${CID[$svc]:-}
  [ -n "$c" ] || return 0
  actual_mem=$("${DOCKER[@]}" inspect "$c" --format '{{.HostConfig.Memory}}' 2>/dev/null || echo unknown)
  actual_cpu=$("${DOCKER[@]}" inspect "$c" --format '{{.HostConfig.NanoCPUs}}' 2>/dev/null || echo unknown)
  actual_pids=$("${DOCKER[@]}" inspect "$c" --format '{{.HostConfig.PidsLimit}}' 2>/dev/null || echo unknown)
  check "$svc memory cap" "$want_mem" "$actual_mem"
  check "$svc cpu cap" "$want_cpu" "$actual_cpu"
  if [ "$want_pids" != 'skip' ]; then
    check "$svc pids cap" "$want_pids" "$actual_pids"
  fi
}
check_runtime_cap db 536870912 500000000 skip
check_runtime_cap api 402653184 750000000 256
check_runtime_cap web 268435456 500000000 256
check_runtime_cap caddy 67108864 250000000 skip

# Trusted-proxy and feature posture are checked without printing secrets or
# unrelated env values.
c=${CID[api]:-}
if [ -n "$c" ]; then
  runtime_env=$(env_value "$c" LENA_ENV)
  cors_origins=$(env_value "$c" LENA_CORS_ALLOWED_ORIGINS)
  approval_required=$(env_value "$c" LENA_REQUIRE_MEMBER_APPROVAL)
  trusted_proxies=$(env_value "$c" LENA_TRUSTED_PROXY_CIDRS)
  check 'api runs in production mode' 'production' "$runtime_env"
  check 'api CORS origin is production apex only' 'https://lenaskitchen.app' "$cors_origins"
  check 'member approval gate remains enabled' 'true' "$approval_required"
  check 'api trusts exactly the inner and outer proxy /32s' "$APP_CADDY_IP/32,$OUTER_IP/32" "$trusted_proxies"
  scan_enabled=$(env_value "$c" LENA_RECIPE_SCAN_IMPORT_ENABLED)
  nutrition_enabled=$(env_value "$c" LENA_NUTRITION_OCR_ENABLED)
  check 'recipe scan import feature is disabled' 'false' "$scan_enabled"
  check 'nutrition OCR feature is disabled' 'false' "$nutrition_enabled"
  for key in LENA_OCR_SERVICE_URL LENA_OLLAMA_URL LENA_AI_PROVIDER; do
    value=$(env_value "$c" "$key")
    check "$key is blank" '' "$value"
  done
fi

c=${CID[caddy]:-}
if [ -n "$c" ]; then
  outer_proxy_cidrs=$(env_value "$c" LENA_OUTER_PROXY_CIDRS)
  check 'inner caddy trusts exactly the outer proxy /32' "$OUTER_IP/32" "$outer_proxy_cidrs"
fi

# Small internal smoke through the intended application-internal proxy path.
health_body=$("${DOCKER[@]}" run --rm --network "$EDGE_NETWORK" "$SMOKE_IMAGE" \
  sh -c 'wget -qO- -T 10 http://lena2-caddy/health' 2>/dev/null || true)
case "$health_body" in
  *'"status"'*'"ok"'*) ok 'internal lena2-caddy /health returns ok' ;;
  *) bad "internal lena2-caddy /health unexpected response: $health_body" ;;
esac

web_body=$("${DOCKER[@]}" run --rm --network "$EDGE_NETWORK" "$SMOKE_IMAGE" \
  sh -c 'wget -qO- -T 15 http://lena2-caddy/' 2>/dev/null || true)
if printf '%s' "$web_body" | grep -qi '<html'; then
  ok 'internal lena2-caddy root serves the web application'
else
  bad 'internal lena2-caddy root did not serve recognizable web HTML'
fi

graphql_probe=$("${DOCKER[@]}" run --rm --network "$EDGE_NETWORK" \
  "$SMOKE_IMAGE" \
  sh -c "wget -S -O - -T 10 --header='content-type: application/json' --post-data='{\"query\":\"{__typename}\"}' http://lena2-caddy/graphql" 2>&1 || true)
case "$graphql_probe" in
  *401*|*unauthenticated*|*UNAUTHENTICATED*) ok 'internal GraphQL route reaches API and rejects anonymous callers' ;;
  *) bad "internal GraphQL anonymous probe unexpected: $graphql_probe" ;;
esac

# Public smoke through the central edge. The hostnames are already delegated;
# these probes prove the full double-proxy path once the rehearsal stack is up.
apex_health=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://lenaskitchen.app/health 2>/dev/null || echo 000)
api_health=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://api.lenaskitchen.app/health 2>/dev/null || echo 000)
apex_root=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://lenaskitchen.app/ 2>/dev/null || echo 000)
www_code=$(curl -sS -o /dev/null -w '%{http_code}' -I --max-time 20 https://www.lenaskitchen.app/ 2>/dev/null || echo 000)
www_loc=$(curl -sSI --max-time 20 https://www.lenaskitchen.app/ 2>/dev/null | grep -i '^location:' | awk '{print $2}' | tr -d '\r' || true)
check 'public apex /health through double proxy' '200' "$apex_health"
check 'public api hostname /health through double proxy' '200' "$api_health"
check 'public apex root serves web' '200' "$apex_root"
if { [ "$www_code" = '301' ] || [ "$www_code" = '308' ]; } && [ "$www_loc" = 'https://lenaskitchen.app/' ]; then
  ok 'www.lenaskitchen.app redirects to apex'
else
  bad "www.lenaskitchen.app redirect — got $www_code location [$www_loc]"
fi

for svc in db api web caddy; do
  c=${CID[$svc]:-}
  [ -n "$c" ] || continue
  log_config=$("${DOCKER[@]}" inspect "$c" --format '{{json .HostConfig.LogConfig}}' 2>/dev/null || echo unknown)
  if printf '%s' "$log_config" | grep -q 'json-file' \
    && printf '%s' "$log_config" | grep -q 'max-size' \
    && printf '%s' "$log_config" | grep -q '10m' \
    && printf '%s' "$log_config" | grep -q 'max-file' \
    && printf '%s' "$log_config" | grep -q '"3"'; then
    ok "$svc uses bounded json-file logs (10m x 3)"
  else
    bad "$svc log rotation config unexpected: $log_config"
  fi

  recent_logs=$("${DOCKER[@]}" logs --tail 200 "$c" 2>&1 || true)
  if printf '%s\n' "$recent_logs" | grep -Eiq 'panic|fatal error'; then
    bad "$svc recent logs contain panic/fatal error"
  else
    ok "$svc recent logs contain no panic/fatal error"
  fi
  error_count=$(printf '%s\n' "$recent_logs" | grep -ci 'error' 2>/dev/null || true)
  info "$svc recent log lines containing 'error': $error_count"
done

echo
echo "== result: $PASS passed, $FAIL failed =="
[ "$FAIL" -eq 0 ]
