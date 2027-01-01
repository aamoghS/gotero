package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

const signedIn = `{"apiKey":"` + savedKey + `","userID":"42","username":"jane"}`

func TestPublicationsList(t *testing.T) {
	writeConfig(t, useConfig(t), signedIn)
	z := serveZotero(t)
	z.publications = []any{
		map[string]any{"key": "AAAA1111", "data": map[string]any{"itemType": "journalArticle", "title": "Waves\t" + evil, "date": "2 May 2021", "DOI": "10.1000/w"}},
		map[string]any{"key": "BBBB2222", "data": map[string]any{"itemType": "attachment", "title": "PDF", "parentItem": "AAAA1111"}},
	}
	code, out, errs := runCLI(t, "publications")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	assertTerminalSafe(t, "list", out)
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 1 || !strings.HasPrefix(lines[0], `Waves\x09`) || !strings.HasSuffix(lines[0], "\t2021\t10.1000/w") {
		t.Errorf("printed %q", out)
	}
}

func TestPublicationsSyncSavesTheSource(t *testing.T) {
	path := useConfig(t)
	writeConfig(t, path, signedIn)
	z := serveZotero(t)
	serveSources(t, "First "+evil)

	code, out, errs := runCLI(t, "publications", "sync", "-orcid", "https://orcid.org/"+testORCID, "-dry-run")
	if code != 0 || !strings.Contains(out, "would add: First") || !strings.Contains(out, "would add 1") {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	assertTerminalSafe(t, "dry run", out+errs)
	if b, _ := os.ReadFile(path); string(b) != signedIn || len(z.writtenTitles()) != 0 {
		t.Errorf("dry run wrote %s %v", b, z.writtenTitles())
	}

	code, out, errs = runCLI(t, "publications", "sync", "-orcid", testORCID)
	if code != 0 || !strings.Contains(out, "added: First") || !strings.Contains(out, "added 1, marked 0, already there 0, skipped 0, failed 0") {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	got := readConfig(t, path)
	if got.ORCID != testORCID || got.Library != "users/42" || len(got.Known) != 1 || got.APIKey != savedKey {
		t.Errorf("saved %+v", got)
	}

	// No flag needed, and what is gone from the library stays gone.
	code, out, errs = runCLI(t, "publications", "sync")
	if code != 0 || !strings.Contains(out, "skipped: First") || len(z.writtenTitles()) != 1 {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
}

// The preview names the author of the item that would become public.
func TestPublicationsSyncShowsTheFirstAuthor(t *testing.T) {
	writeConfig(t, useConfig(t), signedIn)
	z := serveZotero(t)
	z.top = []any{map[string]any{"key": "AAAA1111", "version": 1, "data": map[string]any{"key": "AAAA1111", "itemType": "report", "title": "First", "date": "2021",
		"creators": []any{map[string]any{"creatorType": "author", "firstName": "Jane" + evil, "lastName": "Doe"}}}}}
	serveSources(t, "First")
	code, out, errs := runCLI(t, "publications", "sync", "-orcid", testORCID, "-author", "Doe", "-dry-run")
	if code != 0 || !strings.Contains(out, `would mark: First (Jane\x1b]52`) || !strings.Contains(out, " Doe, 2021)") {
		t.Fatalf("exit %d: %q %s", code, out, errs)
	}
	assertTerminalSafe(t, "preview", out+errs)
}

func TestPublicationsSyncExitsNonZeroWhenAPaperFails(t *testing.T) {
	path := useConfig(t)
	writeConfig(t, path, signedIn)
	z := serveZotero(t)
	z.writeStatus = http.StatusForbidden
	serveSources(t, "First")
	code, out, errs := runCLI(t, "publications", "sync", "-orcid", testORCID)
	if code != 1 || !strings.Contains(errs, "failed: First") || !strings.Contains(out, "failed 1") {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	if got := readConfig(t, path); got.ORCID != "" || len(got.Known) != 0 {
		t.Errorf("saved %+v after a failed run", got)
	}
}

func TestPublicationsSyncFlags(t *testing.T) {
	writeConfig(t, useConfig(t), signedIn)
	z := serveZotero(t)
	s := serveSources(t)
	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"no source":         {nil, "-orcid"},
		"bad iD":            {[]string{"-orcid", "0000-0002-1825-0098"}, "not an ORCID iD"},
		"url alone":         {[]string{"-url", "https://example.org/p"}, "-author"},
		"scholar":           {[]string{"-url", "https://scholar.google.com/citations?user=x", "-author", "Doe"}, "Google Scholar"},
		"file url":          {[]string{"-url", "file:///etc/passwd", "-author", "Doe"}, "http or https"},
		"too often":         {[]string{"-orcid", testORCID, "-every", "59m"}, "1h"},
		"name and a source": {[]string{"-orcid", testORCID, "-name", "Jane Doe"}, "-name"},
		"name, no terminal": {[]string{"-name", "Jane Doe"}, "-orcid"},
		"every, no source":  {[]string{"-every", "2h"}, "-orcid"},
	} {
		code, out, errs := runCLI(t, append([]string{"publications", "sync"}, tt.args...)...)
		if code != 1 || !strings.Contains(errs, tt.want) {
			t.Errorf("%s: exit %d: %s%s", name, code, out, errs)
		}
	}
	if len(z.requests())+len(s.requests()) != 0 {
		t.Errorf("sent %v %v", z.requests(), s.requests())
	}
	if code, _, _ := runCLI(t, "publications", "nope"); code != 2 {
		t.Errorf("unknown subcommand: exit %d", code)
	}
}

func TestPublicationsSyncAsksWhichRecordIsYours(t *testing.T) {
	for name, tt := range map[string]struct {
		input   string
		args    []string
		written int
		saved   string
		asked   string // the name searched for
	}{
		"yes":           {input: "1\ny\n", written: 1, saved: testORCID, asked: `given-names:"Jane" AND family-name:"Doe"`},
		"none of these": {input: "0\n", asked: `given-names:"Jane" AND family-name:"Doe"`},
		"enter":         {input: "\n", asked: `given-names:"Jane" AND family-name:"Doe"`},
		"no to adding":  {input: "1\n\n", asked: `given-names:"Jane" AND family-name:"Doe"`},
		"dry run":       {input: "1\n", args: []string{"-dry-run"}, asked: `given-names:"Jane" AND family-name:"Doe"`},
		"-name":         {input: "1\ny\n", args: []string{"-name", "Roe, Richard Q"}, written: 1, saved: testORCID, asked: `given-names:"Richard" AND family-name:"Roe"`},
	} {
		t.Run(name, func(t *testing.T) {
			path := useConfig(t)
			writeConfig(t, path, signedIn)
			z := serveZotero(t)
			s := serveSources(t, "First")
			terminal(t, tt.input)
			code, out, errs := runCLI(t, append([]string{"publications", "sync"}, tt.args...)...)
			if code != 0 {
				t.Fatalf("exit %d: %s%s", code, out, errs)
			}
			assertTerminalSafe(t, "prompt", out+errs)
			if !strings.Contains(errs, testORCID) || !strings.Contains(errs, "Sea University") || !strings.Contains(errs, "none of these") {
				t.Errorf("list:\n%s", errs)
			}
			if got := len(z.writtenTitles()); got != tt.written {
				t.Errorf("wrote %d items, want %d", got, tt.written)
			}
			if got := readConfig(t, path).ORCID; got != tt.saved {
				t.Errorf("saved %q, want %q", got, tt.saved)
			}
			if reqs := s.requests(); len(reqs) == 0 || reqs[0] != "/v3.0/expanded-search/?"+tt.asked {
				t.Errorf("searched %q", reqs)
			}
		})
	}
}

func TestPublicationsSyncAsksForAName(t *testing.T) {
	path := useConfig(t)
	writeConfig(t, path, signedIn)
	z := serveZotero(t)
	z.displayName = "jane_doe99"
	s := serveSources(t, "First")
	terminal(t, "Jane Doe\n1\ny\n")
	code, _, errs := runCLI(t, "publications", "sync")
	if code != 0 || !strings.Contains(errs, "Your name") || len(z.writtenTitles()) != 1 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if reqs := s.requests(); len(reqs) == 0 || !strings.Contains(reqs[0], `family-name:"Doe"`) {
		t.Errorf("searched %q", reqs)
	}
}

// The account's name is the user's, so it goes to ORCID only after a yes.
func TestLoginOffersToFindYourPapers(t *testing.T) {
	for name, tt := range map[string]struct {
		input    string
		down     bool
		searched bool
		written  int
		saved    string
	}{
		"added":              {input: savedKey + "\ny\n1\ny\n", searched: true, written: 1, saved: testORCID},
		"Enter means no":     {input: savedKey + "\n\n1\ny\n"},
		"no":                 {input: savedKey + "\nn\n1\ny\n"},
		"no record is yours": {input: savedKey + "\nyes\n\n", searched: true},
		"ORCID is down":      {input: savedKey + "\ny\n", down: true, searched: true},
	} {
		t.Run(name, func(t *testing.T) {
			path := useConfig(t)
			z := serveZotero(t)
			s := serveSources(t, "First")
			s.down = tt.down
			terminal(t, tt.input)
			code, out, errs := runCLI(t, "login")
			if code != 0 || !strings.Contains(out, "Signed in as jane.") || !strings.Contains(errs, `Search ORCID for "Jane Doe"`) {
				t.Fatalf("exit %d: %s%s", code, out, errs)
			}
			if reqs := s.requests(); (len(reqs) > 0) != tt.searched {
				t.Errorf("searched %q", reqs)
			}
			got := readConfig(t, path)
			if got.APIKey != savedKey || got.ORCID != tt.saved || len(z.writtenTitles()) != tt.written {
				t.Errorf("saved %+v, wrote %v\n%s", got, z.writtenTitles(), errs)
			}
		})
	}
	// With no name to offer, typing one is the agreement.
	t.Run("a username", func(t *testing.T) {
		useConfig(t)
		serveZotero(t).displayName = "jane_doe99"
		s := serveSources(t, "First")
		terminal(t, savedKey+"\n\n")
		code, _, errs := runCLI(t, "login")
		if code != 0 || !strings.Contains(errs, "Your name") || len(s.requests()) != 0 {
			t.Fatalf("exit %d: %q %s", code, s.requests(), errs)
		}
	})
	t.Run("not a terminal", func(t *testing.T) {
		useConfig(t)
		serveZotero(t)
		s := serveSources(t)
		set[io.Reader](t, &stdin, strings.NewReader(savedKey+"\n1\ny\n"))
		if code, _, errs := runCLI(t, "login"); code != 0 || len(s.requests()) != 0 {
			t.Fatalf("exit %d: %v %s", code, s.requests(), errs)
		}
	})
}

func TestPublicationsSyncEvery(t *testing.T) {
	useConfig(t)
	t.Setenv("ZOTERO_USER_ID", "42")
	t.Setenv("ZOTERO_API_KEY", savedKey)
	z := serveZotero(t)
	s := serveSources(t, "First")
	s.down = true
	terminal(t, "1\ny\n") // -every must not read it

	ctx, cancel := context.WithCancel(t.Context())
	var waits []time.Duration
	set(t, &wait, func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		switch len(waits) {
		case 1:
			s.mu.Lock()
			s.down = false
			s.mu.Unlock()
		case 3:
			cancel()
		}
		return ctx.Err()
	})
	var out, errb bytes.Buffer
	code := run(ctx, []string{"publications", "sync", "-orcid", testORCID, "-every", "2h"}, &out, &errb)
	if code != 0 || !slices.Equal(waits, []time.Duration{2 * time.Hour, 2 * time.Hour, 2 * time.Hour}) {
		t.Fatalf("exit %d, waits %v: %s%s", code, waits, out.String(), errb.String())
	}
	if !strings.Contains(errb.String(), "500") || !strings.Contains(errb.String(), "again in 2h") || len(z.writtenTitles()) != 1 {
		t.Errorf("wrote %v\n%s%s", z.writtenTitles(), out.String(), errb.String())
	}

	// A refused key does not get better by waiting.
	z.writeStatus = http.StatusForbidden
	s.papers = []string{"Second"}
	waits = nil
	if code, _, errs := runCLI(t, "publications", "sync", "-orcid", testORCID, "-every", "2h"); code != 1 || len(waits) != 0 {
		t.Fatalf("exit %d, waits %v: %s", code, waits, errs)
	}
}

// Another gotero may sign out, or sync, while this one waits for the network.
func TestSyncKeepsWhatChangedWhileItRan(t *testing.T) {
	path := useConfig(t)
	writeConfig(t, path, signedIn)
	serveZotero(t)
	s := serveSources(t, "First")
	s.during = func() {
		if err := os.WriteFile(path, []byte(`{"known":["users/9 {}"]}`), 0o600); err != nil {
			t.Error(err)
		}
	}
	if code, _, errs := runCLI(t, "publications", "sync", "-orcid", testORCID); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if got := readConfig(t, path); got.APIKey != "" || len(got.Known) != 2 {
		t.Errorf("saved %+v, want no key and both accounts' papers", got)
	}
}

func TestPublicationsSyncPrintsNoTotalsWhenNothingWasCompared(t *testing.T) {
	writeConfig(t, useConfig(t), signedIn)
	serveZotero(t).readStatus = http.StatusForbidden
	serveSources(t, "First")
	if code, out, errs := runCLI(t, "publications", "sync", "-orcid", testORCID, "-dry-run"); code != 1 || out != "" {
		t.Fatalf("exit %d: %q %s", code, out, errs)
	}
}

// Saved sources say whose papers to publish, so they are used only for the
// library they were saved for.
func TestPublicationsSyncUsesSourcesOnlyForTheirLibrary(t *testing.T) {
	sources := func(library string) string {
		return `{"apiKey":"` + savedKey + `","userID":"42","localKey":"L","orcid":"` + testORCID + `","library":"` + library + `"}`
	}
	for name, tt := range map[string]struct {
		saved string
		args  []string
		env   string // ZOTERO_USER_ID
		used  bool
	}{
		"same account":        {saved: sources("users/42"), used: true},
		"another account":     {saved: sources("users/42"), env: "7"},
		"cloud, used locally": {saved: sources("users/42"), args: []string{"-local"}},
		"same desktop":        {saved: sources("local/SERVER01"), args: []string{"-local"}, used: true},
		"another desktop":     {saved: sources("local/OTHER"), args: []string{"-local"}},
		"desktop, used cloud": {saved: sources("local/SERVER01")},
		"saved for none":      {saved: `{"apiKey":"` + savedKey + `","userID":"42","orcid":"` + testORCID + `"}`},
	} {
		t.Run(name, func(t *testing.T) {
			path := useConfig(t)
			writeConfig(t, path, tt.saved)
			serveZotero(t)
			s := serveSources(t, "First")
			t.Setenv("ZOTERO_USER_ID", tt.env)
			code, out, errs := runCLI(t, append(tt.args, "publications", "sync", "-dry-run")...)
			if used := len(s.requests()) > 0; used != tt.used {
				t.Fatalf("used the saved sources: %v, want %v (exit %d: %s%s)", used, tt.used, code, out, errs)
			}
			if !tt.used && (code != 1 || !strings.Contains(errs, "no source")) {
				t.Errorf("exit %d: %s%s", code, out, errs)
			}
		})
	}
}

func TestLogoutForgetsSourcesWithoutASavedKey(t *testing.T) {
	path := useConfig(t)
	writeConfig(t, path, `{"orcid":"`+testORCID+`","urls":["https://example.org/p"],"author":"Doe","library":"users/42","known":["users/42 {}"]}`)
	z := serveZotero(t)
	code, out, errs := runCLI(t, "logout")
	if code != 0 || !strings.Contains(out, "not signed in") || len(z.requests()) != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	if got := readConfig(t, path); got.ORCID != "" || got.URLs != nil || got.Author != "" || len(got.Known) != 1 {
		t.Errorf("left %+v", got)
	}
}
