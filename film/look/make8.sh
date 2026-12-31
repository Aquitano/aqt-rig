#!/usr/bin/env bash
set -euo pipefail
name=${1:-draft}
if [[ $name == master ]]; then
    export WIDTH=${WIDTH:-1920} WID=${WID:-1280} SPP=${SPP:-48}
fi

plates=$(python look/cut2.py)
if [[ ! -f "$plates-p/complete" ]]; then
    bash look/blob-all.sh
fi

begin=$(PYTHONPATH=look python -c 'from cut2 import plan; print(plan("tube")["ev"]["BEGIN"])')
python look/boardsound7.py tube &
sound=$!
python look/board7.py tube "render/$name-silent.mp4" 30
wait "$sound"
ffmpeg -v error -y -i "render/$name-silent.mp4" -ss "$begin" -i out/film-tube.wav \
    -af afade=t=in:d=0.15 -c:v copy -c:a aac -b:a 256k -movflags +faststart \
    "render/$name.mp4"
mv "render/$name.mp4" "look/$name.mp4"
echo "look/$name.mp4"
