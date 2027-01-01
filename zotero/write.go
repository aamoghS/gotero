package gotero

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// maxWriteObjects is Zotero's limit of objects or keys per write request.
const maxWriteObjects = 50

// WriteFailure describes one object a multi-object write rejected.
type WriteFailure struct {
	Key     string `json:"key"`
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// WriteResult merges the responses of every chunk of a multi-object write.
// Map keys are indexes into the slice passed to the call.
type WriteResult struct {
	Successful          map[int]json.RawMessage
	Success             map[int]string
	Unchanged           map[int]string
	Failed              map[int]WriteFailure
	LastModifiedVersion int
}

// Err returns nil when no object failed, and otherwise one error listing
// every failure.
func (r WriteResult) Err() error {
	if len(r.Failed) == 0 {
		return nil
	}
	errs := make([]error, 0, len(r.Failed))
	for _, i := range slices.Sorted(maps.Keys(r.Failed)) {
		f := r.Failed[i]
		errs = append(errs, fmt.Errorf("zotero: object %d (key %q) rejected: %d %s", i, f.Key, f.Code, f.Message))
	}
	return errors.Join(errs...)
}

func newWriteResult() WriteResult {
	return WriteResult{
		Successful: map[int]json.RawMessage{},
		Success:    map[int]string{},
		Unchanged:  map[int]string{},
		Failed:     map[int]WriteFailure{},
	}
}

type writeResponse struct {
	Successful map[string]json.RawMessage `json:"successful"`
	Success    map[string]string          `json:"success"`
	Unchanged  map[string]string          `json:"unchanged"`
	Failed     map[string]WriteFailure    `json:"failed"`
}

// merge adds one chunk's response to r. The server numbers objects within the
// chunk; offset turns that into an index into the caller's slice. Keys that
// are not numbers are rejected here, so the rest of the package only sees ints.
func (r *WriteResult) merge(resp writeResponse, offset int) error {
	return errors.Join(
		mergeIndexed(r.Successful, resp.Successful, offset),
		mergeIndexed(r.Success, resp.Success, offset),
		mergeIndexed(r.Unchanged, resp.Unchanged, offset),
		mergeIndexed(r.Failed, resp.Failed, offset),
	)
}

func mergeIndexed[V any](dst map[int]V, src map[string]V, offset int) error {
	var errs []error
	for k, v := range src {
		n, err := strconv.Atoi(k)
		if err != nil || n < 0 {
			errs = append(errs, fmt.Errorf("zotero: write result has unexpected object index %q", k))
			continue
		}
		dst[n+offset] = v
	}
	return errors.Join(errs...)
}

// remap renames result indexes through orig, where orig[i] is the caller's
// index of the object that was sent at position i.
func (r WriteResult) remap(orig []int) WriteResult {
	out := newWriteResult()
	out.LastModifiedVersion = r.LastModifiedVersion
	remapIndexed(out.Successful, r.Successful, orig)
	remapIndexed(out.Success, r.Success, orig)
	remapIndexed(out.Unchanged, r.Unchanged, orig)
	remapIndexed(out.Failed, r.Failed, orig)
	return out
}

func remapIndexed[V any](dst, src map[int]V, orig []int) {
	for i, v := range src {
		if i >= 0 && i < len(orig) {
			dst[orig[i]] = v
		}
	}
}

// WriteOption customises a write call.
type WriteOption func(*writeConfig)

type writeConfig struct{ version int }

// IfVersion makes a write conditional on the library still being at version
// v (If-Unmodified-Since-Version). Later chunks of the same call continue
// from the version each response reports. A changed library fails the call
// with ErrPreconditionFailed.
func IfVersion(v int) WriteOption { return func(c *writeConfig) { c.version = v } }

func writeVersion(opts []WriteOption) int {
	var cfg writeConfig
	for _, o := range opts {
		o(&cfg)
	}
	return cfg.version
}

func newWriteToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func jsonHeader(version int) http.Header {
	h := http.Header{"Content-Type": {"application/json"}}
	if version > 0 {
		h.Set("If-Unmodified-Since-Version", strconv.Itoa(version))
	}
	return h
}

func marshalAll[T any](xs []T) ([]json.RawMessage, error) {
	out := make([]json.RawMessage, len(xs))
	for i, x := range xs {
		b, err := json.Marshal(x)
		if err != nil {
			return nil, fmt.Errorf("zotero: encode object %d: %w", i, err)
		}
		out[i] = b
	}
	return out, nil
}

// writeObjects posts objs to path in chunks of 50 and merges the results. A
// failed request returns what earlier chunks achieved along with the error.
func (c *Client) writeObjects(ctx context.Context, path string, objs []json.RawMessage, version int, token bool) (WriteResult, error) {
	res := newWriteResult()
	if err := c.checkWritable(); err != nil {
		return res, err
	}
	offset := 0
	for chunk := range slices.Chunk(objs, maxWriteObjects) {
		body, err := json.Marshal(chunk)
		if err != nil {
			return res, err
		}
		h := jsonHeader(version)
		if token {
			h.Set("Zotero-Write-Token", newWriteToken())
		}
		var resp writeResponse
		m, err := c.doJSON(ctx, request{method: http.MethodPost, path: path, header: h, body: bytesBody(body), length: int64(len(body))}, &resp)
		if err != nil {
			return res, err
		}
		mergeErr := res.merge(resp, offset)
		offset += len(chunk)
		res.LastModifiedVersion = m.LastModifiedVersion
		if mergeErr != nil {
			return res, mergeErr
		}
		if version > 0 && m.LastModifiedVersion > 0 {
			version = m.LastModifiedVersion
		}
	}
	return res, nil
}

// sendObject sends one PATCH or PUT of a single object and returns the version
// the response reports.
func (c *Client) sendObject(ctx context.Context, method, path string, body any, version int, what string) (int, error) {
	if err := c.checkWritable(); err != nil {
		return 0, err
	}
	if version <= 0 {
		return 0, fmt.Errorf("%w: %s has no version", ErrPreconditionRequired, what)
	}
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	m, err := c.doJSON(ctx, request{method: method, path: path, header: jsonHeader(version), body: bytesBody(b), length: int64(len(b))}, nil)
	return m.LastModifiedVersion, err
}

// deleteKeys deletes keys in chunks of 50, sending the library version Zotero
// requires for deletes. It fetches that version unless version is given, and
// returns the library version after the last chunk.
func (c *Client) deleteKeys(ctx context.Context, path, param, sep string, keys []string, version int) (int, error) {
	if err := c.checkWritable(); err != nil {
		return 0, err
	}
	if len(keys) == 0 {
		return version, nil
	}
	if version <= 0 {
		v, err := c.LastModifiedVersion(ctx)
		if err != nil {
			return 0, err
		}
		version = v
	}
	for chunk := range slices.Chunk(keys, maxWriteObjects) {
		q := url.Values{param: {strings.Join(chunk, sep)}}
		m, err := c.doJSON(ctx, request{method: http.MethodDelete, path: path, query: q, header: jsonHeader(version)}, nil)
		if err != nil {
			return version, err
		}
		if m.LastModifiedVersion > 0 {
			version = m.LastModifiedVersion
		}
	}
	return version, nil
}
