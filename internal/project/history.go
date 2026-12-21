// SPDX-License-Identifier: MIT OR Apache-2.0

package project

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Step is a saved state of the project. History only grows: going back to an earlier state
// is a new step, so nothing is ever lost.
type Step struct {
	N     int             `json:"step"`
	Label string          `json:"label"`
	Time  string          `json:"time"`
	Ops   json.RawMessage `json:"ops,omitempty"`
	Back  int             `json:"back,omitempty"` // the step this one restores
	Lost  error           `json:"-"`              // why the step does not read: nothing but N is known of it
}

type stepFile struct {
	Step
	Skeleton json.RawMessage   `json:"skeleton"`
	Meta     json.RawMessage   `json:"meta"`
	Pictures map[string]string `json:"pictures"` // path in the project: SHA-256 of the file; null in a step from before they were kept
}

// picturesDir is the folder of the history that keeps every version of the project's
// pictures, named by their contents.
const picturesDir = "pictures"

// refsDir is the folder of reference drawings.
const refsDir = "refs"

// showsFiles lists the picture files the project shows, its parts and its references, as slash
// paths in its folder.
func (p *Project) showsFiles() []string {
	var out []string
	add := func(path string) {
		if rel, err := filepath.Rel(p.Dir, path); err == nil && filepath.IsLocal(rel) && !slices.Contains(out, filepath.ToSlash(rel)) {
			out = append(out, filepath.ToSlash(rel))
		}
	}
	for _, s := range p.Sk.Slots {
		for _, a := range s.Attachments {
			add(p.ImagePath(a.Image()))
		}
	}
	for _, name := range SortedKeys(p.Meta.Refs) {
		add(p.RefPath(p.Meta.Refs[name]))
	}
	return out
}

// pictures hashes the picture files the project shows, and those also names, as they are once b
// is written, and puts a copy of every version into the history, so that a step shows, and brings
// back, what it showed. A file that cannot be read is left out: the checks tell about it.
func (p *Project) pictures(b *batch, also ...string) (map[string]string, error) {
	out := map[string]string{}
	for _, rel := range append(p.showsFiles(), also...) {
		path := filepath.Join(p.Dir, filepath.FromSlash(rel))
		data, ok := b.data[path]
		if !ok {
			var err error
			if data, err = p.PictureData(path); err != nil {
				continue
			}
		}
		hash := hashOf(data)
		if blob := p.blob(hash); b.data[blob] == nil && !p.holds(hash) {
			if err := b.put(blob, data); err != nil {
				return nil, err
			}
		}
		out[rel] = hash
	}
	return out, nil
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// blob is the history's copy of a picture version.
func (p *Project) blob(hash string) string {
	return filepath.Join(p.historyDir(), picturesDir, hash+".png")
}

// holds says whether the history has a copy of a picture version.
func (p *Project) holds(hash string) bool {
	data, err := p.ReadFile(p.blob(hash))
	return err == nil && hashOf(data) == hash
}

// differ lists the pictures a step showed whose files hold something else now: the slash path
// in the project and the hash of what the step showed.
func (p *Project) differ(pics map[string]string) map[string]string {
	out := map[string]string{}
	for rel, hash := range pics {
		if !local(rel) {
			continue
		}
		if data, err := p.ReadFile(filepath.Join(p.Dir, filepath.FromSlash(rel))); err != nil || hashOf(data) != hash {
			out[rel] = hash
		}
	}
	return out
}

func (p *Project) historyDir() string { return filepath.Join(p.Dir, HistoryDir) }

func stepName(n int) string { return fmt.Sprintf("%04d.json.gz", n) }

// steps lists the step numbers on disk, in order.
func (p *Project) steps() ([]int, error) {
	entries, err := os.ReadDir(p.historyDir())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []int
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json.gz") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(name, ".json.gz"))
		if err == nil && n > 0 {
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out, nil
}

// record adds to b a step that holds these files, the pictures p shows and those also names.
func (p *Project) record(b *batch, label string, ops any, back int, files *contents, also ...string) (int, error) {
	pics, err := p.pictures(b, also...)
	if err != nil {
		return 0, err
	}
	steps, err := p.steps()
	if err != nil {
		return 0, err
	}
	n := 1
	if len(steps) > 0 {
		n = steps[len(steps)-1] + 1
	}
	var raw json.RawMessage
	if ops != nil {
		if raw, err = json.Marshal(ops); err != nil {
			return 0, err
		}
	}
	f := stepFile{Step: Step{N: n, Label: label, Time: time.Now().UTC().Format(time.RFC3339), Ops: raw, Back: back}, Skeleton: files.skel, Meta: files.meta, Pictures: pics}
	data, err := json.Marshal(f)
	if err != nil {
		return 0, err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		return 0, err
	}
	if err := zw.Close(); err != nil {
		return 0, err
	}
	return n, b.put(filepath.Join(p.historyDir(), stepName(n)), buf.Bytes())
}

func (p *Project) readStep(n int) (*stepFile, error) {
	packed, err := p.ReadFile(filepath.Join(p.historyDir(), stepName(n)))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("no history step %d", n)
	case err != nil:
		return nil, fmt.Errorf("history step %d does not read: %w", n, err)
	}
	var s stepFile
	data, err := unzip(packed)
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err != nil {
		return nil, fmt.Errorf("history step %d is damaged: %w", n, err)
	}
	return &s, nil
}

func unzip(data []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(zr)
}

// History lists the steps, oldest first (without their files), those that do not read too.
func (p *Project) History() ([]Step, error) {
	steps, err := p.steps()
	if err != nil {
		return nil, err
	}
	out := make([]Step, 0, len(steps))
	for _, n := range steps {
		s, err := p.readStep(n)
		if err != nil {
			s = &stepFile{Step: Step{N: n, Lost: err}}
		}
		out = append(out, s.Step)
	}
	return out, nil
}

// sameAs says whether the files, and the pictures a step showed, are what the step holds.
func (p *Project) sameAs(s *stepFile, now *contents) bool {
	return bytes.Equal(packed(now.skel), s.Skeleton) && bytes.Equal(packed(now.meta), s.Meta) && len(p.differ(s.Pictures)) == 0
}

// Shows says whether the project's files are what step n holds.
func (p *Project) Shows(n int) bool {
	s, err := p.readStep(n)
	if err != nil {
		return false
	}
	now, err := p.onDisk()
	return err == nil && p.sameAs(s, now)
}

// Keep records the project's files as a step when they are not what the newest step holds:
// someone changed them outside huesos. Going back would lose that otherwise. It returns a note
// about the step ("" when there was nothing to keep).
func (p *Project) Keep() (string, error) {
	now, err := p.onDisk()
	if err != nil {
		return "", err
	}
	return p.keep(now)
}

// note adds to the project's Notes ("" adds nothing).
func (p *Project) note(s string) {
	if s != "" {
		p.Notes = append(p.Notes, s)
	}
}

// keep records the files as found when they differ from the newest step: its skeleton, its
// meta or a picture it showed. So it does when the history holds no copy of a picture that is
// about to be replaced.
func (p *Project) keep(now *contents, replaced ...string) (string, error) {
	if now.skel == nil {
		return "", nil
	}
	steps, err := p.steps()
	if err != nil {
		return "", err
	}
	label, note := "as found", "the history did not have the files as they were before this: step %d holds them"
	if n := len(steps); n > 0 {
		last, err := p.readStep(steps[n-1])
		same := err == nil && p.sameAs(last, now)
		for _, rel := range replaced {
			same = same && p.unkept(rel) == nil
		}
		if same {
			return "", nil
		}
		if err == nil { // nobody knows what a damaged step held
			label, note = "changed outside huesos", "the files had been changed outside huesos: step %d holds them as they were before this"
		}
	}
	found, err := fromBytes(p.Dir, now.skel, now.meta)
	if err != nil {
		return "", err
	}
	found.Within = p.Within
	b := &batch{within: p.Within, dir: p.Dir}
	defer b.drop()
	n, err := found.record(b, label, nil, 0, now, replaced...)
	if err == nil {
		err = b.commit()
	}
	return fmt.Sprintf(note, n), err
}

// unkept reads a picture file, by its slash path in the project, that the history has no copy of
// (nil: it has one, or there is nothing to read).
func (p *Project) unkept(rel string) []byte {
	data, err := p.ReadFile(filepath.Join(p.Dir, filepath.FromSlash(rel)))
	if err != nil || p.holds(hashOf(data)) {
		return nil
	}
	return data
}

// setAside copies the files that are about to be replaced to a folder of the history, for they
// make no project that a step could hold. What the history has already is left out. It returns
// the folder and the files in it.
func (p *Project) setAside(now *contents, pictures []string) (string, []string, error) {
	last := &stepFile{}
	n := p.LastStep()
	if s, err := p.readStep(n); err == nil {
		last = s
	}
	dir := filepath.Join(p.historyDir(), fmt.Sprintf("%04d-replaced", n+1)) // the step that replaces them
	var names []string
	var err error
	put := func(rel string, data []byte) {
		if data != nil && err == nil {
			names = append(names, rel)
			err = p.WriteFile(filepath.Join(dir, filepath.FromSlash(rel)), data)
		}
	}
	if !bytes.Equal(packed(now.skel), last.Skeleton) {
		put(SkeletonFile, now.skel)
	}
	if !bytes.Equal(packed(now.meta), last.Meta) {
		put(MetaFile, now.meta)
	}
	for _, rel := range pictures {
		put(rel, p.unkept(rel))
	}
	return dir, names, err
}

// packed is a JSON file as a step stores it ("null" for none).
func packed(data []byte) []byte {
	out, err := json.Marshal(json.RawMessage(data))
	if err != nil {
		return data
	}
	return out
}

// LastStep is the number of the newest step (0 when there is no history).
func (p *Project) LastStep() int {
	steps, _ := p.steps()
	if len(steps) == 0 {
		return 0
	}
	return steps[len(steps)-1]
}

// HistoryOf opens the history of a project folder alone, for a project whose files do not open:
// its steps can be listed, read and restored, and nothing else.
func HistoryOf(within, dir string) *Project { return &Project{Dir: dir, Within: within} }

// Newest is the number of the newest step if Restore can bring a project back to it whose files do
// not open, else 0.
func (p *Project) Newest() int {
	if _, err := p.onDisk(); err != nil { // Restore replaces nothing it cannot read
		return 0
	}
	n := p.LastStep()
	if _, err := p.AtStep(n); err != nil {
		return 0
	}
	return n
}

// Restore saves the project as it was at step n as a new step, and returns it. What it replaces
// is kept as a step first: changes made outside huesos would be lost otherwise. Files that make
// no project are copied into the history instead.
func (p *Project) Restore(n int, label string) (*Project, int, error) {
	q, err := p.AtStep(n)
	if err != nil {
		return nil, 0, err
	}
	now, err := p.onDisk()
	if err != nil {
		return nil, 0, err
	}
	var replaced, stuck []string
	for _, rel := range SortedKeys(q.shown) {
		path := filepath.Join(p.Dir, filepath.FromSlash(rel))
		if _, err := p.ReadFile(path); err != nil {
			if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSymlink == 0 { // what cannot be kept is not replaced
				stuck = append(stuck, rel)
				continue
			}
		}
		replaced = append(replaced, rel)
	}
	if len(stuck) > 0 {
		q.note(fmt.Sprintf("these pictures cannot be read, so they were left as they are: %s", strings.Join(stuck, ", ")))
	}
	if p.Sk == nil { // opened by HistoryOf
		dir, names, err := p.setAside(now, replaced)
		if err != nil {
			return nil, 0, err
		}
		if len(names) > 0 {
			q.note(fmt.Sprintf("the files it replaced made no project, so no step holds them: %s lies in %s", strings.Join(names, ", "), dir))
		}
		q.seen = now
	} else {
		note, err := p.keep(now, replaced...)
		if err != nil {
			return nil, 0, err
		}
		q.note(note)
		if len(replaced) > 0 {
			p.LostPictures() // it reads them all: p goes on showing what it showed
		}
	}
	b := &batch{within: q.Within, dir: q.Dir}
	defer b.drop()
	for _, rel := range replaced { // the pictures as they were then
		path := filepath.Join(q.Dir, filepath.FromSlash(rel))
		data, err := q.PictureData(path)
		if err != nil {
			return nil, 0, err
		}
		if err := b.put(path, data); err != nil {
			return nil, 0, err
		}
	}
	q.shown = nil
	step, err := q.write(b, label, nil, n, false)
	if err != nil {
		return nil, 0, err
	}
	return q, step, nil
}

// AtStep returns the project as it was at step n (in memory, not saved). Its Notes tell which
// pictures are not as they were.
func (p *Project) AtStep(n int) (*Project, error) {
	s, err := p.readStep(n)
	if err != nil {
		return nil, err
	}
	meta := []byte(s.Meta)
	if string(meta) == "null" { // the project had no huesos.json then
		meta = nil
	}
	q, err := fromBytes(p.Dir, s.Skeleton, meta)
	if err != nil {
		return nil, err
	}
	q.Within, q.cache, q.seen = p.Within, p.cache, p.seen
	if s.Pictures == nil && len(q.showsFiles()) > 0 {
		q.note(fmt.Sprintf("step %d is from before the history kept pictures: they are as they are now, which need not be what it showed", n))
	}
	var lost []string
	q.shown = p.differ(s.Pictures)
	for _, rel := range SortedKeys(q.shown) {
		if !p.holds(q.shown[rel]) {
			lost = append(lost, rel)
			delete(q.shown, rel)
		}
	}
	if len(lost) > 0 {
		q.note(fmt.Sprintf("the history has lost what these pictures were at step %d, so they are as they are now: %s", n, strings.Join(lost, ", ")))
	}
	if len(q.shown) > 0 { // it draws the pictures it showed
		q.cache = &imageCache{}
	}
	return q, nil
}
