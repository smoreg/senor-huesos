// SPDX-License-Identifier: MIT OR Apache-2.0

package export

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/spine"
)

// swingFigure is the figure with an IK arm reaching for a target that the animation moves, an
// eased torso, a stepped hand with a second picture, a tint, a draw order key and events.
func swingFigure(t *testing.T) *project.Project {
	t.Helper()
	p := figure(t, `,
		{"op": "add_bone", "name": "aim", "parent": "torso", "from": [350, 130], "to": [360, 130]},
		{"op": "ik", "name": "arm", "bones": ["upper_arm", "forearm"], "target": "aim", "bend": "negative"},
		{"op": "anim", "name": "swing"},
		{"op": "clip", "anim": "swing", "frames": 6, "fps": 12, "loop": true},
		{"op": "pose", "anim": "swing", "frame": 0, "bones": {"aim": {"translate": [0, 0]}, "torso": {"rotate": 0}, "hand": {"rotate": 0}}},
		{"op": "pose", "anim": "swing", "frame": 3, "bones": {"aim": {"translate": [-60, 50]}, "torso": {"rotate": 12}, "hand": {"rotate": 40}},
			"slots": {"torso": {"color": "ff8080ff"}}},
		{"op": "pose", "anim": "swing", "frame": 6, "bones": {"aim": {"translate": [0, 0]}, "torso": {"rotate": 0}, "hand": {"rotate": 0}}},
		{"op": "curve", "anim": "swing", "frame": 0, "curve": "ease", "bones": ["torso"]},
		{"op": "curve", "anim": "swing", "frame": 0, "curve": "stepped", "bones": ["hand"]},
		{"op": "curve", "anim": "swing", "frame": 3, "curve": "stepped", "bones": ["hand"]},
		{"op": "draw_order_key", "anim": "swing", "frame": 2, "slot": "hand", "before": "torso"},
		{"op": "event", "anim": "swing", "name": "step", "frame": 0},
		{"op": "event", "anim": "swing", "name": "hit", "frame": 2},
		{"op": "event", "anim": "swing", "name": "step", "frame": 4},
		{"op": "anim", "name": "idle"},
		{"op": "pose", "anim": "idle", "time": 0, "bones": {"torso": {"rotate": 0}}},
		{"op": "pose", "anim": "idle", "time": 0.5, "bones": {"torso": {"rotate": -5}}}`)
	// A second picture of the hand, shown from frame 3 on.
	s := p.Sk.SlotIndex("hand")
	fist := *p.Sk.Slots[s].Attachments[0]
	fist.Name, fist.Path = "fist", "hand"
	p.Sk.Slots[s].Attachments = append(p.Sk.Slots[s].Attachments, &fist)
	a := p.Sk.Anim("swing")
	a.SlotTimeline(s, true).Attachment = []model.AttachmentKey{{Time: 0.25, Name: "fist"}}
	return p
}

func TestGodotScene(t *testing.T) {
	p := swingFigure(t)
	dir := filepath.Join(t.TempDir(), "rig")
	res, err := GodotScene(p, Godot{Name: "hero", Res: "res://chars/hero"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "hero.tscn"))
	if err != nil {
		t.Fatal(err)
	}
	scene := string(data)
	for _, want := range []string{
		"[gd_scene load_steps=8 format=3]", // 3 pictures, RESET, swing, idle, the library
		`[ext_resource type="Texture2D" path="res://chars/hero/images/sleeve.png" id="tex_1"]`,
		`[node name="hero" type="Node2D"]`,
		`[node name="Skeleton2D" type="Skeleton2D" parent="."]`,
		`[node name="forearm" type="Bone2D" parent="Skeleton2D/root/torso/upper_arm"]`,
		`[node name="sleeve" type="Polygon2D" parent="Parts"]`,
		`bones = [NodePath("root/torso/upper_arm"), PackedFloat32Array(`,
		`[node name="hand__fist" type="Polygon2D" parent="Parts"]` + "\nvisible = false",
		`resource_name = "swing"` + "\nlength = 0.5\nloop_mode = 1",
		`"name": &"step_2",`,
		`path = NodePath("Skeleton2D/root/torso/upper_arm:rotation")`,
		`type = "bezier"`,
		`path = NodePath("Skeleton2D/root/torso:rotation")`,
		`path = NodePath("Parts/hand__fist:visible")`,
		`path = NodePath("Parts/torso:self_modulate")`,
		`path = NodePath("Parts/hand:z_index")`,
		`resource_name = "RESET"`,
	} {
		if !strings.Contains(scene, want) {
			t.Errorf("the scene lacks %q", want)
		}
	}
	// Godot casts an animated value to the type of its RESET key: whole numbers must read as floats.
	zeros := 0
	for _, m := range regexp.MustCompile(`:(rotation|skew)"\)\ntracks/\d+/interp[^\[]*"values": \[([^\]]*)\]`).FindAllStringSubmatch(scene, -1) {
		for _, v := range strings.Split(m[2], ", ") {
			if !strings.Contains(v, ".") {
				t.Errorf("%s is keyed at %q, a whole number", m[1], v)
			}
			if v == "0.0" {
				zeros++
			}
		}
	}
	if zeros == 0 {
		t.Error("no bone lies along its parent: the test proves nothing")
	}
	sleeve := p.Sk.Slots[p.Sk.SlotIndex("sleeve")].Attachments[0]
	if inner := sleeve.VertexCount() - sleeve.Hull; inner > 0 != strings.Contains(scene, fmt.Sprintf("internal_vertex_count = %d\n", inner)) {
		t.Errorf("the sleeve has %d inner vertices", inner)
	}
	// The idle turns the torso with the arm and its target on it: the IK bones keep their angles.
	baked := strings.Join(res.Baked, "\n")
	for _, want := range []string{"bone forearm (IK arm): swing\n", "bone upper_arm (IK arm): swing"} {
		if !strings.Contains(baked, want) {
			t.Errorf("baked %q lacks %q", baked, want)
		}
	}
	if len(res.Lost) != 0 || len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "event step fires 2 times in swing") {
		t.Errorf("lost %q, notes %q", res.Lost, res.Notes)
	}
	for _, f := range []string{"images/torso.png", "images/sleeve.png", "images/hand.png"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Error(err)
		}
	}
	// The hand's stepped rotation holds until just before its next key.
	if !strings.Contains(scene, `path = NodePath("Skeleton2D/root/torso/upper_arm/forearm/hand:rotation")`+"\ntracks/") {
		t.Error("no hand rotation track")
	}
}

func TestSpineCopy(t *testing.T) {
	p := swingFigure(t)
	dir := t.TempDir()
	res, err := Spine(p, "hero", dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 4 {
		t.Fatalf("files %v", res.Files)
	}
	data, err := os.ReadFile(filepath.Join(dir, "hero.json"))
	if err != nil {
		t.Fatal(err)
	}
	back, err := spine.Read(data)
	if err != nil {
		t.Fatal(err)
	}
	if sk := back.Skeleton; sk.Images != "./images/" || len(sk.Bones) != len(p.Sk.Bones) || len(sk.Slots) != 3 || len(sk.Anims) != 2 || len(sk.Slots[2].Attachments) != 2 {
		t.Fatalf("read back: images %q, %d bones, %d slots, %d animations", sk.Images, len(sk.Bones), len(sk.Slots), len(sk.Anims))
	}
	if string(data) != string(spine.Write(back.Skeleton, project.SetupBounds(back.Skeleton))) {
		t.Fatal("the copy does not read back to itself")
	}
}

// TestGodotPoses reads the scene back by Godot's skinning rules with tscn2spine.py --expect,
// an independent reader of Godot scenes, and compares bone origins and skinned vertices with
// the skeleton's own poses. It runs where HUESOS_TSCN2SPINE names that script.
func TestGodotPoses(t *testing.T) {
	script := os.Getenv("HUESOS_TSCN2SPINE")
	if script == "" {
		t.Skip("HUESOS_TSCN2SPINE is not set")
	}
	p := swingFigure(t)
	// Baked at 120 keys a second, the reader's times (twelfths of the half-second animations)
	// fall on baked keys: the poses agree to rounding. At 60, IK between two baked keys is
	// interpolated, off the solved chain by a little.
	for _, c := range []struct{ fps, bone, vertex float64 }{{120, 0.02, 0.05}, {60, 0.3, 0.5}} {
		t.Run(fmt.Sprint(c.fps), func(t *testing.T) { godotPoses(t, p, script, c.fps, c.bone, c.vertex) })
	}
}

func godotPoses(t *testing.T, p *project.Project, script string, fps, boneTol, vertexTol float64) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "project.godot"), nil, 0o644)
	dir := filepath.Join(root, "rig")
	if _, err := GodotScene(p, Godot{Name: "hero", Res: "res://rig", FPS: fps}, dir); err != nil {
		t.Fatal(err)
	}
	expect := filepath.Join(root, "expected.json")
	cmd := exec.Command("python3", "-I", script, filepath.Join(dir, "hero.tscn"), filepath.Join(root, "back", "hero.json"), "--expect", expect)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	data, err := os.ReadFile(expect)
	if err != nil {
		t.Fatal(err)
	}
	var want map[string][]struct {
		Time     float64              `json:"time"`
		Bones    map[string][]float64 `json:"bones"`
		Vertices map[string][]float64 `json:"vertices"`
	}
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	sk := p.Sk
	worstBone, worstVertex := 0.0, 0.0
	var whereBone, whereVertex string
	for name, frames := range want {
		for _, f := range frames {
			ps := pose.New(sk)
			if name != "" {
				ps = pose.At(sk, sk.Anim(name), f.Time)
			}
			for b, bone := range sk.Bones {
				w := f.Bones[bone.Name]
				if d := ps.World[b].Origin().Dist(geom.Vec{X: w[0], Y: w[1]}); d > worstBone {
					worstBone, whereBone = d, name+" "+bone.Name
				}
			}
			for s, sl := range sk.Slots {
				for _, a := range sl.Attachments {
					node := sl.Name
					if a.Name != sl.Name {
						node += "__" + a.Name
					}
					w, ok := f.Vertices[node]
					if !ok {
						t.Fatalf("no polygon %s", node)
					}
					for k, q := range ps.WorldVertices(s, a) {
						if d := q.Dist(geom.Vec{X: w[2*k], Y: w[2*k+1]}); d > worstVertex {
							worstVertex, whereVertex = d, name+" "+node
						}
					}
				}
			}
		}
	}
	t.Logf("worst bone origin %.4f px (%s), worst vertex %.4f px (%s)", worstBone, whereBone, worstVertex, whereVertex)
	if worstBone > boneTol || worstVertex > vertexTol || math.IsNaN(worstBone+worstVertex) {
		t.Fatal("the scene does not pose as the skeleton does")
	}
}
