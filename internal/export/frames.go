// SPDX-License-Identifier: MIT OR Apache-2.0

// Package export writes what a game takes from a project: a strip of frames by the game's clip
// contract, single frames, a Godot 4 scene and the skeleton JSON with its images.
package export

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// Cells says how frames are drawn for a game: square cells with the skeleton's origin (the
// root) at the middle of the cell's width, Feet px from its top.
type Cells struct {
	Anim   string
	Cell   int      // cell size, px; default: the clip contract's, else fitted to the frames
	Feet   int      // y of the root in a cell, px; default: the contract's, else fitted
	Scale  float64  // cell px per canvas px; default: the contract's, else 1
	Hidden []string // slots not drawn
	SS     int      // supersampling; default 2
}

// Meta is the JSON written beside the frames, as the game's strip tools read it.
type Meta struct {
	Image      string            `json:"image,omitempty"`  // the strip
	Images     []string          `json:"images,omitempty"` // or a picture a frame
	Cell       int               `json:"cell"`
	Cols       int               `json:"cols,omitempty"`
	Frames     int               `json:"frames"`
	Root       [2]float64        `json:"root"` // the root in a cell, px
	Loop       bool              `json:"loop"`
	Events     map[string]string `json:"events"`    // frame -> event name
	Durations  []float64         `json:"durations"` // seconds a frame
	DurationMS []int             `json:"duration_ms_proposed"`
}

// Result is what an export wrote, and what the reader should know about it.
type Result struct {
	Files []string  `json:"files"`
	Times []float64 `json:"times,omitempty"` // the frames' times
	Notes []string  `json:"notes,omitempty"`
	Baked []string  `json:"baked,omitempty"` // turned into keys at a fixed rate
	Lost  []string  `json:"lost,omitempty"`  // not carried over
}

// margin is the transparent border a fitted cell keeps around the figure, px.
const margin = 2

// claim refuses to write the JSON of a strip ("image" in it), of frames ("images") or of a video
// ("video") over anything but an earlier one of that kind: they all go by the animation's name.
func claim(p *project.Project, path, key string) error {
	data, err := p.ReadFile(path)
	if err != nil {
		return nil // there is none, or writing it will tell
	}
	var there map[string]any
	_ = json.Unmarshal(data, &there)
	if there[key] != nil {
		return nil
	}
	of := "something else"
	for _, kind := range [][2]string{{"image", "a strip"}, {"images", "single frames"}, {"video", "a video"}} {
		if there[kind[0]] != nil {
			of = kind[1]
			break
		}
	}
	return fmt.Errorf("%s is there already and belongs to %s: give another out", path, of)
}

// Strip draws an animation's frames into one row of cells and writes <anim>.png and <anim>.json
// into dir.
func Strip(p *project.Project, o Cells, dir string) (*Result, error) {
	if err := claim(p, filepath.Join(dir, fileName(o.Anim)+".json"), "image"); err != nil {
		return nil, err
	}
	cells, meta, res, err := drawCells(p, o)
	if err != nil {
		return nil, err
	}
	n := len(cells)
	strip := image.NewNRGBA(image.Rect(0, 0, meta.Cell*n, meta.Cell))
	for i, c := range cells {
		draw.Draw(strip, image.Rect(i*meta.Cell, 0, (i+1)*meta.Cell, meta.Cell), c, image.Point{}, draw.Src)
	}
	base := fileName(o.Anim)
	meta.Image, meta.Cols = base+".png", n
	if err := writePNG(p, filepath.Join(dir, meta.Image), strip); err != nil {
		return nil, err
	}
	if err := writeJSON(p, filepath.Join(dir, base+".json"), meta); err != nil {
		return nil, err
	}
	res.Files = []string{filepath.Join(dir, meta.Image), filepath.Join(dir, base+".json")}
	return res, nil
}

// Frames draws an animation's frames into one picture each, <anim>_<frame>.png, with
// <anim>.json beside them. Frames of its earlier export there that this one has no more are
// removed: who takes the pictures by their names would take them too.
func Frames(p *project.Project, o Cells, dir string) (*Result, error) {
	if err := claim(p, filepath.Join(dir, fileName(o.Anim)+".json"), "images"); err != nil {
		return nil, err
	}
	cells, meta, res, err := drawCells(p, o)
	if err != nil {
		return nil, err
	}
	base := fileName(o.Anim)
	var was Meta // the earlier export's, if there was one
	if data, err := p.ReadFile(filepath.Join(dir, base+".json")); err == nil {
		_ = json.Unmarshal(data, &was)
	}
	digits := len(strconv.Itoa(len(cells) - 1))
	for i, c := range cells {
		name := fmt.Sprintf("%s_%0*d.png", base, digits, i)
		if err := writePNG(p, filepath.Join(dir, name), c); err != nil {
			return nil, err
		}
		meta.Images = append(meta.Images, name)
		res.Files = append(res.Files, filepath.Join(dir, name))
	}
	if err := writeJSON(p, filepath.Join(dir, base+".json"), meta); err != nil {
		return nil, err
	}
	res.Files = append(res.Files, filepath.Join(dir, base+".json"))
	notes, err := clearFrames(p, dir, base, was.Images, meta.Images)
	res.Notes = append(res.Notes, notes...)
	return res, err
}

// clearFrames removes the frames of an animation that its earlier export listed and this one does
// not, and tells of other pictures there with such names.
func clearFrames(p *project.Project, dir, base string, was, now []string) ([]string, error) {
	dir, err := project.Inside(p.Within, dir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	frame := regexp.MustCompile(`^` + regexp.QuoteMeta(base) + `_[0-9]+\.png$`)
	var gone, other []string
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !frame.MatchString(name) || slices.Contains(now, name) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, strings.TrimSuffix(name, ".png")+".json")); err == nil { // the strip of an animation of that name
			continue
		}
		if !slices.Contains(was, name) {
			other = append(other, name)
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return nil, err
		}
		gone = append(gone, name)
	}
	var notes []string
	if len(gone) > 0 {
		notes = append(notes, "removed, as this export has other frames than the one before: "+span(gone))
	}
	if len(other) > 0 {
		notes = append(notes, "also there, though not of this export: "+span(other)+"; who takes the frames by their names takes them along")
	}
	return notes, nil
}

// span names the first and the last of some files, and says how many there are.
func span(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	return fmt.Sprintf("%s to %s (%d pictures)", names[0], names[len(names)-1], len(names))
}

// maxStrip is how many pixels the frames of one export may have together.
const maxStrip = 256_000_000

// drawCells renders the frames of an animation into cells.
func drawCells(p *project.Project, o Cells) ([]*image.NRGBA, *Meta, *Result, error) {
	sk := p.Sk
	a := sk.Anim(o.Anim)
	if a == nil {
		var names []string
		for _, x := range sk.Anims {
			names = append(names, x.Name)
		}
		return nil, nil, nil, fmt.Errorf("no animation %q (there are: %s)", o.Anim, strings.Join(names, ", "))
	}
	hidden := map[int]bool{}
	for _, n := range o.Hidden {
		s := sk.SlotIndex(n)
		if s < 0 {
			return nil, nil, nil, fmt.Errorf("no slot %q to hide", n)
		}
		hidden[s] = true
	}
	cl := p.Meta.Clips[a.Name]
	if cl != nil && cl.Check() != nil {
		cl = nil
	}
	times, loop := p.FrameTimes(a)
	res := &Result{Times: times}
	if cl == nil {
		res.Notes = append(res.Notes, fmt.Sprintf("%s has no clip contract: %d frames at %g fps up to its last key", a.Name, len(times), p.FPS()))
	}
	scale, cell, feet := o.Scale, o.Cell, o.Feet
	if cl != nil {
		if scale <= 0 {
			scale = cl.Scale
		}
		if cell <= 0 {
			cell = cl.Cell
		}
		if feet <= 0 {
			feet = cl.FeetY
		}
	}
	if scale <= 0 {
		scale = 1
	}
	if cell < 0 || feet < 0 || (cell > 0 && feet > cell) {
		return nil, nil, nil, fmt.Errorf("cell %d with feet %d: feet must lie within the cell", cell, feet)
	}
	if !(scale <= project.MaxScale) {
		return nil, nil, nil, fmt.Errorf("scale %g: at most %d", scale, project.MaxScale)
	}
	ss := o.SS
	if ss <= 0 {
		ss = 2
	}
	if ss > 4 {
		return nil, nil, nil, fmt.Errorf("supersample %d: at most 4 samples a side", ss)
	}
	poses := make([]*pose.Pose, len(times))
	for i, t := range times {
		ps := pose.At(sk, a, t)
		for s := range hidden {
			ps.Attachment[s] = ""
		}
		poses[i] = ps
	}
	if cell == 0 || feet == 0 {
		var err error
		if cell, feet, err = fit(p, poses, scale, cell, feet); err != nil {
			return nil, nil, nil, err
		}
	}
	if cell > project.MaxCell {
		return nil, nil, nil, fmt.Errorf("a cell of %d px at scale %g: at most %d; give a smaller scale or a cell", cell, scale, project.MaxCell)
	}
	if n := cell * cell * len(poses); n > maxStrip {
		return nil, nil, nil, fmt.Errorf("%d frames of %d x %d px are %d million px: at most %d; give a smaller cell and scale, or a shorter clip", len(poses), cell, cell, n/1_000_000, maxStrip/1_000_000)
	}
	root := [2]float64{float64(cell) / 2, float64(feet)}
	cells := make([]*image.NRGBA, len(poses))
	var over [4]float64 // px past the left, top, right and bottom edges
	var overFrames []int
	view := raster.View{S: scale, OX: root[0], OY: root[1]}
	for i, ps := range poses {
		c, _ := raster.Render(ps, p, view, cell, cell, ss, nil)
		cells[i] = c.Image()
		if out := raster.Overflow(ps, p, view, cell, cell); out != [4]float64{} {
			overFrames = append(overFrames, i)
			for k := range over {
				over[k] = math.Max(over[k], out[k])
			}
		}
	}
	if len(overFrames) > 0 {
		var sides []string
		for k, side := range []string{"left", "top", "right", "bottom"} {
			if over[k] > 0 {
				sides = append(sides, fmt.Sprintf("%.0f px at the %s", over[k], side))
			}
		}
		res.Notes = append(res.Notes, fmt.Sprintf("frames %s: the figure runs out of the %d px cell by %s; give a bigger cell, other feet or a smaller scale", ranges(overFrames), cell, strings.Join(sides, ", ")))
	}
	meta := &Meta{Cell: cell, Frames: len(cells), Root: root, Loop: loop, Events: map[string]string{}}
	for i := range times {
		d := 1 / p.FPS()
		if cl != nil {
			d = cl.FrameDuration(i)
		}
		meta.Durations = append(meta.Durations, project.RoundTime(d))
		meta.DurationMS = append(meta.DurationMS, int(math.Round(d*1000)))
	}
	res.Notes = append(res.Notes, events(p, a, cl, times, meta)...)
	return cells, meta, res, nil
}

// fit chooses the cell and feet the frames need: the root at the middle of the width, the
// figure at the bottom of the cell, a margin around it. A cell or feet already given is kept.
func fit(p *project.Project, poses []*pose.Pose, scale float64, cell, feet int) (int, int, error) {
	// The visible pixels' extent around the root, px: left, up, right, down.
	var ext [4]float64
	for _, ps := range poses {
		minX, minY, maxX, maxY, ok := ps.Bounds()
		if !ok {
			continue
		}
		// Draw the frame where its vertices lie, then measure what shows.
		pad := 2.0
		x0, y0 := math.Floor(minX*scale-pad), math.Floor(-maxY*scale-pad)
		fw, fh := math.Ceil(maxX*scale+pad)-x0, math.Ceil(-minY*scale+pad)-y0
		if !(fw*fh <= 16e6) {
			return 0, 0, fmt.Errorf("the figure spans %.4g x %.4g px at scale %g: give a smaller scale, or a cell", fw, fh, scale)
		}
		w, h := int(fw), int(fh)
		c, _ := raster.Render(ps, p, raster.View{S: scale, OX: -x0, OY: -y0}, w, h, 1, nil)
		for y := range h {
			for x := range w {
				if c.Alpha(x, y) < raster.Visible {
					continue
				}
				px, py := x0+float64(x), y0+float64(y) // the pixel's top-left, root at 0, 0
				ext[0] = math.Max(ext[0], -px)
				ext[1] = math.Max(ext[1], -py)
				ext[2] = math.Max(ext[2], px+1)
				ext[3] = math.Max(ext[3], py+1)
			}
		}
	}
	half := int(math.Ceil(math.Max(ext[0], ext[2]))) + margin
	up, down := int(math.Ceil(ext[1])), int(math.Ceil(ext[3]))
	switch {
	case cell == 0 && feet == 0:
		cell = max(2*half, up+down+2*margin)
		cell += cell % 2
		feet = cell - down - margin
	case cell == 0:
		cell = max(2*half, feet+down+margin)
		cell += cell % 2
	default:
		feet = min(max(cell-down-margin, 0), cell)
	}
	return cell, feet, nil
}

// events maps the animation's event keys to frames: one name a frame, as the strip JSON holds.
func events(p *project.Project, a *model.Animation, cl *project.Clip, times []float64, meta *Meta) []string {
	var notes []string
	for _, e := range a.Events {
		f := 0
		if cl != nil {
			f = cl.FrameAt(e.Time)
		} else {
			f = int(math.Round(e.Time * p.FPS()))
		}
		switch {
		case f >= len(times):
			notes = append(notes, fmt.Sprintf("event %s at %.4g s is past the last frame: left out", e.Name, e.Time))
			continue
		case math.Abs(times[f]-e.Time) > 5e-4:
			notes = append(notes, fmt.Sprintf("event %s at %.4g s falls between frames: put on frame %d", e.Name, e.Time, f))
		}
		k := strconv.Itoa(f)
		if had, ok := meta.Events[k]; ok && had != e.Name {
			notes = append(notes, fmt.Sprintf("frame %d has events %s and %s; the strip holds one a frame and keeps %s", f, had, e.Name, had))
			continue
		}
		meta.Events[k] = e.Name
	}
	return notes
}

// ranges writes frame numbers as "0-3,7".
func ranges(fr []int) string {
	sort.Ints(fr)
	var parts []string
	for i := 0; i < len(fr); {
		j := i
		for j+1 < len(fr) && fr[j+1] == fr[j]+1 {
			j++
		}
		if j > i {
			parts = append(parts, fmt.Sprintf("%d-%d", fr[i], fr[j]))
		} else {
			parts = append(parts, strconv.Itoa(fr[i]))
		}
		i = j + 1
	}
	return strings.Join(parts, ",")
}

// fileName makes a name safe for a file.
func fileName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < ' ' {
			return '_'
		}
		return r
	}, s)
	if s == "" || s == "." || s == ".." {
		s = "_" + s
	}
	return s
}

func writePNG(p *project.Project, path string, img image.Image) error {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return err
	}
	return p.WriteFile(path, b.Bytes())
}

func writeJSON(p *project.Project, path string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return p.WriteFile(path, append(b, '\n'))
}

// copyPicture writes a part picture as it is to the images folder of an export.
func copyPicture(p *project.Project, name, dir string) (string, error) {
	data, err := p.PictureData(p.ImagePath(name))
	if err != nil {
		return "", err
	}
	to := filepath.Join(dir, "images", filepath.FromSlash(name)+".png")
	return to, p.WriteFile(to, data)
}
