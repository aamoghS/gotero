package zotero

import (
	"context"
	"fmt"
)

// Search is a saved search.
type Search struct {
	Key     string      `json:"key"`
	Version int         `json:"version"`
	Library LibraryInfo `json:"library"`
	Links   Links       `json:"links"`
	Data    SearchData  `json:"data"`
}

// SearchData holds a saved search's name and conditions.
type SearchData struct {
	Key        string            `json:"key,omitempty"`
	Version    int               `json:"version,omitempty"`
	Name       string            `json:"name"`
	Conditions []SearchCondition `json:"conditions"`
}

// SearchCondition is one clause of a saved search.
type SearchCondition struct {
	Condition string `json:"condition"`
	Operator  string `json:"operator"`
	Value     string `json:"value"`
}

// Searches lists saved searches.
func (c *Client) Searches(p *Params) List[Search] { return listAt[Search](c, p, "searches") }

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
