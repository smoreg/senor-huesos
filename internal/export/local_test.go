// SPDX-License-Identifier: MIT OR Apache-2.0

package export

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/smoreg/senor-huesos/internal/project"
)

// TestLocalExport exports a project on disk: a strip of each animation, a Godot scene and the
// skeleton JSON, into HUESOS_EXPORT_OUT; with HUESOS_TSCN2SPINE it also reads the scene back
// and compares its poses. It runs where HUESOS_PROJECT names a project.
func TestLocalExport(t *testing.T) {
	dir, out := os.Getenv("HUESOS_PROJECT"), os.Getenv("HUESOS_EXPORT_OUT")
	if dir == "" || out == "" {
		t.Skip("HUESOS_PROJECT and HUESOS_EXPORT_OUT are not set")
	}
	p, err := project.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range p.Sk.Anims {
		res, err := Strip(p, Cells{Anim: a.Name}, filepath.Join(out, "strips"))
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("strip %s: %v %q", a.Name, res.Files, res.Notes)
	}
	os.WriteFile(filepath.Join(out, "project.godot"), nil, 0o644)
	res, err := GodotScene(p, Godot{Res: "res://rig"}, filepath.Join(out, "rig"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("scene: baked %q, lost %q, notes %q", res.Baked, res.Lost, res.Notes)
	if _, err := Spine(p, "", filepath.Join(out, "spine")); err != nil {
		t.Fatal(err)
	}
	if script := os.Getenv("HUESOS_TSCN2SPINE"); script != "" {
		for _, fps := range []float64{60} {
			godotPoses(t, p, script, fps, 0.5, 1)
		}
	}
}
