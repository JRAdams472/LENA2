#!/usr/bin/env bash
# backup-db.sh — encrypted custom-format Postgres backup for LENA.
#
# The plaintext pg_dump stream exists only in the exec/pipe channel. It is
# encrypted in memory by an ephemeral age container and only ciphertext is
# written to BACKUP_HOST_DIR. The server needs only the age public key; the
# private key stays offline.
#
# Production usage:
#   LENA_COMPOSE_PROJECT=lena2 \
#   LENA_BACKUP_PUBLIC_KEY_FILE=/opt/lena2/backup-public-key.txt \
#   LENA_BACKUP_DIR=/opt/lena2/backups \
#     bash scripts/backup-db.sh
#
# Overrides for drills/nonstandard deployments:
#   LENA_DB_CONTAINER=<container-id-or-name>  # explicit db container
#   LENA_COMPOSE_PROJECT=<project>            # compose label lookup project
set -euo pipefail

# Git Bash on Windows rewrites absolute container paths into Windows paths.
export MSYS_NO_PATHCONV=1

cd "$(dirname "$0")/.."
# shellcheck source=scripts/backup-age.sh
source scripts/backup-age.sh

BACKUP_HOST_DIR="${LENA_BACKUP_DIR:-${BACKUP_HOST_DIR:-$PWD/backups}}"
KEY_FILE="${LENA_BACKUP_PUBLIC_KEY_FILE:-${AGE_PUBLIC_KEY_FILE:-}}"

if [ -z "$KEY_FILE" ]; then
  echo "backup: LENA_BACKUP_PUBLIC_KEY_FILE is required" >&2
  exit 1
fi
[ -f "$KEY_FILE" ] || { echo "backup: public key file not found: $KEY_FILE" >&2; exit 1; }
mkdir -p "$BACKUP_HOST_DIR"

PUBKEY="$(tr -d '[:space:]' < "$KEY_FILE")"
case "$PUBKEY" in
  age1*) ;;
  *) echo "backup: key file does not look like an age public key" >&2; exit 1 ;;
esac

if [ -n "${LENA_DB_CONTAINER:-}" ]; then
  CID="$LENA_DB_CONTAINER"
else
  PROJECT="${LENA_COMPOSE_PROJECT:-${COMPOSE_PROJECT_NAME:-$(basename "$PWD")}}"
  PROJECT="$(printf '%s' "$PROJECT" | tr '[:upper:]' '[:lower:]')"
  mapfile -t MATCHES < <(docker ps \
    --filter "label=com.docker.compose.project=$PROJECT" \
    --filter "label=com.docker.compose.service=db" \
    --format '{{.ID}}')
  if [ "${#MATCHES[@]}" -ne 1 ]; then
    echo "backup: expected exactly one running compose db container for project '$PROJECT', found ${#MATCHES[@]}" >&2
    echo "backup: set LENA_COMPOSE_PROJECT or LENA_DB_CONTAINER explicitly" >&2
    exit 1
  fi
  CID="${MATCHES[0]}"
fi

if ! docker inspect "$CID" >/dev/null 2>&1; then
  echo "backup: db container not found: $CID" >&2
  exit 1
fi
if ! docker exec "$CID" sh -c 'pg_isready -U "$POSTGRES_USER" -d "$POSTGRES_DB" >/dev/null'; then
  echo "backup: db container is not ready: $CID" >&2
  exit 1
fi

STAMP="$(date -u +%Y%m%d-%H%M%S)"
NAME="lena2-$STAMP.dump.age"
OUTFILE="$BACKUP_HOST_DIR/$NAME"
TMPFILE="$BACKUP_HOST_DIR/.$NAME.tmp"
rm -f "$TMPFILE"
trap 'rm -f "$TMPFILE"' EXIT

ensure_backup_age_volume

echo "backup: dumping postgres through $CID and encrypting to $NAME"
# pg_dump writes the custom-format archive to stdout. The age container
# reads that stream from stdin. It has no network, so plaintext cannot leave
# the host through the encryption process itself.
docker exec "$CID" sh -c 'export PGPASSWORD="$POSTGRES_PASSWORD"; exec pg_dump -h 127.0.0.1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" --format=custom --compress=6 --no-owner' \
  | docker run --rm -i \
      --network none \
      --read-only \
      --cap-drop ALL \
      --security-opt no-new-privileges \
      -v "$AGE_VOLUME:/opt/age:ro" \
      "$AGE_ALPINE_IMAGE" \
      /opt/age/age -r "$PUBKEY" \
  > "$TMPFILE"

[ -s "$TMPFILE" ] || { echo "backup: encrypted artifact is empty" >&2; exit 1; }
if [ "$(head -c 18 "$TMPFILE")" != "age-encryption.org" ]; then
  echo "backup: artifact does not have an age ciphertext header" >&2
  exit 1
fi

chmod 600 "$TMPFILE"
mv "$TMPFILE" "$OUTFILE"
trap - EXIT

SIZE="$(wc -c < "$OUTFILE" | tr -d ' ')"
SHA="$(sha256sum "$OUTFILE" | awk '{print $1}')"
echo "backup: wrote $OUTFILE ($SIZE bytes)"
echo "backup: sha256 $SHA"
echo "backup: plaintext was not written to disk; the age private key was not used"
