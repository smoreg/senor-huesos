// SPDX-License-Identifier: MIT OR Apache-2.0

package check

import (
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/ops"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// TestLocalChecks runs every check on a real project ($HUESOS_PROJECT, which it edits: give it
// a copy) after applying $HUESOS_OPS, and draws the frames with what was found marked into
// $HUESOS_CHECK_OUT (skipped without them; the projects are not part of this repository).
func TestLocalChecks(t *testing.T) {
	dir, opsFile, out := os.Getenv("HUESOS_PROJECT"), os.Getenv("HUESOS_OPS"), os.Getenv("HUESOS_CHECK_OUT")
	if dir == "" || out == "" {
		t.Skip("set HUESOS_PROJECT, HUESOS_OPS and HUESOS_CHECK_OUT")
	}
	p, err := project.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if opsFile != "" {
		raw, err := os.ReadFile(opsFile)
		if err != nil {
			t.Fatal(err)
		}
		var res *ops.Result
		if p, res, err = ops.Edit(p, filepath.Dir(opsFile), raw, ""); err != nil {
			t.Fatal(err)
		}
		t.Logf("ops: %d ms, notes %v", res.MS, res.Notes)
	}
	start := time.Now()
	r, err := Run(p, Options{Checks: All})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("checks in %v", time.Since(start))
	j, _ := json.MarshalIndent(r, "", " ")
	os.MkdirAll(out, 0o755)
	os.WriteFile(filepath.Join(out, "report.json"), j, 0o644)
	t.Logf("%s", j)
	// Frames with the findings marked.
	cv := p.Canvas()
	for _, a := range p.Sk.Anims {
		c := clipOf(p, a)
		minX, minY, maxX, maxY := 1e9, 1e9, -1e9, -1e9
		for _, ps := range c.poses {
			x0, y0, x1, y1, _ := ps.Bounds()
			minX, minY, maxX, maxY = min(minX, x0), min(minY, y0), max(maxX, x1), max(maxY, y1)
		}
		v := raster.Fit(minX, minY, maxX, maxY, 420, 420, 12)
		bg := [4]float64{0.78, 0.8, 0.82, 1}
		var cells []*raster.Canvas
		var caps []string
		for fi, ps := range c.poses {
			img, _ := raster.Render(ps, p, v, 420, 420, 2, &bg)
			for _, f := range r.Findings {
				if f.Anim != a.Name || f.At == nil || !inFrames(f.Frames, fi) {
					continue
				}
				// Mark this frame's own place: the worst one is only known for one frame.
				img.Ring(v.Px(cv.ToWorld(geom.Vec{X: f.At[0], Y: f.At[1]})), 10, 2, [4]float64{0.9, 0.1, 0.1, 1})
			}
			cells = append(cells, img)
			caps = append(caps, fmt.Sprintf("%s %d", a.Name, fi))
		}
		sheet := raster.Sheet(cells, caps, 4, bg)
		f, _ := os.Create(filepath.Join(out, a.Name+".png"))
		png.Encode(f, sheet.Image())
		f.Close()
		// Each gap up close: frame 0 beside the frames where it opens.
		for n, fd := range r.Findings {
			if fd.Anim != a.Name || (fd.Check != "gaps" && fd.Check != "mesh") || fd.At == nil {
				continue
			}
			w := cv.ToWorld(geom.Vec{X: fd.At[0], Y: fd.At[1]})
			zv := raster.Fit(w.X-40, w.Y-40, w.X+40, w.Y+40, 300, 300, 0)
			magenta := [4]float64{1, 0, 1, 1}
			frames := []int{0}
			for fi := range c.poses {
				if fi > 0 && inFrames(fd.Frames, fi) && len(frames) < 4 {
					frames = append(frames, fi)
				}
			}
			var zc []*raster.Canvas
			var zcap []string
			for _, fi := range frames {
				img, _ := raster.Render(c.poses[fi], p, zv, 300, 300, 2, &magenta)
				img.Ring(zv.Px(w), 5, 1.5, [4]float64{0, 1, 0, 1})
				zc = append(zc, img)
				zcap = append(zcap, fmt.Sprintf("%d: %s", fi, fd.Where))
			}
			zs := raster.Sheet(zc, zcap, 4, bg)
			f, _ := os.Create(filepath.Join(out, fmt.Sprintf("%s-%s%02d.png", a.Name, fd.Check, n)))
			png.Encode(f, zs.Image())
			f.Close()
		}
	}
	_ = pose.New
}

func inFrames(s string, fi int) bool {
	for _, part := range splitComma(s) {
		var a, b int
		if n, _ := fmt.Sscanf(part, "%d-%d", &a, &b); n == 2 {
			if fi >= a && fi <= b {
				return true
			}
		} else if n, _ := fmt.Sscanf(part, "%d", &a); n == 1 && a == fi {
			return true
		}
	}
	return false
}

func splitComma(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			if i > start {
				out = append(out, s[start:i])
			}
			start = i + 1
		}
	}
	return out
}
