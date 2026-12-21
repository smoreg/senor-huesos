// SPDX-License-Identifier: MIT OR Apache-2.0

package ops

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

func TestLimit(t *testing.T) {
	p, src := fixture(t)
	q, notes := editNotes(t, p, src, `[
		{"op": "limit", "bone": "forearm", "from": -150, "to": 5},
		{"op": "limit", "bone": "hand", "from": 10, "to": 60},
		{"op": "limit", "bone": "hand", "of": "torso", "from": -100, "to": -80},
		{"op": "limit", "bone": "hand", "of": "torso", "from": -120, "to": -60}]`)
	if len(q.Meta.Limits) != 3 || q.Meta.Limits[2].From != -120 {
		t.Fatalf("limits %+v", q.Meta.Limits)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "hand is drawn turned 0° from the line of forearm: outside the limit") {
		t.Fatalf("notes %q", notes)
	}
	// The elbow goes the way its limit leaves room, though the arm is straight in the drawing.
	q, notes = editNotes(t, q, src, `[{"op": "anim", "name": "a"}, {"op": "pose", "anim": "a", "time": 0, "bones": {"forearm": {"reach": [260, 60]}}}]`)
	ps := pose.At(q.Sk, q.Sk.Anim("a"), 0)
	if turn := ps.Turn(q.Sk.BoneIndex("forearm"), q.Sk.BoneIndex("upper_arm")); turn > -20 || len(notes) != 0 {
		t.Fatalf("the elbow turns %.0f°, notes %q", turn, notes)
	}
	// Names follow, and what a limit holds stays.
	q = edit(t, q, src, `[{"op": "rename", "kind": "bone", "from": "torso", "to": "trunk"}, {"op": "limit", "bone": "hand", "remove": true}]`)
	if len(q.Meta.Limits) != 2 || q.Meta.Limits[1].Of != "trunk" {
		t.Fatalf("limits %+v", q.Meta.Limits)
	}
	for _, bad := range []struct{ ops, msg string }{
		{`{"op": "limit", "bone": "hand", "from": 10}`, "from and to"},
		{`{"op": "limit", "bone": "hand", "from": 10, "to": 5}`, "give from below to"},
		{`{"op": "limit", "bone": "root", "from": 0, "to": 5}`, "hangs on none"},
		{`{"op": "limit", "bone": "hand", "of": "hand", "from": 0, "to": 5}`, "of: the limit of hand needs another bone"},
		{`{"op": "limit", "bone": "upper_arm", "remove": true}`, "no such limit"},
		{`{"op": "ground"}`, "give y"},
		{`{"op": "ground", "y": 3, "remove": true}`, "give y"},
	} {
		if msg := editErr(t, q, src, `[`+bad.ops+`]`); !strings.Contains(msg, bad.msg) {
			t.Fatalf("%s: error %q", bad.ops, msg)
		}
	}
}

// What the drawing has under the ground line is taken for right, and that is said.
func TestGround(t *testing.T) {
	p, src := fixture(t)
	q, notes := editNotes(t, p, src, `[{"op": "draw_order", "slot": "torso", "after": "hand"}, {"op": "ground", "y": 250}]`)
	if *q.Meta.Ground != 250 || len(notes) != 1 || !strings.Contains(notes[0], "the setup pose draws torso up to 30 px") || !strings.Contains(notes[0], "below this line already") {
		t.Fatalf("ground %v, notes %q", *q.Meta.Ground, notes)
	}
	if q, notes = editNotes(t, q, src, `[{"op": "ground", "y": 290}]`); *q.Meta.Ground != 290 || len(notes) != 0 {
		t.Fatalf("ground %v, notes %q", *q.Meta.Ground, notes)
	}
	if q = edit(t, q, src, `[{"op": "ground", "remove": true}]`); q.Meta.Ground != nil {
		t.Fatalf("ground %v after it was removed", *q.Meta.Ground)
	}
}

// A planted tip stays on every frame: by a shift of the body, or, when IK turns the bone, with the
// body on the circle its length allows.
func TestPlant(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[
		{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 6, "fps": 10, "loop": true},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"torso": {"move": [0, 0], "rotate": 0}}},
		{"op": "pose", "anim": "a", "frame": 3, "bones": {"torso": {"move": [30, -12], "rotate": 20}}},
		{"op": "copy_pose", "anim": "a", "from_frame": 0, "to_frame": 6}]`)
	tipOf := func(q string, ps *pose.Pose) geom.Vec { _, tip := boneEnds(p, ps, q); return tip }
	q, notes := editNotes(t, p, src, `[{"op": "plant", "anim": "a", "bone": "forearm", "by": "torso"}]`)
	if len(notes) != 1 || !strings.Contains(notes[0], "plant moves torso up to") || strings.Contains(notes[0], "still") {
		t.Fatalf("notes %q", notes)
	}
	for f := range 7 {
		near(t, "planted wrist", tipOf("forearm", pose.At(q.Sk, q.Sk.Anim("a"), float64(f)/10)), v(350, 130), 0.1)
	}

	// The wrist is held by IK at a bone of the root; the elbow stays where it is drawn.
	q = edit(t, fork(t, p), src, `[
		{"op": "add_bone", "name": "pin", "from": [330, 160], "to": [360, 160]},
		{"op": "ik", "name": "arm", "bones": ["upper_arm", "forearm"], "target": "pin", "bend": "negative"}]`)
	elbow := tipOf("upper_arm", pose.New(q.Sk))
	q, notes = editNotes(t, q, src, `[{"op": "plant", "anim": "a", "bone": "upper_arm", "by": "torso", "from_frame": 1}]`)
	if strings.Contains(notes[0], "still") {
		t.Fatalf("notes %q", notes)
	}
	for f := 1; f < 7; f++ {
		near(t, "planted elbow", tipOf("upper_arm", pose.At(q.Sk, q.Sk.Anim("a"), float64(f)/10)), elbow, 0.2)
	}
	if a, b := boneEnds(q, pose.At(q.Sk, q.Sk.Anim("a"), 0.3), "torso"); math.Abs(a.Dist(b)-120) > 0.01 || a.Dist(v(200, 250)) < 1 {
		t.Fatalf("the body does not move: torso %v %v", a, b)
	}

	for _, bad := range []struct{ ops, msg string }{
		{`"bone": "torso", "by": "forearm"`, "forearm does not carry torso"},
		{`"bone": "forearm"`, "by:"},
		{`"bone": "forearm", "by": "torso", "from_frame": 4, "to_frame": 2`, "lie within 0..6"},
	} {
		if msg := editErr(t, p, src, `[{"op": "plant", "anim": "a", `+bad.ops+`}]`); !strings.Contains(msg, bad.msg) {
			t.Fatalf("%s: error %q", bad.ops, msg)
		}
	}
}

// A settled figure touches the ground with what shows lowest, on every frame, as deep as it is drawn.
func TestSettle(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[
		{"op": "ground", "y": 250},
		{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 5, "fps": 10},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"root": {"rotate": 0}}},
		{"op": "pose", "anim": "a", "frame": 4, "bones": {"root": {"rotate": 90, "translate": [0, 300]}}}]`)
	lowest := func(p *project.Project, f int) float64 { return lowestAt(p, float64(f)) }
	drawn := lowest(p, 0) // the torso's round end goes below the line as it is drawn
	if drawn < 270 {
		t.Fatalf("the fixture stands at %.0f", drawn)
	}
	q, notes := editNotes(t, fork(t, p), src, `[{"op": "settle", "anim": "a"}]`)
	if len(notes) != 1 || !strings.Contains(notes[0], "settle moves root up to") || strings.Contains(notes[0], "still") {
		t.Fatalf("notes %q", notes)
	}
	if low := lowest(q, 0); math.Abs(low-drawn) > 1.5 {
		t.Fatalf("frame 0 moved: %.1f, drawn %.1f", low, drawn)
	}
	for f := 1; f < 5; f++ {
		if low := lowest(q, f); low < 248 || low > drawn+1.5 {
			t.Fatalf("frame %d stands at %.1f", f, low)
		}
	}
	// In the air she stays there with lift; what has sunk comes up.
	q, _ = editNotes(t, fork(t, p), src, `[{"op": "settle", "anim": "a", "lift": true, "from_frame": 1}]`)
	if a, b := lowest(p, 4), lowest(q, 4); a > 200 || math.Abs(a-b) > 0.1 {
		t.Fatalf("lift moved a figure in the air: %.1f, was %.1f", b, a)
	}
	// A part blown up is looked at on a small drawing, however large it gets.
	_, notes = editNotes(t, fork(t, p), src, `[{"op": "pose", "anim": "a", "frame": 2, "bones": {"hand": {"scale": [5000, 5000]}}}, {"op": "settle", "anim": "a"}]`)
	if len(notes) != 1 || !strings.Contains(notes[0], "settle moves root up to") || strings.Contains(notes[0], "-0 px") {
		t.Fatalf("notes %q", notes)
	}
	// Only the hand counts: the torso may sink.
	q, _ = editNotes(t, fork(t, p), src, `[{"op": "settle", "anim": "a", "slots": ["hand"], "to_frame": 0}]`)
	if low := lowest(q, 0); low < drawn+50 {
		t.Fatalf("the hand does not reach the ground: the torso at %.1f, drawn %.1f", low, drawn)
	}
	for _, bad := range []struct{ ops, msg string }{
		{`"by": "nose"`, "by:"},
		{`"slots": ["nose"]`, "no slot"},
		{`"from_frame": 9`, "lie within 0..4"},
	} {
		if msg := editErr(t, p, src, `[{"op": "settle", "anim": "a", `+bad.ops+`}]`); !strings.Contains(msg, bad.msg) {
			t.Fatalf("%s: error %q", bad.ops, msg)
		}
	}
	if msg := editErr(t, p, src, `[{"op": "ground", "remove": true}, {"op": "settle", "anim": "a"}]`); !strings.Contains(msg, "where the ground is") {
		t.Fatalf("error %q", msg)
	}
}

// lowestAt is the canvas y of the lowest pixel of animation "a" at a frame of 10 a second.
func lowestAt(p *project.Project, f float64) float64 {
	ps := pose.At(p.Sk, p.Sk.Anim("a"), f/10)
	low := 0.0
	for _, d := range ps.Drawables() {
		if down, _ := raster.Below(ps, p, d, 1e4, 0); down > 0 {
			low = max(low, p.Canvas().ToCanvas(geom.Vec{Y: 1e4 - down}).Y)
		}
	}
	return low
}

// settle and plant change the frames they are given. The others, and the way between those, stay
// as they were; the curves that ran there are cut, not baked.
func TestOnlyTheseFrames(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[{"op": "draw_order", "slot": "torso", "after": "hand"}, {"op": "ground", "y": 280}]`)
	const clip = `{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 9, "fps": 10}, `
	const loop = `{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 9, "fps": 10, "loop": true}, `
	jump := func(curve string) string {
		return `{"op": "pose", "anim": "a", "frame": 0, "curve": "` + curve + `", "bones": {"root": {"move": [0, 0]}}},
			{"op": "pose", "anim": "a", "frame": 5, "curve": "` + curve + `", "bones": {"root": {"move": [40, -150]}}},
			{"op": "pose", "anim": "a", "frame": 8, "bones": {"root": {"move": [0, 0]}}}`
	}
	const closed = `, {"op": "pose", "anim": "a", "frame": 9, "bones": {"root": {"move": [0, 0]}}}`
	root := func(p *project.Project, f float64) geom.Vec {
		at, _ := boneEnds(p, pose.At(p.Sk, p.Sk.Anim("a"), f/10), "root")
		return at
	}
	drawn := 280.0
	for _, c := range []struct {
		name, anim, op string
		keep           [][2]float64 // frames that stay, and what runs between them
		settled        []float64
		keys           []float64 // where the root has translate keys then, frames; nil: not looked at
		line           []float64 // half-way between two frames the root is half-way there
	}{
		{"in an eased jump", clip + jump("ease"), `"op": "settle", "from_frame": 4, "to_frame": 5`,
			[][2]float64{{0, 3}, {6, 8}}, []float64{4, 5}, []float64{0, 3, 4, 5, 6, 8}, nil},
		{"next to a key that eases", clip + `{"op": "pose", "anim": "a", "frame": 0, "bones": {"root": {"move": [0, -200]}}},
			{"op": "pose", "anim": "a", "frame": 3, "curve": "ease-in", "bones": {"root": {"move": [0, -190]}}}, {"op": "pose", "anim": "a", "frame": 8, "bones": {"root": {"move": [0, -90]}}}`,
			`"op": "settle", "from_frame": 4, "to_frame": 5`, [][2]float64{{0, 3}, {6, 8}}, []float64{4, 5}, []float64{0, 3, 4, 5, 6, 8}, []float64{3.5, 5.5}},
		{"keys between two frames", clip + `{"op": "pose", "anim": "a", "frame": 0, "bones": {"root": {"move": [0, 0]}}},
			{"op": "pose", "anim": "a", "time": 0.15, "bones": {"root": {"move": [0, -90]}}}, {"op": "pose", "anim": "a", "time": 0.35, "bones": {"root": {"move": [0, -20]}}},
			{"op": "pose", "anim": "a", "time": 0.45, "bones": {"root": {"move": [0, -99]}}}, {"op": "pose", "anim": "a", "time": 0.55, "bones": {"root": {"move": [0, -30]}}},
			{"op": "pose", "anim": "a", "frame": 8, "bones": {"root": {"move": [0, 0]}}}`,
			`"op": "settle", "from_frame": 4, "to_frame": 5`, [][2]float64{{0, 3}, {6, 8}}, []float64{4, 4.5, 5}, []float64{0, 1.5, 3, 4, 5, 6, 8}, []float64{3.5, 4.5, 5.5}},
		{"one frame, on a key", clip + jump("linear"), `"op": "settle", "from_frame": 5, "to_frame": 5`,
			[][2]float64{{0, 4}, {6, 8}}, []float64{5}, []float64{0, 4, 5, 6, 8}, nil},
		{"held poses", clip + jump("stepped"), `"op": "settle", "from_frame": 5, "to_frame": 6`,
			[][2]float64{{0, 4.75}, {7, 8}}, []float64{5, 5.75, 6, 6.75}, nil, nil},
		{"before the first key", clip + `{"op": "pose", "anim": "a", "frame": 5, "bones": {"root": {"move": [0, -150]}}}`,
			`"op": "settle", "from_frame": 5, "to_frame": 5`, [][2]float64{{0, 4}, {6, 8}}, []float64{5}, []float64{4, 5, 6}, nil},
		{"well before the first key, which comes as a jump", clip + `{"op": "pose", "anim": "a", "frame": 6, "bones": {"root": {"move": [0, -150]}}}`,
			`"op": "settle", "from_frame": 2, "to_frame": 3`, [][2]float64{{0, 1}, {4, 8}}, []float64{2, 3}, []float64{1, 2, 3, 4, 6}, nil},
		{"one held key", clip + `{"op": "pose", "anim": "a", "frame": 0, "curve": "stepped", "bones": {"root": {"move": [0, -150]}}},
			{"op": "pose", "anim": "a", "frame": 0, "bones": {"root": {"rotate": 0}}}, {"op": "pose", "anim": "a", "frame": 8, "bones": {"root": {"rotate": 60}}}`,
			`"op": "settle", "from_frame": 4`, [][2]float64{{0, 3}}, []float64{4, 4.5, 8}, []float64{0, 3, 4, 5, 6, 7, 8}, []float64{3.5, 4.5, 7.5}},
		{"a loop whose keys stop short of its end", loop + jump("linear"), `"op": "settle"`, nil, []float64{0, 4, 8}, []float64{0, 1, 2, 3, 4, 5, 6, 7, 8}, nil},
		{"the end of a loop by its own number", loop + `{"op": "pose", "anim": "a", "frame": 0, "bones": {"root": {"move": [0, -90]}}}, {"op": "copy_pose", "anim": "a", "from_frame": 0, "to_frame": 9}`,
			`"op": "settle", "from_frame": 8, "to_frame": 9`, [][2]float64{{0, 7}}, []float64{8, 9}, []float64{0, 7, 8, 9}, nil},
		{"a bone with no keys", clip + `{"op": "pose", "anim": "a", "frame": 5, "bones": {"hand": {"rotate": 5}}}`,
			`"op": "settle", "from_frame": 2, "to_frame": 3`, [][2]float64{{0, 1}, {4, 8}}, []float64{2, 3}, []float64{1, 2, 3, 4}, nil},
		{"from a frame on in a loop: its end is frame 0", loop + jump("ease") + closed, `"op": "settle", "from_frame": 5`,
			[][2]float64{{0, 4}, {9, 9}}, []float64{5, 6, 7, 8}, nil, nil},
		{"the start of a loop: its end goes along", loop + `{"op": "pose", "anim": "a", "frame": 0, "bones": {"root": {"move": [0, -90]}}},
			{"op": "pose", "anim": "a", "frame": 5, "bones": {"root": {"move": [40, -150]}}}, {"op": "copy_pose", "anim": "a", "from_frame": 0, "to_frame": 9}`,
			`"op": "settle", "to_frame": 1`, [][2]float64{{2, 8}}, []float64{0, 1, 9}, nil, nil},
		{"keys that run on past the last frame", clip + `{"op": "pose", "anim": "a", "frame": 0, "bones": {"root": {"move": [0, 0]}}},
			{"op": "pose", "anim": "a", "frame": 9, "bones": {"root": {"move": [0, -90]}}}`,
			`"op": "settle", "from_frame": 4`, [][2]float64{{0, 3}}, []float64{4, 8, 8.5, 9}, nil, nil},
	} {
		was := edit(t, fork(t, p), src, "["+c.anim+"]")
		q := edit(t, fork(t, was), src, `[{"anim": "a", `+c.op+`}]`)
		for _, k := range c.keep {
			for f := k[0]; f <= k[1]; f += 0.25 {
				if a, b := root(was, f), root(q, f); a.Dist(b) > 0.02 {
					t.Errorf("%s: frame %g moved from %v to %v", c.name, f, a, b)
				}
			}
		}
		for _, f := range c.settled {
			if low := lowestAt(q, f); math.Abs(low-drawn) > 1.5 {
				t.Errorf("%s: frame %g stands at %.1f", c.name, f, low)
			}
		}
		for _, f := range c.line {
			if at, want := root(q, f), root(q, f-0.5).Lerp(root(q, f+0.5), 0.5); at.Dist(want) > 0.02 {
				t.Errorf("%s: at frame %g the root is at %v, not half-way at %v", c.name, f, at, want)
			}
		}
		if c.keys == nil {
			continue
		}
		var at []float64
		for _, k := range q.Sk.Anim("a").BoneTimeline(0, false).Keys(model.ChTranslate) {
			at = append(at, math.Round(k.Time*1000)/100)
		}
		if !slices.Equal(at, c.keys) {
			t.Errorf("%s: keys at frames %v, want %v", c.name, at, c.keys)
		}
	}

	was := edit(t, fork(t, p), src, "["+clip+strings.ReplaceAll(jump("ease"), `"root"`, `"torso"`)+"]")
	q := edit(t, fork(t, was), src, `[{"op": "plant", "anim": "a", "bone": "forearm", "by": "torso", "from_frame": 3, "to_frame": 5}]`)
	wrist := func(p *project.Project, f float64) geom.Vec {
		_, tip := boneEnds(p, pose.At(p.Sk, p.Sk.Anim("a"), f/10), "forearm")
		return tip
	}
	for f := range 9 {
		want := wrist(was, float64(f))
		if f >= 3 && f <= 5 {
			want = v(350, 130)
		}
		near(t, fmt.Sprintf("plant: the wrist on frame %d", f), wrist(q, float64(f)), want, 0.1)
	}
}
