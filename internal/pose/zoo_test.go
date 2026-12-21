// SPDX-License-Identifier: MIT OR Apache-2.0

package pose_test

import (
	"github.com/smoreg/senor-huesos/internal/model"
)

func bone(sk *model.Skeleton, name, parent string, length, x, y, rot float64) *model.Bone {
	b := &model.Bone{Name: name, Parent: sk.BoneIndex(parent), Length: length, X: x, Y: y, Rotation: rot, ScaleX: 1, ScaleY: 1, Inherit: model.InheritNormal}
	if parent == "" {
		b.Parent = -1
	}
	sk.Bones = append(sk.Bones, b)
	return b
}

func white() [4]float64 { return [4]float64{1, 1, 1, 1} }

func key(t float64, c model.Curve, v ...float64) model.Key { return model.Key{Time: t, V: v, Curve: c} }

func bez(b ...[4]float64) model.Curve { return model.Curve{Kind: model.Bezier, B: b} }

// gridMesh returns a cols x rows grid mesh of w x h centred on (cx, cy): UVs, vertices and
// triangles, hull = outline vertex count is not tracked (0).
func gridMesh(cols, rows int, cx, cy, w, h float64) (uvs, verts []float64, tris []int) {
	for r := 0; r <= rows; r++ {
		for c := 0; c <= cols; c++ {
			u, v := float64(c)/float64(cols), float64(r)/float64(rows)
			uvs = append(uvs, u, v)
			verts = append(verts, cx-w/2+u*w, cy+h/2-v*h)
		}
	}
	idx := func(c, r int) int { return r*(cols+1) + c }
	for r := range rows {
		for c := range cols {
			tris = append(tris, idx(c, r), idx(c+1, r), idx(c+1, r+1), idx(c+1, r+1), idx(c, r+1), idx(c, r))
		}
	}
	return
}

// zoo is a synthetic skeleton exercising every feature huesos evaluates.
func zoo() *model.Skeleton {
	sk := model.New()
	sk.Bones[0].Y = 5
	bone(sk, "hip", "root", 40, 10, 50, 90)
	sp := bone(sk, "spine", "hip", 60, 40, 0, 5)
	sp.ScaleX, sp.ShearY = 1.2, 10
	h := bone(sk, "head", "spine", 20, 60, 0, -15)
	h.Inherit = model.InheritNoRotationOrReflection
	hat := bone(sk, "hat", "head", 10, 20, 0, 30)
	hat.Inherit = model.InheritOnlyTranslation
	tail := bone(sk, "tail", "hip", 30, -5, 3, 160)
	tail.Inherit = model.InheritNoScale
	tail2 := bone(sk, "tail2", "tail", 20, 30, 0, 20)
	tail2.Inherit = model.InheritNoScaleOrReflection
	m := bone(sk, "mirror", "root", 0, -50, 60, 0)
	m.ScaleX = -1
	bone(sk, "upper", "mirror", 30, 0, 0, -60)
	bone(sk, "lower", "upper", 30, 30, 0, 40)
	bone(sk, "hand_t", "root", 0, -100, 40, 0)
	bone(sk, "leg_up", "hip", 40, 0, 0, 180)
	bone(sk, "leg_lo", "leg_up", 40, 40, 0, 10)
	bone(sk, "foot_t", "root", 0, 30, -10, 0)
	bone(sk, "one", "root", 25, 60, 20, 0)
	bone(sk, "one_t", "root", 0, 120, 30, 0)

	b := sk.BoneIndex
	sk.IK = []*model.IK{
		{Name: "leg", Bones: []int{b("leg_up"), b("leg_lo")}, Target: b("foot_t"), Mix: 1, Softness: 5, BendPositive: false},
		{Name: "arm", Bones: []int{b("upper"), b("lower")}, Target: b("hand_t"), Mix: 0.8, BendPositive: true, Stretch: true},
		{Name: "one", Bones: []int{b("one")}, Target: b("one_t"), Mix: 1, BendPositive: true, Compress: true, Stretch: true, Uniform: true},
	}

	headImg := &model.Attachment{Name: "head", Type: model.Region, Color: white(), X: 10, Y: 2, Rotation: 12, ScaleX: 1.1, ScaleY: 0.9, Width: 24, Height: 30}
	headAlt := &model.Attachment{Name: "head_alt", Type: model.Region, Color: [4]float64{1, 0.5, 0.5, 1}, X: 8, Width: 20, Height: 20}
	hatImg := &model.Attachment{Name: "hat", Path: "hats/hat_red", Type: model.Region, Color: white(), Width: 16, Height: 8}

	uvs, verts, tris := gridMesh(4, 2, 30, 0, 60, 16)
	body := &model.Attachment{Name: "body", Type: model.Mesh, Color: white(), UVs: uvs, Vertices: verts, Triangles: tris, Width: 60, Height: 16}

	// Weighted leg: vertices in leg_up space, blended with leg_lo along the length.
	luvs, lverts, ltris := gridMesh(4, 1, 40, 0, 80, 10)
	leg := &model.Attachment{Name: "leg", Type: model.Mesh, Color: white(), UVs: luvs, Triangles: ltris, Width: 80, Height: 10}
	for i := 0; i+1 < len(lverts); i += 2 {
		x, y := lverts[i], lverts[i+1]
		w := x / 80 // 0 at the hip, 1 at the foot
		var ws []model.Weight
		if w < 1 {
			ws = append(ws, model.Weight{Bone: b("leg_up"), X: x, Y: y, W: 1 - w})
		}
		if w > 0 {
			// leg_lo starts at x = 40 along leg_up, rotated by 10 degrees: express (x, y) in it.
			ws = append(ws, model.Weight{Bone: b("leg_lo"), X: x - 40, Y: y + 2, W: w})
		}
		leg.Weights = append(leg.Weights, ws)
	}

	sk.Slots = []*model.Slot{
		{Name: "leg", Bone: b("leg_up"), Attachment: "leg", Color: white(), Blend: "normal", Attachments: []*model.Attachment{leg}},
		{Name: "body", Bone: b("spine"), Attachment: "body", Color: [4]float64{0.9, 0.8, 0.7, 1}, Blend: "normal", Attachments: []*model.Attachment{body}},
		{Name: "head", Bone: b("head"), Attachment: "head", Color: white(), Blend: "normal", Attachments: []*model.Attachment{headImg, headAlt}},
		{Name: "hat", Bone: b("hat"), Attachment: "hat", Color: white(), Blend: "additive", Attachments: []*model.Attachment{hatImg}},
	}
	sk.Events = []*model.EventDef{{Name: "hit", Int: 3}, {Name: "step", String: "left"}}

	walk := &model.Animation{Name: "walk"}
	tl := walk.BoneTimeline(b("hip"), true)
	tl.Ch[model.ChRotate] = []model.Key{key(0, bez([4]float64{0.25, 0.1, 0.25, 1}), 0), key(0.4, model.CurveLinear, 25), key(1, model.CurveStepped, -10), key(1.2, model.CurveLinear, 5)}
	tl.Ch[model.ChTranslate] = []model.Key{key(0.1, bez([4]float64{0.3, 0, 0.7, 1}, [4]float64{0.1, 0.5, 0.2, 0.9}), 0, 0), key(0.9, model.CurveLinear, 20, -8)}
	tl = walk.BoneTimeline(b("spine"), true)
	tl.Ch[model.ChScale] = []model.Key{key(0, model.CurveStepped, 1, 1), key(0.5, model.CurveLinear, 1.3, 0.8), key(1.2, model.CurveLinear, 0.9, 1.1)}
	tl.Ch[model.ChShear] = []model.Key{key(0.2, model.CurveLinear, 5, -10), key(0.8, model.CurveLinear, -5, 15)}
	tl = walk.BoneTimeline(b("head"), true)
	tl.Ch[model.ChTranslateX] = []model.Key{key(0, model.CurveEaseInOut, 0), key(1, model.CurveLinear, 6)}
	tl.Ch[model.ChScaleY] = []model.Key{key(0.3, model.CurveLinear, 1), key(0.6, model.CurveLinear, 1.5)}
	tl.Ch[model.ChShearX] = []model.Key{key(0, model.CurveLinear, 0), key(1.2, model.CurveLinear, 20)}
	tl = walk.BoneTimeline(b("foot_t"), true)
	tl.Ch[model.ChTranslate] = []model.Key{key(0, model.CurveLinear, 0, 0), key(0.6, model.CurveEaseOut, -60, 30), key(1.2, model.CurveLinear, 40, 40)}
	tl = walk.BoneTimeline(b("hand_t"), true)
	tl.Ch[model.ChTranslate] = []model.Key{key(0, model.CurveLinear, 0, 0), key(1.2, model.CurveLinear, -80, -30)}
	tl = walk.BoneTimeline(b("one_t"), true)
	tl.Ch[model.ChTranslateY] = []model.Key{key(0, model.CurveLinear, 0), key(0.6, model.CurveLinear, -40), key(1.2, model.CurveLinear, 60)}
	tl = walk.BoneTimeline(b("tail"), true)
	tl.Ch[model.ChRotate] = []model.Key{key(0, model.CurveEaseIn, 0), key(1.2, model.CurveLinear, 90)}

	st := walk.SlotTimeline(sk.SlotIndex("head"), true)
	st.Attachment = []model.AttachmentKey{{Time: 0.5, Name: "head_alt"}, {Time: 0.9, Name: ""}, {Time: 1.1, Name: "head"}}
	st.RGBA = []model.Key{key(0.2, model.CurveLinear, 1, 1, 1, 1), key(0.8, model.CurveLinear, 0.2, 0.4, 0.6, 0.5)}
	st = walk.SlotTimeline(sk.SlotIndex("hat"), true)
	st.Alpha = []model.Key{key(0, model.CurveLinear, 1), key(1, model.CurveLinear, 0.25)}
	st.RGB = []model.Key{key(0.4, model.CurveStepped, 1, 0, 0), key(0.7, model.CurveLinear, 0, 1, 0)}

	dt := walk.DeformTimeline(sk.SlotIndex("body"), "body", true)
	dt.Keys = []model.DeformKey{
		{Time: 0.2, Offset: 4, Vertices: []float64{3, 4, -2, 1}, Curve: model.CurveEaseInOut},
		{Time: 0.8, Offset: 0, Vertices: []float64{1, 1, 0, 0, 0, 0, 5, -5}},
	}
	dl := walk.DeformTimeline(sk.SlotIndex("leg"), "leg", true)
	dl.Keys = []model.DeformKey{{Time: 0, Offset: 2, Vertices: []float64{0, 3}}, {Time: 1, Offset: 2, Vertices: []float64{4, -3}}}

	walk.DrawOrder = []model.DrawOrderKey{
		{Time: 0.3, Offsets: []model.DrawOffset{{Slot: sk.SlotIndex("leg"), Offset: 2}}},
		{Time: 0.7, Offsets: nil},
		{Time: 1, Offsets: []model.DrawOffset{{Slot: sk.SlotIndex("hat"), Offset: -3}, {Slot: sk.SlotIndex("body"), Offset: 1}}},
	}
	three, half := 7, 0.5
	walk.Events = []model.EventKey{{Time: 0.5, Name: "hit", Int: &three, Float: &half}, {Time: 1, Name: "step"}}
	walk.IK = []*model.IKTimeline{
		{IK: 0, Keys: []model.IKKey{{Key: key(0.2, model.CurveLinear, 1, 5), BendPositive: false}, {Key: key(0.9, model.CurveLinear, 0.3, 0), BendPositive: true}}},
		{IK: 2, Keys: []model.IKKey{{Key: key(0.5, model.CurveLinear, 1, 0), BendPositive: true, Compress: false, Stretch: true}}},
	}
	sk.Anims = append(sk.Anims, walk)

	// A second clip that only touches a few channels, to check setup values elsewhere.
	idle := &model.Animation{Name: "idle"}
	tl = idle.BoneTimeline(b("spine"), true)
	tl.Ch[model.ChRotate] = []model.Key{key(0, model.CurveLinear, 0), key(0.5, model.CurveLinear, 4), key(1, model.CurveLinear, 0)}
	sk.Anims = append(sk.Anims, idle)
	return sk
}
