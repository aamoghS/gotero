package gotero

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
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
	var col Collection
	_, err := c.getJSON(ctx, c.path("collections", key), nil, &col)
	return col, err
}

// CollectionVersions maps collection keys to their versions.
func (c *Client) CollectionVersions(ctx context.Context, p *Params) (map[string]int, error) {
	return c.versions(ctx, c.path("collections"), versionQuery(p))
}

// AllCollections returns the collection tree below root with siblings sorted
// by name. An empty root means the whole library. It reads every collection
// in one paginated listing and builds the tree locally.
func (c *Client) AllCollections(ctx context.Context, root string) ([]*CollectionNode, error) {
	all, err := c.Collections(nil).Collect(ctx)
	if err != nil {
		return nil, err
	}
	nodes := make(map[string]*CollectionNode, len(all))
	for _, col := range all {
		nodes[col.Key] = &CollectionNode{Collection: col}
	}
	var top []*CollectionNode
	for _, col := range all {
		n := nodes[col.Key]
		if parent, ok := nodes[string(col.Data.ParentCollection)]; ok {
			parent.Children = append(parent.Children, n)
		} else if col.Data.ParentCollection == "" {
			top = append(top, n)
		}
	}
	for _, n := range nodes {
		sortNodes(n.Children)
	}
	sortNodes(top)
	if root == "" {
		return top, nil
	}
	r, ok := nodes[root]
	if !ok {
		return nil, fmt.Errorf("%w: collection %q", ErrNotFound, root)
	}
	return r.Children, nil
}

func sortNodes(ns []*CollectionNode) {
	slices.SortStableFunc(ns, func(a, b *CollectionNode) int {
		return cmp.Compare(strings.ToLower(a.Data.Name), strings.ToLower(b.Data.Name))
	})
}
