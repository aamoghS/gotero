package gotero

import (
	"bytes"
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

// CreateItems creates items, 50 per request. Each request carries a random
// Zotero-Write-Token, so a retried request cannot create duplicates.
func (c *Client) CreateItems(ctx context.Context, items []ItemData, opts ...WriteOption) (WriteResult, error) {
	objs, err := marshalAll(items)
	if err != nil {
		return WriteResult{}, err
	}
	return c.writeObjects(ctx, c.path("items"), objs, writeVersion(opts), true)
}

func itemWithIdentity(it Item) ItemData {
	d := it.Data
	if d.Key == "" {
		d.Key = it.Key
	}
	if d.Version == 0 {
		d.Version = it.Version
	}
	return d
}

// UpdateItem patches one item and returns the new library version. The item's
// Version is sent as If-Unmodified-Since-Version.
func (c *Client) UpdateItem(ctx context.Context, item Item) (int, error) {
	d := itemWithIdentity(item)
	if err := checkKeys(d.Key); err != nil {
		return 0, err
	}
	return c.sendObject(ctx, http.MethodPatch, c.path("items", d.Key), d, d.Version, "item "+d.Key)
}

// UpdateItems patches many items, 50 per request. Each item's own Version
// guards against overwriting a newer edit.
func (c *Client) UpdateItems(ctx context.Context, items []Item, opts ...WriteOption) (WriteResult, error) {
	datas := make([]ItemData, len(items))
	for i, it := range items {
		datas[i] = itemWithIdentity(it)
	}
	objs, err := marshalAll(datas)
	if err != nil {
		return WriteResult{}, err
	}
	return c.writeObjects(ctx, c.path("items"), objs, writeVersion(opts), false)
}

// ReplaceItem replaces an item on the server with item.Data (PUT). Unlike
// UpdateItem, a field the data leaves out is removed from the item there, and
// empty Tags, Collections and Relations are sent explicitly so they are cleared
// too. The item's Version, or IfVersion when given, must still be the item's
// current version; for this single-object write IfVersion names the item's
// version, not the library's. It returns the version from the response. An
// item with no ItemType is refused, since sending it would wipe the item.
// Collections is only forced for a top-level item, because the server gives
// child notes, attachments and annotations none.
func (c *Client) ReplaceItem(ctx context.Context, item Item, opts ...WriteOption) (int, error) {
	if err := c.checkWritable(); err != nil {
		return 0, err
	}
	d := itemWithIdentity(item)
	if d.Key == "" {
		return 0, errors.New("zotero: item has no key")
	}
	if err := checkKeys(d.Key); err != nil {
		return 0, err
	}
	if d.ItemType == "" {
		return 0, errors.New("zotero: item has no itemType, a replace would wipe it")
	}
	if v := writeVersion(opts); v > 0 {
		d.Version = v
	}
	d.seen = withSeen(d.seen, "tags", "relations")
	if d.ParentItem == "" {
		d.seen = withSeen(d.seen, "collections")
	}
	return c.sendObject(ctx, http.MethodPut, c.path("items", d.Key), d, d.Version, "item "+d.Key)
}

// DeleteItems deletes items by key, 50 per request, and returns the library
// version afterwards. Unless IfVersion is given the current library version
// is fetched first, because Zotero requires one for deletes.
func (c *Client) DeleteItems(ctx context.Context, keys []string, opts ...WriteOption) (int, error) {
	return c.deleteKeys(ctx, c.path("items"), "itemKey", ",", keys, writeVersion(opts))
}

// CreateCollections creates collections, 50 per request, with write tokens.
func (c *Client) CreateCollections(ctx context.Context, cols []CollectionData, opts ...WriteOption) (WriteResult, error) {
	objs, err := marshalAll(cols)
	if err != nil {
		return WriteResult{}, err
	}
	return c.writeObjects(ctx, c.path("collections"), objs, writeVersion(opts), true)
}

func collectionWithIdentity(col Collection) CollectionData {
	d := col.Data
	if d.Key == "" {
		d.Key = col.Key
	}
	if d.Version == 0 {
		d.Version = col.Version
	}
	return d
}

// UpdateCollection patches one collection and returns the new library version.
func (c *Client) UpdateCollection(ctx context.Context, col Collection) (int, error) {
	d := collectionWithIdentity(col)
	if err := checkKeys(d.Key); err != nil {
		return 0, err
	}
	return c.sendObject(ctx, http.MethodPatch, c.path("collections", d.Key), d, d.Version, "collection "+d.Key)
}

// ReplaceCollection replaces a collection on the server with col.Data (PUT).
// A top-level collection is sent with parentCollection false and empty
// Relations as {}, so both are cleared there. The collection's Version, or
// IfVersion when given, must still be the collection's current version; for
// this single-object write IfVersion names the collection's version, not the
// library's. It returns the version from the response. A collection with no
// Name is refused, since sending it would wipe the collection.
func (c *Client) ReplaceCollection(ctx context.Context, col Collection, opts ...WriteOption) (int, error) {
	if err := c.checkWritable(); err != nil {
		return 0, err
	}
	d := collectionWithIdentity(col)
	if d.Key == "" {
		return 0, errors.New("zotero: collection has no key")
	}
	if err := checkKeys(d.Key); err != nil {
		return 0, err
	}
	if d.Name == "" {
		return 0, errors.New("zotero: collection has no name, a replace would wipe it")
	}
	if v := writeVersion(opts); v > 0 {
		d.Version = v
	}
	d.seen = withSeen(d.seen, "parentCollection", "relations")
	return c.sendObject(ctx, http.MethodPut, c.path("collections", d.Key), d, d.Version, "collection "+d.Key)
}

// DeleteCollections deletes collections by key. See DeleteItems.
func (c *Client) DeleteCollections(ctx context.Context, keys []string, opts ...WriteOption) (int, error) {
	return c.deleteKeys(ctx, c.path("collections"), "collectionKey", ",", keys, writeVersion(opts))
}

// CreateSearches creates saved searches, 50 per request, with write tokens.
func (c *Client) CreateSearches(ctx context.Context, searches []SearchData, opts ...WriteOption) (WriteResult, error) {
	objs, err := marshalAll(searches)
	if err != nil {
		return WriteResult{}, err
	}
	return c.writeObjects(ctx, c.path("searches"), objs, writeVersion(opts), true)
}

// UpdateSearches updates saved searches, 50 per request. Each search's own
// Version guards against overwriting a newer edit. Name and Conditions are
// always sent, so pass a search as you read it. An entry with no key is
// refused before anything is sent; use CreateSearches for new searches.
func (c *Client) UpdateSearches(ctx context.Context, searches []Search, opts ...WriteOption) (WriteResult, error) {
	datas := make([]SearchData, len(searches))
	for i, s := range searches {
		datas[i] = s.Data
		if datas[i].Key == "" {
			datas[i].Key = s.Key
		}
		if datas[i].Version == 0 {
			datas[i].Version = s.Version
		}
		if datas[i].Key == "" {
			return WriteResult{}, fmt.Errorf("zotero: search %d has no key; use CreateSearches to create searches", i)
		}
	}
	objs, err := marshalAll(datas)
	if err != nil {
		return WriteResult{}, err
	}
	return c.writeObjects(ctx, c.path("searches"), objs, writeVersion(opts), false)
}

// DeleteSearches deletes saved searches by key. See DeleteItems.
func (c *Client) DeleteSearches(ctx context.Context, keys []string, opts ...WriteOption) (int, error) {
	return c.deleteKeys(ctx, c.path("searches"), "searchKey", ",", keys, writeVersion(opts))
}

// DeleteTags removes tags from every item in the library, 50 per request. See
// DeleteItems.
func (c *Client) DeleteTags(ctx context.Context, tags []string, opts ...WriteOption) (int, error) {
	return c.deleteKeys(ctx, c.path("tags"), "tag", " || ", tags, writeVersion(opts))
}

// AddToCollection adds items to a collection. Items already in it are left
// alone. The items must carry the Collections and Version they were read with.
func (c *Client) AddToCollection(ctx context.Context, collectionKey string, items []Item, opts ...WriteOption) (WriteResult, error) {
	return c.patchItems(ctx, items, opts, func(it Item) (map[string]any, bool) {
		if slices.Contains(it.Data.Collections, collectionKey) {
			return nil, false
		}
		return map[string]any{"collections": append(slices.Clone(it.Data.Collections), collectionKey)}, true
	})
}

// RemoveFromCollection removes items from a collection. Items not in it are
// left alone.
func (c *Client) RemoveFromCollection(ctx context.Context, collectionKey string, items []Item, opts ...WriteOption) (WriteResult, error) {
	return c.patchItems(ctx, items, opts, func(it Item) (map[string]any, bool) {
		if !slices.Contains(it.Data.Collections, collectionKey) {
			return nil, false
		}
		kept := slices.DeleteFunc(slices.Clone(it.Data.Collections), func(k string) bool { return k == collectionKey })
		return map[string]any{"collections": kept}, true
	})
}

// AddTags adds tags to every item, skipping tags an item already has. Items that
// need no change are not sent and appear in no map of the WriteResult.
func (c *Client) AddTags(ctx context.Context, items []Item, tags []string, opts ...WriteOption) (WriteResult, error) {
	return c.patchItems(ctx, items, opts, func(it Item) (map[string]any, bool) {
		merged := slices.Clone(it.Data.Tags)
		for _, name := range tags {
			if !slices.ContainsFunc(merged, func(t Tag) bool { return t.Tag == name }) {
				merged = append(merged, Tag{Tag: name})
			}
		}
		return map[string]any{"tags": merged}, len(merged) != len(it.Data.Tags)
	})
}

// patchItems sends a partial update, key and version plus one changed
// property, for each item that edit reports a change for. Items that need no
// change are dropped before sending, so the result's indexes are mapped back to
// positions in items.
func (c *Client) patchItems(ctx context.Context, items []Item, opts []WriteOption, edit func(Item) (map[string]any, bool)) (WriteResult, error) {
	var (
		changed []map[string]any
		orig    []int
	)
	for i, it := range items {
		fields, ok := edit(it)
		if !ok {
			continue
		}
		d := itemWithIdentity(it)
		fields["key"], fields["version"] = d.Key, d.Version
		changed = append(changed, fields)
		orig = append(orig, i)
	}
	objs, err := marshalAll(changed)
	if err != nil {
		return WriteResult{}, err
	}
	res, err := c.writeObjects(ctx, c.path("items"), objs, writeVersion(opts), false)
	return res.remap(orig), err
}

// SetSettings creates or updates library settings in one request and returns
// the library version afterwards. A Setting's Version is sent when it is not 0.
// Unless IfVersion is given the current library version is fetched first,
// because Zotero's own client always sends one. Keys must be letters, digits
// and underscores. A Value that is empty or JSON null is refused.
func (c *Client) SetSettings(ctx context.Context, settings map[string]Setting, opts ...WriteOption) (int, error) {
	if err := c.checkWritable(); err != nil {
		return 0, err
	}
	version := writeVersion(opts)
	if len(settings) == 0 {
		return version, nil
	}
	for key, s := range settings {
		if err := checkSettingKey(key); err != nil {
			return 0, err
		}
		if v := bytes.TrimSpace(s.Value); len(v) == 0 || string(v) == "null" {
			return 0, fmt.Errorf("zotero: setting %q has no value", key)
		}
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return 0, err
	}
	if version <= 0 {
		if version, err = c.LastModifiedVersion(ctx); err != nil {
			return 0, err
		}
	}
	m, err := c.doJSON(ctx, request{method: http.MethodPost, path: c.path("settings"), header: jsonHeader(version), body: bytesBody(b), length: int64(len(b))}, nil)
	return m.LastModifiedVersion, err
}

// DeleteSetting deletes one setting and returns the library version
// afterwards. The key must be letters, digits and underscores. See DeleteItems
// for how the version is chosen.
func (c *Client) DeleteSetting(ctx context.Context, key string, opts ...WriteOption) (int, error) {
	if err := c.checkWritable(); err != nil {
		return 0, err
	}
	if err := checkSettingKey(key); err != nil {
		return 0, err
	}
	return c.deleteKeys(ctx, c.path("settings"), "settingKey", ",", []string{key}, writeVersion(opts))
}

// SetFullText stores indexed full text for an attachment item.
func (c *Client) SetFullText(ctx context.Context, key string, ft FullTextContent) error {
	if err := c.checkWritable(); err != nil {
		return err
	}
	if err := checkKeys(key); err != nil {
		return err
	}
	b, err := json.Marshal(ft)
	if err != nil {
		return err
	}
	_, err = c.doJSON(ctx, request{method: http.MethodPut, path: c.path("items", key, "fulltext"), header: jsonHeader(0), body: bytesBody(b), length: int64(len(b))}, nil)
	return err
}
