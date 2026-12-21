// SPDX-License-Identifier: MIT OR Apache-2.0

// Package model is the skeleton: bones, slots with their attachments, IK constraints, events and
// animations. It follows the skeleton JSON format closely; only what huesos needs is kept.
package model

import (
	"fmt"
	"path/filepath"
	"sort"

	"github.com/smoreg/senor-huesos/internal/geom"
)

// Inherit modes of a bone (how much of its parent's transform it takes).
const (
	InheritNormal                 = "normal"
	InheritOnlyTranslation        = "onlyTranslation"
	InheritNoRotationOrReflection = "noRotationOrReflection"
	InheritNoScale                = "noScale"
	InheritNoScaleOrReflection    = "noScaleOrReflection"
)

// ValidInherit reports whether s is an inherit mode.
func ValidInherit(s string) bool {
	switch s {
	case InheritNormal, InheritOnlyTranslation, InheritNoRotationOrReflection, InheritNoScale, InheritNoScaleOrReflection:
		return true
	}
	return false
}

// Bone is a bone with its setup pose relative to its parent (Y up, degrees).
type Bone struct {
	Name                                           string
	Parent                                         int // -1 for a root bone
	Length                                         float64
	X, Y, Rotation, ScaleX, ScaleY, ShearX, ShearY float64
	Inherit                                        string
	Color                                          string // optional RRGGBBAA, editor colour
}

// Slot holds attachments on a bone; one of them is shown at a time.
type Slot struct {
	Name        string
	Bone        int
	Attachment  string // shown in the setup pose; "" = none
	Color       [4]float64
	Blend       string // "normal", "additive", "multiply" or "screen"
	Attachments []*Attachment
}

// Find returns the attachment of this slot with the given name, or nil.
func (s *Slot) Find(name string) *Attachment {
	for _, a := range s.Attachments {
		if a.Name == name {
			return a
		}
	}
	return nil
}

// Attachment types.
const (
	Region = "region"
	Mesh   = "mesh"
)

// Attachment is a picture on a slot: a region (a rectangle) or a mesh.
type Attachment struct {
	Name  string
	Type  string
	Path  string // image name without extension; "" means Name
	Color [4]float64

	// Region: placement relative to the slot's bone, and size in pixels.
	X, Y, Rotation, ScaleX, ScaleY float64
	Width, Height                  float64

	// Mesh: UVs (0..1, v down), triangles (vertex indices) and either unweighted vertices
	// (x, y pairs in the slot bone's space) or weights per vertex. The first Hull vertices
	// outline the mesh. Width and Height are the image size.
	UVs       []float64
	Triangles []int
	Vertices  []float64
	Weights   [][]Weight
	Hull      int
	Edges     []int
}

// Weight binds a vertex to a bone: its position in that bone's space and its share.
type Weight struct {
	Bone int
	X, Y float64
	W    float64
}

// Image is the name of the picture the attachment shows.
func (a *Attachment) Image() string {
	if a.Path != "" {
		return a.Path
	}
	return a.Name
}

// VertexCount is the number of mesh vertices (4 for a region).
func (a *Attachment) VertexCount() int {
	if a.Type == Region {
		return 4
	}
	return len(a.UVs) / 2
}

// DeformLength is the number of floats a deform key covers: an x, y pair per vertex, or per
// bone weight for a weighted mesh.
func (a *Attachment) DeformLength() int {
	if a.Weights != nil {
		n := 0
		for _, v := range a.Weights {
			n += 2 * len(v)
		}
		return n
	}
	return len(a.Vertices)
}

// IK is an inverse kinematics constraint on one or two bones.
type IK struct {
	Name                                     string
	Bones                                    []int
	Target                                   int
	Mix, Softness                            float64
	BendPositive, Compress, Stretch, Uniform bool
}

// EventDef is an event's definition with its default values.
type EventDef struct {
	Name   string
	Int    int
	Float  float64
	String string
}

// Skeleton is the whole rig.
type Skeleton struct {
	FPS    float64 // dopesheet frame rate (header "fps"), 30 when absent
	Images string  // header "images", relative path of the images folder
	Bones  []*Bone
	Slots  []*Slot
	IK     []*IK
	Events []*EventDef
	Anims  []*Animation
}

// New returns an empty skeleton with a root bone.
func New() *Skeleton {
	return &Skeleton{FPS: 30, Images: "./images/", Bones: []*Bone{{Name: "root", Parent: -1, ScaleX: 1, ScaleY: 1, Inherit: InheritNormal}}}
}

// BoneIndex returns the index of the named bone or -1.
func (s *Skeleton) BoneIndex(name string) int {
	for i, b := range s.Bones {
		if b.Name == name {
			return i
		}
	}
	return -1
}

// SlotIndex returns the index of the named slot or -1.
func (s *Skeleton) SlotIndex(name string) int {
	for i, sl := range s.Slots {
		if sl.Name == name {
			return i
		}
	}
	return -1
}

// IKIndex returns the index of the named IK constraint or -1.
func (s *Skeleton) IKIndex(name string) int {
	for i, c := range s.IK {
		if c.Name == name {
			return i
		}
	}
	return -1
}

// Anim returns the named animation or nil.
func (s *Skeleton) Anim(name string) *Animation {
	for _, a := range s.Anims {
		if a.Name == name {
			return a
		}
	}
	return nil
}

// Event returns the named event definition or nil.
func (s *Skeleton) Event(name string) *EventDef {
	for _, e := range s.Events {
		if e.Name == name {
			return e
		}
	}
	return nil
}

// Children returns the indices of the bones whose parent is b.
func (s *Skeleton) Children(b int) []int {
	var out []int
	for i, x := range s.Bones {
		if x.Parent == b {
			out = append(out, i)
		}
	}
	return out
}

// IsDescendant reports whether bone d is b or below b.
func (s *Skeleton) IsDescendant(d, b int) bool {
	for d >= 0 {
		if d == b {
			return true
		}
		d = s.Bones[d].Parent
	}
	return false
}

// What a rig may hold. Numbers beyond these are a mistake that nothing could draw or check.
const (
	MaxNumber = geom.MaxNumber // px, degrees, scale

	MaxTime   = 3600  // seconds
	MaxFPS    = 1000  // frames a second
	MaxFrames = 20000 // frames of one animation
)

// Validate checks references, ordering and the range of numbers. Parents must come before their
// children.
func (s *Skeleton) Validate() error {
	if !(s.FPS >= 0 && s.FPS <= MaxFPS) {
		return fmt.Errorf("fps %g: give up to %d frames a second", s.FPS, MaxFPS)
	}
	names := map[string]bool{}
	for i, b := range s.Bones {
		if b.Name == "" {
			return fmt.Errorf("bone %d has no name", i)
		}
		if !geom.Sane(b.Length, b.X, b.Y, b.Rotation, b.ScaleX, b.ScaleY, b.ShearX, b.ShearY) {
			return fmt.Errorf("bone %q: a number in it is past %g", b.Name, float64(MaxNumber))
		}
		if names[b.Name] {
			return fmt.Errorf("two bones are named %q", b.Name)
		}
		names[b.Name] = true
		if b.Parent >= i || (b.Parent < 0 && b.Parent != -1) {
			return fmt.Errorf("bone %q: its parent must come before it", b.Name)
		}
		if !ValidInherit(b.Inherit) {
			return fmt.Errorf("bone %q: unknown inherit mode %q", b.Name, b.Inherit)
		}
	}
	slots := map[string]bool{}
	for _, sl := range s.Slots {
		if slots[sl.Name] {
			return fmt.Errorf("two slots are named %q", sl.Name)
		}
		slots[sl.Name] = true
		if sl.Bone < 0 || sl.Bone >= len(s.Bones) {
			return fmt.Errorf("slot %q: bad bone", sl.Name)
		}
		if sl.Attachment != "" && sl.Find(sl.Attachment) == nil {
			return fmt.Errorf("slot %q shows %q, which it does not have", sl.Name, sl.Attachment)
		}
		seen := map[string]bool{}
		for _, a := range sl.Attachments {
			if seen[a.Name] {
				return fmt.Errorf("slot %q has two attachments named %q", sl.Name, a.Name)
			}
			seen[a.Name] = true
			if err := a.validate(len(s.Bones)); err != nil {
				return fmt.Errorf("slot %q, attachment %q: %w", sl.Name, a.Name, err)
			}
		}
	}
	for _, c := range s.IK {
		if len(c.Bones) < 1 || len(c.Bones) > 2 {
			return fmt.Errorf("IK %q needs one or two bones", c.Name)
		}
		if !geom.Sane(c.Mix, c.Softness) {
			return fmt.Errorf("IK %q: a number in it is past %g", c.Name, float64(MaxNumber))
		}
		for _, b := range c.Bones {
			if b < 0 || b >= len(s.Bones) {
				return fmt.Errorf("IK %q: bad bone", c.Name)
			}
		}
		if len(c.Bones) == 2 && s.Bones[c.Bones[1]].Parent != c.Bones[0] {
			return fmt.Errorf("IK %q: the second bone must be a child of the first", c.Name)
		}
		if c.Target < 0 || c.Target >= len(s.Bones) {
			return fmt.Errorf("IK %q: bad target", c.Name)
		}
		for _, b := range c.Bones {
			if s.IsDescendant(c.Target, b) {
				return fmt.Errorf("IK %q: the target must not be below the chain", c.Name)
			}
		}
	}
	for _, a := range s.Anims {
		if err := a.validate(s); err != nil {
			return fmt.Errorf("animation %q: %w", a.Name, err)
		}
	}
	return nil
}

func (a *Attachment) validate(bones int) error {
	if !filepath.IsLocal(filepath.FromSlash(a.Image())) {
		return fmt.Errorf("its image name %q leads outside the images folder", a.Image())
	}
	if !geom.Sane(a.X, a.Y, a.Rotation, a.ScaleX, a.ScaleY, a.Width, a.Height) || !geom.Sane(a.UVs...) || !geom.Sane(a.Vertices...) {
		return fmt.Errorf("a number in it is past %g", float64(MaxNumber))
	}
	switch a.Type {
	case Region:
		if a.Width <= 0 || a.Height <= 0 {
			return fmt.Errorf("region without a size")
		}
	case Mesh:
		n := len(a.UVs) / 2
		if len(a.UVs)%2 != 0 || n < 3 {
			return fmt.Errorf("mesh needs at least 3 vertices")
		}
		if a.Weights != nil {
			if len(a.Weights) != n {
				return fmt.Errorf("mesh has %d UV pairs but %d weighted vertices", n, len(a.Weights))
			}
			for i, v := range a.Weights {
				if len(v) == 0 {
					return fmt.Errorf("vertex %d has no weights", i)
				}
				sum := 0.0
				for _, w := range v {
					if w.Bone < 0 || w.Bone >= bones {
						return fmt.Errorf("vertex %d: bad bone", i)
					}
					if !geom.Sane(w.X, w.Y, w.W) {
						return fmt.Errorf("vertex %d: a number in it is past %g", i, float64(MaxNumber))
					}
					sum += w.W
				}
				if !(sum >= 0.999 && sum <= 1.001) {
					return fmt.Errorf("vertex %d: weights add up to %.4f, not 1", i, sum)
				}
			}
		} else if len(a.Vertices) != 2*n {
			return fmt.Errorf("mesh has %d UV pairs but %d vertex values", n, len(a.Vertices))
		}
		if len(a.Triangles)%3 != 0 || len(a.Triangles) == 0 {
			return fmt.Errorf("mesh triangles are not in threes")
		}
		for _, t := range a.Triangles {
			if t < 0 || t >= n {
				return fmt.Errorf("triangle index %d out of range", t)
			}
		}
		if a.Hull < 0 || a.Hull > n {
			return fmt.Errorf("bad hull count %d", a.Hull)
		}
	default:
		return fmt.Errorf("unsupported attachment type %q", a.Type)
	}
	return nil
}

// SortedNames returns the keys of a map in order, for stable output.
func SortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func errf(format string, a ...any) error { return fmt.Errorf(format, a...) }
