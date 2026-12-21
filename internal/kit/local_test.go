// SPDX-License-Identifier: MIT OR Apache-2.0

package kit

import (
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// TestLocalKit builds a rig from a real kit ($HUESOS_KIT) into $HUESOS_KIT_OUT and renders it
// (skipped without them; the kits are not part of this repository).
func TestLocalKit(t *testing.T) {
	src, out := os.Getenv("HUESOS_KIT"), os.Getenv("HUESOS_KIT_OUT")
	if src == "" || out == "" {
		t.Skip("set HUESOS_KIT and HUESOS_KIT_OUT")
	}
	k, err := Read("", src)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(out, fmt.Sprintf("run-%d", time.Now().Unix()))
	start := time.Now()
	rig, err := Build(k, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.Write(dir); err != nil {
		t.Fatal(err)
	}
	p, rep := rig.Project, rig.Report
	if _, err := p.Save("new from kit", nil); err != nil {
		t.Fatal(err)
	}
	t.Logf("built in %v into %s", time.Since(start), dir)
	j, _ := json.MarshalIndent(rep, "", " ")
	os.WriteFile(filepath.Join(dir, "report.json"), j, 0o644)
	ps := pose.New(p.Sk)
	cv := p.Canvas()
	// Frame the figure as on the canvas.
	minX, minY, maxX, maxY, _ := ps.Bounds()
	v := raster.Fit(minX, minY, maxX, maxY, 900, 900, 20)
	bg := [4]float64{0.78, 0.8, 0.82, 1}
	c, missing := raster.Render(ps, p, v, 900, 900, 2, &bg)
	if len(missing) > 0 {
		t.Fatalf("missing %v", missing)
	}
	raster.DrawMesh(c, ps, v, -1)
	raster.DrawBones(c, ps, v, raster.BoneOptions{Labels: true})
	save(t, filepath.Join(dir, "setup_mesh.png"), c)
	plain, _ := raster.Render(ps, p, v, 900, 900, 2, &bg)
	save(t, filepath.Join(dir, "setup.png"), plain)
	// The reference drawn at the same view, and the difference.
	ref := p.Meta.Refs["setup"]
	img, err := project.LoadPNG(filepath.Join(dir, ref.Image))
	if err != nil {
		t.Fatal(err)
	}
	tex := raster.NewTexture(img)
	rc := raster.NewCanvas(900, 900)
	rc.Fill(bg)
	tl := v.Px(cv.ToWorld(geom.Vec{X: ref.Offset[0], Y: ref.Offset[1]}))
	rc.Blit(tex, tl.X, tl.Y, v.S, 1)
	save(t, filepath.Join(dir, "reference.png"), rc)
}

func save(t *testing.T, path string, c *raster.Canvas) {
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, c.Image()); err != nil {
		t.Fatal(err)
	}
}

// TestLocalKitBends renders bends of the last built rig (see TestLocalKit).
func TestLocalKitBends(t *testing.T) {
	out := os.Getenv("HUESOS_KIT_OUT")
	if out == "" {
		t.Skip("set HUESOS_KIT_OUT")
	}
	runs, _ := filepath.Glob(filepath.Join(out, "run-*"))
	if len(runs) == 0 {
		t.Skip("no run")
	}
	dir := runs[len(runs)-1]
	p, err := project.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	sk := p.Sk
	bends := []map[string]float64{
		{},
		{"forearm_near": 60, "forearm_far": -60},
		{"upper_arm_near": 45, "upper_arm_far": -45},
		{"upper_arm_near": -50, "forearm_near": -40},
		{"thigh_near": 25, "thigh_far": -25},
		{"torso": 15},
		{"torso": -15, "head": 20},
		{"shin_near": 40, "shin_far": -40},
	}
	ps := pose.New(sk)
	minX, minY, maxX, maxY, _ := ps.Bounds()
	v := raster.Fit(minX, minY, maxX, maxY, 420, 420, 10)
	bg := [4]float64{0.78, 0.8, 0.82, 1}
	var cells []*raster.Canvas
	var caps []string
	for _, b := range bends {
		q := &pose.Pose{Sk: sk}
		q.Reset()
		label := ""
		for n, d := range b {
			i := sk.BoneIndex(n)
			if i < 0 {
				t.Fatalf("no bone %s", n)
			}
			q.Local[i].Rotation += d
			label += fmt.Sprintf("%s %+.0f ", n, d)
		}
		q.UpdateWorld()
		c, _ := raster.Render(q, p, v, 420, 420, 2, &bg)
		cells = append(cells, c)
		if label == "" {
			label = "setup"
		}
		caps = append(caps, label)
	}
	save(t, filepath.Join(dir, "bends.png"), raster.Sheet(cells, caps, 4, [4]float64{0.15, 0.15, 0.15, 1}))
}
