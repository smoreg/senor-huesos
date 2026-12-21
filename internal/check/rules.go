// SPDX-License-Identifier: MIT OR Apache-2.0

package check

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
	"github.com/smoreg/senor-huesos/internal/raster"
)

// limits finds joints turned further than they may: a wrist wrung, an elbow bent the wrong way.
func limits(p *project.Project, clips []*clip, col *collector) {
	sk := p.Sk
	cv := p.Canvas()
	for i := range p.Meta.Limits {
		l := &p.Meta.Limits[i]
		b := sk.BoneIndex(l.Bone)
		if b < 0 {
			continue
		}
		of := sk.Bones[b].Parent
		if l.Of != "" {
			of = sk.BoneIndex(l.Of)
		}
		if of < 0 {
			continue
		}
		for _, c := range clips {
			for fi, ps := range c.poses {
				turn := ps.Turn(b, of)
				past := l.Past(turn)
				if past < 0.5 {
					continue
				}
				at := cv.ToCanvas(ps.World[b].Origin())
				col.add("limits", "warning", c.name, l.Bone, l.Of, fi, past, &at, func(w float64) string {
					return fmt.Sprintf("turned %.0f° from the line of %s, %.0f° past its limit (%g° to %g°)", turn, sk.Bones[of].Name, w, l.From, l.To)
				})
			}
		}
	}
}

// ground finds pictures that go below the ground line, deeper than the setup pose draws them.
func ground(p *project.Project, clips []*clip, hidden map[int]bool, col *collector) {
	if p.Meta.Ground == nil {
		return
	}
	sk := p.Sk
	line := p.ToWorld([2]float64{0, *p.Meta.Ground}).Y
	drawn := raster.Sunk(pose.New(sk), p, line)
	for _, c := range clips {
		for fi, ps := range c.poses {
			for _, d := range ps.Drawables() {
				if hidden[d.Slot] {
					continue
				}
				free := drawn[d.Slot] + project.GroundSlack
				deep, at := raster.Below(ps, p, d, line, free)
				if deep <= free {
					continue
				}
				q := p.Canvas().ToCanvas(at)
				col.add("ground", "warning", c.name, sk.Slots[d.Slot].Name, "", fi, deep, &q, func(w float64) string {
					return fmt.Sprintf("it goes up to %.0f px below the ground", w)
				})
			}
		}
	}
}

// soles finds feet whose picture follows the shin: a boot drawn in one piece with it, or hung on
// it, that the foot bone does not hold. The foot stands still, and its picture turns. What counts
// is what shows, in the setup pose: a trouser's end inside the boot may well follow the shin.
func (g *gaps) soles(col *collector) {
	p, sk := g.p, g.p.Sk
	px := func(world geom.Vec) geom.Vec { return p.Canvas().ToCanvas(world).Scale(g.scale) }
	for _, k := range sk.IK {
		foot := sk.Bones[k.Target]
		if len(k.Bones) != 2 || !slices.Contains(p.Meta.Feet, foot.Name) {
			continue
		}
		shin := k.Bones[1]
		ankle, toes := px(g.setup.World[k.Target].Origin()), px(g.setup.World[k.Target].Apply(geom.Vec{X: foot.Length}))
		long := ankle.Dist(toes)
		near := math.Max(long, 0.5*ankle.Dist(px(g.setup.World[shin].Origin())))
		left, right := int(math.Floor(ankle.X-near)), int(math.Ceil(ankle.X+near))

		var leg []*layer // the pictures of this leg, the top one first
		for _, d := range slices.Backward(g.setup.Drawables()) {
			if g.hidden[d.Slot] || d.Color[3] < 0.5 || !slices.ContainsFunc(movers(sk, d.Slot, d.Attachment), func(b int) bool {
				return sk.IsDescendant(b, k.Bones[0]) || sk.IsDescendant(b, k.Target)
			}) {
				continue
			}
			if l, err := g.baseLayer(d.Slot, d.Attachment); err == nil { // Run reports one that does not read
				leg = append(leg, l)
			}
		}
		seen := union(leg)
		shows := func(y int) bool {
			for x := left; x <= right; x++ {
				if seen.at(x, y) {
					return true
				}
			}
			return false
		}
		bottom := seen.y0 + seen.h - 1
		for float64(bottom) > ankle.Y && !shows(bottom) {
			bottom--
		}

		// The sole is the lowest part of what shows under the ankle.
		sole, loose := 0, 0
		byLayer := map[*layer]int{}
		var mid geom.Vec
		out := 0.0 // how far along the foot what follows the shin reaches
		for y := int(math.Ceil(ankle.Y + 0.6*(float64(bottom+1)-ankle.Y))); y <= bottom; y++ {
			for x := left; x <= right; x++ {
				i := slices.IndexFunc(leg, func(l *layer) bool { return l.m.at(x, y) })
				if i < 0 {
					continue
				}
				sole++
				if shares(sk, leg[i], locatePx(leg[i], x, y))[shin] > 0.5 {
					q := geom.Vec{X: float64(x) + 0.5, Y: float64(y) + 0.5}
					loose++
					byLayer[leg[i]]++
					mid = mid.Add(q)
					if long > 0 {
						out = math.Max(out, q.Sub(ankle).Dot(toes.Sub(ankle))/long)
					}
				}
			}
		}
		if 2*loose <= sole || out < 0.5*long { // the end of a leg with no foot drawn reaches no toes
			continue
		}
		l := slices.MaxFunc(leg, func(a, b *layer) int { return cmp.Compare(byLayer[a], byLayer[b]) })
		cure := fmt.Sprintf("give the foot's area to %s with the weights op", foot.Name)
		if l.att.Weights == nil {
			cure = fmt.Sprintf("hang it on %s with set_part", foot.Name)
		}
		at := mid.Scale(1 / float64(loose) / g.scale)
		col.add("mesh", "warning", "", sk.Slots[l.slot].Name+"/"+l.att.Name, "sole "+foot.Name, -1, 0, &at, func(float64) string {
			return fmt.Sprintf("its sole follows %s, not %s: the foot stands and its picture turns with the leg; %s", sk.Bones[shin].Name, foot.Name, cure)
		})
	}
}
