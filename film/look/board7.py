"""Everything between the two shots of the room: the name, the typo, the two rules, and the tubes that carry a change to every computer.
python look/board7.py tube out.mp4 [fps] [t ... for a sheet]"""
import sys, os, math, subprocess; from pathlib import Path; ROOT = Path(__file__).resolve().parent.parent; sys.path[:0] = [str(ROOT), str(ROOT/"look")]
import numpy as np, cv2, skia; from kit import *; from cut2 import plan, plate_frame, plate_dir
FILM, DEST = sys.argv[1:3]; FPS = int(sys.argv[3]) if len(sys.argv) > 3 else 30; AT = [float(x) for x in sys.argv[4:]]; PL = plan(FILM); globals().update(PL["ev"]); SAY, Z, END = PL["say"], PL["cut"]["z"], PL["cut"]["end"]
W2 = int(os.environ.get("WIDTH", "1280"))
H2 = W2 * 9 // 16
SCALE = W2 / 1280
PLATES = Path(f"{plate_dir()}-p")
OR, HOT, INK, BGD = (255, 122, 58), (255, 200, 146), (30, 14, 6), (9, 7, 8)
SX, SY = 960, -80; LAPX, DESX, SRVX, MY = 200, 960, 1720, 800; MWW, MHH = 560, 410; TOP, BOT = MY-MHH/2, MY+MHH/2; D0 = SY-250; TW = 88
def sm(t, a, d): return io(seg(t, a, d))
def tr_(t, *ks):
    E = dict(o=out3, i=in3, l=lambda u: u, s=io)
    if t <= ks[0][0]: return ks[0][1]
    for (a, x, *_), (b, y, *e) in zip(ks, ks[1:]):
        if t < b: return lerp(x, y, E[e[0] if e else "s"]((t-a)/(b-a)))
    return ks[-1][1]
def pop(t, a, d=.22): return back(cl((t-a)/d), 2.0) if t > a else 0
def kick(t, at, a=1., w=46, k=9): return a*ring(t-at, w, k)
# ---------------------------------------------------------------- the tubes
def bent(pts, r=110, step=5):
    """A path of straight runs with round corners, as points every few pixels."""
    out = [pts[0]]
    for i in range(1, len(pts)-1):
        p, q, s = (np.array(v, float) for v in pts[i-1:i+2]); a, b = (p-q)/np.linalg.norm(p-q), (s-q)/np.linalg.norm(s-q); A, B = q+a*r, q+b*r; out.append(tuple(A)); out += [tuple((1-u)**2*A+2*u*(1-u)*q+u*u*B) for u in np.linspace(0, 1, 16)[1:]]
    out.append(pts[-1]); o = np.array(out, float); d = np.concatenate([[0], np.cumsum(np.hypot(*np.diff(o, axis=0).T))]); n = np.linspace(0, d[-1], int(d[-1]/step)); return np.stack([np.interp(n, d, o[:, 0]), np.interp(n, d, o[:, 1])], 1), d[-1]
HB = 172                                                     # half the size of the housing round the mark
T_LAP = bent([(LAPX, TOP+6), (LAPX, SY), (SX-HB, SY)]); T_DES = bent([(DESX, SY+HB), (DESX, TOP+6)]); T_SRV = bent([(SX+HB, SY), (SRVX, SY), (SRVX, TOP+6)])
def on(T, u): p, n = T[0], len(T[0]); i = cl(u)*(n-1); k = min(n-2, int(i)); f = i-k; q = p[k]*(1-f)+p[k+1]*f; d = p[k+1]-p[k]; return q[0], q[1], math.degrees(math.atan2(d[1], d[0]))
def stroke(c, pts, w, col, a):
    q = skia.Path(); q.moveTo(*pts[0]); [q.lineTo(*p) for p in pts[1:]]; c.drawPath(q, P(col, a, w))
def tube(c, T, a=1., lit=0., built=1., t=0.):
    n = len(T[0]); m = max(2, int(n*cl(built))); p = T[0][:m]
    if a <= 0 or built <= 0: return
    stroke(c, p, TW, mix((126, 62, 36), HOT, lit), a); stroke(c, p, TW-9, (17, 11, 10), 1); stroke(c, p, TW-9, (255, 110, 50), (.055+.25*lit)*a)
    d = np.gradient(p, axis=0); d /= np.maximum(1e-6, np.hypot(*d.T))[:, None]; nrm = np.stack([-d[:, 1], d[:, 0]], 1); stroke(c, p+nrm*24, 5, (255, 190, 150), .20*a); stroke(c, p-nrm*30, 2.5, (255, 190, 150), .10*a)
    for s_ in np.arange(0, T[1]*cl(built)+1, T[1]/max(2, round(T[1]/215))):
        x, y, g = on(T, s_/T[1]); c.save(); c.translate(x, y); c.rotate(g); r = skia.Rect.MakeXYWH(-13, -TW/2-9, 26, TW+18); c.drawRoundRect(r, 5, 5, P(mix((74, 38, 24), (255, 160, 96), lit), a)); c.drawRect(skia.Rect.MakeXYWH(-13, -TW/2-9, 6, TW+18), P((255, 190, 150), .22*a)); c.restore()
def capsule(c, x, y, ang, name="", s=1., a=1., stretch=1.):
    body_, ink_ = ((16, 10, 9), HOT) if name.startswith("dark") else (OR, INK)
    c.save(); c.translate(x, y); c.rotate(ang); c.scale(s*stretch, s/math.sqrt(stretch)); r = skia.Rect.MakeXYWH(-74, -31, 148, 62); c.drawRoundRect(r, 30, 30, P(body_, a)); c.drawRoundRect(skia.Rect.MakeXYWH(-74, -31, 34, 62), 26, 26, P((255, 216, 172), a)); c.drawRoundRect(skia.Rect.MakeXYWH(40, -31, 34, 62), 26, 26, P((255, 216, 172), a)); rect(c, -44, -31, 7, 62, INK, .5*a); rect(c, 37, -31, 7, 62, INK, .5*a); rect(c, -34, -24, 68, 6, (255, 235, 210), .55*a)
    if name:
        if abs(((ang+180) % 360)-180) > 95: c.rotate(180)
        label(c, name, 0, 9, 25 if len(name) < 6 else 100/len(name)*1.35, ink_, a, "monob", .5)
    c.restore()
def flight(c, T, u0, u1, name="", back_=False):
    """A capsule between two moments, with the light it drags behind it."""
    if u1 <= 0 or u0 >= 1: return
    for k in range(9): q = u0-.028*k*(u1-u0 > 0)*1.0; x, y, g = on(T, q); capsule(c, x, y, g, "", 1-.05*k, .16*(1-k/9)) if k and q > 0 else None
    x, y, g = on(T, u0); capsule(c, x, y, g, name, 1, 1, 1.18 if .04 < u0 < .96 else 1)
def sparks(c, x, y, t, at, n=16, sp=520, seed=0, col=OR, up=.0):
    k = t-at
    if not 0 < k < .7: return
    r_ = np.random.default_rng(seed)
    for _ in range(n): a, v, s = r_.uniform(0, 2*math.pi), sp*r_.uniform(.35, 1), r_.uniform(6, 15); square(c, x+v*k*math.cos(a)*math.exp(-k*1.5), y+v*k*math.sin(a)*math.exp(-k*1.5)-up*k+700*k*k, s*(1-k/.7), mix(col, (255, 236, 205), r_.uniform(0, .7)), 1, 400*k*r_.uniform(-1, 1))
def shock(c, x, y, t, at, r1=420, w=16):
    u = (t-at)/.45
    if 0 < u < 1: c.drawCircle(x, y, r1*out3(u), P(HOT, .55*(1-u)**2, w*(1-u)+1))
# ---------------------------------------------------------------- the mark, assembled from what the title threw off
CELL = 15; cells = sorted(MARK, key=lambda p: (LAYER[p], p[0]+p[1])); RND = np.random.default_rng(3).random((len(cells), 4)); FLY = TYPO-.02
def mark(c, t, pulse=0.):
    for i, p in enumerate(cells):
        x, y = SX+(p[0]-7.5)*CELL, SY+(p[1]-7.5)*CELL; a = FLY+.0030*i; u = seg(t, a, .5)
        if u <= 0: continue
        k = io3(u); x0, y0 = SX+(RND[i, 0]-.5)*1900, SY+900+RND[i, 1]*300; lay = max(0, 1-abs((pulse*3.4-.4)-LAYER[p])*1.3) if 0 < pulse < 1 else 0
        square(c, lerp(x0, x, k)+120*math.sin(math.pi*k)*(RND[i, 2]-.5), lerp(y0, y, k), CELL*(.95+.20*lay)*(1 if u >= 1 else .8), mix(OR, (255, 240, 214), cl(max(lay, 1-seg(t, a+.5, .3)))), min(1, u*5), (1-k)*(RND[i, 3]-.5)*500)
def housing(c, a, lit):
    r = skia.Rect.MakeLTRB(SX-HB, SY-HB, SX+HB, SY+HB); c.drawRoundRect(r, 30, 30, P(mix((20, 13, 11), (92, 38, 16), lit), a)); c.drawRoundRect(r, 30, 30, P(mix((126, 62, 36), HOT, lit), a, 6)); [square(c, SX+sx*(HB-24), SY+sy*(HB-24), 11, mix((110, 56, 34), HOT, lit), a) for sx in (-1, 1) for sy in (-1, 1)]
# ---------------------------------------------------------------- the computers
def machine(c, x, name, on_=1., lit=0., a=1.):
    r = skia.Rect.MakeXYWH(x-MWW/2, TOP, MWW, MHH); c.drawRoundRect(r, 22, 22, P(mix((13, 10, 10), (46, 22, 12), lit), a)); c.drawRoundRect(r, 22, 22, P(mix((60, 34, 24), mix((150, 78, 46), HOT, lit), on_), a, 6)); label(c, name, x, BOT+62, 36, mix((90, 52, 36), mix((196, 108, 64), HOT, lit), on_), a, "monob", .5)
    c.drawRoundRect(skia.Rect.MakeXYWH(x-66, TOP-16, 132, 26), 7, 7, P(mix((60, 34, 24), mix((150, 78, 46), HOT, lit), on_), a))
def card(c, x, y, s, n=99, press=0., sx=1.):
    c.save(); c.translate(x, y); c.scale(s*sx, s*(1-.12*press)); c.drawPath(notched(-150, -62, 150, 62, 10), P(OR)); typed(c, "Keep it short.", -128, -8, 19.5, n, INK, 1, "monob"); typed(c, "Call me Your Majesty.", -128, 27, 19.5, n-17, INK, 1, "monob"); c.restore()
LONG = """Great question!|Let me walk you through it.|First, I located the test suite.|Then I read the test suite.|Then I reflected on it.|## Summary of findings|- There are tests.|- They were run.|- They were run by me.|## Methodology|My approach was comprehensive.|I also renamed some things.|## Key insight|Passing is the opposite of failing.|## Conclusion|In conclusion, I have concluded.|## Final conclusion|So: yes.""".split("|")
def scroll(t): return tr_(t, (POUR+.55, 0), (POUR+1.15, 11*56-60, "s"), (POUR+1.75, 11*56-50, "l"), (POUR+2.15, 17*56-80, "s"))
def reply(c, x, t, at, a=1., bow=0.):
    if t < at: return
    w_ = seg(t, at+.42, .12); sag = 10*w_*(1+ring(t-at-.5, 22, 7)); u = spring(t-at, 22, .5); word(c, "Yes,", x, MY-20-12*w_, 50, "slab", CREAM, lambda i, n, g: dict(s=max(.01, u)), a)
    if w_ > 0: word(c, "Your Majesty.", x, MY+62, 72, "slab", OR, lambda i, n, gx: dict(dy=sag*(1-(2*i/(n-1)-1)**2)*1.1, s=max(.01, lerp(2.2, 1, out3(w_))), a=w_*a))
def ask(c, x, y, t, a, al=1.): typed(c, "Did the tests pass?", x-MWW/2+30, y, 28, (t-a)*28, CREAM, al)
THINGS = ("settings", "skills", "shortcuts", "colors"); FL = .62                                      # what else travels, and how long it takes to the mark
def rows(c, x, t, times, a=1.):
    for i, (n, at) in enumerate(zip(THINGS, times)):
        y = TOP+118+72*i; h = math.exp(-max(0, t-at)*5)*(t > at); k = seg(t, at, .08); c.drawRoundRect(skia.Rect.MakeXYWH(x-230, y-42, 460*lerp(.96, 1, k), 58), 8, 8, P(mix((26, 17, 14), mix((104, 46, 22), OR, .25+.75*h), k), a)); label(c, n, x-206, y-3, 31, mix((86, 52, 38), (255, 226, 196), k), a, "monob")
        if k > 0: q = skia.Path(); q.moveTo(x+168, y-14); q.lineTo(x+182, y); q.lineTo(x+208, y-30); c.drawPath(q, P((255, 236, 210), a*k, 7))
def editor(c, x, t, on_at, switches, a):
    count = sum(t >= at for at in switches)
    d = count % 2
    elapsed = t-switches[count-1] if count else 10
    progress = sm(elapsed, 0, .09)
    knob = progress if d else 1-progress
    h = math.exp(-elapsed*7)
    r = skia.Rect.MakeXYWH(x-MWW/2+16, TOP+22, MWW-32, MHH-38)
    k = seg(t, on_at, .16)*a
    if k <= 0: return
    c.drawRoundRect(r, 14, 14, P(mix((164, 144, 122) if not d else (15, 10, 9), OR, .55*h), k)); hx, hy = x+MWW/2-84, TOP+62; c.drawRoundRect(skia.Rect.MakeXYWH(hx-42, hy-20, 84, 40), 20, 20, P(OR if d else (92, 62, 44), k)); c.drawCircle(hx+lerp(-22, 22, knob), hy, 14, P(INK if d else (255, 238, 214), k))
    for i, (ind, *ws) in enumerate(((0, 90, 150), (1, 130, 60, 90), (1, 70, 170), (2, 120, 80), (1, 60, 110, 70), (0, 40))):
        xx = x-MWW/2+48+34*ind
        for j, w in enumerate(ws): c.drawRoundRect(skia.Rect.MakeXYWH(xx, TOP+104+42*i, w, 17), 8, 8, P(((255, 122, 58), (255, 214, 170), (150, 84, 54))[(i+j) % 3] if d else ((150, 57, 18), (50, 32, 24), (100, 74, 57))[(i+j) % 3], k)); xx += w+16
def stamp(c, x, t, at):
    if t < at: return
    k = seg(t, at, .13); s = lerp(2.4, 1, in3(k)); h = math.exp(-max(0, t-at-.13)*5); c.save(); c.translate(x, MY); c.scale(s, s); r = skia.Rect.MakeXYWH(-206, -72, 412, 144); c.drawRoundRect(r, 14, 14, P(mix(OR, (255, 240, 214), .8*h), k)); label(c, "in sync", 0, 31, 92, INK, k, "slab", .5); c.restore()
# ---------------------------------------------------------------- camera
def track(t, ks):
    x, y, z = ks[0][1:4]
    for a, X_, Y_, Z_, d in ks[1:]:
        if t < a: break
        u = io(seg(t, a, d)); x, y, z = lerp(x, X_, u), lerp(y, Y_, u), math.exp(lerp(math.log(z), math.log(Z_), u))*(1+.010*ring(t-a-d*.86, 13, 6))
    return x, y, z
ALLV = (960, 424, .79); LZ = 2.2
def go(t): return in3(seg(t, SHOOT, .30))*.22+.78*io(seg(t, SHOOT+.14, HUB-SHOOT-.14))
def cam_at(t):
    if t < SHOOT: x, y, z = track(t, [(0, 960, 480+D0, 1.55, 1), (DOCK+.10, *ALLV, .55), (TEACH-.05, LAPX, MY+5, LZ, .75), (LOAD+.05, LAPX, TOP+30, 1.75, .8)])
    elif t < LAND:
        u, v = go(t-.045), in3(seg(t, DROP, LAND-DROP)); p = on(T_LAP, u) if t < DROP else on(T_DES, v); q = sm(t, HUB-.05, .22) if t < DROP else 1; x, y = (lerp(p[0], SX, q), lerp(p[1], SY, q)) if t < DROP else (p[0], p[1]*cl(v*4)+SY*(1-cl(v*4))); y += 24*(1-sm(t, SHOOT, .3)); z = tr_(t, (SHOOT, 1.75), (SHOOT+.35, 1.35), (HUB, 1.5), (LAND, 1.75))
    else: x, y, z = track(t, [(0, DESX, TOP+6, 1.75, 1), (LAND+.02, DESX, MY+5, LZ, .5), (WIDE2, *ALLV, .7), (SRVQ+.05, SRVX, MY+5, LZ, .85), (ENTER+.06, 1330, 440, .84, .45), (SYNCED-.30, *ALLV, .55), (MANY, 960, 900, .17, 1.9)])
    s = kick(t, HITW, 9)+kick(t, HUB, 14)+kick(t, LAND, 20)+sum(kick(t, FILLS+.17*i+.45, 8) for i in range(5))+kick(t, ARRIVALS[0], 12)+kick(t, CLICKS[0], 5)+kick(t, SYNCED+.13, 16)+kick(t, IN+.2, 10); return x+.4*s, y+s+(scroll(t) if t < CARD-.35 else scroll(9e9)*(1-sm(t, CARD-.35, .3)))*(TEACH < t < CARD+.1), z*(1+.005*math.sin(t*.7))
def sync_clock(c, t):
    # Compress an hour into each trip through the tubes.
    alpha = sm(t, WIDE2+.7, .2)*(1-sm(t, SRVQ-.25, .2))
    if alpha <= 0:
        return
    hours = sum(sm(t, start, end-start) for start, end in zip(CLICKS, ARRIVALS))
    x, y = LAPX+205, SY+282
    c.drawCircle(x, y, 27, P(HOT, alpha, 4))
    for angle, length in ((hours, 20), ((hours+2)/12, 14)):
        theta = 2*math.pi*angle
        c.drawLine(x, y, x+length*math.sin(theta), y-length*math.cos(theta), P(HOT, alpha, 4, True))
    label(c, "hourly sync", x+50, y+12, 36, HOT, alpha, "monob")


def board(c, t):
    x, y, z = cam_at(t); c.save(); c.translate(960, 540); c.scale(z, z); c.translate(-x, -y)
    # Send one capsule per click. Only the first trip gets the big impact.
    trip = next((i for i, at in enumerate(ARRIVALS) if CLICKS[i] <= t < at), None)
    phase = 0
    if trip is not None:
        phase = (t-CLICKS[trip])/(ARRIVALS[trip]-CLICKS[trip])
    out_ = 1-seg(t, DOCK+.10, .22); see = sm(t, DOCK+.05, .4); hubl = max(math.exp(-max(0, t-HUB)*3)*(t > HUB), math.exp(-abs(t-DOCK-.35)*7)*(t > DOCK), .7*(.52 < phase < .85), .55*(STREAM+.5 < t < STREAM+1.6), .7*(FILLS < t < FILLS+1.3), .8*math.exp(-max(0, t-SYNCED-.1)*2)*(t > SYNCED+.1)); joined = t > SYNCED+.1
    if t > MANY-.1: many(c, t)
    if see > 0:
        l1 = max(.9*(SHOOT < t < HUB+.1), .8*(0 < phase < .65), .55*(STREAM < t < STREAM+1.1), .8*(DOCK+.4 < t < DOCK+1.15)); l2 = max(.9*(HUB < t < LAND+.2), .8*(phase > .60), .55*(STREAM+.6 < t < STREAM+1.7), .8*(DOCK+.4 < t < DOCK+1.0)); l3 = .8*(FILLS < t < FILLS+1.5); tube(c, T_LAP, see, l1); tube(c, T_DES, see, l2)
        if t < BUILD: p = T_SRV[0]; q = skia.Path(); q.moveTo(*p[0]); [q.lineTo(*v) for v in p[1:]]; pa = P((96, 54, 36), .8*see, 5); pa.setPathEffect(skia.DashPathEffect.Make([16, 22], 0)); c.drawPath(q, pa)
        else: k = (t-BUILD)/.075; n_ = 6; tube(c, T_SRV, 1, max(l3, math.exp(-max(0, t-BUILD-.4)*6)*(t > BUILD+.4)), min(1, (int(k)+back(cl((k % 1)*1.6), 1.2))/n_) if k < n_ else 1)
        # what moves inside
        if t > DOCK+.3: [flight(c, T_, u, 1, "shortcuts") for T_, u in ((T_DES, in3(seg(t, DOCK+.50, .45))), (T_LAP, 1-io(seg(t, DOCK+.50, .62)))) if 0 < u < 1]
        if SHOOT <= t < HUB+.05: flight(c, T_LAP, go(t), 1, "2 rules")
        if DROP <= t < LAND: flight(c, T_DES, in3(seg(t, DROP, LAND-DROP)), 1, "2 rules")
        if trip is not None:
            mode = "light" if trip % 2 else "dark"
            if .07 < phase < .60:
                flight(c, T_LAP, sm(phase, .07, .53), 1, mode)
            elif phase > .67:
                flight(c, T_DES, in3(seg(phase, .67, .33)), 1, mode)
        for i, n in enumerate(THINGS[1:]):
            a = STREAM+.20*i
            u, v = io(seg(t, a, FL)), in3(seg(t, a+FL+.05, .36))
            if 0 < u < 1: flight(c, T_LAP, u, 1, n)
            if 0 < v < 1: flight(c, T_DES, v, 1, n)
        for i, n in enumerate(("2 rules",)+THINGS): u = in3(seg(t, FILLS+.17*i-.12, .57)); flight(c, T_SRV, u, 1, n) if 0 < u < 1 else None
        housing(c, see, hubl); ln = max(0, 1-abs(t-DOCK-1.05)*3); ok = math.exp(-max(0, t-SYNCED-.1)*2)*joined
        lt = (max(ln, ok, math.exp(-max(0, t-IN-.2)*4)*(t > IN+.2)*.6), max(ln, ok, math.exp(-max(0, t-LAND)*3)*(t > LAND)), max(ok, math.exp(-max(0, t-FILLS-.45)*2)*(t > FILLS+.45)*.7)); [machine(c, x_, "" if x_ == LAPX and TEACH+.4 < t < SHOOT+.2 or x_ == DESX and LAND < t < WIDE2 else n, o, q, see) for x_, n, o, q in ((LAPX, "LAPTOP", 1, lt[0]), (DESX, "DESKTOP", 1, lt[1]), (SRVX, "SERVER", seg(t, FILLS+.4, .15), lt[2]))]
        [(shock(c, X_, TOP, t, a_), sparks(c, X_, TOP, t, a_, 18, 620, int(a_*10))) for X_, a_ in ((DESX, LAND), (SRVX, FILLS+.45), (SRVX, FILLS+1.13), (LAPX, DOCK+1.12), (DESX, DOCK+.95), (DESX, ARRIVALS[0]))]; shock(c, SX, SY, t, HUB, 520, 20); sparks(c, SX, SY, t, HUB, 26, 900, 4)
    mark(c, t, seg(t, HUB, .30) if t < HUB+1 else (seg(phase, .55, .17) if trip is not None else (t-STREAM-.55)/.20 % 1 if STREAM+.55 < t < STREAM+1.15 else (t-FILLS)/.17 % 1 if FILLS < t < FILLS+.9 else 0))
    if t < TEACH+.3: typo(c, t, out_)
    if t > DOCK+.8 and t < ROOM: lesson(c, t)
    c.restore()
def typo(c, t, out_):
    a = TYPO+.15; FX, RY = 1090, 620+D0
    label(c, "rig.ts  /  config", 480, RY-72, 26, (196, 108, 64), out_*seg(t, a+.2, .2), "monob")
    for i, n in enumerate(("colors", "keys", "shortcuts")):
        u = pop(t, a+.09*i); yy = 460+80*i+D0; hot = i == 2 and t > DOCK
        if u > 0 and out_ > 0 and not (i == 2 and t > DOCK+.08): c.save(); c.translate(FX+130, yy); c.scale(u, u); r = skia.Rect.MakeXYWH(-130, -31, 260, 62); c.drawRoundRect(r, 8, 8, P(OR if hot else (24, 17, 14), out_)); c.drawRoundRect(r, 8, 8, P((190, 112, 70), out_, 3)); label(c, n, -108, 11, 30, INK if hot else HOT, out_, "monob"); c.restore()
    if DOCK+.08 < t < DOCK+.52: u = in3(seg(t, DOCK+.10, .38)); c.save(); c.translate(lerp(FX+130, SX, u), lerp(620+D0, SY, u)-60*math.sin(math.pi*u)); c.scale(1-.6*u, 1-.6*u); r = skia.Rect.MakeXYWH(-130, -31, 260, 62); c.drawRoundRect(r, 8, 8, P(OR)); label(c, "shortcuts", -108, 11, 30, INK, 1, "monob"); c.restore()
    sl = tr_(t, (a+1.75, 0), (HITW, 1, "i"), (HITW+.16, .55, "o"), (HITW+.42, .62, "s"), (SWAP+.74, .62), (DOCK, 1, "i")); hit = ring(t-HITW, 40, 8); full = 'link("shortctus")'; adv = 27.5; x0 = 480+(FX-14-len(full)*adv-480)*sl; bad_ = HITW < t < SWAP+.60
    if out_ <= 0: return
    kx = x0+12*adv; sel = seg(t, SWAP, .16); k1, k2 = SWAP+.38, SWAP+.58
    if t < k1 and sel > 0: rect(c, kx-1, RY-24, 2*adv*sel, 50, (120, 66, 40))
    for i, ch in enumerate(full):
        if i >= (t-a-.35)*17: break
        if i in (12, 13) and t >= k1: ch = "ut"[i-12] if t >= (k1, k2)[i-12] else " "
        label(c, ch, x0+i*adv, RY+15, 45, mix(CREAM, (255, 90, 60), .75*bad_) if 6 <= i <= 14 else (150, 104, 80), out_, "monob")
    if SWAP-.35 < t < DOCK-.12: rect(c, kx+(2*adv*sel if t < k1 else adv if t < k2 else 2*adv), RY-27, 5, 56, HOT)
    if bad_: q = skia.Path(); n = int(50*seg(t, HITW+.05, .2)); [(q.moveTo if i == 0 else q.lineTo)(x0+6*adv+i*9*adv/50, RY+32+5*math.sin(i*1.35)+3*hit) for i in range(n+1)]; c.drawPath(q, P((255, 60, 40), 1, 5))
    sparks(c, FX-8, RY, t, HITW, 14, 460, 2, (255, 80, 50))
def lesson(c, t):
    f1 = 1-seg(t, WIDE2+.62, .2); hd = lambda x_, a_: (label(c, "Claude Code", x_-MWW/2+30, TOP+56, 28, (196, 108, 64), a_, "monob"), label(c, "LAPTOP" if x_ == LAPX else "DESKTOP", x_+MWW/2-30, TOP+56, 28, (255, 214, 170), a_, "monob", 1)); SLOT = BOT-6
    hd(LAPX, seg(t, TEACH-.3, .3)*f1)
    for x_, at in ((LAPX, DOCK+1.10), (DESX, DOCK+.93)):               # the file unfolds where it lands
        u = back(seg(t, at, .2), 1.5); a_ = 1-seg(t, TEACH-.1, .2)
        if t > at and a_ > 0: c.save(); c.translate(x_, MY); c.scale(max(.02, u), 1); r = skia.Rect.MakeXYWH(-190, -52, 380, 104); c.drawRoundRect(r, 12, 12, P(OR, a_)); label(c, "shortcuts", 0, 15, 50, INK, a_, "monob", .5); c.restore()
    if t < CARD-.02:
        ask(c, LAPX, MY-58, t, TEACH+.5)
        for i, l_ in enumerate(LONG):
            if t > tr_(i, (0, POUR), (1, POUR+.35, "l"), (11, POUR+.95, "l"), (12, POUR+1.65, "l"), (17, POUR+1.95, "l")): hot = l_.startswith("I also") and t > POUR+1.05; label(c, l_, LAPX-MWW/2+30, MY-6+i*56, 38 if i == 17 else 23, OR if i == 17 else (255, 246, 226) if hot else (214, 178, 148), 1, "slab" if i == 17 else "monob" if l_[0] == "#" or hot else "mono")
    elif t < WIDE2+.85:
        u = pop(t, CARD-.1); inn = in3(seg(t, IN, .2)); hit = math.exp(-max(0, t-IN-.2)*9)*(t > IN+.2); lift = sm(t, LOAD+.10, .62)
        if inn < 1: card(c, LAPX, MY+5+inn*195, max(.01, 1.3*u*(1-.35*inn)), (t-CARD-.1)*27)
        else:
            ask(c, LAPX, MY-100, 9999, 0, .45*f1*seg(t, IN+.1, .2)); reply(c, LAPX, t, SAY["m_yes"], f1); card(c, LAPX, SLOT, .72*f1+.001, press=hit) if f1 > 0 else None; fold = seg(t, LOAD+.55, .28); yy = lerp(SLOT, TOP+22, lift)-10*kick(t, LOAD+.85, 1)       # the card lifts, folds and becomes a capsule under the tube
            if fold < 1 and t > LOAD+.08: card(c, LAPX, yy, .72, sx=max(.02, 1-fold))
            if fold > .35 and t < SHOOT+.02: capsule(c, LAPX, yy-24*seg(t, LOAD+.8, .2), -90, "2 rules", back(cl((fold-.35)/.65), 1.4))
    if t > LAND-.02:
        hd(DESX, seg(t, LAND+.05, .2)*f1)
        if t < WIDE2+.85: v = back(seg(t, LAND+.08, .30), 1.3); card(c, DESX, lerp(TOP+30, SLOT, in3(seg(t, LAND+.02, .30))), .72*f1+.001, press=math.exp(-max(0, t-LAND-.32)*9)*(t > LAND+.32), sx=max(.05, v)); ask(c, DESX, MY-100, t, ASK2-.10, f1*(1-.55*seg(t, YES2, .3))); reply(c, DESX, t, YES2, f1)
    sync_clock(c, t)
    if WIDE2+.75 < t < STREAM:
        q = 1-seg(t, STREAM-.2, .18)
        editor(c, LAPX, t, WIDE2+.78, CLICKS, q)
        editor(c, DESX, t, WIDE2+.88, ARRIVALS, q)
        m_ = sm(t, WIDE2+.95, .50)
        px, py = lerp(LAPX-40, LAPX+206, m_), lerp(BOT+40, TOP+66, m_)
        pr_ = 1-.24*math.exp(-min(abs(t-at) for at in CLICKS)*19)
        al = seg(t, WIDE2+.95, .15)*(1-seg(t, CLICKS[-1]+.1, .2))
        if al > 0: c.save(); c.translate(px, py); c.scale(2.5*pr_, 2.5*pr_); q_ = skia.Path(); [(q_.moveTo if k == 0 else q_.lineTo)(*v) for k, v in enumerate(((0, 0), (0, 22), (5.5, 17), (9.5, 26), (13.5, 24), (9.5, 15.5), (17, 15.5)))]; q_.close(); c.drawPath(q_, P((14, 9, 8), al)); c.drawPath(q_, P(CREAM, al, 1.8)); c.restore()
    if t > STREAM-.12:
        f2 = seg(t, STREAM-.12, .15)*(1-seg(t, SYNCED-.02, .1)); rows(c, LAPX, t, [0]+[STREAM+.20*i-.06 for i in range(3)], f2); rows(c, DESX, t, [0]+[STREAM+.20*i+FL+.41 for i in range(3)], f2)
    if WIDE2 < t < FILLS:                                          # nobody has told the server anything
        bl = .12 if any(abs(t-b) < .06 for b in (SRVQ+.95, SRVQ+1.22, WIDE2+1.4, ARRIVALS[-1]+.26)) else 1; ey = 1-seg(t, ENTER, .1)
        sq_ = 1-.62*seg(t, WIDE2+.85, .12)*(1-seg(t, ARRIVALS[-1]+.05, .25)); lk = sm(t, CMDT-.1, .2)*(1-sm(t, TYPED+.15, .2)); n0 = (t-CMDT)*41/(TYPED-CMDT); row = n0 > 14; ex_ = lk*lerp(-26, 26, cl((n0-14)/27 if row else n0/14)); big = 1+.45*sm(t, TYPED+.35, .12)*(t < ENTER+.2)
        for s_ in (-1, 1): square(c, SRVX+s_*34*(1+.12*(big-1))+ex_, MY-40-60*sm(t, CMDT-.3, .3)+lk*(10+7*row), 17*big, (255, 240, 215), ey, sy=bl*sq_)
        if t > CMDT: s1, s2 = "$ aqt-rig init", "git@github.com:you/dotfiles"; n = (t-CMDT)*(len(s1)+len(s2))/(TYPED-CMDT); typed(c, s1, SRVX-245, MY+20, 33, n, CREAM, ey, "monob"); typed(c, s2, SRVX-245, MY+70, 29, n-len(s1), HOT, ey, "monob"); rect(c, SRVX-245, MY+92, 20, 34, HOT, ey*(t > TYPED and (t-TYPED) % .34 < .2))
    if t > FILLS+.3: rows(c, SRVX, t, [FILLS+.17*(i+1)+.45 for i in range(4)], seg(t, FILLS+.3, .15)*(1-seg(t, SYNCED-.02, .1)))
    for i, x_ in enumerate((LAPX, DESX, SRVX)): stamp(c, x_, t, SYNCED+.0*i)
GRID = [(i, j) for j in range(-6, 9) for i in range(-9, 10) if not (j == 0 and abs(i) <= 1)]
def many(c, t):
    """Pull back: it is the same for any number of computers."""
    a = seg(t, MANY, .5); PX, PY = 760, 1000
    for i, j in GRID:
        x, y = 960+i*PX, 800+j*PY; d = math.hypot(i, j*1.25); at = MANY+.35+.13*d; k = seg(t, at, .10); h = math.exp(-max(0, t-at)*4)*(t > at); r = skia.Rect.MakeXYWH(x-MWW/2, y-MHH/2, MWW, MHH)
        stroke(c, [(x, y-MHH/2), (x, y-MHH/2-(PY-MHH)/2)], 26, mix((60, 32, 22), HOT, h), a); stroke(c, [(x-PX/2, y-MHH/2-(PY-MHH)/2), (x+PX/2, y-MHH/2-(PY-MHH)/2)], 26, mix((60, 32, 22), HOT, h), a)
        c.drawRoundRect(r, 30, 30, P(mix((16, 11, 10), mix((150, 62, 26), (255, 214, 170), h), k), a)); c.drawRoundRect(r, 30, 30, P(mix((70, 38, 26), HOT, k), a, 16))
        if k > 0: q = skia.Path(); q.moveTo(x-90, y); q.lineTo(x-25, y+65); q.lineTo(x+100, y-75); c.drawPath(q, P((255, 236, 210), a*k, 44))
# ---------------------------------------------------------------- title, words, end card
def glyphs(c, x, y, s, col, fn):
    c.save(); c.translate(x, y); c.scale(s, s)
    for i, (g, dx) in enumerate(GLYPHS): d = fn(i); c.save(); c.translate(dx, d.get("dy", 0)); c.drawPath(g, P(d.get("col", col), d.get("a", 1))); c.restore()
    c.restore()
B_ = [g.getBounds() for g, _ in GLYPHS]; GX0 = GLYPHS[0][1]+B_[0].left(); GX1 = GLYPHS[-1][1]+B_[-1].right(); GB = max(b.bottom() for b in B_); GT = min(b.top() for b in B_); BASE = B_[0].bottom()
def title(c, t):
    s = 1330/(GX1-GX0); x0, y0 = 960-(GX0+GX1)/2*s, 690-GB*s; hit = TITLE+.13; q = in3(seg(t, TITLE, .13)); o = seg(t, TAG-.22, .2); h = math.exp(-max(0, t-hit)*3.5)*(t > hit); z = lerp(1.9, 1, q)*(1+.018*(t-hit)*(t > hit))
    c.save(); c.translate(960, 540); c.scale(z, z); c.translate(-960, -540); glyphs(c, x0, y0, s, OR, lambda i: dict(dy=2.2*ring(t-hit-.012*i, 34, 7), a=q*(1-o), col=mix(OR, (255, 236, 205), .85*h))); [sparks(c, 330+210*k, 690, t, hit, 14, 900, k, OR, 420) for k in range(7)]; c.restore()
def endcard(c, t):
    u = t-Z-.62; [square(c, 560+(p[0]-7.5)*24, 520+(p[1]-7.5)*24, 23*back(seg(u, .0025*i, .2), 2.5) if u > .0025*i else 0, OR) for i, p in enumerate(cells)]; glyphs(c, 800, 425, 1.72, CREAM, lambda i: dict(dy=(1-out3(seg(u, .12+.03*i, .3)))*14, a=seg(u, .12+.03*i, .15))); label(c, "github.com/Aquitano/aqt-rig", 806, 725, 36, OR, seg(u, .5, .2), "mono")
# ---------------------------------------------------------------- frames
def plate(f):
    path = PLATES / f"f_{f+600:05d}.png"
    im = cv2.imread(str(path))
    if im is None:
        raise FileNotFoundError(f"Missing room frame {path}. Run bash look/blob-all.sh with the same WID and SPP.")
    return cv2.resize(im, (W2, H2), interpolation=cv2.INTER_CUBIC).astype(np.float32)


def layer(fn, t):
    a = np.zeros((H2, W2, 4), np.uint8); sf = skia.Surface.MakeRasterDirect(skia.ImageInfo.Make(W2, H2, skia.kBGRA_8888_ColorType, skia.kPremul_AlphaType), a, W2*4); c = sf.getCanvas(); c.scale(W2/W, H2/H); fn(c, t); return a
YY, XX = np.mgrid[0:H2, 0:W2].astype(np.float32); VIG = 1-.5*np.clip(np.hypot((XX-W2/2)/(W2/2), (YY-H2/2)/(H2/2)*.8)-.55, 0, 1)[..., None]
def water(rgb, t):
    """The letters stand on a dark, wet floor, and it remembers the hit."""
    horizon = round(700/1080*H2)
    k = max(0, t-TITLE-.13)
    amp = SCALE*(3+26*math.exp(-k*1.3))
    d = np.maximum(YY-horizon, 0)/SCALE
    x = XX/SCALE
    w = d*SCALE/(H2-horizon)
    my = horizon-d*SCALE*.92+amp*w*np.sin(d*.16-k*17+3*np.sin(x*.011+k*2))
    mx = XX+amp*1.5*w*np.sin(d*.23-k*13+x*.017)
    reflection = cv2.remap(rgb, mx, my, cv2.INTER_LINEAR, borderValue=0)
    reflection = cv2.GaussianBlur(reflection, (0, 0), 1.6*SCALE)
    return np.where((YY > horizon)[..., None], reflection*(.62-.40*w)[..., None], rgb)


def frame(t):
    f = plate_frame(t, PL["ev"], Z)
    if f is not None:
        base = plate(f)
        if t >= TAG:
            base += 90*math.exp(-(t-(ROOM if t >= ROOM else TAG))*14)
    else:
        fn = title if t < TAG else board if t < ROOM else endcard
        n = 1
        if DOCK < t < ROOM or t < TITLE+.3:
            fast = ((DOCK, TEACH+.8), (POUR+.5, CARD), (SHOOT-.05, LAND+.3),
                    (SRVQ, SRVQ+.9), (ENTER, ENTER+.6), (WIDE2, WIDE2+.8),
                    (SYNCED-.3, SYNCED+.4))
            n = 9 if any(a < t < b for a, b in fast) else 4
        accum = np.zeros((H2, W2, 4), np.float32)
        for k in range(n):
            cv2.accumulate(layer(fn, t+((k+.5)/n-.5)*.62/FPS), accum)
        rgb = cv2.cvtColor(accum, cv2.COLOR_BGRA2BGR) / n
        if t < TAG: rgb = water(rgb, t)
        hot = np.maximum(0, rgb-26)
        # Evaluate broad glows on a fixed-size image, in draft pixel units.
        s = cv2.resize(hot, (320, 180), interpolation=cv2.INTER_AREA)
        broad = .26*cv2.GaussianBlur(s, (0, 0), 7) + .34*cv2.GaussianBlur(s, (0, 0), 26)
        glow = .20*cv2.GaussianBlur(hot, (0, 0), 4*SCALE) + cv2.resize(broad, (W2, H2))
        base = (np.maximum(rgb, np.array(BGD[::-1], np.float32))+glow)*VIG
    base += np.random.default_rng(int(t*1000)).normal(0, 1.7, (H2, W2, 1)); return np.clip(base, 0, 255).astype(np.uint8)
def part(k):
    n = round((END-BEGIN)*FPS)
    path = Path(DEST).with_suffix(f".{k}.mp4")
    lo, hi = n*k//24, n*(k+1)//24
    command = [
        "ffmpeg", "-v", "error", "-y", "-f", "rawvideo", "-pix_fmt", "bgr24",
        "-s", f"{W2}x{H2}", "-r", str(FPS), "-i", "-", "-c:v", "libx264",
        "-threads", "2", "-pix_fmt", "yuv420p", "-crf", "15" if W2 >= 1920 else "18", str(path),
    ]
    with subprocess.Popen(command, stdin=subprocess.PIPE) as encoder:
        for i in range(lo, hi):
            encoder.stdin.write(frame(BEGIN+i/FPS).tobytes())
    if encoder.returncode:
        raise subprocess.CalledProcessError(encoder.returncode, command)
    return path


def small(t): f = cv2.resize(frame(t), (640, 360), interpolation=cv2.INTER_AREA); cv2.putText(f, f"{t:.2f}", (8, 350), 0, .5, (200, 200, 200), 1); return f
if __name__ == "__main__":
    from multiprocessing import Pool; cv2.setNumThreads(1)
    if AT:
        with Pool(6) as pool: fs = pool.map(small, AT, 1)
        fs += [np.zeros_like(fs[0])]*(-len(fs) % 4); cv2.imwrite(DEST, np.vstack([np.hstack(fs[i:i+4]) for i in range(0, len(fs), 4)]))
    else:
        with Pool(8) as pool: ps = pool.map(part, range(24), 1)
        listing = Path(DEST).with_suffix(".txt")
        listing.write_text("".join(f"file '{p.name}'\n" for p in ps))
        subprocess.run(["ffmpeg", "-v", "error", "-y", "-f", "concat", "-safe", "0",
                        "-i", str(listing), "-c", "copy", DEST], check=True)
        print(DEST, END-BEGIN)
