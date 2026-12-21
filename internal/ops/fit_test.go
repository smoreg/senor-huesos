// SPDX-License-Identifier: MIT OR Apache-2.0

package ops

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// A drawing of a known pose, made by posing the rig itself, is found again from another pose.
func TestFit(t *testing.T) {
	p, src := fixture(t)
	p = edit(t, p, src, `[{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 4, "fps": 4},
		{"op": "pose", "anim": "a", "frame": 2, "bones": {"torso": {"rotate": 8, "move": [12, -9]}, "upper_arm": {"rotate": 31}, "forearm": {"rotate": -22}}}]`)
	root, size := p.Meta.Root, p.Meta.Canvas
	img, _ := raster.Render(pose.At(p.Sk, p.Sk.Anim("a"), 0.5), p, raster.View{S: 1, OX: root[0], OY: root[1]}, int(size[0]), int(size[1]), 2, nil)
	f, err := os.Create(filepath.Join(src, "drawing.png"))
	if err != nil {
		t.Fatal(err)
	}
	png.Encode(f, img.Image())
	f.Close()

	q, notes := editNotes(t, fork(t, p), src, `[
		{"op": "pose", "anim": "a", "frame": 2, "bones": {"torso": {"rotate": 0, "translate": [0, 0]}, "upper_arm": {"rotate": 10}, "forearm": {"rotate": 0}}},
		{"op": "ref", "name": "k", "image": "drawing.png", "anim": "a", "frame": 2},
		{"op": "fit", "ref": "k", "bones": {"torso": 20, "upper_arm": 40, "forearm": 40}, "move": {"torso": 30}}]`)
	if len(notes) != 1 || !strings.Contains(notes[0], "fit k: the outline is off by") || strings.Contains(notes[0], "limit") {
		t.Fatalf("notes %q", notes)
	}
	for b, want := range map[string]float64{"torso": 8, "upper_arm": 31, "forearm": -22} {
		if got := turnAt(q, "a", b, 0.5); math.Abs(got-want) > 1.5 {
			t.Errorf("%s turned %v, want %v", b, got, want)
		}
	}
	at := sampleChannel(q.Sk.Anim("a").BoneTimeline(q.Sk.BoneIndex("torso"), false), model.ChTranslate, 0.5)
	if math.Hypot(at[0]-12, at[1]-9) > 1.5 { // canvas up is y up here
		t.Errorf("torso moved by %v", at)
	}

	// It stays within its limits and says where it stopped.
	_, notes = editNotes(t, fork(t, p), src, `[
		{"op": "pose", "anim": "a", "frame": 2, "bones": {"upper_arm": {"rotate": 10}}},
		{"op": "ref", "name": "k", "image": "drawing.png", "anim": "a", "frame": 2},
		{"op": "fit", "ref": "k", "bones": {"upper_arm": 5}}]`)
	if len(notes) != 1 || !strings.Contains(notes[0], "stopped at the limit: upper_arm") {
		t.Fatalf("notes %q", notes)
	}

	ref := `{"op": "ref", "name": "k", "image": "drawing.png", "anim": "a", "frame": 2}`
	for _, bad := range []struct{ ops, msg string }{
		{`{"op": "fit", "ref": "x", "bones": {"torso": 5}}`, `no reference "x"`},
		{`{"op": "ref", "name": "s", "image": "drawing.png"}, {"op": "fit", "ref": "s", "bones": {"torso": 5}}`, "shows the setup pose"},
		{ref + `, {"op": "fit", "ref": "k"}`, "which may turn"},
		{ref + `, {"op": "fit", "ref": "k", "bones": {"torso": 400}}`, "up to 180"},
		{ref + `, {"op": "fit", "ref": "k", "bones": {"torso": 4}, "hidden": ["cape"]}`, "hidden"},
		{ref + `, {"op": "add_bone", "name": "goal", "from": [350, 130], "to": [370, 130]}, {"op": "ik", "name": "arm", "bones": ["upper_arm", "forearm"], "target": "goal"},
			{"op": "fit", "ref": "k", "bones": {"forearm": 4}}`, "IK arm bends forearm"},
	} {
		if msg := editErr(t, p, src, `[`+bad.ops+`]`); !strings.Contains(msg, bad.msg) {
			t.Fatalf("%s: error %q", bad.ops, msg)
		}
	}
}
