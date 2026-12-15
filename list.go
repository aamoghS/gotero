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

const (
	allPagesLimit = 100
	// maxPages bounds how many pages one listing may fetch, whatever the server
	// reports.
	maxPages = 100000
)

// List is a lazy query against one list endpoint. Nothing is requested until
// Page, All, Collect, Total or Format is called.
type List[T any] struct {
	c      *Client
	path   string
	params url.Values
	header http.Header
	err    error
}

// Page is one page of a List.
type Page[T any] struct {
	Items               []T
	TotalResults        int // -1 when the server sent no Total-Results header
	LastModifiedVersion int
}

func newList[T any](c *Client, path string, p *Params) List[T] {
	return List[T]{c: c, path: path, params: p.values(), header: p.header()}
}

func failedList[T any](err error) List[T] { return List[T]{err: err} }

// Page fetches a single page, honoring Limit and Start.
func (l List[T]) Page(ctx context.Context) (Page[T], error) {
	if l.err != nil {
		return Page[T]{}, l.err
	}
	raw, err := l.c.fetchRaw(ctx, request{method: http.MethodGet, path: l.path, query: l.params, header: l.header})
	if err != nil {
		return Page[T]{}, err
	}
	items, err := decodeList[T](raw.body)
	if err != nil {
		return Page[T]{}, err
	}
	return Page[T]{Items: items, TotalResults: raw.TotalResults, LastModifiedVersion: raw.LastModifiedVersion}, nil
}

// All yields every item in order. It fetches the first page, then the rest in
// parallel (up to the client's concurrency, see WithConcurrency) when the
// server reports a total, and follows rel="next" links one page at a time
// otherwise. A request failure is yielded as the final element. Limit defaults
// to 100 per page.
func (l List[T]) All(ctx context.Context) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var zero T
		if l.err != nil {
			yield(zero, l.err)
			return
		}
		for raw, err := range l.c.pages(ctx, l.path, l.paramsWithLimit(), l.header) {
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
	raw, err := l.c.fetchRaw(ctx, request{method: http.MethodGet, path: l.path, query: q, header: l.header})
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
		for raw, err := range l.c.pages(ctx, l.path, q, l.header) {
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

// pages yields the raw pages of a list endpoint in order. Only the first
// request carries header. After the first page it fetches the rest in parallel when the server reports a total, and
// follows rel="next" one page at a time for anything the plan missed, such as
// pages added while the listing ran. Only the start and limit of a next link
// are used: every page is requested from the client's own base URL with the
// caller's own parameters, so the link cannot redirect requests, add
// parameters, or bypass the key, retries and throttling.
func (c *Client) pages(ctx context.Context, path string, q url.Values, header http.Header) iter.Seq2[rawPage, error] {
	return func(yield func(rawPage, error) bool) {
		last, err := c.fetchRaw(ctx, request{method: http.MethodGet, path: path, query: q, header: header})
		if err != nil {
			yield(rawPage{}, err)
			return
		}
		if !yield(last, nil) {
			return
		}
		cur, fetched := atoiOr(q.Get("start"), 0), 1

		if last.Next != "" && c.concurrency > 1 && last.TotalResults >= 0 {
			starts, step, err := plannedStarts(last, cur)
			if err != nil {
				yield(rawPage{}, err)
				return
			}
			if len(starts) > 0 {
				fetch := func(ctx context.Context, i int) (rawPage, error) {
					return c.fetchRaw(ctx, request{method: http.MethodGet, path: path, query: pageQuery(q, starts[i], step)})
				}
				for page, err := range fetchOrdered(ctx, c.concurrency, len(starts), fetch) {
					if !yield(page, err) || err != nil {
						return
					}
					last = page
				}
				cur, fetched = starts[len(starts)-1], fetched+len(starts)
			}
		}

		for last.Next != "" {
			start, limit, err := nextOffsets(last.Next)
			if err == nil && start <= cur {
				err = fmt.Errorf("zotero: next link does not advance past start=%d", cur)
			}
			if err == nil && fetched >= maxPages {
				err = errTooManyPages
			}
			if err != nil {
				yield(rawPage{}, err)
				return
			}
			page, err := c.fetchRaw(ctx, request{method: http.MethodGet, path: path, query: pageQuery(q, start, limit)})
			if !yield(page, err) || err != nil {
				return
			}
			last, cur, fetched = page, start, fetched+1
		}
	}
}

var errTooManyPages = fmt.Errorf("zotero: listing needs more than %d pages", maxPages)

// pageQuery returns q with the given start and, when positive, limit.
func pageQuery(q url.Values, start, limit int) url.Values {
	out := maps.Clone(q)
	out.Set("start", strconv.Itoa(start))
	if limit > 0 {
		out.Set("limit", strconv.Itoa(limit))
	}
	return out
}

// nextOffsets reads the start and limit of a rel="next" URL. A missing limit
// is returned as 0.
func nextOffsets(next string) (start, limit int, err error) {
	u, err := url.Parse(next)
	if err != nil {
		return 0, 0, fmt.Errorf("zotero: unusable next link: %w", err)
	}
	q := u.Query()
	if start, err = strconv.Atoi(q.Get("start")); err != nil || start < 0 {
		return 0, 0, fmt.Errorf("zotero: next link has no usable start")
	}
	if limit = atoiOr(q.Get("limit"), 0); limit < 0 {
		limit = 0
	}
	return start, limit, nil
}

// plannedStarts lists the start offsets of every page after first, which was
// fetched at offset cur, by stepping the offsets its next link announces up to
// the reported total. It never sizes the plan beyond maxPages, whatever the
// server claims.
func plannedStarts(first rawPage, cur int) (starts []int, step int, err error) {
	next, limit, err := nextOffsets(first.Next)
	if err != nil {
		return nil, 0, err
	}
	if next <= cur {
		return nil, 0, fmt.Errorf("zotero: next link does not advance past start=%d", cur)
	}
	step = limit
	if step == 0 {
		step = next - cur
	}
	if step <= 0 || next >= first.TotalResults {
		return nil, 0, nil
	}
	count := (first.TotalResults-next-1)/step + 1
	if count >= maxPages {
		return nil, 0, errTooManyPages
	}
	starts = make([]int, count)
	for i := range starts {
		starts[i] = next + i*step
	}
	return starts, step, nil
}

func atoiOr(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

// fetchOrdered runs fetch for indexes 0..n-1 with up to concurrency requests
// in flight or buffered, and yields the pages in index order.
func fetchOrdered(ctx context.Context, concurrency, n int, fetch func(ctx context.Context, i int) (rawPage, error)) iter.Seq2[rawPage, error] {
	type result struct {
		page rawPage
		err  error
	}
	return func(yield func(rawPage, error) bool) {
		ctx, cancel := context.WithCancel(ctx)
		var wg sync.WaitGroup
		defer wg.Wait()
		defer cancel()

		results := make([]chan result, n)
		for i := range results {
			results[i] = make(chan result, 1)
		}
		window := make(chan struct{}, concurrency)
		jobs := make(chan int)
		for range min(concurrency, n) {
			wg.Go(func() {
				for i := range jobs {
					page, err := fetch(ctx, i)
					results[i] <- result{page, err}
				}
			})
		}
		wg.Go(func() {
			defer close(jobs)
			for i := range n {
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

		for i := range n {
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
// version numbers, across all pages. Only the first request carries header.
func (c *Client) versions(ctx context.Context, path string, q url.Values, header http.Header) (map[string]int, error) {
	out := map[string]int{}
	for page, err := range c.pages(ctx, path, q, header) {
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
