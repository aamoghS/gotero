// Package papers finds a person's publications on ORCID, on a web page they
// name, and in the metadata behind doi.org. It never holds a Zotero key, and
// everything it reads is untrusted.
package papers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/aamoghS/gotero/v3/internal/retry"
)

// The service roots, replaced by tests.
var (
	ORCIDURL = "https://pub.orcid.org"
	DOIURL   = "https://doi.org"
	// Sleep waits before a retry.
	Sleep = retry.Sleep
)

const (
	userAgent    = "gotero/3"
	maxRetries   = 3
	maxWait      = time.Minute
	maxRedirects = 5
	timeout      = time.Minute
)

type response struct {
	status int
	header http.Header
	body   []byte
}

// get fetches target, retrying 429 and 503 after Retry-After. A status other
// than 200 is not an error. A body over limit bytes is. check, when set, must
// accept every redirect target. A private address is reached only when target,
// or the URL ctx already fetches for, is on one.
func get(ctx context.Context, target, accept string, limit int64, check func(context.Context, *url.URL) error) (*response, error) {
	if ctx.Value(chainKey{}) == nil {
		ctx = withChain(ctx)
	}
	hc := &http.Client{Transport: guard{}, Timeout: timeout, CheckRedirect: redirectPolicy(check)}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Accept", accept)
		resp, err := hc.Do(req)
		if errors.Is(err, errTooLong) {
			return nil, errTooLong // what wraps it repeats the address
		}
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if int64(len(body)) > limit {
			return nil, fmt.Errorf("zotero: the response from %s is larger than %d bytes", req.URL.Host, limit)
		}
		busy := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable
		wait := retryWait(resp.Header.Get("Retry-After"), attempt)
		if !busy || attempt >= maxRetries || wait > maxWait {
			return &response{status: resp.StatusCode, header: resp.Header, body: body}, nil
		}
		if err := Sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// retryWait reads Retry-After, seconds or a date, and doubles from one second
// without it.
func retryWait(header string, attempt int) time.Duration {
	if secs, err := strconv.Atoi(header); err == nil && secs >= 0 {
		return time.Duration(min(secs, 1<<30)) * time.Second
	}
	if at, err := http.ParseTime(header); err == nil {
		return max(time.Until(at), 0)
	}
	return time.Second << attempt
}

// redirectPolicy refuses a redirect that leaves https, and any scheme other
// than http and https. A request that began on http may stay there.
func redirectPolicy(check func(context.Context, *url.URL) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("zotero: too many redirects")
		}
		if s := req.URL.Scheme; s != "https" && (s != "http" || via[0].URL.Scheme != "http") {
			return fmt.Errorf("zotero: refusing a redirect to a %s address", s)
		}
		if check != nil {
			return check(req.Context(), req.URL)
		}
		return nil
	}
}
