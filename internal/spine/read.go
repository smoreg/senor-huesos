// SPDX-License-Identifier: MIT OR Apache-2.0
// Reading rules derived from Rigby2D (MIT OR Apache-2.0), src/core/interop.js, which was written
// clean-room from the format's public documentation.

// Package spine reads and writes skeleton JSON (the Spine format, 3.8 and 4.x). It reads the
// subset huesos evaluates and reports everything else it drops; it writes the 4.2 layout.
package spine

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/smoreg/senor-huesos/internal/jsonx"
	"github.com/smoreg/senor-huesos/internal/model"
)

// Result is a read skeleton with notes about what was dropped.
type Result struct {
	Skeleton *model.Skeleton
	Dropped  []string // features huesos does not evaluate, left out of the skeleton
}

type reader struct {
	v4      bool
	sk      *model.Skeleton
	dropped map[string]int
	bone    map[string]int
	slot    map[string]int
	ik      map[string]int
}

func (r *reader) drop(what string) { r.dropped[what]++ }

// Read parses skeleton JSON.
func Read(data []byte) (*Result, error) {
	root, err := jsonx.ParseObj(data)
	if err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	return ReadObj(root)
}

// ReadObj converts a parsed skeleton JSON object.
func ReadObj(root *jsonx.Obj) (*Result, error) {
	head, err := root.ObjField("skeleton")
	if err != nil || head == nil || !root.Has("bones") {
		return nil, fmt.Errorf("not a skeleton JSON file (it needs \"skeleton\" and \"bones\")")
	}
	version, err := head.Str("spine", "")
	if err != nil {
		return nil, err
	}
	if !reads(version) {
		return nil, fmt.Errorf("it is of version %s of the format: 3.8 and 4.x are read; export it again as one of them", version)
	}
	r := &reader{sk: &model.Skeleton{FPS: 30, Images: "./images/"}, dropped: map[string]int{}, bone: map[string]int{}, slot: map[string]int{}, ik: map[string]int{}}
	r.v4 = usesAbsoluteCurves(root, version)
	if err := r.read(root, head); err != nil {
		return nil, err
	}
	if err := r.sk.Validate(); err != nil {
		return nil, err
	}
	res := &Result{Skeleton: r.sk}
	for _, k := range model.SortedNames(r.dropped) {
		if n := r.dropped[k]; n > 1 {
			res.Dropped = append(res.Dropped, fmt.Sprintf("%s (%d)", k, n))
		} else {
			res.Dropped = append(res.Dropped, k)
		}
	}
	return res, nil
}

// reads says whether a file of a version can be read: 3.8, 4.x, or one that does not tell (no
// version, or the placeholder 0.0.00 of some exports).
func reads(version string) bool {
	if version == "" {
		return true
	}
	major, rest, _ := strings.Cut(version, ".")
	switch minor, _, _ := strings.Cut(rest, "."); major {
	case "0", "4":
		return true
	case "3":
		return minor == "8"
	}
	return false
}

func usesAbsoluteCurves(root *jsonx.Obj, version string) bool {
	if major, _, _ := strings.Cut(version, "."); major == "3" || major == "4" {
		return major == "4"
	}
	// A file that does not tell its version: 4.x rotation keys use "value" where older ones
	// use "angle".
	anims, _ := root.ObjField("animations")
	for _, an := range anims.Keys() {
		a, _ := anims.ObjField(an)
		bones, _ := a.ObjField("bones")
		for _, bn := range bones.Keys() {
			tl, _ := bones.ObjField(bn)
			keys, _ := tl.Arr("rotate")
			for _, k := range keys {
				if o, ok := k.(*jsonx.Obj); ok {
					if v, ok := o.Get("value"); ok {
						if _, num := v.(float64); num {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

var hexColor = regexp.MustCompile(`^[0-9a-fA-F]{6}([0-9a-fA-F]{2})?$`)

// hexToColor reads RRGGBB or RRGGBBAA; anything else gives def. n is 3 or 4 values.
func hexToColor(v any, def []float64) []float64 {
	s, ok := v.(string)
	if !ok || !hexColor.MatchString(s) {
		return append([]float64(nil), def...)
	}
	var c []float64
	for i := 0; i < len(s); i += 2 {
		x, _ := strconv.ParseUint(s[i:i+2], 16, 8)
		c = append(c, float64(x)/255)
	}
	if len(c) == 3 && len(def) == 4 {
		c = append(c, 1)
	}
	if len(c) == 4 && len(def) == 3 {
		c = c[:3]
	}
	return c
}

func color4(v any) [4]float64 {
	c := hexToColor(v, []float64{1, 1, 1, 1})
	return [4]float64{c[0], c[1], c[2], c[3]}
}

func objs(o *jsonx.Obj, k string) ([]*jsonx.Obj, error) {
	a, err := o.Arr(k)
	if err != nil {
		return nil, err
	}
	out := make([]*jsonx.Obj, 0, len(a))
	for _, v := range a {
		x, ok := v.(*jsonx.Obj)
		if !ok {
			return nil, fmt.Errorf("%q should hold objects", k)
		}
		out = append(out, x)
	}
	return out, nil
}

// nums reads named number fields, stopping at the first error.
type fields struct {
	o   *jsonx.Obj
	err error
}

func (f *fields) num(k string, def float64) float64 {
	if f.err != nil {
		return def
	}
	v, err := f.o.Num(k, def)
	f.err = err
	return v
}

// whole reads a whole number field.
func (f *fields) whole(k string, def int) int {
	v := f.num(k, float64(def))
	if f.err != nil {
		return def
	}
	n, err := whole(v)
	if err != nil {
		f.err = fmt.Errorf("%q: %w", k, err)
	}
	return n
}

// whole converts a number of the file that counts or numbers something.
func whole(v float64) (int, error) {
	if v != math.Trunc(v) || math.Abs(v) > math.MaxInt32 {
		return 0, fmt.Errorf("%v is not a whole number of a sensible size", v)
	}
	return int(v), nil
}

func (f *fields) str(k, def string) string {
	if f.err != nil {
		return def
	}
	v, err := f.o.Str(k, def)
	f.err = err
	return v
}

func (f *fields) boolean(k string, def bool) bool {
	if f.err != nil {
		return def
	}
	v, err := f.o.Bool(k, def)
	f.err = err
	return v
}

func (r *reader) read(root, head *jsonx.Obj) error {
	sk := r.sk
	if fps, err := head.Num("fps", 30); err == nil && fps > 0 {
		sk.FPS = fps
	}
	if im, err := head.Str("images", ""); err == nil && im != "" {
		sk.Images = im
	}
	known := map[string]bool{"skeleton": true, "bones": true, "slots": true, "constraints": true, "ik": true, "transform": true, "path": true, "physics": true, "skins": true, "events": true, "animations": true}
	for _, k := range root.Keys() {
		if !known[k] {
			r.drop("top-level field " + k)
		}
	}

	bones, err := objs(root, "bones")
	if err != nil {
		return err
	}
	for i, b := range bones {
		f := &fields{o: b}
		name := f.str("name", "")
		parent := -1
		if pn := f.str("parent", ""); pn != "" {
			p, ok := r.bone[pn]
			if !ok {
				return fmt.Errorf("bone %q: unknown parent %q (parents come first)", name, pn)
			}
			parent = p
		}
		bone := &model.Bone{
			Name: name, Parent: parent, Length: f.num("length", 0),
			X: f.num("x", 0), Y: f.num("y", 0), Rotation: f.num("rotation", 0),
			ScaleX: f.num("scaleX", 1), ScaleY: f.num("scaleY", 1),
			ShearX: f.num("shearX", 0), ShearY: f.num("shearY", 0),
			Inherit: f.str("inherit", f.str("transform", model.InheritNormal)),
			Color:   f.str("color", ""),
		}
		if f.err != nil {
			return fmt.Errorf("bone %q: %w", name, f.err)
		}
		if !model.ValidInherit(bone.Inherit) {
			bone.Inherit = model.InheritNormal
		}
		if v, _ := b.Bool("skin", false); v {
			r.drop("skin-required bones (kept as ordinary bones)")
		}
		if _, dup := r.bone[name]; dup {
			return fmt.Errorf("two bones are named %q", name)
		}
		r.bone[name] = i
		sk.Bones = append(sk.Bones, bone)
	}

	slots, err := objs(root, "slots")
	if err != nil {
		return err
	}
	for i, s := range slots {
		f := &fields{o: s}
		name := f.str("name", "")
		bn := f.str("bone", "")
		blend := f.str("blend", "normal")
		att := f.str("attachment", "")
		if f.err != nil {
			return fmt.Errorf("slot %q: %w", name, f.err)
		}
		b, ok := r.bone[bn]
		if !ok {
			return fmt.Errorf("slot %q: unknown bone %q", name, bn)
		}
		col, _ := s.Get("color")
		if s.Has("dark") {
			r.drop("dark (two-colour) slot tint")
		}
		r.slot[name] = i
		sk.Slots = append(sk.Slots, &model.Slot{Name: name, Bone: b, Attachment: att, Color: color4(col), Blend: blend})
	}

	if err := r.readIK(root); err != nil {
		return err
	}
	if err := r.readSkins(root); err != nil {
		return err
	}
	// A slot may name a setup attachment that is in a dropped skin.
	for _, s := range sk.Slots {
		if s.Attachment != "" && s.Find(s.Attachment) == nil {
			r.drop(fmt.Sprintf("setup attachment %q of slot %q (not in the default skin)", s.Attachment, s.Name))
			s.Attachment = ""
		}
	}

	events, err := root.ObjField("events")
	if err != nil {
		return err
	}
	for _, en := range events.Keys() {
		e, err := events.ObjField(en)
		if err != nil {
			return err
		}
		f := &fields{o: e}
		def := &model.EventDef{Name: en, Int: f.whole("int", 0), Float: f.num("float", 0), String: f.str("string", "")}
		if f.err != nil {
			return fmt.Errorf("event %q: %w", en, f.err)
		}
		if e.Has("audio") {
			r.drop("event audio")
		}
		sk.Events = append(sk.Events, def)
	}

	anims, err := root.ObjField("animations")
	if err != nil {
		return err
	}
	for _, an := range anims.Keys() {
		a, err := anims.ObjField(an)
		if err != nil {
			return err
		}
		anim, err := r.readAnimation(an, a)
		if err != nil {
			return fmt.Errorf("animation %q: %w", an, err)
		}
		sk.Anims = append(sk.Anims, anim)
	}
	return nil
}

func (r *reader) readIK(root *jsonx.Obj) error {
	type entry struct {
		o     *jsonx.Obj
		order float64
	}
	var list []entry
	if root.Has("constraints") {
		all, err := objs(root, "constraints")
		if err != nil {
			return err
		}
		for i, c := range all {
			t, _ := c.Str("type", "")
			if t != "ik" {
				r.drop(t + " constraints")
				continue
			}
			ord, _ := c.Num("order", float64(i))
			list = append(list, entry{c, ord})
		}
	} else {
		all, err := objs(root, "ik")
		if err != nil {
			return err
		}
		for i, c := range all {
			ord, _ := c.Num("order", float64(i))
			list = append(list, entry{c, ord})
		}
	}
	for _, k := range []string{"transform", "path", "physics"} {
		if a, _ := root.Arr(k); len(a) > 0 {
			r.drop(k + " constraints")
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].order < list[j].order })
	for _, e := range list {
		c := e.o
		f := &fields{o: c}
		ik := &model.IK{
			Name: f.str("name", ""), Mix: f.num("mix", 1), Softness: f.num("softness", 0),
			BendPositive: f.boolean("bendPositive", true), Compress: f.boolean("compress", false),
			Stretch: f.boolean("stretch", false), Uniform: f.boolean("uniform", false),
		}
		tn := f.str("target", "")
		if f.err != nil {
			return fmt.Errorf("IK %q: %w", ik.Name, f.err)
		}
		t, ok := r.bone[tn]
		if !ok {
			return fmt.Errorf("IK %q: unknown target %q", ik.Name, tn)
		}
		ik.Target = t
		names, err := c.Arr("bones")
		if err != nil {
			return fmt.Errorf("IK %q: %w", ik.Name, err)
		}
		for _, n := range names {
			s, _ := n.(string)
			b, ok := r.bone[s]
			if !ok {
				return fmt.Errorf("IK %q: unknown bone %v", ik.Name, n)
			}
			ik.Bones = append(ik.Bones, b)
		}
		if v, _ := c.Bool("skin", false); v {
			r.drop("skin-required IK (kept as ordinary IK)")
		}
		r.ik[ik.Name] = len(r.sk.IK)
		r.sk.IK = append(r.sk.IK, ik)
	}
	return nil
}

func (r *reader) readSkins(root *jsonx.Obj) error {
	v, _ := root.Get("skins")
	type skin struct {
		name string
		atts *jsonx.Obj
	}
	var skins []skin
	switch x := v.(type) {
	case nil:
	case []any:
		for _, s := range x {
			o, ok := s.(*jsonx.Obj)
			if !ok {
				return fmt.Errorf("skins should hold objects")
			}
			name, _ := o.Str("name", "")
			atts, err := o.ObjField("attachments")
			if err != nil {
				return err
			}
			skins = append(skins, skin{name, atts})
		}
	case *jsonx.Obj: // before 3.8: a map of skin name to slots
		for _, name := range x.Keys() {
			atts, err := x.ObjField(name)
			if err != nil {
				return err
			}
			skins = append(skins, skin{name, atts})
		}
	default:
		return fmt.Errorf("skins should be an array")
	}
	for _, s := range skins {
		if s.name != "default" {
			r.drop("skins other than default")
			continue
		}
		for _, sn := range s.atts.Keys() {
			si, ok := r.slot[sn]
			if !ok {
				return fmt.Errorf("skin %q: unknown slot %q", s.name, sn)
			}
			atts, err := s.atts.ObjField(sn)
			if err != nil {
				return err
			}
			for _, an := range atts.Keys() {
				a, err := atts.ObjField(an)
				if err != nil {
					return err
				}
				att, err := r.readAttachment(an, a)
				if err != nil {
					return fmt.Errorf("slot %q, attachment %q: %w", sn, an, err)
				}
				if att != nil {
					r.sk.Slots[si].Attachments = append(r.sk.Slots[si].Attachments, att)
				}
			}
		}
	}
	return nil
}

func (r *reader) readAttachment(key string, a *jsonx.Obj) (*model.Attachment, error) {
	f := &fields{o: a}
	typ := f.str("type", model.Region)
	if typ != model.Region && typ != model.Mesh {
		r.drop(typ + " attachments")
		return nil, f.err
	}
	att := &model.Attachment{Name: key, Type: typ}
	path := f.str("path", f.str("name", ""))
	if path != key {
		att.Path = path
	}
	col, _ := a.Get("color")
	att.Color = color4(col)
	att.Width = f.num("width", 0)
	att.Height = f.num("height", 0)
	if a.Has("sequence") {
		r.drop("image sequences")
	}
	if typ == model.Region {
		att.X, att.Y = f.num("x", 0), f.num("y", 0)
		att.Rotation = f.num("rotation", 0)
		att.ScaleX, att.ScaleY = f.num("scaleX", 1), f.num("scaleY", 1)
		return att, f.err
	}
	if f.err != nil {
		return nil, f.err
	}
	var err error
	if att.UVs, err = a.Nums("uvs"); err != nil {
		return nil, err
	}
	tri, err := a.Nums("triangles")
	if err != nil {
		return nil, err
	}
	if att.Triangles, err = ints(tri); err != nil {
		return nil, fmt.Errorf("triangles: %w", err)
	}
	if edges, err := a.Nums("edges"); err != nil {
		return nil, err
	} else if edges != nil {
		if att.Edges, err = ints(edges); err != nil {
			return nil, fmt.Errorf("edges: %w", err)
		}
	}
	att.Hull = f.whole("hull", 0)
	verts, err := a.Nums("vertices")
	if err != nil {
		return nil, err
	}
	n := len(att.UVs) / 2
	if len(verts) <= 2*n {
		att.Vertices = verts
	} else {
		for i := 0; i < len(verts) && len(att.Weights) < n; {
			cnt, err := whole(verts[i])
			if err != nil {
				return nil, fmt.Errorf("weighted vertices: the number of bones: %w", err)
			}
			i++
			if cnt <= 0 || cnt > (len(verts)-i)/4 {
				return nil, fmt.Errorf("weighted vertices are cut short")
			}
			v := make([]model.Weight, cnt)
			for j := range v {
				b, err := whole(verts[i])
				if err != nil {
					return nil, fmt.Errorf("weighted vertices: a bone: %w", err)
				}
				v[j] = model.Weight{Bone: b, X: verts[i+1], Y: verts[i+2], W: verts[i+3]}
				i += 4
			}
			att.Weights = append(att.Weights, v)
		}
	}
	return att, f.err
}

func ints(f []float64) ([]int, error) {
	out := make([]int, len(f))
	for i, v := range f {
		n, err := whole(v)
		if err != nil {
			return nil, err
		}
		out[i] = n
	}
	return out, nil
}

// ---- animations ---------------------------------------------------------------------------

var round5 = func(v float64) float64 { return math.Round(v*1e5) / 1e5 }

// readCurve reads a key's curve: 3.8 uses normalized values, 4.x absolute control points per
// value component.
func (r *reader) readCurve(key, next *jsonx.Obj, values, nextValues []float64) (model.Curve, error) {
	c, _ := key.Get("curve")
	bad := func() (model.Curve, error) {
		t, _ := key.Num("time", 0)
		return model.Curve{}, fmt.Errorf("the curve of the key at %.5g s is neither \"stepped\" nor 4 numbers for each value", t)
	}
	switch x := c.(type) {
	case nil:
		return model.CurveLinear, nil
	case string:
		switch x {
		case "stepped":
			return model.CurveStepped, nil
		case "linear":
			return model.CurveLinear, nil
		}
		return bad()
	case float64: // 3.8: curve, c2, c3, c4
		c2, _ := key.Num("c2", 0)
		c3, _ := key.Num("c3", 1)
		c4, _ := key.Num("c4", 1)
		return model.Curve{Kind: model.Bezier, B: [][4]float64{{x, c2, c3, c4}}}, nil
	case []any:
		arr := make([]float64, 0, len(x))
		for _, v := range x {
			f, ok := v.(float64)
			if !ok {
				return bad()
			}
			arr = append(arr, f)
		}
		if len(arr) == 0 || len(arr)%4 != 0 {
			return bad()
		}
		if !r.v4 && len(arr) == 4 {
			return model.Curve{Kind: model.Bezier, B: [][4]float64{{arr[0], arr[1], arr[2], arr[3]}}}, nil
		}
		if next == nil {
			return model.CurveLinear, nil
		}
		return normalizeCurve(arr, key, next, values, nextValues), nil
	}
	return bad()
}

func normalizeCurve(c []float64, key, next *jsonx.Obj, values, nextValues []float64) model.Curve {
	t1, _ := key.Num("time", 0)
	t2, _ := next.Num("time", 0)
	dt := t2 - t1
	if dt == 0 {
		dt = 1
	}
	// A component whose value does not change has no meaningful curve (nil here): it takes the
	// shape of the others.
	var beziers []*[4]float64
	for i := 0; i+3 < len(c) && len(beziers) < len(values); i += 4 {
		v1 := values[len(beziers)]
		dv := nextValues[len(beziers)] - v1
		if math.Abs(dv) <= 1e-9 {
			beziers = append(beziers, nil)
			continue
		}
		beziers = append(beziers, &[4]float64{(c[i] - t1) / dt, (c[i+1] - v1) / dv, (c[i+2] - t1) / dt, (c[i+3] - v1) / dv})
	}
	if len(beziers) == 0 {
		return model.CurveLinear
	}
	// The one whose value changes most has the most exact shape: the file rounds them all alike.
	best := -1
	for i, b := range beziers {
		if b != nil && (best < 0 || math.Abs(nextValues[i]-values[i]) > math.Abs(nextValues[best]-values[best])) {
			best = i
		}
	}
	if best < 0 {
		return model.Curve{Kind: model.Bezier, B: [][4]float64{{(c[0] - t1) / dt, 0, (c[2] - t1) / dt, 1}}}
	}
	// They are one curve when that shape makes the numbers of them all; nothing is rounded, so
	// writing them gives the same numbers again.
	out := model.Curve{Kind: model.Bezier, B: [][4]float64{*beziers[best]}}
	shared := true
	for i, b := range beziers {
		if b == nil {
			continue
		}
		for k, v := range out.B[0] {
			start, span := t1, dt
			if k%2 == 1 {
				start, span = values[i], nextValues[i]-values[i]
			}
			shared = shared && round5(start+v*span) == round5(c[4*i+k])
		}
	}
	if shared {
		return out
	}
	out.B = nil
	for _, b := range beziers {
		if b == nil {
			b = beziers[best]
		}
		out.B = append(out.B, *b)
	}
	return out
}

// numericKeys reads keys with numeric values.
func (r *reader) numericKeys(list []*jsonx.Obj, valuesOf func(*jsonx.Obj) ([]float64, error)) ([]model.Key, error) {
	out := make([]model.Key, 0, len(list))
	vals := make([][]float64, len(list))
	for i, k := range list {
		v, err := valuesOf(k)
		if err != nil {
			return nil, err
		}
		vals[i] = v
	}
	for i, k := range list {
		t, err := k.Num("time", 0)
		if err != nil {
			return nil, err
		}
		var next *jsonx.Obj
		nv := vals[i]
		if i+1 < len(list) {
			next = list[i+1]
			nv = vals[i+1]
		}
		curve, err := r.readCurve(k, next, vals[i], nv)
		if err != nil {
			return nil, err
		}
		out = append(out, model.Key{Time: t, V: vals[i], Curve: curve})
	}
	return out, nil
}

func sortKeys(keys []model.Key) []model.Key {
	sort.SliceStable(keys, func(i, j int) bool { return keys[i].Time < keys[j].Time })
	return keys
}

func numFields(names []string, defs []float64) func(*jsonx.Obj) ([]float64, error) {
	return func(k *jsonx.Obj) ([]float64, error) {
		out := make([]float64, len(names))
		for i, n := range names {
			v, err := k.Num(n, defs[i])
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	}
}

func (r *reader) readAnimation(name string, a *jsonx.Obj) (*model.Animation, error) {
	anim := &model.Animation{Name: name}

	bones, err := a.ObjField("bones")
	if err != nil {
		return nil, err
	}
	for _, bn := range bones.Keys() {
		b, ok := r.bone[bn]
		if !ok {
			return nil, fmt.Errorf("unknown bone %q", bn)
		}
		tls, err := bones.ObjField(bn)
		if err != nil {
			return nil, err
		}
		tl := anim.BoneTimeline(b, true)
		for _, kind := range tls.Keys() {
			list, err := objs(tls, kind)
			if err != nil {
				return nil, err
			}
			var keys []model.Key
			ch := strings.ToLower(kind)
			switch ch {
			case model.ChRotate:
				keys, err = r.numericKeys(list, func(k *jsonx.Obj) ([]float64, error) {
					v, err := k.Num("value", math.NaN())
					if err == nil && math.IsNaN(v) {
						v, err = k.Num("angle", 0)
					}
					return []float64{v}, err
				})
			case model.ChTranslate, model.ChShear:
				keys, err = r.numericKeys(list, numFields([]string{"x", "y"}, []float64{0, 0}))
			case model.ChScale:
				keys, err = r.numericKeys(list, numFields([]string{"x", "y"}, []float64{1, 1}))
			case model.ChTranslateX, model.ChTranslateY, model.ChShearX, model.ChShearY:
				keys, err = r.numericKeys(list, numFields([]string{"value"}, []float64{0}))
			case model.ChScaleX, model.ChScaleY:
				keys, err = r.numericKeys(list, numFields([]string{"value"}, []float64{1}))
			default:
				r.drop("bone timelines " + kind)
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("bone %q, %s: %w", bn, kind, err)
			}
			if len(keys) > 0 {
				tl.Ch[ch] = sortKeys(keys)
			}
		}
	}

	slots, err := a.ObjField("slots")
	if err != nil {
		return nil, err
	}
	for _, sn := range slots.Keys() {
		s, ok := r.slot[sn]
		if !ok {
			return nil, fmt.Errorf("unknown slot %q", sn)
		}
		tls, err := slots.ObjField(sn)
		if err != nil {
			return nil, err
		}
		tl := anim.SlotTimeline(s, true)
		for _, kind := range tls.Keys() {
			list, err := objs(tls, kind)
			if err != nil {
				return nil, err
			}
			switch kind {
			case "attachment":
				for _, k := range list {
					f := &fields{o: k}
					t := f.num("time", 0)
					n := f.str("name", "")
					if f.err != nil {
						return nil, f.err
					}
					tl.Attachment = append(tl.Attachment, model.AttachmentKey{Time: t, Name: n})
				}
				sort.SliceStable(tl.Attachment, func(i, j int) bool { return tl.Attachment[i].Time < tl.Attachment[j].Time })
			case "color", "rgba":
				tl.RGBA, err = r.numericKeys(list, func(k *jsonx.Obj) ([]float64, error) {
					v, _ := k.Get("color")
					return hexToColor(v, []float64{1, 1, 1, 1}), nil
				})
			case "rgb":
				tl.RGB, err = r.numericKeys(list, func(k *jsonx.Obj) ([]float64, error) {
					v, _ := k.Get("color")
					return hexToColor(v, []float64{1, 1, 1}), nil
				})
			case "alpha":
				tl.Alpha, err = r.numericKeys(list, numFields([]string{"value"}, []float64{0}))
			default:
				r.drop("slot timelines " + kind)
			}
			if err != nil {
				return nil, fmt.Errorf("slot %q, %s: %w", sn, kind, err)
			}
			tl.RGBA, tl.RGB, tl.Alpha = sortKeys(tl.RGBA), sortKeys(tl.RGB), sortKeys(tl.Alpha)
		}
	}

	readDeform := func(skin, sn, an string, list []*jsonx.Obj) error {
		if skin != "default" {
			r.drop("deform keys of skins other than default")
			return nil
		}
		s, ok := r.slot[sn]
		if !ok {
			return fmt.Errorf("deform: unknown slot %q", sn)
		}
		t := anim.DeformTimeline(s, an, true)
		for i, k := range list {
			f := &fields{o: k}
			key := model.DeformKey{Time: f.num("time", 0), Offset: f.whole("offset", 0)}
			if f.err != nil {
				return f.err
			}
			v, err := k.Nums("vertices")
			if err != nil {
				return err
			}
			key.Vertices = v
			var next *jsonx.Obj
			if i+1 < len(list) {
				next = list[i+1]
			}
			if key.Curve, err = r.readCurve(k, next, []float64{0}, []float64{1}); err != nil {
				return err
			}
			t.Keys = append(t.Keys, key)
		}
		sort.SliceStable(t.Keys, func(i, j int) bool { return t.Keys[i].Time < t.Keys[j].Time })
		return nil
	}
	// 3.8: "deform": {skin: {slot: {attachment: keys}}}.
	deform, err := a.ObjField("deform")
	if err != nil {
		return nil, err
	}
	for _, skin := range deform.Keys() {
		slotsOf, err := deform.ObjField(skin)
		if err != nil {
			return nil, err
		}
		for _, sn := range slotsOf.Keys() {
			atts, err := slotsOf.ObjField(sn)
			if err != nil {
				return nil, err
			}
			for _, an := range atts.Keys() {
				list, err := objs(atts, an)
				if err != nil {
					return nil, err
				}
				if err := readDeform(skin, sn, an, list); err != nil {
					return nil, err
				}
			}
		}
	}
	// 4.x: "attachments": {skin: {slot: {attachment: {deform: keys, sequence: keys}}}}.
	attTl, err := a.ObjField("attachments")
	if err != nil {
		return nil, err
	}
	for _, skin := range attTl.Keys() {
		slotsOf, err := attTl.ObjField(skin)
		if err != nil {
			return nil, err
		}
		for _, sn := range slotsOf.Keys() {
			atts, err := slotsOf.ObjField(sn)
			if err != nil {
				return nil, err
			}
			for _, an := range atts.Keys() {
				tls, err := atts.ObjField(an)
				if err != nil {
					return nil, err
				}
				for _, kind := range tls.Keys() {
					if kind != "deform" {
						r.drop("attachment timelines " + kind)
						continue
					}
					list, err := objs(tls, kind)
					if err != nil {
						return nil, err
					}
					if err := readDeform(skin, sn, an, list); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	dk := "drawOrder"
	if !a.Has(dk) {
		dk = "draworder"
	}
	dlist, err := objs(a, dk)
	if err != nil {
		return nil, err
	}
	for _, k := range dlist {
		t, err := k.Num("time", 0)
		if err != nil {
			return nil, err
		}
		key := model.DrawOrderKey{Time: t}
		offs, err := objs(k, "offsets")
		if err != nil {
			return nil, err
		}
		if k.Has("offsets") {
			key.Offsets = []model.DrawOffset{}
		}
		for _, o := range offs {
			f := &fields{o: o}
			sn := f.str("slot", "")
			off := f.whole("offset", 0)
			if f.err != nil {
				return nil, f.err
			}
			s, ok := r.slot[sn]
			if !ok {
				return nil, fmt.Errorf("draw order: unknown slot %q", sn)
			}
			key.Offsets = append(key.Offsets, model.DrawOffset{Slot: s, Offset: off})
		}
		anim.DrawOrder = append(anim.DrawOrder, key)
	}
	sort.SliceStable(anim.DrawOrder, func(i, j int) bool { return anim.DrawOrder[i].Time < anim.DrawOrder[j].Time })

	elist, err := objs(a, "events")
	if err != nil {
		return nil, err
	}
	for _, e := range elist {
		f := &fields{o: e}
		key := model.EventKey{Time: f.num("time", 0), Name: f.str("name", "")}
		if f.err != nil {
			return nil, f.err
		}
		if e.Has("int") {
			v := f.whole("int", 0)
			key.Int = &v
		}
		if e.Has("float") {
			v := f.num("float", 0)
			key.Float = &v
		}
		if e.Has("string") {
			v := f.str("string", "")
			key.String = &v
		}
		if f.err != nil {
			return nil, f.err
		}
		if e.Has("volume") || e.Has("balance") {
			r.drop("event audio")
		}
		if r.sk.Event(key.Name) == nil {
			return nil, fmt.Errorf("event key %q has no definition", key.Name)
		}
		anim.Events = append(anim.Events, key)
	}
	sort.SliceStable(anim.Events, func(i, j int) bool { return anim.Events[i].Time < anim.Events[j].Time })

	iks, err := a.ObjField("ik")
	if err != nil {
		return nil, err
	}
	for _, in := range iks.Keys() {
		c, ok := r.ik[in]
		if !ok {
			continue // a dropped constraint
		}
		list, err := objs(iks, in)
		if err != nil {
			return nil, err
		}
		keys, err := r.numericKeys(list, numFields([]string{"mix", "softness"}, []float64{1, 0}))
		if err != nil {
			return nil, fmt.Errorf("IK %q: %w", in, err)
		}
		t := &model.IKTimeline{IK: c}
		for i, k := range keys {
			f := &fields{o: list[i]}
			key := model.IKKey{Key: k, BendPositive: f.boolean("bendPositive", true), Compress: f.boolean("compress", false), Stretch: f.boolean("stretch", false)}
			if f.err != nil {
				return nil, f.err
			}
			t.Keys = append(t.Keys, key)
		}
		sort.SliceStable(t.Keys, func(i, j int) bool { return t.Keys[i].Time < t.Keys[j].Time })
		anim.IK = append(anim.IK, t)
	}

	for _, k := range []string{"transform", "path", "physics"} {
		if a.Has(k) {
			r.drop("animation " + k + " constraint keys")
		}
	}
	known := map[string]bool{"bones": true, "slots": true, "deform": true, "attachments": true, "drawOrder": true, "draworder": true, "events": true, "ik": true, "transform": true, "path": true, "physics": true}
	for _, k := range a.Keys() {
		if !known[k] {
			r.drop("animation field " + k)
		}
	}
	anim.Prune()
	return anim, nil
}
