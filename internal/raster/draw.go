// SPDX-License-Identifier: MIT OR Apache-2.0

package raster

import (
	"image"
	"math"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/smoreg/senor-huesos/internal/geom"
)

// Tint is a straight-alpha colour multiplying a texture.
type Tint [4]float64

// Triangle draws a textured triangle. p are canvas pixels (y down), uv texture coordinates
// (0..1, v down). Shared edges between triangles are drawn once (a top-left fill rule), so
// meshes have no seams.
func (c *Canvas) Triangle(p [3]geom.Vec, uv [3]geom.Vec, tex *Texture, tint Tint, mode string) {
	if !near(p[:]...) {
		return
	}
	base := edgeOf(p[0], p[1])
	area := base.at(base.row(p[2].Y), p[2].X)
	if math.Abs(area) < 1e-12 {
		return
	}
	if area < 0 { // make the winding positive
		p[1], p[2] = p[2], p[1]
		uv[1], uv[2] = uv[2], uv[1]
		area = -area
	}
	minX := max(0, geom.Floor(math.Min(p[0].X, math.Min(p[1].X, p[2].X))))
	maxX := min(c.W-1, geom.Ceil(math.Max(p[0].X, math.Max(p[1].X, p[2].X))))
	minY := max(0, geom.Floor(math.Min(p[0].Y, math.Min(p[1].Y, p[2].Y))))
	maxY := min(c.H-1, geom.Ceil(math.Max(p[0].Y, math.Max(p[1].Y, p[2].Y))))
	if minX > maxX || minY > maxY {
		return
	}
	// Level of detail from texels per pixel.
	lod := 0.0
	if tex != nil {
		tu := uv[1].Sub(uv[0])
		tv := uv[2].Sub(uv[0])
		texArea := math.Abs(tu.Cross(tv)) * float64(tex.W) * float64(tex.H)
		if r := texArea / area; r > 1 {
			lod = 0.5 * math.Log2(r)
		}
	}
	tr, tg, tb, ta := float32(tint[0]*tint[3]), float32(tint[1]*tint[3]), float32(tint[2]*tint[3]), float32(tint[3])
	// Edge i is opposite vertex i.
	inc := [3]bool{topLeft(p[1], p[2]), topLeft(p[2], p[0]), topLeft(p[0], p[1])}
	e0, e1, e2 := edgeOf(p[1], p[2]), edgeOf(p[2], p[0]), edgeOf(p[0], p[1])
	inv := 1 / area
	for y := minY; y <= maxY; y++ {
		py := float64(y) + 0.5
		r0, r1, r2 := e0.row(py), e1.row(py), e2.row(py)
		for x := minX; x <= maxX; x++ {
			px := float64(x) + 0.5
			w0 := e0.at(r0, px)
			if !in(w0, inc[0]) {
				continue
			}
			w1, w2 := e1.at(r1, px), e2.at(r2, px)
			if !in(w1, inc[1]) || !in(w2, inc[2]) {
				continue
			}
			l0, l1, l2 := w0*inv, w1*inv, w2*inv
			var r, g, b, a float32
			if tex != nil {
				u := l0*uv[0].X + l1*uv[1].X + l2*uv[2].X
				v := l0*uv[0].Y + l1*uv[1].Y + l2*uv[2].Y
				r, g, b, a = tex.Sample(u, v, lod)
			} else {
				r, g, b, a = 1, 1, 1, 1
			}
			r, g, b, a = r*tr, g*tg, b*tb, a*ta
			if a <= 0 && r <= 0 && g <= 0 && b <= 0 {
				continue
			}
			c.blend(4*(y*c.W+x), r, g, b, a, mode)
		}
	}
}

// near tells whether points lie where they can be reckoned with: a figure flung further off is not
// drawn.
func near(ps ...geom.Vec) bool {
	for _, p := range ps {
		if !(math.Abs(p.X) < 1e12 && math.Abs(p.Y) < 1e12) { // this way a NaN is caught, too
			return false
		}
	}
	return true
}

// edge is one side of a triangle. It is reckoned from the same end whichever way the triangle has
// it: two that share it would else round differently, and both leave out a pixel on it or both
// draw it.
type edge struct {
	from, to geom.Vec // to is as seen from the other end
	sign     float64  // -1 when the triangle has it from that end to this
}

func edgeOf(a, b geom.Vec) edge {
	if b.Y < a.Y || b.Y == a.Y && b.X < a.X {
		return edge{b, a.Sub(b), -1}
	}
	return edge{a, b.Sub(a), 1}
}

// row is what the points of a row of pixels have in common for at. (The conversions round each
// product by itself: alike, wherever it is compiled.)
func (e *edge) row(y float64) float64 { return float64(e.to.X * (y - e.from.Y)) }

// at is twice the signed area of the triangle the edge makes with the point at x in a row.
func (e *edge) at(row, x float64) float64 { return e.sign * (row - float64(e.to.Y*(x-e.from.X))) }

// topLeft: an antisymmetric rule, so an edge shared by two triangles belongs to exactly one.
func topLeft(a, b geom.Vec) bool {
	dy := b.Y - a.Y
	return dy > 0 || (dy == 0 && b.X < a.X)
}

func in(w float64, inclusive bool) bool { return w > 0 || (w == 0 && inclusive) }

// cover blends a straight-alpha colour over (x, y) with coverage k.
func (c *Canvas) cover(x, y int, col [4]float64, k float64) {
	if x < 0 || y < 0 || x >= c.W || y >= c.H || !(k > 0) {
		return
	}
	a := float32(col[3] * math.Min(1, k))
	c.over(x, y, float32(col[0])*a, float32(col[1])*a, float32(col[2])*a, a)
}

// Line draws an anti-aliased line of the given width.
func (c *Canvas) Line(a, b geom.Vec, width float64, col [4]float64) {
	if !near(a, b) {
		return
	}
	hw := width / 2
	minX, maxX := geom.Floor(math.Min(a.X, b.X)-hw-1), geom.Ceil(math.Max(a.X, b.X)+hw+1)
	minY, maxY := geom.Floor(math.Min(a.Y, b.Y)-hw-1), geom.Ceil(math.Max(a.Y, b.Y)+hw+1)
	d := b.Sub(a)
	l2 := d.Dot(d)
	for y := max(0, minY); y <= min(c.H-1, maxY); y++ {
		for x := max(0, minX); x <= min(c.W-1, maxX); x++ {
			P := geom.Vec{X: float64(x) + 0.5, Y: float64(y) + 0.5}
			t := 0.0
			if l2 > 0 {
				t = math.Max(0, math.Min(1, P.Sub(a).Dot(d)/l2))
			}
			dist := P.Dist(a.Add(d.Scale(t)))
			c.cover(x, y, col, hw+0.5-dist)
		}
	}
}

// Disc draws a filled anti-aliased circle.
func (c *Canvas) Disc(o geom.Vec, r float64, col [4]float64) {
	for y := max(0, geom.Floor(o.Y-r-1)); y <= min(c.H-1, geom.Ceil(o.Y+r+1)); y++ {
		for x := max(0, geom.Floor(o.X-r-1)); x <= min(c.W-1, geom.Ceil(o.X+r+1)); x++ {
			dist := geom.Vec{X: float64(x) + 0.5, Y: float64(y) + 0.5}.Dist(o)
			c.cover(x, y, col, r+0.5-dist)
		}
	}
}

// Ring draws an anti-aliased circle outline.
func (c *Canvas) Ring(o geom.Vec, r, width float64, col [4]float64) {
	hw := width / 2
	for y := max(0, geom.Floor(o.Y-r-hw-1)); y <= min(c.H-1, geom.Ceil(o.Y+r+hw+1)); y++ {
		for x := max(0, geom.Floor(o.X-r-hw-1)); x <= min(c.W-1, geom.Ceil(o.X+r+hw+1)); x++ {
			dist := math.Abs(geom.Vec{X: float64(x) + 0.5, Y: float64(y) + 0.5}.Dist(o) - r)
			c.cover(x, y, col, hw+0.5-dist)
		}
	}
}

// Rect fills a rectangle.
func (c *Canvas) Rect(x0, y0, x1, y1 int, col [4]float64) {
	for y := max(0, y0); y < min(c.H, y1); y++ {
		for x := max(0, x0); x < min(c.W, x1); x++ {
			c.cover(x, y, col, 1)
		}
	}
}

var face = basicfont.Face7x13

// TextWidth is the width of s in pixels at scale 1.
func TextWidth(s string) int { return font.MeasureString(face, s).Round() }

// TextHeight is the line height in pixels at scale 1.
const TextHeight = 13

// Text draws s with its top-left corner at (x, y), on a translucent dark box for contrast.
func (c *Canvas) Text(x, y int, s string, col [4]float64, box bool) {
	w := TextWidth(s)
	if box {
		c.Rect(x-2, y-1, x+w+2, y+TextHeight+1, [4]float64{0, 0, 0, 0.6})
	}
	mask := image.NewAlpha(image.Rect(0, 0, w+1, TextHeight))
	d := font.Drawer{Dst: mask, Src: image.Opaque, Face: face, Dot: fixed.P(0, face.Ascent)}
	d.DrawString(s)
	for my := range TextHeight {
		for mx := 0; mx <= w; mx++ {
			if a := mask.AlphaAt(mx, my).A; a > 0 {
				c.cover(x+mx, y+my, col, float64(a)/255)
			}
		}
	}
}

// Paste copies src into the canvas at (x, y), compositing over what is there.
func (c *Canvas) Paste(src *Canvas, x, y int) {
	for sy := range src.H {
		for sx := range src.W {
			dx, dy := x+sx, y+sy
			if dx < 0 || dy < 0 || dx >= c.W || dy >= c.H {
				continue
			}
			i := 4 * (sy*src.W + sx)
			c.over(dx, dy, src.Pix[i], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3])
		}
	}
}

// Over composites src over the canvas (same size) with opacity alpha.
func (c *Canvas) Over(src *Canvas, alpha float64) {
	k := float32(alpha)
	for y := 0; y < min(c.H, src.H); y++ {
		for x := 0; x < min(c.W, src.W); x++ {
			i := 4 * (y*src.W + x)
			c.over(x, y, src.Pix[i]*k, src.Pix[i+1]*k, src.Pix[i+2]*k, src.Pix[i+3]*k)
		}
	}
}
