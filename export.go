package gotero

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

const defaultExportConcurrency = 8

// File streams the stored file of an attachment item. The caller must close
// the reader.
func (c *Client) File(ctx context.Context, key string) (io.ReadCloser, error) {
	resp, err := c.do(ctx, request{method: http.MethodGet, path: c.path("items", key, "file")})
	if err != nil {
		return nil, err
	}
	return resp.body, nil
}

// Dump saves the stored file of an attachment item into dir and returns its
// path. The name comes from the item, made safe for the filesystem, and an
// existing different file is never overwritten. If a file with the same
// checksum is already there, nothing is downloaded and that path is returned.
func (c *Client) Dump(ctx context.Context, key, dir string) (string, error) {
	att, err := c.Item(ctx, key, nil)
	if err != nil {
		return "", err
	}
	if !hasStoredFile(att.Data) {
		return "", fmt.Errorf("%w: item %s is a %s attachment", ErrNoStoredFile, key, cmp.Or(att.Data.LinkMode, att.Data.ItemType))
	}
	p, _, err := c.download(ctx, newFileNamer(), dir, att)
	return p, err
}

func hasStoredFile(d ItemData) bool {
	return d.ItemType == "attachment" && (d.LinkMode == "imported_file" || d.LinkMode == "imported_url")
}

// download writes att's file into dir under a safe, unused name. The bytes
// land in a temp file that is renamed into place only once complete, so a
// failure leaves nothing behind.
func (c *Client) download(ctx context.Context, namer *fileNamer, dir string, att Item) (p string, skipped bool, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", false, err
	}
	name := sanitizeFilename(cmp.Or(att.Data.Filename, att.Data.Title, att.Key), att.Key)
	p, skip := namer.claim(dir, name, att.Data.MD5)
	if skip {
		return p, true, nil
	}
	if err := c.fetchTo(ctx, att.Key, p); err != nil {
		namer.release(p)
		return "", false, err
	}
	return p, false, nil
}

func (c *Client) fetchTo(ctx context.Context, key, dest string) (err error) {
	rc, err := c.File(ctx, key)
	if err != nil {
		return err
	}
	defer rc.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dest), ".gotero-*.part")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if _, err := io.Copy(tmp, rc); err != nil {
		return fmt.Errorf("zotero: download %s: %w", filepath.Base(dest), err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return err
	}
	committed = true
	return nil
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
	c     *Client
	namer *fileNamer
	mu    sync.Mutex
	rep   ExportReport
}

type exportJob struct {
	dir  string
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
		dir := filepath.Join(parent, sanitizeDirName(n.Data.Name))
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
// of single items are reported in ExportReport and do not stop the export;
// the returned error is non-nil only when the export could not run to the end
// (collection not found, a listing failed, or ctx was cancelled).
func (c *Client) ExportCollection(ctx context.Context, name, outDir string, opts ExportOptions) (ExportReport, error) {
	roots, err := c.AllCollections(ctx, "")
	if err != nil {
		return ExportReport{}, fmt.Errorf("zotero: list collections: %w", err)
	}
	i := slices.IndexFunc(roots, func(n *CollectionNode) bool { return n.Data.Name == name })
	if i < 0 {
		return ExportReport{}, fmt.Errorf("%w: top-level collection %q", ErrNotFound, name)
	}

	targets := exportTargets(roots[i], outDir)
	for _, t := range targets {
		if err := os.MkdirAll(t.dir, 0o755); err != nil {
			return ExportReport{}, err
		}
	}

	ex := &exporter{c: c, namer: newFileNamer()}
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
				ex.fail(ctx, t.key, t.dir, err)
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
	return ex.rep, ctx.Err()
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
				e.fail(ctx, j.item.Key, j.item.Data.Title, err)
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
	p, skipped, err := e.c.download(ctx, e.namer, dir, a)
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
