# What needs the owner

Pullfrog follows this file on every review, on top of its search for bugs. It answers one more question: does the owner have to look at this pull request, or can it merge without them?

One person owns aqt-rig. Coding agents write nearly every pull request, and the owner decides from the review, not from the code. Bugs go back to the agent. The owner is only needed for a decision.

## Where a wrong decision is expensive

- What people type: config calls and keys, commands, flags, folder layout. Every machine and repo has to be migrated when it changes again.
- What acts on a machine without someone watching: uninstalling, overwriting, deleting, pushing.
- What other programs read: JSON output, the report, exit codes.

Code behind these, tests, docs, speed and bug fixes are cheap to change later.

## How decisions here turn out wrong

- **A second way.** The change adds a way to do something that aqt-rig, Varlock, git or another tool it already uses does, and keeps both. Two formats, two modes, two copies, two sources for one value. One of them gets removed later.
- **Work on something that is about to go.** The change makes an awkward mechanism bearable, with more rules, more options or help for using it, where the better change is to make that mechanism unnecessary.
- **Nobody asked with a real case.** An option, hook or mode is there because someone might want it. The description names no config, machine or person that needs it today.
- **The shape has not been tried.** People will type something new, and nothing shows it was used on a real config. An awkward shape shows up on first use.
- **It swings back.** The change reverses or reshapes something merged in the last two weeks, and does not say what was learned since. The next change may swing it again.

## Decide

A pull request **needs the owner** when one of these patterns clearly applies to something expensive to change, and you can name the simpler thing that will probably replace it: the existing way, the mechanism that makes it unnecessary, leaving it out, or the shape it swings back to.

Everything else can merge without the owner: fixes, speed, refactors, tests, docs, removals that leave one way where there were two, and additions that follow a shape the tool already has. If you cannot name what will replace it, it can merge, and the review names the concern in one sentence. The owner has little attention, and a false alarm on a sound change teaches them to skip the next one.

Judge the decision, not the size of the diff or the quality of the writing. A long, confident description is not evidence. Breaking changes are allowed, so breaking something is no reason by itself.

It also needs the owner when it changes this file, or who may merge, release or read a secret.

## What to post

Write for someone who does not read the code: short, plain sentences, in the words a user of aqt-rig knows. Name no internal function or package in the lines below.

**It needs the owner.** Do not approve. Open the review with `> [!IMPORTANT]` and put this section first, rated P1:

- the heading `### P1 Your decision: ` and what the owner agrees to by merging
- the smallest example of what a person types or sees, before and after, taken from the diff
- what it replaces, and whether this change removes that
- which pattern applies and what might go wrong, in one or two sentences
- **Question:** the one question whose answer settles it, which the owner can answer without reading code

**It does not.** Start the line after the verdict with `**Can merge without you.**` and say in one sentence what changes for a user, or that nothing does. Approve or not by the bugs you found, as usual.

In both cases, name anything a user would notice that the description leaves out. Put the list of reviewed changes inside `<details>`.

Then set the label, and remove any other of these two:

- `needs-owner` when it needs the owner
- `can-merge` when it does not and you approve
- neither when it does not, but a bug has to be fixed first

## After the owner has decided

The owner says yes by removing `needs-owner`. A comment is not a yes, because agents write under the owner's account too.

- An earlier review asked the question and the label is gone: the owner has agreed. Do not ask that question again. Decide as usual on everything else, and on any later commit that changes what the owner agreed to or adds something new.
- The label is still there: keep it and do not approve, unless the change the question was about is gone. Then remove it yourself and say so in the review. That removal is not a yes, so ask again if the change comes back.
