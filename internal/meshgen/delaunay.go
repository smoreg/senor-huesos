// SPDX-License-Identifier: MIT OR Apache-2.0

package meshgen

import (
	"math"

	"github.com/smoreg/senor-huesos/internal/geom"
)

// Delaunay triangulates points (Bowyer-Watson with a large enclosing triangle). It returns
// triangle vertex indices in threes, counter-clockwise in Y-up terms. Points closer than 1e-6
// to an earlier one are skipped. Thin slivers along the convex hull may be missing (the price
// of a finite enclosing triangle): callers that need the hull covered surround their points
// with a frame of extra points.
func Delaunay(pts []geom.Vec) []int {
	n := len(pts)
	if n < 3 {
		return nil
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, p := range pts {
		minX, minY = math.Min(minX, p.X), math.Min(minY, p.Y)
		maxX, maxY = math.Max(maxX, p.X), math.Max(maxY, p.Y)
	}
	ext := math.Max(math.Max(maxX-minX, maxY-minY), 1)
	d := ext * 1000
	slack := 1e-9 * ext * ext // points on a circumcircle count as outside it0
	cx, cy := (minX+maxX)/2, (minY+maxY)/2
	all := append(append([]geom.Vec(nil), pts...), geom.Vec{X: cx - d, Y: cy - d}, geom.Vec{X: cx + d, Y: cy - d}, geom.Vec{X: cx, Y: cy + d})
	type tri struct {
		a, b, c int
		ox, oy  float64 // circumcentre
		r2      float64 // squared circumradius
	}
	mk := func(a, b, c int) tri {
		pa, pb, pc := all[a], all[b], all[c]
		// Counter-clockwise (positive area in the x-right, y-up sense).
		if (pb.X-pa.X)*(pc.Y-pa.Y)-(pb.Y-pa.Y)*(pc.X-pa.X) < 0 {
			b, c = c, b
			pb, pc = pc, pb
		}
		ax, ay := pa.X, pa.Y
		bx, by := pb.X-ax, pb.Y-ay
		qx, qy := pc.X-ax, pc.Y-ay
		den := 2 * (bx*qy - by*qx)
		if math.Abs(den) < 1e-18 {
			return tri{a: a, b: b, c: c, r2: -1}
		}
		ux := (qy*(bx*bx+by*by) - by*(qx*qx+qy*qy)) / den
		uy := (bx*(qx*qx+qy*qy) - qx*(bx*bx+by*by)) / den
		return tri{a, b, c, ax + ux, ay + uy, ux*ux + uy*uy}
	}
	tris := []tri{mk(n, n+1, n+2)}
	type edge struct{ a, b int }
	for i := range n {
		p := all[i]
		dup := false
		var bad []int
		for k, t := range tris {
			if t.r2 < 0 {
				continue
			}
			dx, dy := p.X-t.ox, p.Y-t.oy
			if dx*dx+dy*dy < t.r2-slack {
				bad = append(bad, k)
			}
		}
		for _, k := range bad {
			t := tris[k]
			for _, v := range []int{t.a, t.b, t.c} {
				if v < n && all[v].Dist(p) < 1e-6 {
					dup = true
				}
			}
		}
		if dup || len(bad) == 0 {
			continue
		}
		// The boundary of the cavity: edges of bad triangles not shared by two of them.
		count := map[edge]int{}
		isBad := make(map[int]bool, len(bad))
		for _, k := range bad {
			isBad[k] = true
			t := tris[k]
			for _, e := range [][2]int{{t.a, t.b}, {t.b, t.c}, {t.c, t.a}} {
				key := edge{min(e[0], e[1]), max(e[0], e[1])}
				count[key]++
			}
		}
		var fresh []tri
		for _, k := range bad {
			t := tris[k]
			for _, e := range [][2]int{{t.a, t.b}, {t.b, t.c}, {t.c, t.a}} {
				if count[edge{min(e[0], e[1]), max(e[0], e[1])}] == 1 {
					fresh = append(fresh, mk(e[0], e[1], i))
				}
			}
		}
		w := 0
		for k, t := range tris {
			if !isBad[k] {
				tris[w] = t
				w++
			}
		}
		tris = append(tris[:w], fresh...)
	}
	var out []int
	for _, t := range tris {
		if t.a >= n || t.b >= n || t.c >= n {
			continue
		}
		out = append(out, t.a, t.b, t.c)
	}
	return out
}
