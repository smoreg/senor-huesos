// SPDX-License-Identifier: MIT OR Apache-2.0

package meshgen

import (
	"math"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
)

// shape draws an alpha image from an inside test.
func shape(w, h int, in func(x, y float64) bool) []uint8 {
	a := make([]uint8, w*h)
	for y := range h {
		for x := range w {
			if in(float64(x)+0.5, float64(y)+0.5) {
				a[y*w+x] = 255
			}
		}
	}
	return a
}

func check(t *testing.T, name string, alpha []uint8, w, h int, spacing float64) *Mesh {
	t.Helper()
	m, err := FromAlpha(alpha, w, h, Options{Spacing: spacing})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	// Every triangle is used once and no two overlap: each pixel centre is inside at most
	// one triangle (shared edges aside), so the sum of the triangles' pixel counts is about
	// the number of covered pixels.
	cover := make([]int, w*h)
	sum := 0
	worst := 180.0
	for i := 0; i+2 < len(m.Tris); i += 3 {
		a, b, c := m.Points[m.Tris[i]], m.Points[m.Tris[i+1]], m.Points[m.Tris[i+2]]
		worst = math.Min(worst, MinAngle(a, b, c))
		eachPixel(a, b, c, w, h, geom.Vec{}, func(x, y int) { cover[y*w+x]++; sum++ })
	}
	multi := 0
	for _, c := range cover {
		if c > 1 {
			multi++
		}
	}
	vis := NewMask(w, h)
	for i, v := range alpha {
		vis.In[i] = v > 2
	}
	if u := Uncovered(m, vis); u != 0 {
		t.Fatalf("%s: %d visible pixels uncovered", name, u)
	}
	// Pixel centres exactly on a shared edge count twice; anything more is an overlap.
	if float64(multi) > 0.05*float64(vis.Count()) {
		t.Fatalf("%s: %d pixels covered by more than one triangle", name, multi)
	}
	if m.Hull < 3 || m.Hull > len(m.Points) {
		t.Fatalf("%s: hull %d of %d points", name, m.Hull, len(m.Points))
	}
	t.Logf("%s: %d points, %d triangles, hull %d, smallest angle %.1f deg", name, len(m.Points), len(m.Tris)/3, m.Hull, worst)
	return m
}

func TestShapes(t *testing.T) {
	w, h := 200, 160
	disc := shape(w, h, func(x, y float64) bool { return math.Hypot(x-100, y-80) < 60 })
	check(t, "disc", disc, w, h, 16)
	l := shape(w, h, func(x, y float64) bool {
		return (x > 20 && x < 60 && y > 10 && y < 150) || (x > 20 && x < 180 && y > 110 && y < 150)
	})
	m := check(t, "L", l, w, h, 16)
	// No triangle bridges the inside corner of the L: the empty square is not covered.
	for i := 0; i+2 < len(m.Tris); i += 3 {
		a, b, c := m.Points[m.Tris[i]], m.Points[m.Tris[i+1]], m.Points[m.Tris[i+2]]
		cen := a.Add(b).Add(c).Scale(1.0 / 3)
		if cen.X > 75 && cen.Y < 95 {
			t.Fatalf("triangle %v %v %v bridges the empty corner", a, b, c)
		}
	}
	ring := shape(w, h, func(x, y float64) bool { r := math.Hypot(x-100, y-80); return r < 70 && r > 30 })
	check(t, "ring", ring, w, h, 14)
	blobs := shape(w, h, func(x, y float64) bool { return math.Hypot(x-50, y-80) < 30 || math.Hypot(x-150, y-80) < 25 })
	check(t, "two blobs", blobs, w, h, 12)
	thin := shape(w, h, func(x, y float64) bool { return y > 70 && y < 74 && x > 10 && x < 190 })
	check(t, "thin line", thin, w, h, 24)
	// Soft edges: faint pixels are covered too.
	soft := make([]uint8, w*h)
	for y := range h {
		for x := range w {
			d := math.Hypot(float64(x)-100, float64(y)-80)
			soft[y*w+x] = uint8(math.Max(0, math.Min(255, (70-d)*20)))
		}
	}
	check(t, "soft disc", soft, w, h, 20)
}

func TestDelaunayEmptyCircles(t *testing.T) {
	var pts []geom.Vec
	for i := range 300 {
		// A deterministic scatter with a lattice part (cocircular points).
		pts = append(pts, geom.Vec{X: math.Mod(float64(i)*37.7, 211), Y: math.Mod(float64(i)*61.3, 173)})
	}
	for x := range 10 {
		for y := range 10 {
			pts = append(pts, geom.Vec{X: 250 + float64(x)*10, Y: float64(y) * 10})
		}
	}
	tris := Delaunay(pts)
	area := 0.0
	for i := 0; i+2 < len(tris); i += 3 {
		a, b, c := pts[tris[i]], pts[tris[i+1]], pts[tris[i+2]]
		ar := (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X)
		if ar <= 0 {
			t.Fatalf("triangle %d is not counter-clockwise", i/3)
		}
		area += ar / 2
		// Empty circumcircle: no point strictly inside.
		ox, oy, r2 := circum(a, b, c)
		for k, p := range pts {
			if k == tris[i] || k == tris[i+1] || k == tris[i+2] {
				continue
			}
			if d := (p.X-ox)*(p.X-ox) + (p.Y-oy)*(p.Y-oy); d < r2*(1-1e-9) {
				t.Fatalf("point %d is inside the circumcircle of triangle %d", k, i/3)
			}
		}
	}
	// The triangles tile the convex hull, but for slivers along it.
	hull := convexHullArea(pts)
	if area > hull*(1+1e-9) || area < hull*0.995 {
		t.Fatalf("triangles cover %.3f, convex hull %.3f", area, hull)
	}
}

func circum(a, b, c geom.Vec) (ox, oy, r2 float64) {
	bx, by := b.X-a.X, b.Y-a.Y
	qx, qy := c.X-a.X, c.Y-a.Y
	den := 2 * (bx*qy - by*qx)
	ux := (qy*(bx*bx+by*by) - by*(qx*qx+qy*qy)) / den
	uy := (bx*(qx*qx+qy*qy) - qx*(bx*bx+by*by)) / den
	return a.X + ux, a.Y + uy, ux*ux + uy*uy
}

func convexHullArea(pts []geom.Vec) float64 {
	p := append([]geom.Vec(nil), pts...)
	// Monotone chain.
	for i := 1; i < len(p); i++ {
		for j := i; j > 0 && (p[j].X < p[j-1].X || (p[j].X == p[j-1].X && p[j].Y < p[j-1].Y)); j-- {
			p[j], p[j-1] = p[j-1], p[j]
		}
	}
	cross := func(o, a, b geom.Vec) float64 { return (a.X-o.X)*(b.Y-o.Y) - (a.Y-o.Y)*(b.X-o.X) }
	var h []geom.Vec
	for _, q := range p {
		for len(h) >= 2 && cross(h[len(h)-2], h[len(h)-1], q) <= 0 {
			h = h[:len(h)-1]
		}
		h = append(h, q)
	}
	lower := len(h) + 1
	for i := len(p) - 2; i >= 0; i-- {
		q := p[i]
		for len(h) >= lower && cross(h[len(h)-2], h[len(h)-1], q) <= 0 {
			h = h[:len(h)-1]
		}
		h = append(h, q)
	}
	h = h[:len(h)-1]
	a := 0.0
	for i := range h {
		a += h[i].X*h[(i+1)%len(h)].Y - h[(i+1)%len(h)].X*h[i].Y
	}
	return math.Abs(a) / 2
}

// A spacing finer than any use is refused before it is tried; one wider than the picture is as
// good as the picture's size.
func TestSpacingLimits(t *testing.T) {
	disc := shape(200, 200, func(x, y float64) bool { return math.Hypot(x-100, y-100) < 90 })
	for _, s := range []float64{1e-9, 0.5, 1} {
		if _, err := FromAlpha(disc, 200, 200, Options{Spacing: s}); err == nil || !strings.Contains(err.Error(), "wider spacing") {
			t.Errorf("spacing %g: error %v", s, err)
		}
	}
	wide := check(t, "wide", disc, 200, 200, 1e4)
	huge := check(t, "huge", disc, 200, 200, 1e300)
	if len(wide.Points) != len(huge.Points) {
		t.Errorf("%d points at a spacing of 1e4, %d at 1e300", len(wide.Points), len(huge.Points))
	}
}
