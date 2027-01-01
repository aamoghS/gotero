package gotero

import (
	"encoding/json"
	"net/http"
	"testing"
)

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
