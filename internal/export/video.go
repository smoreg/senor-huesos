// SPDX-License-Identifier: MIT OR Apache-2.0

package export

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// Film says how a clip is drawn for someone to watch.
type Film struct {
	Anim   string
	Scale  float64  // px per canvas px; default: as large as filmSide holds, at most 1
	Hidden []string // slots not drawn
	SS     int      // supersampling; default 2
	FPS    float64  // default 60
	Loops  int      // default 1
	Back   string   // RRGGBB; default 6e6e6e
}

const (
	filmSide   = 1080 // longest side of a video whose scale was not given, px
	filmMargin = 24   // border around the figure, px
	maxFilm    = 20000
)

// filmKept is how many bytes of drawn frames are kept for the next loop: a longer clip is drawn again.
var filmKept = 1 << 29

// FilmMeta is the JSON written beside a video: which frame of the clip each of its frames shows.
type FilmMeta struct {
	Video  string  `json:"video"`
	FPS    float64 `json:"fps"`
	Size   [2]int  `json:"size"`
	Scale  float64 `json:"scale"`
	Frames []int   `json:"frames"` // the clip's frame, a video frame
}

// Video draws a clip into <anim>.mp4, cropped to what its frames show, each for as long as it
// lasts in the game, and writes <anim>.json beside it. It needs ffmpeg.
func Video(p *project.Project, o Film, dir string) (*Result, error) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, errors.New("a video needs ffmpeg in PATH; target frames writes pictures without it")
	}
	a := p.Sk.Anim(o.Anim)
	if a == nil {
		return nil, fmt.Errorf("no animation %q", o.Anim)
	}
	if err := claim(p, filepath.Join(dir, fileName(o.Anim)+".json"), "video"); err != nil {
		return nil, err
	}
	if o.FPS == 0 {
		o.FPS = 60
	}
	if !(o.FPS >= 1 && o.FPS <= 240) {
		return nil, fmt.Errorf("fps %g: 1 to 240", o.FPS)
	}
	if o.Loops == 0 {
		o.Loops = 1
	}
	if o.Loops < 0 || o.Loops > 100 {
		return nil, fmt.Errorf("loops %d: 1 to 100", o.Loops)
	}
	back, err := backColour(o.Back)
	if err != nil {
		return nil, err
	}
	if o.SS <= 0 {
		o.SS = 2
	}
	if o.SS > 4 {
		return nil, fmt.Errorf("supersample %d: at most 4 samples a side", o.SS)
	}
	times, _ := p.FrameTimes(a)
	length := func(i int) float64 { return 1 / p.FPS() }
	if cl := p.Meta.Clips[a.Name]; cl != nil && cl.Check() == nil {
		length = cl.FrameDuration
	}
	poses := make([]*pose.Pose, len(times))
	for i, t := range times {
		poses[i] = pose.At(p.Sk, a, t)
		for _, n := range o.Hidden {
			s := p.Sk.SlotIndex(n)
			if s < 0 {
				return nil, fmt.Errorf("no slot %q to hide", n)
			}
			poses[i].Attachment[s] = ""
		}
	}
	box, ok := filmBox(p, poses)
	if !ok {
		return nil, errors.New("nothing shows in its frames")
	}
	bw, bh := box[2]-box[0], box[3]-box[1]
	if o.Scale <= 0 {
		o.Scale = min(1, (filmSide-2*filmMargin)/math.Max(bw, bh))
	}
	side := func(v float64) int { n := geom.Ceil(v*o.Scale) + 2*filmMargin; return n + n%2 } // yuv420p halves them
	w, h := side(bw), side(bh)
	if w > project.MaxCell || h > project.MaxCell {
		return nil, fmt.Errorf("a video of %d x %d px at scale %g: at most %d a side", w, h, o.Scale, project.MaxCell)
	}
	view := raster.View{S: o.Scale, OX: filmMargin - box[0]*o.Scale, OY: filmMargin + box[3]*o.Scale}

	// The frame the game would show at each moment of the video.
	meta := &FilmMeta{FPS: o.FPS, Size: [2]int{w, h}, Scale: geom.Round(o.Scale, 4)}
	var ends []float64
	total := 0.0
	for i := range times {
		total += length(i)
		ends = append(ends, total)
	}
	if total*o.FPS*float64(o.Loops) > maxFilm {
		return nil, fmt.Errorf("%.4g s at %g fps is %.0f frames: at most %d", total*float64(o.Loops), o.FPS, total*o.FPS*float64(o.Loops), maxFilm)
	}
	seen := make([]bool, len(times))
	for range o.Loops {
		for n := range max(1, int(math.Round(total*o.FPS))) {
			at, f := (float64(n)+0.5)/o.FPS, 0
			for f < len(ends)-1 && ends[f] <= at {
				f++
			}
			seen[f] = true
			meta.Frames = append(meta.Frames, f)
		}
	}
	pics, keep := make([][]byte, len(poses)), o.Loops > 1 && len(poses)*3*w*h <= filmKept
	draw := func(f int) []byte {
		if pics[f] != nil {
			return pics[f]
		}
		c, _ := raster.Render(poses[f], p, view, w, h, o.SS, &back)
		pic := rgb(c.Image())
		if keep {
			pics[f] = pic
		}
		return pic
	}

	tmp, err := os.MkdirTemp("", "huesos-video-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "v.mp4")
	cmd := exec.Command(ffmpeg, "-y", "-loglevel", "error", "-f", "rawvideo", "-pix_fmt", "rgb24", "-s", fmt.Sprintf("%dx%d", w, h),
		"-r", strconv.FormatFloat(o.FPS, 'f', -1, 64), "-i", "-",
		// Left unsaid, each player guesses what the colours are.
		"-vf", "scale=out_color_matrix=bt709:out_range=tv,setparams=range=tv:colorspace=bt709:color_primaries=bt709:color_trc=iec61966-2-1",
		"-c:v", "libx264", "-crf", "14", "-pix_fmt", "yuv420p", "-movflags", "+faststart", file)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	var said bytes.Buffer
	cmd.Stderr = &said
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	var pic []byte
	var cut error
	for i, f := range meta.Frames {
		if i == 0 || f != meta.Frames[i-1] {
			pic = draw(f)
		}
		if _, cut = in.Write(pic); cut != nil {
			break // it went away: Wait may tell why
		}
	}
	_ = in.Close()
	if err = cmd.Wait(); err == nil && cut != nil {
		err = errors.New("it ended before it had all the frames")
	}
	if why := strings.TrimSpace(said.String()); err != nil && why != "" {
		err = fmt.Errorf("%w: %s", err, why)
	}
	if err != nil {
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) || err == nil && !isMP4(data) {
		err = errors.New("ffmpeg ended well but wrote no whole video")
	}
	if err != nil {
		return nil, err
	}
	base := fileName(a.Name)
	meta.Video = base + ".mp4"
	if err := p.WriteFile(filepath.Join(dir, meta.Video), data); err != nil {
		return nil, err
	}
	if err := writeJSON(p, filepath.Join(dir, base+".json"), meta); err != nil {
		return nil, err
	}
	res := &Result{Files: []string{filepath.Join(dir, meta.Video), filepath.Join(dir, base+".json")},
		Notes: []string{fmt.Sprintf("%d x %d px, %d frames, %.4g s", w, h, len(meta.Frames), float64(len(meta.Frames))/o.FPS)}}
	var missed []int
	for i, s := range seen {
		if !s {
			missed = append(missed, i)
		}
	}
	if len(missed) > 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("frames %s last less than a frame of the video and are not in it, as on a screen of %g Hz", ranges(missed), o.FPS))
	}
	return res, nil
}

// isMP4 says whether data is an MP4 to its very end: it is made of boxes, each with its length
// before its name, the index and the frames among them. A file that was cut breaks off in one.
func isMP4(data []byte) bool {
	boxes := map[string]bool{}
	for rest := data; len(rest) > 0; {
		if len(rest) < 8 {
			return false
		}
		size, name := uint64(binary.BigEndian.Uint32(rest)), string(rest[4:8])
		if size == 1 && len(rest) >= 16 { // too long for four bytes
			size = binary.BigEndian.Uint64(rest[8:])
		}
		if size < 8 || size > uint64(len(rest)) || len(boxes) == 0 && name != "ftyp" {
			return false
		}
		boxes[name] = true
		rest = rest[size:]
	}
	return boxes["moov"] && boxes["mdat"]
}

// filmBox is the region the visible pixels of all the frames cover, as raster.Box gives it.
func filmBox(p *project.Project, poses []*pose.Pose) ([4]float64, bool) {
	out := [4]float64{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	for _, ps := range poses {
		if b, ok := raster.Box(ps, p); ok {
			out = [4]float64{math.Min(out[0], b[0]), math.Min(out[1], b[1]), math.Max(out[2], b[2]), math.Max(out[3], b[3])}
		}
	}
	return out, out[0] <= out[2]
}

// rgb packs an opaque picture as rows of three bytes a pixel.
func rgb(img *image.NRGBA) []byte {
	b := img.Bounds()
	out := make([]byte, 0, 3*b.Dx()*b.Dy())
	for y := range b.Dy() {
		row := img.Pix[y*img.Stride : y*img.Stride+4*b.Dx()]
		for x := 0; x < len(row); x += 4 {
			out = append(out, row[x], row[x+1], row[x+2])
		}
	}
	return out
}

// backColour reads RRGGBB.
func backColour(s string) ([4]float64, error) {
	if s == "" {
		s = "6e6e6e"
	}
	n, err := strconv.ParseUint(s, 16, 32)
	if err != nil || len(s) != 6 {
		return [4]float64{}, fmt.Errorf("back %q: give RRGGBB", s)
	}
	return [4]float64{float64(n>>16) / 255, float64(n>>8&255) / 255, float64(n&255) / 255, 1}, nil
}
