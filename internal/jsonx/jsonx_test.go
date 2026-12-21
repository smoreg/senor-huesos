// SPDX-License-Identifier: MIT OR Apache-2.0

package jsonx

import (
	"math"
	"strings"
	"testing"
)

// What is read is written back with its keys in their order, whatever its spacing was.
func TestKeepsOrder(t *testing.T) {
	in := `{"z": 1, "a": {"y": [1, 2.5, -0.000001], "b": null}, "list": [{"k": "v"}, true], "e": {}, "n": []}`
	v, err := ParseObj([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(v.Keys(), " "); got != "z a list e n" {
		t.Fatalf("keys %q", got)
	}
	once := Marshal(v)
	again, err := ParseObj(once)
	if err != nil {
		t.Fatalf("%v in\n%s", err, once)
	}
	if string(Marshal(again)) != string(once) {
		t.Fatalf("written twice it differs:\n%s\n%s", once, Marshal(again))
	}
	if !strings.Contains(string(once), "[1, 2.5, 0]") && !strings.Contains(string(once), "[1,2.5,0]") {
		t.Fatalf("numbers are rounded and kept on one line:\n%s", once)
	}
}

func TestRefuses(t *testing.T) {
	for in, want := range map[string]string{
		`{"a": 1} x`:                  "line 1: extra data",
		"{\"a\": 1}\n\n{}":            "line 3: extra data",
		`[1]`:                         "expected a JSON object",
		"{\"b\": 2,\n\"a\": }":        "line 2: ",
		"{\"b\": 2,\n\"a\" 1}":        "line 2: ",
		"{\n\"b\": 2,\n\"a\": nul\n}": "line 3: ",
		`{"a": 1`:                     "breaks off",
		`{"a": `:                      "breaks off",
		`{"a": "x`:                    "breaks off",
		`{"a": [1, `:                  "breaks off",
		``:                            "breaks off",
		`{"a": 1e999}`:                "out of range",
		strings.Repeat(`[`, 1000000):  "deep in each other",
		strings.Repeat(`{"a":`, 200):  "deep in each other",
	} {
		if _, err := ParseObj([]byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.20s: error %v, want %q", in, err, want)
		}
	}
}

func TestFieldTypes(t *testing.T) {
	o, err := ParseObj([]byte(`{"n": 1, "s": "x", "b": true, "o": {}, "a": [1, "x"], "nil": null}`))
	if err != nil {
		t.Fatal(err)
	}
	if v, err := o.Num("nil", 7); v != 7 || err != nil {
		t.Errorf("a null number: %g, %v", v, err)
	}
	if v, err := o.Num("none", 7); v != 7 || err != nil {
		t.Errorf("a missing number: %g, %v", v, err)
	}
	for name, err := range map[string]error{
		"a number": second(o.Num("s", 0)), "a string": second(o.Str("n", "")), "true or false": second(o.Bool("n", false)),
		"an object": second(o.ObjField("a")), "an array": second(o.Arr("o")), "hold numbers": second(o.Nums("a")),
	} {
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: error %v", name, err)
		}
	}
	o.Delete("s")
	o.Set("n", 2.0)
	if got := strings.Join(o.Keys(), " "); got != "n b o a nil" {
		t.Errorf("keys %q", got)
	}
}

func second[T any](_ T, err error) error { return err }

func TestNum(t *testing.T) {
	for v, want := range map[float64]string{
		0.1 + 0.2: "0.3", -0.0000001: "0", 1e6: "1000000", 12.345678: "12.34568", math.Inf(1): "0", math.NaN(): "0",
	} {
		if got := Num(v); got != want {
			t.Errorf("Num(%g) = %s, want %s", v, got, want)
		}
	}
}
