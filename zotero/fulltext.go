package gotero

import (
	"context"
	"encoding/json"
	"net/http"
)

// FullTextContent is the indexed full text of an attachment. PDFs report
// pages, other files report characters.
type FullTextContent struct {
	Content      string `json:"content"`
	IndexedPages int    `json:"indexedPages,omitempty"`
	TotalPages   int    `json:"totalPages,omitempty"`
	IndexedChars int    `json:"indexedChars,omitempty"`
	TotalChars   int    `json:"totalChars,omitempty"`
}

// FullText returns the indexed full text of an attachment item.
func (c *Client) FullText(ctx context.Context, key string) (FullTextContent, error) {
	var ft FullTextContent
	if err := checkKeys(key); err != nil {
		return ft, err
	}
	_, err := c.getJSON(ctx, c.path("items", key, "fulltext"), nil, &ft)
	return ft, err
}

// NewFullText maps the keys of items whose full text changed after library
// version since to the version of that content.
func (c *Client) NewFullText(ctx context.Context, since int) (map[string]int, error) {
	return c.versions(ctx, c.path("fulltext"), sinceQuery(since), nil)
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
