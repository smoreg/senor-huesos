// SPDX-License-Identifier: MIT OR Apache-2.0

package tools

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/jsonx"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/ops"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

func init() {
	register(&Tool{
		Name: "render",
		Description: "Draw a project. One of: the setup pose (default); an animation's frame, time, frames or every frame (sheet); " +
			"poses given like the edit op pose, without saving; a joint swept through angles; every picture with its slot (parts). " +
			"All shots share one view. Overlays: " + overlayNames + ". A reference picture beside or over; compare with a history step " +
			"(the step, now, and the pixels that changed in red).",
		Schema: schema(
			"project!: string: project folder",
			"anim: string: animation",
			"frame: integer: frame of its clip",
			"time: number: seconds",
			"frames: array:integer: frames",
			"sheet: boolean: every frame of the clip",
			"poses: array:object: poses as the pose op takes them (bones, ik, slots), each from the setup pose",
			"sweep: object: {bone, step: degrees (default 15), limit: degrees each way (default 90)}: the bone turned from its pose",
			"parts: boolean: every picture of every slot, captioned slot/picture (bone)",
			"overlays: array:string: "+overlayNames,
			"ref: string: reference picture to draw beside; without an anim, the moment it shows",
			"ref_over: boolean: draw the reference over the figure at half opacity instead",
			"compare: integer: history step to compare with",
			"hidden: array:string: slots not to draw",
			"size: integer: longest side of a shot, px (default 512 for one, smaller for many)",
		),
		run: render,
	})
}

type sweepArgs struct {
	Bone  string  `json:"bone"`
	Step  float64 `json:"step"`
	Limit float64 `json:"limit"`
}

type renderArgs struct {
	Project  string            `json:"project"`
	Anim     string            `json:"anim"`
	Frame    *int              `json:"frame"`
	Time     *float64          `json:"time"`
	Frames   []int             `json:"frames"`
	Sheet    bool              `json:"sheet"`
	Poses    []json.RawMessage `json:"poses"`
	Sweep    *sweepArgs        `json:"sweep"`
	Parts    bool              `json:"parts"`
	Overlays []string          `json:"overlays"`
	Ref      string            `json:"ref"`
	RefOver  bool              `json:"ref_over"`
	Compare  int               `json:"compare"`
	Hidden   []string          `json:"hidden"`
	Size     int               `json:"size"`
}

// misfit refuses arguments that ask for different things, or do nothing beside another.
func (a *renderArgs) misfit() error {
	var what []string
	for _, x := range []struct {
		name  string
		given bool
	}{{"frame", a.Frame != nil}, {"time", a.Time != nil}, {"frames", a.Frames != nil}, {"sheet", a.Sheet}} {
		if x.given {
			what = append(what, x.name)
		}
	}
	if len(what) > 1 {
		return fmt.Errorf("give one of %s", strings.Join(what, ", "))
	}
	anim := map[string]bool{"anim": a.Anim != "", "frame": a.Frame != nil, "time": a.Time != nil, "frames": a.Frames != nil, "sheet": a.Sheet}
	switch {
	case a.Parts:
		anim["poses"], anim["sweep"], anim["overlays"], anim["ref"], anim["compare"], anim["hidden"] =
			a.Poses != nil, a.Sweep != nil, a.Overlays != nil, a.Ref != "", a.Compare != 0, a.Hidden != nil
		return unused("parts", anim)
	case a.Poses != nil:
		anim["sweep"] = a.Sweep != nil
		return unused("poses", anim)
	case a.Sweep != nil:
		return unused("sweep", map[string]bool{"frames": a.Frames != nil, "sheet": a.Sheet})
	}
	if a.RefOver && a.Ref == "" {
		return fmt.Errorf("ref_over needs ref: the reference to draw over")
	}
	if a.Ref != "" && a.Compare != 0 {
		return fmt.Errorf("give ref or compare, not both")
	}
	return nil
}

func render(c *call) (any, error) {
	var a renderArgs
	if err := c.decode("render", &a); err != nil {
		return nil, err
	}
	p, err := c.project(a.Project)
	if err != nil {
		return nil, err
	}
	c.lap("render")
	if err := a.misfit(); err != nil {
		return nil, err
	}
	if a.Parts {
		return partsSheet(c, p, a.Size)
	}
	if err := knownSlots(p, a.Hidden); err != nil {
		return nil, err
	}
	shots, notes, err := shotsOf(c, p, a)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"shots": captions(shots)}
	l := look{overlays: a.Overlays, hidden: a.Hidden, size: cellSize(len(shots), a.Size), lost: map[string]bool{}, trails: trailsOf(p, a.Anim, a.Overlays)}
	if a.Compare > 0 { // three cells a shot
		l.size = min(l.size, cellSize(3*len(shots), l.size))
	}
	b := frameBox(shots, l)
	var ref *project.Drawing
	if a.Ref != "" {
		if ref, err = loadRef(p, a.Ref); err != nil {
			return nil, err
		}
		b.join(refBox(p, ref))
	}
	var old *project.Project
	var oldShots []shot
	if a.Compare > 0 {
		if old, err = p.AtStep(a.Compare); err != nil {
			return nil, err
		}
		notes = append(notes, old.Notes...)
		a2 := a
		a2.Compare = 0
		if oldShots, _, err = shotsOf(c, old, a2); err != nil {
			return nil, fmt.Errorf("step %d: %w", a.Compare, err)
		}
		b.join(frameBox(oldShots, l))
	}
	if len(notes) > 0 {
		out["notes"] = notes
	}
	v, w, h := fit(b, l.size)
	if old != nil { // captions come after the comparison
		for i := range shots {
			shots[i].caption = ""
		}
		for i := range oldShots {
			oldShots[i].caption = ""
		}
	}
	now, err := cells(p, shots, l, v, w, h)
	if err != nil {
		return nil, err
	}
	var row []*raster.Canvas
	switch {
	case old != nil:
		then, err := cells(old, oldShots, l, v, w, h)
		if err != nil {
			return nil, err
		}
		names := out["shots"].([]string)
		changed := 0
		for i := range now {
			if i >= len(then) {
				break
			}
			diff, n := changes(then[i], now[i])
			changed += n
			raster.Label(then[i], fmt.Sprintf("step %d: %s", a.Compare, names[i]))
			raster.Label(now[i], "now: "+names[i])
			raster.Label(diff, fmt.Sprintf("changed %d px", n))
			row = append(row, then[i], now[i], diff)
		}
		out["changed_px"] = changed
		noteLost(out, p, l.lost)
		c.lap("draw")
		return out, c.picture("compare.png", sheet(row, 3))
	case ref != nil && a.RefOver:
		for _, cv := range now {
			ref.Draw(cv, p, v, 0.5)
		}
		row = now
	case ref != nil:
		row = append([]*raster.Canvas{refCell(p, ref, "ref "+a.Ref, v, w, h)}, now...)
	default:
		row = now
	}
	out["view"] = map[string]any{"px_per_canvas_px": geom.Round(v.S, 4), "cell": [2]int{w, h}}
	noteLost(out, p, l.lost)
	return out, c.picture("render.png", sheet(row, columns(len(row))))
}

// noteLost tells which part pictures could not be read and were drawn as magenta outlines.
func noteLost(out map[string]any, p *project.Project, lost map[string]bool) {
	if len(lost) == 0 {
		return
	}
	names := slices.Sorted(maps.Keys(lost))
	notes, _ := out["notes"].([]string)
	for _, n := range names {
		_, err := p.Texture(n)
		notes = append(notes, fmt.Sprintf("%v (%s): drawn as a magenta outline", err, p.ImageFile(n)))
	}
	out["notes"], out["missing_pictures"] = notes, names
}

// shotsOf builds the poses a render asks for.
func shotsOf(c *call, p *project.Project, a renderArgs) ([]shot, []string, error) {
	sk := p.Sk
	switch {
	case len(a.Poses) > 0:
		return posesShots(c, p, a.Poses)
	case a.Sweep != nil:
		return sweepShots(p, a)
	case a.Anim == "":
		if a.Frame != nil || a.Time != nil || len(a.Frames) > 0 || a.Sheet {
			return nil, nil, fmt.Errorf("frames need an anim (%s)", animNames(p))
		}
		if r := p.Meta.Refs[a.Ref]; r != nil && r.Anim != "" { // the moment the reference shows
			an, err := animation(p, r.Anim)
			if err != nil {
				return nil, nil, fmt.Errorf("reference %s: %w", a.Ref, err)
			}
			return []shot{{pose.At(sk, an, r.Time), momentName(p, an, r.Time)}}, nil, nil
		}
		return []shot{{pose.New(sk), "setup"}}, nil, nil
	}
	an, err := animation(p, a.Anim)
	if err != nil {
		return nil, nil, err
	}
	var frames []int
	switch {
	case a.Sheet:
		times, _ := p.FrameTimes(an)
		for i := range times {
			frames = append(frames, i)
		}
	case len(a.Frames) > 0:
		frames = a.Frames
	case a.Time != nil:
		t, label, err := momentOf(p, an, nil, a.Time)
		if err != nil {
			return nil, nil, err
		}
		return []shot{{pose.At(sk, an, t), label}}, nil, nil
	case a.Frame != nil:
		frames = []int{*a.Frame}
	default:
		frames = []int{0}
	}
	if len(frames) > 48 {
		return nil, nil, fmt.Errorf("%d frames: draw at most 48 at once", len(frames))
	}
	var shots []shot
	for _, f := range frames {
		if err := hasFrame(p, an, f); err != nil {
			return nil, nil, err
		}
		t := frameTime(p, an.Name, f)
		shots = append(shots, shot{pose.At(sk, an, t), fmt.Sprintf("f%d %.3gs", f, t)})
	}
	return shots, nil, nil
}

// posesShots poses the setup pose by pose ops, one animation a pose, without saving.
func posesShots(c *call, p *project.Project, poses []json.RawMessage) ([]shot, []string, error) {
	if len(poses) > 24 {
		return nil, nil, fmt.Errorf("%d poses: draw at most 24 at once", len(poses))
	}
	var list []map[string]any
	for i, raw := range poses {
		var spec map[string]any
		if err := json.Unmarshal(raw, &spec); err != nil {
			return nil, nil, fmt.Errorf("pose %d: %w", i, jsonx.Explain(raw, &spec, err))
		}
		for _, k := range []string{"op", "anim", "time", "frame"} {
			delete(spec, k)
		}
		name := fmt.Sprintf("~pose%d", i)
		spec["op"], spec["anim"], spec["time"] = "pose", name, 0
		list = append(list, map[string]any{"op": "anim", "name": name}, spec)
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return nil, nil, err
	}
	q, res, err := ops.Try(p, c.env.Root, raw)
	if err != nil {
		return nil, nil, err
	}
	var shots []shot
	for i := range poses {
		shots = append(shots, shot{pose.At(q.Sk, q.Sk.Anim(fmt.Sprintf("~pose%d", i)), 0), fmt.Sprintf("pose %d", i)})
	}
	return shots, res.Notes, nil
}

// sweepShots turns a bone through angles from its pose in the setup or an animation frame.
func sweepShots(p *project.Project, a renderArgs) ([]shot, []string, error) {
	sw := a.Sweep
	b := p.Sk.BoneIndex(sw.Bone)
	if b < 0 {
		return nil, nil, fmt.Errorf("sweep: no bone %q", sw.Bone)
	}
	step, limit := sw.Step, sw.Limit
	if step <= 0 {
		step = 15
	}
	if limit <= 0 {
		limit = 90
	}
	if limit/step > 12 {
		return nil, nil, fmt.Errorf("sweep: %g° each way by %g° is too many shots; at most 12 each way", limit, step)
	}
	var an *model.Animation
	t := 0.0
	if a.Anim != "" {
		var err error
		if an, err = animation(p, a.Anim); err != nil {
			return nil, nil, err
		}
		if t, _, err = momentOf(p, an, a.Frame, a.Time); err != nil {
			return nil, nil, err
		}
	}
	var shots []shot
	for k := -int(limit / step); k <= int(limit/step); k++ {
		angle := float64(k) * step
		ps := &pose.Pose{Sk: p.Sk}
		ps.Reset()
		if an != nil {
			ps.Apply(an, t, 1)
		}
		ps.Local[b].Rotation += angle
		ps.UpdateWorld()
		shots = append(shots, shot{ps, fmt.Sprintf("%s %+g°", sw.Bone, angle)})
	}
	return shots, nil, nil
}

// partsSheet draws every picture of every slot, captioned.
func partsSheet(c *call, p *project.Project, size int) (any, error) {
	sk := p.Sk
	if size <= 0 {
		size = 160
	}
	pictures := 0
	for _, sl := range sk.Slots {
		pictures += len(sl.Attachments)
	}
	size = cellSize(pictures, size)
	var cs []*raster.Canvas
	var list []string
	for _, sl := range sk.Slots {
		for _, a := range sl.Attachments {
			cv := raster.NewCanvas(size, size+raster.TextHeight+4)
			cv.Checker(8, [4]float64{0.4, 0.4, 0.44, 1}, [4]float64{0.5, 0.5, 0.54, 1})
			name := sl.Name + "/" + a.Name
			if tex, err := p.Texture(a.Image()); err == nil {
				s := min(float64(size-8)/float64(tex.W), float64(size-8)/float64(tex.H))
				s = min(s, 1)
				cv.Blit(tex, (float64(size)-float64(tex.W)*s)/2, raster.TextHeight+4+(float64(size)-float64(tex.H)*s)/2, s, 1)
			} else {
				name += " (missing)"
			}
			label := name + " (" + sk.Bones[sl.Bone].Name + ")"
			raster.Label(cv, label)
			cs = append(cs, cv)
			list = append(list, label)
		}
	}
	if len(cs) == 0 {
		return nil, fmt.Errorf("the project has no pictures yet")
	}
	c.lap("draw")
	return map[string]any{"parts": list}, c.picture("parts.png", sheet(cs, columns(len(cs))+2))
}

func captions(shots []shot) []string {
	out := make([]string, len(shots))
	for i, s := range shots {
		out[i] = s.caption
	}
	return out
}

// knownSlots refuses names of slots the project lacks.
func knownSlots(p *project.Project, names []string) error {
	for _, n := range names {
		if p.Sk.SlotIndex(n) < 0 {
			return fmt.Errorf("no slot %q", n)
		}
	}
	return nil
}

// loadRef reads a reference picture of the project.
func loadRef(p *project.Project, name string) (*project.Drawing, error) {
	r := p.Meta.Refs[name]
	if r == nil {
		refs := project.SortedKeys(p.Meta.Refs)
		if len(refs) == 0 {
			return nil, fmt.Errorf("no reference %q: the project has none (add one with the ref op)", name)
		}
		return nil, fmt.Errorf("no reference %q (there are: %s)", name, strings.Join(refs, ", "))
	}
	img, err := p.Picture(p.RefPath(r))
	if err != nil {
		return nil, err
	}
	return p.Drawing(r, img)
}
