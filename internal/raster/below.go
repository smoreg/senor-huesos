// SPDX-License-Identifier: MIT OR Apache-2.0

package raster

import (
	"math"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/pose"
)

// belowSide is the longest side of the picture Below looks at, px: a part blown up is drawn smaller.
const belowSide = 2048

// Below tells how far under a line (world y) the visible pixels of a drawn slot reach, and the
// lowest of them. A slot whose vertices stay within free of the line is not looked at.
func Below(ps *pose.Pose, images Images, d pose.Drawable, line, free float64) (float64, geom.Vec) {
	lo, hi := math.Inf(1), math.Inf(-1) // x
	low, top := math.Inf(1), math.Inf(-1)
	for _, q := range d.Positions {
		lo, hi = math.Min(lo, q.X), math.Max(hi, q.X)
		low, top = math.Min(low, q.Y), math.Max(top, q.Y)
	}
	if !(line-low > free) || !near(d.Positions...) {
		return 0, geom.Vec{}
	}
	top = math.Min(top, line)
	s := math.Min(0.5, belowSide/math.Max(hi-lo, top-low))
	alone := *ps
	alone.Attachment = make([]string, len(ps.Attachment))
	alone.Attachment[d.Slot] = ps.Attachment[d.Slot]
	w, h := int(math.Ceil((hi-lo)*s))+2, int(math.Ceil((top-low)*s))+2
	cv, _ := Render(&alone, images, View{S: s, OX: 1 - lo*s, OY: top * s}, w, h, 1, nil)
	for y := h - 1; y >= 0; y-- {
		for x := range w {
			if cv.Alpha(x, y) > 0.5 {
				deep := line - top + (float64(y)+1)/s
				return deep, geom.Vec{X: (float64(x)-0.5)/s + lo, Y: line - deep}
			}
		}
	}
	return 0, geom.Vec{}
}

// Sunk tells for every slot how far under a line (world y) a pose draws it.
func Sunk(ps *pose.Pose, images Images, line float64) []float64 {
	out := make([]float64, len(ps.Sk.Slots))
	for _, d := range ps.Drawables() {
		out[d.Slot], _ = Below(ps, images, d, line, 0)
	}
	return out
}
