package gotero

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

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
