package gotero

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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

type readConfig struct{ ifModifiedSince, since int }

// IfModifiedSince makes a read conditional on the data having changed after
// version v (If-Modified-Since-Version), and fails it with ErrNotModified
// otherwise. For Settings v is a library version, for Setting the setting's
// version. It is the option form of Params.IfModifiedSinceVersion.
func IfModifiedSince(v int) ReadOption { return func(c *readConfig) { c.ifModifiedSince = v } }

// Since limits Settings to the settings changed after library version v
// (the since query parameter). Setting refuses it.
func Since(v int) ReadOption { return func(c *readConfig) { c.since = v } }

func readOptions(opts []ReadOption) readConfig {
	var cfg readConfig
	for _, o := range opts {
		o(&cfg)
	}
	return cfg
}

func (cfg readConfig) header() http.Header {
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
// library version the response reports. With Since it returns only the
// settings changed after that version.
func (c *Client) Settings(ctx context.Context, opts ...ReadOption) (map[string]Setting, int, error) {
	cfg := readOptions(opts)
	var q url.Values
	if cfg.since > 0 {
		q = url.Values{"since": {strconv.Itoa(cfg.since)}}
	}
	var out map[string]Setting
	m, err := c.doJSON(ctx, request{method: http.MethodGet, path: c.path("settings"), query: q, header: cfg.header()}, &out)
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
	cfg := readOptions(opts)
	if cfg.since > 0 {
		return Setting{}, errors.New("zotero: Since applies to Settings, not Setting")
	}
	var s Setting
	_, err := c.doJSON(ctx, request{method: http.MethodGet, path: c.path("settings", key), header: cfg.header()}, &s)
	return s, err
}

// SetSettings creates or updates library settings in one request and returns
// the library version afterwards. A Setting's Version is sent when it is not 0.
// Unless IfVersion is given the current library version is fetched first,
// because Zotero's own client always sends one. Keys must be letters, digits
// and underscores. A Value that is empty or JSON null is refused.
func (c *Client) SetSettings(ctx context.Context, settings map[string]Setting, opts ...WriteOption) (int, error) {
	if err := c.checkWritable(); err != nil {
		return 0, err
	}
	version := writeVersion(opts)
	if len(settings) == 0 {
		return version, nil
	}
	for key, s := range settings {
		if err := checkSettingKey(key); err != nil {
			return 0, err
		}
		if v := bytes.TrimSpace(s.Value); len(v) == 0 || string(v) == "null" {
			return 0, fmt.Errorf("zotero: setting %q has no value", key)
		}
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return 0, err
	}
	if version <= 0 {
		if version, err = c.LastModifiedVersion(ctx); err != nil {
			return 0, err
		}
	}
	m, err := c.doJSON(ctx, request{method: http.MethodPost, path: c.path("settings"), header: jsonHeader(version), body: bytesBody(b), length: int64(len(b))}, nil)
	return m.LastModifiedVersion, err
}

// DeleteSetting deletes one setting and returns the library version
// afterwards. The key must be letters, digits and underscores. See DeleteItems
// for how the version is chosen.
func (c *Client) DeleteSetting(ctx context.Context, key string, opts ...WriteOption) (int, error) {
	if err := c.checkWritable(); err != nil {
		return 0, err
	}
	if err := checkSettingKey(key); err != nil {
		return 0, err
	}
	return c.deleteKeys(ctx, c.path("settings"), "settingKey", ",", []string{key}, writeVersion(opts))
}
