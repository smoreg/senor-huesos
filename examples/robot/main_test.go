// SPDX-License-Identifier: MIT OR Apache-2.0

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/smoreg/senor-huesos/internal/tools"
)

// The example goes through as the README tells it: the rig and the walk come out with nothing for
// the checks to say, and the strip and the scene are written.
func TestRobot(t *testing.T) {
	dir := t.TempDir()
	if err := Write(dir); err != nil {
		t.Fatal(err)
	}
	e, err := tools.NewEnv(dir)
	if err != nil {
		t.Fatal(err)
	}
	do := func(tool, args string) map[string]any {
		t.Helper()
		a, err := tools.Find(tool).Run(e, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s %s: %v", tool, args, err)
		}
		var out map[string]any
		if err := json.Unmarshal(a.JSON(false), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	do("new", `{"project": "robot", "canvas": [600, 800], "root": [300, 740]}`)
	do("edit", `{"project": "robot", "ops_file": "rig.json"}`)
	do("edit", `{"project": "robot", "ops_file": "walk.json"}`)
	c := do("check", `{"project": "robot"}`)["report"].(map[string]any)
	if c["errors"] != 0.0 || c["warnings"] != 0.0 {
		t.Errorf("checks: %v", c)
	}
	do("export", `{"project": "robot", "target": "strip"}`)
	do("export", `{"project": "robot", "target": "godot_scene", "res": "res://robot"}`)
	for _, f := range []string{"strip/walk.png", "strip/walk.json", "godot_scene/robot.tscn"} {
		if _, err := os.Stat(filepath.Join(dir, "robot", "out", filepath.FromSlash(f))); err != nil {
			t.Error(err)
		}
	}
}
