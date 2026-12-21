// SPDX-License-Identifier: MIT OR Apache-2.0

package geom

import (
	"encoding/json"
	"math"
	"testing"
)

// Coordinates turn into whole pixels without overflow, however far they are.
func TestWholePixels(t *testing.T) {
	for _, c := range []struct {
		v           float64
		floor, ceil int
	}{
		{1.2, 1, 2}, {-1.2, -2, -1}, {3, 3, 3}, {-0.5, -1, 0},
		{1e300, far, far}, {-1e300, -far, -far}, {math.Inf(1), far, far}, {math.Inf(-1), -far, -far}, {math.NaN(), -far, -far},
	} {
		if f, u := Floor(c.v), Ceil(c.v); f != c.floor || u != c.ceil {
			t.Errorf("%g: floor %d, ceil %d, want %d, %d", c.v, f, u, c.floor, c.ceil)
		}
	}
}

func TestInverse(t *testing.T) {
	for _, tr := range []Transform{
		{X: 3, Y: -7, Rotation: 33, ScaleX: 1.5, ScaleY: 0.5, ShearX: 10},
		{Rotation: 200, ScaleX: -1, ScaleY: 1},
	} {
		m := tr.ToAffine()
		p := Vec{X: 12.5, Y: -4}
		if d := m.Inverse().Apply(m.Apply(p)).Dist(p); d > 1e-9 {
			t.Errorf("%+v: a point comes back %g off", tr, d)
		}
		if d := Mul(m, m.Inverse()).Apply(p).Dist(p); d > 1e-9 {
			t.Errorf("%+v: M·M⁻¹ moves a point by %g", tr, d)
		}
	}
}

// A matrix taken apart and put together again is the same matrix.
func TestDecompose(t *testing.T) {
	for _, tr := range []Transform{
		{X: 1, Y: 2, Rotation: 30, ScaleX: 2, ScaleY: 0.5},
		{Rotation: -170, ScaleX: 1, ScaleY: -1},
		{Rotation: 45, ScaleX: 1, ScaleY: 1, ShearY: 20},
	} {
		m := tr.ToAffine()
		n := m.Decompose().ToAffine()
		for _, d := range []float64{m.A - n.A, m.B - n.B, m.C - n.C, m.D - n.D, m.TX - n.TX, m.TY - n.TY} {
			if math.Abs(d) > 1e-9 {
				t.Fatalf("%+v: %+v became %+v", tr, m, n)
			}
		}
	}
}

func TestWrapDeg(t *testing.T) {
	for in, want := range map[float64]float64{0: 0, 190: -170, -190: 170, 720: 0, 365: 5, -365: -5} {
		if got := WrapDeg(in); math.Abs(got-want) > 1e-9 {
			t.Errorf("WrapDeg(%g) = %g, want %g", in, got, want)
		}
	}
}

func TestRound(t *testing.T) {
	if r := Round(-0.001, 2); r != 0 || math.Signbit(r) {
		t.Errorf("Round(-0.001, 2) = %g: no negative zero", r)
	}
	if r := Round(1.005001, 2); r != 1.01 {
		t.Errorf("Round(1.005001, 2) = %g", r)
	}
}

// A point is two numbers: one or three are an error, not a point with a nought in it.
func TestPair(t *testing.T) {
	var p Pair
	if err := json.Unmarshal([]byte(`[3, -4.5]`), &p); err != nil || p != (Pair{3, -4.5}) {
		t.Fatalf("%v, %v", p, err)
	}
	for _, bad := range []string{`[3]`, `[1, 2, 3]`, `[]`, `null`, `5`, `"x"`, `[1, "y"]`, `{"x": 1}`, `[1, 1e300]`} {
		if err := json.Unmarshal([]byte(bad), &p); err == nil {
			t.Errorf("%s became %v", bad, p)
		}
	}
}
