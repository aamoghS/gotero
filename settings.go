package gotero

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
)

// Setting is one library setting, such as tagColors or lastPageIndex_u_ABCD2345.
// Value is the setting's JSON as Zotero stores it. Version is the library
// version at which the setting last changed; it is left out of a write when 0.
type Setting struct {
	Value   json.RawMessage `json:"value"`
	Version int             `json:"version,omitempty"`
}

// ReadOption customises a single-object read, such as Setting.
type ReadOption func(*readConfig)

type readConfig struct{ ifModifiedSince int }

// IfModifiedSince makes a read conditional on the data having changed after
// version v (If-Modified-Since-Version), and fails it with ErrNotModified
// otherwise. For Settings v is a library version, for Setting the setting's
// version. It is the option form of Params.IfModifiedSinceVersion.
func IfModifiedSince(v int) ReadOption { return func(c *readConfig) { c.ifModifiedSince = v } }

func readHeader(opts []ReadOption) http.Header {
	var cfg readConfig
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.ifModifiedSince <= 0 {
		return nil
	}
	return http.Header{"If-Modified-Since-Version": {strconv.Itoa(cfg.ifModifiedSince)}}
}

// checkSettingKey accepts only keys made of letters, digits and underscores,
// the form of every Zotero setting name. It matters most for DeleteSetting,
// where the server splits settingKey on commas, so "a,tagColors" would also
// delete tagColors.
func checkSettingKey(key string) error {
	ok := key != ""
	for _, r := range key {
		if r != '_' && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') {
			ok = false
			break
		}
	}
	if !ok {
		return fmt.Errorf("zotero: invalid setting key %q, want letters, digits and underscores", key)
	}
	return nil
}

// Settings returns every setting of the library, keyed by name, and the
// library version the response reports.
func (c *Client) Settings(ctx context.Context, opts ...ReadOption) (map[string]Setting, int, error) {
	var out map[string]Setting
	m, err := c.doJSON(ctx, request{method: http.MethodGet, path: c.path("settings"), header: readHeader(opts)}, &out)
	if err != nil {
		return nil, 0, err
	}
	if out == nil {
		out = map[string]Setting{}
	}
	return out, m.LastModifiedVersion, nil
}

// Setting returns one setting by key. A missing setting is ErrNotFound.
func (c *Client) Setting(ctx context.Context, key string, opts ...ReadOption) (Setting, error) {
	if err := checkSettingKey(key); err != nil {
		return Setting{}, err
	}
	var s Setting
	_, err := c.doJSON(ctx, request{method: http.MethodGet, path: c.path("settings", key), header: readHeader(opts)}, &s)
	return s, err
}
