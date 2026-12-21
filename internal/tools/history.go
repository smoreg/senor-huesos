// SPDX-License-Identifier: MIT OR Apache-2.0

package tools

import (
	"errors"
	"fmt"
	"slices"

	"github.com/smoreg/senor-huesos/internal/project"
)

func init() {
	register(&Tool{
		Name:        "history",
		Description: "The project's steps (every edit is one): list (default), undo, redo, or go to a step. Going back is a new step, so nothing is lost.",
		Schema: schema(
			"project!: string: project folder",
			"action: string: list | undo | redo | goto",
			"step: integer: step for goto",
		),
		run: historyTool,
	})
}

type historyArgs struct {
	Project string `json:"project"`
	Action  string `json:"action"`
	Step    int    `json:"step"`
}

type stepInfo struct {
	Step  int    `json:"step"`
	Label string `json:"label"`
	Time  string `json:"time"`
	Back  int    `json:"back,omitempty"`
	Lost  string `json:"lost,omitempty"` // why it does not read
}

func historyTool(c *call) (any, error) {
	var a historyArgs
	if err := c.decode("history", &a); err != nil {
		return nil, err
	}
	dir, err := c.enter(a.Project, true) // even a list may keep what changed outside
	list := a.Action == "" || a.Action == "list"
	look := list && errors.Is(err, project.ErrReadOnly)
	if look { // the steps can be looked at where nothing can be kept
		dir, err = c.enter(a.Project, false)
	}
	if err != nil {
		return nil, err
	}
	// A project whose files do not open is when its history is needed most.
	p, broken := project.LoadWithin(c.env.Root, dir)
	if broken != nil {
		p, broken = project.HistoryOf(c.env.Root, dir), c.wayBack(dir, broken)
	}
	c.lap("history")
	var kept string
	var unkept error
	switch {
	case broken != nil:
	case !look: // going back would lose changes made outside
		if kept, unkept = p.Keep(); unkept != nil && !list {
			return nil, unkept
		}
	case !p.Shows(p.LastStep()):
		unkept = errors.New("the folder cannot be written")
	}
	steps, err := p.History()
	if err != nil {
		return nil, err
	}
	if broken != nil && len(steps) == 0 {
		return nil, broken
	}
	states, at := timeline(steps)
	switch a.Action {
	case "", "list":
		infos := []stepInfo{}
		for _, s := range steps {
			i := stepInfo{Step: s.N, Label: s.Label, Time: s.Time, Back: s.Back}
			if s.Lost != nil {
				i.Lost = s.Lost.Error()
			}
			infos = append(infos, i)
		}
		out := map[string]any{"steps": infos, "undo_redo": states}
		switch {
		case broken != nil:
			out["notes"] = []string{broken.Error()}
		case unkept != nil && len(steps) == 0:
			out["notes"] = []string{"it has no steps yet, and none can be added: " + unkept.Error()}
		case unkept != nil:
			out["notes"] = []string{"the files are not what the newest step holds, and they cannot be kept as a step: " + unkept.Error()}
		default:
			out["now"] = states[at]
		}
		return out, nil
	case "undo", "redo", "goto":
	default:
		return nil, fmt.Errorf("action %q: give list, undo, redo or goto", a.Action)
	}
	target, label, err := a.target(steps, states, at, broken)
	if err != nil {
		return nil, err
	}
	q, n, err := p.Restore(target, label)
	if err != nil {
		return nil, err
	}
	c.lap("draw")
	out := map[string]any{"step": n, "shows": target}
	notes := q.Notes
	if kept != "" {
		notes = append([]string{kept}, notes...)
	}
	if len(notes) > 0 {
		out["notes"] = notes
	}
	if broken != nil { // there is no before to compare with
		return out, setupPicture(c, q, 0)
	}
	return out, changePicture(c, p, q, 0, out)
}

// target is the step that undo, redo or goto shows, and what to call going there. The project
// shows states[at], unless its files are broken: what broke them came after that.
func (a *historyArgs) target(steps []project.Step, states []int, at int, broken error) (int, string, error) {
	if a.Action != "goto" && at < 0 {
		return 0, "", errors.New("no step of the history reads")
	}
	switch a.Action {
	case "undo":
		if broken != nil {
			at++
		}
		if at == 0 {
			return 0, "", fmt.Errorf("step %d is the first: nothing to undo", states[at])
		}
		return states[at-1], fmt.Sprintf("undo: back to step %d", states[at-1]), nil
	case "redo":
		if broken != nil || at+1 >= len(states) {
			return 0, "", fmt.Errorf("nothing to redo after step %d", states[at])
		}
		return states[at+1], fmt.Sprintf("redo: step %d", states[at+1]), nil
	}
	if a.Step <= 0 {
		return 0, "", fmt.Errorf("goto needs step: the number of a step, from %d to %d", steps[0].N, steps[len(steps)-1].N)
	}
	for _, s := range steps {
		if s.N == a.Step && s.Back > 0 { // a step back shows the step it restored
			a.Step = s.Back
		}
	}
	return a.Step, fmt.Sprintf("back to step %d", a.Step), nil
}

// timeline replays the history as undo and redo see it: the steps in order, and which one the
// project shows (-1: none that reads). An edit after going back starts from there, dropping the
// steps ahead. Steps that do not read are left out.
func timeline(steps []project.Step) ([]int, int) {
	states := []int{}
	at := -1
	for _, s := range steps {
		if s.Lost != nil {
			continue
		}
		if s.Back > 0 {
			if k := slices.Index(states, s.Back); k >= 0 {
				at = k
				continue
			}
		}
		n := s.N
		if s.Back > 0 {
			n = s.Back // a step from a branch edited over
		}
		states = append(states[:at+1], n)
		at = len(states) - 1
	}
	return states, at
}
