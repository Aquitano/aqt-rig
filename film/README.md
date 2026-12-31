# Launch film

A 55 second animated film about aqt-rig. A round cat introduces three computers, then everything is drawn: a change leaves the laptop in a capsule and arrives on the desktop, and the server joins with one command.

| File | What it makes |
| --- | --- |
| `look/cut2.py` | the timing of every shot and spoken line (`tube`) |
| `look/blob.py` | the opening and the ending, in Blender 5.3 with Cycles |
| `look/board7.py` | everything between them, in Python with Skia |
| `look/boardsound7.py` | the sound, all of it synthesised |
| `look/say2.py` | the draft voices, made with Kokoro |

Run these in this folder. The Python side needs numpy, scipy, opencv-python, OpenEXR, soundfile and skia-python, and ffmpeg has to be on the path.

```sh
bash look/blob-all.sh        # the two Blender shots, about 10 minutes on a small GPU
bash look/make8.sh draft     # drawing and sound, writes look/draft.mp4
python look/stray.py look/draft.mp4   # finds single frames that do not belong
```
