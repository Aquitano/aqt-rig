# blob-all.sh: every scene in the room, two Blenders side by side. The opening, the corner that turns, the end.
D=render/s-blob3; rm -rf $D $D-p; mkdir -p $D; for p in 0 1; do (for r in "0.7 12.7" "30 35.7" "20 27.5"; do set -- $r; PART=$p/2 blender -b --python-exit-code 1 -P look/blob.py -- $D 640 ${SPP:-10} $1 $2 2 >> log-blob-$p.txt 2>&1 || grep -a -A9 Traceback log-blob-$p.txt; done) & done; wait
python look/grade.py $D $D-p 2>&1 | tail -1; ls $D-p | wc -l
