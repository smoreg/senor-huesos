// SPDX-License-Identifier: MIT OR Apache-2.0

package tools

import (
	"fmt"
	"os"

	"github.com/smoreg/senor-huesos/internal/check"
	"github.com/smoreg/senor-huesos/internal/kit"
	"github.com/smoreg/senor-huesos/internal/project"
)

func init() {
	register(&Tool{
		Name: "new",
		Description: "Make a project folder: empty (canvas and root), from a skeleton JSON file with its images, or from a parts kit " +
			"(a folder with joints.json and canvas-sized part pictures): bones at the joints, parts in place, meshes weighted across the joints, IK legs. " +
			"Answers with a summary, the checks and the setup pose, beside its reference if there is one.",
		Schema: schema(
			"project!: string: folder to make",
			"from: string: skeleton JSON file, or kit folder with joints.json; none makes an empty project",
			"canvas: array:number: [width, height] px of an empty project's canvas",
			"root: array:number: [x, y] canvas point of the skeleton's origin (the ground under the figure), for an empty project; default the bottom middle",
			"bind: object: kit parts bound otherwise than by default: {part: {bone, weights: [bones parent first], soft: px}}",
			"skip: array:string: kit parts to leave out",
			"spacing: number: kit mesh step, px (default 24)",
			"picture: boolean: false leaves the picture out",
			"size: integer: longest side of a shot, px",
		),
		run: newProject,
	})
}

type newArgs struct {
	Project string                 `json:"project"`
	From    string                 `json:"from"`
	Canvas  []float64              `json:"canvas"`
	Root    []float64              `json:"root"`
	Bind    map[string]kit.Binding `json:"bind"`
	Skip    []string               `json:"skip"`
	Spacing float64                `json:"spacing"`
	Picture *bool                  `json:"picture"`
	Size    int                    `json:"size"`
}

func newProject(c *call) (any, error) {
	var a newArgs
	if err := c.decode("new", &a); err != nil {
		return nil, err
	}
	if a.Project == "" {
		return nil, fmt.Errorf("project is needed: the folder to make")
	}
	dir, err := c.env.Path(a.Project)
	if err != nil {
		return nil, err
	}
	if err := project.Vacant(dir); err != nil {
		if _, broken := project.LoadWithin(c.env.Root, dir); broken != nil {
			err = c.wayBack(dir, err)
		}
		return nil, err
	}
	c.lap("build")
	out := map[string]any{}
	p, err := a.build(c, dir, out)
	if err != nil {
		return nil, err
	}
	out["project"] = summarize(c, p)
	if len(p.Sk.Slots) == 0 {
		return out, nil
	}
	c.lap("check")
	rep, err := check.Run(p, check.Options{})
	if err != nil {
		return nil, err
	}
	out["checks"] = brief(rep)
	if a.Picture != nil && !*a.Picture {
		return out, nil
	}
	c.lap("draw")
	return out, setupPicture(c, p, a.Size)
}

// build makes the project, adding what its source tells to the answer.
func (a *newArgs) build(c *call, dir string, out map[string]any) (*project.Project, error) {
	kitOnly := map[string]bool{"bind": a.Bind != nil, "skip": a.Skip != nil, "spacing": a.Spacing != 0}
	emptyOnly := map[string]bool{"canvas": a.Canvas != nil, "root": a.Root != nil}
	if a.From == "" {
		if err := unused("an empty project", kitOnly); err != nil {
			return nil, err
		}
		if len(a.Canvas) != 2 {
			return nil, fmt.Errorf("an empty project needs canvas: [width, height]; or give from: a skeleton JSON file or a kit folder")
		}
		root := [2]float64{a.Canvas[0] / 2, a.Canvas[1]}
		if a.Root != nil {
			if len(a.Root) != 2 {
				return nil, fmt.Errorf("root: give [x, y]")
			}
			root = [2]float64(a.Root)
		}
		if err := project.CheckCanvas([2]float64(a.Canvas), root); err != nil {
			return nil, err
		}
		if err := c.lock(dir, true); err != nil {
			return nil, err
		}
		return project.Create(dir, [2]float64(a.Canvas), root)
	}
	if err := unused("a project made from something", emptyOnly); err != nil {
		return nil, err
	}
	from, err := c.env.Path(a.From)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(from)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		if err := unused("a project made from a skeleton file", kitOnly); err != nil {
			return nil, err
		}
		src, err := project.ReadSource(c.env.Root, from)
		if err != nil {
			return nil, err
		}
		if err := c.lock(dir, true); err != nil {
			return nil, err
		}
		p, missing, err := src.Import(dir)
		if len(missing) > 0 {
			out["missing_pictures"] = missing
		}
		return p, err
	}
	k, err := kit.Read(c.env.Root, from)
	if err != nil {
		return nil, err
	}
	rig, err := kit.Build(k, kit.Options{Bind: a.Bind, Skip: a.Skip, Spacing: a.Spacing})
	if err != nil {
		return nil, err
	}
	if err := c.lock(dir, true); err != nil { // not before: a kit that does not build leaves no folder
		return nil, err
	}
	if err := rig.Write(dir); err != nil {
		return nil, err
	}
	out["kit"] = rig.Report
	_, err = rig.Project.Save("new from kit "+c.env.Rel(from), nil)
	return rig.Project, err
}
