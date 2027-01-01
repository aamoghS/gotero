package gotero

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// TagEntry is a tag as listed by the tag endpoints.
type TagEntry struct {
	Tag   string  `json:"tag"`
	Links Links   `json:"links"`
	Meta  TagMeta `json:"meta"`
}

// TagMeta says how often a tag is used and whether it is automatic (Type 1).
type TagMeta struct {
	Type     int `json:"type"`
	NumItems int `json:"numItems"`
}

// Tags lists every tag in the library.
func (c *Client) Tags(p *Params) List[TagEntry] { return listAt[TagEntry](c, p, "tags") }

// ItemTags lists the tags on one item.
func (c *Client) ItemTags(key string, p *Params) List[TagEntry] {
	if err := checkKeys(key); err != nil {
		return failedList[TagEntry](err)
	}
	return listAt[TagEntry](c, p, "items", key, "tags")
}

// CollectionTags lists the tags used by items in a collection.
func (c *Client) CollectionTags(key string, p *Params) List[TagEntry] {
	if err := checkKeys(key); err != nil {
		return failedList[TagEntry](err)
	}
	return listAt[TagEntry](c, p, "collections", key, "tags")
}

// DeleteTags removes tags from every item in the library, 50 per request. See
// DeleteItems. Names are sent joined by " || " and the server splits them
// again, so a name that contains " || " or ends in " ||" is refused, and in
// local mode any name that contains "||", where Zotero desktop splits. The
// whole call is refused before any request.
func (c *Client) DeleteTags(ctx context.Context, tags []string, opts ...WriteOption) (int, error) {
	for _, tag := range tags {
		if strings.Contains(tag+" ", " || ") || (c.local && strings.Contains(tag, "||")) {
			return 0, fmt.Errorf("zotero: tag %q cannot be deleted by name, the server could split it at \"||\" into other tags", tag)
		}
	}
	return c.deleteKeys(ctx, c.path("tags"), "tag", " || ", tags, writeVersion(opts))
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
