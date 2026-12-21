// SPDX-License-Identifier: MIT OR Apache-2.0

package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/kit"
	"github.com/smoreg/senor-huesos/internal/par"
	"github.com/smoreg/senor-huesos/internal/project"
)

// workspace is a root folder with the part pictures of a torso and an arm in art/.
func workspace(t *testing.T) *Env {
	t.Helper()
	root := t.TempDir()
	art := filepath.Join(root, "art")
	os.MkdirAll(art, 0o755)
	capsule := func(ax, ay, bx, by, r float64) func(x, y float64) bool {
		a, b := geom.Vec{X: ax, Y: ay}, geom.Vec{X: bx, Y: by}
		d := b.Sub(a)
		return func(x, y float64) bool {
			p := geom.Vec{X: x, Y: y}
			return p.Dist(a.Add(d.Scale(math.Max(0, math.Min(1, p.Sub(a).Dot(d)/d.Dot(d)))))) <= r
		}
	}
	rect := func(x0, y0, x1, y1 float64) func(x, y float64) bool {
		return func(x, y float64) bool { return x >= x0 && x < x1 && y >= y0 && y < y1 }
	}
	// The arm's parts end square at the elbow: bending opens a wedge between them.
	for name, in := range map[string]func(x, y float64) bool{
		"torso": capsule(200, 240, 200, 140, 40), "upper": rect(210, 118, 280, 142), "fore": rect(280, 120, 350, 140)} {
		img := image.NewNRGBA(image.Rect(0, 0, 400, 300))
		for y := range 300 {
			for x := range 400 {
				if in(float64(x)+0.5, float64(y)+0.5) {
					img.SetNRGBA(x, y, color.NRGBA{200, uint8(len(name) * 40), 90, 255})
				}
			}
		}
		f, _ := os.Create(filepath.Join(art, name+".png"))
		png.Encode(f, img)
		f.Close()
	}
	e, err := NewEnv(root)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// do runs a command and returns its data as a JSON object.
func do(t *testing.T, e *Env, tool, args string) (map[string]any, *Answer) {
	t.Helper()
	a, err := Find(tool).Run(e, json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s %s: %v", tool, args, err)
	}
	var m map[string]any
	if err := json.Unmarshal(a.JSON(false), &m); err != nil {
		t.Fatalf("%s answer %s: %v", tool, a.JSON(false), err)
	}
	if _, ok := m["ms"].(map[string]any)["total"]; !ok {
		t.Fatalf("%s: no times in %s", tool, a.JSON(false))
	}
	return m, a
}

func fails(t *testing.T, e *Env, tool, args, want string) {
	t.Helper()
	_, err := Find(tool).Run(e, json.RawMessage(args))
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s %s: error %v, want %q", tool, args, err, want)
	}
}

const buildOps = `[
	{"op": "add_bone", "name": "torso", "from": [200, 270], "to": [200, 140]},
	{"op": "add_bone", "name": "upper_arm", "parent": "torso", "from": [210, 130], "to": [280, 130]},
	{"op": "add_bone", "name": "forearm", "parent": "upper_arm", "from": [280, 130], "to": [350, 130]},
	{"op": "add_part", "name": "torso", "image": "art/torso.png", "bone": "torso"},
	{"op": "add_part", "name": "upper", "image": "art/upper.png", "bone": "upper_arm"},
	{"op": "add_part", "name": "fore", "image": "art/fore.png", "bone": "forearm"}]`

const swingOps = `[
	{"op": "anim", "name": "swing"},
	{"op": "clip", "anim": "swing", "frames": 4, "fps": 10, "cell": 200, "feet": 180, "scale": 0.5, "hit": [2]},
	{"op": "pose", "anim": "swing", "frame": 0, "bones": {"upper_arm": {"rotate": 0}}},
	{"op": "pose", "anim": "swing", "frame": 3, "bones": {"upper_arm": {"rotate": -30}}}]`

func size(t *testing.T, p Picture) image.Point {
	t.Helper()
	c, err := png.DecodeConfig(bytes.NewReader(p.PNG))
	if err != nil {
		t.Fatal(err)
	}
	if c.Width != p.W || c.Height != p.H {
		t.Fatalf("picture %s says %dx%d, is %dx%d", p.Name, p.W, p.H, c.Width, c.Height)
	}
	return image.Point{X: c.Width, Y: c.Height}
}

func TestWholeLoop(t *testing.T) {
	e := workspace(t)
	m, _ := do(t, e, "new", `{"project": "hero", "canvas": [400, 300], "root": [200, 280]}`)
	if p := m["project"].(map[string]any); p["step"] != 1.0 || p["bones"] != 1.0 {
		t.Fatalf("new %v", m)
	}
	m, a := do(t, e, "edit", `{"project": "hero", "label": "arm", "ops": `+buildOps+`}`)
	if m["step"] != 2.0 || m["checks"].(map[string]any)["ok"] != true || len(a.Pictures) != 1 {
		t.Fatalf("edit %v, %d pictures", m, len(a.Pictures))
	}
	size(t, a.Pictures[0]) // before and after

	m, a = do(t, e, "edit", `{"project": "hero", "ops": `+swingOps+`}`)
	if m["step"] != 3.0 || len(a.Pictures) != 1 || a.Pictures[0].Name != "swing.png" {
		t.Fatalf("edit %v %v", m, a.Pictures)
	}
	// Four frames of at most 360 px in a row.
	if s := size(t, a.Pictures[0]); s.X < 900 || s.X > 4*(360+6) {
		t.Fatalf("sheet %v", s)
	}

	m, _ = do(t, e, "info", `{"project": "hero"}`)
	if p := m; p["step"] != 3.0 || p["slots"] != 3.0 || p["anims"].([]any)[0].(map[string]any)["keys"] != 2.0 {
		t.Fatalf("info %v", m)
	}
	m, _ = do(t, e, "info", `{"project": "hero", "what": "rig"}`)
	fore := m["bones"].([]any)[3].(map[string]any)
	if fore["name"] != "forearm" || fore["from"].([]any)[0] != 280.0 || fore["angle"] != 0.0 || fore["length"] != 70.0 {
		t.Fatalf("rig %v", fore)
	}
	m, _ = do(t, e, "info", `{"project": "hero", "what": "anim", "anim": "swing"}`)
	keys, _ := json.Marshal(m["keys"])
	if !strings.Contains(string(keys), "clip 4 frames at 10 fps (0.4 s), hit [2]") || !strings.Contains(string(keys), "bone upper_arm rotate: f0 0, f3 -30") {
		t.Fatalf("keys %s", keys)
	}
	m, _ = do(t, e, "info", `{"project": "hero", "what": "pose", "anim": "swing", "frame": 3}`)
	if b := m["bones"].([]any)[2].(map[string]any); b["angle"] != -30.0 || m["pose"] != "swing f3" {
		t.Fatalf("pose %v", b)
	}
	if m, _ = do(t, e, "info", `{"what": "ops"}`); len(m["ops"].([]any)) < 20 {
		t.Fatalf("ops help %v", m)
	}

	m, _ = do(t, e, "export", `{"project": "hero", "target": "strip", "out": "game"}`)
	strip := m["written"].(map[string]any)["swing"].(map[string]any)
	if strip["files"].([]any)[0] != "game/swing.png" {
		t.Fatalf("export %v", m)
	}
	if _, err := os.Stat(filepath.Join(e.Root, "game", "swing.json")); err != nil {
		t.Fatal(err)
	}
	m, _ = do(t, e, "export", `{"project": "hero", "target": "godot_scene", "out": "game/scene", "res": "res://hero"}`)
	if _, err := os.Stat(filepath.Join(e.Root, "game", "scene", "hero.tscn")); err != nil {
		t.Fatalf("%v: %v", m, err)
	}
	// An error stops the export; force goes on.
	do(t, e, "edit", `{"project": "hero", "picture": false, "ops": [{"op": "clip", "anim": "swing", "events": {"hit": [1]}}, {"op": "event", "anim": "swing", "name": "hit", "frame": 1, "delete": true}]}`)
	fails(t, e, "export", `{"project": "hero", "target": "strip", "out": "game"}`, "nothing was exported (force exports anyway): swing: event hit")
	do(t, e, "export", `{"project": "hero", "target": "strip", "out": "game", "force": true}`)
}

func TestRenderShots(t *testing.T) {
	e := workspace(t)
	do(t, e, "new", `{"project": "hero", "canvas": [400, 300], "root": [200, 280]}`)
	do(t, e, "edit", `{"project": "hero", "ops": `+buildOps+`}`)
	do(t, e, "edit", `{"project": "hero", "ops": `+swingOps+`}`)
	do(t, e, "edit", `{"project": "hero", "ops": [{"op": "ref", "name": "torso", "image": "art/torso.png"}]}`)
	for _, c := range []struct {
		args  string
		shots int // cells drawn
		check func(m map[string]any)
	}{
		{`"anim": "swing", "frame": 3, "overlays": ["names", "mesh"]`, 1, nil},
		{`"anim": "swing", "sheet": true`, 4, nil},
		{`"poses": [{"bones": {"upper_arm": {"angle": 80}}}, {"bones": {"forearm": {"rotate": 20}}}]`, 2, nil},
		{`"sweep": {"bone": "forearm", "step": 30, "limit": 60}`, 5, func(m map[string]any) {
			if m["shots"].([]any)[0] != "forearm -60°" {
				t.Errorf("sweep %v", m["shots"])
			}
		}},
		{`"ref": "torso"`, 2, nil},
		{`"ref": "torso", "ref_over": true`, 1, nil},
		{`"anim": "swing", "frame": 3, "compare": 2`, 3, nil},
		{`"overlays": ["weights:forearm", "joints", "bones"]`, 1, nil},
	} {
		if c.args == `"anim": "swing", "frame": 3, "compare": 2` {
			fails(t, e, "render", `{"project": "hero", `+c.args+`}`, `step 2: no animation "swing"`)
			c.args = `"compare": 2`
		}
		m, a := do(t, e, "render", `{"project": "hero", `+c.args+`}`)
		if len(a.Pictures) != 1 {
			t.Fatalf("%s: %d pictures", c.args, len(a.Pictures))
		}
		n := len(m["shots"].([]any))
		if strings.Contains(c.args, "compare") {
			n = 3
		} else if strings.Contains(c.args, `"ref"`) && !strings.Contains(c.args, "ref_over") {
			n++
		}
		if n != c.shots {
			t.Fatalf("%s: %d shots, want %d (%v)", c.args, n, c.shots, m["shots"])
		}
		size(t, a.Pictures[0])
		if c.check != nil {
			c.check(m)
		}
	}
	// An unchanged setup differs from the step before only where the reference op changed nothing.
	m, _ := do(t, e, "render", `{"project": "hero", "compare": 3}`)
	if m["changed_px"] != 0.0 {
		t.Fatalf("changed %v", m["changed_px"])
	}
	m, _ = do(t, e, "render", `{"project": "hero", "parts": true}`)
	if len(m["parts"].([]any)) != 3 {
		t.Fatalf("parts %v", m)
	}
	fails(t, e, "render", `{"project": "hero", "overlays": ["bone"]}`, "the overlays are")
	fails(t, e, "render", `{"project": "hero", "frmae": 3}`, `unknown field "frmae" (fields: project, anim, frame,`)
	fails(t, e, "render", `{"project": "../hero"}`, "outside the root")
}

func TestJointRangeAndCrops(t *testing.T) {
	e := workspace(t)
	do(t, e, "new", `{"project": "hero", "canvas": [400, 300], "root": [200, 280]}`)
	do(t, e, "edit", `{"project": "hero", "ops": `+buildOps+`}`)
	m, _ := do(t, e, "check", `{"project": "hero", "joint": {"bone": "forearm"}}`)
	j := m["joint"].(map[string]any)
	if j["from"].(float64) >= 0 || j["to"].(float64) <= 0 || !strings.Contains(j["above"].(string), "upper / fore") {
		t.Fatalf("joint %v", j)
	}
	do(t, e, "edit", `{"project": "hero", "ops": [{"op": "anim", "name": "bend"}, {"op": "clip", "anim": "bend", "frames": 3, "fps": 6},
		{"op": "pose", "anim": "bend", "frame": 0, "bones": {"forearm": {"rotate": 0}}}, {"op": "pose", "anim": "bend", "frame": 2, "bones": {"forearm": {"rotate": 60}}}]}`)
	m, a := do(t, e, "check", `{"project": "hero", "checks": ["gaps"], "crops": 2}`)
	rep := m["report"].(map[string]any)
	if len(rep["findings"].([]any)) == 0 || len(a.Pictures) != 1 || m["notes"] != nil {
		t.Fatalf("report %v, notes %v", rep, m["notes"])
	}

	// One picture holds so many close-ups: asked for more, the answer says what it left out.
	var more []string
	for i := range maxCrops {
		more = append(more, fmt.Sprintf(`{"op": "anim", "name": "b%[1]d"}, {"op": "clip", "anim": "b%[1]d", "frames": 1, "fps": 6}, {"op": "copy_pose", "anim": "b%[1]d", "from_anim": "bend", "from_frame": 2, "to_frame": 0}`, i))
	}
	do(t, e, "edit", `{"project": "hero", "picture": false, "checks": [], "ops": [`+strings.Join(more, ", ")+`]}`)
	for crops, want := range map[int]string{maxCrops: "<nil>", 40: "[the close-ups show the first 12 of 13 findings"} {
		m, _ = do(t, e, "check", fmt.Sprintf(`{"project": "hero", "checks": ["gaps"], "crops": %d}`, crops))
		if got := fmt.Sprint(m["notes"]); !strings.HasPrefix(got, want) {
			t.Errorf("%d close-ups asked for: notes %s, want %s", crops, got, want)
		}
	}
}

func TestUndoRedo(t *testing.T) {
	e := workspace(t)
	do(t, e, "new", `{"project": "hero", "canvas": [400, 300]}`)
	bones := func() float64 {
		m, _ := do(t, e, "info", `{"project": "hero"}`)
		return m["bones"].(float64)
	}
	add := func(name string) {
		do(t, e, "edit", `{"project": "hero", "picture": false, "checks": [], "ops": [{"op": "add_bone", "name": "`+name+`", "from": [200, 200], "to": [200, 100]}]}`)
	}
	add("a") // step 2
	add("b") // step 3
	if bones() != 3 {
		t.Fatal("two bones expected beside the root")
	}
	do(t, e, "history", `{"project": "hero", "action": "undo"}`) // 4: shows 2
	if bones() != 2 {
		t.Fatal("undo")
	}
	add("c")                                                     // 5
	do(t, e, "history", `{"project": "hero", "action": "undo"}`) // 6: shows 2
	m, _ := do(t, e, "history", `{"project": "hero", "action": "redo"}`)
	if m["shows"] != 5.0 || bones() != 3 {
		t.Fatalf("redo %v", m)
	}
	do(t, e, "history", `{"project": "hero", "action": "undo"}`)
	do(t, e, "history", `{"project": "hero", "action": "undo"}`) // back to the empty project
	if bones() != 1 {
		t.Fatal("undo twice")
	}
	fails(t, e, "history", `{"project": "hero", "action": "undo"}`, "nothing to undo")
	do(t, e, "history", `{"project": "hero", "action": "goto", "step": 3}`)
	if bones() != 3 {
		t.Fatal("goto")
	}
	m, _ = do(t, e, "history", `{"project": "hero"}`)
	if m["now"] != 3.0 || len(m["steps"].([]any)) != 10 {
		t.Fatalf("history %v", m)
	}
}

func TestTimeline(t *testing.T) {
	step := func(n, back int) project.Step { return project.Step{N: n, Back: back} }
	for _, c := range []struct {
		steps  []project.Step
		states []int
		at     int
	}{
		{[]project.Step{step(1, 0), step(2, 0), step(3, 0)}, []int{1, 2, 3}, 2},
		{[]project.Step{step(1, 0), step(2, 0), step(3, 0), step(4, 2), step(5, 1)}, []int{1, 2, 3}, 0},
		{[]project.Step{step(1, 0), step(2, 0), step(3, 0), step(4, 2), step(5, 0), step(6, 2)}, []int{1, 2, 5}, 1},
		{[]project.Step{step(1, 0), step(2, 0), step(3, 0), step(4, 1), step(5, 0), step(6, 3)}, []int{1, 5, 3}, 2},
	} {
		states, at := timeline(c.steps)
		if !slices.Equal(states, c.states) || at != c.at {
			t.Errorf("timeline %v: %v at %d, want %v at %d", c.steps, states, at, c.states, c.at)
		}
	}
}

// hero is a workspace with a built project of three steps.
func hero(t *testing.T) *Env {
	t.Helper()
	e := workspace(t)
	do(t, e, "new", `{"project": "hero", "canvas": [400, 300], "root": [200, 280]}`)
	do(t, e, "edit", `{"project": "hero", "ops": `+buildOps+`}`)
	do(t, e, "edit", `{"project": "hero", "ops": `+swingOps+`}`)
	return e
}

func TestDryRun(t *testing.T) {
	e := hero(t)
	m, a := do(t, e, "edit", `{"project": "hero", "dry_run": true, "ops": [{"op": "add_part", "name": "pad", "image": "art/upper.png", "bone": "torso"}]}`)
	if m["step"] != nil || m["checks"].(map[string]any)["ok"] != true || len(a.Pictures) != 1 {
		t.Fatalf("dry run %v, %d pictures", m, len(a.Pictures))
	}
	if _, err := os.Stat(filepath.Join(e.Root, "hero", "images", "pad.png")); err == nil {
		t.Fatal("a dry run wrote a picture")
	}
	if m, _ := do(t, e, "info", `{"project": "hero"}`); m["step"] != 3.0 || m["slots"] != 3.0 {
		t.Fatalf("after a dry run: %v", m)
	}
}

func TestEditPictures(t *testing.T) {
	e := hero(t)
	// Nothing to see: words instead of two equal pictures.
	m, a := do(t, e, "edit", `{"project": "hero", "ops": [{"op": "feet", "bones": ["torso"]}]}`)
	if len(a.Pictures) != 0 || m["setup_pose"] != "looks the same as before" {
		t.Fatalf("%v, %d pictures", m, len(a.Pictures))
	}
	// A picture for each animation, three at most.
	m, a = do(t, e, "edit", `{"project": "hero", "ops": [{"op": "anim", "name": "a", "from": "swing"}, {"op": "anim", "name": "b", "from": "swing"},
		{"op": "anim", "name": "c", "from": "swing"}, {"op": "anim", "name": "d", "from": "swing"}]}`)
	if len(a.Pictures) != 3 || a.Pictures[0].Name != "a.png" || len(m["not_drawn"].([]any)) != 1 {
		t.Fatalf("%v, %d pictures", m, len(a.Pictures))
	}
	_, a = do(t, e, "edit", `{"project": "hero", "picture": false, "ops": [{"op": "anim", "name": "d", "delete": true}]}`)
	if len(a.Pictures) != 0 {
		t.Fatal("drew a picture nobody wanted")
	}
}

// Of a long animation the frames an edit changed are drawn.
func TestChangedFrames(t *testing.T) {
	e := hero(t)
	load := func() *project.Project {
		p, err := project.Load(filepath.Join(e.Root, "hero"))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	do(t, e, "edit", `{"project": "hero", "ops": [{"op": "anim", "name": "long"}, {"op": "clip", "anim": "long", "frames": 40, "fps": 20},
		{"op": "pose", "anim": "long", "frame": 0, "bones": {"forearm": {"rotate": 0}}}, {"op": "pose", "anim": "long", "frame": 39, "bones": {"forearm": {"rotate": 0}}}]}`)
	before := load()
	do(t, e, "edit", `{"project": "hero", "ops": [{"op": "pose", "anim": "long", "frame": 10, "bones": {"forearm": {"rotate": 0}}},
		{"op": "pose", "anim": "long", "frame": 13, "bones": {"forearm": {"rotate": 30}}}, {"op": "pose", "anim": "long", "frame": 16, "bones": {"forearm": {"rotate": 0}}}]}`)
	after := load()
	times, _ := after.FrameTimes(after.Sk.Anim("long"))
	if got := changedFrames(before, after, "long", times, 12); !slices.Equal(got, []int{11, 12, 13, 14, 15}) {
		t.Fatalf("changed frames %v", got)
	}
	if got := changedFrames(before, after, "long", times, 3); !slices.Equal(got, []int{11, 13, 15}) {
		t.Fatalf("three of them %v", got)
	}
	if got := changedFrames(after, after, "long", times, 4); !slices.Equal(got, []int{0, 13, 26, 39}) {
		t.Fatalf("nothing changed: %v", got)
	}
	if got := changedFrames(before, after, "long", times[:6], 12); !slices.Equal(got, []int{0, 1, 2, 3, 4, 5}) {
		t.Fatalf("a short one: %v", got)
	}
}

func TestMisfits(t *testing.T) {
	e := hero(t)
	for _, c := range []struct{ tool, args, want string }{
		{"export", `"target": "godot_scene", "anim": "swing", "cell": 3`, "target godot_scene does not use anim, cell"},
		{"export", `"target": "spine", "res": "res://x"`, "target spine does not use res"},
		{"export", `"target": "strip", "name": "x"`, "target strip does not use name"},
		{"export", `"target": "gif"`, `target "gif": give strip`},
		{"export", `"target": "spine", "out": "hero"`, "the project's own files"},
		{"export", `"target": "spine", "out": "hero/images/x"`, "the project's own files"},
		{"render", `"anim": "swing", "frame": 1, "sheet": true`, "give one of frame, sheet"},
		{"render", `"parts": true, "overlays": ["mesh"]`, "parts does not use overlays"},
		{"render", `"poses": [{}], "anim": "swing"`, "poses does not use anim"},
		{"render", `"ref_over": true`, "ref_over needs ref"},
		{"render", `"frame": 1`, "frames need an anim"},
	} {
		fails(t, e, c.tool, `{"project": "hero", `+c.args+`}`, c.want)
	}
	fails(t, e, "new", `{"project": "x", "from": "art", "canvas": [1, 1]}`, "does not use canvas")
	fails(t, e, "new", `{"project": "x", "canvas": [10, 10], "skip": ["a"]}`, "an empty project does not use skip")
	fails(t, e, "new", `{"project": "hero", "canvas": [10, 10]}`, "already holds a project")
}

// A hand edit of the files is a step that undo goes back over.
func TestUndoOutsideChange(t *testing.T) {
	e := hero(t)
	path := filepath.Join(e.Root, "hero", project.SkeletonFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	moved := bytes.Replace(data, []byte(`"name": "torso", "parent": "root"`), []byte(`"name": "torso", "parent": "root", "scaleX": 2`), 1)
	if bytes.Equal(moved, data) {
		t.Fatalf("no torso in %s", data)
	}
	os.WriteFile(path, moved, 0o644)
	m, a := do(t, e, "history", `{"project": "hero", "action": "undo"}`)
	if m["shows"] != 3.0 || m["step"] != 5.0 || len(a.Pictures) != 1 || !strings.Contains(fmt.Sprint(m["notes"]), "changed outside huesos: step 4 holds them") {
		t.Fatalf("undo %v", m)
	}
	if now, _ := os.ReadFile(path); !bytes.Equal(now, data) {
		t.Fatal("undo did not bring the file back")
	}
	m, _ = do(t, e, "history", `{"project": "hero", "action": "redo"}`)
	if now, _ := os.ReadFile(path); m["shows"] != 4.0 || !bytes.Contains(now, []byte(`"scaleX": 2`)) || m["notes"] != nil {
		t.Fatalf("redo lost the hand edit: %v", m)
	}
	// So does an edit that comes after it, and says so.
	os.WriteFile(path, data, 0o644)
	if m, _ = do(t, e, "edit", `{"project": "hero", "ops": [{"op": "anim", "name": "z"}]}`); m["step"] != 8.0 || !strings.Contains(fmt.Sprint(m["notes"]), "step 7 holds them") {
		t.Fatalf("edit %v", m)
	}
}

// Edits started at once take turns: each is saved as its own step, none is lost or failed.
func TestEditsTakeTurns(t *testing.T) {
	e := hero(t)
	const n = 12
	errs := make(chan error, n)
	for i := range n {
		go func() {
			args := fmt.Sprintf(`{"project": "hero", "picture": false, "checks": [], "ops": [{"op": "event", "anim": "swing", "name": "e%d", "frame": 1}]}`, i)
			_, err := Find("edit").Run(e, json.RawMessage(args))
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	m, _ := do(t, e, "history", `{"project": "hero"}`)
	steps := m["steps"].([]any)
	if len(steps) != 3+n {
		t.Fatalf("%d steps after %d edits on 3: %v", len(steps), n, steps)
	}
	for i, s := range steps {
		if s := s.(map[string]any); s["step"] != float64(i+1) || s["label"] == "changed outside huesos" {
			t.Fatalf("step %d: %v", i+1, s)
		}
	}
	data, err := os.ReadFile(filepath.Join(e.Root, "hero", project.SkeletonFile))
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		if !bytes.Contains(data, fmt.Appendf(nil, `"e%d"`, i)) {
			t.Errorf("event e%d was lost", i)
		}
	}
}

// A picture changed outside huesos is kept as a step: an earlier step shows its old picture,
// A project in a folder that cannot be written can be looked at, and says why it cannot change.
func TestReadOnlyProject(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions do not hold here")
	}
	e := hero(t)
	dir := filepath.Join(e.Root, "hero")
	mode := func(files, folders os.FileMode) {
		filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				return os.Chmod(path, folders)
			}
			return os.Chmod(path, files)
		})
	}
	t.Cleanup(func() { mode(0o644, 0o755) })
	for _, left := range []bool{true, false} { // with the lock files of earlier edits, and without them
		if !left {
			mode(0o644, 0o755)
			for _, f := range []string{project.LockFile, project.GateFile} {
				if err := os.Remove(filepath.Join(dir, project.HistoryDir, f)); err != nil {
					t.Fatal(err)
				}
			}
		}
		mode(0o444, 0o555)
		do(t, e, "info", `{"project": "hero"}`)
		do(t, e, "check", `{"project": "hero"}`)
		do(t, e, "render", `{"project": "hero", "anim": "swing", "frame": 2}`)
		if m, _ := do(t, e, "history", `{"project": "hero"}`); len(m["steps"].([]any)) != 3 {
			t.Fatalf("history: %v", m)
		}
		do(t, e, "render", `{"project": "hero", "compare": 2}`)
		do(t, e, "export", `{"project": "hero", "target": "spine", "out": "shipped"}`)
		do(t, e, "edit", `{"project": "hero", "dry_run": true, "ops": [{"op": "anim", "name": "z"}]}`)
		fails(t, e, "edit", `{"project": "hero", "ops": [{"op": "anim", "name": "z"}]}`, "cannot be changed: its folder cannot be written")
		fails(t, e, "history", `{"project": "hero", "action": "undo"}`, "its folder cannot be written")
	}
}

// tree is every file of a folder and what it holds, but for the lock's.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == project.LockFile || d.Name() == project.GateFile {
			return err
		}
		data, err := os.ReadFile(path)
		out[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Wherever a change cannot be written, nothing of it is: it can be tried again as it is.
func TestChangeIsAllOrNothing(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions do not hold here")
	}
	e := hero(t)
	dir := filepath.Join(e.Root, "hero")
	var pic bytes.Buffer // one the history has no copy of
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	draw.Draw(img, img.Rect, image.White, image.Point{}, draw.Src)
	png.Encode(&pic, img)
	os.WriteFile(filepath.Join(e.Root, "art", "new.png"), pic.Bytes(), 0o644)
	add := `{"project": "hero", "ops": [{"op": "add_part", "name": "extra", "image": "art/new.png", "bone": "forearm", "at": [300, 100]}]}`
	back := `{"project": "hero", "action": "goto", "step": 4}`
	whole := func(tool, args string, folders ...string) {
		t.Helper()
		was := tree(t, dir)
		for _, f := range folders {
			f = filepath.Join(dir, f)
			os.Chmod(f, 0o555)
			t.Cleanup(func() { os.Chmod(f, 0o755) })
			fails(t, e, tool, args, "cannot be written: permission denied")
			if now := tree(t, dir); !maps.Equal(now, was) {
				t.Errorf("%s with %s closed left %v of %v", tool, f, project.SortedKeys(now), project.SortedKeys(was))
			}
			os.Chmod(f, 0o755)
		}
	}
	whole("edit", add, "images", ".history", ".history/pictures")
	do(t, e, "edit", add) // 4
	os.Remove(filepath.Join(dir, "images", "extra.png"))
	do(t, e, "edit", `{"project": "hero", "ops": [{"op": "delete_part", "slot": "extra"}]}`)
	whole("history", back, "images", ".history")
	do(t, e, "history", back)
	if _, err := os.Stat(filepath.Join(dir, "images", "extra.png")); err != nil {
		t.Error(err)
	}
}

// When the files of a project do not open, its history still does: it lists the steps, says how to
// go back, and what it replaces lies beside them.
func TestHistoryOfBrokenFiles(t *testing.T) {
	for _, c := range []struct {
		name, file, data string // "" for no file
		info, notes      string
	}{
		{"cut short", project.SkeletonFile, `{"bones": [`, "breaks off before its end; history action=goto step=3 brings back its newest step", "skeleton.json lies in"},
		{"gone", project.SkeletonFile, "", "it has no skeleton.json; history action=goto step=3 brings", ""},
		{"lost", project.MetaFile, "", "else the skeleton has no room for; history action=goto step=3 brings", ""},
		{"not huesos's", project.MetaFile, `{"format": 99}`, "format 99, and this version of huesos reads format 1; history action=goto step=3 brings", "huesos.json lies in"},
	} {
		e := hero(t)
		path := filepath.Join(e.Root, "hero", c.file)
		good, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		os.Remove(path)
		if c.data != "" {
			os.WriteFile(path, []byte(c.data), 0o644)
		}
		for _, tool := range []string{"info", "render", "check", "edit"} {
			args := `{"project": "hero"}`
			if tool == "edit" {
				args = `{"project": "hero", "ops": [{"op": "anim", "name": "z"}]}`
			}
			fails(t, e, tool, args, c.info)
		}
		fails(t, e, "new", `{"project": "hero", "canvas": [10, 10]}`, "already holds a project")
		fails(t, e, "new", `{"project": "hero", "canvas": [10, 10]}`, "history action=goto step=3 brings")
		m, _ := do(t, e, "history", `{"project": "hero"}`)
		if len(m["steps"].([]any)) != 3 || m["now"] != nil || !strings.Contains(fmt.Sprint(m["notes"]), c.info) {
			t.Errorf("%s: history %v", c.name, m)
		}
		fails(t, e, "history", `{"project": "hero", "action": "redo"}`, "nothing to redo after step 3")
		m, a := do(t, e, "history", `{"project": "hero", "action": "undo"}`) // undoes what broke it
		if m["shows"] != 3.0 || m["step"] != 4.0 || len(a.Pictures) != 1 || (m["notes"] != nil) != (c.notes != "") || !strings.Contains(fmt.Sprint(m["notes"]), c.notes) {
			t.Errorf("%s: undo %v", c.name, m)
		}
		if now, _ := os.ReadFile(path); !bytes.Equal(now, good) {
			t.Errorf("%s: undo did not bring %s back", c.name, c.file)
		}
		if c.notes != "" {
			if kept, _ := os.ReadFile(filepath.Join(e.Root, "hero", project.HistoryDir, "0004-replaced", c.file)); string(kept) != c.data {
				t.Errorf("%s: kept %q", c.name, kept)
			}
		}
		if m, _ = do(t, e, "history", `{"project": "hero", "action": "goto", "step": 2}`); m["shows"] != 2.0 || m["notes"] != nil {
			t.Errorf("%s: goto %v", c.name, m)
		}
	}
}

// A name that is no project's is an answer, and leaves no folder behind.
func TestNoSuchProject(t *testing.T) {
	e := workspace(t)
	for tool, args := range map[string]string{"info": "", "render": "", "check": "", "history": "", "export": `, "target": "spine"`, "edit": `, "ops": [{"op": "anim", "name": "z"}]`} {
		for _, name := range []string{"nobody", "art"} {
			fails(t, e, tool, `{"project": "`+name+`"`+args+`}`, "it has no skeleton.json")
		}
	}
	if _, err := os.Stat(filepath.Join(e.Root, "nobody")); err == nil {
		t.Error("a folder was made for it")
	}
	if _, err := os.Stat(filepath.Join(e.Root, "art", project.HistoryDir)); err == nil {
		t.Error("a history was made in a folder of pictures")
	}
}

// Where no step can be written the history says what it cannot keep.
func TestHistoryInAReadOnlyFolder(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions do not hold here")
	}
	e := hero(t)
	dir := filepath.Join(e.Root, "hero")
	skel, history := filepath.Join(dir, project.SkeletonFile), filepath.Join(dir, project.HistoryDir)
	for _, c := range []struct {
		change func()
		note   string
	}{
		{func() {}, "<nil>"},
		{func() {
			data, _ := os.ReadFile(skel)
			os.WriteFile(skel, append(data, '\n', '\n'), 0o644) // it says the same
		}, "<nil>"},
		{func() {
			data, _ := os.ReadFile(skel)
			os.WriteFile(skel, bytes.Replace(data, []byte(`"parent": "root"`), []byte(`"parent": "root", "scaleX": 2`), 1), 0o644)
		}, "not what the newest step holds"},
		{func() { os.Rename(history, filepath.Join(e.Root, "steps")) }, "no steps yet"},
	} {
		c.change()
		mode := func(m os.FileMode) { os.Chmod(dir, m); os.Chmod(history, m) }
		mode(0o555)
		t.Cleanup(func() { mode(0o755) })
		m, _ := do(t, e, "history", `{"project": "hero"}`)
		mode(0o755)
		if got := fmt.Sprint(m["notes"]); !strings.Contains(got, c.note) || (m["now"] != nil) != (c.note == "<nil>") {
			t.Errorf("want %q: %v", c.note, m)
		}
	}
}

// A picture repainted outside huesos is a change like any other: the history keeps both versions,
// going back brings the old file back, and going forward the new one.
func TestPicturesInHistory(t *testing.T) {
	e := hero(t) // steps 1 to 3
	path := filepath.Join(e.Root, "hero", "images", "torso.png")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(before))
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	blue := image.NewNRGBA(b)
	at := image.Point{-1, -1}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a == 0xffff {
				blue.SetNRGBA(x, y, color.NRGBA{0, 0, 255, 255})
				at = image.Point{x, y}
			}
		}
	}
	var painted bytes.Buffer
	png.Encode(&painted, blue)
	os.WriteFile(path, painted.Bytes(), 0o644) // outside huesos

	do(t, e, "edit", `{"project": "hero", "picture": false, "checks": [], "ops": [{"op": "event", "anim": "swing", "name": "x", "frame": 1}]}`)
	labels := func() []string {
		m, _ := do(t, e, "history", `{"project": "hero"}`)
		var out []string
		for _, s := range m["steps"].([]any) {
			out = append(out, s.(map[string]any)["label"].(string))
		}
		return out
	}
	if l := labels(); len(l) != 5 || l[3] != "changed outside huesos" {
		t.Fatalf("steps %q", l)
	}

	p, err := project.Load(filepath.Join(e.Root, "hero"))
	if err != nil {
		t.Fatal(err)
	}
	q, err := p.AtStep(3)
	if err != nil {
		t.Fatal(err)
	}
	old, err := q.Picture(q.ImagePath("torso"))
	if err != nil {
		t.Fatal(err)
	}
	if want, got := color.NRGBAModel.Convert(img.At(at.X, at.Y)), color.NRGBAModel.Convert(old.At(at.X, at.Y)); got != want {
		t.Fatalf("step 3 shows %v at %v, it showed %v", got, at, want)
	}

	// The answer shows the figure as it was before going back and as it is after.
	if m, a := do(t, e, "history", `{"project": "hero", "action": "goto", "step": 3}`); len(a.Pictures) != 1 || m["notes"] != nil {
		t.Fatalf("going back to step 3: %v", m)
	}
	if now, _ := os.ReadFile(path); !bytes.Equal(now, before) {
		t.Fatal("going back to step 3 did not bring its picture back")
	}
	do(t, e, "history", `{"project": "hero", "action": "goto", "step": 5}`)
	if now, _ := os.ReadFile(path); !bytes.Equal(now, painted.Bytes()) {
		t.Fatal("going forward to step 5 did not bring the painted picture back")
	}
	do(t, e, "edit", `{"project": "hero", "picture": false, "checks": [], "ops": [{"op": "add_part", "name": "pad", "image": "art/upper.png", "bone": "torso"}]}`)
	if l := labels(); len(l) != 8 || slices.Index(l[4:], "changed outside huesos") >= 0 {
		t.Fatalf("a new picture of an edit is no change made outside: %q", l)
	}
}

// A step that does not know its pictures says so when it is shown and gone back to.
func TestStepWithoutPictures(t *testing.T) {
	e := hero(t)
	pictures := filepath.Join(e.Root, "hero", project.HistoryDir, "pictures")
	if err := os.Rename(pictures, filepath.Join(e.Root, "kept")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.Root, "hero", "images", "torso.png")
	data, err := os.ReadFile(filepath.Join(e.Root, "hero", "images", "fore.png"))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, data, 0o644)
	for tool, args := range map[string]string{
		"render":  `{"project": "hero", "compare": 3}`,
		"history": `{"project": "hero", "action": "goto", "step": 3}`,
	} {
		if m, _ := do(t, e, tool, args); !strings.Contains(fmt.Sprint(m["notes"]), "images/torso.png") {
			t.Errorf("%s: notes %v", tool, m["notes"])
		}
	}
}

// A refused new leaves nothing behind: no folder, no lock files in it.
func TestRefusedNewLeavesNoFolder(t *testing.T) {
	e := workspace(t)
	for name, text := range map[string]string{
		"broken.json":          `{"skeleton": {"spine": "4.2"}`,
		"noimages.json":        `{"skeleton": {"spine": "4.2", "images": "../../"}, "bones": [{"name": "root"}]}`,
		"kit/joints.json":      `{"canvas": [400, 300], "joints": {}}`,
		"badpart/joints.json":  badPart(),
		"badpart/not-a.png":    "not a picture",
		"emptykit/nothing.txt": "",
	} {
		path := filepath.Join(e.Root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(text), 0o644)
	}
	for args, want := range map[string]string{
		`"canvas": [10.5, 20]`:                   "whole px",
		`"canvas": [10, 20], "root": [0, 1e300]`: "the root",
		`"from": "broken.json"`:                  "invalid JSON",
		`"from": "noimages.json"`:                "outside the root",
		`"from": "kit"`:                          "lacks joints",
		`"from": "badpart"`:                      "not-a.png",
		`"from": "emptykit"`:                     "not a kit",
	} {
		fails(t, e, "new", `{"project": "made", `+args+`}`, want)
		if _, err := os.Stat(filepath.Join(e.Root, "made")); err == nil {
			t.Fatalf("%s left a folder", args)
		}
	}
}

// Of several mistakes the same one is named every time: else a command seems to answer by chance.
func TestSameAnswerEveryTime(t *testing.T) {
	e := hero(t)
	for name, text := range map[string]string{
		"away/joints.json":  kitOf(map[string]string{"a": "../a.png", "b": "../b.png", "c": "../c.png", "d": "../d.png"}),
		"kit/joints.json":   badPart(),
		"clips/huesos.json": `{"format": 1, "canvas": [400, 300], "clips": {"a": null, "b": null, "c": null, "d": null}}`,
		"refs/huesos.json":  `{"format": 1, "canvas": [400, 300], "refs": {"a": null, "b": null, "c": null, "d": null}}`,
	} {
		path := filepath.Join(e.Root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(text), 0o644)
		if dir := filepath.Dir(path); filepath.Base(path) == project.MetaFile {
			data, err := os.ReadFile(filepath.Join(e.Root, "hero", project.SkeletonFile))
			if err != nil {
				t.Fatal(err)
			}
			os.WriteFile(filepath.Join(dir, project.SkeletonFile), data, 0o644)
		}
	}
	for _, c := range [][3]string{
		{"edit", `{"project": "hero", "ops": [{"op": "pose", "anim": "swing", "frame": 0, "bones": {"torso": null}, "ik": {"leg": null}, "slots": {"upper": null}}]}`, "bones: torso is null"},
		{"new", `{"project": "made", "from": "away"}`, `file "../a.png" lies outside the kit`},
		{"new", `{"project": "made", "from": "kit", "bind": {"x": {"bone": "torso"}, "y": {"bone": "torso"}, "z": {"bone": "torso"}}}`, `bind: no part "x"`},
		{"info", `{"project": "clips"}`, "clip a is empty"},
		{"info", `{"project": "refs"}`, "reference a needs an image"},
	} {
		for range 40 {
			fails(t, e, c[0], c[1], c[2])
		}
	}
}

// badPart is a kit with every joint and one part, whose file is no picture.
func badPart() string { return kitOf(map[string]string{"torso": "not-a.png"}) }

// kitOf is the joints.json of a kit with every joint and these parts, by the files they are in.
func kitOf(files map[string]string) string {
	joints, parts := map[string][2]int{}, map[string]any{}
	for i, j := range kit.RequiredJoints {
		joints[j] = [2]int{100 + 5*i, 100 + 3*i}
	}
	for name, file := range files {
		parts[name] = map[string]string{"file": file}
	}
	data, _ := json.Marshal(map[string]any{"canvas": [2]int{400, 300}, "root_px": [2]int{200, 290}, "joints": joints,
		"order": slices.Sorted(maps.Keys(files)), "parts": parts})
	return string(data)
}

// Links do not lead out of the root: neither a part picture, nor the folders written to.
func TestLinksOutOfTheRoot(t *testing.T) {
	e := hero(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.png")
	torso := filepath.Join(e.Root, "hero", "images", "torso.png")
	if err := os.Rename(torso, secret); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, torso); err != nil {
		t.Skip("no links here:", err)
	}
	m, _ := do(t, e, "render", `{"project": "hero"}`)
	if fmt.Sprint(m["missing_pictures"]) != "[torso]" {
		t.Errorf("render read it: %v", m)
	}
	for _, target := range []string{"spine", "godot_scene", "frames"} {
		fails(t, e, "export", `{"project": "hero", "target": "`+target+`"}`, "outside the root")
	}
	fails(t, e, "edit", `{"project": "hero", "ops": [{"op": "mesh", "slot": "torso"}]}`, "outside the root")
	os.Remove(torso)
	os.Rename(secret, torso)
	// A folder of pictures that is such a link is named as one.
	for folder, op := range map[string]string{
		"images": `{"op": "add_part", "name": "extra", "image": "art/fore.png", "bone": "forearm"}`,
		"refs":   `{"op": "ref", "name": "setup", "image": "art/fore.png"}`,
	} {
		path := filepath.Join(e.Root, "hero", folder)
		os.Rename(path, path+"-was")
		os.Symlink(outside, path)
		fails(t, e, "edit", `{"project": "hero", "ops": [`+op+`]}`, folder+": a link in it leads outside the root")
		os.Remove(path)
		os.Rename(path+"-was", path)
	}
	out := filepath.Join(e.Root, "hero", project.OutDir)
	if err := os.Symlink(outside, out); err != nil {
		t.Fatal(err)
	}
	fails(t, e, "export", `{"project": "hero", "target": "spine"}`, "outside the root")
	history := filepath.Join(e.Root, "hero", project.HistoryDir)
	os.Rename(history, filepath.Join(e.Root, "steps"))
	os.Symlink(outside, history)
	fails(t, e, "info", `{"project": "hero"}`, "outside the root")
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Errorf("written outside: %v", left)
	}
}

// An export replaces its files whole: whoever reads one meanwhile has the old file or the new.
func TestExportReplacesFilesWhole(t *testing.T) {
	e := hero(t)
	for target, file := range map[string]string{"strip": "swing.png", "spine": "hero.json", "godot_scene": "hero.tscn"} {
		args := `{"project": "hero", "target": "` + target + `"}`
		do(t, e, "export", args)
		path := filepath.Join(e.Root, "hero", "out", target, file)
		if err := os.WriteFile(path, []byte("what a reader has open"), 0o644); err != nil {
			t.Fatal(err)
		}
		open := filepath.Join(e.Root, target)
		if err := os.Link(path, open); err != nil {
			t.Skip("no hard links here:", err)
		}
		do(t, e, "export", args)
		if data, _ := os.ReadFile(open); string(data) != "what a reader has open" {
			t.Errorf("%s was written in place", file)
		}
		if data, _ := os.ReadFile(path); len(data) < 100 {
			t.Errorf("%s was not written", file)
		}
	}
}

// Everything a foreign skeleton file had that huesos does not keep is named, each on its own,
// when it is imported and in every check after that.
func TestDroppedIsNamed(t *testing.T) {
	e := workspace(t)
	os.WriteFile(filepath.Join(e.Root, "foreign.json"), []byte(`{"skeleton": {"spine": "4.2", "images": "./art/"},
		"bones": [{"name": "root"}], "slots": [{"name": "s", "bone": "root", "attachment": "torso"}],
		"transform": [{"name": "t", "bones": ["root"], "target": "root"}], "physics": [{"name": "ph", "bone": "root"}],
		"skins": [{"name": "default", "attachments": {"s": {"torso": {"width": 400, "height": 300}}}}, {"name": "red"}]}`), 0o644)
	named := func(m map[string]any, level string) []string {
		var out []string
		for _, f := range m["findings"].([]any) {
			if f := f.(map[string]any); f["level"] == level && strings.Contains(f["message"].(string), "not keep") {
				out = append(out, f["where"].(string))
			}
		}
		slices.Sort(out)
		return out
	}
	want := []string{"physics constraints", "skins other than default", "transform constraints"}
	m, _ := do(t, e, "new", `{"project": "f", "from": "foreign.json"}`)
	if got := named(m["checks"].(map[string]any), "warning"); !slices.Equal(got, want) {
		t.Fatalf("the import names %q, want %q in %v", got, want, m["checks"])
	}
	m, _ = do(t, e, "check", `{"project": "f", "checks": ["structure"]}`)
	if got := named(m["report"].(map[string]any), "info"); !slices.Equal(got, want) {
		t.Fatalf("a check after the import names %q, want %q", got, want)
	}
	if m, _ := do(t, e, "info", `{"project": "f"}`); len(m["dropped"].([]any)) != 3 {
		t.Fatalf("info: %v", m["dropped"])
	}
}

// A part picture that cannot be read is named by every command, and nothing is exported without it.
func TestLostPicture(t *testing.T) {
	e := hero(t)
	img := filepath.Join(e.Root, "hero", "images", "fore.png")
	if err := os.Rename(img, filepath.Join(e.Root, "fore-away.png")); err != nil {
		t.Fatal(err)
	}
	// Rendering draws what it can and names what it could not.
	m, _ := do(t, e, "render", `{"project": "hero", "anim": "swing", "frame": 0}`)
	if got := fmt.Sprint(m["missing_pictures"]); got != "[fore]" || !strings.Contains(fmt.Sprint(m["notes"]), "images/fore.png") {
		t.Fatalf("render: %v", m)
	}
	// Every check tells, whichever was asked for.
	m, _ = do(t, e, "check", `{"project": "hero", "checks": ["gaps"]}`)
	rep := m["report"].(map[string]any)
	if rep["errors"] != 1.0 || !strings.Contains(fmt.Sprint(rep["findings"]), `image "fore" is missing`) {
		t.Fatalf("check: %v", rep)
	}
	// An edit goes through and tells too.
	m, _ = do(t, e, "edit", `{"project": "hero", "picture": false, "ops": [{"op": "event", "anim": "swing", "name": "land", "frame": 2}]}`)
	if rep := m["checks"].(map[string]any); rep["errors"] != 1.0 {
		t.Fatalf("edit: %v", rep)
	}
	// Nothing is exported without it, forced or not.
	fails(t, e, "export", `{"project": "hero", "target": "frames", "force": true}`, `image "fore" is missing`)
	// A file that is no picture is told apart from a missing one.
	if err := os.WriteFile(img, []byte("not a picture"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ = do(t, e, "check", `{"project": "hero", "checks": ["structure"]}`)
	rep = m["report"].(map[string]any)
	if msg := fmt.Sprint(rep["findings"]); rep["errors"] != 1.0 || strings.Contains(msg, "is missing") || !strings.Contains(msg, "fore") {
		t.Fatalf("broken picture: %v", rep)
	}
}

func TestClearErrors(t *testing.T) {
	e := hero(t)
	os.WriteFile(filepath.Join(e.Root, "broken.json"), []byte("[\n  {\"op\": \"anim\",, \"name\": \"a\"}\n]"), 0o644)
	// A clip of 4 frames: 0-3 and its end, 4.
	do(t, e, "render", `{"project": "hero", "anim": "swing", "frame": 4}`)
	fails(t, e, "render", `{"project": "hero", "anim": "swing", "frame": 99999}`, "swing has no frame 99999: give 0 to 4")
	fails(t, e, "render", `{"project": "hero", "anim": "swing", "frames": [1, -2]}`, "swing has no frame -2")
	fails(t, e, "info", `{"project": "hero", "what": "pose", "anim": "swing", "frame": 7}`, "no frame 7")
	fails(t, e, "info", `{"project": "hero", "anim": "swing", "frame": 1}`, "info what=summary does not use anim, frame")
	fails(t, e, "history", `{"project": "hero", "action": "goto", "step": 0}`, "from 1 to 3")
	fails(t, e, "edit", `{"project": "hero", "ops_file": "broken.json"}`, "broken.json: line 2: ")
	fails(t, e, "edit", `{"project": "hero", "ops": "swing"}`, "ops: it should be a list, not a string")
	fails(t, e, "edit", `{"project": "hero", "ops": [{"op": "pose", "anim": "swing", "frame": "two"}]}`, "op 1 (pose): frame should be ")
	fails(t, e, "edit", `{"project": "hero", "ops": [{"op": "pose", "anim": "swing", "frame": 1, "bones": {"fore": {"rotat": 5}}}]}`,
		`op 1 (pose): unknown field "rotat" in bones.fore (fields: angle, tip, rotate, `)
	fails(t, e, "edit", `{"project": "hero", "ops": [{"op": "pose", "anim": "swing", "frame": 1, "curve": "eaze"}]}`,
		`op 1 (pose): curve: "eaze" is not linear, stepped, `)
	fails(t, e, "edit", `{"project": "hero", "ops": [{"op": "add_part", "name": "x", "image": "art", "bone": "torso"}]}`, "art is a folder")
	fails(t, e, "edit", `{"project": "hero", "opz": []}`, `unknown field "opz" (fields: `)
	fails(t, e, "edit", `{"project": "hero", "ops": [{"op": "joint", "bone": "fore", "at": [1e309, 2]}]}`, "op 1 (joint): at: [1e309,2] is not two numbers")
	fails(t, e, "render", `{"project": "hero", "size": 1e309}`, "size should be ")
	fails(t, e, "render", `{"project": "hero", "size": -1e309}`, "size should be ")
	// A new project can do without its picture.
	m, a := do(t, e, "new", `{"project": "bare", "canvas": [100, 100], "picture": false}`)
	if len(a.Pictures) != 0 || m["project"] == nil {
		t.Fatalf("new without a picture: %v", m)
	}
}

func TestFitPictures(t *testing.T) {
	e := hero(t)
	// The arm as drawn (level) is the drawing of frame 3, where the arm is keyed 30° down.
	ops := `[{"op": "ref", "name": "k", "image": "art/upper.png", "anim": "swing", "frame": 3},
		{"op": "fit", "ref": "k", "bones": {"upper_arm": 45}, "hidden": ["torso", "fore"]}]`
	m, a := do(t, e, "edit", `{"project": "hero", "ops": `+ops+`}`)
	notes := m["notes"].([]any)
	if len(notes) != 1 || !strings.Contains(notes[0].(string), "fit k: the outline is off by") {
		t.Fatalf("notes %v", notes)
	}
	if len(a.Pictures) != 1 || a.Pictures[0].Name != "fit-k.png" || m["setup_pose"] != nil {
		t.Fatalf("pictures %+v, %v", a.Pictures, m)
	}
	// The overlap it tells is the one the reference check finds in the pose it keyed.
	var told float64
	if _, after, ok := strings.Cut(notes[0].(string), "silhouettes overlap "); !ok {
		t.Fatalf("no overlap in %v", notes)
	} else if _, err := fmt.Sscanf(after, "%f%%", &told); err != nil {
		t.Fatal(err)
	}
	r, _ := do(t, e, "check", `{"project": "hero", "checks": ["reference"], "refs": ["k"], "hidden": ["torso", "fore"]}`)
	found := r["report"].(map[string]any)["measures"].([]any)[0].(map[string]any)["value"].(float64)
	if found < 0.9 || math.Abs(told/100-found) > 0.02 {
		t.Fatalf("fit tells %.1f%% of overlap, the check finds %.4f", told, found)
	}
	m, _ = do(t, e, "info", `{"project": "hero", "what": "pose", "anim": "swing", "frame": 3}`)
	for _, b := range m["bones"].([]any) {
		if b := b.(map[string]any); b["name"] == "upper_arm" && math.Abs(b["angle"].(float64)) > 1.5 {
			t.Fatalf("the arm is not level: %v", b)
		}
	}
	// Other keys in the same edit get their frames drawn too.
	_, a = do(t, e, "edit", `{"project": "hero", "ops": [{"op": "fit", "ref": "k", "bones": {"upper_arm": 4}, "hidden": ["torso", "fore"]},
		{"op": "pose", "anim": "swing", "frame": 1, "bones": {"forearm": {"rotate": 5}}}]}`)
	if len(a.Pictures) != 2 || a.Pictures[0].Name != "fit-k.png" || a.Pictures[1].Name != "swing.png" {
		t.Fatalf("pictures %+v", a.Pictures)
	}
	m, _ = do(t, e, "render", `{"project": "hero", "ref": "k"}`)
	if s := m["shots"].([]any); len(s) != 1 || s[0] != "swing f3" {
		t.Fatalf("shots %v", s)
	}
	// What is hidden takes no room: the upper arm alone, 70 px long, is drawn larger.
	scale := func(args string) float64 {
		m, _ := do(t, e, "render", args)
		return m["view"].(map[string]any)["px_per_canvas_px"].(float64)
	}
	if all, arm := scale(`{"project": "hero"}`), scale(`{"project": "hero", "hidden": ["torso", "fore"]}`); arm < 1.5*all {
		t.Fatalf("scale %v with everything, %v with the arm alone", all, arm)
	}
}

// A fault in a command, on any core, is an answer like any other: the server lives on.
func TestPanicIsAnAnswer(t *testing.T) {
	e := workspace(t)
	stderr := os.Stderr
	os.Stderr, _ = os.Open(os.DevNull)
	defer func() { os.Stderr = stderr }()
	for _, f := range []func(){func() { panic("boom") }, func() { par.Do(3, func(int) { panic("boom") }) }} {
		broken := &Tool{Name: "broken", run: func(*call) (any, error) { f(); return nil, nil }}
		a, err := broken.Run(e, nil)
		if a != nil || err == nil || !strings.Contains(err.Error(), "broken broke off: boom (a fault in huesos") {
			t.Fatalf("answer %v, error %v", a, err)
		}
	}
}

// However many cells a picture has and however large they were asked for, it stays a picture one
// can look at.
func TestCellSizes(t *testing.T) {
	for _, c := range []struct{ n, asked, want int }{{1, 0, 512}, {3, 0, 360}, {30, 0, 240}, {1, 1000, 1000}, {1, 99999, 2048}, {48, 2048, 591}, {1, 5, 64}} {
		if got := cellSize(c.n, c.asked); got != c.want {
			t.Errorf("cellSize(%d, %d) = %d, want %d", c.n, c.asked, got, c.want)
		}
	}
}

// No argument of a command is less than nothing: taken for "none given", it would pass unseen.
func TestNumbersBelowZero(t *testing.T) {
	e := hero(t)
	for _, c := range []struct{ tool, args, at string }{
		{"new", `"from": "art", "spacing": -5`, "spacing"},
		{"new", `"from": "art", "bind": {"arm": {"bone": "arm", "soft": -2}}`, "bind.arm.soft"},
		{"edit", `"ops": [], "size": -5`, "size"},
		{"render", `"size": -5`, "size"},
		{"render", `"anim": "swing", "time": -1`, "time"},
		{"render", `"compare": -1`, "compare"},
		{"render", `"sweep": {"bone": "forearm", "step": -5}`, "sweep.step"},
		{"info", `"what": "pose", "anim": "swing", "time": -0.5`, "time"},
		{"check", `"crops": -3`, "crops"},
		{"check", `"joint": {"bone": "forearm", "limit": -5}`, "joint.limit"},
		{"export", `"target": "strip", "cell": -5`, "cell"},
		{"export", `"target": "godot_scene", "bake_fps": -5`, "bake_fps"},
		{"history", `"action": "goto", "step": -1`, "step"},
	} {
		fails(t, e, c.tool, `{"project": "hero", `+c.args+`}`, c.tool+": "+c.at+": -")
	}
	do(t, e, "edit", `{"project": "hero", "ops": [{"op": "pose", "anim": "swing", "frame": 1, "bones": {"torso": {"move": [-5, -5], "rotate": -5}}}]}`)
}

// huesos.json holds points of exactly two numbers: a third would be gone after the next edit.
func TestPointsOfTwoNumbers(t *testing.T) {
	e := hero(t)
	path := filepath.Join(e.Root, "hero", project.MetaFile)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for old, bad := range map[string]string{"[400, 300]": "[400, 300, 1]", "[200, 280]": "[200]"} {
		data := bytes.Replace(good, []byte(old), []byte(bad), 1)
		if bytes.Equal(data, good) {
			t.Fatalf("no %s in %s", old, good)
		}
		os.WriteFile(path, data, 0o644)
		fails(t, e, "info", `{"project": "hero"}`, bad+" is not two numbers")
	}
}

// Curves are named by their shape, as near as the file keeps it.
func TestCurveNames(t *testing.T) {
	e := hero(t)
	do(t, e, "edit", `{"project": "hero", "ops": [{"op": "anim", "name": "c"}, {"op": "clip", "anim": "c", "frames": 24, "fps": 24},
		{"op": "pose", "anim": "c", "frame": 0, "curve": "ease", "bones": {"torso": {"rotate": 0, "translate": [0, 0]}}},
		{"op": "pose", "anim": "c", "frame": 1, "curve": "ease-in", "bones": {"torso": {"rotate": 0.01, "translate": [0, 3]}}},
		{"op": "pose", "anim": "c", "frame": 2, "curve": [0.1, 0.2, 0.3, 1.4], "bones": {"torso": {"rotate": 7, "translate": [900, 3.1]}}},
		{"op": "pose", "anim": "c", "frame": 3, "bones": {"torso": {"rotate": 9, "translate": [0, 0]}}}]}`)
	m, _ := do(t, e, "info", `{"project": "hero", "what": "anim", "anim": "c"}`)
	for _, want := range []string{"ease", "ease-in", "[0.1,0.2,0.3,1.4]"} {
		if n := strings.Count(fmt.Sprint(m), want); n < 2 {
			t.Errorf("%s is told %d times in %v", want, n, m)
		}
	}
}

// A reference that does not read is told with the reason, and stops no answer.
func TestReferenceThatDoesNotRead(t *testing.T) {
	e := hero(t)
	do(t, e, "edit", `{"project": "hero", "ops": [{"op": "ref", "name": "setup", "image": "art/torso.png"}]}`)
	path := filepath.Join(e.Root, "hero", "refs", "setup.png")
	cases := []struct {
		spoil func() error
		want  string
	}{
		{func() error { return os.WriteFile(path, []byte("a letter"), 0o644) }, "reference setup: setup.png is not a PNG picture"},
		{func() error { return os.Remove(path) }, "reference setup: image refs/setup.png is missing"},
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		cases = append(cases[:1:1], append([]struct {
			spoil func() error
			want  string
		}{{func() error { return os.Chmod(path, 0) }, "permission denied"}}, cases[1:]...)...)
	}
	for i, c := range cases {
		if err := c.spoil(); err != nil {
			t.Fatal(err)
		}
		m, _ := do(t, e, "check", `{"project": "hero", "checks": ["structure"]}`)
		if got := fmt.Sprint(m["report"]); !strings.Contains(got, c.want) {
			t.Errorf("want %q: %s", c.want, got)
		}
		m, a := do(t, e, "edit", fmt.Sprintf(`{"project": "hero", "ops": [{"op": "set_part", "slot": "torso", "color": "%02x0000"}]}`, 40*i+40))
		if len(a.Pictures) != 1 {
			t.Errorf("%s: an edit answers %v", c.want, m)
		}
		m, a = do(t, e, "history", `{"project": "hero", "action": "undo"}`)
		if len(a.Pictures) != 1 {
			t.Errorf("%s: history answers %v", c.want, m)
		}
	}
	// The first part of a project is drawn beside the reference, if that can be read.
	do(t, e, "new", `{"project": "bare", "canvas": [400, 300], "root": [200, 280]}`)
	do(t, e, "edit", `{"project": "bare", "ops": [{"op": "ref", "name": "setup", "image": "art/torso.png"}]}`)
	if err := os.WriteFile(filepath.Join(e.Root, "bare", "refs", "setup.png"), []byte("a letter"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, a := do(t, e, "edit", `{"project": "bare", "ops": [
		{"op": "add_bone", "name": "body", "from": [200, 300], "to": [200, 100]},
		{"op": "add_part", "name": "torso", "image": "art/torso.png", "bone": "body"}]}`)
	if len(a.Pictures) != 1 {
		t.Errorf("the first part answers %v", m)
	}
}

// Any command first finishes a change that was cut off while its files were moved into place.
func TestCutOffIsFinished(t *testing.T) {
	for _, tool := range []string{"info", "edit", "history"} {
		e := hero(t)
		dir := filepath.Join(e.Root, "hero")
		want := tree(t, dir)
		var names []string // everything but the pictures is still to be moved, as when new is killed
		for _, name := range []string{"skeleton.json", "huesos.json", ".history/0001.json.gz", ".history/0002.json.gz", ".history/0003.json.gz"} {
			at := filepath.Join(dir, filepath.FromSlash(name))
			to := filepath.Join(filepath.Dir(at), "."+filepath.Base(at)+".7.tmp")
			if err := os.Rename(at, to); err != nil {
				t.Fatal(err)
			}
			rel, _ := filepath.Rel(dir, to)
			names = append(names, filepath.ToSlash(rel))
		}
		list, _ := json.Marshal(names)
		pending := filepath.Join(dir, project.HistoryDir, "pending.json")
		if err := os.WriteFile(pending, list, 0o644); err != nil {
			t.Fatal(err)
		}
		args := `{"project": "hero"}`
		if tool == "edit" {
			args = `{"project": "hero", "dry_run": true, "ops": [{"op": "anim", "name": "z"}]}`
		}
		do(t, e, tool, args)
		if got := tree(t, dir); !maps.Equal(got, want) {
			t.Errorf("after %s: %v, want %v", tool, slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
		}
	}
}

// A skeleton from elsewhere says nothing of a canvas: info tells that the one it names is made up.
func TestGuessedCanvas(t *testing.T) {
	e := hero(t)
	alien := filepath.Join(e.Root, "alien")
	for _, name := range []string{"skeleton.json", "images"} {
		from, to := filepath.Join(e.Root, "hero", name), filepath.Join(alien, name)
		if err := os.MkdirAll(alien, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	guessed := func() bool {
		t.Helper()
		m, _ := do(t, e, "info", `{"project": "alien"}`)
		notes, _ := m["notes"].([]any)
		return len(notes) == 1 && strings.Contains(notes[0].(string), "canvas and root are a guess")
	}
	if !guessed() {
		t.Error("info does not say that the canvas is a guess")
	}
	do(t, e, "edit", `{"project": "alien", "ops": [{"op": "anim", "name": "z"}]}`)
	if guessed() {
		t.Error("info says so still, though the change wrote huesos.json")
	}
}
