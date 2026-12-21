// SPDX-License-Identifier: MIT OR Apache-2.0

package spine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/model"
)

// A rig with something of everything that is kept, in the 4.2 layout.
const rig = `{
"skeleton": {"spine": "4.2.0", "images": "./images/", "fps": 24},
"bones": [
 {"name": "root"},
 {"name": "arm", "parent": "root", "length": 50, "x": 10, "y": 20, "rotation": 30, "inherit": "noScale"},
 {"name": "hand", "parent": "arm", "length": 20, "x": 50, "scaleY": 0.5, "shearX": 3},
 {"name": "goal", "parent": "root", "x": 60, "y": 40}],
"slots": [
 {"name": "sleeve", "bone": "arm", "attachment": "sleeve"},
 {"name": "glove", "bone": "hand", "color": "ff000080", "blend": "additive", "attachment": "glove"}],
"ik": [{"name": "reach", "order": 0, "bones": ["arm", "hand"], "target": "goal", "mix": 0.5, "softness": 4, "bendPositive": false}],
"skins": [{"name": "default", "attachments": {
 "sleeve": {"sleeve": {"type": "mesh", "uvs": [0, 0, 1, 0, 1, 1, 0, 1], "triangles": [0, 1, 2, 2, 3, 0], "hull": 4, "width": 60, "height": 20,
  "vertices": [1, 1, 0, 10, 1, 2, 1, 60, 10, 0.5, 2, 10, 10, 0.5, 1, 2, 10, -10, 1, 1, 1, 0, -10, 1]}},
 "glove": {"glove": {"x": 10, "width": 20, "height": 16}, "fist": {"path": "hands/fist", "x": 8, "rotation": 5, "width": 18, "height": 18}}}}],
"events": {"hit": {"int": 3}},
"animations": {"wave": {
 "slots": {"glove": {"attachment": [{"time": 0.5, "name": "fist"}, {"time": 1}], "rgba": [{"color": "ffffffff"}, {"time": 1, "color": "ffffff00"}]}},
 "bones": {"arm": {"rotate": [{"curve": [0.2, 0, 0.8, 30]}, {"time": 1, "value": 30}], "translate": [{"curve": "stepped"}, {"time": 1, "x": 5}]}},
 "ik": {"reach": [{"mix": 0}, {"time": 1, "mix": 1, "softness": 2, "bendPositive": false}]},
 "attachments": {"default": {"sleeve": {"sleeve": {"deform": [{"offset": 2, "vertices": [1, -1]}, {"time": 1}]}}}},
 "drawOrder": [{"time": 0.5, "offsets": [{"slot": "sleeve", "offset": 1}]}, {"time": 1}],
 "events": [{"time": 0.5, "name": "hit", "int": 4}]}}}`

func read(t *testing.T, s string) *model.Skeleton {
	t.Helper()
	r, err := Read([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Dropped) != 0 {
		t.Fatalf("dropped %v", r.Dropped)
	}
	return r.Skeleton
}

// What is read is written, read back the same and written the same again.
func TestRoundTrip(t *testing.T) {
	sk := read(t, rig)
	once := Write(sk, Bounds{W: 10, H: 10})
	if twice := Write(read(t, string(once)), Bounds{W: 10, H: 10}); string(twice) != string(once) {
		t.Fatalf("written twice it differs:\n%s\n%s", once, twice)
	}
	arm, hand := sk.Bones[1], sk.Bones[2]
	if arm.Inherit != model.InheritNoScale || arm.Rotation != 30 || hand.ScaleY != 0.5 || hand.ScaleX != 1 || hand.ShearX != 3 {
		t.Errorf("bones %+v %+v", arm, hand)
	}
	if ik := sk.IK[0]; ik.Mix != 0.5 || ik.Softness != 4 || ik.BendPositive || len(ik.Bones) != 2 || ik.Target != 3 {
		t.Errorf("IK %+v", ik)
	}
	mesh := sk.Slots[0].Find("sleeve")
	if len(mesh.Weights) != 4 || len(mesh.Weights[1]) != 2 || mesh.Weights[1][1] != (model.Weight{Bone: 2, X: 10, Y: 10, W: 0.5}) {
		t.Errorf("weights %+v", mesh.Weights)
	}
	if fist := sk.Slots[1].Find("fist"); fist.Image() != "hands/fist" || sk.Slots[1].Color[3] < 0.5 || sk.Slots[1].Color[3] > 0.51 {
		t.Errorf("fist %+v, colour %v", fist, sk.Slots[1].Color)
	}
	a := sk.Anim("wave")
	turn := a.BoneTimeline(1, false).Ch[model.ChRotate]
	if b, ok := turn[0].Curve.For(0); !ok || b != [4]float64{0.2, 0, 0.8, 1} {
		t.Errorf("the curve comes out as %v: handles should be shares of the time and of the change", turn[0].Curve)
	}
	if len(a.Deform) != 1 || a.Deform[0].Keys[0].Offset != 2 || len(a.DrawOrder) != 2 || *a.Events[0].Int != 4 || a.Duration() != 1 {
		t.Errorf("animation %+v", a)
	}
}

// Reading a curve and writing it gives the numbers there were, however short the key or small the
// change; values that move alike share one shape, and only they.
func TestCurvesKeepTheirNumbers(t *testing.T) {
	const keys = `{"skeleton": {"spine": "4.2"}, "bones": [{"name": "root"}, {"name": "arm", "parent": "root"}], "animations": {"a": {"bones": {"arm": {"%s": [
		{"time": 0.04167, %s, "curve": [%s]},
		{"time": 0.08333, %s}]}}}}}`
	for _, c := range []struct {
		channel, from, curve, to string
		shapes                   int
	}{
		{"rotate", `"value": -8`, "0.05556, -10.14286, 0.06944, -13", `"value": -13`, 1},
		{"rotate", `"value": 0.1`, "0.05917, 0.1, 0.06583, 0.10003", `"value": 0.10003`, 1},
		{"translate", `"x": 3.5, "y": -200`, "0.05917, 3.5, 0.06583, 3.58, 0.05917, -200, 0.06583, 1800", `"x": 3.58, "y": 1800`, 1},
		{"translate", `"x": 3.5, "y": -200`, "0.05917, 3.50001, 0.06583, 3.50003, 0.05917, 466.66667, 0.06583, 1133.33333", `"x": 3.50004, "y": 1800`, 1},
		{"translate", `"x": 3.5, "y": -200`, "0.05917, 3.5, 0.06583, 3.58, 0.05917, 100, 0.06583, 1800", `"x": 3.58, "y": 1800`, 2},
		{"translate", `"x": 3.5, "y": 7`, "0.05917, 3.5, 0.06583, 3.5, 0.05917, 7, 0.06583, 8", `"x": 3.5, "y": 8`, 1},
	} {
		sk := read(t, fmt.Sprintf(keys, c.channel, c.from, c.curve, c.to))
		if out := string(Write(sk, Bounds{})); !strings.Contains(out, `"curve": [`+c.curve+`]`) {
			t.Errorf("%s from %s to %s: curve [%s] is written in\n%s", c.channel, c.from, c.to, c.curve, out)
		}
		for _, ch := range sk.Anims[0].BoneTimeline(1, false).Ch {
			if len(ch) > 0 && len(ch[0].Curve.B) != c.shapes {
				t.Errorf("%s [%s]: %d shapes, want %d", c.channel, c.curve, len(ch[0].Curve.B), c.shapes)
			}
		}
	}
}

// What the rest has no use for is left out and named.
func TestDropped(t *testing.T) {
	r, err := Read([]byte(`{"skeleton": {"spine": "4.1"}, "bones": [{"name": "root"}], "slots": [{"name": "s", "bone": "root", "attachment": "clip"}],
		"transform": [{"name": "t"}], "path": [{"name": "p"}],
		"skins": [{"name": "default", "attachments": {"s": {"clip": {"type": "clipping"}}}}, {"name": "red"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(r.Dropped, "; ")
	for _, want := range []string{"transform constraints", "path constraints", "clipping attachments", "skins other than default"} {
		if !strings.Contains(all, want) {
			t.Errorf("%q is not named in %q", want, all)
		}
	}
	if r.Skeleton.Slots[0].Attachment != "" {
		t.Errorf("the slot still shows %q, which was dropped", r.Skeleton.Slots[0].Attachment)
	}
}

// Versions whose layout is another are refused; a file that does not tell its version is read.
func TestVersions(t *testing.T) {
	for version, ok := range map[string]bool{
		"4.2.0": true, "4.0": true, "4.3.17-beta": true, "3.8.99": true, "3.8": true, "": true, "0.0.00": true,
		"2.1.27": false, "3.7.94": false, "3.80": false, "3": false, "5.0.1": false, "40.1": false, "next": false,
	} {
		_, err := Read([]byte(strings.Replace(rig, `"spine": "4.2.0"`, `"spine": "`+version+`"`, 1)))
		if ok && err != nil || !ok && (err == nil || !strings.Contains(err.Error(), "version "+version+" of the format")) {
			t.Errorf("version %q: error %v, want it read: %v", version, err, ok)
		}
	}
	if _, err := Read([]byte(strings.Replace(rig, `"spine": "4.2.0"`, `"spine": 4.2`, 1))); err == nil {
		t.Error("a version that is a number was read")
	}
}

// Files nobody could draw are refused with the place named, and never crash the reader.
func TestRefuses(t *testing.T) {
	for _, c := range []struct{ old, new, want string }{
		{`"parent": "root", "length": 50`, `"parent": "hand", "length": 50`, `unknown parent "hand"`},
		{`{"name": "goal"`, `{"name": "arm"`, `two bones are named "arm"`},
		{`"length": 50`, `"length": 1e300`, `bone "arm": a number in it is past 1e+06`},
		{`"fps": 24`, `"fps": 1e9`, `fps 1e+09`},
		{`"hull": 4`, `"hull": 1e300`, `"hull": 1e+300 is not a whole number`},
		{`"hull": 4`, `"hull": 99`, `bad hull`},
		{`"triangles": [0, 1, 2`, `"triangles": [0, 1, 1e18`, `triangles: 1e+18`},
		{`"triangles": [0, 1, 2`, `"triangles": [0, 1, 9`, `triangle index 9`},
		{`"vertices": [1, 1, 0, 10, 1`, `"vertices": [1e18, 1, 0, 10, 1`, `the number of bones`},
		{`"vertices": [1, 1, 0, 10, 1`, `"vertices": [900, 1, 0, 10, 1`, `cut short`},
		{`"vertices": [1, 1, 0, 10, 1`, `"vertices": [1, 77, 0, 10, 1`, `bad bone`},
		{`"vertices": [1, 1, 0, 10, 1`, `"vertices": [1, 1, 1e300, 10, 1`, `vertex 0: a number in it is past`},
		{`10, 10, 0.5, 1, 2`, `10, 10, 0.9, 1, 2`, `add up to 1.4`},
		{`"offset": 2, "vertices"`, `"offset": 1e18, "vertices"`, `"offset"`},
		{`"offset": 2, "vertices"`, `"offset": 9, "vertices"`, `covers values 9..11 of 10`},
		{`{"slot": "sleeve", "offset": 1}`, `{"slot": "sleeve", "offset": 1}, {"slot": "sleeve", "offset": 0}`, `moves slot "sleeve" twice`},
		{`"time": 0.5, "name": "hit"`, `"time": -1, "name": "hit"`, `times go from 0`},
		{`"time": 0.5, "name": "hit"`, `"time": 1e9, "name": "hit"`, `times go from 0`},
		{`"time": 0.5, "name": "hit"`, `"time": 3000, "name": "hit"`, `72000 frames`},
		{`"curve": [0.2, 0, 0.8, 30]`, `"curve": [0.2, 0, 0.8, 1e300]`, `rotate: a number in the key`},
		{`"target": "goal"`, `"target": "hand"`, `must not be below the chain`},
		{`"path": "hands/fist"`, `"path": "../../fist"`, `outside the images folder`},
	} {
		if strings.Count(rig, c.old) < 1 {
			t.Fatalf("%s is not in the rig", c.old)
		}
		_, err := Read([]byte(strings.Replace(rig, c.old, c.new, 1)))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q", c.new, err, c.want)
		}
	}
}
