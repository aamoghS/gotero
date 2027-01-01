package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/aamoghS/gotero/v3/internal/papers"
	"github.com/aamoghS/gotero/v3/internal/retry"
	"github.com/aamoghS/gotero/v3/zotero"
)

// wait pauses between the runs of -every. Tests replace it.
var wait = retry.Sleep

var errPapersFailed = errors.New("publications failed")

func publicationsCmd(ctx context.Context, g *globals, args []string, out io.Writer) error {
	fs := g.flagSet("publications")
	if err := g.parse(fs, args); err != nil {
		return err
	}
	switch {
	case fs.NArg() == 0:
		return listPublications(ctx, g, out)
	case fs.Arg(0) == "sync":
		return syncCmd(ctx, g, fs.Args()[1:], out)
	}
	return errUsage
}

func listPublications(ctx context.Context, g *globals, out io.Writer) error {
	c, err := g.client()
	if err != nil {
		return err
	}
	for it, err := range c.Publications(nil).All(ctx) {
		if err != nil {
			return err
		}
		if d := it.Data; d.ParentItem == "" {
			fmt.Fprintf(out, "%s\t%s\t%s\n", visible(d.Title), papers.Year(cmp.Or(it.Meta.ParsedDate, d.Date)), visible(d.Field("DOI")))
		}
	}
	return nil
}

func syncCmd(ctx context.Context, g *globals, args []string, out io.Writer) error {
	var o zotero.PublicationOptions
	fs := g.flagSet("publications sync")
	fs.StringVar(&o.ORCID, "orcid", "", "your ORCID iD, such as 0000-0002-1825-0097")
	fs.Func("url", "a web page that lists your papers (repeatable; needs -author)", func(s string) error { o.URLs = append(o.URLs, s); return nil })
	fs.StringVar(&o.Author, "author", "", "your family name; a paper from a page is added only if it is on it")
	name := fs.String("name", "", `your name as "Given Family", to search ORCID for your iD`)
	fs.BoolVar(&o.DryRun, "dry-run", false, "print what would change and write nothing")
	every := fs.Duration("every", 0, "keep running and sync at this interval, 1h or longer")
	if err := g.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errUsage
	}
	if err := checkSources(&o, *name, *every); err != nil {
		return err
	}
	c, err := g.client()
	if err != nil {
		return err
	}
	if o.ORCID == "" && len(o.URLs) == 0 && *name == "" {
		saved, err := settingsFor(ctx, c)
		if err != nil {
			return err
		}
		o.ORCID, o.URLs, o.Author = saved.ORCID, saved.URLs, cmp.Or(o.Author, saved.Author)
	}
	switch {
	case o.ORCID == "" && len(o.URLs) == 0:
		if !interactive() || *every != 0 {
			return errors.New("no source to sync from: give -orcid (your iD is at https://orcid.org) or -url")
		}
		if *name == "" && !g.local {
			// Without -name the account's own name is searched for.
			if ki, err := c.KeyInfo(ctx, ""); err == nil {
				*name = ki.DisplayName
			}
		}
		return findAndSync(ctx, g, c, o, *name, newPrompter(g.stderr), out)
	case *every != 0:
		return syncEvery(ctx, g, c, o, *every, out)
	}
	return syncOnce(ctx, g, c, o, out)
}

// settingsFor loads the settings, without the publication sources unless they
// were saved for c's library.
func settingsFor(ctx context.Context, c *zotero.Client) (settings, error) {
	s, err := loadSettings()
	if err != nil || s.ORCID == "" && len(s.URLs) == 0 {
		return s, err
	}
	library, err := c.PublicationLibrary(ctx)
	if err != nil {
		return s, err
	}
	if s.Library != library {
		s.ORCID, s.URLs, s.Author = "", nil, ""
	}
	return s, nil
}

// checkSources refuses bad flags before anything is requested.
func checkSources(o *zotero.PublicationOptions, name string, every time.Duration) error {
	if o.ORCID != "" {
		id, err := papers.ParseORCID(o.ORCID)
		if err != nil {
			return err
		}
		o.ORCID = id
	}
	for _, u := range o.URLs {
		if _, err := papers.CheckURL(u); err != nil {
			return err
		}
	}
	switch {
	case len(o.URLs) > 0 && papers.Fold(o.Author) == "":
		return errors.New(`-url needs -author "Family name", so that other people's papers are left out`)
	case name != "" && (o.ORCID != "" || len(o.URLs) > 0):
		return errors.New("-name searches for your ORCID iD; leave it out with -orcid or -url")
	case every != 0 && every < time.Hour:
		return errors.New("-every must be 1h or longer")
	}
	return nil
}

// syncOnce runs one sync, prints what it did and, unless it is a dry run,
// saves what the next run needs.
func syncOnce(ctx context.Context, g *globals, c *zotero.Client, o zotero.PublicationOptions, out io.Writer) error {
	saved, err := loadSettings()
	if err != nil {
		return err
	}
	o.Known = saved.Known
	rep, err := c.SyncPublications(ctx, o)
	// With an error and an empty report nothing was compared, so there are no
	// totals to give.
	if err == nil || len(rep.Added)+len(rep.Marked)+len(rep.Present)+len(rep.Skipped)+len(rep.Failed) > 0 {
		printReport(out, g.stderr, rep, o.DryRun)
	}
	if !o.DryRun {
		// Read again: a logout or another sync may have written meanwhile.
		saved, loadErr := loadSettings()
		if loadErr != nil {
			return errors.Join(err, loadErr)
		}
		for _, k := range rep.Known {
			if !slices.Contains(saved.Known, k) {
				saved.Known = append(saved.Known, k)
			}
		}
		// The sources are remembered, for this library, once they have worked.
		if err == nil {
			// The run that just worked has asked for the server ID already.
			saved.Library, _ = c.PublicationLibrary(ctx)
			saved.ORCID, saved.URLs, saved.Author = o.ORCID, o.URLs, o.Author
		}
		if saveErr := saveSettings(saved); saveErr != nil {
			return errors.Join(err, saveErr)
		}
	}
	if err == nil && len(rep.Failed) > 0 {
		err = fmt.Errorf("%w: %d", errPapersFailed, len(rep.Failed))
	}
	return err
}

// syncEvery syncs until it is interrupted. What fails is tried again next
// time, except a refused key or library, which waiting does not mend.
func syncEvery(ctx context.Context, g *globals, c *zotero.Client, o zotero.PublicationOptions, every time.Duration, out io.Writer) error {
	for {
		err := syncOnce(ctx, g, c, o, out)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, zotero.ErrUnauthorized), errors.Is(err, zotero.ErrForbidden), errors.Is(err, zotero.ErrReadOnly), errors.Is(err, zotero.ErrNotUserLib):
			return err
		case err != nil:
			fmt.Fprintf(g.stderr, "gotero: %s (will try again in %s)\n", visible(err.Error()), every)
		}
		if wait(ctx, every) != nil {
			return nil
		}
	}
}

func printReport(out, stderr io.Writer, rep zotero.PublicationReport, dryRun bool) {
	added, marked := "added", "marked"
	if dryRun {
		added, marked = "would add", "would mark"
	}
	list := func(w io.Writer, what string, ps []zotero.Publication) {
		for _, p := range ps {
			line := what + ": " + p.Title
			by := p.Year
			if p.Author != "" {
				by = strings.TrimSuffix(p.Author+", "+p.Year, ", ")
			}
			if by != "" {
				line += " (" + by + ")"
			}
			switch {
			case p.Err != nil:
				line += ": " + p.Err.Error()
			case p.Reason != "":
				line += ": " + p.Reason
			}
			fmt.Fprintln(w, visible(line))
		}
	}
	list(out, added, rep.Added)
	list(out, marked, rep.Marked)
	list(out, "already there", rep.Present)
	list(out, "skipped", rep.Skipped)
	list(stderr, "failed", rep.Failed)
	fmt.Fprintf(out, "%s %d, %s %d, already there %d, skipped %d, failed %d\n",
		added, len(rep.Added), marked, len(rep.Marked), len(rep.Present), len(rep.Skipped), len(rep.Failed))
}

// findAndSync asks which ORCID record is the user's, shows what it would add,
// and writes once the user agrees.
func findAndSync(ctx context.Context, g *globals, c *zotero.Client, o zotero.PublicationOptions, name string, ask *prompter, out io.Writer) error {
	id, err := pickORCID(ctx, g.stderr, ask, name)
	if err != nil {
		return err
	}
	if id == "" {
		fmt.Fprintln(g.stderr, "nothing written")
		return nil
	}
	o.ORCID = id
	preview := o
	preview.DryRun = true
	err = syncOnce(ctx, g, c, preview, out)
	if o.DryRun || (err != nil && !errors.Is(err, errPapersFailed)) {
		return err
	}
	yes, err := ask.yes(ctx, "Use this ORCID iD and add these papers to My Publications, which is public? [y/N] ")
	if err != nil {
		return err
	}
	if !yes {
		fmt.Fprintln(g.stderr, "nothing written")
		return nil
	}
	return syncOnce(ctx, g, c, o, out)
}

// pickORCID lists the ORCID records under a name and returns the one the user
// chooses, or "". Names are shared, so nothing is ever chosen for them.
func pickORCID(ctx context.Context, stderr io.Writer, ask *prompter, name string) (string, error) {
	given, family, ok := splitName(name)
	if !ok {
		line, err := ask.ask(ctx, `Your name as "Given Family", to find your papers on ORCID (Enter to skip): `)
		if err != nil || line == "" {
			return "", err
		}
		if given, family, ok = splitName(line); !ok {
			return "", errors.New("a given name and a family name are needed")
		}
	}
	authors, err := papers.SearchAuthors(ctx, given, family)
	if err != nil {
		return "", err
	}
	if len(authors) == 0 {
		fmt.Fprintf(stderr, "no ORCID record found for %s; if you have an iD, run 'gotero publications sync -orcid YOUR-ID'\n", visible(given+" "+family))
		return "", nil
	}
	fmt.Fprintln(stderr, "ORCID records under that name:")
	for i, a := range authors {
		line := fmt.Sprintf("%d) %s, %s", i+1, a.Name, a.ID)
		if len(a.Institutions) > 0 {
			line += ", " + strings.Join(a.Institutions, "; ")
		}
		fmt.Fprintln(stderr, visible(line))
	}
	fmt.Fprintln(stderr, "0) none of these")
	choice, err := ask.ask(ctx, "Which one is you? (Enter to skip): ")
	if err != nil {
		return "", err
	}
	if n, err := strconv.Atoi(choice); err == nil && n >= 1 && n <= len(authors) {
		return authors[n-1].ID, nil
	}
	return "", nil
}

// splitName reads "Given Family" or "Family, Given". A single word, or a name
// with digits, looks like a username and is refused.
func splitName(name string) (given, family string, ok bool) {
	if last, first, comma := strings.Cut(name, ","); comma {
		if words := strings.Fields(first); len(words) > 0 {
			given, family = words[0], strings.TrimSpace(last)
		}
	} else if words := strings.Fields(name); len(words) > 1 {
		given, family = words[0], words[len(words)-1]
	}
	return given, family, given != "" && family != "" && !strings.ContainsFunc(name, unicode.IsDigit)
}

// offerPublications is the question login ends with. It never fails a login.
func offerPublications(ctx context.Context, g *globals, displayName string, ask *prompter, out io.Writer) {
	if !interactive() {
		return
	}
	c, err := g.client()
	var saved settings
	if err == nil {
		saved, err = settingsFor(ctx, c)
	}
	if err == nil && saved.ORCID == "" && len(saved.URLs) == 0 {
		search := true
		// The account's name goes to ORCID only once the user agrees. Without
		// one, findAndSync asks for a name, and typing it is the agreement.
		if given, family, ok := splitName(displayName); ok {
			search, err = ask.yes(ctx, visible(fmt.Sprintf(`Search ORCID for "%s %s" to find your papers? [y/N] `, given, family)))
		}
		if search && err == nil {
			err = findAndSync(ctx, g, c, zotero.PublicationOptions{}, displayName, ask, out)
		}
	}
	if err != nil && ctx.Err() == nil {
		fmt.Fprintf(g.stderr, "note: signed in, but your publications were not synced: %s\n", visible(err.Error()))
		fmt.Fprintln(g.stderr, "run 'gotero publications sync' to try again")
	}
}
