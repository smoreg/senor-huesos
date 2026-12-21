// SPDX-License-Identifier: MIT OR Apache-2.0

package project

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/smoreg/senor-huesos/internal/model"
)

func TestHistoryKeepsEveryStep(t *testing.T) {
	dir := t.TempDir()
	sk := model.New()
	sk.Bones = append(sk.Bones, &model.Bone{Name: "arm", Parent: 0, Length: 10, ScaleX: 1, ScaleY: 1, Inherit: model.InheritNormal})
	p := &Project{Dir: dir, Sk: sk, Meta: &Meta{Format: 1, Canvas: [2]float64{100, 100}, Root: [2]float64{50, 90}}, cache: &imageCache{}}
	if n, err := p.Save("first", map[string]any{"op": "new"}); err != nil || n != 1 {
		t.Fatalf("first save: step %d, %v", n, err)
	}
	p.Sk.Bones[1].Rotation = 45
	if n, err := p.Save("rotate", nil); err != nil || n != 2 {
		t.Fatalf("second save: step %d, %v", n, err)
	}
	q, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if q.Sk.Bones[1].Rotation != 45 || q.Meta.Root != [2]float64{50, 90} {
		t.Fatalf("loaded %+v, meta %+v", q.Sk.Bones[1], q.Meta)
	}
	old, err := q.AtStep(1)
	if err != nil {
		t.Fatal(err)
	}
	if old.Sk.Bones[1].Rotation != 0 {
		t.Fatalf("step 1 has rotation %v", old.Sk.Bones[1].Rotation)
	}
	// Going back is a new step: step 2 stays.
	if n, err := old.Save("back to step 1", nil); err != nil || n != 3 {
		t.Fatalf("restore: step %d, %v", n, err)
	}
	h, err := q.History()
	if err != nil || len(h) != 3 || h[0].Label != "first" || string(h[0].Ops) != `{"op":"new"}` || h[2].Label != "back to step 1" {
		t.Fatalf("history %+v, %v", h, err)
	}
	if _, err := os.Stat(filepath.Join(dir, HistoryDir, "0002.json.gz")); err != nil {
		t.Fatal("step 2 is gone")
	}
	// The project files are canonical: saving again without changes writes the same bytes.
	a, _ := os.ReadFile(filepath.Join(dir, SkeletonFile))
	r, _ := Load(dir)
	if _, err := r.Save("same", nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, SkeletonFile))
	if string(a) != string(b) {
		t.Fatal("saving an unchanged project changed skeleton.json")
	}
}

// shows makes a project whose slots show pictures, each file holding the bytes given.
func shows(t *testing.T, dir string, pictures map[string]string) *Project {
	t.Helper()
	p, err := Create(dir, [2]float64{100, 100}, [2]float64{50, 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range SortedKeys(pictures) {
		p.Sk.Slots = append(p.Sk.Slots, &model.Slot{Name: name, Color: [4]float64{1, 1, 1, 1}, Attachment: name,
			Attachments: []*model.Attachment{{Name: name, Type: model.Region, ScaleX: 1, ScaleY: 1, Width: 8, Height: 8, Color: [4]float64{1, 1, 1, 1}}}})
		put(t, p.ImagePath(name), pictures[name])
	}
	if _, err := p.Save("parts", nil); err != nil {
		t.Fatal(err)
	}
	return p
}

func put(t *testing.T, path, data string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func holds(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%s holds %q, want %q (%v)", path, got, want, err)
	}
}

// goTo restores a step of the project as it lies on disk.
func goTo(t *testing.T, p *Project, n int) *Project {
	t.Helper()
	now, err := LoadWithin(p.Within, p.Dir)
	if err != nil {
		t.Fatal(err)
	}
	q, _, err := now.Restore(n, "back")
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// The pictures of parts and references are kept, whatever folder they lie in; files the project
// does not show are not.
func TestHistoryKeepsShownPictures(t *testing.T) {
	p := shows(t, filepath.Join(t.TempDir(), "p"), map[string]string{"arm": "a", "out/arm": "b"})
	p.Meta.Refs = map[string]*Ref{"pose": {Image: "refs/pose.png"}}
	for _, f := range []string{"refs/pose.png", "images/spare.png", "out/strip/walk.png", ".history/stray.png"} {
		put(t, filepath.Join(p.Dir, filepath.FromSlash(f)), f)
	}
	for images, want := range map[string][]string{
		"./images/": {"images/arm.png", "images/out/arm.png", "refs/pose.png"},
		"./":        {"refs/pose.png"}, // no arm.png there
	} {
		p.Sk.Images = images
		b := &batch{}
		pics, err := p.pictures(b)
		b.drop()
		if err != nil {
			t.Fatal(err)
		}
		if got := SortedKeys(pics); !slices.Equal(got, want) {
			t.Errorf("images %s: the history keeps %v, want %v", images, got, want)
		}
	}
}

// An images folder that is a link is read and written through it, so its pictures are kept too.
func TestLinkedImagesFolder(t *testing.T) {
	root := t.TempDir()
	art, dir := filepath.Join(root, "art"), filepath.Join(root, "p")
	os.MkdirAll(art, 0o755)
	os.MkdirAll(dir, 0o755)
	link(t, art, filepath.Join(dir, "images"))
	p := shows(t, dir, map[string]string{"arm": "old"}) // steps 1 and 2
	put(t, filepath.Join(art, "arm.png"), "new")
	goTo(t, p, 2) // 3: changed outside, 4: back
	holds(t, filepath.Join(art, "arm.png"), "old")
	goTo(t, p, 3)
	holds(t, filepath.Join(art, "arm.png"), "new")
}

func link(t *testing.T, to, at string) {
	t.Helper()
	if err := os.Symlink(to, at); err != nil {
		t.Skip("no links here:", err)
	}
}

// Going back replaces a picture that no part shows now: it is kept first.
func TestReplacedPictureIsKept(t *testing.T) {
	p := shows(t, filepath.Join(t.TempDir(), "p"), map[string]string{"arm": "old"}) // steps 1 and 2
	p.Sk.Slots = nil
	if _, err := p.Save("no arm", nil); err != nil { // 3
		t.Fatal(err)
	}
	arm := p.ImagePath("arm")
	put(t, arm, "drawn since")
	goTo(t, p, 2) // 4: changed outside, 5: back
	holds(t, arm, "old")
	goTo(t, p, 4)
	holds(t, arm, "drawn since")
	if h, err := p.History(); err != nil || len(h) != 6 || h[3].Label != "changed outside huesos" {
		t.Fatalf("history %+v, %v", h, err)
	}
}

// rewrite changes a step's file.
func rewrite(t *testing.T, p *Project, n int, change func(s map[string]any)) {
	t.Helper()
	path := filepath.Join(p.historyDir(), stepName(n))
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.NewDecoder(zr).Decode(&s); err != nil {
		t.Fatal(err)
	}
	f.Close()
	change(s)
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	json.NewEncoder(zw).Encode(s)
	zw.Close()
	put(t, path, b.String())
}

// Where the history cannot bring pictures back, it says so instead of passing over it.
func TestPicturesItCannotBringBack(t *testing.T) {
	p := shows(t, filepath.Join(t.TempDir(), "p"), map[string]string{"arm": "old"}) // steps 1 and 2
	arm := p.ImagePath("arm")
	if q := goTo(t, p, 2); len(q.Notes) != 0 { // 3
		t.Errorf("a whole step has notes: %q", q.Notes)
	}
	// A step an older huesos wrote lists no pictures. The first shows none, so nothing is amiss.
	for _, n := range []int{1, 2} {
		rewrite(t, p, n, func(s map[string]any) { delete(s, "pictures") })
	}
	put(t, arm, "new")
	if q := goTo(t, p, 2); len(q.Notes) != 2 || !strings.Contains(q.Notes[0], "step 2 is from before the history kept pictures") ||
		q.Notes[1] != "the files had been changed outside huesos: step 4 holds them as they were before this" {
		t.Errorf("notes %q", q.Notes)
	}
	holds(t, arm, "new")
	if q := goTo(t, p, 1); len(q.Notes) != 0 {
		t.Errorf("a step without pictures has notes: %q", q.Notes)
	}
	// The history's copy is gone, or damaged.
	for _, spoil := range []func(path string) error{
		func(path string) error { return os.WriteFile(path, []byte("ol"), 0o644) },
		os.Remove,
	} {
		if err := spoil(p.blob(hashOf([]byte("old")))); err != nil {
			t.Fatal(err)
		}
		if q := goTo(t, p, 3); len(q.Notes) != 1 || !strings.Contains(q.Notes[0], "images/arm.png") {
			t.Errorf("notes %q", q.Notes)
		}
		holds(t, arm, "new")
	}
}

// What cannot be read among the pictures stops neither an edit nor the history.
func TestUnreadablePictures(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions do not hold here")
	}
	p := shows(t, filepath.Join(t.TempDir(), "p"), map[string]string{"arm": "a", "leg": "b"})
	link(t, filepath.Join(p.Dir, "nowhere"), p.ImagePath("extra"))
	link(t, p.Dir, p.ImagePath("folder"))
	for _, name := range []string{"spare", "arm"} {
		put(t, p.ImagePath(name), name)
		if err := os.Chmod(p.ImagePath(name), 0); err != nil {
			t.Fatal(err)
		}
	}
	p.Meta.Feet = []string{"root"}
	if _, err := p.Save("feet", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Keep(); err != nil {
		t.Fatal(err)
	}
	// What cannot be read cannot be kept, so going back leaves it as it is.
	put(t, p.ImagePath("leg"), "new")
	q := goTo(t, p, 2)
	holds(t, p.ImagePath("leg"), "b")
	if len(q.Notes) != 2 || !strings.Contains(q.Notes[0], "images/arm.png") || !strings.Contains(q.Notes[1], "changed outside huesos") {
		t.Errorf("notes %q", q.Notes)
	}
	if err := os.Chmod(p.ImagePath("arm"), 0o644); err != nil {
		t.Fatal(err)
	}
	holds(t, p.ImagePath("arm"), "arm")
}

// A picture that is a link out of the root is not shown, and not copied into the history.
func TestPictureLinkOutside(t *testing.T) {
	base := t.TempDir()
	root, secret := filepath.Join(base, "root"), filepath.Join(base, "secret")
	p := shows(t, filepath.Join(root, "p"), map[string]string{"arm": "a"})
	put(t, secret, "secret")
	os.Remove(p.ImagePath("arm"))
	link(t, secret, p.ImagePath("arm"))
	q, err := LoadWithin(root, p.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Texture("arm"); err == nil || !strings.Contains(err.Error(), "outside the root") {
		t.Errorf("texture: %v", err)
	}
	if q.CheckPicture(q.ImagePath("arm")) == nil {
		t.Error("it has the picture")
	}
	q.Meta.Feet = []string{"root"}
	if _, err := q.Save("feet", nil); err != nil {
		t.Fatal(err)
	}
	if q.holds(hashOf([]byte("secret"))) {
		t.Error("the history copied a file from outside the root")
	}
	goTo(t, q, 2) // the link makes room for the picture; what it led to is left alone
	holds(t, p.ImagePath("arm"), "a")
	holds(t, secret, "secret")

	// Nor is anything written through a folder that leads out.
	os.RemoveAll(q.ImagesDir())
	link(t, base, q.ImagesDir())
	if err := q.WriteFile(q.ImagePath("new"), []byte("x")); err == nil || !strings.Contains(err.Error(), "outside the root") {
		t.Errorf("write: %v", err)
	}
}

// A process killed while it wrote leaves a temporary file: it is no project, and the next
// change clears it away once it is old. Another's file is left alone.
func TestLeftoversOfKilledProcesses(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "p")
	old := time.Now().Add(-2 * time.Hour)
	leave := func(rel string, at time.Time) string {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		put(t, path, "x")
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	gone := []string{leave(".history/.0001.json.gz.17.tmp", old)}
	p := shows(t, dir, map[string]string{"arm": "a"}) // the folder was vacant
	gone = append(gone, leave(".skeleton.json.17.tmp", old), leave(".huesos.json.18.tmp", old), leave("images/.arm.png.19.tmp", old),
		leave(".history/pictures/.ab.png.20.tmp", old))
	stay := []string{leave(".skeleton.json.21.tmp", time.Now()), leave(".notes.22.tmp", old), leave("images/arm.23.tmp", old)}
	if _, err := p.Save("again", nil); err != nil {
		t.Fatal(err)
	}
	for _, path := range gone {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s stayed", path)
		}
	}
	for _, path := range stay {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s went: %v", path, err)
		}
	}
}

// A project whose files do not open is brought back from its history, and what is replaced is
// kept there, for no step can hold it.
func TestBrokenFilesComeBack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "p")
	p := shows(t, dir, map[string]string{"arm": "a", "leg": "l"}) // steps 1 and 2
	skel, meta := filepath.Join(dir, SkeletonFile), filepath.Join(dir, MetaFile)
	good := map[string]string{}
	for _, f := range []string{skel, meta} {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		good[f] = string(data)
	}
	back := func(step int, names string) *Project {
		t.Helper()
		if _, err := Load(dir); err == nil {
			t.Fatal("it opens")
		}
		h := HistoryOf("", dir)
		if n := h.Newest(); n != step-1 {
			t.Fatalf("newest step %d, want %d", n, step-1)
		}
		q, n, err := h.Restore(2, "back")
		if err != nil || n != step {
			t.Fatalf("step %d, %v", n, err)
		}
		if notes := strings.Join(q.Notes, "; "); !strings.Contains(notes, names+" lies in") {
			t.Errorf("notes %q, want %s", notes, names)
		}
		holds(t, skel, good[skel])
		holds(t, meta, good[meta])
		holds(t, p.ImagePath("arm"), "a")
		return q
	}
	put(t, skel, `{"skeleton": {`)
	put(t, p.ImagePath("arm"), "painted")
	q := back(3, "skeleton.json, images/arm.png")
	holds(t, filepath.Join(dir, HistoryDir, "0003-replaced", SkeletonFile), `{"skeleton": {`)
	holds(t, filepath.Join(dir, HistoryDir, "0003-replaced", "images", "arm.png"), "painted")
	if _, err := os.Stat(filepath.Join(dir, HistoryDir, "0003-replaced", MetaFile)); err == nil {
		t.Error("a file the newest step holds was set aside")
	}
	if _, err := q.Save("on it goes", nil); err != nil { // step 4
		t.Error(err)
	}

	// Without a skeleton a change of huesos.json would be lost as silently.
	if err := os.Remove(skel); err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(good[meta], `"canvas"`, `"feet": ["root"], "canvas"`, 1)
	put(t, meta, changed)
	back(5, MetaFile)
	holds(t, filepath.Join(dir, HistoryDir, "0005-replaced", MetaFile), changed)

	// What cannot be read cannot be kept, so it is not replaced.
	if err := os.Remove(skel); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(skel, "file"), "x")
	h := HistoryOf("", dir)
	if n := h.Newest(); n != 0 {
		t.Errorf("newest %d over a folder", n)
	}
	if _, _, err := h.Restore(2, "back"); err == nil || h.LastStep() != 5 {
		t.Errorf("a folder was replaced: %v, step %d", err, h.LastStep())
	}
}

// Files that change while a project is brought back are not written over.
func TestBrokenFilesChangeMeanwhile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "p")
	shows(t, dir, map[string]string{"arm": "a"})
	skel := filepath.Join(dir, SkeletonFile)
	put(t, skel, "{")
	h := HistoryOf("", dir)
	q, err := h.AtStep(2)
	if err != nil {
		t.Fatal(err)
	}
	if q.seen, err = h.onDisk(); err != nil {
		t.Fatal(err)
	}
	put(t, skel, "{ mended by hand")
	if _, err := q.write(&batch{}, "back", nil, 2, false); err == nil || !strings.Contains(err.Error(), "changed on disk") {
		t.Errorf("error %v", err)
	}
	holds(t, skel, "{ mended by hand")
}

// A damaged step loses itself, not the rest of the history and not the project.
func TestDamagedStep(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "p")
	p := shows(t, dir, map[string]string{"arm": "a"})
	if _, err := p.Save("third", nil); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, HistoryDir, stepName(2)), "not gzip")
	h, err := p.History()
	if err != nil || len(h) != 3 || h[1].N != 2 || h[1].Lost == nil || h[0].Lost != nil || h[2].Label != "third" {
		t.Fatalf("history %+v, %v", h, err)
	}
	for n, want := range map[int]string{2: "step 2 is damaged", 9: "no history step 9"} {
		if _, err := p.AtStep(n); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("step %d: %v", n, err)
		}
	}
	goTo(t, p, 1) // step 4
	put(t, filepath.Join(dir, HistoryDir, stepName(4)), "")
	q, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if q.Shows(4) || q.Shows(3) || !q.Shows(1) {
		t.Errorf("it shows step 4: %v, 3: %v, 1: %v", q.Shows(4), q.Shows(3), q.Shows(1))
	}
	if n, err := q.Save("sixth", nil); err != nil || n != 6 {
		t.Fatalf("step %d, %v", n, err)
	}
	if h, err := q.History(); err != nil || len(h) != 6 || h[4].Label != "as found" || h[5].Label != "sixth" {
		t.Errorf("history %+v, %v", h, err)
	}
}

// A skeleton from elsewhere has no huesos.json and opens with a default one. Once there was one, a
// default would pass for it.
func TestLostMeta(t *testing.T) {
	dir := t.TempDir()
	p := shows(t, dir, map[string]string{"arm": "old"})
	meta := filepath.Join(dir, MetaFile)
	opens := func(what string, want bool) {
		t.Helper()
		if _, err := Load(dir); (err == nil) != want || err != nil && !strings.Contains(err.Error(), "huesos.json is gone from") {
			t.Errorf("%s: error %v", what, err)
		}
	}
	os.Remove(meta)
	opens("with a step that has it", false)
	newest := filepath.Join(dir, HistoryDir, stepName(p.LastStep()))
	packed, _ := os.ReadFile(newest)
	put(t, newest, "damaged")
	opens("with a damaged step", false)
	os.WriteFile(newest, packed, 0o644)
	os.Rename(filepath.Join(dir, HistoryDir), filepath.Join(dir, "elsewhere"))
	opens("without a history", true)
	q, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Keep(); err != nil { // a change that stops after this leaves such a step
		t.Fatal(err)
	}
	opens("with a step from before there was one", true)
}
