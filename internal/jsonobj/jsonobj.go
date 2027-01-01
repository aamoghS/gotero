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

// FieldKey is the JSON object key of a struct field, or "" when it has none.
func FieldKey(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if !f.IsExported() || name == "-" {
		return ""
	}
	return name
}

// JSONKeys lists the JSON object keys a struct type maps to typed fields.
func JSONKeys(t reflect.Type) map[string]struct{} {
	keys := map[string]struct{}{}
	for f := range t.Fields() {
		if name := FieldKey(f); name != "" {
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
//
// Typed fields come first, in their declared order, then the other keys sorted.
// Zotero desktop applies fields as they arrive, so linkMode has to come before
// filename.
func EncodeObject[P any](typed P, extra map[string]json.RawMessage, seen map[string]struct{}) ([]byte, error) {
	obj := make(map[string]any, len(extra))
	for k, v := range extra {
		obj[k] = v
	}
	var keys []string
	for f, v := range reflect.ValueOf(typed).Fields() {
		name := FieldKey(f)
		if name == "" {
			continue
		}
		if _, kept := seen[name]; kept || !v.IsZero() {
			obj[name] = v.Interface()
			if v.Kind() == reflect.Slice && v.IsNil() {
				obj[name] = []any{}
			} else if v.Kind() == reflect.Map && v.IsNil() {
				obj[name] = map[string]any{}
			}
		}
		if _, ok := obj[name]; ok {
			keys = append(keys, name)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}

	buf := []byte{'{'}
	for i, k := range keys {
		if i > 0 {
			buf = append(buf, ',')
		}
		member, err := json.Marshal(map[string]any{k: obj[k]}) // checks raw values from the caller
		if err != nil {
			return nil, err
		}
		buf = append(buf, member[1:len(member)-1]...)
	}
	return append(buf, '}'), nil
}
