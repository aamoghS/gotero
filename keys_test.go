package gotero

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestCallerKeysThatAreDotSegmentsOrEmptyAreRefusedWithoutARequest(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "9")
		writeJSON(w, http.StatusOK, map[string]any{})
	}))
	ctx := t.Context()
	drain := func(l List[Item]) error {
		for _, err := range l.All(ctx) {
			if err != nil {
				return err
			}
		}
		return nil
	}
	drainCols := func(l List[Collection]) error {
		for _, err := range l.All(ctx) {
			if err != nil {
				return err
			}
		}
		return nil
	}
	drainTags := func(l List[TagEntry]) error {
		for _, err := range l.All(ctx) {
			if err != nil {
				return err
			}
		}
		return nil
	}
	calls := map[string]func(key string) error{
		"ItemTags":           func(k string) error { return drainTags(env.ItemTags(k, nil)) },
		"CollectionTags":     func(k string) error { return drainTags(env.CollectionTags(k, nil)) },
		"Item":               func(k string) error { _, err := env.Item(ctx, k, nil); return err },
		"Children":           func(k string) error { return drain(env.Children(k, nil)) },
		"CollectionItems":    func(k string) error { return drain(env.CollectionItems(k, nil)) },
		"CollectionItemsTop": func(k string) error { return drain(env.CollectionItemsTop(k, nil)) },
		"NumCollectionItems": func(k string) error { _, err := env.NumCollectionItems(ctx, k); return err },
		"Collection":         func(k string) error { _, err := env.Collection(ctx, k); return err },
		"CollectionsSub":     func(k string) error { return drainCols(env.CollectionsSub(k, nil)) },
		"FullText":           func(k string) error { _, err := env.FullText(ctx, k); return err },
		"File":               func(k string) error { _, err := env.File(ctx, k); return err },
		"Setting":            func(k string) error { _, err := env.Setting(ctx, k); return err },
		"SetFullText":        func(k string) error { return env.SetFullText(ctx, k, FullTextContent{Content: "x"}) },
		"KeyInfo":            func(k string) error { _, err := env.KeyInfo(ctx, k); return err },
		"UpdateItem":         func(k string) error { _, err := env.UpdateItem(ctx, Item{Key: k, Version: 1}); return err },
		"UpdateCollection":   func(k string) error { _, err := env.UpdateCollection(ctx, Collection{Key: k, Version: 1}); return err },
		"ReplaceItem": func(k string) error {
			_, err := env.ReplaceItem(ctx, Item{Key: k, Version: 1, Data: ItemData{ItemType: "book"}})
			return err
		},
		"ReplaceCollection": func(k string) error {
			_, err := env.ReplaceCollection(ctx, Collection{Key: k, Version: 1, Data: CollectionData{Name: "n"}})
			return err
		},
	}
	for name, call := range calls {
		for _, key := range []string{".", ".."} {
			before := rec.count()
			if err := call(key); err == nil || !strings.Contains(err.Error(), "invalid") {
				t.Errorf("%s(%q) err = %v, want an invalid error", name, key, err)
			}
			if rec.count() != before {
				t.Errorf("%s(%q) sent a request", name, key)
			}
		}
	}
	// Methods that read an empty key as "none" keep doing so; the rest refuse it.
	for _, name := range []string{"Item", "Children", "CollectionItems", "Collection", "FullText", "File", "SetFullText", "UpdateItem", "UpdateCollection", "ItemTags", "CollectionTags"} {
		before := rec.count()
		if err := calls[name](""); err == nil {
			t.Errorf("%s(\"\") succeeded, want an error", name)
		}
		if rec.count() != before {
			t.Errorf("%s(\"\") sent a request", name)
		}
	}
}

func TestOrdinaryKeysStillReachTheirPath(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, json.RawMessage(`{"key":"AB.D2345"}`))
	}))
	if _, err := env.Item(t.Context(), "AB.D2345", nil); err != nil {
		t.Fatal(err)
	}
	if r := rec.all()[0]; r.Path != "/groups/1/items/AB.D2345" {
		t.Fatalf("path %q", r.Path)
	}
}

func TestNewRefusesADotSegmentLibraryID(t *testing.T) {
	for _, id := range []string{".", ".."} {
		if _, err := New(Library{Type: GroupLibrary, ID: id}, ""); err == nil {
			t.Errorf("New with library ID %q succeeded", id)
		}
	}
}
