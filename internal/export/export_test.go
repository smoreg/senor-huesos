// SPDX-License-Identifier: MIT OR Apache-2.0

package export

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/ops"
	"github.com/smoreg/senor-huesos/internal/project"
)

const canvasW, canvasH = 400, 300

// capsule is the coverage of a pixel centred at (x, y) by a capsule.
func capsule(a, b geom.Vec, r float64) func(x, y float64) float64 {
	return func(x, y float64) float64 {
		p := geom.Vec{X: x, Y: y}
		d := b.Sub(a)
		t := math.Max(0, math.Min(1, p.Sub(a).Dot(d)/d.Dot(d)))
		return math.Max(0, math.Min(1, r+0.5-p.Dist(a.Add(d.Scale(t)))))
	}
}

func v(x, y float64) geom.Vec { return geom.Vec{X: x, Y: y} }

// figure is a torso standing on the root (200, 280) with an arm out to the right: a bending
// sleeve over the upper arm and forearm, and a hand.
func figure(t *testing.T, more string) *project.Project {
	t.Helper()
	dir := t.TempDir()
	art := filepath.Join(dir, "art")
	os.MkdirAll(art, 0o755)
	pics := map[string]func(x, y float64) float64{
		"torso":  capsule(v(200, 240), v(200, 140), 40),
		"sleeve": capsule(v(210, 130), v(345, 130), 12),
		"hand":   capsule(v(350, 130), v(370, 130), 9),
	}
	k := 0
	for name, sh := range pics {
		img := image.NewNRGBA(image.Rect(0, 0, canvasW, canvasH))
		k++
		for y := range canvasH {
			for x := range canvasW {
				if c := sh(float64(x)+0.5, float64(y)+0.5); c > 0 {
					img.SetNRGBA(x, y, color.NRGBA{uint8(50 * k), uint8(255 - 60*k), uint8(40 + x%50), uint8(255 * c)})
				}
			}
		}
		f, _ := os.Create(filepath.Join(art, name+".png"))
		png.Encode(f, img)
		f.Close()
	}
	p, err := project.Create(filepath.Join(dir, "rig"), [2]float64{canvasW, canvasH}, [2]float64{200, 280})
	if err != nil {
		t.Fatal(err)
	}
	q, _, err := ops.Edit(p, art, json.RawMessage(`[
		{"op": "add_bone", "name": "torso", "from": [200, 270], "to": [200, 140]},
		{"op": "add_bone", "name": "upper_arm", "parent": "torso", "from": [210, 130], "to": [280, 130]},
		{"op": "add_bone", "name": "forearm", "parent": "upper_arm", "from": [280, 130], "to": [350, 130]},
		{"op": "add_bone", "name": "hand", "parent": "forearm", "from": [350, 130], "to": [372, 130]},
		{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"},
		{"op": "add_part", "name": "sleeve", "image": "sleeve.png", "bone": "upper_arm", "weights": ["upper_arm", "forearm"]},
		{"op": "add_part", "name": "hand", "image": "hand.png", "bone": "hand"}`+more+`]`), "")
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func readMeta(t *testing.T, path string) Meta {
	t.Helper()
	var m Meta
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func readPNG(t *testing.T, path string) *image.NRGBA {
	t.Helper()
	img, err := project.LoadPNG(path)
	if err != nil {
		t.Fatal(err)
	}
	n, ok := img.(*image.NRGBA)
	if !ok {
		t.Fatalf("%s is %T", path, img)
	}
	return n
}

// extent is the box of the pixels with alpha above 10 in a part of an image.
func extent(img *image.NRGBA, r image.Rectangle) image.Rectangle {
	var out image.Rectangle
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if img.NRGBAAt(x, y).A > 10 {
				out = out.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return out
}

func TestStripByContract(t *testing.T) {
	p := figure(t, `,
		{"op": "anim", "name": "swing"},
		{"op": "clip", "anim": "swing", "frames": 4, "durations": [0.09, 0.06, 0.07, 0.1], "loop": true, "cell": 200, "feet": 180, "scale": 0.5},
		{"op": "pose", "anim": "swing", "frame": 0, "bones": {"upper_arm": {"rotate": 0}}},
		{"op": "pose", "anim": "swing", "frame": 2, "bones": {"upper_arm": {"rotate": 90}}},
		{"op": "pose", "anim": "swing", "frame": 4, "bones": {"upper_arm": {"rotate": 0}}},
		{"op": "event", "anim": "swing", "name": "hit", "frame": 2}`)
	dir := t.TempDir()
	res, err := Strip(p, Cells{Anim: "swing"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 0 || len(res.Files) != 2 {
		t.Fatalf("result %+v", res)
	}
	if want := []float64{0, 0.09, 0.15, 0.22}; len(res.Times) != 4 || res.Times[3] != want[3] || res.Times[2] != want[2] {
		t.Fatalf("times %v", res.Times)
	}
	m := readMeta(t, filepath.Join(dir, "swing.json"))
	if m.Image != "swing.png" || m.Cell != 200 || m.Cols != 4 || m.Frames != 4 || m.Root != [2]float64{100, 180} || !m.Loop ||
		m.Events["2"] != "hit" || len(m.Events) != 1 || m.Durations[1] != 0.06 || m.DurationMS[3] != 100 {
		t.Fatalf("meta %+v", m)
	}
	img := readPNG(t, filepath.Join(dir, "swing.png"))
	if img.Bounds().Dx() != 800 || img.Bounds().Dy() != 200 {
		t.Fatalf("strip %v", img.Bounds())
	}
	// Frame 0 at half size: the torso (canvas x 160..240, down to the root) stands on the feet
	// line, centred; the arm reaches to canvas x 379, 90 px right of the root.
	e := extent(img, image.Rect(0, 0, 200, 200))
	if e.Max.Y < 178 || e.Max.Y > 181 || e.Min.X < 78 || e.Min.X > 82 || e.Max.X < 186 || e.Max.X > 191 {
		t.Fatalf("frame 0 spans %v", e)
	}
	// Frame 2: the arm points up, so the figure is narrow and tall.
	e = extent(img, image.Rect(400, 0, 600, 200))
	if e.Max.X-400 > 125 || e.Min.Y > 30 {
		t.Fatalf("frame 2 spans %v", e)
	}
	// A small cell cuts the figure, and says where.
	res, err = Strip(p, Cells{Anim: "swing", Cell: 120, Feet: 110}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "frames 0-3: the figure runs out of the 120 px cell by") || !strings.Contains(res.Notes[0], "at the right") {
		t.Fatalf("notes %q", res.Notes)
	}
}

// A figure that runs out of a cell farther than the cell is large runs out at the other edges too:
// each side is told as it is, wherever on that side it happens.
func TestCutOnAllSides(t *testing.T) {
	p := figure(t, `, {"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 1, "fps": 10},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"hand": {"move": [100, 160]}}}`)
	for _, c := range []struct {
		cell, feet int
		want       [4]float64 // left, top, right, bottom: the torso begins at x 160, y 100, the hand ends at 479, 299
	}{{40, 40, [4]float64{20, 140, 259, 19}}, {40, 30, [4]float64{20, 150, 259, 9}}, {120, 120, [4]float64{0, 60, 219, 19}},
		{40, 20, [4]float64{20, 160, 259, 0}}} { // the hand ends 1 px above the edge
		res, err := Strip(p, Cells{Anim: "a", Cell: c.cell, Feet: c.feet}, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var got [4]float64
		for k, side := range []string{"left", "top", "right", "bottom"} {
			for _, part := range strings.Split(strings.Join(res.Notes, " "), ",") {
				if i := strings.Index(part, " px at the "+side); i >= 0 {
					_, _ = fmt.Sscan(part[strings.LastIndex(part[:i], " ")+1:i], &got[k])
				}
			}
			if d := got[k] - c.want[k]; d < -2 || d > 3 || c.want[k] == 0 && d != 0 {
				t.Errorf("cell %d, feet %d: %g px at the %s, want %g: %q", c.cell, c.feet, got[k], side, c.want[k], res.Notes)
			}
		}
	}
}

// A strip, frames and a video of an animation each describe themselves in <anim>.json: none of
// them takes the place of another, nor of a file that is not an export at all.
func TestJSONOfAnother(t *testing.T) {
	p := figure(t, `, {"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 2, "fps": 10},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"torso": {"rotate": 0}}}`)
	kinds := map[string]func(dir string) error{
		"a strip":       func(dir string) error { _, err := Strip(p, Cells{Anim: "a", SS: 1}, dir); return err },
		"single frames": func(dir string) error { _, err := Frames(p, Cells{Anim: "a", SS: 1}, dir); return err },
	}
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		kinds["a video"] = func(dir string) error { _, err := Video(p, Film{Anim: "a", SS: 1}, dir); return err }
	}
	read := func(dir string) string {
		data, err := os.ReadFile(filepath.Join(dir, "a.json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for first, write := range kinds {
		dir := t.TempDir()
		for range 2 { // its own it may replace
			if err := write(dir); err != nil {
				t.Fatal(err)
			}
		}
		was := read(dir)
		for second, over := range kinds {
			if second == first {
				continue
			}
			if err := over(dir); err == nil || !strings.Contains(err.Error(), "a.json is there already and belongs to "+first+": give another out") {
				t.Errorf("%s over %s: error %v", second, first, err)
			}
		}
		if read(dir) != was {
			t.Errorf("the JSON of %s changed", first)
		}
		ops := t.TempDir()
		os.WriteFile(filepath.Join(ops, "a.json"), []byte(`[{"op": "anim", "name": "a"}]`), 0o644)
		if err := write(ops); err == nil || !strings.Contains(err.Error(), "belongs to something else") {
			t.Errorf("%s over a list of ops: error %v", first, err)
		}
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"images": ["a_0.png"], "video": "a.mp4"}`), 0o644)
	for range 40 { // a file of two kinds is told the same way every time
		if err := kinds["a strip"](dir); err == nil || !strings.Contains(err.Error(), "belongs to single frames") {
			t.Fatalf("a strip over a file of two kinds: error %v", err)
		}
	}
}

func TestFitAndFrames(t *testing.T) {
	p := figure(t, `,
		{"op": "anim", "name": "wave"},
		{"op": "pose", "anim": "wave", "time": 0, "bones": {"forearm": {"rotate": 0}}},
		{"op": "pose", "anim": "wave", "time": 0.1, "bones": {"forearm": {"rotate": 45}}},
		{"op": "event", "anim": "wave", "name": "a", "time": 0.05},
		{"op": "event", "anim": "wave", "name": "b", "frame": 2}`)
	dir := t.TempDir()
	res, err := Frames(p, Cells{Anim: "wave", SS: 1}, dir)
	if err != nil {
		t.Fatal(err)
	}
	// No contract: frames at 30 fps up to the last key.
	m := readMeta(t, filepath.Join(dir, "wave.json"))
	if m.Frames != 4 || len(m.Images) != 4 || m.Images[3] != "wave_3.png" || m.Durations[0] != 0.03333 || m.DurationMS[0] != 33 {
		t.Fatalf("meta %+v", m)
	}
	notes := strings.Join(res.Notes, "\n")
	for _, want := range []string{"no clip contract: 4 frames at 30 fps", "event a at 0.05 s falls between frames: put on frame 2",
		"frame 2 has events a and b; the strip holds one a frame and keeps a"} {
		if !strings.Contains(notes, want) {
			t.Fatalf("notes %q lack %q", notes, want)
		}
	}
	// The fitted cell holds every frame with a margin, the root in the middle of the width and
	// the figure's lowest pixel just above the bottom margin.
	if m.Cell%2 != 0 || m.Root[0] != float64(m.Cell)/2 {
		t.Fatalf("cell %d root %v", m.Cell, m.Root)
	}
	box := image.Rectangle{}
	for _, name := range m.Images {
		img := readPNG(t, filepath.Join(dir, name))
		box = box.Union(extent(img, img.Bounds()))
	}
	if box.Min.X < margin || box.Min.Y < margin || box.Max.X > m.Cell-margin || box.Max.Y > m.Cell-margin || box.Max.Y < m.Cell-margin-2 {
		t.Fatalf("cell %d, figure %v", m.Cell, box)
	}
	if want := 2 * (int(math.Ceil(379-200)) + margin); m.Cell < want-2 || m.Cell > want+2 {
		t.Fatalf("cell %d, want about %d", m.Cell, want)
	}
}

func TestHiddenSlots(t *testing.T) {
	p := figure(t, `,
		{"op": "anim", "name": "still"},
		{"op": "clip", "anim": "still", "frames": 1, "fps": 10, "cell": 300, "feet": 280},
		{"op": "pose", "anim": "still", "frame": 0, "bones": {"torso": {"rotate": 0}}}`)
	dir := t.TempDir()
	if _, err := Strip(p, Cells{Anim: "still", Hidden: []string{"sleeve", "hand"}}, dir); err != nil {
		t.Fatal(err)
	}
	img := readPNG(t, filepath.Join(dir, "still.png"))
	if e := extent(img, img.Bounds()); e.Max.X > 191 {
		t.Fatalf("hidden arm drawn: %v", e)
	}
	if _, err := Strip(p, Cells{Anim: "still", Hidden: []string{"tail"}}, dir); err == nil || !strings.Contains(err.Error(), `no slot "tail"`) {
		t.Fatalf("error %v", err)
	}
	if _, err := Strip(p, Cells{Anim: "run"}, dir); err == nil || !strings.Contains(err.Error(), "there are: still") {
		t.Fatalf("error %v", err)
	}
}

// Sizes nothing could hold are refused before they are tried.
func TestExportLimits(t *testing.T) {
	const anim = "wave"
	p := figure(t, `, {"op": "anim", "name": "wave"}, {"op": "pose", "anim": "wave", "frame": 2, "bones": {"forearm": {"rotate": 20}}}`)
	dir := t.TempDir()
	for _, c := range []struct {
		o    Cells
		want string
	}{
		{Cells{Cell: 5000, Feet: 10}, "at most 4096"},
		{Cells{Cell: 100, Feet: 90, SS: 9}, "at most 4 samples"},
		{Cells{Cell: 100, Feet: 90, Scale: 1e9}, "at most 1000"},
		{Cells{Scale: 900}, "give a smaller scale"},
	} {
		c.o.Anim = anim
		if _, err := Strip(p, c.o, dir); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: error %v, want %q", c.o, err, c.want)
		}
	}
	p.Meta.Clips = map[string]*project.Clip{anim: {Frames: 60, FPS: 30}}
	if _, err := Strip(p, Cells{Anim: anim, Cell: 4000, Feet: 10, Scale: 0.01}, dir); err == nil || !strings.Contains(err.Error(), "960 million px") {
		t.Errorf("60 frames of 4000 px: error %v", err)
	}
	if _, err := GodotScene(p, Godot{FPS: 1e9}, dir); err == nil || !strings.Contains(err.Error(), "at most 240") {
		t.Errorf("bake_fps: error %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("refused exports left %v", left)
	}
}

// Fewer frames than the last time: the rest of those go, for who takes them by their names would
// take them too. What that export did not make stays, and is told.
func TestFramesOfAnEarlierExport(t *testing.T) {
	p := figure(t, `,{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 12, "fps": 12, "cell": 400, "feet": 290}`)
	dir := filepath.Join(p.Dir, project.OutDir, "frames")
	pictures := func() string {
		var out []string
		found, _ := filepath.Glob(filepath.Join(dir, "*.png"))
		for _, f := range found {
			out = append(out, strings.TrimSuffix(filepath.Base(f), ".png"))
		}
		return strings.Join(out, " ")
	}
	export := func(frames int, want, note string) {
		t.Helper()
		p.Meta.Clips["a"].Frames = frames
		res, err := Frames(p, Cells{Anim: "a"}, dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := pictures(); got != want {
			t.Errorf("%d frames: the folder holds %s, want %s", frames, got, want)
		}
		if got := strings.Join(res.Notes, "; "); !strings.Contains(got, note) || note == "" && got != "" {
			t.Errorf("%d frames: notes %q, want %q", frames, got, note)
		}
	}
	export(12, "a_00 a_01 a_02 a_03 a_04 a_05 a_06 a_07 a_08 a_09 a_10 a_11", "")
	export(12, "a_00 a_01 a_02 a_03 a_04 a_05 a_06 a_07 a_08 a_09 a_10 a_11", "")
	export(3, "a_0 a_1 a_2", "removed, as this export has other frames than the one before: a_00.png to a_11.png (12 pictures)")
	export(2, "a_0 a_1", "than the one before: a_2.png")
	for _, f := range []string{"a_7.png", "a_8.png", "a_x.png", "b_1.png", "a_9.png", "a_9.json"} { // drawn by hand, another clip's, the strip of a clip a_9
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	export(1, "a_0 a_7 a_8 a_9 a_x b_1", "a_1.png; also there, though not of this export: a_7.png to a_8.png (2 pictures); who takes")
}
