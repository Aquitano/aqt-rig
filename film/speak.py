"""The narration. `python speak.py` writes draft takes to voice/. Record your own over the same file names."""
from pathlib import Path
LINES = [  # name, who, words
 ("moon", "me", "In 1969, we put two people on the moon."),
 ("today", "me", "Today, I'm attempting something far more controversial."),
 ("two", "me", "Two spaces."),
 ("lap", "me", "That's my laptop."),
 ("desktop", "me", "My desktop does four."),
 ("server", "me", "My server does eight."),
 ("tired", "me", "I was tired."),
 ("hundreds", "me", "And that's one setting. I have hundreds."),
 ("made", "me", "So I made aqt-rig."),
 ("once", "me", "I write down how I want my machines. Once, in one Git repo."),
 ("each", "me", "Then I run one command on each of them."),
 ("dots", "me", "It links my dotfiles,"),
 ("installs", "me", "installs my tools,"),
 ("skills", "me", "and sets up my coding agents. Skills and all."),
 ("ask", "me", "If I already have a file there, it asks first."),
 ("insync", "me", "After that, they keep themselves in sync."),
 ("improve", "me", "I improve a skill on one machine, and the others pick it up on their own."),
 ("forget", "me", "And if I forget who set something up like this, I can ask."),
 ("me", "me", "It was me."),
 ("houston", "houston", "Houston here. What about tabs?"),
]
if __name__ == "__main__":
    import sys, numpy as np, soundfile as sf
    from kokoro_onnx import Kokoro
    k = Kokoro(sys.argv[1], sys.argv[2]); d = Path(__file__).parent/"voice"; d.mkdir(exist_ok=True); n = 0
    for name, who, s in LINES:
        if len(sys.argv) > 3 and name not in sys.argv[3:]: continue
        s = s.replace("aqt-rig", "A Q T rig"); n += len(s.split())
        a, r = k.create(s, voice="am_michael" if who == "me" else "am_onyx", speed=1.10 if who == "me" else 1.05, lang="en-us")
        z = np.flatnonzero(abs(a) > .006); a = a[max(0, z[0]-400):z[-1]+1500]; sf.write(d/f"{name}.wav", a, r); print(f"{name:11s}{len(a)/r:5.2f}  {s}")
    print(n, "words")
