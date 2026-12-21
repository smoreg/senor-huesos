// SPDX-License-Identifier: MIT OR Apache-2.0

package raster

import (
	"fmt"
	"image"
	"math"
	"sort"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
)

// View maps skeleton space (Y up) to canvas pixels (Y down): px = OX + x*S, py = OY - y*S.
type View struct{ S, OX, OY float64 }

// Px maps a skeleton point to canvas pixels.
func (v View) Px(p geom.Vec) geom.Vec { return geom.Vec{X: v.OX + p.X*v.S, Y: v.OY - p.Y*v.S} }

// World maps canvas pixels back to skeleton space.
func (v View) World(px geom.Vec) geom.Vec {
	return geom.Vec{X: (px.X - v.OX) / v.S, Y: (v.OY - px.Y) / v.S}
}

// Times scales the view (for supersampling).
func (v View) Times(k float64) View { return View{v.S * k, v.OX * k, v.OY * k} }

// Fit returns the view that fits a skeleton-space box into w x h pixels with a margin (pixels).
func Fit(minX, minY, maxX, maxY float64, w, h int, margin float64) View {
	bw, bh := math.Max(maxX-minX, 1e-6), math.Max(maxY-minY, 1e-6)
	s := math.Min((float64(w)-2*margin)/bw, (float64(h)-2*margin)/bh)
	cx, cy := (minX+maxX)/2, (minY+maxY)/2
	return View{S: s, OX: float64(w)/2 - cx*s, OY: float64(h)/2 + cy*s}
}

// Images gives the texture of an image name.
type Images interface {
	Texture(name string) (*Texture, error)
}

// DrawPose draws the visible attachments. It returns the names of images it could not load
// (drawn as outlines).
func DrawPose(c *Canvas, p *pose.Pose, imgs Images, v View) []string {
	var missing []string
	seen := map[string]bool{}
	for _, d := range p.Drawables() {
		var tex *Texture
		if imgs != nil {
			t, err := imgs.Texture(d.Image)
			if err == nil {
				tex = t
			} else if !seen[d.Image] {
				seen[d.Image] = true
				missing = append(missing, d.Image)
			}
		}
		px := make([]geom.Vec, len(d.Positions))
		for i, q := range d.Positions {
			px[i] = v.Px(q)
		}
		if tex == nil {
			for i := 0; i+2 < len(d.Triangles); i += 3 {
				a, b, cc := px[d.Triangles[i]], px[d.Triangles[i+1]], px[d.Triangles[i+2]]
				col := [4]float64{1, 0, 1, 0.8}
				c.Line(a, b, 1, col)
				c.Line(b, cc, 1, col)
				c.Line(cc, a, 1, col)
			}
			continue
		}
		tint := Tint(d.Color)
		for i := 0; i+2 < len(d.Triangles); i += 3 {
			i0, i1, i2 := d.Triangles[i], d.Triangles[i+1], d.Triangles[i+2]
			c.Triangle([3]geom.Vec{px[i0], px[i1], px[i2]}, [3]geom.Vec{d.UVs[i0], d.UVs[i1], d.UVs[i2]}, tex, tint, d.Blend)
		}
	}
	return missing
}

// Render draws a pose into a w x h image through view v with supersampling ss, on a
// background (nil = transparent).
func Render(p *pose.Pose, imgs Images, v View, w, h, ss int, bg *[4]float64) (*Canvas, []string) {
	if ss < 1 {
		ss = 1
	}
	c := NewCanvas(w*ss, h*ss)
	missing := DrawPose(c, p, imgs, v.Times(float64(ss)))
	out := c.Downsample(ss)
	if bg != nil {
		b := NewCanvas(w, h)
		b.Fill(*bg)
		b.Over(out, 1)
		out = b
	}
	return out, missing
}

// Visible is the alpha a pixel needs to count as part of the figure.
const Visible = 4.0 / 255

// Box is the region a pose's visible pixels cover, in skeleton space (Y up): left, bottom, right,
// top. It is measured on a small drawing, so it may be a few px generous.
func Box(p *pose.Pose, imgs Images) ([4]float64, bool) {
	b, _, ok := box(p, imgs)
	return b, ok
}

// box is Box and how generous it may be.
func box(p *pose.Pose, imgs Images) ([4]float64, float64, bool) {
	out := [4]float64{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	x0, y0, x1, y1, ok := p.Bounds()
	if !ok {
		return out, 0, false
	}
	s := min(0.5, 800/math.Max(x1-x0, y1-y0))
	w, h := geom.Ceil((x1-x0)*s)+2, geom.Ceil((y1-y0)*s)+2
	c, _ := Render(p, imgs, View{S: s, OX: 1 - x0*s, OY: 1 + y1*s}, w, h, 1, nil)
	for y := range h {
		for x := range w {
			if c.Alpha(x, y) < Visible {
				continue
			}
			left, top := x0+float64(x-1)/s, y1-float64(y-1)/s
			out[0], out[1] = math.Min(out[0], left), math.Min(out[1], top-1/s)
			out[2], out[3] = math.Max(out[2], left+1/s), math.Max(out[3], top)
		}
	}
	return out, 1 / s, out[0] <= out[2]
}

// Overflow tells how far (px) a pose runs past the left, top, right and bottom edges of a w x h
// picture seen through a view: its visible pixels. What lies farther out than the picture is large
// is measured as by Box.
func Overflow(p *pose.Pose, imgs Images, v View, w, h int) [4]float64 {
	var out [4]float64
	x0, y0, x1, y1, ok := p.Bounds()
	if !ok {
		return out
	}
	// The room around the picture that the vertices reach into, and only that, is drawn.
	a, z := v.Px(geom.Vec{X: x0, Y: y1}), v.Px(geom.Vec{X: x1, Y: y0})
	room := func(past float64, most int) int {
		if past <= 0 {
			return 0
		}
		return min(geom.Ceil(past)+1, most)
	}
	left, top := room(-a.X, w), room(-a.Y, h)
	right, bottom := room(z.X-float64(w), w), room(z.Y-float64(h), h)
	for _, r := range [4][4]int{ // x, y, width, height
		{-left, -top, left, top + h + bottom}, {w, -top, right, top + h + bottom}, {0, -top, w, top}, {0, h, w, bottom}} {
		if r[2] == 0 || r[3] == 0 {
			continue
		}
		c, _ := Render(p, imgs, View{S: v.S, OX: v.OX - float64(r[0]), OY: v.OY - float64(r[1])}, r[2], r[3], 1, nil)
		for y := range r[3] {
			for x := range r[2] {
				if c.Alpha(x, y) < Visible {
					continue
				}
				px, py := r[0]+x, r[1]+y
				for k, past := range [4]int{-px, -py, px - w + 1, py - h + 1} {
					out[k] = math.Max(out[k], float64(past))
				}
			}
		}
	}
	far := [4]bool{left == w, top == h, right == w, bottom == h}
	if far == [4]bool{} {
		return out
	}
	if b, more, ok := box(p, imgs); ok {
		a, z := v.Px(geom.Vec{X: b[0], Y: b[3]}), v.Px(geom.Vec{X: b[2], Y: b[1]})
		for k, past := range [4]float64{-a.X, -a.Y, z.X - float64(w), z.Y - float64(h)} {
			if !far[k] { // a part far off to one side may run out here too: only what is sure
				past -= more * v.S
			}
			out[k] = math.Max(out[k], math.Ceil(past))
		}
	}
	return out
}

// Colours used by overlays.
var (
	ColBone     = [4]float64{1, 0.85, 0.1, 0.9}
	ColBoneTip  = [4]float64{1, 0.5, 0, 0.9}
	ColIK       = [4]float64{0.2, 0.9, 1, 0.95}
	ColMesh     = [4]float64{0.2, 1, 0.4, 0.55}
	ColHull     = [4]float64{0.1, 0.8, 0.3, 0.9}
	ColText     = [4]float64{1, 1, 1, 1}
	ColWarn     = [4]float64{1, 0.2, 0.2, 0.95}
	ColJoint    = [4]float64{0.3, 0.6, 1, 0.95}
	ColGuide    = [4]float64{1, 1, 1, 0.5}
	ColSelected = [4]float64{1, 0.2, 0.9, 0.95}
)

// BoneOptions says which bones to draw and whether to label them.
type BoneOptions struct {
	Only   map[int]bool // nil = all
	Labels bool
	Width  float64
}

// DrawBones draws bones as lines from origin to tip with a disc at the origin.
func DrawBones(c *Canvas, p *pose.Pose, v View, o BoneOptions) {
	if o.Width <= 0 {
		o.Width = 2
	}
	var labels []label
	for i, b := range p.Sk.Bones {
		if o.Only != nil && !o.Only[i] {
			continue
		}
		w := p.World[i]
		a := v.Px(w.Origin())
		tip := v.Px(w.Apply(geom.Vec{X: b.Length}))
		if b.Length > 0 {
			c.Line(a, tip, o.Width, ColBone)
			c.Disc(tip, o.Width*0.9, ColBoneTip)
		}
		c.Disc(a, o.Width*1.6, ColBone)
		if o.Labels {
			labels = append(labels, label{a, b.Name})
		}
	}
	for _, ik := range p.Sk.IK {
		t := v.Px(p.World[ik.Target].Origin())
		c.Ring(t, 6, 2, ColIK)
		last := ik.Bones[len(ik.Bones)-1]
		tip := v.Px(p.World[last].Apply(geom.Vec{X: p.Sk.Bones[last].Length}))
		if tip.Dist(t) > 2 {
			c.Line(tip, t, 1, ColIK)
		}
	}
	c.labels(labels)
}

// label is the name of a point.
type label struct {
	at   geom.Vec
	text string
}

// place puts labels beside their points, each in the nearest of the spots around its point
// where it covers no label placed before, and returns their top-left corners.
func (c *Canvas) place(ls []label) []image.Point {
	out := make([]image.Point, len(ls))
	var taken []image.Rectangle
	for i, l := range ls {
		w, x, y := TextWidth(l.text), geom.Floor(l.at.X), geom.Floor(l.at.Y)
		spot := func(k int) image.Point { // right above, right below, left above, left below, then a row further
			row, right, above := k/4, k%4 < 2, k%2 == 0
			p := image.Pt(x+4, y+4+row*(TextHeight+3))
			if !right {
				p.X = x - w - 5
			}
			if above {
				p.Y = y - TextHeight - 1 - row*(TextHeight+3)
			}
			return p
		}
		best := spot(0)
		for k := range 48 {
			p := spot(k)
			r := image.Rect(p.X-2, p.Y-1, p.X+w+2, p.Y+TextHeight+1)
			free := r.In(image.Rect(0, 0, c.W, c.H))
			for _, o := range taken {
				free = free && !r.Overlaps(o)
			}
			if free {
				best = p
				break
			}
		}
		out[i] = best
		taken = append(taken, image.Rect(best.X-2, best.Y-1, best.X+w+2, best.Y+TextHeight+1))
	}
	return out
}

// labels writes the names of points so that none covers another; a name that had to go further
// off is tied to its point by a line.
func (c *Canvas) labels(ls []label) {
	spots := c.place(ls)
	for i, l := range ls {
		p := geom.Vec{X: float64(spots[i].X), Y: float64(spots[i].Y) + TextHeight/2}
		if math.Abs(p.Y-l.at.Y) > 1.5*TextHeight {
			c.Line(l.at, p, 1, ColText)
		}
	}
	for i, l := range ls {
		c.Text(spots[i].X, spots[i].Y, l.text, ColText, true)
	}
}

// DrawMesh draws the triangles of the visible meshes (all, or one slot).
func DrawMesh(c *Canvas, p *pose.Pose, v View, slot int) {
	for _, d := range p.Drawables() {
		if slot >= 0 && d.Slot != slot {
			continue
		}
		px := make([]geom.Vec, len(d.Positions))
		for i, q := range d.Positions {
			px[i] = v.Px(q)
		}
		for i := 0; i+2 < len(d.Triangles); i += 3 {
			a, b, cc := px[d.Triangles[i]], px[d.Triangles[i+1]], px[d.Triangles[i+2]]
			c.Line(a, b, 1, ColMesh)
			c.Line(b, cc, 1, ColMesh)
			c.Line(cc, a, 1, ColMesh)
		}
		hull := d.Attachment.Hull
		if d.Attachment.Type == model.Region {
			hull = 4
		}
		for i := range hull {
			c.Line(px[i], px[(i+1)%hull], 1.5, ColHull)
		}
	}
}

// heat maps 0..1 to blue, green, yellow, red.
func heat(w float64) [4]float64 {
	w = math.Max(0, math.Min(1, w))
	switch {
	case w < 1.0/3:
		k := w * 3
		return [4]float64{0, k, 1 - k, 0.75}
	case w < 2.0/3:
		k := (w - 1.0/3) * 3
		return [4]float64{k, 1, 0, 0.75}
	default:
		k := (w - 2.0/3) * 3
		return [4]float64{1, 1 - k, 0, 0.75}
	}
}

// BoneWeight is the share of bone b in vertex i of attachment a in slot s.
func BoneWeight(sk *model.Skeleton, s int, a *model.Attachment, i, b int) float64 {
	if a.Weights == nil {
		if sk.Slots[s].Bone == b {
			return 1
		}
		return 0
	}
	sum := 0.0
	for _, w := range a.Weights[i] {
		if w.Bone == b {
			sum += w.W
		}
	}
	return sum
}

// DrawWeights tints every visible mesh by the weight of bone b (blue 0 to red 1) and marks
// the bone.
func DrawWeights(c *Canvas, p *pose.Pose, v View, b int) {
	for _, d := range p.Drawables() {
		px := make([]geom.Vec, len(d.Positions))
		for i, q := range d.Positions {
			px[i] = v.Px(q)
		}
		for i := 0; i+2 < len(d.Triangles); i += 3 {
			idx := [3]int{d.Triangles[i], d.Triangles[i+1], d.Triangles[i+2]}
			w := 0.0
			for _, k := range idx {
				vi := k
				if d.Attachment.Type == model.Region {
					vi = 0
				}
				w += BoneWeight(p.Sk, d.Slot, d.Attachment, vi, b)
			}
			if w <= 0 {
				continue
			}
			c.Triangle([3]geom.Vec{px[idx[0]], px[idx[1]], px[idx[2]]}, [3]geom.Vec{}, nil, Tint(heat(w/3)), "normal")
		}
	}
	DrawBones(c, p, v, BoneOptions{Only: map[int]bool{b: true}, Labels: true, Width: 3})
}

// Points draws labelled markers (for joints and reference points).
func Points(c *Canvas, pts map[string]geom.Vec, col [4]float64, labels bool) {
	names := make([]string, 0, len(pts))
	for n := range pts {
		names = append(names, n)
	}
	sort.Strings(names)
	var ls []label
	for _, n := range names {
		q := pts[n]
		c.Ring(q, 5, 2, col)
		c.Disc(q, 1.5, col)
		ls = append(ls, label{q, n})
	}
	if labels {
		c.labels(ls)
	}
}

// Sheet lays out cells in a grid with a caption under each.
func Sheet(cells []*Canvas, captions []string, cols int, bg [4]float64) *Canvas {
	if len(cells) == 0 {
		return NewCanvas(1, 1)
	}
	if cols <= 0 {
		cols = int(math.Ceil(math.Sqrt(float64(len(cells)))))
	}
	rows := (len(cells) + cols - 1) / cols
	cw, ch := 0, 0
	for _, c := range cells {
		cw, ch = max(cw, c.W), max(ch, c.H)
	}
	capH := 0
	if len(captions) > 0 {
		capH = TextHeight + 4
	}
	gap := 4
	out := NewCanvas(cols*(cw+gap)+gap, rows*(ch+capH+gap)+gap)
	out.Fill(bg)
	for i, c := range cells {
		x := gap + (i%cols)*(cw+gap)
		y := gap + (i/cols)*(ch+capH+gap)
		out.Paste(c, x, y)
		if i < len(captions) && captions[i] != "" {
			out.Text(x+2, y+ch+2, captions[i], ColText, false)
		}
	}
	return out
}

// Label writes a caption at the top-left corner.
func Label(c *Canvas, s string) { c.Text(4, 3, s, ColText, true) }

// Fmt formats a number for captions.
func Fmt(v float64) string {
	if v == math.Trunc(v) {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.2f", v)
}
