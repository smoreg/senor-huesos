// SPDX-License-Identifier: MIT OR Apache-2.0

package raster

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
)

func solid(w, h int, c color.NRGBA) *Texture {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return NewTexture(img)
}

// A quad split into two triangles is covered exactly once: no darker seam on the diagonal.
func TestNoSeams(t *testing.T) {
	c := NewCanvas(40, 40)
	tex := solid(8, 8, color.NRGBA{255, 255, 255, 255})
	half := Tint{1, 1, 1, 0.5}
	p := []geom.Vec{{X: 3.3, Y: 4.1}, {X: 35.7, Y: 2.2}, {X: 37.1, Y: 33.9}, {X: 1.2, Y: 36.4}}
	uv := []geom.Vec{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 1, Y: 1}, {X: 0, Y: 1}}
	c.Triangle([3]geom.Vec{p[0], p[1], p[2]}, [3]geom.Vec{uv[0], uv[1], uv[2]}, tex, half, "normal")
	c.Triangle([3]geom.Vec{p[2], p[3], p[0]}, [3]geom.Vec{uv[2], uv[3], uv[0]}, tex, half, "normal")
	for y := 8; y < 30; y++ {
		for x := 8; x < 30; x++ {
			if a := c.Alpha(x, y); math.Abs(float64(a)-0.5) > 1e-6 {
				t.Fatalf("pixel (%d, %d) alpha %.3f, want 0.5 (a seam or a hole)", x, y, a)
			}
		}
	}
}

// The two triangles of a picture draw each of its pixels once, wherever it lies: on the edge they
// share, too, where rounding alone decides whose a pixel is.
func TestSharedEdge(t *testing.T) {
	uv := []geom.Vec{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 1, Y: 1}, {X: 0, Y: 1}}
	for _, size := range []float64{50, 128, 200} {
		for _, turn := range []float64{0, 30, 45, 90} {
			for _, off := range []float64{0, 0.1, 1.0 / 3, 0.7} {
				n := int(2 * size)
				c := NewCanvas(n, n)
				sin, cos := math.Sincos(turn * math.Pi / 180)
				m := geom.Affine{A: cos, B: -sin, C: sin, D: cos, TX: size + off, TY: size - off}
				var p [4]geom.Vec
				for i, u := range uv {
					p[i] = m.Apply(geom.Vec{X: (u.X - 0.5) * size, Y: (u.Y - 0.5) * size})
				}
				c.Triangle([3]geom.Vec{p[0], p[1], p[2]}, [3]geom.Vec{uv[0], uv[1], uv[2]}, nil, Tint{1, 1, 1, 0.5}, "normal")
				c.Triangle([3]geom.Vec{p[2], p[3], p[0]}, [3]geom.Vec{uv[2], uv[3], uv[0]}, nil, Tint{1, 1, 1, 0.5}, "normal")
				back := m.Inverse()
				left, twice := 0, 0
				for y := range n {
					for x := range n {
						if q := back.Apply(geom.Vec{X: float64(x) + 0.5, Y: float64(y) + 0.5}); max(math.Abs(q.X), math.Abs(q.Y)) > size/2-1 {
							continue
						}
						switch a := c.Alpha(x, y); {
						case a < 0.49:
							left++
						case a > 0.51:
							twice++
						}
					}
				}
				if left+twice > 0 {
					t.Errorf("%g px turned %g°, off by %.2g px: %d px left out, %d drawn twice", size, turn, off, left, twice)
				}
			}
		}
	}
}

// Both windings draw (mirrored bones flip triangles).
func TestBothWindings(t *testing.T) {
	tex := solid(4, 4, color.NRGBA{255, 0, 0, 255})
	for _, flip := range []bool{false, true} {
		c := NewCanvas(20, 20)
		tri := [3]geom.Vec{{X: 2, Y: 2}, {X: 18, Y: 2}, {X: 2, Y: 18}}
		if flip {
			tri[1], tri[2] = tri[2], tri[1]
		}
		c.Triangle(tri, [3]geom.Vec{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 0, Y: 1}}, tex, Tint{1, 1, 1, 1}, "normal")
		if c.Alpha(5, 5) < 0.99 {
			t.Fatalf("flip=%v: triangle not drawn", flip)
		}
	}
}

// A downscaled checkerboard averages to grey instead of aliasing (mipmaps work).
func TestMipmapAverages(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 256, 256))
	for y := range 256 {
		for x := range 256 {
			v := uint8(0)
			if (x+y)%2 == 0 {
				v = 255
			}
			img.SetNRGBA(x, y, color.NRGBA{v, v, v, 255})
		}
	}
	tex := NewTexture(img)
	c := NewCanvas(16, 16)
	quad := []geom.Vec{{X: 0, Y: 0}, {X: 16, Y: 0}, {X: 16, Y: 16}, {X: 0, Y: 16}}
	uv := []geom.Vec{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 1, Y: 1}, {X: 0, Y: 1}}
	c.Triangle([3]geom.Vec{quad[0], quad[1], quad[2]}, [3]geom.Vec{uv[0], uv[1], uv[2]}, tex, Tint{1, 1, 1, 1}, "normal")
	c.Triangle([3]geom.Vec{quad[2], quad[3], quad[0]}, [3]geom.Vec{uv[2], uv[3], uv[0]}, tex, Tint{1, 1, 1, 1}, "normal")
	for y := 2; y < 14; y++ {
		for x := 2; x < 14; x++ {
			if v := c.Pix[4*(y*16+x)]; math.Abs(float64(v)-0.5) > 0.02 {
				t.Fatalf("pixel (%d, %d) = %.3f, want about 0.5", x, y, v)
			}
		}
	}
}

// Straight-alpha edges stay clean: a red sprite with soft edges has no dark fringe.
func TestNoDarkFringe(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 4, 1))
	img.SetNRGBA(0, 0, color.NRGBA{255, 0, 0, 255})
	img.SetNRGBA(1, 0, color.NRGBA{255, 0, 0, 255})
	img.SetNRGBA(2, 0, color.NRGBA{0, 0, 0, 0})
	img.SetNRGBA(3, 0, color.NRGBA{0, 0, 0, 0})
	tex := NewTexture(img)
	r, g, b, a := tex.Sample(0.5, 0.5, 0) // between texel 1 (red) and 2 (clear)
	if a < 0.4 || a > 0.6 || g != 0 || b != 0 || math.Abs(float64(r-a)) > 1e-6 {
		t.Fatalf("premultiplied sample (%.3f %.3f %.3f %.3f): the colour should stay red", r, g, b, a)
	}
}

func TestViewRoundTrip(t *testing.T) {
	v := Fit(-100, -20, 300, 400, 512, 256, 8)
	p := geom.Vec{X: 42, Y: -7}
	if q := v.World(v.Px(p)); q.Dist(p) > 1e-9 {
		t.Fatalf("view round trip %v -> %v", p, q)
	}
	// The box fits: its corners land inside the image.
	for _, c := range []geom.Vec{{X: -100, Y: -20}, {X: 300, Y: 400}} {
		q := v.Px(c)
		if q.X < 7.99 || q.X > 504.01 || q.Y < 7.99 || q.Y > 248.01 {
			t.Fatalf("corner %v -> %v is outside the margin", c, q)
		}
	}
}

// Names of points that lie together are spread out, inside the picture.
func TestLabelsDoNotOverlap(t *testing.T) {
	c := NewCanvas(300, 200)
	var ls []label
	for i := range 12 {
		ls = append(ls, label{geom.Vec{X: 150 + float64(i%3), Y: 100}, fmt.Sprintf("upper_arm_%d", i)})
	}
	ls = append(ls, label{geom.Vec{X: 299, Y: 1}, "corner"})
	spots := c.place(ls)
	var boxes []image.Rectangle
	for i, p := range spots {
		b := image.Rect(p.X-2, p.Y-1, p.X+TextWidth(ls[i].text)+2, p.Y+TextHeight+1)
		if !b.In(image.Rect(0, 0, c.W, c.H)) {
			t.Errorf("label %d runs out of the picture: %v", i, b)
		}
		for j, o := range boxes {
			if b.Overlaps(o) {
				t.Errorf("labels %d and %d overlap", j, i)
			}
		}
		boxes = append(boxes, b)
	}
	if spots[0] != image.Pt(154, 86) {
		t.Errorf("a label alone goes to the right above its point, not %v", spots[0])
	}
}

// What lies far away, or nowhere, draws nothing and breaks nothing; what reaches from far across
// the canvas still covers it.
func TestFarAway(t *testing.T) {
	tex := solid(4, 4, color.NRGBA{255, 255, 255, 255})
	uv := [3]geom.Vec{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 0, Y: 1}}
	white := [4]float64{1, 1, 1, 1}
	inf, nan := math.Inf(1), math.NaN()
	for _, far := range []geom.Vec{{X: 1e300, Y: 1e300}, {X: -1e300, Y: 5}, {X: 5, Y: -1e19}, {X: inf, Y: -inf}, {X: nan, Y: nan}, {X: 5, Y: nan}} {
		c := NewCanvas(20, 20)
		c.Triangle([3]geom.Vec{far, {X: far.X + 1, Y: far.Y}, {X: far.X, Y: far.Y + 1}}, uv, tex, Tint{1, 1, 1, 1}, "normal")
		c.Disc(far, 3, white)
		c.Ring(far, 3, 1, white)
		c.Blit(tex, far.X, far.Y, 1, 1)
		c.labels([]label{{far, "name"}})
		c.Line(far, geom.Vec{X: far.X + 2, Y: far.Y}, 2, white)
		for i, v := range c.Pix {
			if v != 0 {
				t.Fatalf("%v: value %d of the canvas is %g", far, i, v)
			}
		}
		// One corner there, the others here: no pixel may come out as anything but a colour.
		c.Triangle([3]geom.Vec{{X: 1, Y: 1}, {X: 9, Y: 1}, far}, uv, tex, Tint{1, 1, 1, 1}, "normal")
		c.Line(geom.Vec{X: 2, Y: 2}, far, 2, white)
		for i, v := range c.Pix {
			if !(v >= 0 && v <= 1.0001) {
				t.Fatalf("%v: value %d of the canvas is %g", far, i, v)
			}
		}
	}
	c := NewCanvas(20, 20)
	c.Triangle([3]geom.Vec{{X: -1e9, Y: -1e9}, {X: 3e9, Y: -1e9}, {X: -1e9, Y: 3e9}}, uv, tex, Tint{1, 1, 1, 1}, "normal")
	c2 := NewCanvas(20, 20)
	c2.Blit(tex, -1e6, -1e6, 1e6, 1)
	for y := range 20 {
		for x := range 20 {
			if c.Alpha(x, y) < 0.99 || c2.Alpha(x, y) < 0.99 {
				t.Fatalf("pixel (%d, %d): alpha %g and %g under pictures far larger than the canvas", x, y, c.Alpha(x, y), c2.Alpha(x, y))
			}
		}
	}
}

// A picture laid between pixels covers those it reaches into, and nothing past them.
func TestBlitEdges(t *testing.T) {
	tex := solid(10, 10, color.NRGBA{255, 255, 255, 255})
	for _, at := range []float64{-3.7, -0.4, 0, 2.3, 4.6} {
		c := NewCanvas(20, 20)
		c.Blit(tex, at, at, 1, 1)
		for i := range 20 {
			mid := float64(i) + 0.5
			in := mid > at && mid < at+10
			if a := c.Alpha(i, max(0, int(at)+2)); (a > 0) != in {
				t.Errorf("at %g: pixel %d has alpha %g, inside %v", at, i, a, in)
			}
		}
	}
}
