#!/usr/bin/env bash
# measure-production-resources.sh — sample live Docker CPU/memory usage for
# the LENA production project. Intended use on the VPS:
#   ./scripts/measure-production-resources.sh 300 5 | tee rehearsal-resources.txt
# The script is read-only and prints raw per-container samples plus peaks.
set -euo pipefail

PROJECT="${LENA_COMPOSE_PROJECT:-lena2}"
DURATION="${1:-60}"
INTERVAL="${2:-5}"

case "$DURATION$INTERVAL" in
  ''|*[!0-9]*)
    echo "usage: $0 [duration-seconds] [interval-seconds]" >&2
    exit 2
    ;;
esac
if [ "$DURATION" -lt 1 ] || [ "$INTERVAL" -lt 1 ]; then
  echo "duration and interval must be positive integers" >&2
  exit 2
fi

if docker info >/dev/null 2>&1; then
  DOCKER=(docker)
elif sudo docker info >/dev/null 2>&1; then
  DOCKER=(sudo docker)
else
  echo 'docker is not available to this user (even with sudo)' >&2
  exit 1
fi

mapfile -t CONTAINERS < <(
  "${DOCKER[@]}" ps \
    --filter "label=com.docker.compose.project=$PROJECT" \
    --format '{{.Names}}' 2>/dev/null | sort
)

if [ "${#CONTAINERS[@]}" -eq 0 ]; then
  echo "no running containers found for compose project $PROJECT" >&2
  exit 1
fi

cpus_from_nano() {
  awk -v n="$1" 'BEGIN { if (n ~ /^[0-9]+$/) printf "%.2f", n / 1000000000; else print "unknown" }'
}

throttle_snapshot() { # container-name -> nr_throttled:time:unit, or unknown
  local name=$1 id path
  id=$("${DOCKER[@]}" inspect "$name" --format '{{.Id}}' 2>/dev/null || true)
  [ -n "$id" ] || { echo unknown; return 0; }
  for path in \
    "/sys/fs/cgroup/system.slice/docker-$id.scope/cpu.stat" \
    "/sys/fs/cgroup/docker/$id/cpu.stat" \
    "/sys/fs/cgroup/cpu/docker/$id/cpu.stat" \
    "/sys/fs/cgroup/cpu,cpuacct/docker/$id/cpu.stat"; do
    if [ -r "$path" ]; then
      awk '
        /^nr_throttled/ { nr=$2 }
        /^throttled_usec/ { usec=$2 }
        /^throttled_time/ { nsec=$2 }
        END {
          if (usec != "") print nr ":" usec ":usec";
          else if (nsec != "") print nr ":" nsec ":nsec";
          else print "unknown"
        }
      ' "$path"
      return 0
    fi
  done
  echo unknown
}

echo "== lena2 production resource measurement =="
echo "project=$PROJECT duration=${DURATION}s interval=${INTERVAL}s"
echo "containers=${CONTAINERS[*]}"
echo

echo "== configured runtime limits =="
for c in "${CONTAINERS[@]}"; do
  mem_bytes=$("${DOCKER[@]}" inspect "$c" --format '{{.HostConfig.Memory}}' 2>/dev/null || echo 0)
  nano_cpus=$("${DOCKER[@]}" inspect "$c" --format '{{.HostConfig.NanoCPUs}}' 2>/dev/null || echo 0)
  pids=$("${DOCKER[@]}" inspect "$c" --format '{{.HostConfig.PidsLimit}}' 2>/dev/null || echo 0)
  mem_mib=$(awk -v b="$mem_bytes" 'BEGIN { printf "%.1f", b / 1048576 }')
  cpu_limit=$(cpus_from_nano "$nano_cpus")
  printf 'LIMIT %-24s memory=%8sMiB cpu=%5s pids=%s\n' "$c" "$mem_mib" "$cpu_limit" "$pids"
done
echo

declare -A THROTTLE_START=()
for c in "${CONTAINERS[@]}"; do
  THROTTLE_START[$c]=$(throttle_snapshot "$c")
done

peak_total_mem=0
peak_total_cpu=0
end=$((SECONDS + DURATION))
sample=0

while [ "$SECONDS" -lt "$end" ]; do
  sample=$((sample + 1))
  raw=$("${DOCKER[@]}" stats --no-stream \
    --format '{{.Name}}|{{.CPUPerc}}|{{.MemUsage}}|{{.MemPerc}}|{{.PIDs}}' \
    "${CONTAINERS[@]}" 2>/dev/null || true)

  parsed=$(printf '%s\n' "$raw" | awk -F'|' '
    function mib(s, value, unit) {
      value=s; unit=s
      sub(/[A-Za-z]+$/, "", value)
      sub(/^[0-9.]+/, "", unit)
      if (unit == "GiB") return value * 1024
      if (unit == "MiB") return value
      if (unit == "KiB" || unit == "kiB" || unit == "kB") return value / 1024
      if (unit == "B") return value / 1048576
      return value
    }
    NF >= 5 {
      cpu=$2; gsub(/%/, "", cpu)
      split($3, memparts, " / ")
      mem=mib(memparts[1])
      total_cpu += cpu
      total_mem += mem
      total_pids += $5
      printf "%-24s cpu=%6.2f%% mem=%8.1fMiB limit=%-10s pids=%s\n", $1, cpu, mem, memparts[2], $5
    }
    END { printf "TOTAL cpu=%.2f mem_mib=%.1f pids=%d\n", total_cpu, total_mem, total_pids }
  ')

  echo "== sample $sample ($(date -u +%Y-%m-%dT%H:%M:%SZ)) =="
  printf '%s\n' "$parsed"
  echo

  total_line=$(printf '%s\n' "$parsed" | grep '^TOTAL ' || true)
  total_cpu=$(printf '%s\n' "$total_line" | sed -n 's/^TOTAL cpu=\([^ ]*\).*/\1/p')
  total_mem=$(printf '%s\n' "$total_line" | sed -n 's/^TOTAL cpu=[^ ]* mem_mib=\([^ ]*\).*/\1/p')
  if [ -n "$total_cpu" ] && awk -v a="$total_cpu" -v b="$peak_total_cpu" 'BEGIN { exit !(a > b) }'; then
    peak_total_cpu=$total_cpu
  fi
  if [ -n "$total_mem" ] && awk -v a="$total_mem" -v b="$peak_total_mem" 'BEGIN { exit !(a > b) }'; then
    peak_total_mem=$total_mem
  fi

  if [ "$SECONDS" -lt "$end" ]; then
    sleep "$INTERVAL"
  fi
done

echo "== resource summary =="
printf 'samples=%d interval=%ss\n' "$sample" "$INTERVAL"
printf 'peak_total_cpu_percent=%.2f\n' "$peak_total_cpu"
printf 'peak_total_memory_mib=%.1f\n' "$peak_total_mem"
awk -v peak="$peak_total_mem" 'BEGIN {
  target=2048
  printf "project_memory_target_mib=%d\n", target
  printf "project_memory_headroom_mib=%.1f\n", target - peak
}'
if [ -r /proc/meminfo ]; then
  awk '
    /^MemTotal:/ { total=$2 / 1024 }
    /^MemAvailable:/ { avail=$2 / 1024 }
    END {
      printf "host_memtotal_mib=%.1f\n", total
      printf "host_memavailable_mib=%.1f\n", avail
    }
  ' /proc/meminfo
fi
echo

echo "== cpu throttling counters (cgroup best-effort) =="
for c in "${CONTAINERS[@]}"; do
  end_snapshot=$(throttle_snapshot "$c")
  start_snapshot=${THROTTLE_START[$c]:-unknown}
  if [[ "$start_snapshot" =~ ^[0-9]+:[0-9]+:(usec|nsec)$ ]] && [[ "$end_snapshot" =~ ^[0-9]+:[0-9]+:(usec|nsec)$ ]]; then
    IFS=: read -r start_nr start_time start_unit <<< "$start_snapshot"
    IFS=: read -r end_nr end_time end_unit <<< "$end_snapshot"
    if [ "$start_unit" = "$end_unit" ]; then
      printf '%-24s throttled_periods_delta=%s throttled_time_delta=%s%s\n' \
        "$c" "$((end_nr - start_nr))" "$((end_time - start_time))" "$end_unit"
    else
      printf '%-24s throttling counter unit changed (%s -> %s)\n' "$c" "$start_snapshot" "$end_snapshot"
    fi
  else
    printf '%-24s throttling counters unavailable (start=%s end=%s)\n' "$c" "$start_snapshot" "$end_snapshot"
  fi
done
