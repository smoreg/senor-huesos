// SPDX-License-Identifier: MIT OR Apache-2.0

package tools

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// Background of pictures: a neutral grey that dark and light parts both show on. On bare, what
// a gap lets through is told from every part, a grey one too.
var (
	background = [4]float64{0.33, 0.33, 0.37, 1}
	bare       = [4]float64{1, 0, 1, 1}
)

// shot is a pose to draw, with its caption.
type shot struct {
	ps      *pose.Pose
	caption string
}

// look says how shots are drawn.
type look struct {
	overlays []string
	hidden   []string              // slots not drawn (a project without one ignores it)
	size     int                   // longest side of a cell, px
	lost     map[string]bool       // when set: the pictures that could not be read, by image name
	back     *[4]float64           // the colour behind the figure (nil: background)
	trails   map[string][]geom.Vec // the ways of bones' tips over the clip, by bone
}

// box is a region of skeleton space (Y up).
type box struct{ minX, minY, maxX, maxY float64 }

func (b *box) add(x, y float64) {
	b.minX, b.minY = math.Min(b.minX, x), math.Min(b.minY, y)
	b.maxX, b.maxY = math.Max(b.maxX, x), math.Max(b.maxY, y)
}

func (b *box) join(o box) {
	b.add(o.minX, o.minY)
	b.add(o.maxX, o.maxY)
}

func emptyBox() box { return box{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)} }

func (b box) empty() bool { return b.minX > b.maxX }

// frameBox is the region that what shots show lies in: their pictures but the hidden ones, and
// their bones when those are drawn (or nothing else is).
func frameBox(shots []shot, l look) box {
	b := emptyBox()
	bones := slices.ContainsFunc(l.overlays, func(o string) bool {
		return o != "mesh" && !strings.HasPrefix(o, "weights") && !strings.HasPrefix(o, "trail")
	})
	for _, s := range shots {
		hide(s, l)
		x0, y0, x1, y1, ok := s.ps.Bounds()
		if ok {
			b.add(x0, y0)
			b.add(x1, y1)
		}
		if ok && !bones {
			continue
		}
		for i, bone := range s.ps.Sk.Bones {
			w := s.ps.World[i]
			o, t := w.Origin(), w.Apply(geom.Vec{X: bone.Length})
			b.add(o.X, o.Y)
			b.add(t.X, t.Y)
		}
	}
	for _, way := range l.trails {
		for _, p := range way {
			b.add(p.X, p.Y)
		}
	}
	if b.empty() {
		b = box{-100, 0, 100, 200}
	}
	return b
}

// hide takes the hidden slots' pictures out of a shot.
func hide(s shot, l look) {
	for _, n := range l.hidden {
		if slot := s.ps.Sk.SlotIndex(n); slot >= 0 {
			s.ps.Attachment[slot] = ""
		}
	}
}

// refBox is the region a reference picture covers, in skeleton space.
func refBox(p *project.Project, d *project.Drawing) box {
	a, z := p.ToWorld([2]float64{d.Box[0], d.Box[1]}), p.ToWorld([2]float64{d.Box[2], d.Box[3]})
	b := emptyBox()
	b.add(a.X, a.Y)
	b.add(z.X, z.Y)
	return b
}

// fit makes the view of a box in cells whose longest side is size px.
func fit(b box, size int) (raster.View, int, int) {
	margin := 12.0
	bw, bh := math.Max(b.maxX-b.minX, 1), math.Max(b.maxY-b.minY, 1)
	k := (float64(size) - 2*margin) / math.Max(bw, bh)
	w, h := int(math.Ceil(bw*k+2*margin)), int(math.Ceil(bh*k+2*margin))
	return raster.Fit(b.minX, b.minY, b.maxX, b.maxY, w, h, margin), w, h
}

// cells draws shots through one view, with their overlays and captions.
func cells(p *project.Project, shots []shot, l look, v raster.View, w, h int) ([]*raster.Canvas, error) {
	out := make([]*raster.Canvas, len(shots))
	for i, s := range shots {
		hide(s, l)
		bg := background
		if l.back != nil {
			bg = *l.back
		}
		c, lost := raster.Render(s.ps, p, v, w, h, 2, &bg)
		if l.lost != nil {
			for _, n := range lost {
				l.lost[n] = true
			}
		}
		if err := overlays(c, s.ps, v, l); err != nil {
			return nil, err
		}
		if s.caption != "" {
			raster.Label(c, s.caption)
		}
		out[i] = c
	}
	return out, nil
}

// overlayNames are the overlays render draws.
const overlayNames = "bones, names (bones with their names), joints (labelled bone origins), mesh, weights:<bone>, trail:<bone> (the way of its tip over the clip, a dot a frame: close dots are slow)"

func overlays(c *raster.Canvas, ps *pose.Pose, v raster.View, l look) error {
	for _, o := range l.overlays {
		switch {
		case o == "bones":
			raster.DrawBones(c, ps, v, raster.BoneOptions{})
		case o == "names":
			raster.DrawBones(c, ps, v, raster.BoneOptions{Labels: true})
		case o == "joints":
			pts := map[string]geom.Vec{}
			for i, b := range ps.Sk.Bones {
				if b.Parent >= 0 {
					pts[b.Name] = v.Px(ps.World[i].Origin())
				}
			}
			raster.Points(c, pts, raster.ColJoint, true)
		case o == "mesh":
			raster.DrawMesh(c, ps, v, -1)
		case strings.HasPrefix(o, "weights:"):
			b := ps.Sk.BoneIndex(strings.TrimPrefix(o, "weights:"))
			if b < 0 {
				return fmt.Errorf("overlay %s: no such bone", o)
			}
			raster.DrawWeights(c, ps, v, b)
		case strings.HasPrefix(o, "trail:"):
			name := strings.TrimPrefix(o, "trail:")
			b, way := ps.Sk.BoneIndex(name), l.trails[name]
			if b < 0 || way == nil {
				return fmt.Errorf("overlay %s: name a bone, and the anim it moves in", o)
			}
			for i, p := range way {
				if i > 0 {
					c.Line(v.Px(way[i-1]), v.Px(p), 1.5, raster.ColIK)
				}
			}
			for _, p := range way {
				c.Disc(v.Px(p), 2.5, raster.ColBone)
			}
			c.Ring(v.Px(boneTip(ps, b)), 6, 2, raster.ColSelected)
		default:
			return fmt.Errorf("overlay %q: the overlays are %s", o, overlayNames)
		}
	}
	return nil
}

// boneTip is where the far end of a bone is, in skeleton space.
func boneTip(ps *pose.Pose, b int) geom.Vec {
	return ps.World[b].Apply(geom.Vec{X: ps.Sk.Bones[b].Length})
}

// trailsOf follows the tips of the bones that trail overlays name through the frames of a clip.
func trailsOf(p *project.Project, anim string, names []string) map[string][]geom.Vec {
	a := p.Sk.Anim(anim)
	var out map[string][]geom.Vec
	for _, o := range names {
		name, trail := strings.CutPrefix(o, "trail:")
		b := p.Sk.BoneIndex(name)
		if !trail || a == nil || b < 0 {
			continue
		}
		if out == nil {
			out = map[string][]geom.Vec{}
		}
		times, _ := p.FrameTimes(a)
		for _, t := range times {
			out[name] = append(out[name], boneTip(pose.At(p.Sk, a, t), b))
		}
	}
	return out
}

// refCell draws a reference picture alone through a view.
func refCell(p *project.Project, d *project.Drawing, caption string, v raster.View, w, h int) *raster.Canvas {
	c := raster.NewCanvas(w, h)
	c.Fill(background)
	d.Draw(c, p, v, 1)
	raster.Label(c, caption)
	return c
}

// changes marks in red where two drawings of one size differ; the rest is the second, dimmed.
func changes(a, b *raster.Canvas) (*raster.Canvas, int) {
	out := raster.NewCanvas(b.W, b.H)
	n := 0
	for i := 0; i < len(b.Pix); i += 4 {
		d := 0.0
		for k := range 4 {
			d = math.Max(d, math.Abs(float64(a.Pix[i+k]-b.Pix[i+k])))
		}
		if d > 0.1 {
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = 1, 0.15, 0.15, 1
			n++
			continue
		}
		for k := range 3 {
			out.Pix[i+k] = b.Pix[i+k] * 0.45
		}
		out.Pix[i+3] = 1
	}
	return out, n
}

// sheet lays cells out in rows of at most cols.
func sheet(cs []*raster.Canvas, cols int) *raster.Canvas {
	if cols <= 0 || cols > len(cs) {
		cols = len(cs)
	}
	return raster.Sheet(cs, nil, cols, [4]float64{0.18, 0.18, 0.2, 1})
}

// maxPicture is how many pixels an answer's picture may have: more than anyone looks at.
const maxPicture = 1 << 24

// cellSize is the size of a cell when the picture has n: what was asked for, as far as the picture
// stays within bounds, else one big or many small.
func cellSize(n, asked int) int {
	if asked > 0 {
		return max(64, min(asked, 2048, int(math.Sqrt(float64(maxPicture)/float64(max(n, 1))))))
	}
	switch {
	case n <= 1:
		return 512
	case n <= 4:
		return 360
	}
	return 240
}

// pairSize is the default cell size of two pictures side by side.
func pairSize(asked int) int {
	if asked <= 0 {
		return 480
	}
	return cellSize(2, asked)
}

// columns is how many cells a row holds.
func columns(n int) int {
	switch {
	case n <= 4:
		return n
	case n <= 8:
		return 4
	}
	return 6
}
