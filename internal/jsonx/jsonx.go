// SPDX-License-Identifier: MIT OR Apache-2.0

// Package jsonx reads JSON keeping the order of object keys and writes it in a canonical,
// diff-friendly form: objects one key per line, arrays of numbers and strings on one line,
// numbers rounded to 5 decimals.
package jsonx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// Obj is a JSON object with ordered keys.
type Obj struct {
	keys []string
	vals map[string]any
}

// NewObj returns an empty object.
func NewObj() *Obj { return &Obj{vals: map[string]any{}} }

// Set sets a key, keeping its position if it exists.
func (o *Obj) Set(k string, v any) *Obj {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
	return o
}

// Get returns a value and whether the key exists.
func (o *Obj) Get(k string) (any, bool) {
	if o == nil {
		return nil, false
	}
	v, ok := o.vals[k]
	return v, ok
}

// Has reports whether the key exists.
func (o *Obj) Has(k string) bool { _, ok := o.Get(k); return ok }

// Delete removes a key.
func (o *Obj) Delete(k string) {
	if _, ok := o.vals[k]; !ok {
		return
	}
	delete(o.vals, k)
	for i, x := range o.keys {
		if x == k {
			o.keys = append(o.keys[:i], o.keys[i+1:]...)
			break
		}
	}
}

// Keys returns the keys in order.
func (o *Obj) Keys() []string {
	if o == nil {
		return nil
	}
	return o.keys
}

// Len is the number of keys.
func (o *Obj) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// Num returns a number field, or def when it is missing. A field of another type is an error.
func (o *Obj) Num(k string, def float64) (float64, error) {
	v, ok := o.Get(k)
	if !ok || v == nil {
		return def, nil
	}
	f, ok := v.(float64)
	if !ok {
		return def, fmt.Errorf("%q should be a number", k)
	}
	return f, nil
}

// Str returns a string field, or def when it is missing.
func (o *Obj) Str(k string, def string) (string, error) {
	v, ok := o.Get(k)
	if !ok || v == nil {
		return def, nil
	}
	s, ok := v.(string)
	if !ok {
		return def, fmt.Errorf("%q should be a string", k)
	}
	return s, nil
}

// Bool returns a boolean field, or def when it is missing.
func (o *Obj) Bool(k string, def bool) (bool, error) {
	v, ok := o.Get(k)
	if !ok || v == nil {
		return def, nil
	}
	b, ok := v.(bool)
	if !ok {
		return def, fmt.Errorf("%q should be true or false", k)
	}
	return b, nil
}

// ObjField returns an object field, or nil when it is missing.
func (o *Obj) ObjField(k string) (*Obj, error) {
	v, ok := o.Get(k)
	if !ok || v == nil {
		return nil, nil
	}
	x, ok := v.(*Obj)
	if !ok {
		return nil, fmt.Errorf("%q should be an object", k)
	}
	return x, nil
}

// Arr returns an array field, or nil when it is missing.
func (o *Obj) Arr(k string) ([]any, error) {
	v, ok := o.Get(k)
	if !ok || v == nil {
		return nil, nil
	}
	x, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%q should be an array", k)
	}
	return x, nil
}

// Nums returns an array field of numbers.
func (o *Obj) Nums(k string) ([]float64, error) {
	a, err := o.Arr(k)
	if err != nil || a == nil {
		return nil, err
	}
	out := make([]float64, len(a))
	for i, v := range a {
		f, ok := v.(float64)
		if !ok {
			return nil, fmt.Errorf("%q should hold numbers", k)
		}
		out[i] = f
	}
	return out, nil
}

// Parse reads JSON. Objects become *Obj, arrays []any, numbers float64.
func Parse(data []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	v, err := parseValue(d, 0)
	off := d.InputOffset()
	if err == nil {
		if _, end := d.Token(); end != io.EOF {
			err = errors.New("extra data after the JSON value")
		}
	}
	if err != nil {
		return nil, where(data, int(off), err)
	}
	return v, nil
}

// where adds the line to an error met after the first off bytes. A file that breaks off is told
// in our words: the standard library's differ from version to version.
func where(data []byte, off int, err error) error {
	rest := bytes.TrimLeft(data[min(off, len(data)):], " \t\r\n,:")
	if len(rest) == 0 || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("the JSON breaks off before its end")
	}
	return fmt.Errorf("line %d: %w", 1+bytes.Count(data[:len(data)-len(rest)], []byte("\n")), err)
}

// ParseObj reads a JSON object.
func ParseObj(data []byte) (*Obj, error) {
	v, err := Parse(data)
	if err != nil {
		return nil, err
	}
	o, ok := v.(*Obj)
	if !ok {
		return nil, fmt.Errorf("expected a JSON object")
	}
	return o, nil
}

// maxDepth is how deep objects and arrays may lie in each other.
const maxDepth = 100

func parseValue(d *json.Decoder, depth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("objects and arrays lie more than %d deep in each other", maxDepth)
	}
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch x := t.(type) {
	case json.Delim:
		switch x {
		case '{':
			o := NewObj()
			for d.More() {
				kt, err := d.Token()
				if err != nil {
					return nil, err
				}
				k, ok := kt.(string)
				if !ok {
					return nil, fmt.Errorf("object key is not a string")
				}
				v, err := parseValue(d, depth+1)
				if err != nil {
					return nil, err
				}
				o.Set(k, v)
			}
			if _, err := d.Token(); err != nil {
				return nil, err
			}
			return o, nil
		case '[':
			a := []any{}
			for d.More() {
				v, err := parseValue(d, depth+1)
				if err != nil {
					return nil, err
				}
				a = append(a, v)
			}
			if _, err := d.Token(); err != nil {
				return nil, err
			}
			return a, nil
		}
		return nil, fmt.Errorf("unexpected %v", x)
	case json.Number:
		f, err := strconv.ParseFloat(string(x), 64)
		if err != nil {
			return nil, err
		}
		return f, nil
	default:
		return x, nil // string, bool or nil
	}
}

// FromGo converts a value made of Go maps, slices and scalars (as from encoding/json) or a
// struct (through encoding/json) to the ordered form, sorting map keys.
func FromGo(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Num formats a number: rounded to 5 decimals, without trailing zeros or negative zero.
func Num(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	r := math.Round(v*1e5) / 1e5
	if r == 0 {
		return "0"
	}
	return strconv.FormatFloat(r, 'f', -1, 64)
}

// Round rounds to 5 decimals, as Num writes.
func Round(v float64) float64 {
	r := math.Round(v*1e5) / 1e5
	if r == 0 {
		return 0
	}
	return r
}

// Marshal writes v in canonical form with a trailing newline.
func Marshal(v any) []byte {
	var b strings.Builder
	write(&b, v, "")
	b.WriteByte('\n')
	return []byte(b.String())
}

// MarshalCompact writes v on one line.
func MarshalCompact(v any) []byte {
	var b strings.Builder
	writeFlat(&b, v)
	return []byte(b.String())
}

func scalar(v any) bool {
	switch v.(type) {
	case *Obj, []any, []float64, []int, []string:
		return false
	}
	return true
}

// flatArray reports whether an array is written on one line: all its items are scalars.
func flatArray(v any) bool {
	switch a := v.(type) {
	case []float64, []int, []string:
		return true
	case []any:
		for _, x := range a {
			if !scalar(x) {
				return false
			}
		}
		return true
	}
	return false
}

func write(b *strings.Builder, v any, indent string) {
	switch x := v.(type) {
	case *Obj:
		if x.Len() == 0 {
			b.WriteString("{}")
			return
		}
		inner := indent + "  "
		b.WriteString("{\n")
		for i, k := range x.keys {
			b.WriteString(inner)
			writeString(b, k)
			b.WriteString(": ")
			write(b, x.vals[k], inner)
			if i < len(x.keys)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString(indent)
		b.WriteByte('}')
	case []any:
		if flatArray(x) {
			writeFlat(b, x)
			return
		}
		inner := indent + "  "
		b.WriteString("[\n")
		for i, e := range x {
			b.WriteString(inner)
			// Small objects of scalars (keys) stay on one line.
			if o, ok := e.(*Obj); ok && smallObj(o) {
				writeFlat(b, o)
			} else {
				write(b, e, inner)
			}
			if i < len(x)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString(indent)
		b.WriteByte(']')
	default:
		writeFlat(b, v)
	}
}

// smallObj: an object whose values are scalars or flat arrays, short enough for one line.
func smallObj(o *Obj) bool {
	n := 0
	for _, k := range o.keys {
		v := o.vals[k]
		if !scalar(v) && !flatArray(v) {
			return false
		}
		if a, ok := v.([]any); ok {
			n += len(a)
		}
	}
	return n <= 64
}

func writeFlat(b *strings.Builder, v any) {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case float64:
		b.WriteString(Num(x))
	case int:
		b.WriteString(strconv.Itoa(x))
	case string:
		writeString(b, x)
	case []float64:
		b.WriteByte('[')
		for i, f := range x {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(Num(f))
		}
		b.WriteByte(']')
	case []int:
		b.WriteByte('[')
		for i, n := range x {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(strconv.Itoa(n))
		}
		b.WriteByte(']')
	case []string:
		b.WriteByte('[')
		for i, s := range x {
			if i > 0 {
				b.WriteString(", ")
			}
			writeString(b, s)
		}
		b.WriteByte(']')
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteString(", ")
			}
			writeFlat(b, e)
		}
		b.WriteByte(']')
	case *Obj:
		b.WriteByte('{')
		for i, k := range x.keys {
			if i > 0 {
				b.WriteString(", ")
			}
			writeString(b, k)
			b.WriteString(": ")
			writeFlat(b, x.vals[k])
		}
		b.WriteByte('}')
	default:
		// Anything else goes through encoding/json (it has no ordered keys of its own).
		j, err := json.Marshal(x)
		if err != nil {
			b.WriteString("null")
			return
		}
		b.Write(j)
	}
}

func writeString(b *strings.Builder, s string) {
	j, _ := json.Marshal(s)
	b.Write(j)
}
