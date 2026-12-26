#!/usr/bin/env bash
# Compares the embedded and --precompiled builds of one flow: wall time, peak
# RSS, binary size and output. Needs GNU time (Linux).
# Usage: scripts/bench-precompiled.sh flow.nflow ['{"json":"payload"}'] [runs]
set -euo pipefail

flow=${1:?usage: $0 flow.nflow [json-payload] [runs]}
payload=${2:-'{}'}
runs=${3:-30}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

nflow build "$flow" -o "$work/embedded"
nflow build "$flow" --precompiled -o "$work/precompiled"

for mode in embedded precompiled; do
	for ((i = 0; i < runs; i++)); do
		# %e has only 10 ms resolution, so time each run with date.
		start=$(date +%s%N)
		/usr/bin/time -o "$work/rss" -f '%M' "$work/$mode" --json "$payload" >"$work/$mode.out"
		end=$(date +%s%N)
		echo "$(((end - start) / 1000)) $(cat "$work/rss")" >>"$work/$mode.time"
	done
	awk -v mode="$mode" -v size="$(stat -c %s "$work/$mode")" \
		'{ micros += $1; if ($2 > peak) peak = $2 }
		 END { printf "%-12s mean %.1f ms  peak RSS %d KiB  binary %d bytes\n", mode, micros / NR / 1000, peak, size }' \
		"$work/$mode.time"
done

if ! diff "$work/embedded.out" "$work/precompiled.out"; then
	echo "outputs differ: the timings are not comparable" >&2
	exit 1
fi
