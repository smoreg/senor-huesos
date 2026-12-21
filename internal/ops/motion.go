// SPDX-License-Identifier: MIT OR Apache-2.0

package ops

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
)

func init() {
	register(&Spec{Name: "smooth", Summary: "set curves that carry the motion through the keys instead of stopping at each: it slows down only where it turns back, at the ends and around holds, and never overshoots a key",
		Fields: []string{"anim: animation", "bones: [bone] (default every bone keyed)", "channels: [rotate, translate, scale, shear] (default all)",
			"from_frame | from_time, to_frame | to_time: only between these"},
		new: func() Op { return &smoothOp{} }})
	register(&Spec{Name: "stagger", Summary: "make a chain trail: each named bone repeats its own keys a little later than the bone before it; a loop wraps around, otherwise the keys at the start and at the end stay",
		Fields: []string{"anim: animation", "bones: [bone] in order, the first one stays", "by: frames each trails the one before (may be a fraction)",
			"unit: frame (default) | time", "channels: [rotate, translate, scale, shear] (default all)"},
		new: func() Op { return &staggerOp{} }})
	register(&Spec{Name: "spring", Summary: "let bones swing after the motion (hair, cloth, straps, loose plates): replaces their rotate keys with a key a frame; at the last frame (unless it loops) they are still, so the next animation can go on from there; to try other numbers, undo first",
		Fields: []string{"anim: animation", "bones: [bone]", "swings: a second (default 3; heavy cloth 1.5, a plate 6)", "damping: 0..1, how soon it settles (default 0.35)",
			"hang: 0..1, 1 keeps hanging as in the setup pose however the parent turns (default 0)", "limit: most degrees off its keys (default 45)"},
		new: func() Op { return &springOp{} }})
}

// bonesOf finds the named bones, in order.
func (c *Ctx) bonesOf(names []string) ([]int, error) {
	var out []int
	for _, n := range names {
		b, err := c.bone(n)
		if err != nil {
			return nil, err
		}
		if slices.Contains(out, b) {
			return nil, fmt.Errorf("bone %s is named twice", n)
		}
		out = append(out, b)
	}
	return out, nil
}

// ---- smooth -------------------------------------------------------------------------------

type smoothOp struct {
	Anim      string   `json:"anim"`
	Bones     []string `json:"bones"`
	Channels  []string `json:"channels"`
	FromFrame *int     `json:"from_frame"`
	FromTime  *float64 `json:"from_time"`
	ToFrame   *int     `json:"to_frame"`
	ToTime    *float64 `json:"to_time"`
}

func (o *smoothOp) apply(c *Ctx) error {
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	bones, err := c.bonesOf(o.Bones)
	if err != nil {
		return err
	}
	chans, err := channelsOf(o.Channels)
	if err != nil {
		return err
	}
	from, to := 0.0, math.Inf(1)
	if o.FromFrame != nil || o.FromTime != nil {
		if from, err = c.at(o.Anim, When{Time: o.FromTime, Frame: o.FromFrame}); err != nil {
			return fmt.Errorf("from: %w", err)
		}
	}
	if o.ToFrame != nil || o.ToTime != nil {
		if to, err = c.at(o.Anim, When{Time: o.ToTime, Frame: o.ToFrame}); err != nil {
			return fmt.Errorf("to: %w", err)
		}
	}
	cl := c.P.Meta.Clips[o.Anim]
	n := 0
	for _, tl := range a.Bones {
		if len(bones) > 0 && !slices.Contains(bones, tl.Bone) {
			continue
		}
		for ch, keys := range tl.Ch {
			if chans[ch] {
				n += smooth(keys, from, to, cl != nil && cl.Loop, ch == model.ChRotate)
			}
		}
	}
	if n == 0 {
		return fmt.Errorf("no two keys in a row there to smooth between")
	}
	return nil
}

// closes tells whether a channel ends on the value it starts from (for rotation, on the same
// angle), so that a loop runs through its end.
func closes(keys []model.Key, turn bool) bool {
	first, last := keys[0].V, keys[len(keys)-1].V
	for i := range first {
		d := last[i] - first[i]
		if turn {
			d = geom.WrapDeg(d)
		}
		if math.Abs(d) > 1e-3 {
			return false
		}
	}
	return true
}

// smooth gives the keys between two times curves with one speed on both sides of every key: the
// harmonic mean of the speeds around it, none where the value turns back (Fritsch and Butland),
// at the ends of a motion that does not loop, and next to a hold. It returns how many it set.
func smooth(keys []model.Key, from, to float64, loop, turn bool) int {
	n := len(keys)
	if n < 2 {
		return 0
	}
	span := func(i int) float64 { return keys[i+1].Time - keys[i].Time }
	slope := func(i, k int) float64 { return (keys[i+1].V[k] - keys[i].V[k]) / span(i) }
	loop = loop && n > 2 && closes(keys, turn)
	speed := func(i, k int) float64 {
		in, out := i-1, i // the stretches before and after key i
		if loop && i == 0 {
			in = n - 2
		}
		if loop && i == n-1 {
			out = 0
		}
		if in < 0 || out > n-2 || keys[in].Curve.Kind == model.Stepped || keys[out].Curve.Kind == model.Stepped {
			return 0
		}
		d0, d1, h0, h1 := slope(in, k), slope(out, k), span(in), span(out)
		if d0*d1 <= 0 {
			return 0
		}
		return 3 * (h0 + h1) / ((2*h1+h0)/d0 + (h1+2*h0)/d1)
	}
	set := 0
	for i := range n - 1 {
		if keys[i].Curve.Kind == model.Stepped || keys[i].Time < from-5e-4 || keys[i+1].Time > to+5e-4 {
			continue
		}
		cv := model.Curve{Kind: model.Bezier}
		for k := range keys[i].V {
			b := [4]float64{1.0 / 3, 0, 2.0 / 3, 1}
			if d := slope(i, k); math.Abs(d) > 1e-9 {
				b[1], b[3] = speed(i, k)/d/3, 1-speed(i+1, k)/d/3
			}
			cv.B = append(cv.B, b)
		}
		keys[i].Curve = cv
		set++
	}
	return set
}

// ---- stagger ------------------------------------------------------------------------------

type staggerOp struct {
	Anim     string   `json:"anim"`
	Bones    []string `json:"bones"`
	By       *float64 `json:"by"`
	Unit     string   `json:"unit"`
	Channels []string `json:"channels"`
}

func (o *staggerOp) apply(c *Ctx) error {
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	bones, err := c.bonesOf(o.Bones)
	if err != nil {
		return err
	}
	if len(bones) < 2 {
		return fmt.Errorf("bones: name two or more, in the order they follow each other")
	}
	if o.By == nil || *o.By <= 0 {
		return fmt.Errorf("by: how much later each bone moves than the one before, more than 0")
	}
	chans, err := channelsOf(o.Channels)
	if err != nil {
		return err
	}
	// The clock the shift is counted on: frames of the clip (which may last unevenly) or seconds.
	toClock, fromClock, unit := func(t float64) float64 { return t }, roundTime, "s"
	switch o.Unit {
	case "", "frame":
		toClock, fromClock, unit = func(t float64) float64 { return c.frameOf(o.Anim, t) }, func(x float64) float64 { return c.timeOf(o.Anim, x) }, "frames"
	case "time":
	default:
		return fmt.Errorf("unit: frame or time")
	}
	cl := c.P.Meta.Clips[o.Anim]
	loop := cl != nil && cl.Loop
	end, lastSeen := toClock(a.Duration()), toClock(a.Duration())
	if cl != nil && cl.Check() == nil {
		end, lastSeen = toClock(cl.Duration()), toClock(cl.FrameTime(cl.Frames-1))
	}
	moved := 0
	for i, b := range bones {
		tl := a.BoneTimeline(b, false)
		by := float64(i) * *o.By
		if tl == nil || i == 0 {
			continue
		}
		if loop && by >= end {
			return fmt.Errorf("%s would trail by %.3g %s, the whole loop: use a smaller by", c.P.Sk.Bones[b].Name, by, unit)
		}
		for _, ch := range model.SortedNames(tl.Ch) {
			keys := tl.Ch[ch]
			if !chans[ch] || len(keys) < 2 {
				continue
			}
			name := c.P.Sk.Bones[b].Name + " " + ch
			if !loop {
				for k := range keys {
					x := toClock(keys[k].Time)
					if x < 1e-3 || x > lastSeen-1e-3 {
						continue // the pose at the start and at the end
					}
					if k+1 < len(keys) && toClock(keys[k+1].Time) > lastSeen-1e-3 && x+by > toClock(keys[k+1].Time)-1e-3 {
						return fmt.Errorf("a key of %s at %.3g %s would pass its last one: use a smaller by", name, x, unit)
					}
					keys[k].Time = fromClock(x + by)
				}
				moved++
				continue
			}
			if toClock(keys[0].Time) > 1e-3 || math.Abs(toClock(keys[len(keys)-1].Time)-end) > 1e-3 || !closes(keys, ch == model.ChRotate) {
				return fmt.Errorf("%s does not close the loop: key its first pose again at the clip's end (copy_pose), then stagger", name)
			}
			tl.Ch[ch] = trail(keys, by, end, toClock, fromClock)
			moved++
		}
	}
	if moved == 0 {
		return fmt.Errorf("none of these bones after the first has keys to move")
	}
	return nil
}

// trail shifts the keys of a closed loop later on a clock, wrapping around its end; the stretch
// that the end now falls into is cut there.
func trail(keys []model.Key, by, end float64, toClock, fromClock func(float64) float64) []model.Key {
	n := len(keys)
	turn := make([]float64, len(keys[0].V)) // what a round adds (full turns)
	for i := range turn {
		turn[i] = keys[n-1].V[i] - keys[0].V[i]
	}
	var late, early []model.Key
	for i := range n - 1 {
		k := keys[i].Clone()
		x := toClock(k.Time) + by
		if x < end-1e-3 {
			k.Time = fromClock(x)
			late = append(late, k)
			continue
		}
		for c := range k.V {
			k.V[c] = geom.Round(k.V[c]-turn[c], 4)
		}
		k.Time = fromClock(math.Max(0, x-end))
		early = append(early, k)
	}
	// The first key wrapped lies at the start, or the stretch before it is cut there.
	if len(early) == 0 || early[0].Time > 1e-3 {
		last := len(late) - 1
		next := keys[last+1]
		f := (end - toClock(late[last].Time)) / (toClock(next.Time) + by - toClock(late[last].Time))
		cut := model.Key{Time: 0, V: make([]float64, len(turn))}
		for c := range cut.V {
			v := late[last].V[c] + (next.V[c]-late[last].V[c])*late[last].Curve.Ease(f, c)
			cut.V[c] = geom.Round(v-turn[c], 4)
		}
		late[last].Curve, cut.Curve = late[last].Curve.Split(f, len(turn))
		early = append([]model.Key{cut}, early...)
	}
	out := slices.Concat(early, late)
	close := out[0].Clone()
	close.Time, close.Curve = fromClock(end), model.Curve{}
	for c := range close.V {
		close.V[c] = geom.Round(close.V[c]+turn[c], 4)
	}
	return append(out, close)
}

// frameOf is the frame (with its fraction) of a time of an animation, the opposite of timeOf.
func (c *Ctx) frameOf(anim string, t float64) float64 {
	cl := c.P.Meta.Clips[anim]
	if cl == nil || cl.Check() != nil {
		return t * c.P.FPS()
	}
	i := 0
	for i < cl.Frames && cl.FrameTime(i+1) <= t+1e-6 {
		i++
	}
	return float64(i) + (t-cl.FrameTime(i))/cl.FrameDuration(i)
}

// ---- spring -------------------------------------------------------------------------------

type springOp struct {
	Anim    string   `json:"anim"`
	Bones   []string `json:"bones"`
	Swings  *float64 `json:"swings"`
	Damping *float64 `json:"damping"`
	Hang    float64  `json:"hang"`
	Limit   *float64 `json:"limit"`
}

// springStep is the time step of the swing, in seconds; springGap the longest time between keys.
const (
	springStep = 1.0 / 480
	springGap  = 1.0 / 24
)

func (o *springOp) apply(c *Ctx) error {
	sk := c.P.Sk
	a, err := c.anim(o.Anim)
	if err != nil {
		return err
	}
	bones, err := c.bonesOf(o.Bones)
	if err != nil {
		return err
	}
	if len(bones) == 0 {
		return fmt.Errorf("bones: name the ones that swing")
	}
	sort.Ints(bones) // parents first
	get := func(p *float64, def float64) float64 {
		if p != nil {
			return *p
		}
		return def
	}
	swings, damping, limit := get(o.Swings, 3), get(o.Damping, 0.35), get(o.Limit, 45)
	switch {
	case swings < 0.2 || swings > 20:
		return fmt.Errorf("swings: 0.2 to 20 a second")
	case damping < 0 || damping > 1:
		return fmt.Errorf("damping: 0 to 1")
	case o.Hang < 0 || o.Hang > 1:
		return fmt.Errorf("hang: 0 to 1")
	case limit <= 0 || limit > 180:
		return fmt.Errorf("limit: degrees, more than 0 and at most 180")
	}
	for _, b := range bones {
		if sk.Bones[b].Length < 1e-3 {
			return fmt.Errorf("bone %s has no length to swing by", sk.Bones[b].Name)
		}
		for _, k := range sk.IK {
			if slices.Contains(k.Bones, b) {
				return fmt.Errorf("IK %s bends %s: spring a bone that no IK bends", k.Name, sk.Bones[b].Name)
			}
		}
	}
	frames, loop := c.P.FrameTimes(a)
	if len(frames) < 2 {
		return fmt.Errorf("%s has a single frame: there is no motion to swing after", o.Anim)
	}
	if loop {
		frames = append(slices.Clone(frames), c.P.Meta.Clips[o.Anim].Duration())
	}
	times := []float64{frames[0]}
	for i := 1; i < len(frames); i++ {
		gap := frames[i] - frames[i-1]
		n := math.Ceil(gap/springGap - 0.25)
		for k := 1.0; k < n; k++ {
			times = append(times, roundTime(frames[i-1]+gap*k/n))
		}
		times = append(times, frames[i])
	}

	s := newSwing(sk, a, bones, times)
	s.omega, s.zeta, s.hang, s.limit = 2*math.Pi*swings, damping, o.Hang, limit*geom.Deg
	s.rest(0)
	out := s.run()
	for round := 0; loop && round < 12; round++ { // until a round ends as it began
		before := out
		out = s.run()
		if same(before, out, 0.05) {
			break
		}
	}
	if !loop {
		s.settle(out, times, 1/swings)
	}
	var said []string
	for i, b := range bones {
		tl := a.BoneTimeline(b, true)
		if tl.Ch == nil {
			tl.Ch = map[string][]model.Key{}
		}
		var keys []model.Key
		most := 0.0
		for k, t := range times {
			v := sampleChannel(tl, model.ChRotate, t)[0] + out[i][k]
			if loop && k == len(times)-1 {
				v = keys[0].V[0] + sampleChannel(tl, model.ChRotate, t)[0] - sampleChannel(tl, model.ChRotate, times[0])[0]
			}
			most = math.Max(most, math.Abs(out[i][k]))
			keys = append(keys, model.Key{Time: t, V: []float64{geom.Round(v, 3)}})
		}
		tl.Ch[model.ChRotate] = keys
		said = append(said, fmt.Sprintf("%s up to %.0f°", sk.Bones[b].Name, most))
	}
	c.note("spring swings %s off where the keys had them", strings.Join(said, ", "))
	return nil
}

func same(a, b [][]float64, tol float64) bool {
	for i := range a {
		for k := range a[i] {
			if math.Abs(a[i][k]-b[i][k]) > tol {
				return false
			}
		}
	}
	return true
}

// swing simulates bones that swing after their keyed motion. Each bone's tip is a weight on a
// spring that pulls it to where the keys put it, kept at the bone's length from its origin; the
// speed is damped against the still world, so a tip trails while its bone travels.
type swing struct {
	sk    *model.Skeleton
	bones []int       // parents first
	steps []swingStep // the keyed motion
	at    []int       // the steps whose turns are asked for
	setup *pose.Pose  // how the parents lie in the setup pose, for hang

	omega float64 // radians a second
	zeta  float64 // damping ratio
	hang  float64
	limit float64 // radians

	p, v []geom.Vec // the tips and their speeds, by bone
}

// swingStep is the keyed pose a moment after the one before.
type swingStep struct {
	dt    float64
	world []geom.Affine
}

func newSwing(sk *model.Skeleton, a *model.Animation, bones []int, times []float64) *swing {
	s := &swing{sk: sk, bones: bones, setup: pose.New(sk), p: make([]geom.Vec, len(bones)), v: make([]geom.Vec, len(bones))}
	add := func(dt, t float64) {
		s.steps = append(s.steps, swingStep{dt, pose.At(sk, a, t).World})
	}
	add(0, times[0])
	s.at = append(s.at, 0)
	for i := 1; i < len(times); i++ {
		gap := times[i] - times[i-1]
		n := int(math.Max(1, math.Ceil(gap/springStep)))
		for k := 1; k <= n; k++ {
			add(gap/float64(n), times[i-1]+gap*float64(k)/float64(n))
		}
		s.at = append(s.at, len(s.steps)-1)
	}
	return s
}

// carried returns the world of every bone at a step as the swinging bones above it leave it;
// turn is called for each swinging bone and returns the angle (world, radians) to turn it by.
func (s *swing) carried(step int, turn func(i int, parent, world geom.Affine) float64) {
	w := s.steps[step].world
	moved := make(map[int]geom.Affine, len(w))
	for b := range s.sk.Bones {
		pb := s.sk.Bones[b].Parent
		parent, up := geom.IdentityAffine(), false
		world := w[b]
		if pb >= 0 {
			if parent, up = moved[pb]; up {
				world = geom.Mul(parent, geom.Mul(w[pb].Inverse(), w[b]))
			} else {
				parent = w[pb]
			}
		}
		i := slices.Index(s.bones, b)
		if i >= 0 {
			if d := turn(i, parent, world); d != 0 {
				o, sin, cos := world.Origin(), math.Sin(d), math.Cos(d)
				r := geom.Affine{A: cos, B: sin, C: -sin, D: cos}
				m := geom.Mul(r, world)
				m.TX, m.TY = o.X, o.Y
				world, up = m, true
			}
		}
		if up {
			moved[b] = world
		}
	}
}

// goal is where the spring pulls a bone's tip, and where the keys put it.
func (s *swing) goal(i int, parent, world geom.Affine) (goal, keyed geom.Vec) {
	b := s.bones[i]
	o := world.Origin()
	keyed = world.Apply(geom.Vec{X: s.sk.Bones[b].Length})
	goal = keyed
	if pb := s.sk.Bones[b].Parent; pb >= 0 && s.hang > 0 {
		goal = turned(keyed, o, -s.hang*geom.WrapDeg(parent.Rotation()-s.setup.World[pb].Rotation())*geom.Deg)
	}
	return goal, keyed
}

// turned is p turned about o by an angle (radians).
func turned(p, o geom.Vec, a float64) geom.Vec {
	d := p.Sub(o)
	sin, cos := math.Sin(a), math.Cos(a)
	return o.Add(geom.Vec{X: d.X*cos - d.Y*sin, Y: d.X*sin + d.Y*cos})
}

// angleFrom is the angle about o that takes a to b, radians within ±π.
func angleFrom(o, a, b geom.Vec) float64 {
	u, w := a.Sub(o), b.Sub(o)
	return math.Atan2(u.Cross(w), u.Dot(w))
}

// held is a tip no further off its keyed place k about o than the limit.
func (s *swing) held(o, k, p geom.Vec) geom.Vec {
	if off := angleFrom(o, k, p); math.Abs(off) > s.limit {
		return turned(k, o, math.Copysign(s.limit, off))
	}
	return p
}

// local is the turn in its parent's frame, degrees, that takes a bone's tip from k to p about o.
func (s *swing) local(i int, parent geom.Affine, o, k, p geom.Vec) float64 {
	lin := pose.InheritLinear(parent, s.sk.Bones[s.bones[i]].Inherit)
	if math.Abs(lin.Det()) < 1e-12 {
		return 0
	}
	inv := lin.Inverse()
	return angleFrom(geom.Vec{}, inv.ApplyVector(k.Sub(o)), inv.ApplyVector(p.Sub(o))) / geom.Deg
}

// rest puts the tips at rest where the spring wants them at a step, and returns how far each bone
// is then turned off its keys (degrees, in its parent's frame).
func (s *swing) rest(step int) []float64 {
	out := make([]float64, len(s.bones))
	s.carried(step, func(i int, parent, world geom.Affine) float64 {
		o := world.Origin()
		g, k := s.goal(i, parent, world)
		g = s.held(o, k, g)
		s.p[i], s.v[i] = g, geom.Vec{}
		out[i] = s.local(i, parent, o, k, g)
		return angleFrom(o, k, g)
	})
	return out
}

// settle leads the swing to rest at the last of the times, over at most within seconds.
func (s *swing) settle(out [][]float64, times []float64, within float64) {
	last := len(times) - 1
	within = math.Min(within, (times[last]-times[0])/2)
	for i, still := range s.rest(len(s.steps) - 1) {
		off := out[i][last] - still
		for k, t := range times {
			if x := 1 - (times[last]-t)/within; x > 0 {
				v, most := out[i][k]-off*x*x*(3-2*x), s.limit/geom.Deg
				out[i][k] = math.Max(-most, math.Min(most, v))
			}
		}
	}
}

// run swings through the motion once, from the tips' present state, and returns how far each
// bone is turned off its keys (degrees, in its parent's frame) at the times asked for.
func (s *swing) run() [][]float64 {
	out := make([][]float64, len(s.bones))
	next := 0
	for step := range s.steps {
		dt := s.steps[step].dt
		record := next < len(s.at) && s.at[next] == step
		s.carried(step, func(i int, parent, world geom.Affine) float64 {
			o := world.Origin()
			g, k := s.goal(i, parent, world)
			p := s.p[i]
			if dt > 0 {
				v := s.v[i].Add(g.Sub(p).Scale(s.omega * s.omega * dt)).Scale(1 / (1 + 2*s.zeta*s.omega*dt))
				p = p.Add(v.Scale(dt))
			}
			size := k.Dist(o)
			if d := p.Sub(o); d.Len() > 1e-9 {
				p = o.Add(d.Scale(size / d.Len()))
			} else {
				p = g
			}
			p = s.held(o, k, p)
			if dt > 0 {
				s.v[i] = p.Sub(s.p[i]).Scale(1 / dt)
			}
			s.p[i] = p
			if record {
				out[i] = append(out[i], s.local(i, parent, o, k, p))
			}
			return angleFrom(o, k, p)
		})
		if record {
			next++
		}
	}
	return out
}
