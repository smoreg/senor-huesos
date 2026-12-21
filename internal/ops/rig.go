// SPDX-License-Identifier: MIT OR Apache-2.0

package ops

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/kit"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
)

func init() {
	register(&Spec{Name: "add_bone", Summary: "add a bone from one canvas point to another",
		Fields: []string{"name: new bone", "parent: bone (default root)", "from: [x, y] origin", "to: [x, y] tip",
			"inherit: normal | onlyTranslation | noRotationOrReflection | noScale | noScaleOrReflection"},
		new: func() Op { return &addBone{} }})
	register(&Spec{Name: "set_bone", Summary: "change a bone in the setup pose: move its origin or tip (the other end stays), parent, inherit; pictures and child bones stay where they are unless keep is \"none\"",
		Fields: []string{"bone: name", "from: [x, y] new origin", "to: [x, y] new tip", "parent: new parent", "inherit: mode",
			"keep: \"pictures\" (default: pictures and child bones stay) or \"none\" (they move with the bone)"},
		new: func() Op { return &setBone{} }})
	register(&Spec{Name: "joint", Summary: "move the joint at a bone's origin: the bone's origin and its parent's tip go to the point; both far ends, pictures and other bones stay",
		Fields: []string{"bone: the bone that starts at the joint", "at: [x, y]"}, new: func() Op { return &jointOp{} }})
	register(&Spec{Name: "delete_bone", Summary: "delete a bone nothing uses",
		Fields: []string{"bone: name"}, new: func() Op { return &deleteBone{} }})
	register(&Spec{Name: "rename", Summary: "rename a bone, slot, animation, IK or event (references follow)",
		Fields: []string{"kind: bone | slot | anim | ik | event", "from: old name", "to: new name"}, new: func() Op { return &rename{} }})
	register(&Spec{Name: "add_part", Summary: "add a picture as a slot, placed where it is drawn on the canvas: rigid, or a mesh that bends; with slot, add it to that slot as another picture it can show, or redraw the one of that name (keys stay)",
		Fields: []string{"name: slot (and picture)", "image: PNG file: canvas-sized and drawn in place, or any size with at", "bone: bone it rides",
			"at: [x, y] canvas point of the picture's top-left (for a picture that is not canvas-sized)",
			"weights: [bones] parent first, for a part that bends (makes a mesh)", "soft: blend half-width at joints, px",
			"spacing: mesh step, px (default 24)", "before: slot it is drawn under", "after: slot it is drawn over (default: on top)",
			"slot: slot that takes the picture, instead of a new one"},
		new: func() Op { return &addPart{} }})
	register(&Spec{Name: "set_part", Summary: "change a slot: its bone (the picture stays in place), what it shows, tint, blend",
		Fields: []string{"slot: name", "bone: new bone", "show: attachment shown in the setup pose (\"\" hides)",
			"color: RRGGBB or RRGGBBAA tint", "blend: normal | additive | multiply | screen"},
		new: func() Op { return &setPart{} }})
	register(&Spec{Name: "delete_part", Summary: "remove a part (slot) with its keys, or one picture of it",
		Fields: []string{"slot: name", "attachment: remove only this picture of the slot"},
		new:    func() Op { return &deletePart{} }})
	register(&Spec{Name: "mesh", Summary: "make a part a mesh, or rebuild its mesh: outline of its picture, weighted across joints",
		Fields: []string{"slot: name", "attachment: name (default the one shown)", "weights: [bones] parent first (default: the bones it is weighted to now, else its slot's bone)",
			"soft: blend half-width at joints, px", "spacing: mesh step, px (default 24)",
			"under: [slots] rigid parts drawn over it whose bones its vertices under them follow (default: all drawn over it)"},
		new: func() Op { return &meshOp{} }})
	register(&Spec{Name: "weights", Summary: "give the mesh vertices inside an area (a polygon, or under another slot's picture) to one bone",
		Fields: []string{"slot: name", "attachment: name (default the one shown)", "bone: bone that takes them",
			"area: [[x, y], ...] polygon", "under: slot whose visible pixels mark the area", "feather: px of fading outside the area (default 0)"},
		new: func() Op { return &weightsOp{} }})
	register(&Spec{Name: "ik", Summary: "add or change an IK constraint: one or two bones reach for a target bone",
		Fields: []string{"name: constraint", "bones: [bone] or [parent, child]", "target: bone (outside the chain)",
			"bend: auto (as the bones are bent now, default) | positive | negative", "mix: 0..1", "softness: px",
			"stretch: true to stretch when out of reach", "compress: true to shorten (one bone)"},
		new: func() Op { return &ikOp{} }})
	register(&Spec{Name: "delete_ik", Summary: "delete an IK constraint", Fields: []string{"name: constraint"}, new: func() Op { return &deleteIK{} }})
	register(&Spec{Name: "draw_order", Summary: "move a slot in the setup draw order, or give the whole order",
		Fields: []string{"slot: name", "before: slot it goes under", "after: slot it goes over", "order: [every slot, bottom first]"},
		new:    func() Op { return &drawOrder{} }})
	register(&Spec{Name: "feet", Summary: "name the bones that stand on the ground (checked for sliding)",
		Fields: []string{"bones: [bone, ...] ([] for none)"}, new: func() Op { return &feetOp{} }})
	register(&Spec{Name: "grip", Summary: "say a hand holds an item at a point (checked in every frame), or remove that",
		Fields: []string{"hand: bone", "item: bone", "at: [x, y] the grip point in the setup pose", "remove: true"},
		new:    func() Op { return &gripOp{} }})
	register(&Spec{Name: "allow", Summary: "say a warning is right as it is (look at it first): the checks leave it out until it gets worse",
		Fields: []string{"check: its check", "where: the place, as the warning names it", "anim: animation (default all)",
			"up_to: the size allowed (px, degrees), else any", "why: a note for later", "remove: true takes it back"},
		new: func() Op { return &allowOp{} }})
}

func setupPose(c *Ctx) *pose.Pose { return pose.New(c.P.Sk) }

// worlds records the setup world matrix of every bone, by bone.
func worlds(c *Ctx) map[*model.Bone]geom.Affine {
	sp := setupPose(c)
	out := map[*model.Bone]geom.Affine{}
	for i, b := range c.P.Sk.Bones {
		out[b] = sp.World[i]
	}
	return out
}

// placeBone sets the setup transform of bone bi so that, under its parent's world matrix in
// pose sp, its origin and tip lie at the given world points (scale 1, no shear).
func placeBone(sk *model.Skeleton, sp *pose.Pose, bi int, origin, tip geom.Vec) error {
	b := sk.Bones[bi]
	pw, lin := geom.IdentityAffine(), geom.IdentityAffine()
	if b.Parent >= 0 {
		pw = sp.World[b.Parent]
		lin = pose.InheritLinear(pw, b.Inherit)
	}
	if math.Abs(pw.Det()) < 1e-12 || math.Abs(lin.Det()) < 1e-12 {
		return fmt.Errorf("the parent of %s is scaled to nothing", b.Name)
	}
	l := pw.Inverse().Apply(origin)
	u := lin.Inverse().ApplyVector(tip.Sub(origin))
	if u.Len() < 0.01 {
		return fmt.Errorf("%s would have no length", b.Name)
	}
	b.X, b.Y, b.Rotation, b.Length = geom.Round(l.X, 4), geom.Round(l.Y, 4), geom.Round(u.Angle(), 4), geom.Round(u.Len(), 3)
	b.ScaleX, b.ScaleY, b.ShearX, b.ShearY = 1, 1, 0, 0
	return nil
}

// setWorld sets the setup transform of bone bi so that, under its parent's world matrix in
// pose sp, its world matrix is w.
func setWorld(sk *model.Skeleton, sp *pose.Pose, bi int, w geom.Affine) {
	b := sk.Bones[bi]
	pw, lin := geom.IdentityAffine(), geom.IdentityAffine()
	if b.Parent >= 0 {
		pw = sp.World[b.Parent]
		lin = pose.InheritLinear(pw, b.Inherit)
	}
	o := pw.Inverse().Apply(w.Origin())
	m := geom.Mul(lin.Inverse(), geom.Affine{A: w.A, B: w.B, C: w.C, D: w.D})
	m.TX, m.TY = o.X, o.Y
	d := m.Decompose()
	b.X, b.Y, b.Rotation = geom.Round(d.X, 4), geom.Round(d.Y, 4), geom.Round(d.Rotation, 4)
	b.ScaleX, b.ScaleY, b.ShearX, b.ShearY = geom.Round(d.ScaleX, 6), geom.Round(d.ScaleY, 6), 0, geom.Round(d.ShearY, 4)
}

// keepPlaced keeps everything hanging on the changed bones where it was in the setup pose:
// their other child bones and their pictures. old holds the setup world matrices before the
// change.
func keepPlaced(c *Ctx, old map[*model.Bone]geom.Affine, changed []int) {
	sk := c.P.Sk
	isChanged := map[int]bool{}
	for _, b := range changed {
		isChanged[b] = true
	}
	after := setupPose(c)
	for _, bi := range changed {
		for _, ch := range sk.Children(bi) {
			if !isChanged[ch] {
				setWorld(sk, after, ch, old[sk.Bones[ch]])
			}
		}
		movePictures(c, bi, geom.Mul(after.World[bi].Inverse(), old[sk.Bones[bi]]))
	}
}

// movePictures re-expresses what hangs on bone b by matrix move (old bone space to new):
// regions and unweighted meshes of its slots, weights bound to it, and their deform keys.
func movePictures(c *Ctx, b int, move geom.Affine) {
	sk := c.P.Sk
	lin := geom.Affine{A: move.A, B: move.B, C: move.C, D: move.D}
	for si, s := range sk.Slots {
		for _, a := range s.Attachments {
			switch {
			case a.Type == model.Region:
				if s.Bone == b {
					moveRegion(a, move)
				}
			case a.Weights == nil:
				if s.Bone == b {
					for i := 0; i+1 < len(a.Vertices); i += 2 {
						v := move.Apply(geom.Vec{X: a.Vertices[i], Y: a.Vertices[i+1]})
						a.Vertices[i], a.Vertices[i+1] = geom.Round(v.X, 3), geom.Round(v.Y, 3)
					}
					c.turnDeform(si, a, b, lin)
				}
			default:
				hit := false
				for _, ws := range a.Weights {
					for k := range ws {
						if ws[k].Bone == b {
							v := move.Apply(geom.Vec{X: ws[k].X, Y: ws[k].Y})
							ws[k].X, ws[k].Y = geom.Round(v.X, 3), geom.Round(v.Y, 3)
							hit = true
						}
					}
				}
				if hit {
					c.turnDeform(si, a, b, lin)
				}
			}
		}
	}
}

func moveRegion(a *model.Attachment, move geom.Affine) {
	t := geom.Transform{X: a.X, Y: a.Y, Rotation: a.Rotation, ScaleX: a.ScaleX, ScaleY: a.ScaleY}
	d := geom.Mul(move, t.ToAffine()).Decompose()
	a.X, a.Y, a.Rotation = geom.Round(d.X, 4), geom.Round(d.Y, 4), geom.Round(d.Rotation, 4)
	a.ScaleX, a.ScaleY = geom.Round(d.ScaleX, 6), geom.Round(d.ScaleY, 6)
}

// weightBones gives, per vertex, the bones of its deform values: the slot's bone for an
// unweighted mesh.
func weightBones(sk *model.Skeleton, si int, a *model.Attachment) [][]int {
	var out [][]int
	if a.Weights == nil {
		for i := 0; i+1 < len(a.Vertices); i += 2 {
			out = append(out, []int{sk.Slots[si].Bone})
		}
		return out
	}
	for _, ws := range a.Weights {
		var b []int
		for _, w := range ws {
			b = append(b, w.Bone)
		}
		out = append(out, b)
	}
	return out
}

// fullDeform expands a deform key to n values.
func fullDeform(k model.DeformKey, n int) []float64 {
	out := make([]float64, n)
	for i, v := range k.Vertices {
		if k.Offset+i < n {
			out[k.Offset+i] = v
		}
	}
	return out
}

// turnDeform turns the deform offsets bound to bone b by lin (old bone space to new).
func (c *Ctx) turnDeform(si int, a *model.Attachment, b int, lin geom.Affine) {
	var bones []int
	for _, v := range weightBones(c.P.Sk, si, a) {
		bones = append(bones, v...)
	}
	for _, an := range c.P.Sk.Anims {
		for _, t := range an.Deform {
			if t.Slot != si || t.Attachment != a.Name {
				continue
			}
			for k := range t.Keys {
				full := fullDeform(t.Keys[k], 2*len(bones))
				for j, bone := range bones {
					if bone == b {
						v := lin.ApplyVector(geom.Vec{X: full[2*j], Y: full[2*j+1]})
						full[2*j], full[2*j+1] = geom.Round(v.X, 4), geom.Round(v.Y, 4)
					}
				}
				t.Keys[k].Offset, t.Keys[k].Vertices = 0, full
			}
		}
	}
}

// remapDeform rewrites the deform keys of an attachment whose weights changed from the layout
// old (bones per vertex): offsets of the bones a vertex keeps stay, new ones are 0.
func (c *Ctx) remapDeform(si int, a *model.Attachment, old [][]int) {
	sk := c.P.Sk
	n := 0
	for _, o := range old {
		n += 2 * len(o)
	}
	for _, an := range sk.Anims {
		for _, t := range an.Deform {
			if t.Slot != si || t.Attachment != a.Name {
				continue
			}
			for k := range t.Keys {
				full := fullDeform(t.Keys[k], n)
				var out []float64
				pos := 0
				for vi, ws := range a.Weights {
					for _, w := range ws {
						x, y := 0.0, 0.0
						for j, ob := range old[vi] {
							if ob == w.Bone {
								x, y = full[pos+2*j], full[pos+2*j+1]
							}
						}
						out = append(out, x, y)
					}
					pos += 2 * len(old[vi])
				}
				t.Keys[k].Offset, t.Keys[k].Vertices = 0, out
			}
			c.note("animation %s: deform keys of %s/%s follow the new weights", an.Name, sk.Slots[si].Name, a.Name)
		}
	}
}

// sortBones puts parents before children, keeping the order otherwise, and renumbers every
// bone reference.
func sortBones(c *Ctx) {
	sk := c.P.Sk
	n := len(sk.Bones)
	done := make([]bool, n)
	var order []int
	var visit func(i int)
	visit = func(i int) {
		if done[i] {
			return
		}
		if p := sk.Bones[i].Parent; p >= 0 {
			visit(p)
		}
		done[i] = true
		order = append(order, i)
	}
	for i := range n {
		visit(i)
	}
	same := true
	for i, o := range order {
		same = same && i == o
	}
	if same {
		return
	}
	newIndex := make([]int, n)
	bones := make([]*model.Bone, n)
	for to, from := range order {
		bones[to] = sk.Bones[from]
		newIndex[from] = to
	}
	renumberBones(sk, func(i int) int { return newIndex[i] })
	sk.Bones = bones
}

// renumberBones maps every stored bone index (parents included) through f.
func renumberBones(sk *model.Skeleton, f func(int) int) {
	for _, b := range sk.Bones {
		if b.Parent >= 0 {
			b.Parent = f(b.Parent)
		}
	}
	for _, s := range sk.Slots {
		s.Bone = f(s.Bone)
		for _, a := range s.Attachments {
			for _, ws := range a.Weights {
				for k := range ws {
					ws[k].Bone = f(ws[k].Bone)
				}
			}
		}
	}
	for _, k := range sk.IK {
		k.Target = f(k.Target)
		for j := range k.Bones {
			k.Bones[j] = f(k.Bones[j])
		}
	}
	for _, a := range sk.Anims {
		for _, t := range a.Bones {
			t.Bone = f(t.Bone)
		}
	}
}

func (c *Ctx) ikNotes(bi int) {
	sk := c.P.Sk
	for _, k := range sk.IK {
		for _, x := range k.Bones {
			if x == bi && k.Mix > 0 {
				c.note("%s is bent by IK %s: in poses its rotation follows the target %s", sk.Bones[bi].Name, k.Name, sk.Bones[k.Target].Name)
			}
		}
	}
}

func (c *Ctx) animNotes(bi int) {
	var keyed []string
	for _, a := range c.P.Sk.Anims {
		for _, t := range a.Bones {
			if t.Bone == bi && !t.Empty() {
				keyed = append(keyed, a.Name)
			}
		}
	}
	if len(keyed) > 0 {
		c.note("%s has keys in %s: keys are offsets from the setup pose, so those animations change too", c.P.Sk.Bones[bi].Name, strings.Join(keyed, ", "))
	}
}

type addBone struct {
	Name    string `json:"name"`
	Parent  string `json:"parent"`
	From    *Pt    `json:"from"`
	To      *Pt    `json:"to"`
	Inherit string `json:"inherit"`
}

func (o *addBone) apply(c *Ctx) error {
	sk := c.P.Sk
	if o.Name == "" {
		return fmt.Errorf("name is needed")
	}
	if sk.BoneIndex(o.Name) >= 0 {
		return fmt.Errorf("bone %q exists", o.Name)
	}
	if o.From == nil || o.To == nil {
		return fmt.Errorf("from and to (canvas points) are needed")
	}
	pi := 0
	if o.Parent != "" {
		var err error
		if pi, err = c.bone(o.Parent); err != nil {
			return err
		}
	}
	inh := o.Inherit
	if inh == "" {
		inh = model.InheritNormal
	}
	if !model.ValidInherit(inh) {
		return fmt.Errorf("inherit %q: use normal, onlyTranslation, noRotationOrReflection, noScale or noScaleOrReflection", inh)
	}
	sp := setupPose(c)
	sk.Bones = append(sk.Bones, &model.Bone{Name: o.Name, Parent: pi, Inherit: inh, ScaleX: 1, ScaleY: 1})
	return placeBone(sk, sp, len(sk.Bones)-1, c.world(*o.From), c.world(*o.To))
}

type setBone struct {
	Bone    string `json:"bone"`
	From    *Pt    `json:"from"`
	To      *Pt    `json:"to"`
	Parent  string `json:"parent"`
	Inherit string `json:"inherit"`
	Keep    string `json:"keep"`
}

func (o *setBone) apply(c *Ctx) error {
	sk := c.P.Sk
	bi, err := c.bone(o.Bone)
	if err != nil {
		return err
	}
	keep := o.Keep
	if keep == "" {
		keep = "pictures"
	}
	if keep != "pictures" && keep != "none" {
		return fmt.Errorf("keep: \"pictures\" or \"none\"")
	}
	if bi == 0 && (o.Parent != "" || o.From != nil) {
		return fmt.Errorf("the root bone stays at the canvas root")
	}
	if o.From == nil && o.To == nil && o.Parent == "" && o.Inherit == "" {
		return fmt.Errorf("nothing to change: give from, to, parent or inherit")
	}
	old := worlds(c)
	b := sk.Bones[bi]
	oldW := old[b]
	origin, tip := oldW.Origin(), oldW.Apply(geom.Vec{X: b.Length})
	if o.From != nil {
		origin = c.world(*o.From)
	}
	if o.To != nil {
		tip = c.world(*o.To)
	}
	if o.Inherit != "" {
		if !model.ValidInherit(o.Inherit) {
			return fmt.Errorf("inherit %q: use normal, onlyTranslation, noRotationOrReflection, noScale or noScaleOrReflection", o.Inherit)
		}
		b.Inherit = o.Inherit
	}
	if o.Parent != "" {
		pi, err := c.bone(o.Parent)
		if err != nil {
			return err
		}
		if pi == bi || sk.IsDescendant(pi, bi) {
			return fmt.Errorf("%q hangs below %q: a bone cannot hang from itself or its child", o.Parent, o.Bone)
		}
		b.Parent = pi
	}
	before := setupPose(c) // the new parent's world: what follows does not change it
	if err := placeBone(sk, before, bi, origin, tip); err != nil {
		return err
	}
	sortBones(c)
	bi = sk.BoneIndex(o.Bone)
	if keep == "pictures" {
		keepPlaced(c, old, []int{bi})
	} else {
		// Everything on the bone moved with it: so do the grip points it carries.
		moved := geom.Mul(setupPose(c).World[bi], oldW.Inverse())
		for k := range c.P.Meta.Grips {
			g := &c.P.Meta.Grips[k]
			if h := sk.BoneIndex(g.Hand); h == bi || (h >= 0 && sk.IsDescendant(h, bi)) {
				p := c.P.ToCanvas(moved.Apply(c.world(g.Point)))
				g.Point = [2]float64{geom.Round(p[0], 2), geom.Round(p[1], 2)}
			}
		}
	}
	c.ikNotes(bi)
	c.animNotes(bi)
	return nil
}

type jointOp struct {
	Bone string `json:"bone"`
	At   *Pt    `json:"at"`
}

func (o *jointOp) apply(c *Ctx) error {
	sk := c.P.Sk
	bi, err := c.bone(o.Bone)
	if err != nil {
		return err
	}
	if bi == 0 {
		return fmt.Errorf("the root bone stays at the canvas root")
	}
	if o.At == nil {
		return fmt.Errorf("at (canvas point) is needed")
	}
	old := worlds(c)
	b := sk.Bones[bi]
	at := c.world(*o.At)
	tip := old[b].Apply(geom.Vec{X: b.Length})
	var changed []int
	if par := b.Parent; par > 0 {
		pb := sk.Bones[par]
		pw := old[pb]
		ptip := pw.Apply(geom.Vec{X: pb.Length})
		if ptip.Dist(old[b].Origin()) <= math.Max(2, 0.02*pb.Length*pw.ScaleX()) {
			if err := placeBone(sk, setupPose(c), par, pw.Origin(), at); err != nil {
				return err
			}
			changed = append(changed, par)
		} else {
			c.note("the tip of %s is not at %s's origin, so it stays", pb.Name, b.Name)
		}
	}
	if err := placeBone(sk, setupPose(c), bi, at, tip); err != nil {
		return err
	}
	changed = append(changed, bi)
	keepPlaced(c, old, changed)
	for _, x := range changed {
		c.ikNotes(x)
		c.animNotes(x)
	}
	return nil
}

// boneUses lists what refers to bone bi.
func (c *Ctx) boneUses(bi int) []string {
	sk := c.P.Sk
	var uses []string
	if ch := sk.Children(bi); len(ch) > 0 {
		var n []string
		for _, x := range ch {
			n = append(n, sk.Bones[x].Name)
		}
		uses = append(uses, "child bones "+strings.Join(n, ", "))
	}
	for _, s := range sk.Slots {
		if s.Bone == bi {
			uses = append(uses, "slot "+s.Name)
		}
		for _, a := range s.Attachments {
		weights:
			for _, ws := range a.Weights {
				for _, w := range ws {
					if w.Bone == bi {
						uses = append(uses, "weights of "+s.Name+"/"+a.Name)
						break weights
					}
				}
			}
		}
	}
	for _, k := range sk.IK {
		in := k.Target == bi
		for _, x := range k.Bones {
			in = in || x == bi
		}
		if in {
			uses = append(uses, "IK "+k.Name)
		}
	}
	name := sk.Bones[bi].Name
	for _, f := range c.P.Meta.Feet {
		if f == name {
			uses = append(uses, "feet")
		}
	}
	for _, g := range c.P.Meta.Grips {
		if g.Hand == name || g.Item == name {
			uses = append(uses, "grip "+g.Hand+"/"+g.Item)
		}
	}
	for _, l := range c.P.Meta.Limits {
		if l.Bone == name || l.Of == name {
			uses = append(uses, "the limit of "+l.Bone)
		}
	}
	return uses
}

type deleteBone struct {
	Bone string `json:"bone"`
}

func (o *deleteBone) apply(c *Ctx) error {
	sk := c.P.Sk
	bi, err := c.bone(o.Bone)
	if err != nil {
		return err
	}
	if bi == 0 {
		return fmt.Errorf("the root bone stays")
	}
	if uses := c.boneUses(bi); len(uses) > 0 {
		return fmt.Errorf("bone %q is used by %s", o.Bone, strings.Join(uses, "; "))
	}
	for _, a := range sk.Anims {
		var keep []*model.BoneTimeline
		for _, t := range a.Bones {
			if t.Bone != bi {
				keep = append(keep, t)
			}
		}
		a.Bones = keep
	}
	sk.Bones = append(sk.Bones[:bi], sk.Bones[bi+1:]...)
	renumberBones(sk, func(i int) int {
		if i > bi {
			return i - 1
		}
		return i
	})
	return nil
}

type rename struct {
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to"`
}

func (o *rename) apply(c *Ctx) error {
	if err := o.do(c); err != nil {
		return err
	}
	// Allowed warnings name places by bone, slot, IK and event.
	places := map[string][]string{"bone": {"gaps", "jumps", "feet", "grip", "limits"}, "slot": {"gaps", "mesh", "ground"}, "ik": {"reach", "jumps"}, "event": {"contract"}}
	for i := range c.P.Meta.Allow {
		a := &c.P.Meta.Allow[i]
		if o.Kind == "anim" && a.Anim == o.From {
			a.Anim = o.To
		}
		if !slices.Contains(places[o.Kind], a.Check) {
			continue
		}
		sep := "/" // hand/item, slot/picture
		if a.Check == "gaps" {
			sep = " / "
		}
		parts := strings.Split(a.Where, sep)
		if a.Check == "gaps" && (len(parts) == 1) != (o.Kind == "bone") { // a gap is at a bone's joint, or between two slots
			continue
		}
		for k := range parts {
			if parts[k] == o.From && (a.Check != "mesh" || k == 0) {
				parts[k] = o.To
			}
		}
		a.Where = strings.Join(parts, sep)
	}
	return nil
}

func (o *rename) do(c *Ctx) error {
	sk, m := c.P.Sk, c.P.Meta
	if o.To == "" {
		return fmt.Errorf("to (the new name) is needed")
	}
	switch o.Kind {
	case "bone":
		i, err := c.bone(o.From)
		if err != nil {
			return err
		}
		if sk.BoneIndex(o.To) >= 0 {
			return fmt.Errorf("bone %q exists", o.To)
		}
		sk.Bones[i].Name = o.To
		for k, f := range m.Feet {
			if f == o.From {
				m.Feet[k] = o.To
			}
		}
		for k := range m.Grips {
			if m.Grips[k].Hand == o.From {
				m.Grips[k].Hand = o.To
			}
			if m.Grips[k].Item == o.From {
				m.Grips[k].Item = o.To
			}
		}
		for k := range m.Limits {
			if m.Limits[k].Bone == o.From {
				m.Limits[k].Bone = o.To
			}
			if m.Limits[k].Of == o.From {
				m.Limits[k].Of = o.To
			}
		}
	case "slot":
		i, err := c.slot(o.From)
		if err != nil {
			return err
		}
		if sk.SlotIndex(o.To) >= 0 {
			return fmt.Errorf("slot %q exists", o.To)
		}
		sk.Slots[i].Name = o.To
	case "anim":
		a, err := c.anim(o.From)
		if err != nil {
			return err
		}
		if sk.Anim(o.To) != nil {
			return fmt.Errorf("animation %q exists", o.To)
		}
		a.Name = o.To
		if cl, ok := m.Clips[o.From]; ok {
			delete(m.Clips, o.From)
			m.Clips[o.To] = cl
		}
		for _, r := range m.Refs {
			if r.Anim == o.From {
				r.Anim = o.To
			}
		}
	case "ik":
		i := sk.IKIndex(o.From)
		if i < 0 {
			return fmt.Errorf("no IK %q", o.From)
		}
		if sk.IKIndex(o.To) >= 0 {
			return fmt.Errorf("IK %q exists", o.To)
		}
		sk.IK[i].Name = o.To
	case "event":
		e := sk.Event(o.From)
		if e == nil {
			return fmt.Errorf("no event %q", o.From)
		}
		if sk.Event(o.To) != nil {
			return fmt.Errorf("event %q exists", o.To)
		}
		e.Name = o.To
		for _, a := range sk.Anims {
			for k := range a.Events {
				if a.Events[k].Name == o.From {
					a.Events[k].Name = o.To
				}
			}
		}
		for _, cl := range m.Clips {
			if f, ok := cl.Events[o.From]; ok {
				delete(cl.Events, o.From)
				cl.Events[o.To] = f
			}
		}
	default:
		return fmt.Errorf("kind: bone, slot, anim, ik or event")
	}
	return nil
}

// inRoot resolves a file path inside the folder files may be read from; without such a limit,
// a relative path is relative to the project folder.
func (c *Ctx) inRoot(file string) (string, error) {
	if c.Root != "" {
		return project.InRoot(c.Root, file)
	}
	if file == "" {
		return "", fmt.Errorf("a path is needed")
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(c.P.Dir, file)
	}
	return filepath.Abs(file)
}

// readPicture loads a picture for a part: a canvas-sized one is cropped where it lies, any
// other is placed with its top-left at at.
func (c *Ctx) readPicture(name, file string, at *Pt) (*kit.Part, error) {
	path, err := c.inRoot(file)
	if err != nil {
		return nil, err
	}
	img, err := project.LoadPNG(path)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	cw, ch := c.P.Meta.Canvas[0], c.P.Meta.Canvas[1]
	if at == nil {
		if float64(b.Dx()) != cw || float64(b.Dy()) != ch {
			return nil, fmt.Errorf("%s is %dx%d, not the canvas size %.0fx%.0f: give at (canvas point of its top-left)", file, b.Dx(), b.Dy(), cw, ch)
		}
		return kit.LoadPart(name, path, c.P.Meta.Canvas)
	}
	p, err := kit.LoadPart(name, path, [2]float64{float64(b.Dx()), float64(b.Dy())})
	if err != nil {
		return nil, err
	}
	p.Offset[0] += int(math.Round(at[0]))
	p.Offset[1] += int(math.Round(at[1]))
	return p, nil
}

// store queues a picture to write under a name, or under the first free of name-2, name-3 …
// when another picture has it, and returns the name it got. path gives a name's file. Files
// are never replaced: earlier steps show them.
func (c *Ctx) store(name string, img image.Image, path func(name string) string) (string, error) {
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return "", fmt.Errorf("name %q does not make a file name", name)
	}
	if _, err := project.Inside(c.P.Within, filepath.Dir(path(name))); err != nil {
		return "", err
	}
	for i := 1; ; i++ {
		n := name
		if i > 1 {
			n = fmt.Sprintf("%s-%d", name, i)
		}
		old, err := c.loadImage(path(n))
		switch {
		case errors.Is(err, os.ErrNotExist):
			c.put(path(n), img)
			return n, nil
		case err == nil && samePixels(old, toNRGBA(img)):
			return n, nil
		case i == 999 && err != nil: // it is the folder, not a file in it
			return "", fmt.Errorf("picture %s: %w", name, err)
		case i == 999:
			return "", fmt.Errorf("no free file name for picture %s", name)
		}
	}
}

func samePixels(a, b *image.NRGBA) bool {
	if a.Bounds().Size() != b.Bounds().Size() {
		return false
	}
	w, h := a.Bounds().Dx(), a.Bounds().Dy()
	for y := range h {
		if !bytes.Equal(a.Pix[y*a.Stride:y*a.Stride+4*w], b.Pix[y*b.Stride:y*b.Stride+4*w]) {
			return false
		}
	}
	return true
}

// covers lists the pictures drawn over slot si in the setup pose that ride one bone (regions
// and unweighted meshes), limited to the named slots when only is not nil.
func (c *Ctx) covers(sp *pose.Pose, si int, only []string) ([]kit.Cover, error) {
	sk := c.P.Sk
	allow := map[string]bool{}
	for _, n := range only {
		k, err := c.slot(n)
		if err != nil {
			return nil, err
		}
		if k <= si {
			return nil, fmt.Errorf("%s is drawn under %s, not over it", n, sk.Slots[si].Name)
		}
		allow[n] = true
	}
	var out []kit.Cover
	for i := si + 1; i < len(sk.Slots); i++ {
		s := sk.Slots[i]
		if only != nil && !allow[s.Name] {
			continue
		}
		a := s.Find(s.Attachment)
		if a == nil || a.Weights != nil {
			continue
		}
		pic, err := c.picture(sp, i, a)
		if err != nil {
			return nil, err
		}
		out = append(out, kit.Cover{Alpha: pic.alphaAt, Bone: sk.Bones[s.Bone].Name})
	}
	return out, nil
}

type addPart struct {
	Name    string   `json:"name"`
	Image   string   `json:"image"`
	Bone    string   `json:"bone"`
	At      *Pt      `json:"at"`
	Weights []string `json:"weights"`
	Soft    float64  `json:"soft"`
	Spacing float64  `json:"spacing"`
	Before  string   `json:"before"`
	After   string   `json:"after"`
	Slot    string   `json:"slot"`
}

// place finds where the part goes: the index of its slot (a new one is put there), the bone it
// rides and the slot under the parts that cover it.
func (o *addPart) place(c *Ctx) (at, bone, below int, err error) {
	sk := c.P.Sk
	if o.Slot != "" {
		if at, err = c.slot(o.Slot); err != nil {
			return
		}
		bone = sk.Slots[at].Bone
		switch {
		case o.Before != "" || o.After != "":
			err = fmt.Errorf("before and after place a new slot; %s has its place", o.Slot)
		case o.Bone != "" && o.Bone != sk.Bones[bone].Name:
			err = fmt.Errorf("slot %s rides %s, and its pictures with it", o.Slot, sk.Bones[bone].Name)
		}
		return at, bone, at, err
	}
	if sk.SlotIndex(o.Name) >= 0 {
		return 0, 0, 0, fmt.Errorf("slot %q exists; to redraw its picture give slot: %q", o.Name, o.Name)
	}
	if bone, err = c.bone(o.Bone); err != nil {
		return
	}
	at = len(sk.Slots)
	switch {
	case o.Before != "" && o.After != "":
		err = fmt.Errorf("give before or after, not both")
	case o.Before != "":
		at, err = c.slot(o.Before)
	case o.After != "":
		at, err = c.slot(o.After)
		at++
	}
	return at, bone, at - 1, err
}

func (o *addPart) apply(c *Ctx) error {
	sk := c.P.Sk
	if o.Name == "" {
		return fmt.Errorf("name is needed")
	}
	at, bi, below, err := o.place(c)
	if err != nil {
		return err
	}
	if len(o.Weights) == 0 && (o.Soft != 0 || o.Spacing != 0) {
		return fmt.Errorf("soft and spacing are of a part that bends: give its weights, too")
	}
	p, err := c.readPicture(o.Name, o.Image, o.At)
	if err != nil {
		return err
	}
	sp := setupPose(c)
	cv := c.P.Canvas()
	var att *model.Attachment
	if len(o.Weights) > 0 {
		covers, err := c.covers(sp, below, nil)
		if err != nil {
			return err
		}
		off := geom.Vec{X: float64(p.Offset[0]), Y: float64(p.Offset[1])}
		toWorld := func(px geom.Vec) geom.Vec { return cv.ToWorld(off.Add(px)) }
		var under int
		att, under, err = kit.MeshAttachment(sk, sp, p.Img, toWorld, kit.Binding{Bone: sk.Bones[bi].Name, Weights: o.Weights, Soft: o.Soft}, covers, o.Spacing)
		if err != nil {
			return err
		}
		c.note("%s: mesh of %d vertices, %d triangles; %d vertices lie under rigid parts and follow them", o.Name, len(att.UVs)/2, len(att.Triangles)/3, under)
	} else {
		att = kit.RegionAttachment(sp, cv, p, bi)
	}
	att.Name = o.Name
	image, err := c.store(o.Name, p.Img, c.P.ImagePath)
	if err != nil {
		return err
	}
	if image != o.Name {
		att.Path = image
	}
	if o.Slot != "" {
		s := sk.Slots[at]
		if old := s.Find(o.Name); old != nil {
			c.dropDeform(at, o.Name)
			att.Color = old.Color
			*old = *att
			c.note("%s/%s was redrawn; its keys stay", s.Name, o.Name)
			return nil
		}
		s.Attachments = append(s.Attachments, att)
		c.note(`%s can show %s now: {"op": "pose", "anim": …, "frame": …, "slots": {%q: {"show": %q}}}, or set_part for the setup pose`, s.Name, o.Name, s.Name, o.Name)
		return nil
	}
	s := &model.Slot{Name: o.Name, Bone: bi, Attachment: o.Name, Color: [4]float64{1, 1, 1, 1}, Blend: "normal", Attachments: []*model.Attachment{att}}
	insertSlot(sk, s, at)
	if len(o.Weights) == 0 {
		noteUnpinned(c, sp, at, bi, p)
	}
	return nil
}

// noteUnpinned tells of meshes under a new rigid part that its bone moves only in part there:
// when the joint bends they slip out from under it.
func noteUnpinned(c *Ctx, sp *pose.Pose, at, bi int, p *kit.Part) {
	sk := c.P.Sk
	cv := c.P.Canvas()
	for j := range at {
		s := sk.Slots[j]
		a := s.Find(s.Attachment)
		if a == nil || a.Weights == nil {
			continue
		}
		uses := false
		for _, ws := range a.Weights {
			for _, w := range ws {
				uses = uses || w.Bone == bi
			}
		}
		if !uses {
			continue
		}
		n := 0
		for i, v := range sp.WorldVertices(j, a) {
			share := 0.0
			for _, w := range a.Weights[i] {
				if w.Bone == bi {
					share += w.W
				}
			}
			if q := cv.ToCanvas(v); share > 0 && share < 1 && p.AlphaAt(q.X, q.Y) > 128 {
				n++
			}
		}
		if n > 0 {
			c.note(`%s: %d vertices of %s under it bend with other bones too; to pin them to %s: {"op": "weights", "slot": %q, "bone": %q, "under": %q}`,
				sk.Slots[at].Name, n, s.Name, sk.Bones[bi].Name, s.Name, sk.Bones[bi].Name, sk.Slots[at].Name)
		}
	}
}

// insertSlot puts a slot at index at, renumbering slot references.
func insertSlot(sk *model.Skeleton, s *model.Slot, at int) {
	sk.Slots = append(sk.Slots, nil)
	copy(sk.Slots[at+1:], sk.Slots[at:])
	sk.Slots[at] = s
	n := len(sk.Slots)
	f := func(i int) int {
		if i >= at {
			return i + 1
		}
		return i
	}
	for _, a := range sk.Anims {
		for _, t := range a.Slots {
			t.Slot = f(t.Slot)
		}
		for _, t := range a.Deform {
			t.Slot = f(t.Slot)
		}
		// Draw order keys keep their order, with the new slot where the setup order has it.
		for k := range a.DrawOrder {
			if a.DrawOrder[k].Offsets == nil {
				continue
			}
			was := pose.ApplyDrawOrder(n-1, a.DrawOrder[k].Offsets)
			var want []int
			for _, oi := range was {
				if oi == at {
					want = append(want, at)
				}
				want = append(want, f(oi))
			}
			if at == n-1 {
				want = append(want, at)
			}
			a.DrawOrder[k].Offsets = offsetsFor(want)
		}
	}
}

type setPart struct {
	Slot  string  `json:"slot"`
	Bone  string  `json:"bone"`
	Show  *string `json:"show"`
	Color string  `json:"color"`
	Blend string  `json:"blend"`
}

func (o *setPart) apply(c *Ctx) error {
	sk := c.P.Sk
	si, err := c.slot(o.Slot)
	if err != nil {
		return err
	}
	s := sk.Slots[si]
	if o.Bone == "" && o.Show == nil && o.Color == "" && o.Blend == "" {
		return fmt.Errorf("nothing to change: give bone, show, color or blend")
	}
	if o.Bone != "" {
		bi, err := c.bone(o.Bone)
		if err != nil {
			return err
		}
		sp := setupPose(c)
		move := geom.Mul(sp.World[bi].Inverse(), sp.World[s.Bone])
		lin := geom.Affine{A: move.A, B: move.B, C: move.C, D: move.D}
		for _, a := range s.Attachments {
			switch {
			case a.Type == model.Region:
				moveRegion(a, move)
			case a.Weights == nil:
				for i := 0; i+1 < len(a.Vertices); i += 2 {
					v := move.Apply(geom.Vec{X: a.Vertices[i], Y: a.Vertices[i+1]})
					a.Vertices[i], a.Vertices[i+1] = geom.Round(v.X, 3), geom.Round(v.Y, 3)
				}
				c.turnDeform(si, a, s.Bone, lin)
			}
		}
		s.Bone = bi
	}
	if o.Show != nil {
		if *o.Show != "" {
			if _, err := c.attachment(si, *o.Show); err != nil {
				return err
			}
		}
		s.Attachment = *o.Show
	}
	if o.Color != "" {
		col, err := parseHex(o.Color)
		if err != nil {
			return err
		}
		s.Color = col
	}
	if o.Blend != "" {
		switch o.Blend {
		case "normal", "additive", "multiply", "screen":
			s.Blend = o.Blend
		default:
			return fmt.Errorf("blend: normal, additive, multiply or screen")
		}
	}
	return nil
}

func parseHex(h string) ([4]float64, error) {
	h = strings.TrimPrefix(h, "#")
	out := [4]float64{0, 0, 0, 1}
	if len(h) != 6 && len(h) != 8 {
		return out, fmt.Errorf("colour %q: RRGGBB or RRGGBBAA", h)
	}
	for i := 0; i < len(h); i += 2 {
		var v int
		if _, err := fmt.Sscanf(h[i:i+2], "%02x", &v); err != nil {
			return out, fmt.Errorf("colour %q: RRGGBB or RRGGBBAA", h)
		}
		out[i/2] = float64(v) / 255
	}
	return out, nil
}

// attachment returns the named attachment of a slot, or the one it shows.
func (c *Ctx) attachment(si int, name string) (*model.Attachment, error) {
	s := c.P.Sk.Slots[si]
	if name == "" {
		name = s.Attachment
		if name == "" {
			return nil, fmt.Errorf("slot %q shows nothing in the setup pose: name the attachment", s.Name)
		}
	}
	a := s.Find(name)
	if a == nil {
		var have []string
		for _, x := range s.Attachments {
			have = append(have, x.Name)
		}
		return nil, fmt.Errorf("slot %q has no attachment %q; it has %s", s.Name, name, strings.Join(have, ", "))
	}
	return a, nil
}

type meshOp struct {
	Slot       string   `json:"slot"`
	Attachment string   `json:"attachment"`
	Weights    []string `json:"weights"`
	Soft       float64  `json:"soft"`
	Spacing    float64  `json:"spacing"`
	Under      []string `json:"under"`
}

func (o *meshOp) apply(c *Ctx) error {
	sk := c.P.Sk
	si, err := c.slot(o.Slot)
	if err != nil {
		return err
	}
	a, err := c.attachment(si, o.Attachment)
	if err != nil {
		return err
	}
	weights := o.Weights
	if len(weights) == 0 {
		seen := map[int]bool{}
		for _, ws := range a.Weights {
			for _, w := range ws {
				seen[w.Bone] = true
			}
		}
		for i, b := range sk.Bones {
			if seen[i] {
				weights = append(weights, b.Name)
			}
		}
		if len(weights) == 0 {
			weights = []string{sk.Bones[sk.Slots[si].Bone].Name}
		}
	}
	sp := setupPose(c)
	pic, err := c.picture(sp, si, a)
	if err != nil {
		return err
	}
	covers, err := c.covers(sp, si, o.Under)
	if err != nil {
		return err
	}
	m, under, err := kit.MeshAttachment(sk, sp, pic.img, pic.worldOf, kit.Binding{Bone: sk.Bones[sk.Slots[si].Bone].Name, Weights: weights, Soft: o.Soft}, covers, o.Spacing)
	if err != nil {
		return err
	}
	m.Name, m.Path, m.Color = a.Name, a.Path, a.Color
	*a = *m
	c.dropDeform(si, a.Name)
	c.note("%s/%s: mesh of %d vertices, %d triangles, weighted to %s; %d vertices lie under rigid parts and follow them",
		o.Slot, a.Name, len(m.UVs)/2, len(m.Triangles)/3, strings.Join(weights, ", "), under)
	return nil
}

// dropDeform removes the deform keys of an attachment whose vertices were rebuilt.
func (c *Ctx) dropDeform(si int, name string) {
	for _, an := range c.P.Sk.Anims {
		var keep []*model.DeformTimeline
		for _, t := range an.Deform {
			if t.Slot == si && t.Attachment == name {
				c.note("animation %s: deform keys of %s/%s do not fit the new mesh and were removed", an.Name, c.P.Sk.Slots[si].Name, name)
				continue
			}
			keep = append(keep, t)
		}
		an.Deform = keep
	}
}

type deletePart struct {
	Slot       string `json:"slot"`
	Attachment string `json:"attachment"`
}

func (o *deletePart) apply(c *Ctx) error {
	sk := c.P.Sk
	si, err := c.slot(o.Slot)
	if err != nil {
		return err
	}
	s := sk.Slots[si]
	if o.Attachment != "" {
		if _, err := c.attachment(si, o.Attachment); err != nil {
			return err
		}
		var uses []string
		for _, a := range sk.Anims {
			for _, t := range a.Slots {
				for _, k := range t.Attachment {
					if t.Slot == si && k.Name == o.Attachment {
						uses = append(uses, fmt.Sprintf("%s at %gs", a.Name, k.Time))
					}
				}
			}
		}
		if len(uses) > 0 {
			return fmt.Errorf("keys show %s: %s; key another picture there first", o.Attachment, strings.Join(uses, ", "))
		}
		c.dropDeform(si, o.Attachment)
		var keep []*model.Attachment
		for _, a := range s.Attachments {
			if a.Name != o.Attachment {
				keep = append(keep, a)
			}
		}
		s.Attachments = keep
		if s.Attachment == o.Attachment {
			s.Attachment = ""
			c.note("%s shows nothing in the setup pose now", s.Name)
		}
		return nil
	}
	n := len(sk.Slots)
	for _, a := range sk.Anims {
		keys := 0
		var st []*model.SlotTimeline
		for _, t := range a.Slots {
			if t.Slot == si {
				keys += len(t.Attachment) + len(t.RGBA) + len(t.RGB) + len(t.Alpha)
				continue
			}
			if t.Slot > si {
				t.Slot--
			}
			st = append(st, t)
		}
		a.Slots = st
		var dt []*model.DeformTimeline
		for _, t := range a.Deform {
			if t.Slot == si {
				keys += len(t.Keys)
				continue
			}
			if t.Slot > si {
				t.Slot--
			}
			dt = append(dt, t)
		}
		a.Deform = dt
		for k := range a.DrawOrder {
			if a.DrawOrder[k].Offsets == nil {
				continue
			}
			var want []int
			for _, oi := range pose.ApplyDrawOrder(n, a.DrawOrder[k].Offsets) {
				if oi != si {
					want = append(want, oi-btoi(oi > si))
				}
			}
			a.DrawOrder[k].Offsets = offsetsFor(want)
		}
		switch {
		case keys == 1:
			c.note("animation %s: 1 key of %s was removed with it", a.Name, s.Name)
		case keys > 1:
			c.note("animation %s: %d keys of %s were removed with it", a.Name, keys, s.Name)
		}
	}
	sk.Slots = append(sk.Slots[:si], sk.Slots[si+1:]...)
	return nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

type weightsOp struct {
	Slot       string  `json:"slot"`
	Attachment string  `json:"attachment"`
	Bone       string  `json:"bone"`
	Area       []Pt    `json:"area"`
	Under      string  `json:"under"`
	Feather    float64 `json:"feather"`
}

func (o *weightsOp) apply(c *Ctx) error {
	sk := c.P.Sk
	si, err := c.slot(o.Slot)
	if err != nil {
		return err
	}
	a, err := c.attachment(si, o.Attachment)
	if err != nil {
		return err
	}
	if a.Type != model.Mesh {
		return fmt.Errorf("%s is not a mesh: make one with {\"op\": \"mesh\", \"slot\": %q}", a.Name, o.Slot)
	}
	bi, err := c.bone(o.Bone)
	if err != nil {
		return err
	}
	if (len(o.Area) > 0) == (o.Under != "") {
		return fmt.Errorf("give area (a polygon of canvas points) or under (a slot)")
	}
	if o.Feather < 0 {
		return fmt.Errorf("feather must not be negative")
	}
	sp := setupPose(c)
	var share func(w geom.Vec) float64 // 1 inside, fading to 0 over feather px outside
	if len(o.Area) > 0 {
		if len(o.Area) < 3 {
			return fmt.Errorf("area needs at least 3 points")
		}
		poly := make([]geom.Vec, len(o.Area))
		for i, p := range o.Area {
			poly[i] = c.world(p)
		}
		share = func(w geom.Vec) float64 {
			if inPolygon(w, poly) {
				return 1
			}
			if o.Feather == 0 {
				return 0
			}
			d := math.Inf(1)
			for i := range poly {
				d = math.Min(d, segDist(w, poly[i], poly[(i+1)%len(poly)]))
			}
			return math.Max(0, 1-d/o.Feather)
		}
	} else {
		ui, err := c.slot(o.Under)
		if err != nil {
			return err
		}
		ua, err := c.attachment(ui, "")
		if err != nil {
			return err
		}
		pic, err := c.picture(sp, ui, ua)
		if err != nil {
			return err
		}
		share = func(w geom.Vec) float64 {
			if pic.alphaAt(w) > 128 {
				return 1
			}
			return 0
		}
	}
	verts := sp.WorldVertices(si, a)
	ks := make([]float64, len(verts))
	n := 0
	for i, v := range verts {
		if ks[i] = share(v); ks[i] > 0 {
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("no vertex of %s/%s lies in the area", o.Slot, a.Name)
	}
	old := weightBones(sk, si, a)
	if a.Weights == nil { // an unweighted mesh becomes weighted to its slot's bone
		a.Weights = make([][]model.Weight, len(verts))
		for i := range verts {
			a.Weights[i] = []model.Weight{{Bone: sk.Slots[si].Bone, X: a.Vertices[2*i], Y: a.Vertices[2*i+1], W: 1}}
		}
		a.Vertices = nil
	}
	for i, k := range ks {
		if !(k > 0) {
			continue
		}
		var out []model.Weight
		found := false
		for _, w := range a.Weights[i] {
			w.W *= 1 - k
			if w.Bone == bi {
				w.W += k
				found = true
			}
			if w.W > 1e-6 {
				out = append(out, w)
			}
		}
		if !found {
			loc := sp.World[bi].Inverse().Apply(verts[i])
			out = append(out, model.Weight{Bone: bi, X: geom.Round(loc.X, 3), Y: geom.Round(loc.Y, 3), W: k})
		}
		sort.SliceStable(out, func(x, y int) bool { return out[x].Bone < out[y].Bone })
		sum, big := 0.0, 0
		for j := range out {
			out[j].W = geom.Round(out[j].W, 5)
			sum += out[j].W
			if out[j].W > out[big].W {
				big = j
			}
		}
		out[big].W = geom.Round(out[big].W+1-sum, 5)
		a.Weights[i] = out
	}
	c.remapDeform(si, a, old)
	c.note("%s/%s: %d of %d vertices now follow %s", o.Slot, a.Name, n, len(verts), o.Bone)
	return nil
}

func inPolygon(p geom.Vec, poly []geom.Vec) bool {
	in := false
	for i, j := 0, len(poly)-1; i < len(poly); j, i = i, i+1 {
		a, b := poly[i], poly[j]
		if (a.Y > p.Y) != (b.Y > p.Y) && p.X < (b.X-a.X)*(p.Y-a.Y)/(b.Y-a.Y)+a.X {
			in = !in
		}
	}
	return in
}

func segDist(p, a, b geom.Vec) float64 {
	d := b.Sub(a)
	l2 := d.Dot(d)
	if l2 == 0 {
		return p.Dist(a)
	}
	t := math.Max(0, math.Min(1, p.Sub(a).Dot(d)/l2))
	return p.Dist(a.Add(d.Scale(t)))
}

type ikOp struct {
	Name     string   `json:"name"`
	Bones    []string `json:"bones"`
	Target   string   `json:"target"`
	Bend     string   `json:"bend"`
	Mix      *float64 `json:"mix"`
	Softness *float64 `json:"softness"`
	Stretch  *bool    `json:"stretch"`
	Compress *bool    `json:"compress"`
}

func (o *ikOp) apply(c *Ctx) error {
	sk := c.P.Sk
	if o.Name == "" {
		return fmt.Errorf("name is needed")
	}
	// The pose before this constraint changes: the bend keeps it.
	free := setupPose(c)
	var k *model.IK
	if i := sk.IKIndex(o.Name); i >= 0 {
		k = sk.IK[i]
	} else {
		if len(o.Bones) == 0 || o.Target == "" {
			return fmt.Errorf("a new IK needs bones and target")
		}
		k = &model.IK{Name: o.Name, Mix: 1, BendPositive: true}
		sk.IK = append(sk.IK, k)
	}
	if len(o.Bones) > 0 {
		if len(o.Bones) > 2 {
			return fmt.Errorf("IK takes one or two bones")
		}
		k.Bones = nil
		for _, n := range o.Bones {
			b, err := c.bone(n)
			if err != nil {
				return err
			}
			k.Bones = append(k.Bones, b)
		}
		if len(k.Bones) == 2 && sk.Bones[k.Bones[1]].Parent != k.Bones[0] {
			return fmt.Errorf("%s is not a child of %s", o.Bones[1], o.Bones[0])
		}
	}
	if o.Target != "" {
		t, err := c.bone(o.Target)
		if err != nil {
			return err
		}
		k.Target = t
	}
	for _, b := range k.Bones {
		if k.Target == b || sk.IsDescendant(k.Target, b) {
			return fmt.Errorf("target %s hangs below the chain: give a target outside it (often a child of root)", sk.Bones[k.Target].Name)
		}
	}
	if o.Mix != nil {
		if *o.Mix < 0 || *o.Mix > 1 {
			return fmt.Errorf("mix is 0..1")
		}
		k.Mix = *o.Mix
	}
	if o.Softness != nil {
		if *o.Softness < 0 {
			return fmt.Errorf("softness must not be negative")
		}
		k.Softness = *o.Softness
	}
	if o.Stretch != nil {
		k.Stretch = *o.Stretch
	}
	if o.Compress != nil {
		k.Compress = *o.Compress
	}
	switch o.Bend {
	case "positive":
		k.BendPositive = true
	case "negative":
		k.BendPositive = false
	case "", "auto":
		if len(k.Bones) == 2 {
			want := free.World[k.Bones[1]].Origin()
			best, bd := true, math.Inf(1)
			for _, bp := range []bool{true, false} {
				k.BendPositive = bp
				if d := setupPose(c).World[k.Bones[1]].Origin().Dist(want); d < bd {
					best, bd = bp, d
				}
			}
			k.BendPositive = best
		}
	default:
		return fmt.Errorf("bend: auto, positive or negative")
	}
	// Say when the constraint moves the setup pose (its target is not at the chain's tip).
	after := setupPose(c)
	last := k.Bones[len(k.Bones)-1]
	tip := func(p *pose.Pose) geom.Vec { return p.World[last].Apply(geom.Vec{X: sk.Bones[last].Length}) }
	if d := tip(after).Dist(tip(free)); d > 1 {
		c.note("IK %s moves the setup pose: the tip of %s shifts %.1f px toward %s", k.Name, sk.Bones[last].Name, d, sk.Bones[k.Target].Name)
	}
	return nil
}

type deleteIK struct {
	Name string `json:"name"`
}

func (o *deleteIK) apply(c *Ctx) error {
	sk := c.P.Sk
	i := sk.IKIndex(o.Name)
	if i < 0 {
		return fmt.Errorf("no IK %q", o.Name)
	}
	sk.IK = append(sk.IK[:i], sk.IK[i+1:]...)
	for _, a := range sk.Anims {
		var keep []*model.IKTimeline
		for _, t := range a.IK {
			if t.IK == i {
				continue
			}
			if t.IK > i {
				t.IK--
			}
			keep = append(keep, t)
		}
		a.IK = keep
	}
	return nil
}

type drawOrder struct {
	Slot   string   `json:"slot"`
	Before string   `json:"before"`
	After  string   `json:"after"`
	Order  []string `json:"order"`
}

func (o *drawOrder) apply(c *Ctx) error {
	sk := c.P.Sk
	n := len(sk.Slots)
	var perm []int // new position -> old index
	if len(o.Order) > 0 {
		if o.Slot != "" || o.Before != "" || o.After != "" {
			return fmt.Errorf("give order alone, or slot with before or after")
		}
		if len(o.Order) != n {
			return fmt.Errorf("order lists %d slots; there are %d", len(o.Order), n)
		}
		seen := map[int]bool{}
		for _, name := range o.Order {
			i, err := c.slot(name)
			if err != nil {
				return err
			}
			if seen[i] {
				return fmt.Errorf("%s is listed twice", name)
			}
			seen[i] = true
			perm = append(perm, i)
		}
	} else {
		si, err := c.slot(o.Slot)
		if err != nil {
			return err
		}
		if (o.Before == "") == (o.After == "") {
			return fmt.Errorf("give before or after (one slot)")
		}
		ref, err := c.slot(o.Before + o.After)
		if err != nil {
			return err
		}
		if ref == si {
			return fmt.Errorf("a slot cannot go before or after itself")
		}
		for i := range n {
			if i == si {
				continue
			}
			if i == ref && o.Before != "" {
				perm = append(perm, si)
			}
			perm = append(perm, i)
			if i == ref && o.After != "" {
				perm = append(perm, si)
			}
		}
	}
	old := sk.Slots
	newIndex := make([]int, n)
	sk.Slots = make([]*model.Slot, n)
	for to, from := range perm {
		sk.Slots[to] = old[from]
		newIndex[from] = to
	}
	for _, a := range sk.Anims {
		for _, t := range a.Slots {
			t.Slot = newIndex[t.Slot]
		}
		for _, t := range a.Deform {
			t.Slot = newIndex[t.Slot]
		}
		// Keys hold offsets from the setup order: rebuild them so each key keeps its order.
		for k := range a.DrawOrder {
			if a.DrawOrder[k].Offsets == nil {
				continue
			}
			was := pose.ApplyDrawOrder(n, a.DrawOrder[k].Offsets) // position -> old index
			want := make([]int, n)
			for pos, oi := range was {
				want[pos] = newIndex[oi]
			}
			a.DrawOrder[k].Offsets = offsetsFor(want)
		}
	}
	return nil
}

// offsetsFor gives the draw order offsets that turn the setup order into order (position ->
// slot index). Spine's offsets list the slots that move: applying them puts each at its index
// plus its offset and fills the rest in setup order; listing every slot not in place is
// always valid.
func offsetsFor(order []int) []model.DrawOffset {
	out := []model.DrawOffset{}
	for pos, si := range order {
		if pos != si {
			out = append(out, model.DrawOffset{Slot: si, Offset: pos - si})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slot < out[j].Slot })
	return out
}

type feetOp struct {
	Bones *[]string `json:"bones"`
}

func (o *feetOp) apply(c *Ctx) error {
	if o.Bones == nil {
		return fmt.Errorf("bones is needed ([] for none)")
	}
	for _, b := range *o.Bones {
		if _, err := c.bone(b); err != nil {
			return err
		}
	}
	c.P.Meta.Feet = append([]string(nil), *o.Bones...)
	return nil
}

type gripOp struct {
	Hand   string `json:"hand"`
	Item   string `json:"item"`
	At     *Pt    `json:"at"`
	Remove bool   `json:"remove"`
}

func (o *gripOp) apply(c *Ctx) error {
	m := c.P.Meta
	if _, err := c.bone(o.Hand); err != nil {
		return err
	}
	if _, err := c.bone(o.Item); err != nil {
		return err
	}
	at := -1
	for i, g := range m.Grips {
		if g.Hand == o.Hand && g.Item == o.Item {
			at = i
		}
	}
	if o.Remove {
		if at < 0 {
			return fmt.Errorf("no grip of %s on %s", o.Hand, o.Item)
		}
		m.Grips = append(m.Grips[:at], m.Grips[at+1:]...)
		return nil
	}
	if o.At == nil {
		return fmt.Errorf("at (the grip point on the canvas) is needed")
	}
	g := project.Grip{Hand: o.Hand, Item: o.Item, Point: [2]float64{geom.Round(o.At[0], 2), geom.Round(o.At[1], 2)}}
	if at >= 0 {
		m.Grips[at] = g
	} else {
		m.Grips = append(m.Grips, g)
	}
	return nil
}

type allowOp struct {
	Check  string   `json:"check"`
	Where  string   `json:"where"`
	Anim   string   `json:"anim"`
	UpTo   *float64 `json:"up_to"`
	Why    string   `json:"why"`
	Remove bool     `json:"remove"`
}

func (o *allowOp) apply(c *Ctx) error {
	if !slices.Contains(project.Checks, o.Check) {
		return fmt.Errorf("check %q: one of %s", o.Check, strings.Join(project.Checks, ", "))
	}
	if o.Where == "" {
		return fmt.Errorf("where (the place, as the warning names it) is needed")
	}
	if o.UpTo != nil && *o.UpTo < 0 {
		return fmt.Errorf("up_to: %g is below 0", *o.UpTo)
	}
	if o.Anim != "" {
		if _, err := c.anim(o.Anim); err != nil && !o.Remove {
			return err
		}
	}
	m := c.P.Meta
	at := slices.IndexFunc(m.Allow, func(a project.Allowed) bool { return a.Check == o.Check && a.Where == o.Where && a.Anim == o.Anim })
	if o.Remove {
		if at < 0 {
			return fmt.Errorf("nothing is allowed for %s at %q%s", o.Check, o.Where, inAnim(o.Anim))
		}
		m.Allow = slices.Delete(m.Allow, at, at+1)
		return nil
	}
	if names, ok := c.places(o.Check, o.Where); !ok {
		hint := suggest(o.Where, names)
		if hint == "" {
			hint = `; give a finding's where as it stands: a bone, a slot, an IK, an event, or two of them ("arm / body")`
		}
		return fmt.Errorf("where: there is no %q%s", o.Where, hint)
	}
	a := project.Allowed{Check: o.Check, Where: o.Where, Anim: o.Anim, UpTo: o.UpTo, Why: o.Why}
	if at >= 0 {
		m.Allow[at] = a
	} else {
		m.Allow = append(m.Allow, a)
	}
	return nil
}

// places says whether a check can find something at a place: at something with a name, where two
// slots meet ("arm / body"), at a picture of a slot, at what a hand holds ("hand/sword") or, the
// contract, at a clip as a whole. It returns the names there are.
func (c *Ctx) places(check, where string) ([]string, bool) {
	sk := c.P.Sk
	var slots, names []string
	if check == "contract" {
		names = []string{project.AtClip, project.AtClipEnd, project.AtClipLoop, project.AtClipCell}
	}
	for _, s := range sk.Slots {
		slots = append(slots, s.Name)
		for _, a := range s.Attachments {
			names = append(names, s.Name+"/"+a.Name)
		}
	}
	names = append(names, slots...)
	for _, b := range sk.Bones {
		names = append(names, b.Name)
	}
	for _, k := range sk.IK {
		names = append(names, k.Name)
	}
	for _, e := range sk.Events {
		names = append(names, e.Name)
	}
	for _, g := range c.P.Meta.Grips {
		names = append(names, g.Hand+"/"+g.Item)
	}
	a, b, pair := strings.Cut(where, " / ")
	return names, slices.Contains(names, where) || pair && slices.Contains(slots, a) && slices.Contains(slots, b)
}

func inAnim(a string) string {
	if a == "" {
		return ""
	}
	return " in " + a
}
