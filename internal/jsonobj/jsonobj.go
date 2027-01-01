// Package jsonobj round-trips a JSON object through a struct with typed fields
// without losing the fields the struct does not name.
package jsonobj

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// WithSeen returns a copy of seen that also lists keys, so EncodeObject writes
// those typed fields even when they hold their zero value.
func WithSeen(seen map[string]struct{}, keys ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(seen)+len(keys))
	maps.Copy(out, seen)
	for _, k := range keys {
		out[k] = struct{}{}
	}
	return out
}

// JSONKeys lists the JSON object keys a struct type maps to typed fields.
func JSONKeys(t reflect.Type) map[string]struct{} {
	keys := map[string]struct{}{}
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.IsExported() && name != "" && name != "-" {
			keys[name] = struct{}{}
		}
	}
	return keys
}

// DecodeObject decodes the typed fields of b into typed and returns every
// other key as raw JSON. seen lists the typed keys b actually contained with
// a non-null value.
func DecodeObject[P any](b []byte, typed *P, known map[string]struct{}) (extra map[string]json.RawMessage, seen map[string]struct{}, err error) {
	var raw map[string]json.RawMessage
	if err = json.Unmarshal(b, &raw); err != nil {
		return nil, nil, err
	}
	if err = json.Unmarshal(b, typed); err != nil {
		return nil, nil, err
	}
	seen = map[string]struct{}{}
	for k, v := range raw {
		if _, ok := known[k]; !ok {
			if extra == nil {
				extra = map[string]json.RawMessage{}
			}
			extra[k] = v
		} else if string(bytes.TrimSpace(v)) != "null" {
			seen[k] = struct{}{}
		}
	}
	return extra, seen, nil
}

// EncodeObject writes typed and extra as one JSON object. Typed fields holding
// their zero value are dropped unless seen says the source object had them. A
// slice or map the source had and the caller set to nil is written as [] or {}
// rather than null, which is how such a field is emptied.
func EncodeObject[P any](typed P, extra map[string]json.RawMessage, seen map[string]struct{}) ([]byte, error) {
	b, err := json.Marshal(typed)
	if err != nil {
		return nil, err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		return nil, err
	}
	empties := emptyValues(reflect.TypeFor[P]())
	for k, v := range obj {
		_, kept := seen[k]
		switch empty, isCollection := empties[k]; {
		case kept && isCollection && string(v) == "null":
			obj[k] = empty
		case !kept && isZeroJSON(v):
			delete(obj, k)
		}
	}
	for k, v := range extra {
		if _, inTyped := obj[k]; !inTyped {
			obj[k] = v
		}
	}
	return marshalInOrder(obj, reflect.TypeFor[P]())
}

// marshalInOrder writes the fields of struct type t in their declared order,
// then the other keys sorted. Zotero desktop applies fields as they arrive, so
// linkMode has to come before filename.
func marshalInOrder(obj map[string]json.RawMessage, t reflect.Type) ([]byte, error) {
	keys := make([]string, 0, len(obj))
	rest := maps.Clone(obj)
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if _, ok := rest[name]; ok {
			keys = append(keys, name)
			delete(rest, name)
		}
	}
	keys = append(keys, slices.Sorted(maps.Keys(rest))...)

	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		name, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(obj[k]) // checks raw values from the caller
		if err != nil {
			return nil, err
		}
		buf.Write(name)
		buf.WriteByte(':')
		buf.Write(value)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// emptyValues maps the JSON key of each slice or map field of struct type t to
// the empty JSON value of that kind.
func emptyValues(t reflect.Type) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "" || name == "-" {
			continue
		}
		switch f.Type.Kind() {
		case reflect.Slice:
			out[name] = json.RawMessage("[]")
		case reflect.Map:
			out[name] = json.RawMessage("{}")
		}
	}
	return out
}

func isZeroJSON(v json.RawMessage) bool {
	switch string(v) {
	case `""`, "0", "false", "null":
		return true
	}
	return false
}
