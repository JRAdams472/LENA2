# shellcheck shell=bash
# backup-age.sh — shared provisioning for the age binary used by backup and
# restore. This file is meant to be sourced, not executed directly.
#
# Alpine's age package is installed once into a small Docker volume without
# any database plaintext, ciphertext, or key material mounted. Backup and
# restore then execute that binary in networkless containers. Keeping package
# installation separate from data processing prevents a compromised or broken
# package-install step from seeing database contents or the private key.

AGE_ALPINE_IMAGE="alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf"
AGE_PACKAGE="age=1.3.2-r1"
AGE_VOLUME="${LENA_BACKUP_AGE_VOLUME:-lena2-backup-age-1-3-2-r1}"

ensure_backup_age_volume() {
  if docker run --rm \
    --network none \
    -v "$AGE_VOLUME:/opt/age:ro" \
    "$AGE_ALPINE_IMAGE" \
    sh -c 'test -x /opt/age/age && test -x /opt/age/age-keygen' >/dev/null 2>&1; then
    return 0
  fi

  docker volume create "$AGE_VOLUME" >/dev/null
  echo "backup: provisioning age $AGE_PACKAGE into Docker volume $AGE_VOLUME" >&2
  docker run --rm \
    -e AGE_PACKAGE="$AGE_PACKAGE" \
    -v "$AGE_VOLUME:/opt/age" \
    "$AGE_ALPINE_IMAGE" \
    sh -c '
      set -eu
      apk add --no-cache "$AGE_PACKAGE" >&2
      for bin in age age-keygen; do
        tmp="$(mktemp "/opt/age/.$bin.XXXXXX")"
        cp "/usr/bin/$bin" "$tmp"
        chmod 0755 "$tmp"
        mv "$tmp" "/opt/age/$bin"
      done
    '

  docker run --rm \
    --network none \
    -v "$AGE_VOLUME:/opt/age:ro" \
    "$AGE_ALPINE_IMAGE" \
    sh -c 'test -x /opt/age/age && test -x /opt/age/age-keygen' >/dev/null
}
