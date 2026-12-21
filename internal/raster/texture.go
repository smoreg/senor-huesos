// SPDX-License-Identifier: MIT OR Apache-2.0

// Package raster draws skeletons in software: textured triangles with mipmapped bilinear
// sampling, supersampled edges, blend modes, and overlays (lines, discs, text) on top.
package raster

import (
	"image"
	"image/color"
	"math"

	"github.com/smoreg/senor-huesos/internal/geom"
)

// Texture is an image in premultiplied RGBA floats (0..1) with a mip chain.
type Texture struct {
	W, H   int
	levels []level
}

type level struct {
	w, h int
	pix  []float32 // premultiplied RGBA
}

// NewTexture converts an image (straight or premultiplied alpha, as the image type says).
func NewTexture(img image.Image) *Texture {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	l := level{w, h, make([]float32, 4*w*h)}
	if n, ok := img.(*image.NRGBA); ok { // the usual PNG: straight alpha, 8 bits
		for y := range h {
			row := n.Pix[(y)*n.Stride : (y)*n.Stride+4*w]
			for x := range w {
				a := float32(row[4*x+3]) / 255
				i := 4 * (y*w + x)
				l.pix[i] = float32(row[4*x]) / 255 * a
				l.pix[i+1] = float32(row[4*x+1]) / 255 * a
				l.pix[i+2] = float32(row[4*x+2]) / 255 * a
				l.pix[i+3] = a
			}
		}
	} else {
		for y := range h {
			for x := range w {
				r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA() // premultiplied 16-bit
				i := 4 * (y*w + x)
				l.pix[i] = float32(r) / 65535
				l.pix[i+1] = float32(g) / 65535
				l.pix[i+2] = float32(bl) / 65535
				l.pix[i+3] = float32(a) / 65535
			}
		}
	}
	t := &Texture{W: w, H: h, levels: []level{l}}
	for l.w > 1 || l.h > 1 {
		l = halve(l)
		t.levels = append(t.levels, l)
	}
	return t
}

// halve box-filters a level to half size (odd edges clamp).
func halve(src level) level {
	w, h := max(1, (src.w+1)/2), max(1, (src.h+1)/2)
	dst := level{w, h, make([]float32, 4*w*h)}
	for y := range h {
		y0, y1 := min(2*y, src.h-1), min(2*y+1, src.h-1)
		for x := range w {
			x0, x1 := min(2*x, src.w-1), min(2*x+1, src.w-1)
			for c := range 4 {
				s := src.pix[4*(y0*src.w+x0)+c] + src.pix[4*(y0*src.w+x1)+c] + src.pix[4*(y1*src.w+x0)+c] + src.pix[4*(y1*src.w+x1)+c]
				dst.pix[4*(y*w+x)+c] = s / 4
			}
		}
	}
	return dst
}

// texel returns a premultiplied texel; outside the image it is transparent.
func (l *level) texel(x, y int) (r, g, b, a float32) {
	if x < 0 || y < 0 || x >= l.w || y >= l.h {
		return 0, 0, 0, 0
	}
	i := 4 * (y*l.w + x)
	return l.pix[i], l.pix[i+1], l.pix[i+2], l.pix[i+3]
}

func (l *level) bilinear(u, v float64) (r, g, b, a float32) {
	x := u*float64(l.w) - 0.5
	y := v*float64(l.h) - 0.5
	x0, y0 := int(math.Floor(x)), int(math.Floor(y))
	fx, fy := float32(x-float64(x0)), float32(y-float64(y0))
	r00, g00, b00, a00 := l.texel(x0, y0)
	r10, g10, b10, a10 := l.texel(x0+1, y0)
	r01, g01, b01, a01 := l.texel(x0, y0+1)
	r11, g11, b11, a11 := l.texel(x0+1, y0+1)
	w00, w10, w01, w11 := (1-fx)*(1-fy), fx*(1-fy), (1-fx)*fy, fx*fy
	return r00*w00 + r10*w10 + r01*w01 + r11*w11,
		g00*w00 + g10*w10 + g01*w01 + g11*w11,
		b00*w00 + b10*w10 + b01*w01 + b11*w11,
		a00*w00 + a10*w10 + a01*w01 + a11*w11
}

// Sample returns the premultiplied colour at (u, v) (0..1, v down) at level of detail lod
// (0 = full size; each step halves), blending the two nearest levels.
func (t *Texture) Sample(u, v, lod float64) (r, g, b, a float32) {
	if lod <= 0 {
		return t.levels[0].bilinear(u, v)
	}
	maxL := float64(len(t.levels) - 1)
	if lod >= maxL {
		return t.levels[len(t.levels)-1].bilinear(u, v)
	}
	i := int(lod)
	f := float32(lod - float64(i))
	r0, g0, b0, a0 := t.levels[i].bilinear(u, v)
	r1, g1, b1, a1 := t.levels[i+1].bilinear(u, v)
	return r0 + (r1-r0)*f, g0 + (g1-g0)*f, b0 + (b1-b0)*f, a0 + (a1-a0)*f
}

// Reduced is the texture at about the size it has on a canvas where scale canvas pixels span one
// of its own: one level, quick to sample when nothing is drawn much larger than that.
func (t *Texture) Reduced(scale float64) *Texture {
	i := 0
	if scale > 0 && scale < 1 {
		i = min(int(math.Round(math.Log2(1/scale))), len(t.levels)-1)
	}
	l := t.levels[i]
	return &Texture{W: l.w, H: l.h, levels: []level{l}}
}

// AlphaAt returns the alpha of the full-size texel at pixel (x, y).
func (t *Texture) AlphaAt(x, y int) float32 {
	_, _, _, a := t.levels[0].texel(x, y)
	return a
}

// Canvas is an image being drawn: premultiplied RGBA floats.
type Canvas struct {
	W, H int
	Pix  []float32
}

// NewCanvas returns a transparent canvas.
func NewCanvas(w, h int) *Canvas { return &Canvas{W: w, H: h, Pix: make([]float32, 4*w*h)} }

// Fill paints the whole canvas with a straight-alpha colour.
func (c *Canvas) Fill(col [4]float64) {
	r, g, b, a := float32(col[0]*col[3]), float32(col[1]*col[3]), float32(col[2]*col[3]), float32(col[3])
	for i := 0; i < len(c.Pix); i += 4 {
		c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = r, g, b, a
	}
}

// Checker paints a checkerboard (for showing transparency).
func (c *Canvas) Checker(size int, a, b [4]float64) {
	for y := range c.H {
		for x := range c.W {
			col := a
			if (x/size+y/size)%2 == 1 {
				col = b
			}
			i := 4 * (y*c.W + x)
			c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = float32(col[0]*col[3]), float32(col[1]*col[3]), float32(col[2]*col[3]), float32(col[3])
		}
	}
}

// Downsample box-filters the canvas by an integer factor.
func (c *Canvas) Downsample(f int) *Canvas {
	if f <= 1 {
		return c
	}
	w, h := c.W/f, c.H/f
	out := NewCanvas(w, h)
	inv := 1 / float32(f*f)
	for y := range h {
		for x := range w {
			var s [4]float32
			for dy := range f {
				row := (y*f + dy) * c.W
				for dx := range f {
					i := 4 * (row + x*f + dx)
					s[0] += c.Pix[i]
					s[1] += c.Pix[i+1]
					s[2] += c.Pix[i+2]
					s[3] += c.Pix[i+3]
				}
			}
			o := 4 * (y*w + x)
			out.Pix[o], out.Pix[o+1], out.Pix[o+2], out.Pix[o+3] = s[0]*inv, s[1]*inv, s[2]*inv, s[3]*inv
		}
	}
	return out
}

// Image converts the canvas to a straight-alpha image.
func (c *Canvas) Image() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, c.W, c.H))
	for i := 0; i < len(c.Pix); i += 4 {
		a := c.Pix[i+3]
		if a <= 0 {
			continue
		}
		if a > 1 {
			a = 1
		}
		to8 := func(v float32) uint8 {
			v /= a
			if v <= 0 {
				return 0
			}
			if v >= 1 {
				return 255
			}
			return uint8(v*255 + 0.5)
		}
		img.Pix[i], img.Pix[i+1], img.Pix[i+2] = to8(c.Pix[i]), to8(c.Pix[i+1]), to8(c.Pix[i+2])
		img.Pix[i+3] = uint8(a*255 + 0.5)
	}
	return img
}

// FromImage makes a canvas from an image.
func FromImage(img image.Image) *Canvas {
	b := img.Bounds()
	c := NewCanvas(b.Dx(), b.Dy())
	for y := range c.H {
		for x := range c.W {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := 4 * (y*c.W + x)
			c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = float32(r)/65535, float32(g)/65535, float32(bl)/65535, float32(a)/65535
		}
	}
	return c
}

// Blit draws src over the canvas at (x, y), scaled by s (mip-sampled), with opacity alpha.
func (c *Canvas) Blit(src *Texture, x, y, s, alpha float64) {
	w, h := float64(src.W)*s, float64(src.H)*s
	lod := 0.0
	if s < 1 {
		lod = math.Log2(1 / s)
	}
	for py := max(0, geom.Floor(y)); py < min(c.H, geom.Ceil(y+h)); py++ {
		for px := max(0, geom.Floor(x)); px < min(c.W, geom.Ceil(x+w)); px++ {
			u, v := (float64(px)+0.5-x)/w, (float64(py)+0.5-y)/h
			if u < 0 || v < 0 || u > 1 || v > 1 {
				continue
			}
			r, g, b, a := src.Sample(u, v, lod)
			c.over(px, py, r*float32(alpha), g*float32(alpha), b*float32(alpha), a*float32(alpha))
		}
	}
}

// over composites a premultiplied colour over pixel (x, y).
func (c *Canvas) over(x, y int, r, g, b, a float32) {
	i := 4 * (y*c.W + x)
	k := 1 - a
	c.Pix[i] = r + c.Pix[i]*k
	c.Pix[i+1] = g + c.Pix[i+1]*k
	c.Pix[i+2] = b + c.Pix[i+2]*k
	c.Pix[i+3] = a + c.Pix[i+3]*k
}

// blend composites a premultiplied colour with a blend mode.
func (c *Canvas) blend(i int, r, g, b, a float32, mode string) {
	p := c.Pix[i : i+4 : i+4]
	switch mode {
	case "additive":
		p[0] = min(1, p[0]+r)
		p[1] = min(1, p[1]+g)
		p[2] = min(1, p[2]+b)
		p[3] = min(1, p[3]+a*(1-p[3]))
	case "multiply":
		p[0] = r*p[0] + r*(1-p[3]) + p[0]*(1-a)
		p[1] = g*p[1] + g*(1-p[3]) + p[1]*(1-a)
		p[2] = b*p[2] + b*(1-p[3]) + p[2]*(1-a)
		p[3] = a + p[3]*(1-a)
	case "screen":
		p[0] = r + p[0] - r*p[0]
		p[1] = g + p[1] - g*p[1]
		p[2] = b + p[2] - b*p[2]
		p[3] = a + p[3]*(1-a)
	default:
		k := 1 - a
		p[0] = r + p[0]*k
		p[1] = g + p[1]*k
		p[2] = b + p[2]*k
		p[3] = a + p[3]*k
	}
}

// Alpha returns the alpha of pixel (x, y).
func (c *Canvas) Alpha(x, y int) float32 { return c.Pix[4*(y*c.W+x)+3] }

// RGBA returns pixel (x, y) as a straight-alpha colour.
func (c *Canvas) RGBA(x, y int) color.NRGBA {
	i := 4 * (y*c.W + x)
	a := c.Pix[i+3]
	if a <= 0 {
		return color.NRGBA{}
	}
	f := func(v float32) uint8 { return uint8(math.Min(255, math.Max(0, float64(v/a*255+0.5)))) }
	return color.NRGBA{f(c.Pix[i]), f(c.Pix[i+1]), f(c.Pix[i+2]), uint8(math.Min(255, float64(a*255+0.5)))}
}
