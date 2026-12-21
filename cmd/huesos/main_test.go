// SPDX-License-Identifier: MIT OR Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/tools"
)

func huesos(t *testing.T, in string, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := run(args, strings.NewReader(in), &out, &errOut)
	return out.String(), err
}

func TestCommandLine(t *testing.T) {
	root, pics := t.TempDir(), filepath.Join(t.TempDir(), "pics")
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for i := 2000; i < 6000; i++ {
		img.SetNRGBA(i%100, i/100, color.NRGBA{200, 100, 50, 255})
	}
	f, _ := os.Create(filepath.Join(root, "body.png"))
	png.Encode(f, img)
	f.Close()
	list := filepath.Join(root, "ops.json")
	os.WriteFile(list, []byte(`[{"op": "add_bone", "name": "body", "from": [50, 90], "to": [50, 20]}, {"op": "add_part", "name": "body", "image": "body.png", "bone": "body"}]`), 0o644)

	do := func(args ...string) map[string]any {
		t.Helper()
		out, err := huesos(t, "", append(args, "--root", root, "--out="+pics)...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return m
	}
	if m := do("new", "project=7", "canvas=100,100"); m["project"].(map[string]any)["project"] != "7" {
		t.Fatalf("new %v", m)
	}
	m := do("edit", "project=7", "ops=@"+list, "label=first")
	if m["step"] != 2.0 || len(m["pictures"].([]any)) != 1 {
		t.Fatalf("edit %v", m)
	}
	data, err := os.ReadFile(m["pictures"].([]any)[0].(string))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	do("render", `{"project": "7", "overlays": ["bones", "names"], "size": 200}`)
	do("render", "project=7", "overlays=bones,names", "size=200")

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"fly"}, `no command "fly"`},
		{[]string{"render", "project=7", "sise=3"}, `render has no field "sise"; its fields: project, anim`},
		{[]string{"render", "project=7", "project=8"}, "given twice"},
		{[]string{"render", "7"}, "neither a JSON object nor field=value"},
		{[]string{"render", "project=7", "size=big"}, "render: size should be a whole number, not a string"},
		{[]string{"info", "--root"}, "--root needs a folder"},
		{[]string{"mcp", "x"}, "mcp takes only --root"},
	} {
		if len(c.args) > 1 && c.args[1] != "--root" {
			c.args = append(c.args, "--root", root)
		}
		if _, err := huesos(t, "", c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: error %v, want %q", c.args, err, c.want)
		}
	}
}

// Without --out each call writes its pictures to a folder of its own: two at once are not mixed up.
func TestPicturesFolder(t *testing.T) {
	root, tmp := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", tmp) // os.TempDir reads this one on Unix
	t.Setenv("TMP", tmp)    // and this one on Windows
	project := []string{"--root", root, "project=p"}
	for _, args := range [][]string{{"new", "canvas=100,100"}, {"edit", `ops=[{"op": "add_bone", "name": "b", "from": [50, 90], "to": [50, 20]}]`}} {
		if _, err := huesos(t, "", append(args, project...)...); err != nil {
			t.Fatal(err)
		}
	}
	picture := func(size string) string {
		out, err := huesos(t, "", append([]string{"render", "overlays=bones", size}, project...)...)
		if err != nil {
			t.Fatal(err)
		}
		var m struct{ Pictures []string }
		if err := json.Unmarshal([]byte(out), &m); err != nil || len(m.Pictures) != 1 || !strings.HasPrefix(m.Pictures[0], tmp) {
			t.Fatalf("%v in %s", err, out)
		}
		return m.Pictures[0]
	}
	first := picture("size=64")
	was, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if second := picture("size=128"); second == first {
		t.Fatalf("both wrote %s", first)
	}
	if now, _ := os.ReadFile(first); !bytes.Equal(now, was) {
		t.Fatal("the second call replaced the picture of the first")
	}
}

func TestHelp(t *testing.T) {
	out, err := huesos(t, "")
	if err != nil || !strings.Contains(out, "huesos mcp") {
		t.Fatalf("%s, %v", out, err)
	}
	for _, name := range []string{"help", "version"} { // they have nothing of their own to tell
		if h, err := huesos(t, "", "help", name); err != nil || h != out {
			t.Errorf("help %s: %v\n%s", name, err, h)
		}
	}
	for _, c := range tools.All() {
		if !strings.Contains(out, "\n  "+c.Name+" ") {
			t.Errorf("help does not list %s", c.Name)
		}
		h, err := huesos(t, "", "help", c.Name)
		if err != nil {
			t.Fatal(err)
		}
		last := -1
		for _, f := range c.Fields() {
			i := strings.Index(h, "\n  "+f+" ")
			if i <= last {
				t.Errorf("help %s: %s is missing or out of order", c.Name, f)
			}
			last = i
		}
	}
	if _, err := huesos(t, "", "help", "fly"); err == nil {
		t.Error("help for no command")
	}
}

func TestServeMCP(t *testing.T) {
	out, err := huesos(t, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n", "mcp", "--root", t.TempDir())
	if err != nil || strings.TrimSpace(out) != `{"jsonrpc":"2.0","id":1,"result":{}}` {
		t.Fatalf("%q, %v", out, err)
	}
}

func TestValue(t *testing.T) {
	for _, c := range []struct{ typ, item, text, want string }{
		{"string", "", "walk", `"walk"`},
		{"string", "", "12", `"12"`},
		{"string", "", `"quoted"`, `"quoted"`},
		{"integer", "", "3", `3`},
		{"boolean", "", "true", `true`},
		{"integer", "", "three", `"three"`},
		{"array", "string", "a, b", `["a","b"]`},
		{"array", "string", "1,2", `["1","2"]`},
		{"array", "integer", "1,2", `[1,2]`},
		{"array", "integer", "4", `[4]`},
		{"array", "string", `["x"]`, `["x"]`},
		{"array", "string", "", `[]`},
		{"object", "", `{"bone": "arm"}`, `{"bone": "arm"}`},
	} {
		if got := string(value(c.typ, c.item, c.text)); got != c.want {
			t.Errorf("%s %s %q: %s, want %s", c.typ, c.item, c.text, got, c.want)
		}
	}
}
