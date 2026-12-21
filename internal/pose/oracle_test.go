// SPDX-License-Identifier: MIT OR Apache-2.0

package pose_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/spine"
)

// rigbyDir finds a Rigby2D checkout for the differential tests: $RIGBY2D_DIR, or a sibling
// folder named rigby2d next to this repository.
func rigbyDir(t *testing.T) string {
	t.Helper()
	dirs := []string{os.Getenv("RIGBY2D_DIR"), filepath.Join("..", "..", "..", "rigby2d")}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(d, "src", "core", "pose.js")); err == nil {
			abs, _ := filepath.Abs(d)
			return abs
		}
	}
	t.Skip("no Rigby2D checkout (set RIGBY2D_DIR) for the differential test")
	return ""
}

type frame struct {
	T     float64        `json:"t"`
	World [][6]float64   `json:"world"`
	Order []int          `json:"order"`
	Att   []string       `json:"att"`
	Color [][4]float64   `json:"color"`
	Verts []oracleVertex `json:"verts"`
}

type oracleVertex struct {
	Slot int       `json:"slot"`
	Name string    `json:"name"`
	P    []float64 `json:"p"`
}

func runOracle(t *testing.T, file string, fps, maxFrames int) map[string][]frame {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	dir := rigbyDir(t)
	cmd := exec.Command("node", filepath.Join("testdata", "oracle.mjs"), dir, file, fmt.Sprint(fps), fmt.Sprint(maxFrames))
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("oracle: %v\n%s", err, errb.String())
	}
	var res struct {
		Anims map[string][]frame `json:"anims"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("oracle output: %v", err)
	}
	return res.Anims
}

func close(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol*math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
}

// compare checks our pose against an oracle frame and returns the first difference.
func compare(p *pose.Pose, f frame, tol float64) error {
	if len(f.World) != len(p.World) {
		return fmt.Errorf("%d bones, oracle %d", len(p.World), len(f.World))
	}
	for i, w := range p.World {
		got := [6]float64{w.A, w.B, w.C, w.D, w.TX, w.TY}
		for k := range got {
			if !close(got[k], f.World[i][k], tol) {
				return fmt.Errorf("bone %q world[%d] = %.9g, oracle %.9g", p.Sk.Bones[i].Name, k, got[k], f.World[i][k])
			}
		}
	}
	for i := range p.DrawOrder {
		if p.DrawOrder[i] != f.Order[i] {
			return fmt.Errorf("draw order %v, oracle %v", p.DrawOrder, f.Order)
		}
	}
	for i, a := range p.Attachment {
		if a != f.Att[i] {
			return fmt.Errorf("slot %d shows %q, oracle %q", i, a, f.Att[i])
		}
		for k := range 4 {
			if !close(p.Color[i][k], f.Color[i][k], tol) {
				return fmt.Errorf("slot %d colour %v, oracle %v", i, p.Color[i], f.Color[i])
			}
		}
	}
	ds := p.Drawables()
	if len(ds) != len(f.Verts) {
		return fmt.Errorf("%d drawables, oracle %d", len(ds), len(f.Verts))
	}
	for i, d := range ds {
		o := f.Verts[i]
		if d.Slot != o.Slot || d.Attachment.Name != o.Name || 2*len(d.Positions) != len(o.P) {
			return fmt.Errorf("drawable %d is %d/%s with %d vertices, oracle %d/%s with %d", i, d.Slot, d.Attachment.Name, len(d.Positions), o.Slot, o.Name, len(o.P)/2)
		}
		for k, v := range d.Positions {
			if !close(v.X, o.P[2*k], tol) || !close(v.Y, o.P[2*k+1], tol) {
				return fmt.Errorf("slot %d vertex %d = (%.9g, %.9g), oracle (%.9g, %.9g)", d.Slot, k, v.X, v.Y, o.P[2*k], o.P[2*k+1])
			}
		}
	}
	return nil
}

// checkAgainstOracle poses every animation of the file at the oracle's frame times.
func checkAgainstOracle(t *testing.T, file string, fps, maxFrames int) int {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	res, err := spine.Read(data)
	if err != nil {
		t.Fatal(err)
	}
	sk := res.Skeleton
	oracle := runOracle(t, file, fps, maxFrames)
	n := 0
	for name, frames := range oracle {
		var anim *model.Animation
		if name != "" {
			if anim = sk.Anim(name); anim == nil {
				t.Fatalf("oracle has animation %q, we do not", name)
			}
		}
		for _, f := range frames {
			p := pose.At(sk, anim, f.T)
			if err := compare(p, f, 1e-6); err != nil {
				t.Fatalf("%s: animation %q at %.4f s: %v", filepath.Base(file), name, f.T, err)
			}
			n++
		}
	}
	if len(oracle)-1 != len(sk.Anims) {
		t.Fatalf("oracle has %d animations, we have %d", len(oracle)-1, len(sk.Anims))
	}
	return n
}

func TestZooAgainstRigby(t *testing.T) {
	sk := zoo()
	if err := sk.Validate(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "zoo.json")
	data := spine.Write(sk, spine.Bounds{})
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	// The written file reads back to the same file.
	res, err := spine.Read(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Dropped) > 0 {
		t.Fatalf("dropped on reading our own file: %v", res.Dropped)
	}
	if again := spine.Write(res.Skeleton, spine.Bounds{}); !bytes.Equal(again, data) {
		t.Fatalf("write -> read -> write changed the file:\n%s", firstDiff(data, again))
	}
	n := checkAgainstOracle(t, file, 60, 1000)
	t.Logf("%d frames match Rigby2D", n)
}

// TestRigsAgainstRigby compares skeleton files of one's own, named by the patterns in
// $HUESOS_RIGS (a list like $PATH).
func TestRigsAgainstRigby(t *testing.T) {
	var files []string
	for _, p := range filepath.SplitList(os.Getenv("HUESOS_RIGS")) {
		more, err := filepath.Glob(p)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, more...)
	}
	if len(files) == 0 {
		t.Skip("set HUESOS_RIGS to skeleton files to compare")
	}
	for _, f := range files {
		n := checkAgainstOracle(t, f, 30, 200)
		t.Logf("%s: %d frames match", f, n)
	}
}

func firstDiff(a, b []byte) string {
	la, lb := bytes.Split(a, []byte("\n")), bytes.Split(b, []byte("\n"))
	for i := 0; i < len(la) && i < len(lb); i++ {
		if !bytes.Equal(la[i], lb[i]) {
			return fmt.Sprintf("line %d:\n- %s\n+ %s", i+1, la[i], lb[i])
		}
	}
	return fmt.Sprintf("lengths %d and %d lines", len(la), len(lb))
}
