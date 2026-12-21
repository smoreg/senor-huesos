// SPDX-License-Identifier: MIT OR Apache-2.0

// Package kit builds a rig from a kit: a folder of part images drawn in place on one canvas,
// with joints.json giving the canvas, the root, the joints, the draw order and the hands.
package kit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/smoreg/senor-huesos/internal/geom"
	"github.com/smoreg/senor-huesos/internal/jsonx"
	"github.com/smoreg/senor-huesos/internal/meshgen"
	"github.com/smoreg/senor-huesos/internal/model"
	"github.com/smoreg/senor-huesos/internal/par"
	"github.com/smoreg/senor-huesos/internal/pose"
	"github.com/smoreg/senor-huesos/internal/project"
)

// Kit is a kit's joints.json.
type Kit struct {
	Dir        string
	Canvas     geom.Pair            `json:"canvas"`
	Root       geom.Pair            `json:"root_px"`
	Joints     map[string]geom.Pair `json:"joints"`
	Order      []string             `json:"order"`
	Parts      map[string]PartDef   `json:"parts"`
	Hands      map[string]HandDef   `json:"hands"`
	ActiveHand string               `json:"active_hand"`
	YAxis      string               `json:"y_axis"`

	within string // the folder its files lie in, wherever links lead ("": no limit)
}

// PartDef is a part of the kit.
type PartDef struct {
	File       string     `json:"file"`
	ShoulderPx *geom.Pair `json:"shoulder_px"`
	FollowPart string     `json:"follow_part"`
}

// HandDef is a drawn variant of the near hand: palm and fingers layers around the held item.
type HandDef struct {
	WristPx geom.Pair `json:"wrist_px"`
	GripPx  geom.Pair `json:"grip_px"`
	Palm    string    `json:"palm"`
	Fingers string    `json:"fingers"`
}

// Read loads a kit folder. Its files must lie within a folder, wherever links lead ("" for no
// limit).
func Read(within, dir string) (*Kit, error) {
	k := &Kit{within: within}
	path, err := project.Inside(within, filepath.Join(dir, "joints.json"))
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("not a kit (no joints.json): %w", err)
	}
	if err := json.Unmarshal(data, k); err != nil {
		return nil, fmt.Errorf("joints.json: %w", jsonx.Explain(data, k, err))
	}
	k.Dir = dir
	if k.YAxis != "" && k.YAxis != "down" {
		return nil, fmt.Errorf("joints.json: y_axis %q (only \"down\" is supported)", k.YAxis)
	}
	if k.Canvas[0] <= 0 || k.Canvas[1] <= 0 {
		return nil, fmt.Errorf("joints.json: no canvas size")
	}
	var missing []string
	for _, j := range RequiredJoints {
		if _, ok := k.Joints[j]; !ok {
			missing = append(missing, j)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("joints.json lacks joints: %s", strings.Join(missing, ", "))
	}
	if len(k.Order) == 0 {
		return nil, fmt.Errorf("joints.json: empty order")
	}
	for _, n := range k.Order {
		if _, ok := k.Parts[n]; !ok {
			return nil, fmt.Errorf("joints.json: %q is in order but not in parts", n)
		}
	}
	files := []string{}
	for _, p := range k.Parts {
		files = append(files, p.File)
	}
	for _, h := range k.Hands {
		files = append(files, h.Palm, h.Fingers)
	}
	sort.Strings(files) // the same one is named every time
	for _, f := range files {
		if f != "" && !filepath.IsLocal(filepath.FromSlash(f)) {
			return nil, fmt.Errorf("joints.json: file %q lies outside the kit", f)
		}
	}
	return k, nil
}

// RequiredJoints are the joints a humanoid kit must give.
var RequiredJoints = []string{
	"neck", "waist",
	"shoulder_near", "elbow_near", "wrist_near", "shoulder_far", "elbow_far", "wrist_far",
	"hip_near", "knee_near", "ankle_near", "hip_far", "knee_far", "ankle_far",
}

// Binding says which bone a part rides and, for a part that bends, the bones its mesh is
// weighted to (in the order parent first).
type Binding struct {
	Bone    string   `json:"bone"`
	Weights []string `json:"weights,omitempty"`
	Soft    float64  `json:"soft,omitempty"` // half-width of the bend zone at its joints, px
}

// Options for building.
type Options struct {
	Bind    map[string]Binding `json:"bind,omitempty"`    // per part, over the defaults
	Skip    []string           `json:"skip,omitempty"`    // parts to leave out
	Spacing float64            `json:"spacing,omitempty"` // mesh lattice step in px (default 24)
}

// PartReport describes a built part.
type PartReport struct {
	Part      string   `json:"part"`
	Bone      string   `json:"bone"`
	Mesh      bool     `json:"mesh"`
	Weights   []string `json:"weights,omitempty"`
	Vertices  int      `json:"vertices,omitempty"`
	Triangles int      `json:"triangles,omitempty"`
	Under     int      `json:"vertices_under_armour,omitempty"` // vertices given to a rigid part drawn over them
	Size      [2]int   `json:"size"`
}

// Report says what was built.
type Report struct {
	Points   map[string][2]float64 `json:"points"` // canvas px of the joints and bone ends
	Bones    []string              `json:"bones"`
	IK       []string              `json:"ik"`
	Parts    []PartReport          `json:"parts"`
	Variants []string              `json:"hand_variants,omitempty"`
}

// Part is a loaded part image, cropped to what is visible.
type Part struct {
	Name   string
	Img    *image.NRGBA // cropped
	Offset [2]int       // canvas px of the crop's top-left
}

func (p *Part) AlphaAt(cx, cy float64) uint8 {
	x, y := int(math.Floor(cx))-p.Offset[0], int(math.Floor(cy))-p.Offset[1]
	b := p.Img.Bounds()
	if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
		return 0
	}
	return p.Img.Pix[y*p.Img.Stride+4*x+3]
}

// Visible returns the canvas px of the part's visible pixels (alpha > 128).
func (p *Part) Visible() []geom.Vec {
	var out []geom.Vec
	b := p.Img.Bounds()
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			if p.Img.Pix[y*p.Img.Stride+4*x+3] > 128 {
				out = append(out, geom.Vec{X: float64(p.Offset[0]+x) + 0.5, Y: float64(p.Offset[1]+y) + 0.5})
			}
		}
	}
	return out
}

func centroid(pts []geom.Vec) geom.Vec {
	var s geom.Vec
	for _, p := range pts {
		s = s.Add(p)
	}
	return s.Scale(1 / float64(max(1, len(pts))))
}

func farthest(pts []geom.Vec, from geom.Vec) geom.Vec {
	best, far := -1.0, from
	for _, p := range pts {
		if d := p.Dist(from); d > best {
			best, far = d, p
		}
	}
	return far
}

// LoadPart reads a canvas-sized image and crops it to its visible pixels plus a transparent
// border of meshgen.Border px, padding past the canvas edge where the part touches it.
func LoadPart(name, path string, canvas [2]float64) (*Part, error) {
	img, err := project.LoadPNG(path)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	if b.Dx() != int(canvas[0]) || b.Dy() != int(canvas[1]) {
		return nil, fmt.Errorf("%s is %dx%d, the canvas is %.0fx%.0f", filepath.Base(path), b.Dx(), b.Dy(), canvas[0], canvas[1])
	}
	n, ok := img.(*image.NRGBA)
	if !ok {
		n = image.NewNRGBA(b)
		draw.Draw(n, b, img, b.Min, draw.Src)
	}
	minX, minY, maxX, maxY := b.Dx(), b.Dy(), -1, -1
	for y := 0; y < b.Dy(); y++ {
		row := n.Pix[y*n.Stride:]
		for x := 0; x < b.Dx(); x++ {
			if row[4*x+3] > 2 {
				minX, maxX = min(minX, x), max(maxX, x)
				minY, maxY = min(minY, y), max(maxY, y)
			}
		}
	}
	if maxX < 0 {
		return nil, fmt.Errorf("%s is empty", filepath.Base(path))
	}
	e := meshgen.Border
	r := image.Rect(minX-e, minY-e, maxX+1+e, maxY+1+e)
	crop := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(crop, crop.Bounds(), n, r.Min, draw.Src) // what lies past the canvas stays transparent
	// Transparent pixels carry no colour.
	for i := 0; i < len(crop.Pix); i += 4 {
		if crop.Pix[i+3] == 0 {
			crop.Pix[i], crop.Pix[i+1], crop.Pix[i+2] = 0, 0, 0
		}
	}
	return &Part{Name: name, Img: crop, Offset: [2]int{r.Min.X, r.Min.Y}}, nil
}

// DefaultBinding is the binding of a part by its name, for kits with the usual part names.
func DefaultBinding(k *Kit, name string) (Binding, bool) {
	if f := k.Parts[name].FollowPart; f != "" {
		b, ok := DefaultBinding(k, f)
		return Binding{Bone: b.Bone}, ok
	}
	switch {
	case name == "pelvis":
		return Binding{Bone: "pelvis", Weights: []string{"pelvis", "thigh_near", "thigh_far"}}, true
	case name == "torso" || strings.HasPrefix(name, "torso_"):
		return Binding{Bone: "torso", Weights: []string{"pelvis", "torso"}}, true
	case name == "helmet" || name == "head":
		return Binding{Bone: "head"}, true
	case name == "belt" || name == "tasset_back" || name == "tasset_front":
		return Binding{Bone: "pelvis"}, true
	case strings.HasPrefix(name, "hand_near"):
		return Binding{Bone: "hand_near"}, true
	case strings.HasPrefix(name, "hand_open") || strings.HasPrefix(name, "hand_far"):
		return Binding{Bone: "hand_far"}, true
	case name == "cane" || name == "weapon":
		return Binding{Bone: "cane"}, true
	}
	i := strings.LastIndex(name, "_")
	if i < 0 {
		return Binding{}, false
	}
	kind, s := name[:i], name[i+1:]
	if s != "near" && s != "far" {
		return Binding{}, false
	}
	switch kind {
	case "trouser":
		return Binding{Bone: "thigh_" + s, Weights: []string{"pelvis", "thigh_" + s, "shin_" + s}}, true
	case "boot":
		return Binding{Bone: "foot_" + s}, true
	case "greave":
		return Binding{Bone: "shin_" + s}, true
	case "kneecap":
		return Binding{Bone: "thigh_" + s}, true
	case "tasset":
		return Binding{Bone: "pelvis", Weights: []string{"pelvis", "thigh_" + s}}, true
	case "sleeve":
		return Binding{Bone: "upper_arm_" + s, Weights: []string{"torso", "upper_arm_" + s, "forearm_" + s}}, true
	case "bracer":
		return Binding{Bone: "forearm_" + s}, true
	case "elbow_cop":
		return Binding{Bone: "upper_arm_" + s}, true
	case "pauldron":
		return Binding{Bone: "pauldron_" + s}, true
	}
	return Binding{}, false
}

type boneDef struct {
	name, parent string
	from, to     string // points
}

// bonePlan lists the bones in creation order (parents first).
func bonePlan(hasPauldron map[string]bool, hasCane bool) []boneDef {
	plan := []boneDef{
		{"pelvis", "root", "pelvis_mid", "waist"},
		{"torso", "pelvis", "waist", "neck"},
		{"head", "torso", "neck", "head_top"},
	}
	for _, s := range []string{"near", "far"} {
		plan = append(plan,
			boneDef{"thigh_" + s, "pelvis", "hip_" + s, "knee_" + s},
			boneDef{"shin_" + s, "thigh_" + s, "knee_" + s, "ankle_" + s},
			boneDef{"foot_" + s, "root", "ankle_" + s, "toe_" + s},
			boneDef{"upper_arm_" + s, "torso", "shoulder_" + s, "elbow_" + s},
			boneDef{"forearm_" + s, "upper_arm_" + s, "elbow_" + s, "wrist_" + s},
			boneDef{"hand_" + s, "forearm_" + s, "wrist_" + s, "tip_" + s},
		)
		if hasPauldron[s] {
			plan = append(plan, boneDef{"pauldron_" + s, "torso", "pauldron_" + s, "pauldron_tip_" + s})
		}
	}
	if hasCane {
		plan = append(plan, boneDef{"cane", "hand_near", "grip", "cane_tip"})
	}
	return plan
}

// part reads a picture of the kit as a part.
func (k *Kit) part(name, file string) (*Part, error) {
	path, err := project.Inside(k.within, filepath.Join(k.Dir, filepath.FromSlash(file)))
	if err != nil {
		return nil, err
	}
	return LoadPart(name, path, k.Canvas)
}

// Rig is a rig built from a kit, not written yet.
type Rig struct {
	Project  *project.Project
	Report   *Report
	pictures []picture
}

type picture struct {
	file string // path in the project
	data []byte
}

// Write puts the rig's pictures in dir, which must not hold a project yet, and makes it the
// project's folder.
func (r *Rig) Write(dir string) error {
	if err := project.Vacant(dir); err != nil {
		return err
	}
	r.Project.Dir = dir
	for _, p := range r.pictures {
		if err := r.Project.WriteNew(filepath.Join(dir, filepath.FromSlash(p.file)), p.data); err != nil {
			return err
		}
	}
	return nil
}

// Build makes a rig from the kit.
func Build(k *Kit, o Options) (*Rig, error) {
	if o.Spacing <= 0 {
		o.Spacing = 24
	}
	skip := map[string]bool{}
	for _, s := range o.Skip {
		if _, ok := k.Parts[s]; !ok {
			return nil, fmt.Errorf("skip: no part %q", s)
		}
		skip[s] = true
	}
	for _, n := range project.SortedKeys(o.Bind) {
		if _, ok := k.Parts[n]; !ok {
			return nil, fmt.Errorf("bind: no part %q", n)
		}
	}
	var order []string
	for _, n := range k.Order {
		if !skip[n] {
			order = append(order, n)
		}
	}

	// Hand variants: the near hand's palm and fingers parts get every drawn variant.
	variants := []string{}
	if len(k.Hands) > 0 {
		for v := range k.Hands {
			variants = append(variants, v)
		}
		sort.Strings(variants)
		if _, ok := k.Hands[k.ActiveHand]; !ok {
			return nil, fmt.Errorf("active_hand %q is not among the hands", k.ActiveHand)
		}
	}
	handLayer := func(name string) string { // "palm" or "fingers" for the near hand's layers
		switch {
		case len(variants) > 0 && strings.HasPrefix(name, "hand_near") && strings.HasSuffix(name, "palm"):
			return "palm"
		case len(variants) > 0 && strings.HasPrefix(name, "hand_near") && strings.HasSuffix(name, "fingers"):
			return "fingers"
		}
		return ""
	}

	// Load and crop every image (a few at a time: they are canvas-sized).
	type job struct{ key, file string }
	var jobs []job
	for _, n := range order {
		if layer := handLayer(n); layer != "" {
			for _, v := range variants {
				f := k.Hands[v].Palm
				if layer == "fingers" {
					f = k.Hands[v].Fingers
				}
				jobs = append(jobs, job{n + "_" + v, f})
			}
			continue
		}
		jobs = append(jobs, job{n, k.Parts[n].File})
	}
	loaded, errs := make([]*Part, len(jobs)), make([]error, len(jobs))
	par.Do(len(jobs), func(i int) {
		loaded[i], errs[i] = k.part(jobs[i].key, jobs[i].file)
	})
	parts := map[string]*Part{}
	for i, j := range jobs {
		if errs[i] != nil {
			return nil, fmt.Errorf("part %s: %w", j.key, errs[i])
		}
		parts[j.key] = loaded[i]
	}
	partFor := func(n string) *Part { // a part's image (the active variant for hand layers)
		if handLayer(n) != "" {
			return parts[n+"_"+k.ActiveHand]
		}
		return parts[n]
	}
	find := func(names ...string) *Part {
		for _, n := range names {
			if p := partFor(n); p != nil {
				return p
			}
		}
		return nil
	}

	// Points (canvas px): the kit's joints and the ends of bones derived from the parts.
	P := map[string]geom.Vec{}
	for n, v := range k.Joints {
		P[n] = geom.Vec{X: v[0], Y: v[1]}
	}
	P["pelvis_mid"] = P["hip_near"].Add(P["hip_far"]).Scale(0.5)
	if h := find("helmet", "head"); h != nil {
		P["head_top"] = P["neck"].Add(centroid(h.Visible()).Sub(P["neck"]).Scale(2))
	} else {
		P["head_top"] = P["neck"].Add(geom.Vec{Y: -P["neck"].Dist(P["waist"]) * 0.6})
	}
	for _, s := range []string{"near", "far"} {
		ankle := P["ankle_"+s]
		if b := find("boot_" + s); b != nil {
			pts := b.Visible()
			ys := make([]float64, len(pts))
			for i, p := range pts {
				ys[i] = p.Y
			}
			sort.Float64s(ys)
			mid := ys[len(ys)/2]
			var low []geom.Vec
			for _, p := range pts {
				if p.Y > mid {
					low = append(low, p)
				}
			}
			P["toe_"+s] = farthest(low, ankle)
		} else {
			P["toe_"+s] = ankle.Add(geom.Vec{X: 40})
		}
	}
	grip := geom.Vec{}
	hasGrip := false
	if h, ok := k.Hands[k.ActiveHand]; ok {
		grip = geom.Vec{X: h.GripPx[0], Y: h.GripPx[1]}
		hasGrip = true
		P["grip"] = grip
		P["tip_near"] = P["wrist_near"].Add(grip.Sub(P["wrist_near"]).Scale(1.6))
	} else if h := find("hand_near", "hand_near_palm"); h != nil {
		P["tip_near"] = farthest(h.Visible(), P["wrist_near"])
	} else {
		P["tip_near"] = P["wrist_near"].Add(P["wrist_near"].Sub(P["elbow_near"]).Scale(0.5))
	}
	if h := find("hand_open", "hand_open_far", "hand_far"); h != nil {
		P["tip_far"] = farthest(h.Visible(), P["wrist_far"])
	} else {
		P["tip_far"] = P["wrist_far"].Add(P["wrist_far"].Sub(P["elbow_far"]).Scale(0.5))
	}
	hasPauldron := map[string]bool{}
	for _, s := range []string{"near", "far"} {
		def, ok := k.Parts["pauldron_"+s]
		if !ok || skip["pauldron_"+s] || def.ShoulderPx == nil {
			continue
		}
		sh := geom.Vec{X: def.ShoulderPx[0], Y: def.ShoulderPx[1]}
		P["pauldron_"+s] = sh
		P["pauldron_tip_"+s] = sh.Add(centroid(parts["pauldron_"+s].Visible()).Sub(sh).Scale(2))
		hasPauldron[s] = true
	}
	hasCane := false
	if c := parts["cane"]; c != nil && hasGrip {
		far := farthest(c.Visible(), grip)
		P["cane_tip"] = grip.Add(far.Sub(grip).Norm().Scale(300))
		hasCane = true
	}

	// Bones.
	cv := geom.Canvas{Root: geom.Vec{X: k.Root[0], Y: k.Root[1]}}
	W := func(n string) geom.Vec { return cv.ToWorld(P[n]) }
	sk := model.New()
	type frame struct {
		o   geom.Vec
		rot float64
	}
	world := map[string]frame{"root": {}}
	rep := &Report{Bones: []string{"root"}, Variants: variants}
	for _, b := range bonePlan(hasPauldron, hasCane) {
		pf := world[b.parent]
		o, t := W(b.from), W(b.to)
		ang := t.Sub(o).Angle()
		rel := o.Sub(pf.o)
		c, s := math.Cos(-pf.rot*geom.Deg), math.Sin(-pf.rot*geom.Deg)
		sk.Bones = append(sk.Bones, &model.Bone{
			Name: b.name, Parent: sk.BoneIndex(b.parent), Length: geom.Round(o.Dist(t), 3),
			X: geom.Round(rel.X*c-rel.Y*s, 4), Y: geom.Round(rel.X*s+rel.Y*c, 4),
			Rotation: geom.Round(geom.WrapDeg(ang-pf.rot), 4), ScaleX: 1, ScaleY: 1, Inherit: model.InheritNormal,
		})
		world[b.name] = frame{o, ang}
		rep.Bones = append(rep.Bones, b.name)
	}
	// Use the evaluated setup pose from here on (it includes the rounding above).
	setup := pose.New(sk)

	// Slots and attachments in draw order.
	bindings := map[string]Binding{}
	var unknown []string
	for _, n := range order {
		b, ok := o.Bind[n]
		if !ok {
			b, ok = DefaultBinding(k, n)
		}
		if !ok {
			unknown = append(unknown, n)
			continue
		}
		if sk.BoneIndex(b.Bone) < 0 {
			return nil, fmt.Errorf("part %q: bone %q does not exist (bones: %s)", n, b.Bone, strings.Join(rep.Bones, ", "))
		}
		for _, wb := range b.Weights {
			if sk.BoneIndex(wb) < 0 {
				return nil, fmt.Errorf("part %q: weight bone %q does not exist", n, wb)
			}
		}
		bindings[n] = b
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("no binding for parts %s: give them in bind, e.g. {\"%s\": {\"bone\": \"torso\"}}; bones: %s",
			strings.Join(unknown, ", "), unknown[0], strings.Join(rep.Bones, ", "))
	}

	pr := &project.Project{Within: k.within, Sk: sk, Meta: &project.Meta{Format: 1, Canvas: k.Canvas, Root: k.Root}}
	rep.Points = map[string][2]float64{}
	for n, v := range P {
		rep.Points[n] = [2]float64{geom.Round(v.X, 1), geom.Round(v.Y, 1)}
	}
	var pictures []picture
	put := func(file string, img image.Image) error {
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			return err
		}
		pictures = append(pictures, picture{file, b.Bytes()})
		return nil
	}

	white := [4]float64{1, 1, 1, 1}
	for oi, n := range order {
		b := bindings[n]
		bi := sk.BoneIndex(b.Bone)
		slot := &model.Slot{Name: n, Bone: bi, Color: white, Blend: "normal"}
		type att struct{ name, image string }
		var atts []att
		if layer := handLayer(n); layer != "" {
			for _, v := range variants {
				atts = append(atts, att{v, n + "_" + v})
			}
			slot.Attachment = k.ActiveHand
		} else {
			atts = []att{{n, n}}
			slot.Attachment = n
		}
		for _, a := range atts {
			p := parts[a.image]
			if err := put("images/"+a.image+".png", p.Img); err != nil {
				return nil, err
			}
			size := p.Img.Bounds().Size()
			path := ""
			if a.image != a.name {
				path = a.image
			}
			r := PartReport{Part: a.image, Bone: b.Bone, Size: [2]int{size.X, size.Y}}
			if len(b.Weights) == 0 {
				ra := RegionAttachment(setup, cv, p, bi)
				ra.Name, ra.Path = a.name, path
				slot.Attachments = append(slot.Attachments, ra)
			} else {
				// Rigid parts drawn over this one, riding one of its weight bones: the cloth
				// under them moves with them.
				var covers []Cover
				for _, n := range order[oi+1:] {
					ob := bindings[n]
					if len(ob.Weights) > 0 {
						continue
					}
					if q := partFor(n); q != nil {
						covers = append(covers, Cover{Alpha: func(w geom.Vec) uint8 { c := cv.ToCanvas(w); return q.AlphaAt(c.X, c.Y) }, Bone: ob.Bone})
					}
				}
				off := geom.Vec{X: float64(p.Offset[0]), Y: float64(p.Offset[1])}
				toWorld := func(px geom.Vec) geom.Vec { return cv.ToWorld(off.Add(px)) }
				ma, under, err := MeshAttachment(sk, setup, p.Img, toWorld, b, covers, o.Spacing)
				if err != nil {
					return nil, fmt.Errorf("part %q: %w", n, err)
				}
				ma.Name, ma.Path = a.name, path
				slot.Attachments = append(slot.Attachments, ma)
				r.Mesh, r.Weights, r.Vertices, r.Triangles, r.Under = true, b.Weights, len(ma.UVs)/2, len(ma.Triangles)/3, under
			}
			rep.Parts = append(rep.Parts, r)
		}
		sk.Slots = append(sk.Slots, slot)
	}

	// Legs: two-bone IK to the foot bones, bending the way the knee is drawn.
	for _, s := range []string{"near", "far"} {
		ik := &model.IK{Name: "leg_" + s, Bones: []int{sk.BoneIndex("thigh_" + s), sk.BoneIndex("shin_" + s)}, Target: sk.BoneIndex("foot_" + s), Mix: 1, BendPositive: true}
		sk.IK = append(sk.IK, ik)
		if err := chooseBend(sk, ik, W("knee_"+s)); err != nil {
			return nil, err
		}
		rep.IK = append(rep.IK, ik.Name)
	}

	pr.Meta.Feet = []string{"foot_near", "foot_far"}
	if hasCane {
		pr.Meta.Grips = []project.Grip{{Hand: "hand_near", Item: "cane", Point: [2]float64{geom.Round(grip.X, 2), geom.Round(grip.Y, 2)}}}
	}
	// The kit's assembled picture is the reference for the setup pose.
	for _, ref := range []string{"assembled_with_inners.png", "assembled.png"} {
		if _, err := os.Stat(filepath.Join(k.Dir, ref)); err != nil {
			continue
		}
		p, err := k.part("setup", ref)
		if err != nil {
			return nil, fmt.Errorf("reference %s: %w", ref, err)
		}
		if err := put("refs/setup.png", p.Img); err != nil {
			return nil, err
		}
		pr.Meta.Refs = map[string]*project.Ref{"setup": {Image: "refs/setup.png", Offset: [2]float64{float64(p.Offset[0]), float64(p.Offset[1])}}}
		break
	}
	if err := sk.Validate(); err != nil {
		return nil, fmt.Errorf("built rig is invalid: %w", err)
	}
	return &Rig{Project: pr, Report: rep, pictures: pictures}, nil
}

// chooseBend sets the IK bend direction that keeps the knee where it is drawn.
func chooseBend(sk *model.Skeleton, ik *model.IK, knee geom.Vec) error {
	shin := ik.Bones[1]
	best, bestD := true, math.Inf(1)
	for _, bend := range []bool{true, false} {
		ik.BendPositive = bend
		d := pose.New(sk).World[shin].Origin().Dist(knee)
		if d < bestD {
			best, bestD = bend, d
		}
	}
	ik.BendPositive = best
	if bestD > 0.5 {
		return fmt.Errorf("IK %s moves the knee %.2f px from where it is drawn", ik.Name, bestD)
	}
	return nil
}

// RegionAttachment makes a rigid picture: a region on bone b of the setup pose, where the part
// was drawn, upright on the canvas.
func RegionAttachment(setup *pose.Pose, cv geom.Canvas, p *Part, b int) *model.Attachment {
	size := p.Img.Bounds().Size()
	c := cv.ToWorld(geom.Vec{X: float64(p.Offset[0]) + float64(size.X)/2, Y: float64(p.Offset[1]) + float64(size.Y)/2})
	m := setup.World[b]
	loc := m.Inverse().Apply(c)
	return &model.Attachment{
		Name: p.Name, Type: model.Region, Color: [4]float64{1, 1, 1, 1},
		X: geom.Round(loc.X, 4), Y: geom.Round(loc.Y, 4), Rotation: geom.Round(-m.Rotation(), 4),
		ScaleX: 1, ScaleY: 1, Width: float64(size.X), Height: float64(size.Y),
	}
}

// Cover is a rigid part drawn over a bending one: the vertices under it that its bone moves
// at all (in its own segment or across its joint) ride that bone alone, so the cloth does not
// slip out from under the plate as the joint bends. Vertices of other segments that the plate
// happens to overlap in the drawing keep their weights.
type Cover struct {
	Alpha func(world geom.Vec) uint8 // the cover's alpha at a world point of the setup pose
	Bone  string
}

// MeshAttachment builds a weighted mesh over a picture that bends: an outline mesh of img,
// weighted to b.Weights across their joints. toWorld places image pixels in the setup pose.
// Vertices under a cover that the cover's bone moves at all ride that bone alone (see Cover);
// the count of such vertices is returned.
func MeshAttachment(sk *model.Skeleton, setup *pose.Pose, img *image.NRGBA, toWorld func(px geom.Vec) geom.Vec, b Binding, covers []Cover, spacing float64) (*model.Attachment, int, error) {
	if !(b.Soft >= 0 && b.Soft <= 10000) {
		return nil, 0, fmt.Errorf("soft %g: the half-width of the bend zone, 0 to 10000 px", b.Soft)
	}
	if spacing < 0 {
		return nil, 0, fmt.Errorf("spacing %g: how far apart the mesh points are, more than 0 px", spacing)
	}
	size := img.Bounds().Size()
	alpha := make([]uint8, size.X*size.Y)
	for y := range size.Y {
		for x := range size.X {
			alpha[y*size.X+x] = img.Pix[y*img.Stride+4*x+3]
		}
	}
	m, err := meshgen.FromAlpha(alpha, size.X, size.Y, meshgen.Options{Spacing: spacing})
	if err != nil {
		return nil, 0, err
	}
	// The weight bones in the setup pose, each with its parent in the list.
	idx := make([]int, len(b.Weights))
	wb := make([]meshgen.WBone, len(b.Weights))
	for i, n := range b.Weights {
		bi := sk.BoneIndex(n)
		if bi < 0 {
			return nil, 0, fmt.Errorf("no bone %q", n)
		}
		idx[i] = bi
		w := setup.World[bi]
		wb[i] = meshgen.WBone{Origin: w.Origin(), Tip: w.Apply(geom.Vec{X: sk.Bones[bi].Length}), Parent: -1, Soft: b.Soft}
	}
	for i := range wb {
		for a := sk.Bones[idx[i]].Parent; a >= 0 && wb[i].Parent < 0; a = sk.Bones[a].Parent {
			for j := range idx {
				if idx[j] == a {
					wb[i].Parent = j
				}
			}
		}
	}
	tops := 0
	for _, x := range wb {
		if x.Parent < 0 {
			tops++
		}
	}
	if tops != 1 {
		return nil, 0, fmt.Errorf("weight bones %v must hang from one of them", b.Weights)
	}
	type cov struct {
		alpha func(geom.Vec) uint8
		bone  int
	}
	var cs []cov
	for _, c := range covers {
		for i, wn := range b.Weights {
			if wn == c.Bone {
				cs = append(cs, cov{c.Alpha, i})
			}
		}
	}
	att := &model.Attachment{Type: model.Mesh, Color: [4]float64{1, 1, 1, 1}, Width: float64(size.X), Height: float64(size.Y), Hull: m.Hull}
	under := 0
	for _, pt := range m.Points {
		v := toWorld(pt)
		shares := meshgen.JointWeights(v, wb, 0)
		pin := -1
		for _, c := range cs { // the topmost cover wins
			if shares[c.bone] > 0.01 && c.alpha(v) > 128 {
				pin = c.bone
			}
		}
		if pin >= 0 {
			shares = make([]float64, len(wb))
			shares[pin] = 1
			under++
		}
		shares = meshgen.Prune(shares, 4, 0.005)
		var ws []model.Weight
		for i, s := range shares {
			if s <= 0 {
				continue
			}
			loc := setup.World[idx[i]].Inverse().Apply(v)
			ws = append(ws, model.Weight{Bone: idx[i], X: geom.Round(loc.X, 3), Y: geom.Round(loc.Y, 3), W: geom.Round(s, 5)})
		}
		// Rounding can leave the sum a hair off 1: put the difference on the largest share.
		sum := 0.0
		big := 0
		for i, w := range ws {
			sum += w.W
			if w.W > ws[big].W {
				big = i
			}
		}
		ws[big].W = geom.Round(ws[big].W+1-sum, 5)
		att.Weights = append(att.Weights, ws)
		att.UVs = append(att.UVs, geom.Round(pt.X/float64(size.X), 5), geom.Round(pt.Y/float64(size.Y), 5))
	}
	att.Triangles = m.Tris
	return att, under, nil
}
