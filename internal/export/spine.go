// SPDX-License-Identifier: MIT OR Apache-2.0

package export

import (
	"path/filepath"

	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/spine"
)

// Spine writes the skeleton JSON (format 4.2) as <name>.json with the pictures it shows in
// images/ beside it: what Spine runtimes and editors that read skeleton JSON open.
func Spine(p *project.Project, name, dir string) (*Result, error) {
	if err := p.Sk.Validate(); err != nil {
		return nil, err
	}
	if name == "" {
		name = filepath.Base(p.Dir)
	}
	sk := *p.Sk
	sk.Images = "./images/"
	file := filepath.Join(dir, fileName(name)+".json")
	if err := p.WriteFile(file, spine.Write(&sk, project.SetupBounds(&sk))); err != nil {
		return nil, err
	}
	res := &Result{Files: []string{file}}
	seen := map[string]bool{}
	for _, s := range sk.Slots {
		for _, a := range s.Attachments {
			im := a.Image()
			if seen[im] {
				continue
			}
			seen[im] = true
			to, err := copyPicture(p, im, dir)
			if err != nil {
				return nil, err
			}
			res.Files = append(res.Files, to)
		}
	}
	return res, nil
}
