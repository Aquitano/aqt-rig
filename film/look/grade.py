"""Develops the linear frames of film.py: glow, sun shafts, a film curve, grain. python grade.py in_dir out_dir"""
import sys, json, os; os.environ["OPENCV_IO_ENABLE_OPENEXR"] = "1"
import numpy as np, cv2, OpenEXR; from pathlib import Path
from concurrent.futures import ProcessPoolExecutor
EXPO = dict(a=1.75, b=1.75, c=1.75, d=1.55)
def film(x):
    """Black stays black, light rolls off instead of clipping, and hot colours drift towards white."""
    x = np.maximum(x, 0); l = x.max(2, keepdims=True); k = np.clip((l-1.2)/9, 0, .72); x = x*(1-k)+l*k*np.array((.80, .93, 1.), np.float32)
    x = x*.72; y = (x*(2.51*x+.03))/(x*(2.43*x+.59)+.14); return np.clip(y, 0, 1)
def read(p):
    with OpenEXR.File(str(p)) as f: c = f.channels(); k = next(k for k in c if "RGB" in k); return np.ascontiguousarray(c[k].pixels[..., 2::-1].astype(np.float32))
def blur(x, s): return cv2.GaussianBlur(x, (0, 0), s)
def job(a):
    p, q, i = a; im = read(p); im = np.nan_to_num(np.minimum(im, 60)); H, W = im.shape[:2]; m = json.loads(p.with_suffix(".json").read_text()); im = im*EXPO.get(m["shot"], 1.6)
    s = cv2.resize(im, (480, 270), interpolation=cv2.INTER_AREA); hot = np.maximum(s-.9, 0); sat = np.clip((s[..., 2:3]-s[..., 0:1]*2.2)/.5, 0, 1)*np.clip((s[..., 2:3]-(.95 if m["shot"] == "c" else .42))/.3, 0, 1)*(m["shot"] not in "ab"); hot = np.minimum(np.maximum(hot, s*sat*.62), 14)
    g = .42*blur(hot, 2.2)+.32*blur(hot, 7)+.26*blur(hot, 24)
    if m["shot"] not in "ab": g = g+.05*cv2.GaussianBlur(hot, (0, 0), sigmaX=60, sigmaY=.8)*np.array((1.1, 1., .9), np.float32)      # the lens stretches lights sideways
    if m["sun"]:
        x, y = m["sun"]; c = np.array([x*480, y*270]); Y_, X_ = np.mgrid[0:270, 0:480]; near = np.clip(1.6-np.hypot(X_-c[0], Y_-c[1])/16, 0, 1)[..., None].astype(np.float32); light_ = np.minimum(np.maximum(s-6, 0), 24)*near; hot = hot*(1-near); acc = np.zeros_like(s); w = 0
        for k in range(56):                                                    # shafts: the light smeared away from the sun, cut by what stands in front
            z = 1+.040*k; M = np.float32([[z, 0, c[0]*(1-z)], [0, z, c[1]*(1-z)]]); f = .955**k; acc += f*cv2.warpAffine(light_, M, (480, 270)); w += f
        g = .42*blur(hot, 2.2)+.32*blur(hot, 7)+.26*blur(hot, 24)+2.6*blur(acc/w, 2.4)+.22*blur(light_, 7)+.60*blur(light_, 15)+1.0*blur(light_, 46)+.09*cv2.GaussianBlur(light_, (0, 0), sigmaX=110, sigmaY=.8)*np.array((1.15, 1, .85), np.float32)
    im = im+cv2.resize(g, (W, H), interpolation=cv2.INTER_CUBIC)
    yy, xx = np.mgrid[0:H, 0:W].astype(np.float32); d = np.hypot((xx-W/2)/(W/2), (yy-H/2)/(H/2)*.8); im = im*(1-.42*np.clip(d-.45, 0, 1)**1.5)[..., None]
    y = film(im); y = np.where(y <= .0031308, y*12.92, 1.055*np.maximum(y, 1e-9)**(1/2.4)-.055)
    y = y+np.array((.010, .004, .0), np.float32)*(1-y)**6                                                                          # a little blue in the blacks
    r = np.random.default_rng(i); n = blur(r.standard_normal((H, W)).astype(np.float32), .62*W/1920+.25); y = y+(n/n.std()*.0105*(.35+.65*np.sqrt(np.clip(1-y.mean(2), 0, 1))))[..., None]
    t = i/60; y = y*min(1, t/.35)**1.5 if t < .35 and m["shot"] == "a" else y
    dest = q / (p.stem + ".png")
    tmp = dest.with_suffix(".part.png")
    pixels = (np.clip(y, 0, 1)*255+.5).astype(np.uint8)
    if not cv2.imwrite(str(tmp), pixels, [cv2.IMWRITE_PNG_COMPRESSION, 1]):
        raise OSError(f"Could not write {dest}")
    tmp.replace(dest)
if __name__ == "__main__":
    a, b = Path(sys.argv[1]), Path(sys.argv[2]); b.mkdir(parents=True, exist_ok=True)
    with ProcessPoolExecutor(10) as ex: list(ex.map(job, [(p, b, int(p.stem[2:])) for p in sorted(a.glob("f_*.exr")) if p.with_suffix(".json").exists()]))
