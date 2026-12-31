"""Sound for open2.py. Everything is synthesised; the voice takes are the drafts in voice/. Writes out/opening.wav and out/opening-no-voice.wav."""
import re, sys; from pathlib import Path
ROOT = Path(__file__).resolve().parent.parent; sys.path.insert(0, str(ROOT))
src = (ROOT/"sound.py").read_text(encoding="utf8")
import cues, json; IDEA = sys.argv[1]; TM = json.loads((ROOT/f"render/times3-{IDEA}.json").read_text()); CUT, SAY = TM["cut"], TM["say"]; cues.END = DUR = CUT["end"]
keep = src[:src.index("# ---- instruments")]; exec(compile(keep.replace("Path(__file__).resolve().parent", "ROOT"), "s0", "exec"))
i0 = src.index("# ---- instruments"); defs = "\n".join(re.findall(r"(?:^def [^\n]*\n(?:[ \t]+[^\n]*\n)*)", src[i0:].replace("\r", ""), re.M)); exec(compile(defs, "s1", "exec"))
film_t = lambda d: np.arange(int(d*SR))/SR
def swell(ms, d, a, r_, cut0, cut1, g=1.):
    """Strings and low brass: many detuned voices, opening up as they rise."""
    t = film_t(d); L = np.zeros(len(t)); R = np.zeros(len(t))
    for m in ms:
        for k in range(5):
            f = hz(m+rng.normal(0, .045)); v = 1+.0035*np.sin(2*np.pi*rng.uniform(4.6, 5.8)*t+rng.random()*6)*np.minimum(1, t/1.5); ph = 2*np.pi*np.cumsum(f*v)/SR+rng.random()*6; x = sum(np.sin(ph*h)/h**1.15 for h in range(1, 12) if f*h < 7000); w = rng.uniform(.2, .8); L += x*w; R += x*(1-w)
    e = np.minimum(1, t/a)**1.6*np.minimum(1, (d-t)/r_)**1.2; x = np.stack([L, R], 1)*e[:, None]/len(ms)/2; lo, hi = filt(x, cut0), filt(x, cut1); u = np.clip(t/d, 0, 1)[:, None]**1.5; return (lo*(1-u)+hi*u)*.34*g
def drone(d, f=36.7, g=1.): t = film_t(d); x = sum(np.sin(2*np.pi*f*h*t*(1+.0006*np.sin(t*.7+h)))/h**1.1 for h in (1, 2, 3, 4)); n_ = filt(rng.standard_normal(len(t)), [40, 160], "band")*1.6; return fade((x*.35+n_*.4)*np.minimum(1, t/2.5)*g, .01, 1.)
def boom(g=1.): t = film_t(3.2); return fade((np.sin(2*np.pi*(24*t+9*(1-np.exp(-t*7))))*np.exp(-t*1.5)+filt(noise(3.2), 130)*np.exp(-t*3)*2.4+filt(noise(3.2), [200, 1400], "band")*np.exp(-t*19)*1.5)*g, .001, .6)
def muffle(g=1.): t = film_t(.35); return fade((np.sin(2*np.pi*(52*t+1.5*(1-np.exp(-t*40))))*np.exp(-t*15)+filt(noise(.35), 420)*np.exp(-t*32)*1.2)*g, .002, .05)
def breath(d, up): t = film_t(d); n_ = filt(noise(d), [500 if up else 320, 2300 if up else 1500], "band"); return fade(n_*np.sin(np.pi*np.clip(t/d, 0, 1))**1.5*.14, .05, .08)
def warm(ms, d=2.6, g=1.):
    t = film_t(d); x = sum(np.sin(2*np.pi*hz(m)*h*t+rng.random()*6)/h**1.3*np.exp(-t*(.8+.5*h)) for m in ms for h in range(1, 8))/len(ms); x = fade(x*.42*g, .008, .4); return np.stack([x, np.roll(x, 190)], 1)

def key(at, g=1., pan=0): put("fx", at, clack(1.1, .95), 1.1*g, pan, .10); put("fx", at+.12, clack(.6, 1.15), .4*g, pan, .08)
def ding(at, ms, g=1.): put("music", at, warm(ms, 2.4, 1.1*g), 1., rev=.5)
def bell(at, m, g=1., d=1.4): t = film_t(d); put("fx", at, fade(sum(np.sin(2*np.pi*hz(m)*k*t)*np.exp(-t*(2.5+k*1.2))/k for k in (1, 2.76, 5.4))*.22*g, .001, .1), 1., 0, .35)
def hum(at, d, f=120, g=.05): t = film_t(d); put("fx", at, fade(np.sign(np.sin(2*np.pi*f*t))*g*.5+filt(noise(d), [90, 900], "band")*g, .05, .03), 1., .2, .1)
EV = {k: ([x-TM["start"] for x in v] if isinstance(v, list) else v-TM["start"]) for k, v in TM["ev"].items()}; globals().update(EV); Z = CUT["z"]; S0 = TM["start"]
def types(a, b, n_, g=.42, pan=0):
    r_ = np.random.default_rng(int(a*100))
    for k in range(n_): put("fx", a+(b-a)*(k+r_.uniform(0, .5))/n_, clack(.55, r_.uniform(.95, 1.25)), g*r_.uniform(.7, 1.1), pan+r_.uniform(-.08, .08), .06)
def sting(at):
    put("fx", at, clack(1.3, .6), .9, 0, .35); ding(at+.12, [38, 50, 57, 62, 66, 69], 1.25); [bell(at+.14+.07*k, m_, .30) for k, m_ in enumerate((74, 78, 81))]
def whoo(at, d=.5, g=.45): put("fx", at, whoosh(d, 250, 1200, .6, .9), g)
def bass(t0, t1, ms, step=.60, g=1.):
    for k in range(int((t1-t0)/step)):
        m_ = ms[k % len(ms)]; at = t0+k*step; t = film_t(.7); put("music", at, fade(sum(np.sin(2*np.pi*hz(m_)*h_*t)/h_**1.4*np.exp(-t*(3+h_)) for h_ in range(1, 7))*.55*g, .004, .1), .9, rev=.25); put("fx", at+step/2, fade(filt(noise(.12), 5000, "high")*np.exp(-film_t(.12)*28)*.12, .001, .02), .7*g, .3, .2)
def ceramic(at, g=1., pan=0, f=2150):
    t = film_t(.5); put("fx", at, fade(sum(np.sin(2*np.pi*f*k*t)*np.exp(-t*(16+9*k))/k for k in (1, 1.52, 2.31, 3.7))*.30*g, .001, .05), 1., pan, .18); put("fx", at, clack(.45*g, 1.9), .7, pan, .1)
def scrape(at, d, g=1., pan=0): t = film_t(d); n_ = filt(noise(d), [300, 2600], "band")*(.5+.5*np.sign(np.sin(2*np.pi*61*t)))*np.sin(np.pi*np.clip(t/d, 0, 1))**.6; put("fx", at, fade(n_*.30*g, .02, .03), 1., pan, .15)
def creak(at, d=.55, g=1.): t = film_t(d); put("fx", at, fade(np.sin(2*np.pi*np.cumsum(330+45*np.sin(t*11))/SR)*(.6+.4*np.sign(np.sin(2*np.pi*37*t)))*.045*g, .12, .2), .8, 0, .3)
if IDEA == "rooms":                                             # every room has its own rhythm until they share one
    CAM = (2.1, 4.1, 6.6, 15.5, 17.35, 17.9); bass(.05, 2.0, [38, 45, 50, 45], .30, .60)
    types(E1-.62, E1-.15, 4, .6); key(E1); ding(E1+.05, [62, 66, 69], .8); whoo(CAM[0]-.05)
    for k, d_ in enumerate((0, .34, .55, 1.02, 1.21)): t = film_t(.5); put("music", 2.42+d_*.8, fade(np.sin(2*np.pi*hz((41, 40, 47, 39, 46)[k])*t*(1+.02*np.sin(t*30)))*np.exp(-t*6)*.5, .004, .1), .9, .1, .2)      # a bar that has lost the beat
    types(E2-.62, E2-.15, 4, .6); key(E2); hum(E2+.10, .22, 150, .22); whoo(CAM[1]-.05); hum(4.5, E3-4.5, 100, .05)
    types(E3-.62, E3-.15, 4, .6); key(E3); put("fx", OUTL, clack(1.3, .4), 1., 0, .4); n1 = int(.9*SR); u = np.linspace(0, 1, n1); put("fx", OUTL+.02, fade(np.sin(2*np.pi*np.cumsum(190*(1-u)**1.6+24)/SR)*(1-u)*.5, .002, .1), 1., .1, .3)
    for d_ in (.62, .78): put("fx", OUTL+d_, tick(2600, .8), .8, -.1, .2)
    whoo(CAM[2]-.1, 1.0, .5); put("music", 6.9, swell([38, 50, 57], GO-6.9, 1.8, .05, 300, 1600, .7), .8, rev=.4); types(TYPE, GO-.18, 34, .40)
    put("fx", GO, clack(1.6, .55), 1.2, 0, .4); put("fx", GO, thud(1., 45), .9, 0, .3); put("fx", GO+.08, slide(.6), .9, 0, .3); put("fx", GO2, clack(1.5, .55), 1.1, .3, .4); put("fx", GO2, thud(1., 45), .9, .3, .3); put("fx", GO2+.05, slide(.6), .8, .4, .3)
    for at, g, pan in ((S2, 1., 0), (S3, 1.15, .4)): put("fx", at, thud(1.5*g, 38), 1.2, pan, .35); put("fx", at, clack(1.7, .45), 1.2*g, pan, .35)
    for d_, pan in ((0, 0), (.72, .4)): put("fx", TOOLS+d_, thud(1.2, 52), 1., pan, .25); put("fx", TOOLS+d_+.02, clack(1.1, .7), .9, pan, .25); ceramic(TOOLS+d_+.09, .5, pan)
    for d_, pan in ((0, 0), (.22, .4)): put("fx", DOTS+d_, thud(.7, 75), 1., pan, .25); bell(DOTS+d_+.03, 78 if pan else 74, .7, .8); put("fx", DOTS+d_+.10, muffle(.5), .7, pan)
    for d_, pan, m_ in ((0, 0, 81), (.10, .4, 86)): put("fx", AGENT+d_, thud(.35, 120), .9, pan, .2); bell(AGENT+d_+.02, m_, .45, .7)
    ding(TOOLS, [50, 57], 1.); ding(DOTS, [50, 57, 62, 66], 1.); bass(DOTS+.3, Z-1.7, [38, 45, 50, 45, 41, 48, 53, 48], .30, .55)
    types(ALL3-.62, ALL3-.15, 4, .75); key(ALL3, 1.5); key(ALL3+.012, 1.2, .4); key(ALL3+.024, 1.2, -.4); ding(ALL3+.06, [50, 57, 62, 66, 69, 74], 1.3)
    [whoo(x) for x in CAM[3:]]
    for at, m_ in zip(HATS, (74, 78, 81)): bell(at+.05, m_, .5, .9); put("fx", at, muffle(.3), .6)
    put("fx", HATS[2]+.05, breath(.4, True), .5); put("fx", HATS[2]+.56, thud(.75, 95), 1.3, .1, .15); put("fx", HATS[2]+.57, clack(.7, .9), .9, .1, .15); [put("fx", PAW+d_, muffle(.35), .55, .15) for d_ in (0, .24, .48)]; [put("fx", PAW+.55+d_, muffle(.45), .55, -.25) for d_ in (0, .26)]; HITS = [S2, S3, TOOLS, ALL3, Z]
elif IDEA == "day":                                             # the mugs are the drums
    b = [CUT[k] for k in ("d1", "d2", "d9", "d10", "d11")]; put("fx", .15, fade(filt(noise(.35), [500, 3500], "band")*np.repeat(np.random.default_rng(3).random(200), int(.35*SR)//200+1)[:int(.35*SR)]*.35, .02, .1), .8, .2, .1); put("music", .18, swell([62, 66, 69, 74, 78, 81], b[0]-.20, .5, .03, 1500, 7500, 1.3), 1., rev=.6)
    for at, g in zip(b[:3], (1, 1, 1.25)): put("fx", at, thud(1.3*g, 42), 1.1, 0, .35); put("fx", at, clack(1.4, .5), 1., 0, .3)
    bass(b[0]+.02, b[1], [38, 45, 50, 45], .27, .5); types(b[0]+.15, b[1]-.1, 12, .42, .1); bass(b[1]+.02, b[2], [41, 48, 53, 48], .24, .5)
    for i_, l_ in enumerate((.12, .38, .60, .78, .93, 1.05, 1.15, 1.23, 1.30, 1.44)): ceramic(b[1]+l_, .85+.04*i_, .3-.05*(i_ % 4), 1650+95*i_); ceramic(b[1]+l_+.10, .25, .3, 1850+95*i_)
    hum(b[2]+.1, b[3]-b[2]-.12, 100, .06)                       # day nine: no music left
    for d_ in (.02, .23, .44, .64): ceramic(MUGFALL-.74+d_, .22, -.15, 2500)
    m1 = MUGFALL+.39; ceramic(m1, 1.7, -.1, 1850); ceramic(m1+.14, .8, -.05, 2050); ceramic(m1+.24, .4, 0, 2200)
    put("fx", b[3], clack(.8, .9), .7); types(UT, UE-.15, 30, .45, .1); key(UE, 1.4); [put("fx", UE+.18+.17*k, tick(1300+200*k, .6), .7, .1, .05) for k in range(3)]
    ding(b[4], [50, 57, 62, 66, 69, 74], 1.3); bass(b[4]+.02, SIP-.02, [38, 45, 50, 45], .27, .45); ceramic(PICK, .35, -.1, 2100); t = film_t(.28); put("fx", SIP, fade(filt(noise(.28), [1400, 5200], "band")*(t/.28)**1.5*(1-np.clip((t-.24)/.04, 0, 1))*.30, .02, .02), 1., -.1, .08); put("fx", SIP+.34, breath(.22, True), .8); ceramic(Z-.02, .7, 0, 1900); HITS = [*b[:3], b[4], Z]
else:                                                           # sparse: a bass, a lamp, a silence
    bass(.1, CUT["n4"]-.25, [38, 41, 45, 44, 38, 36, 41, 45], .60); [creak(x) for x in (.4, 1.75)]
    bass(CUT["n5"]+.1, CUT["n7"]-.1, [38, 41, 45, 44], .60, .7)
    put("fx", CUT["n4"], boom(.6), .8, 0, .4); put("fx", CUT["n4"]+.02, clack(1.5, .6), .8, 0, .3)
    types(UT, UE-.15, 30, .42, .3); key(UE, 1.4, .3); [put("fx", UE+.18+.17*k, tick(1300+200*k, .6), .7, .3, .05) for k in range(3)]; ding(UE+.62, [50, 57, 62, 66], .9); creak(10.05, .4); put("fx", LAND_, thud(.8, 72), 1.1, -.15, .25); put("fx", LAND_, clack(1.2, .7), 1., -.15, .2)
    scrape(SLIDE-.30, .30, 1.6, -.2); put("fx", SLIDE, thud(.9, 70), 1.1, -.2, .2); put("fx", SLIDE, clack(1.2, .7), 1., -.2, .2); [(scrape(SLIDE+x-.24, .24, 1.2, pn), put("fx", SLIDE+x, thud(.7, 85), 1., pn, .2), put("fx", SLIDE+x, clack(1.1, .8), 1., pn, .2)) for x, pn in ((.55, -.5), (.80, .5))]; put("fx", SLIDE+.24, muffle(.7), 1.); put("fx", CLICK, clack(1.2, .6), 1., 0, .3); HITS = [CUT["n4"], UE, SLIDE, Z]
put("music", 0, drone(DUR, 49, .08), .9); sting(Z)
i = src.index("# ---- voice"); tail = src[i:].replace("\r", "").replace("VOICE.items()", "SAY.items()"); k1 = tail.index("hits_ = ["); k2 = tail.index("\n", k1); tail = tail[:k1]+"hits_ = HITS"+tail[k2:]
tail = tail.replace("HERE/f\"voice", "ROOT/f\"voice").replace("out/mix.wav", "out/film-{IDEA}.wav").replace("out/mix-no-voice.wav", "out/film-{IDEA}-no-voice.wav").replace("(HERE/\"out\")", "(ROOT/\"out\")").replace("HERE/", "ROOT/")
exec(compile(tail.replace("names[name]", "names.get(name)").replace("{IDEA}", IDEA), "s2", "exec"))
