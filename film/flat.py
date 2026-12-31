"""The drawn half of the film. The cat performs in it: actor.py renders it, cat() places it."""
import functools, math, random
import skia
from kit import *
from cues import T, BEAT, MOON
FINAL = MOON["end"]

FSIZE = 1/ADV                            # font size, in cells, that makes one character one cell wide

def dots(c, dx=0, dy=0, a=.5, s=30):
    """The dot grid of the banner."""
    if a <= 0: return
    pts = [skia.Point(x, y) for x in range(int(dx % s)-s, W+s, s) for y in range(int(dy % s)-s, H+s, s)]
    p = P((84, 83, 76), a); p.setStrokeWidth(2.8); c.drawPoints(skia.Canvas.kPoints_PointMode, pts, p)

RL = -6.7
def rack(c, x0, x1, y, name, u=1., led=1., h=2.3, a=1., push=0.):
    """A machine from the banner, in cell units, centred on y."""
    if u <= 0: return
    w = (x1-x0)*u; x1 = x0+w; t, b = y-h/2, y+h/2
    c.drawPath(notched(x0, t, x1, b, .16), P(LINE, a)); c.drawPath(notched(x0+.1, t+.1, x1-.1, b-.1, .14), P((36, 36, 33), a))
    rect(c, x0+.4, t+.18, w-.8, .09, (62, 62, 58), a)
    if x0+6.4 < x1-.4: c.drawPath(notched(-.55, t+.36, x1-.42, b-.36, .1), P(BG, a))
    if w > 8:
        square(c, x0+.85, y, .42, mix(DIM, ORANGE, led), a)
        label(c, name, x0+1.42, y+.34, 1.02, CREAM, a)

def line_of(c, n, y, body="land();", a=1., col=CREAM, tcol=ORANGE, wob=0., lift=None):
    """n cells of indentation, then the code they push along. n may be a fraction."""
    k = int(math.ceil(n-1e-3))
    for i in range(k):
        x = i+.5 if i < k-1 else n-.5
        square(c, max(x, i-.5 if i else x), y, .95, tcol, a)
    word(c, body, n, y+.30, FSIZE, "monob", col, (lambda i, m, g: dict(dy=-abs(wob)*.5*math.sin(i*1.1+wob*3), rot=wob*14*math.sin(i*2.1))) if wob else None, a, 0)

@functools.lru_cache(4)
def _actor(k):
    p = HERE/f"render/actor/f_{k:04d}.png"
    return skia.Image.open(str(p)) if p.exists() else None
def cat(c, t, x, y, h, a=1.):
    """The performing cat with its feet at x, y, standing h pixels tall."""
    from cues import FPS3D
    im = _actor(int(t*FPS3D+1e-6))
    if im is None: return
    k = h/715.*960/im.width(); w = im.width()*k; foot = .5+(1.86*math.cos(math.radians(7)))/4.4
    c.drawImageRect(im, skia.Rect.MakeXYWH(x-w/2, y-w*foot, w, w), skia.SamplingOptions(skia.FilterMode.kLinear, skia.MipmapMode.kLinear), P(CREAM, a))

def pops(t, base, times, w=22, z=.5): return base+sum(spring(t-q, w, z) for q in times)
def hitsum(t, times): return sum(ring(t-q, 38, 9) for q in times if t > q)

# ------------------------------------------------------------------ 1. the code world: indent, three machines, every file
NAMES = """.zshrc .gitconfig .npmrc .vimrc .tmux.conf config.toml .bashrc .inputrc settings.json .ssh/config AGENTS.md starship.toml .prettierrc
alacritty.toml init.lua .wezterm.lua .gitignore keymap.json .profile CLAUDE.md .curlrc .psqlrc .ripgreprc .fdignore bat.conf mise.toml
lazygit.yml .zprofile kitty.conf .dircolors hosts.yml .asdfrc theme.toml .hushlogin .condarc zed.json .cargo/config btop.conf .wgetrc .nanorc
skills/ mcp.json .editorrc .screenrc helix.toml .yarnrc .bunfig .aliases gh.yml k9s.yml nvim/ .gemrc .irbrc aerospace.toml .terraformrc""".split()
_r = random.Random(11)
TILES = []
for j in range(-5, 7):
    for i in range(-4, 5):
        if i == j == 0: continue
        n = [_r.choice((1, 2, 2, 3, 4, 4, 6, 8)) for _ in range(3)]
        ev = sorted((_r.uniform(.2, 3.2), _r.randrange(3), _r.choice((1, 2, 3, 4, 5, 6, 8))) for _ in range(3))
        TILES.append(dict(i=i, j=j, n=n, ev=ev, name=NAMES[len(TILES) % len(NAMES)], bar=[_r.uniform(4, 9)]*3))
PX, PY_ = 27., 12.4
CX, CY = 4.6, 3.0

def tile_n(tl, k, t):
    n = tl["n"][k]
    for at, row, v in tl["ev"]:
        if row == k: n += (v-tl["n"][k] if n == tl["n"][k] else v-n)*spring(t-T["wall"]-.5-at, 24, .6)
    return max(0., n)

def title(c, t):
    """Two spaces, with both of them showing."""
    q = t-MOON["title"]; size = 272.; y = 628.; a, b = "Two", "spaces."; wa, wb = width("slab", size, a), width("slab", size, b); s = 92.; gap = 2*s+16+72
    x0 = W/2-(wa+gap+wb)/2; out = in3(seg(t, MOON["laptop"]-.26, .26)); dots(c, 0, 0, .55)
    z = 1+.014*q+out*.5
    c.save(); c.translate(W/2+7*ring(q-.20, 60, 11), H/2); c.scale(z, z); c.translate(-W/2, -H/2)
    e_ = 1-outx(cl((q-.03)/.34)); word(c, a, x0-e_*520, y, size, align=0, a=1-out); word(c, b, x0+wa+gap+e_*520, y, size, align=0, a=1-out)
    u = seg(q, 0, .24); v = 1-(1-u)**3; sx, sy = x0+wa+36+s/2, y-s/2                # the square we flew into becomes the first of them
    if u < 1: c.drawRect(skia.Rect.MakeXYWH(lerp(W/2, sx, v)-lerp(W+60, s, v)/2, lerp(H/2, sy, v)-lerp(H+60, s, v)/2, lerp(W+60, s, v), lerp(H+60, s, v)), P(ORANGE))
    for i in (0, 1):
        h = .24 if i == 0 else .52; f = seg(q, h-.12, .12) if i else (1 if u >= 1 else 0); sq = .30*ring(q-h, 28, 9)
        if f > 0: square(c, x0+wa+36+s/2+i*(s+16), y-s/2-(1-f*f)*640, s, ORANGE, 1-out, 0, 1+sq, 1-sq)
    c.restore()

def camA(t):
    """Screen = (world - centre) * zoom. Zoom eases in log space so the pull-back feels constant."""
    keys = [(T["cut"], 4.0, 6.0, 200., 0), (T["cut"]+.80, 4.6, 3.0, 78., 1), (T["wall"], 4.6, 2.6, 74., 1), (T["wall"]+1.7, CX, CY+.6, 10., 2), (T["fall"]+3, CX, CY+.6, 9.2, 1)]
    for (t0, x0, y0, z0, _), (t1, x1, y1, z1, e) in zip(keys, keys[1:]):
        if t <= t1:
            u = seg(t, t0, t1-t0); u = io3(u) if e == 2 else io(u) if t0 != T["cut"] else 1-(1-u)**2.6
            return lerp(x0, x1, u), lerp(y0, y1, u), math.exp(lerp(math.log(z0), math.log(z1), u))
    return keys[-1][1:4]

@functools.lru_cache(1)
def moon_plate():
    from cues import FPS3D
    p = HERE/f"render/moon/f_{round(T['cut']*FPS3D)-1:04d}.jpg"
    return skia.Image.open(str(p)) if p.exists() else None

def code_world(c, t):
    cx, cy, z = camA(t)
    dim = 1-seg(t, T["fall"], .3)
    dots(c, W/2-cx*z*.35, H/2-cy*z*.35, .55*seg(t, T["cut"]+.3, .6))
    shake = 0
    # the last frame of the moon recedes with the camera, so the cut has no edge
    a = 1-seg(t, T["cut"], .20)
    if a > 0:
        im = moon_plate(); k = z/200.
        if im: c.save(); c.translate(W/2+(4-cx)*z, H/2+(6-cy)*z); c.scale(k, k); c.drawImageRect(im, skia.Rect.MakeXYWH(-W/2, -H/2, W, H), skia.SamplingOptions(skia.FilterMode.kLinear), P(CREAM, a*a)); c.restore()
    c.save(); c.translate(W/2+shake, H/2); c.scale(z, z); c.translate(-cx, -cy)
    ap = lambda q: outx(seg(t, q, .55))
    # neighbouring files
    if t > T["wall"]-.05:
        for tl in TILES:
            d = math.hypot(tl["i"], tl["j"]*.8); born = T["wall"]+.18+d*.10
            u = back(seg(t, born, .35), 1.2) if t > born else 0
            if u <= 0: continue
            ox, oy = tl["i"]*PX, tl["j"]*PY_
            c.save(); c.translate(ox+CX, oy+CY); c.scale(u, u); c.translate(-CX, -CY)
            if z > 5: label(c, tl["name"], RL, -2.0, 1.9, GREY, dim)
            for k in range(3):
                y = 3.0*k; n = tile_n(tl, k, t)
                rect(c, RL, y-1.15, 23, 2.3, (32, 32, 29), dim)
                if t < T["fall"]:
                    for q in range(int(math.ceil(n-.02))): rect(c, min(q, n-1)-.0, y-.48, .93, .95, ORANGE, 1)
                rect(c, n+.3, y-.30, tl["bar"][k], .62, (188, 185, 175), dim)
            c.restore()
    # the three machines
    for name, y, n, edge, born in (("server", 6, 8., 10.2, T["cut"]+.02), ("desktop", 3, 4., 12.0, T["cut"]+.16), ("laptop", 0, 2., 10.2, T["cut"]+.26)):
        u = ap(born)
        if u <= 0 and name != "server": continue
        rack(c, RL, max(edge, n+7.9), y, name, 1 if name != "server" else 1, led=.35 if name != "laptop" else 1, a=cl(u*1.6)*dim) if name == "server" else rack(c, RL-(1-u)*22, max(edge, n+7.9)-(1-u)*22, y, name, 1, led=.35 if name != "laptop" else 1, a=dim)
        off = 0 if name == "server" else -(1-u)*22
        c.save(); c.translate(off, 0)
        if t < T["fall"]: line_of(c, n, y)
        else: word(c, "land();", n, y+.30, FSIZE, "monob", CREAM, None, dim, 0)
        c.restore()
    q = T["cut"]+.62; n = cl((t-q)*40, 0, 13)
    typed(c, ".editorconfig", RL, -1.75, 1.45, n, CREAM, dim, "mono", True)
    c.restore()

# ------------------------------------------------------------------ 2. every cell falls, and the falling cells build the logo
K = 2.325; MC = 2*3.6563*K                # logo scale, size of one logo cell
MW = 16*MC
MARKX, MARKY = W/2-MW/2, H/2-MW/2-6
LAND = [T["mark"]+.0, T["mark"]+.28, T["mark"]+.56]
def _debris():
    t = T["fall"]; cx, cy, z = camA(t); out = []
    S = lambda x, y: (W/2+(x-cx)*z, H/2+(y-cy)*z)
    for tl in TILES:
        for k in range(3):
            for q in range(int(round(tile_n(tl, k, t)))):
                x, y = S(tl["i"]*PX+q+.47, tl["j"]*PY_+3*k)
                if -20 < x < W+20 and -20 < y < H+20: out.append([x, y])
    for y, n in ((0, 2), (3, 4), (6, 8)): out += [list(S(q+.5, y)) for q in range(n)]
    r = random.Random(3); r.shuffle(out)
    cells = sorted(MARK, key=lambda p: (LAYER[p], r.random()))
    return out, cells, z*.95
DEB, MCELLS, DS = _debris()
_q = random.Random(9)
DRND = [(_q.uniform(0, .30), _q.uniform(-60, 60), _q.uniform(-420, 420), _q.random()) for _ in DEB]

def mark_at(c, x, y, cell, sq=0., a=1., skip=(), col=ORANGE):
    c.save(); c.translate(x+8*cell, y+16*cell); c.scale(1+sq*.5, 1-sq); c.translate(-8*cell, -16*cell)
    p = P(col, a)
    for (i, j) in MARK:
        if (i, j) not in skip: c.drawRect(skia.Rect.MakeXYWH(i*cell, j*cell, cell+.4, cell+.4), p)
    c.restore()

def glyph(c, i, x, y, k, col=CREAM, a=1., rot=0., nodot=False):
    g, dx = GLYPHS[i]
    c.save(); c.translate(x+dx*k, y); c.scale(k, k)
    if rot: c.rotate(rot, 45, 100)
    if nodot: c.clipRect(skia.Rect.MakeLTRB(-20, -6, 200, 200))
    c.drawPath(g, P(col, a)); c.restore()

def falling(c, t):
    code_world(c, t) if t < T["fall"]+.35 else dots(c, 0, 0, .55)
    for i, ((x, y), (dl, vx, vr, rn)) in enumerate(zip(DEB, DRND)):
        q = t-T["fall"]-dl*(.4+.6*(1-y/H))
        g = 2300
        if i < len(MCELLS):
            mx, my = MCELLS[i]; tx, ty = MARKX+(mx+.5)*MC, MARKY+(my+.5)*MC
            arr = LAND[LAYER[MCELLS[i]]]-.10*rn
            if t >= LAND[LAYER[MCELLS[i]]]: continue
            if t >= arr: square(c, tx, ty, MC, ORANGE); continue
            if q <= 0: square(c, x, y, DS, ORANGE); continue
            dur = arr-T["fall"]-dl*(.4+.6*(1-y/H)); u = cl(q/dur); e = u*u*(1.6*u-.6) if u < 1 else 1   # dips first, then snaps in
            fy = y+.5*g*min(q, .33)**2+min(q, .33)*g*max(0, q-.33)*.35
            v = in3(u); px, py = lerp(x+vx*q, tx, v), lerp(fy, ty, v)
            square(c, px, py, lerp(DS, MC, v), ORANGE, 1, vr*q*(1-v))
        else:
            if q <= 0: square(c, x, y, DS, ORANGE); continue
            py = y+.5*g*q*q
            if py < H+30: square(c, x+vx*q, py, DS, ORANGE, 1, vr*q)
    done = {p for p in MARK if t >= LAND[LAYER[p]]}
    if done:
        sq = .07*sum(ring(t-l, 26, 9) for l in LAND)
        mark_at(c, MARKX, MARKY, MC, sq, skip={p for p in MARK if p not in done})

WX = (W-653*K)/2                          # left edge of the full lockup
def logo(c, t):
    dots(c, 0, 0, .55)
    u = outx(seg(t, T["word"], .7)); x = lerp(MARKX, WX, u)
    lean = 0
    out = T["rigts"]
    # letters slide out from behind the mark and are caught by the next beat
    if t < out+.6:
        c.save(); c.clipRect(skia.Rect.MakeLTRB(x+MW*.9, 0, W, H))
        for i in range(7):
            v = back(seg(t, T["word"]+.04+i*.035, .55), 1.1) if t > T["word"] else 0
            if v <= 0: continue
            gx = lerp(-260-i*60, 148*K, v)
            if i < 4:
                d = in3(seg(t, out+i*.035, .30)); glyph(c, i, x+gx, MARKY+9.5*K-0+d*900, K, CREAM, 1, d*25*(1 if i % 2 else -1))
            elif t < out: glyph(c, i, x+gx, MARKY+9.5*K, K, CREAM)
        c.restore()
    if t < out: mark_at(c, x, MARKY, MC, .05*ring(t-T["word"], 20, 7))

# ------------------------------------------------------------------ 3. rig becomes rig.ts, the logo's cells become its indentation
CS, CXL, CYL = 57., 118., 420.            # code size, left edge, first baseline
CA = CS*ADV; LH = 112.
CODE = ["function base(m: Machine) {", '  m.link("~/.editorconfig", "base/editorconfig");', '  m.link("~/.zshrc", "base/zshrc");', '  m.link("~/.gitconfig", "base/gitconfig");', "}"]
C_HITS = [T["code"]+.10, T["two_close"]+.20, T["two_close"]+.48]
NODE = (W/2, 610.)

def cellpos(line, k): return CXL+(k+.5)*CA, CYL+line*LH-CS*.24

def rigts(c, t):
    dots(c, 0, 0, .55)
    t0 = T["rigts"]; u = io(seg(t, t0, .62)); suck = in3(seg(t, T["repo"], .42))
    c.save()
    if suck >= 1: c.scale(0, 0)
    elif suck > 0:                                # the whole file is pulled into one commit
        c.translate(*NODE); c.scale(1-suck*.985, (1-suck*.985)); c.rotate(-8*suck); c.translate(-NODE[0], -NODE[1])
    # r, i, g travel from the lockup to the file name
    k1 = 1.25; x0, y0 = WX+148*K, MARKY+9.5*K; x1, y1 = CXL-298*k1, 170.
    k = lerp(K, k1, u); gx, gy = lerp(x0, x1, u), lerp(y0, y1, u)-130*math.sin(math.pi*u)*0
    for i in (4, 5, 6): glyph(c, i, gx, gy, k, CREAM)
    v = seg(t, t0+.50, .30)
    if v > 0: word(c, ".ts", CXL+206*k1+10, y1+100*k1, 150*k1, "slab", ORANGE, lambda i, n, g: dict(dy=-(1-back(seg(t, t0+.50+i*.05, .25)))*60, a=seg(t, t0+.50+i*.05, .04)), 1, 0)
    # the logo's cells pour into the first two cells of indentation
    for i, (mx, my) in enumerate(MARK):
        a, b = i % 2, i//2
        d = .16*((mx*7+my*3) % 11)/11; w_ = io(seg(t, t0+.05+d, .62))
        if t >= C_HITS[0]+.02: break
        tx, ty = cellpos(1, a); s = CA*.95; g = 8.5
        px = tx-s/2+(b % 9+.5)*s/9; py = ty-s/2+(b//9+.5)*s/9
        arc = -170*math.sin(math.pi*w_)*(.6+.05*(my % 7))
        square(c, lerp(WX+(mx+.5)*MC, px, w_), lerp(MARKY+(my+.5)*MC, py, w_)+arc, lerp(MC*1.01, s/9+.5, w_), ORANGE, 1, 180*w_)
    typed(c, CODE[0], CXL, CYL, CS, (t-T["code"]+.25)*70, GREY)
    for n in (1, 2, 3):
        h = C_HITS[n-1]
        if t < h-.22: continue
        for q in (0, 1):
            x, y = cellpos(n, q); f = seg(t, h-.20+q*.05, .20)
            if n == 1:
                if t < h+.02: continue
                f = 1
            if f <= 0: continue
            sq = .22*ring(t-h-q*.05, 28, 11)
            square(c, x-(1-out3(f))*330, y, CA*.95, ORANGE, 1, sx=1+sq, sy=1-sq)
        typed(c, CODE[n][2:], CXL+2*CA, CYL+n*LH, CS, (t-h-.03)*95, CREAM, 1, "mono", True)
    typed(c, "}", CXL, CYL+4*LH, CS, (t-C_HITS[2]-.5)*30, GREY)
    # the file behind the first link unfolds: this is where two is decided
    o, q = T["two_open"], T["two_close"]
    if o-.25 < t < q+.3:
        k0 = CXL+CODE[1].index('"base')*CA; w0 = len('"base/editorconfig"')*CA; y0 = CYL+LH; v = back(seg(t, o, .34), .9) if t > o else 0; v *= 1-in3(seg(t, q, .24)); m = seg(t, o-.22, .18)*(1-seg(t, q+.1, .15))
        rect(c, k0, y0-CS*.80, w0*outx(m), CS*1.14, ORANGE)
        word(c, '"base/editorconfig"', k0, y0, CS, "mono", mix(CREAM, BG, cl(m*2)), None, 1, 0)
        if v > .01:
            x1, y1, w1, h1 = 540., y0+44, W-540-118., 400.
            c.save(); c.translate(0, y1); c.scale(1, max(.001, v)); c.translate(0, -y1)
            c.drawPath(notched(x1, y1, x1+w1, y1+h1, 12), P(ORANGE)); c.drawPath(notched(x1+7, y1+7, x1+w1-7, y1+h1-7, 10), P((26, 26, 23)))
            f = 84.; label(c, "indent_style = space", x1+56, y1+150, f, GREY); label(c, "indent_size =", x1+56, y1+300, f, CREAM)
            p2 = o+.55; d = back(seg(t, p2, .22), 2.4) if t > p2 else 0; xx = x1+56+14.7*f*ADV
            if d > 0: square(c, xx, y1+300-f*.33, f*1.45, ORANGE, 1, 0, d, d); label(c, "2", xx, y1+300+f*.03, f*1.12*max(.01, d), BG, 1, "monob", .5)
            c.restore()
    c.restore()
    if t > T["repo"]+.22: git(c, t)

G_H = T["repo"]+.42
def git(c, t):
    """main, with one new commit on it."""
    u = outx(seg(t, G_H, .6)); out = io(seg(t, T["apply"]-.35, .45))
    x, y = NODE; sq = .30*ring(t-G_H, 24, 8)
    x = lerp(x, 235, out); y = lerp(y, 540-60*ADV*.0, out)
    if out < 1:
        a = 1-seg(out, .4, .5)
        c.drawLine(x-u*(W/2+40), y, x, y, P(LINE, a, 9)); 
        for i in range(1, 5):
            v = back(seg(t, G_H+.05+i*.04, .25)) if t > G_H+.05+i*.04 else 0
            square(c, x-i*210, y, 34*v, LINE, a)
        rise(c, "one Git repo", W/2, 420, 150, t, G_H-.05, T["apply"]-.55)
        for k in (0, 1):
            r = seg(t, G_H+k*.09, .5)
            if 0 < r < 1: c.drawPath(notched(x-60-r*220, y-60-r*220, x+60+r*220, y+60+r*220, 14), P(ORANGE, (1-r)**2*.8, 5))
    s = lerp(84, AP*.95, out)
    if t < T["apply"]+.1: square(c, x, y, s*(1 if t > G_H else seg(t, G_H-.2, .2)), ORANGE, sx=1+sq, sy=1-sq)

# ------------------------------------------------------------------ 4. one command, three machines
AS = 150.; AP = AS*ADV
CMD = "aqt-rig apply"; AX, AY = 235-AP/2, 540.
TYPE = [T["apply"]+.12+.075*i+(.10 if i > 6 else 0) for i in range(len(CMD))]
SN = [T["snap"], T["snap"]+BEAT, T["snap"]+2*BEAT]
CZ, CCX, CCY = 68., 2.45, 3.0
JX = -10.3
SNX = lambda x: W/2+(x-CCX)*CZ
SNY = lambda y: H/2+(y-CCY)*CZ
_f = random.Random(21)
FLY = {(k, i): (_f.uniform(-8, 12), _f.uniform(-26, -13), _f.uniform(-700, 700)) for k in range(3) for i in range(8)}

def apply(c, t):
    E = T["enter"]
    pan = io(seg(t, E+.04, .42))
    dots(c, 0, -pan*600, .55)
    n = sum(1 for q in TYPE if t >= q)
    if pan < 1:
        c.save(); c.translate(0, -pan*1000)
        jolt = ring(t-E, 34, 9)
        word(c, CMD[:n], AX, AY+AS*.30, AS, "mono", CREAM, lambda i, m, g: dict(dy=-16*jolt*math.cos(i*.8), sy=1+.12*math.exp(-(t-TYPE[i])*18), py=-20), 1, 0)
        c.restore()
    # hero is the cursor; Enter fires it down to the junction of the tree
    cxp = AX+(n+.5)*AP; prev = AX+(max(0, n-1)+.5)*AP; last = TYPE[n-1] if n else 0
    x = lerp(prev, cxp, outx(seg(t, last, .06))) if n else cxp
    J = E+.42
    if t < E-.10: square(c, x, AY, AP*.95, ORANGE, 1 if t < TYPE[-1]+.1 or (t-TYPE[-1]) % .5 < .3 else .25)
    elif t < E:                                    # wind up
        u = io(seg(t, E-.10, .10)); square(c, x, AY-34*u, AP*.95, ORANGE, sx=1-.10*u, sy=1+.12*u)
    elif t < J:
        u = seg(t, E, J-E); v = in3(cl(u*1.15))*.5+io(u)*.5
        square(c, lerp(x, SNX(JX), io(u)), lerp(AY, SNY(3), v)+330*math.sin(math.pi*u), lerp(AP*.95, 46, u), ORANGE, 1, 360*io(u))
    if t < E+.04: return
    dive = seg(t, T["flood"]-.42, .52); e = in3(dive)
    cam = math.exp(lerp(0, math.log(60), e))
    fx, fy = SNX(1.5), SNY(3)
    c.save(); c.translate(lerp(fx, W/2, e), lerp(fy, H/2, e)); c.scale(cam, cam); c.translate(-fx, -fy); c.translate(0, (1-pan)*1000)
    shake = sum(ring(t-s, 40, 10) for s in SN)*6; c.translate(shake, 0)
    c.save(); c.translate(W/2, H/2); c.scale(CZ, CZ); c.translate(-CCX, -CCY)
    for k, (name, n0) in enumerate((("laptop", 2), ("desktop", 4), ("server", 8))):
        y = 3.*k; s = SN[k]; q = t-s
        nn = max(1.82, n0-(n0-2)*spring(q, 19, .45)); hit = .25*ring(q, 30, 9)
        rack(c, RL+hit*.6, max(10.2, nn+7.9)+hit*.6, y, name, 1, led=.15+.85*(q > 0))
        for i in range(2): square(c, i+.5, y, .95, ORANGE)
        if q <= 0:
            for i in range(2, n0): square(c, i+.5, y, .95, ORANGE)
        word(c, "land();", nn, y+.30, FSIZE, "monob", CREAM, (lambda i, m, g: dict(rot=-26*ring(q-i*.012, 22, 8), dy=-.25*max(0, ring(q-i*.012, 22, 8)))) if q > 0 and n0 > 2 else None, 1, 0)
        if 0 < q < .12: rect(c, RL, y-1.15, 16.9, 2.3, CREAM, .30*(1-q/.12))
    for k, n0 in ((1, 4), (2, 8)):                 # the spaces nobody asked for
        q = t-SN[k]
        if 0 < q < 1.4:
            for i in range(2, n0):
                vx, vy, vr = FLY[k, i]; square(c, i+.5+vx*1.5*q, 3.*k+vy*q+46*q*q, .95*(1+2.4*q), ORANGE, 1, vr*q)
    g = seg(t, SN[2]+.12, .25)                     # one straight edge
    if g > 0: c.drawLine(2.0, -1.9, 2.0, lerp(-1.9, 7.9, outx(g)), P(CREAM, 1, .07))
    c.restore()
    # tree
    if t > J-.02:
        for k in range(3):
            y = SNY(3.*k); mid = SNX(-8.5)
            u = seg(t, J+(SN[k]-J)*.15, (SN[k]-J)*.85)
            pts = [(SNX(JX), SNY(3)), (mid, SNY(3)), (mid, y), (SNX(RL), y)] if k != 1 else [(SNX(JX), SNY(3)), (SNX(RL), y)]
            tip = polyline(c, pts, io3(u), 11)
            if 0 < u < 1: square(c, *tip, 34, CREAM)
        sq = .3*ring(t-J, 26, 8); square(c, SNX(JX), SNY(3), 46, ORANGE, sx=1+sq, sy=1-sq)
    c.restore()

# ------------------------------------------------------------------ 5. an orange card, a cat, and what Rig looks after
CATX, FLOOR, CATH = 1545., 985., 700.
JX0, JY0 = CATX-318, 678.
def floor_line(c, t, a=1.): rect(c, 0, FLOOR, W, 5, LINE, a)

def flood(c, t):
    D = T["dot"]; dots(c, 0, 0, .55)
    k = io(seg(t, D-.50, .34)); p = max(0, t-D)                         # it was a card all along
    s = lerp(1., .56, k); w, h = W*s, H*s; cx = lerp(W/2, 640, k); cy = lerp(H/2, FLOOR-h/2, k)
    if k > 0: floor_line(c, t, k)
    slide = 1900*p*p+420*p if p > 0 else 0
    tip = cl((slide-330)/520); rot = -80*in3(tip); drop = 1900*max(0, p-.29)**2
    c.save(); c.translate(cx-slide-w/2, cy+drop+h/2); c.rotate(rot); c.translate(0, -h)
    c.drawRect(skia.Rect.MakeXYWH(0, 0, w, h), P(ORANGE)); c.scale(s, s); c.clipRect(skia.Rect.MakeWH(W, H))
    rise(c, "Two spaces.", W/2, 520, 300, t, T["two"], col=BG); rise(c, "Everywhere.", W/2, 830, 300, t, T["two"]+.95, col=BG)
    c.restore()
    if t > D-.42: cat(c, t, catx(t)+520*(1-outx(seg(t, D-.42, .30))), FLOOR, CATH)
    if t > D+.32: say_dotfiles(c, t)
def fallen(t): q = max(0, t-T["sync"]+.22); return 13500*q*q            # the drop when the floor is gone
def catx(t): D = T["dot"]; return CATX-118-150*out3(seg(t, D, .24))*(1-seg(t, D+.9, .4))+34*ring(t-D-.24, 16, 7)+118*io(seg(t, D+.9, .4))

WX_ = 610.                                                               # the words sit left of the cat
def gone(t, at, i, mid, dx=0): u = in3(seg(t, at-.05+abs(i-mid)*.018, .26)); return u
def say_dotfiles(c, t):
    A = T["dot"]+.34
    def fn(i, n, g):
        d = A+i*.045; f = seg(t, d, .26); q = t-d-.26; o = gone(t, T["tools"], i, 3)
        sq = .16*ring(q, 24, 8) if q > 0 else 0
        return dict(dx=-(1-f*f)*(0, 0, 0, 0, 0, 40, 90, 180)[i], dy=-(1-f*f)*760+o*700, sy=1-sq, sx=1+sq*.6, rot=(1-f)*(-14 if i % 2 else 14)+o*(i-3)*12, a=1 if f > 0 else 0)
    word(c, "dotfiles", WX_, FLOOR-16, 285, "slab", CREAM, fn)
def words(c, t):
    dots(c, 0, 0, .55); B, G, S_ = T["tools"], T["agents"], T["secrets"]; fl_ = io(seg(t, T["sync"]-.62, .16)); rect(c, W*fl_, FLOOR, W*(1-fl_), 5, LINE)
    if t < B+.4: say_dotfiles(c, t)
    if B < t < G+.4:                                                     # tightened, two quarter turns each
        mid = bounds("slab", 380, "o"); cyo = (mid.top()+mid.bottom())/2; ell = bounds("slab", 380, "l"); cyl = (ell.top()+ell.bottom())/2
        def tl(i, n, g):
            o = gone(t, G, i, 2); r = -180.+sum(90*back(seg(t, B+.18+i*(.045+.01*q)+q*.24, .15), 2.2) for q in range(2))
            air = io(seg(t, B+.16, .14))*(1-io(seg(t, B+.68, .13)))              # room to turn: the l goes over its neighbours
            return dict(rot=r+o*(i-2)*22, dx=(i-2)*26*air, dy=-(1-outx(seg(t, B+.05+i*.022, .28)))*760+o*700-air*(185 if i == 3 else 0), py=cyl if i == 3 else cyo)
        word(c, "tools", WX_, FLOOR-16, 380, "slab", CREAM, tl)
    if G-.02 < t < S_+.4: skills(c, t)
    if t > S_: secrets(c, t)
    cat(c, t, catx(t), FLOOR+fallen(t), CATH)

def JUG(i): return T["agents"]+.16+i*.19                                 # the same beat the cat throws on
def skills(c, t):
    """The cat throws the letters into place."""
    G, S_ = T["agents"], T["secrets"]; size = 330.; sw = "skills"; ws = widths("slab", size, sw); x = WX_-sum(ws)/2; y = FLOOR-16
    for i, (ch, w) in enumerate(zip(sw, ws)):
        t0 = JUG(i); u = seg(t, t0, .62); o = gone(t, S_, i, 2.5)
        if u > 0:
            fx, fy = lerp(JX0, x+w/2, u), lerp(JY0, y-size*.3, u)-4*360*u*(1-u); q = t-t0-.62; sq = .18*ring(q, 24, 8) if q > 0 else 0
            c.save(); c.translate(fx, fy+size*.3+o*700); c.translate(0, -size*.3); c.rotate((1-u)*-560+o*(i-2)*14); c.translate(0, size*.3); c.scale(lerp(.35, 1, cl(u*1.7))*(1+sq*.5), lerp(.35, 1, cl(u*1.7))*(1-sq)); c.drawString(ch, -w/2, 0, font("slab", size), P(CREAM)); c.restore()
        x += w
    A = G+1.55
    word(c, "agent", WX_, FLOOR-330, size, "slab", CREAM, lambda i, n, g: dict(dy=-(1-outx(seg(t, A+i*.035, .34)))*560+gone(t, S_, i, 2)*1100, a=seg(t, A+i*.035, .04), rot=gone(t, S_, i, 2)*(i-2)*-10))

SB = lambda i: T["secrets"]+.90+(6-i)*.05                               # the side nearest the cat hides first
def secrets(c, t):
    S_ = T["secrets"]; size = 270; ws = widths("slab", size, "secrets"); x = WX_-sum(ws)/2; y = FLOOR-16; end = 0
    for i, (ch, w) in enumerate(zip("secrets", ws)):
        d = S_+.10+i*.028; u = outx(seg(t, d, .30)); k = seg(t, SB(i), .13); dy = -(1-u)*620+end; g = x+w/2
        if u > 0:
            if k < .5: c.save(); c.translate(g, y+dy); c.scale(1-2*k, 1); c.drawString(ch, -w/2, 0, font("slab", size), P(CREAM)); c.restore()
            else: m = 2*k-1; c.save(); c.translate(g, y-size*.235+dy); c.scale(m, 1); c.drawCircle(0, 0, 38*(1+.25*ring(t-SB(i)-.13, 26, 8)), P(CREAM)); c.restore()
        x += w
    rise(c, "never in Git", WX_, FLOOR-330, 150, t, S_+1.26, T["sync"]-.40, step=.014, dur=.32)

# ------------------------------------------------------------------ 6. the hourly sync
RC = (W/2, 330.); RR = 172.
CARD = [(330, 830), (960, 830), (1590, 830)]; CWD, CHT = 500., 330.
ORB = [(T["turn"], T["up"])]
def ringpos(u): a = -math.pi/2+2*math.pi*u; return RC[0]+RR*math.cos(a), RC[1]+RR*math.sin(a)

def sync(c, t):
    if t < T["sync"]+.1: cat(c, t, catx(t), FLOOR+fallen(t), CATH)       # still on its way down
    S = T["sync"]; out = io(seg(t, T["file"]-.42, .42)); dots(c, 0, out*300, .55)
    c.save()
    u0 = outx(seg(t, S, .5))
    c.drawCircle(*RC, RR*u0, P(DIM, 1-out, 6))
    ws_ = widths("slab", 270, "secrets"); wx = WX_-sum(ws_)/2
    for i in range(12):
        a = i*math.pi/6-math.pi/2; r1 = RR+30; tx, ty = RC[0]+r1*math.cos(a), RC[1]+r1*math.sin(a); big = 9 if i % 3 == 0 else 6
        if i < 7:
            v = io(seg(t, S-.02+i*.022, .42)); gx = wx+sum(ws_[:i])+ws_[i]/2; gy = FLOOR-16-270*.235
            c.drawCircle(lerp(gx, tx, v), lerp(gy, ty, v)-170*math.sin(math.pi*v), lerp(38, big, v), P(mix(CREAM, GREY, v), 1-out))
        else: c.drawCircle(tx, ty, big*outx(seg(t, S+.34+(i-7)*.03, .2)), P(GREY, 1-out))
    for n, (a0, a1) in enumerate(ORB):
        if t >= a0:
            v = io3(seg(t, a0, a1-a0)); f = 1-seg(t, a1, .3)
            arc = skia.Path(); arc.addArc(skia.Rect.MakeLTRB(RC[0]-RR, RC[1]-RR, RC[0]+RR, RC[1]+RR), -90, 359.9*v); c.drawPath(arc, P(ORANGE, f, 10))
            if t < a1: square(c, *ringpos(v), 34, CREAM)
    pin, pout = T["up"]+.30, T["down"]
    for k, (x, y) in enumerate(CARD):
        top = y-CHT/2
        pts = [(x, top), (x, 590), (RC[0], 590), (RC[0], RC[1]+RR+26)] if k != 1 else [(x, top), (RC[0], RC[1]+RR+26)]
        g = seg(t, S+.25+k*.05, .35); polyline(c, pts, outx(g), 8, LINE, 1-out)
        if k == 0 and t > T["up"]:
            v = seg(t, T["up"], .30); polyline(c, pts, io3(v), 10, ORANGE, (1-seg(t, pin+.1, .4))*(1-out))
            if v < 1: square(c, *polyline(c, pts, io3(v), .01, ORANGE, 0), 40, CREAM)
        if k and t > pout:
            v = seg(t, pout+(k-1)*.09, .34); rp = pts[::-1]; polyline(c, rp, io3(v), 10, ORANGE, (1-seg(t, pout+.5, .4))*(1-out))
            if v < 1: square(c, *polyline(c, rp, io3(v), .01, ORANGE, 0), 40, CREAM)
        card(c, x, y+(1-outx(seg(t, S+.05+k*.06, .5)))*620+in3(out)*700, k, t, pout+.34+(k-1)*.09)
    if t > S:                                       # the repo is Rig's own mark
        hit = ring(t-pin, 26, 8)+ring(t-pout, 26, 8); u = back(seg(t, S, .38), 1.6); m = 11.*u*(1-in3(out))
        if m > .1: c.save(); c.translate(*RC); c.scale(1+.14*hit, 1-.14*hit); mark_at(c, -8*m, -8*m, m); c.restore()
    c.restore()

def card(c, x, y, k, t, land):
    x0, y0 = x-CWD/2, y-CHT/2; new = T["edit"]
    hit = ring(t-land, 30, 8) if k else 0.
    c.save(); c.translate(x, y); c.rotate(1.6*hit*(1 if k == 1 else -1)); c.translate(-x, -y+10*hit)
    c.drawPath(notched(x0, y0, x0+CWD, y0+CHT, 10), P(LINE)); c.drawPath(notched(x0+6, y0+6, x0+CWD-6, y0+CHT-6, 9), P((30, 30, 27)))
    on = t > new if k == 0 else t > land
    square(c, x0+42, y0+46, 22, ORANGE if on else MID); label(c, ("laptop", "desktop", "server")[k], x0+68, y0+58, 36, CREAM)
    label(c, "SKILL.md", x0+CWD-30, y0+58, 32, GREY, 1, "mono", 1)
    rect(c, x0+6, y0+84, CWD-12, 4, LINE, .8)
    for i, w in enumerate((.82, .62, .74)):
        yy = y0+124+i*50; full = CWD-72
        if i == 1:
            n = outx(seg(t, new+.12, .45)) if k == 0 else back(seg(t, land+.02+.0, .28), 1.4) if t > land else 0
            rect(c, x0+36, yy, full*w*(1-.45*n if False else 1), 22, mix(MID, ORANGE, cl(n*4)), 1)
            if n > 0: rect(c, x0+36+full*w, yy, full*(1-w)*n, 22, ORANGE)
            if k == 0 and new-.35 < t < new+.9: rect(c, x0+42+full*lerp(w, 1, n), yy-9, 7, 40, CREAM)
        else: rect(c, x0+36, yy, full*w, 22, MID)
    c.restore()

# ------------------------------------------------------------------ 7. an old file, a ledge, and a cat
LEDGE, SHELF = 610., 975.; L1 = 1345.
FW, FH = 930., 176.
def filecard(c, x, y, n, mine, rot=0., sq=0.):
    """n spaces in a file. Mine is cream, the repo's is orange. x, y is the middle of its lower edge."""
    col = CREAM if mine else ORANGE; w, h = FW, FH
    c.save(); c.translate(x, y); c.rotate(rot); c.scale(1+sq*.5, 1-sq); c.translate(0, -h/2)
    c.drawPath(notched(-w/2, -h/2, w/2, h/2, 11), P(col)); c.drawPath(notched(-w/2+8, -h/2+8, w/2-8, h/2-8, 9), P((26, 26, 23)))
    f = 64.; x0 = -w/2+40
    for i in range(n): square(c, x0+(i+.5)*f, 0, f*.95, col)
    label(c, "land();", x0+n*f, f*.30, f/ADV, CREAM, 1, "monob"); label(c, "mine" if mine else "repo", w/2-30, 17, 54, col, 1, "mono", 1)
    c.restore()

def files(c, t):
    S, Pu, Q, Y, U, R = T["file"], T["push"], T["ask"], T["yes"], T["undo"], T["restore"]
    dots(c, 0, 300, .55); out = in3(seg(t, T["why"]-.34, .34)); c.save(); c.translate(0, -out*1250)
    g = outx(seg(t, S-.12, .4)); rect(c, 60, LEDGE, (L1-60)*g, 9, LINE); label(c, "~/.editorconfig", 64, LEDGE+60, 50, GREY, seg(t, S+.1, .2))
    X0_ = 902.; creep = 74*io(seg(t, Pu+.15, Q-Pu-.05))+4*math.sin(t*31)*hold_(t, Pu+.2, Q)
    # mine: nudged, spared, then over the edge onto the shelf below, and home again
    e = t-Y-.08; RX = 1395.
    fallT = .52; x, y, rot, sq = X0_+creep, LEDGE, 0., 0.
    if e > 0:
        sl = cl(e/.26); x = lerp(X0_+creep, RX, 1-(1-cl(e/(.26+fallT)))**1.7); q = e-.16
        if q > 0: rot = 11*math.sin(math.pi*cl(q/fallT))*1.6; y = lerp(LEDGE, SHELF, cl(q/fallT)**2)
        if q > fallT: rot = 0; y = SHELF; sq = .16*ring(q-fallT, 26, 8)
    b = seg(t, R, .52)
    if b > 0:
        x, y, rot = lerp(RX, X0_, io(b)), lerp(SHELF, LEDGE, b)-4*300*b*(1-b), 24*math.sin(math.pi*b)*(1 if b < 1 else 0); sq = .16*ring(t-R-.52, 26, 8)
    up = cl(e/.3)*(1-seg(t, R+.5, .2))
    rect(c, RX-FW/2-40, SHELF, FW+80, 9, LINE, up); label(c, "~/.editorconfig.pre-aqt-rig", RX-FW/2-36, SHELF+62, 54, CREAM, up)
    born = seg(t, S+.02, .26)
    if born > 0: filecard(c, x, y-(1-born*born)*800, 4, True, rot, sq+(.14*ring(t-S-.28, 26, 9) if t < Pu else 0))
    # the repo's: waits above in plain sight, drops in when it is let in, leaves when its line goes
    d = outx(seg(t, S+.95, .45)); yy = lerp(-40, 232, d)+7*math.sin(t*2.3)*d; f = seg(t, Y+.42, .26)
    if f > 0: yy = lerp(yy, LEDGE, f*f)
    w_ = in3(seg(t, U+1.10, .34)); yy = lerp(yy, -120, w_)
    if d > 0 and w_ < 1: filecard(c, X0_+105*(1-io(f)), yy, 2, False, 1.2*math.sin(t*2.0)*(1-f)*d, .14*ring(t-Y-.68, 26, 9))
    # the question
    q = Q; oa = 1-seg(t, Y+.34, .14)
    if t > q and oa > 0:
        st = "Replace it? [y/N] "; fs = 86.; xx = 620.; n = min(len(st), int((t-q)*46)); sk = 12*ring(t-Y, 40, 12); yq = 850+sk
        typed(c, st, xx, yq, fs, n, CREAM, oa)
        if t > Y: label(c, "y", xx+len(st)*fs*ADV, yq, fs, ORANGE, oa, "monob")
        elif (t-q) % .5 < .32 or n < len(st): rect(c, xx+n*fs*ADV+2, yq-fs*.66, fs*ADV*.9, fs*.86, CREAM, oa)
    # take the line out of rig.ts
    if t > U-.05:
        st = 'm.link("~/.editorconfig", "base/editorconfig");'; fs = 49.; xx = 462.; n = len(st); e = seg(t, U+.72, .46); k = int(round(n*(1-e))); yl = 150-(1-outx(seg(t, U-.05, .3)))*200
        hl = seg(t, U+.35, .20)*(e <= 0)
        c.drawRect(skia.Rect.MakeXYWH(0, yl-120, W, 160), P(BG, .92*seg(t, U-.05, .2)*(1-seg(t, R-.1, .2)))); fa = 1-seg(t, R-.1, .2)
        rect(c, xx-6, yl-fs*.80, (n*fs*ADV+12)*outx(hl), fs*1.14, CREAM, fa); label(c, "rig.ts", xx, yl-58, 34, GREY, fa); typed(c, st, xx, yl, fs, k, mix(CREAM, BG, cl(hl*2)) if e <= 0 else CREAM, fa)
        if hl <= 0 or e > 0: rect(c, xx+k*fs*ADV+3, yl-fs*.66, 6, fs*.86, CREAM, fa)
    c.save(); c.clipRect(skia.Rect.MakeWH(W, LEDGE+4)); cat(c, t, 265, LEDGE, 430); c.restore()
    c.restore()
def hold_(t, a, b): return seg(t, a, .1)*(1-seg(t, b, .1))

# ------------------------------------------------------------------ 8. who did this
WS = 92.; WA = WS*ADV
RUST_Y = 676.
def why(c, t):
    S, M = T["why"], T["me"]; sh = io(seg(t, M-.10, .24)); out = 0
    if t > M-.12:                                    # the floor comes up to be the line Rust lands on, and swallows them
        k = seg(t, T["stack"]-.32, .31); yl = lerp(905, RUST_Y, io(k)); dn = in3(k)*900+yl-905; dots(c, 0, 0, .55)
        c.save(); c.clipRect(skia.Rect.MakeWH(W, yl+4)); c.translate(0, dn); rise(c, "Me.", 560, 890, 560, t, M+.62, step=.04, dur=.36); cat(c, t, 1460, 905, 800); c.restore(); rect(c, 0, yl, W, 6, LINE)
    if sh >= 1: return
    c.save(); c.clipRect(skia.Rect.MakeXYWH(0, H/2*sh, W, H*(1-sh))); c.clear(skia.Color4f(BG[0]/255, BG[1]/255, BG[2]/255, 1)); c.translate(0, H/2); c.scale(1, max(.001, 1-sh)); c.translate(0, -H/2); dots(c, 0, 300, .55); s = "aqt-rig why ~/.gitconfig"; x = W/2-(len(s)+1)*WA/2; y = 330.
    n = cl((t-S-.10)*30, 0, len(s)); sweep = seg(t, S+1.35, .30)
    c.save(); c.translate(0, -out*900)
    typed(c, s, x, y, WS, n, CREAM)
    if t < S+1.2: rect(c, x+int(n)*WA+2, y-WS*.66, WA*.9, WS*.86, CREAM)
    q = S+1.2
    for i, (a_, b_) in enumerate((("at", "rig.ts:5:9"), ("source", "base/gitconfig"))):
        if t > q+i*.12:
            yy = 520+i*120+(1-outx(seg(t, q+i*.12, .3)))*40; al = seg(t, q+i*.12, .08)
            label(c, a_, x, yy, WS, GREY, al)
            if i == 0 and sweep > 0:
                rect(c, x+8*WA, yy-WS*.80, len(b_)*WA*outx(sweep), WS*1.12, ORANGE)
            word(c, b_, x+8*WA, yy, WS, "monob" if i == 0 else "mono", mix(CREAM, BG, sweep) if i == 0 else CREAM, None, al, 0)
    c.restore()
    c.restore()
    if sh > 0:
        for yy in (H/2*sh, H-H/2*sh): rect(c, 0, yy-2, W, 5, CREAM, 1-sh*.5)

# ------------------------------------------------------------------ 9. the banner, built out of everything so far
Z = W/1120.; OY = (H-404*Z)/2
def BX(x): return x*Z
def BY(y): return OY+(y+22)*Z
R_HIT = [T["win"], T["mac"], T["linux"]]                       # each lands as it is named
CAT_HIT = T["cat"]
def banner(c, t):
    S = T["stack"]; up = 0.
    dots(c, 0, 0, .55*1)
    c.save()
    near = 1-io(seg(t, T["linux"]+.20, .66)); zc = lerp(1+.012*seg(t, T["brand"], 5), 2.05, near)
    px, py = lerp(W/2, BX(905), near), lerp(H/2, BY(228), near)
    if t < T["win"]: rust(c, t, S); c.restore(); return
    if zc != 1: c.translate(W/2, H/2); c.scale(zc, zc); c.translate(-px, -py)
    zz = io(seg(t, FINAL-.50, .49)); zk = 1+2.62*zz; cs_ = 3*Z/5.5*1.02; fx, fy = BX(905)+(112-264)*cs_, BY(166)+2+(160-296)*cs_   # its nose, matched to the astronaut's
    c.translate(lerp(0, W*.553-fx, zz), lerp(0, H*.448-fy, zz)); c.translate(fx, fy); c.scale(zk, zk); c.translate(-fx, -fy)
    g = outx(seg(t, R_HIT[0], .3)); rect(c, BX(905-155*g), BY(311), 310*Z*g, 2*Z, LINE)
    for x in (778, 995): rect(c, BX(x), BY(302), 36*Z, 9*Z, LINE, seg(t, R_HIT[0], .06))
    cat = in3(seg(t, CAT_HIT-.42, .42))
    for k, (name, y, hit) in enumerate((("Windows", 259, R_HIT[0]), ("macOS", 211, R_HIT[1]), ("Linux", 163, R_HIT[2]))):
        f = seg(t, hit-.36, .36) if k else 1
        if f <= 0: continue
        later = sum(ring(t-h, 30, 9)*3 for h in (*R_HIT, CAT_HIT) if h > hit-.001)
        unit(c, BX(766), BY(y)-(1-f*f)*900+later, name, 1 if t > hit+.35 else 0, 1.5*(1-f) * (1 if k % 2 else -1))
    # the tree and rig.ts
    J = R_HIT[2]+.25; jx, jy = BX(715), BY(233)
    for y in (185, 233, 281):
        u = io3(seg(t, J+.03, .32)); polyline(c, [(jx, jy), (jx, BY(y)), (BX(766), BY(y))], u, 5*Z)
    u = io3(seg(t, J+.03, .3)); polyline(c, [(jx, jy), (BX(665), jy)], u, 5*Z)
    fl = back(seg(t, J+.28, .35), 1.4) if t > J+.28 else 0
    if fl > 0:
        c.save(); c.translate(BX(597+34), BY(190+42)); c.scale(fl, fl); c.translate(-34*Z, -42*Z); c.scale(Z, Z)
        c.drawPath(svg("M0 0 H44 V6 H50 V12 H56 V18 H62 V24 H68 V84 H0 Z"), P(BG)); q = P(ORANGE, 1, 5)
        c.drawPath(svg("M0 0 H44 V6 H50 V12 H56 V18 H62 V24 H68 V84 H0 Z M44 0 V24 H68"), q)
        for i, (a_, b_, yy) in enumerate(((14, 32, 30), (14, 55, 45), (14, 45, 60))):
            v = outx(seg(t, J+.45+i*.07, .25)); c.drawLine(a_, yy, lerp(a_, b_, v), yy, q) if v > 0 else None
        c.restore(); label(c, "rig.ts", BX(631), BY(312), 30*Z*1.02, ORANGE, seg(t, J+.5, .1), "mono", .5)
    if t >= J: sq = .3*ring(t-J, 26, 8); square(c, jx, jy, 17*(1+.8*math.exp(-(t-J)*7)), ORANGE, 1, 0, 1+sq, 1-sq)
    # cat
    if t > CAT_HIT-.42:
        im = SPRITES[0]; w_, h_ = im.width(), im.height(); cs = 3*Z/5.5*1.02; q = .16*ring(t-CAT_HIT, 20, 7)
        br = .018*math.sin((t-CAT_HIT)*2.2) if t > CAT_HIT else 0
        wake = T["radio2"] if "radio2" in T else 1e9
        cx, by = BX(905), BY(166)+2-(1-cat)*900+sum(ring(t-h, 30, 9)*3 for h in (CAT_HIT,))
        c.save(); c.translate(cx, by); c.scale(1+q, 1-q+br); c.drawImageRect(im, skia.Rect.MakeXYWH(-w_*cs/2, -h_*cs, w_*cs, h_*cs), skia.SamplingOptions(skia.FilterMode.kNearest)); c.restore()
        for i, (x, y, s) in enumerate(((769, 105, 15), (741, 87, 19), (710, 67, 24))):
            b0 = CAT_HIT+.7+i*.35
            if t > b0: label(c, "z", BX(x-9), BY(y)-6*math.sin((t-b0)*1.6+i), s*Z*1.25, CREAM, seg(t, b0, .2))
    # lockup
    L = T["brand"]; k = .535*Z; x, y = BX(48)+5*k, BY(18+53)+46*k
    a = seg(t, L, .01)
    if a:
        for (i, j) in MARK:
            d = L+.02*(15-j)+.01*(i % 4); v = back(seg(t, d, .28), 1.5) if t > d else 0
            m = 2*3.6563*k; square(c, x+(i+.5)*m, y-9.5*k+(j+.5)*m, m*1.04*v, ORANGE)
        c.save(); c.clipRect(skia.Rect.MakeLTRB(0, y-60*k, W, y+160*k))
        for i in range(7):
            v = back(seg(t, L+.10+i*.04, .42), 1.1) if t > L+.10+i*.04 else 0
            if v > 0: glyph(c, i, x+148*k, y+(1-v)*200*k, k, CREAM)
        c.restore()
        rise(c, "machines as code.", BX(50), BY(18+227), 46*Z, t, L+.45, step=.018, align=0)
        s = "github.com/Aquitano/aqt-rig"; f = 28.5*Z
        typed(c, s, BX(50), BY(18+287), f, (t-T["url"])*54, CREAM, 1, "mono", True)
    c.restore()

def rust(c, t, S):
    """Rust lands on a line. The line opens like a drawer, there is source inside, and it shuts into the first machine."""
    O = S+1.36; X = T["win"]; yb = RUST_Y; o = io(seg(t, O, .34)); sh = io(seg(t, X-.46, .46))
    zc = 2.05; tw, th = 278*Z*zc, 44*Z*zc; tx, ty = W/2+(BX(766)-BX(905))*zc, H/2+(BY(259)-BY(228))*zc
    w0 = lerp(W, 1500, io(seg(t, S+.02, .4))); h = lerp(6, 330, o); x, y = W/2-w0/2, lerp(yb, 375, o)
    x, y, w, h = lerp(x, tx, sh), lerp(y, ty, sh), lerp(w0, tw, sh), lerp(h, th, sh)
    f = seg(t, S+.02, .24); q = t-S-.26; ex = in3(seg(t, O-.10, .24)); sq = .13*ring(q, 24, 8) if q > 0 else 0
    if ex < 1: c.save(); c.clipRect(skia.Rect.MakeWH(W, yb+2)); word(c, "Rust", W/2, yb-(1-f*f)*900+ex*560, 520, "slab", CREAM, lambda i, n, g: dict(sy=1-sq, sx=1+sq*.4)); c.restore()
    if sh < .5:
        if o <= .02: rect(c, x, yb, w, 6, LINE)
        else:
            c.drawPath(notched(x, y, x+w, y+h, 14*o+.01), P(LINE)); c.drawPath(notched(x+7, y+7, x+w-7, y+h-7, 12*o+.01), P((36, 36, 33))); c.drawPath(notched(x+36, y+34, x+w-36, y+h-34, 10*o+.01), P(BG))
            c.save(); c.clipRect(skia.Rect.MakeXYWH(x+36, y+34, w-72, max(1, h-68))); word(c, "open source", x+w/2, y+h/2+66*(1-sh), 236*(1-sh*.8), "slab", CREAM, lambda i, n, g: dict(dy=(1-outx(seg(t, O+.10+i*.018, .30)))*260), 1-seg(sh, .15, .3)); c.restore()
    else:
        k = w/278; c.save(); c.translate(x, y); c.scale(k/Z, k/Z*(h/w)/(44/278)); unit(c, 0, 0, "Windows", 0, 0); c.restore()

def unit(c, x, y, name, on, rot):
    c.save(); c.translate(x, y); c.scale(Z, Z); c.rotate(rot, 139, 22)
    c.drawPath(svg("M4 0 H274 V4 H278 V40 H274 V44 H4 V40 H0 V4 H4 Z"), P((115, 114, 107))); c.drawPath(svg("M5 2 H273 V5 H276 V39 H273 V42 H5 V39 H2 V5 H5 Z"), P((36, 36, 33)))
    rect(c, 8, 3, 262, 2, (52, 52, 50))
    for hx in (7, 264):
        c.save(); c.clipRect(skia.Rect.MakeXYWH(hx, 8, 7, 28))
        for i in range(-2, 8): c.drawLine(hx-1, 8+i*6+6, hx+8, 8+i*6-3, P((115, 114, 107), 1, 1.5))
        c.restore()
    c.drawPath(svg("M26 7 H161 V9 H163 V35 H161 V37 H26 V35 H24 V9 H26 Z"), P(BG))
    square(c, 38, 22, 8, ORANGE if on else MID); label(c, name, 51, 30, 24, CREAM)
    for i in range(6): rect(c, 178+i*9.7, 11, 4.5, 22, BG)
    rect(c, 243, 13, 9, 7, (115, 114, 107)); rect(c, 243, 24, 9, 7, ORANGE if on else MID)
    c.restore()

# ------------------------------------------------------------------
SCENES = [(0, title), (T["cut"], code_world), (T["fall"], falling), (T["word"], logo), (T["rigts"], rigts), (T["apply"]+.1, apply), (T["flood"]+.1, flood),
          (T["dot"]+.95, words), (T["sync"], sync), (T["file"]-.02, files), (T["why"], why), (T["stack"], banner)]
def draw(c, t):
    c.clear(skia.Color4f(BG[0]/255, BG[1]/255, BG[2]/255, 1))
    fn = None
    for at, f in SCENES:
        if t >= at: fn = f
    if fn: fn(c, t)
    if fn is rigts and t < T["rigts"]+.35: 
        for i in range(4):
            d = in3(seg(t, T["rigts"]+i*.035, .30)); glyph(c, i, WX+148*K, MARKY+9.5*K+d*900, K, CREAM, 1, d*25*(1 if i % 2 else -1))
