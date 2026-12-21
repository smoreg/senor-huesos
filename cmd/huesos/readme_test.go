// SPDX-License-Identifier: MIT OR Apache-2.0

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/ops"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/tools"
)

func readme(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

// words splits a command as a shell does, as far as the README goes: spaces and single quotes.
func words(line string) []string {
	var out []string
	var w strings.Builder
	quoted, some := false, false
	for _, r := range line {
		switch {
		case r == '\'':
			quoted, some = !quoted, true
		case r == ' ' && !quoted:
			if some {
				out = append(out, w.String())
			}
			w.Reset()
			some = false
		default:
			w.WriteRune(r)
			some = true
		}
	}
	if some {
		out = append(out, w.String())
	}
	return out
}

// The commands of "Try it" work as written, one after another, and the warning the README shows
// is the one they give.
func TestReadmeCommands(t *testing.T) {
	_, try, ok := strings.Cut(readme(t), "## Try it")
	if !ok {
		t.Fatal("no Try it section")
	}
	try, _, _ = strings.Cut(try, "\n## ")
	demo := filepath.Join(t.TempDir(), "demo")
	if out, err := exec.Command("go", "run", "../../examples/robot", demo).CombinedOutput(); err != nil {
		t.Fatalf("robot: %v\n%s", err, out)
	}
	pics := t.TempDir()
	docs, err := filepath.Abs(filepath.Join("..", "..", "docs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(demo)
	n, last := 0, ""
	for _, line := range strings.Split(try, "\n") {
		if !strings.HasPrefix(line, "huesos ") {
			continue
		}
		var out, errOut bytes.Buffer
		if err := run(append(words(line)[1:], "--out", pics), nil, &out, &errOut); err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		n, last = n+1, out.String()
		if strings.HasPrefix(line, "huesos render ") {
			samePicture(t, filepath.Join(docs, "bones.png"), filepath.Join(pics, "render-render.png"))
		}
	}
	if n != 7 {
		t.Errorf("ran %d commands", n)
	}
	const says = `"message": "the target is up to 4 px out of reach (chain 233 px)"`
	if !strings.Contains(try, says) || !strings.Contains(last, says) {
		t.Errorf("the README's warning is not the answer's: %s", last)
	}
}

// samePicture fails when a picture of the docs is not what its command gives now: another size,
// or more than a hundredth of its pixels plainly other (a floating point hair apart is fine).
func samePicture(t *testing.T, doc, now string) {
	t.Helper()
	a, err := project.LoadPNG(doc)
	if err != nil {
		t.Fatal(err)
	}
	b, err := project.LoadPNG(now)
	if err != nil {
		t.Fatal(err)
	}
	if a.Bounds() != b.Bounds() {
		t.Fatalf("%s is %v, its command now gives %v: take the new picture", filepath.Base(doc), a.Bounds().Size(), b.Bounds().Size())
	}
	other, all := 0, 0
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y++ {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x++ {
			all++
			r0, g0, b0, a0 := a.At(x, y).RGBA()
			r1, g1, b1, a1 := b.At(x, y).RGBA()
			for _, d := range [4][2]uint32{{r0, r1}, {g0, g1}, {b0, b1}, {a0, a1}} {
				if max(d[0], d[1])-min(d[0], d[1]) > 16*257 {
					other++
					break
				}
			}
		}
	}
	if other*100 > all {
		t.Fatalf("%s: %d of %d px are not what its command gives now: take the new picture", filepath.Base(doc), other, all)
	}
}

// The tables name every command, op and check there is.
func TestReadmeTables(t *testing.T) {
	text := readme(t)
	section := func(title string) string {
		_, s, ok := strings.Cut(text, "\n## "+title+"\n")
		if !ok {
			t.Fatalf("no section %s", title)
		}
		s, _, _ = strings.Cut(s, "\n## ")
		return s
	}
	has := func(title, name string) {
		t.Helper()
		if !strings.Contains(section(title), "`"+name+"`") {
			t.Errorf("%s does not name %s", title, name)
		}
	}
	for _, c := range tools.All() {
		has("Commands", c.Name)
	}
	for _, o := range ops.Specs() {
		has("Ops", o.Name)
	}
	for _, c := range project.Checks {
		has("Checks", c)
	}
}
