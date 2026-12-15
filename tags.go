package gotero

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
	return listAt[TagEntry](c, p, "items", key, "tags")
}

// CollectionTags lists the tags used by items in a collection.
func (c *Client) CollectionTags(key string, p *Params) List[TagEntry] {
	return listAt[TagEntry](c, p, "collections", key, "tags")
}
