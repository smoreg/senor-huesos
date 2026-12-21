// SPDX-License-Identifier: MIT OR Apache-2.0

package ops

import (
	"fmt"
	"image"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/par"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

func init() {
	register(&Spec{Name: "fit", Summary: "turn bones so that the figure matches a drawing: from the pose as keyed, it tries turns and keeps what makes outline and colours agree better, then keys them at the moment the reference shows; pose it roughly first",
		Fields: []string{"ref: reference (it must show a moment of an animation)", "bones: {bone: degrees it may turn at most from its pose now}",
			"move: {bone: canvas px it may move at most}", "hidden: [slots] the drawing does not have", "curve: curve of the keys"},
		new: func() Op { return &fitOp{} }})
}

type fitOp struct {
	Ref    string             `json:"ref"`
	Bones  map[string]float64 `json:"bones"`
	Move   map[string]float64 `json:"move"`
	Hidden []string           `json:"hidden"`
	Curve  *CurveSpec         `json:"curve"`
}

// fitSize is the longer side of the picture two drawings are compared on.
const fitSize = 320

// fitParam is one number a fit changes: a bone's turn (degrees) or a shift along one of its
// parent's axes.
type fitParam struct {
	bone  int
	axis  int // 0 turn, 1 x, 2 y
	most  float64
	least float64 // the last step
}

// fitter compares poses of one moment with a drawing.
type fitter struct {
	c      *Ctx
	a      *model.Animation
	t      float64
	hidden []int
	params []fitParam
	view   raster.View
	w, h   int
	want   *raster.Canvas
	ink    float64 // pixels of the drawing
	imgs   *pictures
	tried  int

	canvases sync.Pool
}

// pictures serves the project's pictures, those added earlier in the same edit too, reduced to
// the scale they are drawn at.
type pictures struct {
	c     *Ctx
	scale float64
	mu    sync.Mutex
	m     map[string]*raster.Texture
}

func (p *pictures) Texture(name string) (*raster.Texture, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t := p.m[name]; t != nil {
		return t, nil
	}
	var t *raster.Texture
	if img, ok := p.c.pending[p.c.P.ImagePath(name)]; ok {
		t = raster.NewTexture(img)
	} else {
		var err error
		if t, err = p.c.P.Texture(name); err != nil {
			return nil, err
		}
	}
	t = t.Reduced(p.scale)
	p.m[name] = t
	return t, nil
}

func (o *fitOp) apply(c *Ctx) error {
	r := c.P.Meta.Refs[o.Ref]
	if r == nil {
		return fmt.Errorf("no reference %q%s", o.Ref, suggest(o.Ref, project.SortedKeys(c.P.Meta.Refs)))
	}
	if r.Anim == "" {
		return fmt.Errorf("reference %s shows the setup pose, and fit writes keys: say which moment it shows (ref op: anim, frame)", o.Ref)
	}
	a, err := c.anim(r.Anim)
	if err != nil {
		return fmt.Errorf("reference %s: %w", o.Ref, err)
	}
	if len(o.Bones)+len(o.Move) == 0 {
		return fmt.Errorf("bones: which may turn and by how many degrees at most: {\"torso\": 20}")
	}
	img, err := c.loadImage(c.P.RefPath(r))
	if err != nil {
		return err
	}
	f := &fitter{c: c, a: a, t: r.Time}
	for _, n := range o.Hidden {
		s, err := c.slot(n)
		if err != nil {
			return fmt.Errorf("hidden: %w", err)
		}
		f.hidden = append(f.hidden, s)
	}
	if err := f.freedom(o); err != nil {
		return err
	}
	if err := f.frame(r, img); err != nil {
		return err
	}
	v := make([]float64, len(f.params))
	outline0, colour0 := f.compare(v)
	f.search(v)
	outline1, colour1 := f.compare(v)
	overlap := f.overlap(v) // before the keys are written: v is the way from the pose as keyed
	f.write(v, o.Curve)

	at := ""
	for i, q := range f.params {
		if math.Abs(v[i]) > q.most-q.least/2 {
			name := c.P.Sk.Bones[q.bone].Name
			if !strings.Contains(at, name) {
				at += ", " + name
			}
		}
	}
	if at != "" {
		at = "; stopped at the limit: " + at[2:]
	}
	c.note("fit %s: the outline is off by %.1f%% of the figure (was %.1f%%), colours by %.1f%% (was %.1f%%), after %d tries%s; silhouettes overlap %.1f%% (IoU, as check reference counts it)",
		o.Ref, 100*outline1, 100*outline0, 100*colour1, 100*colour0, f.tried, at, 100*overlap)
	return nil
}

// freedom lists what may change: parents first, turns before shifts.
func (f *fitter) freedom(o *fitOp) error {
	sk := f.c.P.Sk
	add := func(names map[string]float64, unit string, limit float64, axes ...int) error {
		for _, n := range project.SortedKeys(names) {
			b, err := f.c.bone(n)
			if err != nil {
				return err
			}
			most := names[n]
			if most <= 0 || most > limit {
				return fmt.Errorf("%s: how many %s it may go at most, up to %.0f", n, unit, limit)
			}
			if ik := f.c.ikAt(f.a, f.t, b); ik != "" {
				return fmt.Errorf("IK %s bends %s at this moment: fit its target instead (move)", ik, n)
			}
			for _, x := range axes {
				q := fitParam{bone: b, axis: x, most: most, least: 0.5}
				if x > 0 { // a shift is counted in the parent's units
					if pb := sk.Bones[b].Parent; pb >= 0 {
						if s := math.Sqrt(math.Abs(pose.At(sk, f.a, f.t).World[pb].Det())); s > 1e-6 {
							q.most, q.least = q.most/s, q.least/s
						}
					}
				}
				f.params = append(f.params, q)
			}
		}
		return nil
	}
	if err := add(o.Move, "px", 1000, 1, 2); err != nil {
		return err
	}
	if err := add(o.Bones, "degrees", 180, 0); err != nil {
		return err
	}
	sort.SliceStable(f.params, func(i, j int) bool { return f.params[i].bone < f.params[j].bone })
	return nil
}

// frame chooses the view that holds the drawing and the pose as it is now, and draws the former.
func (f *fitter) frame(r *project.Ref, img image.Image) error {
	minX, minY, maxX, maxY, ok := f.posed(make([]float64, len(f.params))).Bounds()
	if !ok {
		return fmt.Errorf("nothing shows at %.4g s of %s", f.t, f.a.Name)
	}
	d, err := f.c.P.Drawing(r, img)
	if err != nil {
		return err
	}
	for _, q := range [2][2]float64{{d.Box[0], d.Box[1]}, {d.Box[2], d.Box[3]}} {
		w := f.c.P.ToWorld(q)
		minX, maxX = math.Min(minX, w.X), math.Max(maxX, w.X)
		minY, maxY = math.Min(minY, w.Y), math.Max(maxY, w.Y)
	}
	const margin = 12
	k := (fitSize - 2*margin) / math.Max(maxX-minX, maxY-minY)
	f.w, f.h = int(math.Ceil((maxX-minX)*k))+2*margin, int(math.Ceil((maxY-minY)*k))+2*margin
	f.view = raster.Fit(minX, minY, maxX, maxY, f.w, f.h, margin)
	f.imgs = &pictures{c: f.c, scale: f.view.S, m: map[string]*raster.Texture{}}
	f.canvases.New = func() any { return raster.NewCanvas(f.w, f.h) }
	f.want = raster.NewCanvas(f.w, f.h)
	d.Draw(f.want, f.c.P, f.view, 1)
	for i := 3; i < len(f.want.Pix); i += 4 {
		f.ink += float64(f.want.Pix[i])
	}
	if lost := raster.DrawPose(raster.NewCanvas(f.w, f.h), f.posed(make([]float64, len(f.params))), f.imgs, f.view); len(lost) > 0 {
		return fmt.Errorf("these pictures cannot be read: %s", strings.Join(lost, ", "))
	}
	return nil
}

// posed is the pose with the given changes.
func (f *fitter) posed(v []float64) *pose.Pose {
	ps := &pose.Pose{Sk: f.c.P.Sk}
	ps.Reset()
	ps.Apply(f.a, f.t, 1)
	for _, s := range f.hidden {
		ps.Attachment[s] = ""
	}
	for i, q := range f.params {
		l := &ps.Local[q.bone]
		switch q.axis {
		case 0:
			l.Rotation += v[i]
		case 1:
			l.X += v[i]
		case 2:
			l.Y += v[i]
		}
	}
	ps.UpdateWorld()
	return ps
}

// compare draws a pose and returns how much of the figure's area is off: where only one of the
// two has anything, and where both have but in other colours.
func (f *fitter) compare(v []float64) (outline, colour float64) {
	got := f.canvases.Get().(*raster.Canvas)
	defer f.canvases.Put(got)
	clear(got.Pix)
	raster.DrawPose(got, f.posed(v), f.imgs, f.view)
	for i := 0; i < len(got.Pix); i += 4 {
		g, w := got.Pix[i:i+4], f.want.Pix[i:i+4]
		if g[3] < 0.02 && w[3] < 0.02 {
			continue
		}
		outline += math.Abs(float64(g[3] - w[3]))
		if g[3] > 0.5 && w[3] > 0.5 {
			d := math.Max(math.Abs(float64(g[0]-w[0])), math.Max(math.Abs(float64(g[1]-w[1])), math.Abs(float64(g[2]-w[2]))))
			colour += math.Min(1, 3*d)
		}
	}
	return outline / f.ink, colour / f.ink
}

// overlap is the IoU of the two silhouettes: what both cover out of what either covers.
func (f *fitter) overlap(v []float64) float64 {
	got := f.canvases.Get().(*raster.Canvas)
	defer f.canvases.Put(got)
	clear(got.Pix)
	raster.DrawPose(got, f.posed(v), f.imgs, f.view)
	both, either := 0, 0
	for i := 3; i < len(got.Pix); i += 4 {
		g, w := got.Pix[i] > 0.5, f.want.Pix[i] > 0.5
		if g && w {
			both++
		}
		if g || w {
			either++
		}
	}
	if either == 0 {
		return 0
	}
	return float64(both) / float64(either)
}

// score is what the search lowers: the mismatch, and a little for every step away from the pose
// it starts from, so that what makes no difference stays.
func (f *fitter) score(v []float64) float64 {
	outline, colour := f.compare(v)
	s := outline + 0.5*colour
	for i, q := range f.params {
		away := v[i] / q.most
		s += 5e-4 * away * away
	}
	return s
}

// fitMove changes several numbers together by a step: a share of the step for each.
type fitMove struct {
	turn  int             // the bone turned, -1 for a plain shift
	with  map[int]float64 // by parameter
	most  float64         // the limit the step is counted from
	least float64
	pivot int // the first of the two shifts that keep the tip of the turned bone in place, or -1
}

// moves lists the ways to change the pose. One number at a time is not enough: a body turned too
// far with its arm turned back looks almost right, and neither alone can be put right without
// making it worse. So a bone also turns with the ones below it keeping their direction, and about
// its tip instead of its origin.
func (f *fitter) moves() []fitMove {
	sk := f.c.P.Sk
	turns, shifts := map[int]int{}, map[int]int{} // parameters by bone; of a shift, the first
	for i, q := range f.params {
		switch q.axis {
		case 0:
			turns[q.bone] = i
		case 1:
			shifts[q.bone] = i
		}
	}
	var out []fitMove
	for i, q := range f.params {
		if q.axis > 0 {
			out = append(out, fitMove{turn: -1, with: map[int]float64{i: 1}, most: q.most, least: q.least, pivot: -1})
			continue
		}
		one := fitMove{turn: q.bone, with: map[int]float64{i: 1}, most: q.most, least: q.least, pivot: -1}
		kept := one
		kept.with = map[int]float64{i: 1}
		for b, k := range turns { // the nearest turning bones below
			up := sk.Bones[b].Parent
			for up >= 0 && up != q.bone {
				if _, ok := turns[up]; ok {
					break
				}
				up = sk.Bones[up].Parent
			}
			if up == q.bone {
				kept.with[k] = -1
			}
		}
		ways := []fitMove{one}
		if len(kept.with) > 1 {
			ways = append(ways, kept)
		}
		if at, ok := shifts[q.bone]; ok {
			for _, w := range ways[:len(ways):len(ways)] {
				w.pivot = at
				ways = append(ways, w)
			}
		}
		out = append(out, ways...)
	}
	return out
}

// moved is v after a move by a step, within the limits.
func (f *fitter) moved(v []float64, m fitMove, step float64) []float64 {
	u := append([]float64(nil), v...)
	for i, k := range m.with {
		u[i] += k * step
	}
	if m.pivot >= 0 {
		// Where the tip lies from the origin, in the parent's frame, before and after.
		b := f.c.P.Sk.Bones[m.turn]
		l := f.posed(v).Local[m.turn]
		tip := func(a float64) geom.Vec {
			return geom.Vec{X: math.Cos(a * geom.Deg), Y: math.Sin(a * geom.Deg)}.Scale(b.Length * l.ScaleX)
		}
		d := tip(l.Rotation + l.ShearX).Sub(tip(l.Rotation + l.ShearX + step))
		u[m.pivot] += d.X
		u[m.pivot+1] += d.Y
	}
	for i, q := range f.params {
		u[i] = math.Max(-q.most, math.Min(q.most, u[i]))
	}
	return u
}

// search makes moves by a step that halves from half the limit down. It tries a handful of moves
// at once, both ways each, and makes the best one while it gets better.
func (f *fitter) search(v []float64) {
	best := f.score(v)
	try := func(us [][]float64) bool {
		us = slices.DeleteFunc(us, func(u []float64) bool { return slices.Equal(u, v) })
		if len(us) == 0 {
			return false
		}
		got := make([]float64, len(us))
		par.Do(len(us), func(i int) { got[i] = f.score(us[i]) })
		f.tried += len(us)
		k := 0
		for i := range got {
			if got[i] < got[k] {
				k = i
			}
		}
		if got[k] >= best-1e-6 {
			return false
		}
		best = got[k]
		copy(v, us[k])
		return true
	}
	const handful = 5
	moves := f.moves()
	for part := 0.5; ; part /= 2 {
		var now []fitMove
		for _, m := range moves {
			if part*m.most >= m.least/2 {
				now = append(now, m)
			}
		}
		if len(now) == 0 {
			return
		}
		for range 6 {
			better := false
			before := append([]float64(nil), v...)
			for ms := range slices.Chunk(now, handful) {
				for range 2 * handful {
					var us [][]float64
					for _, m := range ms {
						us = append(us, f.moved(v, m, part*m.most), f.moved(v, m, -part*m.most))
					}
					if !try(us) {
						break
					}
					better = true
				}
			}
			if !better {
				break
			}
			// What the pass changed, once more.
			on := make([]float64, len(v))
			for i, q := range f.params {
				on[i] = math.Max(-q.most, math.Min(q.most, 2*v[i]-before[i]))
			}
			try([][]float64{on})
		}
	}
}

// write keys the changed pose of every bone that was free to change.
func (f *fitter) write(v []float64, cs *CurveSpec) {
	turn, shift := map[int]float64{}, map[int]*geom.Vec{}
	var turns, shifts []int
	for i, q := range f.params {
		switch q.axis {
		case 0:
			turn[q.bone] = v[i]
			turns = append(turns, q.bone)
		case 1:
			shift[q.bone] = &geom.Vec{X: v[i]}
			shifts = append(shifts, q.bone)
		case 2:
			shift[q.bone].Y = v[i]
		}
	}
	timeline := func(b int) *model.BoneTimeline {
		tl := f.a.BoneTimeline(b, true)
		if tl.Ch == nil {
			tl.Ch = map[string][]model.Key{}
		}
		return tl
	}
	for _, b := range turns {
		tl := timeline(b)
		writeBoneKey(tl, model.ChRotate, f.t, []float64{geom.Round(sampleChannel(tl, model.ChRotate, f.t)[0]+turn[b], 2)}, cs)
	}
	for _, b := range shifts {
		tl := timeline(b)
		at := sampleChannel(tl, model.ChTranslate, f.t)
		writeBoneKey(tl, model.ChTranslate, f.t, []float64{geom.Round(at[0]+shift[b].X, 2), geom.Round(at[1]+shift[b].Y, 2)}, cs)
	}
}
