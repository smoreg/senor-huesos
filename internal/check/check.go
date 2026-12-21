// SPDX-License-Identifier: MIT OR Apache-2.0

// Package check finds problems in a rig and its animations that a few rendered frames do not
// show: structure, folded meshes, IK out of reach, jumps, the game's contract, gaps at seams,
// sliding feet, slipping grips, and the match with a reference picture.
package check

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// Finding is one problem, gathered over the frames where it shows.
type Finding struct {
	Check   string      `json:"check"`
	Level   string      `json:"level"` // error, warning or info
	Anim    string      `json:"anim,omitempty"`
	Frames  string      `json:"frames,omitempty"` // frames of the clip where it shows, as ranges: "3-7,10"
	Worst   *int        `json:"worst,omitempty"`  // the frame of the worst case, when there are several
	Where   string      `json:"where,omitempty"`  // bone, slot, pair or constraint
	Message string      `json:"message"`
	At      *[2]float64 `json:"at,omitempty"` // canvas point of the worst case
	Span    float64     `json:"-"`            // how large the worst case is there, canvas px; 0 for one without a size
}

// Cost is what the rig costs to draw.
type Cost struct {
	Bones       int `json:"bones"`
	Slots       int `json:"slots"`
	Meshes      int `json:"meshes"`
	Vertices    int `json:"vertices"`
	Triangles   int `json:"triangles"`
	Images      int `json:"images"`
	ImagePixels int `json:"image_pixels"`
	Animations  int `json:"animations"`
	Keys        int `json:"keys"`
}

// Report is the result of a check run.
type Report struct {
	OK       bool             `json:"ok"` // no errors
	Errors   int              `json:"errors"`
	Warnings int              `json:"warnings"`
	Allowed  int              `json:"allowed,omitempty"` // warnings left out because the project allows them
	Idle     []string         `json:"-"`                 // what the project allows though nothing is found there, as "gaps arm in walk"
	Findings []Finding        `json:"findings"`
	Measures []Measure        `json:"measures,omitempty"`
	Cost     Cost             `json:"cost"`
	MS       map[string]int64 `json:"ms"` // time per check
}

// Measure is a number a check reports, not a problem: the match with a reference picture.
type Measure struct {
	Check string  `json:"check"`
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Note  string  `json:"note,omitempty"`
}

// Options choose what to check.
type Options struct {
	Checks []string // check codes (default: Default)
	Anims  []string // animations (default: all)
	Hidden []string // slots left out of gaps and reference
	Refs   []string // references for "reference" (default: all)
	Scale  float64  // raster scale for gaps and reference (default 0.5)
}

// All lists every check; Default the ones run when none are named.
var (
	All     = project.Checks
	Default = []string{"structure", "mesh", "reach", "jumps", "contract", "gaps", "grip", "limits", "ground"}
)

// clip is an animation as checked: its frames, their times and poses.
type clip struct {
	name  string
	anim  *model.Animation
	loop  bool
	times []float64
	poses []*pose.Pose
}

// clipOf poses the frames of an animation: those of its clip, else every frame at the
// skeleton's rate.
func clipOf(p *project.Project, a *model.Animation) *clip {
	c := &clip{name: a.Name, anim: a}
	c.times, c.loop = p.FrameTimes(a)
	for _, t := range c.times {
		c.poses = append(c.poses, pose.At(p.Sk, a, t))
	}
	return c
}

// collector gathers observations into findings: one per check, animation, place and kind.
type collector struct {
	m     map[string]*obs
	order []string
}

type obs struct {
	f      Finding
	kind   string
	frames []int
	worst  float64
	frame  int // of the worst case
	at     *[2]float64
	msg    func(worst float64) string
}

func (c *collector) add(check, level, anim, where, kind string, frame int, value float64, at *geom.Vec, msg func(worst float64) string) {
	if c.m == nil {
		c.m = map[string]*obs{}
	}
	key := strings.Join([]string{check, anim, where, kind}, "\x00")
	o := c.m[key]
	if o == nil {
		o = &obs{f: Finding{Check: check, Level: level, Anim: anim, Where: where}, kind: kind, worst: math.Inf(-1), msg: msg}
		c.m[key] = o
		c.order = append(c.order, key)
	}
	if levels[level] > levels[o.f.Level] { // a worse case of the same kind raises it
		o.f.Level = level
	}
	if frame >= 0 && (len(o.frames) == 0 || o.frames[len(o.frames)-1] != frame) {
		o.frames = append(o.frames, frame)
	}
	if value > o.worst {
		o.worst, o.frame, o.msg = value, frame, msg
		if at != nil {
			o.at = &[2]float64{geom.Round(at.X, 1), geom.Round(at.Y, 1)}
		}
	}
}

// levels orders the levels of findings.
var levels = map[string]int{"info": 0, "warning": 1, "error": 2}

// plain is the size from which a case of a check is plain to see, in what the check measures
// (px, degrees, px²); findings are ranked by how many times over it they are.
var plain = map[string]float64{
	"gaps tear": 4, "gaps joint": 4, "gaps hole": 30, "mesh fold": 300, "reach far": 10, "reach near": 10, "jumps turn": 100, "jumps pop": 24,
	"contract loop": 6, "contract cell": 10, "contract still": 0.1, "feet": 5, "grip slip": 5, "limits": 10, "ground": 10,
	"jumps late " + model.ChRotate: 10, "jumps late " + model.ChTranslate: 10, "jumps late " + model.ChScale: 0.1,
}

// weight ranks a finding: errors first, then the worst cases, what is only worth knowing last.
func (o *obs) weight() float64 {
	switch o.f.Level {
	case "error":
		return math.Inf(1)
	case "info":
		return 0
	}
	for _, k := range []string{o.f.Check + " " + o.kind, o.f.Check} {
		if p, ok := plain[k]; ok {
			return o.worst / p
		}
	}
	return 1
}

// findings lists what was gathered, worst first, without the warnings that are allowed, and
// counts those.
func (c *collector) findings(allow []project.Allowed) ([]Finding, int) {
	var list []*obs
	allowed := 0
next:
	for _, k := range c.order {
		o := c.m[k]
		if o.f.Level == "warning" {
			for i := range allow {
				if allow[i].Covers(o.f.Check, o.f.Where, o.f.Anim, o.worst) {
					allowed++
					continue next
				}
			}
		}
		list = append(list, o)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].weight() > list[j].weight() })
	var out []Finding
	for _, o := range list {
		f := o.f
		f.Message = o.msg(o.worst)
		f.Frames = ranges(o.frames)
		if len(o.frames) > 1 {
			f.Worst = &o.frame
		}
		f.At = o.at
		switch f.Check + " " + o.kind {
		case "gaps tear", "gaps joint", "gaps over", "gaps ends":
			f.Span = o.worst
		case "gaps hole", "mesh fold":
			f.Span = math.Sqrt(o.worst)
		}
		out = append(out, f)
	}
	return out, allowed
}

// idle lists what is allowed at places where nothing was found, as far as these checks of these
// animations can tell.
func (c *collector) idle(p *project.Project, checks []string, clips []*clip) []string {
	var out []string
	for _, a := range p.Meta.Allow {
		seen := a.Anim == "" && len(clips) == len(p.Sk.Anims) || slices.ContainsFunc(clips, func(c *clip) bool { return c.name == a.Anim })
		for _, o := range c.m {
			seen = seen && !a.About(o.f.Check, o.f.Where, o.f.Anim)
		}
		if !seen || !slices.Contains(checks, a.Check) {
			continue
		}
		s := a.Check + " " + a.Where
		if a.Anim != "" {
			s += " in " + a.Anim
		}
		out = append(out, s)
	}
	return out
}

// ranges writes sorted frames as "0-3,7".
func ranges(fr []int) string {
	if len(fr) == 0 {
		return ""
	}
	fr = append([]int(nil), fr...)
	sort.Ints(fr)
	fr = slices.Compact(fr)
	var parts []string
	for i := 0; i < len(fr); {
		j := i
		for j+1 < len(fr) && fr[j+1] == fr[j]+1 {
			j++
		}
		if j == i {
			parts = append(parts, fmt.Sprint(fr[i]))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", fr[i], fr[j]))
		}
		i = j + 1
	}
	return strings.Join(parts, ",")
}

// maxCover is how many raster pixels the pictures of one pose may take: far more than any figure
// on its canvas does, and few enough to look through.
const maxCover = 1 << 28

// runaway finds a pose that nothing could draw: where it is wrong, and what is wrong there ("" when
// the pose is fine).
func runaway(p *project.Project, ps *pose.Pose, scale float64) (where, what string) {
	canvas := fmt.Sprintf("the canvas is %g x %g px", p.Meta.Canvas[0], p.Meta.Canvas[1])
	for i, w := range ps.World {
		if o := w.Origin(); !(math.Abs(o.X) <= 10*model.MaxNumber && math.Abs(o.Y) <= 10*model.MaxNumber) {
			return p.Sk.Bones[i].Name, fmt.Sprintf("the bone lies %.3g px from the root (%s): a place or a scale has run away", o.Len(), canvas)
		}
	}
	cover, most := 0.0, 0.0
	for _, d := range ps.Drawables() {
		w, h := span(d.Positions)
		area := (w*scale + 2) * (h*scale + 2)
		cover += area
		if !(area <= most) { // the largest, or not a number
			most = area
			where = p.Sk.Slots[d.Slot].Name
			what = fmt.Sprintf("its picture is drawn %.3g x %.3g px large (%s): a place or a scale has run away", w, h, canvas)
		}
	}
	if cover <= maxCover {
		return "", ""
	}
	return where, what
}

// span is the width and the height of points.
func span(ps []geom.Vec) (w, h float64) {
	if len(ps) == 0 {
		return 0, 0
	}
	a, z := ps[0], ps[0]
	for _, p := range ps {
		a.X, a.Y = math.Min(a.X, p.X), math.Min(a.Y, p.Y)
		z.X, z.Y = math.Max(z.X, p.X), math.Max(z.Y, p.Y)
	}
	return z.X - a.X, z.Y - a.Y
}

// Run checks the project.
func Run(p *project.Project, o Options) (*Report, error) {
	checks := o.Checks
	if len(checks) == 0 {
		checks = Default
	}
	for _, c := range checks {
		ok := false
		for _, a := range All {
			ok = ok || a == c
		}
		if !ok {
			return nil, fmt.Errorf("unknown check %q; checks: %s", c, strings.Join(All, ", "))
		}
	}
	if o.Scale <= 0 {
		o.Scale = 0.5
	}
	for _, h := range o.Hidden {
		if p.Sk.SlotIndex(h) < 0 {
			return nil, fmt.Errorf("hidden: no slot %q", h)
		}
	}
	var anims []*model.Animation
	if len(o.Anims) == 0 {
		anims = p.Sk.Anims
	} else {
		for _, n := range o.Anims {
			a := p.Sk.Anim(n)
			if a == nil {
				return nil, fmt.Errorf("no animation %q", n)
			}
			anims = append(anims, a)
		}
	}
	r := &Report{MS: map[string]int64{}, Cost: cost(p)}
	col := &collector{}
	var clips []*clip
	sound := false // the rig can be posed and drawn
	if err := p.Sk.Validate(); err != nil {
		col.add("structure", "error", "", "", "invalid", -1, 0, nil, func(float64) string { return err.Error() })
	} else if where, what := runaway(p, pose.New(p.Sk), o.Scale); what != "" {
		col.add("structure", "error", "", where, "far", -1, 0, nil, func(float64) string { return what + "; nothing else could be checked" })
	} else {
		sound = true
		start := time.Now()
		for _, a := range anims {
			c, whole := clipOf(p, a), true
			for i, ps := range c.poses {
				if where, what := runaway(p, ps, o.Scale); what != "" {
					whole = false
					col.add("structure", "error", a.Name, where, "far", i, 0, nil, func(float64) string { return what + "; nothing else of this animation could be checked" })
				}
			}
			if whole {
				clips = append(clips, c)
			}
		}
		r.MS["poses"] = time.Since(start).Milliseconds()
		// Whatever the checks asked for, one that looks at pictures is blind to a lost one.
		for _, l := range p.LostPictures() {
			col.add("structure", "error", "", l.Slot+"/"+l.Attachment, "image", -1, 0, nil, func(float64) string {
				return fmt.Sprintf("%v (%s): nothing that looks at it could be checked", l.Err, p.ImageFile(l.Image))
			})
		}
	}
	hidden := map[int]bool{}
	for _, h := range o.Hidden {
		hidden[p.Sk.SlotIndex(h)] = true
	}
	var g *gaps // what looks at pictures; it draws the setup pose as it needs it
	if sound {
		g = newGaps(p, o.Scale, hidden)
	}
	for _, c := range checks {
		start := time.Now()
		if c == "structure" {
			structure(p, col)
		} else if len(clips) > 0 || sound && (c == "mesh" || c == "reference") {
			switch c {
			case "mesh":
				meshes(p, col)
				g.soles(col)
			case "reach":
				reach(p, clips, col)
			case "jumps":
				jumps(p, clips, col)
			case "contract":
				contract(p, clips, col)
			case "gaps": // with the drawing of the frames, below
			case "feet":
				feet(p, clips, col)
			case "grip":
				grips(p, clips, col)
			case "limits":
				limits(p, clips, col)
			case "ground":
				ground(p, clips, hidden, col)
			case "reference":
				ms, err := g.reference(o.Refs)
				if err != nil {
					return nil, err
				}
				r.Measures = append(r.Measures, ms...)
			}
		}
		r.MS[c] = time.Since(start).Milliseconds()
	}
	// Checks on the drawing of every frame share it.
	seams, inside := has(checks, "gaps"), has(checks, "mesh")
	if len(clips) > 0 && (seams || inside) {
		took, err := g.frames(clips, col, seams, inside)
		if err != nil {
			return nil, err
		}
		for k, d := range took {
			r.MS[k] += d.Milliseconds()
		}
	}
	r.Findings, r.Allowed = col.findings(p.Meta.Allow)
	if len(hidden) == 0 {
		r.Idle = col.idle(p, checks, clips)
	}
	if r.Findings == nil {
		r.Findings = []Finding{}
	}
	for _, f := range r.Findings {
		switch f.Level {
		case "error":
			r.Errors++
		case "warning":
			r.Warnings++
		}
	}
	r.OK = r.Errors == 0
	return r, nil
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func cost(p *project.Project) Cost {
	sk := p.Sk
	c := Cost{Bones: len(sk.Bones), Slots: len(sk.Slots), Animations: len(sk.Anims)}
	images := map[string]bool{}
	for _, s := range sk.Slots {
		for _, a := range s.Attachments {
			images[a.Image()] = true
			if a.Type == model.Mesh {
				c.Meshes++
				c.Vertices += len(a.UVs) / 2
				c.Triangles += len(a.Triangles) / 3
			} else {
				c.Vertices += 4
				c.Triangles += 2
			}
		}
	}
	c.Images = len(images)
	for n := range images {
		if t, err := p.Texture(n); err == nil {
			c.ImagePixels += t.W * t.H
		}
	}
	for _, a := range sk.Anims {
		a.EachTimeline(func(_ string, times []*float64) { c.Keys += len(times) })
	}
	return c
}

func structure(p *project.Project, col *collector) {
	sk, m := p.Sk, p.Meta
	add := func(level, where, kind, msg string) {
		col.add("structure", level, "", where, kind, -1, 0, nil, func(float64) string { return msg })
	}
	if err := sk.Validate(); err != nil {
		return // reported by Run
	}
	for _, n := range project.SortedKeys(m.Clips) {
		if err := m.Clips[n].Check(); err != nil {
			add("error", n, "clip", fmt.Sprintf("clip contract of %s: %v", n, err))
		} else if sk.Anim(n) == nil {
			add("warning", n, "clip", fmt.Sprintf("a clip contract names %s, but there is no such animation", n))
		}
	}
	for _, f := range m.Feet {
		if sk.BoneIndex(f) < 0 {
			add("error", f, "feet", fmt.Sprintf("feet name bone %q, which does not exist", f))
		}
	}
	for _, g := range m.Grips {
		for _, b := range []string{g.Hand, g.Item} {
			if sk.BoneIndex(b) < 0 {
				add("error", g.Hand+"/"+g.Item, "grip", fmt.Sprintf("a grip names bone %q, which does not exist", b))
			}
		}
	}
	for _, l := range m.Limits {
		for _, b := range []string{l.Bone, l.Of} {
			if b != "" && sk.BoneIndex(b) < 0 {
				add("error", l.Bone, "limit", fmt.Sprintf("a limit names bone %q, which does not exist", b))
			}
		}
	}
	for _, n := range project.SortedKeys(m.Refs) {
		r := m.Refs[n]
		if err := p.CheckPicture(p.RefPath(r)); errors.Is(err, os.ErrNotExist) {
			add("error", n, "ref", fmt.Sprintf("reference %s: image %s is missing", n, r.Image))
		} else if err != nil {
			add("error", n, "ref", fmt.Sprintf("reference %s: %v", n, err))
		}
		if r.Anim != "" && sk.Anim(r.Anim) == nil {
			add("error", n, "ref", fmt.Sprintf("reference %s shows a pose of %s, which does not exist", n, r.Anim))
		}
	}
	for _, d := range p.Dropped {
		add("warning", d, "dropped", "the skeleton file has what huesos does not keep: "+d)
	}
	for _, d := range m.Dropped {
		if !slices.Contains(p.Dropped, d) {
			add("info", d, "dropped", "the file the project was imported from had what huesos did not keep: "+d)
		}
	}
}

// meshes finds slivers and vertices off the picture in the setup meshes. Pictures drawn inside
// out in the frames are found with the drawing (gaps.go).
func meshes(p *project.Project, col *collector) {
	sk := p.Sk
	setup := pose.New(sk)
	for si, s := range sk.Slots {
		for _, a := range s.Attachments {
			if a.Type != model.Mesh {
				continue
			}
			where := s.Name + "/" + a.Name
			v := setup.WorldVertices(si, a)
			slivers, smallest := 0, 180.0
			for t := 0; t+2 < len(a.Triangles); t += 3 {
				p0, p1, p2 := v[a.Triangles[t]], v[a.Triangles[t+1]], v[a.Triangles[t+2]]
				if ang := minAngle(p0, p1, p2); ang < 2 {
					slivers++
					smallest = math.Min(smallest, ang)
				}
			}
			if slivers > 0 {
				n, sm := slivers, smallest
				col.add("mesh", "warning", "", where, "sliver", -1, 0, nil, func(float64) string {
					return fmt.Sprintf("%d sliver triangles (smallest angle %.1f°): they stretch the picture; rebuild with the mesh op", n, sm)
				})
			}
			// Off the picture a game's atlas shows its neighbours there.
			off, far := 0, 0.0
			for k := 0; k+1 < len(a.UVs); k += 2 {
				d := math.Max(offBy(a.UVs[k], a.Width), offBy(a.UVs[k+1], a.Height))
				if d > 0.25 {
					off++
					far = math.Max(far, d)
				}
			}
			if off > 0 {
				n, f := off, far
				col.add("mesh", "warning", "", where, "uv", -1, 0, nil, func(float64) string {
					return fmt.Sprintf("%d vertices lie up to %.1f px off the picture: an atlas shows its neighbours there; rebuild with the mesh op", n, f)
				})
			}
		}
	}
}

// offBy is how far (px) a texture coordinate lies off a picture size px long.
func offBy(u, size float64) float64 {
	switch {
	case u < 0:
		return -u * size
	case u > 1:
		return (u - 1) * size
	}
	return 0
}

func minAngle(a, b, c geom.Vec) float64 {
	ang := func(p, q, r geom.Vec) float64 {
		u, v := q.Sub(p), r.Sub(p)
		lu, lv := u.Len(), v.Len()
		if lu == 0 || lv == 0 {
			return 0
		}
		return math.Acos(math.Max(-1, math.Min(1, u.Dot(v)/(lu*lv)))) / geom.Deg
	}
	return math.Min(ang(a, b, c), math.Min(ang(b, c, a), ang(c, a, b)))
}

// fkPose is the pose of a frame without IK.
func fkPose(sk *model.Skeleton, a *model.Animation, t float64) *pose.Pose {
	p := &pose.Pose{Sk: sk}
	p.Reset()
	p.Apply(a, t, 1)
	p.UpdateWorldFK()
	return p
}

// reach finds targets a two-bone IK chain cannot reach (a one-bone chain only aims).
func reach(p *project.Project, clips []*clip, col *collector) {
	sk := p.Sk
	cv := p.Canvas()
	for _, c := range clips {
		for fi, ps := range c.poses {
			var fk *pose.Pose
			for ii, k := range sk.IK {
				st := ps.IK[ii]
				if len(k.Bones) != 2 || st.Mix <= 0 || st.Stretch {
					continue
				}
				if fk == nil {
					fk = fkPose(sk, c.anim, c.times[fi])
				}
				root := fk.World[k.Bones[0]].Origin()
				target := ps.World[k.Target].Origin()
				d := target.Dist(root)
				length := func(b int) float64 { return fk.World[b].ApplyVector(geom.Vec{X: sk.Bones[b].Length}).Len() }
				l1, l2 := length(k.Bones[0]), length(k.Bones[1])
				total, inner := l1+l2, math.Abs(l1-l2)
				at := cv.ToCanvas(target)
				switch {
				case d > total+1:
					col.add("reach", "warning", c.name, k.Name, "far", fi, d-total, &at, func(w float64) string {
						return fmt.Sprintf("the target is up to %.0f px out of reach (chain %.0f px)", w, total)
					})
				case d < inner-1:
					col.add("reach", "warning", c.name, k.Name, "near", fi, inner-d, &at, func(w float64) string {
						return fmt.Sprintf("the target is up to %.0f px too close: the chain cannot fold that far", w)
					})
				}
			}
		}
	}
}

// jumps finds a bone turning too far against its parent in one frame, single-frame pops (a
// frame off the path between its neighbours) and IK bends that flip.
func jumps(p *project.Project, clips []*clip, col *collector) {
	sk := p.Sk
	cv := p.Canvas()
	tip := func(ps *pose.Pose, b int) geom.Vec { return ps.World[b].Apply(geom.Vec{X: sk.Bones[b].Length}) }
	own := func(ps *pose.Pose, b int) float64 { // rotation against the parent
		r := ps.World[b].Rotation()
		if pb := sk.Bones[b].Parent; pb >= 0 {
			r -= ps.World[pb].Rotation()
		}
		return r
	}
	for _, c := range clips {
		n := len(c.poses)
		if n < 2 {
			continue
		}
		pairs := n - 1
		if c.loop {
			pairs = n
		}
		// alone is how far bone b pops at frame i by itself, its parent held as at that frame.
		alone := func(b, prev, i, next int) float64 {
			pb := sk.Bones[b].Parent
			at := func(k int) geom.Vec {
				q := tip(c.poses[k], b)
				if pb < 0 || math.Abs(c.poses[k].World[pb].Det()) < 1e-9 {
					return q
				}
				return c.poses[i].World[pb].Apply(c.poses[k].World[pb].Inverse().Apply(q))
			}
			return at(i).Dist(at(prev).Lerp(at(next), 0.5))
		}
		popped := make([]map[int]bool, len(sk.Bones)) // frames where a bone, or one above it, was reported
		for b := range sk.Bones {
			popped[b] = map[int]bool{}
			if pb := sk.Bones[b].Parent; pb >= 0 {
				maps.Copy(popped[b], popped[pb])
			}
			for i := range pairs {
				a, z := c.poses[i], c.poses[(i+1)%n]
				if turn := math.Abs(geom.WrapDeg(own(z, b) - own(a, b))); turn > 100 {
					at := cv.ToCanvas(z.World[b].Origin())
					col.add("jumps", "warning", c.name, sk.Bones[b].Name, "turn", (i+1)%n, turn, &at, func(w float64) string {
						return fmt.Sprintf("turns up to %.0f° against its parent in one frame", w)
					})
				}
			}
			// A pop: the frame lies far off the middle of its neighbours, which lie close together
			// and hardly move themselves. (Where a fast swing turns back they move as fast.) A bone
			// that is only carried along by the one above it is not named again.
			for i := range n {
				if (i == 0 || i == n-1) && (!c.loop || n < 3) {
					continue
				}
				ip, in := (i-1+n)%n, (i+1)%n
				prev, next := tip(c.poses[ip], b), tip(c.poses[in], b)
				here := tip(c.poses[i], b)
				off := here.Dist(prev.Lerp(next, 0.5))
				before, after := 0.0, 0.0
				if i >= 2 || c.loop {
					before = prev.Dist(tip(c.poses[(i-2+n)%n], b))
				}
				if i+2 < n || c.loop {
					after = next.Dist(tip(c.poses[(i+2)%n], b))
				}
				if off > 24 && off > 1.5*prev.Dist(next) && here.Dist(prev) > 3*before && here.Dist(next) > 3*after {
					if popped[b][i] && alone(b, ip, i, in) < 0.5*off {
						continue
					}
					popped[b][i] = true
					at := cv.ToCanvas(here)
					col.add("jumps", "warning", c.name, sk.Bones[b].Name, "pop", i, off, &at, func(w float64) string {
						return fmt.Sprintf("its tip pops up to %.0f px off the path of the frames around it for one frame", w)
					})
				}
			}
		}
		lateStarts(p, c, col)
		for ii, k := range sk.IK {
			if len(k.Bones) != 2 {
				continue
			}
			sign := func(ps *pose.Pose) float64 {
				o := ps.World[k.Bones[0]].Origin()
				e := ps.World[k.Bones[1]].Origin()
				w := tip(ps, k.Bones[1])
				return e.Sub(o).Cross(w.Sub(e))
			}
			for i := range pairs {
				a, z := c.poses[i], c.poses[(i+1)%n]
				if a.IK[ii].Mix <= 0 || z.IK[ii].Mix <= 0 {
					continue
				}
				sa, sz := sign(a), sign(z)
				if sa*sz < 0 && math.Abs(sa) > 1 && math.Abs(sz) > 1 {
					at := cv.ToCanvas(z.World[k.Bones[1]].Origin())
					col.add("jumps", "warning", c.name, k.Name, "flip", (i+1)%n, 1, &at, func(float64) string {
						return "the IK bend flips to the other side in one frame"
					})
				}
			}
		}
	}
}

// lateStarts finds channels whose first key comes after the start and is not the setup value:
// nothing leads to it, the bone stands as in the setup pose and then jumps there.
func lateStarts(p *project.Project, c *clip, col *collector) {
	sk := p.Sk
	for _, tl := range c.anim.Bones {
		driven := false // IK sets its rotation, keys or not
		for _, k := range sk.IK {
			driven = driven || k.Mix >= 1 && slices.Contains(k.Bones, tl.Bone)
		}
		for _, ch := range model.BoneChannels {
			keys := tl.Ch[ch]
			if len(keys) == 0 || keys[0].Time < 1e-4 || ch == model.ChRotate && driven {
				continue
			}
			by := 0.0
			for _, v := range keys[0].V {
				by = math.Hypot(by, v-model.ChannelRest(ch))
			}
			size, least := fmt.Sprintf("%.0f px", by), 1.0
			switch {
			case ch == model.ChRotate || strings.HasPrefix(ch, model.ChShear):
				size = fmt.Sprintf("%.0f°", by)
			case strings.HasPrefix(ch, model.ChScale):
				size, least = fmt.Sprintf("to %v times its size", keys[0].V), 0.01
			}
			if by < least {
				continue
			}
			frame := 0
			for i, t := range c.times {
				if math.Abs(t-keys[0].Time) < math.Abs(c.times[frame]-keys[0].Time) {
					frame = i
				}
			}
			at := p.ToCanvas(c.poses[frame].World[tl.Bone].Origin())
			world := geom.Vec{X: at[0], Y: at[1]}
			col.add("jumps", "warning", c.name, sk.Bones[tl.Bone].Name, "late "+ch, frame, by, &world, func(float64) string {
				return fmt.Sprintf("no %s key before frame %d: it stands as in the setup pose until then and jumps %s there; key it at frame 0 too", ch, frame, size)
			})
		}
	}
}

// contract compares the animations with the game's clip contracts.
func contract(p *project.Project, clips []*clip, col *collector) {
	anyClip := len(p.Meta.Clips) > 0
	for _, c := range clips {
		cl := p.Meta.Clips[c.name]
		if cl == nil {
			if anyClip {
				col.add("contract", "warning", c.name, project.AtClip, "none", -1, 0, nil, func(float64) string {
					return "no clip contract (frames and their times): set it with the clip op"
				})
			}
			continue
		}
		if cl.Check() != nil {
			continue // reported by structure
		}
		if d, cd := c.anim.Duration(), cl.Duration(); d > cd+5e-4 {
			col.add("contract", "warning", c.name, project.AtClipEnd, "long", -1, 0, nil, func(float64) string {
				return fmt.Sprintf("keys run to %.4g s, past the clip's %d frames (%.4g s at %s): the strip cuts them", d, cl.Frames, cd, cl.Timing())
			})
		}
		standsStill(c, cl, col)
		if cl.Loop && len(c.poses) >= 3 {
			loopSeam(p, c, cl, col)
		}
		if cl.Cell > 0 && cl.FeetY > 0 {
			inCell(p, c, cl, col)
		}
		// Events: the contract's frames against the animation's keys.
		have := map[string][]int{}
		for _, e := range c.anim.Events {
			have[e.Name] = append(have[e.Name], cl.FrameAt(e.Time))
		}
		names := map[string]bool{}
		for n := range cl.Events {
			names[n] = true
		}
		for n := range have {
			if _, ok := cl.Events[n]; ok {
				names[n] = true
			}
		}
		if cl.Events != nil { // the game said which events it wants
			for _, n := range project.SortedKeys(have) {
				if _, ok := cl.Events[n]; ok {
					continue
				}
				f := have[n]
				col.add("contract", "warning", c.name, n, "extra", -1, 0, nil, func(float64) string {
					return fmt.Sprintf("event %s (frames %v) is not in the contract: the strip carries it, but the game did not ask for it; add it to the clip's events or delete it", n, f)
				})
			}
		}
		for _, n := range project.SortedKeys(names) {
			want := append([]int(nil), cl.Events[n]...)
			got := have[n]
			sort.Ints(want)
			sort.Ints(got)
			if fmt.Sprint(want) != fmt.Sprint(got) {
				w, g := want, got
				col.add("contract", "error", c.name, n, "event", -1, 0, nil, func(float64) string {
					return fmt.Sprintf("event %s: the contract has frames %v, the animation %v", n, w, g)
				})
			}
		}
	}
}

// standsStill finds frames after the last key: they all repeat the last pose. A loop that does so
// stops before it starts over.
func standsStill(c *clip, cl *project.Clip, col *collector) {
	d, end := c.anim.MotionEnd(), cl.Duration()
	if d <= 0 || d >= end-5e-4 {
		return
	}
	first := -1
	for i := range cl.Frames {
		if cl.TimeOf(float64(i)) > d+5e-4 {
			first = i
			break
		}
	}
	if first < 1 {
		return
	}
	still := end - cl.TimeOf(float64(first))
	level := "info"
	if cl.Loop && still >= 0.1-5e-4 {
		level = "warning"
	}
	frames, last := fmt.Sprintf("frame %d repeats", first), cl.Frames-1
	if last > first {
		frames = fmt.Sprintf("frames %d-%d repeat", first, last)
	}
	col.add("contract", level, c.name, project.AtClipEnd, "still", -1, still, nil, func(w float64) string {
		msg := fmt.Sprintf("the last pose is keyed at %.4g s (frame %d), the clip ends at %.4g s: %s it", d, cl.FrameAt(d), end, frames)
		if cl.Loop {
			return msg + fmt.Sprintf(" and the loop stands still for %.2g s; key it through the end or shorten the clip", w)
		}
		return msg + "; a shorter clip would do"
	})
}

// inCell finds frames whose figure the edges of the strip's cell cut.
func inCell(p *project.Project, c *clip, cl *project.Clip, col *collector) {
	v := raster.View{S: cl.Scale, OX: float64(cl.Cell) / 2, OY: float64(cl.FeetY)}
	if v.S <= 0 {
		v.S = 1
	}
	for i, ps := range c.poses {
		side, most := 0, 0.0
		for k, past := range raster.Overflow(ps, p, v, cl.Cell, cl.Cell) {
			if past > most {
				side, most = k, past
			}
		}
		if most == 0 {
			continue
		}
		col.add("contract", "warning", c.name, project.AtClipCell, "cell", i, most, nil, func(w float64) string {
			return fmt.Sprintf("the strip's %d px cell cuts the figure by %.0f px at the %s (scale %g): a bigger cell, other feet or a smaller scale in the clip op",
				cl.Cell, w, [4]string{"left", "top", "right", "bottom"}[side], v.S)
		})
	}
}

// loopSeam checks that a looping clip runs on from its last frame into frame 0. Keyed through
// its end, the end must match frame 0; keyed short of it, the step from the last frame back to
// frame 0 must be like the steps around it.
func loopSeam(p *project.Project, c *clip, cl *project.Clip, col *collector) {
	sk := p.Sk
	n := len(c.poses)
	tip := func(ps *pose.Pose, b int) geom.Vec { return ps.World[b].Apply(geom.Vec{X: sk.Bones[b].Length}) }
	worst, wb := 0.0, -1
	if c.anim.MotionEnd() >= cl.Duration()-5e-4 {
		end := pose.At(sk, c.anim, cl.Duration())
		for b := range sk.Bones {
			if d := tip(end, b).Dist(tip(c.poses[0], b)); d > worst {
				worst, wb = d, b
			}
		}
		if worst > 0.5 {
			at := p.Canvas().ToCanvas(tip(end, wb))
			name := sk.Bones[wb].Name
			col.add("contract", "warning", c.name, project.AtClipLoop, "loop", -1, worst, &at, func(w float64) string {
				return fmt.Sprintf("the loop does not close: at the clip's end (frame %d) %s is %.1f px from frame 0; key it there like frame 0", cl.Frames, name, w)
			})
		}
		return
	}
	for b := range sk.Bones {
		last, first := tip(c.poses[n-1], b), tip(c.poses[0], b)
		seam := last.Dist(first)
		around := math.Max(tip(c.poses[n-2], b).Dist(last), first.Dist(tip(c.poses[1], b)))
		if seam > 2 && seam > 3*around && seam-3*around > worst {
			worst, wb = seam-3*around, b
		}
	}
	if wb >= 0 {
		at := p.Canvas().ToCanvas(tip(c.poses[0], wb))
		name := sk.Bones[wb].Name
		seam := tip(c.poses[n-1], wb).Dist(tip(c.poses[0], wb))
		col.add("contract", "warning", c.name, project.AtClipLoop, "loop", -1, seam, &at, func(float64) string {
			return fmt.Sprintf("the loop jumps: from frame %d back to frame 0 %s moves %.1f px, over 3 times its steps around; key frame %d like frame 0", n-1, name, seam, cl.Frames)
		})
	}
}

// feet finds feet sliding while on the ground: the lowest the foot gets in a clip is its
// ground, and between frames it stays there it should not move sideways.
func feet(p *project.Project, clips []*clip, col *collector) {
	sk := p.Sk
	cv := p.Canvas()
	for _, f := range p.Meta.Feet {
		b := sk.BoneIndex(f)
		if b < 0 {
			continue
		}
		for _, c := range clips {
			for _, end := range []float64{0, 1} {
				pts := make([]geom.Vec, len(c.poses))
				ground := math.Inf(-1)
				for i, ps := range c.poses {
					pts[i] = cv.ToCanvas(ps.World[b].Apply(geom.Vec{X: sk.Bones[b].Length * end}))
					ground = math.Max(ground, pts[i].Y)
				}
				on := func(i int) bool { return ground-pts[i].Y < 1.5 }
				pairs := len(pts) - 1
				if c.loop {
					pairs = len(pts)
				}
				for i := range pairs {
					j := (i + 1) % len(pts)
					if on(i) && on(j) {
						if d := math.Abs(pts[j].X - pts[i].X); d > 1.5 {
							what := "heel"
							if end == 1 {
								what = "toe"
							}
							at := pts[j]
							col.add("feet", "warning", c.name, f, what, j, d, &at, func(w float64) string {
								return fmt.Sprintf("the %s slides up to %.1f px a frame while on the ground", what, w)
							})
						}
					}
				}
			}
		}
	}
}

// grips finds held items slipping out of the hand.
func grips(p *project.Project, clips []*clip, col *collector) {
	sk := p.Sk
	cv := p.Canvas()
	setup := pose.New(sk)
	for _, g := range p.Meta.Grips {
		h, it := sk.BoneIndex(g.Hand), sk.BoneIndex(g.Item)
		if h < 0 || it < 0 {
			continue
		}
		w := p.ToWorld(g.Point)
		inHand := setup.World[h].Inverse().Apply(w)
		inItem := setup.World[it].Inverse().Apply(w)
		for _, c := range clips {
			for fi, ps := range c.poses {
				a, b := ps.World[h].Apply(inHand), ps.World[it].Apply(inItem)
				if d := a.Dist(b); d > 1 {
					at := cv.ToCanvas(a)
					col.add("grip", "warning", c.name, g.Hand+"/"+g.Item, "slip", fi, d, &at, func(w float64) string {
						return fmt.Sprintf("%s slips up to %.1f px from the grip point of %s", g.Item, w, g.Hand)
					})
				}
			}
		}
	}
}
