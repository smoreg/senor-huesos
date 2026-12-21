// SPDX-License-Identifier: MIT OR Apache-2.0
// Writing rules derived from Rigby2D (MIT OR Apache-2.0), src/core/interop.js.

package spine

import (
	"fmt"
	"math"
	"sort"

	"github.com/smoreg/senor-huesos/internal/jsonx"
	"github.com/smoreg/senor-huesos/internal/model"
)

// Version is the format version huesos writes. The 4.2 layout is read by Spine 4.2, Rigby2D and
// its runtimes.
const Version = "4.2.0"

// Bounds is the setup pose's axis-aligned bounding box (x, y, width, height), Y up.
type Bounds struct{ X, Y, W, H float64 }

func colorHex(c []float64) string {
	s := ""
	for _, v := range c {
		x := int(math.Round(math.Min(1, math.Max(0, v)) * 255))
		s += fmt.Sprintf("%02x", x)
	}
	return s
}

func white(c [4]float64) bool { return c == [4]float64{1, 1, 1, 1} }

// Write returns the skeleton as canonical JSON in the 4.2 layout.
func Write(sk *model.Skeleton, b Bounds) []byte { return jsonx.Marshal(Obj(sk, b)) }

// Obj returns the skeleton as an ordered JSON object.
func Obj(sk *model.Skeleton, bounds Bounds) *jsonx.Obj {
	root := jsonx.NewObj()
	head := jsonx.NewObj().Set("hash", "").Set("spine", Version).
		Set("x", bounds.X).Set("y", bounds.Y).Set("width", bounds.W).Set("height", bounds.H)
	if sk.FPS != 30 && sk.FPS > 0 {
		head.Set("fps", sk.FPS)
	}
	head.Set("images", sk.Images)
	root.Set("skeleton", head)

	bones := []any{}
	for _, b := range sk.Bones {
		o := jsonx.NewObj().Set("name", b.Name)
		if b.Parent >= 0 {
			o.Set("parent", sk.Bones[b.Parent].Name)
		}
		setIf := func(k string, v, def float64) {
			if jsonx.Round(v) != def {
				o.Set(k, v)
			}
		}
		setIf("length", b.Length, 0)
		setIf("x", b.X, 0)
		setIf("y", b.Y, 0)
		setIf("rotation", b.Rotation, 0)
		setIf("scaleX", b.ScaleX, 1)
		setIf("scaleY", b.ScaleY, 1)
		setIf("shearX", b.ShearX, 0)
		setIf("shearY", b.ShearY, 0)
		if b.Inherit != "" && b.Inherit != model.InheritNormal {
			o.Set("inherit", b.Inherit)
		}
		if b.Color != "" {
			o.Set("color", b.Color)
		}
		bones = append(bones, o)
	}
	root.Set("bones", bones)

	slots := []any{}
	for _, s := range sk.Slots {
		o := jsonx.NewObj().Set("name", s.Name).Set("bone", sk.Bones[s.Bone].Name)
		if !white(s.Color) {
			o.Set("color", colorHex(s.Color[:]))
		}
		if s.Attachment != "" {
			o.Set("attachment", s.Attachment)
		}
		if s.Blend != "" && s.Blend != "normal" {
			o.Set("blend", s.Blend)
		}
		slots = append(slots, o)
	}
	root.Set("slots", slots)

	if len(sk.IK) > 0 {
		iks := []any{}
		for i, c := range sk.IK {
			names := make([]string, len(c.Bones))
			for j, b := range c.Bones {
				names[j] = sk.Bones[b].Name
			}
			o := jsonx.NewObj().Set("name", c.Name).Set("order", i).Set("bones", names).Set("target", sk.Bones[c.Target].Name)
			if c.Mix != 1 {
				o.Set("mix", c.Mix)
			}
			if c.Softness != 0 {
				o.Set("softness", c.Softness)
			}
			o.Set("bendPositive", c.BendPositive)
			if c.Compress {
				o.Set("compress", true)
			}
			if c.Stretch {
				o.Set("stretch", true)
			}
			if c.Uniform {
				o.Set("uniform", true)
			}
			iks = append(iks, o)
		}
		root.Set("ik", iks)
	}

	atts := jsonx.NewObj()
	for _, s := range sk.Slots {
		if len(s.Attachments) == 0 {
			continue
		}
		so := jsonx.NewObj()
		for _, a := range s.Attachments {
			so.Set(a.Name, attachmentObj(a))
		}
		atts.Set(s.Name, so)
	}
	root.Set("skins", []any{jsonx.NewObj().Set("name", "default").Set("attachments", atts)})

	if len(sk.Events) > 0 {
		ev := jsonx.NewObj()
		for _, e := range sk.Events {
			o := jsonx.NewObj()
			if e.Int != 0 {
				o.Set("int", e.Int)
			}
			if e.Float != 0 {
				o.Set("float", e.Float)
			}
			if e.String != "" {
				o.Set("string", e.String)
			}
			ev.Set(e.Name, o)
		}
		root.Set("events", ev)
	}

	anims := jsonx.NewObj()
	for _, a := range sk.Anims {
		anims.Set(a.Name, animationObj(sk, a))
	}
	root.Set("animations", anims)
	return root
}

func attachmentObj(a *model.Attachment) *jsonx.Obj {
	o := jsonx.NewObj()
	if a.Type != model.Region {
		o.Set("type", a.Type)
	}
	if a.Path != "" && a.Path != a.Name {
		o.Set("path", a.Path)
	}
	if a.Type == model.Region {
		if jsonx.Round(a.X) != 0 {
			o.Set("x", a.X)
		}
		if jsonx.Round(a.Y) != 0 {
			o.Set("y", a.Y)
		}
		if jsonx.Round(a.ScaleX) != 1 {
			o.Set("scaleX", a.ScaleX)
		}
		if jsonx.Round(a.ScaleY) != 1 {
			o.Set("scaleY", a.ScaleY)
		}
		if jsonx.Round(a.Rotation) != 0 {
			o.Set("rotation", a.Rotation)
		}
	} else {
		o.Set("uvs", a.UVs)
		o.Set("triangles", a.Triangles)
		o.Set("vertices", encodeVertices(a))
		o.Set("hull", a.Hull)
		if len(a.Edges) > 0 {
			o.Set("edges", a.Edges)
		}
	}
	o.Set("width", a.Width)
	o.Set("height", a.Height)
	if !white(a.Color) {
		o.Set("color", colorHex(a.Color[:]))
	}
	return o
}

func encodeVertices(a *model.Attachment) []float64 {
	if a.Weights == nil {
		return a.Vertices
	}
	var out []float64
	for _, v := range a.Weights {
		out = append(out, float64(len(v)))
		for _, w := range v {
			out = append(out, float64(w.Bone), w.X, w.Y, w.W)
		}
	}
	return out
}

// curveField writes a key's curve in the 4.x form: absolute control points per value.
func curveField(o *jsonx.Obj, k model.Key, next *model.Key) {
	switch k.Curve.Kind {
	case model.Stepped:
		o.Set("curve", "stepped")
		return
	case model.Linear:
		return
	}
	if _, ok := k.Curve.For(0); !ok || next == nil {
		return
	}
	t1 := k.Time
	dt := next.Time - t1
	arr := make([]float64, 0, 4*len(k.V))
	for i, v1 := range k.V {
		b, _ := k.Curve.For(i)
		dv := next.V[i] - v1
		arr = append(arr, t1+b[0]*dt, v1+b[1]*dv, t1+b[2]*dt, v1+b[3]*dv)
	}
	o.Set("curve", arr)
}

func timeField(o *jsonx.Obj, t float64) {
	if jsonx.Round(t) != 0 {
		o.Set("time", t)
	}
}

func numericKeys(keys []model.Key, fields func(*jsonx.Obj, []float64)) []any {
	out := make([]any, len(keys))
	for i, k := range keys {
		o := jsonx.NewObj()
		timeField(o, k.Time)
		fields(o, k.V)
		var next *model.Key
		if i+1 < len(keys) {
			next = &keys[i+1]
		}
		curveField(o, k, next)
		out[i] = o
	}
	return out
}

func single(field string, def float64) func(*jsonx.Obj, []float64) {
	return func(o *jsonx.Obj, v []float64) {
		if jsonx.Round(v[0]) != def {
			o.Set(field, v[0])
		}
	}
}

func xy(def float64) func(*jsonx.Obj, []float64) {
	return func(o *jsonx.Obj, v []float64) {
		if jsonx.Round(v[0]) != def {
			o.Set("x", v[0])
		}
		if jsonx.Round(v[1]) != def {
			o.Set("y", v[1])
		}
	}
}

func animationObj(sk *model.Skeleton, a *model.Animation) *jsonx.Obj {
	out := jsonx.NewObj()

	bt := append([]*model.BoneTimeline(nil), a.Bones...)
	sort.SliceStable(bt, func(i, j int) bool { return bt[i].Bone < bt[j].Bone })
	if len(bt) > 0 {
		bones := jsonx.NewObj()
		for _, t := range bt {
			o := jsonx.NewObj()
			for _, ch := range model.BoneChannels {
				keys := t.Ch[ch]
				if len(keys) == 0 {
					continue
				}
				var f func(*jsonx.Obj, []float64)
				switch ch {
				case model.ChRotate, model.ChTranslateX, model.ChTranslateY, model.ChShearX, model.ChShearY:
					f = single("value", 0)
				case model.ChScaleX, model.ChScaleY:
					f = single("value", 1)
				case model.ChScale:
					f = xy(1)
				default:
					f = xy(0)
				}
				o.Set(ch, numericKeys(keys, f))
			}
			if o.Len() > 0 {
				bones.Set(sk.Bones[t.Bone].Name, o)
			}
		}
		if bones.Len() > 0 {
			out.Set("bones", bones)
		}
	}

	st := append([]*model.SlotTimeline(nil), a.Slots...)
	sort.SliceStable(st, func(i, j int) bool { return st[i].Slot < st[j].Slot })
	if len(st) > 0 {
		slots := jsonx.NewObj()
		for _, t := range st {
			o := jsonx.NewObj()
			if len(t.Attachment) > 0 {
				keys := make([]any, len(t.Attachment))
				for i, k := range t.Attachment {
					ko := jsonx.NewObj()
					timeField(ko, k.Time)
					if k.Name != "" {
						ko.Set("name", k.Name)
					}
					keys[i] = ko
				}
				o.Set("attachment", keys)
			}
			if len(t.RGBA) > 0 {
				o.Set("rgba", numericKeys(t.RGBA, func(o *jsonx.Obj, v []float64) { o.Set("color", colorHex(v)) }))
			}
			if len(t.RGB) > 0 {
				o.Set("rgb", numericKeys(t.RGB, func(o *jsonx.Obj, v []float64) { o.Set("color", colorHex(v)) }))
			}
			if len(t.Alpha) > 0 {
				o.Set("alpha", numericKeys(t.Alpha, single("value", 0)))
			}
			if o.Len() > 0 {
				slots.Set(sk.Slots[t.Slot].Name, o)
			}
		}
		if slots.Len() > 0 {
			out.Set("slots", slots)
		}
	}

	if len(a.IK) > 0 {
		ik := jsonx.NewObj()
		it := append([]*model.IKTimeline(nil), a.IK...)
		sort.SliceStable(it, func(i, j int) bool { return it[i].IK < it[j].IK })
		for _, t := range it {
			keys := make([]any, len(t.Keys))
			for i, k := range t.Keys {
				o := jsonx.NewObj()
				timeField(o, k.Time)
				if jsonx.Round(k.V[0]) != 1 {
					o.Set("mix", k.V[0])
				}
				if jsonx.Round(k.V[1]) != 0 {
					o.Set("softness", k.V[1])
				}
				if !k.BendPositive {
					o.Set("bendPositive", false)
				}
				if k.Compress {
					o.Set("compress", true)
				}
				if k.Stretch {
					o.Set("stretch", true)
				}
				var next *model.Key
				if i+1 < len(t.Keys) {
					next = &t.Keys[i+1].Key
				}
				curveField(o, k.Key, next)
				keys[i] = o
			}
			ik.Set(sk.IK[t.IK].Name, keys)
		}
		out.Set("ik", ik)
	}

	if len(a.Deform) > 0 {
		dt := append([]*model.DeformTimeline(nil), a.Deform...)
		sort.SliceStable(dt, func(i, j int) bool {
			if dt[i].Slot != dt[j].Slot {
				return dt[i].Slot < dt[j].Slot
			}
			return dt[i].Attachment < dt[j].Attachment
		})
		skin := jsonx.NewObj()
		for _, t := range dt {
			sn := sk.Slots[t.Slot].Name
			so, _ := skin.ObjField(sn)
			if so == nil {
				so = jsonx.NewObj()
				skin.Set(sn, so)
			}
			keys := make([]any, len(t.Keys))
			for i, k := range t.Keys {
				o := jsonx.NewObj()
				timeField(o, k.Time)
				if k.Offset != 0 {
					o.Set("offset", k.Offset)
				}
				if len(k.Vertices) > 0 {
					o.Set("vertices", k.Vertices)
				}
				// Deform curves go from 0 to 1, so normalized and absolute values agree.
				var next *model.Key
				if i+1 < len(t.Keys) {
					next = &model.Key{Time: t.Keys[i+1].Time, V: []float64{1}}
				}
				curveField(o, model.Key{Time: k.Time, V: []float64{0}, Curve: k.Curve}, next)
				keys[i] = o
			}
			so.Set(t.Attachment, jsonx.NewObj().Set("deform", keys))
		}
		out.Set("attachments", jsonx.NewObj().Set("default", skin))
	}

	if len(a.DrawOrder) > 0 {
		keys := make([]any, len(a.DrawOrder))
		for i, k := range a.DrawOrder {
			o := jsonx.NewObj()
			timeField(o, k.Time)
			if k.Offsets != nil {
				offs := make([]any, len(k.Offsets))
				for j, e := range k.Offsets {
					offs[j] = jsonx.NewObj().Set("slot", sk.Slots[e.Slot].Name).Set("offset", e.Offset)
				}
				o.Set("offsets", offs)
			}
			keys[i] = o
		}
		out.Set("drawOrder", keys)
	}

	if len(a.Events) > 0 {
		keys := make([]any, len(a.Events))
		for i, e := range a.Events {
			o := jsonx.NewObj()
			timeField(o, e.Time)
			o.Set("name", e.Name)
			if e.Int != nil {
				o.Set("int", *e.Int)
			}
			if e.Float != nil {
				o.Set("float", *e.Float)
			}
			if e.String != nil {
				o.Set("string", *e.String)
			}
			keys[i] = o
		}
		out.Set("events", keys)
	}
	return out
}
