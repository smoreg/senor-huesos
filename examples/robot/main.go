// SPDX-License-Identifier: MIT OR Apache-2.0

// Command robot draws the parts of a small robot and writes the ops that rig it and make it walk:
// something to try huesos on.
//
//	go run ./examples/robot demo
//
// fills demo with parts/*.png, rig.json and walk.json. The parts are drawn on one canvas, each
// where it belongs, the way an artist hands over a cut-out figure.
package main

import (
	"embed"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

//go:embed rig.json walk.json
var opsFiles embed.FS

// Width and Height are the canvas; the figure stands on (Width/2, Ground).
const (
	Width, Height = 600, 800
	Ground        = 740
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: robot FOLDER")
		os.Exit(2)
	}
	if err := Write(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "robot:", err)
		os.Exit(1)
	}
}

// Write fills a folder with the parts and the ops.
func Write(dir string) error {
	if err := os.MkdirAll(filepath.Join(dir, "parts"), 0o755); err != nil {
		return err
	}
	for name, img := range Parts() {
		f, err := os.Create(filepath.Join(dir, "parts", name+".png"))
		if err != nil {
			return err
		}
		if err := png.Encode(f, img); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	for _, name := range []string{"rig.json", "walk.json"} {
		data, err := opsFiles.ReadFile(name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// ---- shapes: how far a point lies outside one, negative inside ----------------------------------

type point struct{ x, y float64 }

type shape func(p point) float64

func circle(x, y, r float64) shape {
	return func(p point) float64 { return math.Hypot(p.x-x, p.y-y) - r }
}

// box is a rounded box from one corner to the other.
func box(x0, y0, x1, y1, r float64) shape {
	cx, cy, hw, hh := (x0+x1)/2, (y0+y1)/2, (x1-x0)/2-r, (y1-y0)/2-r
	return func(p point) float64 {
		dx, dy := math.Abs(p.x-cx)-hw, math.Abs(p.y-cy)-hh
		return math.Hypot(math.Max(dx, 0), math.Max(dy, 0)) + math.Min(math.Max(dx, dy), 0) - r
	}
}

// hose is a tube of radius r through points.
func hose(r float64, pts ...point) shape {
	return func(p point) float64 {
		d := math.Inf(1)
		for i := 1; i < len(pts); i++ {
			a, b := pts[i-1], pts[i]
			abx, aby := b.x-a.x, b.y-a.y
			t := ((p.x-a.x)*abx + (p.y-a.y)*aby) / (abx*abx + aby*aby)
			t = math.Max(0, math.Min(1, t))
			d = math.Min(d, math.Hypot(p.x-a.x-t*abx, p.y-a.y-t*aby))
		}
		return d - r
	}
}

func join(shapes ...shape) shape {
	return func(p point) float64 {
		d := math.Inf(1)
		for _, s := range shapes {
			d = math.Min(d, s(p))
		}
		return d
	}
}

func shifted(dx, dy float64, s shape) shape {
	return func(p point) float64 { return s(point{p.x - dx, p.y - dy}) }
}

// ---- paint ----------------------------------------------------------------------------------

type rgb struct{ r, g, b float64 }

func hex(v int) rgb {
	return rgb{float64(v >> 16 & 255), float64(v >> 8 & 255), float64(v & 255)}
}

func (c rgb) mix(d rgb, k float64) rgb {
	return rgb{c.r + (d.r-c.r)*k, c.g + (d.g-c.g)*k, c.b + (d.b-c.b)*k}
}

var (
	line   = hex(0x262a41)
	shell  = hex(0x41b3a3)
	cream  = hex(0xf3ead7)
	rubber = hex(0x66739b)
	orange = hex(0xf2894a)
	glass  = hex(0x1f2b47)
	glow   = hex(0x8ff0ff)
	red    = hex(0xff6a55)
	yellow = hex(0xffd166)
)

const outline = 5.0

// layer is a shape in one colour; edged ones have an outline and a shaded side.
type layer struct {
	s     shape
	c     rgb
	edged bool
}

// paint draws layers over each other. far darkens them: a limb on the other side of the body.
func paint(far bool, layers ...layer) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, Width, Height))
	for y := range Height {
		for x := range Width {
			p := point{float64(x) + 0.5, float64(y) + 0.5}
			var c rgb
			alpha := 0.0
			for _, l := range layers {
				d := l.s(p)
				cover := clamp(0.5 - d)
				if cover == 0 {
					continue
				}
				col := l.c
				if l.edged {
					// The light comes from the upper right: a shade along the other side.
					shade := clamp(0.5 + l.s(point{p.x - 9, p.y + 7}) + outline)
					col = col.mix(line, 0.28*shade).mix(line, clamp(0.5+d+outline))
				}
				c = c.mix(col, cover)
				if alpha == 0 {
					c = col
				}
				alpha = cover + alpha*(1-cover)
			}
			if alpha == 0 {
				continue
			}
			if far {
				c = c.mix(line, 0.35)
			}
			img.SetNRGBA(x, y, color.NRGBA{uint8(c.r + 0.5), uint8(c.g + 0.5), uint8(c.b + 0.5), uint8(255*alpha + 0.5)})
		}
	}
	return img
}

func clamp(v float64) float64 { return math.Max(0, math.Min(1, v)) }

// Parts are the pictures of the robot by name. It looks to the right; its far limbs stand a
// little behind the near ones.
func Parts() map[string]*image.NRGBA {
	arm := hose(15, point{300, 330}, point{286, 412}, point{312, 486})
	hand := join(circle(317, 503, 18), hose(7, point{320, 514}, point{326, 534}, point{338, 542}), hose(7, point{328, 506}, point{344, 516}, point{350, 530}))
	leg := hose(18, point{300, 468}, point{310, 592}, point{298, 700})
	boot := join(box(274, 682, 324, 732, 15), box(270, 706, 354, Ground, 15))
	const ax, ay, lx, ly = 24, -4, 26, -6 // how far the far arm and leg stand off
	return map[string]*image.NRGBA{
		"body": paint(false,
			layer{box(236, 298, 364, 484, 48), shell, true},
			layer{box(268, 372, 344, 432, 16), cream, true},
			layer{circle(330, 340, 9), yellow, false},
			layer{hose(2.5, point{284, 392}, point{326, 392}), line, false},
			layer{hose(2.5, point{284, 408}, point{312, 408}), line, false}),
		"head": paint(false,
			layer{box(282, 262, 322, 316, 10), rubber, true},
			layer{box(236, 176, 372, 284, 40), cream, true},
			layer{box(292, 202, 380, 256, 24), glass, true},
			layer{circle(352, 228, 9), glow, false},
			layer{circle(318, 228, 9), glow, false}),
		"antenna":   paint(false, layer{hose(5, point{282, 194}, point{264, 128}), rubber, true}, layer{circle(262, 120, 15), red, true}),
		"arm_near":  paint(false, layer{arm, rubber, true}),
		"hand_near": paint(false, layer{hand, orange, true}),
		"leg_near":  paint(false, layer{leg, rubber, true}),
		"boot_near": paint(false, layer{boot, orange, true}),
		"arm_far":   paint(true, layer{shifted(ax, ay, arm), rubber, true}),
		"hand_far":  paint(true, layer{shifted(ax, ay, hand), orange, true}),
		"leg_far":   paint(true, layer{shifted(lx, ly, leg), rubber, true}),
		"boot_far":  paint(true, layer{shifted(lx, ly, boot), orange, true}),
	}
}
