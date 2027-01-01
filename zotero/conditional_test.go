package zotero

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"testing"
)

const conditionalLibraryVersion = 42

// conditional answers 304 when If-Modified-Since-Version is at least the
// library version, and otherwise hands the request to next.
func conditional(next http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if v, err := strconv.Atoi(r.Header.Get("If-Modified-Since-Version")); err == nil && v >= conditionalLibraryVersion {
			w.Header().Set("Last-Modified-Version", strconv.Itoa(conditionalLibraryVersion))
			w.WriteHeader(http.StatusNotModified)
			return
		}
		next.ServeHTTP(w, r)
	}
}

func requireNotModified(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrNotModified) {
		t.Fatalf("err = %v, want ErrNotModified", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotModified {
		t.Fatalf("err = %v, want an *APIError with status 304", err)
	}
}

func TestIfModifiedSinceVersionIsAHeaderNotAQueryAndAnswers304WithoutRetry(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(conditional(newPagedServer(7))))
	ctx := t.Context()

	_, err := env.Items(&Params{Limit: 3, IfModifiedSinceVersion: conditionalLibraryVersion}).Page(ctx)
	requireNotModified(t, err)
	for _, bad := range []error{ErrServiceUnavailable, ErrTooManyRequests, ErrNotFound, ErrPreconditionFailed} {
		if errors.Is(err, bad) {
			t.Fatalf("a 304 must not match %v", bad)
		}
	}

	reqs := rec.all()
	if len(reqs) != 1 {
		t.Fatalf("a 304 was sent %d times, want 1 (never retried)", len(reqs))
	}
	if got := reqs[0].Header.Get("If-Modified-Since-Version"); got != "42" {
		t.Fatalf("If-Modified-Since-Version = %q, want 42", got)
	}
	if got := slices.Sorted(maps.Keys(reqs[0].Query)); !slices.Equal(got, []string{"limit"}) {
		t.Fatalf("query parameters %v: the version belongs in a header, not the query", got)
	}
	if slept := env.clock.Slept(); len(slept) != 0 {
		t.Fatalf("a 304 made the client wait %v", slept)
	}

	page, err := env.Items(&Params{Limit: 3, IfModifiedSinceVersion: conditionalLibraryVersion - 1}).Page(ctx)
	if err != nil || len(page.Items) != 3 || page.LastModifiedVersion != 42 {
		t.Fatalf("an older version must read normally: %+v, %v", page, err)
	}
	if got := rec.all()[1].Header.Get("If-Modified-Since-Version"); got != "41" {
		t.Fatalf("If-Modified-Since-Version = %q, want 41", got)
	}
}

func TestReadsWithoutIfModifiedSinceVersionSendNoHeader(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(newPagedServer(2).ServeHTTP))
	for _, p := range []*Params{nil, {}, {IfModifiedSinceVersion: 0}, {IfModifiedSinceVersion: -3}} {
		if _, err := env.Items(p).Page(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for i, r := range rec.all() {
		if _, has := r.Header["If-Modified-Since-Version"]; has {
			t.Errorf("request %d sent an If-Modified-Since-Version header", i)
		}
	}
}

func TestIfModifiedSinceVersionReachesTotalAndFormat(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(conditional(newPagedServer(7))))
	ctx := t.Context()
	l := env.Top(&Params{IfModifiedSinceVersion: 42})

	_, err := l.Total(ctx)
	requireNotModified(t, err)
	_, err = l.Format(ctx, "bibtex")
	requireNotModified(t, err)
	for range l.FormatAll(ctx, "bibtex") {
	}

	reqs := rec.all()
	if len(reqs) != 3 {
		t.Fatalf("server saw %d requests, want 3", len(reqs))
	}
	for i, r := range reqs {
		if got := r.Header.Get("If-Modified-Since-Version"); got != "42" {
			t.Errorf("request %d header %q, want 42", i, got)
		}
	}
}

func TestAllAndCollectSendTheHeaderOnTheFirstPageOnly(t *testing.T) {
	for _, concurrency := range []int{1, 4} {
		t.Run(fmt.Sprintf("concurrency=%d", concurrency), func(t *testing.T) {
			rec := &recorder{}
			env := newEnv(t, rec.wrap(conditional(newPagedServer(7))), WithConcurrency(concurrency))

			items, err := env.Items(&Params{Limit: 3, IfModifiedSinceVersion: 10}).Collect(t.Context())
			if err != nil || len(items) != 7 {
				t.Fatalf("Collect = %d items, %v", len(items), err)
			}
			reqs := rec.all()
			if len(reqs) != 3 {
				t.Fatalf("server saw %d requests, want 3 pages", len(reqs))
			}
			if got := reqs[0].Header.Get("If-Modified-Since-Version"); got != "10" || reqs[0].Query.Get("start") != "" {
				t.Fatalf("first request: start %q header %q, want the first page with header 10", reqs[0].Query.Get("start"), got)
			}
			for i, r := range reqs[1:] {
				if got := r.Header.Get("If-Modified-Since-Version"); got != "" {
					t.Errorf("page %d carried If-Modified-Since-Version %q, only the first page may", i+2, got)
				}
			}
		})
	}
}

func TestAllAndCollectReportNotModifiedFromTheFirstPage(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(conditional(newPagedServer(7))))
	l := env.Items(&Params{Limit: 3, IfModifiedSinceVersion: 99})

	var yielded int
	var last error
	for _, err := range l.All(t.Context()) {
		yielded++
		last = err
	}
	if yielded != 1 {
		t.Fatalf("All yielded %d elements, want just the error", yielded)
	}
	requireNotModified(t, last)

	items, err := l.Collect(t.Context())
	requireNotModified(t, err)
	if len(items) != 0 {
		t.Fatalf("Collect returned %d items with the error", len(items))
	}
	if rec.count() != 2 {
		t.Fatalf("server saw %d requests, want one per call", rec.count())
	}
}

func TestItemConditionalRead(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(conditional(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "42")
		writeJSON(w, 200, map[string]any{
			"key": "ABCD2345", "version": 42,
			"data": map[string]any{"key": "ABCD2345", "version": 42, "itemType": "book", "title": "T"},
		})
	}))))
	ctx := t.Context()

	it, err := env.Item(ctx, "ABCD2345", &Params{IfModifiedSinceVersion: 41})
	if err != nil || it.Data.Title != "T" || it.Version != 42 {
		t.Fatalf("Item = %+v, %v", it, err)
	}
	it, err = env.Item(ctx, "ABCD2345", &Params{IfModifiedSinceVersion: 42})
	requireNotModified(t, err)
	if it.Key != "" {
		t.Fatalf("a 304 returned item %+v", it)
	}

	reqs := rec.all()
	if len(reqs) != 2 {
		t.Fatalf("server saw %d requests, want 2", len(reqs))
	}
	for i, want := range []string{"41", "42"} {
		if reqs[i].Path != "/groups/1/items/ABCD2345" || reqs[i].Header.Get("If-Modified-Since-Version") != want || len(reqs[i].Query) != 0 {
			t.Errorf("request %d: %s header %q query %v", i, reqs[i].Path, reqs[i].Header.Get("If-Modified-Since-Version"), reqs[i].Query)
		}
	}
}

func TestVersionsListingsAreConditionalOnTheFirstPageOnly(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(conditional(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Total-Results", "2")
		if q.Get("start") == "" {
			next := maps.Clone(q)
			next.Set("start", "1")
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?%s>; rel="next"`, r.Host, r.URL.Path, next.Encode()))
			writeJSON(w, 200, map[string]int{"AAAA0001": 5})
			return
		}
		writeJSON(w, 200, map[string]int{"BBBB0002": 6})
	}))))
	ctx := t.Context()

	got, err := env.ItemVersions(ctx, &Params{Limit: 1, IfModifiedSinceVersion: 10})
	if err != nil || len(got) != 2 {
		t.Fatalf("ItemVersions = %v, %v", got, err)
	}
	reqs := rec.all()
	if len(reqs) != 2 || reqs[0].Header.Get("If-Modified-Since-Version") != "10" || reqs[1].Header.Get("If-Modified-Since-Version") != "" {
		t.Fatalf("headers by request: %+v", reqs)
	}
	if reqs[0].Query.Get("format") != "versions" {
		t.Fatalf("query %v", reqs[0].Query)
	}

	_, err = env.ItemVersions(ctx, &Params{IfModifiedSinceVersion: 42})
	requireNotModified(t, err)
	_, err = env.CollectionVersions(ctx, &Params{IfModifiedSinceVersion: 42})
	requireNotModified(t, err)
}

func TestCollectionIfModified(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Modified-Since-Version") == "5" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		writeJSON(w, 200, map[string]any{"key": "COLL0001", "version": 6, "data": map[string]any{"key": "COLL0001", "name": "Papers"}})
	}))
	ctx := t.Context()
	if _, err := env.CollectionIfModified(ctx, "COLL0001", 5); !errors.Is(err, ErrNotModified) {
		t.Fatalf("err = %v, want ErrNotModified", err)
	}
	col, err := env.CollectionIfModified(ctx, "COLL0001", 4)
	if err != nil || col.Version != 6 {
		t.Fatalf("col %+v err %v", col, err)
	}
	if _, err := env.Collection(ctx, "COLL0001"); err != nil {
		t.Fatal(err)
	}
	if h := rec.all()[2].Header.Get("If-Modified-Since-Version"); h != "" {
		t.Fatalf("Collection sent If-Modified-Since-Version %q", h)
	}
	if _, err := env.CollectionIfModified(ctx, "..", 1); err == nil {
		t.Fatal("dot key accepted")
	}
}
