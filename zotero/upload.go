package gotero

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// UploadedFile is one file that now has a stored attachment item.
type UploadedFile struct {
	Path string
	Key  string
}

// UploadFailure is a file that could not be uploaded. Key is the attachment
// item created for it, empty when the failure came before item creation. A
// non-empty Key means an attachment item without a file is left in the library.
type UploadFailure struct {
	Path string
	Key  string
	Err  error
}

// UploadResult reports every file individually. Unchanged files were already
// in Zotero's storage (same checksum), so nothing was transferred.
type UploadResult struct {
	Success   []UploadedFile
	Unchanged []UploadedFile
	Failure   []UploadFailure
}

type localFile struct {
	path  string
	name  string
	size  int64
	mtime int64
	md5   string
}

func statFile(path string) (localFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return localFile{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return localFile{}, err
	}
	if !info.Mode().IsRegular() {
		return localFile{}, fmt.Errorf("%s is not a regular file", path)
	}
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return localFile{}, err
	}
	return localFile{
		path: path, name: filepath.Base(path), size: info.Size(), mtime: info.ModTime().UnixMilli(),
		md5: hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// UploadAttachments uploads local files as stored attachments. It creates one
// imported_file attachment item per file, under parentKey when given, then
// transfers each file: authorize, send to Zotero's storage, register. Up to the
// client's concurrency (WithConcurrency) files are transferred at once.
//
// Failures of single files are reported in the result. The error is non-nil
// only when nothing could be attempted, such as in local mode.
func (c *Client) UploadAttachments(ctx context.Context, paths []string, parentKey string) (UploadResult, error) {
	var res UploadResult
	if err := c.checkWritable(); err != nil {
		return res, err
	}

	var files []localFile
	for _, p := range paths {
		f, err := statFile(p)
		if err != nil {
			res.Failure = append(res.Failure, UploadFailure{Path: p, Err: err})
			continue
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		return res, nil
	}

	tpl := ItemData{ItemType: "attachment", LinkMode: "imported_file"}
	if !c.local { // Zotero desktop does not serve item templates
		var err error
		if tpl, err = c.ItemTemplate(ctx, "attachment", "imported_file"); err != nil {
			return res, fmt.Errorf("zotero: fetch attachment template: %w", err)
		}
	}
	datas := make([]ItemData, len(files))
	for i, f := range files {
		d := tpl
		d.Title, d.Filename = f.name, f.name
		ctype, charset := mediaTypeOf(f.name)
		d.ContentType = ctype
		if charset != "" {
			_ = d.SetField("charset", charset)
		}
		d.ParentItem = ParentRef(parentKey)
		datas[i] = d
	}
	created, createErr := c.CreateItems(ctx, datas)

	type outcome struct {
		key       string
		unchanged bool
		err       error
	}
	outcomes := make([]outcome, len(files))
	indexes := make(chan int)
	var wg sync.WaitGroup
	for range min(c.concurrency, len(files)) {
		wg.Go(func() {
			for i := range indexes {
				key, ok := created.Success[i]
				if !ok {
					outcomes[i].err = createFailure(created, i, createErr)
					continue
				}
				outcomes[i].key = key
				outcomes[i].unchanged, outcomes[i].err = c.uploadFile(ctx, key, files[i])
			}
		})
	}
	for i := range files {
		indexes <- i
	}
	close(indexes)
	wg.Wait()

	for i, o := range outcomes {
		switch {
		case o.err != nil:
			res.Failure = append(res.Failure, UploadFailure{Path: files[i].path, Key: o.key, Err: o.err})
		case o.unchanged:
			res.Unchanged = append(res.Unchanged, UploadedFile{Path: files[i].path, Key: o.key})
		default:
			res.Success = append(res.Success, UploadedFile{Path: files[i].path, Key: o.key})
		}
	}
	return res, nil
}

func createFailure(created WriteResult, i int, err error) error {
	if f, ok := created.Failed[i]; ok {
		return fmt.Errorf("zotero: create attachment item: %d %s", f.Code, f.Message)
	}
	if err != nil {
		return fmt.Errorf("zotero: create attachment item: %w", err)
	}
	return fmt.Errorf("zotero: create attachment item: no result for file")
}

type uploadAuth struct {
	Exists      int    `json:"exists"`
	URL         string `json:"url"`
	ContentType string `json:"contentType"`
	Prefix      string `json:"prefix"`
	Suffix      string `json:"suffix"`
	UploadKey   string `json:"uploadKey"`
}

// mediaTypeOf guesses a file's media type from its extension. The charset that
// the mime package appends to text types belongs in the attachment's separate
// charset field, not in contentType.
func mediaTypeOf(name string) (mediaType, charset string) {
	const unknown = "application/octet-stream"
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if ct == "" {
		return unknown, ""
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return unknown, ""
	}
	return mt, params["charset"]
}

// resolveURL makes raw absolute against the API base.
func (c *Client) resolveURL(raw string) (string, error) {
	ref, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("upload URL is invalid")
	}
	base, err := url.Parse(c.base)
	if err != nil {
		return "", err
	}
	return base.ResolveReference(ref).String(), nil
}

// checkStorageURL refuses to send a file to a storage URL that is not https,
// unless the client itself talks plain http (a proxy or a test server).
func (c *Client) checkStorageURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("upload URL is invalid")
	}
	if u.Scheme == "https" || (u.Scheme == "http" && c.scheme == "http") {
		return nil
	}
	return fmt.Errorf("refusing to upload over %q, storage URLs must use https", u.Scheme)
}

// uploadFile runs Zotero's three-step upload for an existing attachment item.
func (c *Client) uploadFile(ctx context.Context, key string, f localFile) (unchanged bool, err error) {
	filePath := c.path("items", key, "file")
	form := func(v url.Values) request {
		b := []byte(v.Encode())
		return request{
			method: http.MethodPost, path: filePath, body: bytesBody(b), length: int64(len(b)),
			header: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}, "If-None-Match": {"*"}},
		}
	}

	var auth uploadAuth
	_, err = c.doJSON(ctx, form(url.Values{
		"md5": {f.md5}, "filename": {f.name}, "filesize": {strconv.FormatInt(f.size, 10)}, "mtime": {strconv.FormatInt(f.mtime, 10)},
	}), &auth)
	if err != nil {
		return false, fmt.Errorf("zotero: authorize upload: %w", err)
	}
	if auth.Exists == 1 {
		return true, nil
	}
	if auth.URL == "" || auth.UploadKey == "" {
		return false, fmt.Errorf("zotero: authorize upload: response has no upload URL")
	}
	// The local API answers with a path on itself, such as
	// /api/local/uploads/<key>; zotero.org with an absolute storage URL.
	target, err := c.resolveURL(auth.URL)
	if err == nil {
		err = c.checkStorageURL(target)
	}
	if err != nil {
		return false, fmt.Errorf("zotero: authorize upload: %w", err)
	}

	send := request{
		method: http.MethodPost, rawURL: target,
		// A 307 or 308 sends the file again, so every target gets the same check.
		checkRedirect: c.checkStorageURL,
		header:        http.Header{"Content-Type": {auth.ContentType}},
		length:        int64(len(auth.Prefix)) + f.size + int64(len(auth.Suffix)),
		body: func() (io.ReadCloser, error) {
			file, err := os.Open(f.path)
			if err != nil {
				return nil, err
			}
			r := io.MultiReader(strings.NewReader(auth.Prefix), file, strings.NewReader(auth.Suffix))
			return struct {
				io.Reader
				io.Closer
			}{r, file}, nil
		},
	}
	resp, err := c.do(ctx, send)
	if err != nil {
		return false, fmt.Errorf("zotero: send file to storage: %w", err)
	}
	_, _ = io.Copy(io.Discard, resp.body)
	resp.body.Close()

	if _, err := c.doJSON(ctx, form(url.Values{"upload": {auth.UploadKey}}), nil); err != nil {
		return false, fmt.Errorf("zotero: register upload: %w", err)
	}
	return false, nil
}
