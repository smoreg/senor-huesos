// SPDX-License-Identifier: MIT OR Apache-2.0

package check

import (
	"math"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/project"
)

func TestLimitsAndGround(t *testing.T) {
	p, art := build(t, map[string]shape{"torso": capsule(v(200, 240), v(200, 140), 30), "fore": capsule(v(285, 130), v(345, 130), 10)}, `[`+armOps+`,
		{"op": "add_part", "name": "fore", "image": "fore.png", "bone": "forearm"},
		{"op": "limit", "bone": "forearm", "from": -10, "to": 120},
		{"op": "ground", "y": 265},
		{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 4, "fps": 10},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"upper_arm": {"rotate": 0}, "forearm": {"rotate": 0}}},
		{"op": "pose", "anim": "a", "frame": 2, "bones": {"upper_arm": {"rotate": -85}, "forearm": {"rotate": 0}}},
		{"op": "pose", "anim": "a", "frame": 3, "bones": {"upper_arm": {"rotate": 0}, "forearm": {"rotate": -50}}}]`)
	r := run(t, p, Options{Checks: []string{"limits", "ground"}})
	f := find(r, "limits", "forearm")
	if f == nil || f.Frames != "3" || !strings.Contains(f.Message, "turned -50° from the line of upper_arm, 40° past its limit (-10° to 120°)") {
		t.Fatalf("findings %+v", r.Findings)
	}
	// The sleeve's end hangs 140 + 10 px under the shoulder at 130: 14 px below the line. The torso, drawn 5 px below it, is fine.
	f = find(r, "ground", "fore")
	if f == nil || f.Frames != "2" || worstPx(f.Message) < 12 || worstPx(f.Message) > 17 || f.At[1] < 276 || f.At[1] > 283 {
		t.Fatalf("findings %+v", r.Findings)
	}
	if find(r, "ground", "torso") != nil {
		t.Fatal("the torso is drawn 5 px below the line and is reported for it")
	}
	q := try(t, p, art, `[{"op": "allow", "check": "ground", "where": "fore", "anim": "a"}, {"op": "allow", "check": "limits", "where": "forearm", "up_to": 45}]`)
	if r = run(t, q, Options{}); find(r, "ground", "fore") != nil || find(r, "limits", "") != nil || r.Allowed < 2 {
		t.Fatalf("allowed, and still there: %+v", r.Findings)
	}
	// A part blown up far past the ground is measured on a small drawing.
	q = try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 2, "bones": {"forearm": {"scale": [100, 100]}}}]`)
	r = run(t, q, Options{Checks: []string{"ground"}})
	if f = find(r, "ground", "fore"); f == nil || math.Abs(worstPx(f.Message)-7000) > 700 {
		t.Fatalf("a forearm of 7000 px under the ground: %+v", r.Findings)
	}
	// Past a half turn the shorter way round counts.
	l := project.Limit{From: -10, To: 120}
	for turn, want := range map[float64]float64{0: 0, 120: 0, -10: 0, 130: 10, -30: 20, -170: 70, 179: 59, 480: 0} {
		if got := l.Past(turn); got < want-1e-6 || got > want+1e-6 {
			t.Errorf("%g° is %g° past, want %g", turn, got, want)
		}
	}
}

// A boot in one piece with the shin turns with it until the foot's bone takes its sole.
func TestSoleFollowsTheShin(t *testing.T) {
	leg := func(x, y float64) float64 {
		return max(capsule(v(200, 100), v(200, 250), 14)(x, y), capsule(v(200, 255), v(250, 255), 12)(x, y))
	}
	p, art := build(t, map[string]shape{"leg": leg}, `[
		{"op": "add_bone", "name": "thigh", "from": [200, 100], "to": [200, 170]},
		{"op": "add_bone", "name": "shin", "parent": "thigh", "from": [200, 170], "to": [200, 240]},
		{"op": "add_bone", "name": "foot", "from": [200, 240], "to": [250, 255]},
		{"op": "add_part", "name": "leg", "image": "leg.png", "bone": "thigh", "weights": ["thigh", "shin"]},
		{"op": "ik", "name": "leg", "bones": ["thigh", "shin"], "target": "foot", "bend": "positive"},
		{"op": "feet", "bones": ["foot"]}]`)
	f := findMsg(run(t, p, Options{Checks: []string{"mesh"}}), "mesh", "its sole follows shin, not foot")
	if f == nil || f.Where != "leg/leg" {
		t.Fatalf("the loose boot was not found: %+v", f)
	}
	q := try(t, p, art, `[{"op": "weights", "slot": "leg", "bone": "foot", "area": [[180, 238], [270, 238], [270, 275], [180, 275]], "feather": 10}]`)
	if f := findMsg(run(t, q, Options{Checks: []string{"mesh"}}), "mesh", "sole"); f != nil {
		t.Fatalf("the boot is on the foot: %+v", f)
	}
}

// The sole is what the leg shows there, however many pictures it is drawn in: what is hidden in the
// boot, the end of a leg without a foot and what belongs to nobody's leg do not count.
func TestSolesThatShow(t *testing.T) {
	shapes := map[string]shape{
		"narrow": capsule(v(200, 100), v(200, 255), 14),
		"wide":   rect(170, 100, 245, 269),
		"flare":  rect(180, 100, 232, 262),
		"boot":   rect(160, 215, 266, 270),
		"leg": func(x, y float64) float64 {
			return max(capsule(v(200, 100), v(200, 250), 14)(x, y), capsule(v(200, 255), v(250, 255), 12)(x, y))
		},
		"rug": rect(60, 240, 340, 290),
	}
	on := func(bone, part string) string { // a picture a bone carries
		return `{"op": "add_part", "name": "` + part + `", "image": "` + part + `.png", "bone": "` + bone + `"}`
	}
	cloth := func(part string) string { // one that bends at the knee
		return strings.Replace(on("thigh", part), `}`, `, "weights": ["thigh", "shin"]}`, 1)
	}
	for _, c := range []struct{ name, parts, where, cure string }{
		{"a wide trouser's end inside the boot", cloth("wide") + "," + on("foot", "boot"), "", ""},
		{"a flared trouser over the top of the boot", on("foot", "boot") + "," + cloth("flare"), "", ""},
		{"no foot is drawn", cloth("narrow"), "", ""},
		{"the boot hangs on the shin", cloth("narrow") + "," + on("shin", "boot"), "boot/boot", "hang it on foot with set_part"},
		{"a leg of one piece on a rug", cloth("leg") + "," + on("root", "rug"), "leg/leg", "give the foot's area to foot with the weights op"},
	} {
		p, _ := build(t, shapes, `[
			{"op": "add_bone", "name": "thigh", "from": [200, 100], "to": [200, 170]},
			{"op": "add_bone", "name": "shin", "parent": "thigh", "from": [200, 170], "to": [200, 240]},
			{"op": "add_bone", "name": "foot", "from": [200, 240], "to": [250, 255]},
			`+c.parts+`,
			{"op": "ik", "name": "leg", "bones": ["thigh", "shin"], "target": "foot", "bend": "positive"},
			{"op": "feet", "bones": ["foot"]}]`)
		r := run(t, p, Options{Checks: []string{"mesh"}})
		f := findMsg(r, "mesh", "its sole follows shin, not foot")
		if (f == nil) != (c.where == "") || f != nil && (f.Where != c.where || !strings.Contains(f.Message, c.cure)) {
			t.Errorf("%s: want %q: %+v", c.name, c.where, r.Findings)
		}
	}
}
