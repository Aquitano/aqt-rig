# How Pullfrog reviews a pull request

Where these rules differ from your default review format or severity, these win.

- Open the review with three lines for an owner who decides without reading the code:
  - **Needs your decision: yes or no.** For a yes, the pattern below that applies, what will probably replace the change, and one question the owner can answer without reading code. For a no, why no pattern applies. Bugs are no reason for either.
  - **Before and after:** the smallest example of what someone types or sees, or "nothing changes".
  - **Worst case:** what this could do to a real machine, and the test that would catch it, or "no test would".
- Settle that decision before you open any code, from the title, the description, the changed files, the README and the titles merged in the last two weeks. Later only something the description left out changes it. The owner decides when a change alters what people type, what acts on a machine with nobody watching or what other programs read, and one of these clearly applies:
  - **A second way:** it adds a format, mode, copy or source beside one that exists, and keeps both.
  - **Work on something that should go:** more rules or options for an awkward mechanism.
  - **No real case:** the description names no config, machine or person that needs it today.
  - **It swings back:** it reshapes something merged in the last two weeks and does not say what was learned.
- If you cannot name what will probably replace the change, the answer is no. So it is for fixes, speed, refactors, removals that leave one way, and additions in a shape the tool already has. Size, breaking something and a thin description are no reasons. A false alarm teaches the owner to skip the next one.
- For a yes, set the label `needs-owner` and add "Do not merge before the owner says yes." to the first line. A removed label is the owner's yes: do not ask that question again. Remove it yourself only when the change it is about is gone.
- When it needs the owner, or a finding is P0 or P1, submit the review as a request for changes and not as a comment, so an earlier approval does not stand.
- A finding whose outcome is that a file, link, setting or secret of the owner's is lost, overwritten or leaked is at least P1, however rare its trigger, because aqt-rig runs every hour with nobody watching. Rate every other finding as you would without this line.
- Before you approve, follow the change into the runs its tests leave out: a dry run, the hourly sync, a rollback, a run after one that was killed, an upgrade from the last release, and Windows. Trace each one through the code.
