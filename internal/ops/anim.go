// SPDX-License-Identifier: MIT OR Apache-2.0

package ops

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
)

func init() {
	register(&Spec{Name: "anim", Summary: "create an animation (empty or a copy of another), or delete one",
		Fields: []string{"name: animation", "from: animation to copy", "delete: true"}, new: func() Op { return &animOp{} }})
	register(&Spec{Name: "clip", Summary: "set the game's contract for an animation: frame count, frame times, loop, hit frames, events, strip cell",
		Fields: []string{"anim: animation", "frames: frame count", "fps: frames per second, when all frames last as long",
			"durations: [seconds] each frame lasts, when they differ (one a frame)", "loop: true if the last frame leads back to the first",
			"hit: [frames] where a hit lands", "events: {name: [frames]} (also written as event keys)", "cell: strip cell size, px",
			"feet: y of the ground line in a cell, px", "scale: strip px per canvas px", "remove: true"},
		new: func() Op { return &clipOp{} }})
	register(&Spec{Name: "pose", Summary: "key bones (and IK, slots) at one moment: by angle, by points on the canvas (a wrist by reach), or by key values; parents are posed first, and each point is reported if the bone cannot reach it",
		Fields: []string{"anim: animation", "time: seconds | frame: frame of the clip",
			"bones: {bone: {angle: screen degrees counter-clockwise from +x | tip: [x, y] to point at | rotate: key value | reach: [x, y] its tip goes there, its parent bending with it (bend: auto | positive | negative); at: [x, y] where the origin should be | move: [dx, dy] canvas px off its place on its parent | translate: [x, y] key value; scale: [sx, sy]; curve}}",
			"ik: {constraint: {mix, softness, bend: positive | negative, stretch, compress}}",
			"slots: {slot: {show: attachment (\"\" hides), color: RRGGBBAA}}",
			"curve: curve of every key written: linear | stepped | ease | ease-in | ease-out | [x1, y1, x2, y2] (an existing key keeps its curve when none is given)"},
		new: func() Op { return &poseOp{} }})
	register(&Spec{Name: "delete_keys", Summary: "delete keys at moments: of the named bones, slots and IK, or every key there",
		Fields: []string{"anim: animation", "time | frame | times: [s] | frames: [n]", "bones: [bone] (\"*\" every bone)", "channels: [rotate, translate, scale, shear] (default all)",
			"slots: [slot]", "ik: [constraint]"},
		new: func() Op { return &deleteKeys{} }})
	register(&Spec{Name: "curve", Summary: "set the curve from keys at a moment to the next keys",
		Fields: []string{"anim: animation", "time | frame", "curve: linear | stepped | ease | ease-in | ease-out | [x1, y1, x2, y2]", "bones: [bone] (default every bone keyed there)", "channels: [rotate, translate, scale, shear]"},
		new:    func() Op { return &curveOp{} }})
	register(&Spec{Name: "retime", Summary: "move keys in time by a piecewise-linear map: [[old, new], ...] in frames (or seconds); keys before the first or after the last pair shift with it",
		Fields: []string{"anim: animation", "map: [[old, new], ...]", "unit: frame (default) | time"},
		new:    func() Op { return &retimeOp{} }})
	register(&Spec{Name: "copy_pose", Summary: "key the pose of one moment at another (to hold a pose or close a loop)",
		Fields: []string{"anim: animation", "from_frame | from_time", "to_frame | to_time", "from_anim: animation to copy from (default anim; \"setup\" for the setup pose, with no from_frame)", "bones: [bone] (default every bone keyed in either)", "curve: curve of the new keys"},
		new:    func() Op { return &copyPose{} }})
	register(&Spec{Name: "event", Summary: "put an event key at a moment (creating the event), or delete it",
		Fields: []string{"anim: animation", "name: event", "time | frame", "int, float, string: values", "delete: true"},
		new:    func() Op { return &eventOp{} }})
	register(&Spec{Name: "draw_order_key", Summary: "change the draw order from a moment: move a slot over or under another, give the whole order, or go back to the setup order",
		Fields: []string{"anim: animation", "time | frame", "slot: name, with before: slot | after: slot", "order: [every slot, bottom first]", "setup: true", "delete: true"},
		new:    func() Op { return &drawOrderKey{} }})
	register(&Spec{Name: "ref", Summary: "add or change a reference picture to compare a pose with (copied into the project), or remove it",
		Fields: []string{"name: reference", "image: PNG file", "at: [x, y] canvas point of its top-left (default [0, 0])", "scale: canvas px per image px (default 1)",
			"anim: the pose it shows (default the setup pose)", "time | frame", "flip: true if mirrored", "remove: true"},
		new: func() Op { return &refOp{} }})
}

// keyChannels are the bone channels the ops write: one value or two.
var keyChannels = []string{model.ChRotate, model.ChTranslate, model.ChScale, model.ChShear}

// splitOf names the one-value channels a two-value channel may be stored as.
func splitOf(ch string) (string, string) {
	switch ch {
	case model.ChTranslate:
		return model.ChTranslateX, model.ChTranslateY
	case model.ChScale:
		return model.ChScaleX, model.ChScaleY
	case model.ChShear:
		return model.ChShearX, model.ChShearY
	}
	return "", ""
}

// writeBoneKey keys channel ch of a bone timeline at t. A two-value channel stored split
// (translatex and translatey) is written split.
func writeBoneKey(tl *model.BoneTimeline, ch string, t float64, v []float64, cs *CurveSpec) {
	if x, y := splitOf(ch); x != "" && (len(tl.Ch[x]) > 0 || len(tl.Ch[y]) > 0) && len(tl.Ch[ch]) == 0 {
		tl.Ch[x] = setKey(tl.Ch[x], t, []float64{v[0]}, cs)
		tl.Ch[y] = setKey(tl.Ch[y], t, []float64{v[1]}, cs)
		return
	}
	tl.Ch[ch] = setKey(tl.Ch[ch], t, v, cs)
}

// sampleChannel is a channel's key value at t (rest when unkeyed), reading split channels too.
func sampleChannel(tl *model.BoneTimeline, ch string, t float64) []float64 {
	n := model.ChannelSize(ch)
	rest := model.ChannelRest(ch)
	out := make([]float64, n)
	for i := range out {
		out[i] = rest
	}
	if tl == nil {
		return out
	}
	if k := tl.Ch[ch]; len(k) > 0 {
		for i := range out {
			out[i] = model.SampleComponent(k, t, i, rest)
		}
	}
	if x, y := splitOf(ch); x != "" {
		if k := tl.Ch[x]; len(k) > 0 {
			out[0] = model.SampleComponent(k, t, 0, rest)
		}
		if k := tl.Ch[y]; len(k) > 0 {
			out[1] = model.SampleComponent(k, t, 0, rest)
		}
	}
	return out
}

type animOp struct {
	Name   string `json:"name"`
	From   string `json:"from"`
	Delete bool   `json:"delete"`
}

func (o *animOp) apply(c *Ctx) error {
	sk := c.P.Sk
	if o.Name == "" {
		return fmt.Errorf("name is needed")
	}
	if o.Delete {
		a, err := c.anim(o.Name)
		if err != nil {
			return err
		}
		for i, x := range sk.Anims {
			if x == a {
				sk.Anims = append(sk.Anims[:i], sk.Anims[i+1:]...)
				break
			}
		}
		if _, ok := c.P.Meta.Clips[o.Name]; ok {
			delete(c.P.Meta.Clips, o.Name)
			c.note("the clip contract of %s was removed too", o.Name)
		}
		for _, n := range project.SortedKeys(c.P.Meta.Refs) {
			if c.P.Meta.Refs[n].Anim == o.Name {
				c.note("reference %s shows a pose of %s, which is gone", n, o.Name)
			}
		}
		return nil
	}
	if sk.Anim(o.Name) != nil {
		return fmt.Errorf("animation %q exists", o.Name)
	}
	a := &model.Animation{Name: o.Name}
	if o.From != "" {
		src, err := c.anim(o.From)
		if err != nil {
			return err
		}
		a = src.Clone()
		a.Name = o.Name
	}
	sk.Anims = append(sk.Anims, a)
	return nil
}

type clipOp struct {
	Anim      string            `json:"anim"`
	Frames    *int              `json:"frames"`
	FPS       *float64          `json:"fps"`
	Durations *[]float64        `json:"durations"`
	Loop      *bool             `json:"loop"`
	Hit       *[]int            `json:"hit"`
	Events    *map[string][]int `json:"events"`
	Cell      *int              `json:"cell"`
	Feet      *int              `json:"feet"`
	Scale     *float64          `json:"scale"`
	Remove    bool              `json:"remove"`
}

func (o *clipOp) apply(c *Ctx) error {
	m := c.P.Meta
	if o.Anim == "" {
		return fmt.Errorf("anim is needed")
	}
	if o.Remove {
		if _, ok := m.Clips[o.Anim]; !ok {
			return fmt.Errorf("%s has no clip contract", o.Anim)
		}
		delete(m.Clips, o.Anim)
		return nil
	}
	if o.FPS != nil && o.Durations != nil {
		return fmt.Errorf("give fps or durations, not both")
	}
	cl := m.Clips[o.Anim]
	if cl == nil {
		if o.Frames == nil || o.FPS == nil && o.Durations == nil {
			return fmt.Errorf("a new clip needs frames, and fps or durations")
		}
		cl = &project.Clip{}
	} else {
		v := *cl
		cl = &v
	}
	if o.Frames != nil {
		cl.Frames = *o.Frames
	}
	if o.FPS != nil {
		cl.FPS, cl.Durations = *o.FPS, nil
	}
	if o.Durations != nil {
		cl.FPS, cl.Durations = 0, append([]float64(nil), *o.Durations...)
	}
	if o.Loop != nil {
		cl.Loop = *o.Loop
	}
	if o.Hit != nil {
		cl.Hit = append([]int(nil), *o.Hit...)
		sort.Ints(cl.Hit)
	}
	if o.Cell != nil {
		cl.Cell = *o.Cell
	}
	if o.Feet != nil {
		cl.FeetY = *o.Feet
	}
	if o.Scale != nil {
		cl.Scale = *o.Scale
	}
	if o.Events != nil {
		cl.Events = map[string][]int{}
		for n, f := range *o.Events {
			cl.Events[n] = append([]int(nil), f...)
			sort.Ints(cl.Events[n])
		}
	}
	if err := cl.Check(); err != nil {
		return err
	}
	if m.Clips == nil {
		m.Clips = map[string]*project.Clip{}
	}
	m.Clips[o.Anim] = cl
	a := c.P.Sk.Anim(o.Anim)
	if a == nil {
		c.note("there is no animation %s yet: make it with {\"op\": \"anim\", \"name\": %q}", o.Anim, o.Anim)
		return nil
	}
	if o.Events != nil {
		// The animation's event keys follow the contract.
		var keep []model.EventKey
		for _, e := range a.Events {
			if _, ok := cl.Events[e.Name]; !ok {
				keep = append(keep, e)
			}
		}
		for _, n := range project.SortedKeys(cl.Events) {
			if c.P.Sk.Event(n) == nil {
				c.P.Sk.Events = append(c.P.Sk.Events, &model.EventDef{Name: n})
			}
			for _, f := range cl.Events[n] {
				keep = append(keep, model.EventKey{Time: roundTime(cl.FrameTime(f)), Name: n})
			}
		}
		sort.SliceStable(keep, func(i, j int) bool { return keep[i].Time < keep[j].Time })
		a.Events = keep
	}
	if d := a.Duration(); d > cl.Duration()+5e-4 {
		c.note("%s has keys up to %.4g s, past the clip's %d frames (%.4g s at %s)", o.Anim, d, cl.Frames, cl.Duration(), cl.Timing())
	}
	return nil
}

// BoneSet poses one bone.
type BoneSet struct {
	Angle     *float64   `json:"angle"`
	Tip       *Pt        `json:"tip"`
	Rotate    *float64   `json:"rotate"`
	Reach     *Pt        `json:"reach"`
	Bend      string     `json:"bend"`
	At        *Pt        `json:"at"`
	Move      *Pt        `json:"move"`
	Translate *Pt        `json:"translate"`
	Scale     *Pt        `json:"scale"`
	Curve     *CurveSpec `json:"curve"`
}

// IKSet keys an IK constraint.
type IKSet struct {
	Mix      *float64 `json:"mix"`
	Softness *float64 `json:"softness"`
	Bend     string   `json:"bend"`
	Stretch  *bool    `json:"stretch"`
	Compress *bool    `json:"compress"`
}

// SlotSet keys a slot.
type SlotSet struct {
	Show  *string `json:"show"`
	Color string  `json:"color"`
}

type poseOp struct {
	Anim string `json:"anim"`
	When
	Bones map[string]*BoneSet `json:"bones"`
	IK    map[string]*IKSet   `json:"ik"`
	Slots map[string]*SlotSet `json:"slots"`
	Curve *CurveSpec          `json:"curve"`
}

// null names an entry that JSON gave null, or "".
func null[T any](m map[string]*T) string {
	for _, n := range project.SortedKeys(m) {
		if m[n] == nil {
			return n
		}
	}
	return ""
}

func (o *poseOp) apply(c *Ctx) error {
	for _, w := range [][2]string{{"bones", null(o.Bones)}, {"ik", null(o.IK)}, {"slots", null(o.Slots)}} {
		if w[1] != "" {
			return fmt.Errorf("%s: %s is null: say what to set on it, or leave it out", w[0], w[1])
		}
	}
	sk := c.P.Sk
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	t, err := c.at(o.Anim, o.When)
	if err != nil {
		return err
	}
	if len(o.Bones) == 0 && len(o.IK) == 0 && len(o.Slots) == 0 {
		return fmt.Errorf("nothing to key: give bones, ik or slots")
	}
	// IK first: it changes how the bones below it end up.
	for _, n := range project.SortedKeys(o.IK) {
		s := o.IK[n]
		ii := sk.IKIndex(n)
		if ii < 0 {
			var all []string
			for _, k := range sk.IK {
				all = append(all, k.Name)
			}
			return fmt.Errorf("no IK %q%s", n, suggest(n, all))
		}
		cur := pose.At(sk, a, t).IK[ii]
		if s.Mix != nil {
			if *s.Mix < 0 || *s.Mix > 1 {
				return fmt.Errorf("ik %s: mix is 0..1", n)
			}
			cur.Mix = *s.Mix
		}
		if s.Softness != nil {
			cur.Softness = *s.Softness
		}
		switch s.Bend {
		case "":
		case "positive":
			cur.BendPositive = true
		case "negative":
			cur.BendPositive = false
		default:
			return fmt.Errorf("ik %s: bend is positive or negative", n)
		}
		if s.Stretch != nil {
			cur.Stretch = *s.Stretch
		}
		if s.Compress != nil {
			cur.Compress = *s.Compress
		}
		var tl *model.IKTimeline
		for _, x := range a.IK {
			if x.IK == ii {
				tl = x
			}
		}
		if tl == nil {
			tl = &model.IKTimeline{IK: ii}
			a.IK = append(a.IK, tl)
		}
		key := model.IKKey{Key: model.Key{Time: t, V: []float64{cur.Mix, cur.Softness}}, BendPositive: cur.BendPositive, Compress: cur.Compress, Stretch: cur.Stretch}
		placed := false
		for i := range tl.Keys {
			if model.SameTime(tl.Keys[i].Time, t) {
				if o.Curve != nil && o.Curve.set {
					key.Curve = o.Curve.curve.Clone()
				} else {
					key.Curve = tl.Keys[i].Curve
				}
				tl.Keys[i] = key
				placed = true
			}
		}
		if !placed {
			if o.Curve != nil && o.Curve.set {
				key.Curve = o.Curve.curve.Clone()
			}
			tl.Keys = append(tl.Keys, key)
			sort.SliceStable(tl.Keys, func(i, j int) bool { return tl.Keys[i].Time < tl.Keys[j].Time })
		}
	}
	// Bones, parents first. A bone that reaches for a point turns its parent with it, so it is
	// solved at its parent's turn: before the parent's other children aim from where they end up.
	var order []int
	reaches := map[int]int{} // bones that reach, by parent
	for _, n := range project.SortedKeys(o.Bones) {
		bi, err := c.bone(n)
		if err != nil {
			return err
		}
		order = append(order, bi)
		if o.Bones[n] == nil {
			return fmt.Errorf("bone %s: nothing to key", n)
		}
		if o.Bones[n].Reach == nil {
			if o.Bones[n].Bend != "" {
				return fmt.Errorf("bone %s: bend goes with reach", n)
			}
			continue
		}
		par := sk.Bones[bi].Parent
		if par < 0 {
			return fmt.Errorf("bone %s: reach turns the parent too, and %s has none", n, n)
		}
		if other, twice := reaches[par]; twice {
			return fmt.Errorf("bones %s and %s both reach with %s", sk.Bones[other].Name, n, sk.Bones[par].Name)
		}
		reaches[par] = bi
	}
	for par := range reaches {
		if !slices.Contains(order, par) {
			order = append(order, par)
		}
	}
	sort.Ints(order)
	for _, bi := range order {
		name := sk.Bones[bi].Name
		s := o.Bones[name]
		if s != nil && s.Reach == nil {
			if err := c.poseBone(a, t, bi, s, o.Curve); err != nil {
				return fmt.Errorf("bone %s: %w", name, err)
			}
		}
		if child, ok := reaches[bi]; ok {
			if s != nil && (s.Angle != nil || s.Tip != nil || s.Rotate != nil || s.Reach != nil) {
				return fmt.Errorf("bone %s is turned by the reach of %s: give it no rotation of its own", name, sk.Bones[child].Name)
			}
			if err := c.reach(a, t, child, o.Bones[sk.Bones[child].Name], o.Curve); err != nil {
				return fmt.Errorf("bone %s: %w", sk.Bones[child].Name, err)
			}
		}
	}
	for _, n := range project.SortedKeys(o.Slots) {
		si, err := c.slot(n)
		if err != nil {
			return err
		}
		s := o.Slots[n]
		if s.Show == nil && s.Color == "" {
			return fmt.Errorf("slot %s: give show or color", n)
		}
		tl := a.SlotTimeline(si, true)
		if s.Show != nil {
			if *s.Show != "" {
				if _, err := c.attachment(si, *s.Show); err != nil {
					return err
				}
			}
			k := model.AttachmentKey{Time: t, Name: *s.Show}
			placed := false
			for i := range tl.Attachment {
				if model.SameTime(tl.Attachment[i].Time, t) {
					tl.Attachment[i], placed = k, true
				}
			}
			if !placed {
				tl.Attachment = append(tl.Attachment, k)
				sort.SliceStable(tl.Attachment, func(i, j int) bool { return tl.Attachment[i].Time < tl.Attachment[j].Time })
			}
		}
		if s.Color != "" {
			col, err := parseHex(s.Color)
			if err != nil {
				return err
			}
			tl.RGBA = setKey(tl.RGBA, t, col[:], o.Curve)
		}
	}
	return nil
}

// poseBone keys one bone at t from a BoneSet, reading the pose as it is at t.
func (c *Ctx) poseBone(a *model.Animation, t float64, bi int, s *BoneSet, opCurve *CurveSpec) error {
	sk := c.P.Sk
	b := sk.Bones[bi]
	cs := opCurve
	if s.Curve != nil {
		cs = s.Curve
	}
	count := func(xs ...bool) int {
		n := 0
		for _, x := range xs {
			if x {
				n++
			}
		}
		return n
	}
	if count(s.Angle != nil, s.Tip != nil, s.Rotate != nil) > 1 {
		return fmt.Errorf("give one of angle, tip, rotate")
	}
	if count(s.At != nil, s.Move != nil, s.Translate != nil) > 1 {
		return fmt.Errorf("give one of at, move, translate")
	}
	if count(s.Angle != nil, s.Tip != nil, s.Rotate != nil, s.At != nil, s.Move != nil, s.Translate != nil, s.Scale != nil) == 0 {
		return fmt.Errorf("nothing to key: give angle, tip or rotate; at, move or translate; scale")
	}
	tl := a.BoneTimeline(bi, true)
	if tl.Ch == nil {
		tl.Ch = map[string][]model.Key{}
	}
	// Translation first: the rotation aims from where the origin ends up.
	if s.At != nil || s.Move != nil || s.Translate != nil {
		var v [2]float64
		if s.Translate != nil {
			v = *s.Translate
		} else {
			p := pose.At(sk, a, t)
			pw := geom.IdentityAffine()
			if b.Parent >= 0 {
				pw = p.World[b.Parent]
			}
			if math.Abs(pw.Det()) < 1e-12 {
				return fmt.Errorf("its parent is scaled to nothing")
			}
			var o geom.Vec
			if s.At != nil {
				o = c.world(*s.At)
			} else {
				o = pw.Apply(geom.Vec{X: b.X, Y: b.Y}).Add(geom.Vec{X: s.Move[0], Y: -s.Move[1]})
			}
			l := pw.Inverse().Apply(o)
			v = [2]float64{geom.Round(l.X-b.X, 4), geom.Round(l.Y-b.Y, 4)}
		}
		writeBoneKey(tl, model.ChTranslate, t, v[:], cs)
	}
	if s.Scale != nil {
		writeBoneKey(tl, model.ChScale, t, []float64{s.Scale[0], s.Scale[1]}, cs)
	}
	if s.Angle != nil || s.Tip != nil || s.Rotate != nil {
		cur := sampleChannel(tl, model.ChRotate, t)[0]
		var v float64
		if s.Rotate != nil {
			v = *s.Rotate
		} else {
			p := pose.At(sk, a, t)
			origin := p.World[bi].Origin()
			var d geom.Vec
			if s.Angle != nil {
				d = geom.Vec{X: math.Cos(*s.Angle * geom.Deg), Y: math.Sin(*s.Angle * geom.Deg)}
			} else {
				d = c.world(*s.Tip).Sub(origin)
				if d.Len() < 1e-6 {
					return fmt.Errorf("tip is at the bone's origin")
				}
			}
			lin := geom.IdentityAffine()
			if b.Parent >= 0 {
				lin = pose.InheritLinear(p.World[b.Parent], b.Inherit)
			}
			if math.Abs(lin.Det()) < 1e-12 {
				return fmt.Errorf("its parent is scaled to nothing")
			}
			u := lin.Inverse().ApplyVector(d)
			// The bone's x axis points along rotation + shearX in its parent's axes.
			local := u.Angle() - p.Local[bi].ShearX
			v = geom.Round(unwrapNear(local-b.Rotation, cur), 4)
			if s.Tip != nil {
				q := pose.At(sk, a, t) // before this key: only the length matters here
				reach := q.World[bi].ApplyVector(geom.Vec{X: b.Length}).Len()
				if diff := d.Len() - reach; math.Abs(diff) > 1 {
					if diff > 0 {
						c.note("%s is %.0f px short of its point (length %.0f, distance %.0f)", b.Name, diff, reach, d.Len())
					} else {
						c.note("%s is %.0f px longer than the distance to its point (length %.0f, distance %.0f)", b.Name, -diff, reach, d.Len())
					}
				}
			}
		}
		writeBoneKey(tl, model.ChRotate, t, []float64{v}, cs)
		if ik := c.ikAt(a, t, bi); ik != "" {
			c.note("%s is bent by IK %s at this moment: its rotation key has no effect while the IK mix is 1; pose the target instead", b.Name, ik)
		}
	}
	return nil
}

// reach keys a bone and its parent at t so that the bone's tip comes to a point.
func (c *Ctx) reach(a *model.Animation, t float64, bi int, s *BoneSet, opCurve *CurveSpec) error {
	sk := c.P.Sk
	b := sk.Bones[bi]
	par := b.Parent
	if s.Angle != nil || s.Tip != nil || s.Rotate != nil || s.At != nil || s.Move != nil || s.Translate != nil || s.Scale != nil {
		return fmt.Errorf("reach sets its rotation: give at, move or scale in a pose op before")
	}
	for _, x := range []int{par, bi} {
		if ik := c.ikAt(a, t, x); ik != "" {
			return fmt.Errorf("IK %s bends %s at this moment: pose its target instead", ik, sk.Bones[x].Name)
		}
	}
	cs := opCurve
	if s.Curve != nil {
		cs = s.Curve
	}
	// joints are the shoulder, elbow and wrist of the two bones in a pose.
	joints := func(p *pose.Pose) (geom.Vec, geom.Vec, geom.Vec) {
		return p.World[par].Origin(), p.World[bi].Origin(), p.World[bi].Apply(geom.Vec{X: b.Length})
	}
	// turn keys bone x so that what points along from points along to.
	turn := func(p *pose.Pose, x int, from, to geom.Vec) error {
		lin := geom.IdentityAffine()
		if up := sk.Bones[x].Parent; up >= 0 {
			lin = pose.InheritLinear(p.World[up], sk.Bones[x].Inherit)
		}
		if math.Abs(lin.Det()) < 1e-12 {
			return fmt.Errorf("its parent is scaled to nothing")
		}
		inv := lin.Inverse()
		tl := a.BoneTimeline(x, true)
		if tl.Ch == nil {
			tl.Ch = map[string][]model.Key{}
		}
		v := sampleChannel(tl, model.ChRotate, t)[0] + geom.WrapDeg(inv.ApplyVector(to).Angle()-inv.ApplyVector(from).Angle())
		writeBoneKey(tl, model.ChRotate, t, []float64{geom.Round(v, 4)}, cs)
		return nil
	}

	p := pose.At(sk, a, t)
	target := c.world(*s.Reach)
	S, E, T := joints(p)
	l1, l2 := E.Dist(S), T.Dist(E)
	if l1 < 1e-3 || l2 < 1e-3 {
		return fmt.Errorf("reach needs %s and %s to have a length", sk.Bones[par].Name, b.Name)
	}
	d := target.Dist(S)
	short := false
	switch {
	case d > l1+l2+1:
		c.note("%s is %.0f px short of its point (with %s it reaches %.0f, the distance is %.0f)", b.Name, d-l1-l2, sk.Bones[par].Name, l1+l2, d)
		short = true
	case d < math.Abs(l1-l2)-1:
		c.note("%s cannot fold up to its point (%.0f px from where %s starts; %.0f at least)", b.Name, d, sk.Bones[par].Name, math.Abs(l1-l2))
		short = true
	}
	// side is 1 when the bone is turned counter-clockwise from its parent.
	side := func(p *pose.Pose) float64 {
		S, E, T := joints(p)
		k := E.Sub(S).Cross(T.Sub(E)) / (E.Dist(S)*T.Dist(E) + 1e-9)
		if math.Abs(k) < 0.02 {
			return 0
		}
		return math.Copysign(1, k)
	}
	var bend float64
	switch s.Bend {
	case "", "auto":
		if l := c.P.Meta.LimitOf(b.Name, ""); l != nil && math.Abs(l.From+l.To) > 10 { // the side its limit leaves room on
			bend = math.Copysign(1, l.From+l.To)
			if p.World[par].Det() < 0 {
				bend = -bend
			}
		} else if bend = side(p); bend == 0 {
			bend = side(setupPose(c))
		}
		if bend == 0 {
			bend = 1
			c.note("%s was straight: it bends positive; give bend: negative for the other way", b.Name)
		}
	case "positive", "negative":
		bend = 1
		if (s.Bend == "negative") != (p.World[par].Det() < 0) { // a mirrored arm bends the other way on screen
			bend = -1
		}
	default:
		return fmt.Errorf("bend: auto, positive or negative")
	}
	reach := math.Min(math.Max(d, math.Abs(l1-l2)+1e-6), l1+l2-1e-6)
	fold := math.Acos(math.Max(-1, math.Min(1, (l1*l1+reach*reach-l2*l2)/(2*l1*reach)))) / geom.Deg
	dir := (target.Sub(S).Angle() - bend*fold) * geom.Deg
	if err := turn(p, par, E.Sub(S), geom.Vec{X: math.Cos(dir), Y: math.Sin(dir)}); err != nil {
		return err
	}
	p = pose.At(sk, a, t)
	_, E, T = joints(p)
	if err := turn(p, bi, T.Sub(E), target.Sub(E)); err != nil {
		return err
	}
	if _, _, T = joints(pose.At(sk, a, t)); !short && T.Dist(target) > 1 {
		c.note("%s ends %.0f px from its point: the bones above it are scaled unevenly", b.Name, T.Dist(target))
	}
	return nil
}

// unwrapNear returns angle a plus the multiple of 360 that brings it closest to ref.
func unwrapNear(a, ref float64) float64 { return a + 360*math.Round((ref-a)/360) }

// ikAt names the IK constraint that fully drives bone b at time t of anim, or "".
func (c *Ctx) ikAt(a *model.Animation, t float64, b int) string {
	p := pose.At(c.P.Sk, a, t)
	for i, k := range c.P.Sk.IK {
		for _, x := range k.Bones {
			if x == b && p.IK[i].Mix >= 1 {
				return k.Name
			}
		}
	}
	return ""
}

// moments reads one moment or a list of them.
func (c *Ctx) moments(anim string, w When, frames []int, times []float64) ([]float64, error) {
	var out []float64
	if w.Time != nil || w.Frame != nil {
		t, err := c.at(anim, w)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	for _, f := range frames {

		t, err := c.at(anim, When{Frame: &f})
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	for _, x := range times {

		t, err := c.at(anim, When{Time: &x})
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("give time, frame, times or frames")
	}
	return out, nil
}

func atAny(t float64, ts []float64) bool {
	for _, x := range ts {
		if model.SameTime(t, x) {
			return true
		}
	}
	return false
}

func dropKeys(keys []model.Key, ts []float64) ([]model.Key, int) {
	var out []model.Key
	n := 0
	for _, k := range keys {
		if atAny(k.Time, ts) {
			n++
			continue
		}
		out = append(out, k)
	}
	return out, n
}

// channelsOf expands channel names to stored channels (translate covers translatex/y).
func channelsOf(names []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(names) == 0 {
		names = keyChannels
	}
	for _, n := range names {
		ok := false
		for _, k := range keyChannels {
			ok = ok || k == n
		}
		if !ok {
			return nil, fmt.Errorf("channel %q: use rotate, translate, scale or shear", n)
		}
		out[n] = true
		if x, y := splitOf(n); x != "" {
			out[x], out[y] = true, true
		}
	}
	return out, nil
}

type deleteKeys struct {
	Anim string `json:"anim"`
	When
	Frames   []int     `json:"frames"`
	Times    []float64 `json:"times"`
	Bones    []string  `json:"bones"`
	Channels []string  `json:"channels"`
	Slots    []string  `json:"slots"`
	IK       []string  `json:"ik"`
}

func (o *deleteKeys) apply(c *Ctx) error {
	sk := c.P.Sk
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	ts, err := c.moments(o.Anim, o.When, o.Frames, o.Times)
	if err != nil {
		return err
	}
	chans, err := channelsOf(o.Channels)
	if err != nil {
		return err
	}
	all := len(o.Bones) == 0 && len(o.Slots) == 0 && len(o.IK) == 0
	bones := map[int]bool{}
	for _, n := range o.Bones {
		if n == "*" {
			for i := range sk.Bones {
				bones[i] = true
			}
			continue
		}
		bi, err := c.bone(n)
		if err != nil {
			return err
		}
		bones[bi] = true
	}
	slots := map[int]bool{}
	for _, n := range o.Slots {
		si, err := c.slot(n)
		if err != nil {
			return err
		}
		slots[si] = true
	}
	iks := map[int]bool{}
	for _, n := range o.IK {
		i := sk.IKIndex(n)
		if i < 0 {
			return fmt.Errorf("no IK %q", n)
		}
		iks[i] = true
	}
	removed := 0
	for _, tl := range a.Bones {
		if !all && !bones[tl.Bone] {
			continue
		}
		for ch, keys := range tl.Ch {
			if all || chans[ch] {
				var n int
				tl.Ch[ch], n = dropKeys(keys, ts)
				removed += n
			}
		}
	}
	for _, tl := range a.Slots {
		if !all && !slots[tl.Slot] {
			continue
		}
		var keep []model.AttachmentKey
		for _, k := range tl.Attachment {
			if atAny(k.Time, ts) {
				removed++
				continue
			}
			keep = append(keep, k)
		}
		tl.Attachment = keep
		var n int
		tl.RGBA, n = dropKeys(tl.RGBA, ts)
		removed += n
		tl.RGB, n = dropKeys(tl.RGB, ts)
		removed += n
		tl.Alpha, n = dropKeys(tl.Alpha, ts)
		removed += n
	}
	for _, tl := range a.IK {
		if !all && !iks[tl.IK] {
			continue
		}
		var keep []model.IKKey
		for _, k := range tl.Keys {
			if atAny(k.Time, ts) {
				removed++
				continue
			}
			keep = append(keep, k)
		}
		tl.Keys = keep
	}
	if all {
		for _, tl := range a.Deform {
			var keep []model.DeformKey
			for _, k := range tl.Keys {
				if atAny(k.Time, ts) {
					removed++
					continue
				}
				keep = append(keep, k)
			}
			tl.Keys = keep
		}
		var keep []model.DrawOrderKey
		for _, k := range a.DrawOrder {
			if atAny(k.Time, ts) {
				removed++
				continue
			}
			keep = append(keep, k)
		}
		a.DrawOrder = keep
	}
	a.Prune()
	if removed == 0 {
		return fmt.Errorf("no keys there to delete")
	}
	c.note("%s: %d keys deleted", o.Anim, removed)
	return nil
}

type curveOp struct {
	Anim string `json:"anim"`
	When
	Curve    *CurveSpec `json:"curve"`
	Bones    []string   `json:"bones"`
	Channels []string   `json:"channels"`
}

func (o *curveOp) apply(c *Ctx) error {
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	t, err := c.at(o.Anim, o.When)
	if err != nil {
		return err
	}
	if o.Curve == nil || !o.Curve.set {
		return fmt.Errorf("curve is needed")
	}
	chans, err := channelsOf(o.Channels)
	if err != nil {
		return err
	}
	bones := map[int]bool{}
	for _, n := range o.Bones {
		bi, err := c.bone(n)
		if err != nil {
			return err
		}
		bones[bi] = true
	}
	n := 0
	for _, tl := range a.Bones {
		if len(bones) > 0 && !bones[tl.Bone] {
			continue
		}
		for ch, keys := range tl.Ch {
			if !chans[ch] {
				continue
			}
			for i := range keys {
				if model.SameTime(keys[i].Time, t) {
					keys[i].Curve = o.Curve.curve.Clone()
					n++
				}
			}
		}
	}
	if n == 0 {
		return fmt.Errorf("no keys at %.4g s to change", t)
	}
	return nil
}

type retimeOp struct {
	Anim string      `json:"anim"`
	Map  []geom.Pair `json:"map"`
	Unit string      `json:"unit"`
}

func (o *retimeOp) apply(c *Ctx) error {
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	if len(o.Map) == 0 {
		return fmt.Errorf("map is needed: [[old, new], ...]")
	}
	time := func(t float64) float64 { return t }
	switch o.Unit {
	case "", "frame":
		time = func(f float64) float64 { return c.timeOf(o.Anim, f) }
	case "time":
	default:
		return fmt.Errorf("unit: frame or time")
	}
	pairs := make([][2]float64, len(o.Map))
	for i, p := range o.Map {
		pairs[i] = [2]float64{time(p[0]), time(p[1])}
		if i > 0 && (pairs[i][0] <= pairs[i-1][0] || pairs[i][1] <= pairs[i-1][1]) {
			return fmt.Errorf("map pairs must grow in both old and new")
		}
	}
	f := func(t float64) float64 {
		if t <= pairs[0][0] || len(pairs) == 1 {
			return t + pairs[0][1] - pairs[0][0]
		}
		last := pairs[len(pairs)-1]
		if t >= last[0] {
			return t + last[1] - last[0]
		}
		for i := 1; i < len(pairs); i++ {
			if t <= pairs[i][0] {
				p, q := pairs[i-1], pairs[i]
				return p[1] + (t-p[0])*(q[1]-p[1])/(q[0]-p[0])
			}
		}
		return t
	}
	var bad error
	a.EachTimeline(func(name string, times []*float64) {
		for i, tp := range times {
			nt := roundTime(f(*tp))
			if nt < 0 && bad == nil {
				bad = fmt.Errorf("a key at %.4g s would move before 0", *tp)
			}
			*tp = nt
			if i > 0 && model.SameTime(*times[i-1], nt) && name != "events" && bad == nil {
				bad = fmt.Errorf("two keys of %s would land at %.4g s", name, nt)
			}
		}
	})
	return bad
}

type copyPose struct {
	Anim      string     `json:"anim"`
	FromFrame *int       `json:"from_frame"`
	FromTime  *float64   `json:"from_time"`
	ToFrame   *int       `json:"to_frame"`
	ToTime    *float64   `json:"to_time"`
	FromAnim  string     `json:"from_anim"`
	Bones     []string   `json:"bones"`
	Curve     *CurveSpec `json:"curve"`
}

func (o *copyPose) apply(c *Ctx) error {
	sk := c.P.Sk
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	src, from := a, 0.0
	if o.FromAnim == "setup" {
		if o.FromTime != nil || o.FromFrame != nil {
			return fmt.Errorf("the setup pose has no moments: leave from_frame and from_time out")
		}
		src = &model.Animation{}
	} else {
		srcName := o.Anim
		if o.FromAnim != "" {
			if src, err = c.anim(o.FromAnim); err != nil {
				return err
			}
			srcName = o.FromAnim
		}
		if from, err = c.at(srcName, When{Time: o.FromTime, Frame: o.FromFrame}); err != nil {
			return fmt.Errorf("from: %w", err)
		}
	}
	to, err := c.at(o.Anim, When{Time: o.ToTime, Frame: o.ToFrame})
	if err != nil {
		return fmt.Errorf("to: %w", err)
	}
	var bones []int
	if len(o.Bones) > 0 {
		for _, n := range o.Bones {
			bi, err := c.bone(n)
			if err != nil {
				return err
			}
			bones = append(bones, bi)
		}
	} else {
		seen := map[int]bool{}
		for _, an := range []*model.Animation{a, src} {
			for _, tl := range an.Bones {
				if !tl.Empty() {
					seen[tl.Bone] = true
				}
			}
		}
		for b := range seen {
			bones = append(bones, b)
		}
		sort.Ints(bones)
	}
	if len(bones) == 0 {
		return fmt.Errorf("no bones are keyed: name them in bones")
	}
	for _, bi := range bones {
		s, d := src.BoneTimeline(bi, false), a.BoneTimeline(bi, true)
		if d.Ch == nil {
			d.Ch = map[string][]model.Key{}
		}
		for _, ch := range keyChannels {
			used := func(tl *model.BoneTimeline) bool {
				if tl == nil {
					return false
				}
				x, y := splitOf(ch)
				return len(tl.Ch[ch]) > 0 || (x != "" && (len(tl.Ch[x]) > 0 || len(tl.Ch[y]) > 0))
			}
			// A named bone gets its rotation and place keyed even when nothing keys them yet.
			named := len(o.Bones) > 0 && (ch == model.ChRotate || ch == model.ChTranslate)
			if !used(s) && !used(d) && !named {
				continue
			}
			writeBoneKey(d, ch, to, sampleChannel(s, ch, from), o.Curve)
		}
	}
	// IK settings too, for the constraints keyed in either.
	for i := range sk.IK {
		var st, dt *model.IKTimeline
		for _, x := range src.IK {
			if x.IK == i {
				st = x
			}
		}
		for _, x := range a.IK {
			if x.IK == i {
				dt = x
			}
		}
		if st == nil && dt == nil {
			continue
		}
		v := pose.At(sk, src, from).IK[i]
		if dt == nil {
			dt = &model.IKTimeline{IK: i}
			a.IK = append(a.IK, dt)
		}
		key := model.IKKey{Key: model.Key{Time: to, V: []float64{v.Mix, v.Softness}}, BendPositive: v.BendPositive, Compress: v.Compress, Stretch: v.Stretch}
		if o.Curve != nil && o.Curve.set {
			key.Curve = o.Curve.curve.Clone()
		}
		placed := false
		for k := range dt.Keys {
			if model.SameTime(dt.Keys[k].Time, to) {
				if o.Curve == nil || !o.Curve.set {
					key.Curve = dt.Keys[k].Curve
				}
				dt.Keys[k], placed = key, true
			}
		}
		if !placed {
			dt.Keys = append(dt.Keys, key)
			sort.SliceStable(dt.Keys, func(x, y int) bool { return dt.Keys[x].Time < dt.Keys[y].Time })
		}
	}
	return nil
}

type eventOp struct {
	Anim string `json:"anim"`
	Name string `json:"name"`
	When
	Int    *int     `json:"int"`
	Float  *float64 `json:"float"`
	String *string  `json:"string"`
	Delete bool     `json:"delete"`
}

func (o *eventOp) apply(c *Ctx) error {
	sk := c.P.Sk
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	if o.Name == "" {
		return fmt.Errorf("name is needed")
	}
	t, err := c.at(o.Anim, o.When)
	if err != nil {
		return err
	}
	var keep []model.EventKey
	found := false
	for _, e := range a.Events {
		if e.Name == o.Name && model.SameTime(e.Time, t) {
			found = true
			continue
		}
		keep = append(keep, e)
	}
	if o.Delete {
		if !found {
			return fmt.Errorf("no event %s at %.4g s", o.Name, t)
		}
		a.Events = keep
		return nil
	}
	if sk.Event(o.Name) == nil {
		sk.Events = append(sk.Events, &model.EventDef{Name: o.Name})
	}
	keep = append(keep, model.EventKey{Time: t, Name: o.Name, Int: o.Int, Float: o.Float, String: o.String})
	sort.SliceStable(keep, func(i, j int) bool { return keep[i].Time < keep[j].Time })
	a.Events = keep
	return nil
}

type drawOrderKey struct {
	Anim string `json:"anim"`
	When
	Slot   string   `json:"slot"`
	Before string   `json:"before"`
	After  string   `json:"after"`
	Order  []string `json:"order"`
	Setup  bool     `json:"setup"`
	Delete bool     `json:"delete"`
}

func (o *drawOrderKey) apply(c *Ctx) error {
	sk := c.P.Sk
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	t, err := c.at(o.Anim, o.When)
	if err != nil {
		return err
	}
	at := -1
	for i, k := range a.DrawOrder {
		if model.SameTime(k.Time, t) {
			at = i
		}
	}
	if o.Delete {
		if at < 0 {
			return fmt.Errorf("no draw order key at %.4g s", t)
		}
		a.DrawOrder = append(a.DrawOrder[:at], a.DrawOrder[at+1:]...)
		return nil
	}
	n := len(sk.Slots)
	var key model.DrawOrderKey
	switch {
	case o.Setup:
		key = model.DrawOrderKey{Time: t}
	case len(o.Order) > 0:
		if len(o.Order) != n {
			return fmt.Errorf("order lists %d slots; there are %d", len(o.Order), n)
		}
		seen := map[int]bool{}
		var order []int
		for _, name := range o.Order {
			si, err := c.slot(name)
			if err != nil {
				return err
			}
			if seen[si] {
				return fmt.Errorf("%s is listed twice", name)
			}
			seen[si] = true
			order = append(order, si)
		}
		key = model.DrawOrderKey{Time: t, Offsets: offsetsFor(order)}
	case o.Slot != "":
		si, err := c.slot(o.Slot)
		if err != nil {
			return err
		}
		if (o.Before == "") == (o.After == "") {
			return fmt.Errorf("give before or after (one slot)")
		}
		ref, err := c.slot(o.Before + o.After)
		if err != nil {
			return err
		}
		if ref == si {
			return fmt.Errorf("a slot cannot go before or after itself")
		}
		cur := pose.At(sk, a, t).DrawOrder
		var order []int
		for _, x := range cur {
			if x == si {
				continue
			}
			if x == ref && o.Before != "" {
				order = append(order, si)
			}
			order = append(order, x)
			if x == ref && o.After != "" {
				order = append(order, si)
			}
		}
		key = model.DrawOrderKey{Time: t, Offsets: offsetsFor(order)}
	default:
		return fmt.Errorf("give slot with before or after, order, setup or delete")
	}
	if at >= 0 {
		a.DrawOrder[at] = key
	} else {
		a.DrawOrder = append(a.DrawOrder, key)
		sort.SliceStable(a.DrawOrder, func(i, j int) bool { return a.DrawOrder[i].Time < a.DrawOrder[j].Time })
	}
	return nil
}

type refOp struct {
	Name  string   `json:"name"`
	Image string   `json:"image"`
	At    *Pt      `json:"at"`
	Scale *float64 `json:"scale"`
	Anim  *string  `json:"anim"`
	When
	Flip   *bool `json:"flip"`
	Remove bool  `json:"remove"`
}

func (o *refOp) apply(c *Ctx) error {
	m := c.P.Meta
	if o.Name == "" || strings.ContainsAny(o.Name, `/\`) {
		return fmt.Errorf("name is needed (no slashes)")
	}
	r := m.Refs[o.Name]
	if o.Remove {
		if r == nil {
			return fmt.Errorf("no reference %q", o.Name)
		}
		delete(m.Refs, o.Name)
		return nil
	}
	if r == nil {
		if o.Image == "" {
			return fmt.Errorf("a new reference needs image")
		}
		r = &project.Ref{}
	} else {
		v := *r
		r = &v
	}
	if o.Image != "" {
		path, err := c.inRoot(o.Image)
		if err != nil {
			return err
		}
		img, err := project.LoadPNG(path)
		if err != nil {
			return err
		}
		name, err := c.store(o.Name, img, func(n string) string { return filepath.Join(c.P.Dir, "refs", n+".png") })
		if err != nil {
			return err
		}
		r.Image = "refs/" + name + ".png"
	}
	if o.At != nil {
		r.Offset = [2]float64(*o.At)
	}
	if o.Scale != nil {
		if *o.Scale <= 0 {
			return fmt.Errorf("scale must be above 0")
		}
		r.Scale = *o.Scale
	}
	if o.Anim != nil {
		if *o.Anim != "" {
			if _, err := c.anim(*o.Anim); err != nil {
				return err
			}
		}
		r.Anim = *o.Anim
	}
	if o.Time != nil || o.Frame != nil {
		t, err := c.at(r.Anim, o.When)
		if err != nil {
			return err
		}
		r.Time = t
	}
	if o.Flip != nil {
		r.Flip = *o.Flip
	}
	if m.Refs == nil {
		m.Refs = map[string]*project.Ref{}
	}
	m.Refs[o.Name] = r
	return nil
}
