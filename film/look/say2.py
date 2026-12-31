"""Draft takes for the two short films. python look/say2.py model voices [names]"""
import sys, numpy as np, soundfile as sf; from pathlib import Path; from kokoro_onnx import Kokoro
C, D, P = ("am_michael", 1.08), ("am_onyx", 1.05), ("am_puck", 1.12)
L = dict(w_once=(C, "So I wrote down how I like things. Once."), w_typo=(C, "My editor catches my typos."), w_home=(C, "So they stay home."),
 m_teach=(C, "Then I taught my laptop some manners."), m_pass=(D, "Tests passed, Your Majesty."), m_hour=(C, "An hour later, my desktop had manners."), m_broke=(P, "Your Majesty. The build is broken."),
 w_never=(C, "I never touched it. And it's not even the same agent."), w_dark=(C, "Same with settings. I went dark on one, the other followed."), w_already=(C, "My server was already dark."), w_cmd=(C, "That one needs one command."), m_yours=(P, "Your Majesty."), m_carry=(C, "Carry on."),
 d_too=(C, "Now my desktop knows me, too."),
 m_meet=(("am_puck", 1.05), "Nice to meet you, Your Majesty."),
 b_name=(("am_michael", .92), "A Q T rig."), b_tag=(C, "It keeps all my computers the same."), c_only=(C, "I only changed my laptop."), c_rest=(C, "A Q T rig does the rest. By itself."), c_serv=(C, "And my server?"),
 b_lap=(C, "My laptop knows me."), b_desk=(C, "My desktop... kind of."), b_serv=(C, "My server has never met me."), b_made=(C, "So I made..."),
 z_made=(C, "So I made A Q T rig."), z_file=(C, "That file doesn't exist."), z_rules=(C, "I gave Claude two rules."), z_told=(C, "I only told Claude."), z_talk=(C, "They talk."), z_cmd=(C, "One command."),
 q_desk=(C, "An hour later, on my desktop..."),
 p_desk=(C, "My desktop..."), p_live=(C, "I live here."), p_wrote=(C, "So I wrote down my settings."), p_intro=(C, "A Q T rig tells the others."), q_ask=(C, "I asked my agents if the tests passed."), m_yes=(D, "Yes, Your Majesty."), q_hour=(C, "An hour later, Codex had manners, too."), m_yes2=(P, "Yes, Your Majesty."),
 o_lap=(C, "My laptop knows me."), o_desk=(C, "My desktop... kind of."), o_place=(C, "So I put how I like things in one place."), o_takes=(C, "And A Q T rig takes it everywhere."), o_dark=(C, "I switched one editor to dark mode."),
 n_told=(C, "So I told A Q T rig how I like things. Once."), n_files=(C, "My editor knows which files I have."), n_isnt=(C, "That isn't one of them."), n_teach=(C, "So I taught Claude some manners."), n_codex=(C, "An hour later, I asked Codex, on my desktop."), n_only=(C, "I'd only taught Claude."), n_set=(C, "My editor settings travel, too."),
 s_ask=(C, "I asked my coding agent if the tests passed."), s_yes=(C, "It's a yes or no question."), s_teach=(C, "So I taught it to keep it short."), s_hour=(C, "An hour later, my desktop kept it short, too."))
k = Kokoro(sys.argv[1], sys.argv[2]); d = Path(__file__).resolve().parent.parent/"voice"
for n, ((v, sp), s) in L.items():
    if len(sys.argv) > 3 and n not in sys.argv[3:]: continue
    a, r = k.create(s, voice=v, speed=sp, lang="en-us"); z = np.flatnonzero(abs(a) > .006); a = a[max(0, z[0]-400):z[-1]+1500]; sf.write(d/f"{n}.wav", a, r); print(f"{n:10s}{len(a)/r:5.2f}  {s}")
