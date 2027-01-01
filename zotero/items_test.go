package gotero

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func TestUpdateItemPatchesWithItemVersion(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "58")
		w.WriteHeader(http.StatusNoContent)
	}))
	var d ItemData
	if err := json.Unmarshal([]byte(`{"key":"ABCD2345","version":57,"itemType":"book","title":"Old","publisher":"P","abstractNote":""}`), &d); err != nil {
		t.Fatal(err)
	}
	d.Title = "New"

	v, err := env.UpdateItem(t.Context(), Item{Key: "ABCD2345", Version: 57, Data: d})
	if err != nil || v != 58 {
		t.Fatalf("UpdateItem = %d, %v", v, err)
	}
	r := rec.all()[0]
	if r.Method != "PATCH" || r.Path != "/groups/1/items/ABCD2345" {
		t.Fatalf("request %s %s", r.Method, r.Path)
	}
	if got := r.Header.Get("If-Unmodified-Since-Version"); got != "57" {
		t.Fatalf("version header %q, want 57", got)
	}
	var sent map[string]any
	if err := json.Unmarshal(r.Body, &sent); err != nil {
		t.Fatal(err)
	}
	if sent["title"] != "New" || sent["publisher"] != "P" || sent["abstractNote"] != "" {
		t.Fatalf("read-modify-write lost data: %v", sent)
	}
}

func TestUpdateItemMappingsAndMissingVersion(t *testing.T) {
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "stale", http.StatusPreconditionFailed)
	}))
	_, err := env.UpdateItem(t.Context(), Item{Key: "ABCD2345", Version: 3, Data: ItemData{ItemType: "book"}})
	if !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("err = %v, want ErrPreconditionFailed", err)
	}

	rec := &recorder{}
	env2 := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {}))
	_, err = env2.UpdateItem(t.Context(), Item{Key: "ABCD2345", Data: ItemData{ItemType: "book"}})
	if !errors.Is(err, ErrPreconditionRequired) {
		t.Fatalf("err = %v, want ErrPreconditionRequired", err)
	}
	if rec.count() != 0 {
		t.Fatal("an update without a version must not reach the server")
	}
}

func TestReplaceItemPutsFullDataWithVersionAndReturnsNewVersion(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "58")
		w.WriteHeader(http.StatusNoContent)
	}))
	var d ItemData
	if err := json.Unmarshal([]byte(`{"key":"ABCD2345","version":57,"itemType":"book","title":"Old","publisher":"P","extra":"x"}`), &d); err != nil {
		t.Fatal(err)
	}
	d.Title = "New"
	delete(d.Fields, "publisher")

	v, err := env.ReplaceItem(t.Context(), Item{Key: "ABCD2345", Version: 57, Data: d})
	if err != nil || v != 58 {
		t.Fatalf("ReplaceItem = %d, %v", v, err)
	}
	r := rec.all()[0]
	if r.Method != "PUT" || r.Path != "/groups/1/items/ABCD2345" {
		t.Fatalf("request %s %s", r.Method, r.Path)
	}
	if got := r.Header.Get("If-Unmodified-Since-Version"); got != "57" {
		t.Fatalf("version header %q, want 57", got)
	}
	if got := r.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type %q", got)
	}
	if r.Header.Get("Zotero-Write-Token") != "" {
		t.Fatal("a versioned PUT must not send a write token")
	}
	var sent map[string]any
	if err := json.Unmarshal(r.Body, &sent); err != nil {
		t.Fatalf("body is not one JSON object: %s", r.Body)
	}
	if sent["key"] != "ABCD2345" || sent["version"] != float64(57) || sent["title"] != "New" || sent["extra"] != "x" {
		t.Fatalf("body %s", r.Body)
	}
	if _, has := sent["publisher"]; has {
		t.Fatalf("a full replace must leave out a field the data no longer has: %s", r.Body)
	}
	for _, k := range []string{"tags", "collections"} {
		if got, ok := sent[k].([]any); !ok || len(got) != 0 {
			t.Errorf("%s = %v, want an explicit empty array", k, sent[k])
		}
	}
	if got, ok := sent["relations"].(map[string]any); !ok || len(got) != 0 {
		t.Errorf("relations = %v, want an explicit empty object", sent["relations"])
	}
}

func TestReplaceItemIfVersionOverridesItemVersion(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	v, err := env.ReplaceItem(t.Context(), Item{Key: "ABCD2345", Version: 5, Data: ItemData{ItemType: "book"}}, IfVersion(9))
	if err != nil || v != 0 {
		t.Fatalf("ReplaceItem = %d, %v (a response without Last-Modified-Version reports 0)", v, err)
	}
	r := rec.all()[0]
	var sent map[string]any
	_ = json.Unmarshal(r.Body, &sent)
	if got := r.Header.Get("If-Unmodified-Since-Version"); got != "9" || sent["version"] != float64(9) {
		t.Fatalf("header %q, body version %v, want 9 in both", got, sent["version"])
	}
}

func TestReplaceItemNeedsKeyAndVersionAndMaps412(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "stale", http.StatusPreconditionFailed)
	}))
	ctx := t.Context()

	if _, err := env.ReplaceItem(ctx, Item{Key: "ABCD2345", Data: ItemData{ItemType: "book"}}); !errors.Is(err, ErrPreconditionRequired) {
		t.Fatalf("no version: err = %v, want ErrPreconditionRequired", err)
	}
	if _, err := env.ReplaceItem(ctx, Item{Version: 3, Data: ItemData{ItemType: "book"}}); err == nil {
		t.Fatal("an item without a key must be refused")
	}
	if rec.count() != 0 {
		t.Fatalf("refused replaces reached the server %d times", rec.count())
	}

	_, err := env.ReplaceItem(ctx, Item{Key: "ABCD2345", Version: 3, Data: ItemData{ItemType: "book"}})
	if !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("err = %v, want ErrPreconditionFailed", err)
	}
}

func TestReplaceItemSendsCollectionsOnlyForTopLevelOrServerSentItems(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	ctx := t.Context()

	child := ItemData{ItemType: "note", Note: "n", ParentItem: "PARENT01"}
	if _, err := env.ReplaceItem(ctx, Item{Key: "NOTE0001", Version: 3, Data: child}); err != nil {
		t.Fatal(err)
	}
	var sentChild map[string]any
	if err := json.Unmarshal(rec.all()[0].Body, &sentChild); err != nil {
		t.Fatal(err)
	}
	if _, has := sentChild["collections"]; has {
		t.Errorf("a child item must not get collections: %s", rec.all()[0].Body)
	}
	if got, ok := sentChild["tags"].([]any); !ok || len(got) != 0 {
		t.Errorf("tags = %v, want an explicit empty array", sentChild["tags"])
	}

	var fromServer ItemData
	if err := json.Unmarshal([]byte(`{"key":"NOTE0002","version":3,"itemType":"note","parentItem":"PARENT01","collections":[]}`), &fromServer); err != nil {
		t.Fatal(err)
	}
	if _, err := env.ReplaceItem(ctx, Item{Key: "NOTE0002", Version: 3, Data: fromServer}); err != nil {
		t.Fatal(err)
	}
	var sentServer map[string]any
	if err := json.Unmarshal(rec.all()[1].Body, &sentServer); err != nil {
		t.Fatal(err)
	}
	if got, ok := sentServer["collections"].([]any); !ok || len(got) != 0 {
		t.Errorf("a collections the server sent must be kept: %s", rec.all()[1].Body)
	}
}
