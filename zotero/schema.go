package gotero

import (
	"context"
	"net/url"
)

// ItemTypeInfo names an item type.
type ItemTypeInfo struct {
	ItemType  string `json:"itemType"`
	Localized string `json:"localized"`
}

// FieldInfo names an item or creator field.
type FieldInfo struct {
	Field     string `json:"field"`
	Localized string `json:"localized"`
}

// CreatorTypeInfo names a creator type.
type CreatorTypeInfo struct {
	CreatorType string `json:"creatorType"`
	Localized   string `json:"localized"`
}

func schemaGet[T any](ctx context.Context, c *Client, path string, q url.Values) (T, error) {
	var out T
	_, err := c.getJSON(ctx, path, q, &out)
	return out, err
}

// ItemTypes lists every item type.
func (c *Client) ItemTypes(ctx context.Context) ([]ItemTypeInfo, error) {
	return schemaGet[[]ItemTypeInfo](ctx, c, "/itemTypes", nil)
}

// ItemFields lists every item field.
func (c *Client) ItemFields(ctx context.Context) ([]FieldInfo, error) {
	return schemaGet[[]FieldInfo](ctx, c, "/itemFields", nil)
}

// ItemTypeFields lists the valid fields of an item type.
func (c *Client) ItemTypeFields(ctx context.Context, itemType string) ([]FieldInfo, error) {
	return schemaGet[[]FieldInfo](ctx, c, "/itemTypeFields", url.Values{"itemType": {itemType}})
}

// ItemCreatorTypes lists the valid creator types of an item type.
func (c *Client) ItemCreatorTypes(ctx context.Context, itemType string) ([]CreatorTypeInfo, error) {
	return schemaGet[[]CreatorTypeInfo](ctx, c, "/itemTypeCreatorTypes", url.Values{"itemType": {itemType}})
}

// CreatorFields lists the fields a creator can have.
func (c *Client) CreatorFields(ctx context.Context) ([]FieldInfo, error) {
	return schemaGet[[]FieldInfo](ctx, c, "/creatorFields", nil)
}

// ItemTemplate returns an empty item of the given type. linkMode applies to
// attachments only: "imported_file", "imported_url", "linked_file" or
// "linked_url".
func (c *Client) ItemTemplate(ctx context.Context, itemType, linkMode string) (ItemData, error) {
	q := url.Values{"itemType": {itemType}}
	if linkMode != "" {
		q.Set("linkMode", linkMode)
	}
	return schemaGet[ItemData](ctx, c, "/items/new", q)
}
