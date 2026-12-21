// SPDX-License-Identifier: MIT OR Apache-2.0

package tools

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/smoreg/senor-huesos/internal/check"
	"github.com/smoreg/senor-huesos/internal/export"
	"github.com/smoreg/senor-huesos/internal/project"
)

func init() {
	register(&Tool{
		Name: "export",
		Description: "Write what a game takes into a folder. strip: one row of cells at the clip contract's frame times, cell, feet and scale, with the strip JSON; " +
			"frames: a PNG a frame with the same JSON; video: an mp4 to look at, cropped to the figure, at the clip's frame times (needs ffmpeg); godot_scene: Skeleton2D, weighted Polygon2D, AnimationPlayer (what is baked is listed); " +
			"spine: skeleton JSON 4.2 with its images. The animations are checked first; errors stop the export unless force is set.",
		Schema: schema(
			"project!: string: project folder",
			"target!: string: strip | frames | video | godot_scene | spine",
			"out: string: output folder (default out/<target> in the project)",
			"anim: string: animation (strip, frames, video; default every animation with a clip contract)",
			"cell: integer: cell size, px (default the contract's, else fitted)",
			"feet: integer: y of the ground line in a cell, px (default the contract's, else fitted)",
			"scale: number: strip px per canvas px (default the contract's, else 1); for a video px per canvas px (default: as large as 1080 px hold, at most 1); for godot_scene the root's scale",
			"hidden: array:string: slots not drawn",
			"supersample: integer: antialiasing samples a side (default 2)",
			"name: string: scene or file name (default the project folder's)",
			"res: string: res:// path of the output folder in the Godot project",
			"bake_fps: number: keys a second for baked motion in a Godot scene (default 60)",
			"fps: number: frames a second of a video (default 60)",
			"loops: integer: how many times a video plays the clip (default 1)",
			"back: string: RRGGBB behind the figure in a video (default 6e6e6e)",
			"force: boolean: export in spite of errors",
		),
		run: exportTool,
	})
}

type exportArgs struct {
	Project     string   `json:"project"`
	Target      string   `json:"target"`
	Out         string   `json:"out"`
	Anim        string   `json:"anim"`
	Cell        int      `json:"cell"`
	Feet        int      `json:"feet"`
	Scale       float64  `json:"scale"`
	Hidden      []string `json:"hidden"`
	Supersample int      `json:"supersample"`
	Name        string   `json:"name"`
	Res         string   `json:"res"`
	BakeFPS     float64  `json:"bake_fps"`
	FPS         float64  `json:"fps"`
	Loops       int      `json:"loops"`
	Back        string   `json:"back"`
	Force       bool     `json:"force"`
}

// misfit refuses arguments of other targets.
func (a *exportArgs) misfit() error {
	cells := map[string]bool{"anim": a.Anim != "", "cell": a.Cell != 0, "feet": a.Feet != 0, "hidden": a.Hidden != nil, "supersample": a.Supersample != 0}
	scene := map[string]bool{"res": a.Res != "", "bake_fps": a.BakeFPS != 0}
	if a.Target == "video" {
		scene["name"], scene["cell"], scene["feet"] = a.Name != "", a.Cell != 0, a.Feet != 0
		return unused("target video", scene)
	}
	scene["fps"], scene["loops"], scene["back"] = a.FPS != 0, a.Loops != 0, a.Back != ""
	switch a.Target {
	case "strip", "frames":
		scene["name"] = a.Name != ""
		return unused("target "+a.Target, scene)
	case "godot_scene":
		cells["fps"], cells["loops"], cells["back"] = scene["fps"], scene["loops"], scene["back"]
		return unused("target "+a.Target, cells)
	case "spine":
		for k, v := range scene {
			cells[k] = v
		}
		cells["scale"] = a.Scale != 0
		return unused("target "+a.Target, cells)
	}
	return fmt.Errorf("target %q: give strip, frames, video, godot_scene or spine", a.Target)
}

// outDir resolves the output folder (default out/<target> in the project), refusing the
// project's own folders.
func (a *exportArgs) outDir(c *call, p *project.Project) (string, error) {
	if a.Out == "" {
		return filepath.Join(p.Dir, project.OutDir, a.Target), nil
	}
	dir, err := c.env.Path(a.Out)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(p.Dir, dir); err == nil {
		switch first, _, _ := strings.Cut(filepath.ToSlash(rel), "/"); first {
		case ".", "images", "refs", project.HistoryDir:
			return "", fmt.Errorf("out %s holds the project's own files: give another folder", a.Out)
		}
	}
	return dir, nil
}

func exportTool(c *call) (any, error) {
	var a exportArgs
	if err := c.decode("export", &a); err != nil {
		return nil, err
	}
	if err := a.misfit(); err != nil {
		return nil, err
	}
	p, err := c.project(a.Project)
	if err != nil {
		return nil, err
	}
	var anims []string
	switch a.Target {
	case "strip", "frames", "video":
		if a.Anim != "" {
			if _, err := animation(p, a.Anim); err != nil {
				return nil, err
			}
			anims = []string{a.Anim}
		} else {
			for _, n := range project.SortedKeys(p.Meta.Clips) {
				if p.Sk.Anim(n) != nil {
					anims = append(anims, n)
				}
			}
			if len(anims) == 0 {
				return nil, fmt.Errorf("no animation has a clip contract: set one with the clip op, or name an anim (%s)", animNames(p))
			}
		}
	}
	dir, err := a.outDir(c, p)
	if err != nil {
		return nil, err
	}
	var skip []string
	if a.Target == "strip" || a.Target == "frames" || a.Target == "video" {
		skip = a.Hidden
	}
	if lost := p.LostPictures(skip...); len(lost) > 0 { // force does not help: there is nothing to export
		var why []string
		for _, l := range lost {
			why = append(why, fmt.Sprintf("%v (%s)", l.Err, p.ImageFile(l.Image)))
		}
		return nil, fmt.Errorf("export needs every part picture: %s", strings.Join(why, "; "))
	}
	c.lap("check")
	rep, err := check.Run(p, check.Options{Checks: check.Default, Anims: anims, Hidden: a.Hidden})
	if err != nil {
		return nil, err
	}
	out := map[string]any{"out": c.env.Rel(dir), "checks": brief(rep)}
	if rep.Errors > 0 && !a.Force {
		return nil, fmt.Errorf("the checks found %d errors, nothing was exported (force exports anyway): %s", rep.Errors, errorLines(rep))
	}
	c.lap("export")
	results := map[string]*export.Result{}
	switch a.Target {
	case "strip", "frames":
		for _, n := range anims {
			o := export.Cells{Anim: n, Cell: a.Cell, Feet: a.Feet, Scale: a.Scale, Hidden: a.Hidden, SS: a.Supersample}
			var res *export.Result
			if a.Target == "strip" {
				res, err = export.Strip(p, o, dir)
			} else {
				res, err = export.Frames(p, o, dir)
			}
			if err != nil {
				return nil, fmt.Errorf("%s: %w", n, err)
			}
			results[n] = res
		}
	case "video":
		for _, n := range anims {
			o := export.Film{Anim: n, Scale: a.Scale, Hidden: a.Hidden, SS: a.Supersample, FPS: a.FPS, Loops: a.Loops, Back: a.Back}
			if results[n], err = export.Video(p, o, dir); err != nil {
				return nil, fmt.Errorf("%s: %w", n, err)
			}
		}
	case "godot_scene":
		if results["scene"], err = export.GodotScene(p, export.Godot{Name: a.Name, Res: a.Res, FPS: a.BakeFPS, Scale: a.Scale}, dir); err != nil {
			return nil, err
		}
	case "spine":
		if results["skeleton"], err = export.Spine(p, a.Name, dir); err != nil {
			return nil, err
		}
	}
	for _, r := range results {
		for i, f := range r.Files {
			r.Files[i] = c.env.Rel(f)
		}
	}
	out["written"] = results
	return out, nil
}

func errorLines(r *check.Report) string {
	var out []string
	for _, f := range r.Findings {
		if f.Level == "error" {
			s := f.Message
			if f.Anim != "" {
				s = f.Anim + ": " + s
			}
			out = append(out, s)
		}
	}
	return strings.Join(out, "; ")
}
