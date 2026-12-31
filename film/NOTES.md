# Where the film stands

The 59-second cut has a 1080p master with placeholder voices. The owner records the voice at the end.

## The story

| Film time | What happens | Spoken |
| --- | --- | --- |
| 0:00 | One shot past three computers. The laptop says "welcome back.", the desktop "who is this?", and at the server the lights go out. | My laptop knows me. / My desktop… kind of. / My server has never met me. |
| 0:10 | The name slams down over water. | So I made… aqt-rig. |
| 0:12 | The desktop's corner of the room turns like a secret door and locks as the right one. | Now my desktop knows me, too. |
| 0:16 | A wrong file name bounces off, gets a red line, and is corrected. The file goes to both computers. | That file doesn't exist. |
| 0:22 | Claude answers a yes or no question with a wall of text. A card with two rules fixes that. | I gave Claude two rules. / Yes, Your Majesty. |
| 0:30 | A copy of the card shoots through the tubes to the desktop, whose Claude now answers the same way. | I only changed my laptop. / Yes, Your Majesty. |
| 0:35 | The laptop switches to dark mode. The desktop follows, even when the cat keeps switching back and forth. The clock shows an hour per trip. Skills, shortcuts and colors follow. | aqt-rig does the rest. By itself. |
| 0:42 | One command on the server. The tube builds itself, everything drops in, and all three say "in sync". | And my server? / One command. |
| 0:50 | The server's corner turns, too. | Nice to meet you, Your Majesty. / Carry on. |

## Decided

- The selling point is that a change on one computer reaches all the others by itself: skills, settings, linked files. Show it happening. Setting up a new machine comes second.
- A short scene with the character opens the film, then graphics carry it.
- The cat is one soft shape in one colour with a small face, clearly a cat. Not more patterns or details.
- The humour is dry, and the voice stays deadpan.
- Keep the typo, the wall of text, the tubes, the turning corners, and the server joining at the end.
- Both agents are Claude Code. An earlier cut used Codex on the desktop, and people took the story to be about two agents sharing rules.
- Not in the film: a slogan such as "keeps all your computers the same", undo, `why` and `apply`, open source, Rust, whispering cats.
- The little plant arrives with the table. The cat leaves it alone.

## Recording

Replace the takes in `voice/` with mono, 16-bit PCM WAV files. The `say` entries in the `tube` cut in `look/cut2.py` give their names and start times. The film starts 0.8 seconds into that clock. Check the terminal output for overlapping lines. Adjust the timing if necessary and rebuild. The cat's mouth follows the six lines it speaks on camera.

## Checks that found real problems

- Look at a contact sheet of the whole film after every build. One draft had pictures of an old cat in it, left over from a stopped render. Render into an empty folder.
- Give someone who knows nothing about aqt-rig only stills and the spoken lines, and let them explain what it does. An earlier cut left two questions open. What starts a sync? What is `rig.ts`?
