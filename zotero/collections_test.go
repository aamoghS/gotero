package gotero

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestReplaceCollectionPutsFullDataAndClearsParent(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "61")
		writeJSON(w, 200, map[string]any{})
	}))
	var col CollectionData
	if err := json.Unmarshal([]byte(`{"key":"SUB00001","version":60,"name":"Sub","parentCollection":"TOP00001"}`), &col); err != nil {
		t.Fatal(err)
	}
	col.Name, col.ParentCollection = "Renamed", ""

	v, err := env.ReplaceCollection(t.Context(), Collection{Key: "SUB00001", Version: 60, Data: col})
	if err != nil || v != 61 {
		t.Fatalf("ReplaceCollection = %d, %v", v, err)
	}
	r := rec.all()[0]
	if r.Method != "PUT" || r.Path != "/groups/1/collections/SUB00001" || r.Header.Get("If-Unmodified-Since-Version") != "60" {
		t.Fatalf("request %s %s version %q", r.Method, r.Path, r.Header.Get("If-Unmodified-Since-Version"))
	}
	var sent map[string]any
	_ = json.Unmarshal(r.Body, &sent)
	if sent["key"] != "SUB00001" || sent["version"] != float64(60) || sent["name"] != "Renamed" || sent["parentCollection"] != false {
		t.Fatalf("body %s", r.Body)
	}
	if got, ok := sent["relations"].(map[string]any); !ok || len(got) != 0 {
		t.Fatalf("relations = %v, want an explicit empty object", sent["relations"])
	}
}

func TestReplaceCollectionChecksAndMaps412(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "stale", http.StatusPreconditionFailed)
	}))
	ctx := t.Context()

	if _, err := env.ReplaceCollection(ctx, Collection{Key: "SUB00001", Data: CollectionData{Name: "x"}}); !errors.Is(err, ErrPreconditionRequired) {
		t.Fatalf("no version: err = %v, want ErrPreconditionRequired", err)
	}
	if _, err := env.ReplaceCollection(ctx, Collection{Version: 2}); err == nil {
		t.Fatal("a collection without a key must be refused")
	}
	if rec.count() != 0 {
		t.Fatalf("refused replaces reached the server %d times", rec.count())
	}
	if _, err := env.ReplaceCollection(ctx, Collection{Key: "SUB00001", Version: 2, Data: CollectionData{Name: "x"}}, IfVersion(7)); !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("err = %v, want ErrPreconditionFailed", err)
	}
	if got := rec.all()[0].Header.Get("If-Unmodified-Since-Version"); got != "7" {
		t.Fatalf("version header %q, want 7", got)
	}
}

func TestAddAndRemoveFromCollectionSendOnlyWhatChanges(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { okWrite(w, 2, 12) }))
	in := readItem(t, "AAAA0001", 3, []string{"COLL0001", "OTHER001"})
	out := readItem(t, "BBBB0002", 4, nil)

	if _, err := env.AddToCollection(t.Context(), "COLL0001", []Item{in, out}); err != nil {
		t.Fatal(err)
	}
	body := bodyArray(t, rec.all()[0])
	if len(body) != 1 || body[0]["key"] != "BBBB0002" || body[0]["version"] != float64(4) || fmt.Sprint(body[0]["collections"]) != "[COLL0001]" {
		t.Fatalf("add body %v", body)
	}

	if _, err := env.RemoveFromCollection(t.Context(), "COLL0001", []Item{in, out}); err != nil {
		t.Fatal(err)
	}
	body = bodyArray(t, rec.all()[1])
	if len(body) != 1 || body[0]["key"] != "AAAA0001" || fmt.Sprint(body[0]["collections"]) != "[OTHER001]" {
		t.Fatalf("remove body %v", body)
	}

	before := rec.count()
	if _, err := env.AddToCollection(t.Context(), "COLL0001", []Item{in}); err != nil {
		t.Fatal(err)
	}
	if rec.count() != before {
		t.Fatal("adding an item that is already in the collection must not send a request")
	}
}

func TestRemoveLastCollectionSendsEmptyArray(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { okWrite(w, 1, 12) }))
	if _, err := env.RemoveFromCollection(t.Context(), "COLL0001", []Item{readItem(t, "AAAA0001", 3, []string{"COLL0001"})}); err != nil {
		t.Fatal(err)
	}
	if got := bodyArray(t, rec.all()[0])[0]["collections"]; fmt.Sprint(got) != "[]" || got == nil {
		t.Fatalf("collections = %#v, want an empty array", got)
	}
}
