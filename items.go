package gotero

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

func listAt[T any](c *Client, p *Params, parts ...string) List[T] {
	return newList[T](c, c.path(parts...), p)
}

// Items lists every item in the library, children included.
func (c *Client) Items(p *Params) List[Item] { return listAt[Item](c, p, "items") }

// Top lists top-level items only.
func (c *Client) Top(p *Params) List[Item] { return listAt[Item](c, p, "items", "top") }

// Trash lists items in the trash.
func (c *Client) Trash(p *Params) List[Item] { return listAt[Item](c, p, "items", "trash") }

// Publications lists items in My Publications. User libraries only.
func (c *Client) Publications(p *Params) List[Item] {
	if c.lib.Type != UserLibrary {
		return failedList[Item](ErrNotUserLib)
	}
	return listAt[Item](c, p, "publications", "items")
}

// Children lists the child items (notes, attachments) of an item.
func (c *Client) Children(key string, p *Params) List[Item] {
	if err := checkKeys(key); err != nil {
		return failedList[Item](err)
	}
	return listAt[Item](c, p, "items", key, "children")
}

// CollectionItems lists the items in a collection, children included.
func (c *Client) CollectionItems(key string, p *Params) List[Item] {
	if err := checkKeys(key); err != nil {
		return failedList[Item](err)
	}
	return listAt[Item](c, p, "collections", key, "items")
}

// CollectionItemsTop lists the top-level items in a collection.
func (c *Client) CollectionItemsTop(key string, p *Params) List[Item] {
	if err := checkKeys(key); err != nil {
		return failedList[Item](err)
	}
	return listAt[Item](c, p, "collections", key, "items", "top")
}

// Item fetches one item by key.
func (c *Client) Item(ctx context.Context, key string, p *Params) (Item, error) {
	var it Item
	if err := checkKeys(key); err != nil {
		return it, err
	}
	_, err := c.doJSON(ctx, request{method: http.MethodGet, path: c.path("items", key), query: p.values(), header: p.header()}, &it)
	return it, err
}

// NumItems returns the number of top-level items in the library.
func (c *Client) NumItems(ctx context.Context) (int, error) { return c.Top(nil).Total(ctx) }

// NumCollectionItems returns the number of items in a collection.
func (c *Client) NumCollectionItems(ctx context.Context, key string) (int, error) {
	return c.CollectionItems(key, nil).Total(ctx)
}

// ItemVersions maps item keys to their versions. Set Params.Since to list
// only what changed after a library version.
func (c *Client) ItemVersions(ctx context.Context, p *Params) (map[string]int, error) {
	return c.versions(ctx, c.path("items"), versionQuery(p), p.header())
}

// sinceQuery sends since even when it is 0, which asks for everything: the
// endpoints that take it require the parameter, and Params omits zero values.
func sinceQuery(since int) url.Values {
	return url.Values{"since": {strconv.Itoa(since)}}
}

func versionQuery(p *Params) url.Values {
	q := p.values()
	q.Set("format", "versions")
	return q
}

// LastModifiedVersion returns the current version of the library.
func (c *Client) LastModifiedVersion(ctx context.Context) (int, error) {
	raw, err := c.fetchRaw(ctx, request{
		method: http.MethodGet,
		path:   c.path("items"),
		query:  url.Values{"limit": {"1"}, "format": {"keys"}},
	})
	return raw.LastModifiedVersion, err
}

// DeletedObjects lists the keys deleted since a library version.
type DeletedObjects struct {
	Collections []string `json:"collections"`
	Items       []string `json:"items"`
	Searches    []string `json:"searches"`
	Tags        []string `json:"tags"`
	Settings    []string `json:"settings"`
}

// Deleted returns what was deleted after library version since.
func (c *Client) Deleted(ctx context.Context, since int) (DeletedObjects, error) {
	var d DeletedObjects
	_, err := c.getJSON(ctx, c.path("deleted"), sinceQuery(since), &d)
	return d, err
}
