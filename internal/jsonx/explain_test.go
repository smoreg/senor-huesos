// SPDX-License-Identifier: MIT OR Apache-2.0

package jsonx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

type when struct {
	Frame *int `json:"frame"`
}

// point reads itself, as a type with rules of its own does.
type point [2]float64

func (p *point) UnmarshalJSON(b []byte) error {
	var v []float64
	if err := json.Unmarshal(b, &v); err != nil || len(v) != 2 {
		return fmt.Errorf("%s is not two numbers", b)
	}
	*p = point(v)
	return nil
}

type explained struct {
	when
	Bones map[string]*struct {
		Rotate float64 `json:"rotate"`
		Reach  *point  `json:"reach"`
	} `json:"bones"`
	Ops       []json.RawMessage `json:"ops"`
	Loop      bool              `json:"loop"`
	Durations []float64         `json:"durations"`
	Steps     []when            `json:"steps"`
	Note      any               `json:"note"`
	Inner     string            `json:"-"`
}

// The words must not depend on the Go the decoder comes from: until 1.27 it left out the keys
// of maps and named embedded structs.
func TestExplain(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`{"frame": "x"}`, "frame should be a whole number, not a string"},
		{`{"frame": 1.5}`, "frame should be a whole number, not 1.5"},
		{`{"FRAME": 1.5}`, "FRAME should be a whole number, not 1.5"},
		{`{"loop": true, "bones": {"hip": {"rotate": 1}, "head": {"rotate": 1e309}}}`, "bones.head.rotate should be a number, not 1e309"},
		{`{"bones": {"head": {"reach": [1]}}}`, "bones.head.reach: [1] is not two numbers"},
		{`{"bones": {"head": 5}}`, "bones.head should be an object, not a number"},
		{`{"bones": [1]}`, "bones should be an object, not a list"},
		{`{"ops": "x"}`, "ops should be a list, not a string"},
		{`{"loop": 1}`, "loop should be true or false, not a number"},
		{`{"durations": [1, "x"]}`, "durations[1] should be a number, not a string"},
		{`{"steps": [{"frame": 1}, {"frame": true}]}`, "steps[1].frame should be a whole number, not true or false"},
		{`{"note": {"a": [1, 1e309]}}`, "note.a[1] should be a number, not 1e309"},
		{` [1]`, "it should be an object, not a list"},
		{"{\n  \"frame\": 1,\n  \"loop\" true\n}", "line 3: "},
		{`{"frame": 1`, "the JSON breaks off before its end"},
		{`{"frme": 1}`, `unknown field "frme" (fields: frame, bones, ops, loop, durations, steps, note)`},
		{`{"Inner": "x"}`, `unknown field "Inner" (fields: frame, `},
		{`{"bones": {"head": {"rotat": 1}}}`, `unknown field "rotat" in bones.head (fields: rotate, reach)`},
		{`{"steps": [{"frame": 1}, {"time": 1}]}`, `unknown field "time" in steps[1] (fields: frame)`},
	} {
		var v explained
		d := json.NewDecoder(bytes.NewReader([]byte(c.in)))
		d.DisallowUnknownFields()
		err := d.Decode(&v)
		if err == nil {
			t.Fatalf("%s: read without an error", c.in)
		}
		if got := Explain([]byte(c.in), &v, err).Error(); !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: %q, want %q", c.in, got, c.want)
		}
	}
}
