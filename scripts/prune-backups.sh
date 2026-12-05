#!/usr/bin/env bash
# prune-backups.sh — retention for LENA encrypted backup artifacts.
#
# Policy, using UTC dates embedded in lena2-YYYYMMDD-HHMMSS.dump.age:
#   - keep the newest artifact for each of the 7 most recent dates present
#   - additionally keep the newest artifact for each of the 12 most recent
#     months present
#   - delete everything else
#
# Safety properties:
#   - deletion is scoped to lena2-*.dump.age inside the explicit backup dir
#   - unparsable filenames are kept and reported, never deleted
#   - DRY_RUN=1 prints decisions without deleting
#
# Usage:
#   LENA_BACKUP_DIR=/opt/lena2/backups bash scripts/prune-backups.sh
set -euo pipefail

BACKUP_HOST_DIR="${LENA_BACKUP_DIR:-${BACKUP_HOST_DIR:-}}"
DRY_RUN="${DRY_RUN:-0}"
KEEP_DAILY=7
KEEP_MONTHLY=12

if [ -z "$BACKUP_HOST_DIR" ]; then
  echo "prune: LENA_BACKUP_DIR is required" >&2
  exit 1
fi
[ -d "$BACKUP_HOST_DIR" ] || { echo "prune: backup directory not found: $BACKUP_HOST_DIR" >&2; exit 1; }
cd "$BACKUP_HOST_DIR"

# Newest-first list. Names carry zero-padded UTC timestamps, so lexical
# descending order is chronological even if an off-site copy changes mtimes.
shopt -s nullglob
ALL=(lena2-*.dump.age)
if [ "${#ALL[@]}" -eq 0 ]; then
  echo "prune: no artifacts in $BACKUP_HOST_DIR — nothing to do"
  exit 0
fi
mapfile -t ALL < <(printf '%s\n' "${ALL[@]}" | sort -r)

declare -A KEEP=()
declare -A SEEN_DAY=()
declare -A SEEN_MONTH=()
kept_daily=0
kept_monthly=0

for f in "${ALL[@]}"; do
  if [[ ! "$f" =~ ^lena2-([0-9]{8})-([0-9]{6})\.dump\.age$ ]]; then
    KEEP["$f"]=1
    echo "prune: KEEP   $f (unparsable name — never deleted automatically)"
    continue
  fi

  datepart="${BASH_REMATCH[1]}"
  daykey="$datepart"
  monthkey="${datepart:0:6}"
  keep=0
  reasons=()

  if [ -z "${SEEN_DAY[$daykey]:-}" ]; then
    SEEN_DAY["$daykey"]=1
    if [ "$kept_daily" -lt "$KEEP_DAILY" ]; then
      keep=1
      kept_daily=$((kept_daily+1))
      reasons+=("daily tier $kept_daily/$KEEP_DAILY")
    fi
  fi

  if [ -z "${SEEN_MONTH[$monthkey]:-}" ]; then
    SEEN_MONTH["$monthkey"]=1
    if [ "$kept_monthly" -lt "$KEEP_MONTHLY" ]; then
      keep=1
      kept_monthly=$((kept_monthly+1))
      reasons+=("monthly tier $kept_monthly/$KEEP_MONTHLY")
    fi
  fi

  if [ "$keep" -eq 1 ]; then
    KEEP["$f"]=1
    echo "prune: KEEP   $f (${reasons[*]})"
  fi
done

deleted=0
for f in "${ALL[@]}"; do
  if [ -z "${KEEP[$f]:-}" ]; then
    if [ "$DRY_RUN" = "1" ]; then
      echo "prune: DELETE $f (dry run — not deleted)"
    else
      rm -- "$f"
      echo "prune: DELETE $f"
    fi
    deleted=$((deleted+1))
  fi
done

echo "prune: kept ${#KEEP[@]}, deleted $deleted of ${#ALL[@]} artifacts"
