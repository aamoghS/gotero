package zotero

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"strings"

	"github.com/aamoghS/gotero/v3/internal/filestore"
)

// attachmentLocks serializes concurrent downloads of the same attachment in
// this process, so two callers do not both treat it as new and leave a
// duplicate file behind. The lock is per attachment key, not per directory:
// comparing directories by path misses case-insensitive and symlinked aliases.
var attachmentLocks filestore.KeyLocks

// File streams the stored file of an attachment item. The caller must close
// the reader.
//
// Zotero desktop's local API does not send the bytes. It answers with a
// redirect to a file:// URL, which an HTTP client cannot follow, so in local
// mode File opens that file on disk instead.
func (c *Client) File(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := checkKeys(key); err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, request{method: http.MethodGet, path: c.path("items", key, "file"), noFollow: c.local})
	if err != nil {
		return nil, err
	}
	if c.local && resp.status/100 == 3 {
		resp.body.Close()
		return openFileURL(resp.header.Get("Location"))
	}
	return resp.body, nil
}

// Dump saves the stored file of an attachment item into dir and returns its
// path. The name comes from the item, made safe for the filesystem, and an
// existing different file is never overwritten. If a file with the same
// checksum is already there, nothing is downloaded and that path is returned.
// Dumping the same attachment again replaces its own earlier file, which dir's
// .gotero.json file tracks.
func (c *Client) Dump(ctx context.Context, key, dir string) (string, error) {
	att, err := c.Item(ctx, key, nil)
	if err != nil {
		return "", err
	}
	if !hasStoredFile(att.Data) {
		return "", fmt.Errorf("%w: item %s is a %s attachment", ErrNoStoredFile, key, cmp.Or(att.Data.LinkMode, att.Data.ItemType))
	}
	s, err := filestore.OpenStore(dir)
	if err != nil {
		return "", err
	}
	defer s.Close()
	p, _, err := c.download(ctx, s, ".", att)
	return p, err
}

func hasStoredFile(d ItemData) bool {
	return d.ItemType == "attachment" && (d.LinkMode == "imported_file" || d.LinkMode == "imported_url")
}

// attachmentName is the file name an attachment is saved under: its filename
// or title cleaned for the filesystem, always ending in .pdf for a PDF so a
// server cannot make an executable out of one.
func attachmentName(att Item) string {
	name := filestore.SanitizeFilename(cmp.Or(att.Data.Filename, att.Data.Title, att.Key), att.Key)
	if att.Data.ContentType == "application/pdf" && !strings.EqualFold(path.Ext(name), ".pdf") {
		name += ".pdf"
	}
	return name
}

// comparableSum returns the md5 to verify and compare att's file against, or
// "" when it cannot be trusted to describe the bytes the file endpoint serves.
// Single files (PDFs, imported_file) are stored as uploaded. Snapshots are
// zipped, and their md5 is not the md5 of what is downloaded.
func comparableSum(d ItemData) string {
	if d.ContentType == "application/pdf" || d.LinkMode == "imported_file" {
		return strings.ToLower(d.MD5)
	}
	return ""
}

// download writes att's file into the folder rel of the store under a safe,
// unused name. The bytes land in a temp file that is renamed into place only
// once complete and checked against the server's md5, so a failure leaves
// nothing behind. An attachment downloaded before replaces its own file.
func (c *Client) download(ctx context.Context, s *filestore.Store, rel string, att Item) (p string, skipped bool, err error) {
	f, err := s.Folder(rel)
	if err != nil {
		return "", false, err
	}
	unlock, err := attachmentLocks.Lock(ctx, att.Key)
	if err != nil {
		return "", false, err
	}
	defer unlock()
	sum := comparableSum(att.Data)
	cl, err := f.Claim(att.Key, attachmentName(att), sum)
	if err != nil {
		return "", false, err
	}
	skipped = cl.Action == filestore.PlaceSkip
	if !skipped {
		rc, err := c.File(ctx, att.Key)
		if err == nil {
			err = f.WriteFile(cl.Name, rc, sum)
			rc.Close()
		}
		if err != nil {
			f.Release(cl.Name, cl.Action)
			return "", false, err
		}
	}
	if !skipped || cl.Adopted {
		if err := f.Commit(att.Key, cl.Name, sum); err != nil {
			c.log.Warn("zotero: could not update the manifest", "folder", f.Dir(), "error", err)
		}
	}
	return filepath.Join(f.Dir(), cl.Name), skipped, nil
}
