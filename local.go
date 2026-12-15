package gotero

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

// LocalKey is a key issued by the Zotero desktop local API.
type LocalKey struct {
	Key string `json:"key"`
	// Remember is true when the user chose Always Allow. Otherwise the key is
	// single-use: the first successful write consumes it, so an operation of
	// several writes, such as UploadAttachments, needs a remembered key.
	Remember bool `json:"remember"`
}

// AuthorizeLocal asks the Zotero desktop app (Zotero 10 or later) for a local
// API key. Zotero shows the user an Allow / Always Allow / Deny dialog naming
// appName, and the call returns once they answer; a denial is ErrForbidden.
// Too many dialogs in a minute is ErrTooManyRequests, which is not retried.
// Pass the key to WithLocalKey to make a client that can write. The client
// must be in local mode (WithLocal or WithLocalKey). The default transport
// gives up after a minute without a response, so a user who waits longer
// than that fails the call.
func (c *Client) AuthorizeLocal(ctx context.Context, appName string) (LocalKey, error) {
	var k LocalKey
	if !c.local {
		return k, errors.New("zotero: AuthorizeLocal needs a local-mode client")
	}
	if appName == "" {
		return k, errors.New("zotero: AuthorizeLocal needs an app name")
	}
	b, err := json.Marshal(struct {
		AppName string `json:"appName"`
	}{appName})
	if err != nil {
		return k, err
	}
	r := request{
		// keyless: a stale key must not stop Zotero issuing a new one.
		// noRetry: a 429 means too many dialogs; retrying would open another.
		method: http.MethodPost, path: "/local/authorize", body: bytesBody(b), length: int64(len(b)), keyless: true, noRetry: true,
		header: http.Header{"Content-Type": {"application/json"}},
	}
	if _, err := c.doJSON(ctx, r, &k); err != nil {
		return LocalKey{}, err
	}
	if k.Key == "" {
		return LocalKey{}, errors.New("zotero: local API answered without a key")
	}
	return k, nil
}
