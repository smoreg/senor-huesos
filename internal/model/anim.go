// SPDX-License-Identifier: MIT OR Apache-2.0
// Sampling rules derived from Rigby2D (MIT OR Apache-2.0), src/core/animation.js and curve.js.

package model

import (
	"fmt"
	"math"
	"sort"

	"github.com/smoreg/senor-huesos/internal/geom"
)

// CurveKind says how a value moves from one key to the next.
type CurveKind uint8

const (
	Linear  CurveKind = iota
	Stepped           // holds the value until the next key
	Bezier            // cubic bezier, normalized
)

// Curve is the interpolation from a key to the next one. Bezier control points are normalized:
// the ends are (0, 0) and (1, 1), x is the fraction of time and y the fraction of the change.
// B holds one bezier per value component, or a single one shared by all components.
type Curve struct {
	Kind CurveKind
	B    [][4]float64
}

// Common curves.
var (
	CurveLinear    = Curve{}
	CurveStepped   = Curve{Kind: Stepped}
	CurveEaseInOut = Curve{Kind: Bezier, B: [][4]float64{{0.42, 0, 0.58, 1}}}
	CurveEaseIn    = Curve{Kind: Bezier, B: [][4]float64{{0.42, 0, 1, 1}}}
	CurveEaseOut   = Curve{Kind: Bezier, B: [][4]float64{{0, 0, 0.58, 1}}}
)

// For returns the bezier of value component c, and false for linear or stepped curves.
func (c Curve) For(comp int) ([4]float64, bool) {
	if c.Kind != Bezier || len(c.B) == 0 {
		return [4]float64{}, false
	}
	if comp < len(c.B) {
		return c.B[comp], true
	}
	return c.B[0], true
}

// Ease maps linear progress t in [0, 1] to eased progress for value component comp.
func (c Curve) Ease(t float64, comp int) float64 {
	t = clamp01(t)
	if c.Kind == Stepped {
		return 0
	}
	b, ok := c.For(comp)
	if !ok {
		return t
	}
	return bezierYForX(b[0], b[1], b[2], b[3], t)
}

// Clone returns an independent copy.
func (c Curve) Clone() Curve {
	if c.B != nil {
		c.B = append([][4]float64(nil), c.B...)
	}
	return c
}

func clamp01(t float64) float64 { return math.Min(1, math.Max(0, t)) }

func cubic(p1, p2, t float64) float64 {
	u := 1 - t
	return 3*u*u*t*p1 + 3*u*t*t*p2 + t*t*t
}

func cubicDerivative(p1, p2, t float64) float64 {
	u := 1 - t
	return 3*u*u*p1 + 6*u*t*(p2-p1) + 3*t*t*(1-p2)
}

func bezierYForX(x1, y1, x2, y2, x float64) float64 {
	return cubic(y1, y2, bezierT(clamp01(x1), clamp01(x2), x))
}

// bezierT is the parameter at which a bezier running from 0 to 1 over x1 and x2 passes x.
func bezierT(x1, x2, x float64) float64 {
	// Newton iterations, then bisection when the slope is too flat.
	t := x
	for range 8 {
		err := cubic(x1, x2, t) - x
		if math.Abs(err) < 1e-5 {
			return t
		}
		d := cubicDerivative(x1, x2, t)
		if math.Abs(d) < 1e-6 {
			break
		}
		t = clamp01(t - err/d)
	}
	lo, hi := 0.0, 1.0
	t = x
	for range 30 {
		v := cubic(x1, x2, t)
		if math.Abs(v-x) < 1e-5 {
			break
		}
		if v < x {
			lo = t
		} else {
			hi = t
		}
		t = (lo + hi) * 0.5
	}
	return t
}

// Split cuts a curve at the fraction f of its time (0 < f < 1) into the two that run through the
// same values, n of them.
func (c Curve) Split(f float64, n int) (Curve, Curve) {
	if c.Kind != Bezier || len(c.B) == 0 {
		return c.Clone(), c.Clone()
	}
	n = min(n, len(c.B))
	a, z := Curve{Kind: Bezier, B: make([][4]float64, n)}, Curve{Kind: Bezier, B: make([][4]float64, n)}
	for i, b := range c.B[:n] {
		x1, y1, x2, y2 := clamp01(b[0]), b[1], clamp01(b[2]), b[3]
		t := bezierT(x1, x2, f)
		cut := func(p1, p2 float64) (first, second [2]float64) { // control points of the halves, of one coordinate
			q0, q1, q2 := p1*t, p1+(p2-p1)*t, p2+(1-p2)*t
			r0, r1 := q0+(q1-q0)*t, q1+(q2-q1)*t
			s := r0 + (r1-r0)*t
			if math.Abs(s) < 1e-9 || math.Abs(1-s) < 1e-9 { // a half with no change
				return [2]float64{1.0 / 3, 2.0 / 3}, [2]float64{1.0 / 3, 2.0 / 3}
			}
			return [2]float64{q0 / s, r0 / s}, [2]float64{(r1 - s) / (1 - s), (q2 - s) / (1 - s)}
		}
		xa, xz := cut(x1, x2)
		ya, yz := cut(y1, y2)
		a.B[i] = [4]float64{clamp01(xa[0]), ya[0], clamp01(xa[1]), ya[1]}
		z.B[i] = [4]float64{clamp01(xz[0]), yz[0], clamp01(xz[1]), yz[1]}
	}
	return a, z
}

// Key is a numeric key: one value (rotate, alpha), two (translate, scale, shear, IK mix and
// softness), three (rgb) or four (rgba). Bone values are relative to the setup pose: rotation,
// translation and shear are added to it, scale multiplies it.
type Key struct {
	Time  float64
	V     []float64
	Curve Curve
}

// Clone returns an independent copy.
func (k Key) Clone() Key {
	k.V = append([]float64(nil), k.V...)
	k.Curve = k.Curve.Clone()
	return k
}

// SampleComponent samples component c of keys at time t. Before the first key the value is
// rest (the setup pose: 0 for offsets, 1 for scale factors). keys must not be empty.
func SampleComponent(keys []Key, t float64, c int, rest float64) float64 {
	if t < keys[0].Time {
		return rest
	}
	next := sort.Search(len(keys), func(i int) bool { return keys[i].Time > t })
	if next >= len(keys) {
		return comp(keys[len(keys)-1], c)
	}
	a, b := keys[next-1], keys[next]
	span := b.Time - a.Time
	f := 1.0
	if span > 0 {
		f = (t - a.Time) / span
	}
	va := comp(a, c)
	return va + (comp(b, c)-va)*a.Curve.Ease(f, c)
}

func comp(k Key, c int) float64 {
	if c < len(k.V) {
		return k.V[c]
	}
	return 0
}

// KeyIndexAt returns the index of the last key at or before t, or -1.
func KeyIndexAt(n int, timeOf func(int) float64, t float64) int {
	return sort.Search(n, func(i int) bool { return timeOf(i) > t }) - 1
}

// SameTime reports whether two key times are the same key (within half a millisecond).
func SameTime(a, b float64) bool { return math.Abs(a-b) < 5e-4 }

// SetKey inserts or replaces the key at k.Time, keeping keys sorted.
func SetKey(keys []Key, k Key) []Key {
	for i := range keys {
		if SameTime(keys[i].Time, k.Time) {
			keys[i] = k
			return keys
		}
	}
	at := sort.Search(len(keys), func(i int) bool { return keys[i].Time >= k.Time })
	keys = append(keys, Key{})
	copy(keys[at+1:], keys[at:])
	keys[at] = k
	return keys
}

// DeleteKey removes the key at time t; it reports whether one was there.
func DeleteKey(keys []Key, t float64) ([]Key, bool) {
	for i := range keys {
		if SameTime(keys[i].Time, t) {
			return append(keys[:i], keys[i+1:]...), true
		}
	}
	return keys, false
}

// Bone channels.
const (
	ChRotate     = "rotate"
	ChTranslate  = "translate"
	ChScale      = "scale"
	ChShear      = "shear"
	ChTranslateX = "translatex"
	ChTranslateY = "translatey"
	ChScaleX     = "scalex"
	ChScaleY     = "scaley"
	ChShearX     = "shearx"
	ChShearY     = "sheary"
)

// BoneChannels lists the bone channels in application order.
var BoneChannels = []string{ChRotate, ChTranslate, ChScale, ChShear, ChTranslateX, ChTranslateY, ChScaleX, ChScaleY, ChShearX, ChShearY}

// ChannelSize is the number of values a key of the channel holds.
func ChannelSize(ch string) int {
	switch ch {
	case ChTranslate, ChScale, ChShear:
		return 2
	}
	return 1
}

// ChannelRest is the setup-pose value of a channel (1 for scale, 0 otherwise).
func ChannelRest(ch string) float64 {
	switch ch {
	case ChScale, ChScaleX, ChScaleY:
		return 1
	}
	return 0
}

// BoneTimeline holds a bone's keys by channel.
type BoneTimeline struct {
	Bone int
	Ch   map[string][]Key
}

// Keys returns the keys of a channel (nil when there are none).
func (t *BoneTimeline) Keys(ch string) []Key { return t.Ch[ch] }

// Empty reports whether the timeline has no keys.
func (t *BoneTimeline) Empty() bool {
	for _, k := range t.Ch {
		if len(k) > 0 {
			return false
		}
	}
	return true
}

// AttachmentKey switches the attachment a slot shows ("" hides it).
type AttachmentKey struct {
	Time float64
	Name string
}

// SlotTimeline holds a slot's attachment and colour keys.
type SlotTimeline struct {
	Slot       int
	Attachment []AttachmentKey
	RGBA       []Key // 4 values
	RGB        []Key // 3 values
	Alpha      []Key // 1 value
}

// Empty reports whether the timeline has no keys.
func (t *SlotTimeline) Empty() bool {
	return len(t.Attachment) == 0 && len(t.RGBA) == 0 && len(t.RGB) == 0 && len(t.Alpha) == 0
}

// DeformKey offsets mesh vertices from the setup mesh: Vertices start at Offset in the flat
// list of deform values (x, y per vertex, or per bone weight of a weighted mesh).
type DeformKey struct {
	Time     float64
	Offset   int
	Vertices []float64
	Curve    Curve
}

// DeformTimeline holds the deform keys of a mesh attachment in a slot.
type DeformTimeline struct {
	Slot       int
	Attachment string
	Keys       []DeformKey
}

// DrawOffset moves a slot in the draw order, relative to its setup index.
type DrawOffset struct{ Slot, Offset int }

// DrawOrderKey changes the draw order; nil Offsets restore the setup order.
type DrawOrderKey struct {
	Time    float64
	Offsets []DrawOffset
}

// EventKey fires an event. Nil values take the event definition's.
type EventKey struct {
	Time   float64
	Name   string
	Int    *int
	Float  *float64
	String *string
}

// IKKey changes an IK constraint: V holds mix and softness.
type IKKey struct {
	Key
	BendPositive, Compress, Stretch bool
}

// IKTimeline holds the keys of one IK constraint.
type IKTimeline struct {
	IK   int
	Keys []IKKey
}

// Animation is a named set of timelines. Its length is the time of its last key.
type Animation struct {
	Name      string
	Bones     []*BoneTimeline
	Slots     []*SlotTimeline
	Deform    []*DeformTimeline
	DrawOrder []DrawOrderKey
	Events    []EventKey
	IK        []*IKTimeline
}

// BoneTimeline returns the timeline of bone b, creating it when create is set.
func (a *Animation) BoneTimeline(b int, create bool) *BoneTimeline {
	for _, t := range a.Bones {
		if t.Bone == b {
			return t
		}
	}
	if !create {
		return nil
	}
	t := &BoneTimeline{Bone: b, Ch: map[string][]Key{}}
	a.Bones = append(a.Bones, t)
	return t
}

// SlotTimeline returns the timeline of slot s, creating it when create is set.
func (a *Animation) SlotTimeline(s int, create bool) *SlotTimeline {
	for _, t := range a.Slots {
		if t.Slot == s {
			return t
		}
	}
	if !create {
		return nil
	}
	t := &SlotTimeline{Slot: s}
	a.Slots = append(a.Slots, t)
	return t
}

// DeformTimeline returns the deform timeline of an attachment in a slot, creating it when create
// is set.
func (a *Animation) DeformTimeline(s int, att string, create bool) *DeformTimeline {
	for _, t := range a.Deform {
		if t.Slot == s && t.Attachment == att {
			return t
		}
	}
	if !create {
		return nil
	}
	t := &DeformTimeline{Slot: s, Attachment: att}
	a.Deform = append(a.Deform, t)
	return t
}

// Prune drops empty timelines.
func (a *Animation) Prune() {
	bones := a.Bones[:0]
	for _, t := range a.Bones {
		for ch, k := range t.Ch {
			if len(k) == 0 {
				delete(t.Ch, ch)
			}
		}
		if !t.Empty() {
			bones = append(bones, t)
		}
	}
	a.Bones = bones
	slots := a.Slots[:0]
	for _, t := range a.Slots {
		if !t.Empty() {
			slots = append(slots, t)
		}
	}
	a.Slots = slots
	deform := a.Deform[:0]
	for _, t := range a.Deform {
		if len(t.Keys) > 0 {
			deform = append(deform, t)
		}
	}
	a.Deform = deform
	ik := a.IK[:0]
	for _, t := range a.IK {
		if len(t.Keys) > 0 {
			ik = append(ik, t)
		}
	}
	a.IK = ik
}

// DropLastCurves takes the bezier curve off the last key of every timeline: a curve shapes the
// way to the next key, so there it does nothing and has no place in the file. It returns the
// names of the timelines it was taken off.
func (a *Animation) DropLastCurves(s *Skeleton) []string {
	var out []string
	drop := func(c *Curve, name string) {
		if c.Kind == Bezier {
			*c = Curve{}
			out = append(out, name)
		}
	}
	last := func(keys []Key, name string) {
		if n := len(keys); n > 0 {
			drop(&keys[n-1].Curve, name)
		}
	}
	for _, t := range a.Bones {
		for _, ch := range SortedNames(t.Ch) {
			last(t.Ch[ch], s.Bones[t.Bone].Name+" "+ch)
		}
	}
	for _, t := range a.Slots {
		last(t.RGBA, s.Slots[t.Slot].Name+" color")
		last(t.RGB, s.Slots[t.Slot].Name+" color")
		last(t.Alpha, s.Slots[t.Slot].Name+" alpha")
	}
	for _, t := range a.Deform {
		if n := len(t.Keys); n > 0 {
			drop(&t.Keys[n-1].Curve, s.Slots[t.Slot].Name+" deform")
		}
	}
	for _, t := range a.IK {
		if n := len(t.Keys); n > 0 {
			drop(&t.Keys[n-1].Curve, "IK "+s.IK[t.IK].Name)
		}
	}
	return out
}

// Duration is the time of the last key.
func (a *Animation) Duration() float64 {
	end := a.MotionEnd()
	for _, e := range a.Events {
		end = max(end, e.Time)
	}
	return end
}

// MotionEnd is the time of the last key that changes the picture: any but an event's.
func (a *Animation) MotionEnd() float64 {
	max := 0.0
	see := func(t float64) {
		if t > max {
			max = t
		}
	}
	for _, t := range a.Bones {
		for _, keys := range t.Ch {
			for _, k := range keys {
				see(k.Time)
			}
		}
	}
	for _, t := range a.Slots {
		for _, k := range t.Attachment {
			see(k.Time)
		}
		for _, l := range [][]Key{t.RGBA, t.RGB, t.Alpha} {
			for _, k := range l {
				see(k.Time)
			}
		}
	}
	for _, t := range a.Deform {
		for _, k := range t.Keys {
			see(k.Time)
		}
	}
	for _, k := range a.DrawOrder {
		see(k.Time)
	}
	for _, t := range a.IK {
		for _, k := range t.Keys {
			see(k.Time)
		}
	}
	return max
}

func (a *Animation) validate(s *Skeleton) error {
	if a.Name == "" {
		return errf("it has no name")
	}
	// keys checks the values of a timeline's keys: n of each (any number when n < 0).
	keys := func(what string, n int, ks []Key) error {
		for _, k := range ks {
			if n >= 0 && len(k.V) != n {
				return errf("%s: a key has %d values, not %d", what, len(k.V), n)
			}
			if !geom.Sane(k.V...) || !k.Curve.finite() {
				return errf("%s: a number in the key at %g s is past %g", what, k.Time, float64(MaxNumber))
			}
		}
		return nil
	}
	for _, t := range a.Bones {
		if t.Bone < 0 || t.Bone >= len(s.Bones) {
			return errf("bad bone in a timeline")
		}
		for _, ch := range SortedNames(t.Ch) {
			if err := keys(fmt.Sprintf("bone %q, %s", s.Bones[t.Bone].Name, ch), ChannelSize(ch), t.Ch[ch]); err != nil {
				return err
			}
		}
	}
	for _, t := range a.Slots {
		if t.Slot < 0 || t.Slot >= len(s.Slots) {
			return errf("bad slot in a timeline")
		}
		sl := s.Slots[t.Slot]
		for _, k := range t.Attachment {
			if k.Name != "" && sl.Find(k.Name) == nil {
				return errf("slot %q: key shows %q, which the slot does not have", sl.Name, k.Name)
			}
		}
		for i, ks := range [][]Key{t.RGBA, t.RGB, t.Alpha} {
			if err := keys(fmt.Sprintf("slot %q, colour", sl.Name), []int{4, 3, 1}[i], ks); err != nil {
				return err
			}
		}
	}
	for _, t := range a.Deform {
		if t.Slot < 0 || t.Slot >= len(s.Slots) {
			return errf("bad slot in a deform timeline")
		}
		att := s.Slots[t.Slot].Find(t.Attachment)
		if att == nil || att.Type != Mesh {
			return errf("deform of %q in slot %q: no such mesh", t.Attachment, s.Slots[t.Slot].Name)
		}
		n := att.DeformLength()
		for _, k := range t.Keys {
			if k.Offset < 0 || k.Offset > n || len(k.Vertices) > n-k.Offset {
				return errf("deform of %q: a key covers values %d..%d of %d", t.Attachment, k.Offset, k.Offset+len(k.Vertices), n)
			}
			if !geom.Sane(k.Vertices...) || !k.Curve.finite() {
				return errf("deform of %q: a number in the key at %g s is past %g", t.Attachment, k.Time, float64(MaxNumber))
			}
		}
	}
	for _, t := range a.IK {
		if t.IK < 0 || t.IK >= len(s.IK) {
			return errf("bad IK in a timeline")
		}
		ks := make([]Key, len(t.Keys))
		for i := range t.Keys {
			ks[i] = t.Keys[i].Key
		}
		if err := keys(fmt.Sprintf("IK %q", s.IK[t.IK].Name), 2, ks); err != nil {
			return err
		}
	}
	for _, k := range a.DrawOrder {
		moved := map[int]bool{}
		for _, o := range k.Offsets {
			if o.Slot < 0 || o.Slot >= len(s.Slots) {
				return errf("bad slot in a draw order key")
			}
			if moved[o.Slot] {
				return errf("the draw order key at %g s moves slot %q twice", k.Time, s.Slots[o.Slot].Name)
			}
			moved[o.Slot] = true
		}
	}
	for _, e := range a.Events {
		if s.Event(e.Name) == nil {
			return errf("event %q is not defined", e.Name)
		}
	}
	var bad error
	last := 0.0
	a.EachTimeline(func(name string, times []*float64) {
		for i, t := range times {
			switch {
			case bad != nil:
			case !(*t >= 0 && *t <= MaxTime):
				bad = errf("%s: a key at %g s: times go from 0 to %d s", name, *t, MaxTime)
			case i > 0 && *t < *times[i-1]:
				bad = errf("%s: keys out of order", name)
			}
			last = math.Max(last, *t)
		}
	})
	if bad != nil {
		return bad
	}
	fps := s.FPS
	if fps <= 0 {
		fps = 30
	}
	if n := last * fps; n > MaxFrames {
		return errf("it lasts %g s, %.0f frames at %g fps: at most %d", last, n, fps, MaxFrames)
	}
	return nil
}

// finite tells whether a curve's handles are numbers one can reckon with. (Far above the change
// of value is fine: a nearly level key pair has such handles.)
func (c Curve) finite() bool {
	for _, b := range c.B {
		for _, v := range b {
			if !(math.Abs(v) <= 1e12) {
				return false
			}
		}
	}
	return true
}

func cloneKeys(keys []Key) []Key {
	if keys == nil {
		return nil
	}
	out := make([]Key, len(keys))
	for i, k := range keys {
		out[i] = k.Clone()
	}
	return out
}

// Clone returns a deep copy of the animation.
func (a *Animation) Clone() *Animation {
	c := &Animation{Name: a.Name}
	for _, t := range a.Bones {
		n := &BoneTimeline{Bone: t.Bone, Ch: map[string][]Key{}}
		for ch, keys := range t.Ch {
			n.Ch[ch] = cloneKeys(keys)
		}
		c.Bones = append(c.Bones, n)
	}
	for _, t := range a.Slots {
		c.Slots = append(c.Slots, &SlotTimeline{Slot: t.Slot, Attachment: append([]AttachmentKey(nil), t.Attachment...),
			RGBA: cloneKeys(t.RGBA), RGB: cloneKeys(t.RGB), Alpha: cloneKeys(t.Alpha)})
	}
	for _, t := range a.Deform {
		n := &DeformTimeline{Slot: t.Slot, Attachment: t.Attachment}
		for _, k := range t.Keys {
			k.Vertices = append([]float64(nil), k.Vertices...)
			k.Curve = k.Curve.Clone()
			n.Keys = append(n.Keys, k)
		}
		c.Deform = append(c.Deform, n)
	}
	for _, k := range a.DrawOrder {
		if k.Offsets != nil {
			k.Offsets = append([]DrawOffset{}, k.Offsets...)
		}
		c.DrawOrder = append(c.DrawOrder, k)
	}
	for _, e := range a.Events {
		if e.Int != nil {
			v := *e.Int
			e.Int = &v
		}
		if e.Float != nil {
			v := *e.Float
			e.Float = &v
		}
		if e.String != nil {
			v := *e.String
			e.String = &v
		}
		c.Events = append(c.Events, e)
	}
	for _, t := range a.IK {
		n := &IKTimeline{IK: t.IK}
		for _, k := range t.Keys {
			k.Key = k.Clone()
			n.Keys = append(n.Keys, k)
		}
		c.IK = append(c.IK, n)
	}
	return c
}

// EachTimeline calls f with the key times of every timeline (event and draw order keys count
// as one timeline each); f may change them.
func (a *Animation) EachTimeline(f func(name string, times []*float64)) {
	keyTimes := func(keys []Key) []*float64 {
		out := make([]*float64, len(keys))
		for i := range keys {
			out[i] = &keys[i].Time
		}
		return out
	}
	for _, t := range a.Bones {
		for _, ch := range SortedNames(t.Ch) {
			f(fmt.Sprintf("bone %d %s", t.Bone, ch), keyTimes(t.Ch[ch]))
		}
	}
	for _, t := range a.Slots {
		at := make([]*float64, len(t.Attachment))
		for i := range t.Attachment {
			at[i] = &t.Attachment[i].Time
		}
		f(fmt.Sprintf("slot %d attachment", t.Slot), at)
		f(fmt.Sprintf("slot %d rgba", t.Slot), keyTimes(t.RGBA))
		f(fmt.Sprintf("slot %d rgb", t.Slot), keyTimes(t.RGB))
		f(fmt.Sprintf("slot %d alpha", t.Slot), keyTimes(t.Alpha))
	}
	for _, t := range a.Deform {
		dt := make([]*float64, len(t.Keys))
		for i := range t.Keys {
			dt[i] = &t.Keys[i].Time
		}
		f(fmt.Sprintf("deform %d %s", t.Slot, t.Attachment), dt)
	}
	do := make([]*float64, len(a.DrawOrder))
	for i := range a.DrawOrder {
		do[i] = &a.DrawOrder[i].Time
	}
	f("draw order", do)
	ev := make([]*float64, len(a.Events))
	for i := range a.Events {
		ev[i] = &a.Events[i].Time
	}
	f("events", ev)
	for _, t := range a.IK {
		it := make([]*float64, len(t.Keys))
		for i := range t.Keys {
			it[i] = &t.Keys[i].Time
		}
		f(fmt.Sprintf("ik %d", t.IK), it)
	}
}
