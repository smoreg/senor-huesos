// SPDX-License-Identifier: MIT OR Apache-2.0

package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/smoreg/senor-huesos/internal/check"
	"github.com/smoreg/senor-huesos/internal/jsonx"
	"github.com/smoreg/senor-huesos/internal/ops"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

func init() {
	register(&Tool{
		Name: "edit",
		Description: "Apply a list of ops as one step of history: all or none. " +
			"Ops: " + opNames() + "; info what=ops explains their fields. Answers with what the ops noted, the checks and pictures: the changed animations' frames, " +
			"or the setup pose before and after.",
		Schema: schema(
			"project!: string: project folder",
			"ops: array:object: operations, in order: {op: name, ...fields}",
			"ops_file: string: JSON file with the list, instead of ops",
			"label: string: what the step is for, in history",
			"dry_run: boolean: show what the ops would do, save nothing",
			"checks: array:string: checks to run after (default all but feet and reference; [] for none)",
			"picture: boolean: false leaves the pictures out",
			"size: integer: longest side of a shot, px",
		),
		run: edit,
	})
}

// opNames lists the ops for the edit description.
func opNames() string {
	var names []string
	for _, o := range ops.Specs() {
		names = append(names, o.Name)
	}
	return strings.Join(names, ", ")
}

type editArgs struct {
	Project string          `json:"project"`
	Ops     json.RawMessage `json:"ops"`
	OpsFile string          `json:"ops_file"`
	Label   string          `json:"label"`
	DryRun  bool            `json:"dry_run"`
	Checks  *[]string       `json:"checks"`
	Picture *bool           `json:"picture"`
	Size    int             `json:"size"`
}

// list reads the operations from the arguments or the file they name.
func (a *editArgs) list(c *call) (json.RawMessage, error) {
	switch {
	case len(a.Ops) > 0 && a.OpsFile != "":
		return nil, fmt.Errorf("give ops or ops_file, not both")
	case a.OpsFile != "":
		path, err := c.env.Path(a.OpsFile)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if _, err := jsonx.Parse(data); err != nil {
			return nil, fmt.Errorf("%s: %w", a.OpsFile, err)
		}
		return data, nil
	case len(a.Ops) == 0:
		return nil, fmt.Errorf("ops are needed: a list of operations (info what=ops explains them)")
	}
	return a.Ops, nil
}

func edit(c *call) (any, error) {
	var a editArgs
	if err := c.decode("edit", &a); err != nil {
		return nil, err
	}
	load := c.projectToChange
	if a.DryRun {
		load = c.project
	}
	p, err := load(a.Project)
	if err != nil {
		return nil, err
	}
	raw, err := a.list(c)
	if err != nil {
		return nil, err
	}
	c.lap("edit")
	out := map[string]any{}
	var q *project.Project
	var res *ops.Result
	if a.DryRun {
		q, res, err = ops.Try(p, c.env.Root, raw)
		out["dry_run"] = "nothing was saved"
	} else if q, res, err = ops.Edit(p, c.env.Root, raw, a.Label); err == nil {
		out["step"] = res.Step
	}
	if err != nil {
		return nil, err
	}
	out["ops"] = res.Ops
	if len(res.Notes) > 0 {
		out["notes"] = res.Notes
	}
	touched := touchedAnims(q, raw)
	checks := check.Default
	if a.Checks != nil {
		checks = *a.Checks
	}
	if len(checks) > 0 {
		c.lap("check")
		rep, err := check.Run(q, check.Options{Checks: checks, Anims: touched})
		if err != nil {
			return nil, err
		}
		out["checks"] = brief(rep)
		if len(rep.Idle) > 0 && hasOp(raw, "allow") {
			out["notes"] = append(res.Notes, idleNote(rep))
		}
	}
	if a.Picture != nil && !*a.Picture {
		return out, nil
	}
	c.lap("draw")
	// Each fit beside its drawing, and each animation changed otherwise; else the setup pose.
	fits := fitted(raw)
	if len(fits) > 0 {
		touched = touchedAnims(q, raw, "fit", "anim", "clip")
	}
	if len(touched)+len(fits) == 0 {
		return out, changePicture(c, p, q, a.Size, out)
	}
	const most = 3
	var left []string
	for i, f := range fits {
		if i >= most {
			left = append(left, "fit "+f.Ref)
		} else if err := fitPicture(c, q, f, a.Size); err != nil {
			return nil, err
		}
	}
	for i, n := range touched {
		if len(fits)+i >= most {
			left = append(left, n)
		} else if err := animPicture(c, p, q, n, a.Size); err != nil {
			return nil, err
		}
	}
	if len(left) > 0 {
		out["not_drawn"] = left
	}
	return out, nil
}

// fitting is what a fit op compares: a reference, and the slots it does not have.
type fitting struct {
	Op     string   `json:"op"`
	Ref    string   `json:"ref"`
	Hidden []string `json:"hidden"`
}

// fitted lists the fit ops, the last one of each reference.
func fitted(raw json.RawMessage) []fitting {
	var list, out []fitting
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	for _, o := range list {
		if o.Op != "fit" {
			continue
		}
		if i := slices.IndexFunc(out, func(x fitting) bool { return x.Ref == o.Ref }); i >= 0 {
			out[i] = o
		} else {
			out = append(out, o)
		}
	}
	return out
}

// hasOp says whether one of the ops is of this kind.
func hasOp(raw json.RawMessage, kind string) bool {
	var list []struct {
		Op string `json:"op"`
	}
	_ = json.Unmarshal(raw, &list) // the ops were read before
	return slices.ContainsFunc(list, func(o struct {
		Op string `json:"op"`
	}) bool {
		return o.Op == kind
	})
}

// fitPicture draws a drawing beside the pose fitted to it.
func fitPicture(c *call, p *project.Project, f fitting, size int) error {
	r := p.Meta.Refs[f.Ref]
	if r == nil || p.Sk.Anim(r.Anim) == nil { // deleted or renamed by a later op
		return nil
	}
	d, err := loadRef(p, f.Ref)
	if err != nil {
		return err
	}
	an, l := p.Sk.Anim(r.Anim), look{hidden: f.Hidden}
	shots := []shot{{pose.At(p.Sk, an, r.Time), momentName(p, an, r.Time)}}
	b := frameBox(shots, l)
	b.join(refBox(p, d))
	v, w, h := fit(b, pairSize(size))
	cs, err := cells(p, shots, l, v, w, h)
	if err != nil {
		return err
	}
	return c.picture("fit-"+f.Ref+".png", sheet(append([]*raster.Canvas{refCell(p, d, "ref "+f.Ref, v, w, h)}, cs...), 2))
}

// touchedAnims lists the animations the ops work on (but those of the kinds left out); nil when
// an op changes the rig, for every animation may change then, or when none works on one.
func touchedAnims(p *project.Project, raw json.RawMessage, but ...string) []string {
	var list []struct {
		Op   string `json:"op"`
		Anim string `json:"anim"`
		Name string `json:"name"`
		Kind string `json:"kind"`
		To   string `json:"to"`
		Ref  string `json:"ref"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []string
	for _, o := range list {
		n := o.Anim
		switch {
		case o.Op == "ref" || o.Op == "allow" || slices.Contains(but, o.Op):
			continue // no pose changes
		case o.Op == "anim":
			n = o.Name
		case o.Op == "fit":
			if r := p.Meta.Refs[o.Ref]; r != nil {
				n = r.Anim
			}
		case o.Op == "rename":
			if o.Kind != "anim" {
				return nil
			}
			n = o.To
		}
		if n == "" {
			return nil
		}
		if !slices.Contains(out, n) && p.Sk.Anim(n) != nil {
			out = append(out, n)
		}
	}
	return out
}

// setupPicture draws the setup pose, beside the reference "setup" if there is one.
func setupPicture(c *call, p *project.Project, size int) error {
	shots := []shot{{pose.New(p.Sk), "setup"}}
	b := frameBox(shots, look{})
	var ref *project.Drawing
	if p.Meta.Refs["setup"] != nil {
		ref, _ = loadRef(p, "setup") // the checks tell about one that does not read
	}
	if ref == nil {
		v, w, h := fit(b, cellSize(1, size))
		cs, err := cells(p, shots, look{}, v, w, h)
		if err != nil {
			return err
		}
		return c.picture("setup.png", cs[0])
	}
	b.join(refBox(p, ref))
	v, w, h := fit(b, pairSize(size))
	cs, err := cells(p, shots, look{}, v, w, h)
	if err != nil {
		return err
	}
	return c.picture("setup.png", sheet(append(cs, refCell(p, ref, "ref setup", v, w, h)), 2))
}

// changePicture draws the setup pose before and after a change; when they look the same it says
// so in the answer instead.
func changePicture(c *call, before, after *project.Project, size int, out map[string]any) error {
	if len(pose.New(before.Sk).Drawables()) == 0 { // the first pictures: nothing to compare with
		return setupPicture(c, after, size)
	}
	old, now := []shot{{pose.New(before.Sk), ""}}, []shot{{pose.New(after.Sk), ""}}
	b := frameBox(now, look{})
	b.join(frameBox(old, look{}))
	v, w, h := fit(b, pairSize(size))
	was, err := cells(before, old, look{}, v, w, h)
	if err != nil {
		return err
	}
	is, err := cells(after, now, look{}, v, w, h)
	if err != nil {
		return err
	}
	if _, n := changes(was[0], is[0]); n == 0 {
		out["setup_pose"] = "looks the same as before"
		return nil
	}
	raster.Label(was[0], "before")
	raster.Label(is[0], "now")
	return c.picture("setup.png", sheet(append(was, is...), 2))
}

// animPicture draws an animation's frames after an edit: all, or of a long one twelve that the
// edit changed.
func animPicture(c *call, before, after *project.Project, name string, size int) error {
	var shots []shot
	an := after.Sk.Anim(name)
	times, _ := after.FrameTimes(an)
	for _, i := range changedFrames(before, after, name, times, 12) {
		shots = append(shots, shot{pose.At(after.Sk, an, times[i]), fmt.Sprintf("%s f%d", name, i)})
	}
	v, w, h := fit(frameBox(shots, look{}), cellSize(len(shots), size))
	cs, err := cells(after, shots, look{}, v, w, h)
	if err != nil {
		return err
	}
	return c.picture(name+".png", sheet(cs, columns(len(cs))))
}

// changedFrames picks at most n frames of an animation to draw: all when they fit, else ones
// that look different from before, spread evenly (from all, when none does).
func changedFrames(before, after *project.Project, name string, times []float64, n int) []int {
	var all, differ []int
	old, an := before.Sk.Anim(name), after.Sk.Anim(name)
	for i, t := range times {
		all = append(all, i)
		if len(times) > n && old != nil && !pose.At(after.Sk, an, t).Same(pose.At(before.Sk, old, t), 0.5) {
			differ = append(differ, i)
		}
	}
	pick := all
	if len(differ) > 0 {
		pick = differ
	}
	if len(pick) <= n {
		return pick
	}
	out := make([]int, n)
	for i := range out {
		out[i] = pick[i*(len(pick)-1)/(n-1)]
	}
	return out
}

// briefReport is a check report without its cost and times.
type briefReport struct {
	OK       bool            `json:"ok"`
	Errors   int             `json:"errors"`
	Warnings int             `json:"warnings"`
	Findings []check.Finding `json:"findings,omitempty"`
}

func brief(r *check.Report) briefReport {
	return briefReport{OK: r.OK, Errors: r.Errors, Warnings: r.Warnings, Findings: r.Findings}
}
