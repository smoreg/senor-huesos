// SPDX-License-Identifier: MIT OR Apache-2.0

package tools

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/ops"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
)

func init() {
	register(&Tool{
		Name: "info",
		Description: "Read a project: summary (default); rig (bones with joint and tip in canvas px, slots in draw order with their pictures, IK); " +
			"anim (its keys as text lines, frames of its clip); pose (bones at a frame or time); ops (help for edit's operations). " +
			"Points are canvas px (Y down); angles are screen degrees counter-clockwise from +x.",
		Schema: schema(
			"project: string: project folder (not needed for what=ops)",
			"what: string: summary | rig | anim | pose | ops",
			"anim: string: animation, for anim and pose",
			"frame: integer: frame of the clip, for pose",
			"time: number: seconds, for pose",
		),
		run: info,
	})
}

type infoArgs struct {
	Project string   `json:"project"`
	What    string   `json:"what"`
	Anim    string   `json:"anim"`
	Frame   *int     `json:"frame"`
	Time    *float64 `json:"time"`
}

func info(c *call) (any, error) {
	var a infoArgs
	if err := c.decode("info", &a); err != nil {
		return nil, err
	}
	if a.What == "" {
		a.What = "summary"
	}
	given := map[string]bool{"anim": a.Anim != "", "frame": a.Frame != nil, "time": a.Time != nil}
	switch a.What {
	case "pose":
		given = nil
	case "anim":
		given["anim"] = false
	}
	if err := unused("info what="+a.What, given); err != nil {
		return nil, err
	}
	if a.What == "ops" {
		return opsHelp(), nil
	}
	p, err := c.project(a.Project)
	if err != nil {
		return nil, err
	}
	c.lap("info")
	switch a.What {
	case "summary":
		return summarize(c, p), nil
	case "rig":
		return rigInfo(p), nil
	case "anim":
		an, err := animation(p, a.Anim)
		if err != nil {
			return nil, err
		}
		return map[string]any{"anim": an.Name, "keys": keyLines(p, an)}, nil
	case "pose":
		ps, at, err := poseAt(p, a.Anim, a.Frame, a.Time)
		if err != nil {
			return nil, err
		}
		return poseInfo(p, ps, at), nil
	}
	return nil, fmt.Errorf("what %q: give summary, rig, anim, pose or ops", a.What)
}

// animation finds an animation by name.
func animation(p *project.Project, name string) (*model.Animation, error) {
	if name == "" {
		return nil, fmt.Errorf("anim is needed (%s)", animNames(p))
	}
	a := p.Sk.Anim(name)
	if a == nil {
		return nil, fmt.Errorf("no animation %q (%s)", name, animNames(p))
	}
	return a, nil
}

func animNames(p *project.Project) string {
	if len(p.Sk.Anims) == 0 {
		return "there are none yet"
	}
	var n []string
	for _, a := range p.Sk.Anims {
		n = append(n, a.Name)
	}
	return "there are: " + strings.Join(n, ", ")
}

// poseAt is the pose of an animation at a frame of its clip or a time; with no animation, the
// setup pose.
func poseAt(p *project.Project, anim string, frame *int, t *float64) (*pose.Pose, string, error) {
	if anim == "" {
		if frame != nil || t != nil {
			return nil, "", fmt.Errorf("frame and time need an anim")
		}
		return pose.New(p.Sk), "setup", nil
	}
	a, err := animation(p, anim)
	if err != nil {
		return nil, "", err
	}
	tm, label, err := momentOf(p, a, frame, t)
	if err != nil {
		return nil, "", err
	}
	return pose.At(p.Sk, a, tm), label, nil
}

// momentName names a moment of an animation by its frame when it falls on one, else by its time.
func momentName(p *project.Project, a *model.Animation, t float64) string {
	times, _ := p.FrameTimes(a)
	for i, x := range times {
		if model.SameTime(x, t) {
			return fmt.Sprintf("%s f%d", a.Name, i)
		}
	}
	return fmt.Sprintf("%s %.4gs", a.Name, t)
}

// momentOf turns a frame or time into a time, with a label for captions.
func momentOf(p *project.Project, a *model.Animation, frame *int, t *float64) (float64, string, error) {
	switch {
	case frame != nil && t != nil:
		return 0, "", fmt.Errorf("give frame or time, not both")
	case t != nil:
		return *t, fmt.Sprintf("%s %.4gs", a.Name, *t), nil
	case frame != nil:
		if err := hasFrame(p, a, *frame); err != nil {
			return 0, "", err
		}
		tm := frameTime(p, a.Name, *frame)
		return tm, fmt.Sprintf("%s f%d", a.Name, *frame), nil
	}
	return 0, a.Name + " f0", nil
}

// hasFrame checks a frame number against the frames an animation has: its clip's, else those up
// to its last key. The one past the last is the end.
func hasFrame(p *project.Project, a *model.Animation, f int) error {
	last := int(math.Ceil(a.Duration()*p.FPS() - 1e-6))
	if cl := p.Meta.Clips[a.Name]; cl != nil && cl.Check() == nil {
		last = cl.Frames
	}
	if f < 0 || f > last {
		return fmt.Errorf("%s has no frame %d: give 0 to %d (its end)", a.Name, f, last)
	}
	return nil
}

// frameTime is the time of a frame of an animation: by its clip, else at the skeleton's rate.
func frameTime(p *project.Project, anim string, f int) float64 {
	if cl := p.Meta.Clips[anim]; cl != nil && cl.Check() == nil {
		return cl.FrameTime(f)
	}
	return project.FrameTime(f, p.FPS())
}

type animSummary struct {
	Name   string        `json:"name"`
	Keys   int           `json:"keys"`
	Length float64       `json:"length"` // seconds to the last key
	Clip   *project.Clip `json:"clip,omitempty"`
}

type summaryInfo struct {
	Project string            `json:"project"`
	Step    int               `json:"step"`
	Canvas  [2]float64        `json:"canvas"`
	Root    [2]float64        `json:"root"`
	Bones   int               `json:"bones"`
	Slots   int               `json:"slots"`
	Meshes  int               `json:"meshes"`
	IK      []string          `json:"ik,omitempty"`
	Anims   []animSummary     `json:"anims,omitempty"`
	Refs    []string          `json:"refs,omitempty"`
	Feet    []string          `json:"feet,omitempty"`
	Grips   []project.Grip    `json:"grips,omitempty"`
	Limits  []project.Limit   `json:"limits,omitempty"`
	Ground  *float64          `json:"ground,omitempty"`
	Allow   []project.Allowed `json:"allow,omitempty"`
	Dropped []string          `json:"dropped,omitempty"`
	Notes   []string          `json:"notes,omitempty"`
}

func summarize(c *call, p *project.Project) summaryInfo {
	sk := p.Sk
	s := summaryInfo{Project: c.env.Rel(p.Dir), Step: p.LastStep(), Canvas: p.Meta.Canvas, Root: p.Meta.Root,
		Bones: len(sk.Bones), Slots: len(sk.Slots), Refs: project.SortedKeys(p.Meta.Refs), Feet: p.Meta.Feet, Grips: p.Meta.Grips, Limits: p.Meta.Limits, Ground: p.Meta.Ground, Allow: p.Meta.Allow, Dropped: dropped(p)}
	for _, sl := range sk.Slots {
		for _, a := range sl.Attachments {
			if a.Type == model.Mesh {
				s.Meshes++
			}
		}
	}
	for _, k := range sk.IK {
		s.IK = append(s.IK, k.Name)
	}
	for _, a := range sk.Anims {
		s.Anims = append(s.Anims, animSummary{Name: a.Name, Keys: keyCount(a), Length: geom.Round(a.Duration(), 4), Clip: p.Meta.Clips[a.Name]})
	}
	if p.Guessed() {
		s.Notes = []string{"there is no " + project.MetaFile + ": canvas and root are a guess from the setup pose, and the next change writes them down"}
	}
	return s
}

func keyCount(a *model.Animation) int {
	n := len(a.DrawOrder) + len(a.Events)
	for _, t := range a.Bones {
		for _, k := range t.Ch {
			n += len(k)
		}
	}
	for _, t := range a.Slots {
		n += len(t.Attachment) + len(t.RGBA) + len(t.RGB) + len(t.Alpha)
	}
	for _, t := range a.Deform {
		n += len(t.Keys)
	}
	for _, t := range a.IK {
		n += len(t.Keys)
	}
	return n
}

type boneInfo struct {
	Name    string     `json:"name"`
	Parent  string     `json:"parent,omitempty"`
	From    [2]float64 `json:"from"`
	To      [2]float64 `json:"to"`
	Angle   float64    `json:"angle"`
	Length  float64    `json:"length"`
	Inherit string     `json:"inherit,omitempty"`
}

type pictureInfo struct {
	Name     string     `json:"name"`
	Image    string     `json:"image,omitempty"` // when it differs from the name
	Mesh     bool       `json:"mesh,omitempty"`
	Vertices int        `json:"vertices,omitempty"`
	Weights  []string   `json:"weights,omitempty"`
	Box      [4]float64 `json:"box"` // canvas px it covers in the setup pose: x0, y0, x1, y1
}

type slotInfo struct {
	Name     string        `json:"name"`
	Bone     string        `json:"bone"`
	Shows    string        `json:"shows"`
	Pictures []pictureInfo `json:"pictures,omitempty"`
	Color    string        `json:"color,omitempty"`
	Blend    string        `json:"blend,omitempty"`
}

type ikInfo struct {
	Name     string   `json:"name"`
	Bones    []string `json:"bones"`
	Target   string   `json:"target"`
	Mix      float64  `json:"mix"`
	Bend     string   `json:"bend"`
	Softness float64  `json:"softness,omitempty"`
	Stretch  bool     `json:"stretch,omitempty"`
	Compress bool     `json:"compress,omitempty"`
}

func bonesOf(p *project.Project, ps *pose.Pose) []boneInfo {
	sk := p.Sk
	var out []boneInfo
	for i, b := range sk.Bones {
		w := ps.World[i]
		tip := w.Apply(geom.Vec{X: b.Length})
		bi := boneInfo{Name: b.Name, From: p.ToCanvas(w.Origin()), To: p.ToCanvas(tip), Angle: geom.Round(w.Rotation(), 2),
			Length: geom.Round(w.ApplyVector(geom.Vec{X: b.Length}).Len(), 2)}
		if b.Parent >= 0 {
			bi.Parent = sk.Bones[b.Parent].Name
		}
		if b.Inherit != "" && b.Inherit != model.InheritNormal {
			bi.Inherit = b.Inherit
		}
		out = append(out, bi)
	}
	return out
}

func rigInfo(p *project.Project) any {
	sk := p.Sk
	ps := pose.New(sk)
	var slots []slotInfo
	for s, sl := range sk.Slots {
		si := slotInfo{Name: sl.Name, Bone: sk.Bones[sl.Bone].Name, Shows: sl.Attachment}
		if sl.Color != [4]float64{1, 1, 1, 1} {
			si.Color = hexColor(sl.Color[:])
		}
		if sl.Blend != "" && sl.Blend != "normal" {
			si.Blend = sl.Blend
		}
		for _, a := range sl.Attachments {
			pi := pictureInfo{Name: a.Name, Mesh: a.Type == model.Mesh}
			if a.Image() != a.Name {
				pi.Image = a.Image()
			}
			if pi.Mesh {
				pi.Vertices = a.VertexCount()
				seen := map[int]bool{}
				for _, v := range a.Weights {
					for _, w := range v {
						if !seen[w.Bone] {
							seen[w.Bone] = true
							pi.Weights = append(pi.Weights, sk.Bones[w.Bone].Name)
						}
					}
				}
			}
			b := emptyBox()
			for _, v := range ps.WorldVertices(s, a) {
				q := p.ToCanvas(v)
				b.add(q[0], q[1])
			}
			pi.Box = [4]float64{math.Floor(b.minX), math.Floor(b.minY), math.Ceil(b.maxX), math.Ceil(b.maxY)}
			si.Pictures = append(si.Pictures, pi)
		}
		slots = append(slots, si)
	}
	var iks []ikInfo
	for _, k := range sk.IK {
		ik := ikInfo{Name: k.Name, Target: sk.Bones[k.Target].Name, Mix: k.Mix, Bend: "negative", Softness: k.Softness, Stretch: k.Stretch, Compress: k.Compress}
		if k.BendPositive {
			ik.Bend = "positive"
		}
		for _, b := range k.Bones {
			ik.Bones = append(ik.Bones, sk.Bones[b].Name)
		}
		iks = append(iks, ik)
	}
	return map[string]any{"bones": bonesOf(p, ps), "slots": slots, "ik": iks}
}

func poseInfo(p *project.Project, ps *pose.Pose, at string) any {
	sk := p.Sk
	setup := pose.New(sk)
	out := map[string]any{"pose": at, "bones": bonesOf(p, ps)}
	shows := map[string]string{}
	for s, sl := range sk.Slots {
		if ps.Attachment[s] != setup.Attachment[s] {
			shows[sl.Name] = ps.Attachment[s]
		}
	}
	if len(shows) > 0 {
		out["shows"] = shows
	}
	for i, s := range ps.DrawOrder {
		if setup.DrawOrder[i] != s {
			var order []string
			for _, k := range ps.DrawOrder {
				order = append(order, sk.Slots[k].Name)
			}
			out["draw_order"] = order
			break
		}
	}
	return out
}

// keyLines writes an animation's keys as text, a line a timeline.
func keyLines(p *project.Project, a *model.Animation) []string {
	sk := p.Sk
	cl := p.Meta.Clips[a.Name]
	if cl != nil && cl.Check() != nil {
		cl = nil
	}
	var lines []string
	head := fmt.Sprintf("%s: keys to %.4g s", a.Name, a.Duration())
	if cl != nil {
		head += fmt.Sprintf("; clip %d frames at %s (%.4g s)", cl.Frames, cl.Timing(), cl.Duration())
		if cl.Loop {
			head += ", loop"
		}
		if len(cl.Hit) > 0 {
			head += fmt.Sprintf(", hit %v", cl.Hit)
		}
	} else {
		head += fmt.Sprintf("; no clip: frames at %g fps", p.FPS())
	}
	lines = append(lines, head)
	at := func(t float64) string {
		f, ft := 0, 0.0
		if cl != nil {
			f = cl.FrameAt(t)
			ft = cl.FrameTime(f)
		} else {
			f = int(math.Round(t * p.FPS()))
			ft = project.FrameTime(f, p.FPS())
		}
		if math.Abs(ft-t) < 5e-4 {
			return fmt.Sprintf("f%d", f)
		}
		return fmt.Sprintf("%.4gs", t)
	}
	keys := func(ks []model.Key, value func(model.Key) string) string {
		var parts []string
		for i, k := range ks {
			s := at(k.Time) + " " + value(k)
			if i+1 < len(ks) {
				if c := curveName(k.Curve); c != "" {
					s += " " + c
				}
			}
			parts = append(parts, s)
		}
		return strings.Join(parts, ", ")
	}
	nums := func(k model.Key) string {
		var v []string
		for _, x := range k.V {
			v = append(v, fmt.Sprintf("%g", geom.Round(x, 2)))
		}
		return strings.Join(v, ",")
	}
	for _, t := range a.Bones {
		for _, ch := range model.BoneChannels {
			if ks := t.Ch[ch]; len(ks) > 0 {
				lines = append(lines, fmt.Sprintf("bone %s %s: %s", sk.Bones[t.Bone].Name, ch, keys(ks, nums)))
			}
		}
	}
	for _, t := range a.IK {
		var parts []string
		for _, k := range t.Keys {
			s := fmt.Sprintf("%s mix %g", at(k.Time), geom.Round(k.V[0], 3))
			if len(k.V) > 1 && k.V[1] != 0 {
				s += fmt.Sprintf(" softness %g", geom.Round(k.V[1], 2))
			}
			if k.BendPositive {
				s += " bend positive"
			} else {
				s += " bend negative"
			}
			parts = append(parts, s)
		}
		lines = append(lines, fmt.Sprintf("ik %s: %s", sk.IK[t.IK].Name, strings.Join(parts, ", ")))
	}
	for _, t := range a.Slots {
		name := sk.Slots[t.Slot].Name
		if len(t.Attachment) > 0 {
			var parts []string
			for _, k := range t.Attachment {
				shown := k.Name
				if shown == "" {
					shown = `""`
				}
				parts = append(parts, at(k.Time)+" "+shown)
			}
			lines = append(lines, fmt.Sprintf("slot %s shows: %s", name, strings.Join(parts, ", ")))
		}
		hex := func(k model.Key) string { return hexColor(k.V) }
		for _, ch := range []struct {
			name string
			ks   []model.Key
		}{{"color", t.RGBA}, {"rgb", t.RGB}, {"alpha", t.Alpha}} {
			if len(ch.ks) > 0 {
				lines = append(lines, fmt.Sprintf("slot %s %s: %s", name, ch.name, keys(ch.ks, hex)))
			}
		}
	}
	for _, t := range a.Deform {
		var parts []string
		for _, k := range t.Keys {
			parts = append(parts, at(k.Time))
		}
		lines = append(lines, fmt.Sprintf("deform %s/%s: %s", sk.Slots[t.Slot].Name, t.Attachment, strings.Join(parts, ", ")))
	}
	for _, k := range a.DrawOrder {
		var order []string
		for _, s := range pose.ApplyDrawOrder(len(sk.Slots), k.Offsets) {
			order = append(order, sk.Slots[s].Name)
		}
		if k.Offsets == nil {
			lines = append(lines, fmt.Sprintf("draw order %s: setup", at(k.Time)))
			continue
		}
		lines = append(lines, fmt.Sprintf("draw order %s (bottom first): %s", at(k.Time), strings.Join(order, " ")))
	}
	for _, e := range a.Events {
		lines = append(lines, fmt.Sprintf("event %s: %s", e.Name, at(e.Time)))
	}
	return lines
}

// curveName names a curve for key lines ("" for linear).
func curveName(c model.Curve) string {
	switch c.Kind {
	case model.Linear:
		return ""
	case model.Stepped:
		return "stepped"
	}
	var out []string // a shape for each value, or one for all
	for _, b := range c.B {
		s := fmt.Sprintf("[%g,%g,%g,%g]", geom.Round(b[0], 3), geom.Round(b[1], 3), geom.Round(b[2], 3), geom.Round(b[3], 3))
		for _, n := range []struct {
			name string
			c    model.Curve
		}{{"ease", model.CurveEaseInOut}, {"ease-in", model.CurveEaseIn}, {"ease-out", model.CurveEaseOut}} {
			if off := func(i int) float64 { return math.Abs(b[i] - n.c.B[0][i]) }; max(off(0), off(1), off(2), off(3)) < 2e-3 { // the file rounds
				s = n.name
			}
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return strings.Join(out, " ")
}

func hexColor(v []float64) string {
	var s strings.Builder
	for _, x := range v {
		fmt.Fprintf(&s, "%02x", int(math.Round(math.Max(0, math.Min(1, x))*255)))
	}
	return s.String()
}

type opHelp struct {
	Op      string   `json:"op"`
	Summary string   `json:"summary"`
	Fields  []string `json:"fields"`
}

func opsHelp() any {
	var out []opHelp
	for _, s := range ops.Specs() {
		out = append(out, opHelp{Op: s.Name, Summary: s.Summary, Fields: s.Fields})
	}
	return map[string]any{
		"ops": out,
		"notes": []string{
			"edit takes a list of ops, applied in order and saved together as one history step; if one fails, nothing changes",
			"points are canvas px (Y down), as the pictures were drawn; angles are screen degrees counter-clockwise from +x",
			"frame counts in the animation's clip (its frame times), else at the skeleton's frame rate",
		},
	}
}

// dropped is what the project's skeleton file, or the file it was imported from, had and
// huesos does not keep.
func dropped(p *project.Project) []string {
	out := slices.Clone(p.Dropped)
	for _, d := range p.Meta.Dropped {
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}
