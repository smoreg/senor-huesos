// SPDX-License-Identifier: MIT OR Apache-2.0

// Package ops holds the edit operations. Points are canvas pixels (Y down) unless a field says
// otherwise; angles are degrees, positive counter-clockwise on screen; times are seconds, or
// frames of the animation's clip.
package ops

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"strings"
	"time"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/jsonx"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/project"
)

// Ctx is what operations work on.
type Ctx struct {
	P     *project.Project
	Root  string   // folder files may be read from (images, references); "" for no limit
	Notes []string // what operations report: shortages, warnings

	pending map[string]image.Image // files to write when the edit succeeds, by path
}

// put queues an image file to write when the edit succeeds.
func (c *Ctx) put(path string, img image.Image) {
	if c.pending == nil {
		c.pending = map[string]image.Image{}
	}
	c.pending[path] = img
}

// loadImage reads an image file, or the queued one for that path.
func (c *Ctx) loadImage(path string) (*image.NRGBA, error) {
	if img, ok := c.pending[path]; ok {
		return toNRGBA(img), nil
	}
	img, err := c.P.Picture(path)
	if err != nil {
		return nil, err
	}
	return toNRGBA(img), nil
}

// Result says what an edit did.
type Result struct {
	Step  int      `json:"step"`
	Ops   int      `json:"ops"`
	Notes []string `json:"notes,omitempty"`
	MS    int64    `json:"ms"`
}

// Edit applies a list of ops to a copy of the project. When every op succeeds and the rig is
// valid, it writes the new images and the project, as a new history step, and returns the
// edited project; otherwise nothing changes.
func Edit(p *project.Project, root string, raw json.RawMessage, label string) (*project.Project, *Result, error) {
	start := time.Now()
	work, c, kinds, err := prepare(p, root, raw)
	if err != nil {
		return nil, nil, err
	}
	work.SetPending(c.pending)
	if label == "" {
		label = strings.Join(kinds, ", ")
	}
	var ops any
	if err := json.Unmarshal(raw, &ops); err != nil {
		return nil, nil, err
	}
	step, err := work.Save(label, ops)
	if err != nil {
		return nil, nil, err
	}
	return work, &Result{Step: step, Ops: len(kinds), Notes: append(c.Notes, work.Notes...), MS: time.Since(start).Milliseconds()}, nil
}

// Try applies a list of ops to a copy of the project and returns the copy without saving
// anything: the pictures the ops would write stay in the copy's memory.
func Try(p *project.Project, root string, raw json.RawMessage) (*project.Project, *Result, error) {
	start := time.Now()
	work, c, kinds, err := prepare(p, root, raw)
	if err != nil {
		return nil, nil, err
	}
	work.SetPending(c.pending)
	return work, &Result{Ops: len(kinds), Notes: c.Notes, MS: time.Since(start).Milliseconds()}, nil
}

// prepare applies ops to a copy of the project and checks the result.
func prepare(p *project.Project, root string, raw json.RawMessage) (*project.Project, *Ctx, []string, error) {
	list, kinds, err := Parse(raw)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(list) == 0 {
		return nil, nil, nil, fmt.Errorf("no ops given")
	}
	work, err := p.Clone()
	if err != nil {
		return nil, nil, nil, err
	}
	c := &Ctx{P: work, Root: root}
	if err := Apply(c, list, kinds); err != nil {
		return nil, nil, nil, err
	}
	for _, a := range work.Sk.Anims {
		a.Prune()
	}
	c.dropLastCurves()
	if _, _, err := work.Encode(); err != nil {
		return nil, nil, nil, err
	}
	return work, c, kinds, nil
}

// dropLastCurves leaves out the curves that lead from a key to no other, and says so.
func (c *Ctx) dropLastCurves() {
	for _, a := range c.P.Sk.Anims {
		on := a.DropLastCurves(c.P.Sk)
		if len(on) == 0 {
			continue
		}
		more := ""
		if n := len(on) - 4; n > 0 {
			on, more = on[:4], fmt.Sprintf(" and %d more", n)
		}
		c.note("%s: the curve on the last key of %s%s was left out: a curve leads to the next key, and there is none yet", a.Name, strings.Join(on, ", "), more)
	}
}

func (c *Ctx) note(format string, a ...any) { c.Notes = append(c.Notes, fmt.Sprintf(format, a...)) }

// Op is one operation.
type Op interface{ apply(c *Ctx) error }

// Spec describes an operation for the help text.
type Spec struct {
	Name, Summary string
	Fields        []string // "name: what" lines
	new           func() Op
}

var registry = map[string]*Spec{}
var names []string

func register(s *Spec) {
	registry[s.Name] = s
	names = append(names, s.Name)
}

// Specs lists the operations in registration order.
func Specs() []*Spec {
	out := make([]*Spec, len(names))
	for i, n := range names {
		out[i] = registry[n]
	}
	return out
}

// Parse reads a list of operations: [{"op": "name", ...fields}].
func Parse(raw json.RawMessage) ([]Op, []string, error) {
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, nil, fmt.Errorf("ops: %w; give a list of objects, [{\"op\": ...}, ...]", jsonx.Explain(raw, &list, err))
	}
	var out []Op
	var kinds []string
	for i, r := range list {
		var head struct {
			Op string `json:"op"`
		}
		if err := json.Unmarshal(r, &head); err != nil || head.Op == "" {
			return nil, nil, fmt.Errorf("op %d: each op needs \"op\": one of %s", i+1, strings.Join(names, ", "))
		}
		s, ok := registry[head.Op]
		if !ok {
			return nil, nil, fmt.Errorf("op %d: unknown op %q%s; ops: %s", i+1, head.Op, suggest(head.Op, names), strings.Join(names, ", "))
		}
		op := s.new()
		// Strict: a misspelt field is an error, not silently ignored.
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(r, &fields)
		delete(fields, "op")
		clean, _ := json.Marshal(fields)
		d := json.NewDecoder(bytes.NewReader(clean))
		d.DisallowUnknownFields()
		if err := d.Decode(op); err != nil {
			return nil, nil, fmt.Errorf("op %d (%s): %w", i+1, head.Op, jsonx.Explain(clean, op, err))
		}
		out = append(out, op)
		kinds = append(kinds, head.Op)
	}
	return out, kinds, nil
}

// Apply runs the operations in order on c.P. It stops at the first error, saying which op.
func Apply(c *Ctx, list []Op, kinds []string) error {
	for i, op := range list {
		err := op.apply(c)
		if err == nil { // the next op counts on a sound rig
			err = c.P.Check()
		}
		if err != nil {
			return fmt.Errorf("op %d (%s): %w", i+1, kinds[i], err)
		}
	}
	return nil
}

// ---- helpers ------------------------------------------------------------------------------

// suggest returns "; did you mean X?" for the closest name, or "".
func suggest(name string, options []string) string {
	best, bd := "", 1<<30
	for _, o := range options {
		if d := lev(strings.ToLower(name), strings.ToLower(o)); d < bd {
			best, bd = o, d
		}
	}
	if best != "" && bd <= max(2, len(name)/3) {
		return fmt.Sprintf("; did you mean %q?", best)
	}
	return ""
}

func lev(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}

func boneNames(sk *model.Skeleton) []string {
	out := make([]string, len(sk.Bones))
	for i, b := range sk.Bones {
		out[i] = b.Name
	}
	return out
}

func slotNames(sk *model.Skeleton) []string {
	out := make([]string, len(sk.Slots))
	for i, s := range sk.Slots {
		out[i] = s.Name
	}
	return out
}

func (c *Ctx) bone(name string) (int, error) {
	if name == "" {
		return -1, fmt.Errorf("a bone name is needed")
	}
	i := c.P.Sk.BoneIndex(name)
	if i < 0 {
		return -1, fmt.Errorf("no bone %q%s", name, suggest(name, boneNames(c.P.Sk)))
	}
	return i, nil
}

func (c *Ctx) slot(name string) (int, error) {
	if name == "" {
		return -1, fmt.Errorf("a slot name is needed")
	}
	i := c.P.Sk.SlotIndex(name)
	if i < 0 {
		return -1, fmt.Errorf("no slot %q%s", name, suggest(name, slotNames(c.P.Sk)))
	}
	return i, nil
}

func (c *Ctx) anim(name string) (*model.Animation, error) {
	if name == "" {
		return nil, fmt.Errorf("an animation name is needed")
	}
	a := c.P.Sk.Anim(name)
	if a == nil {
		var all []string
		for _, x := range c.P.Sk.Anims {
			all = append(all, x.Name)
		}
		hint := "; there are none yet: add one with {\"op\": \"anim\", \"name\": ...}"
		if len(all) > 0 {
			hint = suggest(name, all) + "; animations: " + strings.Join(all, ", ")
		}
		return nil, fmt.Errorf("no animation %q%s", name, hint)
	}
	return a, nil
}

// Pt is a canvas point [x, y].
type Pt = geom.Pair

func (c *Ctx) world(p Pt) geom.Vec { return c.P.ToWorld(p) }

// When is a moment of an animation: seconds or a frame of its clip.
type When struct {
	Time  *float64 `json:"time,omitempty"`
	Frame *int     `json:"frame,omitempty"`
}

// timeOf is the time of a frame number of an animation: by its clip's frame times, else at the
// skeleton's frame rate.
func (c *Ctx) timeOf(anim string, f float64) float64 {
	if cl := c.P.Meta.Clips[anim]; cl != nil && cl.Check() == nil {
		return cl.TimeOf(f)
	}
	return project.RoundTime(f / c.P.FPS())
}

func (c *Ctx) at(anim string, w When) (float64, error) {
	t := 0.0
	switch {
	case w.Time != nil && w.Frame != nil:
		return 0, fmt.Errorf("give time or frame, not both")
	case w.Time != nil:
		if *w.Time < 0 {
			return 0, fmt.Errorf("time %v is negative", *w.Time)
		}
		t = *w.Time
	case w.Frame != nil:
		if *w.Frame < 0 {
			return 0, fmt.Errorf("frame %d is negative", *w.Frame)
		}
		t = c.timeOf(anim, float64(*w.Frame))
	default:
		return 0, fmt.Errorf("give time (seconds) or frame")
	}
	if t > model.MaxTime {
		return 0, fmt.Errorf("%g s in: an animation lasts at most %d s", t, model.MaxTime)
	}
	return t, nil
}

func roundTime(t float64) float64 { return math.Round(t*1e5) / 1e5 }

// CurveSpec is a curve as ops take it: "linear", "stepped", "ease", "ease-in", "ease-out" or
// [x1, y1, x2, y2].
type CurveSpec struct {
	set   bool
	curve model.Curve
}

func (cs *CurveSpec) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		switch s {
		case "linear":
			cs.curve = model.CurveLinear
		case "stepped", "step", "hold":
			cs.curve = model.CurveStepped
		case "ease", "ease-in-out":
			cs.curve = model.CurveEaseInOut.Clone()
		case "ease-in":
			cs.curve = model.CurveEaseIn.Clone()
		case "ease-out":
			cs.curve = model.CurveEaseOut.Clone()
		default:
			return fmt.Errorf("%.60q is not linear, stepped, ease, ease-in, ease-out or [x1, y1, x2, y2]", s)
		}
		cs.set = true
		return nil
	}
	var a []float64
	if err := json.Unmarshal(b, &a); err != nil || len(a) != 4 {
		return fmt.Errorf("%.60s is not linear, stepped, ease, ease-in, ease-out or [x1, y1, x2, y2]", b)
	}
	if a[0] < 0 || a[0] > 1 || a[2] < 0 || a[2] > 1 {
		return fmt.Errorf("%.60s: x1 and x2 must be within 0..1", b)
	}
	cs.curve = model.Curve{Kind: model.Bezier, B: [][4]float64{{a[0], a[1], a[2], a[3]}}}
	cs.set = true
	return nil
}

// setKey writes a key; an existing key keeps its curve unless one is given.
func setKey(keys []model.Key, t float64, v []float64, cs *CurveSpec) []model.Key {
	for i := range keys {
		if model.SameTime(keys[i].Time, t) {
			keys[i].V = v
			if cs != nil && cs.set {
				keys[i].Curve = cs.curve.Clone()
			}
			return keys
		}
	}
	k := model.Key{Time: t, V: v}
	if cs != nil && cs.set {
		k.Curve = cs.curve.Clone()
	}
	return model.SetKey(keys, k)
}
