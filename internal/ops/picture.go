// SPDX-License-Identifier: MIT OR Apache-2.0

package ops

import (
	"fmt"
	"image"
	"image/draw"
	"math"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
)

// picture is an attachment's image as it lies in a pose: triangles in the world with their
// image pixel positions.
type picture struct {
	img  *image.NRGBA
	pos  []geom.Vec // world
	px   []geom.Vec // image px
	tris []int
}

func toNRGBA(img image.Image) *image.NRGBA {
	if n, ok := img.(*image.NRGBA); ok && n.Bounds().Min == (image.Point{}) {
		return n
	}
	b := img.Bounds()
	n := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(n, n.Bounds(), img, b.Min, draw.Src)
	return n
}

// picture returns the image of attachment a of slot si as it lies in pose p.
func (c *Ctx) picture(p *pose.Pose, si int, a *model.Attachment) (*picture, error) {
	img, err := c.loadImage(c.P.ImagePath(a.Image()))
	if err != nil {
		return nil, fmt.Errorf("image of %s: %w", a.Name, err)
	}
	w, h := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
	pic := &picture{img: img, pos: p.WorldVertices(si, a)}
	if a.Type == model.Region {
		pic.px = []geom.Vec{{X: 0, Y: 0}, {X: w, Y: 0}, {X: w, Y: h}, {X: 0, Y: h}}
		pic.tris = []int{0, 1, 2, 2, 3, 0}
	} else {
		pic.px = make([]geom.Vec, len(a.UVs)/2)
		for k := range pic.px {
			pic.px[k] = geom.Vec{X: a.UVs[2*k] * w, Y: a.UVs[2*k+1] * h}
		}
		pic.tris = a.Triangles
	}
	return pic, nil
}

// bary returns the barycentric coordinates of q in triangle (a, b, c); ok is false for a
// degenerate triangle.
func bary(q, a, b, c geom.Vec) (l1, l2, l3 float64, ok bool) {
	d := (b.Y-c.Y)*(a.X-c.X) + (c.X-b.X)*(a.Y-c.Y)
	if math.Abs(d) < 1e-12 {
		return 0, 0, 0, false
	}
	l1 = ((b.Y-c.Y)*(q.X-c.X) + (c.X-b.X)*(q.Y-c.Y)) / d
	l2 = ((c.Y-a.Y)*(q.X-c.X) + (a.X-c.X)*(q.Y-c.Y)) / d
	return l1, l2, 1 - l1 - l2, true
}

// worldOf maps an image pixel position to the world through the triangle holding it in the
// image (the nearest triangle, extended, when none does).
func (p *picture) worldOf(q geom.Vec) geom.Vec {
	best, bd := -1, math.Inf(1)
	var bl [3]float64
	for t := 0; t+2 < len(p.tris); t += 3 {
		i, j, k := p.tris[t], p.tris[t+1], p.tris[t+2]
		l1, l2, l3, ok := bary(q, p.px[i], p.px[j], p.px[k])
		if !ok {
			continue
		}
		d := 0.0
		if l1 < 0 || l2 < 0 || l3 < 0 {
			d = math.Min(segDist(q, p.px[i], p.px[j]), math.Min(segDist(q, p.px[j], p.px[k]), segDist(q, p.px[k], p.px[i])))
		}
		if d < bd {
			best, bd, bl = t, d, [3]float64{l1, l2, l3}
			if d == 0 {
				break
			}
		}
	}
	if best < 0 {
		return geom.Vec{}
	}
	i, j, k := p.tris[best], p.tris[best+1], p.tris[best+2]
	return p.pos[i].Scale(bl[0]).Add(p.pos[j].Scale(bl[1])).Add(p.pos[k].Scale(bl[2]))
}

// alphaAt returns the image's alpha under a world point (0 off the picture).
func (p *picture) alphaAt(w geom.Vec) uint8 {
	b := p.img.Bounds()
	for t := 0; t+2 < len(p.tris); t += 3 {
		i, j, k := p.tris[t], p.tris[t+1], p.tris[t+2]
		l1, l2, l3, ok := bary(w, p.pos[i], p.pos[j], p.pos[k])
		if !ok || l1 < -1e-9 || l2 < -1e-9 || l3 < -1e-9 {
			continue
		}
		q := p.px[i].Scale(l1).Add(p.px[j].Scale(l2)).Add(p.px[k].Scale(l3))
		x := min(max(int(math.Floor(q.X)), 0), b.Dx()-1)
		y := min(max(int(math.Floor(q.Y)), 0), b.Dy()-1)
		return p.img.Pix[y*p.img.Stride+4*x+3]
	}
	return 0
}
