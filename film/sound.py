"""Score, effects and voice, all placed from cues.py. Writes out/mix.wav and out/mix-no-voice.wav."""
import math, re, subprocess, sys
from pathlib import Path
import numpy as np, soundfile as sf
from scipy.ndimage import maximum_filter1d
from scipy.signal import butter, sosfilt, fftconvolve, resample_poly
import cues, flat
from cues import T, MOON, VOICE, END
SR = 48000; N = int(END*SR); HERE = Path(__file__).resolve().parent; rng = np.random.default_rng(12)
bus = {k: np.zeros((N, 2)) for k in ("music", "fx", "voice")}; send = np.zeros((N, 2))
def tt(d): return np.arange(int(d*SR))/SR
def hz(m): return 440*2**((m-69)/12)
def put(b, t, x, g=1., pan=0., rev=0.):
    i = int(round(t*SR)); 
    if i < 0 or i >= N: return
    if x.ndim == 1: x = np.stack([x*math.sqrt((1-pan)/2), x*math.sqrt((1+pan)/2)], 1)*1.2
    x = x[:N-i]*g; bus[b][i:i+len(x)] += x
    if rev: send[i:i+len(x)] += x*rev
def filt(x, f, kind="low", order=2): return sosfilt(butter(order, np.array(f)/(SR/2), kind, output="sos"), x, axis=0)
def noise(d): return rng.standard_normal(int(d*SR))
def fade(x, a=.002, r=.01):
    k = max(1, int(a*SR)); q = max(1, int(r*SR)); x = x.copy(); x[:k] *= np.linspace(0, 1, k); x[-q:] *= np.linspace(1, 0, q); return x

# ---- instruments
def mallet(m, d=1.1, bright=1.):
    t = tt(d); f = hz(m)
    return fade((np.sin(2*np.pi*f*t+.9*bright*np.exp(-t*22)*np.sin(2*np.pi*f*3.99*t))*np.exp(-t*4.6)+.30*np.sin(2*np.pi*f*2*t)*np.exp(-t*8)+.10*bright*np.sin(2*np.pi*f*5.4*t)*np.exp(-t*30))*.5)
def bass(m, d=.42):
    t = tt(d); f = hz(m); x = sum(np.sin(2*np.pi*f*k*t+k*.3)/k**1.05*np.exp(-t*(3+2.6*k)) for k in range(1, 14)); return fade(np.tanh(1.5*x)*.52, .003, .04)
def pluck(m, d=.5):
    t = tt(d); f = hz(m); return fade(sum(np.sin(2*np.pi*f*k*t)/k*np.exp(-t*(6+3.3*k)) for k in (1, 2, 3, 4, 5, 7, 9))*.36, .001, .05)
def pad(ms, d, cut=900, a=.8, r=1.2):
    t = tt(d); L = np.zeros(len(t)); R = np.zeros(len(t))
    for m in ms:
        for det, w in ((-.07, .85), (.0, .5), (.08, .15)):
            f = hz(m+det); x = sum(np.sin(2*np.pi*f*k*t+rng.random()*6)/k for k in range(1, 9)); L += x*w; R += x*(1-w)
    e = np.minimum(1, t/a)*np.minimum(1, (d-t)/r); x = np.stack([L, R], 1)*(e*(1+.06*np.sin(2*np.pi*.23*t)))[:, None]/len(ms); return filt(x, cut)*.30
def kick(g=1., f0=140, f1=46, d=.36): t = tt(d); return fade(np.sin(2*np.pi*(f1*t+(f0-f1)/38*(1-np.exp(-t*38))))*np.exp(-t*9)*g, .0008)
def hat(d=.05): return fade(filt(noise(d), 7500, "high")*np.exp(-tt(d)*70)*.35, .0005)
def rim(): t = tt(.09); return fade((np.sin(2*np.pi*1750*t)*.5+np.sin(2*np.pi*820*t))*np.exp(-t*75)*.5+filt(noise(.09), [1500, 5200], "band")*np.exp(-t*90)*.6, .0005)
def clap(): 
    x = np.zeros(int(.3*SR)); n = filt(noise(.3), [900, 4200], "band"); t = tt(.3)
    for o in (0, .011, .023): k = int(o*SR); x[k:] += (n*np.exp(-t*(120 if o < .02 else 17)))[:len(x)-k]
    return fade(x*.55)
def clack(g=1., tone=1.):
    """A key bottoming out: the stem, then the plate."""
    d = .11; t = tt(d); x = filt(noise(d), [1700*tone, 6200*tone], "band")*np.exp(-t*170)*1.1+filt(noise(d), [350*tone, 1100*tone], "band")*np.exp(-t*60)*1.5
    k = int(.019*SR); y = x.copy(); y[k:] += .35*x[:-k]; return fade(y*g*.7, .0004)
def thud(g=1., f=46): t = tt(.9); return fade((np.sin(2*np.pi*(f*t+3.4*(1-np.exp(-t*30))))*np.exp(-t*5.5)+filt(noise(.9), 240)*np.exp(-t*16)*2.0)*g*.95, .001, .1)
def whoosh(d, f0, f1, peak=.7, g=1.):
    n = int(d*SR); u = np.linspace(0, 1, n); bands = 7; x = np.zeros(n); src = rng.standard_normal(n); c = np.log(f0)+(np.log(f1)-np.log(f0))*u
    for k in range(bands):
        f = np.exp(np.log(min(f0, f1)*.8)+(np.log(max(f0, f1)*1.2)-np.log(min(f0, f1)*.8))*k/(bands-1)); f = min(f, 15000)
        x += filt(src, [f*.72, min(f*1.4, 20000)], "band")*np.exp(-((c-np.log(f))/.45)**2)
    e = np.where(u < peak, (u/peak)**2.2, np.exp(-(u-peak)/(1-peak)*4.2)); return fade(x*e*g*.6, .004, .03)
def slide(d=.13): t = tt(d); return fade(filt(noise(d), [700, 2600], "band")*np.sin(np.pi*t/d)*.55)
def tick(f=2600, g=1.): t = tt(.035); return fade((np.sin(2*np.pi*f*t)*.5+filt(noise(.035), 4000, "high")*.4)*np.exp(-t*160)*g, .0004)

def timp(m, g=1., d=1.6): t = tt(d); f = hz(m); return fade((np.sin(2*np.pi*f*t*(1+.02*np.exp(-t*20)))+.5*np.sin(2*np.pi*f*1.5*t)*np.exp(-t*3)+.3*np.sin(2*np.pi*f*1.99*t)*np.exp(-t*5))*np.exp(-t*2.6)*g*.6+filt(noise(d), 500)*np.exp(-t*30)*g*.5, .001, .2)
def brass(ms, d, a=.25, bright=1.):
    t = tt(d); x = np.zeros(len(t)); e = np.minimum(1, t/a)
    for m in ms:
        for det in (-.05, .04): x += sum(np.sin(2*np.pi*hz(m+det)*k*t+rng.random()*6)/k*np.minimum(1, (e*bright*9/k)**2) for k in range(1, 12))
    return fade(x/len(ms)*e*.20, .01, .08)
def meow(f0, f1, f2, d, g=1.):
    """Small and unimpressed."""
    n = int(d*SR); u = np.linspace(0, 1, n); f = np.interp(u, (0, .35, 1), (f0, f1, f2))*(1+.012*np.sin(2*np.pi*7*u*d)); ph = 2*np.pi*np.cumsum(f)/SR
    x = sum(np.sin(ph*k)*np.exp(-((f*k-1300-700*np.sin(np.pi*u))/900)**2)/k**.4 for k in range(1, 9)); return fade(x*np.sin(np.pi*u)**.7*.16*g, .02, .06)
def wood(g=1., f=190): t = tt(.25); return fade((np.sin(2*np.pi*f*t)*np.exp(-t*26)+.6*np.sin(2*np.pi*f*2.7*t)*np.exp(-t*42)+filt(noise(.25), [250, 1400], "band")*np.exp(-t*50)*.8)*g*.6, .0005)
def metal(f, g=1., d=.5): t = tt(d); return fade(sum(np.sin(2*np.pi*f*r*t+r)*np.exp(-t*(9+5*r))/(1+.5*k) for k, r in enumerate((1, 1.51, 2.27, 2.93, 4.1, 5.4)))*.22*g+filt(noise(d), 3500, "high")*np.exp(-t*140)*.25*g, .0005, .05)
def zipper(d, g=1.):
    x = np.zeros(int((d+.05)*SR)); k = np.cumsum(np.linspace(.021, .011, 60)); k = k[k < d]
    for i, a in enumerate(k): c = tick(1500+34*i, .9); j = int(a*SR); x[j:j+len(c)] += c[:len(x)-j]
    return x*g
def drawer(d, g=1., out=True):
    """Runners, then the latch."""
    n = int(d*SR); u = np.linspace(0, 1, n); a = filt(noise(d), [140, 520], "band")*(.4+.6*np.abs(np.sin(2*np.pi*31*u*d)))*np.sin(np.pi*u**(.6 if out else 1.6))*1.1
    x = np.concatenate([a, np.zeros(int(.3*SR))]); c = wood(1.3, 115); x[n:n+len(c)] += c; m = metal(620, .5, .25); x[n:n+len(m)] += m; return fade(x*g, .02, .02)
def grunt(g=1.): return meow(210, 250, 170, .15, 1.2*g)
def scrape(d, g=1.): t = tt(d); return fade(filt(noise(d), [240, 900], "band")*(.5+.5*np.sin(2*np.pi*17*t))**2*g*.4, .03, .05)

# ---- the squares: n spaces, n notes
SCALE = [62, 69, 74, 76, 77, 81, 84, 86]
def cell(t, i, g=1., pan=0., oct=0): put("fx", t, mallet(SCALE[i % 8]+oct, 1.3), .44*g, pan, .5); put("fx", t, clack(.6, 1.1), .5*g, pan, .10)

# the descent: everything the orchestra has
M = MOON; to = M["touch"]
for t, ms, d in ((.0, (38, 45), 5.0), (1.0, (50, 57), 4.0), (2.0, (57, 62), 3.0), (2.75, (62, 65), 2.25), (3.5, (66, 69), 1.5), (4.25, (69, 74, 78), .75)):
    put("music", t, brass(ms, min(d, to-.034-t), .5, .55+.12*t), .30+.07*t, 0, .5)
put("music", 0, pad([26, 38, 45, 50], to-.034, 500, 1.5, .03), 1.0, rev=.3)
for t, g in ((.5, .6), (1.0, .7), (2.0, .75), (2.5, .85), (3.0, .9), (3.5, 1.), (4.0, 1.)): put("music", t, timp(38 if t % 1 else 33, g), .75, -.2, .4)
for i in range(26): put("music", 3.95+i*.04, timp(38, .10+.036*i, .3), .7, -.2, .3)
put("fx", M["boots"]-.1, whoosh(.5, 120, 500, .5), .35); put("music", M["boots"], timp(26, 1.1, 2.), .9, 0, .5)
# ... for this
put("fx", to, clack(.75, .95), 1., -.2, .02); put("fx", to+.04, mallet(62, .5), .16, .1, .05)
put("fx", to+.95, meow(330, 420, 300, .22), .5, -.2, .1)
hp = M["hop"]; put("fx", hp-.34, whoosh(.24, 900, 400, .3), .14, -.3); put("fx", hp, clack(.9, .85), 1., -.25, .08); put("fx", hp+.02, slide(.12), .4, .1); put("fx", hp+.05, mallet(69, 1.1), .36, .1, .35)
# title
ti = M["title"]; put("fx", ti-.20, whoosh(.21, 300, 4200, .96), .55); put("fx", ti, thud(1.4, 41), 1.25, 0, .4); put("fx", ti, clap(), .7, 0, .5); put("music", ti, brass((38, 50, 57, 62, 69), .9, .01, 1.), .6, 0, .6)
for i, h in enumerate((.24, .52)): put("fx", ti+h, clack(1.2, .7), 1., -.1+.2*i, .2); put("fx", ti+h, mallet((74, 81)[i], 1.3), .42, -.1+.2*i, .5); put("fx", ti+h, thud(.6, 58), .7)
put("fx", M["laptop"]-.26, whoosh(.36, 700, 2600, .7), .3)
# three machines
def boing(t, g=1.): x = tt(.8); put("fx", t, fade(np.sin(2*np.pi*(150*x+9*np.exp(-x*5)*np.sin(2*np.pi*8.5*x)))*np.exp(-x*5.5)*.5, .002, .1), .5*g, .3, .3)
put("fx", M["laptop"]+.12, whoosh(.2, 300, 1200, .8), .25, .3); put("fx", M["laptop"]+.30, wood(1., 150), .8, .3, .2); boing(M["laptop"]+.30)
put("fx", M["laptop"]+2.3, meow(360, 430, 380, .13), .25, -.4)
for n_ in ("desktop", "server"): put("fx", M[n_]-.16, whoosh(.44, 500, 2200, .5), .5, rev=.1)
for i, h in enumerate(M["four"]): put("fx", h, thud(.6, 60), .7, -.2); cell(h+.03, i+2, 1.15, .1)
put("fx", M["server"]+.22, clack(.7, .6), .6, -.3); put("fx", M["server"]+.50, meow(300, 240, 170, .34), .34, -.3)
for i in range(2): put("fx", M["server"]+.80+i*.52, fade(filt(noise(.42), [180, 620], "band")*np.sin(np.pi*tt(.42)/.42)**1.5*(1+.8*np.sin(2*np.pi*27*tt(.42)))*.35, .02, .05), .55, -.35)      # snoring
for i, h in enumerate(M["eight"]): cell(h, i+2, .85, .2+i*.08)
put("fx", M["wake"], tick(1500), .5, -.3); put("fx", M["wake"]+.05, meow(300, 360, 260, .16), .35, -.3)
put("fx", M["dive"]+.05, whoosh(.66, 260, 2600, .85), .5, rev=.2); put("fx", T["cut"], clack(1, .8), .5)
# every file
put("fx", T["cut"]+.05, whoosh(.6, 1800, 500, .4), .26)
for k in (0, 1): put("fx", T["cut"]+.42+k*.12, rim(), .5, -.3+.3*k, .1)
for i in range(13): put("fx", T["cut"]+.62+i/40, clack(.3, 1.3), .36, -.4+i*.02)
put("fx", T["wall"], whoosh(2.4, 200, 5200, .88), .42, rev=.25)
tl = sorted(T["wall"]+.18+math.hypot(q["i"], q["j"]*.8)*.10 for q in flat.TILES)
for t in tl: put("fx", t, tick(rng.uniform(1500, 3600), .5), .22, rng.uniform(-.8, .8), .2)
for q in flat.TILES:
    for at, _, v in q["ev"]:
        t = T["wall"]+.5+at
        if t < T["fall"]: put("fx", t, pluck(SCALE[v % 8]+12, .25), .035, cues.BEAT*q["i"]/2.5 % .9, .5)
# the rain and the logo
put("fx", T["fall"], whoosh(.9, 2600, 160, .15), .55, rev=.3)
for _ in range(110): t = T["fall"]+rng.uniform(.02, .85); put("fx", t, tick(3400-2200*(t-T["fall"]), .6), .20, rng.uniform(-.9, .9), .3)
for k, h in enumerate(flat.LAND):
    put("fx", h, thud(.9+.1*k), .95, 0, .25); put("fx", h, clack(1, .7+.12*k), .8, 0, .2)
    for m in ((50, 57), (57, 62, 65), (62, 69, 74))[k]: put("fx", h, mallet(m, 1.4), .26, 0, .5)
put("fx", T["word"]-.03, whoosh(.45, 500, 2400, .5), .36, .2)
# rig.ts
put("fx", T["rigts"]-.03, whoosh(.65, 2000, 380, .3), .32)
for i in range(4): put("fx", T["rigts"]+.16+i*.05, rim(), .22, -.2)
for k, h in enumerate(flat.C_HITS):
    cell(h+.01, 0, .95, -.35); cell(h+.07, 1, .95, -.30)
    for i in range(20 if k else 36): put("fx", h+.05+i/62, clack(.2, 1.3+.3*rng.random()), .26, -.25+i*.02)
o = T["two_open"]; put("fx", o-.22, tick(1900), .4, .3); put("fx", o, whoosh(.26, 700, 1900, .6), .22, .2); put("fx", o+.22, rim(), .5, .2, .1)
put("fx", o+.55, clack(1.2, .7), .95, .3, .2); put("fx", o+.55, mallet(74, 1.2), .34, .2, .5); put("fx", o+.62, mallet(81, 1.2), .30, .35, .5); put("fx", T["two_close"], whoosh(.24, 1900, 700, .4), .18, .2)
put("fx", T["repo"], whoosh(.46, 300, 2600, .92), .45); put("fx", flat.G_H, thud(.8, 55), .9, 0, .3); put("fx", flat.G_H, clack(1.1, .7), .8, 0, .3); put("fx", flat.G_H+.02, mallet(74, 1.4), .32, 0, .6)
put("fx", T["apply"]-.35, whoosh(.45, 1800, 500, .4), .22)
# apply
for i, h in enumerate(flat.TYPE): put("fx", h, clack(.8, rng.uniform(.95, 1.25)), .72, -.35+i*.05, .06)
E_ = T["enter"]; put("fx", E_, clack(1.4, .55), 1.2, 0, .3); put("fx", E_, thud(1.1, 50), 1., 0, .3); put("fx", E_+.02, whoosh(.42, 2600, 300, .4), .42)
put("fx", E_+.42, rim(), .6, -.6, .3); put("fx", E_+.45, whoosh(.85, 300, 1900, .85), .20, -.4)
for k, h in enumerate(flat.SN):
    put("fx", h, thud(.8+.1*k, 52), .95, 0, .25); put("fx", h, clack(1.2, .7), .95, -.1, .25); cell(h, 0, 1.1, -.1); cell(h+.05, 1, 1.1, .1)
    for i in range((0, 2, 6)[k]): put("fx", h+.02+i*.018, pluck(SCALE[(i+2) % 8]+12, .3), .24, -.2+i*.1, .5); put("fx", h+.3+i*.06, tick(1500+i*200), .2, .2)
put("fx", T["flood"]-.42, whoosh(.55, 200, 4200, .93), .75); put("fx", T["two"]-.02, thud(1.2, 44), 1.1, 0, .3); put("fx", T["two"], clap(), .5, 0, .4)
put("fx", T["two"]+.95, thud(.9, 49), .8, 0, .3); 
# the card, the cat, the words
D, B, A_, S_ = T["dot"], T["tools"], T["agents"], T["secrets"]
put("fx", D-.50, whoosh(.34, 2200, 700, .4), .22); put("fx", D-.17, wood(1.1, 120), .9, -.2, .2); put("fx", D-.05, grunt(), .6, .3); put("fx", D-.02, wood(.8, 240), .7, .3); put("fx", D+.0, scrape(.42, 2.2), 1., -.2, .1)
put("fx", D+.98, thud(.9, 48), .6, -.7, .5); put("fx", D+.99, wood(1.4, 95), .7, -.7, .5); put("fx", D+1.08, wood(.7, 130), .4, -.7, .4)
put("fx", D+.52, meow(400, 520, 360, .17), .42, .5, .1)
for i in range(8): put("fx", D+.34+i*.045+.26, wood(.8, 210+14*i), .42, -.5+i*.09, .08)
put("fx", B+.13, whoosh(.16, 1500, 500, .5), .25, .5); put("fx", B+.18, meow(520, 610, 420, .10), .30, .5)
for i in range(5): put("fx", B+.36+i*.022, metal(380+70*i, .9), .5, -.5+i*.18, .2)
for q in range(2):
    for i in range(5): put("fx", B+.18+i*(.045+.01*q)+q*.24, metal(900+90*i+160*q, .7, .22), .55, -.5+i*.18, .12); put("fx", B+.15+i*(.045+.01*q)+q*.24, tick(3200), .5, -.5+i*.18)
L1, L2 = A_+.30, A_+1.12                                                 # two words come down, heavy
for at, g, m in ((L1, 1.35, 38), (L2, 1.0, 45)):
    n_ = int(.42*SR); put("fx", at-.42, fade(np.sin(2*np.pi*np.cumsum(np.linspace(900, 170, n_))/SR)*np.linspace(.02, .13, n_), .02, .01), .7, -.2, .2)
    put("fx", at, thud(g*1.3, m), 1.15, -.15, .3); put("fx", at+.005, wood(1.3*g, 95), .9, -.2, .2); put("fx", at+.03, metal(170, .5*g, .5), .5, -.6, .25)
    for i in range(9): put("fx", at+.10+i*.045+rng.uniform(0, .03), tick(rng.uniform(500, 1400), .5), .35*g, rng.uniform(-.8, .6), .1)
put("fx", L1+.04, meow(480, 820, 620, .20), .5, .5, .1); put("fx", L2+.05, meow(430, 640, 520, .13), .38, .5, .1); put("fx", L1+.63, thud(.35, 80), .5, .5, .1); put("fx", L2+.42, thud(.3, 80), .45, .5, .1)
put("fx", flat.SB(6)-.02, zipper(.46), .75, -.1, .08); put("fx", S_+.30, meow(380, 420, 400, .12), .22, .3); put("fx", S_+.72, meow(420, 560, 500, .10), .35, .4); put("fx", S_+1.52, meow(340, 330, 240, .24), .34, .5, .1)
Y0 = T["sync"]; put("fx", Y0-.62, slide(.16), .5, -.3); put("fx", Y0-.42, tick(700), .5, .5); put("fx", Y0-.37, meow(520, 700, 640, .12), .42, .5, .1); put("fx", Y0-.22, fade(np.sin(2*np.pi*np.cumsum(np.linspace(1250, 260, int(.42*SR)))/SR)*.16, .01, .05), .8, .5, .3); put("fx", Y0+.32, thud(.5, 60), .5, .5, .5)
for i in range(7): put("fx", Y0+.38+i*.022, mallet(74+(0, 2, 4, 7, 9, 12, 14)[i], .5), .20, -.4+i*.12, .4)
put("fx", Y0+.12, clack(1., .7), .5, 0, .2)
# sync
for k in range(3): put("fx", T["sync"]+.22+k*.06, rim(), .35, -.6+k*.6)
for i in range(9): put("fx", T["edit"]+.12+i*.045, clack(.6, 1.2), .5, -.55)
for a0, a1 in flat.ORB:
    for i in range(12): put("fx", a0+(a1-a0)*(i+.5)/12, tick(1500 if i % 2 else 1100, 1.3), .55, .5*math.sin(i*math.pi/6), .15)
for t0, p, m in ((T["up"], -.5, 74), (T["down"], .4, 69)): put("fx", t0, mallet(m+12, 1.2), .30, 0, .5); put("fx", t0, whoosh(.32, 700, 2400, .8), .25, p)
put("fx", T["up"]-.02, mallet(93, 1.6), .22, 0, .7); put("fx", T["up"]+.30, thud(.6, 58), .8); put("fx", T["up"]+.30, clack(1), .7); cell(T["down"]+.34, 0, .9, 0); cell(T["down"]+.43, 1, .9, .6); put("fx", T["down"]+.34, thud(.6, 56), .8)
# the ledge
S, P_, Q, Y, U, Z = T["file"], T["push"], T["ask"], T["yes"], T["undo"], T["restore"]
put("fx", S-.40, whoosh(.42, 1600, 380, .4), .26); put("fx", S+.28, wood(1.3, 130), .95, 0, .15); put("fx", S+.95, whoosh(.4, 900, 400, .4), .2)
put("fx", P_+.18, scrape(Q-P_-.10, 1.1), .75, -.1, .05)
for i in range(18): put("fx", Q+i/46, clack(.3, 1.35), .36, -.2+i*.02)
put("fx", Q+.45, meow(330, 300, 280, .16), .32, -.6)
put("fx", Y, clack(1.5, .7), 1.2, .2, .15); put("fx", Y+.08, scrape(.16, 1.6), .9); put("fx", Y+.26, drawer(.50, 1.), .8, .3, .1)
put("fx", Y+.76, wood(1.6, 105), 1.1, .35, .3); put("fx", Y+.76, thud(.7, 60), .8, .3); put("fx", Y+.68, wood(1.2, 150), .8, -.1, .2); cell(Y+.74, 0, 1, 0); cell(Y+.80, 1, 1, .1); put("fx", Y+.78, meow(480, 640, 520, .14), .4, -.6)
put("fx", U+.35, tick(1700), .4)
for i in range(16): put("fx", U+.72+i*.46/16, clack(.55, 1.15), .52, .3-i*.03)
put("fx", U+1.10, whoosh(.36, 400, 1700, .7), .3); put("fx", Z, drawer(.50, 1., False), .75, .2, .1); put("fx", Z+.52, wood(1.5, 130), 1., 0, .2)
for i in range(4): cell(Z+.54+i*.07, i, .85, -.2+i*.13)
for i in range(3): put("fx", Z+.94+i*.18, wood(.5, 300), .4, -.4)
# why, me
put("fx", T["why"]-.32, whoosh(.36, 500, 1700, .6), .14)
for i in range(24): put("fx", T["why"]+.10+i/30, clack(.6, rng.uniform(1, 1.25)), .5, -.4+i*.03)
put("fx", T["why"]+1.2, clack(1.2, .6), .8, 0, .1); put("fx", T["why"]+1.35, whoosh(.28, 900, 2600, .8), .22); put("fx", T["why"]+1.6, mallet(74, .8), .26, 0, .4)
put("fx", T["me"]-.10, metal(240, .6, .3), .5, 0, .2); put("fx", T["me"]+.13, clack(1.2, .5), .7, 0, .2); put("fx", T["me"]+.24, tick(1400), .4, .4); put("fx", T["me"]+.68, thud(1.2, 43), 1.05, -.3, .35); put("fx", T["me"]+1.34, meow(300, 270, 200, .42), .55, .5, .15)
# banner
S0 = T["stack"]; put("fx", S0+.26, metal(130, 1.8, 1.4), 1., 0, .4); put("fx", S0+.26, thud(1.3, 40), 1.1, 0, .3); put("fx", S0+.31, metal(178, .8, .9), .6, 0, .4)
put("fx", S0+1.34, drawer(.30, 1.), .9, 0, .15)
for i in range(11): put("fx", S0+1.50+i*.018, wood(.6, 260), .26, -.5+i*.1, .1)
put("fx", T["win"]-.46, drawer(.46, .9, False), .7, .1, .1)
for k, h in enumerate(flat.R_HIT): put("fx", h, thud(.9+.18*k, 58-6*k), 1., .1, .25); put("fx", h, clack(1.2+.1*k, .72-.12*k), .95, .1, .2); put("fx", h, metal(300-55*k, .7+.15*k, .5), .5, .1, .3); cell(h, k, .8, .4)
J = flat.R_HIT[2]+.25; put("fx", J, rim(), .6, .1, .3); put("fx", J+.05, whoosh(.3, 400, 1700, .8), .2, .2); put("fx", J+.42, clack(.9), .6, 0)
put("fx", flat.CAT_HIT, thud(.6, 70), .8, .5, .2)
t_ = tt(.42); f_ = 620+260*np.sin(np.pi*t_/.42)**.7; put("fx", flat.CAT_HIT+.03, fade(sum(np.sin(2*np.pi*np.cumsum(f_)/SR*k)/k**1.3 for k in (1, 2, 3, 4))*np.sin(np.pi*t_/.42)**.6*.16, .02, .08), .55, .5, .4)   # a small mrrp
for i in range(16): put("fx", T["brand"]+.02*i, tick(1800+90*i), .22, -.7, .1)
put("fx", T["brand"]+.10, whoosh(.4, 500, 1900, .4), .24, -.5)
for i in range(27): put("fx", T["url"]+i/46, clack(.25, 1.3), .30, -.6+i*.01)
# Houston
def quindar(t, f, g=.13): x = tt(.25); put("fx", t, fade(np.sin(2*np.pi*f*x), .004, .006), g)
EN = MOON["end"]; quindar(EN-.48, 2525); quindar(VOICE["houston"]+2.35, 2475, .10); hb = cues.MOON["tab"]
put("music", EN-.15, pad([38, 45, 50, 57], END-EN+.15, 480, .5, 1.0), .80, rev=.5); put("fx", MOON["end"]-.42, whoosh(.46, 300, 3000, .92), .4)
d = 2.5; n_ = filt(noise(d), [500, 3000], "band")*.018; put("fx", EN-.23, fade(n_, .01, .05))
put("fx", MOON["tabwide"]-.1, whoosh(.35, 300, 1500, .5), .18); put("fx", hb-.80, whoosh(.55, 1100, 260, .25), .24, -.3)
put("fx", hb, thud(1.4, 42), 1.25, -.2, .4); put("fx", hb, clack(1.5, .5), 1.4, -.2, .4)
for i in range(8): cell(hb+.02+i*.022, i, .85, -.3+i*.14)
for i in range(6): put("fx", hb+.17+i*.02, fade(np.sin(2*np.pi*np.cumsum(np.linspace(500+90*i, 1500+260*i, int(.9*SR)))/SR)*np.exp(-tt(.9)*3.2)*.18, .004, .1), .30, .3+.1*i, .7)
put("fx", hb+.12, whoosh(.8, 500, 4800, .25), .5, .5, .4)
fl = tt(.95); put("fx", hb+1.20, fade(np.sin(2*np.pi*np.cumsum(np.linspace(1500, 520, len(fl)))/SR)*np.linspace(.2, 1, len(fl))*.09, .1, .01), .7, -.1, .4)
for k, q in enumerate((0, .26, .52)): put("fx", hb+2.15+q, mallet(86-2*k, .7), .34/(1+1.6*k), -.1, .5); put("fx", hb+2.15+q, tick(2400), .6/(1+2*k), -.1)
put("fx", hb+2.42, meow(320, 300, 230, .22), .30, -.1, .1); quindar(END-.55, 2475, .08)

# ---- groove, 120 to the minute, on the same grid as the cuts
PROG = [(38, (62, 65, 69, 72)), (34, (62, 65, 69, 70)), (41, (60, 65, 69, 72)), (36, (60, 64, 67, 74))]
def groove(t0, t1, kicks=1., hats=1., bs=1., arp=0., pads=.0, claps=0., start=0):
    b = 0; t = t0
    while t < t1-.01:
        root, ch = PROG[((b//4)+start) % 4]; s = b % 4
        if pads and s == 0: put("music", t, pad([root+12, *ch], min(2.5, t1-t+.4), 1100, .06, .5), pads, rev=.3)
        if kicks and s in (0, 2): put("music", t, kick(1), .60*kicks)
        if kicks and s == 3: put("music", t+.375, kick(.7), .36*kicks)
        if claps and s in (1, 3): put("music", t, clap(), .34*claps, 0, .25)
        for q in range(4):
            if hats and (q % 2 == 0 or rng.random() < .35): put("music", t+q*.125+(.012 if q % 2 else 0), hat(.05 if q != 2 else .09), hats*(.24 if q == 2 else .13), .25)
            pat = ((1, 0, 0, 1), (0, 0, 1, 0), (1, 0, 0, 0), (0, 1, 1, 0))[s][q]
            if bs and pat: put("music", t+q*.125, bass(root+(12 if (s, q) == (3, 2) else 0)), .50*bs)
            if arp and t+q*.125 < t1-.05: put("music", t+q*.125, pluck(ch[(b*4+q*3) % 4]+12, .35), .12*arp, .55*(-1)**q, .45)
        b += 1; t += .5
groove(10.5, 11.5, 1, 1, 1, 0, .8, 1); groove(12.0, 17.0, .75, .8, .75); groove(17.0, 18.5, 0, .35, .5, 0, .2); groove(19.0, 20.0, 0, .3, .5)
groove(20.5, 24.0, .9, 1.2, .9, .7, .5, 0, 1); groove(26.0, 27.5, 1, 1, 1, .8, .8, 1); groove(27.5, 34.5, .8, .9, .9, .55, .35, .6, 1); groove(34.5, 36.5, .8, .7, .9, 0, .2, 0)
put("music", 36.5, pad([50, 57, 62], 3.9, 700, .3, .3), .55, rev=.3); groove(39.5, 40.0, 0, 1.2, 0)
groove(40.5, 42.5, 1.05, 1.1, 1.05, .9, .85, 1); groove(44.0, 49.0, .85, .9, 1, .5, .4, .7, 1); groove(49.5, 50.0, .8, .9, .9); groove(51.0, 52.0, .8, .9, .9, .4, .3, .7, 3)
groove(52.0, 57.0, .75, .9, .9, .6, .55, 0, 1); groove(57.5, 59.0, 0, .4, .7); groove(61.5, 63.0, .95, 1, 1, .5, .5, .8); groove(63.0, 64.5, 0, .5, .8, 0, .2, 0, 3); groove(65.0, 66.5, .9, .9, 1, .4, .5, .8, 2)
groove(66.5, 69.5, 0, .5, .75, 0, .2); groove(73.5, 80.5, 1.05, 1.1, 1.05, 1., .95, 1)
put("music", 80.5, pad([38, 50, 57, 62, 66, 69], 1.4, 1300, .02, 1.1), 1., rev=.6); put("music", 80.5, kick(1.1), .8)

# ---- voice
names = {n: w for n, w, _ in __import__("speak").LINES}
def say(name, at):
    x, r = sf.read(HERE/f"voice/{name}.wav"); x = x.mean(1) if x.ndim > 1 else x
    x = resample_poly(x, SR//math.gcd(SR, r), r//math.gcd(SR, r)); x = filt(x, 85, "high")
    if names[name] == "houston":
        x = np.tanh(filt(x, [420, 2900], "band", 3)*8)*.45+filt(rng.standard_normal(len(x)), [600, 3000], "band")*.012
    x *= .115/np.sqrt(np.mean(x[np.abs(x) > .01]**2)); x = .55*np.tanh(x/.55); put("voice", at, x, 1., 0.); return at, at+len(x)/SR
said = {n: say(n, at) for n, at in VOICE.items()}
for (a, (s0, e0)), (b, (s1, _)) in zip(list(said.items()), list(said.items())[1:]):
    if s1 < e0+.05: print(f"  overlap: {a} ends {e0:.2f}, {b} starts {s1:.2f}")

ir = rng.standard_normal((int(2.4*SR), 2))*np.exp(-np.arange(int(2.4*SR))/SR*3.1)[:, None]; ir = filt(filt(ir, 5200), 220, "high"); ir[:int(.012*SR)] = 0; ir /= np.sqrt((ir**2).sum(0))
wet = np.stack([fftconvolve(send[:, k], ir[:, k])[:N] for k in (0, 1)], 1)*.55
env = np.zeros(N)
for s0, e0 in said.values(): env[int(max(0, s0-.08)*SR):int((e0+.12)*SR)] = 1
k = int(.16*SR); env = np.convolve(env, np.hanning(k)/np.hanning(k).sum(), "same")[:, None]
hits_ = [T["dot"], T["dot"]+.98, T["tools"]+.36, flat.SB(6), T["sync"]-.22, T["yes"], T["yes"]+.76, T["restore"]+.5, T["me"]+.68, T["stack"]+.26, *flat.R_HIT, MOON["tab"]]
dk = np.zeros(N)
for h in hits_: i = int((h-.03)*SR); e = np.exp(-np.arange(int(.5*SR))/SR*7); dk[i:i+len(e)] = np.maximum(dk[i:i+len(e)], e[:N-i])
dk = 1-.42*dk[:, None]
def master(voice, path):
    d = env if voice else 0*env
    x = bus["music"]*dk*(.62-.30*d)+(bus["fx"]+wet)*(.70-.20*d)+(bus["voice"]*1.25 if voice else 0)
    x = filt(x, 28, "high"); x[-int(.5*SR):] *= np.linspace(1, 0, int(.5*SR))[:, None]
    def loud(y):
        sf.write(path, y, SR, "PCM_24"); e = subprocess.run(["ffmpeg", "-hide_banner", "-i", str(path), "-af", "ebur128=peak=true", "-f", "null", "-"], capture_output=True, text=True).stderr
        return float(re.findall(r"I:\s+(-?[\d.]+) LUFS", e)[-1]), float(re.findall(r"Peak:\s+(-?[\d.]+) dBFS", e)[-1])
    I, _ = loud(x); y = x; g_all = 1.
    for _ in range(3):                                            # to -14 LUFS, through a look-ahead limiter
        g_all *= 10**((-14-I)/20); y = x*g_all; pk_ = maximum_filter1d(np.abs(y).max(1), int(.012*SR)); gr = np.minimum(1, .80/np.maximum(pk_, 1e-6))
        h = np.hanning(int(.012*SR)); gr = np.convolve(gr, h/h.sum(), "same"); y = y*gr[:, None]; I, pk = loud(y)
    print(path.name, f"{I:.1f} LUFS, peak {pk:.1f} dB")
(HERE/"out").mkdir(exist_ok=True); master(True, HERE/"out/mix.wav"); master(False, HERE/"out/mix-no-voice.wav")
