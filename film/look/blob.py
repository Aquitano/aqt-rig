"""One room, three computers, one round cat. blender -b -P look/blob.py -- out width spp t0 t1 step ; env AT="t t" for single pictures.
t 0-10 is the opening; t 20-26 is the same room at the end."""
import bpy, sys, os, json, math, random, bmesh; from pathlib import Path; from mathutils import Vector
import numpy as np, wave
ROOT = Path(__file__).resolve().parent.parent; sys.path[:0] = [str(ROOT/"look")]; from cut2 import plan
OUT, WID, SPP, T0, T1, STEP = sys.argv[sys.argv.index("--")+1:][:6]; OUT = Path(OUT); OUT.mkdir(parents=True, exist_ok=True); PL = plan("tube"); globals().update(PL["ev"]); SAY = PL["say"]
sin, cos, pi, exp = math.sin, math.cos, math.pi, math.exp
bpy.ops.wm.read_factory_settings(use_empty=True); sc = bpy.context.scene; col = sc.collection
def cl(u): return max(0., min(1., u))
def ss(t, a, d): u = cl((t-a)/d); return u*u*(3-2*u)
def lerp(a, b, u): return a+(b-a)*u
def bump(t, a, w): return exp(-((t-a)/w)**2)
def ring_(t): return 0 if t <= 0 else exp(-8*t)*sin(30*t)
def hold(t, a, b, d=.14): return ss(t, a, d)-ss(t, b, d)
def tr(t, *ks):
    if t <= ks[0][0]: return ks[0][1]
    for (a, x, *_), (b, y, *e) in zip(ks, ks[1:]):
        if t < b: u = (t-a)/(b-a); u = u if e and e[0] == "l" else u*u*(3-2*u); return lerp(x, y, u)
    return ks[-1][1]
# ---- materials
def mat(name, c, rough=.6, metal=0, emit=0, coat=0, sss=0):
    m = bpy.data.materials.new(name); m.use_nodes = True; b = m.node_tree.nodes["Principled BSDF"]; I = b.inputs; I["Base Color"].default_value = (*c, 1); I["Roughness"].default_value = rough; I["Metallic"].default_value = metal
    I["Emission Color"].default_value = (*c, 1); I["Base Color"].default_value = (.004, .004, .005, 1) if emit is None else (*c, 1); emit = emit or 0; I["Emission Strength"].default_value = emit; I["Coat Weight"].default_value = coat; I["Coat Roughness"].default_value = .25
    if sss: I["Subsurface Weight"].default_value = sss; I["Subsurface Radius"].default_value = (.35, .12, .04); I["Subsurface Scale"].default_value = .25
    return m
def noise_mat(name, c0, c1, scale, rough=.6, stretch=(1, 1, 1), bump_=0, coat=0):
    m = mat(name, c0, rough, coat=coat); n, l = m.node_tree.nodes, m.node_tree.links; tc, mp, nz, rp = n.new("ShaderNodeTexCoord"), n.new("ShaderNodeMapping"), n.new("ShaderNodeTexNoise"), n.new("ShaderNodeValToRGB"); b = n["Principled BSDF"]
    mp.inputs["Scale"].default_value = stretch; nz.inputs["Scale"].default_value = scale; nz.inputs["Detail"].default_value = 5; rp.color_ramp.elements[0].color = (*c0, 1); rp.color_ramp.elements[1].color = (*c1, 1); rp.color_ramp.elements[0].position = .35; rp.color_ramp.elements[1].position = .68
    l.new(tc.outputs["Object"], mp.inputs[0]); l.new(mp.outputs[0], nz.inputs["Vector"]); l.new(nz.outputs[0], rp.inputs[0]); l.new(rp.outputs[0], b.inputs["Base Color"])
    if bump_: bp = n.new("ShaderNodeBump"); bp.inputs["Strength"].default_value = bump_; l.new(nz.outputs[0], bp.inputs["Height"]); l.new(bp.outputs[0], b.inputs["Normal"])
    return m
def link(o, p=None, loc=(0, 0, 0)): col.objects.link(o); o.parent = p; o.location = loc; return o
def empty(n, loc=(0, 0, 0), p=None): return link(bpy.data.objects.new(n, None), p, loc)
def box(size, m, loc, p=None, bev=.02, rot=(0, 0, 0), seg=2):
    bm = bmesh.new(); bmesh.ops.create_cube(bm, size=1); [setattr(v, "co", Vector((v.co.x*size[0], v.co.y*size[1], v.co.z*size[2]))) for v in bm.verts]; me = bpy.data.meshes.new("b"); bm.to_mesh(me); bm.free(); me.materials.append(m); o = link(bpy.data.objects.new("b", me), p, loc); o.rotation_euler = rot
    if bev: q = o.modifiers.new("v", "BEVEL"); q.width = min(bev, min(size)*.45); q.segments = seg
    return o
def lathe(prof, m, loc=(0, 0, 0), p=None, n=40):
    vs = [(r*cos(2*pi*k/n), r*sin(2*pi*k/n), z) for r, z in prof for k in range(n)]; fs = [(i*n+k, i*n+(k+1) % n, (i+1)*n+(k+1) % n, (i+1)*n+k) for i in range(len(prof)-1) for k in range(n)]; me = bpy.data.meshes.new("l"); me.from_pydata(vs, [], fs); me.materials.append(m); [setattr(f, "use_smooth", True) for f in me.polygons]; return link(bpy.data.objects.new("l", me), p, loc)
FONT = {}
def text(s, size, m, loc, p=None, rot=(pi/2, 0, 0), font="SpaceMono-Bold", al="LEFT"):
    if font not in FONT: f_ = next((ROOT/"fonts").glob(font+"*"), None); FONT[font] = bpy.data.fonts.load(str(f_)) if f_ else None
    d = bpy.data.curves.new("t", "FONT"); d.body = s; d.size = size; d.align_x = al; d.align_y = "TOP"; d.materials.append(m)
    if FONT[font]: d.font = FONT[font]
    o = link(bpy.data.objects.new("t", d), p, loc); o.rotation_euler = rot; return o
def blobmesh(parts, m, vox=.035, smooth=10):
    """Balls and cones melted into one soft shape. parts: (centre, radii, tilt)"""
    obs = []
    for c, r, rot in parts: bpy.ops.mesh.primitive_uv_sphere_add(segments=48, ring_count=24, radius=1, location=c, rotation=rot); o = bpy.context.object; o.scale = r; obs.append(o)
    with bpy.context.temp_override(active_object=obs[0], object=obs[0], selected_objects=obs, selected_editable_objects=obs): bpy.ops.object.join()
    o = obs[0]; bpy.context.view_layer.objects.active = o; bpy.ops.object.select_all(action="DESELECT"); o.select_set(True); bpy.ops.object.transform_apply(location=True, rotation=True, scale=True)
    q = o.modifiers.new("r", "REMESH"); q.mode = "VOXEL"; q.voxel_size = vox; w = o.modifiers.new("s", "SMOOTH"); w.iterations = smooth; w.factor = .5
    dg = bpy.context.evaluated_depsgraph_get(); me = bpy.data.meshes.new_from_object(o.evaluated_get(dg)); bpy.data.objects.remove(o); me.materials.clear(); me.materials.append(m); [setattr(f, "use_smooth", True) for f in me.polygons]; return bpy.data.objects.new("blob", me)
# ---- the cat: one soft shape, one colour, a very small face
EYE = mat("eye", (.004, .004, .004), .10, coat=1); GLOWEYE = mat("ge", (1, .93, .80), .5, emit=None); INMOUTH = mat("im", (.012, .004, .004), .7)
def skin(name, c, c2, rough=.50):
    """Matte and a little soft, like vinyl that has been handled. The colour is painted on the points, so marks have soft edges."""
    m = mat(name, c, rough, coat=.10, sss=.25); m.node_tree.nodes["Principled BSDF"].inputs["Subsurface Radius"].default_value = (.30, .10, .05); n, l = m.node_tree.nodes, m.node_tree.links; v = n.new("ShaderNodeVertexColor"); v.layer_name = "Col"; l.new(v.outputs[0], n["Principled BSDF"].inputs["Base Color"])
    z, u = n.new("ShaderNodeTexNoise"), n.new("ShaderNodeBump"); z.inputs["Scale"].default_value = 26; u.inputs["Strength"].default_value = .035; l.new(z.outputs[0], u.inputs["Height"]); l.new(u.outputs[0], n["Principled BSDF"].inputs["Normal"]); m["c"], m["c2"] = c, c2; return m
def paint(o, f): a = o.data.color_attributes.new("Col", "FLOAT_COLOR", "POINT"); [setattr(a.data[i], "color", (*f(v.co), 1)) for i, v in enumerate(o.data.vertices)]
KINDS = dict(loaf=dict(c=(.83, .20, .035), c2=(.83, .20, .035), r=(.82, .74, .74), z=.94, ear=1., eye=.058, face=.20, w=.27),
 bean=dict(c=(.83, .20, .035), c2=(.83, .20, .035), r=(.66, .60, .92), z=1.10, ear=.95, eye=.055, face=.42, w=.22),
 night=dict(c=(.022, .022, .028), c2=(.022, .022, .028), r=(.82, .74, .74), z=.94, ear=1., eye=.085, face=.18, w=.27, pale=1),
 cream=dict(c=(.80, .62, .42), c2=(.72, .20, .045), r=(.82, .74, .74), z=.94, ear=1., eye=.058, face=.20, w=.27, tips=1))
def make_cat(sc_=1., kind=None):
    K = KINDS[kind or os.environ.get("KIND", "loaf")]; rx, ry, rz = K["r"]; cz = K["z"]; q = type("Cat", (), {})(); q.root = empty("cat"); q.sq = empty("sq", (0, 0, 0), q.root); q.top = empty("top", (0, 0, .28), q.sq); M = skin("skin", K["c"], K["c2"]); c, c2 = K["c"], K["c2"]
    ex, ez = .50*rx, cz+rz*.80; ears = [((s*(ex+.030*k), .02, ez+.078*k), (.150-.032*k, .085-.014*k, .095), (0, s*.35, 0)) for s in (-1, 1) for k in range(4)]
    o = blobmesh([((0, 0, cz), (rx, ry, rz), (0, 0, 0)), *[((s*(ex+.020*k), .02, ez+.052*k), (.205-.030*k, .120-.012*k, .105-.006*k), (0, s*.30, 0)) for s in (-1, 1) for k in range(5)]], M, .030, 12); tip = cz+rz*.98
    paint(o, lambda v: tuple(np.array(c)+(np.array(c2)-np.array(c))*cl((v.z-tip)/.07)) if K.get("tips") else c); q.body = link(o, q.top, (0, 0, -.28)); bpy.context.view_layer.update()
    def on(x, z):
        ok, hit, nr, _ = o.ray_cast(Vector((x, -3, z)), Vector((0, 1, 0))); return hit, nr
    fz = cz+rz*K["face"]; q.eyes = []; er = K["eye"]
    for s in (-1, 1):
        h, nr = on(s*K["w"], fz); e = empty("e", h+Vector((0, 0, -.28)), q.top); e.rotation_euler = (-nr).to_track_quat("Y", "Z").to_euler(); m_ = mat("pale", (.95, .80, .42), .25, coat=1, emit=None) if K.get("pale") else EYE; x = lathe([(0, -er), (er*.62, -er*.8), (er*.95, -er*.3), (er*.95, er*.3), (er*.62, er*.8), (0, er)], m_, (0, -.004, 0), e, 28); x.scale = (.92, .42, 1.08)
        if K.get("pale"): m_.node_tree.nodes["Principled BSDF"].inputs["Base Color"].default_value = (.90, .62, .16, 1); y = lathe([(0, -er*.72), (er*.30, 0), (0, er*.72)], EYE, (0, -er*.40, 0), e, 16); y.scale = (1, .4, 1)
        box((.020, .008, .020), GLOWEYE, (-er*.28, -er*.42, er*.35), e, .008); q.eyes.append(e)
    h, nr = on(0, fz-.075); q.mouth = empty("m", h+Vector((0, .004, -.28)), q.top); q.mouth.rotation_euler = (-nr).to_track_quat("Y", "Z").to_euler(); x = lathe([(.074*cos(-pi/2+pi*k/14)+1e-4, .062*sin(-pi/2+pi*k/14)) for k in range(15)], INMOUTH, (0, 0, 0), q.mouth, 28); x.scale = (1, .16, 1)
    q.arms, q.legs, q.tail = [], [], []
    for s in (-1, 1): a = empty("a", (s*rx*.90, -.04, cz+.10-.28), q.top); x = blobmesh([((0, 0, -.04-.085*k), (.125+.012*k, .125+.012*k, .13), (0, 0, 0)) for k in range(5)], M, .028, 5); paint(x, lambda v: c); link(x, a); q.arms.append(a)
    for s in (-1, 1): g = empty("l", (s*.32, 0, .16), q.root); x = blobmesh([((0, 0, .10), (.20, .20, .22), (0, 0, 0)), ((0, -.03, -.05), (.20, .22, .11), (0, 0, 0))], M, .028, 5); paint(x, lambda v: c); link(x, g); q.legs.append(g)
    p_ = empty("t0", (0, ry*.86, .20), q.top)
    for i in range(7): x = blobmesh([((0, .09, 0), (.078-.003*i, .14, .078-.003*i), (0, 0, 0))], M, .026, 2); paint(x, (lambda v: c2) if i > 4 else (lambda v: c)); link(x, p_); q.tail.append(p_); p_ = empty("t", (0, .165, 0), p_)
    q.all = [q.root, q.sq, q.top, q.mouth, *q.eyes, *q.arms, *q.legs, *q.tail]; q.root.scale = (sc_,)*3; return q
def set_cat(q, t, x=0, y=0, hop=0, squash=0, turn=0, yaw=0, nod=0, roll=0, lid=0, arm=((.0, .42), (.0, .42)), talk=0, feet=(0, 0), brow=0):
    s = q.root.scale[0]; q.root.location = (x, y, hop); q.root.rotation_euler = (0, 0, turn); br = .012*sin(t*2.4); q.sq.scale = (1+squash*.5-br*.4, 1+squash*.5-br*.4, 1-squash+br); q.top.rotation_euler = (nod, roll, yaw)
    for e in q.eyes: e.scale = (1+.10*cl(lid), 1, max(.10, 1-.90*cl(lid)))
    q.mouth.scale = (1-.22*cl(talk), 1, .15+.95*cl(talk))
    for a, sg, (fw, out) in zip(q.arms, (-1, 1), arm): a.rotation_euler = (-fw, -sg*out, 0)
    for g, f, sg in zip(q.legs, feet, (-1, 1)): g.location = (sg*.32, -.03, .16+max(0, f)*.16); g.rotation_euler = (-.5*max(0, f), 0, 0)
    for i, o in enumerate(q.tail): o.rotation_euler = (.55 if i == 0 else .30 if i < 4 else -.10, 0, .16*sin(t*2.6-i*.6)+(.35 if i == 0 else 0))
# ---- the room
WAL = noise_mat("wall", (.115, .150, .135), (.135, .175, .155), 3, .85, bump_=.05); WOOD = noise_mat("wood", (.055, .022, .010), (.115, .050, .022), 2.2, .32, (1, 6, .35), .06, .3); PANEL = noise_mat("panel", (.030, .016, .010), (.055, .028, .015), 2.5, .38, (5, 1, .4), .05, .25)
FLOOR = noise_mat("floor", (.030, .026, .022), (.060, .050, .040), 1.2, .16, bump_=.015, coat=.5); BRASS = mat("brass", (.70, .42, .14), .25, 1); BLK = mat("blk", (.012, .012, .014), .35); CREAMM = mat("creamm", (.72, .62, .46), .55); STEEL = mat("steel", (.16, .17, .19), .32, .9); CARD_ = noise_mat("card", (.26, .15, .07), (.34, .20, .10), 6, .85); RED = noise_mat("rug", (.30, .045, .015), (.36, .06, .02), 40, .95, bump_=.2); GREEN = mat("leaf", (.03, .12, .035), .45)
XS = (-6.2, 0., 6.2); box((40, 24, .2), FLOOR, (0, -5, -.1), None, 0); box((40, .3, 14), WAL, (0, 3.15, 6), None, 0); box((40, .16, 2.5), PANEL, (0, 2.98, 1.25), None, 0); box((40, .24, .12), PANEL, (0, 2.92, 2.55), None, .03); box((40, .22, .34), PANEL, (0, 2.92, .17), None, .03)
[box((1.55, .06, 1.55), PANEL, (-19+i*1.9, 2.90, 1.35), None, .05, seg=3) for i in range(21)]
[box((.012, 24, .004), BRASS, (-18+3.1*i, -5, .001), None, 0) for i in range(13)]; [box((40, .012, .004), BRASS, (0, -14+3.1*i, .001), None, 0) for i in range(6)]
SCRM, SCR_TX = [], []
def lampshade(x):
    p = empty("lp", (x, -.2, 5.05)); lathe([(.78, 0), (.76, .04), (.30, .42), (.10, .52), (.05, .60)], BRASS, (0, 0, 0), p); lathe([(.02, .55), (.02, 6)], BLK, (0, 0, 0), p, 8); bm_ = mat("bulb", (1, .74, .42), .5, emit=None); lathe([(0, -.02), (.16, .04), (.20, .16), (.12, .30)], bm_, (0, 0, 0), p, 20)
    d = bpy.data.lights.new("L", "SPOT"); d.color = (1, .72, .42); d.spot_size = 2.15; d.spot_blend = .6; d.shadow_soft_size = .25; o = link(bpy.data.objects.new("L", d), None, (x, -.2, 5.0)); return bm_, d
LAMPS = [lampshade(x) for x in XS]
def screen(p, w, h, loc, rz, stand=True):
    g = empty("mon", loc, p); g.rotation_euler = (0, 0, rz); box((w+.16, .12, h+.16), BLK, (0, 0, h/2+(.42 if stand else .05)), g, .05, seg=3); m = mat("scr", (.10, .22, .24), .22, emit=None); z0 = h/2+(.42 if stand else .05); box((w, .02, h), m, (0, -.065, z0), g, .01); tm = mat("st", (1, .86, .62), .5, emit=None); tx = text("", h*.26, tm, (-w/2+.14, -.085, z0+h/2-.16), g)
    if stand: box((.14, .10, .5), BLK, (0, .06, .22), g, .03); lathe([(.42, 0), (.40, .05), (0, .06)], BLK, (0, .05, 0), g, 30)
    d = bpy.data.lights.new("S", "AREA"); d.size = w; d.color = (.55, .85, .90); d.energy = 0; o = link(bpy.data.objects.new("S", d), g, (0, -.14, z0)); o.rotation_euler = (pi/2, 0, 0); return m, tm, tx, d
# the laptop's corner: a proper desk
p = empty("s0", (XS[0], 0, 0)); box((3.5, 1.5, .13), WOOD, (1.0, 1.55, 1.42), p, .04); [box((.13, .13, 1.36), WOOD, (1.0+sx*1.6, 1.55+sy*.6, .68), p, .03) for sx in (-1, 1) for sy in (-1, 1)]; box((1.2, 1.2, .5), WOOD, (1.95, 1.55, 1.1), p, .03); lathe([(.05, 0), (.06, .02), (.05, .04)], BRASS, (1.95, .92, 1.08), p, 12)
box((1.75, 1.05, .07), STEEL, (.85, 1.35, 1.52), p, .03); S0 = screen(p, 1.7, 1.12, (.85, 1.85, 1.50), 0, False); lathe([(.17, 0), (.19, .36)], CREAMM, (-.35, 1.35, 1.49), p, 24); lathe([(1.7, 0), (1.68, .03), (0, .035)], RED, (0, -.6, 0), p, 60); box((1.5, .08, 1.15), BRASS, (.9, 2.95, 4.15), p, .03); box((1.32, .06, .97), CREAMM, (.9, 2.91, 4.15), p, 0); o = lathe([(.30, 0), (.30, .02), (0, .02)], mat("sun", (.80, .22, .04), .6), (.9, 2.86, 4.15), p, 40); o.rotation_euler = (pi/2, 0, 0)
lathe([(.30, 0), (.42, .62), (.38, .62), (.36, .55), (0, .55)], CREAMM, (-1.75, 1.9, 0), p, 30); rd = random.Random(2)
for k in range(11): a = k*2.4; o = lathe([(0, 0), (.10, .5), (.13, .95), (.07, 1.35), (0, 1.6)], GREEN, (-1.75+.10*cos(a), 1.9+.10*sin(a), .5), p, 10); o.scale = (1, .25, .75+.4*rd.random()); o.rotation_euler = (.42*sin(a+pi/2)*rd.uniform(.5, 1.2), .42*cos(a)*rd.uniform(.5, 1.2), a)
# the desktop's corner: a door on boxes
p = empty("s1", (XS[1], 0, 0)); box((3.5, 1.4, .11), CREAMM, (1.0, 1.55, 1.42), p, .02); lathe([(.09, 0), (.10, .08), (.06, .12)], BRASS, (-.45, 1.2, 1.47), p, 16); [box((1.0, 1.1, .66), CARD_, (1.0+sx*1.1+.05*k, 1.55, .34+.68*k), p, .02, (0, 0, .06*(-1)**k*sx)) for sx in (-1, 1) for k in (0, 1)]; S1 = screen(p, 2.0, 1.25, (1.0, 1.65, 1.47), 0); box((1.5, .08, 1.15), BLK, (.9, 2.95, 4.3), p, .03, (0, .16, 0)); box((1.32, .06, .97), CREAMM, (.9, 2.91, 4.3), p, 0, (0, .16, 0)); box((.60, 1.0, 1.25), BLK, (3.35, 1.7, .63), p, .04); box((1.0, .45, .05), BLK, (.9, 1.08, 1.50), p, .02)
# the server's corner: a rack
p = empty("s2", (XS[2], 0, 0)); LEDM = [mat("led%d" % i, c, .5, emit=None) for i, c in enumerate(((.1, 1, .25), (1, .30, .04), (.2, .55, 1)))]; rl = random.Random(5)
for i in range(3):
    x = -1.35+i*1.42; box((1.34, 1.3, 4.0), BLK, (x, 1.95, 2.0), p, .05); [box((1.18, .05, .20), STEEL, (x, 1.28, .35+.27*k), p, .015) for k in range(13) if not (i == 1 and 5 <= k <= 9)]; [box((.045, .02, .045), rl.choice(LEDM), (x-.48+.10*j, 1.245, .35+.27*k), p, 0) for k in range(13) for j in range(5) if rl.random() < .6 and not (i == 1 and 5 <= k <= 9)]
S2 = screen(p, 1.10, 1.02, (.07, 1.30, 1.62), 0, False); SCREENS = [S0, S1, S2]
CAT = make_cat(1.22)
if os.environ.get("LINEUP"): MORE = [(make_cat(1.22, k), k) for k in KINDS]
def area(e, c, loc, at, size): d = bpy.data.lights.new("A", "AREA"); d.energy = e; d.color = c; d.size = size; o = link(bpy.data.objects.new("A", d), None, loc); o.rotation_euler = (Vector(at)-Vector(loc)).to_track_quat("-Z", "Y").to_euler(); o.visible_glossy = False; o.visible_camera = False; return o
FILL = area(0, (.62, .74, 1), (0, -14, 7), (0, 0, 1.5), 9); KEY = area(0, (1, .74, .48), (0, -5, 5), (0, 0, 1), 1.6); kd = bpy.data.lights.new("K", "SPOT"); kd.color = (1, .76, .52); kd.spot_size = .46; kd.spot_blend = .7; kd.shadow_soft_size = .5; bpy.data.objects.remove(KEY); KEY = link(bpy.data.objects.new("K", kd)); RIM = area(0, (.55, .70, 1), (0, 2.6, 4.6), (0, 0, 1), 1.2)
w = bpy.data.worlds.new("w"); sc.world = w; w.use_nodes = True; w.node_tree.nodes["Background"].inputs[0].default_value = (.004, .005, .008, 1)
cd = bpy.data.cameras.new("c"); cam = link(bpy.data.objects.new("c", cd)); sc.camera = cam; cd.dof.use_dof = True
def aim(loc, at): cam.location = loc; cam.rotation_euler = (Vector(at)-Vector(loc)).to_track_quat("-Z", "Y").to_euler()
def emit(m, e): m.node_tree.nodes["Principled BSDF"].inputs["Emission Strength"].default_value = e
def env(names, end=30):
    e = np.zeros(int(end*100)+200)
    for n in names:
        with wave.open(str(ROOT/f"voice/{n}.wav")) as w_: x = np.frombuffer(w_.readframes(w_.getnframes()), np.int16).astype(float); r = w_.getframerate()
        k = r//100; y = np.sqrt((x[:len(x)//k*k].reshape(-1, k)**2).mean(1)); y = np.convolve(y, [.25, .5, .25], "same"); y /= np.percentile(y, 92)+1e-6; i = int((SAY[n] if SAY[n] < 15 else SAY[n]-ROOM+20)*100); e[i:i+len(y)] = np.clip(y, 0, 1.1)
    return e
VO = env([k for k in ("b_lap", "b_desk", "b_serv", "b_made", "m_carry") if k in SAY])
def mouth(t): return max(0, VO[max(0, min(len(VO)-1, int(t*100)))]-.12)/.9
def waddle(t, a, b, x0, x1, n):
    """n little hops from x0 to x1 between a and b: height, squash, place, feet, sway"""
    if t <= a: return x0, 0, .10*bump(t, a-.06, .07), (0, 0), 0
    if t >= b: k = t-b; return x1, 0, .12*exp(-k*9)*cos(k*26), (0, 0), 0
    u = (t-a)/(b-a)*n; i = int(u); f = u-i; h = sin(pi*f); s = 1 if i % 2 else -1; return lerp(x0, x1, (i+f*f*(3-2*f))/n), .17*h, .10*(1-h)-.07*h, ((h, 0) if s < 0 else (0, h)), .12*s*h
def pose(t):
    end = t >= 19.5; q = CAT
    if not end:
        x, hop, sq, feet, sw = waddle(t, W1, W1+.95, XS[0]-.95, XS[1]-.95, 5) if t < W2-.2 else waddle(t, W2, W2+.95, XS[1]-.95, XS[2]-1.65, 5); mv = hold(t, W1-.05, W1+.95, .12)+hold(t, W2-.05, W2+.95, .12)
        dark = t > OUTL; look = hold(t, L1+.35, L1+1.55, .16)*1.+hold(t, L2+.45, L2+1.0, .14)+hold(t, L3+.1, OUTL-.35, .16)            # it looks at the screen, then at us
        yaw = .62*look+.75*mv; nod = -.16*look*(1-mv)+.05*sin(t*2)*.3; roll = sw+.13*hold(t, L2+1.05, W2-.15, .22); lid = max(bump(t, .9, .05), bump(t, L1+.30, .05), bump(t, L2+1.0, .06), .42*hold(t, L2+1.05, W2-.1, .15), bump(t, L3+.12, .05), bump(t, OUTL+.45, .05), bump(t, OUTL+.62, .05), .40*ss(t, FACE+.45, .3))
        wv = hold(t, L1+.55, L1+1.5, .14); arm = ((.15+.0*wv, .35), (.15, .35)); arm = ((.05, .42+.35*mv), (.05, .42+.35*mv+2.1*wv+.28*wv*sin(t*17)))
        set_cat(q, t, x, -1.35, hop, sq, .0, yaw, nod, roll, lid, arm, mouth(t), feet)
    else:
        k = t-20; bo = .03*ring_(k-2.2); set_cat(q, t, XS[2]-1.75, -1.35, 0, 0, 0, .70*hold(t, 19.0, 20.0+LOOK, .2), .02*sin(t*2), .05*ss(k, LOOK, .3), max(.42*ss(k, LOOK, .2), bump(k, LOOK, .06), bump(k, 3.2, .06)), ((.05, .42), (.05, .42)), mouth(t), (0, 0))
    def on(a, i): return 0 if t < a else (1 if t > a+.26 else (.9 if int((t-a)*30) % 3 else .15))
    if not end: v = [on(L1, 0), on(L2, 1), on(L3, 2)]; v[0] *= t < OUTL+.42; v[1] *= t < OUTL+.21; v[2] *= t < OUTL
    else: v = [1, 1, 1]
    for (m, d), a in zip(LAMPS, v): emit(m, 28*a); d.energy = 1500*a
    tx = ["welcome\nback.", "who is\nthis?", ""] if not end else ["welcome\nback.", "welcome\nback.", "welcome\nback." if t < 21.85 else "nice to\nmeet you,\nyour\nmajesty."[:int((t-21.9)*24)]]; S2[2].data.size = .27 if t < 21.85 or not end else .205; S2[2].data.space_line = 1 if t < 21.85 else 1.02; al = [L1+.30, L2+.62, 99] if not end else [0, 0, 0]
    for (m, tm, tb, d), a, s_, t0 in zip(SCREENS, v, tx, al): up = a*(t > t0-.25); emit(m, .13*up); emit(tm, 2.0*up); tb.data.body = "" if not up else s_ if t > t0 else ("_" if up and (t*2.2) % 1 < .55 else ""); d.energy = 9*up
    [emit(m, (7 if v[2] else 0)) for m in LEDM]; face = 0 if end else ss(t, FACE, .10)
    x = CAT.root.location.x; KEY.location = (x+1.7, -4.9, 6.6); KEY.rotation_euler = (Vector((x, -1.35, 1.0))-KEY.location).to_track_quat("-Z", "Y").to_euler(); KEY.data.energy = 950*face; RIM.location = (x-1.2, .8, 4.2); RIM.rotation_euler = (Vector((x, -1.35, 1.2))-RIM.location).to_track_quat("-Z", "Y").to_euler(); RIM.data.energy = 70*face+(50 if not end and L1 < t < OUTL else 50*end)
    FILL.data.energy = (480 if not end else 700) if max(v) else (260*ss(t, 0, .5) if t < L1 else 7*(1-face)+3*face); emit(GLOWEYE, 0 if max(v) else 9*(t > OUTL+.25)*(1-face)); FILL.location.x = cam.location.x
def shoot(t):
    if t < 19.5:
        xc = tr(t, (0, XS[0]-.1), (W1+.05, XS[0]+.15, "l"), (W1+1.05, XS[1]-.05), (W2+.05, XS[1]+.12, "l"), (W2+1.05, XS[2]-.55), (OUTL+.6, XS[2]-.70, "l"), (FACE, XS[2]-1.55), (12, XS[2]-1.65)); d = tr(t, (0, -13.6), (W1, -11.7), (W1+1, -11.4), (W2, -10.9), (W2+1, -10.6), (OUTL+.5, -9.6), (FACE, -7.4), (12, -6.5)); z = tr(t, (0, 1.25), (OUTL, 1.75), (FACE, 1.65)); az = tr(t, (0, 2.45), (OUTL+.3, 2.25), (FACE, 1.38)); aim((xc, d, z), (xc, 0, az)); foc = -d-1.9
    else: k = t-20; xc = tr(k, (0, XS[1]+1.5), (.9, XS[1]+1.6, "l"), (1.95, XS[2]-.62), (ROOMLEN, XS[2]-.70, "l")); d = tr(k, (0, -15.4), (.9, -15.0, "l"), (1.95, -8.7), (ROOMLEN, -7.9, "l")); aim((xc, d, 1.8), (xc, 0, tr(k, (.9, 2.35), (1.95, 1.95)))); foc = -d-1.6
    cd.lens = 36; cd.dof.focus_distance = foc; cd.dof.aperture_fstop = 1.8 if t < 19.5 else 2.5
if os.environ.get("LINEUP"):                                    # the candidates next to each other, by lamplight and then in the dark
    def pose(t):
        CAT.root.location = (0, 0, -9); dark = t > 5; [emit(m, 0 if dark else 28) for m, _ in LAMPS]; [setattr(d, "energy", 0 if dark else 1500) for _, d in LAMPS]; [emit(m, 0) for m in LEDM]; emit(GLOWEYE, 0); FILL.data.energy = 4 if dark else 480; RIM.data.energy = 0; i = min(3, int(t-6)) if dark else 0
        for j, (q, k) in enumerate(MORE): set_cat(q, .3*j, XS[1]-3.6+2.35*j if not dark else (XS[1]-.95 if j == i else 30+j), -1.35, 0, 0, 0, .10 if not dark else 0, 0, 0, 0, ((.05, .42), (.05, .42+(2.0 if j == 0 and not dark else 0))), .8 if j == 2 and not dark else 0)
        x = XS[1]-.95; KEY.location = (x+1.7, -4.9, 6.6); KEY.rotation_euler = (Vector((x, -1.35, 1.1))-KEY.location).to_track_quat("-Z", "Y").to_euler(); KEY.data.energy = 950*dark; RIM.location = (x-1.4, .6, 4.0); RIM.rotation_euler = (Vector((x, -1.35, 1.4))-RIM.location).to_track_quat("-Z", "Y").to_euler(); RIM.data.energy = 90*dark
    def shoot(t):
        if t > 5: aim((XS[1]-.95, -7.4, 1.65), (XS[1]-.95, 0, 1.38)); cd.dof.focus_distance = 6.0
        else: aim((XS[1]-.08, -12.6, 1.7), (XS[1]-.08, 0, 1.45)); cd.dof.focus_distance = 11.2
        cd.lens = 36; cd.dof.aperture_fstop = 3
# ---- render
sc.render.engine = "CYCLES"; pr = bpy.context.preferences.addons["cycles"].preferences; pr.compute_device_type = "OPTIX"; pr.get_devices(); [setattr(d, "use", d.type == "OPTIX") for d in pr.devices]
cy = sc.cycles; cy.device = "GPU"; cy.samples = int(SPP); cy.use_adaptive_sampling = False; cy.use_denoising = True; cy.denoiser = "OPTIX"; cy.max_bounces = 4; cy.diffuse_bounces = 2; cy.glossy_bounces = 2; cy.sample_clamp_indirect = 1.2; cy.caustics_reflective = cy.caustics_refractive = False; cy.use_light_tree = True
r = sc.render; r.resolution_x = int(WID); r.resolution_y = int(WID)*9//16; r.use_persistent_data = True; r.use_motion_blur = True; r.motion_blur_shutter = 1.0; r.image_settings.file_format = "OPEN_EXR"; r.image_settings.color_depth = "16"; r.image_settings.exr_codec = "DWAA"; sc.view_settings.view_transform = "Standard"
MOVE = [*CAT.all, cam, KEY, RIM, FILL]; bpy.context.preferences.edit.keyframe_new_interpolation_type = "LINEAR"
FR = [round(float(x)*60) for x in os.environ["AT"].split()] if os.environ.get("AT") else range(round(float(T0)*60), round(float(T1)*60), int(STEP)); PART, OF = (int(x) for x in os.environ.get("PART", "0/1").split("/"))
for i_, f in enumerate(FR):
    dest = OUT/f"f_{f+600:05d}.exr"
    if dest.exists() or i_ % OF != PART: continue
    for o in MOVE: o.animation_data_clear()
    g = f+1000
    for k in (-1, 1, 0):
        shoot((f+k)/60); pose((f+k)/60)
        for o in MOVE: [o.keyframe_insert(p_, frame=g+k) for p_ in ("location", "rotation_euler", "scale")]
    sc.frame_set(g); dest.with_suffix(".json").write_text(json.dumps(dict(shot="z", sun=None))); r.filepath = str(dest); bpy.ops.render.render(write_still=True)
