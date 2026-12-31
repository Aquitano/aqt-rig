# Launch film

A 61 second animated film about aqt-rig. A round cat introduces three computers, and the corner of the room round the desktop turns until it is right. Then everything is drawn: a change leaves the laptop in a capsule and arrives on the desktop, and the server joins with one command.

[NOTES.md](NOTES.md) says what is decided, what is open and what comes next.

| File | What it makes |
| --- | --- |
| `look/cut2.py` | the timing of every shot and spoken line (`tube`) |
| `look/blob.py` | the cat and the three scenes in the room, in Blender with Cycles |
| `look/grade.py` | light, glow and grain on the Blender pictures |
| `look/board7.py` | everything else, in Python with Skia |
| `look/boardsound7.py` | the sound, all of it synthesised |
| `look/say2.py` | the draft voices, made with Kokoro |

## Set up

You need Blender 5.3, ffmpeg and Python 3.12, all on the path. The commands are for bash.

```sh
python -m venv .venv && . .venv/bin/activate
pip install -r requirements.txt
```

The takes the film uses are in `voice/`. To record new draft lines, get the Kokoro model first:

```sh
curl -LO https://github.com/thewh1teagle/kokoro-onnx/releases/download/model-files-v1.0/kokoro-v1.0.onnx
curl -LO https://github.com/thewh1teagle/kokoro-onnx/releases/download/model-files-v1.0/voices-v1.0.bin
python look/say2.py kokoro-v1.0.onnx voices-v1.0.bin d_too     # the names of the lines to record
```

## Build

Run these in this folder.

```sh
bash look/blob-all.sh        # the Blender scenes, 756 pictures at about 1.3 s each on a GTX 1050 Ti
bash look/make8.sh draft     # drawing and sound, about a minute, writes look/draft.mp4
python look/stray.py look/draft.mp4   # finds single frames that do not belong
```

The two flashes it reports at 0.87 and 0.97 s are the first lamp flickering on.

A few pictures instead of the whole film:

```sh
AT="3 31.3 25" blender -b -P look/blob.py -- render/test 640 10 0 0 2 && python look/grade.py render/test render/test-p
python look/board7.py tube render/test.png 30 36.9 41.0 45.5
```

`blob.py` has its own clock: 0 to 12.7 is the opening, 30 to 35.7 the desktop's corner turning, 20 to 27.5 the end. `board7.py` uses the film's clock from `cut2.py`. The finished film starts at `BEGIN`, 0.8 s into that clock.
