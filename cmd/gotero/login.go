package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aamoghS/gotero/v3/internal/term"
	"github.com/aamoghS/gotero/v3/zotero"
)

// Tests replace these.
var (
	zoteroWeb             = "https://www.zotero.org"
	zoteroAPI             = "" // "" is the library's default
	zoteroLocal           = ""
	stdin       io.Reader = os.Stdin
	interactive           = func() bool { return term.IsTerminal(os.Stdin) }
	hideInput             = func() (func(), bool) { return term.HideEcho(os.Stdin) }
	openBrowser           = startBrowser
)

const userAgent = "gotero/3"

// webClient is for the requests to zotero.org that carry a credential the
// library does not handle. It follows no redirects.
var webClient = &http.Client{
	Timeout:       time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

const keysPage = "https://www.zotero.org/settings/keys"

// prompter asks questions on stderr and reads the answers from stdin.
type prompter struct {
	in  *bufio.Reader
	out io.Writer
}

func newPrompter(out io.Writer) *prompter { return &prompter{bufio.NewReader(stdin), out} }

// ask returns one line, without the white space around it. The end of input is
// an empty answer.
func (p *prompter) ask(ctx context.Context, question string) (string, error) {
	fmt.Fprint(p.out, question)
	type answer struct {
		line string
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		line, err := p.in.ReadString('\n')
		got <- answer{line, err}
	}()
	select {
	case a := <-got:
		if a.err != nil && !errors.Is(a.err, io.EOF) {
			return "", a.err
		}
		return strings.TrimSpace(a.line), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// yes asks a question whose default is no.
func (p *prompter) yes(ctx context.Context, question string) (bool, error) {
	answer, err := p.ask(ctx, question)
	return strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes"), err
}

// showPage prints an address and tries to open it.
func showPage(stderr io.Writer, what, page string) {
	fmt.Fprintf(stderr, "%s\n  %s\n", what, visible(page))
	if err := openBrowser(page); err != nil {
		fmt.Fprintln(stderr, "gotero: could not open a browser; open the address above yourself")
	}
}

func loginCmd(ctx context.Context, g *globals, args []string, out io.Writer) error {
	fs := g.flagSet("login")
	if err := g.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errUsage
	}
	// What would stop the save is reported before the user is asked for
	// anything. The file is read again afterwards, as signing in can take minutes.
	path, err := settingsPath()
	if err != nil {
		return err
	}
	before, err := loadSettings()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	// A key from a flag or the environment is never revoked.
	given := []string{g.apiKey, os.Getenv("ZOTERO_API_KEY")}
	ask := newPrompter(g.stderr)
	if g.local {
		return loginLocal(ctx, g, ask, out)
	}

	var key, userID, username string
	clientKey, clientSecret := oauthClient()
	if clientKey != "" {
		key, userID, username, err = oauthLogin(ctx, g.stderr, clientKey, clientSecret)
	} else {
		key, err = pasteKey(ctx, g.stderr, ask)
	}
	if err != nil {
		return err
	}
	ki, err := keyInfo(ctx, key)
	switch {
	case err == nil:
		userID, username = strconv.Itoa(ki.UserID), ki.Username
		if !ki.Access.User.Write {
			fmt.Fprintln(g.stderr, "note: this key cannot write, so upload and publications sync will fail")
		}
	case userID == "":
		if clientKey != "" && key != before.APIKey && !slices.Contains(given, key) {
			discard(ctx, g.stderr, key)
		}
		return fmt.Errorf("the key could not be checked: %w", err)
	}

	saved, err := loadSettings()
	replaced, replacedByOAuth := saved.APIKey, saved.OAuth
	if err == nil {
		if saved.UserID != "" && saved.UserID != userID {
			saved.ORCID, saved.URLs, saved.Author = "", nil, ""
		}
		if key != replaced {
			saved.APIKey, saved.OAuth = key, clientKey != ""
		}
		saved.UserID, saved.Username = userID, username
		err = saveSettings(saved)
	}
	if err != nil {
		if key != before.APIKey && key != replaced && !slices.Contains(given, key) {
			if clientKey == "" { // pasted, so another program may use it
				fmt.Fprintf(g.stderr, "note: the key was not saved but still works; delete it at %s if nothing uses it\n", keysPage)
			} else {
				discard(ctx, g.stderr, key)
			}
		}
		return err
	}
	fmt.Fprintf(out, "Signed in as %s.\n", visible(username))
	switch {
	case replaced == "" || replaced == key:
	case !replacedByOAuth || slices.Contains(given, replaced):
		fmt.Fprintf(g.stderr, "note: the key this one replaced still works; delete it at %s if nothing uses it\n", keysPage)
	case !revoked(ctx, replaced):
		fmt.Fprintf(g.stderr, "note: the key this one replaced was not revoked; delete it at %s\n", keysPage)
	}
	for _, name := range []string{"ZOTERO_API_KEY", "ZOTERO_USER_ID", "ZOTERO_GROUP_ID"} {
		if os.Getenv(name) != "" {
			fmt.Fprintf(g.stderr, "note: %s is set and is used instead of what was just saved\n", name)
		}
	}
	// The account just signed in, whatever the environment says.
	g.apiKey, g.user, g.group, g.userSet, g.groupSet, g.noSaved = key, userID, "", true, false, true
	offerPublications(ctx, g, ki.DisplayName, ask, out)
	return nil
}

var keyRE = regexp.MustCompile(`^[A-Za-z0-9]{1,128}$`)

// pasteKey is the sign-in without a registered OAuth client: the user makes a
// key on zotero.org and pastes it.
func pasteKey(ctx context.Context, stderr io.Writer, ask *prompter) (string, error) {
	showPage(stderr, "Create a key for gotero, then paste it here:", zoteroWeb+"/settings/keys/new?name=gotero&library_access=1&notes_access=1&write_access=1")
	restore, hidden := hideInput()
	defer restore()
	if !hidden {
		fmt.Fprintln(stderr, "note: this terminal cannot hide input, so the key will be visible as you paste it")
	}
	key, err := ask.ask(ctx, "API key: ")
	if hidden {
		fmt.Fprintln(stderr)
	}
	switch {
	case err != nil:
		return "", err
	case key == "":
		return "", errors.New("no key was entered")
	case !keyRE.MatchString(key):
		return "", errors.New("that is not a Zotero API key, which is letters and digits only")
	}
	return key, nil
}

// keyInfo asks zotero.org whose key it is.
func keyInfo(ctx context.Context, key string) (zotero.KeyInfo, error) {
	var opts []zotero.Option
	if zoteroAPI != "" {
		opts = append(opts, zotero.WithBaseURL(zoteroAPI))
	}
	c, err := zotero.New(zotero.Library{Type: zotero.UserLibrary, ID: "0"}, key, opts...)
	if err != nil {
		return zotero.KeyInfo{}, err
	}
	ki, err := c.KeyInfo(ctx, "")
	if err == nil && ki.UserID <= 0 {
		err = errors.New("zotero.org did not say whose key it is")
	}
	return ki, err
}

// loginLocal saves the key Zotero desktop gives out, if it is a lasting one.
func loginLocal(ctx context.Context, g *globals, ask *prompter, out io.Writer) error {
	g.localKey, g.noSaved = "", true
	c, err := g.client()
	if err != nil {
		return err
	}
	fmt.Fprintln(g.stderr, "waiting for the answer in Zotero's permission dialog...")
	k, err := c.AuthorizeLocal(ctx, "gotero")
	if err != nil {
		return err
	}
	if !k.Remember {
		return errors.New("Zotero gave a single-use key, which is not worth saving; run 'gotero login -local' again and choose Always Allow")
	}
	saved, err := loadSettings()
	if err == nil {
		saved.LocalKey = k.Key
		err = saveSettings(saved)
	}
	if err != nil {
		// gotero cannot revoke a local key itself.
		fmt.Fprintln(g.stderr, "note: the new key was not saved but still works; to revoke it, remove gotero in Zotero's settings")
		return err
	}
	fmt.Fprintln(out, "Saved the local API key. -local commands can now write.")
	g.localKey = k.Key
	offerPublications(ctx, g, "", ask, out)
	return nil
}

func logoutCmd(ctx context.Context, g *globals, args []string, out io.Writer) error {
	fset := g.flagSet("logout")
	if err := g.parse(fset, args); err != nil {
		return err
	}
	if fset.NArg() != 0 {
		return errUsage
	}
	saved, err := loadSettings()
	if err != nil {
		path, pathErr := settingsPath()
		if pathErr != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		fmt.Fprintf(out, "The settings file was damaged and is deleted. If you had signed in, delete the key at %s\n", keysPage)
		return nil
	}
	if saved.APIKey == "" && saved.LocalKey == "" {
		// A sync with a key from the environment saves its sources too.
		if saved.ORCID != "" || len(saved.URLs) > 0 {
			if err := saveSettings(settings{Known: saved.Known}); err != nil {
				return err
			}
		}
		fmt.Fprintln(out, "not signed in")
		return nil
	}
	// What was published stays remembered: it is filed by account.
	if err := saveSettings(settings{Known: saved.Known}); err != nil {
		return err
	}
	if saved.LocalKey != "" {
		fmt.Fprintln(g.stderr, "note: the local key is deleted here; to revoke it, remove gotero in Zotero's settings")
	}
	if saved.APIKey != "" {
		switch status, err := revoke(ctx, saved.APIKey); {
		case err != nil:
			return fmt.Errorf("signed out here, but the key was not revoked: %w; delete it at %s", err, keysPage)
		case status == http.StatusForbidden:
			fmt.Fprintf(g.stderr, "note: zotero.org no longer accepts the key, so it was likely deleted already (%s)\n", keysPage)
		case status != http.StatusNoContent && status != http.StatusOK:
			return fmt.Errorf("signed out here, but the key was not revoked: zotero.org answered %d %s; delete it at %s", status, http.StatusText(status), keysPage)
		}
	}
	fmt.Fprintln(out, "Signed out.")
	return nil
}

// discard revokes a key that gotero made and will not keep, or says where to
// delete it.
func discard(ctx context.Context, stderr io.Writer, key string) {
	if revoked(ctx, key) {
		fmt.Fprintln(stderr, "note: the new key was not kept, so it is revoked")
		return
	}
	fmt.Fprintf(stderr, "note: the new key was not kept and could not be revoked; delete it at %s\n", keysPage)
}

// revoked revokes a key that is not kept, and reports whether zotero.org did.
// An interrupt does not stop it.
func revoked(ctx context.Context, key string) bool {
	status, err := revoke(context.WithoutCancel(ctx), key)
	return err == nil && (status == http.StatusNoContent || status == http.StatusOK)
}

// revoke deletes key on zotero.org and returns the status it answered.
func revoke(ctx context.Context, key string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, cmp.Or(zoteroAPI, "https://api.zotero.org")+"/keys/current", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Zotero-API-Key", key)
	req.Header.Set("Zotero-API-Version", "3")
	req.Header.Set("User-Agent", userAgent)
	resp, err := webClient.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}
