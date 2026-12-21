// SPDX-License-Identifier: MIT OR Apache-2.0

package tools

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// What an agent may send and what a file may hold has no end. These tests spoil a few values of
// good input at random and look that every command still gives an answer or an error: it neither
// breaks off nor hangs. MANGLE=20000 tries more than the usual few hundred, MANGLE_SEED=50000
// starts from another seed.

func mangleSeeds(t *testing.T, usual int) []int {
	if n, err := strconv.Atoi(os.Getenv("MANGLE")); err == nil {
		usual = n
	} else if testing.Short() {
		usual /= 10
	}
	first, _ := strconv.Atoi(os.Getenv("MANGLE_SEED"))
	out := make([]int, usual)
	for i := range out {
		out[i] = first + i
	}
	return out
}

// node is a place in a JSON document: its value, and how to change it.
type node struct {
	v   any
	set func(any)
	del func()
}

func nodes(v any, out *[]node) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			*out = append(*out, node{x[k], func(n any) { x[k] = n }, func() { delete(x, k) }})
			nodes(x[k], out)
		}
	case []any:
		for i := range x {
			*out = append(*out, node{x[i], func(n any) { x[i] = n }, func() { x[i] = nil }})
			nodes(x[i], out)
		}
	}
}

func decode(t *testing.T, data []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// mangle spoils one to three values of a document. In a pair [document, donor] it spoils only the
// first, with values from both.
func mangle(r *rand.Rand, v any) any {
	for range 1 + r.IntN(3) {
		var own, all []node
		nodes(v, &all)
		own = all
		if pair, ok := v.([]any); ok && len(pair) == 2 {
			if _, ok := pair[0].(map[string]any); ok {
				own = nil
				nodes(pair[0], &own)
			}
		}
		if len(own) == 0 {
			return v
		}
		n, other := own[r.IntN(len(own))], all[r.IntN(len(all))]
		odd := []any{nil, true, false, "", "root", "../x", "a/b", "*", -1.0, 0.0, 1.0, 0.5, 2.0, 7.0, 1e-9, 1e5, 1e9, 1e18, 1e300, -1e300, []any{}, map[string]any{}, []any{1.0, 2.0}}
		switch r.IntN(6) {
		case 0:
			n.del()
		case 1, 2:
			n.set(odd[r.IntN(len(odd))])
		case 3: // a value from elsewhere, by a copy so that the document stays a tree
			data, _ := json.Marshal(other.v)
			var c any
			json.Unmarshal(data, &c)
			n.set(c)
		case 4: // the same kind of value, another one
			switch x := n.v.(type) {
			case float64:
				n.set(x * []float64{-1, 0, 10, 1000, 1e-3, 1e6}[r.IntN(6)])
			case string:
				for _, o := range all[r.IntN(len(all)):] {
					if s, ok := o.v.(string); ok && s != x {
						n.set(s)
						break
					}
				}
			case []any:
				n.set(append(x[:len(x):len(x)], x...))
			}
		case 5:
			if x, ok := n.v.([]any); ok && len(x) > 0 {
				n.set(x[:r.IntN(len(x))])
			} else {
				n.del()
			}
		}
	}
	return v
}

// survives runs a command and fails the test when it breaks off, takes too long or answers with
// something that is not JSON (a number that is none would do it).
func survives(t *testing.T, e *Env, tool string, args any) error {
	t.Helper()
	data, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		a, err := Find(tool).Run(e, data)
		if err == nil && !json.Valid(a.JSON(false)) {
			err = fmt.Errorf("%s broke off: the answer is not JSON: %.300s", tool, a.JSON(false))
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil && strings.Contains(err.Error(), "broke off") {
			t.Fatalf("%s: %v\n%s", tool, err, data)
		}
		return err
	case <-time.After(20 * time.Second):
		t.Fatalf("%s hangs on\n%.4000s", tool, data)
	}
	return nil
}

// looks runs every command that only reads, and the export of small cells.
func looks(t *testing.T, e *Env, project string) {
	t.Helper()
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"info", map[string]any{"what": "rig"}},
		{"info", map[string]any{"what": "pose", "anim": "swing", "frame": 1}},
		{"render", map[string]any{"size": 120, "overlays": []string{"bones", "joints", "mesh"}}},
		{"render", map[string]any{"size": 80, "anim": "swing", "sheet": true, "overlays": []string{"trail:forearm"}}},
		{"check", map[string]any{"checks": []string{"structure", "mesh", "reach", "jumps", "contract", "gaps", "feet", "grip", "limits", "ground"}}},
		{"export", map[string]any{"target": "strip", "anim": "swing", "cell": 60, "feet": 50, "scale": 0.1, "force": true}},
		{"export", map[string]any{"target": "godot_scene", "force": true}},
		{"export", map[string]any{"target": "spine", "force": true}},
	} {
		c.args["project"] = project
		survives(t, e, c.tool, c.args)
	}
}

func TestMangledFiles(t *testing.T) {
	e := hero(t)
	do(t, e, "edit", `{"project": "hero", "ops": [
		{"op": "add_bone", "name": "goal", "from": [350, 130], "to": [360, 130]},
		{"op": "ik", "name": "arm", "bones": ["upper_arm", "forearm"], "target": "goal"},
		{"op": "mesh", "slot": "upper", "weights": ["upper_arm", "forearm"]},
		{"op": "pose", "anim": "swing", "frame": 2, "curve": "ease", "bones": {"goal": {"move": [-20, 10]}}, "ik": {"arm": {"mix": 0.5}}, "slots": {"fore": {"show": "", "color": "ff0000ff"}}},
		{"op": "draw_order_key", "anim": "swing", "frame": 1, "slot": "fore", "before": "torso"},
		{"op": "event", "anim": "swing", "name": "hit", "frame": 2}, {"op": "feet", "bones": ["torso"]},
		{"op": "grip", "hand": "forearm", "item": "goal", "at": [350, 130]},
		{"op": "limit", "bone": "forearm", "of": "torso", "from": -150, "to": 150}, {"op": "ground", "y": 270}]}`)
	dir := filepath.Join(e.Root, "hero")
	for _, file := range []string{"skeleton.json", "huesos.json"} {
		good, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		read := 0
		seeds := mangleSeeds(t, 150)
		for _, seed := range seeds {
			r := rand.New(rand.NewPCG(uint64(seed), 1))
			bad, _ := json.Marshal(mangle(r, decode(t, good)))
			if err := os.WriteFile(filepath.Join(dir, file), bad, 0o644); err != nil {
				t.Fatal(err)
			}
			name := fmt.Sprintf("%s, seed %d", file, seed)
			t.Run(name, func(t *testing.T) {
				if survives(t, e, "info", map[string]any{"project": "hero"}) == nil {
					read++
					looks(t, e, "hero")
				}
			})
			if t.Failed() {
				t.Fatalf("%s: %.6000s", name, bad)
			}
		}
		t.Logf("%s: %d of %d spoiled files could be read", file, read, len(seeds))
		if read < len(seeds)/10 {
			t.Errorf("%s: the test proves little: hardly any spoiled file could be read", file)
		}
		if err := os.WriteFile(filepath.Join(dir, file), good, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Every op once, in a list that works.
const everyOp = `[
	{"op": "add_bone", "name": "goal", "parent": "torso", "from": [350, 130], "to": [360, 130]},
	{"op": "set_bone", "bone": "goal", "to": [365, 130]},
	{"op": "joint", "bone": "forearm", "at": [278, 131]},
	{"op": "add_part", "name": "pad", "image": "art/upper.png", "bone": "torso", "after": "upper"},
	{"op": "add_part", "name": "flat", "image": "art/upper.png", "slot": "pad"},
	{"op": "set_part", "slot": "pad", "bone": "upper_arm", "color": "ffcc88", "blend": "additive"},
	{"op": "mesh", "slot": "upper", "weights": ["upper_arm", "forearm"], "soft": 8, "spacing": 20},
	{"op": "weights", "slot": "upper", "bone": "upper_arm", "area": [[200, 100], [240, 100], [240, 150]], "feather": 4},
	{"op": "ik", "name": "arm", "bones": ["upper_arm", "forearm"], "target": "goal", "softness": 3},
	{"op": "draw_order", "slot": "pad", "before": "upper"},
	{"op": "feet", "bones": ["torso"]},
	{"op": "grip", "hand": "forearm", "item": "goal", "at": [350, 130]},
	{"op": "limit", "bone": "forearm", "of": "torso", "from": -150, "to": 150},
	{"op": "ground", "y": 270},
	{"op": "allow", "check": "gaps", "where": "upper / fore", "up_to": 40, "why": "square parts"},
	{"op": "pose", "anim": "swing", "frame": 1, "bones": {"torso": {"angle": 95, "move": [4, 0], "scale": [1.05, 1]}, "goal": {"at": [330, 120]}}, "ik": {"arm": {"mix": 0.5, "bend": "negative"}}, "slots": {"pad": {"show": "flat", "color": "ffffff80"}}, "curve": "ease"},
	{"op": "curve", "anim": "swing", "frame": 0, "curve": [0.2, 0, 0.6, 1], "bones": ["upper_arm"]},
	{"op": "copy_pose", "anim": "swing", "from_frame": 1, "to_frame": 2},
	{"op": "retime", "anim": "swing", "map": [[0, 0], [2, 1.5], [3, 3]]},
	{"op": "event", "anim": "swing", "name": "step", "frame": 1, "int": 3},
	{"op": "draw_order_key", "anim": "swing", "frame": 2, "slot": "fore", "before": "torso"},
	{"op": "smooth", "anim": "swing"},
	{"op": "stagger", "anim": "swing", "bones": ["torso", "goal"], "by": 0.3},
	{"op": "plant", "anim": "swing", "bone": "upper_arm", "by": "torso", "at": [282, 128], "from_frame": 1, "to_frame": 2},
	{"op": "settle", "anim": "swing", "by": "root", "slots": ["torso", "fore"], "lift": true},
	{"op": "anim", "name": "free", "from": "swing"},
	{"op": "ik", "name": "arm", "mix": 0.7},
	{"op": "delete_ik", "name": "arm"},
	{"op": "spring", "anim": "free", "bones": ["forearm"], "swings": 4},
	{"op": "ref", "name": "k", "image": "art/fore.png", "anim": "free", "frame": 2},
	{"op": "fit", "ref": "k", "bones": {"upper_arm": 6}, "move": {"torso": 4}, "hidden": ["torso"]},
	{"op": "pose", "anim": "free", "frame": 2, "bones": {"forearm": {"reach": [300, 60]}}},
	{"op": "delete_keys", "anim": "free", "frame": 2, "bones": ["forearm"]},
	{"op": "rename", "kind": "bone", "from": "goal", "to": "aim"},
	{"op": "add_part", "name": "spare", "image": "art/upper.png", "slot": "pad"},
	{"op": "delete_part", "slot": "pad", "attachment": "spare"},
	{"op": "clip", "anim": "free", "frames": 3, "durations": [0.1, 0.2, 0.1], "loop": true, "events": {"step": [1]}},
	{"op": "delete_part", "slot": "pad"},
	{"op": "grip", "hand": "forearm", "item": "aim", "remove": true},
	{"op": "delete_bone", "bone": "aim"}]`

func TestMangledOps(t *testing.T) {
	e := hero(t)
	good := decode(t, []byte(everyOp)).([]any)
	call := func(ops []any, picture bool) map[string]any {
		return map[string]any{"project": "hero", "ops": ops, "dry_run": true, "picture": picture}
	}
	if err := survives(t, e, "edit", call(good, false)); err != nil {
		t.Fatal(err)
	}
	name := func(op any) any { return op.(map[string]any)["op"] }
	worked := map[any]int{}
	tried := map[any]int{}
	for _, seed := range mangleSeeds(t, 1000) {
		r := rand.New(rand.NewPCG(uint64(seed), 2))
		k := seed % len(good) // the op to spoil; those before it stay good, so it is reached
		list := decode(t, []byte(everyOp)).([]any)
		what := name(list[k])
		var ops []any
		for i, op := range list {
			switch {
			case i == k:
				ops = append(ops, mangle(r, []any{op, decode(t, []byte(everyOp))}).([]any)[0])
			case name(op) != "fit": // slow, and no other op counts on it
				ops = append(ops, op)
			}
		}
		t.Run(fmt.Sprintf("seed %d, %v", seed, what), func(t *testing.T) {
			tried[what]++
			if survives(t, e, "edit", call(ops, seed%8 == 0)) == nil {
				worked[what]++
			}
		})
		if t.Failed() {
			return
		}
	}
	t.Logf("spoiled lists that still worked: %v of %v", worked, tried)
}
