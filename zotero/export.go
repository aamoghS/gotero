package zotero

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"

	"github.com/aamoghS/gotero/v3/internal/filestore"
)

const defaultExportConcurrency = 8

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

// Error names the item and the failure that stopped its export.
func (e ExportError) Error() string {
	return fmt.Sprintf("item %s (%s): %v", e.ItemKey, e.Name, e.Err)
}

// Unwrap returns the underlying export failure.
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
// parent. AllCollections returns a tree, so this ends.
func exportTargets(n *CollectionNode, parent string) []exportTarget {
	dir := filepath.Join(parent, filestore.SanitizeDirName(n.Data.Name))
	out := []exportTarget{{n.Key, dir}}
	for _, child := range n.Children {
		out = append(out, exportTargets(child, dir)...)
	}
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
