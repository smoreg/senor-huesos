// SPDX-License-Identifier: MIT OR Apache-2.0

package ops

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// The test figure: a torso and an arm drawn on a 400 x 300 canvas.
const (
	canvasW, canvasH = 400, 300
	rootX, rootY     = 200, 280
)

func capsule(img *image.NRGBA, a, b geom.Vec, r float64, c color.NRGBA) {
	bd := img.Bounds()
	for y := 0; y < bd.Dy(); y++ {
		for x := 0; x < bd.Dx(); x++ {
			p := geom.Vec{X: float64(x) + 0.5, Y: float64(y) + 0.5}
			d := b.Sub(a)
			t := math.Max(0, math.Min(1, p.Sub(a).Dot(d)/d.Dot(d)))
			if cov := r + 0.5 - p.Dist(a.Add(d.Scale(t))); cov > 0 {
				s := uint8(30 * (1 + math.Sin(t*17)))
				img.SetNRGBA(x, y, color.NRGBA{c.R - s, c.G, c.B, uint8(255 * math.Min(1, cov))})
			}
		}
	}
}

func v(x, y float64) geom.Vec { return geom.Vec{X: x, Y: y} }

// fixture writes the part pictures into dir and returns a project built from them by ops.
func fixture(t *testing.T) (*project.Project, string) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "art")
	os.MkdirAll(src, 0o755)
	draw := func(name string, f func(img *image.NRGBA)) {
		img := image.NewNRGBA(image.Rect(0, 0, canvasW, canvasH))
		f(img)
		fh, err := os.Create(filepath.Join(src, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(fh, img)
		fh.Close()
	}
	draw("torso", func(img *image.NRGBA) { capsule(img, v(200, 240), v(200, 140), 40, color.NRGBA{90, 90, 170, 255}) })
	draw("sleeve", func(img *image.NRGBA) {
		capsule(img, v(205, 130), v(280, 130), 16, color.NRGBA{80, 160, 80, 255})
		capsule(img, v(280, 130), v(350, 130), 16, color.NRGBA{80, 160, 80, 255})
	})
	draw("bracer", func(img *image.NRGBA) { capsule(img, v(300, 130), v(345, 130), 19, color.NRGBA{200, 190, 90, 255}) })
	// The hand is drawn on its own small picture.
	hand := image.NewNRGBA(image.Rect(0, 0, 50, 30))
	capsule(hand, v(5, 15), v(40, 15), 11, color.NRGBA{240, 200, 170, 255})
	fh, _ := os.Create(filepath.Join(src, "hand.png"))
	png.Encode(fh, hand)
	fh.Close()

	p, err := project.Create(filepath.Join(dir, "hero"), [2]float64{canvasW, canvasH}, [2]float64{rootX, rootY})
	if err != nil {
		t.Fatal(err)
	}
	p = edit(t, p, src, `[
		{"op": "add_bone", "name": "torso", "from": [200, 250], "to": [200, 130]},
		{"op": "add_bone", "name": "upper_arm", "parent": "torso", "from": [200, 130], "to": [280, 130]},
		{"op": "add_bone", "name": "forearm", "parent": "upper_arm", "from": [280, 130], "to": [350, 130]},
		{"op": "add_bone", "name": "hand", "parent": "forearm", "from": [350, 130], "to": [385, 130]},
		{"op": "add_bone", "name": "spare", "parent": "torso", "from": [180, 200], "to": [160, 200]},
		{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"},
		{"op": "add_part", "name": "bracer", "image": "bracer.png", "bone": "forearm"},
		{"op": "add_part", "name": "sleeve", "image": "sleeve.png", "bone": "upper_arm", "weights": ["torso", "upper_arm", "forearm"], "spacing": 12, "before": "bracer"},
		{"op": "add_part", "name": "hand", "image": "hand.png", "bone": "hand", "at": [345, 115]}
	]`)
	return p, src
}

// fork copies a project, as p has it, into a folder of its own: one state can then be edited
// in several ways (a project on disk refuses an edit made from an older state).
func fork(t *testing.T, p *project.Project) *project.Project {
	t.Helper()
	dir := filepath.Join(t.TempDir(), filepath.Base(p.Dir))
	if err := os.CopyFS(dir, os.DirFS(p.Dir)); err != nil {
		t.Fatal(err)
	}
	skel, meta, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{project.SkeletonFile: skel, project.MetaFile: meta} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	q, err := project.Load(dir)
	if err == nil {
		_, err = q.Keep() // to its history that state is a change made outside
	}
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func edit(t *testing.T, p *project.Project, root, ops string) *project.Project {
	t.Helper()
	q, _, err := Edit(p, root, json.RawMessage(ops), "")
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func editNotes(t *testing.T, p *project.Project, root, ops string) (*project.Project, []string) {
	t.Helper()
	q, r, err := Edit(p, root, json.RawMessage(ops), "")
	if err != nil {
		t.Fatal(err)
	}
	return q, r.Notes
}

func editErr(t *testing.T, p *project.Project, root, ops string) string {
	t.Helper()
	_, _, err := Edit(p, root, json.RawMessage(ops), "")
	if err == nil {
		t.Fatalf("expected an error for %s", ops)
	}
	return err.Error()
}

func render(t *testing.T, p *project.Project, ps *pose.Pose) *raster.Canvas {
	t.Helper()
	c, missing := raster.Render(ps, p, raster.View{S: 1, OX: rootX, OY: rootY}, canvasW, canvasH, 1, nil)
	if len(missing) > 0 {
		t.Fatalf("missing images %v", missing)
	}
	return c
}

// diff returns the mean difference and the count of values off by more than tol.
func diff(a, b *raster.Canvas, tol float64) (float64, int) {
	sum, bad := 0.0, 0
	for i := range a.Pix {
		d := math.Abs(float64(a.Pix[i] - b.Pix[i]))
		sum += d
		if d > tol {
			bad++
		}
	}
	return sum / float64(len(a.Pix)), bad
}

func sameRender(t *testing.T, what string, a, b *raster.Canvas) {
	t.Helper()
	mean, bad := diff(a, b, 0.05)
	if mean > 1e-4 || bad > 0 {
		t.Fatalf("%s changed the picture: mean %.6f, %d values off by more than 0.05", what, mean, bad)
	}
}

func boneEnds(p *project.Project, ps *pose.Pose, name string) (geom.Vec, geom.Vec) {
	i := p.Sk.BoneIndex(name)
	w := ps.World[i]
	o, tip := w.Origin(), w.Apply(geom.Vec{X: p.Sk.Bones[i].Length})
	cv := p.Canvas()
	return cv.ToCanvas(o), cv.ToCanvas(tip)
}

func near(t *testing.T, what string, got, want geom.Vec, tol float64) {
	t.Helper()
	if got.Dist(want) > tol {
		t.Fatalf("%s at (%.3f, %.3f), want (%.3f, %.3f)", what, got.X, got.Y, want.X, want.Y)
	}
}

func TestBuildByOps(t *testing.T) {
	p, src := fixture(t)
	// The setup pose redraws the art in place.
	want := raster.NewCanvas(canvasW, canvasH)
	for _, n := range []string{"torso", "sleeve", "bracer"} {
		img, _ := project.LoadPNG(filepath.Join(src, n+".png"))
		want.Over(raster.FromImage(img), 1)
	}
	hand, _ := project.LoadPNG(filepath.Join(src, "hand.png"))
	hc := raster.NewCanvas(canvasW, canvasH)
	hc.Blit(raster.NewTexture(hand), 345, 115, 1, 1)
	want.Over(hc, 1)
	got := render(t, p, pose.New(p.Sk))
	if mean, bad := diff(got, want, 0.1); mean > 0.002 || bad > 100 {
		t.Fatalf("setup differs from the art: mean %.4f, %d values off", mean, bad)
	}
	// The sleeve bends across its joints; under the bracer it follows the forearm alone.
	si := p.Sk.SlotIndex("sleeve")
	a := p.Sk.Slots[si].Attachments[0]
	if a.Type != model.Mesh {
		t.Fatal("sleeve is not a mesh")
	}
	fa := p.Sk.BoneIndex("forearm")
	ps := pose.New(p.Sk)
	shared, under := 0, 0
	for i, c := range ps.WorldVertices(si, a) {
		q := p.Canvas().ToCanvas(c)
		if len(a.Weights[i]) > 1 {
			shared++
		}
		if q.X > 300 && q.X < 345 && math.Abs(q.Y-130) < 12 {
			under++
			if len(a.Weights[i]) != 1 || a.Weights[i][0].Bone != fa {
				t.Fatalf("vertex %d at (%.0f, %.0f) under the bracer has weights %+v", i, q.X, q.Y, a.Weights[i])
			}
		}
	}
	if shared == 0 || under == 0 {
		t.Fatalf("%d shared vertices, %d under the bracer", shared, under)
	}
	if h, _ := p.History(); len(h) != 2 {
		t.Fatalf("history has %d steps, want 2", len(h))
	}
}

func TestSetupEditsKeepThePicture(t *testing.T) {
	p, src := fixture(t)
	base := render(t, p, pose.New(p.Sk))

	// Moving the elbow joint: the upper arm's tip and the forearm's origin go there, the far
	// ends stay, and the pictures do not move.
	q := edit(t, p, src, `[{"op": "joint", "bone": "forearm", "at": [275, 138]}]`)
	ps := pose.New(q.Sk)
	o, tip := boneEnds(q, ps, "forearm")
	near(t, "forearm origin", o, v(275, 138), 0.01)
	near(t, "forearm tip", tip, v(350, 130), 0.01)
	_, utip := boneEnds(q, ps, "upper_arm")
	near(t, "upper arm tip", utip, v(275, 138), 0.01)
	sameRender(t, "joint", base, render(t, q, ps))

	// Moving a bone's tip keeps its children and pictures in place.
	q = edit(t, fork(t, p), src, `[{"op": "set_bone", "bone": "upper_arm", "to": [290, 120]}]`)
	ps = pose.New(q.Sk)
	o, _ = boneEnds(q, ps, "forearm")
	near(t, "forearm origin", o, v(280, 130), 0.01)
	sameRender(t, "set_bone", base, render(t, q, ps))

	// Re-parenting to a bone further down the list reorders the bones.
	q = edit(t, fork(t, p), src, `[{"op": "set_bone", "bone": "upper_arm", "parent": "spare"}]`)
	if q.Sk.BoneIndex("spare") > q.Sk.BoneIndex("upper_arm") {
		t.Fatal("bones are not parents first")
	}
	sameRender(t, "re-parenting", base, render(t, q, pose.New(q.Sk)))

	// Changing inherit keeps the bone where it is.
	q = edit(t, fork(t, p), src, `[{"op": "set_bone", "bone": "hand", "inherit": "noRotationOrReflection"}]`)
	sameRender(t, "inherit", base, render(t, q, pose.New(q.Sk)))

	// A slot moved to another bone keeps its picture where it is.
	q = edit(t, fork(t, p), src, `[{"op": "set_part", "slot": "bracer", "bone": "hand"}]`)
	sameRender(t, "set_part bone", base, render(t, q, pose.New(q.Sk)))

	// keep none moves the bone with everything on it.
	q = edit(t, fork(t, p), src, `[{"op": "set_bone", "bone": "hand", "from": [360, 140], "to": [395, 140], "keep": "none"}]`)
	ps = pose.New(q.Sk)
	o, tip = boneEnds(q, ps, "hand")
	near(t, "hand origin", o, v(360, 140), 0.01)
	near(t, "hand tip", tip, v(395, 140), 0.01)
	if _, bad := diff(base, render(t, q, ps), 0.05); bad == 0 {
		t.Fatal("keep none did not move the hand picture")
	}

	// Deleting an unused bone renumbers the rest.
	q = edit(t, fork(t, p), src, `[{"op": "delete_bone", "bone": "spare"}]`)
	sameRender(t, "delete_bone", base, render(t, q, pose.New(q.Sk)))
	msg := editErr(t, p, src, `[{"op": "delete_bone", "bone": "forearm"}]`)
	for _, want := range []string{"child bones hand", "slot bracer", "weights of sleeve/sleeve"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q does not name %q", msg, want)
		}
	}

	// Rebuilding a mesh, and making a region a mesh, keep the picture.
	q = edit(t, fork(t, p), src, `[{"op": "mesh", "slot": "sleeve", "spacing": 16}, {"op": "mesh", "slot": "bracer"}]`)
	if q.Sk.Slots[q.Sk.SlotIndex("bracer")].Attachments[0].Type != model.Mesh {
		t.Fatal("bracer did not become a mesh")
	}
	ma, bad := diff(base, render(t, q, pose.New(q.Sk)), 0.05)
	if ma > 2e-4 || bad > 20 {
		t.Fatalf("mesh changed the picture: mean %.6f, %d values off", ma, bad)
	}
}

func TestWeightsByArea(t *testing.T) {
	p, src := fixture(t)
	base := render(t, p, pose.New(p.Sk))
	q, notes := editNotes(t, p, src, `[{"op": "weights", "slot": "sleeve", "bone": "torso", "area": [[190, 100], [240, 100], [240, 160], [190, 160]]}]`)
	if len(notes) != 1 || !strings.Contains(notes[0], "now follow torso") {
		t.Fatalf("notes %v", notes)
	}
	si := q.Sk.SlotIndex("sleeve")
	a := q.Sk.Slots[si].Attachments[0]
	tb := q.Sk.BoneIndex("torso")
	for i, c := range pose.New(q.Sk).WorldVertices(si, a) {
		cp := q.Canvas().ToCanvas(c)
		if cp.X < 240 && cp.X > 190 && cp.Y > 100 && cp.Y < 160 {
			if len(a.Weights[i]) != 1 || a.Weights[i][0].Bone != tb {
				t.Fatalf("vertex %d has %+v", i, a.Weights[i])
			}
		}
	}
	sameRender(t, "weights", base, render(t, q, pose.New(q.Sk)))
	// Bending the upper arm leaves the torso part of the sleeve in place.
	ps := pose.New(q.Sk)
	ps.Local[q.Sk.BoneIndex("upper_arm")].Rotation += 40
	ps.UpdateWorld()
	for i, c := range ps.WorldVertices(si, a) {
		if len(a.Weights[i]) == 1 && a.Weights[i][0].Bone == tb {
			if d := c.Dist(pose.New(q.Sk).WorldVertices(si, a)[i]); d > 1e-6 {
				t.Fatalf("vertex %d on the torso moved %.3f px", i, d)
			}
		}
	}
	// Under another slot's picture.
	q = edit(t, fork(t, p), src, `[{"op": "weights", "slot": "sleeve", "bone": "hand", "under": "bracer", "feather": 0}]`)
	hb := q.Sk.BoneIndex("hand")
	n := 0
	for _, ws := range q.Sk.Slots[si].Attachments[0].Weights {
		if len(ws) == 1 && ws[0].Bone == hb {
			n++
		}
	}
	if n == 0 {
		t.Fatal("no vertex under the bracer follows the hand")
	}
	// A rigid part laid over a finished mesh does not change its weights: the edit says so and
	// gives the op that pins them.
	_, notes = editNotes(t, fork(t, p), src, `[{"op": "add_part", "name": "plate", "image": "sleeve.png", "bone": "forearm", "after": "sleeve"}]`)
	want := `{"op": "weights", "slot": "sleeve", "bone": "forearm", "under": "plate"}`
	if len(notes) != 1 || !strings.Contains(notes[0], "vertices of sleeve under it bend with other bones too") || !strings.Contains(notes[0], want) {
		t.Fatalf("notes %v", notes)
	}
}

func TestAtomicAndHelpful(t *testing.T) {
	p, src := fixture(t)
	skel, _ := os.ReadFile(filepath.Join(p.Dir, project.SkeletonFile))
	steps, _ := p.History()
	imgs, _ := filepath.Glob(filepath.Join(p.Dir, "images", "*"))

	msg := editErr(t, p, src, `[
		{"op": "add_part", "name": "torso2", "image": "torso.png", "bone": "torso"},
		{"op": "add_bone", "name": "x", "parent": "uper_arm", "from": [0, 0], "to": [1, 1]}]`)
	if !strings.Contains(msg, `op 2 (add_bone)`) || !strings.Contains(msg, `did you mean "upper_arm"`) {
		t.Fatalf("error %q", msg)
	}
	after, _ := os.ReadFile(filepath.Join(p.Dir, project.SkeletonFile))
	steps2, _ := p.History()
	imgs2, _ := filepath.Glob(filepath.Join(p.Dir, "images", "*"))
	if string(after) != string(skel) || len(steps2) != len(steps) || len(imgs2) != len(imgs) {
		t.Fatal("a failed edit changed the project")
	}
	if msg := editErr(t, p, src, `[{"op": "add_bon", "name": "x"}]`); !strings.Contains(msg, `did you mean "add_bone"`) {
		t.Fatalf("error %q", msg)
	}
	if msg := editErr(t, p, src, `[{"op": "add_bone", "nme": "x"}]`); !strings.Contains(msg, `unknown field "nme"`) || !strings.Contains(msg, "fields: name, parent") {
		t.Fatalf("error %q", msg)
	}
	if msg := editErr(t, p, src, `[{"op": "add_part", "name": "y", "image": "../../etc.png", "bone": "torso"}]`); !strings.Contains(msg, "outside") {
		t.Fatalf("error %q", msg)
	}
}

func TestPoseByPoints(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[
		{"op": "anim", "name": "wave"},
		{"op": "clip", "anim": "wave", "frames": 10, "fps": 10, "loop": true, "hit": [5], "events": {"swing": [5]}}]`)
	q, notes := editNotes(t, p, src, `[{"op": "pose", "anim": "wave", "frame": 5, "curve": "ease",
		"bones": {"upper_arm": {"tip": [260, 60]}, "forearm": {"angle": 90}, "hand": {"tip": [300, 0]}}}]`)
	a := q.Sk.Anim("wave")
	ps := pose.At(q.Sk, a, 0.5)
	o, tip := boneEnds(q, ps, "upper_arm")
	dir := v(260, 60).Sub(o)
	got := tip.Sub(o)
	if math.Abs(dir.Cross(got)) > 1e-3*dir.Len()*got.Len() || dir.Dot(got) < 0 {
		t.Fatalf("upper arm points along (%.2f, %.2f), want (%.2f, %.2f)", got.X, got.Y, dir.X, dir.Y)
	}
	fo, ft := boneEnds(q, ps, "forearm")
	if d := ft.Sub(fo); math.Abs(d.X) > 1e-3 || d.Y > -60 {
		t.Fatalf("forearm does not point up: (%.3f, %.3f)", d.X, d.Y)
	}
	// The upper arm (80 px) has to reach 92 px; the hand (35 px) 48 px from where the
	// raised forearm leaves it.
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "upper_arm is 12 px short") || !strings.Contains(joined, "hand is 13 px short") {
		t.Fatalf("notes %q", joined)
	}
	// A curve leads to the next key, so the file keeps it only on keys that have one: the edit
	// says so, and only when it ends with no next key.
	if !strings.Contains(joined, "wave: the curve on the last key of upper_arm rotate, forearm rotate, hand rotate was left out") {
		t.Fatalf("no note on the last keys' curves: %q", joined)
	}
	if k := a.BoneTimeline(q.Sk.BoneIndex("hand"), false).Ch[model.ChRotate][0]; k.Curve.Kind != model.Linear {
		t.Fatalf("the project in memory keeps a curve the file has no place for: %+v", k)
	}
	q, notes = editNotes(t, q, src, `[{"op": "pose", "anim": "wave", "frame": 5, "curve": "ease", "bones": {"upper_arm": {"rotate": 5}}},
		{"op": "pose", "anim": "wave", "frame": 9, "bones": {"upper_arm": {"rotate": 0}}}]`)
	if len(notes) != 0 {
		t.Fatalf("notes %q", notes)
	}
	// Re-keying a value keeps the curve.
	q = edit(t, q, src, `[{"op": "pose", "anim": "wave", "frame": 5, "bones": {"upper_arm": {"rotate": 10}}}]`)
	k := q.Sk.Anim("wave").BoneTimeline(q.Sk.BoneIndex("upper_arm"), false).Ch[model.ChRotate][0]
	if k.Curve.Kind != model.Bezier || k.V[0] != 10 {
		t.Fatalf("re-keyed %+v", k)
	}
	// The clip's events became keys.
	if ev := q.Sk.Anim("wave").Events; len(ev) != 1 || ev[0].Name != "swing" || math.Abs(ev[0].Time-0.5) > 1e-9 {
		t.Fatalf("events %+v", ev)
	}
	// Moving the origin by a canvas point.
	q = edit(t, q, src, `[{"op": "pose", "anim": "wave", "frame": 2, "bones": {"torso": {"at": [210, 240]}}}]`)
	o, _ = boneEnds(q, pose.At(q.Sk, q.Sk.Anim("wave"), 0.2), "torso")
	near(t, "torso origin", o, v(210, 240), 1e-3)
	// A shift counts from the bone's place on its parent: the same op twice gives the same pose,
	// and a corrected number is the number one gets.
	at, _ := boneEnds(q, pose.New(q.Sk), "torso")
	for _, dx := range []float64{7, 7, 5} {
		q = edit(t, q, src, fmt.Sprintf(`[{"op": "pose", "anim": "wave", "frame": 2, "bones": {"torso": {"move": [%g, -4]}}}]`, dx))
		o, _ = boneEnds(q, pose.At(q.Sk, q.Sk.Anim("wave"), 0.2), "torso")
		near(t, "torso shifted", o, at.Add(v(dx, -4)), 1e-3)
	}
}

func TestTimeOps(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 12, "fps": 12},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"upper_arm": {"rotate": 0}, "forearm": {"rotate": 0}}},
		{"op": "pose", "anim": "a", "frame": 4, "bones": {"upper_arm": {"rotate": 30}, "forearm": {"rotate": -20}}, "curve": "stepped"},
		{"op": "pose", "anim": "a", "frame": 8, "bones": {"upper_arm": {"rotate": 60}}},
		{"op": "event", "anim": "a", "name": "step", "frame": 4}
	]`)
	// copy_pose: the pose at frame 4 again at frame 11.
	q := edit(t, p, src, `[{"op": "copy_pose", "anim": "a", "from_frame": 4, "to_frame": 11}]`)
	a := q.Sk.Anim("a")
	p4, p11 := pose.At(q.Sk, a, roundTime(4.0/12)), pose.At(q.Sk, a, roundTime(11.0/12))
	for i := range q.Sk.Bones {
		if p4.World[i].Origin().Dist(p11.World[i].Origin()) > 1e-6 || math.Abs(p4.World[i].Rotation()-p11.World[i].Rotation()) > 1e-6 {
			t.Fatalf("bone %s differs after copy_pose", q.Sk.Bones[i].Name)
		}
	}
	// From the setup pose: a named bone gets its rotation and place, no more.
	q = edit(t, fork(t, p), src, `[{"op": "copy_pose", "anim": "a", "from_anim": "setup", "to_frame": 0, "bones": ["hand"]}]`)
	if ch := q.Sk.Anim("a").BoneTimeline(q.Sk.BoneIndex("hand"), false).Ch; len(ch) != 2 || len(ch[model.ChRotate]) != 1 || len(ch[model.ChTranslate]) != 1 {
		t.Fatalf("hand keys %+v", ch)
	}
	if msg := editErr(t, p, src, `[{"op": "copy_pose", "anim": "a", "from_anim": "setup", "from_frame": 0, "to_frame": 0}]`); !strings.Contains(msg, "the setup pose has no moments") {
		t.Fatalf("error %q", msg)
	}
	// retime: frame 4 -> 6 stretches the first part and shifts the rest.
	q = edit(t, fork(t, p), src, `[{"op": "retime", "anim": "a", "map": [[0, 0], [4, 6]]}]`)
	keys := q.Sk.Anim("a").BoneTimeline(q.Sk.BoneIndex("upper_arm"), false).Ch[model.ChRotate]
	want := []float64{0, 0.5, 10.0 / 12}
	for i, k := range keys {
		if math.Abs(k.Time-want[i]) > 1e-4 {
			t.Fatalf("key %d at %.4f, want %.4f", i, k.Time, want[i])
		}
	}
	if k := keys[1]; k.Curve.Kind != model.Stepped {
		t.Fatal("retime lost the curve")
	}
	if e := q.Sk.Anim("a").Events[0]; math.Abs(e.Time-0.5) > 1e-4 {
		t.Fatalf("event at %.4f", e.Time)
	}
	if msg := editErr(t, p, src, `[{"op": "retime", "anim": "a", "map": [[0, 0], [4, 2], [3, 5]]}]`); !strings.Contains(msg, "grow") {
		t.Fatalf("error %q", msg)
	}
	// curve and delete_keys.
	q = edit(t, fork(t, p), src, `[{"op": "curve", "anim": "a", "frame": 4, "curve": "linear", "bones": ["upper_arm"]},
		{"op": "delete_keys", "anim": "a", "frame": 8}]`)
	a = q.Sk.Anim("a")
	keys = a.BoneTimeline(q.Sk.BoneIndex("upper_arm"), false).Ch[model.ChRotate]
	if len(keys) != 2 || keys[1].Curve.Kind != model.Linear {
		t.Fatalf("keys %+v", keys)
	}
	if fk := a.BoneTimeline(q.Sk.BoneIndex("forearm"), false).Ch[model.ChRotate]; fk[1].Curve.Kind != model.Stepped {
		t.Fatal("curve changed a bone not named")
	}
	if msg := editErr(t, q, src, `[{"op": "delete_keys", "anim": "a", "frame": 9}]`); !strings.Contains(msg, "no keys") {
		t.Fatalf("error %q", msg)
	}
}

func TestUnevenFrames(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 3, "durations": [0.09, 0.06, 0.07], "events": {"hit": [1]}},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"upper_arm": {"rotate": 0}}},
		{"op": "pose", "anim": "a", "frame": 2, "bones": {"upper_arm": {"rotate": 30}}},
		{"op": "pose", "anim": "a", "frame": 3, "bones": {"upper_arm": {"rotate": 40}}}
	]`)
	a := p.Sk.Anim("a")
	keys := a.BoneTimeline(p.Sk.BoneIndex("upper_arm"), false).Ch[model.ChRotate]
	for i, want := range []float64{0, 0.15, 0.22} {
		if keys[i].Time != want {
			t.Fatalf("key %d at %v, want %v", i, keys[i].Time, want)
		}
	}
	if len(a.Events) != 1 || a.Events[0].Time != 0.09 {
		t.Fatalf("events %+v", a.Events)
	}
	cl := p.Meta.Clips["a"]
	if cl.Duration() != 0.22 || cl.FrameAt(0.149) != 2 || cl.TimeOf(1.5) != 0.12 || cl.Timing() != "durations 0.09, 0.06, 0.07 s" {
		t.Fatalf("clip %+v: %v %v %v", cl, cl.Duration(), cl.FrameAt(0.149), cl.TimeOf(1.5))
	}
	// Retiming by frames follows the frame times: frame 2 -> 1.
	q := edit(t, p, src, `[{"op": "retime", "anim": "a", "map": [[0, 0], [2, 1]]}]`)
	if k := q.Sk.Anim("a").BoneTimeline(q.Sk.BoneIndex("upper_arm"), false).Ch[model.ChRotate]; k[1].Time != 0.09 {
		t.Fatalf("retimed key at %v", k[1].Time)
	}
	for _, bad := range []struct{ ops, msg string }{
		{`[{"op": "clip", "anim": "a", "durations": [0.1, 0.1]}]`, "durations has 2 values for 3 frames"},
		{`[{"op": "clip", "anim": "a", "fps": 12, "durations": [0.1, 0.1, 0.1]}]`, "not both"},
		{`[{"op": "clip", "anim": "a", "durations": [0.1, 0, 0.1]}]`, "frame 1 lasts 0 s"},
		{`[{"op": "clip", "anim": "b", "frames": 3}]`, "fps or durations"},
	} {
		if msg := editErr(t, p, src, bad.ops); !strings.Contains(msg, bad.msg) {
			t.Fatalf("%s: error %q", bad.ops, msg)
		}
	}
	// fps replaces the durations.
	q = edit(t, fork(t, p), src, `[{"op": "clip", "anim": "a", "fps": 10}]`)
	if cl := q.Meta.Clips["a"]; cl.Durations != nil || cl.FrameTime(2) != 0.2 {
		t.Fatalf("clip %+v", cl)
	}
}

func TestDrawOrderKeysSurviveSetupChanges(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[
		{"op": "anim", "name": "a"},
		{"op": "draw_order_key", "anim": "a", "time": 0.5, "slot": "hand", "before": "sleeve"}]`)
	order := func(p *project.Project, t float64) string {
		var n []string
		for _, i := range pose.At(p.Sk, p.Sk.Anim("a"), t).DrawOrder {
			n = append(n, p.Sk.Slots[i].Name)
		}
		return strings.Join(n, " ")
	}
	if got := order(p, 0.6); got != "torso hand sleeve bracer" {
		t.Fatalf("order at 0.6: %s", got)
	}
	// Changing the setup order or adding a slot keeps what the key shows.
	q := edit(t, p, src, `[{"op": "draw_order", "slot": "torso", "after": "bracer"}]`)
	if got := order(q, 0.6); got != "torso hand sleeve bracer" {
		t.Fatalf("after draw_order: %s", got)
	}
	if got := order(q, 0); got != "sleeve bracer torso hand" {
		t.Fatalf("setup after draw_order: %s", got)
	}
	q = edit(t, fork(t, p), src, `[{"op": "add_part", "name": "torso2", "image": "torso.png", "bone": "torso", "before": "bracer"}]`)
	if got := order(q, 0.6); got != "torso hand sleeve torso2 bracer" {
		t.Fatalf("after add_part: %s", got)
	}
}

func TestDeletePart(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[{"op": "anim", "name": "a"},
		{"op": "pose", "anim": "a", "frame": 0, "slots": {"hand": {"color": "ff0000"}}},
		{"op": "draw_order_key", "anim": "a", "frame": 0, "slot": "hand", "before": "sleeve"}]`)
	order := func(q *project.Project) string {
		var names []string
		for _, i := range pose.ApplyDrawOrder(len(q.Sk.Slots), q.Sk.Anim("a").DrawOrder[0].Offsets) {
			names = append(names, q.Sk.Slots[i].Name)
		}
		return strings.Join(names, " ")
	}
	q, notes := editNotes(t, p, src, `[{"op": "delete_part", "slot": "bracer"}]`)
	a := q.Sk.Anim("a")
	if len(notes) != 0 || len(a.Slots) != 1 || a.Slots[0].Slot != q.Sk.SlotIndex("hand") || order(q) != "torso hand sleeve" {
		t.Fatalf("notes %v, slot keys %+v, order %s", notes, a.Slots, order(q))
	}
	q, notes = editNotes(t, q, src, `[{"op": "delete_part", "slot": "hand"}]`)
	if len(notes) != 1 || !strings.Contains(notes[0], "animation a: 1 key of hand was removed with it") || order(q) != "torso sleeve" {
		t.Fatalf("notes %v, order %s", notes, order(q))
	}
	// One picture of a slot: not while keys show it.
	q = edit(t, fork(t, p), src, `[{"op": "pose", "anim": "a", "frame": 2, "slots": {"bracer": {"show": ""}}}]`)
	if msg := editErr(t, edit(t, fork(t, p), src, `[{"op": "pose", "anim": "a", "frame": 1, "slots": {"torso": {"show": "torso"}}}]`), src,
		`[{"op": "delete_part", "slot": "torso", "attachment": "torso"}]`); !strings.Contains(msg, "keys show torso: a at 0.03333s") {
		t.Fatalf("error %q", msg)
	}
	_, notes = editNotes(t, q, src, `[{"op": "delete_part", "slot": "bracer", "attachment": "bracer"}]`)
	if len(notes) != 1 || !strings.Contains(notes[0], "bracer shows nothing in the setup pose now") {
		t.Fatalf("notes %v", notes)
	}
}

func TestRenameFollowsReferences(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[
		{"op": "feet", "bones": ["torso"]},
		{"op": "grip", "hand": "hand", "item": "forearm", "at": [360, 130]},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 4, "fps": 8},
		{"op": "allow", "check": "grip", "where": "hand/forearm", "anim": "a"},
		{"op": "allow", "check": "gaps", "where": "torso / sleeve"},
		{"op": "allow", "check": "gaps", "where": "torso"},
		{"op": "rename", "kind": "bone", "from": "hand", "to": "palm"},
		{"op": "rename", "kind": "bone", "from": "torso", "to": "body"},
		{"op": "rename", "kind": "anim", "from": "a", "to": "idle"}]`)
	m := p.Meta
	if m.Feet[0] != "body" || m.Grips[0].Hand != "palm" || m.Clips["idle"] == nil || m.Clips["a"] != nil {
		t.Fatalf("meta %+v", m)
	}
	if a := m.Allow; a[0].Where != "palm/forearm" || a[0].Anim != "idle" || a[1].Where != "torso / sleeve" || a[2].Where != "body" {
		t.Fatalf("allowed %+v", a) // "torso" in a seam is a slot: the bone was renamed
	}
	if a := edit(t, fork(t, p), src, `[{"op": "rename", "kind": "slot", "from": "torso", "to": "trunk"}, {"op": "rename", "kind": "bone", "from": "forearm", "to": "torso"}]`).Meta.Allow; a[1].Where != "trunk / sleeve" || a[2].Where != "body" {
		t.Fatalf("allowed after the slot is renamed %+v", a)
	}
	// Reloading from disk gives the same.
	q, err := project.Load(p.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if q.Meta.Grips[0].Hand != "palm" || q.Sk.Anim("idle") == nil {
		t.Fatal("not saved")
	}
}

func TestIKBendFromPose(t *testing.T) {
	p, src := fixture(t)
	// Bend the arm, then put a target at the wrist: the IK keeps the bend.
	p = edit(t, p, src, `[{"op": "joint", "bone": "forearm", "at": [270, 160]}]`)
	ps := pose.New(p.Sk)
	_, wrist := boneEnds(p, ps, "forearm")
	ops := fmt.Sprintf(`[{"op": "add_bone", "name": "target", "from": [%f, %f], "to": [%f, %f]},
		{"op": "ik", "name": "arm", "bones": ["upper_arm", "forearm"], "target": "target"}]`, wrist.X, wrist.Y, wrist.X+20, wrist.Y)
	q, notes := editNotes(t, p, src, ops)
	if len(notes) != 0 {
		t.Fatalf("notes %v", notes)
	}
	o, _ := boneEnds(q, pose.New(q.Sk), "forearm")
	near(t, "elbow", o, v(270, 160), 0.05)
	// The other way bends the elbow up, away from where it is drawn.
	q = edit(t, q, src, `[{"op": "ik", "name": "arm", "bend": "`+map[bool]string{true: "negative", false: "positive"}[q.Sk.IK[0].BendPositive]+`"}]`)
	o, _ = boneEnds(q, pose.New(q.Sk), "forearm")
	if o.Y > 130 {
		t.Fatalf("flipped elbow at (%.1f, %.1f)", o.X, o.Y)
	}
	// A rotation key on a bone the IK drives says so.
	_, notes = editNotes(t, q, src, `[{"op": "anim", "name": "a"}, {"op": "pose", "anim": "a", "frame": 0, "bones": {"forearm": {"rotate": 10}}}]`)
	if len(notes) != 1 || !strings.Contains(notes[0], "bent by IK arm") {
		t.Fatalf("notes %v", notes)
	}
}

// A slot takes a second picture, and a redrawn one; picture files are never replaced, so going
// back shows what was there.
func TestSlotPictures(t *testing.T) {
	p, src := fixture(t)
	fist := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	capsule(fist, v(15, 20), v(25, 20), 14, color.NRGBA{240, 120, 90, 255})
	writeFile := func(name string, img image.Image) {
		t.Helper()
		var b bytes.Buffer
		png.Encode(&b, img)
		if err := os.WriteFile(filepath.Join(src, name), b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("fist.png", fist)
	before := p.LastStep()
	base := render(t, p, pose.New(p.Sk))

	q, notes := editNotes(t, p, src, `[{"op": "add_part", "slot": "hand", "name": "fist", "image": "fist.png", "at": [345, 110]}]`)
	s := q.Sk.Slots[q.Sk.SlotIndex("hand")]
	if len(s.Attachments) != 2 || s.Attachment != "hand" || len(notes) != 1 || !strings.Contains(notes[0], "hand can show fist now") {
		t.Fatalf("slot %+v, notes %v", s, notes)
	}
	sameRender(t, "a second picture is not shown yet", base, render(t, q, pose.New(q.Sk)))
	q = edit(t, q, src, `[{"op": "anim", "name": "hit"}, {"op": "pose", "anim": "hit", "frame": 2, "slots": {"hand": {"show": "fist"}}}]`)
	shown := render(t, q, pose.At(q.Sk, q.Sk.Anim("hit"), 1))

	// Redrawn: the same name, another file; the keys still show it.
	green := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	capsule(green, v(15, 20), v(25, 20), 14, color.NRGBA{60, 220, 90, 255})
	writeFile("fist.png", green)
	old := q.LastStep()
	q, notes = editNotes(t, q, src, `[{"op": "add_part", "slot": "hand", "name": "fist", "image": "fist.png", "at": [345, 110]}]`)
	if a := q.Sk.Slots[q.Sk.SlotIndex("hand")].Find("fist"); a.Image() != "fist-2" || len(notes) != 1 || !strings.Contains(notes[0], "was redrawn") {
		t.Fatalf("redrawn %+v, notes %v", a, notes)
	}
	if _, bad := diff(shown, render(t, q, pose.At(q.Sk, q.Sk.Anim("hit"), 1)), 0.2); bad == 0 {
		t.Fatal("the redrawn fist looks like the old one")
	}
	back, err := q.AtStep(old)
	if err != nil {
		t.Fatal(err)
	}
	sameRender(t, "the step before shows the old fist", shown, render(t, back, pose.At(back.Sk, back.Sk.Anim("hit"), 1)))

	// The same pixels again need no new file.
	q = edit(t, q, src, `[{"op": "add_part", "slot": "hand", "name": "fist", "image": "fist.png", "at": [345, 110]}]`)
	if a := q.Sk.Slots[q.Sk.SlotIndex("hand")].Find("fist"); a.Image() != "fist-2" {
		t.Fatalf("image %s", a.Image())
	}
	// A bending picture of a slot: a mesh under the parts that cover it.
	q = edit(t, q, src, `[{"op": "add_part", "slot": "sleeve", "name": "torn", "image": "sleeve.png", "weights": ["upper_arm", "forearm"], "spacing": 12}]`)
	if a := q.Sk.Slots[q.Sk.SlotIndex("sleeve")].Find("torn"); a == nil || a.Type != model.Mesh || a.Image() != "torn" {
		t.Fatalf("torn %+v", a)
	}
	// References keep their files too.
	q = edit(t, q, src, `[{"op": "ref", "name": "r", "image": "fist.png"}]`)
	writeFile("fist.png", fist)
	if q = edit(t, q, src, `[{"op": "ref", "name": "r", "image": "fist.png"}]`); q.Meta.Refs["r"].Image != "refs/r-2.png" {
		t.Fatalf("ref %+v", q.Meta.Refs["r"])
	}
	first, err := q.AtStep(before)
	if err != nil {
		t.Fatal(err)
	}
	sameRender(t, "the first step", base, render(t, first, pose.New(first.Sk)))

	for _, bad := range []struct{ ops, msg string }{
		{`[{"op": "add_part", "name": "hand", "image": "fist.png", "bone": "hand", "at": [0, 0]}]`, `to redraw its picture give slot: "hand"`},
		{`[{"op": "add_part", "slot": "hand", "name": "x", "image": "fist.png", "bone": "torso", "at": [0, 0]}]`, "slot hand rides hand"},
		{`[{"op": "add_part", "slot": "hand", "name": "x", "image": "fist.png", "before": "torso", "at": [0, 0]}]`, "has its place"},
		{`[{"op": "add_part", "name": "../x", "image": "fist.png", "bone": "hand", "at": [0, 0]}]`, "does not make a file name"},
	} {
		if msg := editErr(t, q, src, bad.ops); !strings.Contains(msg, bad.msg) {
			t.Fatalf("%s: error %q", bad.ops, msg)
		}
	}
}

// A tried edit shows its new pictures and references, and leaves the folder as it was.
func TestTryWritesNothing(t *testing.T) {
	p, src := fixture(t)
	files := func() string {
		var out []string
		filepath.WalkDir(p.Dir, func(path string, d os.DirEntry, err error) error {
			if !d.IsDir() {
				data, _ := os.ReadFile(path)
				out = append(out, fmt.Sprintf("%s %d %x", path, len(data), sha256.Sum256(data)))
			}
			return err
		})
		return strings.Join(out, "\n")
	}
	before := files()
	list := `[{"op": "add_part", "name": "plate", "image": "bracer.png", "bone": "torso"},
		{"op": "ref", "name": "pic", "image": "torso.png"}]`
	q, res, err := Try(p, src, json.RawMessage(list))
	if err != nil || res.Ops != 2 || res.Step != 0 {
		t.Fatalf("%+v, %v", res, err)
	}
	tried := render(t, q, pose.New(q.Sk)) // fails on a missing picture
	if q.CheckPicture(q.RefPath(q.Meta.Refs["pic"])) != nil {
		t.Fatal("the reference is not there")
	}
	if files() != before {
		t.Fatal("the folder changed")
	}
	if p.CheckPicture(p.ImagePath("plate")) == nil || p.Sk.SlotIndex("plate") >= 0 {
		t.Fatal("the project itself changed")
	}
	// Edited for real, it looks the same.
	sameRender(t, "tried and saved", tried, render(t, edit(t, p, src, list), pose.New(q.Sk)))
}

func TestReach(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 5, "fps": 10}]`)
	bend := func(q *project.Project, ps *pose.Pose) float64 { // the forearm's turn from the upper arm
		uo, ut := boneEnds(q, ps, "upper_arm")
		fo, ft := boneEnds(q, ps, "forearm")
		return -ut.Sub(uo).Cross(ft.Sub(fo)) // canvas y is down
	}
	// Two bones of 80 and 70 px from (200, 130), both lying straight in the setup pose.
	q, notes := editNotes(t, p, src, `[{"op": "pose", "anim": "a", "frame": 2, "bones": {"torso": {"rotate": 10}, "forearm": {"reach": [250, 40]}, "hand": {"angle": 0}}}]`)
	if !strings.Contains(strings.Join(notes, " "), "forearm was straight: it bends positive") {
		t.Fatalf("notes %q", notes)
	}
	ps := pose.At(q.Sk, q.Sk.Anim("a"), 0.2)
	_, tip := boneEnds(q, ps, "forearm")
	near(t, "wrist", tip, v(250, 40), 0.02)
	if bend(q, ps) <= 0 {
		t.Fatal("the arm bends negative")
	}
	// The hand aims from where the wrist came to.
	ho, ht := boneEnds(q, ps, "hand")
	near(t, "hand origin", ho, v(250, 40), 0.02)
	near(t, "hand tip", ht, v(285, 40), 0.02)
	// From a bent pose, auto keeps the side; asked for, it changes.
	q, notes = editNotes(t, q, src, `[{"op": "pose", "anim": "a", "frame": 2, "bones": {"forearm": {"reach": [280, 60]}}}]`)
	if len(notes) != 0 {
		t.Fatalf("notes %q", notes)
	}
	ps = pose.At(q.Sk, q.Sk.Anim("a"), 0.2)
	if _, tip = boneEnds(q, ps, "forearm"); bend(q, ps) <= 0 {
		t.Fatal("auto changed the side")
	}
	near(t, "wrist", tip, v(280, 60), 0.02)
	q = edit(t, q, src, `[{"op": "pose", "anim": "a", "frame": 2, "bones": {"forearm": {"reach": [280, 60], "bend": "negative"}}}]`)
	ps = pose.At(q.Sk, q.Sk.Anim("a"), 0.2)
	if _, tip = boneEnds(q, ps, "forearm"); bend(q, ps) >= 0 {
		t.Fatal("bend negative was not heard")
	}
	near(t, "wrist", tip, v(280, 60), 0.02)
	// Too far: straight toward the point, and said so.
	q, notes = editNotes(t, q, src, `[{"op": "pose", "anim": "a", "frame": 4, "bones": {"torso": {"rotate": 0}, "forearm": {"reach": [400, 130]}}}]`)
	if len(notes) != 1 || !strings.Contains(notes[0], "forearm is 50 px short of its point") {
		t.Fatalf("notes %q", notes)
	}
	_, tip = boneEnds(q, pose.At(q.Sk, q.Sk.Anim("a"), 0.4), "forearm")
	near(t, "stretched", tip, v(350, 130), 0.05)

	for _, bad := range []struct{ ops, msg string }{
		{`{"forearm": {"reach": [300, 60]}, "upper_arm": {"rotate": 3}}`, "upper_arm is turned by the reach of forearm"},
		{`{"forearm": {"reach": [300, 60], "angle": 3}}`, "reach sets its rotation"},
		{`{"forearm": {"reach": [300, 60], "bend": "up"}}`, "bend: auto, positive or negative"},
		{`{"forearm": {"angle": 3, "bend": "positive"}}`, "bend goes with reach"},
		{`{"root": {"reach": [300, 60]}}`, "has none"},
		{`{"forearm": null}`, "forearm is null"},
	} {
		if msg := editErr(t, q, src, `[{"op": "pose", "anim": "a", "frame": 1, "bones": `+bad.ops+`}]`); !strings.Contains(msg, bad.msg) {
			t.Fatalf("%s: error %q", bad.ops, msg)
		}
	}
}

// An op that leaves the rig unfit is named, though others follow it, and nothing is saved.
func TestTheOpThatBrokeIt(t *testing.T) {
	p, root := fixture(t)
	before := p.LastStep()
	for _, c := range []struct{ ops, want string }{
		{`[{"op": "anim", "name": "a"}, {"op": "set_bone", "bone": "torso", "to": [1e300, 0]}, {"op": "anim", "name": "b"}]`, `op 2 (set_bone): to: [1e300,0]: a number in it is past`},
		{`[{"op": "anim", "name": "a"}, {"op": "pose", "anim": "a", "time": 1e9, "bones": {"torso": {"rotate": 1}}}]`, `op 2 (pose): 1e+09 s in: an animation lasts at most 3600 s`},
		{`[{"op": "anim", "name": "a"}, {"op": "pose", "anim": "a", "time": 3000, "bones": {"torso": {"rotate": 1}}}]`, `op 2 (pose): animation "a": it lasts 3000 s, 90000 frames`},
		{`[{"op": "mesh", "slot": "sleeve", "spacing": 0.01}]`, `op 1 (mesh)`},
		{`[{"op": "weights", "slot": "sleeve", "bone": "torso", "area": [[200, 100], [7, -1e300], [240, 150]]}]`, `op 1 (weights): area[1]: [7,-1e300]: a number in it is past`},
		{`[{"op": "anim", "name": "a"}, {"op": "pose", "anim": "a", "frame": 0, "slots": {"sleeve": null}}]`, `op 2 (pose): slots: sleeve is null`},
		{`[{"op": "anim", "name": "a"}, {"op": "pose", "anim": "a", "frame": 0, "bones": {"torso": null}}]`, `op 2 (pose): bones: torso is null`},
		{`[{"op": "add_bone", "name": "b", "from": [200], "to": [1, 2]}]`, `op 1 (add_bone): from: [200] is not two numbers, like [12, 34]`},
	} {
		if got := editErr(t, p, root, c.ops); !strings.Contains(got, c.want) {
			t.Errorf("%s\n got %s\nwant %s", c.ops, got, c.want)
		}
	}
	if q, err := project.Load(p.Dir); err != nil || q.LastStep() != before {
		t.Errorf("step %d, %v: refused edits were saved", q.LastStep(), err)
	}
}
