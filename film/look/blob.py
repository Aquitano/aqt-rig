"""One room, three computers, one round cat. blender -b -P look/blob.py -- out width spp t0 t1 step ; env AT="t t" for single pictures.
t 0-12 is the opening, t 30-36 the desktop's corner turning round, t 20-27 the server's at the end."""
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
CO = (.83, .20, .035)
KINDS = dict(round=dict(c=CO, r=(.82, .74, .74), z=.94, w=.27, face=.16), pear=dict(c=CO, r=(.80, .72, .60), z=.80, head=(.66, .60, .52, 1.38), w=.23, face=.0), tabby=dict(c=CO, r=(.80, .72, .60), z=.80, head=(.66, .60, .52, 1.38), w=.23, face=.0, stripes=1))
DK_ = np.array((.36, .060, .010)); PINK = mat("pink", (.62, .10, .07), .45); LINE_ = mat("line", (.020, .008, .005), .6)
def tubeline(pts, rad, m, p):
    d = bpy.data.curves.new("c", "CURVE"); d.dimensions = "3D"; d.bevel_depth = rad; d.bevel_resolution = 3; d.use_fill_caps = True; q = d.splines.new("NURBS"); q.points.add(len(pts)-1); [setattr(k, "co", (*v, 1)) for k, v in zip(q.points, pts)]; q.use_endpoint_u = True; q.order_u = 3; d.materials.append(m); return link(bpy.data.objects.new("c", d), p)
def make_cat(sc_=1., kind=None):
    K = KINDS[kind or os.environ.get("KIND", "round")]; rx, ry, rz = K["r"]; cz = K["z"]; hd = K.get("head"); hx, hy, hr, hz = hd or (rx, ry, rz, cz); c = np.array(K["c"]); st = K.get("stripes")
    q = type("Cat", (), {})(); q.root = empty("cat"); q.sq = empty("sq", (0, 0, 0), q.root); q.top = empty("top", (0, 0, .28), q.sq); M = skin("skin", K["c"], K["c"]); ex, ez = .60*hx, hz+hr*.62
    ears = [((s*(ex+.026*k), .02, ez+.072*k), (.235-.040*k, .120-.014*k, .115-.008*k), (0, s*.30, 0)) for s in (-1, 1) for k in range(5)]
    o = blobmesh([((0, 0, cz), (rx, ry, rz), (0, 0, 0)), *([((0, 0, hz), (hx, hy, hr), (0, 0, 0)), ((0, 0, (cz+hz)/2), ((rx+hx)/2*.93, (ry+hy)/2*.93, .34), (0, 0, 0))] if hd else []), *ears], M, .030, 14)
    def coat(v):
        x, y, z = v; k = 0
        if st:
            for x0, w, l in ((0, .040, .26), (-.17, .034, .19), (.17, .034, .19)): k = max(k, cl(1.6-1.6*abs(x-x0*(1+.3*(hz+hr-z)))/w)*cl((z-(hz+hr-l))/.05)*(y < .30))
            for z0 in (cz-.22, cz+.04, cz+.30): k = max(k, cl((abs(x)-rx*.70)/.10)*cl(1.7-1.7*abs(z-z0-.10*(abs(x)-rx*.7))/.055))
        return tuple(c+(DK_-c)*.85*k)
    paint(o, coat); q.body = link(o, q.top, (0, 0, -.28)); bpy.context.view_layer.update()
    def on(x, z): ok, hit, nr, _ = o.ray_cast(Vector((x, -3, z)), Vector((0, 1, 0))); return hit, nr
    def put(name, x, z, off=0): h, nr = on(x, z); e = empty(name, h+nr*off+Vector((0, 0, -.28)), q.top); e.rotation_euler = (-nr).to_track_quat("Y", "Z").to_euler(); return e
    for s_ in (-1, 1):                                            # the inside of the ears
        e = put("in", s_*(ex+.055), ez+.115, -.012); x = lathe([(0, 0), (.080, .02), (.066, .12), (.030, .22), (0, .27)], PINK, (0, 0, -.10), e, 20); x.scale = (1, .30, 1); x.rotation_euler = (0, s_*.30, 0)
    fz = hz+hr*K["face"]; q.eyes = []; er = .062
    for s_ in (-1, 1):
        e = put("e", s_*K["w"], fz+.05); x = lathe([(er*cos(-pi/2+pi*k/12)+1e-4, er*sin(-pi/2+pi*k/12)) for k in range(13)], EYE, (0, -.004, 0), e, 28); x.scale = (.95, .42, 1.18); box((.022, .008, .022), GLOWEYE, (-er*.28, -er*.42, er*.38), e, .009); q.eyes.append(e)
    e = put("nose", 0, fz-.045); x = lathe([(0, -.030), (.022, -.018), (.046, .008), (.036, .022), (0, .026)], PINK, (0, 0, 0), e, 20); x.scale = (1, .45, 1); q.smile = put("sm", 0, fz-.075); y0 = -.006; [tubeline([(0, y0, 0), (s_*.004, y0, -.022), (s_*.030, y0, -.040), (s_*.066, y0+.003, -.036), (s_*.090, y0+.006, -.040)], .0085, LINE_, q.smile) for s_ in (-1, 1)]
    q.mouth = put("m", 0, fz-.150); x = lathe([(.058*cos(-pi/2+pi*k/14)+1e-4, .058*sin(-pi/2+pi*k/14)) for k in range(15)], INMOUTH, (0, 0, 0), q.mouth, 28); x.scale = (1, .16, 1)
    for s_ in (-1, 1):
        for k in (-1, 1): h, nr = on(s_*(K["w"]+.17), fz-.10+.030*k); h = h+Vector((0, 0, -.28)); tubeline([h, h+Vector((s_*.13, -.035, .018*k)), h+Vector((s_*.27, .005, .040*k-.012))], .0055, LINE_, q.top)
    q.arms, q.legs, q.tail = [], [], []; ax = rx*.93; az = cz+.12
    for s_ in (-1, 1): a = empty("a", (s_*ax, -.04, az-.28), q.top); x = blobmesh([((0, 0, -.04-.085*k), (.120+.012*k, .120+.012*k, .13), (0, 0, 0)) for k in range(5)], M, .028, 5); paint(x, lambda v: tuple(c)); link(x, a); q.arms.append(a)
    for s_ in (-1, 1): g = empty("l", (s_*.32, 0, .16), q.root); x = blobmesh([((0, 0, .10), (.20, .20, .22), (0, 0, 0)), ((0, -.04, -.05), (.20, .24, .11), (0, 0, 0))], M, .028, 5); paint(x, lambda v: tuple(c)); link(x, g); q.legs.append(g)
    p_ = empty("t0", (.30, ry*.80, .16), q.top)
    for i in range(11): x = blobmesh([((0, .09, 0), (.100-.002*i, .20, .100-.002*i), (0, 0, 0))], M, .028, 2); paint(x, (lambda v: tuple(c+(DK_-c)*.85)) if (st and i in (4, 7)) or i > 8 else (lambda v: tuple(c))); link(x, p_); q.tail.append(p_); p_ = empty("t", (0, .150, 0), p_)
    q.all = [q.root, q.sq, q.top, q.mouth, *q.eyes, *q.arms, *q.legs, *q.tail]; q.root.scale = (sc_,)*3; return q
def set_cat(q, t, x=0, y=0, hop=0, squash=0, turn=0, yaw=0, nod=0, roll=0, lid=0, arm=((.0, .42), (.0, .42)), talk=0, feet=(0, 0), brow=0):
    s = q.root.scale[0]; q.root.location = (x, y, hop); q.root.rotation_euler = (0, 0, turn); br = .012*sin(t*2.4); q.sq.scale = (1+squash*.5-br*.4, 1+squash*.5-br*.4, 1-squash+br); q.top.rotation_euler = (nod, roll, yaw)
    for e in q.eyes: e.scale = (1+.10*cl(lid), 1, max(.10, 1-.90*cl(lid)))
    q.mouth.scale = (.5+.5*min(1, 4*talk), 1, max(.001, 1.05*cl(talk)))
    for a, sg, (fw, out) in zip(q.arms, (-1, 1), arm): a.rotation_euler = (-fw, -sg*out, 0)
    for g, f, sg in zip(q.legs, feet, (-1, 1)): g.location = (sg*.32, -.03, .16+max(0, f)*.16); g.rotation_euler = (-.5*max(0, f), 0, 0)
    for i, o in enumerate(q.tail): o.rotation_euler = (-.10, 0, -1.02) if i == 0 else (.36 if i < 6 else -.40, 0, .06*sin(t*2.4-i*.55)); o.scale = (.86,)*3 if i == 0 else (1, 1, 1)
# ---- the room
WAL = noise_mat("wall", (.115, .150, .135), (.135, .175, .155), 3, .85, bump_=.05); WOOD = noise_mat("wood", (.055, .022, .010), (.115, .050, .022), 2.2, .32, (1, 6, .35), .06, .3); PANEL = noise_mat("panel", (.030, .016, .010), (.055, .028, .015), 2.5, .38, (5, 1, .4), .05, .25)
FLOOR = noise_mat("floor", (.030, .026, .022), (.060, .050, .040), 1.2, .16, bump_=.015, coat=.5); BRASS = mat("brass", (.70, .42, .14), .25, 1); BLK = mat("blk", (.012, .012, .014), .35); CREAMM = mat("creamm", (.72, .62, .46), .55); STEEL = mat("steel", (.16, .17, .19), .32, .9); CARD_ = noise_mat("card", (.26, .15, .07), (.34, .20, .10), 6, .85); RED = noise_mat("rug", (.30, .045, .015), (.36, .06, .02), 40, .95, bump_=.2); GREEN = mat("leaf", (.03, .12, .035), .45)
XS = (-6.2, 0., 6.2); WY = 3.15; DOORS = ((.95, 2.65), (6.30, 2.42)); box((40, 24, .2), FLOOR, (0, -5, -.1), None, 0); box((40, .3, 14), BLK, (0, 8.5, 6), None, 0); box((40, 5.5, .2), BLK, (0, 5.9, -.1), None, 0)
def wall(x0, x1, p=None, y=WY, h=14., back=False):
    """Plaster above, wood below, between two places. A corner that turns has it on both sides."""
    m, w_ = (x0+x1)/2, x1-x0; box((w_, .3, h), WAL, (m, y, h/2), p, 0)
    for s_ in ((-1, 1) if back else (-1,)):
        box((w_, .06, 2.5), PANEL, (m, y+s_*.18, 1.25), p, 0); box((w_, .14, .12), PANEL, (m, y+s_*.21, 2.55), p, .03); box((w_, .13, .34), PANEL, (m, y+s_*.21, .17), p, .03); n_p = max(1, round(w_/1.9)); [box((w_/n_p-.35, .06, 1.55), PANEL, (x0+(i+.5)*w_/n_p, y+s_*.24, 1.35), p, .05, seg=3) for i in range(n_p)]
[wall(a_, b_) for a_, b_ in ((-20, DOORS[0][0]-DOORS[0][1]), (DOORS[0][0]+DOORS[0][1], DOORS[1][0]-DOORS[1][1]), (DOORS[1][0]+DOORS[1][1], 20))]; HD = 6.3; [box((2*h_, .3, 14-HD), WAL, (c_, WY, HD+(14-HD)/2), None, 0) for c_, h_ in DOORS]
[box((.09, .36, HD), BRASS, (c_+s_*(h_+.02), WY-.02, HD/2), None, .02) for c_, h_ in DOORS for s_ in (-1, 1)]; [box((2*h_, .36, .09), BRASS, (c_, WY-.02, HD), None, .02) for c_, h_ in DOORS]
PIV, FRONT, BACK = [], [], []
for c_, h_ in DOORS:
    v = empty("turn", (c_, WY, 0)); PIV.append(v); wall(-h_+.05, h_-.05, v, 0, HD-.03, True); lathe([(0, 0), (2.92, 0), (2.92, .012), (0, .012)], FLOOR, (0, 0, .002), v, 80); lathe([(2.92, 0), (2.92, .018), (3.0, .018), (3.0, 0)], BRASS, (0, 0, .001), None, 80).location = (c_, WY, .001); q_ = empty("back", (0, 0, 0), v); q_.rotation_euler = (0, 0, pi); FRONT.append(v); BACK.append(q_)
[box((.012, 24, .004), BRASS, (-18+3.1*i, -5, .001), None, 0) for i in range(13)]; [box((40, .012, .004), BRASS, (0, -14+3.1*i, .001), None, 0) for i in range(5)]
def station(i, back=False): return empty("st", (XS[i]-DOORS[i-1][0], -WY, 0), (BACK if back else FRONT)[i-1])
SCRM, SCR_TX = [], []
def lampshade(x):
    p = empty("lp", (x, -.2, 5.05)); lathe([(.78, 0), (.76, .04), (.30, .42), (.10, .52), (.05, .60)], BRASS, (0, 0, 0), p); lathe([(.02, .55), (.02, 6)], BLK, (0, 0, 0), p, 8); bm_ = mat("bulb", (1, .74, .42), .5, emit=None); lathe([(0, -.02), (.16, .04), (.20, .16), (.12, .30)], bm_, (0, 0, 0), p, 20)
    d = bpy.data.lights.new("L", "SPOT"); d.color = (1, .72, .42); d.spot_size = 2.15; d.spot_blend = .6; d.shadow_soft_size = .25; o = link(bpy.data.objects.new("L", d), None, (x, -.2, 5.0)); return bm_, d
LAMPS = [lampshade(x) for x in XS]
def screen(p, w, h, loc, rz, stand=True):
    g = empty("mon", loc, p); g.rotation_euler = (0, 0, rz); box((w+.16, .12, h+.16), BLK, (0, 0, h/2+(.42 if stand else .05)), g, .05, seg=3); m = mat("scr", (.10, .22, .24), .22, emit=None); z0 = h/2+(.42 if stand else .05); box((w, .02, h), m, (0, -.065, z0), g, .01); tm = mat("st", (1, .86, .62), .5, emit=None); tx = text("", h*.26, tm, (-w/2+.14, -.085, z0+h/2-.16), g)
    if stand: box((.14, .10, .5), BLK, (0, .06, .22), g, .03); lathe([(.42, 0), (.40, .05), (0, .06)], BLK, (0, .05, 0), g, 30)
    d = bpy.data.lights.new("S", "AREA"); d.size = w; d.color = (.55, .85, .90); d.energy = 0; o = link(bpy.data.objects.new("S", d), g, (0, -.14, z0)); o.rotation_euler = (pi/2, 0, 0); return m, tm, tx, d
SUN = mat("sun", (.80, .22, .04), .6)
def sunpic(p, loc, k=1.): g = empty("pic", loc, p); g.scale = (k,)*3; box((1.5, .08, 1.15), BRASS, (0, 0, 0), g, .03); box((1.32, .06, .97), CREAMM, (0, -.04, 0), g, 0); lathe([(.30, 0), (.30, .02), (0, .02)], SUN, (0, -.08, 0), g, 40).rotation_euler = (pi/2, 0, 0); return g
def plant(p, loc, k=1.):
    g = empty("pl", loc, p); g.scale = (k,)*3; lathe([(.30, 0), (.42, .62), (.38, .62), (.36, .55), (0, .55)], CREAMM, (0, 0, 0), g, 30); rd = random.Random(2)
    for j in range(11): a = j*2.4; o = lathe([(0, 0), (.10, .5), (.13, .95), (.07, 1.35), (0, 1.6)], GREEN, (.10*cos(a), .10*sin(a), .5), g, 10); o.scale = (1, .25, .75+.4*rd.random()); o.rotation_euler = (.42*sin(a+pi/2)*rd.uniform(.5, 1.2), .42*cos(a)*rd.uniform(.5, 1.2), a)
def gooddesk(p, laptop):
    box((3.5, 1.5, .13), WOOD, (1.0, 1.55, 1.42), p, .04); [box((.13, .13, 1.36), WOOD, (1.0+sx*1.6, 1.55+sy*.6, .68), p, .03) for sx in (-1, 1) for sy in (-1, 1)]; box((1.2, 1.2, .5), WOOD, (1.95, 1.55, 1.1), p, .03); lathe([(.05, 0), (.06, .02), (.05, .04)], BRASS, (1.95, .92, 1.08), p, 12); sunpic(p, (.9, 2.93, 4.3)); plant(p, (-1.75 if laptop else -1.15, 1.9, 0))
    if laptop: box((1.75, 1.05, .07), STEEL, (.85, 1.35, 1.52), p, .03); return screen(p, 1.7, 1.12, (.85, 1.85, 1.50), 0, False)
    box((1.0, .45, .05), BLK, (.9, 1.08, 1.50), p, .02); return screen(p, 2.0, 1.25, (1.0, 1.65, 1.47), 0)
S0 = gooddesk(empty("s0", (XS[0], 0, 0)), True); S1b = gooddesk(station(1, True), False)
p = station(1); box((3.5, 1.4, .11), CREAMM, (1.0, 1.55, 1.42), p, .02); lathe([(.09, 0), (.10, .08), (.06, .12)], BRASS, (-.45, 1.2, 1.47), p, 16); [box((1.0, 1.1, .66), CARD_, (1.0+sx*1.1+.05*k, 1.55, .34+.68*k), p, .02, (0, 0, .06*(-1)**k*sx)) for sx in (-1, 1) for k in (0, 1)]; S1 = screen(p, 2.0, 1.25, (1.0, 1.65, 1.47), 0); box((1.5, .08, 1.15), BLK, (.9, 2.93, 4.3), p, .03, (0, .16, 0)); box((1.32, .06, .97), CREAMM, (.9, 2.89, 4.3), p, 0, (0, .16, 0)); box((1.0, .45, .05), BLK, (.9, 1.08, 1.50), p, .02)
LEDM = [mat("led%d" % i, c, .5, emit=None) for i, c in enumerate(((.1, 1, .25), (1, .30, .04), (.2, .55, 1)))]
def rack(p):
    rl = random.Random(5)
    for i in range(3):
        x = -1.35+i*1.42; box((1.34, 1.3, 4.0), BLK, (x, 1.95, 2.0), p, .05); [box((1.18, .05, .20), STEEL, (x, 1.28, .35+.27*k), p, .015) for k in range(13) if not (i == 1 and 5 <= k <= 9)]; [box((.045, .02, .045), rl.choice(LEDM), (x-.48+.10*j, 1.245, .35+.27*k), p, 0) for k in range(13) for j in range(5) if rl.random() < .6 and not (i == 1 and 5 <= k <= 9)]
    return screen(p, 1.10, 1.02, (.07, 1.30, 1.62), 0, False)
S2 = rack(station(2)); p = station(2, True); S2b = rack(p); sunpic(p, (1.50, 1.18, 3.05), .72).rotation_euler = (0, .07, 0); plant(p, (-1.35, 1.9, 4.0), .62)
SCREENS = [S0, S1, S2, S1b, S2b]
# what makes a corner the cat's: a rug, a small table, a mug
TH = 1.10
def cosy(): g = [lathe([(1.55, 0), (1.53, .03), (0, .035)], RED, (0, 0, 0), None, 60), empty("tb"), empty("mug")]; lathe([(0, TH-.07), (.44, TH-.07), (.46, TH-.03), (.44, TH), (0, TH)], WOOD, (0, 0, 0), g[1], 40); lathe([(.26, 0), (.24, .05), (.05, .09), (.045, TH-.07)], WOOD, (0, 0, 0), g[1], 24); m = lathe([(0, .0), (.145, 0), (.16, .03), (.165, .33), (.145, .33), (.14, .05), (0, .04)], CREAMM, (0, 0, 0), g[2], 30); h = lathe([(.085, -.02), (.105, 0), (.085, .02), (.068, 0), (.085, -.02)], CREAMM, (0, -.02, .17), g[2], 20); h.location = (.17, 0, .17); h.rotation_euler = (pi/2, 0, 0); return g
COSY = [cosy() for _ in range(3)]; SH = [box((.13, .025, .15), CREAMM, (0, 0, -9), None, .008) for _ in range(9)]; rs = random.Random(8); SV = [(rs.uniform(-2.6, 1.6), rs.uniform(-2.0, 1.0), rs.uniform(1.0, 3.4), rs.uniform(-14, 14), rs.uniform(-14, 14)) for _ in SH]
TX = -1.75                                                   # the table, from where the cat stands
def cosy_at(i, x, up=(0, 0, 0)): [setattr(o, "location", (x+TX+(1.45 if k == 0 else 0), -1.35+(.35 if k == 0 else 0), u+(TH if k == 2 else 0))) for k, (o, u) in enumerate(zip(COSY[i], up))]; COSY[i][2].rotation_euler = (0, 0, 2.6)
NUDGE = (0, .55, 1.10); DROP_ = 1.32; CRASH = DROP_+.335
def push(i, x, k):
    """Two small nudges, a pause, and over the edge. k counts from the first nudge; returns how far the arm goes."""
    m = COSY[i][2]; off = .10-.12*ss(k, 0, .16)-.14*ss(k, NUDGE[1], .16)-.30*ss(k, NUDGE[2], .22); f = max(0, k-DROP_); z = TH-10.5*f*f; hit = k > CRASH
    m.location = (x+TX+off-.9*f, -1.35, z if not hit else -9); m.rotation_euler = (0, -7*f, 2.6)
    for o, (vx, vy, vz, ra, rb) in zip(SH, SV):
        q = k-CRASH; tl = 2*vz/19
        if q < 0: o.location = (0, 0, -9); continue
        u = min(q, tl)+.10*(1-exp(-6*max(0, q-tl))); o.location = (x+TX-.80+vx*u*.62, -1.35+vy*u*.62, max(.03, .05+vz*q-9.5*q*q) if q < tl else .02); o.rotation_euler = (ra*min(q, tl)+1.5*(q >= tl), rb*min(q, tl), ra)
    return ss(k, -.45, .35)-ss(k, DROP_+.15, .35), sum(ss(k, a, .14)-ss(k, a+.16, .2) for a in NUDGE[:2])+1.6*(ss(k, NUDGE[2], .2)-ss(k, DROP_+.05, .3))
def turn(k, D=1.30):
    """One and a half times round, and it locks."""
    if k <= 0: return 0
    u = min(1, k/D); a = 3*pi*(1-(1-u)**2.3) if u < 1 else 3*pi; q = k-D; return a+(.055*exp(-7*q)*sin(24*q) if q > 0 else 0)
def fall(k, at, h=5.): d = at-k; return 24*d*d if 0 < d < .5 else 30 if d >= .5 else .05*exp(-16*-d)*abs(sin(30*d))
CAT = make_cat(1.22)
if os.environ.get("LINEUP"): MORE = [(make_cat(1.22, k), k) for k in KINDS]
def area(e, c, loc, at, size): d = bpy.data.lights.new("A", "AREA"); d.energy = e; d.color = c; d.size = size; o = link(bpy.data.objects.new("A", d), None, loc); o.rotation_euler = (Vector(at)-Vector(loc)).to_track_quat("-Z", "Y").to_euler(); o.visible_glossy = False; o.visible_camera = False; return o
FILL = area(0, (.62, .74, 1), (0, -14, 7), (0, 0, 1.5), 9); KEY = area(0, (1, .74, .48), (0, -5, 5), (0, 0, 1), 1.6); kd = bpy.data.lights.new("K", "SPOT"); kd.color = (1, .76, .52); kd.spot_size = .46; kd.spot_blend = .7; kd.shadow_soft_size = .5; bpy.data.objects.remove(KEY); KEY = link(bpy.data.objects.new("K", kd)); RIM = area(0, (.55, .70, 1), (0, 2.6, 4.6), (0, 0, 1), 1.2)
w = bpy.data.worlds.new("w"); sc.world = w; w.use_nodes = True; w.node_tree.nodes["Background"].inputs[0].default_value = (.004, .005, .008, 1)
cd = bpy.data.cameras.new("c"); cam = link(bpy.data.objects.new("c", cd)); sc.camera = cam; cd.dof.use_dof = True
def aim(loc, at): cam.location = loc; cam.rotation_euler = (Vector(at)-Vector(loc)).to_track_quat("-Z", "Y").to_euler()
def emit(m, e): m.node_tree.nodes["Principled BSDF"].inputs["Emission Strength"].default_value = e
def env(names, end=40):
    e = np.zeros(int(end*100)+200)
    for n in names:
        with wave.open(str(ROOT/f"voice/{n}.wav")) as w_: x = np.frombuffer(w_.readframes(w_.getnframes()), np.int16).astype(float); r = w_.getframerate()
        k = r//100; y = np.sqrt((x[:len(x)//k*k].reshape(-1, k)**2).mean(1)); y = np.convolve(y, [.25, .5, .25], "same"); y /= np.percentile(y, 92)+1e-6; i = int((SAY[n]+30-TAG if n == "d_too" else SAY[n] if SAY[n] < 15 else SAY[n]-ROOM+20)*100); e[i:i+len(y)] = np.clip(y, 0, 1.1)
    return e
VO = env([k for k in ("b_lap", "b_desk", "b_serv", "b_made", "d_too", "m_carry") if k in SAY])
def mouth(t): return max(0, VO[max(0, min(len(VO)-1, int(t*100)))]-.12)/.9
def waddle(t, a, b, x0, x1, n):
    """n little hops from x0 to x1 between a and b: height, squash, place, feet, sway"""
    if t <= a: return x0, 0, .10*bump(t, a-.06, .07), (0, 0), 0
    if t >= b: k = t-b; return x1, 0, .12*exp(-k*9)*cos(k*26), (0, 0), 0
    u = (t-a)/(b-a)*n; i = int(u); f = u-i; h = sin(pi*f); s = 1 if i % 2 else -1; return lerp(x0, x1, (i+f*f*(3-2*f))/n), .17*h, .10*(1-h)-.07*h, ((h, 0) if s < 0 else (0, h)), .12*s*h
CX = (XS[0]-.95, XS[1]-.95, XS[2]-1.65); SPIN, LANDS = .62, .62+1.30
def pose(t):
    q = CAT; mode = "open" if t < 15 else "end" if t < 28 else "spin"; k = t-(20 if mode == "end" else 30); arm = [[.05, .42], [.05, .42]]; tail_ = 0
    for i in range(3): cosy_at(i, CX[i], (0, 0, 0) if i == 0 else (30, 30, 30))
    PIV[0].rotation_euler.z = turn(k-SPIN) if mode == "spin" else 3*pi if mode == "end" else 0; PIV[1].rotation_euler.z = turn(k-SPIN2) if mode == "end" else 0; [setattr(o, "location", (0, 0, -9)) for o in SH]
    def on(a, i): return 0 if t < a else (1 if t > a+.26 else (.9 if int((t-a)*30) % 3 else .15))
    def lean_(k_, lo, sh): arm[0][1] = .42+lo*.98+sh*.10; return -.075*lo-.05*sh, -.10*sh
    if mode == "open":
        x, hop, sq, feet, sw = waddle(t, W1, W1+.95, CX[0], CX[1], 5) if t < W2-.2 else waddle(t, W2, W2+.95, CX[1], CX[2], 5); mv = hold(t, W1-.05, W1+.95, .12)+hold(t, W2-.05, W2+.95, .12); ro, dx = lean_(0, *push(0, CX[0], t-MUG))
        look = hold(t, L1+.35, L1+1.00, .16)+hold(t, MUG+CRASH+.12, W1-.2, .10)*.9+hold(t, L2+.45, L2+1.0, .14)+hold(t, L3+.1, OUTL-.35, .16); yaw = .62*look+.75*mv; nod = -.16*look*(1-mv)+.05*sin(t*2)*.3; roll = sw+ro+.13*hold(t, L2+1.05, W2-.15, .22)
        lid = max(bump(t, .9, .05), bump(t, L1+.30, .05), .40*hold(t, MUG-.5, MUG+CRASH+.05, .15), bump(t, L2+1.0, .06), .42*hold(t, L2+1.05, W2-.1, .15), bump(t, L3+.12, .05), bump(t, OUTL+.45, .05), bump(t, OUTL+.62, .05), .40*ss(t, FACE+.45, .3)); arm[0][1] += .35*mv; arm[1][1] += .35*mv; set_cat(q, t, x+dx, -1.35, hop, sq, 0, yaw, nod, roll, lid, arm, mouth(t), feet)
        v = [on(L1, 0), on(L2, 1), on(L3, 2)]; v[0] *= t < OUTL+.42; v[1] *= t < OUTL+.21; v[2] *= t < OUTL; cur = "_" if (t*2.2) % 1 < .55 else ""
        TXT = ["every\ntime." if t > MUG+CRASH+.30 else "welcome\nback." if t > L1+.30 else cur, "who is\nthis?" if t > L2+.62 else cur, cur, "", ""]; PW = [v[0]*(t > L1+.05), v[1]*(t > L2+.37), 0, 0, 0]
    elif mode == "spin":
        cosy_at(1, CX[1], [fall(k, LANDS+d) for d in (.16, .30, .46)]); [setattr(COSY[0][2], "location", (0, 0, -9))]; ro, dx = lean_(0, *push(1, CX[1], k-MUG2)) if k > MUG2-.5 else (0, 0); st = bump(k, SPIN-.10, .05); wind = hold(k, SPIN+.12, LANDS-.15, .16); sq = .12*bump(k, SPIN-.02, .06)+.10*bump(k, LANDS+.03, .06)
        look = hold(k, -1, .28, .12)+hold(k, LANDS+.10, LANDS+.95, .14)+hold(k, MUG2+CRASH+.12, 9, .10)*.9; set_cat(q, t, CX[1]+dx-.10*wind, -1.35, .16*st, sq, 0, .62*look, -.14*look, ro+.16*wind, max(bump(k, .30, .05), .85*wind, .42*hold(k, MUG2-.55, MUG2+CRASH+.05, .15)), [[.05, arm[0][1]+.5*wind], [.05, .42+.5*wind]], mouth(t))
        v = [1, 1 if not SPIN+.05 < k < LANDS else .75, 0]; g_ = k > LANDS+.12; TXT = ["every\ntime.", "who is\nthis?", "", "every\ntime." if k > MUG2+CRASH+.30 else "welcome\nback.", ""]; PW = [1, k < SPIN+.5, 0, g_, 0]
    else:
        cosy_at(1, CX[1]); COSY[0][2].location = COSY[1][2].location = (0, 0, -9); lx = CX[2]-.10; cosy_at(2, lx, [fall(k, SPIN2+1.30+d) for d in (.16, .30, .46)]); ro, dx = lean_(0, *push(2, lx, k-MUG3)) if k > MUG3-.5 else (0, 0); wind = hold(k, SPIN2+.12, SPIN2+1.15, .16); st = bump(k, SPIN2-.10, .05)
        look = hold(t, 19.0, 20+LOOK, .2); set_cat(q, t, lx+dx-.10*wind, -1.35, .16*st, .12*bump(k, SPIN2-.02, .06)+.10*bump(k, SPIN2+1.33, .06), 0, .66*look, -.10*look+.02*sin(t*2), ro+.16*wind, max(.85*wind, .42*ss(k, LOOK, .2), bump(k, LOOK, .06)), [[.05, arm[0][1]+.5*wind], [.05, .42+.5*wind]], mouth(t))
        v = [1, 1, 1 if not SPIN2+.05 < k < SPIN2+1.30 else .8]; TXT = ["welcome\nback.", "", "", "welcome\nback.", "nice to\nmeet you,\nyour\nmajesty."[:max(0, int((k-TYPES)*24))] or ("_" if (t*2.2) % 1 < .55 else "")]; PW = [1, 0, 0, 1, k > SPIN2+1.45]; S2b[2].data.size = .205
    end = mode == "end"
    for (m, d), a in zip(LAMPS, v): emit(m, 28*a); d.energy = 1500*a
    for (m, tm, tb, d), up, s_ in zip(SCREENS, PW, TXT): emit(m, .13*up); emit(tm, 2.0*up); tb.data.body = s_ if up else ""; d.energy = 9*up
    [emit(m, (7 if v[2] else 0)) for m in LEDM]; face = ss(t, FACE, .10) if mode == "open" else 0
    x = CAT.root.location.x; KEY.location = (x+1.7, -4.9, 6.6); KEY.rotation_euler = (Vector((x, -1.35, 1.0))-KEY.location).to_track_quat("-Z", "Y").to_euler(); KEY.data.energy = 950*face; RIM.location = (x-1.2, .8, 4.2); RIM.rotation_euler = (Vector((x, -1.35, 1.2))-RIM.location).to_track_quat("-Z", "Y").to_euler(); RIM.data.energy = 70*face+(50 if mode != "open" or L1 < t < OUTL else 0)
    FILL.data.energy = {"open": 480, "spin": 700, "end": 700}[mode] if max(v) else (260*ss(t, 0, .5) if t < L1 else 7*(1-face)+3*face); emit(GLOWEYE, 0 if max(v) else 9*(OUTL+.25 < t)*(1-face)); FILL.location.x = cam.location.x
def shoot(t):
    if t < 15:
        xc = tr(t, (0, XS[0]-.1), (W1+.05, XS[0]+.15, "l"), (W1+1.05, XS[1]-.05), (W2+.05, XS[1]+.12, "l"), (W2+1.05, XS[2]-.55), (OUTL+.6, XS[2]-.70, "l"), (FACE, XS[2]-1.55), (12, XS[2]-1.65)); d = tr(t, (0, -13.6), (W1, -11.7), (W1+1, -11.4), (W2, -10.9), (W2+1, -10.6), (OUTL+.5, -9.6), (FACE, -7.4), (12, -6.5)); z = tr(t, (0, 1.25), (OUTL, 1.75), (FACE, 1.65)); az = tr(t, (0, 2.45), (OUTL+.3, 2.25), (FACE, 1.38)); aim((xc, d, z), (xc, 0, az)); foc = -d-1.9
    elif t > 28:
        k = t-30; sh = .10*exp(-9*(k-LANDS))*sin(60*(k-LANDS)) if k > LANDS else .012*sin(k*70)*hold(k, SPIN+.1, LANDS, .2); xc = tr(k, (0, XS[1]-.35), (MUG2-.4, XS[1]-.20, "l"), (MUG2+.5, XS[1]-.75)); d = tr(k, (0, -12.6), (MUG2-.4, -11.6, "l"), (MUG2+.6, -10.2), (9, -9.6, "l")); aim((xc, d, 1.7+sh), (xc, 0, tr(k, (0, 2.55), (MUG2-.4, 2.40), (MUG2+.6, 2.05))+sh)); foc = -d-1.8
    else:
        k = t-20; L_ = SPIN2+1.30; sh = .10*exp(-9*(k-L_))*sin(60*(k-L_)) if k > L_ else 0; xc = tr(k, (0, XS[1]+1.9), (L_+.1, XS[1]+2.3, "l"), (L_+1.15, XS[2]-.85), (ROOMLEN, XS[2]-1.15, "l")); d = tr(k, (0, -15.6), (L_+.1, -14.6, "l"), (L_+1.15, -9.0), (ROOMLEN, -8.5, "l")); aim((xc, d, 1.8+sh), (xc, 0, tr(k, (L_, 2.35), (L_+1.15, 1.95))+sh)); foc = -d-1.6
    cd.lens = 36; cd.dof.focus_distance = foc; cd.dof.aperture_fstop = 1.8 if t < 15 else 2.5
if os.environ.get("LINEUP"):                                    # the candidates next to each other, by lamplight and then in the dark
    def pose(t):
        CAT.root.location = (0, 0, -9); dark = t > 5; [emit(m, 0 if dark else 28) for m, _ in LAMPS]; [setattr(d, "energy", 0 if dark else 1500) for _, d in LAMPS]; [emit(m, 0) for m in LEDM]; emit(GLOWEYE, 0); FILL.data.energy = 4 if dark else 480; RIM.data.energy = 0; i = min(2, int(t-6)) if dark else 0
        for j, (q, k) in enumerate(MORE): set_cat(q, .3*j, XS[1]-2.9+2.85*j if not dark else (XS[1]-.95 if j == i else 30+j), -1.35, 0, 0, 0, .10 if not dark else 0, 0, 0, 0, ((.05, .42), (.05, .42+(2.0 if j == 0 and not dark else 0))), .8 if j == 2 and not dark else 0)
        x = XS[1]-.95; KEY.location = (x+1.7, -4.9, 6.6); KEY.rotation_euler = (Vector((x, -1.35, 1.1))-KEY.location).to_track_quat("-Z", "Y").to_euler(); KEY.data.energy = 950*dark; RIM.location = (x-1.4, .6, 4.0); RIM.rotation_euler = (Vector((x, -1.35, 1.4))-RIM.location).to_track_quat("-Z", "Y").to_euler(); RIM.data.energy = 90*dark
    def shoot(t):
        if t > 5: aim((XS[1]-.95, -7.4, 1.65), (XS[1]-.95, 0, 1.38)); cd.dof.focus_distance = 6.0
        else: aim((XS[1]-.08, -12.6, 1.7), (XS[1]-.08, 0, 1.45)); cd.dof.focus_distance = 11.2
        cd.lens = 36; cd.dof.aperture_fstop = 3
# ---- render
sc.render.engine = "CYCLES"; pr = bpy.context.preferences.addons["cycles"].preferences; GPU = None
for kind_ in ("OPTIX", "CUDA", "HIP", "ONEAPI", "METAL"):            # the first kind of graphics card that is there, or the processor
    try: pr.compute_device_type = kind_
    except TypeError: continue
    pr.get_devices()
    if any(d.type == kind_ for d in pr.devices): GPU = kind_; [setattr(d, "use", d.type == kind_) for d in pr.devices]; break
print("RENDERS ON", GPU or "CPU")
cy = sc.cycles; cy.device = "GPU" if GPU else "CPU"; cy.samples = int(SPP); cy.use_adaptive_sampling = False; cy.use_denoising = True; cy.denoiser = "OPTIX" if GPU == "OPTIX" else "OPENIMAGEDENOISE"; cy.max_bounces = 4; cy.diffuse_bounces = 2; cy.glossy_bounces = 2; cy.sample_clamp_indirect = 1.2; cy.caustics_reflective = cy.caustics_refractive = False; cy.use_light_tree = True
r = sc.render; r.resolution_x = int(WID); r.resolution_y = int(WID)*9//16; r.use_persistent_data = True; r.use_motion_blur = True; r.motion_blur_shutter = 1.0; r.image_settings.file_format = "OPEN_EXR"; r.image_settings.color_depth = "16"; r.image_settings.exr_codec = "DWAA"; sc.view_settings.view_transform = "Standard"
MOVE = [*PIV, *[o for g in COSY for o in g], *SH, *CAT.all, cam, KEY, RIM, FILL]; bpy.context.preferences.edit.keyframe_new_interpolation_type = "LINEAR"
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
