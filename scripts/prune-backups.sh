#!/usr/bin/env bash
# prune-backups.sh — retention for LENA encrypted backup artifacts.
#
# Policy, using UTC dates embedded in lena2-YYYYMMDD-HHMMSS.dump.age:
#   - keep the newest artifact for each UTC date in the 7-day daily window
#     (today plus the preceding six dates)
#   - additionally keep the newest artifact taken on the first day of each
#     UTC month in the 12-month monthly window (this month plus the
#     preceding eleven months)
#   - delete everything else
#
# Safety properties:
#   - deletion is scoped to lena2-*.dump.age inside the explicit backup dir
#   - unparsable or future-dated filenames are kept and reported, never deleted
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

# Retention windows are calendar windows in UTC, not counts of whatever
# artifacts happen to exist. With the cron chain running once per day, the
# steady state is at most 7 daily plus 12 monthly artifacts. The numeric
# caps remain as defense in depth even though the inclusive calendar windows
# already have those sizes.
today=$(date -u +%Y%m%d)
current_month=$(date -u +%Y%m)
month_first_iso=$(date -u +%Y-%m-01)
daily_cutoff=$(date -u -d '6 days ago' +%Y%m%d)
monthly_cutoff=$(date -u -d "$month_first_iso -11 months" +%Y%m)
[[ "$daily_cutoff" =~ ^[0-9]{8}$ ]] || { echo "prune: could not calculate daily cutoff" >&2; exit 1; }
[[ "$monthly_cutoff" =~ ^[0-9]{6}$ ]] || { echo "prune: could not calculate monthly cutoff" >&2; exit 1; }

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
  day="${datepart:6:2}"
  daykey="$datepart"
  monthkey="${datepart:0:6}"

  if [[ "$datepart" -gt "$today" ]]; then
    KEEP["$f"]=1
    echo "prune: KEEP   $f (future-dated artifact — manual review required)"
    continue
  fi

  keep=0
  reasons=()

  if [[ "$datepart" -ge "$daily_cutoff" ]]; then
    if [ -z "${SEEN_DAY[$daykey]:-}" ]; then
      SEEN_DAY["$daykey"]=1
      if [ "$kept_daily" -lt "$KEEP_DAILY" ]; then
        keep=1
        kept_daily=$((kept_daily+1))
        reasons+=("daily tier $kept_daily/$KEEP_DAILY")
      fi
    fi
  fi

  if [ "$day" = "01" ] && [[ "$monthkey" -ge "$monthly_cutoff" && "$monthkey" -le "$current_month" ]]; then
    if [ -z "${SEEN_MONTH[$monthkey]:-}" ]; then
      SEEN_MONTH["$monthkey"]=1
      if [ "$kept_monthly" -lt "$KEEP_MONTHLY" ]; then
        keep=1
        kept_monthly=$((kept_monthly+1))
        reasons+=("monthly tier $kept_monthly/$KEEP_MONTHLY")
      fi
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
