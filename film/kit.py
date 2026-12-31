"""Drawing and easing. Positions are pixels on a 1920x1080 canvas unless a scene says otherwise."""
import math, re, functools
from pathlib import Path
import numpy as np, skia

HERE = Path(__file__).resolve().parent
W, H = 1920, 1080
BG, CREAM, ORANGE = (13, 13, 12), (248, 246, 240), (255, 117, 66)
GREY, MID, DIM, PANEL, LINE = (150, 148, 138), (92, 91, 85), (58, 57, 53), (30, 30, 27), (115, 114, 107)
ADV = .612                              # Space Mono advance per em

def cl(u, a=0., b=1.): return a if u < a else b if u > b else u
def seg(t, a, d): return cl((t-a)/d)
def lerp(a, b, u): return a+(b-a)*u
def io(u): return u*u*u*(u*(6*u-15)+10)
def io3(u): return 4*u*u*u if u < .5 else 1-(-2*u+2)**3/2
def outx(u): return 1. if u >= 1 else 1-2**(-10*u)
def out3(u): return 1-(1-u)**3
def in3(u): return u**3
def back(u, s=1.7): u -= 1; return u*u*((s+1)*u+s)+1
def spring(t, w=16, z=.42):
    if t <= 0: return 0.
    d = w*math.sqrt(1-z*z); return 1-math.exp(-z*w*t)*(math.cos(d*t)+z*w/d*math.sin(d*t))
def ring(t, w=30, k=8):                 # decaying wobble after a hit
    return 0. if t <= 0 else math.exp(-k*t)*math.sin(w*t)
def mix(a, b, u): return tuple(lerp(p, q, u) for p, q in zip(a, b))

def P(col, a=1., stroke=0, cap=False):
    p = skia.Paint(AntiAlias=True); p.setColor4f(skia.Color4f(col[0]/255, col[1]/255, col[2]/255, cl(a)))
    if stroke:
        p.setStyle(skia.Paint.kStroke_Style); p.setStrokeWidth(stroke); p.setStrokeJoin(skia.Paint.kMiter_Join)
        if cap: p.setStrokeCap(skia.Paint.kSquare_Cap)
    return p

FILES = {"slab": "ZillaSlab-Bold.ttf", "mono": "SpaceMono-Regular.ttf", "monob": "SpaceMono-Bold.ttf"}
@functools.lru_cache(None)
def face(n): return skia.Typeface.MakeFromFile(str(HERE/"fonts"/FILES[n]))
@functools.lru_cache(4096)
def font(n, size):
    f = skia.Font(face(n), size); f.setSubpixel(True); f.setEdging(skia.Font.Edging.kAntiAlias); f.setHinting(skia.FontHinting.kNone); return f
@functools.lru_cache(4096)
def widths(n, size, s): return tuple(font(n, size).getWidths(font(n, size).textToGlyphs(s)))
def width(n, size, s): return sum(widths(n, size, s))
@functools.lru_cache(1024)
def bounds(n, size, ch): return font(n, size).getBounds(font(n, size).textToGlyphs(ch))[0]

def rect(c, x, y, w, h, col, a=1.): c.drawRect(skia.Rect.MakeXYWH(x, y, w, h), P(col, a))
def square(c, x, y, s, col=ORANGE, a=1., rot=0., sx=1., sy=1.):
    """A cell, centred on x, y."""
    if a <= 0 or s <= 0: return
    r = s*.055
    c.save(); c.translate(x, y)
    if rot: c.rotate(rot)
    if sx != 1 or sy != 1: c.scale(sx, sy)
    c.drawRoundRect(skia.Rect.MakeXYWH(-s/2, -s/2, s, s), r, r, P(col, a)); c.restore()
def label(c, s, x, y, size, col=CREAM, a=1., f="mono", align=0.):
    if a <= 0 or not s: return
    size = round(size*8)/8
    c.drawString(s, x-align*width(f, size, s), y, font(f, size), P(col, a))

def word(c, s, x, y, size, f="slab", col=CREAM, fn=None, a=1., align=.5):
    """Each glyph can move on its own: fn(i, n, gx) -> dict(dx, dy, rot, s, a, col, sy)."""
    ws = widths(f, size, s); x -= align*sum(ws); ft = font(f, size); n = len(s)
    for i, (ch, w) in enumerate(zip(s, ws)):
        if ch != " ":
            k = fn(i, n, x+w/2) if fn else None
            if k is None: c.drawString(ch, x, y, ft, P(col, a))
            elif k.get("a", 1) > 0:
                c.save(); c.translate(x+w/2+k.get("dx", 0), y+k.get("dy", 0))
                if "py" in k: c.translate(0, k["py"])
                c.rotate(k.get("rot", 0)); c.scale(k.get("s", 1)*k.get("sx", 1), k.get("s", 1)*k.get("sy", 1))
                if "py" in k: c.translate(0, -k["py"])
                c.drawString(ch, -w/2, 0, ft, P(k.get("col", col), a*k.get("a", 1))); c.restore()
        x += w

def rise(c, s, x, y, size, t, t_in, t_out=1e9, f="slab", col=CREAM, step=.028, align=.5, down=False, dur=.5, top=.92, bot=.27):
    """Letters come up through a slit under the baseline and leave through the same one."""
    if t < t_in or t > t_out+.6: return
    w = width(f, size, s); x0 = x-align*w; h = size*(top+bot)
    c.save(); c.clipRect(skia.Rect.MakeLTRB(x0-size*.4, y-size*top*1.15, x0+w+size*.4, y+size*bot))
    def fn(i, n, gx):
        u = outx(seg(t, t_in+i*step, dur)); o = in3(seg(t, t_out+i*step*.6, .24))
        return dict(dy=(1-u)*h+h*1.3*o, rot=(1-u)*9*(1 if i % 2 else -1)+o*7)
    word(c, s, x0, y, size, f, col, fn, align=0); c.restore()

def typed(c, s, x, y, size, n, col=CREAM, a=1., f="mono", hot=None, spans=()):
    """Mono text cut after n characters. spans: (start, end, colour)."""
    adv = size*ADV; ft = font(f, size)
    for i, ch in enumerate(s[:int(max(0, n))]):
        if ch == " ": continue
        k = col
        for p, q, kk in spans:
            if p <= i < q: k = kk
        age = n-i
        c.drawString(ch, x+i*adv, y, ft, P(mix(ORANGE, k, cl(age/3)) if hot else k, a))

def notched(x0, y0, x1, y1, s):
    p = skia.Path(); q = [(x0+s, y0), (x1-s, y0), (x1-s, y0+s), (x1, y0+s), (x1, y1-s), (x1-s, y1-s), (x1-s, y1), (x0+s, y1), (x0+s, y1-s), (x0, y1-s), (x0, y0+s), (x0+s, y0+s)]
    p.moveTo(*q[0]); [p.lineTo(*v) for v in q[1:]]; p.close(); return p

def polyline(c, pts, u, w, col=ORANGE, a=1.):
    """The first share u of a line made of straight runs. Returns its tip."""
    L = [math.dist(p, q) for p, q in zip(pts, pts[1:])]; left = sum(L)*cl(u)
    path = skia.Path(); path.moveTo(*pts[0]); tip = pts[0]
    for (p, q), l in zip(zip(pts, pts[1:]), L):
        if left <= 0: break
        k = min(1, left/l) if l else 1; tip = (lerp(p[0], q[0], k), lerp(p[1], q[1], k)); path.lineTo(*tip); left -= l
    if u > 0: c.drawPath(path, P(col, a, w, True))
    return tip

# ---------------------------------------------------------------- brand art, straight from the banner
SVG = (HERE/"art/banner-dark.svg").read_text(encoding="utf8")
_m = re.search(r'aria-label="aqt-rig".*?<path[^>]* d="([^"]+)"', SVG, re.S).group(1)
def svg(d):
    """M L H V C Z with absolute coordinates, which is all the banner uses."""
    p = skia.Path(); x = y = 0; cmd = None; k = re.findall(r"[MLHVCZ]|-?\d*\.?\d+", d); i = 0
    def take(n):
        nonlocal i; v = [float(q) for q in k[i:i+n]]; i += n; return v
    while i < len(k):
        if k[i].isalpha(): cmd = k[i]; i += 1
        if cmd == "Z": p.close(); continue
        if cmd == "M": x, y = take(2); p.moveTo(x, y); cmd = "L"
        elif cmd == "L": x, y = take(2); p.lineTo(x, y)
        elif cmd == "H": x, = take(1); p.lineTo(x, y)
        elif cmd == "V": y, = take(1); p.lineTo(x, y)
        elif cmd == "C": v = take(6); p.cubicTo(*v); x, y = v[4:]
        else: raise ValueError(cmd)
    return p
_mark = svg(_m); _mark.setFillType(skia.PathFillType.kEvenOdd)
MARK = [(x, y) for y in range(16) for x in range(16) if _mark.contains(x*2+1, y*2+1)]
def _layers():
    """The three slabs of the stack: connected groups of cells, bottom one first."""
    left, groups = set(MARK), []
    while left:
        todo, g = [left.pop()], set()
        while todo:
            x, y = todo.pop(); g.add((x, y))
            for q in ((x+1, y), (x-1, y), (x, y+1), (x, y-1)):
                if q in left: left.remove(q); todo.append(q)
        groups.append(g)
    groups.sort(key=lambda g: -max(y for _, y in g))
    return {p: i for i, g in enumerate(groups) for p in g}
LAYER = _layers()
_w = SVG[SVG.index('translate(148 0) scale(1 1)'):]
GLYPHS = [(svg(d), float(dx))
          for d, dx in re.findall(r'<path fill-rule="evenodd" d="([^"]+)" transform="translate\(([-\d.]+) 0\)"/>', _w)[:7]]
for g, _ in GLYPHS: g.setFillType(skia.PathFillType.kEvenOdd)
