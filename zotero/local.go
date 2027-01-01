package zotero

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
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
	b, err := json.Marshal(map[string]string{"appName": appName})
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

func (c *Client) checkWritable() error {
	if c.local && !c.localKey.Set() {
		return ErrReadOnly
	}
	return nil
}

// localWriteKey marks a request context as a local-mode write. authTransport
// adds the server ID, and leaves out the key when keyless, only for requests
// to the API host, so neither follows a redirect elsewhere.
type localWriteKey struct{}

type localWriteInfo struct {
	serverID string
	keyless  bool
}

// localServerID returns the Zotero-Server-ID of the desktop app behind the
// local API, which Zotero 10 requires on every write. It is read from
// GET /api/ and cached until a write fails with 412; a failure is not cached.
func (c *Client) localServerID(ctx context.Context) (string, error) {
	if id := c.cachedServerID(); id != "" {
		return id, nil
	}
	select {
	case c.serverIDSem <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-c.serverIDSem }()
	if id := c.cachedServerID(); id != "" {
		return id, nil
	}
	resp, err := c.do(ctx, request{method: http.MethodGet, path: "/", noRetry: true})
	if err != nil {
		return "", fmt.Errorf("zotero: read local server ID: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.body, errorBodyLimit))
	resp.body.Close()
	id := resp.header.Get("Zotero-Server-ID")
	if id == "" {
		return "", errors.New("zotero: local API sent no Zotero-Server-ID; writes need Zotero 10 or later")
	}
	c.serverIDMu.Lock()
	c.serverID = id
	c.serverIDMu.Unlock()
	return id, nil
}

func (c *Client) cachedServerID() string {
	c.serverIDMu.Lock()
	defer c.serverIDMu.Unlock()
	return c.serverID
}

// forgetServerID drops id from the cache, so the next write looks it up
// again. A 412 on a local write can mean Zotero now has another server ID.
func (c *Client) forgetServerID(id string) {
	c.serverIDMu.Lock()
	defer c.serverIDMu.Unlock()
	if c.serverID == id {
		c.serverID = ""
	}
}

// openFileURL opens the regular file a file:// URL names.
func openFileURL(raw string) (io.ReadCloser, error) {
	p, err := fileURLPath(raw)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("zotero: local API pointed at %s, which is not a regular file", p)
	}
	return f, nil
}

var windowsDrive = regexp.MustCompile(`^[A-Za-z]:$`)

// fileURLPath converts a file:// URL to a path. On Windows both
// file:///C:/dir/a.pdf and file://C:/dir/a.pdf name C:\dir\a.pdf.
func fileURLPath(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" {
		return "", fmt.Errorf("zotero: local API redirected to something other than a file URL")
	}
	p := u.Path
	switch {
	case windowsDrive.MatchString(u.Host):
		p = u.Host + p
	case u.Host != "" && u.Host != "localhost":
		return "", fmt.Errorf("zotero: local API redirected to a file on host %q", u.Host)
	case runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':':
		p = p[1:]
	}
	if p == "" || p == "/" {
		return "", errors.New("zotero: local API redirected to a URL with no file path")
	}
	return filepath.FromSlash(p), nil
}
