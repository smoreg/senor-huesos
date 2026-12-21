// SPDX-License-Identifier: MIT OR Apache-2.0

package export

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestVideo(t *testing.T) {
	p := figure(t, `,
		{"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 3, "durations": [0.1, 0.004, 0.05]},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"upper_arm": {"rotate": 0}}},
		{"op": "pose", "anim": "a", "frame": 2, "bones": {"upper_arm": {"rotate": 60}}}`)
	for _, bad := range []struct {
		f    Film
		want string
	}{
		{Film{Anim: "b"}, "no animation"}, {Film{Anim: "a", Back: "red"}, "RRGGBB"}, {Film{Anim: "a", FPS: 999}, "fps 999"},
		{Film{Anim: "a", Hidden: []string{"x"}}, "no slot"}, {Film{Anim: "a", Scale: 99}, "at most"},
	} {
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			bad.want = "needs ffmpeg"
		}
		if _, err := Video(p, bad.f, t.TempDir()); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Fatalf("%+v: error %v, want %q", bad.f, err, bad.want)
		}
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := filepath.Join(p.Dir, "out", "video")
	res, err := Video(p, Film{Anim: "a", FPS: 20, Loops: 2}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(res.Notes, " "), "frames 1 last less than a frame") {
		t.Fatalf("notes %q", res.Notes)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.json"))
	var m FilmMeta
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.Frames, []int{0, 0, 2, 0, 0, 2}) {
		t.Fatalf("frames %v", m.Frames)
	}
	// Cropped: the body is 160 .. 379 px wide and reaches from 280 up to the raised hand.
	if w, h := m.Size[0], m.Size[1]; w < 219+48 || w > 219+56 || h < 180 || h > 400 || w%2+h%2 != 0 {
		t.Fatalf("size %v", m.Size)
	}
	out, err := exec.Command("ffmpeg", "-i", filepath.Join(dir, "a.mp4"), "-f", "null", "-").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "frame=    6") {
		t.Fatalf("%v: %s", err, out)
	}
	if !strings.Contains(string(out), "yuv420p(tv, bt709/bt709/iec61966-2-1") { // else a player guesses how to show the colours
		t.Fatalf("the video does not say what its colours are: %s", out)
	}
	// Each frame of the video shows the clip's frame that the JSON names: 2 has the arm raised.
	film, err := exec.Command("ffmpeg", "-loglevel", "error", "-i", filepath.Join(dir, "a.mp4"), "-f", "rawvideo", "-pix_fmt", "rgb24", "-").Output()
	if n := 3 * m.Size[0] * m.Size[1]; err != nil || len(film) != 6*n {
		t.Fatalf("%v: %d bytes of film, want 6 frames of %d", err, len(film), n)
	} else {
		for i, f := range m.Frames {
			off := 0.0 // mean difference from the first frame, levels
			for k := range n {
				off += math.Abs(float64(film[i*n+k])-float64(film[k])) / float64(n)
			}
			if (f == 0) != (off < 1) {
				t.Fatalf("frame %d of the video shows frame %d of the clip and is %.2f levels off the first", i, f, off)
			}
		}
	}
	// Frames that are drawn again for the next loop make the same video.
	defer func(n int) { filmKept = n }(filmKept)
	filmKept = 0
	again := filepath.Join(p.Dir, "out", "again")
	if _, err := Video(p, Film{Anim: "a", FPS: 20, Loops: 2}, again); err != nil {
		t.Fatal(err)
	}
	pictures := func(dir string) string {
		out, err := exec.Command("ffmpeg", "-loglevel", "error", "-i", filepath.Join(dir, "a.mp4"), "-f", "framemd5", "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if a, b := pictures(dir), pictures(again); a != b {
		t.Fatalf("drawn again, the video differs:\n%s\n%s", a, b)
	}
}

// Whatever becomes of ffmpeg, the export says it, and what was there stays.
func TestVideoWithoutItsEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-ins for ffmpeg are shell scripts")
	}
	p := figure(t, `, {"op": "anim", "name": "a"}, {"op": "clip", "anim": "a", "frames": 3, "fps": 10},
		{"op": "pose", "anim": "a", "frame": 0, "bones": {"torso": {"rotate": 0}}}`)
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for script, want := range map[string]string{
		"echo no space left >&2; exit 1": "ffmpeg: exit status 1: no space left",
		"kill -9 $$":                     "ffmpeg: signal: killed",
		`for f in "$@"; do :; done; echo half a video > "$f"`: "ffmpeg: it ended before it had all the frames",
		"cat > /dev/null": "ffmpeg ended well but wrote no whole video",
		`cat > /dev/null; for f in "$@"; do :; done; : > "$f"`:                                                                         "ffmpeg ended well but wrote no whole video",
		`cat > /dev/null; for f in "$@"; do :; done; echo a story, not a moov-ie > "$f"`:                                               "ffmpeg ended well but wrote no whole video",
		`cat > /dev/null; for f in "$@"; do :; done; printf 'size%s' ftypisom____mdat > "$f"`:                                          "ffmpeg ended well but wrote no whole video",
		`cat > /dev/null; for f in "$@"; do :; done; printf '\000\000\000\014ftypisom\000\000\000\010moov\000\000\001\000mdat' > "$f"`: "ffmpeg ended well but wrote no whole video",
		"cat > /dev/null; echo >&2; exit 3":                                                                                            "ffmpeg: exit status 3",
	} {
		if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		for name, text := range map[string]string{"a.mp4": "an earlier one", "a.json": `{"video": "a.mp4"}`} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Video(p, Film{Anim: "a", SS: 1}, dir); err == nil || err.Error() != want {
			t.Errorf("%s: error %q, want %q", script, err, want)
		}
		if data, _ := os.ReadFile(filepath.Join(dir, "a.mp4")); string(data) != "an earlier one" {
			t.Errorf("%s: the earlier video is gone", script)
		}
	}
}

// The index may come first, so a film cut short has one too: only the lengths tell.
func TestIsMP4(t *testing.T) {
	box := func(name string, n int) string {
		return string(binary.BigEndian.AppendUint32(nil, uint32(8+n))) + name + strings.Repeat("x", n)
	}
	long := func(name string, size uint64, n int) string {
		return "\x00\x00\x00\x01" + name + string(binary.BigEndian.AppendUint64(nil, size)) + strings.Repeat("x", n)
	}
	ftyp, moov, mdat := box("ftyp", 24), box("moov", 60), box("mdat", 100)
	fast := ftyp + moov + mdat
	for name, c := range map[string]struct {
		data string
		want bool
	}{
		"index last":         {ftyp + box("free", 0) + mdat + moov, true},
		"index first":        {fast, true},
		"long frames":        {ftyp + long("mdat", 116, 100) + moov, true},
		"nothing":            {"", false},
		"cut by a byte":      {fast[:len(fast)-1], false},
		"cut in half":        {fast[:len(fast)/2], false},
		"cut after a box":    {ftyp + moov, false},
		"cut before the end": {ftyp + mdat, false},
		"cut in a length":    {fast + "\x00\x00\x00", false},
		"cut in a long one":  {ftyp + moov + mdat + long("mdat", 116, 0)[:12], false},
		"too long by far":    {ftyp + moov + long("mdat", 1<<63, 100), false},
		"no length":          {ftyp + moov + mdat + "\x00\x00\x00\x00free", false},
		"another first":      {moov + ftyp + mdat, false},
		"a story":            {"a story with a moov and an mdat in it, and even an ftyp", false},
	} {
		if got := isMP4([]byte(c.data)); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
