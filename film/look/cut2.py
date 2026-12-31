"""Timing of the launch film and earlier cuts."""

def plate_frame(t, events, end):
    """Map a film time to the room's 60 Hz clock, sampled at 30 fps."""
    if t < events["TITLE"]:
        local = t
    elif events["TAG"] <= t < events["TYPO"]:
        local = 30 + t - events["TAG"]
    elif events["ROOM"] <= t < end:
        local = 20 + t - events["ROOM"]
    else:
        return None
    return 2 * round(local * 30)


def plan(film):
    if film == "tube":
        T = 10.95
        G = T + 1.85
        Y = G + 4.10
        K = Y + 13.55
        # A deliberate first click, then two impatient off/on pairs.
        clicks = [K + offset for offset in (6.50, 8.16, 8.88, 9.47, 9.94)]
        arrivals = [at + delay for at, delay in zip(clicks, (1.15, .49, .43, .37, .34))]
        stream = arrivals[-1] + .58
        S = stream + 1.55
        R = S + 8.0
        e = dict(BEGIN=.8, L1=1.55, W1=3.65, L2=4.35, W2=6.4, L3=7.1,
                 OUTL=9.1, FACE=9.9, TITLE=T, TAG=G, ROOM=R, SPIN2=.60,
                 TYPES=3.0, LOOK=5.05, ROOMLEN=6.10)
        e |= dict(TYPO=Y, HITW=Y+2.3, SWAP=Y+3.25, DOCK=Y+4.25, TEACH=Y+6.0, POUR=Y+7.4, CARD=Y+10.1, IN=Y+12.0)                          # the wrong name, its file goes out, then one agent and its two rules
        e |= dict(LOAD=K, SHOOT=K+1.0, HUB=K+1.75, DROP=K+2.0, LAND=K+2.40, ASK2=K+2.7, YES2=K+3.5, WIDE2=K+5.0, CLICKS=clicks, ARRIVALS=arrivals, STREAM=stream)      # a copy travels, then a setting, then the rest
        e |= dict(SRVQ=S, CMDT=S+1.75, TYPED=S+3.05, ENTER=S+3.75, BUILD=S+4.25, FILLS=S+4.95, SYNCED=S+6.55, MANY=1e3)                      # the server joins
        say = dict(b_lap=2.05, b_desk=5.0, b_serv=7.35, b_made=10.02, b_name=T+.02, d_too=G+2.23, z_file=Y+2.5, z_rules=Y+9.55, m_yes=Y+12.35, c_only=K+.5, m_yes2=K+3.5, c_rest=K+5.15, c_serv=S+.15, z_cmd=S+1.35, m_meet=R+3.15, m_carry=R+5.15)
        return dict(say=say, ev=e, cut=dict(z=R+e["ROOMLEN"], end=R+e["ROOMLEN"]+3.2), start=0)
    if film == "slim":                                          # 11 pictures; TALK is the new scene in the two rooms, 8.2 s long
        T, k = 10.9, 24.9; g = k+10.6; e = dict(K1=.95, K2=3.2, K3=7.0, OUTL=7.1, TITLE=8.45, TYPO=T, HITW=T+2.3, SWAP=T+3.25, DOCK=T+4.25, TEACH=T+5, POUR=T+6.4, CARD=T+9.25, IN=T+11.4, TALK=k, YES2=k+3.0, CMD=k+8.2, TYPE=k+8.8, GO=g, BOW=g+2.35, COURT=g+9.2)
        say = dict(o_lap=.15, o_desk=2.45, t_serv=5.3, z_made=8.75, z_file=T+2.5, z_rules=T+8.7, m_yes=T+11.75, m_yes2=k+3.05, z_told=k+4.75, z_talk=k+6.75, z_cmd=k+8.4, m_yours=g+2.4, m_carry=g+4.9)
        return dict(say=say, ev=e, cut=dict(z=g+6.5, end=g+17.8), start=0)
    if film == "majesty5":
        g = 42.2; e = dict(K1=.95, K2=3.2, K3=7.0, OUTL=7.1, PULL=8.25, WIDE=9.35, FLY=9.3, WIRE=11.45, ROLL=12.05, ROLLED=12.75, HELLO=12.95, MELT=13.4, TYPO=13.7, HITW=16.0, SWAP=16.95, DOCK=17.95, TEACH=18.7, POUR=20.1, CARD=22.95, IN=25.1, HOUR=27.2, LANDED=29.35, NEVER=32.15, DARK=34.25, CLK1=36.0, CLK2=37.0, SRV=37.5, CMD=39.8, TYPE=40.4, GO=g, BOW=g+2.35, COURT=g+9.2)
        say = dict(o_lap=.15, o_desk=2.45, t_serv=5.3, p_wrote=8.85, p_intro=11.15, n_files=14.0, n_isnt=16.2, n_teach=22.4, m_yes=25.45, q_desk=27.35, m_yes2=30.65, n_only=32.4, o_dark=34.4, w_already=37.65, w_cmd=40.0, m_yours=g+2.4, m_carry=g+4.9)
        return dict(say=say, ev=e, cut=dict(z=g+6.5, end=g+17.8), start=0)
    if film == "majesty4":
        g = 42.2; e = dict(K1=.95, K2=3.2, K3=7.0, OUTL=7.1, PULL=8.25, WIDE=9.35, FLY=9.3, WIRE=11.45, ROLL=12.05, ROLLED=12.75, HELLO=12.95, MELT=13.4, TYPO=13.7, HITW=16.0, SWAP=16.95, DOCK=17.95, TEACH=18.7, POUR=20.75, CARD=23.6, IN=25.75, HOUR=27.75, LANDED=29.8, NEVER=32.05, DARK=34.25, CLK1=36.0, CLK2=37.0, SRV=37.5, CMD=39.8, TYPE=40.4, GO=g, BOW=g+2.35, COURT=g+9.2)
        say = dict(o_lap=.15, p_desk=2.5, p_live=3.95, t_serv=5.3, p_wrote=8.85, p_intro=11.15, n_files=14.0, n_isnt=16.2, q_ask=18.75, n_teach=23.1, m_yes=26.15, q_hour=27.9, m_yes2=30.5, n_only=32.35, o_dark=34.4, w_already=37.65, w_cmd=40.0, m_yours=g+2.4, m_carry=g+4.9)
        return dict(say=say, ev=e, cut=dict(z=g+6.5, end=g+17.8), start=0)
    if film == "majesty3":
        g = 42.2; e = dict(K1=.95, K2=3.35, K3=6.70, OUTL=6.80, PULL=7.9, WIDE=9.0, FLY=8.95, WIRE=11.15, ROLL=11.75, ROLLED=12.45, HELLO=12.7, MELT=13.15, TYPO=13.45, HITW=15.75, SWAP=16.7, DOCK=17.7, TEACH=18.5, POUR=19.9, CARD=22.75, IN=24.95, HOUR=27.6, NEVER=32.4, DARK=34.25, CLK1=36.0, CLK2=37.0, SRV=37.5, CMD=39.8, TYPE=40.4, GO=g, BOW=g+2.35, COURT=g+9.2)
        say = dict(o_lap=.15, o_desk=2.45, t_serv=4.95, o_place=8.45, o_takes=11.10, n_files=13.75, n_isnt=15.95, n_teach=22.2, m_pass=25.2, n_codex=27.75, m_broke=30.65, n_only=32.7, o_dark=34.4, w_already=37.65, w_cmd=40.0, m_yours=g+2.4, m_carry=g+4.9)
        return dict(say=say, ev=e, cut=dict(z=g+6.5, end=g+17.8), start=0)
    if film == "majesty2":
        g = 39.9; e = dict(ONCE=6.9, TYPO=10.4, HITW=12.85, SWAP=14.25, DOCK=14.85, TEACH=15.75, POUR=17.15, CARD=20.0, IN=21.75, HOUR=24.9, NEVER=29.75, DARK=31.7, CLK1=33.15, CLK2=34.2, SRV=34.9, CMD=37.2, TYPE=37.9, GO=g, BOW=g+2.15, COURT=g+9.0)
        say = dict(t_lap=.10, t_desk=2.40, t_serv=4.40, n_told=7.30, n_files=10.75, n_isnt=13.05, n_teach=19.45, m_pass=22.35, n_codex=25.05, m_broke=28.00, n_only=30.05, n_set=31.85, w_already=35.00, w_cmd=37.55, m_yours=g+2.2, m_carry=g+4.7)
        return dict(say=say, ev=e, cut=dict(z=g+6.3, end=g+18.2), start=0)
    m = film == "majesty"; d = 0 if m else 6.7
    say = dict(t_lap=.10, t_desk=2.40, t_serv=4.40, w_once=7.30, w_typo=11.00, w_home=14.35)
    if m: say |= dict(m_teach=16.40, m_pass=20.10, m_hour=22.70, m_broke=26.00)
    else: say |= dict(s_ask=16.40, s_yes=23.60, s_teach=25.80, s_hour=30.00)
    say |= dict(w_never=27.95+d-.4*(not m), w_dark=31.45+d, w_already=35.40+d, w_cmd=37.90+d)
    e = dict(ONCE=6.9, TYPO=10.6, TEACH=16.1, HOUR=22.4 if m else 29.7, NEVER=27.8+d-.4*(not m), DARK=31.2+d, CLK1=33.45+d, CLK2=34.55+d, SRV=35.2+d, CMD=37.4+d, TYPE=38.3+d, GO=40.4+d)
    e["BOW"] = e["GO"]+2.1; e["OFF"] = e["GO"]+6.1
    if m: say |= dict(m_yours=e["GO"]+2.2, m_carry=e["GO"]+4.7)
    z = e["GO"]+(6.3 if m else 7.6); return dict(say=say, ev=e, cut=dict(z=z, end=z+2.3), start=0)


def room_frames():
    cut = plan("tube")
    begin = cut["ev"]["BEGIN"]
    for i in range(round((cut["cut"]["end"] - begin) * 30)):
        frame = plate_frame(begin + i / 30, cut["ev"], cut["cut"]["z"])
        if frame is not None:
            yield frame


def plate_dir():
    """A new room render for changed artwork, timing, lip sync or quality."""
    import hashlib
    import os
    from pathlib import Path

    root = Path(__file__).resolve().parent.parent
    key = hashlib.sha256()
    for name in ("blob.py", "cut2.py", "grade.py"):
        key.update((root / "look" / name).read_bytes())
    for take in ("b_lap", "b_desk", "b_serv", "b_made", "d_too", "m_carry"):
        key.update((root / "voice" / (take + ".wav")).read_bytes())
    width = os.environ.get("WID", "640")
    samples = os.environ.get("SPP", "10")
    return root / "render" / f"room-{width}-{samples}-{key.hexdigest()[:12]}"


if __name__ == "__main__":
    import sys

    plates = plate_dir()
    if "--check" in sys.argv:
        directory = plates.with_name(plates.name + "-p")
        for frame in room_frames():
            path = directory / f"f_{frame+600:05d}.png"
            if not path.is_file() or not path.stat().st_size:
                sys.exit(f"Missing room frame {path}")
    else:
        print(plates)
