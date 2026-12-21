// SPDX-License-Identifier: MIT OR Apache-2.0

package meshgen

import (
	"math"
	"testing"

	"github.com/smoreg/senor-huesos/internal/geom"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestStraightChain(t *testing.T) {
	// Upper arm along +X from 0 to 100, forearm from 100 to 200.
	bones := []WBone{
		{Origin: geom.Vec{X: 0}, Tip: geom.Vec{X: 100}, Parent: -1},
		{Origin: geom.Vec{X: 100}, Tip: geom.Vec{X: 200}, Parent: 0, Soft: 20},
	}
	cases := []struct {
		x, child float64
	}{{0, 0}, {79, 0}, {80, 0}, {100, 0.5}, {120, 1}, {190, 1}}
	for _, c := range cases {
		w := JointWeights(geom.Vec{X: c.x, Y: 7}, bones, 0)
		if !near(w[1], c.child) || !near(w[0]+w[1], 1) {
			t.Fatalf("x=%v: weights %v, want child %v", c.x, w, c.child)
		}
	}
}

func TestBentElbowUsesBisector(t *testing.T) {
	// Upper arm along +X to (100, 0), forearm turning 90 degrees down to (100, -100).
	bones := []WBone{
		{Origin: geom.Vec{}, Tip: geom.Vec{X: 100}, Parent: -1},
		{Origin: geom.Vec{X: 100}, Tip: geom.Vec{X: 100, Y: -100}, Parent: 0, Soft: 10},
	}
	j := JointOf(bones, 1)
	want := geom.Vec{X: 1, Y: -1}.Norm()
	if j.Normal.Dist(want) > 1e-9 {
		t.Fatalf("elbow normal %v, want the bisector %v", j.Normal, want)
	}
	// The outer corner of the elbow is on the line: half and half.
	w := JointWeights(geom.Vec{X: 110, Y: 10}, bones, 0)
	if !near(w[0], 0.5) {
		t.Fatalf("elbow corner weights %v", w)
	}
}

func TestShoulderOnTheSide(t *testing.T) {
	// Torso up from (0,0) to (0,100); an arm hangs down from (40, 90).
	bones := []WBone{
		{Origin: geom.Vec{}, Tip: geom.Vec{Y: 100}, Parent: -1},
		{Origin: geom.Vec{X: 40, Y: 90}, Tip: geom.Vec{X: 40, Y: 10}, Parent: 0, Soft: 10},
	}
	j := JointOf(bones, 1)
	if j.Normal.Dist(geom.Vec{Y: -1}) > 1e-9 {
		t.Fatalf("shoulder normal %v, want across the arm (0, -1)", j.Normal)
	}
	if w := JointWeights(geom.Vec{X: 40, Y: 120}, bones, 0); !near(w[0], 1) {
		t.Fatalf("above the shoulder: %v", w)
	}
	if w := JointWeights(geom.Vec{X: 40, Y: 50}, bones, 0); !near(w[1], 1) {
		t.Fatalf("down the arm: %v", w)
	}
}

func TestTwoLegs(t *testing.T) {
	// Pelvis up from (0,0); thighs down from (-30,0) and (30,0).
	bones := []WBone{
		{Origin: geom.Vec{}, Tip: geom.Vec{Y: 30}, Parent: -1},
		{Origin: geom.Vec{X: -30}, Tip: geom.Vec{X: -30, Y: -100}, Parent: 0, Soft: 10},
		{Origin: geom.Vec{X: 30}, Tip: geom.Vec{X: 30, Y: -100}, Parent: 0, Soft: 10},
	}
	w := JointWeights(geom.Vec{X: -30, Y: -50}, bones, 8)
	if w[1] < 0.99 {
		t.Fatalf("left thigh: %v", w)
	}
	w = JointWeights(geom.Vec{X: 0, Y: -50}, bones, 8) // between the legs: split evenly
	if !near(w[1], w[2]) || !near(w[0]+w[1]+w[2], 1) {
		t.Fatalf("between the legs: %v", w)
	}
	w = JointWeights(geom.Vec{X: 0, Y: 20}, bones, 8)
	if !near(w[0], 1) {
		t.Fatalf("above the hips: %v", w)
	}
}

func TestPrune(t *testing.T) {
	w := Prune([]float64{0.5, 0.3, 0.1, 0.06, 0.04}, 3, 0.01)
	if w[3] != 0 || w[4] != 0 || !near(w[0]+w[1]+w[2], 1) || !near(w[0], 0.5/0.9) {
		t.Fatalf("pruned %v", w)
	}
}
