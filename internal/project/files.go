// SPDX-License-Identifier: MIT OR Apache-2.0

package project

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

// InRoot resolves a path inside a root folder; a relative path is relative to it. It follows
// links, and refuses a path that leads outside.
func InRoot(root, path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("a path is needed")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if root, err = follow(root); err != nil {
		return "", err
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, abs)
	}
	in := func(path string) bool {
		rel, err := filepath.Rel(root, path)
		return err == nil && filepath.IsLocal(rel)
	}
	named := filepath.Clean(abs)
	if abs, err = follow(named); err != nil {
		return "", err
	}
	switch {
	case in(abs):
		return abs, nil
	case in(named):
		return "", fmt.Errorf("%s: a link in it leads outside the root %s", path, root)
	}
	return "", fmt.Errorf("%s is outside the root %s (--root sets it)", path, root)
}

// Inside resolves a path as InRoot does; with no root ("") there is no limit, and it stays as it
// is.
func Inside(root, path string) (string, error) {
	if root == "" {
		return path, nil
	}
	return InRoot(root, path)
}

// follow resolves the links of a path as far as it exists.
func follow(path string) (string, error) {
	at, rest := path, ""
	for {
		if real, err := filepath.EvalSymlinks(at); err == nil {
			return filepath.Join(real, rest), nil
		}
		// A link that leads nowhere yet would be followed when the file is made.
		if st, err := os.Lstat(at); err == nil && st.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%s is a broken link", at)
		}
		parent := filepath.Dir(at)
		if parent == at {
			return path, nil
		}
		at, rest = parent, filepath.Join(filepath.Base(at), rest)
	}
}

// local says whether a slash path of a project file stays inside the folder it is relative to.
func local(path string) bool { return filepath.IsLocal(filepath.FromSlash(path)) }

// Vacant refuses a folder that holds a project already. A history folder with nothing but
// the files of the lock, or of a process that was killed, holds none: a command took its turn
// there and made nothing.
func Vacant(dir string) error {
	for _, f := range []string{SkeletonFile, MetaFile} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return fmt.Errorf("%s already holds a project (it has %s)", dir, f)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, HistoryDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if e.Name() != LockFile && e.Name() != GateFile && !temporary.MatchString(e.Name()) {
			return fmt.Errorf("%s already holds a project (it has %s)", dir, HistoryDir)
		}
	}
	return nil
}

// ReadFile reads a file of the project. One that links lead out of Within is refused.
func (p *Project) ReadFile(path string) ([]byte, error) {
	path, err := Inside(p.Within, path)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// WriteFile writes a file of the project, or one made from it, as the function of that name
// does. A link in its place is replaced: what it led to is left alone.
func (p *Project) WriteFile(path string, data []byte) error {
	dir, err := Inside(p.Within, filepath.Dir(path))
	if err != nil {
		return err
	}
	return WriteFile(filepath.Join(dir, filepath.Base(path)), data)
}

// WriteNew writes a file, refusing to replace one that holds something else.
func (p *Project) WriteNew(path string, data []byte) error {
	old, err := p.ReadFile(path)
	switch {
	case err == nil && bytes.Equal(old, data):
		return nil
	case err == nil:
		return fmt.Errorf("%s exists and holds something else: it is not replaced", path)
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	return p.WriteFile(path, data)
}

// temporary is how WriteFile names the temporary files of a project's own files.
var temporary = regexp.MustCompile(`^\.(skeleton\.json|huesos\.json|pending\.json|[0-9]+\.json\.gz|.+\.png)\.[0-9]+\.tmp$`)

// abandoned is the age from which a temporary file belongs to a process that was killed.
const abandoned = time.Hour

// sweep removes the temporary files killed processes left in the project's folders.
func (p *Project) sweep() {
	for _, dir := range []string{p.Dir, p.ImagesDir(), filepath.Join(p.Dir, refsDir), p.historyDir(), filepath.Join(p.historyDir(), picturesDir)} {
		dir, err := Inside(p.Within, dir)
		if err != nil {
			continue
		}
		entries, _ := os.ReadDir(dir) // there is nothing to sweep in a folder that does not open
		for _, e := range entries {
			if !e.Type().IsRegular() || !temporary.MatchString(e.Name()) {
				continue
			}
			if st, err := e.Info(); err == nil && time.Since(st.ModTime()) > abandoned {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
}

// WriteFile writes a file through a temporary file of its own and a rename, so a crash leaves
// the old file and two writers never share a temporary one.
func WriteFile(path string, data []byte) error {
	tmp, err := stage(path, data)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return unwritten(path, err)
	}
	return nil
}

// stage writes what a file will hold to a temporary file beside it, and returns its name.
func stage(path string, data []byte) (string, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return "", unwritten(path, err)
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, 0o644)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", unwritten(path, err)
	}
	return tmp, nil
}

// unwritten says which file could not be written: the system names its temporary one.
func unwritten(path string, err error) error {
	var pe *os.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		err = pe.Err
	case errors.As(err, &le):
		err = le.Err
	}
	return fmt.Errorf("%s cannot be written: %w", path, err)
}

// batch writes files of a project together, all of them or none: each goes to a temporary file
// first, where a full disk or a closed folder stops it, and only then all are moved into place.
// Finish does the rest of the move when the process is killed on the way.
type batch struct {
	within, dir string // dir: the project's folder
	files       []staged
	data        map[string][]byte // what it will write, by path
}

type staged struct {
	tmp, path string
	name      string // of tmp: a slash path in the project's folder
}

// pendingFile, in the history folder, lists the temporary files that are being moved into place.
const pendingFile = "pending.json"

// rename is os.Rename; a test cuts a change off there.
var rename = os.Rename

// put adds a file. A link in its place will be replaced, as WriteFile of the project does.
func (b *batch) put(path string, data []byte) error {
	dir, err := Inside(b.within, filepath.Dir(path))
	if err != nil {
		return err
	}
	to := filepath.Join(dir, filepath.Base(path))
	tmp, err := stage(to, data)
	if err != nil {
		return err
	}
	if b.data == nil {
		b.data = map[string][]byte{}
	}
	f := staged{tmp: tmp, path: to}
	b.files, b.data[path] = append(b.files, f), data
	if b.dir != "" {
		in, err := filepath.Rel(b.dir, filepath.Dir(path))
		if err != nil {
			return err
		}
		b.files[len(b.files)-1].name = filepath.ToSlash(filepath.Join(in, filepath.Base(tmp)))
	}
	return nil
}

// announce writes down which files are about to move, and returns where.
func (b *batch) announce() (string, error) {
	if b.dir == "" {
		return "", nil
	}
	var names []string
	for _, f := range b.files {
		names = append(names, f.name)
	}
	data, err := json.Marshal(names)
	if err != nil {
		return "", err
	}
	dir, err := Inside(b.within, filepath.Join(b.dir, HistoryDir))
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, pendingFile)
	return path, WriteFile(path, data)
}

// Finish moves the rest of a change into place whose process was killed while it did that: all of
// it had been written by then. The caller holds the project's lock.
func Finish(within, dir string) error {
	p := &Project{Dir: dir, Within: within}
	list := filepath.Join(p.historyDir(), pendingFile)
	data, err := p.ReadFile(list)
	if err != nil {
		return nil // there is none
	}
	var names []string
	_ = json.Unmarshal(data, &names) // it was written whole
	for _, name := range names {
		path := filepath.Join(dir, filepath.FromSlash(name))
		what := temporary.FindStringSubmatch(filepath.Base(path))
		if what == nil || !local(name) {
			continue
		}
		in, err := Inside(within, filepath.Dir(path))
		if err != nil {
			return err
		}
		to := filepath.Join(in, what[1])
		if err := rename(filepath.Join(in, filepath.Base(path)), to); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("the change before this was cut off and cannot be finished: %w", unwritten(to, err))
		}
	}
	_ = os.Remove(list)
	return nil
}

// commit moves the files into place in the order they were put. When one does not move, those
// before it are put back.
func (b *batch) commit() error {
	list, err := b.announce()
	if err != nil {
		return err
	}
	defer os.Remove(list)
	var undo []func() error
	for _, f := range b.files {
		back := before(f.path)
		if err := rename(f.tmp, f.path); err != nil {
			_ = os.Remove(list) // nobody is to go on with it
			err = unwritten(f.path, err)
			for _, u := range slices.Backward(undo) {
				if uerr := u(); uerr != nil {
					err = fmt.Errorf("%w; and what was there before it could not be put back: %w", err, uerr)
				}
			}
			return err
		}
		undo = append(undo, back)
	}
	b.files = nil
	return nil
}

// before returns what puts a path back as it is now.
func before(path string) func() error {
	if to, err := os.Readlink(path); err == nil {
		return func() error { return errors.Join(os.Remove(path), os.Symlink(to, path)) }
	}
	old, err := os.ReadFile(path)
	if err != nil { // there is none
		return func() error { return os.Remove(path) }
	}
	return func() error { return WriteFile(path, old) }
}

// drop removes the temporary files of a batch that was not committed.
func (b *batch) drop() {
	for _, f := range b.files {
		_ = os.Remove(f.tmp)
	}
}

// contents are the bytes of a project's two files (nil: no such file).
type contents struct{ skel, meta []byte }

func (c *contents) same(o *contents) bool {
	return bytes.Equal(c.skel, o.skel) && bytes.Equal(c.meta, o.meta)
}

// onDisk reads the project's files as they are now.
func (p *Project) onDisk() (*contents, error) {
	read := func(name string) ([]byte, error) {
		data, err := p.ReadFile(filepath.Join(p.Dir, name))
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return data, err
	}
	skel, err := read(SkeletonFile)
	if err != nil {
		return nil, err
	}
	meta, err := read(MetaFile)
	if err != nil {
		return nil, err
	}
	return &contents{skel, meta}, nil
}
