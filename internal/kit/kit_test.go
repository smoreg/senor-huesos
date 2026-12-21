// SPDX-License-Identifier: MIT OR Apache-2.0

package kit

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// A synthetic kit: a figure of capsules and discs on a 640 x 640 canvas.
var synthJoints = map[string][2]float64{
	"neck": {320, 200}, "waist": {322, 330},
	"shoulder_near": {360, 215}, "elbow_near": {420, 270}, "wrist_near": {470, 320},
	"shoulder_far": {280, 215}, "elbow_far": {220, 265}, "wrist_far": {170, 300},
	"hip_near": {350, 360}, "knee_near": {370, 450}, "ankle_near": {360, 540},
	"hip_far": {290, 360}, "knee_far": {265, 450}, "ankle_far": {280, 540},
}

func capsule(img *image.NRGBA, a, b geom.Vec, r float64, c color.NRGBA) {
	bd := img.Bounds()
	for y := 0; y < bd.Dy(); y++ {
		for x := 0; x < bd.Dx(); x++ {
			p := geom.Vec{X: float64(x) + 0.5, Y: float64(y) + 0.5}
			d := b.Sub(a)
			t := math.Max(0, math.Min(1, p.Sub(a).Dot(d)/d.Dot(d)))
			dist := p.Dist(a.Add(d.Scale(t)))
			if cov := r + 0.5 - dist; cov > 0 {
				k := math.Min(1, cov)
				// Stripes along the limb, so stretching shows in the colour.
				s := uint8(40 * math.Sin(t*20))
				img.SetNRGBA(x, y, color.NRGBA{c.R - s, c.G, c.B, uint8(255 * k)})
			}
		}
	}
}

func writeSynthKit(t *testing.T, dir string) map[string]*image.NRGBA {
	J := func(n string) geom.Vec { return geom.Vec{X: synthJoints[n][0], Y: synthJoints[n][1]} }
	type spec struct {
		name string
		a, b geom.Vec
		r    float64
		c    color.NRGBA
	}
	specs := []spec{
		{"trouser_far", J("hip_far"), J("ankle_far"), 22, color.NRGBA{120, 60, 60, 255}},
		{"boot_far", J("ankle_far"), J("ankle_far").Add(geom.Vec{X: -30, Y: 8}), 16, color.NRGBA{60, 40, 30, 255}},
		{"sleeve_far", J("shoulder_far"), J("wrist_far"), 18, color.NRGBA{60, 120, 60, 255}},
		{"hand_open", J("wrist_far"), J("wrist_far").Add(geom.Vec{X: -30, Y: 10}), 12, color.NRGBA{230, 190, 160, 255}},
		{"pelvis", J("hip_far"), J("hip_near"), 34, color.NRGBA{100, 100, 140, 255}},
		{"torso", J("waist"), J("neck"), 60, color.NRGBA{80, 80, 160, 255}},
		{"helmet", J("neck").Add(geom.Vec{Y: -45}), J("neck").Add(geom.Vec{Y: -46}), 40, color.NRGBA{180, 180, 190, 255}},
		{"trouser_near", J("hip_near"), J("ankle_near"), 22, color.NRGBA{150, 70, 70, 255}},
		{"boot_near", J("ankle_near"), J("ankle_near").Add(geom.Vec{X: 30, Y: 8}), 16, color.NRGBA{70, 50, 40, 255}},
		{"sleeve_near", J("shoulder_near"), J("wrist_near"), 18, color.NRGBA{70, 150, 70, 255}},
		{"bracer_near", J("elbow_near").Add(geom.Vec{X: 20, Y: 20}), J("wrist_near"), 21, color.NRGBA{200, 200, 90, 255}},
		{"hand_near", J("wrist_near"), J("wrist_near").Add(geom.Vec{X: 30, Y: 25}), 12, color.NRGBA{240, 200, 170, 255}},
	}
	imgs := map[string]*image.NRGBA{}
	kit := map[string]any{"canvas": []float64{640, 640}, "root_px": []float64{320, 560}, "y_axis": "down", "joints": synthJoints}
	var order []string
	parts := map[string]any{}
	// The bends: the drawn limbs are not straight, so the capsules follow the joints.
	for _, s := range specs {
		img := image.NewNRGBA(image.Rect(0, 0, 640, 640))
		switch s.name {
		case "trouser_far", "trouser_near":
			side := s.name[len("trouser_"):]
			capsule(img, J("hip_"+side), J("knee_"+side), s.r, s.c)
			capsule(img, J("knee_"+side), J("ankle_"+side), s.r, s.c)
		case "sleeve_far", "sleeve_near":
			side := s.name[len("sleeve_"):]
			capsule(img, J("shoulder_"+side), J("elbow_"+side), s.r, s.c)
			capsule(img, J("elbow_"+side), J("wrist_"+side), s.r, s.c)
		default:
			capsule(img, s.a, s.b, s.r, s.c)
		}
		f, _ := os.Create(filepath.Join(dir, s.name+".png"))
		png.Encode(f, img)
		f.Close()
		imgs[s.name] = img
		order = append(order, s.name)
		parts[s.name] = map[string]any{"file": s.name + ".png"}
	}
	kit["order"], kit["parts"] = order, parts
	data, _ := json.Marshal(kit)
	os.WriteFile(filepath.Join(dir, "joints.json"), data, 0o644)
	return imgs
}

func TestBuildSyntheticKit(t *testing.T) {
	src := t.TempDir()
	imgs := writeSynthKit(t, src)
	k, err := Read("", src)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "hero")
	rig, err := Build(k, Options{Spacing: 12})
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.Write(dir); err != nil {
		t.Fatal(err)
	}
	p, rep := rig.Project, rig.Report
	if len(rep.Bones) != 16 || len(rep.IK) != 2 {
		t.Fatalf("bones %v, IK %v", rep.Bones, rep.IK)
	}
	if _, err := p.Save("new", nil); err != nil {
		t.Fatal(err)
	}
	// The setup pose redraws the kit: compare with the parts composited in order.
	want := raster.NewCanvas(640, 640)
	for _, n := range k.Order {
		want.Over(raster.FromImage(imgs[n]), 1)
	}
	v := raster.View{S: 1, OX: 320, OY: 560}
	got, missing := raster.Render(pose.New(p.Sk), p, v, 640, 640, 1, nil)
	if len(missing) > 0 {
		t.Fatalf("missing %v", missing)
	}
	diff, bad := 0.0, 0
	for i := range got.Pix {
		d := math.Abs(float64(got.Pix[i] - want.Pix[i]))
		diff += d
		if d > 0.1 {
			bad++
		}
	}
	diff /= float64(len(got.Pix))
	if diff > 0.002 || bad > 200 {
		t.Fatalf("setup differs from the kit: mean %.4f, %d values off by more than 0.1", diff, bad)
	}
	// The knees bend the way they are drawn: the IK keeps them in place.
	ps := pose.New(p.Sk)
	for _, s := range []string{"near", "far"} {
		knee := ps.World[p.Sk.BoneIndex("shin_"+s)].Origin()
		if d := knee.Dist(p.ToWorld(synthJoints["knee_"+s])); d > 0.01 {
			t.Fatalf("knee %s is %.3f px off", s, d)
		}
	}
	// The sleeve's vertices near the elbow are shared between upper arm and forearm; those
	// under the bracer follow the forearm alone.
	si := p.Sk.SlotIndex("sleeve_near")
	sl := p.Sk.Slots[si].Attachments[0]
	fa := p.Sk.BoneIndex("forearm_near")
	shared, under := 0, 0
	verts := ps.WorldVertices(si, sl)
	for i, ws := range sl.Weights {
		c := p.Canvas().ToCanvas(verts[i])
		if len(ws) > 1 {
			shared++
		}
		br := imgs["bracer_near"]
		if br.NRGBAAt(int(c.X), int(c.Y)).A > 128 {
			under++
			if len(ws) != 1 || ws[0].Bone != fa {
				t.Fatalf("vertex %d under the bracer has weights %+v", i, ws)
			}
		}
	}
	if shared == 0 || under == 0 {
		t.Fatalf("sleeve: %d vertices blend bones, %d lie under the bracer", shared, under)
	}
}
