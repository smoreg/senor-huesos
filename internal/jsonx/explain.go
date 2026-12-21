// SPDX-License-Identifier: MIT OR Apache-2.0

package jsonx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// Explain puts into words why data did not decode into v: the value that is not what its place
// holds, the field that is not known and those that are, or the line where the JSON breaks.
// The place is found here by the types: how the decoder names it changes from one Go to the next.
func Explain(data []byte, v any, err error) error {
	if data = bytes.TrimSpace(data); json.Valid(data) {
		strict := strings.Contains(err.Error(), "unknown field")
		if found := misfit("", data, reflect.TypeOf(v), strict); found != nil {
			return found
		}
	}
	if _, broken := Parse(data); broken != nil {
		return broken
	}
	return errors.New(strings.TrimPrefix(err.Error(), "json: "))
}

var unmarshaler = reflect.TypeFor[json.Unmarshaler]()

// misfit finds the first value in data that a value of type t cannot take, and with strict the
// first field it has not got. at is the way to data, "" at the top.
func misfit(at string, data []byte, t reflect.Type, strict bool) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	err := json.Unmarshal(data, reflect.New(t).Interface())
	if err == nil && !strict {
		return nil
	}
	if reflect.PointerTo(t).Implements(unmarshaler) { // it reads itself, and says itself what is wrong
		if err != nil && at != "" {
			err = fmt.Errorf("%s: %w", at, err)
		}
		return err
	}
	item := t // what an any holds is an any too
	if k := t.Kind(); k == reflect.Map || k == reflect.Slice || k == reflect.Array {
		item = t.Elem()
	}
	switch k := t.Kind(); {
	case data[0] == '{' && k == reflect.Struct:
		known := fieldsOf(t)
		return members(data, func(name string, value []byte) error {
			f := known.find(name)
			if f == nil && strict {
				in := ""
				if at != "" {
					in = " in " + at
				}
				return fmt.Errorf("unknown field %q%s (fields: %s)", name, in, strings.Join(known.names, ", "))
			}
			if f == nil {
				return nil
			}
			return misfit(way(at, name), value, f, strict)
		})
	case data[0] == '{' && (k == reflect.Map || k == reflect.Interface):
		return members(data, func(name string, value []byte) error {
			return misfit(way(at, name), value, item, strict)
		})
	case data[0] == '[' && (k == reflect.Slice || k == reflect.Array || k == reflect.Interface):
		var list []json.RawMessage
		if err := json.Unmarshal(data, &list); err != nil {
			return err
		}
		for i, value := range list {
			if err := misfit(fmt.Sprintf("%s[%d]", at, i), value, item, strict); err != nil {
				return err
			}
		}
		return nil
	}
	if err == nil {
		return nil
	}
	if at == "" {
		at = "it"
	}
	want, number := wanted(t)
	return fmt.Errorf("%s should be %s, not %s", at, want, given(data, number))
}

func way(at, name string) string {
	if at == "" {
		return name
	}
	return at + "." + name
}

// members calls do with an object's fields in order, until one gives an error.
func members(data []byte, do func(name string, value []byte) error) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if _, err := d.Token(); err != nil { // the opening brace
		return err
	}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return err
		}
		name, _ := t.(string)
		if err := do(name, value); err != nil {
			return err
		}
	}
	return nil
}

// fieldSet is the fields JSON sees in a struct, those of structs embedded in it too.
type fieldSet struct {
	names []string
	types []reflect.Type
}

func fieldsOf(t reflect.Type) *fieldSet {
	s := &fieldSet{}
	for _, f := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || f.Tag.Get("json") == "-" || f.Anonymous && name == "" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		s.names, s.types = append(s.names, name), append(s.types, f.Type)
	}
	return s
}

// find gives the type of a field, nil when there is none. As for the decoder, the case of the
// letters matters only when two fields differ in nothing else.
func (s *fieldSet) find(name string) reflect.Type {
	var found reflect.Type
	for i, n := range s.names {
		if n == name {
			return s.types[i]
		}
		if found == nil && strings.EqualFold(n, name) {
			found = s.types[i]
		}
	}
	return found
}

// wanted names the JSON a Go type is read from, and whether that is a number.
func wanted(t reflect.Type) (string, bool) {
	switch t.Kind() {
	case reflect.Bool:
		return "true or false", false
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "a whole number", true
	case reflect.Float32, reflect.Float64, reflect.Interface: // an any fails on nothing but a number too large
		return "a number", true
	case reflect.String:
		return "a string", false
	case reflect.Slice, reflect.Array:
		return "a list", false
	}
	return "an object", false
}

// given names the JSON value found; where a number is wanted, a number by its digits.
func given(data []byte, number bool) string {
	switch data[0] {
	case '"':
		return "a string"
	case '{':
		return "an object"
	case '[':
		return "a list"
	case 't', 'f':
		return "true or false"
	case 'n':
		return "null"
	}
	if number {
		return fmt.Sprintf("%.40s", data)
	}
	return "a number"
}
