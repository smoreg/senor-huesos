// SPDX-License-Identifier: MIT OR Apache-2.0

package ops

import (
	"math"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
)

// turnAt is the keyed rotation of a bone at a time.
func turnAt(p *project.Project, anim, bone string, t float64) float64 {
	return sampleChannel(p.Sk.Anim(anim).BoneTimeline(p.Sk.BoneIndex(bone), false), model.ChRotate, t)[0]
}

func TestSmooth(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 10, "fps": 10},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"torso": {"rotate": 0, "move": [0, 0]}, "hand": {"rotate": 5}}},
		{"op": "pose", "anim": "a", "frame": 2, "bones": {"torso": {"rotate": 30, "move": [10, 0]}}},
		{"op": "pose", "anim": "a", "frame": 5, "bones": {"torso": {"rotate": 40, "move": [20, 5]}, "hand": {"rotate": 15}}, "curve": "ease"},
		{"op": "pose", "anim": "a", "frame": 9, "bones": {"torso": {"rotate": 10}, "hand": {"rotate": 5}}}]`)
	q := edit(t, fork(t, p), src, `[{"op": "smooth", "anim": "a", "bones": ["torso"]}]`)
	at := func(x float64) float64 { return turnAt(q, "a", "torso", x) }
	speed := func(x float64) float64 { return (at(x+1e-3) - at(x-1e-3)) / 2e-3 }
	for _, k := range [][2]float64{{0, 0}, {0.2, 30}, {0.5, 40}, {0.9, 10}} {
		if math.Abs(at(k[0])-k[1]) > 1e-3 {
			t.Fatalf("the key at %v s became %v", k[0], at(k[0]))
		}
	}
	// One speed on both sides of the key it passes; standing still where it turns and at the ends.
	before, after := (at(0.2)-at(0.199))/1e-3, (at(0.201)-at(0.2))/1e-3
	if math.Abs(before-after) > 3 || before < 30 {
		t.Fatalf("speed at the key it passes: %.1f before, %.1f after", before, after)
	}
	for _, x := range []float64{0.5, 0.002, 0.898} {
		if v := speed(x); math.Abs(v) > 10 { // it does 150° a second on average
			t.Fatalf("speed %.1f at %v s", v, x)
		}
	}
	last := -1.0
	for x := 0.0; x <= 0.5; x += 0.01 {
		if v := at(x); v < last-1e-6 || v > 40+1e-6 {
			t.Fatalf("overshoots at %.2f s: %v", x, v)
		} else {
			last = v
		}
	}
	// Both components of a move have their own curve, and other bones keep theirs.
	if b := q.Sk.Anim("a").BoneTimeline(q.Sk.BoneIndex("torso"), false).Ch[model.ChTranslate][0].Curve.B; len(b) != 2 || b[0] == b[1] {
		t.Fatalf("translate curve %v", b)
	}
	if k := q.Sk.Anim("a").BoneTimeline(q.Sk.BoneIndex("hand"), false).Ch[model.ChRotate]; k[0].Curve.Kind != model.Linear {
		t.Fatalf("the hand's curves changed: %+v", k)
	}
	// Within a range, the rest stays; a hold stays a hold.
	q = edit(t, fork(t, p), src, `[{"op": "curve", "anim": "a", "frame": 2, "curve": "stepped", "bones": ["torso"]},
		{"op": "smooth", "anim": "a", "to_frame": 5}]`)
	k := q.Sk.Anim("a").BoneTimeline(q.Sk.BoneIndex("torso"), false).Ch[model.ChRotate]
	if k[0].Curve.Kind != model.Bezier || k[1].Curve.Kind != model.Stepped {
		t.Fatalf("curves %+v", k)
	}
	for i, v := range k[2].Curve.B[0] {
		if math.Abs(v-model.CurveEaseInOut.B[0][i]) > 1e-4 { // as near as the file keeps it
			t.Fatalf("curves %+v", k)
		}
	}
	if b := k[0].Curve.B[0]; b[3] != 1 {
		t.Fatalf("it does not slow down into the hold: %v", b)
	}
	if msg := editErr(t, p, src, `[{"op": "smooth", "anim": "a", "from_frame": 6, "to_frame": 8}]`); !strings.Contains(msg, "no two keys") {
		t.Fatalf("error %q", msg)
	}

	// A closed loop runs through its end without a stop.
	q = edit(t, fork(t, p), src, `[{"op": "anim", "name": "l"}, {"op": "clip", "anim": "l", "frames": 8, "fps": 8, "loop": true},
		{"op": "pose", "anim": "l", "time": 0, "bones": {"torso": {"rotate": 0}}},
		{"op": "pose", "anim": "l", "time": 0.25, "bones": {"torso": {"rotate": 10}}},
		{"op": "pose", "anim": "l", "time": 0.75, "bones": {"torso": {"rotate": -10}}},
		{"op": "pose", "anim": "l", "time": 1, "bones": {"torso": {"rotate": 0}}},
		{"op": "smooth", "anim": "l"}]`)
	in := (turnAt(q, "l", "torso", 1) - turnAt(q, "l", "torso", 0.999)) / 1e-3
	out := (turnAt(q, "l", "torso", 0.001) - turnAt(q, "l", "torso", 0)) / 1e-3
	if math.Abs(in-out) > 2 || in < 20 {
		t.Fatalf("speed into the loop's end %.1f, out of its start %.1f", in, out)
	}
}

func TestStagger(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[{"op": "anim", "name": "l"}, {"op": "clip", "anim": "l", "frames": 8, "durations": [0.1, 0.2, 0.1, 0.1, 0.1, 0.1, 0.2, 0.1], "loop": true},
		{"op": "pose", "anim": "l", "time": 0, "bones": {"upper_arm": {"rotate": 0}, "forearm": {"rotate": 0}, "hand": {"rotate": 0}}, "curve": "ease"},
		{"op": "pose", "anim": "l", "time": 0.3, "bones": {"upper_arm": {"rotate": 20}, "forearm": {"rotate": 20}, "hand": {"rotate": 20}}, "curve": [0.1, 0.6, 0.5, 1.2]},
		{"op": "pose", "anim": "l", "time": 1, "bones": {"upper_arm": {"rotate": 0}, "forearm": {"rotate": 0}, "hand": {"rotate": 0}}}]`)
	q := edit(t, fork(t, p), src, `[{"op": "stagger", "anim": "l", "bones": ["upper_arm", "forearm", "hand"], "by": 0.15, "unit": "time"}]`)
	for x := 0.0; x < 1; x += 0.013 {
		for i, b := range []string{"upper_arm", "forearm", "hand"} {
			want := turnAt(p, "l", b, math.Mod(x-0.15*float64(i)+1, 1))
			if got := turnAt(q, "l", b, x); math.Abs(got-want) > 0.02 {
				t.Fatalf("%s at %.3f s: %.3f, want %.3f", b, x, got, want)
			}
		}
	}
	for _, b := range []string{"forearm", "hand"} {
		k := q.Sk.Anim("l").BoneTimeline(q.Sk.BoneIndex(b), false).Ch[model.ChRotate]
		if k[0].Time != 0 || k[len(k)-1].Time != 1 || k[0].V[0] != k[len(k)-1].V[0] {
			t.Fatalf("%s does not close: %+v", b, k)
		}
	}
	// By frames of an uneven clip: the key at frame 2 (0.3 s) goes to frame 4 (0.5 s).
	q = edit(t, fork(t, p), src, `[{"op": "stagger", "anim": "l", "bones": ["upper_arm", "hand"], "by": 2}]`)
	if v := turnAt(q, "l", "hand", 0.5); math.Abs(v-20) > 1e-3 {
		t.Fatalf("hand at frame 4: %v", v)
	}
	// A wheel goes on turning over the seam.
	q = edit(t, fork(t, p), src, `[{"op": "pose", "anim": "l", "time": 0.3, "bones": {"hand": {"rotate": 100}}}, {"op": "pose", "anim": "l", "time": 1, "bones": {"hand": {"rotate": 360}}},
		{"op": "stagger", "anim": "l", "bones": ["upper_arm", "hand"], "by": 0.25, "unit": "time"}]`)
	if a, b := turnAt(q, "l", "hand", 0), turnAt(q, "l", "hand", 1); math.Abs(b-a-360) > 1e-3 || math.Abs(turnAt(q, "l", "hand", 0.55)-100) > 1e-3 {
		t.Fatalf("wheel from %v to %v", a, b)
	}

	// One time through: the first and the last pose stay.
	p = edit(t, fork(t, p), src, `[{"op": "anim", "name": "s"}, {"op": "clip", "anim": "s", "frames": 9, "fps": 10},
		{"op": "pose", "anim": "s", "frame": 0, "bones": {"forearm": {"rotate": 0}, "hand": {"rotate": 0}}},
		{"op": "pose", "anim": "s", "frame": 3, "bones": {"forearm": {"rotate": 30}, "hand": {"rotate": 30}}},
		{"op": "pose", "anim": "s", "frame": 8, "bones": {"forearm": {"rotate": 0}, "hand": {"rotate": 0}}}]`)
	q = edit(t, fork(t, p), src, `[{"op": "stagger", "anim": "s", "bones": ["forearm", "hand"], "by": 1.5}]`)
	k := q.Sk.Anim("s").BoneTimeline(q.Sk.BoneIndex("hand"), false).Ch[model.ChRotate]
	if len(k) != 3 || k[0].Time != 0 || math.Abs(k[1].Time-0.45) > 1e-6 || math.Abs(k[2].Time-0.8) > 1e-6 {
		t.Fatalf("hand keys %+v", k)
	}
	for _, bad := range []struct{ ops, msg string }{
		{`{"op": "stagger", "anim": "s", "bones": ["forearm", "hand"], "by": 5}`, "would pass its last one"},
		{`{"op": "stagger", "anim": "s", "bones": ["forearm"], "by": 1}`, "two or more"},
		{`{"op": "stagger", "anim": "s", "bones": ["forearm", "hand"]}`, "more than 0"},
		{`{"op": "stagger", "anim": "s", "bones": ["forearm", "torso"], "by": 1}`, "none of these bones"},
		{`{"op": "stagger", "anim": "l", "bones": ["forearm", "hand"], "by": 9}`, "the whole loop"},
		{`{"op": "pose", "anim": "l", "time": 1, "bones": {"hand": {"rotate": 3}}}, {"op": "stagger", "anim": "l", "bones": ["forearm", "hand"], "by": 1}`, "does not close the loop"},
	} {
		if msg := editErr(t, p, src, `[`+bad.ops+`]`); !strings.Contains(msg, bad.msg) {
			t.Fatalf("%s: error %q", bad.ops, msg)
		}
	}
}

func TestSpring(t *testing.T) {
	p, src := fixture(t)
	// The arm turns 60° in a fifth of a second and stays: the hand trails, swings past, settles.
	p = edit(t, p, src, `[{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 73, "fps": 24},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"upper_arm": {"rotate": 0}}},
		{"op": "pose", "anim": "a", "time": 0.5, "bones": {"upper_arm": {"rotate": 0}}},
		{"op": "pose", "anim": "a", "time": 0.7, "bones": {"upper_arm": {"rotate": 60}}}]`)
	q, notes := editNotes(t, fork(t, p), src, `[{"op": "spring", "anim": "a", "bones": ["hand"], "swings": 2, "damping": 0.12, "limit": 90}]`)
	if !strings.Contains(strings.Join(notes, " "), "spring swings hand up to") {
		t.Fatalf("notes %q", notes)
	}
	off := func(x float64) float64 { return turnAt(q, "a", "hand", x) }
	for _, x := range []float64{0, 0.2, 0.45} {
		if v := off(x); math.Abs(v) > 1e-3 {
			t.Fatalf("it moves before the arm does: %v at %v s", v, x)
		}
	}
	if v := off(0.6); v > -15 {
		t.Fatalf("it does not trail: %v", v)
	}
	// Zero crossings after the arm stops come half a period apart: 0.25 s at 2 swings a second.
	var cross []float64
	for x := 0.75; x < 2.5; x += 0.001 {
		if a, b := off(x), off(x+0.001); a*b < 0 {
			cross = append(cross, x)
		}
	}
	if len(cross) < 4 || math.Abs(cross[3]-cross[1]-0.5) > 0.03 {
		t.Fatalf("it crosses its rest at %v", cross)
	}
	// After 1.6 s more, exp(-0.12·2π·2·1.6) = 9% of at most 90° is left.
	if a, b := math.Abs(off(2.3)), math.Abs(off(3)); a > 8.1 || b > 1e-3 {
		t.Fatalf("not settling: %v off at 2.3 s, %v at the last frame", a, b)
	}
	if n := len(q.Sk.Anim("a").BoneTimeline(q.Sk.BoneIndex("hand"), false).Ch[model.ChRotate]); n != 73 {
		t.Fatalf("%d keys for 73 frames", n)
	}

	// Hanging: however the arm turns, the hand ends up pointing as in the setup pose.
	q = edit(t, fork(t, p), src, `[{"op": "spring", "anim": "a", "bones": ["hand"], "damping": 1, "hang": 1, "limit": 120}]`)
	hand := q.Sk.BoneIndex("hand")
	was := pose.New(q.Sk).World[hand].Rotation()
	if is := pose.At(q.Sk, q.Sk.Anim("a"), 3).World[hand].Rotation(); math.Abs(geom.WrapDeg(is-was)) > 1 {
		t.Fatalf("hangs at %.1f°, in the setup pose at %.1f°", is, was)
	}

	// A short clip that ends as the arm stops: hand and forearm trail, and still end on their keys.
	still := edit(t, fork(t, p), src, `[{"op": "clip", "anim": "a", "frames": 18, "fps": 24}, {"op": "pose", "anim": "a", "frame": 17, "bones": {"hand": {"rotate": 9}}}]`)
	q = edit(t, fork(t, still), src, `[{"op": "spring", "anim": "a", "bones": ["hand", "forearm"], "swings": 2, "damping": 0.12, "limit": 40}]`)
	for b, want := range map[string]float64{"hand": 9, "forearm": 0} {
		points := func(p *project.Project, x float64) float64 {
			return pose.At(p.Sk, p.Sk.Anim("a"), x).World[p.Sk.BoneIndex(b)].Rotation()
		}
		if late := geom.WrapDeg(points(q, 0.6) - points(still, 0.6)); late > -10 {
			t.Fatalf("%s is %v° off midway", b, late)
		}
		if end := turnAt(q, "a", b, 17.0/24); math.Abs(end-want) > 1e-3 {
			t.Fatalf("%s is at %v° at the end", b, end)
		}
		for _, k := range q.Sk.Anim("a").BoneTimeline(q.Sk.BoneIndex(b), false).Ch[model.ChRotate] {
			if math.Abs(k.V[0]-want) > 40+1e-3 {
				t.Fatalf("%s goes past the limit: %v", b, k)
			}
		}
	}

	// A chain in a loop of long frames: closed, the same round after round, keys no further than 1/24 s apart.
	q = edit(t, fork(t, p), src, `[{"op": "anim", "name": "l"}, {"op": "clip", "anim": "l", "frames": 4, "fps": 4, "loop": true},
		{"op": "pose", "anim": "l", "time": 0, "bones": {"upper_arm": {"rotate": -15}}, "curve": "ease"},
		{"op": "pose", "anim": "l", "time": 0.5, "bones": {"upper_arm": {"rotate": 15}}, "curve": "ease"},
		{"op": "pose", "anim": "l", "time": 1, "bones": {"upper_arm": {"rotate": -15}}},
		{"op": "spring", "anim": "l", "bones": ["hand", "forearm"]}]`)
	for _, b := range []string{"forearm", "hand"} {
		k := q.Sk.Anim("l").BoneTimeline(q.Sk.BoneIndex(b), false).Ch[model.ChRotate]
		most := 0.0
		for i := range k {
			most = math.Max(most, math.Abs(k[i].V[0]))
			if i > 0 && k[i].Time-k[i-1].Time > springGap+1e-4 {
				t.Fatalf("%s keys %.3f s apart", b, k[i].Time-k[i-1].Time)
			}
		}
		// The change of speed from key to key, round the loop: no larger at the seam than elsewhere.
		n := len(k) - 1
		jerk := func(i int) float64 { return math.Abs(k[(i+1)%n].V[0] - 2*k[i%n].V[0] + k[(i+n-1)%n].V[0]) }
		elsewhere := 0.0
		for i := 2; i < n-1; i++ {
			elsewhere = math.Max(elsewhere, jerk(i))
		}
		if k[0].V[0] != k[n].V[0] || most < 3 || jerk(0) > elsewhere*1.05 {
			t.Fatalf("%s: first %v, last %v, most %v, change of speed at the seam %v, elsewhere %v", b, k[0].V, k[n].V, most, jerk(0), elsewhere)
		}
	}
	for _, bad := range []struct{ ops, msg string }{
		{`{"op": "spring", "anim": "a", "bones": []}`, "name the ones"},
		{`{"op": "spring", "anim": "a", "bones": ["hand"], "swings": 50}`, "swings: 0.2 to 20"},
		{`{"op": "spring", "anim": "a", "bones": ["hand"], "damping": 2}`, "damping: 0 to 1"},
		{`{"op": "spring", "anim": "a", "bones": ["hand", "hand"]}`, "named twice"},
		{`{"op": "add_bone", "name": "goal", "from": [350, 130], "to": [370, 130]}, {"op": "ik", "name": "arm", "bones": ["upper_arm", "forearm"], "target": "goal"}, {"op": "spring", "anim": "a", "bones": ["forearm"]}`, "IK arm bends forearm"},
	} {
		if msg := editErr(t, p, src, `[`+bad.ops+`]`); !strings.Contains(msg, bad.msg) {
			t.Fatalf("%s: error %q", bad.ops, msg)
		}
	}
}
