// SPDX-License-Identifier: MIT OR Apache-2.0

package export

import (
	"fmt"
	_ "image/png" // PNG sizes
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
)

// Godot says how a scene is written.
type Godot struct {
	Name  string  // scene and root node name; default: the project folder's
	Res   string  // res:// path of the output folder in the Godot project; default res://<folder>/
	FPS   float64 // keys a second where motion is baked; default 60
	Scale float64 // scale of the root node; default 1
}

// GodotScene writes a Godot 4.4+ scene without addons or scripts: a Skeleton2D with a Bone2D a
// bone, a Polygon2D for each picture of each slot, weighted to the bones, and an
// AnimationPlayer with every animation. Keys stay keys (bezier curves as bezier tracks, steps as
// steps); what Godot has no counterpart for (IK, inherit modes, shear) is baked into keys at
// o.FPS. Pictures shown by a slot switch through visible, the draw order through z_index,
// events become animation markers. It writes <name>.tscn and images/ into dir.
func GodotScene(p *project.Project, o Godot, dir string) (*Result, error) {
	if err := p.Sk.Validate(); err != nil {
		return nil, err
	}
	g := &scene{p: p, sk: p.Sk, fps: o.FPS, res: &Result{}, baked: map[string][]string{}}
	if g.fps <= 0 {
		g.fps = 60
	}
	if g.fps > 240 {
		return nil, fmt.Errorf("bake_fps %g: at most 240 keys a second", g.fps)
	}
	if !(o.Scale <= project.MaxScale) {
		return nil, fmt.Errorf("scale %g: at most %d", o.Scale, project.MaxScale)
	}
	for _, a := range p.Sk.Anims {
		if n := a.Duration() * g.fps; n > 5*model.MaxFrames {
			return nil, fmt.Errorf("%s lasts %g s: %.0f baked keys a bone, at most %d; give a lower bake_fps", a.Name, a.Duration(), n, 5*model.MaxFrames)
		}
	}
	name := o.Name
	if name == "" {
		name = filepath.Base(p.Dir)
	}
	resDir := o.Res
	if resDir == "" {
		resDir = "res://" + filepath.Base(dir) + "/"
		g.res.Notes = append(g.res.Notes, "the scene expects its folder at "+resDir+" in the Godot project; give res to place it elsewhere")
	}
	if !strings.HasSuffix(resDir, "/") {
		resDir += "/"
	}
	g.skeleton()
	if err := g.polygons(); err != nil {
		return nil, err
	}
	for _, a := range g.sk.Anims {
		g.anims = append(g.anims, g.animation(a))
	}
	g.fill()
	text := g.write(name, resDir, o.Scale)
	scenePath := filepath.Join(dir, fileName(name)+".tscn")
	if err := p.WriteFile(scenePath, []byte(text)); err != nil {
		return nil, err
	}
	g.res.Files = append(g.res.Files, scenePath)
	for _, im := range g.images {
		to, err := copyPicture(p, im, dir)
		if err != nil {
			return nil, err
		}
		g.res.Files = append(g.res.Files, to)
	}
	for _, what := range project.SortedKeys(g.baked) {
		g.res.Baked = append(g.res.Baked, what+": "+strings.Join(g.baked[what], ", "))
	}
	return g.res, nil
}

// mat is a 2D affine transform in Godot space (Y down): x axis (a, b), y axis (c, d), origin.
type mat [6]float64

var identity = mat{1, 0, 0, 1, 0, 0}

// flip turns a skeleton-space transform (Y up) into Godot space: F M F with F = diag(1, -1).
func flip(m geom.Affine) mat { return mat{m.A, -m.B, -m.C, m.D, m.TX, -m.TY} }

func (m mat) mul(k mat) mat {
	return mat{
		m[0]*k[0] + m[2]*k[1], m[1]*k[0] + m[3]*k[1],
		m[0]*k[2] + m[2]*k[3], m[1]*k[2] + m[3]*k[3],
		m[0]*k[4] + m[2]*k[5] + m[4], m[1]*k[4] + m[3]*k[5] + m[5],
	}
}

func (m mat) inv() mat {
	a, b, c, d, x, y := m[0], m[1], m[2], m[3], m[4], m[5]
	t := a*d - b*c
	return mat{d / t, -b / t, -c / t, a / t, (c*y - d*x) / t, (b*x - a*y) / t}
}

// fields are a Node2D's position, rotation, scale and skew, as Godot decomposes a transform.
type fields struct {
	pos   [2]float64
	rot   float64
	scale [2]float64
	skew  float64
}

func split(m mat) fields {
	a, b, c, d := m[0], m[1], m[2], m[3]
	det := 1.0
	if a*d-b*c < 0 {
		det = -1
	}
	sx, sy := math.Hypot(a, b), math.Hypot(c, d)
	cos := 0.0
	if sx*sy > 0 {
		cos = (a*c + b*d) / (sx * sy * det)
	}
	return fields{pos: [2]float64{m[4], m[5]}, rot: math.Atan2(b, a), scale: [2]float64{sx, det * sy}, skew: math.Acos(math.Max(-1, math.Min(1, cos))) - math.Pi/2}
}

func (f fields) get(prop string) []float64 {
	switch prop {
	case "position":
		return f.pos[:]
	case "rotation":
		return []float64{f.rot}
	case "scale":
		return f.scale[:]
	}
	return []float64{f.skew}
}

// poly is a Polygon2D: one picture of a slot.
type poly struct {
	slot   int
	att    *model.Attachment
	node   string
	image  string
	points []geom.Vec // Godot space, in the rest pose
	uv     []geom.Vec // px of the picture
	tris   []int
	hull   int
	bones  []int       // bones with weights, in order
	w      [][]float64 // per bone in bones, per vertex
	color  [4]float64
	shown  bool
	blend  string
}

// track is an animation track as written.
type track struct {
	path string // node path:property[:component]
	text string // everything after tracks/<k>/, one field a line, without the prefix
}

type anim struct {
	name    string
	length  float64
	loop    bool
	tracks  []track
	markers []marker
}

type marker struct {
	name string
	t    float64
}

type scene struct {
	p     *project.Project
	sk    *model.Skeleton
	fps   float64
	res   *Result
	baked map[string][]string // what -> animations

	rest     *pose.Pose // the pose meshes are bound in: each Bone2D's rest
	setup    *pose.Pose // the setup pose as shown (IK applied): each Bone2D's fields
	fields   []fields
	path     []string // bone paths below the Skeleton2D
	driven   map[int]string
	polys    []*poly
	images   []string
	anims    []*anim
	material map[string]int // blend -> CanvasItemMaterial blend_mode
}

// world is a bone's Godot transform in a pose; -1 is the skeleton.
func (g *scene) world(ps *pose.Pose, b int) mat {
	if b < 0 {
		return identity
	}
	return flip(ps.World[b])
}

func (g *scene) local(ps *pose.Pose, b int) mat {
	return g.world(ps, g.sk.Bones[b].Parent).inv().mul(g.world(ps, b))
}

func (g *scene) skeleton() {
	sk := g.sk
	g.setup = pose.New(sk)
	fk := &pose.Pose{Sk: sk}
	fk.Reset()
	fk.UpdateWorldFK()
	// Meshes are bound in the setup pose, with or without IK: whichever their bone points agree in.
	g.rest = g.setup
	if s, f := spread(g.setup), spread(fk); f < s-1e-9 {
		g.rest = fk
	}
	if d := spread(g.rest); d > 0.05 {
		g.res.Lost = append(g.res.Lost, fmt.Sprintf("meshes were bound in another pose than the setup one: their bones place a vertex up to %.2f px apart, Godot takes the first", d))
	}
	used := map[string]map[string]bool{}
	g.path = make([]string, len(sk.Bones))
	g.fields = make([]fields, len(sk.Bones))
	g.driven = map[int]string{}
	for i, b := range sk.Bones {
		parent := ""
		if b.Parent >= 0 {
			parent = g.path[b.Parent] + "/"
		}
		g.path[i] = parent + unique(used, parent, nodeName(b.Name))
		g.fields[i] = split(g.local(g.setup, i))
		// The turn nearest the bone's own rotation, so keys and rest values agree.
		g.fields[i].rot = nearAngle(g.fields[i].rot, -b.Rotation*geom.Deg)
		if b.Inherit != "" && b.Inherit != model.InheritNormal {
			g.driven[i] = "inherit mode " + b.Inherit
		}
	}
	for _, k := range sk.IK {
		for _, b := range k.Bones {
			g.driven[b] = "IK " + k.Name
		}
	}
}

// spread is how far apart the bones of a weighted vertex place it in a pose, at most.
func spread(ps *pose.Pose) float64 {
	worst := 0.0
	for _, s := range ps.Sk.Slots {
		for _, a := range s.Attachments {
			for _, v := range a.Weights {
				for k := 1; k < len(v); k++ {
					p0 := ps.World[v[0].Bone].Apply(geom.Vec{X: v[0].X, Y: v[0].Y})
					pk := ps.World[v[k].Bone].Apply(geom.Vec{X: v[k].X, Y: v[k].Y})
					worst = math.Max(worst, p0.Dist(pk))
				}
			}
		}
	}
	return worst
}

func (g *scene) polygons() error {
	sk := g.sk
	used := map[string]map[string]bool{}
	seen := map[string]bool{}
	g.material = map[string]int{}
	for s, sl := range sk.Slots {
		for _, a := range sl.Attachments {
			name := sl.Name
			if a.Name != sl.Name {
				name = sl.Name + "__" + a.Name
			}
			q := &poly{slot: s, att: a, node: unique(used, "", nodeName(name)), image: a.Image(), shown: sl.Attachment == a.Name, blend: sl.Blend}
			for k := range q.color {
				q.color[k] = a.Color[k] * sl.Color[k]
			}
			switch sl.Blend {
			case "", "normal":
			case "additive":
				g.material[sl.Blend] = 1
			case "multiply":
				g.material[sl.Blend] = 3
			default:
				g.res.Lost = append(g.res.Lost, fmt.Sprintf("blend %s of slot %s (drawn as normal)", sl.Blend, sl.Name))
			}
			tex, err := g.p.Texture(q.image)
			if err != nil {
				return fmt.Errorf("slot %s: %w", sl.Name, err)
			}
			if !seen[q.image] {
				seen[q.image] = true
				g.images = append(g.images, q.image)
			}
			d := g.rest.DrawableOf(s, a)
			for _, v := range d.Positions {
				q.points = append(q.points, geom.Vec{X: v.X, Y: -v.Y})
			}
			for _, uv := range d.UVs {
				q.uv = append(q.uv, geom.Vec{X: uv.X * float64(tex.W), Y: uv.Y * float64(tex.H)})
			}
			q.tris = d.Triangles
			q.hull = len(q.points)
			if a.Type == model.Mesh && a.Hull > 0 && a.Hull < len(q.points) {
				q.hull = a.Hull
			}
			if a.Type == model.Mesh && a.Weights != nil {
				at := map[int]int{}
				for v, ws := range a.Weights {
					for _, w := range ws {
						k, ok := at[w.Bone]
						if !ok {
							k = len(q.bones)
							at[w.Bone] = k
							q.bones = append(q.bones, w.Bone)
							q.w = append(q.w, make([]float64, len(q.points)))
						}
						q.w[k][v] += w.W
					}
				}
			} else {
				all := make([]float64, len(q.points))
				for v := range all {
					all[v] = 1
				}
				q.bones, q.w = []int{sl.Bone}, [][]float64{all}
			}
			g.polys = append(g.polys, q)
		}
	}
	return nil
}

// key is a key of one property in Godot values.
type key struct {
	t     float64
	v     []float64
	curve model.Curve
}

// keyable reports whether a bone's channel keys turn into Godot property keys as they are:
// its setup has no shear and no mirrored X axis, so rotation and scale mean the same in both.
func keyable(b *model.Bone) bool { return b.ShearX == 0 && b.ShearY == 0 && b.ScaleX > 0 }

func (g *scene) animation(a *model.Animation) *anim {
	sk := g.sk
	out := &anim{name: a.Name, length: math.Max(a.Duration(), 0.001)}
	if cl := g.p.Meta.Clips[a.Name]; cl != nil && cl.Check() == nil {
		out.length, out.loop = cl.Duration(), cl.Loop
	}
	for _, d := range a.Deform {
		g.res.Lost = append(g.res.Lost, fmt.Sprintf("deform keys of %s in slot %s in %s", d.Attachment, sk.Slots[d.Slot].Name, a.Name))
	}
	// Bones Godot cannot take keys of as they are: baked from the poses.
	need := map[int]string{}
	for b, why := range g.driven {
		need[b] = why
	}
	for _, tl := range a.Bones {
		if tl.Empty() || need[tl.Bone] != "" {
			continue
		}
		for _, ch := range model.BoneChannels {
			if len(tl.Ch[ch]) == 0 || need[tl.Bone] != "" {
				continue
			}
			switch {
			case ch != model.ChRotate && ch != model.ChTranslate && ch != model.ChScale:
				need[tl.Bone] = "channel " + ch
			case !keyable(sk.Bones[tl.Bone]):
				need[tl.Bone] = "setup shear or mirrored scale"
			}
		}
	}
	done := map[int]bool{}
	if len(need) > 0 {
		times := map[float64]bool{0: true, out.length: true}
		for f := 1; float64(f)/g.fps < out.length-1e-6; f++ {
			times[float64(f)/g.fps] = true
		}
		addKeys := func(ks []model.Key) {
			for i, k := range ks {
				if k.Time > out.length {
					continue
				}
				times[k.Time] = true
				// A step stays a step; so does the setup pose up to the first key.
				if i == 0 && k.Time > 2e-4 || i > 0 && ks[i-1].Curve.Kind == model.Stepped && k.Time-ks[i-1].Time > 2e-4 {
					times[k.Time-1e-4] = true
				}
			}
		}
		for _, tl := range a.Bones {
			for _, ks := range tl.Ch {
				addKeys(ks)
			}
		}
		for _, tl := range a.IK {
			ks := make([]model.Key, len(tl.Keys))
			for i, k := range tl.Keys {
				ks[i] = k.Key
			}
			addKeys(ks)
		}
		poses := g.posesAt(a, times)
		for _, b := range sortedInts(need) {
			done[b] = true
			var own []model.Key
			stepped := g.driven[b] == ""
			if tl := a.BoneTimeline(b, false); tl != nil {
				for _, ch := range model.BoneChannels {
					ks := tl.Ch[ch]
					own = append(own, ks...)
					for i := 0; i+1 < len(ks); i++ { // the last key's curve leads nowhere
						stepped = stepped && ks[i].Curve.Kind == model.Stepped
					}
				}
			}
			stepped = stepped && len(own) > 0
			var ts []track
			if stepped { // a bone with stepped keys only keeps exactly its keys
				at := map[float64]bool{0: true}
				for _, k := range own {
					at[k.Time] = true
				}
				ts = g.bakeBone(b, g.posesAt(a, at), 0)
			} else {
				ts = g.bakeBone(b, poses, 1)
			}
			if len(ts) > 0 && !stepped {
				what := fmt.Sprintf("bone %s (%s)", sk.Bones[b].Name, need[b])
				g.baked[what] = append(g.baked[what], a.Name)
			}
			out.tracks = append(out.tracks, ts...)
		}
	}
	for _, tl := range a.Bones {
		if done[tl.Bone] {
			continue
		}
		bone := sk.Bones[tl.Bone]
		for _, ch := range []string{model.ChRotate, model.ChTranslate, model.ChScale} {
			ks := tl.Ch[ch]
			if len(ks) == 0 {
				continue
			}
			prop := map[string]string{model.ChRotate: "rotation", model.ChTranslate: "position", model.ChScale: "scale"}[ch]
			keys := make([]key, len(ks))
			for i, k := range ks {
				keys[i] = key{t: k.Time, v: toGodot(bone, ch, k.V), curve: k.Curve}
			}
			out.tracks = append(out.tracks, tracks("Skeleton2D/"+g.path[tl.Bone]+":"+prop, keys, g.fields[tl.Bone].get(prop))...)
		}
	}
	for _, tl := range a.Slots {
		var mine []*poly
		for _, q := range g.polys {
			if q.slot == tl.Slot {
				mine = append(mine, q)
			}
		}
		if len(tl.Attachment) > 0 {
			for _, q := range mine {
				var ts []float64
				var vs []string
				if tl.Attachment[0].Time > 1e-6 {
					ts, vs = append(ts, 0), append(vs, strconv.FormatBool(q.shown))
				}
				for _, k := range tl.Attachment {
					ts, vs = append(ts, k.Time), append(vs, strconv.FormatBool(k.Name == q.att.Name))
				}
				out.tracks = append(out.tracks, valueTrack("Parts/"+q.node+":visible", ts, vs, 1, 1))
			}
		}
		if len(tl.RGBA)+len(tl.RGB)+len(tl.Alpha) > 0 {
			out.tracks = append(out.tracks, g.colour(a, tl, mine, out.length)...)
		}
	}
	if len(a.DrawOrder) > 0 {
		var ts []float64
		var ranks [][]int
		rank := func(order []int) []int {
			r := make([]int, len(sk.Slots))
			for i, s := range order {
				r[s] = i
			}
			return r
		}
		if a.DrawOrder[0].Time > 1e-6 {
			ts = append(ts, 0)
			ranks = append(ranks, rank(pose.New(sk).DrawOrder))
		}
		for _, k := range a.DrawOrder {
			ts = append(ts, k.Time)
			ranks = append(ranks, rank(pose.At(sk, a, k.Time).DrawOrder))
		}
		for _, q := range g.polys {
			vs := make([]string, len(ts))
			for i := range ts {
				vs[i] = strconv.Itoa(ranks[i][q.slot])
			}
			out.tracks = append(out.tracks, valueTrack("Parts/"+q.node+":z_index", ts, vs, 1, 1))
		}
	}
	count := map[string]int{}
	for _, e := range a.Events {
		count[e.Name]++
		n := e.Name
		if count[e.Name] > 1 {
			n = fmt.Sprintf("%s_%d", e.Name, count[e.Name])
		}
		out.markers = append(out.markers, marker{name: n, t: e.Time})
	}
	for _, n := range project.SortedKeys(count) {
		if count[n] > 1 {
			g.res.Notes = append(g.res.Notes, fmt.Sprintf("event %s fires %d times in %s: Godot keeps one marker a name, so they are %s, %s_2 and on", n, count[n], a.Name, n, n))
		}
	}
	return out
}

// posesAt poses an animation at the given times, in order.
func (g *scene) posesAt(a *model.Animation, times map[float64]bool) []timedPose {
	var ts []float64
	for t := range times {
		ts = append(ts, t)
	}
	sort.Float64s(ts)
	out := make([]timedPose, len(ts))
	for i, t := range ts {
		out[i] = timedPose{t, pose.At(g.sk, a, t)}
	}
	return out
}

type timedPose struct {
	t  float64
	ps *pose.Pose
}

// nearAngle is the angle equal to r up to whole turns that lies nearest to.
func nearAngle(r, to float64) float64 { return r - 2*math.Pi*math.Round((r-to)/(2*math.Pi)) }

// toGodot converts a bone key's values to the Godot property.
func toGodot(b *model.Bone, ch string, v []float64) []float64 {
	at := func(i int) float64 {
		if i < len(v) {
			return v[i]
		}
		return model.ChannelRest(ch)
	}
	switch ch {
	case model.ChRotate:
		return []float64{-(b.Rotation + at(0)) * geom.Deg}
	case model.ChTranslate:
		return []float64{b.X + at(0), -(b.Y + at(1))}
	}
	return []float64{b.ScaleX * at(0), b.ScaleY * at(1)}
}

// bakeBone keys a bone's Godot fields from poses: a track for each field that moves.
func (g *scene) bakeBone(b int, poses []timedPose, interp int) []track {
	path := "Skeleton2D/" + g.path[b]
	fs := make([]fields, len(poses))
	for i, tp := range poses {
		fs[i] = split(g.local(tp.ps, b))
	}
	// Rotation without turns of 2π: the first frame nearest the rest, each next nearest the last.
	for i := range fs {
		to := g.fields[b].rot
		if i > 0 {
			to = fs[i-1].rot
		}
		fs[i].rot = nearAngle(fs[i].rot, to)
	}
	var out []track
	for _, prop := range []string{"position", "rotation", "scale", "skew"} {
		rest := g.fields[b].get(prop)
		moves := false
		for _, f := range fs {
			moves = moves || !same(f.get(prop), rest)
		}
		if !moves {
			continue
		}
		var ts []float64
		var vs []string
		for i, f := range fs {
			v := f.get(prop)
			if i == 0 || i == len(fs)-1 || !same(v, fs[i-1].get(prop)) || !same(v, fs[i+1].get(prop)) {
				ts, vs = append(ts, poses[i].t), append(vs, vec(v, 6))
			}
		}
		out = append(out, valueTrack(path+":"+prop, ts, vs, interp, 0))
	}
	return out
}

// colour keys a slot's tint: sampled at its keys (and holds before the key after a step), or
// at g.fps where a curve eases.
func (g *scene) colour(a *model.Animation, tl *model.SlotTimeline, mine []*poly, length float64) []track {
	times := map[float64]bool{0: true}
	stepped, eased := true, false
	for _, ks := range [][]model.Key{tl.RGBA, tl.RGB, tl.Alpha} {
		for i, k := range ks {
			if k.Time > length {
				continue
			}
			times[k.Time] = true
			if i == 0 && k.Time > 2e-4 {
				times[k.Time-1e-4] = true // the setup tint holds up to the first key
			}
			if i+1 < len(ks) {
				switch k.Curve.Kind {
				case model.Stepped:
					if ks[i+1].Time-k.Time > 2e-4 {
						times[ks[i+1].Time-1e-4] = true
					}
				case model.Bezier:
					eased = true
				}
				stepped = stepped && k.Curve.Kind == model.Stepped
			}
		}
	}
	if eased {
		for f := 0; float64(f)/g.fps < length; f++ {
			times[float64(f)/g.fps] = true
		}
		what := "tint of slot " + g.sk.Slots[tl.Slot].Name + " (eased)"
		g.baked[what] = append(g.baked[what], a.Name)
	}
	poses := g.posesAt(a, times)
	interp := 1
	if stepped {
		interp = 0
	}
	var out []track
	for _, q := range mine {
		ts := make([]float64, len(poses))
		vs := make([]string, len(poses))
		for i, tp := range poses {
			c := tp.ps.Color[tl.Slot]
			for k := range c {
				c[k] *= q.att.Color[k]
			}
			ts[i], vs[i] = tp.t, colour(c)
		}
		out = append(out, valueTrack("Parts/"+q.node+":self_modulate", ts, vs, interp, 0))
	}
	return out
}

// tracks turns the keys of one property into a value track, or a bezier track for each
// component where curves ease. Before the first key the property holds start.
func tracks(path string, keys []key, start []float64) []track {
	if keys[0].t > 1e-6 {
		keys = append([]key{{t: 0, v: start, curve: model.CurveStepped}}, keys...)
	}
	steps := 0
	for _, k := range keys[:len(keys)-1] {
		if k.curve.Kind == model.Stepped {
			steps++
		}
	}
	values := func(ks []key) ([]float64, []string) {
		ts, vs := make([]float64, len(ks)), make([]string, len(ks))
		for i, k := range ks {
			ts[i], vs[i] = k.t, vec(k.v, 6)
		}
		return ts, vs
	}
	if len(keys) == 1 || steps == len(keys)-1 {
		ts, vs := values(keys)
		return []track{valueTrack(path, ts, vs, 0, 0)}
	}
	// A step among moving keys: hold the value until just before the next key.
	var ks []key
	for i, k := range keys {
		if k.curve.Kind == model.Stepped && i+1 < len(keys) && keys[i+1].t-k.t > 2e-4 {
			ks = append(ks, key{t: k.t, v: k.v}, key{t: keys[i+1].t - 1e-4, v: k.v})
			continue
		}
		ks = append(ks, k)
	}
	eased := false
	for _, k := range ks[:len(ks)-1] {
		eased = eased || k.curve.Kind == model.Bezier
	}
	if !eased {
		ts, vs := values(ks)
		return []track{valueTrack(path, ts, vs, 1, 0)}
	}
	var out []track
	for c := range ks[0].v {
		p := path
		if len(ks[0].v) == 2 {
			p += ":" + []string{"x", "y"}[c]
		}
		in := make([][2]float64, len(ks))
		outH := make([][2]float64, len(ks))
		for i := 0; i+1 < len(ks); i++ {
			b, ok := ks[i].curve.For(c)
			if !ok {
				continue
			}
			dt, dv := ks[i+1].t-ks[i].t, ks[i+1].v[c]-ks[i].v[c]
			outH[i] = [2]float64{b[0] * dt, b[1] * dv}
			in[i+1] = [2]float64{(b[2] - 1) * dt, (b[3] - 1) * dv}
		}
		var pts, ts, modes []string
		for i, k := range ks {
			pts = append(pts, num(k.v[c], 6), num(in[i][0], 6), num(in[i][1], 6), num(outH[i][0], 6), num(outH[i][1], 6))
			ts = append(ts, num(k.t, 5))
			modes = append(modes, "0")
		}
		out = append(out, track{path: p, text: fmt.Sprintf("type = \"bezier\"\npath = NodePath(%s)\ninterp = 1\nkeys = {\n\"handle_modes\": PackedInt32Array(%s),\n\"points\": PackedFloat32Array(%s),\n\"times\": PackedFloat32Array(%s)\n}",
			quote(p), strings.Join(modes, ", "), strings.Join(pts, ", "), strings.Join(ts, ", "))})
	}
	return out
}

// valueTrack writes a value track: interp 0 nearest, 1 linear; update 0 continuous, 1 discrete.
func valueTrack(path string, times []float64, values []string, interp, update int) track {
	ts := make([]string, len(times))
	tr := make([]string, len(times))
	for i, t := range times {
		ts[i], tr[i] = num(t, 5), "1"
	}
	return track{path: path, text: fmt.Sprintf("type = \"value\"\npath = NodePath(%s)\ninterp = %d\nkeys = {\n\"times\": PackedFloat32Array(%s),\n\"transitions\": PackedFloat32Array(%s),\n\"update\": %d,\n\"values\": [%s]\n}",
		quote(path), interp, strings.Join(ts, ", "), strings.Join(tr, ", "), update, strings.Join(values, ", "))}
}

// base is a track's node path and property, without a component.
func base(path string) string {
	parts := strings.SplitN(path, ":", 3)
	if len(parts) < 2 {
		return path
	}
	return parts[0] + ":" + parts[1]
}

// fill gives every animation a key for each property another animation keys, so none keeps a
// value left by the one before; RESET holds the rest of them all.
func (g *scene) fill() {
	var all []string
	seen := map[string]bool{}
	for _, a := range g.anims {
		for _, t := range a.tracks {
			if b := base(t.path); !seen[b] {
				seen[b] = true
				all = append(all, b)
			}
		}
	}
	sort.Strings(all)
	restTrack := func(b string) track {
		update := 0
		if strings.HasSuffix(b, ":visible") || strings.HasSuffix(b, ":z_index") {
			update = 1
		}
		return valueTrack(b, []float64{0}, []string{g.restValue(b)}, 1, update)
	}
	for _, a := range g.anims {
		has := map[string]bool{}
		for _, t := range a.tracks {
			has[base(t.path)] = true
		}
		for _, b := range all {
			if !has[b] {
				a.tracks = append(a.tracks, restTrack(b))
			}
		}
	}
	reset := &anim{name: "RESET", length: 0.001}
	for _, b := range all {
		reset.tracks = append(reset.tracks, restTrack(b))
	}
	g.anims = append([]*anim{reset}, g.anims...)
}

func (g *scene) restValue(b string) string {
	node, prop, _ := strings.Cut(b, ":")
	for _, q := range g.polys {
		if node == "Parts/"+q.node {
			switch prop {
			case "visible":
				return strconv.FormatBool(q.shown)
			case "z_index":
				return strconv.Itoa(q.slot)
			}
			return colour(q.color)
		}
	}
	for i, p := range g.path {
		if node == "Skeleton2D/"+p {
			return vec(g.fields[i].get(prop), 6)
		}
	}
	return "0"
}

func (g *scene) write(name, resDir string, scale float64) string {
	var w strings.Builder
	line := func(f string, a ...any) { fmt.Fprintf(&w, f+"\n", a...) }
	blends := project.SortedKeys(g.material)
	line("[gd_scene load_steps=%d format=3]", len(g.images)+len(blends)+len(g.anims)+2)
	line("")
	for i, im := range g.images {
		line("[ext_resource type=\"Texture2D\" path=%s id=\"tex_%d\"]", quote(resDir+"images/"+im+".png"), i)
	}
	line("")
	for _, b := range blends {
		line("[sub_resource type=\"CanvasItemMaterial\" id=\"blend_%s\"]", b)
		line("blend_mode = %d", g.material[b])
		line("")
	}
	for i, a := range g.anims {
		line("[sub_resource type=\"Animation\" id=\"anim_%d\"]", i)
		line("resource_name = %s", quote(a.name))
		line("length = %s", num(a.length, 5))
		if a.loop {
			line("loop_mode = 1")
		}
		if len(a.markers) > 0 {
			var ms []string
			for _, m := range a.markers {
				ms = append(ms, fmt.Sprintf("{\n\"color\": Color(1, 1, 1, 1),\n\"name\": &%s,\n\"time\": %s\n}", quote(m.name), num(m.t, 5)))
			}
			line("markers = [%s]", strings.Join(ms, ", "))
		}
		for k, t := range a.tracks {
			// type, path and interp, then the flags, then the keys.
			fs := strings.SplitN(t.text, "\n", 4)
			line("tracks/%d/%s", k, fs[0])
			line("tracks/%d/imported = false", k)
			line("tracks/%d/enabled = true", k)
			line("tracks/%d/%s", k, fs[1])
			line("tracks/%d/%s", k, fs[2])
			// A loop holds its last key up to its end, as the skeleton does; no blend back to the first.
			line("tracks/%d/loop_wrap = false", k)
			line("tracks/%d/%s", k, fs[3])
		}
		line("")
	}
	line("[sub_resource type=\"AnimationLibrary\" id=\"lib\"]")
	line("_data = {")
	var lib []string
	for i, a := range g.anims {
		lib = append(lib, fmt.Sprintf("&%s: SubResource(\"anim_%d\")", quote(a.name), i))
	}
	line("%s", strings.Join(lib, ",\n"))
	line("}")
	line("")
	line("[node name=%s type=\"Node2D\"]", quote(nodeName(name)))
	if scale > 0 && scale != 1 {
		line("scale = Vector2(%s, %s)", num(scale, 6), num(scale, 6))
	}
	line("")
	line("[node name=\"Skeleton2D\" type=\"Skeleton2D\" parent=\".\"]")
	line("")
	for i, b := range g.sk.Bones {
		parent := "Skeleton2D"
		if b.Parent >= 0 {
			parent += "/" + g.path[b.Parent]
		}
		f := g.fields[i]
		line("[node name=%s type=\"Bone2D\" parent=%s]", quote(g.path[i][strings.LastIndex(g.path[i], "/")+1:]), quote(parent))
		line("position = %s", vec(f.pos[:], 5))
		if math.Abs(f.rot) > 1e-6 {
			line("rotation = %s", num(f.rot, 7))
		}
		if !same(f.scale[:], []float64{1, 1}) {
			line("scale = %s", vec(f.scale[:], 6))
		}
		if math.Abs(f.skew) > 1e-5 {
			line("skew = %s", num(f.skew, 7))
		}
		m := g.local(g.rest, i)
		rest := make([]string, 6)
		for k, x := range m {
			d := 7
			if k >= 4 {
				d = 5
			}
			rest[k] = num(x, d)
		}
		line("rest = Transform2D(%s)", strings.Join(rest, ", "))
		line("auto_calculate_length_and_angle = false")
		line("length = %s", num(math.Max(b.Length, 1), 4))
		line("bone_angle = 0.0")
		line("")
	}
	line("[node name=\"Parts\" type=\"Node2D\" parent=\".\"]")
	line("")
	for _, q := range g.polys {
		line("[node name=%s type=\"Polygon2D\" parent=\"Parts\"]", quote(q.node))
		if !q.shown {
			line("visible = false")
		}
		if _, ok := g.material[q.blend]; ok {
			line("material = SubResource(\"blend_%s\")", q.blend)
		}
		if !same(q.color[:], []float64{1, 1, 1, 1}) {
			line("self_modulate = %s", colour(q.color))
		}
		img := 0
		for i, im := range g.images {
			if im == q.image {
				img = i
			}
		}
		line("texture = ExtResource(\"tex_%d\")", img)
		line("skeleton = NodePath(\"../../Skeleton2D\")")
		line("polygon = PackedVector2Array(%s)", points(q.points))
		line("uv = PackedVector2Array(%s)", points(q.uv))
		var tris []string
		for k := 0; k+2 < len(q.tris); k += 3 {
			tris = append(tris, fmt.Sprintf("PackedInt32Array(%d, %d, %d)", q.tris[k], q.tris[k+1], q.tris[k+2]))
		}
		line("polygons = [%s]", strings.Join(tris, ", "))
		var bones []string
		for k, b := range q.bones {
			ws := make([]string, len(q.w[k]))
			for v, x := range q.w[k] {
				ws[v] = num(x, 5)
			}
			bones = append(bones, fmt.Sprintf("NodePath(%s), PackedFloat32Array(%s)", quote(g.path[b]), strings.Join(ws, ", ")))
		}
		line("bones = [%s]", strings.Join(bones, ", "))
		if len(q.points) > q.hull {
			line("internal_vertex_count = %d", len(q.points)-q.hull)
		}
		line("")
	}
	line("[node name=\"AnimationPlayer\" type=\"AnimationPlayer\" parent=\".\"]")
	line("libraries = {")
	line("&\"\": SubResource(\"lib\")")
	line("}")
	return w.String()
}

// num writes a number rounded to d decimals, without a trailing zero or a minus zero.
func num(v float64, d int) string {
	p := math.Pow(10, float64(d))
	r := math.Round(v*p) / p
	if r == 0 {
		return "0"
	}
	return strconv.FormatFloat(r, 'f', -1, 64)
}

// vec writes an animated value: a Vector2, or a number that is plainly a float. An animation's
// result takes the type of the RESET key, so a 0 there would cut an angle to whole radians.
func vec(v []float64, d int) string {
	if len(v) == 1 {
		n := num(v[0], d)
		if !strings.Contains(n, ".") {
			n += ".0"
		}
		return n
	}
	return fmt.Sprintf("Vector2(%s, %s)", num(v[0], d), num(v[1], d))
}

func colour(c [4]float64) string {
	return fmt.Sprintf("Color(%s, %s, %s, %s)", num(c[0], 4), num(c[1], 4), num(c[2], 4), num(c[3], 4))
}

func points(ps []geom.Vec) string {
	s := make([]string, 0, 2*len(ps))
	for _, p := range ps {
		s = append(s, num(p.X, 4), num(p.Y, 4))
	}
	return strings.Join(s, ", ")
}

func same(a, b []float64) bool {
	for i := range a {
		if math.Abs(a[i]-b[i]) >= 1e-5 {
			return false
		}
	}
	return true
}

// quote writes a Godot string.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

// nodeName makes a name Godot takes for a node.
func nodeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`.:@/"%`, r) {
			return '_'
		}
		return r
	}, s)
	if s == "" {
		s = "_"
	}
	return s
}

// unique keeps sibling node names apart: a second "arm" under the same parent becomes "arm_2".
func unique(used map[string]map[string]bool, parent, name string) string {
	if used[parent] == nil {
		used[parent] = map[string]bool{}
	}
	n := name
	for k := 2; used[parent][n]; k++ {
		n = fmt.Sprintf("%s_%d", name, k)
	}
	used[parent][n] = true
	return n
}

func sortedInts[V any](m map[int]V) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}
