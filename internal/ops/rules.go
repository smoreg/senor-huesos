// SPDX-License-Identifier: MIT OR Apache-2.0

package ops

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

func init() {
	register(&Spec{Name: "limit", Summary: "say how far a joint may turn (checked in every frame; reach bends an elbow to the side its limit leaves room on), or remove that",
		Fields: []string{"bone: name", "from, to: degrees on the screen, counter-clockwise, from the line of its parent (0 is straight on)",
			"of: measure from the line of this bone instead (a hand that is an IK target, against its forearm)", "remove: true"},
		new: func() Op { return &limitOp{} }})
	register(&Spec{Name: "ground", Summary: "say where the ground is: a picture that goes below it, a held item too, and deeper than the setup pose draws it, is reported (checked in every frame)",
		Fields: []string{"y: the ground line, canvas px", "remove: true"},
		new:    func() Op { return &groundOp{} }})
	register(&Spec{Name: "plant", Summary: "keep the tip of a bone where it stands while the body moves (a knee on the ground): keys, on every frame, the place of a bone above it so that the tip stays; give it after the poses, what they moved is kept as far as the tip allows",
		Fields: []string{"anim: animation", "bone: the bone whose tip stays (a thigh for its knee)", "by: the bone that gives way, above it (the pelvis)",
			"at: [x, y] where the tip stays (default its place in the setup pose)", "from_frame, to_frame: only these frames and those between; the others stay as they are"},
		new: func() Op { return &plantOp{} }})
	register(&Spec{Name: "settle", Summary: "lay the figure on the ground: keys, on every frame, the place of a bone (the root) so that what shows lowest touches the ground line, no deeper than the setup pose draws it; for a fall, a roll, a body that lies. Give it after the poses and after ground",
		Fields: []string{"anim: animation", "by: the bone that moves up and down (default the root)", "slots: only these touch the ground (default all that show)",
			"lift: true only lifts what has sunk, and leaves what is in the air", "from_frame, to_frame: only these frames and those between; the others stay as they are"},
		new: func() Op { return &settleOp{} }})
}

type limitOp struct {
	Bone   string   `json:"bone"`
	Of     string   `json:"of"`
	From   *float64 `json:"from"`
	To     *float64 `json:"to"`
	Remove bool     `json:"remove"`
}

func (o *limitOp) apply(c *Ctx) error {
	m, sk := c.P.Meta, c.P.Sk
	b, err := c.bone(o.Bone)
	if err != nil {
		return err
	}
	of := sk.Bones[b].Parent
	if o.Of != "" {
		if of, err = c.bone(o.Of); err != nil {
			return err
		}
	}
	switch of {
	case -1:
		return fmt.Errorf("a limit needs another bone to measure from: %s hangs on none, name one with of", o.Bone)
	case b:
		return fmt.Errorf("of: the limit of %s needs another bone to measure from (without of it is its parent)", o.Bone)
	}
	at := slices.IndexFunc(m.Limits, func(l project.Limit) bool { return l.Bone == o.Bone && l.Of == o.Of })
	if o.Remove {
		if at < 0 {
			return fmt.Errorf("%s has no such limit", o.Bone)
		}
		m.Limits = slices.Delete(m.Limits, at, at+1)
		return nil
	}
	if o.From == nil || o.To == nil {
		return fmt.Errorf("from and to (degrees) are needed")
	}
	l := project.Limit{Bone: o.Bone, Of: o.Of, From: *o.From, To: *o.To}
	if err := l.Check(); err != nil {
		return err
	}
	if turn := setupPose(c).Turn(b, of); l.Past(turn) > 0.5 {
		c.note("%s is drawn turned %.0f° from the line of %s: outside the limit of %g° to %g° already", o.Bone, turn, sk.Bones[of].Name, l.From, l.To)
	}
	if at >= 0 {
		m.Limits[at] = l
	} else {
		m.Limits = append(m.Limits, l)
	}
	return nil
}

type groundOp struct {
	Y      *float64 `json:"y"`
	Remove bool     `json:"remove"`
}

func (o *groundOp) apply(c *Ctx) error {
	if o.Remove != (o.Y == nil) {
		return fmt.Errorf("give y (canvas px), or remove: true")
	}
	c.P.Meta.Ground = o.Y
	if o.Remove {
		return nil
	}
	deepest, slot := 0.0, 0
	for i, deep := range raster.Sunk(setupPose(c), c.P, c.world(Pt{0, *o.Y}).Y) {
		if deep > deepest {
			deepest, slot = deep, i
		}
	}
	if deepest > project.GroundSlack {
		c.note("the setup pose draws %s up to %.0f px below this line already: that is taken for right, and only what goes deeper is told", c.P.Sk.Slots[slot].Name, deepest)
	}
	return nil
}

type plantOp struct {
	Anim string `json:"anim"`
	Bone string `json:"bone"`
	By   string `json:"by"`
	At   *Pt    `json:"at"`
	From *int   `json:"from_frame"`
	To   *int   `json:"to_frame"`
}

func (o *plantOp) apply(c *Ctx) error {
	sk := c.P.Sk
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	bi, err := c.bone(o.Bone)
	if err != nil {
		return err
	}
	by, err := c.bone(o.By)
	if err != nil {
		return fmt.Errorf("by: %w", err)
	}
	if by == bi || !sk.IsDescendant(bi, by) {
		return fmt.Errorf("by: %s does not carry %s", o.By, o.Bone)
	}
	tip := geom.Vec{X: sk.Bones[bi].Length}
	spot := setupPose(c).World[bi].Apply(tip)
	if o.At != nil {
		spot = c.world(*o.At)
	}
	times, keyed, err := spanOf(c, o.Anim, a, o.From, o.To)
	if err != nil {
		return err
	}

	driven := false // IK sets the bone's turn: the tip stays if the origin is the bone's length away
	for _, k := range sk.IK {
		driven = driven || slices.Contains(k.Bones, bi)
	}
	tl, err := placeTimeline(a, by, o.By)
	if err != nil {
		return err
	}
	places := make([][]float64, len(times))
	var most, off float64
	var offAt int
	for i, t := range times {
		if !keyed[i] {
			continue
		}
		v := sampleChannel(tl, model.ChTranslate, t)
		was := geom.Vec{X: v[0], Y: v[1]}
		ps := &pose.Pose{Sk: sk}
		left := 0.0
		var pw geom.Affine
		for round := 0; ; round++ {
			ps.Reset()
			ps.Apply(a, t, 1)
			ps.Local[by].X += v[0] - was.X
			ps.Local[by].Y += v[1] - was.Y
			ps.UpdateWorld()
			now := ps.World[bi].Apply(tip)
			left = now.Dist(spot)
			if left < 0.05 || round == 12 {
				break
			}
			step := spot.Sub(now)
			if o := ps.World[bi].Origin(); driven && o.Dist(spot) > 1 {
				l := ps.World[bi].ApplyVector(tip).Len()
				if d := spot.Add(o.Sub(spot).Scale(l / o.Dist(spot))).Sub(o); d.Len() > 0.02 {
					step = d
				}
			}
			pw = geom.IdentityAffine()
			if up := sk.Bones[by].Parent; up >= 0 {
				pw = ps.World[up]
			}
			if math.Abs(pw.Det()) < 1e-12 {
				return fmt.Errorf("the parent of %s is scaled to nothing", o.By)
			}
			d := pw.Inverse().ApplyVector(step)
			v[0], v[1] = v[0]+d.X, v[1]+d.Y
		}
		most = math.Max(most, math.Hypot(v[0]-was.X, v[1]-was.Y))
		if left > off {
			off, offAt = left, i
		}
		places[i] = v
	}
	putPlaces(tl, times, places)
	said := []string{fmt.Sprintf("plant moves %s up to %.0f px so that the tip of %s stays", o.By, most, o.Bone)}
	if off > 1 {
		said = append(said, fmt.Sprintf("on frame %d it is still %.0f px off its place", offAt, off))
	}
	c.note("%s", strings.Join(said, "; "))
	return nil
}

// spanOf returns the times of an animation's frames and which of them lie between two, both
// counted. When the keys run on past the last frame, where they end is one more: a loop shows its
// first frame again there, so it goes with that, unless it is named itself; else it goes with the
// last frame.
func spanOf(c *Ctx, name string, a *model.Animation, from, to *int) ([]float64, []bool, error) {
	times, loop := c.P.FrameTimes(a)
	n := len(times)
	most, end, full := n-1, a.MotionEnd(), math.Inf(1)
	if cl := c.P.Meta.Clips[name]; cl != nil && cl.Check() == nil {
		full = cl.Duration()
	}
	if loop {
		most = n
	}
	first, last := 0, n-1
	if from != nil {
		first = *from
	}
	if to != nil {
		last = *to
	}
	if first < 0 || last > most || first > last {
		return nil, nil, fmt.Errorf("from_frame and to_frame lie within 0..%d", most)
	}
	keyed := make([]bool, n, n+1)
	for i := range keyed {
		keyed[i] = first <= i && i <= last
	}
	if last == n || loop && end > full-5e-4 || !loop && end > times[n-1]+5e-4 {
		at := math.Min(end, full)
		if loop {
			at = full
		}
		times = append(slices.Clone(times), at)
		keyed = append(keyed, last == n || loop && first == 0 || !loop && last == n-1)
	}
	return times, keyed, nil
}

// placeTimeline is the timeline of a bone whose place is about to be keyed on every frame.
func placeTimeline(a *model.Animation, b int, name string) (*model.BoneTimeline, error) {
	tl := a.BoneTimeline(b, true)
	if tl.Ch == nil {
		tl.Ch = map[string][]model.Key{}
	}
	if x, y := splitOf(model.ChTranslate); len(tl.Ch[x]) > 0 || len(tl.Ch[y]) > 0 {
		return nil, fmt.Errorf("%s keeps its place in separate x and y keys: give it plain translate keys first", name)
	}
	return tl, nil
}

// putPlaces keys new places at the frames that have one. The others stay as they are: a frame next
// to a new place gets a key where it was, which cuts the curve that ran there in two.
func putPlaces(tl *model.BoneTimeline, times []float64, places [][]float64) {
	old := tl.Ch[model.ChTranslate]
	keys := slices.Clone(old)
	moved := func(i int) bool { return i >= 0 && i < len(places) && places[i] != nil }
	for i, t := range times {
		if !moved(i) && (moved(i-1) || moved(i+1)) {
			keys = cutAt(keys, t, model.ChTranslate)
		}
	}
	var out []model.Key
	for i, t := range times {
		for len(keys) > 0 && keys[0].Time < t && !model.SameTime(keys[0].Time, t) { // between two frames
			if !moved(i-1) && !moved(i) {
				out = append(out, keys[0])
			}
			keys = keys[1:]
		}
		on := len(keys) > 0 && model.SameTime(keys[0].Time, t)
		var k model.Key
		switch {
		case moved(i):
			k = model.Key{Time: t, V: []float64{geom.Round(places[i][0], 3), geom.Round(places[i][1], 3)}}
		case on:
			k = keys[0]
		}
		if on {
			keys = keys[1:]
		}
		if k.V == nil {
			continue
		}
		if moved(i) || moved(i+1) { // the next key is another one now
			k.Curve = model.CurveLinear
			if at := model.KeyIndexAt(len(old), func(j int) float64 { return old[j].Time }, t+5e-4); at >= 0 && at < len(old)-1 && old[at].Curve.Kind == model.Stepped {
				k.Curve = model.CurveStepped
			}
		}
		out = append(out, k)
	}
	tl.Ch[model.ChTranslate] = append(out, keys...)
}

// cutAt gives a channel a key at a time without changing what it does.
func cutAt(keys []model.Key, t float64, ch string) []model.Key {
	if slices.ContainsFunc(keys, func(k model.Key) bool { return model.SameTime(k.Time, t) }) {
		return keys
	}
	cut := model.Key{Time: t, V: make([]float64, model.ChannelSize(ch))}
	for i := range cut.V {
		cut.V[i] = model.ChannelRest(ch)
		if len(keys) > 0 {
			cut.V[i] = geom.Round(model.SampleComponent(keys, t, i, cut.V[i]), 3)
		}
	}
	at := model.KeyIndexAt(len(keys), func(i int) float64 { return keys[i].Time }, t)
	switch {
	case at < 0: // the setup pose holds until the first key
		cut.Curve = model.CurveStepped
	case at < len(keys)-1:
		f := (t - keys[at].Time) / (keys[at+1].Time - keys[at].Time)
		keys[at].Curve, cut.Curve = keys[at].Curve.Split(f, len(cut.V))
	}
	return slices.Insert(keys, at+1, cut)
}

type settleOp struct {
	Anim  string   `json:"anim"`
	By    string   `json:"by"`
	Slots []string `json:"slots"`
	Lift  bool     `json:"lift"`
	From  *int     `json:"from_frame"`
	To    *int     `json:"to_frame"`
}

func (o *settleOp) apply(c *Ctx) error {
	sk := c.P.Sk
	if c.P.Meta.Ground == nil {
		return fmt.Errorf("the project does not say where the ground is: give ground first")
	}
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	by := 0
	if o.By != "" {
		if by, err = c.bone(o.By); err != nil {
			return fmt.Errorf("by: %w", err)
		}
	}
	name := sk.Bones[by].Name
	counts := make([]bool, len(sk.Slots))
	for i, s := range sk.Slots {
		counts[i] = len(o.Slots) == 0 || slices.Contains(o.Slots, s.Name)
	}
	for _, s := range o.Slots {
		if sk.SlotIndex(s) < 0 {
			return fmt.Errorf("slots: there is no slot %q", s)
		}
	}
	times, keyed, err := spanOf(c, o.Anim, a, o.From, o.To)
	if err != nil {
		return err
	}
	tl, err := placeTimeline(a, by, name)
	if err != nil {
		return err
	}
	line := c.world(Pt{0, *c.P.Meta.Ground}).Y
	free := raster.Sunk(setupPose(c), c.P, line) // what the setup pose draws under the ground may stay there

	places := make([][]float64, len(times))
	var up, down, off float64
	var offAt int
	for i, t := range times {
		if !keyed[i] {
			continue
		}
		v := sampleChannel(tl, model.ChTranslate, t)
		was := geom.Vec{X: v[0], Y: v[1]}
		ps := &pose.Pose{Sk: sk}
		moved, left := 0.0, 0.0
		for round := 0; ; round++ {
			ps.Reset()
			ps.Apply(a, t, 1)
			ps.Local[by].X += v[0] - was.X
			ps.Local[by].Y += v[1] - was.Y
			ps.UpdateWorld()
			deep := sunk(c.P, ps, counts, free, line)
			if math.IsInf(deep, -1) {
				break // nothing shows
			}
			left = deep
			if o.Lift && moved == 0 {
				left = math.Max(left, 0)
			}
			if math.Abs(left) < 1 || round == 8 {
				break
			}
			pw := geom.IdentityAffine()
			if at := sk.Bones[by].Parent; at >= 0 {
				pw = ps.World[at]
			}
			if math.Abs(pw.Det()) < 1e-12 {
				return fmt.Errorf("the parent of %s is scaled to nothing", name)
			}
			d := pw.Inverse().ApplyVector(geom.Vec{Y: left})
			v[0], v[1] = v[0]+d.X, v[1]+d.Y
			moved += left
		}
		up, down = math.Max(up, moved), math.Min(down, moved)
		if math.Abs(left) > math.Abs(off) {
			off, offAt = left, i
		}
		places[i] = v
	}
	putPlaces(tl, times, places)
	said := fmt.Sprintf("settle moves %s up to %.0f px up and %.0f px down", name, up, math.Abs(down))
	if math.Abs(off) >= 2 {
		said += fmt.Sprintf("; on frame %d the figure is still %.0f px off the ground line", offAt, math.Abs(off))
	}
	c.note("%s", said)
	return nil
}

// sunk tells how far what shows lowest lies under the line, less what the setup pose allows its
// slot; negative when the figure is in the air, -Inf when nothing shows.
func sunk(p *project.Project, ps *pose.Pose, counts []bool, free []float64, line float64) float64 {
	type shown struct {
		d         pose.Drawable
		low, high float64
	}
	var all []shown
	for _, d := range ps.Drawables() {
		if !counts[d.Slot] {
			continue
		}
		s := shown{d: d, low: math.Inf(1), high: math.Inf(-1)}
		for _, q := range d.Positions {
			s.low, s.high = math.Min(s.low, q.Y), math.Max(s.high, q.Y)
		}
		all = append(all, s)
	}
	could := func(s shown) float64 { return line - s.low - free[s.d.Slot] } // by its vertices: no less than by its pixels
	slices.SortFunc(all, func(a, b shown) int { return cmp.Compare(could(b), could(a)) })
	deepest := math.Inf(-1)
	for _, s := range all {
		if could(s) <= deepest {
			break
		}
		if down, _ := raster.Below(ps, p, s.d, s.high, 0); down > 0 {
			deepest = math.Max(deepest, line-(s.high-down)-free[s.d.Slot])
		}
	}
	return deepest
}
