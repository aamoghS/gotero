package gotero

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"
)

// pagedServer serves n items as {"key":"K0",...} with Zotero-style paging.
type pagedServer struct {
	n      int
	mu     sync.Mutex
	starts []string
	limits []string
	failAt int // start offset that answers 500, or -1
}

func newPagedServer(n int) *pagedServer { return &pagedServer{n: n, failAt: -1} }

func (p *pagedServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p.mu.Lock()
	p.starts = append(p.starts, q.Get("start"))
	p.limits = append(p.limits, q.Get("limit"))
	p.mu.Unlock()

	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit == 0 {
		limit = 25
	}
	start, _ := strconv.Atoi(q.Get("start"))
	if start == p.failAt {
		http.Error(w, "boom", http.StatusInternalServerError)
		return
	}
	end := min(start+limit, p.n)

	w.Header().Set("Total-Results", strconv.Itoa(p.n))
	w.Header().Set("Last-Modified-Version", "42")
	if end < p.n {
		next := url.Values(q)
		next.Set("start", strconv.Itoa(end))
		w.Header().Add("Link", fmt.Sprintf(`<http://%s%s?%s>; rel="next", <http://%s%s?start=%d>; rel="last"`,
			r.Host, r.URL.Path, next.Encode(), r.Host, r.URL.Path, p.n-1))
	}
	var items []map[string]any
	for i := start; i < end; i++ {
		items = append(items, map[string]any{"key": "K" + strconv.Itoa(i), "version": i})
	}
	writeJSON(w, 200, items)
}

func keysOf(items []Item) []string {
	var keys []string
	for _, it := range items {
		keys = append(keys, it.Key)
	}
	return keys
}

func TestAllFollowsNextAcrossThreePages(t *testing.T) {
	for _, concurrency := range []int{1, 4} {
		t.Run(fmt.Sprintf("concurrency=%d", concurrency), func(t *testing.T) {
			srv := newPagedServer(7)
			env := newEnv(t, srv, WithConcurrency(concurrency))

			var got []string
			for it, err := range newList[Item](env.Client, env.path("items"), &Params{Limit: 3}).All(t.Context()) {
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, it.Key)
			}

			want := []string{"K0", "K1", "K2", "K3", "K4", "K5", "K6"}
			if !slices.Equal(got, want) {
				t.Fatalf("items %v, want %v", got, want)
			}
			starts := srv.startsSeen()
			slices.Sort(starts)
			if want := []string{"", "3", "6"}; !slices.Equal(starts, want) {
				t.Fatalf("requested start offsets %v, want %v", starts, want)
			}
		})
	}
}

func TestPageReturnsOnePageWithTotals(t *testing.T) {
	srv := newPagedServer(7)
	env := newEnv(t, srv)

	page, err := newList[Item](env.Client, env.path("items"), &Params{Limit: 3, Start: 3}).Page(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(keysOf(page.Items), []string{"K3", "K4", "K5"}) {
		t.Fatalf("items %v", keysOf(page.Items))
	}
	if page.TotalResults != 7 || page.LastModifiedVersion != 42 || page.Next == "" {
		t.Fatalf("page metadata %+v", page)
	}
	if len(srv.startsSeen()) != 1 {
		t.Fatalf("Page made %d requests, want 1", len(srv.startsSeen()))
	}
}

func TestAllDefaultsLimitToHundredButHonorsExplicitLimit(t *testing.T) {
	for _, tt := range []struct {
		name   string
		params *Params
		want   string
	}{
		{"default", nil, "100"},
		{"explicit", &Params{Limit: 5}, "5"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := newPagedServer(2)
			env := newEnv(t, srv)
			if _, err := newList[Item](env.Client, env.path("items"), tt.params).Collect(t.Context()); err != nil {
				t.Fatal(err)
			}
			if srv.limitsSeen()[0] != tt.want {
				t.Fatalf("first request limit %q, want %q", srv.limitsSeen()[0], tt.want)
			}
		})
	}
}

func TestAllStopsRequestingWhenCallerBreaks(t *testing.T) {
	srv := newPagedServer(9)
	env := newEnv(t, srv, WithConcurrency(1))
	for range newList[Item](env.Client, env.path("items"), &Params{Limit: 3}).All(t.Context()) {
		break
	}
	if len(srv.startsSeen()) != 1 {
		t.Fatalf("server saw %d requests after an immediate break, want 1", len(srv.startsSeen()))
	}
}

func TestAllYieldsEarlierItemsThenTheError(t *testing.T) {
	srv := newPagedServer(9)
	srv.failAt = 3
	env := newEnv(t, srv, WithMaxRetries(0))

	var got []string
	var lastErr error
	for it, err := range newList[Item](env.Client, env.path("items"), &Params{Limit: 3}).All(t.Context()) {
		if err != nil {
			lastErr = err
			break
		}
		got = append(got, it.Key)
	}
	if !slices.Equal(got, []string{"K0", "K1", "K2"}) {
		t.Fatalf("items before the failure: %v", got)
	}
	var apiErr *APIError
	if !errors.As(lastErr, &apiErr) || apiErr.StatusCode != 500 {
		t.Fatalf("final error %v, want a 500 APIError", lastErr)
	}
}

func TestCollectGathersEveryPage(t *testing.T) {
	env := newEnv(t, newPagedServer(250))
	items, err := newList[Item](env.Client, env.path("items"), nil).Collect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 250 || items[249].Key != "K249" {
		t.Fatalf("got %d items, last %q", len(items), items[len(items)-1].Key)
	}
}

func TestTotalReadsHeaderWithoutDownloadingItems(t *testing.T) {
	srv := newPagedServer(1234)
	env := newEnv(t, srv)
	n, err := newList[Item](env.Client, env.path("items"), nil).Total(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1234 || srv.limitsSeen()[0] != "1" {
		t.Fatalf("total %d with limit %q", n, srv.limitsSeen()[0])
	}
}

func TestFormatReturnsRawBodyAndFormatAllConcatenatesPages(t *testing.T) {
	var formats []string
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		formats = append(formats, r.URL.Query().Get("format"))
		if r.URL.Query().Get("start") == "" {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?format=bibtex&start=1>; rel="next"`, r.Host, r.URL.Path))
			_, _ = w.Write([]byte("@book{a}\n"))
			return
		}
		_, _ = w.Write([]byte("@book{b}\n"))
	}))
	l := newList[Item](env.Client, env.path("items"), nil)

	raw, err := l.Format(t.Context(), "bibtex")
	if err != nil || string(raw) != "@book{a}\n" {
		t.Fatalf("Format = %q, %v", raw, err)
	}
	var all string
	for body, err := range l.FormatAll(t.Context(), "bibtex") {
		if err != nil {
			t.Fatal(err)
		}
		all += string(body)
	}
	if all != "@book{a}\n@book{b}\n" {
		t.Fatalf("FormatAll = %q", all)
	}
	for _, f := range formats {
		if f != "bibtex" {
			t.Fatalf("format param %q, want bibtex", f)
		}
	}
}

func TestParamsReachTheServer(t *testing.T) {
	var got url.Values
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		writeJSON(w, 200, []Item{})
	}))
	p := &Params{
		Limit: 10, Start: 20, Sort: "title", Direction: "asc", Q: "ocean", QMode: "everything",
		ItemType: "book", Tag: []string{"a", "b || c"}, Since: 7, IncludeTrashed: true,
		Include: []string{"data", "bib"}, Style: "apa", Linkwrap: true, Locale: "fr-FR",
		ItemKey: []string{"AAAA", "BBBB"}, Extra: url.Values{"foo": {"bar"}},
	}
	if _, err := newList[Item](env.Client, env.path("items"), p).Page(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := url.Values{
		"limit": {"10"}, "start": {"20"}, "sort": {"title"}, "direction": {"asc"}, "q": {"ocean"},
		"qmode": {"everything"}, "itemType": {"book"}, "tag": {"a", "b || c"}, "since": {"7"},
		"includeTrashed": {"1"}, "include": {"data,bib"}, "style": {"apa"}, "linkwrap": {"1"},
		"locale": {"fr-FR"}, "itemKey": {"AAAA,BBBB"}, "foo": {"bar"},
	}
	for k, w := range want {
		if !slices.Equal(got[k], w) {
			t.Errorf("param %s = %v, want %v", k, got[k], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("server saw %d params %v, want %d", len(got), got, len(want))
	}
}

func TestNilParamsSendNoQuery(t *testing.T) {
	var raw string
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw = r.URL.RawQuery
		writeJSON(w, 200, []Item{})
	}))
	if _, err := newList[Item](env.Client, env.path("items"), nil).Page(t.Context()); err != nil {
		t.Fatal(err)
	}
	if raw != "" {
		t.Fatalf("query %q, want none", raw)
	}
}

func (p *pagedServer) startsSeen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.starts)
}

func (p *pagedServer) limitsSeen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.limits)
}

func TestAllFetchesPagesInParallelButBoundsTheWindow(t *testing.T) {
	srv := newPagedServer(100)
	env := newEnv(t, srv, WithConcurrency(3))
	for range newList[Item](env.Client, env.path("items"), &Params{Limit: 1}).All(t.Context()) {
		break
	}
	if n := len(srv.startsSeen()); n > 1+3+1 {
		t.Fatalf("server saw %d requests after an immediate break, want at most the first page plus the window", n)
	}
}
