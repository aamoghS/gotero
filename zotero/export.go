package gotero

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/aamoghS/gotero/v3/internal/filestore"
)

const defaultExportConcurrency = 8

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
	p = filepath.Join(f.Dir(), cl.Name)
	if cl.Action == filestore.PlaceSkip {
		if cl.Adopted {
			c.saveManifest(f)
		}
		return p, true, nil
	}
	if err := c.fetchTo(ctx, f, cl.Name, att.Key, sum); err != nil {
		f.Release(cl.Name, cl.Action)
		return "", false, err
	}
	if err := f.Commit(att.Key, cl.Name, sum); err != nil {
		c.log.Warn("zotero: could not update the manifest", "folder", f.Dir(), "error", err)
	}
	return p, false, nil
}

func (c *Client) saveManifest(f *filestore.Folder) {
	if err := f.Save(); err != nil {
		c.log.Warn("zotero: could not update the manifest", "folder", f.Dir(), "error", err)
	}
}

// fetchTo downloads the stored file of key into the folder as name. See
// filestore.Folder.WriteFile for what a failure leaves behind.
func (c *Client) fetchTo(ctx context.Context, f *filestore.Folder, name, key, wantSum string) error {
	rc, err := c.File(ctx, key)
	if err != nil {
		return err
	}
	defer rc.Close()
	return f.WriteFile(name, rc, wantSum)
}

// ExportOptions tunes ExportCollection.
type ExportOptions struct {
	// Concurrency is the number of items processed at once, each fetching its
	// children and downloading its PDFs. Zero means 8.
	Concurrency int
}

// ExportError is one item the export could not finish.
type ExportError struct {
	ItemKey string
	Name    string
	Err     error
}

func (e ExportError) Error() string {
	return fmt.Sprintf("item %s (%s): %v", e.ItemKey, e.Name, e.Err)
}

func (e ExportError) Unwrap() error { return e.Err }

// ExportReport counts what an export did. Skipped covers PDFs without a stored
// file (linked files and URLs) and files already present with the same
// checksum. Errors holds one entry per failure.
type ExportReport struct {
	Downloaded int
	Skipped    int
	Failed     int
	Files      []string
	Errors     []ExportError
}

type exporter struct {
	c  *Client
	st *filestore.Store

	mu       sync.Mutex
	rep      ExportReport
	listErrs []error
}

type exportJob struct {
	dir  string // folder relative to the output directory
	item Item
}

// exportTarget is one collection and the folder it is exported into.
type exportTarget struct{ key, dir string }

// exportTargets lists n and every collection below it with its folder under
// parent. Each node is visited once, so a malformed tree cannot recurse forever.
func exportTargets(n *CollectionNode, parent string) []exportTarget {
	var out []exportTarget
	seen := map[*CollectionNode]bool{}
	var walk func(n *CollectionNode, parent string)
	walk = func(n *CollectionNode, parent string) {
		if seen[n] {
			return
		}
		seen[n] = true
		dir := filepath.Join(parent, filestore.SanitizeDirName(n.Data.Name))
		out = append(out, exportTarget{n.Key, dir})
		for _, child := range n.Children {
			walk(child, dir)
		}
	}
	walk(n, parent)
	return out
}

// ExportCollection downloads every stored PDF in the top-level collection
// called name into outDir, mirroring its subcollections as folders. Failures
// of single items are reported in ExportReport and do not stop the export.
// The returned error is non-nil when the export could not run to the end:
// the collection was not found, a listing failed (the rest is still
// exported), or ctx was cancelled.
//
// Every file is written through an os.Root on outDir, so nothing lands outside
// it. A folder's .gotero.json file records which attachment each file holds,
// so exporting again replaces a file whose attachment changed instead of
// adding "name (2).pdf" next to it.
func (c *Client) ExportCollection(ctx context.Context, name, outDir string, opts ExportOptions) (ExportReport, error) {
	roots, err := c.AllCollections(ctx, "")
	if err != nil {
		return ExportReport{}, fmt.Errorf("zotero: list collections: %w", err)
	}
	i := slices.IndexFunc(roots, func(n *CollectionNode) bool { return n.Data.Name == name })
	if i < 0 {
		return ExportReport{}, fmt.Errorf("%w: top-level collection %q", ErrNotFound, name)
	}

	st, err := filestore.OpenStore(outDir)
	if err != nil {
		return ExportReport{}, err
	}
	defer st.Close()
	targets := exportTargets(roots[i], "")
	for _, t := range targets {
		if err := st.Mkdir(t.dir); err != nil {
			return ExportReport{}, err
		}
	}

	ex := &exporter{c: c, st: st}
	jobs := make(chan exportJob)
	var wg sync.WaitGroup
	for range max(cmp.Or(opts.Concurrency, defaultExportConcurrency), 1) {
		wg.Go(func() {
			for j := range jobs {
				ex.process(ctx, j)
			}
		})
	}

produce:
	for _, t := range targets {
		for item, err := range c.CollectionItemsTop(t.key, nil).All(ctx) {
			if err != nil {
				ex.listFailed(ctx, fmt.Errorf("zotero: list items of collection %s (folder %q): %w", t.key, t.dir, err))
				break
			}
			select {
			case jobs <- exportJob{t.dir, item}:
			case <-ctx.Done():
				break produce
			}
		}
	}
	close(jobs)
	wg.Wait()

	slices.Sort(ex.rep.Files)
	if len(ex.listErrs) == 0 {
		return ex.rep, ctx.Err()
	}
	return ex.rep, errors.Join(append(ex.listErrs, ctx.Err())...)
}

func (e *exporter) process(ctx context.Context, j exportJob) {
	if ctx.Err() != nil {
		return
	}
	var atts []Item
	switch {
	case j.item.Data.ItemType == "attachment":
		atts = append(atts, j.item)
	case j.item.Meta.NumChildren > 0:
		for child, err := range e.c.Children(j.item.Key, nil).All(ctx) {
			if err != nil {
				e.listFailed(ctx, fmt.Errorf("zotero: list children of item %s: %w", j.item.Key, err))
				return
			}
			if child.Data.ItemType == "attachment" {
				atts = append(atts, child)
			}
		}
	}
	for _, a := range atts {
		e.attachment(ctx, j.dir, a)
	}
}

func (e *exporter) attachment(ctx context.Context, dir string, a Item) {
	if a.Data.ContentType != "application/pdf" {
		return
	}
	if !hasStoredFile(a.Data) {
		e.c.log.Debug("zotero export: no stored file, skipping", "item", a.Key, "linkMode", a.Data.LinkMode)
		e.count(func(r *ExportReport) { r.Skipped++ })
		return
	}
	p, skipped, err := e.c.download(ctx, e.st, dir, a)
	switch {
	case err != nil:
		e.fail(ctx, a.Key, cmp.Or(a.Data.Filename, a.Data.Title), err)
	case skipped:
		e.c.log.Debug("zotero export: already present", "file", p)
		e.count(func(r *ExportReport) { r.Skipped++ })
	default:
		e.c.log.Info("downloaded", "file", p)
		e.count(func(r *ExportReport) {
			r.Downloaded++
			r.Files = append(r.Files, p)
		})
	}
}

func (e *exporter) count(f func(*ExportReport)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f(&e.rep)
}

func (e *exporter) fail(ctx context.Context, key, name string, err error) {
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return
	}
	e.c.log.Warn("zotero export: failed", "item", key, "error", err)
	e.count(func(r *ExportReport) {
		r.Failed++
		r.Errors = append(r.Errors, ExportError{ItemKey: key, Name: name, Err: err})
	})
}

// listFailed records a listing that failed. The export carries on with the
// rest, and ExportCollection returns the error.
func (e *exporter) listFailed(ctx context.Context, err error) {
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return
	}
	e.c.log.Warn("zotero export: listing failed", "error", err)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.listErrs = append(e.listErrs, err)
}
