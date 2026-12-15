package gotero

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
)

// Item is a Zotero item as returned by the API.
type Item struct {
	Key      string      `json:"key"`
	Version  int         `json:"version"`
	Library  LibraryInfo `json:"library"`
	Links    Links       `json:"links"`
	Meta     ItemMeta    `json:"meta"`
	Data     ItemData    `json:"data"`
	Bib      string      `json:"bib,omitempty"`
	Citation string      `json:"citation,omitempty"`
}

// ItemData holds an item's fields. Fields without a typed counterpart live in
// Fields, keyed by their JSON name, so that reading an item and writing it
// back loses nothing. Zotero's own "Extra" field is Fields["extra"].
//
// A typed field that is empty is left out of the JSON unless the server sent
// it, so clearing a field you read works and new items stay small. Clear
// empties a field of an item you built yourself.
//
// Copying an ItemData shares its maps and slices with the original. SetField
// and Clear leave the original alone; call Clone before changing anything else
// in place.
type ItemData struct {
	Key          string              `json:"key"`
	Version      int                 `json:"version"`
	ItemType     string              `json:"itemType"`
	Title        string              `json:"title"`
	Creators     []Creator           `json:"creators"`
	AbstractNote string              `json:"abstractNote"`
	Date         string              `json:"date"`
	URL          string              `json:"url"`
	Tags         []Tag               `json:"tags"`
	Collections  []string            `json:"collections"`
	Relations    map[string]Relation `json:"relations"`
	ParentItem   ParentRef           `json:"parentItem"`
	LinkMode     string              `json:"linkMode"`
	ContentType  string              `json:"contentType"`
	Filename     string              `json:"filename"`
	MD5          string              `json:"md5"`
	Note         string              `json:"note"`
	DateAdded    string              `json:"dateAdded"`
	DateModified string              `json:"dateModified"`
	Deleted      Flag                `json:"deleted"`

	Fields map[string]json.RawMessage `json:"-"`
	seen   map[string]struct{}
}

type plainItemData ItemData

var itemKeys = sync.OnceValue(func() map[string]struct{} { return jsonKeys(reflect.TypeFor[plainItemData]()) })

// UnmarshalJSON decodes the typed fields and keeps every other field in Fields.
func (d *ItemData) UnmarshalJSON(b []byte) error {
	var p plainItemData
	extra, seen, err := decodeObject(b, &p, itemKeys())
	if err != nil {
		return err
	}
	*d = ItemData(p)
	d.Fields, d.seen = extra, seen
	return nil
}

// MarshalJSON writes the typed fields and Fields as one flat object.
func (d ItemData) MarshalJSON() ([]byte, error) {
	return encodeObject(plainItemData(d), d.Fields, d.seen)
}

// Field returns the string value of an untyped field such as "publisher".
func (d ItemData) Field(name string) string {
	var s string
	if raw, ok := d.Fields[name]; ok {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

// SetField stores value under an untyped field name. Typed fields are set
// through their struct fields instead.
func (d *ItemData) SetField(name string, value any) error {
	if _, typed := itemKeys()[name]; typed {
		return fmt.Errorf("zotero: %q is a typed field, set it on ItemData directly", name)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	d.Fields = withKey(d.Fields, name, raw)
	return nil
}

// Clear empties a field so that the next write sends its empty value, "" for
// most fields, [] for lists such as Tags and {} for maps such as Relations. It
// works for typed and untyped fields, which makes it the way to clear a field
// on an item you built yourself. An item read from the server writes back the
// fields it came with, so assigning an empty value there is enough.
func (d *ItemData) Clear(name string) {
	if _, typed := itemKeys()[name]; !typed {
		d.Fields = withKey(d.Fields, name, emptyLike(d.Fields[name]))
		return
	}
	v := reflect.ValueOf(d).Elem()
	for i := range v.NumField() {
		if key, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ","); key == name {
			v.Field(i).SetZero()
		}
	}
	d.seen = withKey(d.seen, name, struct{}{})
}

// Clone returns a copy of d that shares no maps or slices with it.
func (d ItemData) Clone() ItemData {
	d.Creators = slices.Clone(d.Creators)
	d.Tags = slices.Clone(d.Tags)
	d.Collections = slices.Clone(d.Collections)
	if d.Relations != nil {
		rel := make(map[string]Relation, len(d.Relations))
		for k, v := range d.Relations {
			rel[k] = slices.Clone(v)
		}
		d.Relations = rel
	}
	if d.Fields != nil {
		fields := make(map[string]json.RawMessage, len(d.Fields))
		for k, v := range d.Fields {
			fields[k] = slices.Clone(v)
		}
		d.Fields = fields
	}
	d.seen = maps.Clone(d.seen)
	return d
}

// withKey returns a copy of m with k set to v. Copying keeps every ItemData
// that was copied from the same original independent.
func withKey[V any](m map[string]V, k string, v V) map[string]V {
	out := make(map[string]V, len(m)+1)
	maps.Copy(out, m)
	out[k] = v
	return out
}

// withSeen returns a copy of seen that also lists keys, so encodeObject writes
// those typed fields even when they hold their zero value.
func withSeen(seen map[string]struct{}, keys ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(seen)+len(keys))
	maps.Copy(out, seen)
	for _, k := range keys {
		out[k] = struct{}{}
	}
	return out
}

// emptyLike returns the empty JSON value of the same kind as raw.
func emptyLike(raw json.RawMessage) json.RawMessage {
	if t := bytes.TrimSpace(raw); len(t) > 0 {
		switch t[0] {
		case '[':
			return json.RawMessage("[]")
		case '{':
			return json.RawMessage("{}")
		}
	}
	return json.RawMessage(`""`)
}

// Collection is a Zotero collection as returned by the API.
type Collection struct {
	Key     string         `json:"key"`
	Version int            `json:"version"`
	Library LibraryInfo    `json:"library"`
	Links   Links          `json:"links"`
	Meta    CollectionMeta `json:"meta"`
	Data    CollectionData `json:"data"`
}

// CollectionData holds a collection's fields; unknown fields live in Extra.
type CollectionData struct {
	Key              string              `json:"key"`
	Version          int                 `json:"version"`
	Name             string              `json:"name"`
	ParentCollection ParentRef           `json:"parentCollection"`
	Relations        map[string]Relation `json:"relations"`

	Extra map[string]json.RawMessage `json:"-"`
	seen  map[string]struct{}
}

type plainCollectionData CollectionData

var collectionKeys = sync.OnceValue(func() map[string]struct{} {
	return jsonKeys(reflect.TypeFor[plainCollectionData]())
})

// UnmarshalJSON decodes the typed fields and keeps every other field in Extra.
func (d *CollectionData) UnmarshalJSON(b []byte) error {
	var p plainCollectionData
	extra, seen, err := decodeObject(b, &p, collectionKeys())
	if err != nil {
		return err
	}
	*d = CollectionData(p)
	d.Extra, d.seen = extra, seen
	return nil
}

// MarshalJSON writes the typed fields and Extra as one flat object.
func (d CollectionData) MarshalJSON() ([]byte, error) {
	return encodeObject(plainCollectionData(d), d.Extra, d.seen)
}

// CollectionNode is a collection with its subcollections.
type CollectionNode struct {
	Collection
	Children []*CollectionNode
}

// Creator is an author or contributor. Single-field names use Name.
type Creator struct {
	CreatorType string `json:"creatorType"`
	FirstName   string `json:"firstName,omitempty"`
	LastName    string `json:"lastName,omitempty"`
	Name        string `json:"name,omitempty"`
}

// MarshalJSON writes firstName and lastName even when empty, because Zotero
// expects both for a two-field name such as Plato with no first name. A
// creator with Name set is a single-field name and omits them.
func (c Creator) MarshalJSON() ([]byte, error) {
	if c.Name != "" {
		type single Creator
		return json.Marshal(single(c))
	}
	return json.Marshal(struct {
		CreatorType string `json:"creatorType"`
		FirstName   string `json:"firstName"`
		LastName    string `json:"lastName"`
	}{c.CreatorType, c.FirstName, c.LastName})
}

// Tag is a tag on an item. Type 1 marks an automatic tag.
type Tag struct {
	Tag  string `json:"tag"`
	Type int    `json:"type,omitempty"`
}

// LibraryInfo describes the library an object belongs to.
type LibraryInfo struct {
	Type  string `json:"type"`
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Links Links  `json:"links"`
}

// Links are the hypermedia links of an object.
type Links struct {
	Self      Link `json:"self"`
	Alternate Link `json:"alternate"`
	Up        Link `json:"up"`
	Enclosure Link `json:"enclosure"`
}

// Link is one hypermedia link.
type Link struct {
	Href   string `json:"href"`
	Type   string `json:"type"`
	Title  string `json:"title,omitempty"`
	Length int64  `json:"length,omitempty"`
}

// ItemMeta is server-computed item metadata.
type ItemMeta struct {
	CreatorSummary string `json:"creatorSummary"`
	ParsedDate     string `json:"parsedDate"`
	NumChildren    int    `json:"numChildren"`
}

// CollectionMeta is server-computed collection metadata.
type CollectionMeta struct {
	NumCollections int `json:"numCollections"`
	NumItems       int `json:"numItems"`
}

// Relation is the value of one relations entry. Zotero sends a string for a
// single target and an array for several; both decode to a slice.
type Relation []string

// UnmarshalJSON accepts a string or an array of strings.
func (r *Relation) UnmarshalJSON(b []byte) error {
	if string(bytes.TrimSpace(b)) == "null" {
		*r = nil
		return nil
	}
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*r = Relation{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return fmt.Errorf("zotero: relation must be a string or an array of strings: %w", err)
	}
	*r = many
	return nil
}

// MarshalJSON writes a single target as a string and anything else as an array.
func (r Relation) MarshalJSON() ([]byte, error) {
	if len(r) == 1 {
		return json.Marshal(r[0])
	}
	return json.Marshal(append([]string{}, r...))
}

// ParentRef is the key of a parent object. The empty value means no parent
// and is written as false, which is how Zotero spells a top-level collection.
type ParentRef string

// UnmarshalJSON accepts a key string, false, or null.
func (p *ParentRef) UnmarshalJSON(b []byte) error {
	switch string(bytes.TrimSpace(b)) {
	case "false", "null":
		*p = ""
		return nil
	}
	var key string
	if err := json.Unmarshal(b, &key); err != nil {
		return fmt.Errorf("zotero: parent must be a key or false: %w", err)
	}
	*p = ParentRef(key)
	return nil
}

// MarshalJSON writes false for no parent and the key otherwise.
func (p ParentRef) MarshalJSON() ([]byte, error) {
	if p == "" {
		return []byte("false"), nil
	}
	return json.Marshal(string(p))
}

// Flag is a boolean that Zotero sends as 0 or 1.
type Flag bool

// UnmarshalJSON accepts true, false, 0, 1, and null.
func (f *Flag) UnmarshalJSON(b []byte) error {
	switch string(bytes.TrimSpace(b)) {
	case "true", "1":
		*f = true
	case "false", "0", "null":
		*f = false
	default:
		return fmt.Errorf("zotero: invalid flag %s", b)
	}
	return nil
}

// MarshalJSON writes 1 or 0.
func (f Flag) MarshalJSON() ([]byte, error) {
	if f {
		return []byte("1"), nil
	}
	return []byte("0"), nil
}

// jsonKeys lists the JSON object keys a struct type maps to typed fields.
func jsonKeys(t reflect.Type) map[string]struct{} {
	keys := map[string]struct{}{}
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.IsExported() && name != "" && name != "-" {
			keys[name] = struct{}{}
		}
	}
	return keys
}

// decodeObject decodes the typed fields of b into typed and returns every
// other key as raw JSON. seen lists the typed keys b actually contained with
// a non-null value.
func decodeObject[P any](b []byte, typed *P, known map[string]struct{}) (extra map[string]json.RawMessage, seen map[string]struct{}, err error) {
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

// encodeObject writes typed and extra as one JSON object. Typed fields holding
// their zero value are dropped unless seen says the source object had them. A
// slice or map the source had and the caller set to nil is written as [] or {}
// rather than null, which is how such a field is emptied.
func encodeObject[P any](typed P, extra map[string]json.RawMessage, seen map[string]struct{}) ([]byte, error) {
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
	return json.Marshal(obj)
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
