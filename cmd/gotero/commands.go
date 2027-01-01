package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/aamoghS/gotero/v3/zotero"
)

func exportCmd(ctx context.Context, g *globals, args []string, out io.Writer) error {
	fs := g.flagSet("export")
	dir := fs.String("output-dir", ".", "directory to save exported PDFs")
	concurrency := fs.Int("concurrency", 0, "items processed at once (default 8)")
	if err := g.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errUsage
	}
	c, err := g.client()
	if err != nil {
		return err
	}
	rep, err := c.ExportCollection(ctx, fs.Arg(0), *dir, zotero.ExportOptions{Concurrency: *concurrency})
	fmt.Fprintf(out, "downloaded %d, skipped %d, failed %d\n", rep.Downloaded, rep.Skipped, rep.Failed)
	for _, e := range rep.Errors {
		fmt.Fprintln(g.stderr, "failed:", visible(e.Error()))
	}
	if err != nil {
		return err
	}
	if rep.Failed > 0 {
		return fmt.Errorf("%d downloads failed", rep.Failed)
	}
	return nil
}

func collectionsCmd(ctx context.Context, g *globals, args []string, out io.Writer) error {
	fs := g.flagSet("collections")
	if err := g.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errUsage
	}
	c, err := g.client()
	if err != nil {
		return err
	}
	tree, err := c.AllCollections(ctx, "")
	if err != nil {
		return err
	}
	printTree(out, tree, 0)
	return nil
}

func printTree(out io.Writer, nodes []*zotero.CollectionNode, depth int) {
	seen := map[*zotero.CollectionNode]bool{}
	var walk func(nodes []*zotero.CollectionNode, depth int)
	walk = func(nodes []*zotero.CollectionNode, depth int) {
		for _, n := range nodes {
			if seen[n] {
				continue
			}
			seen[n] = true
			fmt.Fprintf(out, "%s%s  %s  (%d items)\n", strings.Repeat("  ", depth), visible(n.Data.Name), visible(n.Key), n.Meta.NumItems)
			walk(n.Children, depth+1)
		}
	}
	walk(nodes, depth)
}

func itemsCmd(ctx context.Context, g *globals, args []string, out io.Writer) error {
	fs := g.flagSet("items")
	q := fs.String("q", "", "search text")
	var tags []string
	fs.Func("tag", "only items with this tag (repeat to require several)", func(s string) error {
		tags = append(tags, s)
		return nil
	})
	itemType := fs.String("type", "", "only this item type, such as book")
	limit := fs.Int("limit", 0, "items per page")
	all := fs.Bool("all", false, "fetch every page")
	format := fs.String("format", "json", "json, bibtex or ris")
	if err := g.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 || (*format != "json" && *format != "bibtex" && *format != "ris") {
		return errUsage
	}
	c, err := g.client()
	if err != nil {
		return err
	}
	list := c.Items(&zotero.Params{Q: *q, Tag: tags, ItemType: *itemType, Limit: *limit})

	if *format != "json" {
		if !*all {
			body, err := list.Format(ctx, *format)
			if err != nil {
				return err
			}
			_, err = out.Write(body)
			return err
		}
		for body, err := range list.FormatAll(ctx, *format) {
			if err != nil {
				return err
			}
			if _, err := out.Write(body); err != nil {
				return err
			}
		}
		return nil
	}

	items := []zotero.Item{}
	if *all {
		if items, err = list.Collect(ctx); err != nil {
			return err
		}
	} else {
		page, err := list.Page(ctx)
		if err != nil {
			return err
		}
		items = page.Items
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(append([]zotero.Item{}, items...))
}

func tagsCmd(ctx context.Context, g *globals, args []string, out io.Writer) error {
	fs := g.flagSet("tags")
	if err := g.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errUsage
	}
	c, err := g.client()
	if err != nil {
		return err
	}
	for tag, err := range c.Tags(nil).All(ctx) {
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s\t%d\n", visible(tag.Tag), tag.Meta.NumItems)
	}
	return nil
}

func uploadCmd(ctx context.Context, g *globals, args []string, out io.Writer) error {
	fs := g.flagSet("upload")
	parent := fs.String("parent", "", "key of the item to attach the files to")
	concurrency := fs.Int("concurrency", 0, "files transferred at once (default 4)")
	if err := g.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errUsage
	}
	var opts []zotero.Option
	if *concurrency > 0 {
		opts = append(opts, zotero.WithConcurrency(*concurrency))
	}
	c, err := g.client(opts...)
	if err != nil {
		return err
	}
	res, err := c.UploadAttachments(ctx, fs.Args(), *parent)
	for _, f := range res.Success {
		fmt.Fprintf(out, "uploaded   %s  %s\n", visible(f.Path), visible(f.Key))
	}
	for _, f := range res.Unchanged {
		fmt.Fprintf(out, "unchanged  %s  %s\n", visible(f.Path), visible(f.Key))
	}
	for _, f := range res.Failure {
		fmt.Fprintf(g.stderr, "failed     %s: %s\n", visible(f.Path), visible(f.Err.Error()))
	}
	if err != nil {
		return err
	}
	if len(res.Failure) > 0 {
		return fmt.Errorf("%d of %d files failed", len(res.Failure), fs.NArg())
	}
	return nil
}

func authorizeCmd(ctx context.Context, g *globals, args []string, out io.Writer) error {
	fs := g.flagSet("authorize")
	app := fs.String("app", "gotero", "app name Zotero shows in its permission dialog")
	if err := g.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errUsage
	}
	// AuthorizeLocal never sends a key; clearing it also keeps the client
	// read-only, as the authorize request is its only write.
	g.local, g.localKey = true, ""
	c, err := g.client()
	if err != nil {
		return err
	}
	fmt.Fprintln(g.stderr, "waiting for the answer in Zotero's permission dialog...")
	k, err := c.AuthorizeLocal(ctx, *app)
	if err != nil {
		return err
	}
	if !k.Remember {
		fmt.Fprintln(g.stderr, "note: this key is single-use; choose Always Allow for a key that lasts")
	}
	fmt.Fprintln(out, visible(k.Key))
	return nil
}
