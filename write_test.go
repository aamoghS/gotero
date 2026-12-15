package gotero

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func newItems(n int) []ItemData {
	items := make([]ItemData, n)
	for i := range items {
		items[i] = ItemData{ItemType: "book", Title: "Book " + strconv.Itoa(i)}
	}
	return items
}

func TestCreateItemsChunksAtFiftyAndCorrectsIndexes(t *testing.T) {
	var call atomic.Int32
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		chunk := int(call.Add(1))
		b, _ := io.ReadAll(r.Body)
		n := len(bodyArray(t, recordedRequest{Body: b}))
		resp := map[string]any{"successful": map[string]any{}, "success": map[string]string{}, "unchanged": map[string]string{}, "failed": map[string]any{}}
		for i := range n {
			idx := strconv.Itoa(i)
			if chunk == 2 && i == 1 {
				resp["failed"].(map[string]any)[idx] = map[string]any{"key": "", "code": 400, "message": "bad item"}
				continue
			}
			key := fmt.Sprintf("C%dI%d", chunk, i)
			resp["success"].(map[string]string)[idx] = key
			resp["successful"].(map[string]any)[idx] = map[string]any{"key": key, "data": map[string]any{"key": key}}
		}
		w.Header().Set("Last-Modified-Version", strconv.Itoa(100+chunk))
		writeJSON(w, 200, resp)
	}))

	res, err := env.CreateItems(t.Context(), newItems(120))
	if err != nil {
		t.Fatal(err)
	}

	var sizes []int
	for _, r := range rec.all() {
		sizes = append(sizes, len(bodyArray(t, r)))
	}
	if !slices.Equal(sizes, []int{50, 50, 20}) {
		t.Fatalf("request sizes %v, want [50 50 20]", sizes)
	}
	if len(res.Success) != 119 || len(res.Successful) != 119 {
		t.Fatalf("merged %d successes and %d bodies, want 119", len(res.Success), len(res.Successful))
	}
	for _, c := range []struct {
		idx int
		key string
	}{{0, "C1I0"}, {49, "C1I49"}, {50, "C2I0"}, {52, "C2I2"}, {100, "C3I0"}, {119, "C3I19"}} {
		if res.Success[c.idx] != c.key {
			t.Errorf("Success[%d] = %q, want %q", c.idx, res.Success[c.idx], c.key)
		}
	}
	if _, ok := res.Success[51]; ok {
		t.Error("index 51 failed and must not be in Success")
	}
	if f, ok := res.Failed[51]; !ok || f.Code != 400 || f.Message != "bad item" || len(res.Failed) != 1 {
		t.Fatalf("Failed = %+v, want one failure at index 51", res.Failed)
	}
	if res.LastModifiedVersion != 103 {
		t.Fatalf("LastModifiedVersion = %d, want 103", res.LastModifiedVersion)
	}
	if err := res.Err(); err == nil || !strings.Contains(err.Error(), "bad item") || !strings.Contains(err.Error(), "51") {
		t.Fatalf("Err() = %v", err)
	}
}

func okWrite(w http.ResponseWriter, n int, version int) {
	resp := map[string]any{"successful": map[string]any{}, "success": map[string]string{}, "unchanged": map[string]string{}, "failed": map[string]any{}}
	for i := range n {
		resp["success"].(map[string]string)[strconv.Itoa(i)] = "KEY" + strconv.Itoa(i)
	}
	w.Header().Set("Last-Modified-Version", strconv.Itoa(version))
	writeJSON(w, 200, resp)
}

func TestVersionHeaderIsSentChainedAndOmittedWhenUnknown(t *testing.T) {
	var call atomic.Int32
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		okWrite(w, 50, 20+int(call.Add(1)))
	}))

	if _, err := env.CreateItems(t.Context(), newItems(100), IfVersion(20)); err != nil {
		t.Fatal(err)
	}
	reqs := rec.all()
	if got := reqs[0].Header.Get("If-Unmodified-Since-Version"); got != "20" {
		t.Fatalf("first chunk version header %q, want 20", got)
	}
	if got := reqs[1].Header.Get("If-Unmodified-Since-Version"); got != "21" {
		t.Fatalf("second chunk must continue from the version the first returned, got %q", got)
	}

	rec2 := &recorder{}
	env2 := newEnv(t, rec2.wrap(func(w http.ResponseWriter, r *http.Request) { okWrite(w, 1, 5) }))
	if _, err := env2.CreateItems(t.Context(), newItems(1)); err != nil {
		t.Fatal(err)
	}
	if got := rec2.all()[0].Header.Get("If-Unmodified-Since-Version"); got != "" {
		t.Fatalf("unconditional create sent version header %q", got)
	}
}

func TestStaleVersionIsErrPreconditionFailedAndKeepsEarlierResults(t *testing.T) {
	var call atomic.Int32
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if call.Add(1) == 2 {
			http.Error(w, "Library has been modified since specified version", http.StatusPreconditionFailed)
			return
		}
		okWrite(w, 50, 31)
	}))
	res, err := env.CreateItems(t.Context(), newItems(100), IfVersion(30))
	if !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("err = %v, want ErrPreconditionFailed", err)
	}
	if len(res.Success) != 50 {
		t.Fatalf("the first chunk's %d successes were lost", len(res.Success))
	}
}

func TestWriteTokenIsReusedOnRetryAndDiffersPerChunk(t *testing.T) {
	var call atomic.Int32
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		if call.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		okWrite(w, 50, 9)
	}))
	if _, err := env.CreateItems(t.Context(), newItems(60)); err != nil {
		t.Fatal(err)
	}
	reqs := rec.all()
	if len(reqs) != 3 {
		t.Fatalf("server saw %d requests, want 3 (503, retry, second chunk)", len(reqs))
	}
	tok := func(i int) string { return reqs[i].Header.Get("Zotero-Write-Token") }
	if len(tok(0)) != 32 {
		t.Fatalf("token %q is not 32 characters", tok(0))
	}
	if tok(0) != tok(1) {
		t.Fatalf("retry used a new token: %q then %q", tok(0), tok(1))
	}
	if tok(2) == tok(0) {
		t.Fatal("the next chunk reused the first chunk's token")
	}
}

func TestUpdatesDoNotCarryAWriteToken(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { okWrite(w, 1, 5) }))
	it := Item{Key: "ABCD2345", Version: 4, Data: ItemData{ItemType: "book", Title: "T"}}
	if _, err := env.UpdateItems(t.Context(), []Item{it}); err != nil {
		t.Fatal(err)
	}
	r := rec.all()[0]
	if r.Header.Get("Zotero-Write-Token") != "" {
		t.Fatal("updates must not send a write token")
	}
	body := bodyArray(t, r)
	if body[0]["key"] != "ABCD2345" || body[0]["version"] != float64(4) || body[0]["title"] != "T" {
		t.Fatalf("update body %v", body)
	}
}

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

func TestReplaceRefusesDataThatWouldWipeTheObject(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	ctx := t.Context()

	if _, err := env.ReplaceItem(ctx, Item{Key: "ABCD2345", Version: 3}); err == nil {
		t.Fatal("an item with no itemType must be refused")
	}
	if _, err := env.ReplaceCollection(ctx, Collection{Key: "SUB00001", Version: 3}); err == nil {
		t.Fatal("a collection with no name must be refused")
	}
	if rec.count() != 0 {
		t.Fatalf("refused replaces sent %d requests", rec.count())
	}
}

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

func TestDeleteFetchesLibraryVersionThenChunksAndChains(t *testing.T) {
	rec := &recorder{}
	var deletes atomic.Int32
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Last-Modified-Version", "70")
			writeJSON(w, 200, []any{})
			return
		}
		w.Header().Set("Last-Modified-Version", strconv.Itoa(70+int(deletes.Add(1))))
		w.WriteHeader(http.StatusNoContent)
	}))
	keys := make([]string, 120)
	for i := range keys {
		keys[i] = fmt.Sprintf("K%07d", i)
	}

	v, err := env.DeleteItems(t.Context(), keys)
	if err != nil || v != 73 {
		t.Fatalf("DeleteItems = %d, %v", v, err)
	}
	reqs := rec.all()
	if len(reqs) != 4 || reqs[0].Method != "GET" {
		t.Fatalf("want a version lookup then 3 deletes, got %d requests", len(reqs))
	}
	var sizes, versions []string
	for _, r := range reqs[1:] {
		if r.Method != "DELETE" || r.Path != "/groups/1/items" {
			t.Fatalf("request %s %s", r.Method, r.Path)
		}
		sizes = append(sizes, strconv.Itoa(len(strings.Split(r.Query.Get("itemKey"), ","))))
		versions = append(versions, r.Header.Get("If-Unmodified-Since-Version"))
	}
	if !slices.Equal(sizes, []string{"50", "50", "20"}) || !slices.Equal(versions, []string{"70", "71", "72"}) {
		t.Fatalf("delete sizes %v versions %v", sizes, versions)
	}
}

func TestDeleteUsesGivenVersionAndMapsConflict(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "stale", http.StatusPreconditionFailed)
	}))
	_, err := env.DeleteCollections(t.Context(), []string{"COLL0001", "COLL0002"}, IfVersion(12))
	if !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("err = %v", err)
	}
	reqs := rec.all()
	if len(reqs) != 1 || reqs[0].Header.Get("If-Unmodified-Since-Version") != "12" || reqs[0].Query.Get("collectionKey") != "COLL0001,COLL0002" {
		t.Fatalf("requests %+v", reqs)
	}
}

func TestCollectionAndSearchWrites(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			okWrite(w, 1, 8)
			return
		}
		w.Header().Set("Last-Modified-Version", "9")
		w.WriteHeader(http.StatusNoContent)
	}))
	ctx := t.Context()

	if _, err := env.CreateCollections(ctx, []CollectionData{{Name: "Top"}, {Name: "Sub", ParentCollection: "TOP00001"}}); err != nil {
		t.Fatal(err)
	}
	var col CollectionData
	_ = json.Unmarshal([]byte(`{"key":"SUB00001","version":6,"name":"Sub","parentCollection":"TOP00001","relations":{}}`), &col)
	col.ParentCollection = ""
	if _, err := env.UpdateCollection(ctx, Collection{Key: "SUB00001", Version: 6, Data: col}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.CreateSearches(ctx, []SearchData{{Name: "S", Conditions: []SearchCondition{{Condition: "tag", Operator: "is", Value: "x"}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DeleteSearches(ctx, []string{"SRCH0001"}, IfVersion(9)); err != nil {
		t.Fatal(err)
	}

	reqs := rec.all()
	create := bodyArray(t, reqs[0])
	if reqs[0].Path != "/groups/1/collections" || create[0]["name"] != "Top" || create[1]["parentCollection"] != "TOP00001" {
		t.Fatalf("create collections: %s %s", reqs[0].Path, reqs[0].Body)
	}
	if _, has := create[0]["parentCollection"]; has {
		t.Fatalf("a new top-level collection should not send parentCollection: %s", reqs[0].Body)
	}
	if reqs[0].Header.Get("Zotero-Write-Token") == "" {
		t.Fatal("collection creates need a write token")
	}
	if reqs[1].Method != "PATCH" || reqs[1].Path != "/groups/1/collections/SUB00001" || reqs[1].Header.Get("If-Unmodified-Since-Version") != "6" {
		t.Fatalf("update collection: %s %s", reqs[1].Method, reqs[1].Path)
	}
	var patched map[string]any
	_ = json.Unmarshal(reqs[1].Body, &patched)
	if patched["parentCollection"] != false {
		t.Fatalf("moving to top level must send parentCollection:false, got %s", reqs[1].Body)
	}
	if reqs[2].Path != "/groups/1/searches" || reqs[3].Query.Get("searchKey") != "SRCH0001" {
		t.Fatalf("search requests: %+v %+v", reqs[2].Path, reqs[3].Query)
	}
}

func searchOf(key string, version int, name string) Search {
	return Search{Key: key, Version: version, Data: SearchData{Name: name, Conditions: []SearchCondition{{Condition: "tag", Operator: "is", Value: "x"}}}}
}

func TestUpdateSearchesPostsKeyAndVersionInChunksAndMapsIndexes(t *testing.T) {
	var call atomic.Int32
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		chunk := int(call.Add(1))
		resp := map[string]any{"successful": map[string]any{}, "success": map[string]string{}, "unchanged": map[string]string{}, "failed": map[string]any{}}
		if chunk == 1 {
			resp["failed"].(map[string]any)["2"] = map[string]any{"key": "SRCH0002", "code": 412, "message": "Search has been modified since specified version"}
			resp["success"].(map[string]string)["0"] = "SRCH0000"
		} else {
			resp["unchanged"].(map[string]string)["1"] = "SRCH0051"
		}
		w.Header().Set("Last-Modified-Version", strconv.Itoa(40+chunk))
		writeJSON(w, 200, resp)
	}))
	searches := make([]Search, 70)
	for i := range searches {
		searches[i] = searchOf(fmt.Sprintf("SRCH%04d", i), 10+i, "S"+strconv.Itoa(i))
	}

	res, err := env.UpdateSearches(t.Context(), searches)
	if err != nil {
		t.Fatal(err)
	}
	reqs := rec.all()
	if len(reqs) != 2 {
		t.Fatalf("server saw %d requests, want 2 chunks", len(reqs))
	}
	for i, r := range reqs {
		if r.Method != "POST" || r.Path != "/groups/1/searches" {
			t.Fatalf("request %d: %s %s", i, r.Method, r.Path)
		}
		if r.Header.Get("Zotero-Write-Token") != "" || r.Header.Get("If-Unmodified-Since-Version") != "" {
			t.Fatalf("request %d: unexpected write token or library version header", i)
		}
	}
	first, second := bodyArray(t, reqs[0]), bodyArray(t, reqs[1])
	if len(first) != 50 || len(second) != 20 {
		t.Fatalf("chunk sizes %d and %d, want 50 and 20", len(first), len(second))
	}
	if first[3]["key"] != "SRCH0003" || first[3]["version"] != float64(13) || first[3]["name"] != "S3" {
		t.Fatalf("first chunk entry 3: %v", first[3])
	}
	if conds, ok := second[0]["conditions"].([]any); !ok || len(conds) != 1 || second[0]["key"] != "SRCH0050" {
		t.Fatalf("second chunk entry 0: %v", second[0])
	}
	if res.Success[0] != "SRCH0000" || res.Failed[2].Code != 412 || res.Unchanged[51] != "SRCH0051" {
		t.Fatalf("indexes must point into the caller's slice: %+v", res)
	}
	if len(res.Failed) != 1 || len(res.Success) != 1 || res.LastModifiedVersion != 42 {
		t.Fatalf("result %+v", res)
	}
	if err := res.Err(); err == nil || !strings.Contains(err.Error(), "object 2") {
		t.Fatalf("Err() = %v", err)
	}
}

func TestUpdateSearchesUsesIdentityFromSearchAndHonorsIfVersion(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { okWrite(w, 1, 8) }))
	// Data carries no identity of its own, as for a Search built by hand.
	if _, err := env.UpdateSearches(t.Context(), []Search{searchOf("SRCH0001", 6, "Renamed")}, IfVersion(7)); err != nil {
		t.Fatal(err)
	}
	r := rec.all()[0]
	if got := r.Header.Get("If-Unmodified-Since-Version"); got != "7" {
		t.Fatalf("version header %q, want 7", got)
	}
	if body := bodyArray(t, r); body[0]["key"] != "SRCH0001" || body[0]["version"] != float64(6) {
		t.Fatalf("body %s", r.Body)
	}
}

func TestUpdateSearchesRefusesAKeylessEntryBeforeSendingAnything(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, map[string]any{}) }))
	searches := []Search{searchOf("SRCH0001", 6, "S"), searchOf("", 0, "New")}
	_, err := env.UpdateSearches(t.Context(), searches)
	if err == nil || !strings.Contains(err.Error(), "CreateSearches") {
		t.Fatalf("err = %v, want one that points to CreateSearches", err)
	}
	if rec.count() != 0 {
		t.Fatalf("a refused update sent %d requests, the keyed entry included", rec.count())
	}
}

func TestUpdateSearchesMaps412AndEmptyInputSendsNothing(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "stale", http.StatusPreconditionFailed)
	}))
	if _, err := env.UpdateSearches(t.Context(), []Search{searchOf("SRCH0001", 6, "S")}, IfVersion(3)); !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("err = %v, want ErrPreconditionFailed", err)
	}
	before := rec.count()
	if res, err := env.UpdateSearches(t.Context(), nil); err != nil || len(res.Success) != 0 || rec.count() != before {
		t.Fatalf("empty update: %+v, %v, %d new requests", res, err, rec.count()-before)
	}
}

func readItem(t *testing.T, key string, version int, collections []string, tags ...string) Item {
	t.Helper()
	data := map[string]any{"key": key, "version": version, "itemType": "book", "collections": collections}
	var tagList []map[string]any
	for _, tg := range tags {
		tagList = append(tagList, map[string]any{"tag": tg})
	}
	data["tags"] = tagList
	b, _ := json.Marshal(map[string]any{"key": key, "version": version, "data": data})
	var it Item
	if err := json.Unmarshal(b, &it); err != nil {
		t.Fatal(err)
	}
	return it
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

func TestAddTagsMergesWithoutDuplicates(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { okWrite(w, 1, 12) }))
	it := readItem(t, "AAAA0001", 3, nil, "old")
	if _, err := env.AddTags(t.Context(), []Item{it}, []string{"old", "new"}); err != nil {
		t.Fatal(err)
	}
	tags, _ := json.Marshal(bodyArray(t, rec.all()[0])[0]["tags"])
	if string(tags) != `[{"tag":"old"},{"tag":"new"}]` {
		t.Fatalf("tags %s", tags)
	}
}

func TestDeleteTagsJoinsWithPipes(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	if _, err := env.DeleteTags(t.Context(), []string{"a", "b c"}, IfVersion(3)); err != nil {
		t.Fatal(err)
	}
	r := rec.all()[0]
	if r.Method != "DELETE" || r.Path != "/groups/1/tags" || r.Query.Get("tag") != "a || b c" {
		t.Fatalf("request %s %s %v", r.Method, r.Path, r.Query)
	}
}

func TestSetFullTextPutsContent(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	if err := env.SetFullText(t.Context(), "ABCD2345", FullTextContent{Content: "hi", IndexedPages: 1, TotalPages: 2}); err != nil {
		t.Fatal(err)
	}
	r := rec.all()[0]
	var sent map[string]any
	_ = json.Unmarshal(r.Body, &sent)
	if r.Method != "PUT" || r.Path != "/groups/1/items/ABCD2345/fulltext" || sent["content"] != "hi" || sent["totalPages"] != float64(2) {
		t.Fatalf("request %s %s %s", r.Method, r.Path, r.Body)
	}
}

func TestLocalModeRefusesEveryWrite(t *testing.T) {
	rec := &recorder{}
	env := newEnvFor(t, Library{Type: UserLibrary, ID: "5"}, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, []any{})
	}), WithLocal())
	ctx := t.Context()
	item := Item{Key: "ABCD2345", Version: 1, Data: ItemData{ItemType: "book"}}

	writes := map[string]func() error{
		"CreateItems":          func() error { _, err := env.CreateItems(ctx, newItems(1)); return err },
		"UpdateItem":           func() error { _, err := env.UpdateItem(ctx, item); return err },
		"UpdateItems":          func() error { _, err := env.UpdateItems(ctx, []Item{item}); return err },
		"DeleteItems":          func() error { _, err := env.DeleteItems(ctx, []string{"A"}); return err },
		"CreateCollections":    func() error { _, err := env.CreateCollections(ctx, []CollectionData{{Name: "x"}}); return err },
		"UpdateCollection":     func() error { _, err := env.UpdateCollection(ctx, Collection{Key: "A", Version: 1}); return err },
		"ReplaceItem":          func() error { _, err := env.ReplaceItem(ctx, item); return err },
		"ReplaceCollection":    func() error { _, err := env.ReplaceCollection(ctx, Collection{Key: "A", Version: 1}); return err },
		"DeleteCollections":    func() error { _, err := env.DeleteCollections(ctx, []string{"A"}); return err },
		"AddToCollection":      func() error { _, err := env.AddToCollection(ctx, "C", []Item{item}); return err },
		"RemoveFromCollection": func() error { _, err := env.RemoveFromCollection(ctx, "C", []Item{item}); return err },
		"AddTags":              func() error { _, err := env.AddTags(ctx, []Item{item}, []string{"t"}); return err },
		"DeleteTags":           func() error { _, err := env.DeleteTags(ctx, []string{"t"}); return err },
		"CreateSearches":       func() error { _, err := env.CreateSearches(ctx, []SearchData{{Name: "s"}}); return err },
		"UpdateSearches":       func() error { _, err := env.UpdateSearches(ctx, []Search{{Key: "A", Version: 1}}); return err },
		"DeleteSearches":       func() error { _, err := env.DeleteSearches(ctx, []string{"A"}); return err },
		"SetSettings": func() error {
			_, err := env.SetSettings(ctx, map[string]Setting{"k": {Value: json.RawMessage(`1`)}})
			return err
		},
		"DeleteSetting": func() error { _, err := env.DeleteSetting(ctx, "k"); return err },
		"SetFullText":   func() error { return env.SetFullText(ctx, "A", FullTextContent{}) },
	}
	for name, call := range writes {
		if err := call(); !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s err = %v, want ErrReadOnly", name, err)
		}
	}
	if rec.count() != 0 {
		t.Fatalf("local mode sent %d requests for refused writes", rec.count())
	}
	if _, err := env.Items(nil).Page(ctx); err != nil {
		t.Fatalf("reads must still work in local mode: %v", err)
	}
}

func TestPatchResultIndexesPointIntoTheCallersSlice(t *testing.T) {
	// A and C already have what the call asks for, so only B and D are sent.
	items := []Item{
		readItem(t, "AAAA0001", 3, []string{"COLL0001"}),
		readItem(t, "BBBB0002", 4, nil),
		readItem(t, "CCCC0003", 5, []string{"COLL0001"}),
		readItem(t, "DDDD0004", 6, nil),
	}
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "12")
		writeJSON(w, 200, map[string]any{
			"success":    map[string]string{"0": "BBBB0002"},
			"successful": map[string]any{"0": map[string]any{"key": "BBBB0002"}},
			"failed":     map[string]any{"1": map[string]any{"key": "DDDD0004", "code": 412, "message": "stale"}},
		})
	}))

	res, err := env.AddToCollection(t.Context(), "COLL0001", items)
	if err != nil {
		t.Fatal(err)
	}
	if sent := bodyArray(t, rec.all()[0]); len(sent) != 2 {
		t.Fatalf("sent %d objects, want 2", len(sent))
	}
	if len(res.Success) != 1 || res.Success[1] != "BBBB0002" {
		t.Fatalf("Success = %v, want B (items[1]) at index 1", res.Success)
	}
	if _, ok := res.Successful[1]; !ok || len(res.Successful) != 1 {
		t.Fatalf("Successful = %v, want index 1", res.Successful)
	}
	if f, ok := res.Failed[3]; !ok || f.Key != "DDDD0004" || len(res.Failed) != 1 {
		t.Fatalf("Failed = %v, want D (items[3]) at index 3", res.Failed)
	}
	if err := res.Err(); err == nil || !strings.Contains(err.Error(), "object 3") {
		t.Fatalf("Err() = %v, want it to name object 3", err)
	}
	if res.LastModifiedVersion != 12 {
		t.Fatalf("LastModifiedVersion = %d", res.LastModifiedVersion)
	}
}

func TestAddTagsHonorsIfVersion(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { okWrite(w, 1, 12) }))
	if _, err := env.AddTags(t.Context(), []Item{readItem(t, "AAAA0001", 3, nil)}, []string{"x"}, IfVersion(9)); err != nil {
		t.Fatal(err)
	}
	if got := rec.all()[0].Header.Get("If-Unmodified-Since-Version"); got != "9" {
		t.Fatalf("version header %q, want 9", got)
	}
}

func TestWriteResultRejectsNonNumericIndexes(t *testing.T) {
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"success": map[string]string{"0": "AAAA0001", "x": "BBBB0002"}})
	}))
	res, err := env.CreateItems(t.Context(), newItems(2))
	if err == nil || !strings.Contains(err.Error(), `"x"`) {
		t.Fatalf("err = %v, want one naming the bad index", err)
	}
	if res.Success[0] != "AAAA0001" {
		t.Fatalf("valid indexes were lost: %v", res.Success)
	}
}
