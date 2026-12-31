#!/usr/bin/env bash
# Render the room shots for the current cut. Each worker keeps its scene loaded.
set -euo pipefail
workers=${PROCS:-1}
[[ "$workers" =~ ^[1-9][0-9]*$ ]] || { echo "PROCS must be a positive integer" >&2; exit 1; }
plates=$(python look/cut2.py)
mkdir -p "$plates"
echo "Rendering $plates"
pids=()
for ((p=0; p<workers; p++)); do
    AT="" LINEUP="" KIND=round PART=$p/$workers blender -b --python-exit-code 1 -P look/blob.py -- \
        "$plates" "${WID:-640}" "${SPP:-10}" film 0 2 >"log-blob-$p.txt" 2>&1 &
    pids+=("$!")
done
failed=0
for p in "${!pids[@]}"; do
    wait "${pids[p]}" || { tail -30 "log-blob-$p.txt" >&2; failed=1; }
done
if ((failed)); then exit 1; fi
python look/grade.py "$plates" "$plates-p"
python look/cut2.py --check
