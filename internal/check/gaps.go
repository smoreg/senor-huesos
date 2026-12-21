// SPDX-License-Identifier: MIT OR Apache-2.0

package check

import (
	"cmp"
	"fmt"
	"image"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// The gap check follows seams: where two parts are drawn to meet. In the setup pose a seam is
// where two pictures touch or overlap and the same bone moves both there, or where they meet at
// the joint between a bone of one and its child bone of the other, no farther from where the
// child part begins than it is thick. Two bones also meet where one ends and the other starts,
// though neither is the other's parent: a shin and the foot IK moves. Each seam point is carried
// into a frame by each part's own deformation, and the line between the two carried points must
// stay drawn on: where nothing covers it the seam has opened and the background shows through. Any
// part drawn there closes it (a patch under the joint, a plate over it, a part behind). Parts
// that merely overlap (an arm in front of the body, away from the shoulder) do not form a seam,
// and neither do the gaps inside one picture (between fingers). Where two parts touch only away
// from their joint, that is their seam once the bone is moved off it: no turn explains it then.
//
// Most seams open a little whenever anything moves: two plates fan out, an arm lifts off the body
// and leaves the armpit bare. That is the outline of another pose, as in any drawing, and only
// counted. A gap is one of four things:
//   - a joint opens: less than half is left of where the parts of its two bones touch, or the
//     background gets more than halfway to it;
//   - a bone is moved off its joint, and a good part of a seam opens with it;
//   - cloth that one bone moves on both sides of the seam tears over as much;
//   - a hole: background shut in by the figure, right between the two parts.
//
// What opens at a joint is told by its bone, once a clip, however many parts meet there. A bone
// moved off its joint where no gap opens, or only the outline is notched, is told too, but only as
// info (see off). That goes for the bones of one picture as well: it has no seam, but it is drawn
// out into a thread.

// bitmap is a binary image over a box of the check raster (canvas px times the scale).
type bitmap struct {
	x0, y0, w, h int
	in           []bool
}

func (b *bitmap) at(x, y int) bool {
	x -= b.x0
	y -= b.y0
	if x < 0 || y < 0 || x >= b.w || y >= b.h {
		return false
	}
	return b.in[y*b.w+x]
}

func (b *bitmap) atf(p geom.Vec) bool { return b.at(int(math.Floor(p.X)), int(math.Floor(p.Y))) }

// box holds what is drawn on it, empty for nothing.
func (b *bitmap) box() image.Rectangle {
	x0, y0, x1, y1 := b.w, b.h, 0, 0
	for i, in := range b.in {
		if in {
			x, y := i%b.w, i/b.w
			x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x+1), max(y1, y+1)
		}
	}
	if x0 >= x1 {
		return image.Rectangle{}
	}
	return image.Rect(x0, y0, x1, y1).Add(image.Pt(b.x0, b.y0))
}

// layer is a slot's picture as drawn in one pose.
type layer struct {
	slot  int
	att   *model.Attachment
	rx    []geom.Vec // vertices on the check raster
	uv    []geom.Vec
	tris  []int
	tex   *raster.Texture
	m     *bitmap
	tri   []int32         // per pixel of m: the triangle (first corner in tris) holding its centre, or -1; setup pictures only
	box   image.Rectangle // what shows, raster px; setup pictures only
	bones map[int]bool    // the slot's bone and the bones weighting the picture
}

// onRoot says whether the root alone moves the picture.
func (l *layer) onRoot() bool { return len(l.bones) == 1 && l.bones[root] }

type key struct {
	slot int
	att  *model.Attachment
}

type gaps struct {
	p       *project.Project
	scale   float64
	hidden  map[int]bool
	setup   *pose.Pose
	fig     *figure            // looked at before the first chain
	base    map[key]*layer     // pictures as drawn in the setup pose
	chains  map[string]*chain  // by the pictures drawn
	met     map[[2]*layer]bool // whether two of base touch
	seams   map[seamKey]*seam  // nil: no seam between the two
	drawing map[drawingKey]fit // how joints fit in the setup pose
}

func newGaps(p *project.Project, scale float64, hidden map[int]bool) *gaps {
	return &gaps{p: p, scale: scale, hidden: hidden, setup: pose.New(p.Sk),
		base: map[key]*layer{}, chains: map[string]*chain{}, met: map[[2]*layer]bool{}, seams: map[seamKey]*seam{}, drawing: map[drawingKey]fit{}}
}

// chain is how the pictures drawn in a pose hang together: by bone, the one above that holds it,
// or -1. That is the nearest one with a picture its own meets in the drawing: a collar bone between
// the body and an arm has none, a neck under a head may have a necklace only. But no bone is passed
// over by a part that starts farther from its start than it is large: a hand at the end of a bare
// arm floats. Nor does the root hold a foot that a shin ends at.
type chain struct {
	above []int
	under [][]*layer // by bone: the pictures of the root that it only stands on, see stands
	holds []*layer   // the pictures of the root that something hangs on; a low one only if it touches
}

func (g *gaps) chainOf(sc *scene) (*chain, error) {
	if c := g.chains[sc.pictures]; c != nil {
		return c, nil
	}
	if err := g.look(); err != nil {
		return nil, err
	}
	sk := g.p.Sk
	of := make([][]*layer, len(sk.Bones)) // the pictures a bone moves
	for _, l := range sc.ls {
		b, err := g.baseLayer(l.slot, l.att)
		if err != nil {
			return nil, err
		}
		for _, bone := range carriers(sk, l.slot, l.att) {
			of[bone] = append(of[bone], b)
		}
	}
	c := &chain{above: make([]int, len(sk.Bones)), under: make([][]*layer, len(sk.Bones))}
	for i, b := range sk.Bones {
		c.under[i] = g.stands(i, of)
		size := 0.0 // of the largest
		for _, l := range of[i] {
			size = max(size, float64(max(l.box.Dx(), l.box.Dy())))
		}
		holds := func(up int) bool {
			return g.meet(of[i], of[up]) && (up != root || !g.onAnother(i, of))
		}
		up := b.Parent
		for up >= 0 && !holds(up) {
			if g.scale*g.setup.World[up].Origin().Dist(g.setup.World[i].Origin()) > size {
				up = -1
				break
			}
			up = sk.Bones[up].Parent
		}
		c.above[i] = up
		for _, l := range of[root] {
			if up == root && !slices.Contains(c.under[i], l) {
				c.holds = append(c.holds, l)
			}
		}
	}
	for _, o := range g.chains {
		if slices.Equal(o.above, c.above) && slices.EqualFunc(o.under, c.under, slices.Equal) {
			c = o // the seams are known by it
			break
		}
	}
	g.chains[sc.pictures] = c
	return c, nil
}

// meet says whether one of these pictures touches one of those in the setup pose.
func (g *gaps) meet(these, those []*layer) bool {
	for _, a := range these {
		for _, b := range those {
			k := [2]*layer{a, b}
			m, ok := g.met[k]
			if !ok {
				m = len(contacts(a.m, b.m, 1)) > 0
				g.met[k] = m
			}
			if m {
				return true
			}
		}
	}
	return false
}

// root is the bone that comes first and carries all the others.
const root = 0

// figure is the setup pose as a whole, raster px.
type figure struct {
	ground float64 // the line that was given, else where the root is, or the lowest if that is a hip
	lowest float64 // the line that was given, else the lowest above the root or not on it
	height float64 // of all that is drawn above that
	size   float64 // its longer side, without what it only stands on
}

const (
	hipShare   = 0.1  // how much of the height is below a root on the ground at most
	reachShare = 0.1  // how far above the lowest what a figure stands on ends at most, by the height
	flatShare  = 0.3  // how far that rises at most, by its width: a round shadow seen from well above
	deepShare  = 0.45 // how far down in grass a leg ends at least, by the height of the grass
	sunkShare  = 0.25 // how much of a shadow is below the ground at least, by its own height
	standShare = 0.12 // how far above the ground what stands on a shadow ends at most, by the same
	soleShare  = 0.02 // the same by the height of the figure, where that is more
	hangShare  = 0.2  // how far below the top of its picture a foot starts at most, by the height of that
)

// look finds the figure in the setup pose, once.
func (g *gaps) look() error {
	if g.fig != nil {
		return nil
	}
	ls, err := g.layers(g.setup)
	if err != nil {
		return err
	}
	f := &figure{ground: g.startOf(root).Y}
	var all, own image.Rectangle
	for _, l := range ls {
		l.box = l.m.box()
		all = all.Union(l.box)
		if !l.onRoot() {
			f.lowest = math.Max(f.lowest, float64(l.box.Max.Y))
		}
	}
	f.lowest = math.Max(f.lowest, math.Min(f.ground, float64(all.Max.Y)))
	if y := g.p.Meta.Ground; y != nil {
		f.ground = *y * g.scale
		f.lowest = f.ground
	}
	f.height = f.lowest - float64(all.Min.Y)
	if f.lowest-f.ground > hipShare*f.height {
		f.ground = f.lowest
	}
	g.fig = f
	up, err := g.chainOf(newScene(g.setup, ls))
	if err != nil {
		return err
	}
	for _, l := range ls {
		if !f.low(l) || slices.Contains(up.holds, g.base[key{l.slot, l.att}]) {
			own = own.Union(l.box)
		}
	}
	f.size = float64(max(own.Dx(), own.Dy()))
	return nil
}

// low says whether the figure may stand on a picture of the setup pose: the root alone moves it, it
// is flat, and it goes down to the ground.
func (f *figure) low(l *layer) bool {
	rise := math.Min(f.lowest-float64(l.box.Min.Y), float64(l.box.Dy()))
	return l.onRoot() && f.lowest-float64(l.box.Max.Y) <= reachShare*f.height && rise <= flatShare*float64(l.box.Dx())
}

// onto says whether a figure goes down to the ground at such a picture by one of its own, for a bone
// that starts at a row. What hangs from its bone, like the far one of two feet, may end higher.
func (f *figure) onto(l, o *layer, bone int, start float64) bool {
	top, bottom, end := float64(l.box.Min.Y), float64(l.box.Max.Y), float64(o.box.Max.Y)
	high := bottom - top
	near := math.Max(standShare*high, soleShare*f.height)
	sunk := bottom-f.ground >= sunkShare*high // like a shadow, or the ground itself
	hangs := o.bones[bone] && start-float64(o.box.Min.Y) <= hangShare*float64(o.box.Dy())
	if top-start <= offShare*f.height { // it starts in the picture
		return sunk && end <= bottom && (hangs || f.ground-end <= near)
	}
	if bottom < f.ground-near { // a shadow with the root somewhere below, or a cart, and a wheel ends below that
		return end <= bottom+near && (hangs || end >= top+high/2-near)
	}
	return sunk || hangs || end >= top+deepShare*high // a leg ends deep in the grass, and a chest at the top of a coiled tail
}

// stands finds the pictures of the root that a bone only stands on, so that the root does not hold it
// by them: low ones where its figure, which is all that hangs from the same bone of the root's, goes
// down to the ground, and those it does not touch. A lid ends at the top of its box, and a wheel
// below its cart.
func (g *gaps) stands(bone int, of [][]*layer) []*layer {
	first := func(b int) int {
		for up := g.p.Sk.Bones[b].Parent; up > root; up = g.p.Sk.Bones[b].Parent {
			b = up
		}
		return b
	}
	var all, under []*layer // of the figure, and what it stands on
	for b, ls := range of {
		if first(b) == first(bone) {
			all = append(all, ls...)
		}
	}
	start := g.startOf(bone).Y
	for _, l := range of[root] {
		if !g.fig.low(l) {
			continue
		}
		if it := []*layer{l}; !g.meet(of[bone], it) || slices.ContainsFunc(all, func(o *layer) bool {
			return g.fig.onto(l, o, bone, start) && g.meet([]*layer{o}, it)
		}) {
			under = append(under, l)
		}
	}
	return under
}

// moves says whether a bone moves a picture and, if it is the root, another one does not only stand
// on that.
func (g *gaps) moves(bone int, l *layer, other int, up *chain) bool {
	return l.bones[bone] && (bone != root || !slices.Contains(up.under[other], g.base[key{l.slot, l.att}]))
}

// startOf is where a bone starts in the setup pose, raster px.
func (g *gaps) startOf(bone int) geom.Vec {
	return g.p.Canvas().ToCanvas(g.setup.World[bone].Origin()).Scale(g.scale)
}

// onAnother says whether a bone with a picture that these touch ends where their bone starts, as a
// shin does at a foot that hangs on the root for IK.
func (g *gaps) onAnother(bone int, of [][]*layer) bool {
	for x := range of {
		if x != root && g.ends(x, bone) && g.meet(of[bone], of[x]) {
			return true
		}
	}
	return false
}

// carriers are the bones that move a picture: its slot's, or those that weight it.
func carriers(sk *model.Skeleton, slot int, a *model.Attachment) []int {
	if a.Weights == nil {
		return []int{sk.Slots[slot].Bone}
	}
	var out []int
	for _, ws := range a.Weights {
		for _, w := range ws {
			if w.W > 0 && !slices.Contains(out, w.Bone) {
				out = append(out, w.Bone)
			}
		}
	}
	return out
}

// layers draws the visible slots of a pose as coverage masks, bottom first.
func (g *gaps) layers(ps *pose.Pose) ([]*layer, error) {
	if where, what := runaway(g.p, ps, g.scale); what != "" {
		return nil, fmt.Errorf("%s: %s", where, what)
	}
	var out []*layer
	for _, d := range ps.Drawables() {
		if g.hidden[d.Slot] || d.Color[3] < 0.5 {
			continue
		}
		if _, err := g.p.Texture(d.Image); err != nil {
			continue // Run reports it
		}
		l, err := g.layer(d, false)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

func (g *gaps) layer(d pose.Drawable, withTris bool) (*layer, error) {
	sk := g.p.Sk
	tex, err := g.p.Texture(d.Image)
	if err != nil {
		return nil, fmt.Errorf("slot %s: %w", sk.Slots[d.Slot].Name, err)
	}
	cv := g.p.Canvas()
	l := &layer{slot: d.Slot, att: d.Attachment, tris: d.Triangles, rx: make([]geom.Vec, len(d.Positions)),
		uv: d.UVs, tex: tex, bones: map[int]bool{}}
	for i, w := range d.Positions {
		l.rx[i] = cv.ToCanvas(w).Scale(g.scale)
	}
	for _, b := range movers(sk, d.Slot, d.Attachment) {
		l.bones[b] = true
	}
	l.m, l.tri = rasterMask(l.rx, d.UVs, l.tris, tex, withTris)
	return l, nil
}

// movers are the bone of a slot and those that weight its picture.
func movers(sk *model.Skeleton, slot int, a *model.Attachment) []int {
	out := []int{sk.Slots[slot].Bone}
	for _, ws := range a.Weights {
		for _, w := range ws {
			if !slices.Contains(out, w.Bone) {
				out = append(out, w.Bone)
			}
		}
	}
	return out
}

// union is everything drawn in a pose.
func union(ls []*layer) *bitmap {
	if len(ls) == 0 {
		return &bitmap{}
	}
	x0, y0, x1, y1 := ls[0].m.x0, ls[0].m.y0, ls[0].m.x0+ls[0].m.w, ls[0].m.y0+ls[0].m.h
	for _, l := range ls[1:] {
		x0, y0 = min(x0, l.m.x0), min(y0, l.m.y0)
		x1, y1 = max(x1, l.m.x0+l.m.w), max(y1, l.m.y0+l.m.h)
	}
	u := &bitmap{x0: x0, y0: y0, w: x1 - x0, h: y1 - y0}
	u.in = make([]bool, u.w*u.h)
	for _, l := range ls {
		for y := range l.m.h {
			off := (y+l.m.y0-u.y0)*u.w + l.m.x0 - u.x0
			for x, in := range l.m.in[y*l.m.w : (y+1)*l.m.w] {
				if in {
					u.in[off+x] = true
				}
			}
		}
	}
	return u
}

// opaque tells whether the texel under raster point q of triangle t of a layer is opaque.
func (l *layer) opaque(t int, q geom.Vec) (bool, bool) {
	i, j, k := l.tris[t], l.tris[t+1], l.tris[t+2]
	l1, l2, l3, ok := bary(q, l.rx[i], l.rx[j], l.rx[k])
	if !ok || l1 < -1e-9 || l2 < -1e-9 || l3 < -1e-9 {
		return false, false
	}
	u := l.uv[i].X*l1 + l.uv[j].X*l2 + l.uv[k].X*l3
	v := l.uv[i].Y*l1 + l.uv[j].Y*l2 + l.uv[k].Y*l3
	tx := min(max(int(math.Floor(u*float64(l.tex.W))), 0), l.tex.W-1)
	ty := min(max(int(math.Floor(v*float64(l.tex.H))), 0), l.tex.H-1)
	return l.tex.AlphaAt(tx, ty) > 0.5, true
}

// baseLayer is a slot's picture as drawn in the setup pose.
func (g *gaps) baseLayer(slot int, a *model.Attachment) (*layer, error) {
	k := key{slot, a}
	if l := g.base[k]; l != nil {
		return l, nil
	}
	l, err := g.layer(g.setup.DrawableOf(slot, a), true)
	if err != nil {
		return nil, err
	}
	l.box = l.m.box()
	g.base[k] = l
	return l, nil
}

// sampleShift moves sample points off the centres of raster pixels by a hair: at scales like 0.5
// a centre falls exactly on a texel edge, and both the figure and a reference must then read the
// same texel.
const sampleShift = 1e-3

// rasterMask marks the raster pixels whose centre falls on an opaque texel (alpha above half),
// and with withTris which triangle holds each pixel centre.
func rasterMask(rx, uv []geom.Vec, tris []int, tex *raster.Texture, withTris bool) (*bitmap, []int32) {
	if len(rx) == 0 {
		return &bitmap{}, nil
	}
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range rx {
		minX, minY = math.Min(minX, p.X), math.Min(minY, p.Y)
		maxX, maxY = math.Max(maxX, p.X), math.Max(maxY, p.Y)
	}
	b := &bitmap{x0: int(math.Floor(minX)), y0: int(math.Floor(minY))}
	b.w, b.h = int(math.Ceil(maxX))-b.x0+1, int(math.Ceil(maxY))-b.y0+1
	b.in = make([]bool, b.w*b.h)
	var tri []int32
	if withTris {
		tri = make([]int32, b.w*b.h)
		for i := range tri {
			tri[i] = -1
		}
	}
	for t := 0; t+2 < len(tris); t += 3 {
		i, j, k := tris[t], tris[t+1], tris[t+2]
		a, bb, c := rx[i], rx[j], rx[k]
		x0 := int(math.Floor(math.Min(a.X, math.Min(bb.X, c.X))))
		x1 := int(math.Ceil(math.Max(a.X, math.Max(bb.X, c.X))))
		y0 := int(math.Floor(math.Min(a.Y, math.Min(bb.Y, c.Y))))
		y1 := int(math.Ceil(math.Max(a.Y, math.Max(bb.Y, c.Y))))
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				q := geom.Vec{X: float64(x) + 0.5 + sampleShift, Y: float64(y) + 0.5 + sampleShift}
				l1, l2, l3, ok := bary(q, a, bb, c)
				bx, by := x-b.x0, y-b.y0
				if !ok || l1 < -1e-9 || l2 < -1e-9 || l3 < -1e-9 || bx < 0 || by < 0 || bx >= b.w || by >= b.h {
					continue
				}
				if tri != nil {
					tri[by*b.w+bx] = int32(t)
				}
				u := uv[i].X*l1 + uv[j].X*l2 + uv[k].X*l3
				v := uv[i].Y*l1 + uv[j].Y*l2 + uv[k].Y*l3
				tx := min(max(int(math.Floor(u*float64(tex.W))), 0), tex.W-1)
				ty := min(max(int(math.Floor(v*float64(tex.H))), 0), tex.H-1)
				if tex.AlphaAt(tx, ty) > 0.5 {
					b.in[by*b.w+bx] = true
				}
			}
		}
	}
	return b, tri
}

func bary(q, a, b, c geom.Vec) (l1, l2, l3 float64, ok bool) {
	d := (b.Y-c.Y)*(a.X-c.X) + (c.X-b.X)*(a.Y-c.Y)
	if math.Abs(d) < 1e-12 {
		return 0, 0, 0, false
	}
	l1 = ((b.Y-c.Y)*(q.X-c.X) + (c.X-b.X)*(q.Y-c.Y)) / d
	l2 = ((c.Y-a.Y)*(q.X-c.X) + (a.X-c.X)*(q.Y-c.Y)) / d
	return l1, l2, 1 - l1 - l2, true
}

func segDist(p, a, b geom.Vec) float64 {
	d := b.Sub(a)
	l2 := d.Dot(d)
	if l2 == 0 {
		return p.Dist(a)
	}
	t := math.Max(0, math.Min(1, p.Sub(a).Dot(d)/l2))
	return p.Dist(a.Add(d.Scale(t)))
}

// place is a point on a picture: a triangle and barycentric coordinates there.
type place struct {
	t int // index of the triangle's first corner in tris
	l [3]float64
}

// locate finds a point on a layer: the triangle holding it, else the nearest one, extended.
func locate(l *layer, q geom.Vec) place {
	best, bd := place{t: -1}, math.Inf(1)
	for t := 0; t+2 < len(l.tris); t += 3 {
		a, b, c := l.rx[l.tris[t]], l.rx[l.tris[t+1]], l.rx[l.tris[t+2]]
		l1, l2, l3, ok := bary(q, a, b, c)
		if !ok {
			continue
		}
		d := 0.0
		if l1 < 0 || l2 < 0 || l3 < 0 {
			d = math.Min(segDist(q, a, b), math.Min(segDist(q, b, c), segDist(q, c, a)))
		}
		if d < bd {
			best, bd = place{t, [3]float64{l1, l2, l3}}, d
			if d == 0 {
				break
			}
		}
	}
	return best
}

// locatePx finds the centre of raster pixel (x, y) on a setup picture: through its triangle
// buffer, else by search.
func locatePx(l *layer, x, y int) place {
	q := geom.Vec{X: float64(x) + 0.5 + sampleShift, Y: float64(y) + 0.5 + sampleShift}
	bx, by := x-l.m.x0, y-l.m.y0
	if l.tri != nil && bx >= 0 && by >= 0 && bx < l.m.w && by < l.m.h {
		if t := int(l.tri[by*l.m.w+bx]); t >= 0 {
			i, j, k := l.tris[t], l.tris[t+1], l.tris[t+2]
			if l1, l2, l3, ok := bary(q, l.rx[i], l.rx[j], l.rx[k]); ok {
				return place{t, [3]float64{l1, l2, l3}}
			}
		}
	}
	return locate(l, q)
}

func (pl place) on(l *layer) geom.Vec {
	a, b, c := l.rx[l.tris[pl.t]], l.rx[l.tris[pl.t+1]], l.rx[l.tris[pl.t+2]]
	return a.Scale(pl.l[0]).Add(b.Scale(pl.l[1])).Add(c.Scale(pl.l[2]))
}

// mainShare is the share of a bone in moving a point for it to count as one of the point's bones.
const mainShare = 0.25

// shares tells how much each bone moves a point of a picture.
func shares(sk *model.Skeleton, l *layer, pl place) map[int]float64 {
	a := l.att
	if a.Type != model.Mesh || a.Weights == nil {
		return map[int]float64{sk.Slots[l.slot].Bone: 1}
	}
	out := map[int]float64{}
	for k := range 3 {
		for _, w := range a.Weights[l.tris[pl.t+k]] {
			out[w.Bone] += w.W * pl.l[k]
		}
	}
	return out
}

// mainBones are the bones that move a point of a picture by at least mainShare.
func mainBones(sk *model.Skeleton, l *layer, pl place) []int {
	var out []int
	for b, w := range shares(sk, l, pl) {
		if w >= mainShare {
			out = append(out, b)
		}
	}
	slices.Sort(out)
	return out
}

// seam is where two parts meet in the setup pose. That of a part with itself has no points, only
// the joints between the bones that move it.
type seam struct {
	a, b   key // a's slot comes first in the slot list
	pa, pb []place
	cloth  []bool         // by point: one bone moves both parts there
	away   []int          // by point: the bone that has to be moved off its joint for the point to count, for it lies away from that; -1 for the others
	joints map[int]*joint // the joints the points other than cloth belong to, by the bone that starts there
}

func (g *gaps) name(s *seam) string { return g.slots([2]int{s.a.slot, s.b.slot}) }

func (g *gaps) slots(two [2]int) string {
	if two[0] == two[1] {
		return g.p.Sk.Slots[two[0]].Name
	}
	return g.p.Sk.Slots[two[0]].Name + " / " + g.p.Sk.Slots[two[1]].Name
}

// seamKey is two pictures, and how the bones they are drawn with hang together.
type seamKey struct {
	a, b key
	up   *chain
}

// seamOf returns the seam between two pictures, or nil.
func (g *gaps) seamOf(A, B *layer, up *chain) (*seam, error) {
	ka, kb := key{A.slot, A.att}, key{B.slot, B.att}
	if kb.slot < ka.slot {
		ka, kb = kb, ka
	}
	k := seamKey{ka, kb, up}
	if s, ok := g.seams[k]; ok {
		return s, nil
	}
	a, err := g.baseLayer(ka.slot, ka.att)
	if err != nil {
		return nil, err
	}
	b, err := g.baseLayer(kb.slot, kb.att)
	if err != nil {
		return nil, err
	}
	s := g.findSeam(a, b, up)
	g.seams[k] = s
	return s, nil
}

// seamPoints is about how many points of a seam are followed.
const seamPoints = 2048

// joint is where one bone starts at another: the one above that holds it, or one that ends there.
type joint struct {
	at       geom.Vec // in the setup pose, raster px
	thick    float64  // from there to the edge of the part that turns, raster px
	rho      float64  // how far a seam at it reaches, raster px
	other    int      // the bone it starts at
	parental bool     // which is above it
	up       *chain   // what the parts hang together by
}

// touch is a pixel of one part with a pixel of another on it or next to it. Each end of a seam
// point lies on its own part.
type touch struct{ a, b pixel }

type pixel struct{ x, y int }

// contacts are the places where two parts touch, row by row, at most so many.
func contacts(a, b *bitmap, most int) []touch {
	var out []touch
	for y := max(a.y0, b.y0-1); y < min(a.y0+a.h, b.y0+b.h+1); y++ {
		for x := max(a.x0, b.x0-1); x < min(a.x0+a.w, b.x0+b.w+1); x++ {
			if !a.at(x, y) {
				continue
			}
			for _, d := range [9][2]int{{0, 0}, {1, 0}, {-1, 0}, {0, 1}, {0, -1}, {1, 1}, {1, -1}, {-1, 1}, {-1, -1}} {
				if b.at(x+d[0], y+d[1]) {
					out = append(out, touch{pixel{x, y}, pixel{x + d[0], y + d[1]}})
					break
				}
			}
			if len(out) >= most {
				return out
			}
		}
	}
	return out
}

func (g *gaps) findSeam(A, B *layer, up *chain) *seam {
	sk := g.p.Sk
	// Two rigid pictures on one bone never move apart.
	if A.att.Weights == nil && B.att.Weights == nil && sk.Slots[A.slot].Bone == sk.Slots[B.slot].Bone {
		return nil
	}
	shared := false
	joints := map[int]*joint{} // by child bone: at the one that holds it rather than one that ends there
	for _, x := range slices.Sorted(maps.Keys(A.bones)) {
		for _, y := range slices.Sorted(maps.Keys(B.bones)) {
			if !g.moves(x, A, y, up) || !g.moves(y, B, x, up) {
				continue
			}
			shared = shared || x == y
			c, parental := g.child(x, y, up)
			if c >= 0 && (joints[c] == nil || parental) {
				joints[c] = &joint{other: x + y - c, parental: parental, up: up}
			}
		}
	}
	if !shared && len(joints) == 0 {
		return nil
	}
	contact := contacts(A.m, B.m, math.MaxInt)
	if len(contact) == 0 {
		return nil
	}
	// The reach of each joint: past the first place along the child bone that is on the child
	// part (a joint may lie right on the part's edge, or deep in the other part) as far as the
	// part is thick there, measured across the bone.
	cv := g.p.Canvas()
	for y, j := range joints {
		w := g.setup.World[y]
		at := cv.ToCanvas(w.Origin()).Scale(g.scale)
		v := w.ApplyVector(geom.Vec{X: 1})
		dir := geom.Vec{X: v.X, Y: -v.Y}.Norm()
		across := geom.Vec{X: -dir.Y, Y: dir.X}
		in := func(q geom.Vec) bool {
			if A.bones[y] && !B.bones[y] {
				return A.m.atf(q)
			}
			if B.bones[y] && !A.bones[y] {
				return B.m.atf(q)
			}
			return A.m.atf(q) || B.m.atf(q)
		}
		along := sk.Bones[y].Length * g.scale
		look := at.Add(geom.Vec{X: sampleShift, Y: sampleShift}) // at whole px four raster pixels meet
		first := func() (float64, bool) {
			for r := 0.0; r <= along; r += 0.5 {
				if in(look.Add(dir.Scale(r))) {
					return r, true
				}
			}
			return 0, false
		}
		deep, on := first()
		if !on {
			in = func(q geom.Vec) bool { return A.m.atf(q) || B.m.atf(q) }
			deep, on = first()
		}
		width := func(from geom.Vec) float64 {
			widest := 0.0
			for _, d := range []geom.Vec{across, across.Scale(-1)} {
				r := 0.0
				for on && r < 400 && in(from.Add(d.Scale(r+0.5))) {
					r += 0.5
				}
				widest = math.Max(widest, r)
			}
			return widest
		}
		thick := width(look.Add(dir.Scale(deep)))
		if w := width(look.Add(dir.Scale(deep + 1))); w > 1.5*thick { // a round end has no width right at its edge
			deep, thick = deep+1, w
		}
		j.at, j.thick, j.rho = at, thick, math.Max(6*g.scale, deep+1.25*thick)
	}
	// At most about seamPoints points, spread over the contact.
	cell := max(1, int(math.Ceil(math.Sqrt(float64(len(contact))/seamPoints))))
	taken := map[pixel]int{}
	s := &seam{a: key{A.slot, A.att}, b: key{B.slot, B.att}, joints: map[int]*joint{}}
	type point struct {
		pa, pb place
		bone   int
	}
	var away []point
	const here, off = 1, 2 // what a cell has: a point of a seam, one away from the joint
	for _, c := range contact {
		k := pixel{floorDiv(c.a.x, cell), floorDiv(c.a.y, cell)}
		if taken[k]&here != 0 {
			continue
		}
		q := geom.Vec{X: float64(c.a.x) + 0.5 + sampleShift, Y: float64(c.a.y) + 0.5 + sampleShift}
		pa, pb := locatePx(A, c.a.x, c.a.y), locatePx(B, c.b.x, c.b.y)
		if pa.t < 0 || pb.t < 0 {
			continue
		}
		ma, mb := mainBones(sk, A, pa), mainBones(sk, B, pb)
		cloth, at, far := false, false, -1
		for _, x := range ma {
			for _, y := range mb {
				cloth = cloth || x == y
				child, _ := g.child(x, y, up)
				if child < 0 {
					continue
				}
				if j := joints[child]; q.Dist(j.at) <= j.rho {
					at, s.joints[child] = true, j
				} else {
					far = child
				}
			}
		}
		switch {
		case cloth || at:
			taken[k] |= here
			s.cloth, s.away = append(s.cloth, cloth), append(s.away, -1)
			s.pa, s.pb = append(s.pa, pa), append(s.pb, pb)
		case far >= 0 && taken[k]&off == 0:
			taken[k] |= off
			away = append(away, point{pa, pb, far})
		}
	}
	if A.slot == B.slot {
		if len(s.joints) == 0 {
			return nil
		}
		return &seam{a: s.a, b: s.b, joints: s.joints}
	}
	near := maps.Clone(s.joints)
	for _, p := range away {
		if near[p.bone] == nil { // the parts touch nowhere nearer
			s.joints[p.bone] = joints[p.bone]
			s.cloth, s.away = append(s.cloth, false), append(s.away, p.bone)
			s.pa, s.pb = append(s.pa, p.pa), append(s.pb, p.pb)
		}
	}
	if len(s.pa) == 0 {
		return nil
	}
	return s
}

// child is the bone of two whose start is the joint where they meet, or -1 when they do not
// meet: a bone meets the one above that holds it (parental), and so do two bones where one ends
// and the other starts in the setup pose.
func (g *gaps) child(x, y int, up *chain) (child int, parental bool) {
	switch {
	case x == y:
		return -1, false
	case up.above[y] == x:
		return y, true
	case up.above[x] == y:
		return x, true
	case g.ends(x, y):
		return y, false
	case g.ends(y, x):
		return x, false
	}
	return -1, false
}

// nearest is the joint of a seam that the background gets nearest to, in the thickness of the
// part that turns there: the bone that starts at it, or -1 for a seam without joints.
func (g *gaps) nearest(s *seam, bare map[[2]int]bool, ps *pose.Pose) int {
	bone, least := -1, math.Inf(1)
	for _, c := range slices.Sorted(maps.Keys(s.joints)) {
		starts, _ := g.places(c, s.joints[c], ps)
		near := math.Inf(1)
		for px := range bare {
			near = math.Min(near, starts.Dist(geom.Vec{X: float64(px[0]) + 0.5, Y: float64(px[1]) + 0.5}))
		}
		if r := near / math.Max(s.joints[c].thick, 1); bone < 0 || r < least {
			bone, least = c, r
		}
	}
	return bone
}

// places is where a joint is in a pose (raster px): where the bone that starts there does, and
// where the one above holds it, which is another place when the bone is moved, or one between them.
func (g *gaps) places(bone int, j *joint, ps *pose.Pose) (starts, held geom.Vec) {
	cv, at := g.p.Canvas(), ps.World[bone].Origin()
	starts = cv.ToCanvas(at).Scale(g.scale)
	if !j.parental {
		return starts, starts
	}
	for i := bone; i != j.other; i = g.p.Sk.Bones[i].Parent {
		b := g.p.Sk.Bones[i]
		at = at.Add(ps.World[b.Parent].Apply(geom.Vec{X: b.X, Y: b.Y}).Sub(ps.World[i].Origin()))
	}
	return starts, cv.ToCanvas(at).Scale(g.scale)
}

// moved is how far (canvas px) a pose has taken a bone off its joint, when that is what opens a
// seam so wide: by half of it at least. What a turn opens is 0.
func (g *gaps) moved(bone int, j *joint, width float64, ps *pose.Pose) float64 {
	starts, held := g.places(bone, j, ps)
	if d := starts.Dist(held) / g.scale; d > gapTolerance && d >= width/2 {
		return d
	}
	return 0
}

// fit is how the parts of a joint's two bones fit together within its reach of a place (raster px).
type fit struct {
	contact float64 // how far it is across the places where they touch, 0 when they do not
	own     float64 // how far their pictures go on all round the place, at most the reach
	cover   float64 // the same with every picture drawn there
}

func (g *gaps) fitAt(bone int, j *joint, ls []*layer, at geom.Vec) fit {
	w := newWindow(at, j.rho)
	for _, l := range ls {
		k := ofAny
		if l.bones[bone] {
			k |= ofChild
		}
		if g.moves(j.other, l, bone, j.up) { // one picture may be of both: cloth over the joint
			k |= ofOther
		}
		w.add(l.m, k)
	}
	return fit{contact: w.contact(), own: w.clear(ofChild | ofOther), cover: w.clear(ofAny)}
}

// window is what is drawn within rho of a place on the raster, by whose pictures it is.
type window struct {
	at     geom.Vec
	rho    float64
	x0, y0 int
	n      int // a side: a pixel more than rho each way
	on     []byte
}

const (
	ofChild byte = 1 << iota // the bone that starts at a joint
	ofOther                  // the one it starts at
	ofAny
)

func newWindow(at geom.Vec, rho float64) *window {
	half := geom.Ceil(rho) + 1
	w := &window{at: at, rho: rho, x0: geom.Floor(at.X) - half, y0: geom.Floor(at.Y) - half, n: 2*half + 1}
	w.on = make([]byte, w.n*w.n)
	return w
}

func (w *window) add(m *bitmap, kind byte) {
	x0, x1 := max(w.x0, m.x0), min(w.x0+w.n, m.x0+m.w)
	for y := max(w.y0, m.y0); y < min(w.y0+w.n, m.y0+m.h) && x0 < x1; y++ {
		to := w.on[(y-w.y0)*w.n+x0-w.x0:]
		for i, in := range m.in[(y-m.y0)*m.w+x0-m.x0 : (y-m.y0)*m.w+x1-m.x0] {
			if in {
				to[i] |= kind
			}
		}
	}
}

// rows calls f for every row within rho: how far it is below the place, and its first and last
// pixel there.
func (w *window) rows(f func(dy float64, first, last int)) {
	for y := 1; y < w.n-1; y++ {
		dy := float64(w.y0+y) + 0.5 - w.at.Y
		if math.Abs(dy) > w.rho {
			continue
		}
		dx := math.Sqrt(w.rho*w.rho - dy*dy)
		first, last := max(1, geom.Ceil(w.at.X-dx-0.5)-w.x0), min(w.n-2, geom.Floor(w.at.X+dx-0.5)-w.x0)
		f(dy, y*w.n+first, y*w.n+last)
	}
}

// contact is how far it is across the pixels where the parts of the two bones touch: the widest
// of 12 directions.
func (w *window) contact() float64 {
	touch := func(i int) bool {
		if w.on[i]&(ofChild|ofOther) == 0 {
			return false
		}
		var k byte
		for _, r := range [3]int{i - w.n, i, i + w.n} {
			k |= w.on[r-1] | w.on[r] | w.on[r+1]
		}
		return k&(ofChild|ofOther) == ofChild|ofOther
	}
	var ends []geom.Vec // the first and the last such pixel of every row: the rest lie between
	w.rows(func(dy float64, first, last int) {
		for first <= last && !touch(first) {
			first++
		}
		for first <= last && !touch(last) {
			last--
		}
		if first <= last {
			ends = append(ends, geom.Vec{X: float64(first % w.n), Y: dy}, geom.Vec{X: float64(last % w.n), Y: dy})
		}
	})
	widest := 0.0
	const ways = 12
	for i := range ways {
		a := math.Pi * float64(i) / ways
		dir := geom.Vec{X: math.Cos(a), Y: math.Sin(a)}
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, e := range ends {
			v := e.Dot(dir)
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
		widest = math.Max(widest, hi-lo+1)
	}
	return widest
}

// clear is how far it is from the place to the nearest pixel without any of these kinds, at
// most rho.
func (w *window) clear(kinds byte) float64 {
	least := w.rho
	w.rows(func(dy float64, first, last int) {
		if math.Abs(dy) >= least {
			return
		}
		at := first - first%w.n + geom.Floor(w.at.X) - w.x0
		for i := at; i >= first; i-- { // the first one on either side is the nearest
			if w.on[i]&kinds == 0 {
				least = math.Min(least, math.Hypot(float64(w.x0+i%w.n)+0.5-w.at.X, dy))
				break
			}
		}
		for i := at + 1; i <= last; i++ {
			if w.on[i]&kinds == 0 {
				least = math.Min(least, math.Hypot(float64(w.x0+i%w.n)+0.5-w.at.X, dy))
				break
			}
		}
	})
	return least
}

// state is how a joint stands in a pose against the drawing.
type state struct {
	apart bool // less than half is left of where the parts of its two bones touch
	cut   bool // the background gets more than halfway to it
}

func (g *gaps) stateOf(bone int, j *joint, sc *scene) (state, error) {
	k := jointKey{bone, *j}
	if v, ok := sc.joints[k]; ok {
		return v, nil
	}
	was, ok := g.drawing[drawingKey{k, sc.pictures}]
	if !ok {
		drawing := make([]*layer, len(sc.ls))
		for i, l := range sc.ls {
			var err error
			if drawing[i], err = g.baseLayer(l.slot, l.att); err != nil {
				return state{}, err
			}
		}
		was = g.fitAt(bone, j, drawing, j.at)
		g.drawing[drawingKey{k, sc.pictures}] = was
	}
	starts, held := g.places(bone, j, sc.ps)
	is := g.fitAt(bone, j, sc.ls, starts)
	if starts != held {
		is.contact = math.Max(is.contact, g.fitAt(bone, j, sc.ls, held).contact)
	}
	covered := math.Min(was.own, j.thick)
	v := state{
		apart: is.contact < was.contact/2,
		// Only where those parts cover it well in the drawing: near an edge the background is
		// near whatever the pose.
		cut: covered >= j.thick/3 && is.cover < covered/2,
	}
	sc.joints[k] = v
	return v, nil
}

// ends says whether bone x ends where bone y starts in the setup pose.
func (g *gaps) ends(x, y int) bool {
	length := g.p.Sk.Bones[x].Length
	if length <= 0 {
		return false
	}
	tip := g.setup.World[x].Apply(geom.Vec{X: length})
	return tip.Dist(g.setup.World[y].Origin()) <= math.Max(2, 0.05*length)
}

func floorDiv(a, b int) int {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

const (
	// gapTolerance is the opening (canvas px) a seam may show before it counts as open.
	gapTolerance = 2.0
	// gapShare is the share of a seam that has to be open for a gap where no turn explains it.
	gapShare = 0.1
	// bareTolerance is the area (canvas px²) of background in a hole or a tear before it counts.
	bareTolerance = 30.0
)

// scene is a figure drawn in one pose.
type scene struct {
	ps       *pose.Pose
	ls       []*layer // bottom first
	drawn    *bitmap  // all of them
	pictures string   // which they are
	joints   map[jointKey]state
}

// jointKey is a joint and the bone that starts there. Its measures depend on the parts.
type jointKey struct {
	bone int
	joint
}

// drawingKey is a joint in the setup pose, drawn with the pictures some frame shows.
type drawingKey struct {
	jointKey
	pictures string
}

func newScene(ps *pose.Pose, ls []*layer) *scene {
	var pictures []byte
	for _, l := range ls {
		pictures = fmt.Appendf(pictures, "%d %p,", l.slot, l.att)
	}
	return &scene{ps: ps, ls: ls, drawn: union(ls), pictures: string(pictures), joints: map[jointKey]state{}}
}

// opening is a seam open wider than the tolerance in one pose.
type opening struct {
	s     *seam
	kind  string   // the gap it is: "joint", "tear" or "hole"; "over" when a bone is moved off its joint and no gap opens; "" for a notch in the outline; "cut" until openings has seen them all
	width float64  // canvas px, at the widest
	notch bool     // of "over": the outline may be notched at that joint
	share float64  // of the seam's points that are open
	at    geom.Vec // canvas px: the widest place, or the middle of the hole
	bone  int      // the bone that starts at the joint it is open at, or -1
	by    float64  // how far that bone is moved off it, canvas px
	hole  float64  // of a hole: canvas px²
	spot  [2]int   // of a hole: its first pixel on the raster, which no other hole of the pose has
}

// tear measures the opening of a seam in one pose, nil when it holds: along the line between the
// two carried places of each seam point, how much has nothing drawn on it.
func (g *gaps) tear(s *seam, sc *scene) (*opening, error) {
	var A, B *layer
	for _, l := range sc.ls {
		if l.slot == s.a.slot {
			A = l
		}
		if l.slot == s.b.slot {
			B = l
		}
	}
	if A == nil || B == nil || A.att != s.a.att || B.att != s.b.att {
		return nil, nil
	}
	o := &opening{s: s, bone: -1}
	points, open, openCloth, cloth := 0, 0, 0, 0
	bare := map[[2]int]bool{} // raster pixels with nothing drawn, on the lines of the open points
	var line [][2]int
	still := map[int]bool{} // the bones that sit on their joints
	gone, farthest := -1, 0.0
	for _, bone := range slices.Sorted(maps.Keys(s.joints)) {
		starts, held := g.places(bone, s.joints[bone], sc.ps)
		d := starts.Dist(held)
		still[bone] = d <= gapTolerance*g.scale
		if !still[bone] && d > farthest {
			gone, farthest = bone, d
		}
	}
	for k := range s.pa {
		if still[s.away[k]] {
			continue
		}
		points++
		if s.cloth[k] {
			cloth++
		}
		p, q := s.pa[k].on(A), s.pb[k].on(B)
		d := p.Dist(q)
		if d < 1 {
			continue
		}
		line = line[:0]
		n := int(math.Ceil(d / 0.5))
		for i := 0; i <= n; i++ {
			r := p.Lerp(q, float64(i)/float64(n))
			if !sc.drawn.atf(r) {
				line = append(line, [2]int{int(math.Floor(r.X)), int(math.Floor(r.Y))})
			}
		}
		l := math.Min(d, float64(len(line))*d/float64(n)) / g.scale
		if l <= gapTolerance {
			continue
		}
		open++
		if s.cloth[k] {
			openCloth++
		}
		for _, px := range line {
			bare[px] = true
		}
		if l > o.width {
			mid := line[len(line)/2] // of what is bare: the rest of the line is drawn on
			o.width, o.at = l, geom.Vec{X: float64(mid[0]) + 0.5, Y: float64(mid[1]) + 0.5}.Scale(1/g.scale)
		}
	}
	if open == 0 {
		return g.off(s, sc, A, B, gone), nil
	}
	o.share = float64(open) / float64(points)
	wide := o.share >= gapShare
	var st state
	if openCloth < open { // points at a joint are open
		o.bone = g.nearest(s, bare, sc.ps)
		j := s.joints[o.bone]
		o.by = g.moved(o.bone, j, o.width, sc.ps)
		var err error
		if st, err = g.stateOf(o.bone, j, sc); err != nil {
			return nil, err
		}
		if st.apart || o.by > 0 && wide {
			o.kind = "joint"
		}
	}
	if o.kind == "" && wide && openCloth > 0 && float64(openCloth) >= gapShare*float64(cloth) && float64(len(bare)) >= bareTolerance*g.scale*g.scale {
		o.kind = "tear"
	}
	if o.kind == "" {
		g.hole(o, bare, sc.drawn)
	}
	if o.kind == "" && st.cut {
		o.kind = "cut"
	}
	if o.kind == "" {
		if v := g.off(s, sc, A, B, gone); v != nil {
			v.notch = true
			return v, nil
		}
	}
	return o, nil
}

// offShare is the share of the figure's size from which it shows that a part has left its place: a
// mouth opens and a hat tips by less.
const offShare = 0.02

// off is a bone moved off its joint where no gap opens: an arm in the middle of the body, a head
// sunk behind it, a sleeve drawn long. Either it is farther off than its part is thick there, or a
// part behind shows between the two.
func (g *gaps) off(s *seam, sc *scene, A, B *layer, bone int) *opening {
	if bone < 0 {
		return nil
	}
	j := s.joints[bone]
	starts, held := g.places(bone, j, sc.ps)
	by := starts.Dist(held)
	if by < offShare*g.fig.size || by < j.thick && !g.others(s, sc, A, B, bone) {
		return nil
	}
	return &opening{s: s, kind: "over", bone: bone, by: by / g.scale, at: starts.Lerp(held, 0.5).Scale(1 / g.scale)}
}

// othersPoints is about how many points of a seam tell whether other parts show in it.
const othersPoints = 256

// others says whether parts of neither bone show between the two of a seam, at a good part of it.
func (g *gaps) others(s *seam, sc *scene, A, B *layer, bone int) bool {
	top := max(slices.Index(sc.ls, A), slices.Index(sc.ls, B))
	other := make([]bool, len(sc.ls))
	for i, l := range sc.ls[:top] {
		other[i] = !l.bones[bone] && !g.moves(s.joints[bone].other, l, bone, s.joints[bone].up)
	}
	points, through := 0, 0
	for k := 0; k < len(s.pa); k += (len(s.pa) + othersPoints - 1) / othersPoints {
		points++
		p, q := s.pa[k].on(A), s.pb[k].on(B)
		behind, n := 0.0, math.Ceil(p.Dist(q))
		for i := 0.0; i <= n && n > 0; i++ {
			if sc.shows(p.Lerp(q, i/n), other) {
				behind++
			}
		}
		if behind > gapTolerance*g.scale {
			through++
		}
	}
	return points > 0 && float64(through) >= gapShare*float64(points)
}

// shows says whether what shows at a raster point is one of these layers.
func (sc *scene) shows(q geom.Vec, these []bool) bool {
	for i := len(sc.ls) - 1; i >= 0; i-- {
		if sc.ls[i].m.atf(q) {
			return these[i]
		}
	}
	return false
}

// hole looks for a hole among the bare pixels of an open seam: background shut in by the figure
// that lies mostly on the seam. A larger space that the seam merely looks out on (between an arm
// and the body) is not one, nor is the tip of such a space where the edges touch: a bridge one
// raster pixel thin shuts nothing in.
func (g *gaps) hole(o *opening, bare map[[2]int]bool, drawn *bitmap) {
	least := bareTolerance * g.scale * g.scale
	if float64(len(bare)) < least {
		return
	}
	starts := make([][2]int, 0, len(bare))
	for px := range bare {
		starts = append(starts, px)
	}
	slices.SortFunc(starts, func(a, b [2]int) int { return cmp.Or(a[1]-b[1], a[0]-b[0]) })
	in := map[[2]int]int{} // the space each pixel was found to belong to, from 1
	for n, start := range starts {
		n++
		if in[start] > 0 {
			continue
		}
		in[start] = n
		space, on := [][2]int{start}, 0
		shut := true
		for i := 0; i < len(space) && shut; i++ {
			px := space[i]
			if bare[px] {
				on++
			}
			if len(space) > 2*len(bare) || px[0] < drawn.x0 || px[1] < drawn.y0 || px[0] >= drawn.x0+drawn.w || px[1] >= drawn.y0+drawn.h {
				shut = false
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					q := [2]int{px[0] + dx, px[1] + dy}
					if drawn.at(q[0], q[1]) {
						continue
					}
					switch in[q] {
					case 0:
						in[q] = n
						space = append(space, q)
					case n:
					default: // a space given up before
						shut = false
					}
				}
			}
		}
		area := float64(len(space))
		if !shut || area < least || float64(on) < 0.5*area || area/(g.scale*g.scale) <= o.hole {
			continue
		}
		var mid geom.Vec
		o.spot = space[0]
		for _, px := range space {
			mid = mid.Add(geom.Vec{X: float64(px[0]) + 0.5, Y: float64(px[1]) + 0.5})
			if px[1] < o.spot[1] || px[1] == o.spot[1] && px[0] < o.spot[0] {
				o.spot = px
			}
		}
		o.kind, o.hole, o.at = "hole", area/(g.scale*g.scale), mid.Scale(1/area/g.scale)
	}
}

// sight is an opening in one frame of a clip.
type sight struct {
	frame int
	o     *opening
}

// told gathers the seams that run through the same holes, so that a hole is told once: by slots,
// for every seam the first of those it shares a hole with in any frame.
func told(holes []sight) map[[2]int][2]int {
	slots := func(o *opening) [2]int { return [2]int{o.s.a.slot, o.s.b.slot} }
	first := map[[2]int][2]int{}
	of := func(s [2]int) [2]int {
		for first[s] != s {
			s = first[s]
		}
		return s
	}
	type spot struct {
		frame int
		px    [2]int
	}
	seen := map[spot][2]int{}
	for _, h := range holes {
		s := slots(h.o)
		if _, ok := first[s]; !ok {
			first[s] = s
		}
		at := spot{h.frame, h.o.spot}
		other, ok := seen[at]
		if !ok {
			seen[at] = s
			continue
		}
		a, b := of(s), of(other)
		if b[0] < a[0] || b[0] == a[0] && b[1] < a[1] {
			a, b = b, a
		}
		first[b] = a
	}
	for s := range first {
		first[s] = of(s)
	}
	return first
}

// openings finds the open seams of a pose.
func (g *gaps) openings(ls []*layer, ps *pose.Pose) ([]*opening, error) {
	sc := newScene(ps, ls)
	up, err := g.chainOf(sc)
	if err != nil {
		return nil, err
	}
	var out []*opening
	for i, A := range ls {
		for _, B := range ls[i:] { // the first with itself: the joints in one picture
			s, err := g.seamOf(A, B, up)
			if err != nil {
				return nil, err
			}
			if s == nil {
				continue
			}
			o, err := g.tear(s, sc)
			if err != nil {
				return nil, err
			}
			if o != nil {
				out = append(out, o)
			}
		}
	}
	// Where the background gets to a joint through a hole, the hole says it: where, and how large.
	// A bone off its joint may notch the outline at another seam of the joint.
	holed, notched := map[int]bool{}, map[int]bool{}
	for _, o := range out {
		switch o.kind {
		case "hole":
			holed[o.bone] = true
		case "":
			notched[o.bone] = true
		}
	}
	for _, o := range out {
		switch o.kind {
		case "cut":
			o.kind = "joint"
			if holed[o.bone] {
				o.kind = ""
			}
		case "over":
			o.notch = o.notch || notched[o.bone]
		}
	}
	return out, nil
}

// openJoint is a joint that opens in a clip.
type openJoint struct {
	bone, other string // the bone that starts there, the one it starts at
	parental    bool   // which is above it
	seams       map[string]bool
	by          float64 // how far the bone is moved off it at most, canvas px
	gap         bool    // a hole or a tear at it is told by its seam
	notch       bool    // the outline may be notched at it
}

func (a *openJoint) message(w float64) string {
	seams := strings.Join(slices.Sorted(maps.Keys(a.seams)), ", ")
	if a.by > 0 {
		return fmt.Sprintf(`%s is moved up to %s px off its joint with %s and the background shows through, up to %s px (%s): put it back; a prop drawn or let go is right so ({"op": "allow", "check": "gaps", "where": %q})`,
			a.bone, pxs(a.by), a.other, pxs(w), seams, a.bone)
	}
	msg := fmt.Sprintf("the joint of %s with %s opens: the background shows through, up to %s px (%s)", a.bone, a.other, pxs(w), seams)
	if a.parental {
		msg += fmt.Sprintf(`; check joint={"bone": %q} tells how far it may turn`, a.bone)
	}
	return msg
}

// overs is what a joint says whose bone is moved off it without opening it.
func (a *openJoint) overs(by float64) string {
	but := ", though no gap opens there"
	switch {
	case a.gap:
		but = ""
	case a.notch: // or the edges of the two slide along each other: the lines between them do not tell
		but = ", which at most notches the outline there"
	}
	return fmt.Sprintf("%s is moved up to %s px off its joint with %s%s (%s)",
		a.bone, pxs(by), a.other, but, strings.Join(slices.Sorted(maps.Keys(a.seams)), ", "))
}

// pxs writes a length in px: tenths below 10.
func pxs(w float64) string {
	if w < 10 {
		return fmt.Sprintf("%.1f", w)
	}
	return fmt.Sprintf("%.0f", w)
}

// fold is the part of a mesh's picture drawn inside out in one pose, where it shows.
type fold struct {
	l    *layer
	area float64  // canvas px²
	at   geom.Vec // canvas px, the middle of it
}

// foldTolerance is the area (canvas px²) of a picture that may show inside out before it counts.
const foldTolerance = 16.0

// folds finds the meshes of a pose whose triangles turned over (against the mesh's own
// orientation, so a mirrored part does not count) where their picture is opaque and no part
// drawn above covers it.
func (g *gaps) folds(ls []*layer) ([]fold, error) {
	var out []fold
	for li, l := range ls {
		if l.att.Type != model.Mesh {
			continue
		}
		base, err := g.baseLayer(l.slot, l.att)
		if err != nil {
			return nil, err
		}
		area := func(rx []geom.Vec, t int) float64 {
			a, b, c := rx[l.tris[t]], rx[l.tris[t+1]], rx[l.tris[t+2]]
			return b.Sub(a).Cross(c.Sub(a))
		}
		total, total0 := 0.0, 0.0
		for t := 0; t+2 < len(l.tris); t += 3 {
			total += area(l.rx, t)
			total0 += area(base.rx, t)
		}
		mirror := total*total0 < 0
		above := ls[li+1:]
		seen := map[[2]int]bool{}
		var sx, sy float64
		for t := 0; t+2 < len(l.tris); t += 3 {
			a, a0 := area(l.rx, t), area(base.rx, t)
			if math.Abs(a) < 1e-6 || (a*a0 < 0) == mirror {
				continue
			}
			p0, p1, p2 := l.rx[l.tris[t]], l.rx[l.tris[t+1]], l.rx[l.tris[t+2]]
			x0 := int(math.Floor(math.Min(p0.X, math.Min(p1.X, p2.X))))
			x1 := int(math.Ceil(math.Max(p0.X, math.Max(p1.X, p2.X))))
			y0 := int(math.Floor(math.Min(p0.Y, math.Min(p1.Y, p2.Y))))
			y1 := int(math.Ceil(math.Max(p0.Y, math.Max(p1.Y, p2.Y))))
			for y := y0; y <= y1; y++ {
			pixel:
				for x := x0; x <= x1; x++ {
					if seen[[2]int{x, y}] {
						continue
					}
					q := geom.Vec{X: float64(x) + 0.5 + sampleShift, Y: float64(y) + 0.5 + sampleShift}
					if op, in := l.opaque(t, q); !in || !op {
						continue
					}
					for _, u := range above {
						if u.m.at(x, y) {
							continue pixel
						}
					}
					seen[[2]int{x, y}] = true
					sx += float64(x) + 0.5
					sy += float64(y) + 0.5
				}
			}
		}
		if n := float64(len(seen)); n > 0 {
			out = append(out, fold{l: l, area: n / (g.scale * g.scale), at: geom.Vec{X: sx / n, Y: sy / n}.Scale(1 / g.scale)})
		}
	}
	return out, nil
}

// frames draws every frame once and runs on the drawing the checks that need it: open seams
// (gaps) and pictures drawn inside out (mesh). It returns the time each took.
func (g *gaps) frames(clips []*clip, col *collector, seams, inside bool) (map[string]time.Duration, error) {
	took := map[string]time.Duration{}
	for _, c := range clips {
		atJoint := map[int]*openJoint{} // by the bone that starts there
		gap := map[int]bool{}           // the same: a seam of it has a hole or a tear
		ends := map[*seam]bool{}        // seams that only open at an end
		var holes, overs []sight
		var widest opening
		widestAt := 0
		for fi, ps := range c.poses {
			t0 := time.Now()
			ls, err := g.layers(ps)
			if err != nil {
				return nil, err
			}
			took["draw"] += time.Since(t0)
			if seams {
				t1 := time.Now()
				open, err := g.openings(ls, ps)
				if err != nil {
					return nil, err
				}
				for _, o := range open {
					at := o.at
					if o.kind == "tear" || o.kind == "hole" {
						for bone := range o.s.joints {
							gap[bone] = true
						}
					}
					switch o.kind {
					case "joint": // one finding, whatever the number of its seams
						a := g.openJoint(atJoint, o)
						col.add("gaps", "warning", c.name, a.bone, "joint", fi, o.width, &at, a.message)
					case "tear":
						share := math.Round(100 * o.share)
						col.add("gaps", "warning", c.name, g.name(o.s), "tear", fi, o.width, &at, func(w float64) string {
							return fmt.Sprintf("the seam opens up to %s px, over %.0f%% of it: the background shows through", pxs(w), share)
						})
					case "hole":
						holes = append(holes, sight{fi, o})
					case "over":
						overs = append(overs, sight{fi, o})
					default:
						ends[o.s] = true
						if o.width > widest.width {
							widest, widestAt = *o, fi
						}
					}
				}
				took["gaps"] += time.Since(t1)
			}
			if inside {
				t2 := time.Now()
				fs, err := g.folds(ls)
				if err != nil {
					return nil, err
				}
				for _, f := range fs {
					if f.area < foldTolerance {
						continue
					}
					at := f.at
					slot := g.p.Sk.Slots[f.l.slot].Name
					level := "warning"
					if f.area < plain["mesh fold"] { // not plain to see
						level = "info"
					}
					col.add("mesh", level, c.name, slot+"/"+f.l.att.Name, "fold", fi, f.area, &at, func(w float64) string {
						return fmt.Sprintf(`up to %.0f px² of its picture shows inside out: triangles fold over, mostly on the inner side of a sharp bend; a wider blend spreads it ({"op": "mesh", "slot": %q, "soft": px})`, w, slot)
					})
				}
				took["mesh"] += time.Since(t2)
			}
		}
		first, also := told(holes), map[[2]int]map[string]bool{}
		for _, h := range holes {
			s := [2]int{h.o.s.a.slot, h.o.s.b.slot}
			main := first[s]
			if also[main] == nil {
				also[main] = map[string]bool{}
			}
			if s != main {
				also[main][g.name(h.o.s)] = true
			}
			at := h.o.at
			col.add("gaps", "warning", c.name, g.slots(main), "hole", h.frame, h.o.hole, &at, func(a float64) string {
				msg := fmt.Sprintf("a hole of up to %.0f px² opens in the seam: the background shows through", a)
				if len(also[main]) > 0 {
					msg += fmt.Sprintf(" (%s too)", strings.Join(slices.Sorted(maps.Keys(also[main])), ", "))
				}
				return msg
			})
		}
		elsewhere := map[int]*openJoint{}
		for _, v := range overs {
			if atJoint[v.o.bone] == nil { // else the warning tells that the bone is off its joint
				a, at := g.openJoint(elsewhere, v.o), v.o.at
				a.gap, a.notch = gap[v.o.bone], a.notch || v.o.notch
				col.add("gaps", "info", c.name, a.bone, "over", v.frame, v.o.by, &at, a.overs)
			}
		}
		if len(ends) > 0 {
			at := widest.at
			col.add("gaps", "info", c.name, "", "ends", widestAt, widest.width, &at, func(w float64) string {
				return fmt.Sprintf("%s at an end, which only notches the outline; the widest is %s, %s px", seamsOpen(len(ends)), g.name(widest.s), pxs(w))
			})
		}
	}
	return took, nil
}

// openJoint adds an opening to the joint it is at, among those of a clip by the bone that starts
// there.
func (g *gaps) openJoint(all map[int]*openJoint, o *opening) *openJoint {
	a := all[o.bone]
	if a == nil {
		j, sk := o.s.joints[o.bone], g.p.Sk
		a = &openJoint{bone: sk.Bones[o.bone].Name, other: sk.Bones[j.other].Name, parental: j.parental, seams: map[string]bool{}}
		if up := sk.Bones[o.bone].Parent; j.parental && up != j.other {
			a.other += " (through " + sk.Bones[up].Name + ")"
		}
		all[o.bone] = a
	}
	a.seams[g.name(o.s)], a.by = true, math.Max(a.by, o.by)
	return a
}

func seamsOpen(n int) string {
	if n == 1 {
		return "1 seam opens"
	}
	return fmt.Sprintf("%d seams open", n)
}

// JointRange turns a bone from its setup rotation (IK off), a step at a time each way up to limit
// degrees, and returns how far it turns before a seam opens, with the seam that opens first
// each way ("" when none does within the limit).
func JointRange(p *project.Project, bone string, step, limit float64, hidden []string, scale float64) (lo, hi float64, whyLo, whyHi string, err error) {
	sk := p.Sk
	b := sk.BoneIndex(bone)
	if b < 0 {
		return 0, 0, "", "", fmt.Errorf("no bone %q", bone)
	}
	if step <= 0 {
		step = 5
	}
	if limit <= 0 {
		limit = 180
	}
	if scale <= 0 {
		scale = 0.5
	}
	hid := map[int]bool{}
	for _, h := range hidden {
		i := sk.SlotIndex(h)
		if i < 0 {
			return 0, 0, "", "", fmt.Errorf("hidden: no slot %q", h)
		}
		hid[i] = true
	}
	g := newGaps(p, scale, hid)
	open := func(angle float64) (string, error) {
		ps := &pose.Pose{Sk: sk}
		ps.Reset()
		ps.Local[b].Rotation += angle
		ps.UpdateWorldFK()
		ls, err := g.layers(ps)
		if err != nil {
			return "", err
		}
		os, err := g.openings(ls, ps)
		if err != nil {
			return "", err
		}
		worst, why := 0.0, ""
		for _, o := range os {
			if o.kind != "" && o.width > worst {
				worst, why = o.width, fmt.Sprintf("%s opens %s px at %+g°", g.name(o.s), pxs(o.width), angle)
			}
		}
		return why, nil
	}
	for dir := -1.0; dir <= 1; dir += 2 {
		last, why := 0.0, ""
		for a := step; a <= limit+1e-9; a += step {
			w, err := open(dir * a)
			if err != nil {
				return 0, 0, "", "", err
			}
			if w != "" {
				why = w
				break
			}
			last = a
		}
		if dir < 0 {
			lo, whyLo = -last, why
		} else {
			hi, whyHi = last, why
		}
	}
	return lo, hi, whyLo, whyHi, nil
}

// reference measures the match of poses with reference pictures: the share of the two
// silhouettes that overlap (IoU), and how far apart their centres are.
func (g *gaps) reference(names []string) ([]Measure, error) {
	m := g.p.Meta
	if len(names) == 0 {
		names = project.SortedKeys(m.Refs)
	}
	var out []Measure
	for _, n := range names {
		r := m.Refs[n]
		if r == nil {
			return nil, fmt.Errorf("no reference %q", n)
		}
		iou, dx, dy, err := g.match(r)
		if err != nil {
			return nil, fmt.Errorf("reference %s: %w", n, err)
		}
		out = append(out, Measure{Check: "reference", Name: n, Value: geom.Round(iou, 4),
			Note: fmt.Sprintf("silhouettes overlap %.1f%% (IoU); the figure's centre is %s, %s px from the picture's", 100*iou, signed(dx), signed(dy))})
	}
	return out, nil
}

// signed writes a whole number of px with its sign, never "-0".
func signed(v float64) string {
	r := math.Round(v)
	if r == 0 {
		return "+0"
	}
	return fmt.Sprintf("%+.0f", r)
}

// match compares a reference picture with the pose it shows: IoU of the silhouettes, and the
// offset of the figure's centre from the picture's (canvas px).
func (g *gaps) match(r *project.Ref) (iou, dx, dy float64, err error) {
	sk := g.p.Sk
	var anim *model.Animation
	if r.Anim != "" {
		if anim = sk.Anim(r.Anim); anim == nil {
			return 0, 0, 0, fmt.Errorf("no animation %q", r.Anim)
		}
	}
	ls, err := g.layers(pose.At(sk, anim, r.Time))
	if err != nil {
		return 0, 0, 0, err
	}
	img, err := g.p.Picture(g.p.RefPath(r))
	if err != nil {
		return 0, 0, 0, err
	}
	return matchLayers(ls, img, r, g.scale)
}

func matchLayers(ls []*layer, img image.Image, r *project.Ref, scale float64) (iou, dx, dy float64, err error) {
	rs := r.Scale
	if rs <= 0 {
		rs = 1
	}
	ib := img.Bounds()
	// The reference on the raster.
	rx0 := int(math.Floor(r.Offset[0] * scale))
	ry0 := int(math.Floor(r.Offset[1] * scale))
	rx1 := int(math.Ceil((r.Offset[0] + float64(ib.Dx())*rs) * scale))
	ry1 := int(math.Ceil((r.Offset[1] + float64(ib.Dy())*rs) * scale))
	refAt := func(x, y int) bool {
		cx := (float64(x) + 0.5 + sampleShift) / scale
		cy := (float64(y) + 0.5 + sampleShift) / scale
		ix := int(math.Floor((cx - r.Offset[0]) / rs))
		iy := int(math.Floor((cy - r.Offset[1]) / rs))
		if r.Flip {
			ix = ib.Dx() - 1 - ix
		}
		if ix < 0 || iy < 0 || ix >= ib.Dx() || iy >= ib.Dy() {
			return false
		}
		_, _, _, a := img.At(ib.Min.X+ix, ib.Min.Y+iy).RGBA()
		return a > 0x7fff
	}
	x0, y0, x1, y1 := rx0, ry0, rx1, ry1
	for _, l := range ls {
		x0, y0 = min(x0, l.m.x0), min(y0, l.m.y0)
		x1, y1 = max(x1, l.m.x0+l.m.w), max(y1, l.m.y0+l.m.h)
	}
	var inter, union, nf, nr float64
	var fx, fy, qx, qy float64
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			f := false
			for _, l := range ls {
				if l.m.at(x, y) {
					f = true
					break
				}
			}
			q := refAt(x, y)
			if f && q {
				inter++
			}
			if f || q {
				union++
			}
			if f {
				nf++
				fx += float64(x)
				fy += float64(y)
			}
			if q {
				nr++
				qx += float64(x)
				qy += float64(y)
			}
		}
	}
	if union == 0 || nf == 0 || nr == 0 {
		return 0, 0, 0, fmt.Errorf("the figure or the picture is empty")
	}
	return inter / union, (fx/nf - qx/nr) / scale, (fy/nf - qy/nr) / scale, nil
}
