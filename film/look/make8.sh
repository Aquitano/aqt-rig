# make8.sh name: picture and sound of the tube film
python look/boardsound7.py tube > log-snd.txt 2>&1 & python look/board7.py tube render/$1-silent.mp4 30 2>&1 | grep -v ontconfig; wait; tail -2 log-snd.txt; ffmpeg -v error -y -i render/$1-silent.mp4 -ss 0.8 -i out/film-tube.wav -af afade=t=in:d=0.15 -c:v copy -c:a aac -b:a 192k -shortest look/$1.mp4; ls -la look/$1.mp4
