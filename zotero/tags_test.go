package gotero

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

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

// The server splits the tag parameter on " || ", so a name that would split
// there deletes other tags than the one asked for.
func TestDeleteTagsRefusesNamesTheServerWouldSplit(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, name := range []string{"a || b", "a ||", " || b"} {
		// The bad name sits past the first batch of 50, and no version is given,
		// so nothing at all may be sent, not even the version lookup.
		var tags []string
		for i := range 60 {
			tags = append(tags, "t"+strconv.Itoa(i))
		}
		tags = append(tags, name, "last")
		_, err := env.DeleteTags(t.Context(), tags)
		if err == nil || !strings.HasPrefix(err.Error(), "zotero: ") || !strings.Contains(err.Error(), strconv.Quote(name)) {
			t.Errorf("DeleteTags with %q: err = %v, want a zotero error naming the tag", name, err)
		}
	}
	if n := rec.count(); n != 0 {
		t.Fatalf("sent %d requests, want none", n)
	}
}

func TestDeleteTagsAllowsPipesThatDoNotSplit(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	if _, err := env.DeleteTags(t.Context(), []string{"a||b", "|| c", "d |", "e|| f"}, IfVersion(3)); err != nil {
		t.Fatal(err)
	}
	if got := rec.all()[0].Query.Get("tag"); got != "a||b || || c || d | || e|| f" {
		t.Fatalf("tag = %q", got)
	}
}

// Zotero desktop splits on a bare "||" and trims, unlike zotero.org.
func TestDeleteTagsInLocalModeRefusesAnyDoublePipe(t *testing.T) {
	rec := &recorder{}
	mux, h := localWriteServer(t, rec, testServerID)
	mux.HandleFunc("DELETE /api/users/0/tags", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	env := newLocalEnv(t, h, WithLocalKey(testLocalKey))
	for _, name := range []string{"a||b", "|| c", "e|| f", "a || b"} {
		if _, err := env.DeleteTags(t.Context(), []string{"ok", name}, IfVersion(3)); err == nil || !strings.Contains(err.Error(), strconv.Quote(name)) {
			t.Errorf("DeleteTags with %q: err = %v, want an error naming the tag", name, err)
		}
	}
	if n := rec.count(); n != 0 {
		t.Fatalf("sent %d requests, want none", n)
	}
	if _, err := env.DeleteTags(t.Context(), []string{"d |", "ok"}, IfVersion(3)); err != nil {
		t.Fatal(err)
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
