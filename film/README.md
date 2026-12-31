# Launch film

A 59-second animated film about aqt-rig. A round cat introduces three computers, and the corner of the room round the desktop turns until it is right. Then everything is drawn: a change leaves the laptop in a capsule and arrives on the desktop, and the server joins with one command.

[NOTES.md](NOTES.md) has the running order and recording notes.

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

Run either command from this folder. Each builds the room shots, graphics and sound.

```sh
bash look/make8.sh draft     # look/draft.mp4, 1280×720 at 30 fps
bash look/make8.sh master    # look/master.mp4, 1920×1080 at 30 fps
```

The draft uses 640×360 room shots at 10 samples per pixel. The master draws the graphics at 1080p and scales up 1280×720 room shots with up to 48 samples per pixel. For native 1080p throughout, run `WID=1920 bash look/make8.sh master`.

Blender renders only the 611 frames the cut uses. Run the same command to resume an interrupted render. Edits to the room, timing, grade or lip sync start a fresh cache under `render/`. Edits to the graphics or sound reuse the room. To build just the room for the master, run `WID=1280 SPP=48 bash look/blob-all.sh`. Set `PROCS=2` to run two Blender processes on a GPU with room for both.

Check for stray frames after a build. The first lamp flickers on at 0.87 and 0.97 seconds.

```sh
python look/stray.py look/master.mp4
```

A few pictures instead of the whole film:

```sh
AT="3 31.3 25" blender -b -P look/blob.py -- render/test 640 10 0 0 2 && python look/grade.py render/test render/test-p
python look/board7.py tube render/test.png 30 36.9 39.5 45.5
```

`blob.py` has its own clock: 0.8 to 10.95 is the opening, 30 to 34.1 the desktop's corner turning, 20 to 26.1 the end. `board7.py` uses the film's clock from `cut2.py`. The finished film starts at `BEGIN`, 0.8 s into that clock.
