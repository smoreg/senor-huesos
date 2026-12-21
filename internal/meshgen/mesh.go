// SPDX-License-Identifier: MIT OR Apache-2.0

// Package meshgen builds meshes from an image's alpha (outline, interior lattice, Delaunay
// triangulation; every visible pixel stays covered) and weights that bend at joints.
package meshgen

import (
	"fmt"
	"math"
	"sort"

	"github.com/smoreg/senor-huesos/internal/geom"
)

// Mask is a binary image.
type Mask struct {
	W, H int
	In   []bool
}

// NewMask returns an empty mask.
func NewMask(w, h int) *Mask { return &Mask{W: w, H: h, In: make([]bool, w*h)} }

// At reports whether (x, y) is inside; outside the image is outside.
func (m *Mask) At(x, y int) bool {
	if x < 0 || y < 0 || x >= m.W || y >= m.H {
		return false
	}
	return m.In[y*m.W+x]
}

// Count is the number of inside pixels.
func (m *Mask) Count() int {
	n := 0
	for _, v := range m.In {
		if v {
			n++
		}
	}
	return n
}

// Distance returns, for every pixel, the distance (chamfer 3-4, in pixels) to the nearest
// outside pixel (0 for outside pixels).
func (m *Mask) Distance() []float64 {
	const inf = 1e18
	d := make([]float64, m.W*m.H)
	for i, v := range m.In {
		if v {
			d[i] = inf
		}
	}
	get := func(x, y int) float64 {
		if x < 0 || y < 0 || x >= m.W || y >= m.H {
			return 0
		}
		return d[y*m.W+x]
	}
	for y := range m.H {
		for x := range m.W {
			i := y*m.W + x
			if d[i] == 0 {
				continue
			}
			v := d[i]
			v = math.Min(v, get(x-1, y)+3)
			v = math.Min(v, get(x, y-1)+3)
			v = math.Min(v, get(x-1, y-1)+4)
			v = math.Min(v, get(x+1, y-1)+4)
			d[i] = v
		}
	}
	for y := m.H - 1; y >= 0; y-- {
		for x := m.W - 1; x >= 0; x-- {
			i := y*m.W + x
			if d[i] == 0 {
				continue
			}
			v := d[i]
			v = math.Min(v, get(x+1, y)+3)
			v = math.Min(v, get(x, y+1)+3)
			v = math.Min(v, get(x+1, y+1)+4)
			v = math.Min(v, get(x-1, y+1)+4)
			d[i] = v
		}
	}
	for i := range d {
		d[i] /= 3
	}
	return d
}

// Dilate grows the mask by r pixels (a disc).
func (m *Mask) Dilate(r int) *Mask {
	if r <= 0 {
		return m
	}
	// Distance to the mask from outside: the distance transform of the inverse, padded by r so
	// the image border does not count as part of the mask.
	pad := NewMask(m.W+2*r, m.H+2*r)
	for y := range pad.H {
		for x := range pad.W {
			pad.In[y*pad.W+x] = !m.At(x-r, y-r)
		}
	}
	d := pad.Distance()
	out := NewMask(m.W, m.H)
	for y := range m.H {
		for x := range m.W {
			out.In[y*m.W+x] = d[(y+r)*pad.W+x+r] <= float64(r)
		}
	}
	return out
}

// Loop is a closed outline in pixel-corner coordinates.
type Loop []geom.Vec

// Area is the signed area: negative for outer outlines as Outlines traces them, positive for
// holes.
func (l Loop) Area() float64 {
	a := 0.0
	for i := range l {
		p, q := l[i], l[(i+1)%len(l)]
		a += p.X*q.Y - q.X*p.Y
	}
	return a / 2
}

// Outlines traces the boundaries between inside and outside pixels: outer outlines and holes
// (opposite signed areas). Diagonal-touching pixels are separate.
func (m *Mask) Outlines() []Loop {
	type pt struct{ x, y int }
	type edge struct {
		a, b pt
		used bool
	}
	var edges []edge
	out := map[pt][]int{}
	add := func(a, b pt) {
		out[a] = append(out[a], len(edges))
		edges = append(edges, edge{a: a, b: b})
	}
	for y := range m.H {
		for x := range m.W {
			if !m.At(x, y) {
				continue
			}
			if !m.At(x, y-1) {
				add(pt{x + 1, y}, pt{x, y})
			}
			if !m.At(x-1, y) {
				add(pt{x, y}, pt{x, y + 1})
			}
			if !m.At(x, y+1) {
				add(pt{x, y + 1}, pt{x + 1, y + 1})
			}
			if !m.At(x+1, y) {
				add(pt{x + 1, y + 1}, pt{x + 1, y})
			}
		}
	}
	var loops []Loop
	for start := range edges {
		if edges[start].used {
			continue
		}
		var loop Loop
		e := start
		for {
			edges[e].used = true
			loop = append(loop, geom.Vec{X: float64(edges[e].a.x), Y: float64(edges[e].a.y)})
			end := edges[e].b
			dx, dy := end.x-edges[e].a.x, end.y-edges[e].a.y
			next := -1
			best := 9
			for _, c := range out[end] {
				if edges[c].used && c != start {
					continue
				}
				ndx, ndy := edges[c].b.x-end.x, edges[c].b.y-end.y
				// Turn preference: turning back around the same pixel first keeps pixels that
				// touch only at a corner in separate outlines.
				cross := dx*ndy - dy*ndx
				rank := 1
				switch {
				case cross < 0:
					rank = 0
				case cross > 0:
					rank = 2
				}
				if rank < best {
					best, next = rank, c
				}
			}
			if next < 0 || next == start {
				break
			}
			e = next
		}
		if len(loop) >= 3 {
			loops = append(loops, removeCollinear(loop))
		}
	}
	return loops
}

func removeCollinear(l Loop) Loop {
	var out Loop
	n := len(l)
	for i := range n {
		p, c, q := l[(i+n-1)%n], l[i], l[(i+1)%n]
		if math.Abs(c.Sub(p).Cross(q.Sub(c))) > 1e-9 {
			out = append(out, c)
		}
	}
	return out
}

// Simplify reduces a closed loop with Douglas-Peucker (max deviation tol).
func Simplify(l Loop, tol float64) Loop {
	n := len(l)
	if n < 4 {
		return l
	}
	// Split at the point farthest from point 0.
	far := 0
	for i := range l {
		if l[i].Dist(l[0]) > l[far].Dist(l[0]) {
			far = i
		}
	}
	keep := make([]bool, n)
	keep[0], keep[far] = true, true
	var rec func(i, j int) // points strictly between i and j (indices mod n, j > i)
	rec = func(i, j int) {
		if j-i < 2 {
			return
		}
		a, b := l[i%n], l[j%n]
		worst, at := -1.0, -1
		for k := i + 1; k < j; k++ {
			d := segDist(l[k%n], a, b)
			if d > worst {
				worst, at = d, k
			}
		}
		if worst > tol {
			keep[at%n] = true
			rec(i, at)
			rec(at, j)
		}
	}
	rec(0, far)
	rec(far, n)
	var out Loop
	for i, k := range keep {
		if k {
			out = append(out, l[i])
		}
	}
	return out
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

// Resample inserts points so no segment is longer than step.
func Resample(l Loop, step float64) Loop {
	var out Loop
	for i := range l {
		a, b := l[i], l[(i+1)%len(l)]
		out = append(out, a)
		n := int(math.Ceil(a.Dist(b) / step))
		for k := 1; k < n; k++ {
			out = append(out, a.Lerp(b, float64(k)/float64(n)))
		}
	}
	return out
}

// Mesh is a triangulation in image pixels (x right, y down).
type Mesh struct {
	Points []geom.Vec
	Tris   []int
	Hull   int // the first Hull points outline the largest piece
}

// Border is the transparent border (px) a picture keeps around its visible pixels so that a
// mesh built with the default margin stays on it: the outline reaches the margin past them.
const Border = 4

// maxPoints is how many points a mesh may have inside.
const maxPoints = 5000

// Options control mesh building.
type Options struct {
	Spacing   float64 // distance between interior points (px); default 24
	Threshold uint8   // alpha above which a pixel is visible; default 2
	Margin    int     // the outline sits this far outside the visible pixels; default 3
	Tolerance float64 // outline simplification (px); default 1.5
}

func (o *Options) defaults() {
	if o.Spacing <= 0 {
		o.Spacing = 24
	}
	if o.Threshold == 0 {
		o.Threshold = 2
	}
	if o.Margin <= 0 {
		o.Margin = 3
	}
	if o.Tolerance <= 0 {
		o.Tolerance = 1.5
	}
}

// FromAlpha builds a mesh covering every pixel with alpha above the threshold. alpha has w*h
// values, row by row.
func FromAlpha(alpha []uint8, w, h int, o Options) (*Mesh, error) {
	o.defaults()
	vis := NewMask(w, h)
	for i, a := range alpha {
		vis.In[i] = a > o.Threshold
	}
	if vis.Count() == 0 {
		return nil, fmt.Errorf("the image is empty")
	}
	// The outline goes around the visible pixels with a margin; simplification moves it by at
	// most Tolerance, which the margin covers.
	margin := max(o.Margin, int(math.Ceil(o.Tolerance))+1)
	// Pad so the dilated outline fits.
	pw, ph := w+2*margin, h+2*margin
	padded := NewMask(pw, ph)
	for y := range h {
		for x := range w {
			padded.In[(y+margin)*pw+x+margin] = vis.In[y*w+x]
		}
	}
	grown := padded.Dilate(margin)
	shift := geom.Vec{X: float64(-margin), Y: float64(-margin)}
	o.Spacing = math.Min(o.Spacing, 4*float64(max(pw, ph))) // wider makes no points either way
	if n := float64(grown.Count()) / (o.Spacing * o.Spacing * math.Sqrt(3) / 2); n > maxPoints {
		return nil, fmt.Errorf("points every %g px make about %.3g of them over this picture: at most %d, so give a wider spacing", o.Spacing, n, maxPoints)
	}

	loops := grown.Outlines()
	sort.SliceStable(loops, func(i, j int) bool { return math.Abs(loops[i].Area()) > math.Abs(loops[j].Area()) })
	var pts []geom.Vec
	hull := 0
	for i, l := range loops {
		if math.Abs(l.Area()) < 4 { // specks
			continue
		}
		l = Resample(Simplify(l, o.Tolerance), o.Spacing*0.75)
		for _, p := range l {
			pts = append(pts, p.Add(shift))
		}
		if i == 0 {
			hull = len(l)
		}
	}
	// Interior: a triangular lattice inside the grown shape, away from its outline.
	dist := grown.Distance()
	step := o.Spacing
	rowH := step * math.Sqrt(3) / 2
	for r := 0; ; r++ {
		y := rowH * (float64(r) + 0.5)
		if y >= float64(ph) {
			break
		}
		off := 0.0
		if r%2 == 1 {
			off = step / 2
		}
		for x := off + step/2; x < float64(pw); x += step {
			ix, iy := int(x), int(y)
			if ix < 0 || iy < 0 || ix >= pw || iy >= ph {
				continue
			}
			if dist[iy*pw+ix] >= step*0.5 {
				pts = append(pts, geom.Vec{X: x, Y: y}.Add(shift))
			}
		}
	}
	// A frame of points around everything, so the triangulation reaches the outline whole
	// (triangles to the frame are outside the shape and are dropped below).
	real := len(pts)
	fx0, fy0 := -2*o.Spacing-float64(margin), -2*o.Spacing-float64(margin)
	fx1, fy1 := float64(w+margin)+2*o.Spacing, float64(h+margin)+2*o.Spacing
	for x := fx0; x <= fx1; x += 2 * o.Spacing {
		pts = append(pts, geom.Vec{X: x, Y: fy0}, geom.Vec{X: x, Y: fy1})
	}
	for y := fy0 + 2*o.Spacing; y < fy1; y += 2 * o.Spacing {
		pts = append(pts, geom.Vec{X: fx0, Y: y}, geom.Vec{X: fx1, Y: y})
	}
	all := Delaunay(pts)
	var tris []int
	for i := 0; i+2 < len(all); i += 3 {
		if all[i] < real && all[i+1] < real && all[i+2] < real {
			tris = append(tris, all[i], all[i+1], all[i+2])
		}
	}
	pts = pts[:real]
	if len(tris) == 0 {
		return nil, fmt.Errorf("could not triangulate")
	}
	// Keep triangles mostly inside the grown shape, then add back any triangle needed to
	// cover a visible pixel.
	inGrown := func(p geom.Vec) bool {
		x, y := int(math.Floor(p.X))+margin, int(math.Floor(p.Y))+margin
		return grown.At(x, y)
	}
	keep := make([]bool, len(tris)/3)
	covered := make([]bool, w*h)
	for t := range keep {
		a, b, c := pts[tris[3*t]], pts[tris[3*t+1]], pts[tris[3*t+2]]
		inside, total := 0, 0
		eachPixel(a, b, c, w+2*margin, h+2*margin, shift, func(x, y int) {
			total++
			if grown.At(x+margin, y+margin) {
				inside++
			}
		})
		cen := a.Add(b).Add(c).Scale(1.0 / 3)
		if (total > 0 && 2*inside >= total) || (total == 0 && inGrown(cen)) {
			keep[t] = true
			eachPixel(a, b, c, w, h, geom.Vec{}, func(x, y int) { covered[y*w+x] = true })
		}
	}
	for t := range keep {
		if keep[t] {
			continue
		}
		a, b, c := pts[tris[3*t]], pts[tris[3*t+1]], pts[tris[3*t+2]]
		need := false
		eachPixel(a, b, c, w, h, geom.Vec{}, func(x, y int) {
			if vis.In[y*w+x] && !covered[y*w+x] {
				need = true
			}
		})
		if need {
			keep[t] = true
			eachPixel(a, b, c, w, h, geom.Vec{}, func(x, y int) { covered[y*w+x] = true })
		}
	}
	// Reindex the used points, hull points first in their order.
	used := make([]bool, len(pts))
	for t, k := range keep {
		if k {
			used[tris[3*t]], used[tris[3*t+1]], used[tris[3*t+2]] = true, true, true
		}
	}
	remap := make([]int, len(pts))
	m := &Mesh{}
	for i := range pts {
		remap[i] = -1
		if used[i] {
			remap[i] = len(m.Points)
			m.Points = append(m.Points, pts[i])
			if i < hull {
				m.Hull++
			}
		}
	}
	for t, k := range keep {
		if k {
			m.Tris = append(m.Tris, remap[tris[3*t]], remap[tris[3*t+1]], remap[tris[3*t+2]])
		}
	}
	if miss := Uncovered(m, vis); miss > 0 {
		return nil, fmt.Errorf("mesh leaves %d visible pixels uncovered", miss)
	}
	return m, nil
}

// eachPixel calls f for the pixels (in a w x h image) whose centres lie in triangle abc
// (given in coordinates offset by shift from the image).
func eachPixel(a, b, c geom.Vec, w, h int, shift geom.Vec, f func(x, y int)) {
	a, b, c = a.Sub(shift), b.Sub(shift), c.Sub(shift)
	area := (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X)
	if math.Abs(area) < 1e-12 {
		return
	}
	minX := max(0, int(math.Floor(math.Min(a.X, math.Min(b.X, c.X)))))
	maxX := min(w-1, int(math.Ceil(math.Max(a.X, math.Max(b.X, c.X)))))
	minY := max(0, int(math.Floor(math.Min(a.Y, math.Min(b.Y, c.Y)))))
	maxY := min(h-1, int(math.Ceil(math.Max(a.Y, math.Max(b.Y, c.Y)))))
	sign := 1.0
	if area < 0 {
		sign = -1
	}
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			p := geom.Vec{X: float64(x) + 0.5, Y: float64(y) + 0.5}
			w0 := sign * ((c.X-b.X)*(p.Y-b.Y) - (c.Y-b.Y)*(p.X-b.X))
			w1 := sign * ((a.X-c.X)*(p.Y-c.Y) - (a.Y-c.Y)*(p.X-c.X))
			w2 := sign * ((b.X-a.X)*(p.Y-a.Y) - (b.Y-a.Y)*(p.X-a.X))
			if w0 >= 0 && w1 >= 0 && w2 >= 0 {
				f(x, y)
			}
		}
	}
}

// Uncovered counts mask pixels whose centres no triangle of the mesh covers.
func Uncovered(m *Mesh, vis *Mask) int {
	cov := make([]bool, vis.W*vis.H)
	for t := 0; t+2 < len(m.Tris); t += 3 {
		eachPixel(m.Points[m.Tris[t]], m.Points[m.Tris[t+1]], m.Points[m.Tris[t+2]], vis.W, vis.H, geom.Vec{}, func(x, y int) { cov[y*vis.W+x] = true })
	}
	n := 0
	for i, v := range vis.In {
		if v && !cov[i] {
			n++
		}
	}
	return n
}

// MinAngle is the smallest angle of a triangle (degrees).
func MinAngle(a, b, c geom.Vec) float64 {
	ang := func(p, q, r geom.Vec) float64 {
		u, v := q.Sub(p), r.Sub(p)
		lu, lv := u.Len(), v.Len()
		if lu == 0 || lv == 0 {
			return 0
		}
		return math.Acos(math.Max(-1, math.Min(1, u.Dot(v)/(lu*lv)))) / geom.Deg
	}
	return math.Min(ang(a, b, c), math.Min(ang(b, c, a), ang(c, a, b)))
}
