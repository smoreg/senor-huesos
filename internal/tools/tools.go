// SPDX-License-Identifier: MIT OR Apache-2.0

// Package tools holds huesos's seven commands, shared by the MCP server and the command line:
// info, new, edit, render, check, export and history. A command takes JSON arguments and
// answers with JSON data, the time each of its stages took, and pictures.
package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/smoreg/senor-huesos/internal/jsonx"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// Env is where the commands run: every file they read or write lies in Root.
type Env struct {
	Root string
}

// NewEnv makes an environment rooted at a folder.
func NewEnv(root string) (*Env, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("root %s is not a folder", root)
	}
	return &Env{Root: abs}, nil
}

// Path resolves a path inside the root: relative paths are relative to it.
func (e *Env) Path(p string) (string, error) { return project.InRoot(e.Root, p) }

// Rel writes a path relative to the root when it lies inside it.
func (e *Env) Rel(p string) string {
	if r, err := filepath.Rel(e.Root, p); err == nil && !strings.HasPrefix(r, "..") {
		return filepath.ToSlash(r)
	}
	return p
}

// Picture is a PNG picture of an answer.
type Picture struct {
	Name string // a file name, for the command line
	PNG  []byte
	W, H int
}

// Answer is a command's result.
type Answer struct {
	Data     any // JSON object
	Pictures []Picture
	MS       []Stage
}

// Stage is a timed stage of a command.
type Stage struct {
	Name string
	MS   int64
}

// JSON writes the data with the stage times added as "ms", compact or indented.
func (a *Answer) JSON(indent bool) []byte {
	data, err := json.Marshal(a.Data)
	if err != nil {
		data = []byte(fmt.Sprintf(`{"error": %q}`, err.Error()))
	}
	var ms bytes.Buffer
	ms.WriteString(`"ms":{`)
	for i, s := range a.MS {
		if i > 0 {
			ms.WriteByte(',')
		}
		fmt.Fprintf(&ms, "%q:%d", s.Name, s.MS)
	}
	ms.WriteByte('}')
	if n := len(data); n >= 2 && data[0] == '{' && data[n-1] == '}' {
		sep := ","
		if n == 2 {
			sep = ""
		}
		data = append(append(append(data[:n-1:n-1], sep...), ms.Bytes()...), '}')
	}
	if !indent {
		return data
	}
	var b bytes.Buffer
	if err := json.Indent(&b, data, "", "  "); err != nil {
		return data
	}
	return b.Bytes()
}

// Tool is a command.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage // JSON schema of the arguments
	fields      []string        // the arguments, in order
	run         func(c *call) (any, error)
}

// Fields lists the arguments in the order they are described.
func (t *Tool) Fields() []string { return t.fields }

var registry []*Tool

func register(t *Tool) {
	t.fields = schemaOrder[string(t.Schema)]
	registry = append(registry, t)
}

// schemaOrder remembers the order schema's lines were given in.
var schemaOrder = map[string][]string{}

// All lists the commands in order.
func All() []*Tool {
	order := map[string]int{"info": 0, "new": 1, "edit": 2, "render": 3, "check": 4, "export": 5, "history": 6}
	out := append([]*Tool(nil), registry...)
	sort.SliceStable(out, func(i, j int) bool { return order[out[i].Name] < order[out[j].Name] })
	return out
}

// Find returns the named command, or nil.
func Find(name string) *Tool {
	for _, t := range registry {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// Run runs the command with JSON arguments.
func (t *Tool) Run(e *Env, args json.RawMessage) (a *Answer, err error) {
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}
	c := &call{env: e, args: args, start: time.Now(), last: time.Now()}
	defer c.release()
	defer func() { // a server goes on with the next call
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "huesos %s %s: %v\n%s", t.Name, args, r, debug.Stack())
			what, _, _ := strings.Cut(fmt.Sprint(r), "\n")
			a, err = nil, fmt.Errorf("%s broke off: %s (a fault in huesos, not in the call); history tells whether the last edit was saved", t.Name, what)
		}
	}()
	data, err := t.run(c)
	if err != nil {
		return nil, err
	}
	c.lap("")
	c.ms = append(c.ms, Stage{"total", time.Since(c.start).Milliseconds()})
	return &Answer{Data: data, Pictures: c.pictures, MS: c.ms}, nil
}

// call is one run of a command.
type call struct {
	env      *Env
	args     json.RawMessage
	pictures []Picture
	ms       []Stage
	start    time.Time
	last     time.Time
	stage    string
	unlocks  []func() // the turns this call holds on projects
}

// lock takes the call's turn on a project folder until the call ends: alone to change it,
// shared to read it.
func (c *call) lock(dir string, change bool) error {
	for _, name := range []string{project.GateFile, project.LockFile} { // a link may lead out
		if _, err := c.env.Path(filepath.Join(dir, project.HistoryDir, name)); err != nil {
			return err
		}
	}
	unlock, err := project.Lock(dir, change)
	if err != nil {
		return err
	}
	c.unlocks = append(c.unlocks, unlock)
	return project.Finish(c.env.Root, dir)
}

// release ends the call's turns.
func (c *call) release() {
	for i := len(c.unlocks) - 1; i >= 0; i-- {
		c.unlocks[i]()
	}
	c.unlocks = nil
}

// lap closes the running stage and starts the named one ("" starts none).
func (c *call) lap(name string) {
	now := time.Now()
	if c.stage != "" {
		ms := now.Sub(c.last).Milliseconds()
		merged := false
		for i := range c.ms {
			if c.ms[i].Name == c.stage {
				c.ms[i].MS += ms
				merged = true
			}
		}
		if !merged {
			c.ms = append(c.ms, Stage{c.stage, ms})
		}
	}
	c.stage, c.last = name, now
}

// decode reads the arguments into v, refusing fields it does not know and numbers below 0: 0 is
// as good as none given, and a number below it would pass for that without a word.
func (c *call) decode(tool string, v any) error {
	d := json.NewDecoder(bytes.NewReader(c.args))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", tool, jsonx.Explain(c.args, v, err))
	}
	var args any
	d = json.NewDecoder(bytes.NewReader(c.args))
	d.UseNumber() // one too large for a float64 is for its field, or its op, to refuse
	if err := d.Decode(&args); err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	if at, n := below(args); at != "" {
		return fmt.Errorf("%s: %s: %s is below 0", tool, at, n)
	}
	return nil
}

// below finds a number below 0 among the fields of v and of the objects in it, and the way to it.
// Those in lists are points, which may lie off the canvas, and ops, which check their own.
func below(v any) (string, json.Number) {
	fields, _ := v.(map[string]any)
	for _, name := range project.SortedKeys(fields) {
		if n, ok := fields[name].(json.Number); ok {
			if x, _ := n.Float64(); x < 0 {
				return name, n
			}
		}
		if at, n := below(fields[name]); at != "" {
			return name + "." + at, n
		}
	}
	return "", ""
}

// unused refuses arguments that do nothing here, so nobody waits for their effect.
func unused(where string, given map[string]bool) error {
	var names []string
	for n, ok := range given {
		if ok {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	return fmt.Errorf("%s does not use %s", where, strings.Join(names, ", "))
}

// project loads the project at a path inside the root to read it.
func (c *call) project(path string) (*project.Project, error) { return c.open(path, false) }

// projectToChange loads the project to change it: other huesos processes wait until the call
// ends, so no two changes start from the same files.
func (c *call) projectToChange(path string) (*project.Project, error) { return c.open(path, true) }

func (c *call) open(path string, change bool) (*project.Project, error) {
	dir, err := c.enter(path, change)
	if err != nil {
		return nil, err
	}
	p, err := project.LoadWithin(c.env.Root, dir)
	if err != nil {
		return nil, c.wayBack(dir, err)
	}
	return p, nil
}

// enter takes the call's turn in a project folder and returns it.
func (c *call) enter(path string, change bool) (string, error) {
	c.lap("load")
	if path == "" {
		return "", fmt.Errorf("project is needed: the project folder")
	}
	dir, err := c.env.Path(path)
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(strings.ToLower(dir), ".json") { // the skeleton.json inside it
		dir = filepath.Dir(dir)
	}
	if project.Vacant(dir) == nil { // a turn there would leave a folder behind a mistyped name
		return "", fmt.Errorf("no project at %s: it has no %s", dir, project.SkeletonFile)
	}
	return dir, c.lock(dir, change)
}

// wayBack adds to the error of a project that does not open how to get it back, if its history
// can do that.
func (c *call) wayBack(dir string, err error) error {
	if n := project.HistoryOf(c.env.Root, dir).Newest(); n > 0 {
		return fmt.Errorf("%w; history action=goto step=%d brings back its newest step", err, n)
	}
	return err
}

// picture adds a canvas to the answer as a PNG.
func (c *call) picture(name string, cv *raster.Canvas) error {
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&b, cv.Image()); err != nil {
		return err
	}
	c.pictures = append(c.pictures, Picture{Name: name, PNG: b.Bytes(), W: cv.W, H: cv.H})
	return nil
}

// schema builds a JSON schema of an object from "name: type: description" lines; a type is
// string, number, integer, boolean, array (of anything), array:<type>, or object. Names ending
// in "!" are required.
func schema(lines ...string) json.RawMessage {
	props := map[string]any{}
	var order, required []string
	for _, l := range lines {
		parts := strings.SplitN(l, ": ", 3)
		name, typ, desc := parts[0], parts[1], ""
		if len(parts) == 3 {
			desc = parts[2]
		}
		if strings.HasSuffix(name, "!") {
			name = strings.TrimSuffix(name, "!")
			required = append(required, name)
		}
		p := map[string]any{}
		if item, ok := strings.CutPrefix(typ, "array:"); ok {
			p["type"] = "array"
			p["items"] = map[string]any{"type": item}
		} else if typ != "any" {
			p["type"] = typ
		}
		if desc != "" {
			p["description"] = desc
		}
		props[name] = p
		order = append(order, name)
	}
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	data, _ := json.Marshal(s)
	schemaOrder[string(data)] = order
	return data
}
