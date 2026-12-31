# blob-all.sh: every scene in the room. WID and SPP set width and samples, PROCS how many Blenders run side by side: two fit in 4 GB, three were slower
D=render/s-blob3; N=${PROCS:-2}; rm -rf $D $D-p; mkdir -p $D
for p in $(seq 0 $((N-1))); do (for r in "0.7 12.7" "30 35.7" "20 27.5"; do set -- $r; PART=$p/$N blender -b --python-exit-code 1 -P look/blob.py -- $D ${WID:-640} ${SPP:-10} $1 $2 2 >> log-blob-$p.txt 2>&1 || grep -a -A9 Traceback log-blob-$p.txt; done) & done; wait
python look/grade.py $D $D-p 2>&1 | tail -1; ls $D-p | wc -l
