#!/usr/bin/env bash
# restore-db.sh — decrypt a LENA Postgres backup and restore it into an
# isolated scratch Postgres container/volume. This script never connects to
# or overwrites the live compose database.
#
# Usage:
#   LENA_BACKUP_PRIVATE_KEY_FILE=/secure/offline/path/lena2-backup-key.txt \
#     bash scripts/restore-db.sh backups/lena2-YYYYMMDD-HHMMSS.dump.age
#
# Optional drill verification: set LENA_RESTORE_VERIFY_SQL to a scalar SQL
# boolean query that must return true in the restored scratch database.
#
# By default the scratch container and volume are removed after successful
# verification. Set LENA_RESTORE_KEEP_SCRATCH=1 to leave the networkless
# scratch database in place for manual inspection or recovery promotion.
set -euo pipefail

# Git Bash on Windows rewrites absolute container paths into Windows paths.
export MSYS_NO_PATHCONV=1

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/backup-age.sh
source "$SCRIPT_DIR/backup-age.sh"

hostpath() {
  if command -v cygpath >/dev/null 2>&1; then cygpath -w "$1"; else printf '%s' "$1"; fi
}

[ $# -eq 1 ] || { echo "usage: restore-db.sh <artifact.dump.age>" >&2; exit 1; }
ARTIFACT="$1"
KEY_FILE="${LENA_BACKUP_PRIVATE_KEY_FILE:-${AGE_SECRET_KEY_FILE:-}}"
if [ -z "$KEY_FILE" ]; then
  echo "restore: LENA_BACKUP_PRIVATE_KEY_FILE is required" >&2
  exit 1
fi
[ -f "$ARTIFACT" ] || { echo "restore: artifact not found: $ARTIFACT" >&2; exit 1; }
[ -f "$KEY_FILE" ] || { echo "restore: private key file not found: $KEY_FILE" >&2; exit 1; }
ARTIFACT="$(realpath "$ARTIFACT")"
KEY_FILE="$(realpath "$KEY_FILE")"

if [ "$(head -c 18 "$ARTIFACT")" != "age-encryption.org" ]; then
  echo "restore: artifact does not have an age ciphertext header" >&2
  exit 1
fi
if ! grep -q '^AGE-SECRET-KEY-' "$KEY_FILE"; then
  echo "restore: private key file does not contain an AGE-SECRET-KEY line" >&2
  exit 1
fi

POSTGRES_IMAGE="pgvector/pgvector:0.8.7-pg18@sha256:38681dc6eaf55308e2a4c6de392d131652dcfac70e1263e35cd9b5ea3fe39782"
STAMP="$(date -u +%Y%m%d%H%M%S)-$$"
CID="lena2-restore-$STAMP"
VOLUME="lena2-restore-$STAMP"
KEEP_SCRATCH="${LENA_RESTORE_KEEP_SCRATCH:-0}"
SCRATCH_PW="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"

cleanup() {
  if [ "$KEEP_SCRATCH" != "1" ]; then
    docker rm -f "$CID" >/dev/null 2>&1 || true
    docker volume rm "$VOLUME" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

echo "restore: starting isolated scratch postgres $CID (no networks, no host ports)"
docker run -d \
  --name "$CID" \
  --network none \
  -e POSTGRES_USER=lena \
  -e POSTGRES_PASSWORD="$SCRATCH_PW" \
  -e POSTGRES_DB=lena \
  -e PGDATA=/var/lib/postgresql/data \
  -v "$VOLUME:/var/lib/postgresql/data" \
  "$POSTGRES_IMAGE" >/dev/null

# The probe must use the same TCP path as the restore commands below.
# pg_isready without -h connects over the unix socket, which the image's
# temporary init server serves with listen_addresses='' — so a socket probe
# can pass seconds before postgres starts accepting TCP, and the first
# psql -h 127.0.0.1 then hits connection refused. An authenticated TCP
# SELECT is the strictest probe: it also covers the pg_hba/password path
# the real commands depend on.
ready=0
for _ in $(seq 1 45); do
  if docker exec -e PGPASSWORD="$SCRATCH_PW" "$CID"     psql -h 127.0.0.1 -U lena -d lena -Atc 'SELECT 1' >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done
if [ "$ready" != "1" ]; then
  echo "restore: scratch postgres did not become ready" >&2
  exit 1
fi

echo "restore: creating application role in scratch database so dumped grants resolve"
docker exec -e PGPASSWORD="$SCRATCH_PW" "$CID" \
  psql -h 127.0.0.1 -U lena -d lena -v ON_ERROR_STOP=1 -c 'CREATE ROLE lena_app WITH LOGIN' >/dev/null

ensure_backup_age_volume

echo "restore: decrypting artifact in memory and restoring into scratch database"
age_user=(--user "$(id -u):$(id -g)")
if [[ "${OSTYPE:-}" == msys* || "${OSTYPE:-}" == cygwin* ]]; then
  # Docker Desktop maps an ACL-restricted Windows key into the container as
  # root-owned mode 0600, so the intended nonroot numeric uid cannot read it.
  # The decryptor remains networkless, read-only, and capabilityless.
  age_user=()
fi
docker run --rm -i \
  --network none \
  --read-only \
  --cap-drop ALL \
  --security-opt no-new-privileges \
  "${age_user[@]}" \
  -v "$AGE_VOLUME:/opt/age:ro" \
  -v "$(hostpath "$ARTIFACT"):/in/artifact.dump.age:ro" \
  -v "$(hostpath "$KEY_FILE"):/in/key.txt:ro" \
  "$AGE_ALPINE_IMAGE" \
  /opt/age/age -d -i /in/key.txt /in/artifact.dump.age \
  | docker exec -i -e PGPASSWORD="$SCRATCH_PW" "$CID" \
      pg_restore -h 127.0.0.1 -U lena -d lena --no-owner --exit-on-error

VERSION_LINE="$(docker exec -e PGPASSWORD="$SCRATCH_PW" "$CID" \
  psql -h 127.0.0.1 -U lena -d lena -v ON_ERROR_STOP=1 -Atc \
  "SELECT version::text || '/' || dirty::text FROM public.schema_migrations LIMIT 1")"
if ! printf '%s' "$VERSION_LINE" | grep -Eq '^[0-9]+/false$'; then
  echo "restore: schema_migrations missing or dirty after restore (got: $VERSION_LINE)" >&2
  exit 1
fi
echo "restore: schema_migrations version ${VERSION_LINE%/false}, clean"

echo "restore: representative row counts"
docker exec -e PGPASSWORD="$SCRATCH_PW" "$CID" \
  psql -h 127.0.0.1 -U lena -d lena -v ON_ERROR_STOP=1 -Atc \
  "SELECT 'identity.users=' || count(*) FROM identity.users
   UNION ALL SELECT 'inventory.categories=' || count(*) FROM inventory.category
   UNION ALL SELECT 'recipe.recipes=' || count(*) FROM recipe.recipe
   UNION ALL SELECT 'mealplan.plans=' || count(*) FROM mealplan.meal_plan
   ORDER BY 1"

if [ -n "${LENA_RESTORE_VERIFY_SQL:-}" ]; then
  VERIFY_RESULT="$(docker exec -e PGPASSWORD="$SCRATCH_PW" "$CID" \
    psql -h 127.0.0.1 -U lena -d lena -v ON_ERROR_STOP=1 -Atc "$LENA_RESTORE_VERIFY_SQL")"
  if [ "$VERIFY_RESULT" != "t" ]; then
    echo "restore: custom verification query did not return true (got: $VERIFY_RESULT)" >&2
    exit 1
  fi
  echo "restore: custom verification query passed"
fi

if [ "$KEEP_SCRATCH" = "1" ]; then
  echo "restore: KEEPING scratch container=$CID volume=$VOLUME (networkless; no host ports)"
  echo "restore: remove it when finished with: docker rm -f $CID && docker volume rm $VOLUME"
else
  echo "restore: scratch container and volume will be removed"
fi
echo "restore: verified isolated restore; live database was not touched"
