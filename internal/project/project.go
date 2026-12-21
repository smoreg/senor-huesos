// SPDX-License-Identifier: MIT OR Apache-2.0

// Package project is a huesos project on disk: a folder with skeleton.json (skeleton JSON 4.2),
// images/, huesos.json (what the skeleton format has no room for) and .history/.
package project

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/jsonx"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/raster"
	"github.com/smoreg/senor-huesos/internal/spine"
)

// File names inside a project folder.
const (
	SkeletonFile = "skeleton.json"
	MetaFile     = "huesos.json"
	HistoryDir   = ".history"
	OutDir       = "out" // where exports go unless told otherwise
)

// Meta is huesos.json. Points are canvas pixels (Y down): the picture the parts were drawn on.
// Root is the canvas point of skeleton (0, 0).
type Meta struct {
	Format int       `json:"format"`
	Canvas geom.Pair `json:"canvas"`
	Root   geom.Pair `json:"root"`
	// Feet: bones that stand on the ground in the clips (checked for sliding).
	Feet []string `json:"feet,omitempty"`
	// Grips: a hand bone holding an item bone at a point.
	Grips []Grip `json:"grips,omitempty"`
	// Limits: how far joints may turn.
	Limits []Limit `json:"limits,omitempty"`
	// Ground: y of the ground line, canvas px; nothing should go below it. nil when it was not said.
	Ground *float64 `json:"ground,omitempty"`
	// Clips: the game's contract for each animation.
	Clips map[string]*Clip `json:"clips,omitempty"`
	// Refs: pictures to compare against, by name.
	Refs map[string]*Ref `json:"refs,omitempty"`
	// Allow: warnings looked at and found right, so the checks keep quiet about them.
	Allow []Allowed `json:"allow,omitempty"`
	// Dropped: what the skeleton file the project was imported from had and huesos does not keep.
	Dropped []string `json:"dropped,omitempty"`
}

// Checks names every check that can be run.
var Checks = []string{"structure", "mesh", "reach", "jumps", "contract", "gaps", "feet", "grip", "limits", "ground", "reference"}

// What the contract check finds in a clip as a whole has one of these places.
const (
	AtClip     = "clip"
	AtClipEnd  = "clip end"
	AtClipLoop = "clip loop"
	AtClipCell = "clip cell"
)

// Allowed is a warning that is right as it is: the check does not report it unless it is worse
// than UpTo.
type Allowed struct {
	Check string   `json:"check"`
	Where string   `json:"where"`           // as the finding names the place
	Anim  string   `json:"anim,omitempty"`  // "" for every animation
	UpTo  *float64 `json:"up_to,omitempty"` // in what the check measures (px, degrees); nil for any size
	Why   string   `json:"why,omitempty"`
}

// About tells whether it is about a finding of this check at this place.
func (a *Allowed) About(check, where, anim string) bool {
	return a.Check == check && a.Where == where && (a.Anim == "" || a.Anim == anim)
}

// Covers tells whether a finding of this size is allowed.
func (a *Allowed) Covers(check, where, anim string, size float64) bool {
	return a.About(check, where, anim) && (a.UpTo == nil || size <= *a.UpTo)
}

// Grip says a hand holds an item: the item's grip point stays on the hand.
type Grip struct {
	Hand  string    `json:"hand"`  // bone
	Item  string    `json:"item"`  // bone
	Point geom.Pair `json:"point"` // canvas px in the setup pose
}

// GroundSlack is how far below the ground a picture may show, canvas px: an outline's width.
const GroundSlack = 3.0

// Limit says how far a bone may turn: degrees on the screen, counter-clockwise, from the line of
// the bone it hangs on (or of another one, Of). 0 is straight on.
type Limit struct {
	Bone string  `json:"bone"`
	Of   string  `json:"of,omitempty"`
	From float64 `json:"from"`
	To   float64 `json:"to"`
}

// Past is how many degrees a turn lies outside the limit, by the shorter way round; 0 within it.
func (l *Limit) Past(turn float64) float64 {
	if t := turn - 360*math.Floor((turn-l.From)/360); t <= l.To {
		return 0
	}
	return math.Min(math.Abs(geom.WrapDeg(turn-l.From)), math.Abs(geom.WrapDeg(turn-l.To)))
}

// Check reports what is wrong with the limit, or nil.
func (l *Limit) Check() error {
	if !(l.From >= -360 && l.To <= 360 && l.From <= l.To && l.To-l.From < 360) {
		return fmt.Errorf("the limit of %s runs from %g° to %g°: give from below to, less than a full turn apart", l.Bone, l.From, l.To)
	}
	return nil
}

// LimitOf is the limit of a bone against another one ("": its parent), or nil.
func (m *Meta) LimitOf(bone, of string) *Limit {
	for i := range m.Limits {
		if l := &m.Limits[i]; l.Bone == bone && l.Of == of {
			return l
		}
	}
	return nil
}

// Clip is the game's contract for an animation. Its frames last 1/FPS s each, or as long as
// Durations says when they differ.
type Clip struct {
	Frames    int              `json:"frames"`              // frame count of the strip
	FPS       float64          `json:"fps,omitempty"`       // frames per second, when all frames last as long
	Durations []float64        `json:"durations,omitempty"` // seconds each frame lasts, when they differ
	Loop      bool             `json:"loop,omitempty"`      // the last frame leads back to the first
	Hit       []int            `json:"hit,omitempty"`       // frames (from 0) where a hit lands
	Cell      int              `json:"cell,omitempty"`      // strip cell size in px (square)
	FeetY     int              `json:"feet,omitempty"`      // y of the ground line in the cell
	Scale     float64          `json:"scale,omitempty"`     // strip px per canvas px
	Events    map[string][]int `json:"events,omitempty"`    // event name -> frames
}

// FrameDuration is how long frame i lasts (frames past the end last as long as the last one).
func (c *Clip) FrameDuration(i int) float64 {
	if n := len(c.Durations); n > 0 {
		return c.Durations[min(max(i, 0), n-1)]
	}
	if c.FPS <= 0 {
		return 0
	}
	return 1 / c.FPS
}

// TimeOf is the time a frame number starts at; a fractional frame lies between two frames'
// starts. Times are rounded as key times are (to 0.01 ms), so a frame's time and a key put at
// that frame agree exactly.
func (c *Clip) TimeOf(f float64) float64 {
	if len(c.Durations) == 0 {
		if c.FPS <= 0 {
			return 0
		}
		return RoundTime(f / c.FPS)
	}
	t, i := 0.0, 0
	for ; i < len(c.Durations) && float64(i+1) <= f; i++ {
		t += c.Durations[i]
	}
	return RoundTime(t + (f-float64(i))*c.FrameDuration(i)) // past the end frames last as long as the last one
}

// FrameTime is the time frame i starts at; frame Frames is the clip's end.
func (c *Clip) FrameTime(i int) float64 { return c.TimeOf(float64(i)) }

// Duration is the clip length in seconds (a loop's last frame leads back to frame 0 there).
func (c *Clip) Duration() float64 { return c.FrameTime(c.Frames) }

// FrameAt is the frame starting nearest to time t (Frames: the clip's end).
func (c *Clip) FrameAt(t float64) int {
	best, bd := 0, math.Inf(1)
	for i, start := range c.starts() {
		if d := math.Abs(start - t); d < bd {
			best, bd = i, d
		}
	}
	return best
}

// starts are the times the frames start at, and the clip's end.
func (c *Clip) starts() []float64 {
	out := make([]float64, c.Frames+1)
	t := 0.0
	for i := range out {
		if len(c.Durations) == 0 {
			out[i] = c.FrameTime(i)
			continue
		}
		out[i] = RoundTime(t)
		t += c.FrameDuration(i)
	}
	return out
}

// Timing describes the frame times for messages: "12 fps" or "durations 0.09, 0.06 s".
func (c *Clip) Timing() string {
	if len(c.Durations) == 0 {
		return fmt.Sprintf("%g fps", c.FPS)
	}
	d := make([]string, len(c.Durations))
	for i, v := range c.Durations {
		d[i] = fmt.Sprintf("%g", v)
	}
	return "durations " + strings.Join(d, ", ") + " s"
}

// What a strip may ask for.
const (
	MaxCell  = 4096 // a cell's side, px
	MaxScale = 1000 // cell px per canvas px
)

// Check reports what is wrong with the contract, or nil.
func (c *Clip) Check() error {
	switch {
	case c.Frames < 1 || c.Frames > model.MaxFrames:
		return fmt.Errorf("%d frames: give 1 to %d", c.Frames, model.MaxFrames)
	case len(c.Durations) == 0 && !(c.FPS > 0 && c.FPS <= model.MaxFPS):
		return fmt.Errorf("give fps above 0 (up to %d), or durations", model.MaxFPS)
	case len(c.Durations) > 0 && len(c.Durations) != c.Frames:
		return fmt.Errorf("durations has %d values for %d frames", len(c.Durations), c.Frames)
	case c.Cell < 0 || c.FeetY < 0 || c.Scale < 0:
		return fmt.Errorf("cell, feet and scale must not be negative")
	case c.Cell > 0 && c.FeetY > c.Cell:
		return fmt.Errorf("feet (%d) is below the cell (%d)", c.FeetY, c.Cell)
	case c.Cell > MaxCell || c.FeetY > MaxCell:
		return fmt.Errorf("cell %d, feet %d: a cell is at most %d px", c.Cell, c.FeetY, MaxCell)
	case c.Scale > MaxScale:
		return fmt.Errorf("scale %g: strip px per canvas px, at most %d", c.Scale, MaxScale)
	}
	for i, d := range c.Durations {
		if !(d > 0) {
			return fmt.Errorf("frame %d lasts %g s: durations must be above 0", i, d)
		}
	}
	if d := c.Duration(); !(d <= model.MaxTime) {
		return fmt.Errorf("the frames last %g s together: at most %d", d, model.MaxTime)
	}
	inRange := func(what string, f []int) error {
		for _, x := range f {
			if x < 0 || x >= c.Frames {
				return fmt.Errorf("%s frame %d is outside 0..%d", what, x, c.Frames-1)
			}
		}
		return nil
	}
	if err := inRange("hit", c.Hit); err != nil {
		return err
	}
	for _, n := range SortedKeys(c.Events) {
		if err := inRange("event "+n, c.Events[n]); err != nil {
			return err
		}
	}
	return nil
}

// FrameTimes are the times of an animation's frames, and whether it loops: those of its clip
// contract, else every frame at the skeleton's rate up to its last key.
func (p *Project) FrameTimes(a *model.Animation) ([]float64, bool) {
	var times []float64
	if cl := p.Meta.Clips[a.Name]; cl != nil && cl.Check() == nil {
		return cl.starts()[:cl.Frames], cl.Loop
	}
	fps := p.FPS()
	n := int(math.Floor((a.Duration()+1e-5)*fps)) + 1 // key times are rounded: frame 4 of 30 fps lies at 0.13333 s
	for i := range n {
		times = append(times, FrameTime(i, fps))
	}
	return times, false
}

// FPS is the skeleton's frame rate (30 when unset).
func (p *Project) FPS() float64 {
	if p.Sk.FPS > 0 {
		return p.Sk.FPS
	}
	return 30
}

// FrameTime is the time of frame i at fps, rounded as key times are (to 0.01 ms).
func FrameTime(i int, fps float64) float64 { return RoundTime(float64(i) / fps) }

// RoundTime rounds a time as key times are kept (to 0.01 ms).
func RoundTime(t float64) float64 { return math.Round(t*1e5) / 1e5 }

// Ref is a reference picture.
type Ref struct {
	Image  string    `json:"image"`           // path relative to the project folder
	Offset geom.Pair `json:"offset"`          // canvas px of its top-left corner
	Scale  float64   `json:"scale,omitempty"` // canvas px per image px (default 1)
	Anim   string    `json:"anim,omitempty"`  // the pose it shows: animation ("" = setup)
	Time   float64   `json:"time,omitempty"`  // and time
	Flip   bool      `json:"flip,omitempty"`  // mirrored horizontally
}

// Project is an open project.
type Project struct {
	Dir     string
	Within  string // the folder every file read or written lies in, wherever links lead ("": no limit)
	Sk      *model.Skeleton
	Meta    *Meta
	Dropped []string // features of the skeleton file huesos does not keep
	Notes   []string // read from a step: what is not as it was then

	cache   *imageCache
	pending map[string]image.Image // pictures read instead of files, by path (a dry run's)
	seen    *contents              // the files as last read or written, to notice others' changes
	shown   map[string]string      // at a step: the pictures whose files hold something else now, by slash path, as hashes of the history's copies
}

// imageCache holds decoded images, shared by clones of a project.
type imageCache struct {
	mu   sync.Mutex
	m    map[string]*raster.Texture // nil value: the image failed to load, as errs tells
	errs map[string]error
}

// Canvas returns the canvas mapping.
func (p *Project) Canvas() geom.Canvas {
	return geom.Canvas{Root: geom.Vec{X: p.Meta.Root[0], Y: p.Meta.Root[1]}}
}

// ToWorld converts canvas px to skeleton space.
func (p *Project) ToWorld(px [2]float64) geom.Vec {
	return p.Canvas().ToWorld(geom.Vec{X: px[0], Y: px[1]})
}

// ToCanvas converts skeleton space to canvas px, rounded to 0.01.
func (p *Project) ToCanvas(w geom.Vec) [2]float64 {
	c := p.Canvas().ToCanvas(w)
	return [2]float64{geom.Round(c.X, 2), geom.Round(c.Y, 2)}
}

// Load opens a project folder (or the skeleton.json inside it).
func Load(path string) (*Project, error) { return LoadWithin("", path) }

// LoadWithin opens a project whose files must all lie in a folder, wherever links lead.
func LoadWithin(within, path string) (*Project, error) {
	dir := path
	if strings.HasSuffix(strings.ToLower(path), ".json") {
		dir = filepath.Dir(path)
	}
	now, err := (&Project{Dir: dir, Within: within}).onDisk()
	if err != nil {
		return nil, err
	}
	if now.skel == nil {
		return nil, fmt.Errorf("no project at %s: it has no %s", dir, SkeletonFile)
	}
	if now.meta == nil {
		if h := HistoryOf(within, dir); h.LastStep() > 0 {
			if s, err := h.readStep(h.LastStep()); err != nil || string(s.Meta) != "null" { // a default one would pass for it
				return nil, fmt.Errorf("%s is gone from %s: it held the canvas, the clips and all else the skeleton has no room for", MetaFile, dir)
			}
		}
	}
	p, err := fromBytes(dir, now.skel, now.meta)
	if err != nil {
		return nil, err
	}
	p.Within, p.seen = within, now
	return p, nil
}

// fromBytes makes a project from the contents of skeleton.json and huesos.json (nil meta: a
// default one).
func fromBytes(dir string, skel, meta []byte) (*Project, error) {
	res, err := spine.Read(skel)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", SkeletonFile, err)
	}
	p := &Project{Dir: dir, Sk: res.Skeleton, Dropped: res.Dropped, cache: &imageCache{}}
	if im := p.Sk.Images; im != "" && !local(im) {
		return nil, fmt.Errorf("%s: its images folder %q is outside the project", SkeletonFile, im)
	}
	if meta == nil {
		if p.Meta, err = DefaultMeta(p.Sk); err != nil {
			return nil, fmt.Errorf("%s: %w", SkeletonFile, err)
		}
	} else if p.Meta, err = readMeta(meta); err != nil {
		return nil, fmt.Errorf("%s: %w", MetaFile, err)
	}
	return p, nil
}

// format is the number of the huesos.json layout this version reads and writes.
const format = 1

// readMeta reads huesos.json. It refuses what it does not know: saving would lose it.
func readMeta(data []byte) (*Meta, error) {
	var head struct{ Format int }
	if err := json.Unmarshal(data, &head); err == nil && (head.Format < 0 || head.Format > format) {
		return nil, fmt.Errorf("it is of format %d, and this version of huesos reads format %d", head.Format, format)
	}
	m := &Meta{}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(m); err != nil {
		return nil, jsonx.Explain(data, m, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("there is more after its object")
	}
	m.Format = format
	return m, m.check()
}

// Check refuses a project the rest could not work with, or read back once saved.
func (p *Project) Check() error {
	if err := p.Sk.Validate(); err != nil {
		return err
	}
	return p.Meta.check()
}

// check refuses a huesos.json the rest cannot work with. (A clip that contradicts itself is a
// finding of the checks, not an error here.)
func (m *Meta) check() error {
	if err := CheckCanvas(m.Canvas, m.Root); err != nil {
		return err
	}
	for _, g := range m.Grips {
		if !geom.Sane(g.Point[:]...) {
			return fmt.Errorf("grip of %s on %s: its point is past %g px", g.Hand, g.Item, float64(model.MaxNumber))
		}
	}
	for i := range m.Limits {
		if err := m.Limits[i].Check(); err != nil {
			return err
		}
	}
	if m.Ground != nil && !geom.Sane(*m.Ground) {
		return fmt.Errorf("the ground line is past %g px", float64(model.MaxNumber))
	}
	for _, n := range SortedKeys(m.Clips) {
		if m.Clips[n] == nil {
			return fmt.Errorf("clip %s is empty", n)
		}
	}
	for _, n := range SortedKeys(m.Refs) {
		r := m.Refs[n]
		switch {
		case r == nil || !local(r.Image):
			return fmt.Errorf("reference %s needs an image inside the project folder", n)
		case !geom.Sane(r.Offset[:]...) || !(r.Scale >= 0 && r.Scale <= 1000):
			return fmt.Errorf("reference %s: offset %v, scale %g: too far for any canvas", n, r.Offset, r.Scale)
		case !(r.Time >= 0 && r.Time <= model.MaxTime):
			return fmt.Errorf("reference %s: time %g s is outside 0..%d", n, r.Time, model.MaxTime)
		}
	}
	return nil
}

// MaxCanvas is the longest side a canvas may have, px.
const MaxCanvas = 32768

// CheckCanvas refuses a canvas no project can have, and a root point too far from it.
func CheckCanvas(canvas, root [2]float64) error {
	for _, v := range canvas {
		if !(v > 0 && v <= MaxCanvas) || v != math.Trunc(v) {
			return fmt.Errorf("canvas %g x %g: give a width and a height of up to %d whole px", canvas[0], canvas[1], MaxCanvas)
		}
	}
	if !geom.Sane(root[:]...) {
		return fmt.Errorf("the root %v is past %g px", root, float64(model.MaxNumber))
	}
	return nil
}

// Guessed says whether there is no huesos.json yet: the canvas and the root are DefaultMeta's.
func (p *Project) Guessed() bool { return p.seen != nil && p.seen.meta == nil }

// DefaultMeta frames a skeleton without a kit: a canvas around its setup pose with the root at
// the bottom middle. A setup pose too large for any canvas is an error.
func DefaultMeta(sk *model.Skeleton) (*Meta, error) {
	ps := pose.New(sk)
	minX, minY, maxX, maxY, ok := ps.Bounds()
	if !ok {
		minX, minY, maxX, maxY = -100, 0, 100, 200
	}
	for _, w := range ps.World {
		minX, maxX = math.Min(minX, w.TX), math.Max(maxX, w.TX)
		minY, maxY = math.Min(minY, w.TY), math.Max(maxY, w.TY)
	}
	margin := 0.1 * math.Max(maxX-minX, maxY-minY)
	minX, minY, maxX, maxY = minX-margin, minY-margin, maxX+margin, maxY+margin
	m := &Meta{
		Format: 1,
		Canvas: [2]float64{math.Ceil(maxX - minX), math.Ceil(maxY - minY)},
		Root:   [2]float64{math.Round(-minX), math.Round(maxY)},
	}
	if err := m.check(); err != nil {
		return nil, fmt.Errorf("the setup pose is too large: %w", err)
	}
	return m, nil
}

// ImagesDir is the folder images are read from.
func (p *Project) ImagesDir() string {
	im := p.Sk.Images
	if im == "" {
		im = "./images/"
	}
	return filepath.Join(p.Dir, filepath.FromSlash(im))
}

// ImagePath is the file of an image name.
func (p *Project) ImagePath(name string) string {
	return filepath.Join(p.ImagesDir(), filepath.FromSlash(name)+".png")
}

// ImageFile is the file of an image name, as a path from the project folder.
func (p *Project) ImageFile(name string) string {
	r, err := filepath.Rel(p.Dir, p.ImagePath(name))
	if err != nil {
		return p.ImagePath(name)
	}
	return filepath.ToSlash(r)
}

// Texture loads an image (cached).
func (p *Project) Texture(name string) (*raster.Texture, error) {
	if p.cache == nil {
		p.cache = &imageCache{}
	}
	c := p.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.m[name]; ok {
		if t == nil {
			return nil, c.errs[name]
		}
		return t, nil
	}
	if c.m == nil {
		c.m, c.errs = map[string]*raster.Texture{}, map[string]error{}
	}
	img, err := p.Picture(p.ImagePath(name))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = fmt.Errorf("image %q is missing", name)
		} else {
			err = fmt.Errorf("image %q: %w", name, err)
		}
		c.m[name], c.errs[name] = nil, err
		return nil, err
	}
	t := raster.NewTexture(img)
	c.m[name] = t
	return t, nil
}

// Lost is a part picture that cannot be read.
type Lost struct {
	Image, Slot, Attachment string // the first slot and attachment that show it
	Err                     error
}

// LostPictures lists the part pictures that cannot be read, each once, leaving out the slots
// skip names.
func (p *Project) LostPictures(skip ...string) []Lost {
	var out []Lost
	seen := map[string]bool{}
	for _, s := range p.Sk.Slots {
		if slices.Contains(skip, s.Name) {
			continue
		}
		for _, a := range s.Attachments {
			n := a.Image()
			if seen[n] {
				continue
			}
			seen[n] = true
			if _, err := p.Texture(n); err != nil {
				out = append(out, Lost{Image: n, Slot: s.Name, Attachment: a.Name, Err: err})
			}
		}
	}
	return out
}

// Picture reads a picture file of the project: the pending one for that path, or the one a step
// showed, if there is any.
func (p *Project) Picture(path string) (image.Image, error) {
	if img, ok := p.pending[path]; ok {
		return img, nil
	}
	file, err := p.file(path)
	if err != nil {
		return nil, err
	}
	return loadPNG(file, filepath.Base(path))
}

// CheckPicture says what Picture would stumble on, as far as the file's header tells.
func (p *Project) CheckPicture(path string) error {
	if _, ok := p.pending[path]; ok {
		return nil
	}
	file, err := p.file(path)
	if err != nil {
		return err
	}
	f, err := openPNG(file, filepath.Base(path))
	if err != nil {
		return err
	}
	return f.Close()
}

// PictureData reads the bytes of a picture file of the project.
func (p *Project) PictureData(path string) ([]byte, error) {
	file, err := p.file(path)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(file)
}

// file is where the picture of a path is read from.
func (p *Project) file(path string) (string, error) {
	if rel, err := filepath.Rel(p.Dir, path); err == nil {
		if hash, ok := p.shown[filepath.ToSlash(rel)]; ok {
			path = p.blob(hash)
		}
	}
	return Inside(p.Within, path)
}

// SetPending makes the project read pictures that have no files yet, by path: what an edit
// would write. Save writes them.
func (p *Project) SetPending(pictures map[string]image.Image) {
	p.pending = pictures
	p.cache = p.cache.loaded() // what this copy reads is its own
}

// Source is a skeleton JSON file read to make a project from.
type Source struct {
	name    string // of the file
	images  string // the folder its header names
	within  string
	meta    *Meta
	sk      *model.Skeleton
	dropped []string
}

// ReadSource reads a skeleton JSON file. It, the images folder its header names and every
// picture must lie within a folder, wherever links lead ("" for no limit).
func ReadSource(within, file string) (*Source, error) {
	s := &Source{name: filepath.Base(file), within: within}
	path, err := Inside(within, file)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	res, err := spine.Read(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.name, err)
	}
	s.sk, s.dropped = res.Skeleton, res.Dropped
	images := filepath.FromSlash(cmp.Or(s.sk.Images, "./images/"))
	if !filepath.IsAbs(images) {
		images = filepath.Join(filepath.Dir(file), images)
	}
	if s.images, err = Inside(within, images); err != nil {
		return nil, fmt.Errorf("%s: its images folder: %w", s.name, err)
	}
	if s.meta, err = DefaultMeta(s.sk); err != nil {
		return nil, fmt.Errorf("%s: %w", s.name, err)
	}
	s.meta.Dropped = res.Dropped
	return s, nil
}

// Import makes a project in dir from the skeleton file, with the pictures it shows. It returns
// the names of those it has not got, and why when there is a file.
func (s *Source) Import(dir string) (*Project, []string, error) {
	if err := Vacant(dir); err != nil {
		return nil, nil, err
	}
	s.sk.Images = "./images/"
	p := &Project{Dir: dir, Within: s.within, Sk: s.sk, Meta: s.meta, Dropped: s.dropped, cache: &imageCache{}}
	var missing []string
	seen := map[string]bool{}
	for _, slot := range s.sk.Slots {
		for _, a := range slot.Attachments {
			name := a.Image()
			if seen[name] {
				continue
			}
			seen[name] = true
			img, err := p.ReadFile(filepath.Join(s.images, filepath.FromSlash(name)+".png"))
			if errors.Is(err, os.ErrNotExist) {
				missing = append(missing, name)
				continue
			} else if err != nil {
				missing = append(missing, fmt.Sprintf("%s: %v", name, err))
				continue
			}
			if err := p.WriteNew(p.ImagePath(name), img); err != nil {
				return nil, nil, err
			}
		}
	}
	if _, err := p.Save("imported "+s.name, nil); err != nil {
		return nil, nil, err
	}
	return p, missing, nil
}

// loaded copies a cache without the images that failed to load.
func (c *imageCache) loaded() *imageCache {
	out := &imageCache{m: map[string]*raster.Texture{}, errs: map[string]error{}}
	if c == nil {
		return out
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, t := range c.m {
		if t != nil {
			out.m[k] = t
		}
	}
	return out
}

// maxPixels is how large a picture may be: its header can claim anything.
const maxPixels = 64_000_000

// LoadPNG reads an image file.
func LoadPNG(path string) (image.Image, error) { return loadPNG(path, filepath.Base(path)) }

// loadPNG reads an image file, calling it by a name in errors.
func loadPNG(path, name string) (image.Image, error) {
	f, err := openPNG(path, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return img, nil
}

// openPNG opens an image file whose header reads as a picture of a sane size.
func openPNG(path, name string) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	head, _, err := image.DecodeConfig(f)
	switch {
	case err != nil:
		err = fmt.Errorf("%s %w", name, notPNG(f, err))
	case head.Width < 1 || head.Height < 1 || head.Height > maxPixels/head.Width:
		err = fmt.Errorf("%s is %d x %d px: at most %d million px are read", name, head.Width, head.Height, maxPixels/1_000_000)
	default:
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// notPNG says what a file that does not read as a PNG is.
func notPNG(f *os.File, err error) error {
	if st, serr := f.Stat(); serr == nil && st.IsDir() {
		return errors.New("is a folder, not a picture")
	}
	if !errors.Is(err, image.ErrFormat) {
		return fmt.Errorf("does not read as a picture: %w", err)
	}
	head := make([]byte, 12)
	n, _ := f.ReadAt(head, 0)
	head = head[:n]
	for _, k := range []struct {
		name, sign string
		at         int
	}{{"JPEG", "\xff\xd8\xff", 0}, {"GIF", "GIF8", 0}, {"WebP", "WEBP", 8}, {"BMP", "BM", 0}, {"Photoshop", "8BPS", 0},
		{"TIFF", "II*\x00", 0}, {"TIFF", "MM\x00*", 0}, {"AVIF or HEIC", "ftyp", 4}, {"SVG", "<svg", 0}} {
		if len(head) >= k.at && bytes.HasPrefix(head[k.at:], []byte(k.sign)) {
			return fmt.Errorf("is a %s picture: save it as PNG", k.name)
		}
	}
	return errors.New("is not a PNG picture")
}

// SetupBounds is the setup pose's bounding box, for the skeleton header.
func SetupBounds(sk *model.Skeleton) spine.Bounds {
	minX, minY, maxX, maxY, ok := pose.New(sk).Bounds()
	if !ok {
		return spine.Bounds{}
	}
	return spine.Bounds{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
}

// Encode returns the files of the project as written: skeleton.json and huesos.json.
func (p *Project) Encode() (skel, meta []byte, err error) {
	if err := p.Check(); err != nil {
		return nil, nil, err
	}
	skel = spine.Write(p.Sk, SetupBounds(p.Sk))
	m, err := FromGo(p.Meta)
	if err != nil {
		return nil, nil, err
	}
	return skel, jsonx.Marshal(m), nil
}

// FromGo converts a struct to an ordered JSON value through encoding/json.
func FromGo(v any) (any, error) { return jsonx.FromGo(v) }

// Save writes the project, with the pictures that are pending, and records a history step; all
// that or nothing. ops is what changed (stored with the step). When someone else changed the files
// since they were read, nothing is saved.
func (p *Project) Save(label string, ops any) (int, error) {
	b := &batch{within: p.Within, dir: p.Dir}
	defer b.drop()
	for _, path := range SortedKeys(p.pending) {
		var buf bytes.Buffer
		if err := png.Encode(&buf, p.pending[path]); err != nil {
			return 0, err
		}
		if err := b.put(path, buf.Bytes()); err != nil {
			return 0, err
		}
	}
	n, err := p.write(b, label, ops, 0, true)
	if err == nil && len(p.pending) > 0 {
		p.SetPending(nil)
	}
	return n, err
}

// write saves the project along with what b holds already; keep first records the files as found
// when they are not what the newest step holds.
func (p *Project) write(b *batch, label string, ops any, back int, keep bool) (int, error) {
	skel, meta, err := p.Encode()
	if err != nil {
		return 0, err
	}
	now, err := p.onDisk()
	if err != nil {
		return 0, err
	}
	if p.seen != nil && !p.seen.same(now) {
		return 0, fmt.Errorf("the project changed on disk since it was read; nothing was saved, run this again")
	}
	if keep {
		note, err := p.keep(now)
		if err != nil {
			return 0, err
		}
		p.note(note)
	}
	p.sweep()
	if err := b.put(filepath.Join(p.Dir, SkeletonFile), skel); err != nil {
		return 0, err
	}
	if err := b.put(filepath.Join(p.Dir, MetaFile), meta); err != nil {
		return 0, err
	}
	files := &contents{skel, meta}
	n, err := p.record(b, label, ops, back, files)
	if err != nil {
		return 0, err
	}
	if err := b.commit(); err != nil {
		return 0, err
	}
	p.seen = files
	return n, nil
}

// Clone returns a deep copy of the skeleton and meta (through their file forms), sharing the
// image cache.
func (p *Project) Clone() (*Project, error) {
	skel, meta, err := p.Encode()
	if err != nil {
		return nil, err
	}
	q, err := fromBytes(p.Dir, skel, meta)
	if err != nil {
		return nil, err
	}
	if p.cache == nil {
		p.cache = &imageCache{}
	}
	q.cache = p.cache
	q.pending, q.shown = p.pending, p.shown
	q.Within, q.Dropped, q.Notes = p.Within, p.Dropped, p.Notes
	q.seen = p.seen
	return q, nil
}

// RefPath is the file of a reference picture.
func (p *Project) RefPath(r *Ref) string { return filepath.Join(p.Dir, filepath.FromSlash(r.Image)) }

// Drawing is a reference picture ready to draw, cut to the part that has anything on it.
type Drawing struct {
	Box [4]float64 // where that lies, canvas px: left, top, right, bottom

	tex   *raster.Texture
	scale float64
}

// Drawing prepares a reference, given its picture.
func (p *Project) Drawing(r *Ref, img image.Image) (*Drawing, error) {
	b, ink := img.Bounds(), image.Rectangle{}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a > 0 {
				ink = ink.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if ink.Empty() {
		return nil, fmt.Errorf("the reference picture %s is empty", r.Image)
	}
	cut := image.NewNRGBA(image.Rect(0, 0, ink.Dx(), ink.Dy()))
	left := ink.Min.X - b.Min.X
	if r.Flip {
		left = b.Max.X - ink.Max.X
	}
	for y := range ink.Dy() {
		for x := range ink.Dx() {
			from := ink.Min.X + x
			if r.Flip {
				from = ink.Max.X - 1 - x
			}
			cut.Set(x, y, img.At(from, ink.Min.Y+y))
		}
	}
	d := &Drawing{tex: raster.NewTexture(cut), scale: r.Scale}
	if d.scale <= 0 {
		d.scale = 1
	}
	x, y := r.Offset[0]+d.scale*float64(left), r.Offset[1]+d.scale*float64(ink.Min.Y-b.Min.Y)
	d.Box = [4]float64{x, y, x + d.scale*float64(ink.Dx()), y + d.scale*float64(ink.Dy())}
	return d, nil
}

// Draw draws a reference where it lies on the canvas, seen through a view of the skeleton.
func (d *Drawing) Draw(c *raster.Canvas, p *Project, v raster.View, alpha float64) {
	at := v.Px(p.ToWorld([2]float64{d.Box[0], d.Box[1]}))
	c.Blit(d.tex, at.X, at.Y, d.scale*v.S, alpha)
}

// Create makes a project in dir: a skeleton with only a root bone, on a canvas of the given
// size with the root at the given canvas point.
func Create(dir string, canvas, root [2]float64) (*Project, error) {
	if err := CheckCanvas(canvas, root); err != nil {
		return nil, err
	}
	if err := Vacant(dir); err != nil {
		return nil, err
	}
	p := &Project{Dir: dir, Sk: model.New(), Meta: &Meta{Format: format, Canvas: canvas, Root: root}}
	if _, err := p.Save("new project", nil); err != nil {
		return nil, err
	}
	return p, nil
}

// SortedKeys returns map keys in order.
func SortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
