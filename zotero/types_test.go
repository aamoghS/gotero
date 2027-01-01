package gotero

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const bookJSON = `{
  "key": "ABCD2345",
  "version": 17,
  "itemType": "book",
  "title": "Ocean Currents",
  "creators": [
    {"creatorType": "author", "firstName": "Ada", "lastName": "Lovelace"},
    {"creatorType": "editor", "name": "WHO"}
  ],
  "abstractNote": "",
  "date": "2020",
  "url": "",
  "tags": [{"tag": "sea"}, {"tag": "auto", "type": 1}],
  "collections": ["COLL0001"],
  "relations": {
    "dc:replaces": "http://zotero.org/users/1/items/OLD00001",
    "dc:relation": ["http://zotero.org/users/1/items/AAAA1111", "http://zotero.org/users/1/items/BBBB2222"]
  },
  "dateAdded": "2020-01-01T00:00:00Z",
  "dateModified": "2020-01-02T00:00:00Z",
  "publisher": "MIT Press",
  "ISBN": "978-0-262-03384-8",
  "numPages": "300",
  "extra": "Citation Key: lovelace2020",
  "inPublications": true,
  "customFutureField": {"nested": [1, 2, {"deep": null}], "n": 1.50}
}`

func decodeAny(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("invalid JSON %s: %v", b, err)
	}
	return m
}

func TestItemDataRoundTripKeepsEveryField(t *testing.T) {
	var d ItemData
	if err := json.Unmarshal([]byte(bookJSON), &d); err != nil {
		t.Fatal(err)
	}
	if d.Title != "Ocean Currents" || d.Version != 17 || len(d.Creators) != 2 || d.Creators[1].Name != "WHO" {
		t.Fatalf("typed fields not decoded: %+v", d)
	}
	if got := d.Field("publisher"); got != "MIT Press" {
		t.Fatalf("Field(publisher) = %q", got)
	}

	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := decodeAny(t, out), decodeAny(t, []byte(bookJSON)); !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip changed the item\n got: %s\nwant: %s", out, bookJSON)
	}
	if got := string(d.Fields["customFutureField"]); got != `{"nested": [1, 2, {"deep": null}], "n": 1.50}` {
		t.Fatalf("unknown field was re-encoded, got %s", got)
	}
}

func TestItemDataRoundTripInsideItem(t *testing.T) {
	src := `{"key":"ABCD2345","version":17,"library":{"type":"group","id":1,"name":"G","links":{}},"links":{"self":{"href":"x","type":"application/json"}},"meta":{"numChildren":2},"data":` + bookJSON + `}`
	var it Item
	if err := json.Unmarshal([]byte(src), &it); err != nil {
		t.Fatal(err)
	}
	if it.Meta.NumChildren != 2 || it.Library.ID != 1 {
		t.Fatalf("envelope not decoded: %+v", it)
	}
	out, err := json.Marshal(it.Data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decodeAny(t, out), decodeAny(t, []byte(bookJSON))) {
		t.Fatal("data changed through Item")
	}
}

func TestItemDataEmptyServerFieldsSurviveAndClearedFieldsAreSent(t *testing.T) {
	var d ItemData
	if err := json.Unmarshal([]byte(bookJSON), &d); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(d)
	m := decodeAny(t, out)
	if v, ok := m["abstractNote"]; !ok || v != "" {
		t.Fatalf("empty abstractNote the server sent was dropped: %v", m)
	}

	d.Title = ""
	out, _ = json.Marshal(d)
	if v, ok := decodeAny(t, out)["title"]; !ok || v != "" {
		t.Fatal("clearing a field the server sent must send an empty string, not omit it")
	}
}

func TestNewItemDataOmitsEmptyFields(t *testing.T) {
	d := ItemData{ItemType: "book", Title: "T"}
	if err := d.SetField("publisher", "P"); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"itemType": "book", "title": "T", "publisher": "P"}
	if got := decodeAny(t, out); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %s", out)
	}
	if err := d.SetField("title", "x"); err == nil {
		t.Fatal("SetField on a typed field should fail")
	}
}

func TestTemplateNullsAreNotWrittenBack(t *testing.T) {
	var d ItemData
	src := `{"itemType":"attachment","linkMode":"imported_file","md5":null,"mtime":null,"tags":[]}`
	if err := json.Unmarshal([]byte(src), &d); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(d)
	m := decodeAny(t, out)
	if _, ok := m["md5"]; ok {
		t.Fatalf("typed null md5 should not be sent: %s", out)
	}
	if v, ok := m["mtime"]; !ok || v != nil {
		t.Fatalf("untyped null must be kept as the template had it: %s", out)
	}
}

func TestRelationAcceptsStringOrArray(t *testing.T) {
	var m map[string]Relation
	if err := json.Unmarshal([]byte(`{"a":"x","b":["y","z"],"c":null,"d":[]}`), &m); err != nil {
		t.Fatal(err)
	}
	if len(m["a"]) != 1 || m["a"][0] != "x" || len(m["b"]) != 2 || len(m["c"]) != 0 || len(m["d"]) != 0 {
		t.Fatalf("decoded %v", m)
	}
	out, _ := json.Marshal(map[string]Relation{"a": {"x"}, "b": {"y", "z"}, "d": nil})
	if string(out) != `{"a":"x","b":["y","z"],"d":[]}` {
		t.Fatalf("encoded %s", out)
	}
	if err := json.Unmarshal([]byte(`{"a":5}`), &m); err == nil {
		t.Fatal("a number is not a valid relation")
	}
}

func TestCollectionDataParentCollectionIsFalseOrKey(t *testing.T) {
	var top, sub CollectionData
	if err := json.Unmarshal([]byte(`{"key":"TOP00001","version":3,"name":"Top","parentCollection":false,"relations":{},"deleted":true}`), &top); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"key":"SUB00001","version":4,"name":"Sub","parentCollection":"TOP00001","relations":{}}`), &sub); err != nil {
		t.Fatal(err)
	}
	if top.ParentCollection != "" || sub.ParentCollection != "TOP00001" {
		t.Fatalf("parents: %q %q", top.ParentCollection, sub.ParentCollection)
	}

	out, _ := json.Marshal(top)
	if got, want := decodeAny(t, out), decodeAny(t, []byte(`{"key":"TOP00001","version":3,"name":"Top","parentCollection":false,"relations":{},"deleted":true}`)); !reflect.DeepEqual(got, want) {
		t.Fatalf("top-level collection changed: %s", out)
	}
	out, _ = json.Marshal(sub)
	if !strings.Contains(string(out), `"parentCollection":"TOP00001"`) {
		t.Fatalf("subcollection lost its parent: %s", out)
	}

	newTop, _ := json.Marshal(CollectionData{Name: "Fresh", ParentCollection: ""})
	if _, present := decodeAny(t, newTop)["parentCollection"]; present {
		t.Fatalf("a new top-level collection should omit parentCollection: %s", newTop)
	}
}

func TestParentItemFalseDecodes(t *testing.T) {
	var d ItemData
	if err := json.Unmarshal([]byte(`{"itemType":"note","parentItem":false}`), &d); err != nil {
		t.Fatal(err)
	}
	if d.ParentItem != "" {
		t.Fatalf("parentItem %q", d.ParentItem)
	}
	out, _ := json.Marshal(d)
	if !strings.Contains(string(out), `"parentItem":false`) {
		t.Fatalf("parentItem false not preserved: %s", out)
	}
}

func TestFlagDecodesZoteroBooleans(t *testing.T) {
	var d ItemData
	if err := json.Unmarshal([]byte(`{"itemType":"note","deleted":1}`), &d); err != nil || !bool(d.Deleted) {
		t.Fatalf("deleted=1: %v %+v", err, d)
	}
	out, _ := json.Marshal(d)
	if !strings.Contains(string(out), `"deleted":1`) {
		t.Fatalf("deleted not written as 1: %s", out)
	}
}

func TestClearedSliceAndMapFieldsAreSentEmptyNotNull(t *testing.T) {
	var d ItemData
	src := `{"key":"K","version":3,"itemType":"book","title":"x","tags":[{"tag":"a"}],"collections":["C"],"creators":[{"creatorType":"author","name":"P"}],"relations":{"dc:relation":"u"}}`
	if err := json.Unmarshal([]byte(src), &d); err != nil {
		t.Fatal(err)
	}
	d.Tags, d.Collections, d.Creators, d.Relations = nil, nil, nil, nil

	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeAny(t, out)
	for _, k := range []string{"tags", "collections", "creators"} {
		if v, ok := m[k].([]any); !ok || len(v) != 0 {
			t.Errorf("%s = %#v, want [] in %s", k, m[k], out)
		}
	}
	if v, ok := m["relations"].(map[string]any); !ok || len(v) != 0 {
		t.Errorf("relations = %#v, want {} in %s", m["relations"], out)
	}

	var col CollectionData
	if err := json.Unmarshal([]byte(`{"key":"C","version":1,"name":"n","parentCollection":false,"relations":{"a":"b"}}`), &col); err != nil {
		t.Fatal(err)
	}
	col.Relations = nil
	out, _ = json.Marshal(col)
	if v, ok := decodeAny(t, out)["relations"].(map[string]any); !ok || len(v) != 0 {
		t.Errorf("collection relations = %#v, want {} in %s", decodeAny(t, out)["relations"], out)
	}
}

func TestSetFieldOnACopyLeavesTheTemplateAndOtherCopiesAlone(t *testing.T) {
	var tpl ItemData
	if err := json.Unmarshal([]byte(`{"itemType":"book","title":"","publisher":""}`), &tpl); err != nil {
		t.Fatal(err)
	}
	var datas []ItemData
	for _, p := range []string{"MIT", "OUP", "CUP"} {
		d := tpl
		if err := d.SetField("publisher", p); err != nil {
			t.Fatal(err)
		}
		datas = append(datas, d)
	}
	for i, want := range []string{"MIT", "OUP", "CUP"} {
		if got := datas[i].Field("publisher"); got != want {
			t.Errorf("copy %d has publisher %q, want %q", i, got, want)
		}
	}
	if got := tpl.Field("publisher"); got != "" {
		t.Errorf("template publisher changed to %q", got)
	}
}

func TestCloneSharesNothingWithTheOriginal(t *testing.T) {
	var d ItemData
	if err := json.Unmarshal([]byte(bookJSON), &d); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(d)

	c := d.Clone()
	c.Creators[0].LastName = "X"
	c.Tags[0].Tag = "x"
	c.Collections[0] = "X"
	c.Relations["dc:replaces"][0] = "x"
	c.Relations["new"] = Relation{"y"}
	c.Fields["publisher"][1] = 'X'
	c.Fields["added"] = json.RawMessage(`"v"`)
	c.Clear("title")

	if after, _ := json.Marshal(d); string(after) != string(before) {
		t.Fatalf("changing the clone changed the original\n got: %s\nwant: %s", after, before)
	}
}

func TestClearEmptiesTypedAndUntypedFieldsOfAHandBuiltItem(t *testing.T) {
	d := ItemData{ItemType: "book", Title: "Old", Tags: []Tag{{Tag: "a"}}, Collections: []string{"C"}, ParentItem: "PARENT01"}
	if err := d.SetField("publisher", "P"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetField("customList", []int{1}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"title", "tags", "collections", "parentItem", "publisher", "customList", "language", "relations"} {
		d.Clear(name)
	}

	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"itemType": "book", "title": "", "tags": []any{}, "collections": []any{}, "parentItem": false,
		"publisher": "", "customList": []any{}, "language": "", "relations": map[string]any{},
	}
	if got := decodeAny(t, out); !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %s\nwant %v", out, want)
	}
}

func TestCreatorWritesBothNameFieldsUnlessItIsASingleFieldName(t *testing.T) {
	tests := []struct {
		name string
		in   Creator
		want string
	}{
		{"mononym in lastName", Creator{CreatorType: "author", LastName: "Plato"}, `{"creatorType":"author","firstName":"","lastName":"Plato"}`},
		{"empty first and last", Creator{CreatorType: "editor"}, `{"creatorType":"editor","firstName":"","lastName":""}`},
		{"two fields", Creator{CreatorType: "author", FirstName: "Ada", LastName: "Lovelace"}, `{"creatorType":"author","firstName":"Ada","lastName":"Lovelace"}`},
		{"single field", Creator{CreatorType: "editor", Name: "WHO"}, `{"creatorType":"editor","name":"WHO"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := json.Marshal(tt.in)
			if err != nil || string(b) != tt.want {
				t.Fatalf("got %s, %v; want %s", b, err, tt.want)
			}
			var back Creator
			if err := json.Unmarshal(b, &back); err != nil || back != tt.in {
				t.Fatalf("round trip gave %+v, %v", back, err)
			}
		})
	}
}

// Zotero desktop applies fields in the order they arrive and refuses a
// filename or path that comes before linkMode.
func TestItemDataIsSentWithLinkModeBeforeFilenameAndPath(t *testing.T) {
	d := ItemData{ItemType: "attachment", LinkMode: "linked_file", ContentType: "application/pdf", Filename: "a.pdf"}
	if err := d.SetField("path", "C:/a.pdf"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetField("charset", "utf-8"); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"itemType":"attachment","linkMode":"linked_file","contentType":"application/pdf","filename":"a.pdf","charset":"utf-8","path":"C:/a.pdf"}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
}

func TestRawFieldValuesAreCheckedWhenWritten(t *testing.T) {
	b, err := json.Marshal(ItemData{ItemType: "book", Fields: map[string]json.RawMessage{"extra": nil}})
	if err != nil || string(b) != `{"itemType":"book","extra":null}` {
		t.Fatalf("nil value: %s, %v", b, err)
	}
	bad := ItemData{ItemType: "book", Fields: map[string]json.RawMessage{"extra": json.RawMessage(`"a","itemType":"note"`)}}
	if b, err := json.Marshal(bad); err == nil {
		t.Fatalf("malformed value was written: %s", b)
	}
}
