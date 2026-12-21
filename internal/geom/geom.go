// SPDX-License-Identifier: MIT OR Apache-2.0
// Derived from Rigby2D (MIT OR Apache-2.0), src/core/math.js.

// Package geom holds the 2D math: points, affine matrices and local bone transforms.
//
// Skeleton space is Y up with rotations in degrees, counter-clockwise, as in the skeleton JSON
// format. Canvas space (the pixels of a picture) is Y down; conversions take a root point.
package geom

import (
	"encoding/json"
	"fmt"
	"math"
)

// Deg converts degrees to radians.
const Deg = math.Pi / 180

// Vec is a 2D point or vector.
type Vec struct{ X, Y float64 }

func (a Vec) Add(b Vec) Vec             { return Vec{a.X + b.X, a.Y + b.Y} }
func (a Vec) Sub(b Vec) Vec             { return Vec{a.X - b.X, a.Y - b.Y} }
func (a Vec) Scale(k float64) Vec       { return Vec{a.X * k, a.Y * k} }
func (a Vec) Dot(b Vec) float64         { return a.X*b.X + a.Y*b.Y }
func (a Vec) Cross(b Vec) float64       { return a.X*b.Y - a.Y*b.X }
func (a Vec) Len() float64              { return math.Hypot(a.X, a.Y) }
func (a Vec) Dist(b Vec) float64        { return math.Hypot(a.X-b.X, a.Y-b.Y) }
func (a Vec) Lerp(b Vec, t float64) Vec { return Vec{a.X + (b.X-a.X)*t, a.Y + (b.Y-a.Y)*t} }

// Angle is the direction of the vector in degrees (atan2), in (-180, 180].
func (a Vec) Angle() float64 { return math.Atan2(a.Y, a.X) / Deg }

// Norm returns the unit vector, or the zero vector for a zero vector.
func (a Vec) Norm() Vec {
	l := a.Len()
	if l < 1e-12 {
		return Vec{}
	}
	return Vec{a.X / l, a.Y / l}
}

// WrapDeg wraps an angle in degrees to (-180, 180].
func WrapDeg(d float64) float64 {
	d = math.Mod(math.Mod(d+180, 360)+360, 360) - 180
	if d == -180 {
		return 180
	}
	return d
}

// Transform is a local transform: translation, rotation (degrees), scale and shear (degrees).
type Transform struct {
	X, Y, Rotation, ScaleX, ScaleY, ShearX, ShearY float64
}

// Identity is the transform that changes nothing.
func Identity() Transform { return Transform{ScaleX: 1, ScaleY: 1} }

// Affine maps (x, y) to (A*x + C*y + TX, B*x + D*y + TY).
type Affine struct{ A, B, C, D, TX, TY float64 }

// IdentityAffine is the identity matrix.
func IdentityAffine() Affine { return Affine{A: 1, D: 1} }

// ToAffine: the X axis points along rotation + shearX, the Y axis along rotation + 90 + shearY.
func (t Transform) ToAffine() Affine {
	rx := (t.Rotation + t.ShearX) * Deg
	ry := (t.Rotation + 90 + t.ShearY) * Deg
	return Affine{math.Cos(rx) * t.ScaleX, math.Sin(rx) * t.ScaleX, math.Cos(ry) * t.ScaleY, math.Sin(ry) * t.ScaleY, t.X, t.Y}
}

// Mul returns l * r: r is applied first, then l.
func Mul(l, r Affine) Affine {
	return Affine{
		l.A*r.A + l.C*r.B,
		l.B*r.A + l.D*r.B,
		l.A*r.C + l.C*r.D,
		l.B*r.C + l.D*r.D,
		l.A*r.TX + l.C*r.TY + l.TX,
		l.B*r.TX + l.D*r.TY + l.TY,
	}
}

// Det is the determinant of the linear part.
func (m Affine) Det() float64 { return m.A*m.D - m.B*m.C }

// Inverse returns the inverse matrix (identity for a singular one).
func (m Affine) Inverse() Affine {
	det := m.Det()
	if math.Abs(det) < 1e-12 {
		return IdentityAffine()
	}
	inv := 1 / det
	a, b, c, d := m.D*inv, -m.B*inv, -m.C*inv, m.A*inv
	return Affine{a, b, c, d, -(a*m.TX + c*m.TY), -(b*m.TX + d*m.TY)}
}

// Apply maps a point.
func (m Affine) Apply(p Vec) Vec { return Vec{m.A*p.X + m.C*p.Y + m.TX, m.B*p.X + m.D*p.Y + m.TY} }

// ApplyVector maps a direction (no translation).
func (m Affine) ApplyVector(v Vec) Vec { return Vec{m.A*v.X + m.C*v.Y, m.B*v.X + m.D*v.Y} }

// Origin is where the matrix maps (0, 0).
func (m Affine) Origin() Vec { return Vec{m.TX, m.TY} }

// Rotation is the world rotation of the X axis, in degrees.
func (m Affine) Rotation() float64 { return math.Atan2(m.B, m.A) / Deg }

// ScaleX is the length of the X axis.
func (m Affine) ScaleX() float64 { return math.Hypot(m.A, m.B) }

// Decompose splits the matrix into translation, rotation, scale and Y shear (shear X is 0).
// Reflection is expressed as a negative Y scale.
func (m Affine) Decompose() Transform {
	sx := math.Hypot(m.A, m.B)
	if sx < 1e-12 {
		return Transform{X: m.TX, Y: m.TY}
	}
	rot := m.Rotation()
	sy := math.Hypot(m.C, m.D)
	if m.Det() < 0 {
		sy = -sy
	}
	yAngle := rot + 90
	if sy != 0 {
		yAngle = math.Atan2(m.D/sy, m.C/sy) / Deg
	}
	shy := WrapDeg(yAngle - rot - 90)
	if math.Abs(shy) < 1e-9 {
		shy = 0
	}
	return Transform{X: m.TX, Y: m.TY, Rotation: rot, ScaleX: sx, ScaleY: sy, ShearY: shy}
}

// Canvas converts between canvas pixels (Y down) and skeleton space (Y up) around a root point:
// the root is skeleton (0, 0).
type Canvas struct{ Root Vec }

// ToWorld converts a canvas point to skeleton space.
func (c Canvas) ToWorld(p Vec) Vec { return Vec{p.X - c.Root.X, c.Root.Y - p.Y} }

// ToCanvas converts a skeleton point to canvas pixels.
func (c Canvas) ToCanvas(p Vec) Vec { return Vec{p.X + c.Root.X, c.Root.Y - p.Y} }

// MaxNumber is the largest number a rig may hold: px, degrees or a scale. One beyond it is a
// mistake that nothing could draw or check.
const MaxNumber = 1e6

// Sane tells whether numbers are such as a rig may hold.
func Sane(vs ...float64) bool {
	for _, v := range vs {
		if !(math.Abs(v) <= MaxNumber) { // this way a NaN is caught, too
			return false
		}
	}
	return true
}

// Pair is two numbers as JSON has them, a point [x, y] or a size [w, h]. A plain array would take
// one number or three without a word.
type Pair [2]float64

// UnmarshalJSON reads exactly two sane numbers.
func (p *Pair) UnmarshalJSON(b []byte) error {
	var v []float64
	if err := json.Unmarshal(b, &v); err != nil || len(v) != 2 {
		return fmt.Errorf("%.60s is not two numbers, like [12, 34]", b)
	}
	if !Sane(v...) {
		return fmt.Errorf("%.60s: a number in it is past %g", b, float64(MaxNumber))
	}
	*p = Pair(v)
	return nil
}

// far is a pixel no picture has.
const far = 1 << 30

// Floor rounds a coordinate down to a whole pixel. One too far for any picture, or not a number,
// becomes a far pixel: cut to the size of a picture it is as good, and no int overflows.
func Floor(v float64) int { return pixel(math.Floor(v)) }

// Ceil rounds a coordinate up to a whole pixel, as Floor does down.
func Ceil(v float64) int { return pixel(math.Ceil(v)) }

func pixel(v float64) int {
	switch {
	case v >= far:
		return far
	case v > -far:
		return int(v)
	}
	return -far // not a number, too
}

// Round rounds to the given number of decimals.
func Round(v float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	r := math.Round(v*p) / p
	if r == 0 {
		return 0 // no negative zero
	}
	return r
}
