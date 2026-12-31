# Where the film stands

Draft quality: 640 pixel Blender pictures, 1280×720 output, 30 fps, placeholder voices. The owner likes this version and records the real voice at the end.

## The story

| Film time | What happens | Spoken |
| --- | --- | --- |
| 0:00 | One shot past three computers. The laptop says "welcome back.", the desktop "who is this?", and at the server the lights go out. | My laptop knows me. / My desktop… kind of. / My server has never met me. |
| 0:10 | The name slams down over water. | So I made… aqt-rig. |
| 0:13 | The desktop's corner of the room turns like a secret door and locks as the right one. | Now my desktop knows me, too. |
| 0:19 | A wrong file name bounces off, gets a red line, and is corrected. The file goes to both computers. | That file doesn't exist. |
| 0:25 | Claude answers a yes or no question with a wall of text. A card with two rules fixes that. | I gave Claude two rules. / Yes, Your Majesty. |
| 0:33 | A copy of the card shoots through the tubes to the desktop, whose Claude now answers the same way. | I only changed my laptop. / Yes, Your Majesty. |
| 0:38 | One click on the laptop turns the desktop dark as well. Skills, shortcuts and colors follow. | aqt-rig does the rest. By itself. |
| 0:43 | One command on the server. The tube builds itself, everything drops in, and all three say "in sync". | And my server? / One command. |
| 0:51 | The server's corner turns, too. | Nice to meet you, Your Majesty. / Carry on. |

## Decided

- The selling point is that a change on one computer reaches all the others by itself: skills, settings, linked files. Show it happening. Setting up a new machine comes second.
- A short scene with the character opens the film, then graphics carry it.
- The cat is one soft shape in one colour with a small face, clearly a cat. Not more patterns or details.
- The humour is dry, and the voice stays deadpan.
- Keep the typo, the wall of text, the tubes, the turning corners, and the server joining at the end.
- Both agents are Claude Code. An earlier cut used Codex on the desktop, and people took the story to be about two agents sharing rules.
- Not in the film: a slogan such as "keeps all your computers the same", undo, `why` and `apply`, open source, Rust, whispering cats.
- Render small and cheap until the story is settled.

## Open

The mug. The cat pushes a mug off a table at the laptop (0:03), again at the desktop (0:17), and a third time after the picture has gone black (0:58). The laptop comments "every time.", and after the turn the desktop says it as well: it now knows the cat just as well. The owner finds this odd, so ask before building on it. The recommendation is to take it out.

To take it out:

- In `blob.py`, `push()` moves the mug and `MUG`, `MUG2` and `MUG3` in `cut2.py` say when. Remove the calls and the "every time." texts. The rug and table can stay.
- In `boardsound7.py`, remove the three `mug(...)` calls and the two bells after "every time.".
- Close the gaps: about 1.6 s before `W1`, 2 s before `TYPO`, and 1.5 s before `z`.

## Next

1. The dark mode joke, which the owner wants. After the desktop follows the first click, the cat switches dark mode off and on again a few times to annoy it, and the desktop has to follow every time. It belongs between `DARK2` and `STREAM` in `board7.py`, and it also shows the syncing again.
2. Tighten the timing.
3. Full quality: `WID=1280 SPP=48 bash look/blob-all.sh` as a start. `board7.py` draws at `W2`×`H2`. Its blur sizes and the water are in pixels, so they need scaling with it.
4. The owner's voice. Takes go into `voice/` under the names in `cut2.py`. The mouth and the sound follow them.

## Checks that found real problems

- Look at a contact sheet of the whole film after every build. One draft had pictures of an old cat in it, left over from a stopped render. Render into an empty folder.
- Give someone who knows nothing about aqt-rig only stills and the spoken lines, and let them explain what it does. This version scored 8 of 10 for clarity and 7 for humour. Still unclear to them: what starts a sync, and what `rig.ts` is.
