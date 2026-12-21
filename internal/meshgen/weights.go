// SPDX-License-Identifier: MIT OR Apache-2.0

package meshgen

import (
	"math"

	"github.com/smoreg/senor-huesos/internal/geom"
)

// WBone is a bone a mesh is weighted to, in the setup pose (skeleton space).
type WBone struct {
	Origin, Tip geom.Vec
	Parent      int     // index in the list of the nearest ancestor in the list, -1 for the top
	Soft        float64 // half-width of the blend zone at this bone's joint (0 = automatic)
}

// Joint describes where a child bone meets its parent: the blend line through Point with
// normal Normal (pointing to the child side) and half-width Soft.
type Joint struct {
	Point, Normal geom.Vec
	Soft          float64
}

// JointOf returns the joint of bone c (its parent in the list must exist).
func JointOf(bones []WBone, c int) Joint {
	b := bones[bones[c].Parent]
	J := bones[c].Origin
	uc := bones[c].Tip.Sub(J).Norm()
	if uc == (geom.Vec{}) {
		uc = geom.Vec{X: 1}
	}
	lb := b.Tip.Dist(b.Origin)
	lc := bones[c].Tip.Dist(J)
	n := uc
	ref := lc
	db := b.Tip.Sub(b.Origin).Norm()
	// A limb that starts at its parent's tip (elbow, knee) bends about the bisector of the two
	// bones; a limb on the side of its parent (shoulder, hip) about the line across itself.
	if J.Dist(b.Tip) < math.Max(2, 0.05*lb) {
		if s := db.Add(uc).Norm(); s != (geom.Vec{}) {
			n = s
		}
		ref = math.Min(lb, lc)
	}
	soft := bones[c].Soft
	if soft <= 0 {
		soft = math.Max(8, math.Min(48, 0.35*ref))
	}
	return Joint{Point: J, Normal: n, Soft: soft}
}

func smoothstep(e0, e1, x float64) float64 {
	t := math.Max(0, math.Min(1, (x-e0)/(e1-e0)))
	return t * t * (3 - 2*t)
}

// JointWeights returns the share of each bone (by index in bones) at point v. Starting at the
// top bone, a point passes across each joint to the child side over the blend zone; between
// sibling children (two legs on a pelvis) it goes to the nearer one, blended over branch px.
func JointWeights(v geom.Vec, bones []WBone, branch float64) []float64 {
	w := make([]float64, len(bones))
	kids := make([][]int, len(bones))
	top := -1
	for i, b := range bones {
		if b.Parent < 0 {
			if top < 0 {
				top = i
			}
			continue
		}
		kids[b.Parent] = append(kids[b.Parent], i)
	}
	if top < 0 {
		return w
	}
	if branch <= 0 {
		branch = 16
	}
	var walk func(b int, mass float64)
	walk = func(b int, mass float64) {
		ks := kids[b]
		if len(ks) == 0 {
			w[b] += mass
			return
		}
		// Branch split: softmin of the distance to each child's bone.
		q := make([]float64, len(ks))
		dmin := math.Inf(1)
		dist := make([]float64, len(ks))
		for i, c := range ks {
			dist[i] = segDist(v, bones[c].Origin, bones[c].Tip)
			dmin = math.Min(dmin, dist[i])
		}
		sum := 0.0
		for i := range ks {
			q[i] = math.Exp(-(dist[i] - dmin) / branch)
			sum += q[i]
		}
		total := 0.0
		share := make([]float64, len(ks))
		for i, c := range ks {
			j := JointOf(bones, c)
			s := v.Sub(j.Point).Dot(j.Normal)
			share[i] = q[i] / sum * smoothstep(-j.Soft, j.Soft, s)
			total += share[i]
		}
		w[b] += mass * (1 - total)
		for i, c := range ks {
			if share[i] > 0 {
				walk(c, mass*share[i])
			}
		}
	}
	walk(top, 1)
	return w
}

// Prune drops shares below min and keeps at most n bones, renormalized to 1.
func Prune(w []float64, n int, min float64) []float64 {
	out := append([]float64(nil), w...)
	for {
		count := 0
		for _, x := range out {
			if x > 0 {
				count++
			}
		}
		if count <= n {
			break
		}
		// Drop the smallest.
		k, small := -1, math.Inf(1)
		for i, x := range out {
			if x > 0 && x < small {
				k, small = i, x
			}
		}
		out[k] = 0
	}
	sum := 0.0
	for i, x := range out {
		if x < min {
			out[i] = 0
			continue
		}
		sum += x
	}
	if sum <= 0 {
		// Everything was tiny: keep the largest.
		k := 0
		for i, x := range w {
			if x > w[k] {
				k = i
			}
		}
		out = make([]float64, len(w))
		out[k] = 1
		return out
	}
	for i := range out {
		out[i] /= sum
	}
	return out
}
