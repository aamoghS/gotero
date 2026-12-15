package gotero

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"sync"
)

const allPagesLimit = 100

// List is a lazy query against one list endpoint. Nothing is requested until
// Page, All, Collect, Total or Format is called.
type List[T any] struct {
	c      *Client
	path   string
	params url.Values
	err    error
}

// Page is one page of a List.
type Page[T any] struct {
	Items               []T
	TotalResults        int // -1 when the server sent no Total-Results header
	LastModifiedVersion int
	Next                string // URL of the next page, empty on the last page
}

func newList[T any](c *Client, path string, p *Params) List[T] {
	return List[T]{c: c, path: path, params: p.values()}
}

func failedList[T any](err error) List[T] { return List[T]{err: err} }

// Page fetches a single page, honoring Limit and Start.
func (l List[T]) Page(ctx context.Context) (Page[T], error) {
	if l.err != nil {
		return Page[T]{}, l.err
	}
	raw, err := l.c.fetchRaw(ctx, request{method: http.MethodGet, path: l.path, query: l.params})
	if err != nil {
		return Page[T]{}, err
	}
	items, err := decodeList[T](raw.body)
	if err != nil {
		return Page[T]{}, err
	}
	return Page[T]{Items: items, TotalResults: raw.TotalResults, LastModifiedVersion: raw.LastModifiedVersion, Next: raw.Next}, nil
}

// All yields every item, following rel="next" links one page at a time. A
// request failure is yielded as the final element. Limit defaults to 100 per
// page.
func (l List[T]) All(ctx context.Context) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var zero T
		if l.err != nil {
			yield(zero, l.err)
			return
		}
		for raw, err := range l.c.pages(ctx, l.path, l.paramsWithLimit()) {
			if err != nil {
				yield(zero, err)
				return
			}
			items, err := decodeList[T](raw.body)
			if err != nil {
				yield(zero, err)
				return
			}
			for _, it := range items {
				if !yield(it, nil) {
					return
				}
			}
		}
	}
}

// Collect gathers every item. See All.
func (l List[T]) Collect(ctx context.Context) ([]T, error) {
	var out []T
	for it, err := range l.All(ctx) {
		if err != nil {
			return out, err
		}
		out = append(out, it)
	}
	return out, nil
}

// Total returns the number of matching items without downloading them.
func (l List[T]) Total(ctx context.Context) (int, error) {
	if l.err != nil {
		return 0, l.err
	}
	l.params = maps.Clone(l.params)
	l.params.Set("limit", "1")
	p, err := l.Page(ctx)
	if err != nil {
		return 0, err
	}
	if p.TotalResults < 0 {
		return 0, errMissingHeader
	}
	return p.TotalResults, nil
}

// Format returns the raw body of one page in an export format such as
// "bibtex", "ris", "csljson" or "bib".
func (l List[T]) Format(ctx context.Context, format string) ([]byte, error) {
	if l.err != nil {
		return nil, l.err
	}
	q := maps.Clone(l.params)
	q.Set("format", format)
	raw, err := l.c.fetchRaw(ctx, request{method: http.MethodGet, path: l.path, query: q})
	return raw.body, err
}

// FormatAll yields the raw body of every page in an export format. Bodies of
// line-oriented formats such as bibtex and ris can be concatenated.
func (l List[T]) FormatAll(ctx context.Context, format string) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		if l.err != nil {
			yield(nil, l.err)
			return
		}
		q := l.paramsWithLimit()
		q.Set("format", format)
		for raw, err := range l.c.pages(ctx, l.path, q) {
			if !yield(raw.body, err) || err != nil {
				return
			}
		}
	}
}

func (l List[T]) paramsWithLimit() url.Values {
	q := maps.Clone(l.params)
	if q.Get("limit") == "" {
		q.Set("limit", strconv.Itoa(allPagesLimit))
	}
	return q
}

func decodeList[T any](body []byte) ([]T, error) {
	var items []T
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("zotero: decode list: %w", err)
	}
	return items, nil
}

type rawPage struct {
	meta
	body []byte
}

func (c *Client) fetchRaw(ctx context.Context, r request) (rawPage, error) {
	resp, err := c.do(ctx, r)
	if err != nil {
		return rawPage{}, err
	}
	b, err := resp.readBody()
	return rawPage{meta: resp.meta, body: b}, err
}

// pages yields the raw pages of a list endpoint in order. After the first
// page it fetches the rest in parallel when the server reports a total,
// and otherwise follows rel="next" one page at a time.
func (c *Client) pages(ctx context.Context, path string, q url.Values) iter.Seq2[rawPage, error] {
	return func(yield func(rawPage, error) bool) {
		first, err := c.fetchRaw(ctx, request{method: http.MethodGet, path: path, query: q})
		if err != nil {
			yield(rawPage{}, err)
			return
		}
		if !yield(first, nil) || first.Next == "" {
			return
		}
		if urls := c.remainingPageURLs(first, q); c.concurrency > 1 && len(urls) > 0 {
			for page, err := range c.fetchOrdered(ctx, urls) {
				if !yield(page, err) || err != nil {
					return
				}
			}
			return
		}
		visited := map[string]bool{}
		for next := first.Next; next != "" && !visited[next]; {
			visited[next] = true
			page, err := c.fetchRaw(ctx, request{method: http.MethodGet, rawURL: next})
			if !yield(page, err) || err != nil {
				return
			}
			next = page.Next
		}
	}
}

// remainingPageURLs derives every page after the first from its rel="next"
// link by stepping start. It returns nil when the link or total is unusable.
func (c *Client) remainingPageURLs(first rawPage, q url.Values) []string {
	next, err := url.Parse(first.Next)
	if err != nil || first.TotalResults < 0 {
		return nil
	}
	nq := next.Query()
	start, err := strconv.Atoi(nq.Get("start"))
	if err != nil {
		return nil
	}
	step, err := strconv.Atoi(nq.Get("limit"))
	if err != nil {
		step = start - atoiOr(q.Get("start"), 0)
	}
	if step <= 0 {
		return nil
	}
	var urls []string
	for ; start < first.TotalResults; start += step {
		nq.Set("start", strconv.Itoa(start))
		next.RawQuery = nq.Encode()
		urls = append(urls, next.String())
	}
	return urls
}

func atoiOr(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

// fetchOrdered fetches urls with up to c.concurrency requests in flight or
// buffered, and yields the pages in url order.
func (c *Client) fetchOrdered(ctx context.Context, urls []string) iter.Seq2[rawPage, error] {
	type result struct {
		page rawPage
		err  error
	}
	return func(yield func(rawPage, error) bool) {
		ctx, cancel := context.WithCancel(ctx)
		var wg sync.WaitGroup
		defer wg.Wait()
		defer cancel()

		results := make([]chan result, len(urls))
		for i := range results {
			results[i] = make(chan result, 1)
		}
		window := make(chan struct{}, c.concurrency)
		jobs := make(chan int)
		for range min(c.concurrency, len(urls)) {
			wg.Go(func() {
				for i := range jobs {
					page, err := c.fetchRaw(ctx, request{method: http.MethodGet, rawURL: urls[i]})
					results[i] <- result{page, err}
				}
			})
		}
		wg.Go(func() {
			defer close(jobs)
			for i := range urls {
				select {
				case window <- struct{}{}:
				case <-ctx.Done():
					return
				}
				select {
				case jobs <- i:
				case <-ctx.Done():
					return
				}
			}
		})

		for i := range urls {
			select {
			case r := <-results[i]:
				<-window
				if !yield(r.page, r.err) || r.err != nil {
					return
				}
			case <-ctx.Done():
				yield(rawPage{}, ctx.Err())
				return
			}
		}
	}
}

// versions collects a format=versions style response, which maps keys to
// version numbers, across all pages.
func (c *Client) versions(ctx context.Context, path string, q url.Values) (map[string]int, error) {
	out := map[string]int{}
	for page, err := range c.pages(ctx, path, q) {
		if err != nil {
			return nil, err
		}
		var m map[string]int
		if err := json.Unmarshal(page.body, &m); err != nil {
			return nil, fmt.Errorf("zotero: decode versions: %w", err)
		}
		maps.Copy(out, m)
	}
	return out, nil
}
