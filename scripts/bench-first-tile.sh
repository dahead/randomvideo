#!/usr/bin/env bash
# Measure first_tile (start -> first thumbnail sent to the terminal) via
# the replay harness, on a cold and on a warm thumbnail cache.
#
# Usage: scripts/bench-first-tile.sh [dir] [runs]
#   dir   directory to open; default: a generated set of 120 short videos
#   runs  measurements per cache state (default 5); the median is printed
#
# Each run uses its own HOME and XDG dirs, so the user's config and cache
# are never touched.
# Replay writes the terminal stream to /dev/null: terminal decode and
# paint time is not part of the number.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

DIR="${1:-}"
RUNS="${2:-5}"

if [[ -z "$DIR" ]]; then
    DIR="$WORK/videos"
    mkdir -p "$DIR"
    ffmpeg -loglevel error -y -f lavfi -i testsrc=s=640x360:d=5 \
        -pix_fmt yuv420p "$DIR/base.mp4"
    for i in $(seq 0 119); do cp "$DIR/base.mp4" "$DIR/v$i.mp4"; done
    rm "$DIR/base.mp4"
fi

(cd "$REPO_ROOT" && go build -o "$WORK/rv" .)
printf 'wait 4s\nquit\n' > "$WORK/script.txt"

# first_tile_ms <home> <log>: one replay run, prints first_tile in ms.
first_tile_ms() {
    HOME="$1" XDG_CONFIG_HOME="$1/.config" XDG_CACHE_HOME="$1/.cache" RV_LOG="$2" "$WORK/rv" --replay --script "$WORK/script.txt" \
        --timeout 60s "$DIR" >/dev/null 2>&1 || true
    grep -o '"event":"first_tile"[^}]*' "$2" | grep -o '"ms":[0-9]*' | cut -d: -f2
}

median() { sort -n | awk '{a[NR]=$1} END {print (NR%2 ? a[(NR+1)/2] : int((a[NR/2]+a[NR/2+1])/2))}'; }

cold=() warm=()
for r in $(seq 1 "$RUNS"); do
    home="$WORK/home$r"
    mkdir -p "$home"
    cold+=("$(first_tile_ms "$home" "$WORK/cold$r.log")")
    warm+=("$(first_tile_ms "$home" "$WORK/warm$r.log")")
done

echo "dir:  $DIR ($(find "$DIR" -type f | wc -l) files)"
echo "runs: $RUNS"
echo "cold: ${cold[*]} ms -> median $(printf '%s\n' "${cold[@]}" | median) ms"
echo "warm: ${warm[*]} ms -> median $(printf '%s\n' "${warm[@]}" | median) ms"
