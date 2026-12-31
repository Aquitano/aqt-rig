# blob-all.sh spp: the opening and the end, two processes side by side
mkdir -p render/s-blob2; for p in 0 1; do (for r in "0 11.75" "20 25.95"; do set -- $r; PART=$p/2 blender -b --python-exit-code 1 -P look/blob.py -- render/s-blob2 640 ${SPP:-10} $1 $2 2 >> log-blob-$p.txt 2>&1 || grep -a -A9 Traceback log-blob-$p.txt; done) & done; wait
rm -rf render/s-blob2-p; python look/grade.py render/s-blob2 render/s-blob2-p 2>&1 | tail -1; ls render/s-blob2-p | wc -l
