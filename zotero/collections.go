package zotero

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
// by name, then key. An empty root means the whole library. It reads every collection
// in one paginated listing and builds the tree locally. The first entry for a
// key wins, and collections that are their own ancestor are left out, so the
// result is always finite.
func (c *Client) AllCollections(ctx context.Context, root string) ([]*CollectionNode, error) {
	all, err := c.Collections(nil).Collect(ctx)
	if err != nil {
		return nil, err
	}
	nodes := make(map[string]*CollectionNode, len(all))
	kids := map[string][]*CollectionNode{} // by parent key, "" for the top level
	for _, col := range all {
		if nodes[col.Key] == nil {
			n := &CollectionNode{Collection: col}
			nodes[col.Key] = n
			parent := string(col.Data.ParentCollection)
			kids[parent] = append(kids[parent], n)
		}
	}
	if root != "" && nodes[root] == nil {
		return nil, fmt.Errorf("%w: collection %q", ErrNotFound, root)
	}

	linked := map[string]bool{}
	var below func(key string) []*CollectionNode
	below = func(key string) []*CollectionNode {
		linked[key] = true
		slices.SortFunc(kids[key], func(a, b *CollectionNode) int {
			return cmp.Or(strings.Compare(strings.ToLower(a.Data.Name), strings.ToLower(b.Data.Name)), strings.Compare(a.Key, b.Key))
		})
		var out []*CollectionNode
		for _, n := range kids[key] {
			if !linked[n.Key] {
				n.Children = below(n.Key)
				out = append(out, n)
			}
		}
		return out
	}
	return below(root), nil
}

// CreateCollections creates collections, 50 per request, with write tokens.
func (c *Client) CreateCollections(ctx context.Context, cols []CollectionData, opts ...WriteOption) (WriteResult, error) {
	return writeObjects(ctx, c, c.path("collections"), cols, opts, true)
}

func collectionWithIdentity(col Collection) CollectionData {
	d := col.Data
	d.Key, d.Version = cmp.Or(d.Key, col.Key), cmp.Or(d.Version, col.Version)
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
		kept := slices.DeleteFunc(slices.Clone(it.Data.Collections), func(k string) bool { return k == collectionKey })
		return map[string]any{"collections": kept}, len(kept) != len(it.Data.Collections)
	})
}
