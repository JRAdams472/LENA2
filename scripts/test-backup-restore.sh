#!/usr/bin/env bash
# test-backup-restore.sh — end-to-end encrypted backup/restore drill.
# Creates a throwaway Postgres fixture, backs it up with age encryption,
# proves ciphertext is not decryptable with the wrong key, restores into an
# isolated scratch database, validates representative rows, and exercises
# retention pruning. Intended for local verification and CI.
set -euo pipefail

export MSYS_NO_PATHCONV=1

hostpath() {
  if command -v cygpath >/dev/null 2>&1; then cygpath -w "$1"; else printf '%s' "$1"; fi
}

cd "$(dirname "$0")/.."
# shellcheck source=scripts/backup-age.sh
source scripts/backup-age.sh

POSTGRES_IMAGE="pgvector/pgvector:0.8.7-pg18@sha256:38681dc6eaf55308e2a4c6de392d131652dcfac70e1263e35cd9b5ea3fe39782"
MIGRATE_IMAGE="migrate/migrate:v4.20.1@sha256:76cc2074cb6642631f34a898ced71e6aeaa6b1a4d78c4daa743275a22e0c5be7"

SUFFIX="$(date -u +%Y%m%d%H%M%S)-$$"
NETWORK="lena2-backup-test-$SUFFIX"
SOURCE="lena2-backup-source-$SUFFIX"
SOURCE_PW="backup-drill-password"
TMP="$(mktemp -d)"
export LENA_BACKUP_AGE_VOLUME="lena2-backup-age-test-$SUFFIX"
AGE_VOLUME="$LENA_BACKUP_AGE_VOLUME"

cleanup() {
  docker rm -f "$SOURCE" >/dev/null 2>&1 || true
  docker network rm "$NETWORK" >/dev/null 2>&1 || true
  docker volume rm "$AGE_VOLUME" >/dev/null 2>&1 || true
  rm -rf "$TMP"
}
trap cleanup EXIT

echo "drill: generating throwaway age keypair"
ensure_backup_age_volume
docker run --rm \
  --network none \
  --read-only \
  --cap-drop ALL \
  --security-opt no-new-privileges \
  --user "$(id -u):$(id -g)" \
  -v "$AGE_VOLUME:/opt/age:ro" \
  -v "$(hostpath "$TMP"):/out" \
  "$AGE_ALPINE_IMAGE" \
  /opt/age/age-keygen -o /out/backup-key.txt
docker run --rm \
  --network none \
  --read-only \
  --cap-drop ALL \
  --security-opt no-new-privileges \
  --user "$(id -u):$(id -g)" \
  -v "$AGE_VOLUME:/opt/age:ro" \
  -v "$(hostpath "$TMP"):/out" \
  "$AGE_ALPINE_IMAGE" \
  /opt/age/age-keygen -o /out/wrong-key.txt
PUBKEY="$(sed -n 's/^# public key: //p' "$TMP/backup-key.txt")"
[ -n "$PUBKEY" ] || { echo "drill: failed to parse age public key" >&2; exit 1; }
printf '%s\n' "$PUBKEY" > "$TMP/backup-public-key.txt"

echo "drill: starting isolated source postgres"
docker network create --internal "$NETWORK" >/dev/null
docker run -d \
  --name "$SOURCE" \
  --network "$NETWORK" \
  --network-alias db \
  -e POSTGRES_USER=lena \
  -e POSTGRES_PASSWORD="$SOURCE_PW" \
  -e POSTGRES_DB=lena \
  -e PGDATA=/var/lib/postgresql/data \
  "$POSTGRES_IMAGE" >/dev/null

ready=0
for _ in $(seq 1 45); do
  if docker exec "$SOURCE" pg_isready -U lena -d lena >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done
[ "$ready" = "1" ] || { echo "drill: source postgres did not become ready" >&2; exit 1; }

echo "drill: applying real migrations"
docker run --rm \
  --network "$NETWORK" \
  -v "$(hostpath "$PWD/migrations"):/migrations:ro" \
  "$MIGRATE_IMAGE" \
  -path /migrations \
  -database "postgres://lena:$SOURCE_PW@db:5432/lena?sslmode=disable" \
  up >/dev/null

echo "drill: inserting sentinel row"
docker exec -e PGPASSWORD="$SOURCE_PW" "$SOURCE" \
  psql -h 127.0.0.1 -U lena -d lena -v ON_ERROR_STOP=1 -c \
  "INSERT INTO identity.users (provider, external_subject, email, display_name, created_by) VALUES ('test', 'backup-drill-subject', 'backup-drill@example.invalid', 'Backup Drill', 'backup-drill')" >/dev/null

echo "drill: creating encrypted backup"
LENA_DB_CONTAINER="$SOURCE" \
LENA_BACKUP_PUBLIC_KEY_FILE="$TMP/backup-public-key.txt" \
LENA_BACKUP_DIR="$TMP/backups" \
  bash scripts/backup-db.sh

shopt -s nullglob
ARTIFACTS=("$TMP/backups"/lena2-*.dump.age)
[ "${#ARTIFACTS[@]}" -eq 1 ] || { echo "drill: expected exactly one backup artifact" >&2; exit 1; }
ARTIFACT="${ARTIFACTS[0]}"

if grep -a -q 'backup-drill@example.invalid' "$ARTIFACT"; then
  echo "drill: sentinel plaintext appeared in encrypted artifact" >&2
  exit 1
fi
echo "drill: artifact ciphertext does not expose sentinel plaintext"

echo "drill: proving wrong private key cannot decrypt artifact"
if docker run --rm -i \
  --network none \
  --read-only \
  --cap-drop ALL \
  --security-opt no-new-privileges \
  --user "$(id -u):$(id -g)" \
  -v "$AGE_VOLUME:/opt/age:ro" \
  -v "$(hostpath "$ARTIFACT"):/in/artifact.dump.age:ro" \
  -v "$(hostpath "$TMP/wrong-key.txt"):/in/key.txt:ro" \
  "$AGE_ALPINE_IMAGE" \
  /opt/age/age -d -i /in/key.txt /in/artifact.dump.age >/dev/null 2>&1; then
  echo "drill: wrong private key unexpectedly decrypted artifact" >&2
  exit 1
fi
echo "drill: wrong private key rejected"

echo "drill: restoring with correct private key into isolated scratch database"
LENA_BACKUP_PRIVATE_KEY_FILE="$TMP/backup-key.txt" \
LENA_RESTORE_VERIFY_SQL="SELECT (SELECT count(*) FROM identity.users WHERE external_subject = 'backup-drill-subject' AND email = 'backup-drill@example.invalid') = 1 AND has_table_privilege('lena_app', 'identity.users', 'SELECT')" \
  bash scripts/restore-db.sh "$ARTIFACT"

echo "drill: exercising retention pruning"
PRUNE_DIR="$TMP/prune-fixture"
mkdir -p "$PRUNE_DIR"
fixture() {
  printf 'ciphertext-fixture\n' > "$PRUNE_DIR/lena2-$1.dump.age"
}
# Thirteen monthly artifacts prove that the monthly tier keeps the 12 most
# recent backup months rather than merely every month older than the daily tier.
for month in 202301 202302 202303 202304 202305 202306 202307 202308 202309 202310 202311 202312; do
  fixture "$month"01-000000
done
# January 2024 supplies more than seven distinct backup dates. Multiple
# artifacts on January 10 prove only the newest artifact for that date survives.
for day in 01 02 03 04 05 06 07 08 09 10; do
  fixture 202401"$day"-000000
done
fixture 20240110-010000
fixture 20240110-020000
printf 'ciphertext-fixture\n' > "$PRUNE_DIR/unparseable.dump.age"
LENA_BACKUP_DIR="$PRUNE_DIR" bash scripts/prune-backups.sh >/dev/null

[ ! -e "$PRUNE_DIR/lena2-20230101-000000.dump.age" ] || { echo "drill: retention kept thirteenth monthly artifact" >&2; exit 1; }
[ -e "$PRUNE_DIR/lena2-20230201-000000.dump.age" ] || { echo "drill: retention deleted twelfth monthly artifact" >&2; exit 1; }
[ ! -e "$PRUNE_DIR/lena2-20240101-000000.dump.age" ] || { echo "drill: retention kept aged-out daily artifact" >&2; exit 1; }
[ ! -e "$PRUNE_DIR/lena2-20240103-000000.dump.age" ] || { echo "drill: retention kept eighth daily artifact" >&2; exit 1; }
[ -e "$PRUNE_DIR/lena2-20240104-000000.dump.age" ] || { echo "drill: retention deleted seventh daily artifact" >&2; exit 1; }
[ ! -e "$PRUNE_DIR/lena2-20240110-000000.dump.age" ] || { echo "drill: retention kept older same-day artifact" >&2; exit 1; }
[ ! -e "$PRUNE_DIR/lena2-20240110-010000.dump.age" ] || { echo "drill: retention kept middle same-day artifact" >&2; exit 1; }
[ -e "$PRUNE_DIR/lena2-20240110-020000.dump.age" ] || { echo "drill: retention deleted newest same-day artifact" >&2; exit 1; }
[ -e "$PRUNE_DIR/lena2-20231201-000000.dump.age" ] || { echo "drill: retention deleted prior-month artifact" >&2; exit 1; }
[ -e "$PRUNE_DIR/unparseable.dump.age" ] || { echo "drill: retention deleted unparsable artifact" >&2; exit 1; }
echo "drill: retention policy passed fixture assertions"

echo "backup/restore drill passed"
