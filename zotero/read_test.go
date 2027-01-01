package zotero

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
)

func pageOf[T any](l List[T]) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := l.Page(ctx)
		return err
	}
}

func TestEndpointsRequestTheDocumentedPaths(t *testing.T) {
	const g = "/groups/1"
	tests := []struct {
		name string
		path string
		call func(*Client) func(context.Context) error
	}{
		{"Items", g + "/items", func(c *Client) func(context.Context) error { return pageOf(c.Items(nil)) }},
		{"Top", g + "/items/top", func(c *Client) func(context.Context) error { return pageOf(c.Top(nil)) }},
		{"Trash", g + "/items/trash", func(c *Client) func(context.Context) error { return pageOf(c.Trash(nil)) }},
		{"Children", g + "/items/ITEM0001/children", func(c *Client) func(context.Context) error { return pageOf(c.Children("ITEM0001", nil)) }},
		{"CollectionItems", g + "/collections/COLL0001/items", func(c *Client) func(context.Context) error {
			return pageOf(c.CollectionItems("COLL0001", nil))
		}},
		{"CollectionItemsTop", g + "/collections/COLL0001/items/top", func(c *Client) func(context.Context) error {
			return pageOf(c.CollectionItemsTop("COLL0001", nil))
		}},
		{"Collections", g + "/collections", func(c *Client) func(context.Context) error { return pageOf(c.Collections(nil)) }},
		{"CollectionsTop", g + "/collections/top", func(c *Client) func(context.Context) error { return pageOf(c.CollectionsTop(nil)) }},
		{"CollectionsSub", g + "/collections/COLL0001/collections", func(c *Client) func(context.Context) error {
			return pageOf(c.CollectionsSub("COLL0001", nil))
		}},
		{"Tags", g + "/tags", func(c *Client) func(context.Context) error { return pageOf(c.Tags(nil)) }},
		{"ItemTags", g + "/items/ITEM0001/tags", func(c *Client) func(context.Context) error { return pageOf(c.ItemTags("ITEM0001", nil)) }},
		{"CollectionTags", g + "/collections/COLL0001/tags", func(c *Client) func(context.Context) error {
			return pageOf(c.CollectionTags("COLL0001", nil))
		}},
		{"Searches", g + "/searches", func(c *Client) func(context.Context) error { return pageOf(c.Searches(nil)) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotPath string
			env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				writeJSON(w, 200, []any{})
			}))
			if err := tt.call(env.Client)(t.Context()); err != nil {
				t.Fatal(err)
			}
			if gotPath != tt.path {
				t.Fatalf("requested %q, want %q", gotPath, tt.path)
			}
		})
	}
}

func TestUserOnlyEndpoints(t *testing.T) {
	t.Run("group library refuses", func(t *testing.T) {
		env := newEnv(t, http.NotFoundHandler())
		if _, err := env.Publications(nil).Page(t.Context()); !errors.Is(err, ErrNotUserLib) {
			t.Fatalf("Publications err = %v", err)
		}
		if _, err := env.Groups(nil).Collect(t.Context()); !errors.Is(err, ErrNotUserLib) {
			t.Fatalf("Groups err = %v", err)
		}
		if _, err := env.Groups(nil).Total(t.Context()); !errors.Is(err, ErrNotUserLib) {
			t.Fatalf("Groups total err = %v", err)
		}
	})
	t.Run("user library paths", func(t *testing.T) {
		var paths []string
		env := newEnvFor(t, Library{Type: UserLibrary, ID: "7"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			writeJSON(w, 200, []any{})
		}))
		if _, err := env.Publications(nil).Page(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := env.Groups(nil).Page(t.Context()); err != nil {
			t.Fatal(err)
		}
		if want := []string{"/users/7/publications/items", "/users/7/groups"}; !slices.Equal(paths, want) {
			t.Fatalf("paths %v, want %v", paths, want)
		}
	})
}

func TestItemAndCollectionDecodeAndMissingIsErrNotFound(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /groups/1/items/ABCD2345", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"key": "ABCD2345", "version": 9, "meta": map[string]any{"numChildren": 1},
			"data": map[string]any{"key": "ABCD2345", "version": 9, "itemType": "book", "title": "T", "publisher": "P"},
		})
	})
	mux.HandleFunc("GET /groups/1/collections/COLL0001", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"key": "COLL0001", "version": 3, "meta": map[string]any{"numItems": 4},
			"data": map[string]any{"key": "COLL0001", "name": "C", "parentCollection": false, "relations": map[string]any{}},
		})
	})
	env := newEnv(t, mux)

	it, err := env.Item(t.Context(), "ABCD2345", nil)
	if err != nil || it.Data.Title != "T" || it.Meta.NumChildren != 1 || it.Data.Field("publisher") != "P" {
		t.Fatalf("Item = %+v, %v", it, err)
	}
	col, err := env.Collection(t.Context(), "COLL0001")
	if err != nil || col.Data.Name != "C" || col.Meta.NumItems != 4 || col.Data.ParentCollection != "" {
		t.Fatalf("Collection = %+v, %v", col, err)
	}
	if _, err := env.Item(t.Context(), "NOPE0000", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing item err = %v, want ErrNotFound", err)
	}
	if _, err := env.Collection(t.Context(), "NOPE0000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing collection err = %v, want ErrNotFound", err)
	}
}

func collectionJSON(key, name, parent string) map[string]any {
	var p any = false
	if parent != "" {
		p = parent
	}
	return map[string]any{"key": key, "version": 1, "data": map[string]any{"key": key, "name": name, "parentCollection": p}}
}

func TestAllCollectionsBuildsTheTree(t *testing.T) {
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, []any{
			collectionJSON("CHILD002", "beta", "ROOT0001"),
			collectionJSON("ROOT0002", "Zebra", ""),
			collectionJSON("GRAND001", "Deep", "CHILD001"),
			collectionJSON("CHILD001", "Alpha", "ROOT0001"),
			collectionJSON("ROOT0001", "Animals", ""),
		})
	}))

	tree, err := env.AllCollections(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Animals", "-Alpha", "--Deep", "-beta", "Zebra"}
	if got := renderTree(tree, 0); !slices.Equal(got, want) {
		t.Fatalf("tree %v, want %v", got, want)
	}

	sub, err := env.AllCollections(t.Context(), "ROOT0001")
	if err != nil {
		t.Fatal(err)
	}
	if got := renderTree(sub, 0); !slices.Equal(got, []string{"Alpha", "-Deep", "beta"}) {
		t.Fatalf("subtree %v", got)
	}
	if _, err := env.AllCollections(t.Context(), "NOPE0000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown root err = %v", err)
	}
}

func TestVersionsAreMergedAcrossPages(t *testing.T) {
	var (
		mu     sync.Mutex
		sinces []string
	)
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("format") != "versions" {
			t.Errorf("format = %q", q.Get("format"))
		}
		mu.Lock()
		sinces = append(sinces, q.Get("since"))
		mu.Unlock()
		w.Header().Set("Total-Results", "3")
		switch q.Get("start") {
		case "":
			next := maps.Clone(q)
			next.Set("start", "1")
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?%s>; rel="next"`, r.Host, r.URL.Path, next.Encode()))
			writeJSON(w, 200, map[string]int{"AAAA0001": 5})
		case "1":
			writeJSON(w, 200, map[string]int{"BBBB0002": 6})
		default:
			writeJSON(w, 200, map[string]int{"CCCC0003": 7})
		}
	}))
	got, err := env.ItemVersions(t.Context(), &Params{Since: 4, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"AAAA0001": 5, "BBBB0002": 6, "CCCC0003": 7}; !maps.Equal(got, want) {
		t.Fatalf("versions %v, want %v", got, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"4", "4", "4"}; !slices.Equal(sinces, want) {
		t.Fatalf("since values %v, want %v", sinces, want)
	}
}

func TestCountsAndVersionComeFromHeaders(t *testing.T) {
	var paths []string
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path+"?"+r.URL.Query().Encode())
		w.Header().Set("Total-Results", "321")
		w.Header().Set("Last-Modified-Version", "99")
		writeJSON(w, 200, []any{})
	}))
	n, err := env.NumItems(t.Context())
	if err != nil || n != 321 {
		t.Fatalf("NumItems = %d, %v", n, err)
	}
	n, err = env.NumCollectionItems(t.Context(), "COLL0001")
	if err != nil || n != 321 {
		t.Fatalf("NumCollectionItems = %d, %v", n, err)
	}
	v, err := env.LastModifiedVersion(t.Context())
	if err != nil || v != 99 {
		t.Fatalf("LastModifiedVersion = %d, %v", v, err)
	}
	if paths[0] != "/groups/1/items/top?limit=1" || paths[1] != "/groups/1/collections/COLL0001/items?limit=1" {
		t.Fatalf("paths %v", paths)
	}
}

func TestDeletedFullTextAndKeyInfo(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /groups/1/deleted", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("since") != "12" {
			t.Errorf("since = %q", r.URL.Query().Get("since"))
		}
		writeJSON(w, 200, map[string]any{"collections": []string{"C1"}, "items": []string{"I1", "I2"}, "searches": []string{}, "tags": []string{"old"}})
	})
	mux.HandleFunc("GET /groups/1/items/ABCD2345/fulltext", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"content": "hello", "indexedPages": 3, "totalPages": 4})
	})
	mux.HandleFunc("GET /groups/1/fulltext", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("since") != "5" {
			t.Errorf("since = %q", r.URL.Query().Get("since"))
		}
		writeJSON(w, 200, map[string]int{"ABCD2345": 8})
	})
	mux.HandleFunc("GET /keys/current", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"userID": 7, "username": "ada", "access": map[string]any{
			"user": map[string]any{"library": true, "write": true}, "groups": map[string]any{"all": map[string]any{"library": true}},
		}})
	})
	mux.HandleFunc("GET /keys/otherkey", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"userID": 8})
	})
	env := newEnv(t, mux)

	d, err := env.Deleted(t.Context(), 12)
	if err != nil || !slices.Equal(d.Items, []string{"I1", "I2"}) || !slices.Equal(d.Tags, []string{"old"}) || len(d.Collections) != 1 {
		t.Fatalf("Deleted = %+v, %v", d, err)
	}
	ft, err := env.FullText(t.Context(), "ABCD2345")
	if err != nil || ft.Content != "hello" || ft.IndexedPages != 3 || ft.TotalPages != 4 {
		t.Fatalf("FullText = %+v, %v", ft, err)
	}
	nv, err := env.NewFullText(t.Context(), 5)
	if err != nil || nv["ABCD2345"] != 8 {
		t.Fatalf("NewFullText = %v, %v", nv, err)
	}
	ki, err := env.KeyInfo(t.Context(), "")
	if err != nil || ki.UserID != 7 || !ki.Access.User.Write || !ki.Access.Groups["all"].Library {
		t.Fatalf("KeyInfo = %+v, %v", ki, err)
	}
	if other, err := env.KeyInfo(t.Context(), "otherkey"); err != nil || other.UserID != 8 {
		t.Fatalf("KeyInfo(other) = %+v, %v", other, err)
	}
	if strings.Contains(env.logs.String(), "otherkey") {
		t.Fatal("a key passed to KeyInfo reached the logs")
	}
	if _, err := env.KeyInfo(t.Context(), "missingkey"); err == nil || strings.Contains(err.Error(), "missingkey") {
		t.Fatalf("expected a 404 error without the key in it, got %v", err)
	}
}

func TestKeyInfoNeedsAKey(t *testing.T) {
	c, err := New(Library{Type: UserLibrary, ID: "1"}, "", WithBaseURL("http://127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.KeyInfo(t.Context(), ""); err == nil {
		t.Fatal("want an error when there is no key")
	}
}

func TestSchemaEndpointsHaveNoLibraryPrefix(t *testing.T) {
	var seen []string
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+"?"+r.URL.Query().Encode())
		switch r.URL.Path {
		case "/itemTypes":
			writeJSON(w, 200, []map[string]string{{"itemType": "book", "localized": "Book"}})
		case "/itemFields", "/creatorFields", "/itemTypeFields":
			writeJSON(w, 200, []map[string]string{{"field": "title", "localized": "Title"}})
		case "/itemTypeCreatorTypes":
			writeJSON(w, 200, []map[string]string{{"creatorType": "author", "localized": "Author"}})
		case "/items/new":
			writeJSON(w, 200, map[string]any{"itemType": "attachment", "linkMode": "imported_file", "title": "", "filename": "", "md5": nil, "mtime": nil, "tags": []any{}})
		}
	}))
	ctx := t.Context()
	if it, err := env.ItemTypes(ctx); err != nil || it[0].ItemType != "book" {
		t.Fatalf("ItemTypes = %v, %v", it, err)
	}
	if f, err := env.ItemFields(ctx); err != nil || f[0].Field != "title" {
		t.Fatalf("ItemFields = %v, %v", f, err)
	}
	if f, err := env.CreatorFields(ctx); err != nil || f[0].Field != "title" {
		t.Fatalf("CreatorFields = %v, %v", f, err)
	}
	if f, err := env.ItemTypeFields(ctx, "book"); err != nil || f[0].Field != "title" {
		t.Fatalf("ItemTypeFields = %v, %v", f, err)
	}
	if ct, err := env.ItemCreatorTypes(ctx, "book"); err != nil || ct[0].CreatorType != "author" {
		t.Fatalf("ItemCreatorTypes = %v, %v", ct, err)
	}
	tpl, err := env.ItemTemplate(ctx, "attachment", "imported_file")
	if err != nil || tpl.ItemType != "attachment" || tpl.LinkMode != "imported_file" {
		t.Fatalf("ItemTemplate = %+v, %v", tpl, err)
	}
	want := []string{
		"/itemTypes?", "/itemFields?", "/creatorFields?", "/itemTypeFields?itemType=book",
		"/itemTypeCreatorTypes?itemType=book", "/items/new?" + url.Values{"itemType": {"attachment"}, "linkMode": {"imported_file"}}.Encode(),
	}
	if !slices.Equal(seen, want) {
		t.Fatalf("requests %v, want %v", seen, want)
	}
}

func renderTree(ns []*CollectionNode, depth int) []string {
	var out []string
	for _, n := range ns {
		out = append(out, strings.Repeat("-", depth)+n.Data.Name)
		out = append(out, renderTree(n.Children, depth+1)...)
	}
	return out
}

func TestAllCollectionsSurvivesSelfParentAndDuplicateKeys(t *testing.T) {
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		self := collectionJSON("TTTT2222", "Papers", "TTTT2222")
		self["version"] = 2
		writeJSON(w, 200, []any{
			collectionJSON("TTTT2222", "Papers", ""),
			self,
			collectionJSON("CHILD001", "Child", "TTTT2222"),
		})
	}))
	tree, err := env.AllCollections(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := renderTree(tree, 0); !slices.Equal(got, []string{"Papers", "-Child"}) {
		t.Fatalf("tree %v, want Papers with its one child and no cycle", got)
	}
}

func TestAllCollectionsBreaksParentCycles(t *testing.T) {
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, []any{
			collectionJSON("AAAA0001", "A", "BBBB0002"),
			collectionJSON("BBBB0002", "B", "AAAA0001"),
			collectionJSON("ROOT0001", "Root", ""),
		})
	}))
	tree, err := env.AllCollections(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := renderTree(tree, 0); !slices.Equal(got, []string{"Root"}) {
		t.Fatalf("tree %v; collections that only parent each other are unreachable", got)
	}
	sub, err := env.AllCollections(t.Context(), "AAAA0001")
	if err != nil {
		t.Fatal(err)
	}
	if got := renderTree(sub, 0); !slices.Equal(got, []string{"B"}) {
		t.Fatalf("subtree of a cycle member %v, want a finite tree", got)
	}
}

func TestAllCollectionsKeepsServerOrderForEqualNames(t *testing.T) {
	var page []any
	var want []string
	for i := range 8 {
		key := fmt.Sprintf("SAME000%d", 7-i)
		page, want = append(page, collectionJSON(key, "Thesis", "")), append(want, key)
	}
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, page)
	}))
	tree, err := env.AllCollections(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range tree {
		got = append(got, n.Key)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("same-named collections came back as %v, want the server's order %v", got, want)
	}
}

func TestSinceZeroIsSentExplicitly(t *testing.T) {
	var got []url.Values
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Query())
		writeJSON(w, 200, map[string]any{})
	}))
	if _, err := env.Deleted(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := env.NewFullText(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("server saw %d requests", len(got))
	}
	for i, q := range got {
		if v, ok := q["since"]; !ok || len(v) != 1 || v[0] != "0" {
			t.Errorf("request %d query %v, want since=0", i, q)
		}
	}
}
