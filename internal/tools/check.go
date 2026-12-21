// SPDX-License-Identifier: MIT OR Apache-2.0

package tools

import (
	"fmt"
	"strings"

	"github.com/smoreg/senor-huesos/internal/check"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

func init() {
	register(&Tool{
		Name: "check",
		Description: "Find problems the eye misses, worst first: " + strings.Join(check.All, ", ") + ". Each finding gives the animation, frames, place, size " +
			"and the canvas point of the worst case. reference measures how the figure matches a reference picture. joint measures how far a bone turns " +
			"each way before a seam opens.",
		Schema: schema(
			"project!: string: project folder",
			"checks: array:string: checks to run (default all but feet and reference)",
			"anims: array:string: animations (default all)",
			"hidden: array:string: slots left out of gaps and reference (an item held across the body)",
			"refs: array:string: references for the reference check (default all)",
			"joint: object: {bone, step: degrees (default 5), limit: degrees each way (default 120)}",
			"crops: integer: draw close-ups of the first N findings with a place, at most 12 (the background is magenta behind a gap)",
		),
		run: checkTool,
	})
}

type jointArgs struct {
	Bone  string  `json:"bone"`
	Step  float64 `json:"step"`
	Limit float64 `json:"limit"`
}

type checkArgs struct {
	Project string     `json:"project"`
	Checks  []string   `json:"checks"`
	Anims   []string   `json:"anims"`
	Hidden  []string   `json:"hidden"`
	Refs    []string   `json:"refs"`
	Joint   *jointArgs `json:"joint"`
	Crops   int        `json:"crops"`
}

func checkTool(c *call) (any, error) {
	var a checkArgs
	if err := c.decode("check", &a); err != nil {
		return nil, err
	}
	p, err := c.project(a.Project)
	if err != nil {
		return nil, err
	}
	c.lap("check")
	out := map[string]any{}
	if a.Joint != nil {
		step, limit := a.Joint.Step, a.Joint.Limit
		if step <= 0 {
			step = 5
		}
		if limit <= 0 {
			limit = 120
		}
		lo, hi, whyLo, whyHi, err := check.JointRange(p, a.Joint.Bone, step, limit, a.Hidden, 0.5)
		if err != nil {
			return nil, err
		}
		r := map[string]any{"bone": a.Joint.Bone, "from": lo, "to": hi}
		if whyLo != "" {
			r["below"] = whyLo
		}
		if whyHi != "" {
			r["above"] = whyHi
		}
		out["joint"] = r
		if len(a.Checks) == 0 {
			return out, nil
		}
	}
	rep, err := check.Run(p, check.Options{Checks: a.Checks, Anims: a.Anims, Hidden: a.Hidden, Refs: a.Refs})
	if err != nil {
		return nil, err
	}
	out["report"] = rep
	var notes []string
	if len(rep.Idle) > 0 {
		notes = append(notes, idleNote(rep))
	}
	if a.Crops > 0 {
		c.lap("draw")
		if err := crops(c, p, rep, min(a.Crops, maxCrops)); err != nil {
			return nil, err
		}
		places := 0
		for _, f := range rep.Findings {
			if f.At != nil {
				places++
			}
		}
		if n := min(a.Crops, places); n > maxCrops {
			notes = append(notes, fmt.Sprintf("the close-ups show the first %d of %d findings with a place, the most one picture holds: narrow the rest down with checks and anims", maxCrops, places))
		}
	}
	if len(notes) > 0 {
		out["notes"] = notes
	}
	return out, nil
}

// idleNote tells of the allows that do nothing.
func idleNote(rep *check.Report) string {
	return fmt.Sprintf("allowed, but nothing is found there: %s. An allow goes by a finding's where as it stands; remove: true takes one back", strings.Join(rep.Idle, "; "))
}

// maxCrops is how many close-ups one picture holds: more would be too small to see a gap in.
const maxCrops = 12

// crops draws close-ups of the first n findings that have a place, each at its worst frame with
// the place ringed: the smaller the case, the closer. The background is loud behind a gap.
func crops(c *call, p *project.Project, rep *check.Report, n int) error {
	var cs []*raster.Canvas
	for _, f := range rep.Findings {
		if f.At == nil || len(cs) == n {
			continue
		}
		ps := pose.New(p.Sk)
		caption := f.Check + " " + f.Where
		if f.Anim != "" {
			an := p.Sk.Anim(f.Anim)
			if an == nil {
				continue
			}
			frame := 0
			if f.Worst != nil {
				frame = *f.Worst
			} else {
				_, _ = fmt.Sscanf(f.Frames, "%d", &frame) // "3-7,10"; frame 0 when it names none
			}
			ps = pose.At(p.Sk, an, frameTime(p, f.Anim, frame))
			caption = fmt.Sprintf("%s f%d %s", f.Anim, frame, caption)
		}
		o := p.ToWorld(*f.At)
		half := 60.0
		if f.Span > 0 {
			half = min(max(3*f.Span, 30), 150)
		}
		v, w, h := fit(box{o.X - half, o.Y - half, o.X + half, o.Y + half}, 240)
		l := look{size: 240}
		if f.Check == "gaps" {
			l.back = &bare
		}
		cv, err := cells(p, []shot{{ps, caption}}, l, v, w, h)
		if err != nil {
			return err
		}
		q := v.Px(o)
		cv[0].Ring(q, min(max(12, (f.Span/2+3)*v.S), 100), 2, raster.ColWarn) // round the case, not over it
		cs = append(cs, cv[0])
	}
	if len(cs) == 0 {
		return nil
	}
	return c.picture("findings.png", sheet(cs, 4))
}
