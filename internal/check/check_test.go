// SPDX-License-Identifier: MIT OR Apache-2.0

package check

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/ops"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
)

const canvasW, canvasH = 400, 300

type shape func(x, y float64) float64 // coverage of the pixel centred at (x, y)

func capsule(a, b geom.Vec, r float64) shape {
	return func(x, y float64) float64 {
		p := geom.Vec{X: x, Y: y}
		d := b.Sub(a)
		t := math.Max(0, math.Min(1, p.Sub(a).Dot(d)/d.Dot(d)))
		return math.Max(0, math.Min(1, r+0.5-p.Dist(a.Add(d.Scale(t)))))
	}
}

func rect(x0, y0, x1, y1 float64) shape {
	return func(x, y float64) float64 {
		if x >= x0 && x < x1 && y >= y0 && y < y1 {
			return 1
		}
		return 0
	}
}

func v(x, y float64) geom.Vec { return geom.Vec{X: x, Y: y} }

// build draws the pictures on canvas-sized images in a temporary folder and makes a project
// from them with ops.
func build(t *testing.T, pics map[string]shape, opsJSON string) (*project.Project, string) {
	t.Helper()
	return buildAt(t, 280, pics, opsJSON)
}

// buildAt is build with the root so far down.
func buildAt(t *testing.T, rootY float64, pics map[string]shape, opsJSON string) (*project.Project, string) {
	t.Helper()
	dir := t.TempDir()
	art := filepath.Join(dir, "art")
	os.MkdirAll(art, 0o755)
	k := 0
	for name, sh := range pics {
		img := image.NewNRGBA(image.Rect(0, 0, canvasW, canvasH))
		col := color.NRGBA{uint8(60 + 40*k%180), uint8(200 - 30*k%150), 120, 255}
		k++
		for y := range canvasH {
			for x := range canvasW {
				if c := sh(float64(x)+0.5, float64(y)+0.5); c > 0 {
					col.A = uint8(255 * c)
					img.SetNRGBA(x, y, col)
				}
			}
		}
		f, _ := os.Create(filepath.Join(art, name+".png"))
		png.Encode(f, img)
		f.Close()
	}
	p, err := project.Create(filepath.Join(dir, "rig"), [2]float64{canvasW, canvasH}, [2]float64{200, rootY})
	if err != nil {
		t.Fatal(err)
	}
	return edit(t, p, art, opsJSON), art
}

func edit(t *testing.T, p *project.Project, art, opsJSON string) *project.Project {
	t.Helper()
	q, _, err := ops.Edit(p, art, json.RawMessage(opsJSON), "")
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// try applies ops to a copy in memory: p and its folder stay as they are.
func try(t *testing.T, p *project.Project, art, opsJSON string) *project.Project {
	t.Helper()
	q, _, err := ops.Try(p, art, json.RawMessage(opsJSON))
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// armOps is a torso with an arm: upper arm, forearm and hand bones.
const armOps = `
	{"op": "add_bone", "name": "torso", "from": [200, 250], "to": [200, 130]},
	{"op": "add_bone", "name": "upper_arm", "parent": "torso", "from": [205, 130], "to": [280, 130]},
	{"op": "add_bone", "name": "forearm", "parent": "upper_arm", "from": [280, 130], "to": [350, 130]},
	{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"}`

func run(t *testing.T, p *project.Project, o Options) *Report {
	t.Helper()
	r, err := Run(p, o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func findMsg(r *Report, check, text string) *Finding {
	for i := range r.Findings {
		f := &r.Findings[i]
		if f.Check == check && strings.Contains(f.Message, text) {
			return f
		}
	}
	return nil
}

// worstPx reads the number of px in "up to N px".
func worstPx(msg string) float64 {
	var n float64
	if i := strings.Index(msg, "up to "); i >= 0 {
		fmt.Sscanf(msg[i+len("up to "):], "%g", &n)
	}
	return n
}

// worstArea reads the number of px² in "up to N px²".
func worstArea(msg string) float64 { return worstPx(msg) }

func find(r *Report, check, where string) *Finding {
	for i := range r.Findings {
		f := &r.Findings[i]
		if f.Check == check && (where == "" || f.Where == where) {
			return f
		}
	}
	return nil
}

func TestGapsAtARigidJoint(t *testing.T) {
	p, art := build(t, map[string]shape{
		"torso": capsule(v(200, 240), v(200, 140), 40),
		"upper": rect(205, 114, 280, 146),
		"fore":  rect(280, 114, 350, 146),
		"cop":   capsule(v(280, 130), v(281, 130), 22),
	}, `[`+armOps+`,
		{"op": "add_part", "name": "upper", "image": "upper.png", "bone": "upper_arm"},
		{"op": "add_part", "name": "fore", "image": "fore.png", "bone": "forearm"},
		{"op": "anim", "name": "bend"},
		{"op": "clip", "anim": "bend", "frames": 4, "fps": 4},
		{"op": "pose", "anim": "bend", "frame": 0, "bones": {"forearm": {"rotate": 0}}},
		{"op": "pose", "anim": "bend", "frame": 3, "bones": {"forearm": {"rotate": 30}}}]`)
	r := run(t, p, Options{Checks: []string{"gaps"}})
	f := find(r, "gaps", "forearm")
	if f == nil || f.Level != "warning" || !strings.Contains(f.Message, "the joint of forearm with upper_arm opens") ||
		!strings.Contains(f.Message, `(upper / fore); check joint={"bone": "forearm"}`) {
		t.Fatalf("no gap at the elbow: %+v", r.Findings)
	}
	// Frame 3 bends 30°: the outer corner of the 32 px thick arm opens 8 px.
	if !strings.HasSuffix(f.Frames, "2-3") || worstPx(f.Message) < 6 || worstPx(f.Message) > 9 {
		t.Fatalf("gap %+v", f)
	}
	if f.At == nil || math.Abs(f.At[0]-284) > 3 || math.Abs(f.At[1]-145) > 3 {
		t.Fatalf("gap at %v, want near (284, 145)", f.At)
	}
	// The torso and the upper arm overlap at the shoulder and stay put: no gap there.
	if len(r.Findings) != 1 {
		t.Fatalf("false gaps %+v", r.Findings)
	}
	// Hiding the forearm hides the gap.
	if r := run(t, p, Options{Checks: []string{"gaps"}, Hidden: []string{"fore"}}); len(r.Findings) != 0 {
		t.Fatalf("findings with the forearm hidden: %+v", r.Findings)
	}
	// A plate over the elbow covers the wedge.
	q := try(t, p, art, `[{"op": "add_part", "name": "cop", "image": "cop.png", "bone": "upper_arm"}]`)
	if r := run(t, q, Options{Checks: []string{"gaps"}}); len(r.Findings) != 0 {
		t.Fatalf("findings with the elbow covered: %+v", r.Findings)
	}
	// The wedge opens 2 px at about 7° either way; under the plate the elbow bends further.
	lo, hi, whyLo, whyHi, err := JointRange(p, "forearm", 2, 90, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if lo < -10 || lo > -4 || hi < 4 || hi > 10 || !strings.Contains(whyLo, "upper / fore") || !strings.Contains(whyHi, "upper / fore") {
		t.Fatalf("range %v..%v (%s; %s)", lo, hi, whyLo, whyHi)
	}
	lo2, hi2, _, _, err := JointRange(q, "forearm", 2, 90, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if lo2 >= lo || hi2 <= hi {
		t.Fatalf("with the plate %v..%v, without %v..%v", lo2, hi2, lo, hi)
	}
}

// How two parts fit at a joint: how far it is across where they touch, and to the nearest bare
// pixel.
func TestWindow(t *testing.T) {
	block := func(x0, y0, x1, y1 int) *bitmap {
		b := &bitmap{x0: x0, y0: y0, w: x1 - x0, h: y1 - y0}
		b.in = slices.Repeat([]bool{true}, b.w*b.h)
		return b
	}
	for _, c := range []struct {
		name                string
		child, other, third *bitmap
		contact, own, cover float64
	}{
		// Two blocks 20 px tall, side by side at the place.
		{"edge to edge", block(0, -10, 15, 10), block(-15, -10, 0, 10), nil, 20.1, 10.5, 10.5},
		{"over each other", block(-4, -10, 15, 10), block(-15, -10, 4, 10), nil, 22.3, 10.5, 10.5},
		{"a corner", block(0, 6, 15, 16), block(-15, -10, 0, 10), nil, 6, 0.5, 0.5},
		{"apart", block(3, -10, 15, 10), block(-15, -10, 0, 10), nil, 0, 0.5, 0.5},
		{"apart, over a third", block(3, -10, 15, 10), block(-15, -10, 0, 10), block(-15, -15, 15, 15), 0, 0.5, 12},
		{"nothing drawn", nil, nil, nil, 0, 0.5, 0.5},
	} {
		w := newWindow(geom.Vec{}, 12)
		for i, m := range []*bitmap{c.child, c.other, c.third} {
			if m != nil {
				w.add(m, [3]byte{ofChild | ofAny, ofOther | ofAny, ofAny}[i])
			}
		}
		if got := w.contact(); math.Abs(got-c.contact) > 1 {
			t.Errorf("%s: contact %.1f px, want %.1f", c.name, got, c.contact)
		}
		if own, cover := w.clear(ofChild|ofOther), w.clear(ofAny); math.Abs(own-c.own) > 0.5 || math.Abs(cover-c.cover) > 0.5 {
			t.Errorf("%s: clear for %.1f px, %.1f with every part; want %.1f and %.1f", c.name, own, cover, c.own, c.cover)
		}
	}
}

func TestGapsWhereBonesMeetWithoutParent(t *testing.T) {
	// The foot hangs from the root, as under IK: it meets the shin only where the shin ends.
	p, _ := build(t, map[string]shape{
		"leg":  rect(190, 140, 210, 222),
		"boot": rect(188, 218, 262, 236),
	}, `[
		{"op": "add_bone", "name": "thigh", "from": [200, 60], "to": [200, 140]},
		{"op": "add_bone", "name": "shin", "parent": "thigh", "from": [200, 140], "to": [200, 220]},
		{"op": "add_bone", "name": "foot", "from": [200, 220], "to": [260, 220]},
		{"op": "add_part", "name": "leg", "image": "leg.png", "bone": "shin"},
		{"op": "add_part", "name": "boot", "image": "boot.png", "bone": "foot"},
		{"op": "anim", "name": "kick"},
		{"op": "clip", "anim": "kick", "frames": 2, "fps": 2},
		{"op": "pose", "anim": "kick", "frame": 0, "bones": {"shin": {"rotate": 0}}},
		{"op": "pose", "anim": "kick", "frame": 1, "bones": {"shin": {"rotate": 60}}}]`)
	r := run(t, p, Options{Checks: []string{"gaps"}})
	f := find(r, "gaps", "foot")
	if f == nil || f.Level != "warning" || f.Frames != "1" || !strings.HasSuffix(f.Message, "(leg / boot)") {
		t.Fatalf("no gap where the shin leaves the foot: %+v", r.Findings)
	}
}

// An arm lifted off the body leaves the armpit bare, along most of where the two met: that is
// the outline of the new pose. An arm whose end is not drawn under the body hangs by a corner.
func TestArmpitIsNotAGap(t *testing.T) {
	for _, c := range []struct {
		name  string
		arm   shape
		joint string
		gap   bool
	}{
		{"a round shoulder", capsule(v(265, 120), v(265, 215), 20), `[265, 120]`, false},
		{"a square end", rect(250, 100, 290, 230), `[250, 120]`, true},
	} {
		p, _ := build(t, map[string]shape{"torso": rect(150, 95, 250, 300), "arm": c.arm}, `[
			{"op": "add_bone", "name": "chest", "from": [200, 300], "to": [200, 100]},
			{"op": "add_bone", "name": "arm", "parent": "chest", "from": `+c.joint+`, "to": [265, 215]},
			{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "chest"},
			{"op": "add_part", "name": "arm", "image": "arm.png", "bone": "arm"},
			{"op": "anim", "name": "lift"},
			{"op": "clip", "anim": "lift", "frames": 4, "fps": 4},
			{"op": "pose", "anim": "lift", "frame": 0, "bones": {"arm": {"rotate": 0}}},
			{"op": "pose", "anim": "lift", "frame": 3, "bones": {"arm": {"rotate": 75}}}]`)
		r := run(t, p, Options{Checks: []string{"gaps"}})
		f := find(r, "gaps", "arm")
		if c.gap {
			if f == nil || f.Level != "warning" || !strings.Contains(f.Message, "the joint of arm with chest opens") || r.Warnings != 1 {
				t.Errorf("%s: %+v", c.name, r.Findings)
			}
			continue
		}
		if r.Warnings != 0 || len(r.Findings) != 1 || !strings.Contains(r.Findings[0].Message, "only notches the outline; the widest is torso / arm") ||
			r.Findings[0].Span < 20 {
			t.Errorf("%s: %+v", c.name, r.Findings)
		}
	}
}

// Several parts over one joint are one finding.
func TestOneFindingAJoint(t *testing.T) {
	p, _ := build(t, map[string]shape{
		"torso": rect(150, 95, 250, 300), "vest": rect(160, 95, 250, 260),
		"arm": rect(250, 100, 290, 230), "sleeve": rect(250, 98, 292, 180),
	}, `[
		{"op": "add_bone", "name": "chest", "from": [200, 300], "to": [200, 100]},
		{"op": "add_bone", "name": "arm", "parent": "chest", "from": [250, 120], "to": [265, 215]},
		{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "chest"},
		{"op": "add_part", "name": "vest", "image": "vest.png", "bone": "chest"},
		{"op": "add_part", "name": "arm", "image": "arm.png", "bone": "arm"},
		{"op": "add_part", "name": "sleeve", "image": "sleeve.png", "bone": "arm"},
		{"op": "anim", "name": "lift"},
		{"op": "clip", "anim": "lift", "frames": 2, "fps": 2},
		{"op": "pose", "anim": "lift", "frame": 0, "bones": {"arm": {"rotate": 0}}},
		{"op": "pose", "anim": "lift", "frame": 1, "bones": {"arm": {"rotate": 75}}}]`)
	r := run(t, p, Options{Checks: []string{"gaps"}})
	f := find(r, "gaps", "arm")
	if f == nil || r.Warnings != 1 || !strings.Contains(f.Message, "(torso / arm, torso / sleeve, vest / arm, vest / sleeve)") {
		t.Fatalf("findings %+v", r.Findings)
	}
}

func TestPropTakenOffItsJoint(t *testing.T) {
	p, art := build(t, map[string]shape{
		"torso":  capsule(v(200, 240), v(200, 140), 40),
		"sheath": rect(235, 195, 320, 205),
	}, `[
		{"op": "add_bone", "name": "torso", "from": [200, 250], "to": [200, 130]},
		{"op": "add_bone", "name": "sheath", "parent": "torso", "from": [235, 200], "to": [320, 200]},
		{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"},
		{"op": "add_part", "name": "sheath", "image": "sheath.png", "bone": "sheath"},
		{"op": "anim", "name": "draw"},
		{"op": "clip", "anim": "draw", "frames": 2, "fps": 2},
		{"op": "pose", "anim": "draw", "frame": 0, "bones": {"sheath": {"translate": [0, 0]}}},
		{"op": "pose", "anim": "draw", "frame": 1, "bones": {"sheath": {"translate": [0, -20]}}}]`)
	// However far off the belt it is, the sheath is what is told, and never more quietly for
	// being farther.
	slid := func(by int) *project.Project {
		return try(t, p, art, fmt.Sprintf(`[{"op": "pose", "anim": "draw", "frame": 1, "bones": {"sheath": {"translate": [0, %d]}}}]`, -by))
	}
	last := 0.0
	for _, by := range []int{20, 40, 100} {
		r := run(t, slid(by), Options{Checks: []string{"gaps"}})
		f := find(r, "gaps", "sheath")
		if f == nil || f.Level != "warning" || f.Frames != "1" || !strings.Contains(f.Message, fmt.Sprintf("up to %d px off its joint", by)) ||
			!strings.Contains(f.Message, "(torso / sheath)") || f.At == nil || f.Span <= last {
			t.Fatalf("slid %d px off the belt: %+v", by, r.Findings)
		}
		if r.Warnings != 1 {
			t.Fatalf("one sheath off its belt makes %d warnings: %+v", r.Warnings, r.Findings)
		}
		last = f.Span
	}
	// Drawn on purpose: allowed once.
	q := try(t, slid(100), art, `[{"op": "allow", "check": "gaps", "where": "sheath", "why": "drawn"}]`)
	if r := run(t, q, Options{Checks: []string{"gaps"}}); r.Warnings != 0 || r.Allowed != 1 {
		t.Fatalf("%d warnings, %d allowed: %+v", r.Warnings, r.Allowed, r.Findings)
	}
	// A turn at the joint is the seam's own affair.
	q = try(t, p, art, `[{"op": "pose", "anim": "draw", "frame": 1, "bones": {"sheath": {"translate": [0, 0], "rotate": 90}}}]`)
	if r := run(t, q, Options{Checks: []string{"gaps"}}); find(r, "gaps", "sheath") != nil {
		t.Fatalf("a turned sheath counts as taken off: %+v", r.Findings)
	}
}

// A part that leaves its joint step by step is one finding over all those frames, with the
// farthest place in it. (On the first of them it only notches the outline.)
func TestPartDriftsOffItsJoint(t *testing.T) {
	p, _ := build(t, map[string]shape{
		"torso": capsule(v(200, 240), v(200, 140), 40),
		"head":  capsule(v(200, 105), v(200, 70), 30),
	}, `[
		{"op": "add_bone", "name": "torso", "from": [200, 250], "to": [200, 120]},
		{"op": "add_bone", "name": "head", "parent": "torso", "from": [200, 120], "to": [200, 60]},
		{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"},
		{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},
		{"op": "anim", "name": "drift"},
		{"op": "clip", "anim": "drift", "frames": 9, "fps": 8},
		{"op": "pose", "anim": "drift", "frame": 0, "curve": "linear", "bones": {"head": {"translate": [0, 0]}}},
		{"op": "pose", "anim": "drift", "frame": 8, "bones": {"head": {"translate": [80, 0]}}}]`)
	r := run(t, p, Options{Checks: []string{"gaps"}})
	f := find(r, "gaps", "head")
	if f == nil || r.Warnings != 1 || f.Frames != "2-8" || f.Worst == nil || *f.Worst != 8 || !strings.Contains(f.Message, "up to 80 px off its joint") {
		t.Fatalf("the head drifts 80 px over 8 frames: %+v", r.Findings)
	}
}

// Wherever its joint sits, a part that leaves the other one is told: the joint may lie deep in
// that one, farther from the part than this is thick.
func TestJointSeatedDeep(t *testing.T) {
	for _, joint := range []int{120, 160, 200} { // the head ends at 135
		p, art := build(t, map[string]shape{
			"torso": capsule(v(200, 240), v(200, 140), 40),
			"head":  capsule(v(200, 105), v(200, 70), 30),
		}, fmt.Sprintf(`[
			{"op": "add_bone", "name": "torso", "from": [200, 250], "to": [200, 120]},
			{"op": "add_bone", "name": "head", "parent": "torso", "from": [200, %d], "to": [200, 60]},
			{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"},
			{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},
			{"op": "anim", "name": "a"},
			{"op": "clip", "anim": "a", "frames": 2, "fps": 2},
			{"op": "pose", "anim": "a", "frame": 0, "bones": {"head": {"translate": [0, 0], "rotate": 0}}}]`, joint))
		if r := run(t, p, Options{Checks: []string{"gaps"}}); len(r.Findings) != 0 {
			t.Fatalf("joint at %d: as drawn it has %+v", joint, r.Findings)
		}
		q := try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 1, "bones": {"head": {"move": [0, -60]}}}]`)
		r := run(t, q, Options{Checks: []string{"gaps"}})
		if f := find(r, "gaps", "head"); f == nil || r.Warnings != 1 || !strings.Contains(f.Message, "up to 60 px off its joint with torso and the background shows through") {
			t.Errorf("joint at %d, lifted 60 px: %+v", joint, r.Findings)
		}
		if joint < 200 {
			continue
		}
		q = try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 1, "bones": {"head": {"rotate": 80}}}]`) // it swings round the torso
		r = run(t, q, Options{Checks: []string{"gaps"}})
		if f := find(r, "gaps", "head"); f == nil || r.Warnings != 1 || !strings.Contains(f.Message, "the joint of head with torso opens") {
			t.Errorf("joint at %d, turned: %+v", joint, r.Findings)
		}
	}
}

// A part may have its joint far from where it touches the other one, too. Taken off it leaves a
// gap there; what a turn opens so far from the joint is the outline of another pose.
func TestTouchesAwayFromItsJoint(t *testing.T) {
	p, art := build(t, map[string]shape{
		"head":    capsule(v(200, 170), v(200, 150), 40),
		"antenna": rect(197, 40, 203, 120),
	}, `[
		{"op": "add_bone", "name": "head", "from": [200, 250], "to": [200, 120]},
		{"op": "add_bone", "name": "antenna", "parent": "head", "from": [200, 70], "to": [200, 40]},
		{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},
		{"op": "add_part", "name": "antenna", "image": "antenna.png", "bone": "antenna"},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 2, "fps": 2},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"antenna": {"translate": [0, 0], "rotate": 0}}}]`)
	for pose, want := range map[string]int{`{"move": [0, -40]}`: 1, `{"move": [60, -5]}`: 1, `{"move": [0, -1]}`: 0, `{"rotate": 70}`: 0} {
		q := try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 1, "bones": {"antenna": `+pose+`}}]`)
		r := run(t, q, Options{Checks: []string{"gaps"}})
		if f := find(r, "gaps", "antenna"); len(r.Findings) != want || r.Warnings != want || want == 1 && (f == nil || !strings.Contains(f.Message, "off its joint with head")) {
			t.Errorf("%s: want %d warnings and nothing else: %+v", pose, want, r.Findings)
		}
	}
	// On the head itself no background shows.
	q := try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 1, "bones": {"antenna": {"move": [20, 50]}}}]`)
	if r := run(t, q, Options{Checks: []string{"gaps"}}); len(r.Findings) != 1 || r.Warnings != 0 || !strings.Contains(r.Findings[0].Message, "antenna is moved up to 54 px off its joint with head, though no gap opens there") {
		t.Errorf("on the head: %+v", r.Findings)
	}
}

// Where a part hangs on two bones, the one that stays on its joint says nothing for the other.
func TestHalfTakenOff(t *testing.T) {
	p, _ := build(t, map[string]shape{
		"body": rect(90, 100, 310, 290), "flap": rect(110, 60, 290, 110),
	}, `[
		{"op": "add_bone", "name": "left", "from": [115, 104], "to": [150, 104]},
		{"op": "add_bone", "name": "right", "from": [200, 20], "to": [285, 20]},
		{"op": "add_part", "name": "body", "image": "body.png", "bone": "root"},
		{"op": "add_part", "name": "flap", "image": "flap.png", "bone": "right", "weights": ["right"], "spacing": 10},
		{"op": "weights", "slot": "flap", "bone": "left", "area": [[100, 50], [165, 50], [165, 120], [100, 120]]},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 1, "fps": 3},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"left": {"move": [0, 80]}}}]`)
	if r := run(t, p, Options{Checks: []string{"gaps"}}); len(r.Findings) != 1 || r.Findings[0].Where != "left" || !strings.Contains(r.Findings[0].Message, "left is moved up to 80 px off its joint with root, though no gap opens there") {
		t.Errorf("want the left bone alone: %+v", r.Findings)
	}
}

// A hand taken off its arm in front of the body bares no background, and yet it is off: that is
// told as worth knowing, once, and not beside a warning about the same bone.
func TestTakenOffOverOtherParts(t *testing.T) {
	p, art := build(t, map[string]shape{
		"leg": rect(150, 40, 250, 290), "forearm": rect(190, 80, 210, 160), "hand": rect(188, 155, 212, 185),
		"patch": rect(185, 100, 215, 250), "plate": rect(180, 150, 220, 250), "ring": rect(188, 145, 212, 185),
	}, `[
		{"op": "add_bone", "name": "leg", "from": [200, 40], "to": [200, 290]},
		{"op": "add_bone", "name": "forearm", "parent": "leg", "from": [200, 80], "to": [200, 160]},
		{"op": "add_bone", "name": "hand", "parent": "forearm", "from": [200, 160], "to": [200, 185]},
		{"op": "add_part", "name": "leg", "image": "leg.png", "bone": "leg"},
		{"op": "add_part", "name": "patch", "image": "patch.png", "bone": "forearm"},
		{"op": "add_part", "name": "forearm", "image": "forearm.png", "bone": "forearm"},
		{"op": "add_part", "name": "hand", "image": "hand.png", "bone": "hand"},
		{"op": "add_part", "name": "plate", "image": "plate.png", "bone": "leg"},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 3, "fps": 3},
		{"op": "pose", "anim": "a", "frame": 0, "curve": "stepped", "bones": {"hand": {"translate": [0, 0]}}},
		{"op": "pose", "anim": "a", "frame": 1, "curve": "stepped", "bones": {"hand": {"move": [0, 40]}}}]`)
	crack := `{"op": "pose", "anim": "a", "frame": 1, "curve": "stepped", "bones": {"hand": {"move": [0, 11]}}}`
	far := try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 2, "bones": {"hand": {"move": [100, 0]}}}]`) // beside the leg
	for _, c := range []struct {
		p            *project.Project
		hidden       []string
		level, frame string
		text         string
	}{
		{p, []string{"patch", "plate"}, "info", "1-2", "hand is moved up to 40 px off its joint with forearm, though no gap opens there (forearm / hand)"},
		{p, []string{"patch", "plate", "leg"}, "warning", "1-2", "the background shows through"},
		{far, []string{"patch", "plate"}, "warning", "2", "up to 100 px off its joint with forearm and the background shows through"},
		{p, []string{"plate"}, "info", "1-2", "hand is moved up to 40 px off its joint with forearm"},                                                                        // it lies elsewhere on its own arm
		{try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 1, "curve": "stepped", "bones": {"hand": {"move": [0, 9]}}}]`), []string{"plate"}, "", "", ""},                // it has hardly left its place
		{p, []string{"patch"}, "info", "1-2", "hand is moved up to 40 px off its joint with forearm"},                                                                        // a plate in front hides the joint
		{try(t, p, art, `[`+crack+`]`), []string{"patch", "plate"}, "info", "1-2", "hand is moved up to 11 px off its joint with forearm"},                                   // the leg shows in the crack
		{try(t, p, art, `[`+crack+`]`), []string{"patch"}, "", "", ""},                                                                                                       // the plate in front covers it
		{try(t, p, art, `[{"op": "add_part", "name": "ring", "image": "ring.png", "bone": "hand", "before": "forearm"},`+crack+`]`), []string{"patch", "plate"}, "", "", ""}, // the hand's own ring shows in it
	} {
		r := run(t, c.p, Options{Checks: []string{"gaps"}, Hidden: c.hidden})
		if c.level == "" {
			if len(r.Findings) != 0 {
				t.Errorf("without %v: %+v", c.hidden, r.Findings)
			}
			continue
		}
		if len(r.Findings) != 1 || r.Findings[0].Where != "hand" || r.Findings[0].Level != c.level || r.Findings[0].Frames != c.frame || !strings.Contains(r.Findings[0].Message, c.text) {
			t.Errorf("without %v: want %s on %s, %q: %+v", c.hidden, c.level, c.frame, c.text, r.Findings)
		}
	}
}

// A part that sinks behind its parent, draws cloth out long or makes a thread of a picture opens no
// gap, but is told. Where the background gets to its joint, that is told instead.
func TestOffItsJoint(t *testing.T) {
	p, art := build(t, map[string]shape{
		"head": rect(160, 40, 240, 130), "body": rect(150, 120, 250, 290), "sleeve": rect(80, 150, 180, 180), "leg": rect(300, 100, 330, 290),
	}, `[
		{"op": "add_bone", "name": "thigh", "from": [315, 100], "to": [315, 190]},
		{"op": "add_bone", "name": "shin", "parent": "thigh", "from": [315, 190], "to": [315, 290]},
		{"op": "add_part", "name": "leg", "image": "leg.png", "bone": "thigh", "weights": ["thigh", "shin"], "spacing": 10},
		{"op": "add_bone", "name": "body", "from": [200, 290], "to": [200, 120]},
		{"op": "add_bone", "name": "head", "parent": "body", "from": [200, 125], "to": [200, 40]},
		{"op": "add_bone", "name": "arm", "parent": "body", "from": [165, 165], "to": [80, 165]},
		{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},
		{"op": "add_part", "name": "body", "image": "body.png", "bone": "body"},
		{"op": "add_part", "name": "sleeve", "image": "sleeve.png", "bone": "arm", "weights": ["body", "arm"], "spacing": 10},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 1, "fps": 3}]`)
	for pose, want := range map[string]string{
		`"head": {"move": [0, 30]}`:   "", // less than the head is thick
		`"head": {"move": [0, 60]}`:   "info head is moved up to 60 px off its joint with body, though no gap opens there (head / body)",
		`"head": {"move": [0, 130]}`:  "info head is moved up to 130 px off its joint with body",
		`"head": {"move": [40, 0]}`:   "warning head is moved up to 40 px off its joint with body and the background shows through",
		`"arm": {"move": [-8, 0]}`:    "",
		`"arm": {"move": [-100, 0]}`:  "info arm is moved up to 100 px off its joint with body, which at most notches the outline there (body / sleeve, sleeve)",
		`"shin": {"move": [0, 60]}`:   "info shin is moved up to 60 px off its joint with thigh, though no gap opens there (leg)",
		`"shin": {"move": [-60, 20]}`: "info shin is moved up to 63 px off its joint with thigh, though no gap opens there (leg)",
		`"shin": {"move": [10, 0]}`:   "", // less than the leg is thick
		`"head": {"rotate": 25}`:      "",
		`"arm": {"rotate": 40}`:       "",
		`"shin": {"rotate": 60}`:      "",
		`"body": {"move": [300, 40]}`: "", // all of it goes
	} {
		q := try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 0, "bones": {`+pose+`}}]`)
		var told []string
		for _, f := range run(t, q, Options{Checks: []string{"gaps"}}).Findings {
			if f.Where != "" {
				told = append(told, f.Level+" "+f.Message)
			}
		}
		if want == "" && len(told) > 0 || want != "" && (len(told) != 1 || !strings.HasPrefix(told[0], want)) {
			t.Errorf("%s: told %q, want %q", pose, told, want)
		}
	}
}

// A lid taken off a window leaves a hole there: that its bone is off is told beside it, but not that
// no gap opens.
func TestOffItsJointBesideAHole(t *testing.T) {
	for _, window := range []bool{true, false} {
		plate := func(x, y float64) float64 {
			if window && rect(210, 160, 230, 180)(x, y) > 0 {
				return 0
			}
			return rect(200, 100, 300, 290)(x, y)
		}
		p, _ := build(t, map[string]shape{"body": rect(100, 100, 200, 290), "plate": plate, "lid": rect(150, 110, 290, 280)}, `[
			{"op": "add_bone", "name": "body", "from": [150, 290], "to": [150, 100]},
			{"op": "add_bone", "name": "lid", "parent": "body", "from": [175, 195], "to": [290, 195]},
			{"op": "add_part", "name": "body", "image": "body.png", "bone": "body"},
			{"op": "add_part", "name": "plate", "image": "plate.png", "bone": "body"},
			{"op": "add_part", "name": "lid", "image": "lid.png", "bone": "lid"},
			{"op": "anim", "name": "a"},
			{"op": "clip", "anim": "a", "frames": 1, "fps": 3},
			{"op": "pose", "anim": "a", "frame": 0, "bones": {"lid": {"move": [-88, 0]}}}]`)
		r := run(t, p, Options{Checks: []string{"gaps"}})
		info := find(r, "gaps", "lid")
		want := "lid is moved up to 88 px off its joint with body, though no gap opens there ("
		if window {
			want = "lid is moved up to 88 px off its joint with body ("
			if f := find(r, "gaps", "plate / lid"); f == nil || f.Level != "warning" || !strings.Contains(f.Message, "a hole of up to") {
				t.Errorf("the hole: %+v", r.Findings)
			}
		}
		if info == nil || info.Level != "info" || !strings.HasPrefix(info.Message, want) {
			t.Errorf("window %v: want %q: %+v", window, want, r.Findings)
		}
	}
}

// A bone without a picture between two others, like a collar bone, changes nothing: the parts of
// the two meet all the same.
func TestJointThroughABareBone(t *testing.T) {
	poses := []string{`"arm": {"move": [-70, 0]}`, `"arm": {"move": [0, 60]}`, `"arm": {"move": [8, 0]}`, `"arm": {"rotate": 70}`, `"arm": {"rotate": -160}`, `"body": {"rotate": 30}`}
	// The slot of the arm is on the bone above it: its weights say what moves the picture.
	told := func(collar, parent string, poses ...string) (out []string, lo, hi float64) {
		p, art := build(t, map[string]shape{"body": rect(150, 100, 250, 290), "arm": rect(90, 120, 156, 145), "cuff": rect(92, 122, 100, 143)}, `[
			{"op": "add_bone", "name": "body", "from": [200, 290], "to": [200, 100]},`+collar+`
			{"op": "add_bone", "name": "arm", "parent": "`+parent+`", "from": [153, 132], "to": [110, 132]},
			{"op": "add_bone", "name": "hand", "parent": "arm", "from": [110, 132], "to": [90, 132]},
			{"op": "add_part", "name": "body", "image": "body.png", "bone": "body"},
			{"op": "add_part", "name": "cuff", "image": "cuff.png", "bone": "arm"},
			{"op": "add_part", "name": "arm", "image": "arm.png", "bone": "`+parent+`", "weights": ["arm", "hand"], "spacing": 8},
			{"op": "anim", "name": "a"},
			{"op": "clip", "anim": "a", "frames": 1, "fps": 3}]`)
		for _, pose := range poses {
			q := try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 0, "bones": {`+pose+`}}]`)
			for _, f := range run(t, q, Options{Checks: []string{"gaps"}}).Findings {
				out = append(out, pose+": "+f.Level+" "+f.Where+": "+f.Message)
			}
		}
		lo, hi, _, _, err := JointRange(p, "arm", 5, 180, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		return out, lo, hi
	}
	const collar = `{"op": "add_bone", "name": "collar", "parent": "body", "from": [195, 132], "to": [153, 132]},`
	want, lo, hi := told("", "body", poses...)
	got, l, h := told(collar, "collar", poses...)
	for i := range got {
		got[i] = strings.ReplaceAll(got[i], " (through collar)", "")
	}
	if !slices.Equal(got, want) || len(want) < 2 || !strings.Contains(want[0], "warning arm: arm is moved up to 70 px off its joint with body and the background") {
		t.Errorf("with a collar bone\n%s\nwithout\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if l != lo || h != hi || hi-lo > 350 {
		t.Errorf("the arm turns from %g to %g, without the collar bone from %g to %g", l, h, lo, hi)
	}
	// The collar bone may turn as the arm may. Moved, it takes the arm off the body.
	if got, _, _ = told(collar, "collar", `"collar": {"rotate": 20}`); strings.Contains(strings.Join(got, "\n"), "off its joint") {
		t.Errorf("the collar bone turned: %q", got)
	}
	got, _, _ = told(collar, "collar", `"collar": {"move": [-70, 0]}`)
	if len(got) != 1 || !strings.Contains(got[0], "warning arm: arm is moved up to 70 px off its joint with body (through collar) and the background shows through") {
		t.Errorf("the collar bone moved: %q", got)
	}
}

// So does a bone whose picture is off in a pose, like a neck under a head drawn with its own. And
// what one pose shows must not answer for the next.
func TestJointThroughABoneThatDrawsNothing(t *testing.T) {
	p, art := build(t, map[string]shape{"body": rect(150, 140, 250, 290), "neck": rect(190, 70, 210, 150), "head": rect(170, 30, 230, 144)}, `[
		{"op": "add_bone", "name": "body", "from": [200, 290], "to": [200, 180]},
		{"op": "add_bone", "name": "neck", "parent": "body", "from": [200, 142], "to": [200, 120]},
		{"op": "add_bone", "name": "head", "parent": "neck", "from": [200, 138], "to": [200, 30]},
		{"op": "add_part", "name": "body", "image": "body.png", "bone": "body"},
		{"op": "add_part", "name": "neck", "image": "neck.png", "bone": "neck"},
		{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 4, "fps": 4}]`)
	const on, off = `"slots": {"neck": {"show": "neck"}}`, `"slots": {"neck": {"show": ""}}`
	told := func(poses ...string) (out []string) {
		var ops []string
		for i, pose := range poses {
			ops = append(ops, fmt.Sprintf(`{"op": "pose", "anim": "a", "frame": %d, "curve": "stepped", %s}`, i, pose))
		}
		q := try(t, p, art, "["+strings.Join(ops, ",")+"]")
		for _, f := range run(t, q, Options{Checks: []string{"gaps"}}).Findings {
			out = append(out, f.Frames+" "+f.Level+" "+f.Where+" "+f.Message)
		}
		return out
	}
	const down, aside = `"bones": {"head": {"move": [0, 60]}}`, `"bones": {"head": {"move": [160, 0]}}`
	want := "1 info head head is moved up to 60 px off its joint with body (through neck), though no gap opens there (body / head)"
	if got := told(on, off+", "+down, off+`, "bones": {"head": {"move": [0, 0]}}`, on); !slices.Equal(got, []string{want}) {
		t.Errorf("sunk, its neck off: %q, want %q", got, want)
	}
	want = "1 warning head head is moved up to 160 px off its joint with body (through neck) and the background shows through"
	if got := told(on, off+", "+aside, off+`, "bones": {"head": {"move": [0, 0]}}`, on); len(got) != 1 || !strings.HasPrefix(got[0], want) {
		t.Errorf("aside, its neck off: %q, want %q", got, want)
	}
	want = "1 info head head is moved up to 60 px off its joint with neck, though no gap opens there (neck / head)"
	if got := told(off, on+", "+down, on+`, "bones": {"head": {"move": [0, 0]}}`, off); !slices.Equal(got, []string{want}) {
		t.Errorf("sunk, its neck on: %q, want %q", got, want)
	}
}

// A part is held by what it was drawn to meet. A necklace is a picture of the neck bone, but the
// head is drawn on the neck of the torso.
func TestJointPastAPictureItDoesNotMeet(t *testing.T) {
	torso := func(x, y float64) float64 {
		return max(rect(150, 180, 250, 290)(x, y), rect(185, 130, 215, 190)(x, y))
	}
	for name, c := range map[string]struct {
		lace  shape
		holds string
	}{
		"off the head": {rect(180, 168, 220, 176), "torso (through neck)"},
		"a pixel away": {rect(180, 147, 220, 176), "torso (through neck)"},
		"at the head":  {rect(180, 144, 220, 176), "neck"},
	} {
		p, art := build(t, map[string]shape{"torso": torso, "head": rect(170, 50, 230, 144), "lace": c.lace}, `[
			{"op": "add_bone", "name": "torso", "from": [200, 290], "to": [200, 200]},
			{"op": "add_bone", "name": "neck", "parent": "torso", "from": [200, 180], "to": [200, 142]},
			{"op": "add_bone", "name": "head", "parent": "neck", "from": [200, 138], "to": [200, 50]},
			{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"},
			{"op": "add_part", "name": "lace", "image": "lace.png", "bone": "neck"},
			{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},
			{"op": "anim", "name": "a"},
			{"op": "clip", "anim": "a", "frames": 1, "fps": 3}]`)
		for move, want := range map[string]string{
			"[160, 0]": "warning head: head is moved up to 160 px off its joint with " + c.holds + " and the background",
			"[0, 60]":  "info head: head is moved up to 60 px off its joint with " + c.holds + ", though no gap opens there",
		} {
			q := try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 0, "bones": {"head": {"move": `+move+`}}}]`)
			fs := run(t, q, Options{Checks: []string{"gaps"}}).Findings
			if len(fs) != 1 || !strings.HasPrefix(fs[0].Level+" "+fs[0].Where+": "+fs[0].Message, want) {
				t.Errorf("a necklace %s, the head moved by %s: %+v, want %q", name, move, fs, want)
			}
		}
	}
}

// The forearm is cut short at the right, the rest of it goes deep into the hand. A hand moved down
// leaves the joint covered, and a notch in the outline at the right: no word then that no gap
// opens there. The seam that shows it may be another one of the joint: the narrow ring of the other
// hand is off its place by more than it is thick, the palm under it is not. A notch at one hand
// says nothing of the other.
func TestNotchAtAJoint(t *testing.T) {
	both := func(a, b shape) shape { return func(x, y float64) float64 { return max(a(x, y), b(x, y)) } }
	p, art := build(t, map[string]shape{
		"forearm": both(rect(80, 60, 120, 150), rect(80, 150, 112, 190)), "palm": rect(80, 140, 120, 240),
		"forearm2": both(rect(270, 60, 330, 150), rect(270, 150, 322, 190)), "palm2": rect(270, 140, 330, 240), "ring": rect(295, 150, 305, 200),
	}, `[
		{"op": "add_bone", "name": "forearm", "from": [100, 60], "to": [100, 165]},
		{"op": "add_bone", "name": "hand", "parent": "forearm", "from": [100, 165], "to": [100, 235]},
		{"op": "add_bone", "name": "forearm2", "from": [300, 60], "to": [300, 165]},
		{"op": "add_bone", "name": "hand2", "parent": "forearm2", "from": [300, 165], "to": [300, 235]},
		{"op": "add_part", "name": "forearm", "image": "forearm.png", "bone": "forearm"},
		{"op": "add_part", "name": "palm", "image": "palm.png", "bone": "hand"},
		{"op": "add_part", "name": "forearm2", "image": "forearm2.png", "bone": "forearm2"},
		{"op": "add_part", "name": "palm2", "image": "palm2.png", "bone": "hand2"},
		{"op": "add_part", "name": "ring", "image": "ring.png", "bone": "hand2"},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 1, "fps": 3}]`)
	const notch, none = ", which at most notches the outline there", ", though no gap opens there"
	for _, c := range []struct {
		move, move2, says, says2 string
	}{
		{"[0, 24]", "[0, 24]", notch, notch}, {"[0, -24]", "[0, 24]", none, notch}, {"[0, 24]", "[0, -24]", notch, none}, {"[0, -24]", "[0, -24]", none, none},
	} {
		q := try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 0, "bones": {"hand": {"move": `+c.move+`}, "hand2": {"move": `+c.move2+`}}}]`)
		want := []string{"info hand is moved up to 24 px off its joint with forearm" + c.says + " (forearm / palm)",
			"info hand2 is moved up to 24 px off its joint with forearm2" + c.says2 + " (forearm2 / ring)"}
		var told []string
		for _, f := range run(t, q, Options{Checks: []string{"gaps"}}).Findings {
			if f.Where != "" {
				told = append(told, f.Level+" "+f.Message)
			}
		}
		if slices.Sort(told); !slices.Equal(told, want) {
			t.Errorf("hands moved by %s and %s: told %q, want %q", c.move, c.move2, told, want)
		}
	}
}

// The root shows a shadow, the ground or a whole box. What only stands there may leave: feet that
// take a step, with a shin ending at them or without one, a coat down to the ground, a ball. A lid
// hangs on its box, toes on a body down to the ground, a leg on the body where the root is the hip,
// however short it is.
func TestWhatStandsOnTheRoot(t *testing.T) {
	shade, grass, box := rect(110, 280, 290, 296), rect(110, 200, 290, 296), rect(150, 200, 250, 290)
	leg := `{"op": "add_bone", "name": "thigh", "from": [200, 100], "to": [200, 150]},
		{"op": "add_bone", "name": "shin", "parent": "thigh", "from": [200, 150], "to": [200, 250]},
		{"op": "add_part", "name": "thigh", "image": "thigh.png", "bone": "thigh"},
		{"op": "add_part", "name": "shin", "image": "shin.png", "bone": "shin"},`
	foot := `{"op": "add_bone", "name": "foot", "from": [200, 250], "to": [230, 285]},
		{"op": "add_part", "name": "foot", "image": "foot.png", "bone": "foot"},`
	coat := `{"op": "add_bone", "name": "body", "from": [200, 180], "to": [200, 60]},
		{"op": "add_part", "name": "coat", "image": "coat.png", "bone": "body"},`
	lid := `{"op": "add_bone", "name": "lid", "from": [150, 202], "to": [250, 202]},
		{"op": "add_part", "name": "lid", "image": "lid.png", "bone": "lid"},`
	high := `{"op": "add_bone", "name": "body", "from": [200, 100], "to": [200, 20]},
		{"op": "add_part", "name": "coat", "image": "high.png", "bone": "body"},`
	bare := `{"op": "add_bone", "name": "shin", "from": [200, 150], "to": [200, 250]},`
	door := `{"op": "add_bone", "name": "door", "from": [250, 280], "to": [250, 200]},
		{"op": "add_part", "name": "door", "image": "door.png", "bone": "door"},`
	on := func(part string) string {
		return `{"op": "add_part", "name": "` + part + `", "image": "` + part + `.png", "bone": "root"},`
	}
	hip := on("body") + `{"op": "add_bone", "name": "leg", "from": [200, 105], "to": [200, 285]},
		{"op": "add_part", "name": "leg", "image": "leg.png", "bone": "leg"},
		{"op": "add_bone", "name": "flap", "from": [240, 100], "to": [240, 125]},
		{"op": "add_part", "name": "flap", "image": "flap.png", "bone": "flap"},`
	short := strings.Replace(coat, "coat.png", "short.png", 1)
	blade := `{"op": "add_bone", "name": "blade", "from": [323, 160], "to": [323, 206]},
		{"op": "add_part", "name": "blade", "image": "blade.png", "bone": "blade"},`
	rope := strings.ReplaceAll(blade, "blade", "rope")
	toe := `{"op": "add_bone", "name": "toes", "from": [200, 283], "to": [225, 292]},
		{"op": "add_part", "name": "toes", "image": "toes.png", "bone": "toes"},`
	toes := toe + `{"op": "add_bone", "name": "head", "from": [200, 105], "to": [200, 25]},
		{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},`
	stub := `{"op": "add_bone", "name": "stub", "from": [200, 250], "to": [200, 285]},
		{"op": "add_part", "name": "stub", "image": "stub.png", "bone": "stub"},
		{"op": "add_bone", "name": "hat", "from": [200, 200], "to": [200, 10]},
		{"op": "add_part", "name": "hat", "image": "hat.png", "bone": "hat"},`
	mast := `{"op": "add_bone", "name": "mast", "from": [200, 262], "to": [200, 24]},
		{"op": "add_part", "name": "mast", "image": "mast.png", "bone": "mast"},`
	slime := strings.Replace(short, "[200, 180]", "[200, 202]", 1)
	flag := `{"op": "add_bone", "name": "cover", "from": [110, 246], "to": [290, 246]},
		{"op": "add_part", "name": "cover", "image": "cover.png", "bone": "cover"},
		{"op": "add_bone", "name": "flag", "parent": "cover", "from": [200, 240], "to": [200, 10]},
		{"op": "add_part", "name": "flag", "image": "flag.png", "bone": "flag"},`
	cart := `{"op": "add_bone", "name": "wheel", "from": [135, 274], "to": [135, 289]},
		{"op": "add_part", "name": "wheel", "image": "wheel.png", "bone": "wheel"},
		{"op": "add_bone", "name": "rider", "from": [200, 234], "to": [200, 20]},
		{"op": "add_part", "name": "rider", "image": "rider.png", "bone": "rider"},`
	snake := `{"op": "add_bone", "name": "back", "from": [210, 284], "to": [290, 284]},
		{"op": "add_part", "name": "snake", "image": "snake.png", "bone": "root", "weights": ["root", "back"], "spacing": 12},
		{"op": "add_bone", "name": "neck", "from": [120, 280], "to": [120, 60]},
		{"op": "add_part", "name": "neck", "image": "neck.png", "bone": "neck"},`
	above := func(y string) string {
		return `{"op": "add_bone", "name": "neck", "from": [200, ` + y + `], "to": [200, 20]},
			{"op": "add_part", "name": "neck", "image": "neck` + y + `.png", "bone": "neck"},`
	}
	part := func(name, from, to string) string {
		return `{"op": "add_bone", "name": "` + name + `", "from": ` + from + `, "to": ` + to + `},
			{"op": "add_part", "name": "` + name + `", "image": "` + name + `.png", "bone": "` + name + `"},`
	}
	wide, raft, body := rect(100, 240, 300, 299), rect(100, 256, 300, 296), part("body", "[200, 180]", "[200, 60]")
	body = strings.Replace(body, "body.png", "short.png", 1)
	blob, trunk, pelvis := rect(150, 100, 250, 290), rect(160, 190, 240, 255), rect(150, 235, 250, 265)
	cloak := `{"op": "add_bone", "name": "cloak", "parent": "body", "from": [220, 70], "to": [220, 280]},
		{"op": "add_part", "name": "cloak", "image": "cloak.png", "bone": "cloak"},`
	const up, aside = "[0, -60]", "[90, 0]"
	for name, c := range map[string]struct {
		y, length   float64 // of the root
		root        shape
		parts       string
		moved, move string
		told        string
	}{
		"a leg, the root is the hip":       {100, 0, shade, hip, "leg", aside, "warning leg is moved up to 90 px off its joint with root"},
		"a flap, the root is the hip":      {100, 0, shade, hip, "flap", aside, "warning flap is moved up to 90 px off its joint with root"},
		"a foot, the root is the hip":      {100, 0, shade, hip + foot, "foot", "[-60, -60]", ""},
		"a foot in the grass, a bare shin": {280, 0, grass, bare + foot, "foot", up, "info foot is moved up to 60 px off its joint with root"},
		"a door of a box in its shadow":    {280, 0, shade, on("box") + door, "door", aside, "warning door is moved up to 90 px off its joint with root"},
		"a door of a box over a shadow":    {280, 0, box, on("shade") + door, "door", aside, "warning door is moved up to 90 px off its joint with root"},
		"a door where the root ends":       {280, 50, box, door, "door", aside, "warning door is moved up to 90 px off its joint with root"},
		"a step":                           {280, 0, shade, leg + foot, "thigh foot", up, ""},
		"a step in the grass":              {280, 0, grass, leg + foot, "thigh foot", up, ""},
		"a foot off its shin":              {280, 0, shade, leg + foot, "foot", aside, "warning the joint of foot with shin opens"},
		"a foot of nobody's":               {280, 0, shade, foot, "foot", up, ""},
		"a foot and a body of the root's": {280, 0, rect(110, 270, 290, 296), `{"op": "add_bone", "name": "body", "from": [200, 180], "to": [200, 60]},
			{"op": "add_part", "name": "coat", "image": "short.png", "bone": "body", "weights": ["root", "body"], "spacing": 12},` + foot, "foot", up, ""},
		"a foot of nobody's in the grass":             {280, 0, grass, foot, "foot", up, "info foot is moved up to 60 px off its joint with root"},
		"a coat":                                      {280, 0, shade, coat, "body", up, ""},
		"a coat on deep ground":                       {200, 0, rect(110, 198, 290, 299), short, "body", up, ""},
		"a coat and a blade below it":                 {200, 0, rect(140, 196, 260, 210), short + blade, "body", up, ""},
		"a coat in low grass":                         {280, 0, rect(110, 262, 290, 284), coat, "body", up, ""},
		"a coat, the root is below":                   {299, 0, rect(130, 262, 270, 282), coat, "body", up, ""},
		"a coat in the grass, the root is below":      {299, 0, rect(110, 240, 290, 295), coat, "body", up, ""},
		"a robe over a shadow, the root is below":     {299, 0, rect(80, 179, 320, 239), strings.Replace(short, "[200, 180]", "[200, 150]", 1), "body", up, ""},
		"a far foot over a shadow, the root is below": {299, 0, rect(100, 250, 300, 285), body + part("heel", "[160, 238]", "[180, 254]"), "heel", up, ""},
		"a robe in a coiled tail":                     {239, 0, rect(80, 179, 320, 239), strings.Replace(short, "[200, 180]", "[200, 150]", 1), "body", up, "warning body is moved up to 60 px off its joint with root"},
		"a robe over a shadow, the root at its edge":  {222, 0, rect(110, 182, 290, 222), strings.Replace(short, "[200, 180]", "[200, 150]", 1), "body", up, ""},
		"a post that starts at the top of a low box":  {290, 0, rect(110, 240, 290, 290), part("pillar", "[200, 238]", "[200, 30]"), "pillar", up, "warning pillar is moved up to 60 px off its joint with root"},
		"a coat, the root is far below":               {299, 0, rect(140, 196, 260, 210), short, "body", up, ""},
		"a slime and a blade below it":                {200, 0, rect(140, 196, 260, 210), slime + blade, "body", up, ""},
		"a slime on a ledge, a rope below it":         {280, 0, rect(110, 196, 290, 210), `{"op": "ground", "y": 200},` + slime + rope, "body", up, ""},
		"a coat and a long blade":                     {200, 0, rect(165, 192, 235, 208), short + part("sword", "[323, 160]", "[323, 214]"), "body", up, ""},
		"a robe in the grass": {280, 0, rect(110, 240, 290, 284), `{"op": "add_bone", "name": "body", "from": [200, 180], "to": [200, 60]},
			{"op": "add_part", "name": "coat", "image": "coat.png", "bone": "body", "weights": ["root", "body"], "spacing": 12},`, "body", up, "info body is moved up to 60 px off its joint with root, though no gap opens there (coat)"},
		"a turret of a short hull":                    {290, 0, rect(140, 240, 260, 290), part("turret", "[200, 225]", "[200, 195]"), "turret", up, "warning turret is moved up to 60 px off its joint with root"},
		"a fin of a fish":                             {180, 0, rect(100, 125, 300, 180), part("fin", "[200, 110]", "[200, 98]"), "fin", up, "warning fin is moved up to 60 px off its joint with root"},
		"a paw of a lizard":                           {290, 0, rect(110, 242, 290, 290), part("paw", "[140, 276]", "[140, 289]"), "paw", "[-90, 0]", "warning paw is moved up to 90 px off its joint with root"},
		"a chest on flat hips":                        {200, 0, rect(150, 190, 250, 214), short + part("pole", "[241, 205]", "[241, 285]"), "body", up, "warning body is moved up to 60 px off its joint with root"},
		"a mast of a board on wheels, the root in it": {267, 0, rect(100, 258, 300, 276), mast + part("roller", "[135, 282]", "[135, 297]"), "mast", up, "warning mast is moved up to 60 px off its joint with root"},
		"a lid of a low box":                          {290, 0, rect(110, 250, 290, 290), flag, "cover", up, "warning cover is moved up to 60 px off its joint with root"},
		"a wheel of a low cart":                       {290, 0, rect(100, 236, 300, 262), cart, "wheel", "[-90, 0]", "warning wheel is moved up to 90 px off its joint with root"},
		"a wheel of a low cart, the root in it":       {249, 0, rect(100, 236, 300, 262), cart, "wheel", "[-90, 0]", "warning wheel is moved up to 90 px off its joint with root"},
		"a wheel that starts above its cart":          {290, 0, rect(100, 224, 300, 270), part("rim", "[130, 214]", "[130, 285]") + part("cab", "[220, 226]", "[220, 30]"), "rim", "[-160, 0]", "warning rim is moved up to 160 px off its joint with root"},
		"a leg that starts above its bench":           {290, 0, rect(110, 236, 290, 274), part("strut", "[112, 226]", "[112, 288]") + part("cab", "[220, 240]", "[220, 30]"), "strut", "[-90, 0]", "warning strut is moved up to 90 px off its joint with root"},
		"a neck of a snake":                           {284, 0, shade, snake, "neck", up, "warning neck is moved up to 60 px off its joint with root"},
		"a neck above a short body":                   {290, 0, rect(160, 225, 240, 280), above("210"), "neck", aside, "warning neck is moved up to 90 px off its joint with root"},
		"a neck above the hips, deep ground":          {200, 0, rect(0, 198, 400, 299), on("hips") + above("145"), "neck", up, "warning neck is moved up to 60 px off its joint with root"},
		"a mast of a raft, the root in it":            {276, 0, raft, mast, "mast", up, "warning mast is moved up to 60 px off its joint with root"},
		"a mast of a raft beside a man": {276, 0, raft, mast + `{"op": "add_bone", "name": "man", "from": [125, 272], "to": [125, 160]},
			{"op": "add_part", "name": "man", "image": "man.png", "bone": "man"},`, "mast", up, "warning mast is moved up to 60 px off its joint with root"},
		"a mast of a raft over the ground": {276, 0, rect(0, 276, 400, 299), on("raft") + mast, "mast", up, "warning mast is moved up to 60 px off its joint with root"},
		"a turtle over a wide shadow": {250, 0, rect(110, 210, 290, 290), `{"op": "add_bone", "name": "body", "from": [150, 225], "to": [250, 225]},
			{"op": "add_part", "name": "turtle", "image": "turtle.png", "bone": "body"},`, "body", up, ""},
		"a chick over a wide shadow": {250, 0, rect(60, 200, 340, 299), `{"op": "add_bone", "name": "body", "from": [200, 206], "to": [200, 90]},
			{"op": "add_part", "name": "chick", "image": "chick.png", "bone": "body"},
			{"op": "add_bone", "name": "drum", "parent": "body", "from": [188, 214], "to": [188, 232]},
			{"op": "add_part", "name": "drum", "image": "drum.png", "bone": "drum"},
			{"op": "add_bone", "name": "peg", "parent": "drum", "from": [188, 232], "to": [188, 246]},
			{"op": "add_part", "name": "peg", "image": "peg.png", "bone": "peg"},`, "body", up, ""},
		"a foot over a wide shadow":          {250, 0, rect(110, 210, 290, 290), strings.ReplaceAll(strings.ReplaceAll(foot, "[200, 250]", "[200, 225]"), "foot.png", "far.png"), "foot", up, ""},
		"a far foot over a shadow":           {270, 0, wide, body + part("sole", "[160, 238]", "[185, 256]"), "sole", up, ""},
		"a barrel on a raft, the root in it": {270, 0, wide, body + part("barrel", "[200, 242]", "[200, 228]"), "barrel", up, "warning barrel is moved up to 60 px off its joint with root"},
		"a head of a fish beside a fin, the root in it": {270, 0, wide, body + `{"op": "add_bone", "name": "spine", "from": [160, 262], "to": [130, 262]},` +
			strings.ReplaceAll(part("gill", "[220, 252]", "[220, 258]")+part("snout", "[120, 250]", "[64, 250]"), `, "from"`, `, "parent": "spine", "from"`), "snout", "[-90, 0]", "warning snout is moved up to 90 px off its joint with root"},
		"a leg of a raft, the root in it":                {270, 0, rect(100, 256, 300, 284), stub[strings.Index(stub, `{"op": "add_bone", "name": "hat"`):] + part("post", "[130, 270]", "[130, 290]"), "post", "[-90, 0]", "warning post is moved up to 90 px off its joint with root"},
		"a chest above a coiled tail":                    {290, 0, rect(110, 240, 290, 290), part("chest", "[200, 232]", "[200, 110]"), "chest", up, "warning chest is moved up to 60 px off its joint with root"},
		"a chest above a coiled tail, the root is below": {299, 0, rect(110, 248, 290, 290), part("chest", "[200, 232]", "[200, 110]"), "chest", up, "warning chest is moved up to 60 px off its joint with root"},
		"a chest above a coiled tail, a staff beside it": {290, 0, rect(110, 240, 290, 290), part("chest", "[200, 232]", "[200, 110]") + strings.Replace(part("staff", "[330, 120]", "[330, 285]"), `, "from"`, `, "parent": "chest", "from"`, 1), "chest", up, "warning chest is moved up to 60 px off its joint with root"},
		"a shell above a sole":                           {290, 0, rect(90, 262, 310, 290), part("shell", "[200, 215]", "[200, 170]"), "shell", up, "warning shell is moved up to 60 px off its joint with root"},
		"a ball in the grass":                            {290, 0, rect(90, 250, 310, 290), part("globe", "[200, 240]", "[200, 195]"), "globe", up, ""},
		"a sole above a thin shadow":                     {290, 0, rect(110, 284, 290, 296), part("keg", "[200, 284]", "[200, 40]"), "keg", up, ""},
		"a sole well above a thin shadow":                {286, 0, rect(110, 273, 290, 299), part("jar", "[200, 274]", "[200, 40]"), "jar", up, "warning jar is moved up to 60 px off its joint with root"},
		"a gnome above a shadow":                         {280, 0, rect(110, 268, 290, 292), part("gnome", "[200, 240]", "[200, 215]"), "gnome", up, ""},
		"a wheel of a board, the root in it":             {264, 0, rect(100, 250, 300, 280), strings.ReplaceAll(cart, "274]", "280]"), "wheel", "[-90, 0]", "warning wheel is moved up to 90 px off its joint with root"},
		"a caster of a board, the root in it":            {264, 0, rect(100, 250, 300, 280), part("caster", "[130, 273]", "[130, 282]") + part("cab", "[220, 240]", "[220, 30]"), "caster", "[-90, 0]", "warning caster is moved up to 90 px off its joint with root"},
		"a slime seen from above":                        {202, 0, rect(145, 177, 255, 227), slime, "body", up, ""},
		"a cloak on a coat":                              {280, 0, shade, coat + cloak, "cloak", aside, "warning cloak is moved up to 90 px off its joint with body"},
		"a lid":                                          {280, 0, box, lid, "lid", up, "warning lid is moved up to 60 px off its joint with root"},
		"a ball": {280, 0, rect(150, 274, 250, 288), `{"op": "add_bone", "name": "ball", "from": [200, 282], "to": [200, 226]},
			{"op": "add_part", "name": "ball", "image": "ball.png", "bone": "ball"},`, "ball", up, ""},
		"toes of a body":                   {290, 0, blob, toes, "toes", aside, "warning toes is moved up to 90 px off its joint with root"},
		"toes of a body in its shadow":     {290, 0, shade, on("blob") + toes, "toes", aside, "warning toes is moved up to 90 px off its joint with root"},
		"toes drawn in over a shadow":      {290, 0, shade, on("blob") + toe, "toes", "[0, -20]", "info toes is moved up to 20 px off its joint with root, though no gap opens there (blob / toes)"},
		"a short leg, the root is the hip": {250, 0, trunk, stub, "stub", aside, "warning stub is moved up to 90 px off its joint with root"},
		"a short leg of a pelvis":          {250, 0, pelvis, stub, "stub", aside, "warning stub is moved up to 90 px off its joint with root"},
		"a neck above a flat chest": {290, 0, rect(110, 120, 290, 146), `{"op": "add_bone", "name": "leg", "from": [200, 135], "to": [200, 285]},
			{"op": "add_part", "name": "leg", "image": "leg.png", "bone": "leg"},` + strings.ReplaceAll(above("105"), "[200, ", "[250, "), "neck", up, "warning neck is moved up to 60 px off its joint with root"},
		"a coat on a step, the ground is there": {280, 0, rect(110, 170, 290, 186), `{"op": "ground", "y": 180},` + high, "body", up, ""},
	} {
		ops := c.parts
		for _, bone := range strings.Fields(c.moved) {
			ops += `{"op": "pose", "anim": "a", "frame": 0, "bones": {"` + bone + `": {"move": ` + c.move + `}}},`
		}
		p, _ := buildAt(t, c.y, map[string]shape{
			"under": c.root, "shade": shade, "box": box, "lid": rect(145, 185, 255, 205), "door": rect(245, 200, 262, 290),
			"thigh": rect(188, 90, 212, 158), "shin": rect(190, 150, 210, 262), "foot": rect(185, 245, 235, 290),
			"coat": rect(170, 60, 230, 285), "short": rect(170, 60, 230, 204), "high": rect(170, 20, 230, 178), "blade": rect(320, 160, 326, 209), "ball": rect(172, 226, 228, 282),
			"blob": blob, "toes": rect(185, 280, 230, 296), "head": rect(170, 20, 230, 115), "stub": rect(185, 245, 215, 290), "hat": rect(180, 5, 220, 205), "rope": rect(320, 160, 326, 290), "cloak": rect(215, 65, 245, 290),
			"body": rect(160, 20, 250, 110), "leg": rect(188, 95, 212, 290), "flap": rect(230, 95, 265, 125),
			"cover": rect(110, 238, 290, 254), "flag": rect(196, 10, 204, 245), "wheel": rect(120, 258, 150, 290), "rider": rect(170, 20, 230, 240),
			"snake": rect(100, 276, 300, 292), "neck": rect(110, 60, 130, 286), "neck210": rect(185, 20, 215, 232), "hips": rect(150, 160, 250, 180), "neck145": rect(185, 60, 215, 178), "raft": raft, "far": rect(185, 215, 235, 246), "turtle": rect(140, 200, 260, 250), "man": rect(110, 150, 140, 276), "sword": rect(320, 160, 326, 217), "turret": rect(175, 190, 225, 282), "paw": rect(130, 274, 150, 290), "chest": rect(160, 100, 240, 258), "staff": rect(325, 60, 335, 290), "pillar": rect(190, 20, 210, 275), "heel": rect(150, 236, 190, 258), "caster": rect(120, 264, 140, 283), "rim": rect(54, 138, 206, 290), "cab": rect(190, 20, 250, 232), "strut": rect(104, 220, 120, 290), "gnome": rect(170, 210, 230, 274), "shell": rect(130, 160, 270, 270), "globe": rect(150, 190, 250, 290), "keg": rect(150, 20, 250, 286), "jar": rect(150, 20, 250, 276), "sole": rect(145, 236, 195, 258), "barrel": rect(180, 226, 220, 258), "gill": rect(205, 251, 235, 259), "snout": rect(60, 236, 130, 258), "post": rect(120, 268, 140, 292), "fin": rect(180, 95, 220, 130), "pole": rect(234, 196, 248, 290), "roller": rect(118, 264, 152, 299), "chick": rect(160, 80, 240, 222), "drum": rect(178, 208, 198, 236), "peg": rect(180, 228, 196, 250), "mast": rect(196, 20, 204, 266), "neck105": rect(235, 20, 265, 125),
		}, `[
			{"op": "add_part", "name": "under", "image": "under.png", "bone": "root"},
			{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 1, "fps": 3},`+strings.TrimSuffix(ops, ",")+`]`)
		p.Sk.Bones[0].Length = c.length
		var told []string
		for _, f := range run(t, p, Options{Checks: []string{"gaps"}}).Findings {
			told = append(told, f.Level+" "+f.Message)
		}
		if c.told == "" && len(told) > 0 || c.told != "" && (len(told) != 1 || !strings.HasPrefix(told[0], c.told)) {
			t.Errorf("%s: told %q, want %q", name, told, c.told)
		}
	}
}

// The head starts where the spine ends, and hangs from the chest; one mesh of the torso is of
// both. It is the chest that holds it, in every run and whichever of the two comes first.
func TestJointWithTwoBonesOfAMesh(t *testing.T) {
	const want = "head is moved up to 60 px off its joint with chest, though no gap opens there (torso / head)"
	const spine, chest = `{"op": "add_bone", "name": "spine", "parent": "%s", "from": [200, 290], "to": [200, 140]},`,
		`{"op": "add_bone", "name": "chest", "parent": "%s", "from": [200, 200], "to": [200, 170]},`
	for _, bones := range []string{fmt.Sprintf(spine, "root") + fmt.Sprintf(chest, "spine"), fmt.Sprintf(chest, "root") + fmt.Sprintf(spine, "chest")} {
		p, _ := build(t, map[string]shape{"torso": rect(150, 140, 250, 290), "head": rect(170, 50, 230, 146)}, `[`+bones+`
			{"op": "add_bone", "name": "head", "parent": "chest", "from": [200, 140], "to": [200, 50]},
			{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "spine", "weights": ["spine", "chest"], "spacing": 20},
			{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},
			{"op": "anim", "name": "a"},
			{"op": "clip", "anim": "a", "frames": 1, "fps": 3},
			{"op": "pose", "anim": "a", "frame": 0, "bones": {"head": {"move": [0, 60]}}}]`)
		for range 60 {
			if fs := run(t, p, Options{Checks: []string{"gaps"}}).Findings; len(fs) != 1 || fs[0].Message != want {
				t.Fatalf("%+v, want %q", fs, want)
			}
		}
	}
}

// A hand that floats at the end of an arm without pictures is no joint with the body it hangs
// beside: it may go anywhere. One bone longer than the hand is enough for that, whichever it is.
func TestFloatingHand(t *testing.T) {
	for _, bones := range []string{`
		{"op": "add_bone", "name": "upper_arm", "parent": "body", "from": [165, 110], "to": [160, 195]},
		{"op": "add_bone", "name": "forearm", "parent": "upper_arm", "from": [160, 195], "to": [158, 215]},`, `
		{"op": "add_bone", "name": "upper_arm", "parent": "body", "from": [165, 120], "to": [160, 170]},
		{"op": "add_bone", "name": "forearm", "parent": "upper_arm", "from": [160, 170], "to": [158, 215]},`, `
		{"op": "add_bone", "name": "forearm", "parent": "body", "from": [160, 170], "to": [158, 215]},`} {
		p, art := build(t, map[string]shape{"body": rect(150, 100, 250, 290), "hand": rect(138, 210, 172, 240)}, `[
			{"op": "add_bone", "name": "body", "from": [200, 290], "to": [200, 100]},`+bones+`
			{"op": "add_bone", "name": "hand", "parent": "forearm", "from": [158, 215], "to": [155, 240]},
			{"op": "add_part", "name": "body", "image": "body.png", "bone": "body"},
			{"op": "add_part", "name": "hand", "image": "hand.png", "bone": "hand"},
			{"op": "anim", "name": "a"},
			{"op": "clip", "anim": "a", "frames": 1, "fps": 3}]`)
		for _, pose := range []string{`"forearm": {"rotate": 70}`, `"forearm": {"rotate": -70}`, `"hand": {"move": [-60, 0]}`, `"hand": {"move": [40, -30]}`} {
			q := try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 0, "bones": {`+pose+`}}]`)
			for _, f := range run(t, q, Options{Checks: []string{"gaps"}}).Findings {
				t.Errorf("%s: %s %s: %s", pose, f.Level, f.Where, f.Message)
			}
		}
	}
}

// An arm that hangs down is as large as it is long: the body holds it through a collar bone longer
// than the arm is wide.
func TestHangingArm(t *testing.T) {
	p, _ := build(t, map[string]shape{"body": rect(155, 100, 245, 290), "arm": rect(143, 125, 163, 205)}, `[
		{"op": "add_bone", "name": "body", "from": [200, 290], "to": [200, 100]},
		{"op": "add_bone", "name": "collar", "parent": "body", "from": [195, 132], "to": [153, 132]},
		{"op": "add_bone", "name": "arm", "parent": "collar", "from": [153, 132], "to": [153, 200]},
		{"op": "add_part", "name": "body", "image": "body.png", "bone": "body"},
		{"op": "add_part", "name": "arm", "image": "arm.png", "bone": "arm"},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 1, "fps": 3},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"arm": {"move": [-60, 0]}}}]`)
	if fs := run(t, p, Options{Checks: []string{"gaps"}}).Findings; len(fs) != 1 || fs[0].Level != "warning" || !strings.HasPrefix(fs[0].Message, "arm is moved up to 60 px off its joint with body (through collar)") {
		t.Errorf("%+v", fs)
	}
}

// A picture is where it shows, whatever is empty around.
func TestBox(t *testing.T) {
	for want, rows := range map[image.Rectangle][]string{
		{}: {"....", "...."}, image.Rect(8, -2, 9, -1): {"....", ".#.."},
		image.Rect(9, -3, 10, 0): {"..#.", "....", "..#.", "...."}, image.Rect(7, -2, 11, -1): {"....", "#..#"},
	} {
		b := &bitmap{x0: 7, y0: -3, w: 4, h: len(rows)}
		for _, c := range strings.Join(rows, "") {
			b.in = append(b.in, c == '#')
		}
		if got := b.box(); got != want {
			t.Errorf("%q: %v, want %v", rows, got, want)
		}
	}
}

// Parts touch when a pixel of one lies on one of the other or next to it, corners too.
func TestContacts(t *testing.T) {
	full := func(x, y int) *bitmap { return &bitmap{x0: x, y0: y, w: 2, h: 2, in: []bool{true, true, true, true}} }
	for _, c := range []struct{ x, y, want int }{
		{0, 0, 4}, {1, 0, 4}, {0, 2, 2}, {0, -2, 2}, {2, 0, 2}, {-2, 0, 2}, {2, 2, 1}, {-2, -2, 1}, {2, -2, 1}, {-2, 2, 1},
		{0, 3, 0}, {0, -3, 0}, {3, 0, 0}, {-3, 0, 0}, {3, 3, 0},
	} {
		got := contacts(full(0, 0), full(c.x, c.y), math.MaxInt)
		for _, at := range got {
			if !full(0, 0).at(at.a.x, at.a.y) || !full(c.x, c.y).at(at.b.x, at.b.y) {
				t.Errorf("aside by %d, %d: %v lies on neither its own part nor the other", c.x, c.y, at)
			}
		}
		if len(got) != c.want || len(contacts(full(0, 0), full(c.x, c.y), 1)) != min(c.want, 1) {
			t.Errorf("aside by %d, %d: %d places, want %d, and no more than one when asked for one", c.x, c.y, len(got), c.want)
		}
	}
}

// A weight of nought, which a file may hold, moves nothing.
func TestAboveABone(t *testing.T) {
	p, _ := build(t, map[string]shape{"body": rect(150, 100, 250, 290), "arm": rect(90, 120, 156, 145)}, `[
		{"op": "add_bone", "name": "body", "from": [200, 290], "to": [200, 100]},
		{"op": "add_bone", "name": "collar", "parent": "body", "from": [185, 132], "to": [153, 132]},
		{"op": "add_bone", "name": "arm", "parent": "collar", "from": [153, 132], "to": [110, 132]},
		{"op": "add_bone", "name": "hand", "parent": "arm", "from": [110, 132], "to": [90, 132]},
		{"op": "add_part", "name": "body", "image": "body.png", "bone": "body"},
		{"op": "add_part", "name": "arm", "image": "arm.png", "bone": "arm", "weights": ["arm", "hand"], "spacing": 8}]`)
	body, collar, arm := p.Sk.BoneIndex("body"), p.Sk.BoneIndex("collar"), p.Sk.BoneIndex("arm")
	for _, c := range []struct {
		weight float64
		want   int
	}{{0, body}, {0.5, collar}} {
		g := newGaps(p, 0.5, nil)
		ls, err := g.layers(g.setup)
		if err != nil {
			t.Fatal(err)
		}
		ws := ls[1].att.Weights
		was := ws[0]
		ws[0] = append(slices.Clone(was), model.Weight{Bone: collar, W: c.weight})
		if up, err := g.chainOf(newScene(g.setup, ls)); err != nil || up.above[arm] != c.want {
			t.Errorf("a weight of %g on the collar bone: above the arm is bone %d, want %d (%v)", c.weight, up.above[arm], c.want, err)
		}
		ws[0] = was
	}
}

// How one joint of a bone stands says nothing of another it has.
func TestTwoJointsOfABone(t *testing.T) {
	p, _ := build(t, map[string]shape{"body": rect(150, 140, 250, 290), "neck": rect(190, 70, 210, 150), "head": rect(170, 30, 230, 144)}, `[
		{"op": "add_bone", "name": "body", "from": [200, 290], "to": [200, 138]},
		{"op": "add_bone", "name": "neck", "parent": "body", "from": [200, 142], "to": [200, 120]},
		{"op": "add_bone", "name": "head", "parent": "neck", "from": [200, 138], "to": [200, 30]},
		{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},
		{"op": "add_part", "name": "neck", "image": "neck.png", "bone": "neck"},
		{"op": "add_part", "name": "body", "image": "body.png", "bone": "body"},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 1, "fps": 4},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"neck": {"move": [160, 0]}}}]`)
	g := newGaps(p, 0.5, nil)
	ps := pose.At(p.Sk, p.Sk.Anim("a"), 0)
	ls, err := g.layers(ps)
	if err != nil {
		t.Fatal(err)
	}
	head := p.Sk.BoneIndex("head")
	// The head goes with the neck, off the body.
	want := map[int]bool{1: false, 2: true} // by the layer beside the head's: apart from it
	for _, order := range [][2]int{{1, 2}, {2, 1}} {
		sc := newScene(ps, ls)
		up, err := g.chainOf(sc)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range order {
			s, err := g.seamOf(ls[0], ls[i], up)
			if err != nil || s == nil || s.joints[head] == nil {
				t.Fatalf("no joint of the head with layer %d, %v", i, err)
			}
			st, err := g.stateOf(head, s.joints[head], sc)
			if err != nil || st.apart != want[i] {
				t.Errorf("in the order %v the head is apart from layer %d: %v, want %v (%v)", order, i, st.apart, want[i], err)
			}
		}
	}
}

// A part is as thick at its joint as it is at its edge there. A round end has no width right at its
// edge, so how the pixels fall on it must not decide, nor must a hair's breadth of the joint.
func TestThickness(t *testing.T) {
	thick := func(hand shape, x, y float64) (float64, float64) {
		p, _ := build(t, map[string]shape{"forearm": rect(160, 60, 240, 166), "hand": hand}, fmt.Sprintf(`[
			{"op": "add_bone", "name": "forearm", "from": [200, 60], "to": [%[1]g, %[2]g]},
			{"op": "add_bone", "name": "hand", "parent": "forearm", "from": [%[1]g, %[2]g], "to": [200, 200]},
			{"op": "add_part", "name": "forearm", "image": "forearm.png", "bone": "forearm"},
			{"op": "add_part", "name": "hand", "image": "hand.png", "bone": "hand"}]`, x, y))
		g := newGaps(p, 0.5, nil)
		ls, err := g.layers(g.setup)
		if err != nil {
			t.Fatal(err)
		}
		up, err := g.chainOf(newScene(g.setup, ls))
		if err != nil {
			t.Fatal(err)
		}
		s, err := g.seamOf(ls[0], ls[1], up)
		if err != nil || s == nil || s.joints[p.Sk.BoneIndex("hand")] == nil {
			t.Fatalf("no joint: %+v, %v", s, err)
		}
		j := s.joints[p.Sk.BoneIndex("hand")]
		return j.thick, j.rho
	}
	// In raster px, two canvas px each.
	square := rect(188, 160, 212, 200)
	wedge := func(x, y float64) float64 { return rect(180-(y-160), 160, 220+(y-160), 200)(x, y) }
	if at, _ := thick(square, 200, 160); at != 6 {
		t.Errorf("a square end 24 px wide: %g, want 6", at)
	}
	if at, _ := thick(wedge, 200, 160); at != 11 { // a pixel further in it is 12
		t.Errorf("a wedge 40 px wide at its end: %g, want 11", at)
	}
	for _, r := range []float64{8, 11, 16} {
		least, most := math.Inf(1), 0.0
		for d := 0.0; d < 2; d += 0.25 {
			at, _ := thick(capsule(v(200, 160+r+d), v(200, 180+r+d), r), 200, 160)
			least, most = min(least, at), max(most, at)
		}
		if least < 2 || most > 1.5*least {
			t.Errorf("a round end of radius %g moved by less than 2 px: from %g to %g", r, least, most)
		}
	}
	// The reach goes from where the part is that thick: at a round end from a pixel past its edge.
	if at, rho := thick(capsule(v(200, 184.75), v(200, 204.75), 24), 200, 160); at != 6 || rho != 1+1.25*6 {
		t.Errorf("a round end of radius 24: %g thick, reach %g, want 6 and 8.5", at, rho)
	}
	for name, hand := range map[string]shape{"square": square, "wedge": wedge, "slanted": capsule(v(206, 168), v(230, 190), 10)} {
		at, rho := thick(hand, 200, 160)
		for _, d := range []float64{-2e-4, 2e-4} {
			for _, o := range [][2]float64{{d, 0}, {0, d}, {d, d}, {d, -d}} {
				if a, r := thick(hand, 200+o[0], 160+o[1]); a != at || r != rho {
					t.Errorf("%s: the joint a hair aside by %v: thickness %g, reach %g, want %g, %g", name, o, a, r, at, rho)
				}
			}
		}
	}
}

// A joint at whole px lies where four raster pixels meet, and a round part has no width right at
// its edge: rounding must not decide what is told.
func TestAHairBesideAWholePixel(t *testing.T) {
	told := func(y string) (out []string) {
		p, art := build(t, map[string]shape{"forearm": capsule(v(200, 60), v(200, 150), 12), "hand": capsule(v(200, 170), v(200, 190), 11)}, `[
			{"op": "add_bone", "name": "forearm", "from": [200, 60], "to": [200, `+y+`]},
			{"op": "add_bone", "name": "hand", "parent": "forearm", "from": [200, `+y+`], "to": [200, 201]},
			{"op": "add_part", "name": "forearm", "image": "forearm.png", "bone": "forearm"},
			{"op": "add_part", "name": "hand", "image": "hand.png", "bone": "hand"},
			{"op": "anim", "name": "a"},
			{"op": "clip", "anim": "a", "frames": 1, "fps": 3}]`)
		for _, move := range []string{"[0, 6]", "[6, 0]", "[8, 4]", "[0, 10]", "[12, 0]", "[0, -8]", "[0, -14]", "[0, 20]", "[20, 10]"} {
			q := try(t, p, art, `[{"op": "pose", "anim": "a", "frame": 0, "bones": {"hand": {"move": `+move+`}}}]`)
			for _, f := range run(t, q, Options{Checks: []string{"gaps"}}).Findings {
				out = append(out, move+" "+f.Level+" "+f.Where+" "+f.Message)
			}
		}
		return out
	}
	at := told("160")
	for _, y := range []string{"159.9998", "160.0002"} {
		if got := told(y); !slices.Equal(got, at) {
			t.Errorf("the joint at y %s\n%s\nat 160\n%s", y, strings.Join(got, "\n"), strings.Join(at, "\n"))
		}
	}
}

// A small part that moves about on a large one is told when it lies elsewhere, not when it lives.
func TestAFaceMoves(t *testing.T) {
	p, art := build(t, map[string]shape{
		"body": rect(100, 10, 300, 290), "mouth": rect(185, 100, 215, 104),
	}, `[
		{"op": "add_bone", "name": "jaw", "from": [185, 102], "to": [215, 102]},
		{"op": "add_part", "name": "body", "image": "body.png", "bone": "root"},
		{"op": "add_part", "name": "mouth", "image": "mouth.png", "bone": "jaw"},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 1, "fps": 3}]`)
	for by, want := range map[int]int{4: 0, 5: 0, 40: 1} {
		q := try(t, p, art, fmt.Sprintf(`[{"op": "pose", "anim": "a", "frame": 0, "bones": {"jaw": {"move": [0, %d]}}}]`, by))
		if r := run(t, q, Options{Checks: []string{"gaps"}}); len(r.Findings) != want {
			t.Errorf("moved by %d px: want %d findings: %+v", by, want, r.Findings)
		}
	}
}

// A shadow may have another picture in another frame: the parts hang together as before, but what
// they stand on is not the same.
func TestSwappedShadow(t *testing.T) {
	p, _ := buildAt(t, 280, map[string]shape{"small": rect(150, 274, 250, 288), "big": rect(110, 268, 290, 294), "coat": rect(170, 60, 230, 285)}, `[
		{"op": "add_part", "name": "small", "image": "small.png", "bone": "root"},
		{"op": "add_part", "name": "big", "image": "big.png", "slot": "small"},
		{"op": "add_bone", "name": "body", "from": [200, 180], "to": [200, 60]},
		{"op": "add_part", "name": "coat", "image": "coat.png", "bone": "body"},
		{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 2, "fps": 3},
		{"op": "pose", "anim": "a", "frame": 0, "slots": {"small": {"show": "small"}}, "bones": {"body": {"move": [0, 0]}}},
		{"op": "pose", "anim": "a", "frame": 1, "slots": {"small": {"show": "big"}}, "bones": {"body": {"move": [0, -60]}}}]`)
	if r := run(t, p, Options{Checks: []string{"gaps"}}); len(r.Findings) > 0 {
		t.Errorf("%+v", r.Findings)
	}
}

// A torso drawn on the root holds its limbs as one on a bone of its own does, with a shadow or the
// like on the root beside it as well.
func TestTorsoOnTheRoot(t *testing.T) {
	var moves strings.Builder
	for i, m := range []string{
		`"leg": {"move": [0, 30]}`, `"leg": {"move": [0, 18]}`, `"leg": {"move": [0, -25]}`, `"leg": {"move": [-30, -30]}`, `"leg": {"move": [60, 0]}`, `"leg": {"rotate": 80}`,
		`"arm": {"move": [0, -50]}`, `"arm": {"move": [0, 60]}`, `"arm": {"move": [50, 0]}`, `"arm": {"rotate": 120}`, `"foot": {"move": [0, 12]}`, `"head": {"move": [70, 46]}`, `"head": {"move": [0, -20]}`,
	} {
		fmt.Fprintf(&moves, `, {"op": "anim", "name": "%d"}, {"op": "clip", "anim": "%[1]d", "frames": 1, "fps": 3}, {"op": "pose", "anim": "%[1]d", "frame": 0, "bones": {%s}}`, i, m)
	}
	const under = `{"op": "add_part", "name": "under", "image": "under.png", "bone": "root"},`
	for name, pic := range map[string]shape{
		"over a shadow": capsule(v(130, 250), v(270, 250), 14), "on soil": rect(0, 236, 400, 299),
		"before grass": rect(110, 240, 290, 251), "behind grass": rect(110, 240, 290, 252),
	} {
		back, front := under, ""
		if name == "behind grass" {
			back, front = "", under
		}
		for _, rootY := range []float64{238, 250} { // the bottom of the torso, and the ground
			told := map[string][]string{}
			for _, torso := range []string{"root", "body"} {
				p, _ := buildAt(t, rootY, map[string]shape{
					"under": pic, "torso": rect(150, 187, 250, 238), "leg": rect(167, 226, 189, 250), "foot": rect(200, 232, 236, 250), "arm": rect(228, 200, 246, 244), "head": rect(180, 130, 220, 196),
				}, `[
					{"op": "add_bone", "name": "body", "from": [200, 236], "to": [200, 190]},
					{"op": "add_bone", "name": "leg", "parent": "`+torso+`", "from": [178, 229], "to": [178, 248]},
					{"op": "add_bone", "name": "foot", "parent": "`+torso+`", "from": [218, 235], "to": [218, 249]},
					{"op": "add_bone", "name": "arm", "parent": "`+torso+`", "from": [237, 205], "to": [237, 240]},
					`+back+`
					{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "`+torso+`"},
					{"op": "add_part", "name": "leg", "image": "leg.png", "bone": "leg"},
					{"op": "add_part", "name": "foot", "image": "foot.png", "bone": "foot"},
					{"op": "add_bone", "name": "head", "parent": "`+torso+`", "from": [200, 190], "to": [200, 132]},
					{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},
					`+front+`
					{"op": "add_part", "name": "arm", "image": "arm.png", "bone": "arm"}`+moves.String()+`]`)
				for _, f := range run(t, p, Options{Checks: []string{"gaps"}}).Findings {
					told[torso] = append(told[torso], f.Anim+" "+f.Level+" "+strings.ReplaceAll(f.Message, torso, "T"))
				}
			}
			if len(told["body"]) < 11 || !slices.Equal(told["root"], told["body"]) {
				t.Errorf("%s, the root at %g: on the root\n%s\non a bone\n%s", name, rootY, strings.Join(told["root"], "\n"), strings.Join(told["body"], "\n"))
			}
		}
	}
}

// A mouth that moves is told by the size of the figure, its longer side, and the ground is not of it.
func TestTheGroundIsNotTheFigure(t *testing.T) {
	ground := `{"op": "add_part", "name": "ground", "image": "ground.png", "bone": "root"},`
	tail := `{"op": "add_bone", "name": "tail", "from": [300, 270], "to": [390, 270]},
		{"op": "add_part", "name": "tail", "image": "tail.png", "bone": "tail"},`
	raft := strings.ReplaceAll(ground, "ground", "raft")
	lamp := `{"op": "add_bone", "name": "lamp", "parent": "body", "from": [290, 250], "to": [290, 230]},
		{"op": "add_part", "name": "lamp", "image": "lamp.png", "bone": "lamp"},`
	for name, c := range map[string]struct {
		body shape
		ops  string
		want int
	}{
		"200 px": {rect(100, 80, 300, 280), "", 1}, "200 px on the ground": {rect(100, 80, 300, 280), ground, 1},
		"360 px wide": {rect(20, 90, 380, 280), "", 0}, "360 px wide on the ground": {rect(20, 90, 380, 280), ground, 0},
		"200 px and a tail": {rect(100, 80, 300, 280), tail, 0}, "200 px on a raft": {rect(100, 80, 300, 280), raft, 0},
		"200 px, its lamp touches a raft": {rect(100, 60, 300, 245), raft + lamp, 1},
	} {
		p, _ := build(t, map[string]shape{"body": c.body, "mouth": rect(185, 100, 215, 104), "ground": rect(0, 280, 400, 299), "tail": rect(30, 264, 390, 280),
			"raft": rect(20, 250, 380, 280), "lamp": rect(280, 235, 300, 258)}, `[
			{"op": "add_bone", "name": "body", "from": [200, 270], "to": [200, 90]},`+c.ops+`
			{"op": "add_bone", "name": "jaw", "parent": "body", "from": [185, 102], "to": [215, 102]},
			{"op": "add_part", "name": "body", "image": "body.png", "bone": "body"},
			{"op": "add_part", "name": "mouth", "image": "mouth.png", "bone": "jaw"},
			{"op": "anim", "name": "a"},
			{"op": "clip", "anim": "a", "frames": 1, "fps": 3},
			{"op": "pose", "anim": "a", "frame": 0, "bones": {"jaw": {"move": [0, 6]}}}]`)
		if r := run(t, p, Options{Checks: []string{"gaps"}}); len(r.Findings) != c.want || c.want == 1 && r.Findings[0].Where != "jaw" {
			t.Errorf("%s: want %d of the jaw: %+v", name, c.want, r.Findings)
		}
	}
}

func TestNoGapsWhenTheClothBends(t *testing.T) {
	p, art := build(t, map[string]shape{
		"torso": capsule(v(200, 240), v(200, 140), 40),
		"sleeve": func(x, y float64) float64 {
			return math.Max(capsule(v(205, 130), v(280, 130), 16)(x, y), capsule(v(280, 130), v(350, 130), 16)(x, y))
		},
		"bracer": capsule(v(300, 130), v(345, 130), 19),
	}, `[`+armOps+`,
		{"op": "add_part", "name": "sleeve", "image": "sleeve.png", "bone": "upper_arm", "weights": ["torso", "upper_arm", "forearm"], "spacing": 12},
		{"op": "add_part", "name": "bracer", "image": "bracer.png", "bone": "forearm"},
		{"op": "anim", "name": "bend"},
		{"op": "clip", "anim": "bend", "frames": 7, "fps": 6},
		{"op": "pose", "anim": "bend", "frame": 0, "bones": {"forearm": {"rotate": 0}, "upper_arm": {"rotate": 0}}},
		{"op": "pose", "anim": "bend", "frame": 6, "bones": {"forearm": {"rotate": 60}, "upper_arm": {"rotate": -40}}}]`)
	r := run(t, p, Options{})
	for _, f := range r.Findings {
		if f.Check == "gaps" || f.Level == "error" {
			t.Fatalf("finding %+v", f)
		}
	}
	_ = art
}

// Cloth that one bone moves on both sides of a seam has to move as one: weighted to another
// bone right at the seam, it tears.
func TestClothTears(t *testing.T) {
	for _, c := range []struct {
		left, turn float64 // the edge of both parts, and how far the leg turns
		gap        bool
	}{{150, -40, true}, {246, -12, false}} { // a strip 4 px wide opens too, but shows next to nothing
		p, _ := build(t, map[string]shape{"belt": rect(c.left, 185, 250, 210), "skirt": rect(c.left, 205, 250, 300)}, `[
			{"op": "add_bone", "name": "hips", "from": [200, 200], "to": [200, 150]},
			{"op": "add_bone", "name": "leg", "parent": "hips", "from": [200, 190], "to": [200, 300]},
			{"op": "add_part", "name": "skirt", "image": "skirt.png", "bone": "hips", "weights": ["hips", "leg"], "spacing": 12, "soft": 60},
			{"op": "add_part", "name": "belt", "image": "belt.png", "bone": "hips"},
			{"op": "anim", "name": "swing"},
			{"op": "clip", "anim": "swing", "frames": 2, "fps": 2},
			{"op": "pose", "anim": "swing", "frame": 0, "bones": {"leg": {"rotate": 0}}},
			{"op": "pose", "anim": "swing", "frame": 1, "bones": {"leg": {"rotate": `+fmt.Sprint(c.turn)+`}}}]`)
		r := run(t, p, Options{Checks: []string{"gaps"}})
		f := find(r, "gaps", "skirt / belt")
		if !c.gap {
			if r.Warnings != 0 {
				t.Errorf("a strip from %v: %+v", c.left, r.Findings)
			}
			continue
		}
		if f == nil || r.Warnings != 1 || f.Frames != "1" || !strings.Contains(f.Message, "the seam opens up to") || worstPx(f.Message) < 15 || worstPx(f.Message) > 30 {
			t.Errorf("cloth from %v: %+v", c.left, r.Findings)
		}
	}
}

func TestMeshFolds(t *testing.T) {
	sleeve := func(x, y float64) float64 {
		return math.Max(capsule(v(205, 130), v(280, 130), 16)(x, y), capsule(v(280, 130), v(350, 130), 16)(x, y))
	}
	p, art := build(t, map[string]shape{"torso": capsule(v(200, 240), v(200, 140), 40), "sleeve": sleeve,
		"cuff": rect(300, 110, 350, 150), "plate": rect(200, 100, 300, 160)}, `[`+armOps+`,
		{"op": "add_part", "name": "sleeve", "image": "sleeve.png", "bone": "upper_arm", "weights": ["torso", "upper_arm", "forearm"], "spacing": 12},
		{"op": "anim", "name": "slide"},
		{"op": "clip", "anim": "slide", "frames": 2, "fps": 2},
		{"op": "pose", "anim": "slide", "frame": 0, "bones": {"forearm": {"translate": [0, 0]}}},
		{"op": "pose", "anim": "slide", "frame": 1, "bones": {"forearm": {"translate": [-50, 0]}}}]`)
	// The forearm slides back 50 px into the upper arm: the sleeve across the elbow turns over.
	r := run(t, p, Options{Checks: []string{"mesh"}})
	f := findMsg(r, "mesh", "inside out")
	if f == nil || f.Where != "sleeve/sleeve" || f.Frames != "1" || f.Level != "warning" || worstArea(f.Message) < plain["mesh fold"] {
		t.Fatalf("no fold found: %+v", r.Findings)
	}
	if f.At == nil || f.At[0] < 220 || f.At[0] > 290 || math.Abs(f.At[1]-130) > 20 {
		t.Fatalf("fold at %v, want near the elbow", f.At)
	}
	// A slight slide folds a sliver: worth knowing, not plain to see.
	q := try(t, p, art, `[{"op": "pose", "anim": "slide", "frame": 1, "bones": {"forearm": {"translate": [-40, 0]}}}]`)
	r = run(t, q, Options{Checks: []string{"mesh"}})
	if f := findMsg(r, "mesh", "inside out"); f == nil || f.Level != "info" || worstArea(f.Message) >= plain["mesh fold"] {
		t.Fatalf("a sliver of fold: %+v", r.Findings)
	}
	// A plate over the elbow hides it.
	q = try(t, p, art, `[{"op": "add_part", "name": "plate", "image": "plate.png", "bone": "upper_arm"}]`)
	if r := run(t, q, Options{Checks: []string{"mesh"}}); len(r.Findings) != 0 {
		t.Fatalf("fold under a plate: %+v", r.Findings)
	}
	// A mesh mirrored whole is not folded.
	q = try(t, p, art, `[{"op": "add_part", "name": "cuff", "image": "cuff.png", "bone": "forearm", "weights": ["forearm"]},
		{"op": "pose", "anim": "slide", "frame": 1, "bones": {"forearm": {"translate": [0, 0], "scale": [-1, 1]}}}]`)
	r = run(t, q, Options{Checks: []string{"mesh"}})
	if f := find(r, "mesh", "cuff/cuff"); f != nil {
		t.Fatalf("mirrored cuff counted as folded: %+v", f)
	}
}

func TestMotionChecks(t *testing.T) {
	p, art := build(t, map[string]shape{
		"torso": capsule(v(200, 240), v(200, 140), 40),
		"stick": rect(150, 60, 156, 250),
	}, `[`+armOps+`,
		{"op": "add_bone", "name": "hand", "parent": "forearm", "from": [350, 130], "to": [380, 130]},
		{"op": "add_bone", "name": "stick", "from": [153, 250], "to": [153, 60]},
		{"op": "add_part", "name": "stick", "image": "stick.png", "bone": "stick"},
		{"op": "add_bone", "name": "target", "from": [350, 130], "to": [370, 130]},
		{"op": "ik", "name": "arm", "bones": ["upper_arm", "forearm"], "target": "target"},
		{"op": "feet", "bones": ["stick"]},
		{"op": "grip", "hand": "hand", "item": "stick", "at": [153, 100]},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 8, "fps": 8, "loop": true, "events": {"hit": [3]}},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"target": {"at": [340, 140]}, "torso": {"rotate": 0}, "stick": {"translate": [0, 0]}}},
		{"op": "pose", "anim": "a", "frame": 4, "bones": {"target": {"at": [360, 130]}, "torso": {"rotate": 0}, "stick": {"translate": [12, 0]}}},
		{"op": "pose", "anim": "a", "frame": 5, "bones": {"torso": {"rotate": 170}}},
		{"op": "event", "anim": "a", "name": "hit", "frame": 2}]`)
	r := run(t, p, Options{Checks: []string{"reach", "jumps", "contract", "feet", "grip"}})
	// The target heads for 360, 10 px past the 145 px arm: out of reach from frame 3.
	if f := find(r, "reach", "arm"); f == nil || f.Frames != "3-7" || !strings.Contains(f.Message, "out of reach") {
		t.Fatalf("reach %+v", r.Findings)
	}
	// The torso turns 170° into frame 5, and back when the loop wraps to frame 0.
	if f := find(r, "jumps", "torso"); f == nil || !strings.Contains(f.Message, "turns up to 170°") || f.Frames != "0,5" {
		t.Fatalf("jumps %+v", r.Findings)
	}
	// The keys end at frame 5: the step from the last frame back to frame 0 jumps.
	if f := findMsg(r, "contract", "the loop jumps"); f == nil || !strings.Contains(f.Message, "from frame 7 back to frame 0 torso") {
		t.Fatalf("loop %+v", r.Findings)
	}
	// Keyed at the clip's end, the end must match frame 0.
	if r := run(t, try(t, p, art, `[{"op": "pose", "anim": "a", "time": 1, "bones": {"torso": {"rotate": 20}}}]`), Options{Checks: []string{"contract"}}); findMsg(r, "contract", "does not close") == nil {
		t.Fatalf("loop end %+v", r.Findings)
	}
	if f := find(r, "contract", "hit"); f == nil || f.Level != "error" || !strings.Contains(f.Message, "[3]") {
		t.Fatalf("event %+v", r.Findings)
	}
	// The stick stands on the ground and slides 5 px over four frames.
	if f := find(r, "feet", "stick"); f == nil || !strings.Contains(f.Message, "slides") {
		t.Fatalf("feet %+v", r.Findings)
	}
	// The hand moves away from the stick it holds.
	if f := find(r, "grip", "hand/stick"); f == nil {
		t.Fatalf("grip %+v", r.Findings)
	}
	// A clean animation has no findings.
	q := try(t, p, art, `[{"op": "anim", "name": "a", "delete": true}, {"op": "anim", "name": "still"},
		{"op": "pose", "anim": "still", "frame": 0, "bones": {"torso": {"rotate": 0}}}]`)
	if r := run(t, q, Options{Checks: All[:len(All)-1]}); len(r.Findings) != 0 {
		t.Fatalf("findings on a still pose: %+v", r.Findings)
	}
}

func TestPops(t *testing.T) {
	p, _ := build(t, map[string]shape{"torso": capsule(v(200, 240), v(200, 140), 40)}, `[`+armOps+`,
		{"op": "anim", "name": "pop"},
		{"op": "clip", "anim": "pop", "frames": 7, "fps": 6},
		{"op": "pose", "anim": "pop", "frame": 0, "bones": {"forearm": {"rotate": 0}}, "curve": "stepped"},
		{"op": "pose", "anim": "pop", "frame": 3, "bones": {"forearm": {"rotate": 40}}, "curve": "stepped"},
		{"op": "pose", "anim": "pop", "frame": 4, "bones": {"forearm": {"rotate": 0}}, "curve": "stepped"},
		{"op": "anim", "name": "strike"},
		{"op": "clip", "anim": "strike", "frames": 4, "fps": 12},
		{"op": "pose", "anim": "strike", "frame": 0, "bones": {"upper_arm": {"rotate": 60}}},
		{"op": "pose", "anim": "strike", "frame": 1, "bones": {"upper_arm": {"rotate": 50}}},
		{"op": "pose", "anim": "strike", "frame": 2, "bones": {"upper_arm": {"rotate": -40}}},
		{"op": "pose", "anim": "strike", "frame": 3, "bones": {"upper_arm": {"rotate": -60}}},
		{"op": "anim", "name": "swing"},
		{"op": "clip", "anim": "swing", "frames": 7, "fps": 12},
		{"op": "pose", "anim": "swing", "frame": 0, "bones": {"upper_arm": {"rotate": 0}}},
		{"op": "pose", "anim": "swing", "frame": 3, "bones": {"upper_arm": {"rotate": 90}}},
		{"op": "pose", "anim": "swing", "frame": 6, "bones": {"upper_arm": {"rotate": 0}}},
		{"op": "anim", "name": "hop"},
		{"op": "clip", "anim": "hop", "frames": 7, "fps": 6},
		{"op": "pose", "anim": "hop", "frame": 0, "bones": {"torso": {"rotate": 0}}, "curve": "stepped"},
		{"op": "pose", "anim": "hop", "frame": 3, "bones": {"torso": {"rotate": 25}}, "curve": "stepped"},
		{"op": "pose", "anim": "hop", "frame": 4, "bones": {"torso": {"rotate": 0}}, "curve": "stepped"}]`)
	r := run(t, p, Options{Checks: []string{"jumps"}})
	// The forearm's tip (70 px out) swings 48 px out for frame 3 alone.
	if f := find(r, "jumps", "forearm"); f == nil || f.Anim != "pop" || f.Frames != "3" || !strings.Contains(f.Message, "pops up to 48 px") {
		t.Fatalf("pop %+v", r.Findings)
	}
	// A strike moves fast through frame 2 but keeps to its path, and a swing turns back as fast
	// as it came.
	for _, f := range r.Findings {
		if f.Anim == "strike" || f.Anim == "swing" {
			t.Fatalf("strike %+v", f)
		}
	}
	// The torso hops and carries the arm along: one finding, on the torso.
	var hops []string
	for _, f := range r.Findings {
		if f.Anim == "hop" {
			hops = append(hops, f.Where)
		}
	}
	if strings.Join(hops, ",") != "torso" {
		t.Fatalf("hop found at %v", hops)
	}
}

func TestReferenceMatch(t *testing.T) {
	p, art := build(t, map[string]shape{
		"torso": capsule(v(200, 240), v(200, 140), 40),
	}, `[`+armOps+`]`)
	// The torso's own picture is a perfect reference; shifted 10 px right it is not.
	q := try(t, p, art, `[{"op": "ref", "name": "same", "image": "torso.png"},
		{"op": "ref", "name": "shifted", "image": "torso.png", "at": [10, 0]}]`)
	r := run(t, q, Options{Checks: []string{"reference"}})
	if len(r.Measures) != 2 {
		t.Fatalf("measures %+v", r.Measures)
	}
	same, shifted := r.Measures[0], r.Measures[1]
	if same.Name != "same" || same.Value < 0.995 {
		t.Fatalf("same %+v", same)
	}
	if same.Note != "silhouettes overlap 100.0% (IoU); the figure's centre is +0, +0 px from the picture's" {
		t.Fatalf("same %+v", same)
	}
	if shifted.Value > 0.9 || !strings.Contains(shifted.Note, "-10, +0 px") {
		t.Fatalf("shifted %+v", shifted)
	}
}

func TestUnevenFrameTimes(t *testing.T) {
	p, _ := build(t, map[string]shape{"torso": capsule(v(200, 240), v(200, 140), 40)}, `[`+armOps+`,
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 3, "durations": [0.09, 0.06, 0.07], "loop": true},
		{"op": "pose", "anim": "a", "frame": 2, "bones": {"forearm": {"rotate": 10}}},
		{"op": "event", "anim": "a", "name": "hit", "time": 0.16}]`)
	times, loop := p.FrameTimes(p.Sk.Anim("a"))
	if !loop || len(times) != 3 || times[1] != 0.09 || times[2] != 0.15 {
		t.Fatalf("times %v loop %v", times, loop)
	}
	p = edit(t, p, "", `[{"op": "clip", "anim": "a", "events": {"hit": [1]}}]`)
	// The event key nearest frame 2 (0.15 s) disagrees with the contract's frame 1.
	p.Sk.Anim("a").Events = []model.EventKey{{Time: 0.16, Name: "hit"}}
	r := run(t, p, Options{Checks: []string{"contract"}})
	if f := find(r, "contract", "hit"); f == nil || !strings.Contains(f.Message, "[1], the animation [2]") {
		t.Fatalf("events %+v", r.Findings)
	}
}

// What the strip's cell would cut is found before the strip is drawn.
func TestInCell(t *testing.T) {
	// A post from the root (200, 280) up to y 140, 40 px to each side.
	p, art := build(t, map[string]shape{"torso": rect(160, 140, 240, 280)}, `[
		{"op": "add_bone", "name": "torso", "from": [200, 280], "to": [200, 140]},
		{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 3, "fps": 10, "cell": 200, "feet": 160},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"torso": {"rotate": 0}}},
		{"op": "pose", "anim": "a", "frame": 2, "bones": {"torso": {"rotate": -90}}}]`)
	r := run(t, p, Options{Checks: []string{"contract"}})
	// Lying down it reaches 140 px to the right, 40 px past the cell's edge at 100 and 40 px
	// below the root, where the cell ends; half way down, its corner 40 and 140 px off reaches 127.
	f := find(r, "contract", "")
	if f == nil || f.Level != "warning" || f.Frames != "1-2" || *f.Worst != 2 || !strings.Contains(f.Message, "cuts the figure by 40 px at the right (scale 1)") {
		t.Fatalf("findings %+v", r.Findings)
	}
	q := try(t, p, art, `[{"op": "clip", "anim": "a", "scale": 0.7}]`)
	if r := run(t, q, Options{Checks: []string{"contract"}}); len(r.Findings) != 0 {
		t.Fatalf("smaller: %+v", r.Findings)
	}
	// In a cell much too small it says the whole of it, not only what fits into the cell.
	q = try(t, p, art, `[{"op": "clip", "anim": "a", "cell": 60, "feet": 50}]`)
	f, by := find(run(t, q, Options{Checks: []string{"contract"}}), "contract", "clip cell"), 0.0
	if f != nil {
		_, _ = fmt.Sscanf(f.Message, "the strip's 60 px cell cuts the figure by %f px at the right", &by)
	}
	if by < 110 || by > 113 {
		t.Fatalf("a tiny cell cuts %g px: %+v", by, f)
	}
}

func TestRanges(t *testing.T) {
	for _, c := range []struct {
		in   []int
		want string
	}{{nil, ""}, {[]int{3}, "3"}, {[]int{3, 4, 5, 7, 9, 10}, "3-5,7,9-10"}, {[]int{5, 1, 2}, "1-2,5"}} {
		if got := ranges(c.in); got != c.want {
			t.Fatalf("ranges(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A channel first keyed after the start jumps from the setup pose, whatever its curve.
func TestLateStarts(t *testing.T) {
	p, art := build(t, map[string]shape{"torso": capsule(v(200, 240), v(200, 140), 40)}, `[`+armOps+`,
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 6, "fps": 10},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"upper_arm": {"rotate": 10}}},
		{"op": "pose", "anim": "a", "frame": 4, "bones": {"upper_arm": {"rotate": 20}, "forearm": {"rotate": 12}, "torso": {"translate": [3, 4]}}}]`)
	r := run(t, p, Options{Checks: []string{"jumps"}})
	if len(r.Findings) != 2 {
		t.Fatalf("findings %+v", r.Findings)
	}
	if f := find(r, "jumps", "forearm"); f == nil || f.Frames != "4" || !strings.Contains(f.Message, "no rotate key before frame 4") || !strings.Contains(f.Message, "jumps 12°") {
		t.Fatalf("forearm %+v", r.Findings)
	}
	if f := find(r, "jumps", "torso"); f == nil || !strings.Contains(f.Message, "no translate key before frame 4") || !strings.Contains(f.Message, "jumps 5 px") {
		t.Fatalf("torso %+v", r.Findings)
	}
	q := try(t, p, art, `[{"op": "copy_pose", "anim": "a", "from_anim": "setup", "to_frame": 0, "bones": ["forearm", "torso"]}]`)
	if r := run(t, q, Options{Checks: []string{"jumps"}}); len(r.Findings) != 0 {
		t.Fatalf("keyed at the start: %+v", r.Findings)
	}
}

// A loop whose motion ends before the clip does stands still, whatever events come after.
func TestStandsStillAndExtraEvents(t *testing.T) {
	p, art := build(t, map[string]shape{"torso": capsule(v(200, 240), v(200, 140), 40)}, `[`+armOps+`,
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 20, "fps": 16, "loop": true, "events": {"step": [0, 8]}},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"torso": {"rotate": 0}}},
		{"op": "pose", "anim": "a", "time": 1, "bones": {"torso": {"rotate": 5}}},
		{"op": "event", "anim": "a", "name": "land", "frame": 4}]`)
	r := run(t, p, Options{Checks: []string{"contract"}})
	// Keys end at frame 16 of 20: the loop stands still for frames 17-19, 0.19 s.
	if f := findMsg(r, "contract", "frames 17-19 repeat it"); f == nil || f.Level != "warning" || !strings.Contains(f.Message, "0.19 s") {
		t.Fatalf("still frames: %+v", r.Findings)
	}
	// An event moves nothing, even at the clip's end: nor does it make that end a pose to close on.
	for _, at := range []string{`"frame": 18`, `"time": 1.25`} {
		late := run(t, try(t, p, art, `[{"op": "event", "anim": "a", "name": "step", `+at+`}]`), Options{Checks: []string{"contract"}})
		if f := findMsg(late, "contract", "frames 17-19 repeat it"); f == nil || f.Level != "warning" {
			t.Fatalf("still frames with a later event: %+v", late.Findings)
		}
		if f := findMsg(late, "contract", "the loop jumps"); f == nil {
			t.Fatalf("the seam with a later event: %+v", late.Findings)
		}
	}
	if f := find(r, "contract", "land"); f == nil || f.Level != "warning" || !strings.Contains(f.Message, "frames [4]") {
		t.Fatalf("an event the game did not ask for: %+v", r.Findings)
	}
	if f := find(r, "contract", "step"); f != nil {
		t.Fatalf("the events asked for: %+v", f)
	}
	// Keyed through its end, or in a clip that plays once, nothing stands still.
	q := try(t, p, art, `[{"op": "pose", "anim": "a", "time": 1.25, "bones": {"torso": {"rotate": 0}}}]`)
	if f := findMsg(run(t, q, Options{Checks: []string{"contract"}}), "contract", "repeat it"); f != nil {
		t.Fatalf("keyed through the end: %+v", f)
	}
	q = try(t, p, art, `[{"op": "clip", "anim": "a", "frames": 20, "fps": 16, "loop": false}]`)
	if f := findMsg(run(t, q, Options{Checks: []string{"contract"}}), "contract", "repeat it"); f == nil || f.Level != "info" {
		t.Fatalf("a clip played once: %+v", f)
	}
}

// Errors come first, then the worst cases, whatever order the checks ran in.
func TestWorstFirst(t *testing.T) {
	c := &collector{}
	at := geom.Vec{}
	say := func(s string) func(float64) string { return func(float64) string { return s } }
	c.add("gaps", "warning", "a", "x / y", "tear", 0, 5, &at, say("small gap"))
	c.add("jumps", "warning", "a", "arm", "pop", 1, 30, &at, say("pop"))
	c.add("gaps", "warning", "a", "x / z", "tear", 0, 6, &at, say("big gap"))
	c.add("gaps", "warning", "a", "x / z", "tear", 3, 40, &at, say("big gap"))
	c.add("contract", "error", "a", "hit", "event", -1, 0, nil, say("event"))
	var got []string
	list, _ := c.findings(nil)
	for _, f := range list {
		got = append(got, f.Message)
	}
	if strings.Join(got, ", ") != "event, big gap, small gap, pop" {
		t.Fatalf("order %v", got)
	}
	if f := list[1]; f.Frames != "0,3" || f.Worst == nil || *f.Worst != 3 {
		t.Fatalf("big gap %+v", f)
	}
}

// A seam open at one end, where a limb lifts off the body, only notches the outline: counted in
// one line, no warning.
func TestNotchesAreNotGaps(t *testing.T) {
	p, _ := build(t, map[string]shape{
		"torso": capsule(v(200, 240), v(200, 140), 40),
		"head":  rect(170, 60, 230, 130),
	}, `[`+armOps+`,
		{"op": "add_bone", "name": "head", "parent": "torso", "from": [200, 125], "to": [200, 60]},
		{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},
		{"op": "anim", "name": "nod"},
		{"op": "clip", "anim": "nod", "frames": 4, "fps": 4},
		{"op": "pose", "anim": "nod", "frame": 0, "bones": {"head": {"rotate": 0}}},
		{"op": "pose", "anim": "nod", "frame": 3, "bones": {"head": {"rotate": 66}}}]`)
	r := run(t, p, Options{Checks: []string{"gaps"}})
	if r.Warnings != 0 || len(r.Findings) != 1 {
		t.Fatalf("findings %+v", r.Findings)
	}
	if f := r.Findings[0]; f.Level != "info" || !strings.Contains(f.Message, "1 seam opens at an end") || !strings.Contains(f.Message, "torso / head") || f.At == nil {
		t.Fatalf("finding %+v", f)
	}
}

// A hole in the middle of a long seam is a gap, however small a part of the seam it is.
func TestHoleInASeam(t *testing.T) {
	belt := func(x, y float64) float64 { // covers the waist but for 12 px in the middle
		return math.Max(rect(100, 185, 194, 215)(x, y), rect(206, 185, 300, 215)(x, y))
	}
	// The torso starts where the hips end, but is no child of theirs: its seam speaks for itself.
	p, art := build(t, map[string]shape{"torso": rect(100, 120, 300, 200), "hips": rect(100, 200, 300, 250), "belt": belt}, `[
		{"op": "add_bone", "name": "base", "from": [200, 260], "to": [200, 250]},
		{"op": "add_bone", "name": "hips", "parent": "base", "from": [200, 250], "to": [200, 200]},
		{"op": "add_bone", "name": "torso", "parent": "base", "from": [200, 200], "to": [200, 130]},
		{"op": "add_part", "name": "hips", "image": "hips.png", "bone": "hips"},
		{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"},
		{"op": "add_part", "name": "belt", "image": "belt.png", "bone": "hips"},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 2, "fps": 2},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"torso": {"translate": [0, 0]}}},
		{"op": "pose", "anim": "a", "frame": 1, "bones": {"torso": {"move": [0, -6]}}}]`)
	r := run(t, p, Options{Checks: []string{"gaps"}})
	f := find(r, "gaps", "hips / torso")
	if f == nil || f.Level != "warning" || f.Frames != "1" || !strings.Contains(f.Message, "a hole of up to 72 px²") {
		t.Fatalf("findings %+v", r.Findings)
	}
	if f.At == nil || math.Abs(f.At[0]-200) > 1 || math.Abs(f.At[1]-197) > 1 {
		t.Fatalf("hole at %v", f.At)
	}
	// Without the belt the whole seam opens.
	r = run(t, p, Options{Checks: []string{"gaps"}, Hidden: []string{"belt"}})
	if f := find(r, "gaps", "torso"); f == nil || !strings.Contains(f.Message, "the joint of torso with hips opens: the background shows through, up to 6.0 px (hips / torso)") {
		t.Fatalf("findings %+v", r.Findings)
	}

	// An open end of the seam with a bridge across it: a thin one shuts no hole in.
	for _, c := range []struct {
		bridge float64
		hole   bool
	}{{2, false}, {8, true}} {
		belt := func(x, y float64) float64 {
			return math.Max(rect(100, 185, 290-c.bridge, 215)(x, y), rect(300-c.bridge, 185, 300, 215)(x, y))
		}
		q, _ := build(t, map[string]shape{"torso": rect(100, 120, 304, 200), "hips": rect(100, 200, 304, 250), "belt": belt}, `[
			{"op": "add_bone", "name": "base", "from": [200, 260], "to": [200, 250]},
			{"op": "add_bone", "name": "hips", "parent": "base", "from": [200, 250], "to": [200, 200]},
			{"op": "add_bone", "name": "torso", "parent": "base", "from": [200, 200], "to": [200, 130]},
			{"op": "add_part", "name": "hips", "image": "hips.png", "bone": "hips"},
			{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"},
			{"op": "add_part", "name": "belt", "image": "belt.png", "bone": "hips"},
			{"op": "anim", "name": "a"},
			{"op": "clip", "anim": "a", "frames": 2, "fps": 2},
			{"op": "pose", "anim": "a", "frame": 0, "bones": {"torso": {"translate": [0, 0]}}},
			{"op": "pose", "anim": "a", "frame": 1, "bones": {"torso": {"move": [0, -6]}}}]`)
		r := run(t, q, Options{Checks: []string{"gaps"}})
		if f := find(r, "gaps", "hips / torso"); (f != nil) != c.hole {
			t.Fatalf("a bridge of %v px: %+v", c.bridge, r.Findings)
		}
	}

	// Looked at and allowed, it is left out, but counted, until it gets worse.
	q := try(t, p, art, `[{"op": "allow", "check": "gaps", "where": "hips / torso", "anim": "a", "up_to": 80, "why": "a slit in the cloth"}]`)
	if r := run(t, q, Options{Checks: []string{"gaps"}}); r.Warnings != 0 || r.Allowed != 1 || len(r.Findings) != 0 {
		t.Fatalf("allowed: %+v", r)
	}
	q = try(t, q, art, `[{"op": "pose", "anim": "a", "frame": 1, "bones": {"torso": {"move": [0, -9]}}}]`)
	if r := run(t, q, Options{Checks: []string{"gaps"}}); r.Warnings != 1 || r.Allowed != 0 {
		t.Fatalf("worse than allowed: %+v", r)
	}
	q = try(t, q, art, `[{"op": "allow", "check": "gaps", "where": "hips / torso", "anim": "a", "remove": true}]`)
	if len(q.Meta.Allow) != 0 {
		t.Fatalf("allow %+v", q.Meta.Allow)
	}
	for _, bad := range []struct{ op, msg string }{
		{`{"op": "allow", "check": "gap", "where": "x"}`, `check "gap": one of structure`},
		{`{"op": "allow", "check": "gaps"}`, "where"},
		{`{"op": "allow", "check": "gaps", "where": "x", "anim": "b"}`, `"b"`},
		{`{"op": "allow", "check": "gaps", "where": "x", "remove": true}`, "nothing is allowed"},
	} {
		if _, _, err := ops.Try(q, art, json.RawMessage(`[`+bad.op+`]`)); err == nil || !strings.Contains(err.Error(), bad.msg) {
			t.Fatalf("%s: error %v", bad.op, err)
		}
	}
}

// A hole that several seams run through is one hole.
func TestHoleInTwoSeams(t *testing.T) {
	belt := func(x, y float64) float64 {
		return math.Max(rect(100, 185, 194, 215)(x, y), rect(206, 185, 300, 215)(x, y))
	}
	p, _ := build(t, map[string]shape{"torso": rect(100, 120, 300, 200), "shirt": rect(150, 120, 300, 200), "hips": rect(100, 200, 300, 250), "belt": belt}, `[
		{"op": "add_bone", "name": "base", "from": [200, 260], "to": [200, 250]},
		{"op": "add_bone", "name": "hips", "parent": "base", "from": [200, 250], "to": [200, 200]},
		{"op": "add_bone", "name": "torso", "parent": "base", "from": [200, 200], "to": [200, 130]},
		{"op": "add_part", "name": "hips", "image": "hips.png", "bone": "hips"},
		{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"},
		{"op": "add_part", "name": "shirt", "image": "shirt.png", "bone": "torso"},
		{"op": "add_part", "name": "belt", "image": "belt.png", "bone": "hips"},
		{"op": "anim", "name": "a"},
		{"op": "clip", "anim": "a", "frames": 3, "fps": 3},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"torso": {"translate": [0, 0]}}},
		{"op": "pose", "anim": "a", "frame": 2, "bones": {"torso": {"move": [0, -6]}}}]`)
	r := run(t, p, Options{Checks: []string{"gaps"}})
	if r.Warnings != 1 || r.Findings[0].Where != "hips / torso" || !strings.Contains(r.Findings[0].Message, "a hole of up to 72 px² opens in the seam: the background shows through (hips / shirt too)") {
		t.Fatalf("findings %+v", r.Findings)
	}
}

// Seams are gathered by the holes they share in any frame; holes apart stay apart.
func TestTold(t *testing.T) {
	at := func(frame, a, b, x int) sight {
		return sight{frame, &opening{s: &seam{a: key{slot: a}, b: key{slot: b}}, spot: [2]int{x, 0}}}
	}
	first := told([]sight{at(0, 5, 6, 10), at(0, 3, 4, 10), at(1, 5, 6, 12), at(1, 1, 9, 12), at(1, 7, 8, 99), at(2, 7, 8, 10)})
	want := map[[2]int][2]int{{1, 9}: {1, 9}, {3, 4}: {1, 9}, {5, 6}: {1, 9}, {7, 8}: {7, 8}}
	if !maps.Equal(first, want) {
		t.Errorf("told %v, want %v", first, want)
	}
}

// A figure flung far off its canvas, or blown up, is named as such; the checks that would have to
// draw it are left out instead of filling the memory.
func TestRunaway(t *testing.T) {
	p, _ := build(t, map[string]shape{
		"torso": capsule(v(200, 240), v(200, 140), 40),
		"hand":  capsule(v(285, 130), v(340, 130), 14),
	}, `[`+armOps+`,
		{"op": "add_part", "name": "hand", "image": "hand.png", "bone": "forearm"},
		{"op": "anim", "name": "good"}, {"op": "anim", "name": "big"}, {"op": "anim", "name": "lost"},
		{"op": "pose", "anim": "good", "frame": 3, "bones": {"forearm": {"rotate": 20}}},
		{"op": "pose", "anim": "big", "frame": 0, "bones": {"torso": {"rotate": 0}}},
		{"op": "pose", "anim": "big", "frame": 4, "curve": "linear", "bones": {"torso": {"rotate": 5}}},
		{"op": "pose", "anim": "lost", "frame": 2, "bones": {"torso": {"rotate": 5}}}]`)
	fore := p.Sk.BoneIndex("forearm")
	p.Sk.Anim("big").BoneTimeline(fore, true).Ch[model.ChScale] = []model.Key{{Time: 0, V: []float64{1, 1}, Curve: model.CurveStepped}, {Time: 0.1, V: []float64{5000, 5000}}}
	for _, b := range []int{p.Sk.BoneIndex("torso"), p.Sk.BoneIndex("upper_arm"), fore} {
		p.Sk.Anim("lost").BoneTimeline(b, true).Ch[model.ChScale] = []model.Key{{Time: 0, V: []float64{1000, 1000}}}
	}
	r := run(t, p, Options{Checks: All[:8]})
	if f := find(r, "structure", "hand"); f == nil || f.Level != "error" || f.Anim != "big" || f.Frames != "3-4" || !strings.Contains(f.Message, "has run away; nothing else of this animation") {
		t.Errorf("a hand 5000 times its size: %+v", r.Findings)
	}
	lost := 0
	for _, f := range r.Findings {
		if f.Anim == "lost" {
			lost++
			if f.Check != "structure" || !strings.Contains(f.Message, "run away") {
				t.Errorf("lost: %+v", f)
			}
		}
	}
	if lost == 0 || r.OK {
		t.Errorf("findings %+v", r.Findings)
	}
	if _, _, _, _, err := JointRange(p, "forearm", 0, 0, nil, 0); err != nil {
		t.Errorf("the setup pose is fine, yet: %v", err)
	}
	// The setup pose itself.
	p.Sk.Bones[fore].ScaleX, p.Sk.Bones[fore].ScaleY = 9000, 9000
	r = run(t, p, Options{Checks: All[:8]})
	if len(r.Findings) != 1 || r.Findings[0].Anim != "" || !strings.Contains(r.Findings[0].Message, "nothing else could be checked") {
		t.Errorf("setup: %+v", r.Findings)
	}
	if _, _, _, _, err := JointRange(p, "upper_arm", 0, 0, nil, 0); err == nil || !strings.Contains(err.Error(), "run away") {
		t.Errorf("turning a joint of it: %v", err)
	}
}

// An allow that nothing is found for does nothing: it is named, once all it could be about was
// checked.
func TestIdleAllows(t *testing.T) {
	p, art := build(t, map[string]shape{"torso": capsule(v(200, 240), v(200, 140), 40), "head": capsule(v(200, 105), v(200, 70), 30)}, `[
		{"op": "add_bone", "name": "torso", "from": [200, 250], "to": [200, 120]},
		{"op": "add_bone", "name": "head", "parent": "torso", "from": [200, 120], "to": [200, 60]},
		{"op": "add_part", "name": "torso", "image": "torso.png", "bone": "torso"},
		{"op": "add_part", "name": "head", "image": "head.png", "bone": "head"},
		{"op": "anim", "name": "up"}, {"op": "clip", "anim": "up", "frames": 2, "fps": 2},
		{"op": "pose", "anim": "up", "frame": 1, "bones": {"head": {"move": [0, -60]}}},
		{"op": "anim", "name": "still"}, {"op": "clip", "anim": "still", "frames": 1, "fps": 2},
		{"op": "allow", "check": "gaps", "where": "head", "up_to": 10},
		{"op": "allow", "check": "gaps", "where": "head", "anim": "still"},
		{"op": "allow", "check": "gaps", "where": "head / torso"},
		{"op": "allow", "check": "reach", "where": "head"}]`)
	for _, c := range []struct {
		o    Options
		want string
	}{
		{Options{}, "gaps head in still; gaps head / torso; reach head"},
		{Options{Checks: []string{"gaps"}}, "gaps head in still; gaps head / torso"},
		{Options{Checks: []string{"gaps"}, Anims: []string{"still"}}, "gaps head in still"},
		{Options{Checks: []string{"gaps"}, Anims: []string{"up"}}, ""},
		{Options{Checks: []string{"gaps"}, Hidden: []string{"torso"}}, ""},
		{Options{Checks: []string{"mesh"}}, ""},
	} {
		if got := strings.Join(run(t, p, c.o).Idle, "; "); got != c.want {
			t.Errorf("%+v: %q, want %q", c.o, got, c.want)
		}
	}
	for _, where := range []string{"torso / head", "head", "torso/torso"} {
		try(t, p, art, `[{"op": "allow", "check": "gaps", "where": "`+where+`"}]`)
	}
	for where, hint := range map[string]string{"haed": `there is no "haed"; did you mean "head"?`, "head / arm": "there is no", "torso/head": "there is no"} {
		if _, _, err := ops.Try(p, art, json.RawMessage(`[{"op": "allow", "check": "gaps", "where": "`+where+`"}]`)); err == nil || !strings.Contains(err.Error(), hint) {
			t.Errorf("allow at %q: error %v", where, err)
		}
	}
	if _, _, err := ops.Try(p, art, json.RawMessage(`[{"op": "allow", "check": "gaps", "where": "head", "up_to": -1}]`)); err == nil || !strings.Contains(err.Error(), "up_to: -1 is below 0") {
		t.Errorf("error %v", err)
	}
}

// What the contract check finds in a clip as a whole has a place, so it can be allowed.
func TestPlacesOfTheContract(t *testing.T) {
	p, art := build(t, map[string]shape{"body": rect(150, 50, 250, 290)}, `[
		{"op": "add_bone", "name": "body", "from": [200, 290], "to": [200, 50]},
		{"op": "add_part", "name": "body", "image": "body.png", "bone": "body"},
		{"op": "anim", "name": "walk"}, {"op": "clip", "anim": "walk", "frames": 4, "fps": 10, "loop": true, "cell": 200, "feet": 190},
		{"op": "pose", "anim": "walk", "frame": 0, "bones": {"body": {"rotate": 0}}},
		{"op": "pose", "anim": "walk", "frame": 4, "bones": {"body": {"rotate": 30}}},
		{"op": "anim", "name": "still"}, {"op": "clip", "anim": "still", "frames": 9, "fps": 10, "loop": true},
		{"op": "pose", "anim": "still", "frame": 0, "bones": {"body": {"rotate": 0}}},
		{"op": "pose", "anim": "still", "frame": 2, "bones": {"body": {"rotate": 0.1}}},
		{"op": "anim", "name": "none"}]`)
	want := map[string]string{"walk clip cell": "cuts the figure", "walk clip loop": "does not close", "still clip end": "stands still", "none clip": "no clip contract"}
	r := run(t, p, Options{Checks: []string{"contract"}})
	got := map[string]string{}
	var allow []string
	for _, f := range r.Findings {
		got[f.Anim+" "+f.Where] = f.Message
		allow = append(allow, fmt.Sprintf(`{"op": "allow", "check": "contract", "anim": %q, "where": %q}`, f.Anim, f.Where))
	}
	for at, text := range want {
		if !strings.Contains(got[at], text) {
			t.Errorf("at %q: %q, want %q", at, got[at], text)
		}
	}
	if len(got) != len(want) {
		t.Errorf("findings %v", got)
	}
	if r := run(t, try(t, p, art, "["+strings.Join(allow, ", ")+"]"), Options{Checks: []string{"contract"}}); r.Warnings != 0 || r.Allowed != len(want) {
		t.Errorf("allowed %d: %+v", r.Allowed, r.Findings)
	}
	if _, _, err := ops.Try(p, art, json.RawMessage(`[{"op": "allow", "check": "gaps", "where": "clip cell"}]`)); err == nil {
		t.Error("gaps finds nothing at a cell")
	}
}
