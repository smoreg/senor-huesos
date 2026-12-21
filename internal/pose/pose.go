// SPDX-License-Identifier: MIT OR Apache-2.0
// Derived from Rigby2D (MIT OR Apache-2.0), src/core/pose.js.

// Package pose evaluates a skeleton: animated local transforms, world transforms, IK, slot
// state, mesh deformation and draw order.
package pose

import (
	"math"
	"sort"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
)

// IKState is the animated state of an IK constraint.
type IKState struct {
	Mix, Softness                   float64
	BendPositive, Compress, Stretch bool
}

// Pose is a mutable pose of a skeleton. Reset it, Apply animations, then UpdateWorld before
// reading world transforms or vertices.
type Pose struct {
	Sk *model.Skeleton
	// Local holds the animated local transforms; Applied holds them after IK, and World is
	// computed from Applied.
	Local      []geom.Transform
	Applied    []geom.Transform
	World      []geom.Affine
	Attachment []string
	Color      [][4]float64
	DrawOrder  []int
	// Deform offsets by slot index and attachment name.
	Deform map[deformKey][]float64
	IK     []IKState
}

type deformKey struct {
	Slot int
	Name string
}

// New returns the setup pose with world transforms computed.
func New(sk *model.Skeleton) *Pose {
	p := &Pose{Sk: sk}
	p.Reset()
	p.UpdateWorld()
	return p
}

func setup(b *model.Bone) geom.Transform {
	return geom.Transform{X: b.X, Y: b.Y, Rotation: b.Rotation, ScaleX: b.ScaleX, ScaleY: b.ScaleY, ShearX: b.ShearX, ShearY: b.ShearY}
}

// Reset returns local state to the setup pose (call UpdateWorld afterwards).
func (p *Pose) Reset() {
	sk := p.Sk
	n := len(sk.Bones)
	p.Local = resize(p.Local, n)
	for i, b := range sk.Bones {
		p.Local[i] = setup(b)
	}
	ns := len(sk.Slots)
	p.Attachment = make([]string, ns)
	p.Color = make([][4]float64, ns)
	p.DrawOrder = make([]int, ns)
	for i, s := range sk.Slots {
		p.Attachment[i] = s.Attachment
		p.Color[i] = s.Color
		p.DrawOrder[i] = i
	}
	p.Deform = map[deformKey][]float64{}
	p.IK = make([]IKState, len(sk.IK))
	for i, c := range sk.IK {
		p.IK[i] = IKState{Mix: c.Mix, Softness: c.Softness, BendPositive: c.BendPositive, Compress: c.Compress, Stretch: c.Stretch}
	}
}

func resize[T any](s []T, n int) []T {
	if cap(s) >= n {
		return s[:n]
	}
	return make([]T, n)
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }

// Apply poses anim at time t on top of the current pose, blended by alpha (1 = fully).
func (p *Pose) Apply(anim *model.Animation, t, alpha float64) {
	sk := p.Sk
	hold := alpha >= 0.5
	for _, tl := range anim.Bones {
		if tl.Bone < 0 || tl.Bone >= len(sk.Bones) {
			continue
		}
		b := sk.Bones[tl.Bone]
		L := &p.Local[tl.Bone]
		x, y, rot, sx, sy, hx, hy := L.X, L.Y, L.Rotation, L.ScaleX, L.ScaleY, L.ShearX, L.ShearY
		if k := tl.Ch[model.ChRotate]; len(k) > 0 {
			rot = b.Rotation + model.SampleComponent(k, t, 0, 0)
		}
		if k := tl.Ch[model.ChTranslate]; len(k) > 0 {
			x = b.X + model.SampleComponent(k, t, 0, 0)
			y = b.Y + model.SampleComponent(k, t, 1, 0)
		}
		if k := tl.Ch[model.ChTranslateX]; len(k) > 0 {
			x = b.X + model.SampleComponent(k, t, 0, 0)
		}
		if k := tl.Ch[model.ChTranslateY]; len(k) > 0 {
			y = b.Y + model.SampleComponent(k, t, 0, 0)
		}
		if k := tl.Ch[model.ChScale]; len(k) > 0 {
			sx = b.ScaleX * model.SampleComponent(k, t, 0, 1)
			sy = b.ScaleY * model.SampleComponent(k, t, 1, 1)
		}
		if k := tl.Ch[model.ChScaleX]; len(k) > 0 {
			sx = b.ScaleX * model.SampleComponent(k, t, 0, 1)
		}
		if k := tl.Ch[model.ChScaleY]; len(k) > 0 {
			sy = b.ScaleY * model.SampleComponent(k, t, 0, 1)
		}
		if k := tl.Ch[model.ChShear]; len(k) > 0 {
			hx = b.ShearX + model.SampleComponent(k, t, 0, 0)
			hy = b.ShearY + model.SampleComponent(k, t, 1, 0)
		}
		if k := tl.Ch[model.ChShearX]; len(k) > 0 {
			hx = b.ShearX + model.SampleComponent(k, t, 0, 0)
		}
		if k := tl.Ch[model.ChShearY]; len(k) > 0 {
			hy = b.ShearY + model.SampleComponent(k, t, 0, 0)
		}
		if alpha >= 1 {
			*L = geom.Transform{X: x, Y: y, Rotation: rot, ScaleX: sx, ScaleY: sy, ShearX: hx, ShearY: hy}
		} else {
			*L = geom.Transform{
				X: lerp(L.X, x, alpha), Y: lerp(L.Y, y, alpha), Rotation: lerp(L.Rotation, rot, alpha),
				ScaleX: lerp(L.ScaleX, sx, alpha), ScaleY: lerp(L.ScaleY, sy, alpha),
				ShearX: lerp(L.ShearX, hx, alpha), ShearY: lerp(L.ShearY, hy, alpha),
			}
		}
	}

	for _, tl := range anim.Slots {
		i := tl.Slot
		if i < 0 || i >= len(sk.Slots) {
			continue
		}
		s := sk.Slots[i]
		if hold && len(tl.Attachment) > 0 {
			// Before the first key the slot shows its setup attachment.
			k := model.KeyIndexAt(len(tl.Attachment), func(j int) float64 { return tl.Attachment[j].Time }, t)
			if k >= 0 {
				p.Attachment[i] = tl.Attachment[k].Name
			} else {
				p.Attachment[i] = s.Attachment
			}
		}
		col := p.Color[i]
		before := func(keys []model.Key) bool { return len(keys) > 0 && t < keys[0].Time }
		if before(tl.RGBA) {
			col = s.Color
		}
		if before(tl.RGB) {
			col[0], col[1], col[2] = s.Color[0], s.Color[1], s.Color[2]
		}
		if before(tl.Alpha) {
			col[3] = s.Color[3]
		}
		if len(tl.RGBA) > 0 && !before(tl.RGBA) {
			for c := range 4 {
				col[c] = model.SampleComponent(tl.RGBA, t, c, 0)
			}
		}
		if len(tl.RGB) > 0 && !before(tl.RGB) {
			for c := range 3 {
				col[c] = model.SampleComponent(tl.RGB, t, c, 0)
			}
		}
		if len(tl.Alpha) > 0 && !before(tl.Alpha) {
			col[3] = model.SampleComponent(tl.Alpha, t, 0, 0)
		}
		for c := range 4 {
			p.Color[i][c] = lerp(p.Color[i][c], col[c], alpha)
		}
	}

	for _, tl := range anim.Deform {
		if len(tl.Keys) == 0 || tl.Slot < 0 || tl.Slot >= len(sk.Slots) {
			continue
		}
		att := sk.Slots[tl.Slot].Find(tl.Attachment)
		if att == nil || att.Type != model.Mesh {
			continue
		}
		d := sampleDeform(tl.Keys, t, att.DeformLength())
		key := deformKey{tl.Slot, tl.Attachment}
		if prev, ok := p.Deform[key]; ok && alpha < 1 {
			for j := range d {
				d[j] = lerp(prev[j], d[j], alpha)
			}
		}
		p.Deform[key] = d
	}

	if hold && len(anim.DrawOrder) > 0 {
		k := model.KeyIndexAt(len(anim.DrawOrder), func(j int) float64 { return anim.DrawOrder[j].Time }, t)
		if k >= 0 {
			p.DrawOrder = ApplyDrawOrder(len(sk.Slots), anim.DrawOrder[k].Offsets)
		} else {
			p.DrawOrder = ApplyDrawOrder(len(sk.Slots), nil)
		}
	}

	for _, tl := range anim.IK {
		if tl.IK < 0 || tl.IK >= len(p.IK) {
			continue
		}
		st := &p.IK[tl.IK]
		c := sk.IK[tl.IK]
		k := model.KeyIndexAt(len(tl.Keys), func(j int) float64 { return tl.Keys[j].Time }, t)
		if k < 0 {
			st.Mix = lerp(st.Mix, c.Mix, alpha)
			st.Softness = lerp(st.Softness, c.Softness, alpha)
			if hold {
				st.BendPositive, st.Compress, st.Stretch = c.BendPositive, c.Compress, c.Stretch
			}
			continue
		}
		keys := make([]model.Key, len(tl.Keys))
		for j := range tl.Keys {
			keys[j] = tl.Keys[j].Key
		}
		st.Mix = lerp(st.Mix, model.SampleComponent(keys, t, 0, c.Mix), alpha)
		st.Softness = lerp(st.Softness, model.SampleComponent(keys, t, 1, c.Softness), alpha)
		if hold {
			a := tl.Keys[k]
			st.BendPositive, st.Compress, st.Stretch = a.BendPositive, a.Compress, a.Stretch
		}
	}
}

// sampleDeform expands each key's sparse values and interpolates along its curve.
func sampleDeform(keys []model.DeformKey, t float64, n int) []float64 {
	expand := func(k model.DeformKey) []float64 {
		d := make([]float64, n)
		for j, v := range k.Vertices {
			if k.Offset+j < n {
				d[k.Offset+j] = v
			}
		}
		return d
	}
	i := model.KeyIndexAt(len(keys), func(j int) float64 { return keys[j].Time }, t)
	if i < 0 {
		return make([]float64, n) // before the first key: the setup mesh
	}
	a := keys[i]
	from := expand(a)
	if i+1 >= len(keys) || t <= a.Time || a.Curve.Kind == model.Stepped {
		return from
	}
	b := keys[i+1]
	to := expand(b)
	e := a.Curve.Ease((t-a.Time)/(b.Time-a.Time), 0)
	for j := range from {
		from[j] += (to[j] - from[j]) * e
	}
	return from
}

// ApplyDrawOrder returns the slot order for a draw order key: offsets move slots relative to
// their setup index.
func ApplyDrawOrder(count int, offsets []model.DrawOffset) []int {
	order := make([]int, count)
	if len(offsets) == 0 {
		for i := range order {
			order[i] = i
		}
		return order
	}
	for i := range order {
		order[i] = -1
	}
	sorted := append([]model.DrawOffset(nil), offsets...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Slot < sorted[j].Slot })
	var unchanged []int
	original := 0
	for _, o := range sorted {
		if o.Slot >= count {
			continue
		}
		for original < o.Slot {
			unchanged = append(unchanged, original)
			original++
		}
		at := original + o.Offset
		if at >= 0 && at < count && order[at] == -1 {
			order[at] = original
		} else {
			unchanged = append(unchanged, original)
		}
		original++
	}
	for original < count {
		unchanged = append(unchanged, original)
		original++
	}
	for i := count - 1; i >= 0; i-- {
		if order[i] == -1 {
			order[i] = unchanged[len(unchanged)-1]
			unchanged = unchanged[:len(unchanged)-1]
		}
	}
	return order
}

// UpdateWorld computes world transforms from local ones, then applies IK in order.
func (p *Pose) UpdateWorld() {
	p.UpdateWorldFK()
	for i, c := range p.Sk.IK {
		p.solveIK(c, p.IK[i])
	}
}

// UpdateWorldFK computes world transforms from local ones without IK.
func (p *Pose) UpdateWorldFK() {
	n := len(p.Sk.Bones)
	p.Applied = resize(p.Applied, n)
	copy(p.Applied, p.Local)
	p.World = resize(p.World, n)
	for i := range n {
		p.updateBone(i)
	}
}

func (p *Pose) updateBone(i int) {
	par := p.Sk.Bones[i].Parent
	local := p.Applied[i].ToAffine()
	if par < 0 {
		p.World[i] = local
		return
	}
	p.World[i] = inheritWorld(p.World[par], local, p.Sk.Bones[i].Inherit)
}

// updateBranch recomputes bone root and its descendants (parents come before children).
func (p *Pose) updateBranch(root int) {
	dirty := make([]bool, len(p.Sk.Bones))
	dirty[root] = true
	p.updateBone(root)
	for i := root + 1; i < len(p.Sk.Bones); i++ {
		if par := p.Sk.Bones[i].Parent; par >= 0 && dirty[par] {
			dirty[i] = true
			p.updateBone(i)
		}
	}
}

// inheritWorld is a child's world transform for an inherit mode. Translation always goes
// through the full parent transform; the linear part through the part the mode keeps.
func inheritWorld(parent, local geom.Affine, mode string) geom.Affine {
	if mode == model.InheritNormal || mode == "" {
		return geom.Mul(parent, local)
	}
	l := InheritLinear(parent, mode)
	return geom.Affine{
		A: l.A*local.A + l.C*local.B, B: l.B*local.A + l.D*local.B,
		C: l.A*local.C + l.C*local.D, D: l.B*local.C + l.D*local.D,
		TX: parent.A*local.TX + parent.C*local.TY + parent.TX,
		TY: parent.B*local.TX + parent.D*local.TY + parent.TY,
	}
}

// InheritLinear is the part of a parent's linear transform a child with the inherit mode
// takes (translation zero).
func InheritLinear(parent geom.Affine, mode string) geom.Affine {
	sx := math.Hypot(parent.A, parent.B)
	det := parent.Det()
	switch mode {
	case model.InheritOnlyTranslation:
		return geom.Affine{A: 1, D: 1}
	case model.InheritNoRotationOrReflection:
		l := geom.Affine{A: sx}
		if sx > 1e-12 {
			l.D = math.Abs(det) / sx
		}
		return l
	case model.InheritNoScale, model.InheritNoScaleOrReflection:
		ux, uy := 1.0, 0.0
		if sx > 1e-12 {
			ux, uy = parent.A/sx, parent.B/sx
		}
		flip := 1.0
		if mode == model.InheritNoScale && det < 0 {
			flip = -1
		}
		return geom.Affine{A: ux, B: uy, C: -uy * flip, D: ux * flip}
	}
	return geom.Affine{A: parent.A, B: parent.B, C: parent.C, D: parent.D}
}

func (p *Pose) parentSign(b int) float64 {
	par := p.Sk.Bones[b].Parent
	if par >= 0 && p.World[par].Det() < 0 {
		return -1
	}
	return 1
}

// solveIK rotates (and optionally stretches) the constrained bones so the chain reaches the
// target.
func (p *Pose) solveIK(c *model.IK, st IKState) {
	mix := st.Mix
	if mix <= 0 || len(c.Bones) == 0 {
		return
	}
	target := p.World[c.Target].Origin()
	aim := func(b int, from, tip geom.Vec) {
		delta := geom.WrapDeg(target.Sub(from).Angle() - tip.Sub(from).Angle())
		p.Applied[b].Rotation += delta * mix * p.parentSign(b)
	}
	if len(c.Bones) == 1 {
		b := c.Bones[0]
		w := p.World[b]
		origin := w.Origin()
		aim(b, origin, w.Apply(geom.Vec{X: 1}))
		boneLen := p.Sk.Bones[b].Length * math.Hypot(w.A, w.B)
		dist := target.Dist(origin)
		if boneLen > 1e-4 && ((st.Compress && dist < boneLen) || (st.Stretch && dist > boneLen)) {
			s := (dist/boneLen-1)*mix + 1
			p.Applied[b].ScaleX *= s
			if c.Uniform {
				p.Applied[b].ScaleY *= s
			}
		}
		p.updateBranch(b)
		return
	}
	par, ch := c.Bones[0], c.Bones[1]
	P := p.World[par].Origin()
	C := p.World[ch].Origin()
	tip := p.World[ch].Apply(geom.Vec{X: p.Sk.Bones[ch].Length})
	a := C.Dist(P)
	bLen := tip.Dist(C)
	if a < 1e-4 || bLen < 1e-4 {
		to := C
		if C == P {
			to = p.World[par].Apply(geom.Vec{X: 1})
		}
		aim(par, P, to)
		p.updateBranch(par)
		return
	}
	d := target.Dist(P)
	if st.Stretch && d > a+bLen {
		// Out of reach: straighten the chain toward the target, then stretch the parent.
		aim(par, P, C)
		p.updateBranch(par)
		p.finishTwoBone(ch, target, mix)
		s := (d/(a+bLen)-1)*mix + 1
		p.Applied[par].ScaleX *= s
		if c.Uniform {
			p.Applied[par].ScaleY *= s
		}
		p.updateBranch(par)
		return
	}
	soft := st.Softness
	if soft > 0 && d > a+bLen-soft {
		d = a + bLen - soft*math.Exp(-(d-(a+bLen-soft))/soft)
	}
	d = math.Min(math.Max(d, math.Abs(a-bLen)+1e-6), a+bLen-1e-6)
	cosA := math.Min(1, math.Max(-1, (a*a+d*d-bLen*bLen)/(2*a*d)))
	A := math.Acos(cosA) / geom.Deg
	// A mirrored chain bends the other way on screen.
	bend := 1.0
	if !st.BendPositive {
		bend = -1
	}
	if p.World[par].Det() < 0 {
		bend = -bend
	}
	desired := target.Sub(P).Angle() - bend*A
	delta := geom.WrapDeg(desired - C.Sub(P).Angle())
	p.Applied[par].Rotation += delta * mix * p.parentSign(par)
	p.updateBranch(par)
	p.finishTwoBone(ch, target, mix)
}

func (p *Pose) finishTwoBone(ch int, target geom.Vec, mix float64) {
	C := p.World[ch].Origin()
	tip := p.World[ch].Apply(geom.Vec{X: math.Max(p.Sk.Bones[ch].Length, 1e-3)})
	delta := geom.WrapDeg(target.Sub(C).Angle() - tip.Sub(C).Angle())
	p.Applied[ch].Rotation += delta * mix * p.parentSign(ch)
	p.updateBranch(ch)
}

// AttachmentWorld is the world transform of a region attachment.
func (p *Pose) AttachmentWorld(slot int, a *model.Attachment) geom.Affine {
	off := geom.Transform{X: a.X, Y: a.Y, Rotation: a.Rotation, ScaleX: a.ScaleX, ScaleY: a.ScaleY}
	return geom.Mul(p.World[p.Sk.Slots[slot].Bone], off.ToAffine())
}

// DeformOf returns the deform offsets of an attachment in a slot, or nil.
func (p *Pose) DeformOf(slot int, name string) []float64 { return p.Deform[deformKey{slot, name}] }

// SetDeform sets the deform offsets of an attachment in a slot.
func (p *Pose) SetDeform(slot int, name string, d []float64) { p.Deform[deformKey{slot, name}] = d }

// WorldVertices returns the world positions of a mesh's vertices, or a region's corners
// (top-left, top-right, bottom-right, bottom-left in image order).
func (p *Pose) WorldVertices(slot int, a *model.Attachment) []geom.Vec {
	if a.Type == model.Region {
		m := p.AttachmentWorld(slot, a)
		hw, hh := a.Width*0.5, a.Height*0.5
		return []geom.Vec{m.Apply(geom.Vec{X: -hw, Y: hh}), m.Apply(geom.Vec{X: hw, Y: hh}), m.Apply(geom.Vec{X: hw, Y: -hh}), m.Apply(geom.Vec{X: -hw, Y: -hh})}
	}
	deform := p.DeformOf(slot, a.Name)
	out := make([]geom.Vec, 0, len(a.UVs)/2)
	if a.Weights != nil {
		k := 0
		for _, v := range a.Weights {
			var x, y float64
			for _, w := range v {
				bx, by := w.X, w.Y
				if deform != nil {
					bx += deform[k]
					by += deform[k+1]
				}
				k += 2
				m := p.World[w.Bone]
				x += (m.A*bx + m.C*by + m.TX) * w.W
				y += (m.B*bx + m.D*by + m.TY) * w.W
			}
			out = append(out, geom.Vec{X: x, Y: y})
		}
		return out
	}
	m := p.World[p.Sk.Slots[slot].Bone]
	for i := 0; i+1 < len(a.Vertices); i += 2 {
		vx, vy := a.Vertices[i], a.Vertices[i+1]
		if deform != nil {
			vx += deform[i]
			vy += deform[i+1]
		}
		out = append(out, m.Apply(geom.Vec{X: vx, Y: vy}))
	}
	return out
}

// Drawable is a visible attachment in draw order.
type Drawable struct {
	Slot       int
	Attachment *model.Attachment
	Image      string
	Positions  []geom.Vec // world, Y up
	UVs        []geom.Vec // 0..1, v down
	Triangles  []int
	Color      [4]float64
	Blend      string
}

var regionUVs = []geom.Vec{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 1, Y: 1}, {X: 0, Y: 1}}
var regionTris = []int{0, 1, 2, 2, 3, 0}

// Drawables returns the visible attachments in draw order.
func (p *Pose) Drawables() []Drawable {
	var out []Drawable
	for _, i := range p.DrawOrder {
		name := p.Attachment[i]
		if name == "" {
			continue
		}
		if a := p.Sk.Slots[i].Find(name); a != nil {
			out = append(out, p.DrawableOf(i, a))
		}
	}
	return out
}

// DrawableOf returns how attachment a would be drawn in slot i in this pose, shown or not.
func (p *Pose) DrawableOf(i int, a *model.Attachment) Drawable {
	col := p.Color[i]
	for k := range 4 {
		col[k] *= a.Color[k]
	}
	d := Drawable{Slot: i, Attachment: a, Image: a.Image(), Positions: p.WorldVertices(i, a), Color: col, Blend: p.Sk.Slots[i].Blend}
	if a.Type == model.Region {
		d.UVs, d.Triangles = regionUVs, regionTris
	} else {
		d.UVs = make([]geom.Vec, len(a.UVs)/2)
		for k := range d.UVs {
			d.UVs[k] = geom.Vec{X: a.UVs[2*k], Y: a.UVs[2*k+1]}
		}
		d.Triangles = a.Triangles
	}
	return d
}

// Turn is how far bone b is turned on the screen from the line of bone of, degrees
// counter-clockwise, -180..180; in a mirrored figure it is the turn the figure has unmirrored.
func (p *Pose) Turn(b, of int) float64 {
	t := geom.WrapDeg(p.World[b].Rotation() - p.World[of].Rotation())
	if p.World[of].Det() < 0 {
		t = -t
	}
	return t
}

// At returns the pose of anim at time t (the setup pose for a nil anim), world computed.
func At(sk *model.Skeleton, anim *model.Animation, t float64) *Pose {
	p := &Pose{Sk: sk}
	p.Reset()
	if anim != nil {
		p.Apply(anim, t, 1)
	}
	p.UpdateWorld()
	return p
}

// Same says whether two poses of one skeleton look the same: bones lie within tol of each other
// and the slots show the same pictures, colours, shapes and order.
func (p *Pose) Same(o *Pose, tol float64) bool {
	for i, b := range p.Sk.Bones {
		r := math.Max(b.Length, 100)
		for _, v := range []geom.Vec{{}, {X: r}, {Y: r}} {
			if p.World[i].Apply(v).Dist(o.World[i].Apply(v)) > tol {
				return false
			}
		}
	}
	for s := range p.Sk.Slots {
		if p.Attachment[s] != o.Attachment[s] || p.DrawOrder[s] != o.DrawOrder[s] {
			return false
		}
		for k := range p.Color[s] {
			if math.Abs(p.Color[s][k]-o.Color[s][k]) > 0.002 {
				return false
			}
		}
		a, b := p.DeformOf(s, p.Attachment[s]), o.DeformOf(s, o.Attachment[s])
		for k := range max(len(a), len(b)) {
			if math.Abs(at(a, k)-at(b, k)) > tol {
				return false
			}
		}
	}
	return true
}

// at reads a list as if it went on with zeros.
func at(v []float64, i int) float64 {
	if i < len(v) {
		return v[i]
	}
	return 0
}

// Bounds returns the axis-aligned box of the visible attachments (x, y, width, height).
func (p *Pose) Bounds() (minX, minY, maxX, maxY float64, ok bool) {
	minX, minY = math.Inf(1), math.Inf(1)
	maxX, maxY = math.Inf(-1), math.Inf(-1)
	for _, d := range p.Drawables() {
		for _, v := range d.Positions {
			minX, minY = math.Min(minX, v.X), math.Min(minY, v.Y)
			maxX, maxY = math.Max(maxX, v.X), math.Max(maxY, v.Y)
		}
	}
	return minX, minY, maxX, maxY, !math.IsInf(minX, 1)
}
