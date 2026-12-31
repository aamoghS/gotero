package gotero

import (
	"encoding/json"
	"net/http"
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
