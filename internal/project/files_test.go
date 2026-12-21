// SPDX-License-Identifier: MIT OR Apache-2.0

package project

import (
	"bytes"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"io/fs"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
)

func TestInRoot(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "root")
	os.MkdirAll(filepath.Join(root, "in"), 0o755)
	os.MkdirAll(filepath.Join(base, "root-other"), 0o755)
	link := func(to, at string) {
		if err := os.Symlink(to, filepath.Join(root, at)); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(root, "in"), "inner")
	link(base, "up")
	link(filepath.Join(base, "later"), "nowhere")
	for _, c := range []struct{ path, want string }{
		{"in/a.png", "in/a.png"},
		{"new/deep/a.png", "new/deep/a.png"},
		{".", "."},
		{"in/../b", "b"},
		{"inner/a.png", "in/a.png"},
		{filepath.Join(root, "in"), "in"},
		{"", "!a path is needed"},
		{"../root-other/a", "!is outside the root"},
		{filepath.Join(base, "root-other"), "!outside the root"},
		{"/etc/hosts", "!outside the root"},
		{"up/x", "!a link in it leads outside the root"},
		{"nowhere", "!broken link"},
		{"nowhere/x", "!broken link"},
	} {
		got, err := InRoot(root, c.path)
		if msg, bad := strings.CutPrefix(c.want, "!"); bad {
			if err == nil || !strings.Contains(err.Error(), msg) {
				t.Errorf("%q: %q, error %v, want %q", c.path, got, err, msg)
			}
			continue
		}
		if err != nil || got != filepath.Join(root, c.want) {
			t.Errorf("%q: %q, %v, want %s", c.path, got, err, c.want)
		}
	}
}

// Someone else's change on disk is neither overwritten nor lost.
func TestOutsideChanges(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "p")
	p, err := Create(dir, [2]float64{100, 100}, [2]float64{50, 90})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Create(dir, [2]float64{100, 100}, [2]float64{50, 90}); err == nil {
		t.Fatal("a project was made over another")
	}
	// Two sessions read step 1; the second to save must read again.
	a, _ := Load(dir)
	b, _ := Load(dir)
	a.Meta.Feet = []string{"root"}
	if n, err := a.Save("a", nil); err != nil || n != 2 {
		t.Fatalf("a: %d, %v", n, err)
	}
	if _, err := b.Save("b", nil); err == nil || !strings.Contains(err.Error(), "changed on disk") {
		t.Fatalf("b saved over a: %v", err)
	}
	if h, _ := p.History(); len(h) != 2 {
		t.Fatalf("history %+v", h)
	}
	// A hand edit becomes a step of its own before the next one.
	path := filepath.Join(dir, MetaFile)
	data, _ := os.ReadFile(path)
	if err := os.WriteFile(path, bytes.Replace(data, []byte("100"), []byte("120"), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, n, err := c.Restore(1, "back"); err != nil || n != 4 {
		t.Fatalf("restore: %d, %v", n, err)
	}
	h, err := c.History()
	if err != nil || len(h) != 4 || h[2].Label != "changed outside huesos" || h[3].Back != 1 {
		t.Fatalf("history %+v, %v", h, err)
	}
	if q, err := c.AtStep(3); err != nil || q.Meta.Canvas[0] != 120 {
		t.Fatalf("the hand edit is lost: %v", err)
	}
	// Nothing changed since: no step.
	c, _ = Load(dir)
	if _, err := c.Keep(); err != nil || c.LastStep() != 4 {
		t.Fatalf("keep: %v, step %d", err, c.LastStep())
	}
}

const arm = `{"skeleton": {"spine": "4.2.22", "images": "IMAGES"}, "bones": [{"name": "root"}, {"name": "arm", "parent": "root", "length": 40}],
	"slots": [{"name": "arm", "bone": "arm", "attachment": "arm"}],
	"skins": [{"name": "default", "attachments": {"arm": {"arm": {"path": "PATH", "width": 8, "height": 8}}}}]}`

// importInto reads a skeleton file within root and makes a project of it.
func importInto(root, dir, file string) (*Project, []string, error) {
	src, err := ReadSource(root, file)
	if err != nil {
		return nil, nil, err
	}
	return src.Import(filepath.Join(root, dir))
}

func TestImport(t *testing.T) {
	root := t.TempDir()
	art := filepath.Join(root, "art")
	os.MkdirAll(filepath.Join(art, "pics"), 0o755)
	var b bytes.Buffer
	png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 8, 8)))
	os.WriteFile(filepath.Join(art, "pics", "a.png"), b.Bytes(), 0o644)
	file := func(images, path string) string {
		f := filepath.Join(art, "arm.json")
		os.WriteFile(f, []byte(strings.NewReplacer("IMAGES", images, "PATH", path).Replace(arm)), 0o644)
		return f
	}
	p, missing, err := importInto(root, "p1", file("./pics/", "a"))
	if err != nil || len(missing) != 0 {
		t.Fatalf("missing %v, %v", missing, err)
	}
	if _, err := p.Texture("a"); err != nil || p.Sk.Images != "./images/" {
		t.Fatalf("images %q, %v", p.Sk.Images, err)
	}
	q, err := Load(p.Dir)
	if err != nil || q.Sk.BoneIndex("arm") != 1 || q.LastStep() != 1 {
		t.Fatalf("loaded %v", err)
	}
	if _, missing, err := importInto(root, "p2", file("./pics/", "gone")); err != nil || len(missing) != 1 {
		t.Fatalf("missing %v, %v", missing, err)
	}
	// One that is there and may not be read is named with the reason.
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere.png"), filepath.Join(art, "pics", "away.png")); err == nil {
		if _, missing, err := importInto(root, "p5", file("./pics/", "away")); err != nil || len(missing) != 1 || !strings.Contains(missing[0], "away: ") {
			t.Errorf("missing %q, %v", missing, err)
		}
	}
	for _, c := range []struct{ dir, images, path, want string }{
		{"p1", "./pics/", "a", "already holds a project"},
		{"p3", "../../", "a", "outside the root"},
		{"p3", "./pics/", "../../../a", "outside the images folder"},
	} {
		if _, _, err := importInto(root, c.dir, file(c.images, c.path)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: error %v", c, err)
		}
	}
	// A picture that is there already is not replaced.
	os.MkdirAll(filepath.Join(root, "p4", "images"), 0o755)
	os.WriteFile(filepath.Join(root, "p4", "images", "a.png"), []byte("mine"), 0o644)
	if _, _, err := importInto(root, "p4", file("./pics/", "a")); err == nil || !strings.Contains(err.Error(), "not replaced") {
		t.Errorf("replaced a picture: %v", err)
	}
}

func TestLoadRefusesPathsOutside(t *testing.T) {
	dir := t.TempDir()
	write := func(skel, meta string) error {
		os.WriteFile(filepath.Join(dir, SkeletonFile), []byte(skel), 0o644)
		os.WriteFile(filepath.Join(dir, MetaFile), []byte(meta), 0o644)
		_, err := Load(dir)
		return err
	}
	good := strings.NewReplacer("IMAGES", "./images/", "PATH", "a").Replace(arm)
	for _, c := range []struct{ skel, meta, want string }{
		{good, `{"canvas": [10, 10]}`, ""},
		{strings.NewReplacer("IMAGES", "../", "PATH", "a").Replace(arm), `{"canvas": [10, 10]}`, "outside the project"},
		{good, `{"canvas": [10, 10], "refs": {"r": {"image": "../r.png"}}}`, "inside the project folder"},
		{good, `{"canvas": [10, 10], "clips": {"a": null}}`, "clip a is empty"},
		{good, `{"canvas": [10]}`, "canvas: [10] is not two numbers"},
		{good, `{"canvas": [10, 10, 1]}`, "canvas: [10, 10, 1] is not two numbers"},
		{good, `{"canvas": [10, 40000]}`, "up to 32768 whole px"},
		{good, `{"canvas": [10, 10], "root": [0, 1e300]}`, "root: [0, 1e300]: a number in it is past"},
		{good, `{"canvas": [10, 10], "refs": {"r": {"image": "r.png", "scale": 1e9}}}`, "too far"},
		{good, `{"canvas": [10, 10], "refs": {"r": {"image": "r.png", "time": -1}}}`, "outside 0..3600"},
		{good, `{"canvas": [10, 10], "grips": [{"hand": "h", "item": "i", "point": [1e18, 0]}]}`, "grips[0].point: [1e18, 0]: a number in it is past"},
		// What this version does not know it would lose on saving.
		{good, `{"format": 1, "canvas": [10, 10]}`, ""},
		{good, `{"format": 99, "canvas": [10, 10], "parts": 3}`, "of format 99, and this version of huesos reads format 1"},
		{good, `{"format": "new", "canvas": [10, 10]}`, "format should be a whole number"},
		{good, `{"canvas": [10, 10], "pivot": 3}`, `"pivot"`},
		{good, `{"canvas": [10, 10], "clips": {"a": {"frames": 2, "fps": 8, "pingpong": true}}}`, `"pingpong"`},
		{good, `{"canvas": [10, 10]} {"canvas": [20, 20]}`, "more after its object"},
	} {
		err := write(c.skel, c.meta)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: error %v, want %q", c.meta, err, c.want)
		}
	}
}

// A picture's header may claim any size: it is read before the picture.
func TestHugePicture(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.png")
	var b bytes.Buffer
	png.Encode(&b, image.NewGray(image.Rect(0, 0, 3, 3)))
	data := b.Bytes()
	for i, v := range []byte{0, 1, 0, 0, 0, 1, 0, 0} { // 65536 x 65536, in the header after its 16 bytes
		data[16+i] = v
	}
	sum := crc32.ChecksumIEEE(data[12:29])
	data[29], data[30], data[31], data[32] = byte(sum>>24), byte(sum>>16), byte(sum>>8), byte(sum)
	os.WriteFile(path, data, 0o644)
	if _, err := LoadPNG(path); err == nil || !strings.Contains(err.Error(), "65536 x 65536 px: at most 64 million") {
		t.Fatalf("error %v", err)
	}
}

// Frames past the end of a clip last as long as its last one, however far past it they are.
func TestFramesPastTheEnd(t *testing.T) {
	c := &Clip{Frames: 3, Durations: []float64{0.1, 0.2, 0.3}}
	for f, want := range map[float64]float64{0: 0, 1: 0.1, 1.5: 0.2, 2: 0.3, 3: 0.6, 5: 1.2, 1e6: 299999.7} {
		if got := c.TimeOf(f); math.Abs(got-want) > 1e-5 {
			t.Errorf("frame %g starts at %g, want %g", f, got, want)
		}
	}
	if got := c.starts(); len(got) != 4 || got[1] != 0.1 || got[2] != 0.3 || got[3] != 0.6 {
		t.Errorf("starts %v", got)
	}
	if i := c.FrameAt(0.34); i != 2 {
		t.Errorf("0.34 s is at frame %d", i)
	}
	long := &Clip{Frames: model.MaxFrames, Durations: make([]float64, model.MaxFrames)}
	for i := range long.Durations {
		long.Durations[i] = 0.01
	}
	if err := long.Check(); err != nil {
		t.Fatal(err)
	}
	for i := range 200 { // once this went through all the frames for each
		if got := long.FrameAt(float64(i)); got != 100*i {
			t.Fatalf("%d s is at frame %d", i, got)
		}
	}
}

func TestClipLimits(t *testing.T) {
	good := Clip{Frames: 4, FPS: 12, Cell: 100, FeetY: 90, Scale: 1}
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for want, spoil := range map[string]func(c *Clip){
		"frames: give 1 to":     func(c *Clip) { c.Frames = 1e9 },
		"give fps above 0":      func(c *Clip) { c.FPS = 1e9 },
		"a cell is at most":     func(c *Clip) { c.Cell = 1e6 },
		"at most 1000":          func(c *Clip) { c.Scale = 1e9 },
		"last 1e+09 s togeth":   func(c *Clip) { c.Durations = []float64{1, 1, 1, 1e9 - 3} },
		"last 4e+09 s togeth":   func(c *Clip) { c.FPS = 1e-9 },
		"outside 0..3":          func(c *Clip) { c.Hit = []int{4} },
		"durations must be abo": func(c *Clip) { c.Durations = []float64{1, 0, 1, 1} },
	} {
		c := good
		spoil(&c)
		if err := c.Check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: error %v, want %q", c, err, want)
		}
	}
}

// A skeleton file whose setup pose no canvas holds is refused before anything is written.
func TestImportTooLarge(t *testing.T) {
	root := t.TempDir()
	f := filepath.Join(root, "arm.json")
	os.WriteFile(f, []byte(`{"skeleton": {"spine": "4.2"}, "bones": [{"name": "root"}, {"name": "far", "parent": "root", "x": 100000}]}`), 0o644)
	if _, _, err := importInto(root, "p", f); err == nil || !strings.Contains(err.Error(), "the setup pose is too large") {
		t.Fatalf("error %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "p")); err == nil {
		t.Error("a refused import left its folder")
	}
}

// The last key of an animation without a contract is its last frame, though key times are
// rounded: frame 4 of 30 a second lies at 0.13333 s, a little before 4/30.
func TestLastFrame(t *testing.T) {
	for _, fps := range []float64{12, 24, 25, 30, 60, 100, 1000} {
		for f := range 400 {
			sk := model.New()
			sk.FPS = fps
			a := &model.Animation{Name: "a"}
			a.BoneTimeline(0, true).Ch[model.ChRotate] = []model.Key{{Time: FrameTime(f, fps), V: []float64{1}}}
			p := &Project{Sk: sk, Meta: &Meta{}}
			if times, _ := p.FrameTimes(a); len(times) != f+1 || times[f] != FrameTime(f, fps) {
				t.Fatalf("%g fps, a key at frame %d: %d frames", fps, f, len(times))
			}
			// An event is a key too: the animation lasts up to it.
			a.Events = append(a.Events, model.EventKey{Time: FrameTime(f+3, fps), Name: "land"})
			if times, _ := p.FrameTimes(a); len(times) != f+4 {
				t.Fatalf("%g fps, an event at frame %d: %d frames", fps, f+3, len(times))
			}
		}
	}
}

// Files written together all change or none does: what stops one puts back those before it.
func TestAllOrNone(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	put(t, at("old"), "old")
	put(t, at("far"), "far")
	link(t, at("far"), at("link"))
	put(t, at("folder/in"), "in")
	write := func(last string) error {
		b := &batch{within: dir}
		defer b.drop()
		for _, name := range []string{"old", "new/deep", "link", last} {
			if err := b.put(at(name), []byte("now")); err != nil {
				return err
			}
		}
		return b.commit()
	}
	for _, last := range []string{"folder", "old/in"} { // one stops the move into place, one is stopped before it
		if err := write(last); err == nil || strings.Contains(err.Error(), ".tmp") {
			t.Fatalf("%s: error %v", last, err)
		}
		holds(t, at("old"), "old")
		holds(t, at("far"), "far")
		holds(t, at("folder/in"), "in")
		if to, err := os.Readlink(at("link")); err != nil || to != at("far") {
			t.Errorf("%s: the link leads to %q, %v", last, to, err)
		}
		if left, _ := filepath.Glob(at("new/*")); len(left) != 0 {
			t.Errorf("%s: left %v", last, left)
		}
		if left, _ := filepath.Glob(at(".*.tmp")); len(left) != 0 {
			t.Errorf("%s: left %v", last, left)
		}
	}
	if err := write("last"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"old", "new/deep", "link", "last"} {
		holds(t, at(name), "now")
	}
	holds(t, at("far"), "far")
	if st, err := os.Lstat(at("link")); err != nil || !st.Mode().IsRegular() {
		t.Errorf("the link is %v, %v", st, err)
	}
}

// A process killed while it moves the files of a change into place leaves the rest of that to the
// next command: the change is there whole, with its step.
func TestChangeCutOff(t *testing.T) {
	change := func(dir string) error {
		p, err := Load(dir)
		if err != nil {
			return err
		}
		p.Sk.Slots[0].Name = "hand"
		p.Meta.Canvas = geom.Pair{120, 130}
		p.SetPending(map[string]image.Image{p.ImagePath("arm"): image.NewNRGBA(image.Rect(0, 0, 8, 8))})
		_, err = p.Save("cut", nil)
		return err
	}
	if dir := os.Getenv("HUESOS_CUT"); dir != "" { // the process that is killed
		left, _ := strconv.Atoi(os.Getenv("HUESOS_CUT_AFTER"))
		rename = func(from, to string) error {
			if left--; left < 0 {
				os.Exit(9) // nothing is tidied up
			}
			return os.Rename(from, to)
		}
		if err := change(dir); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
	look := func(dir string) map[string]string { // every file but the locks; a step without its time
		out := map[string]string{}
		_ = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			rel, _ := filepath.Rel(dir, path)
			if err != nil || e.IsDir() || e.Name() == LockFile || e.Name() == GateFile {
				return err
			}
			data, _ := os.ReadFile(path)
			if strings.HasSuffix(rel, ".json.gz") {
				data, _ = unzip(data)
				data = regexp.MustCompile(`"time":"[^"]*"`).ReplaceAll(data, nil)
			}
			out[filepath.ToSlash(rel)] = string(data)
			return nil
		})
		return out
	}
	root := t.TempDir()
	shows(t, filepath.Join(root, "was"), map[string]string{"arm": "old"})
	was := look(filepath.Join(root, "was"))
	copyTo := func(name string) string {
		dir := filepath.Join(root, name)
		if err := os.CopyFS(dir, os.DirFS(filepath.Join(root, "was"))); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	whole := copyTo("whole")
	if err := change(whole); err != nil {
		t.Fatal(err)
	}
	want := look(whole)
	if len(want) < len(was)+2 {
		t.Fatalf("the change wrote %v", SortedKeys(want))
	}
	cut := 0
	for ; cut < 20; cut++ {
		dir := copyTo(fmt.Sprint("cut", cut))
		cmd := exec.Command(os.Args[0], "-test.run=^TestChangeCutOff$")
		cmd.Env = append(os.Environ(), "HUESOS_CUT="+dir, fmt.Sprint("HUESOS_CUT_AFTER=", cut))
		if err := cmd.Run(); err == nil {
			break // it had no more to move
		} else if cmd.ProcessState.ExitCode() != 9 {
			t.Fatalf("after %d: %v", cut, err)
		}
		if maps.Equal(look(dir), want) {
			t.Fatalf("after %d: nothing was cut off", cut)
		}
		if err := Finish("", dir); err != nil {
			t.Fatal(err)
		}
		if got := look(dir); !maps.Equal(got, want) {
			t.Errorf("cut off after %d files: left with %v, want %v", cut, SortedKeys(got), SortedKeys(want))
		}
	}
	if cut != 5 { // the picture, the two files, the history's copy of the picture and the step
		t.Errorf("the change moves %d files", cut)
	}

	// What the list names is moved only if huesos could have put it there.
	dir := copyTo("odd")
	put(t, filepath.Join(root, ".mine.png.1.tmp"), "outside")
	put(t, filepath.Join(dir, "notes.txt"), "mine")
	put(t, filepath.Join(dir, HistoryDir, pendingFile), `["../.mine.png.1.tmp", "notes.txt", ".skeleton.json.2.tmp", 7]`)
	before := look(dir)
	delete(before, HistoryDir+"/"+pendingFile)
	if err := Finish("", dir); err != nil {
		t.Fatal(err)
	}
	if got := look(dir); !maps.Equal(got, before) {
		t.Errorf("an odd list: %v, want %v", SortedKeys(got), SortedKeys(before))
	}
	holds(t, filepath.Join(root, ".mine.png.1.tmp"), "outside")
}
