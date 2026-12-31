package gotero

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/aamoghS/gotero/v3/internal/jsonobj"
)

// Collections lists every collection in the library.
func (c *Client) Collections(p *Params) List[Collection] {
	return listAt[Collection](c, p, "collections")
}

// CollectionsTop lists top-level collections.
func (c *Client) CollectionsTop(p *Params) List[Collection] {
	return listAt[Collection](c, p, "collections", "top")
}

// CollectionsSub lists the direct subcollections of a collection.
func (c *Client) CollectionsSub(key string, p *Params) List[Collection] {
	if err := checkKeys(key); err != nil {
		return failedList[Collection](err)
	}
	return listAt[Collection](c, p, "collections", key, "collections")
}

// Collection fetches one collection by key.
func (c *Client) Collection(ctx context.Context, key string) (Collection, error) {
	return c.CollectionIfModified(ctx, key, 0)
}

// CollectionIfModified fetches one collection by key if its version is newer
// than version, and fails with ErrNotModified otherwise. A version of 0 or
// less fetches unconditionally, like Collection.
func (c *Client) CollectionIfModified(ctx context.Context, key string, version int) (Collection, error) {
	var col Collection
	if err := checkKeys(key); err != nil {
		return col, err
	}
	_, err := c.doJSON(ctx, request{method: http.MethodGet, path: c.path("collections", key), header: (&Params{IfModifiedSinceVersion: version}).header()}, &col)
	return col, err
}

// CollectionVersions maps collection keys to their versions.
func (c *Client) CollectionVersions(ctx context.Context, p *Params) (map[string]int, error) {
	return c.versions(ctx, c.path("collections"), versionQuery(p), p.header())
}

// AllCollections returns the collection tree below root with siblings sorted
// by name. An empty root means the whole library. It reads every collection
// in one paginated listing and builds the tree locally. The first entry for a
// key wins, and collections that are their own ancestor are left out, so the
// result is always finite.
func (c *Client) AllCollections(ctx context.Context, root string) ([]*CollectionNode, error) {
	all, err := c.Collections(nil).Collect(ctx)
	if err != nil {
		return nil, err
	}
	nodes := make(map[string]*CollectionNode, len(all))
	for _, col := range all {
		if _, dup := nodes[col.Key]; !dup {
			nodes[col.Key] = &CollectionNode{Collection: col}
		}
	}
	var top []*CollectionNode
	kids := map[string][]*CollectionNode{}
	for key, n := range nodes {
		switch parent := string(n.Data.ParentCollection); {
		case parent == "":
			top = append(top, n)
		case parent != key && nodes[parent] != nil:
			kids[parent] = append(kids[parent], n)
		}
	}
	sortNodes(top)

	linked := map[string]bool{}
	var link func(n *CollectionNode)
	link = func(n *CollectionNode) {
		linked[n.Key] = true
		sortNodes(kids[n.Key])
		for _, k := range kids[n.Key] {
			if !linked[k.Key] {
				n.Children = append(n.Children, k)
				link(k)
			}
		}
	}
	if root == "" {
		for _, n := range top {
			link(n)
		}
		return top, nil
	}
	r, ok := nodes[root]
	if !ok {
		return nil, fmt.Errorf("%w: collection %q", ErrNotFound, root)
	}
	link(r)
	return r.Children, nil
}

func sortNodes(ns []*CollectionNode) {
	slices.SortStableFunc(ns, func(a, b *CollectionNode) int {
		return cmp.Compare(strings.ToLower(a.Data.Name), strings.ToLower(b.Data.Name))
	})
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
	d.seen = jsonobj.WithSeen(d.seen, "parentCollection", "relations")
	return c.sendObject(ctx, http.MethodPut, c.path("collections", d.Key), d, d.Version, "collection "+d.Key)
}

// DeleteCollections deletes collections by key. See DeleteItems.
func (c *Client) DeleteCollections(ctx context.Context, keys []string, opts ...WriteOption) (int, error) {
	return c.deleteKeys(ctx, c.path("collections"), "collectionKey", ",", keys, writeVersion(opts))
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
