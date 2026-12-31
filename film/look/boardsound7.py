"""Score and effects for the launch film. python look/boardsound7.py tube"""
import sys, json; from pathlib import Path; R0 = Path(__file__).resolve().parent.parent; sys.path.insert(0, str(R0/"look")); from cut2 import plan
F = sys.argv[1]; (R0/"render").mkdir(exist_ok=True); PLN = plan(F); (R0/f"render/times3-{F}.json").write_text(json.dumps(PLN)); MJ = True
s_ = (R0/"look/film3sound.py").read_text(encoding="utf8").replace('"sound.py").read_text(encoding="utf8")', '"sound.py").read_text(encoding="utf8").replace(".80/np.max", ".68/np.max")'); i_ = s_.index('if IDEA == "rooms":'); j_ = s_.index('put("music", 0, drone(DUR')
LATER = 1e3
exec(compile(s_[:i_].replace("__file__", "str(R0/'look/film3sound.py')"), "a", "exec"))
def buzz(at, d, g=.3): t = film_t(d); put("fx", at, fade(np.sign(np.sin(2*np.pi*92*t))*filt(noise(d), [300, 2400], "band")*g, .01, .05), .8, .1, .1)
def land(at, g=1., pan=0): put("fx", at, thud(1.0*g, 55), 1.1, pan, .25); put("fx", at, clack(1.2*g, .7), .9, pan, .2)
def powerdown(at): n1 = int(.9*SR); u = np.linspace(0, 1, n1); put("fx", at, clack(1.3, .4), 1., 0, .4); put("fx", at+.02, fade(np.sin(2*np.pi*np.cumsum(190*(1-u)**1.6+24)/SR)*(1-u)*.5, .002, .1), 1., .1, .3)
def hello(at, g=1.): ding(at, [62, 66, 69, 74], .8*g); [bell(at+.02+.08*k, m_, .45*g, .8) for k, m_ in enumerate((74, 78, 81))]
R7 = np.random.default_rng(7)
def hop(at, g=1., pan=0): put("fx", at, thud(.55*g, 88), .9, pan, .2); put("fx", at, muffle(.5*g), .7, pan, .1)
def lamp(at, pan=0, bad=False): put("fx", at, clack(1.6, .45), 1.1, pan, .4); put("fx", at, thud(.8, 60), .8, pan, .35); hum(at+.04, .5, 100, .05); [hum(at+.05+x, .05, 150, .22) for x in (0, .09, .16)] if bad else None
def lampoff(at, pan=0): put("fx", at, clack(1.2, .38), 1., pan, .5); put("fx", at, thud(.7, 48), .8, pan, .4)
put("music", 0, swell([26, 38, 45], 1.7, 1.4, .1, 120, 700, 1.1), 1., rev=.5); lamp(L1, -.3); bass(L1+.1, W1, [38, 45, 50, 45], .30, .5); hello(L1+.32)
def spin(at, d=1.30, pan=.1):                                 # a heavy thing on a bearing: grinding, clicks that slow down, a lock
    put("fx", at-.10, thud(.7, 70), .9, pan, .2); put("fx", at, whoosh(d+.1, 1100, 160, .25, 1.2), 1., pan, .2); t = film_t(d); u = t/d; put("fx", at, fade(filt(noise(d), [90, 700], "band")*(1-u)**.6*(.6+.4*np.sin(2*np.pi*np.cumsum(26*(1-u)**1.3+2)/SR))*.55, .03, .04), 1., pan, .2)
    for k in range(22): put("fx", at+d*(1-(1-k/22)**(1/2.3)), clack(.8, 1.15), .75, pan, .12)
    land(at+d, 1.5, pan); put("fx", at+d, thud(2., 36), 1.3, pan, .4); put("fx", at+d+.02, clack(2., .4), 1.2, pan, .3); put("fx", at+d+.16, muffle(1.4), 1.2, pan, .1); put("fx", at+d+.16, whoosh(.12, 500, 200, .3, .5), .5, pan, .1); put("fx", at+d+.30, thud(1., 85), 1.1, pan-.3, .15); put("fx", at+d+.30, wood(1., 170), 1., pan-.3, .15)
    # The leaves rustle once as the little table settles.
    t = film_t(.28)
    rustle = filt(noise(.28), [1800, 6000], "band") * np.exp(-12*t)
    put("fx", at+d+.31, fade(rustle, .025, .08), .13, pan-.3, .12)
for k in range(5): hop(W1+.19*(k+1), .8+.1*(k == 4), -.3+.06*k); hop(W2+.19*(k+1), .8+.1*(k == 4), .05*k)
lamp(L2, 0, True); [put("music", L2+.64+d_, warm(ms, 1.1, .9), 1., rev=.35) for d_, ms in ((0, [62, 65]), (.20, [61, 64]))]
for k, d_ in enumerate((0, .24, .42, .76)): t = film_t(.5); put("music", L2+.9+d_, fade(np.sin(2*np.pi*hz((41, 40, 47, 39)[k])*t*(1+.02*np.sin(t*30)))*np.exp(-t*6)*.5, .004, .1), .8, .1, .2)
lamp(L3, .3); hum(L3+.05, OUTL-L3-.05, 100, .045); powerdown(OUTL); lampoff(OUTL, .3); lampoff(OUTL+.21, 0); lampoff(OUTL+.42, -.3); [put("fx", OUTL+x, tick(2600, .8), .7, .2, .2) for x in (.45, .62)]; put("fx", FACE, clack(1.8, .4), 1.1, 0, .5); put("fx", FACE, thud(1., 50), .9, 0, .4); hum(FACE+.05, TITLE-FACE-.1, 60, .012)
h_ = TITLE+.13; put("music", h_, boom(1.3), 1.1, rev=.5); put("fx", h_, thud(2., 34), 1.4, 0, .5); put("fx", h_, clack(1.9, .4), 1.2, 0, .5); put("music", h_+.02, warm([26, 38, 45, 50, 57], 2.4, 1.6), 1.1, rev=.6); put("fx", h_+.1, drone(1.9, 41, .35), 1.); [put("fx", h_+.12+.05*k, tick(R7.uniform(1800, 4200), .5), .35, R7.uniform(-.7, .7), .5) for k in range(14)]
# Small, pitched drops trail the title impact across the water.
for delay, pitch, pan in ((.25, 750, -.45), (.41, 1080, .32), (.69, 910, -.12)):
    t = film_t(.13)
    drop = np.sin(2*np.pi*pitch*(t+2.4*t*t))*np.exp(-35*t)
    put("fx", h_+delay, fade(drop), .12, pan, .4)
lamp(TAG); hum(TAG+.05, TYPO-TAG-.10, 60, .010); spin(TAG+.62); hello(TAG+2.30, 1.1)
[put("fx", TYPO+.02+.015*k, clack(.35, 1.5), .18, (k % 5-2)*.12, .1) for k in range(40)]; whoo(TYPO-.03, .6, .4)
bass(TYPO+.1, HITW-.1, [38, 45, 50, 45], .30, .5); [put("fx", TYPO+.15+.09*k, clack(.9, 1.1+.2*k), .7) for k in range(3)]; types(TYPO+.5, TYPO+1.5, 16, .5)
put("fx", HITW, thud(1.5, 62), 1.2, .1, .15); put("fx", HITW, wood(1.2, 140), 1.1, .1, .15); buzz(HITW+.05, .28); [put("fx", x, clack(1., 1.4), .9) for x in (SWAP+.38, SWAP+.58)]; put("fx", SWAP, tick(1700, .9), .8, .1, .1); put("fx", DOCK, clack(1.6, .8), 1.2, .1, .2); ding(DOCK+.02, [62, 69, 74], .8); whoo(DOCK+.10, .5, .4); put("fx", DOCK+.10, whoosh(.38, 300, 1500, .6, .6), .6, .1, .1); put("fx", DOCK+.48, thud(.9, 60), .9, 0, .2); put("fx", DOCK+.50, whoosh(.6, 300, 2200, .7, .8), .7, 0, .1); [land(x, .7, p_) for x, p_ in ((DOCK+.95, 0), (DOCK+1.12, -.3))]; [bell(DOCK+.97+.17*k, m_, .6, .9) for k, m_ in enumerate((69, 74))]
whoo(TEACH-.05, .7, .4); types(TEACH+.55, TEACH+1.25, 19, .5); key(TEACH+1.35); at = POUR
while at < POUR+2.0:
    if not POUR+1.0 < at < POUR+1.62: put("fx", at, tick(1500+500*(int(at*90) % 3), .7), .55, .2*(-1)**int(at*40), .04); put("fx", at, clack(.55, 1.7), .3, .1)
    at += .075 if at < POUR+.35 else .026
land(POUR+1.0, .6); bell(POUR+2.08, 74, .8); types(CARD+.1, CARD+1.4, 30, .5); land(IN+.2); bass(CARD, IN, [38, 45, 50, 45], .30, .45)
def royal(r1, g=1.): put("fx", r1+.05, thud(1.4*g, 46), 1.1, 0, .3); [put("music", r1+d_, warm(ms, 1.6, 1.*g), 1., rev=.5) for d_, ms in ((0, [62, 66, 69]), (.16, [62, 67, 71]), (.32, [66, 69, 74, 78]))]
royal(SAY["m_yes"]+.42)
# A shorter echo of the same cadence when the desktop answers.
for i, note in enumerate((69, 74)):
    put("fx", YES2+.42+.09*i, mallet(note, .55), .23, .08, .20)
def suck(at, d, g=1., up=True, pan=0): put("fx", at, whoosh(d+.12, 240 if up else 1500, 2600 if up else 260, .75, 1.1*g), .9, pan, .15); t = film_t(d); put("fx", at, fade(np.sin(2*np.pi*np.cumsum(np.linspace(*((90, 340) if up else (330, 80)), len(t)))/SR)*.16*g, .02, .04), 1., pan, .1)
def pipe(at, d, up=True, pan=0, n=5, g=1.):                     # always the same: a spring, air, the couplings going by, a stop
    put("fx", at-.16, fade(np.sin(2*np.pi*np.cumsum(np.linspace(180, 420, int(.16*SR)))/SR)*.12*g, .02, .02), 1., pan, .1); put("fx", at-.02, clack(1.3*g, .9), .9, pan, .15); put("fx", at, fade(filt(noise(.30), [900, 6500], "band")*np.exp(-film_t(.30)*11)*.32*g, .002, .05), 1., pan, .15); suck(at, d, g, up, pan)
    for k in range(n): put("fx", at+d*((k+1)/(n+1))**(.62 if up else .75), clack(.55*g, .85+.07*k), .7, pan, .1)
    tunk(at+d, 1.3*g, pan)
def tunk(at, g=1., pan=0): put("fx", at, thud(1.2*g, 58), 1.1, pan, .25); put("fx", at, clack(1.3*g, .6), 1., pan, .2); put("fx", at+.005, wood(.5*g, 210), .6, pan, .1)
whoo(LOAD+.05, .6, .4); put("fx", LOAD+.55, slide(.28), .7, -.1, .1); put("fx", LOAD+.72, clack(1.2, 1.2), .9, 0, .1); tunk(LOAD+.86, .5); pipe(SHOOT, HUB-SHOOT, True, -.2); [bell(HUB+.03+.07*k, m_, .5, .9) for k, m_ in enumerate((62, 69, 74, 78))]; pipe(DROP, LAND-DROP, False, 0, 3, 1.1); land(LAND+.32, .9); types(ASK2, ASK2+.62, 19, .5); royal(YES2+.42)
whoo(WIDE2, .7, .4); bass(WIDE2+.1, CLICKS[0]-.2, [38, 45, 50, 45], .30, .5); [put("fx", WIDE2+.80+.1*k, clack(.9, 1.2), .7, -.3+.3*k, .15) for k in range(2)]
for i, (click, arrival) in enumerate(zip(CLICKS, ARRIVALS)):
    dark = i % 2 == 0
    tone = .83 if dark else 1.16
    put("fx", click, clack(1.2, tone), .9, -.50, .12)
    put("fx", click+.055, clack(.5, tone*1.3), .5, -.50, .08)
    if i == 0:
        put("fx", click, thud(1.2, 44), 1.1, -.3, .3)
        pipe(click+.10, .58, True, -.35, 5, .9)
        pipe(click+.78, .37, False, 0, 3, .9)
        put("fx", arrival, thud(1.6, 40), 1.2, 0, .35)
    else:
        duration = arrival-click
        put("fx", click, whoosh(duration, 470, 2100, .53, .46), .54, -.28, .10)
        put("fx", click+.6*duration, tick(1800*tone, .6), .48, -.14, .1)
    put("fx", arrival, clack(1.3, .73*tone), .95, 0, .16)
    # The matching reply gets lower as the desktop tires of the game.
    note = (74, 81, 69, 78, 62)[i]
    put("fx", arrival+.015, pluck(note, .32), .58, .04, .18)
put("fx", ARRIVALS[-1]+.26, tick(2600, .6), .6, .50, .2)
bass(STREAM, SRVQ-.05, [38, 45, 50, 57], .20, .55)
for i in range(3): a_ = STREAM+.20*i; m_ = (62, 69, 74)[i]; put("fx", a_-.05, clack(1., 1.2), .8, -.5, .1); suck(a_, .5, .5, True, -.35); tunk(a_+.64, .6); suck(a_+.67, .3, .45, False, 0); tunk(a_+1.03, .9); bell(a_+1.05, m_, .7, 1.1)
whoo(SRVQ+.05, .8, .4); hum(SRVQ+.8, CMDT-SRVQ-.8, 100, .02); [put("fx", x, tick(2600, .8), .8, 0, .2) for x in (SRVQ+.95, SRVQ+1.22)]; types(CMDT, TYPED, 38, .5); key(ENTER, 1.8); put("fx", ENTER, thud(.9, 60), 1., .2, .2); whoo(ENTER+.08, .45, .5)
[tunk(BUILD+.075*k, .65+.07*k, -.1+.09*k) for k in range(6)]; bass(BUILD, SYNCED-.2, [38, 45, 50, 57], .15, .6); put("music", FILLS-.2, swell([50, 57, 62, 66, 69], SYNCED-FILLS+.2, 1.2, .05, 400, 5000, 1.), .8, rev=.4)
for i in range(5): a_ = FILLS+.17*i; suck(a_-.05, .42, .5, i % 2 == 0, .2); tunk(a_+.45, .9, .35); bell(a_+.46, (62, 66, 69, 74, 78)[i], .7, 1.)
put("fx", SYNCED+.13, thud(1.9, 40), 1.3, 0, .4); put("fx", SYNCED+.13, clack(1.9, .45), 1.2, 0, .3); ding(SYNCED+.14, [38, 50, 57, 62, 66, 69, 74], 1.5); [bell(SYNCED+.2+.08*k, m_, .5, 1.6) for k, m_ in enumerate((74, 78, 81))]
lamp(ROOM); hum(ROOM+.05, Z-ROOM-.1, 60, .012); spin(ROOM+SPIN2, 1.30, .3); hello(ROOM+SPIN2+1.75, .7); types(ROOM+TYPES, ROOM+TYPES+1.4, 28, .4); put("music", ROOM+LOOK, warm([50, 57, 62, 66], 2.2, .8), .9, rev=.5)

Z = Z+.62; HITS = [IN+.2, HITW, Z, LAND, SYNCED+.13, TITLE+.13]; exec(compile(s_[j_:], "b", "exec"))
