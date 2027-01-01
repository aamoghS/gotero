// Command gotero reads and exports Zotero libraries.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/aamoghS/gotero/v3/zotero"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

type command struct {
	usage   string
	summary string
	run     func(ctx context.Context, g *globals, args []string, out io.Writer) error
}

var commands = map[string]command{
	"export":      {"export [-output-dir DIR] [-concurrency N] <collection>", "download the PDFs of a top-level collection and its subcollections", exportCmd},
	"collections": {"collections", "print the collection tree", collectionsCmd},
	"items":       {"items [-q TEXT] [-tag TAG] [-type TYPE] [-limit N] [-all] [-format json|bibtex|ris]", "list or export items", itemsCmd},
	"tags":        {"tags", "list tags with their item counts", tagsCmd},
	"upload":      {"upload [-parent KEY] [-concurrency N] <file>...", "upload files as stored attachments", uploadCmd},
	"authorize":   {"authorize [-app NAME]", "ask Zotero desktop (10+) for a local API key that allows writes", authorizeCmd},
	"login":       {"login [-local]", "sign in once and remember the API key", loginCmd},
	"logout":      {"logout", "forget the saved API key and revoke it", logoutCmd},
	"publications": {"publications [sync [-orcid ID] [-url URL] [-author NAME] [-name NAME] [-dry-run] [-every DURATION]]",
		"list My Publications, or add your own papers to it", publicationsCmd},
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	g := newGlobals(stderr)
	top := g.flagSet("gotero")
	top.Usage = func() { usage(stderr, top) }
	if err := top.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	g.noteExplicit(top)
	if top.NArg() == 0 {
		top.Usage()
		return 2
	}
	name := top.Arg(0)
	cmd, ok := commands[name]
	if !ok {
		fmt.Fprintf(stderr, "gotero: unknown command %q\n\n", name)
		top.Usage()
		return 2
	}

	err := cmd.run(ctx, g, top.Args()[1:], stdout)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errParsed):
		return 2
	case errors.Is(err, errUsage):
		fmt.Fprintf(stderr, "usage: gotero %s\n", cmd.usage)
		return 2
	}
	fmt.Fprintln(stderr, "gotero:", visible(err.Error()))
	if errors.Is(err, zotero.ErrReadOnly) {
		fmt.Fprintln(stderr, "gotero: with Zotero 10+ open, run 'gotero login -local', or 'gotero authorize' and pass the key as -local-key or ZOTERO_LOCAL_KEY")
	}
	if errors.Is(err, zotero.ErrForbidden) && !g.local && g.apiKey == "" {
		fmt.Fprintln(stderr, "gotero: no API key was given; run 'gotero login', or set -api-key or ZOTERO_API_KEY")
	}
	return 1
}

func usage(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprintln(w, "usage: gotero [global flags] <command> [command flags] [args]")
	fmt.Fprintln(w, "\ncommands:")
	for _, n := range slices.Sorted(maps.Keys(commands)) {
		fmt.Fprintf(w, "  %-12s %s\n", n, commands[n].summary)
	}
	fmt.Fprintln(w, "\nglobal flags:")
	fs.PrintDefaults()
}

var (
	errUsage  = errors.New("usage")
	errParsed = errors.New("flags not parsed")
)

// globals are the flags every command shares. The API keys have no default
// in the flag set, so help output never prints them.
type globals struct {
	user, group       string
	userSet, groupSet bool
	apiKey, localKey  string
	local, debug      bool
	noSaved           bool // leave the saved settings alone
	stderr            io.Writer
}

func newGlobals(stderr io.Writer) *globals {
	return &globals{
		user: os.Getenv("ZOTERO_USER_ID"), group: os.Getenv("ZOTERO_GROUP_ID"),
		apiKey: os.Getenv("ZOTERO_API_KEY"), localKey: os.Getenv("ZOTERO_LOCAL_KEY"), stderr: stderr,
	}
}

// flagSet returns a flag set with the global flags registered. Defaults are
// the current values, so globals given before the command survive its parse.
func (g *globals) flagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(g.stderr)
	fs.StringVar(&g.user, "user", g.user, "user library ID (env ZOTERO_USER_ID)")
	fs.StringVar(&g.group, "group", g.group, "group library ID (env ZOTERO_GROUP_ID)")
	fs.Func("api-key", "API key (env ZOTERO_API_KEY)", func(s string) error { g.apiKey = s; return nil })
	fs.BoolVar(&g.local, "local", g.local, "use the Zotero desktop local API (read-only without -local-key)")
	fs.Func("local-key", "local API key from the authorize command; enables writes with -local (env ZOTERO_LOCAL_KEY)", func(s string) error { g.localKey = s; return nil })
	fs.BoolVar(&g.debug, "debug", g.debug, "log requests")
	return fs
}

// noteExplicit records which library flags were typed, so they win over the
// environment.
func (g *globals) noteExplicit(fs *flag.FlagSet) {
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "user":
			g.userSet = true
		case "group":
			g.groupSet = true
		case "local-key":
			// A typed -local-key means local mode; the environment
			// variable alone does not, so it cannot redirect a cloud command.
			g.local = true
		}
	})
}

// parse parses a command's flags and the global flags that follow the
// command name.
func (g *globals) parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errParsed
	}
	g.noteExplicit(fs)
	return nil
}

func resolveLibrary(user, group string, userSet, groupSet, local bool) (zotero.Library, error) {
	switch {
	case userSet && groupSet:
		return zotero.Library{}, errors.New("use either -user or -group, not both")
	case userSet:
		group = ""
	case groupSet:
		user = ""
	}
	switch {
	case user != "" && group != "":
		return zotero.Library{}, errors.New("both ZOTERO_USER_ID and ZOTERO_GROUP_ID are set; choose one with -user or -group")
	case group != "":
		return zotero.Library{Type: zotero.GroupLibrary, ID: group}, nil
	case user != "":
		return zotero.Library{Type: zotero.UserLibrary, ID: user}, nil
	case local:
		return zotero.Library{Type: zotero.UserLibrary, ID: "0"}, nil
	}
	return zotero.Library{}, errors.New("set -user or -group (or ZOTERO_USER_ID / ZOTERO_GROUP_ID), or run 'gotero login'")
}

func (g *globals) client(extra ...zotero.Option) (*zotero.Client, error) {
	if !g.noSaved {
		if err := g.useSaved(); err != nil {
			return nil, err
		}
	}
	lib, err := resolveLibrary(g.user, g.group, g.userSet, g.groupSet, g.local)
	if err != nil {
		return nil, err
	}
	level := slog.LevelInfo
	if g.debug {
		level = slog.LevelDebug
	}
	opts := []zotero.Option{zotero.WithLogger(slog.New(slog.NewTextHandler(g.stderr, &slog.HandlerOptions{Level: level})))}
	if g.local {
		opts = append(opts, zotero.WithLocalKey(g.localKey)) // read-only without a key
	}
	base := zoteroAPI
	if g.local {
		base = zoteroLocal
	}
	if base != "" {
		opts = append(opts, zotero.WithBaseURL(base))
	}
	return zotero.New(lib, g.apiKey, append(opts, extra...)...)
}
