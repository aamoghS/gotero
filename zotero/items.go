package zotero

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/aamoghS/gotero/v3/internal/jsonobj"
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
	d.seen = jsonobj.WithSeen(d.seen, "tags", "relations")
	if d.ParentItem == "" {
		d.seen = jsonobj.WithSeen(d.seen, "collections")
	}
	return c.sendObject(ctx, http.MethodPut, c.path("items", d.Key), d, d.Version, "item "+d.Key)
}

// DeleteItems deletes items by key, 50 per request, and returns the library
// version afterwards. Unless IfVersion is given the current library version
// is fetched first, because Zotero requires one for deletes.
func (c *Client) DeleteItems(ctx context.Context, keys []string, opts ...WriteOption) (int, error) {
	return c.deleteKeys(ctx, c.path("items"), "itemKey", ",", keys, writeVersion(opts))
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
