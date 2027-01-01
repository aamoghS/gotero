package main

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const savedConfig = `{"apiKey":"` + savedKey + `","userID":"42","username":"jane","localKey":"SavedLocalKey"}`

func lastRequest(t *testing.T, z *fakeZoteroWeb) seen {
	t.Helper()
	reqs := z.requests()
	if len(reqs) == 0 {
		t.Fatal("no request was sent")
	}
	return reqs[len(reqs)-1]
}

func TestSavedSettingsFillWhatIsNotGiven(t *testing.T) {
	writeConfig(t, useConfig(t), savedConfig)
	tests := []struct {
		name      string
		env       map[string]string
		args      []string
		path, key string
	}{
		{name: "saved", args: []string{"tags"}, path: "/users/42/tags", key: savedKey},
		{name: "env key", env: map[string]string{"ZOTERO_API_KEY": "EnvKey"}, args: []string{"tags"}, path: "/users/42/tags", key: "EnvKey"},
		{name: "flag key", env: map[string]string{"ZOTERO_API_KEY": "EnvKey"}, args: []string{"-api-key", "FlagKey", "tags"}, path: "/users/42/tags", key: "FlagKey"},
		{name: "env user", env: map[string]string{"ZOTERO_USER_ID": "7"}, args: []string{"tags"}, path: "/users/7/tags", key: savedKey},
		{name: "env group", env: map[string]string{"ZOTERO_GROUP_ID": "8"}, args: []string{"tags"}, path: "/groups/8/tags", key: savedKey},
		{name: "flag group", args: []string{"tags", "-group", "9"}, path: "/groups/9/tags", key: savedKey},
		{name: "local sends no cloud key", args: []string{"-local", "tags"}, path: "/api/users/0/tags"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			z := serveZotero(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			code, out, errs := runCLI(t, tt.args...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, errs)
			}
			if r := lastRequest(t, z); r.path != tt.path || r.key != tt.key {
				t.Errorf("sent %s with key %q, want %s with %q", r.path, r.key, tt.path, tt.key)
			}
			if strings.Contains(out+errs, savedKey) {
				t.Error("the saved key was printed")
			}
		})
	}
}

func TestSavedLocalKeyIsUsedOnlyInLocalMode(t *testing.T) {
	writeConfig(t, useConfig(t), savedConfig)
	serveSources(t, "New")
	z := serveZotero(t)
	if code, _, errs := runCLI(t, "-local", "publications", "sync", "-orcid", testORCID); code != 0 {
		t.Fatalf("%s", errs)
	}
	if r := lastRequest(t, z); r.path != "/api/users/0/items" || r.key != "SavedLocalKey" {
		t.Errorf("sent %s with key %q", r.path, r.key)
	}

	z = serveZotero(t)
	if code, _, errs := runCLI(t, "publications", "sync", "-orcid", testORCID, "-dry-run"); code != 0 {
		t.Fatalf("%s", errs)
	}
	for _, r := range z.requests() {
		if strings.HasPrefix(r.path, "/api") || r.key == "SavedLocalKey" {
			t.Errorf("a cloud command sent %s with %q", r.path, r.key)
		}
	}
}

func TestCorruptConfigIsAClearError(t *testing.T) {
	path := useConfig(t)
	writeConfig(t, path, `{"apiKey": "`+savedKey)
	z := serveZotero(t)
	code, _, errs := runCLI(t, "-user", "1", "tags")
	if code != 1 || !strings.Contains(errs, path) || !strings.Contains(errs, "gotero logout") || strings.Contains(errs, savedKey) {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if len(z.requests()) != 0 {
		t.Error("sent a request anyway")
	}
	if code, out, errs := runCLI(t, "logout"); code != 0 || !strings.Contains(out+errs, "deleted") {
		t.Fatalf("logout: exit %d: %s%s", code, out, errs)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
}

func TestLoginByPastingAKey(t *testing.T) {
	path := useConfig(t)
	z := serveZotero(t)
	var opened []string
	set(t, &openBrowser, func(u string) error { opened = append(opened, u); return nil })
	set[io.Reader](t, &stdin, strings.NewReader("  "+savedKey+" \r\n"))
	code, out, errs := runCLI(t, "login")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	want := z.url + "/settings/keys/new?name=gotero&library_access=1&notes_access=1&write_access=1"
	if len(opened) != 1 || opened[0] != want || !strings.Contains(errs, want) {
		t.Errorf("opened %q, want %q, also printed", opened, want)
	}
	if !strings.Contains(out, "Signed in as jane.") || !strings.Contains(errs, "visible") || strings.Contains(out+errs, savedKey) {
		t.Errorf("output:\n%s%s", out, errs)
	}
	got := readConfig(t, path)
	if got.APIKey != savedKey || got.UserID != "42" || got.Username != "jane" {
		t.Errorf("saved %+v", got)
	}
	if runtime.GOOS != "windows" {
		for p, mode := range map[string]fs.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
			if st, err := os.Stat(p); err != nil || st.Mode().Perm() != mode {
				t.Errorf("%s: %v %v", p, st.Mode(), err)
			}
		}
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*")); len(left) != 1 {
		t.Errorf("files left behind: %v", left)
	}
}

func TestLoginRefusesABadKey(t *testing.T) {
	for name, input := range map[string]string{"unknown": "UnknownKey\n", "not a key": "a b\n", "nothing": ""} {
		t.Run(name, func(t *testing.T) {
			path := useConfig(t)
			serveZotero(t)
			set[io.Reader](t, &stdin, strings.NewReader(input))
			code, out, errs := runCLI(t, "login")
			if code != 1 || strings.Contains(out, "Signed in") || (input != "" && strings.Contains(errs, strings.TrimSpace(input))) {
				t.Fatalf("exit %d: %s%s", code, out, errs)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Error("saved something")
			}
		})
	}
}

func TestLoginAsAnotherUserForgetsTheirSources(t *testing.T) {
	path := useConfig(t)
	writeConfig(t, path, `{"apiKey":"OldKey","userID":"7","orcid":"`+testORCID+`","urls":["https://example.org/p"],"author":"Old","known":["users/7 {}"]}`)
	serveZotero(t)
	t.Setenv("ZOTERO_API_KEY", "EnvKey")
	set[io.Reader](t, &stdin, strings.NewReader(savedKey+"\n"))
	code, _, errs := runCLI(t, "login")
	if code != 0 || !strings.Contains(errs, "ZOTERO_API_KEY is set") {
		t.Fatalf("exit %d: %s", code, errs)
	}
	got := readConfig(t, path)
	if got.ORCID != "" || got.URLs != nil || got.Author != "" || len(got.Known) != 1 {
		t.Errorf("saved %+v", got)
	}
}

func TestLoginLocal(t *testing.T) {
	path := useConfig(t)
	z := serveZotero(t)
	z.remember = false
	code, _, errs := runCLI(t, "login", "-local")
	if code != 1 || !strings.Contains(errs, "Always Allow") || readConfig(t, path).LocalKey != "" {
		t.Fatalf("single-use key: exit %d: %s", code, errs)
	}
	z.remember = true
	code, out, errs := runCLI(t, "login", "-local")
	if code != 0 || strings.Contains(out+errs, "LocalKey987654321") {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	if got := readConfig(t, path); got.LocalKey != "LocalKey987654321" || got.APIKey != "" {
		t.Errorf("saved %+v", got)
	}
}

func TestLogout(t *testing.T) {
	path := useConfig(t)
	writeConfig(t, path, `{"apiKey":"`+savedKey+`","userID":"42","username":"jane","localKey":"L","orcid":"`+testORCID+`","known":["users/42 {}"]}`)
	z := serveZotero(t)
	code, out, errs := runCLI(t, "logout")
	if code != 0 || strings.Contains(out+errs, savedKey) {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	if r := lastRequest(t, z); r.method != http.MethodDelete || r.path != "/keys/current" || r.key != savedKey {
		t.Errorf("sent %s %s %q", r.method, r.path, r.key)
	}
	got := readConfig(t, path)
	if got.APIKey != "" || got.UserID != "" || got.Username != "" || got.LocalKey != "" || got.ORCID != "" || len(got.Known) != 1 {
		t.Errorf("left %+v", got)
	}
	if code, out, errs := runCLI(t, "logout"); code != 0 || !strings.Contains(out+errs, "not signed in") || len(z.requests()) != 1 {
		t.Fatalf("second logout: exit %d: %s%s", code, out, errs)
	}
}

func TestLogoutSaysWhenTheKeyWasNotRevoked(t *testing.T) {
	path := useConfig(t)
	writeConfig(t, path, savedConfig)
	z := serveZotero(t)
	z.deleteStatus = http.StatusInternalServerError
	code, out, errs := runCLI(t, "logout")
	if code != 1 || !strings.Contains(errs, "not revoked") || !strings.Contains(errs, "/settings/keys") || strings.Contains(out+errs, savedKey) {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	if readConfig(t, path).APIKey != "" {
		t.Error("the key is still saved")
	}
}

func TestLoginKeepsWhatChangedWhileItWaited(t *testing.T) {
	path := useConfig(t)
	serveZotero(t)
	set(t, &openBrowser, func(string) error {
		writeConfig(t, path, `{"known":["users/42 {}"]}`)
		return nil
	})
	set[io.Reader](t, &stdin, strings.NewReader(savedKey+"\n"))
	if code, _, errs := runCLI(t, "login"); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if got := readConfig(t, path); got.APIKey != savedKey || len(got.Known) != 1 {
		t.Errorf("saved %+v", got)
	}
}

// deleted lists the keys that were revoked.
func deleted(z *fakeZoteroWeb) []string {
	var keys []string
	for _, r := range z.requests() {
		if r.method == http.MethodDelete && r.path == "/keys/current" {
			keys = append(keys, r.key)
		}
	}
	return keys
}

// breakSettings puts a directory where the settings file goes, so that it can
// be neither read nor replaced.
func breakSettings(t *testing.T, path string) {
	_ = os.Remove(path)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Error(err)
	}
}

func TestLoginRevokesAKeyItCannotSave(t *testing.T) {
	for name, tt := range map[string]struct {
		deleteStatus int
		want         string
	}{
		"revoked":     {0, "is revoked"},
		"not revoked": {http.StatusInternalServerError, "/settings/keys"},
	} {
		t.Run(name, func(t *testing.T) {
			path := useConfig(t)
			z := serveZotero(t)
			z.deleteStatus = tt.deleteStatus
			var opened string
			browser(t, serveOAuth(t, z), &opened, approved)
			approve := openBrowser
			set(t, &openBrowser, func(u string) error { breakSettings(t, path); return approve(u) })
			code, out, errs := runCLI(t, "login")
			if code != 1 || !slices.Equal(deleted(z), []string{savedKey}) || !strings.Contains(errs, tt.want) || strings.Contains(out+errs, savedKey) {
				t.Fatalf("exit %d, revoked %d: %s%s", code, len(deleted(z)), out, errs)
			}
		})
	}
	t.Run("pasted", func(t *testing.T) {
		path := useConfig(t)
		z := serveZotero(t)
		set(t, &openBrowser, func(string) error { breakSettings(t, path); return nil })
		set[io.Reader](t, &stdin, strings.NewReader(savedKey+"\n"))
		code, out, errs := runCLI(t, "login")
		if code != 1 || len(deleted(z)) != 0 || !strings.Contains(errs, "still works") || strings.Contains(out+errs, savedKey) {
			t.Fatalf("exit %d, revoked %d: %s%s", code, len(deleted(z)), out, errs)
		}
	})
	t.Run("a key from the environment", func(t *testing.T) {
		path := useConfig(t)
		z := serveZotero(t)
		t.Setenv("ZOTERO_API_KEY", savedKey)
		set(t, &openBrowser, func(string) error { breakSettings(t, path); return nil })
		set[io.Reader](t, &stdin, strings.NewReader(savedKey+"\n"))
		if code, _, errs := runCLI(t, "login"); code != 1 || len(deleted(z)) != 0 {
			t.Fatalf("exit %d, revoked %d: %s", code, len(deleted(z)), errs)
		}
	})
	t.Run("local", func(t *testing.T) {
		path := useConfig(t)
		z := serveZotero(t)
		z.authorizing = func() { breakSettings(t, path) }
		code, out, errs := runCLI(t, "login", "-local")
		if code != 1 || !strings.Contains(errs, "Zotero's settings") || strings.Contains(out+errs, "LocalKey987654321") {
			t.Fatalf("exit %d: %s%s", code, out, errs)
		}
	})
}

// zotero.org names no user, and the key cannot be looked up either.
func TestLoginRevokesAKeyItCannotCheck(t *testing.T) {
	for name, tt := range map[string]struct {
		deleteStatus int
		want         string
	}{
		"revoked":     {http.StatusNoContent, "is revoked"},
		"not revoked": {http.StatusInternalServerError, "/settings/keys"},
	} {
		t.Run(name, func(t *testing.T) {
			path := useConfig(t)
			z := serveZotero(t)
			z.keys, z.anonymous, z.deleteStatus = nil, true, tt.deleteStatus
			var opened string
			browser(t, serveOAuth(t, z), &opened, approved)
			code, out, errs := runCLI(t, "login")
			if code != 1 || !slices.Equal(deleted(z), []string{savedKey}) || !strings.Contains(errs, tt.want) ||
				!strings.Contains(errs, "could not be checked") || strings.Contains(out+errs, savedKey) {
				t.Fatalf("exit %d, revoked %d: %s%s", code, len(deleted(z)), out, errs)
			}
			if readConfig(t, path).APIKey != "" {
				t.Error("saved it")
			}
		})
	}
	t.Run("pasted", func(t *testing.T) {
		useConfig(t)
		z := serveZotero(t)
		z.keys = nil
		set[io.Reader](t, &stdin, strings.NewReader(savedKey+"\n"))
		if code, _, errs := runCLI(t, "login"); code != 1 || len(deleted(z)) != 0 {
			t.Fatalf("exit %d, revoked %d: %s", code, len(deleted(z)), errs)
		}
	})
}

func TestLoginSettlesTheKeyItReplaces(t *testing.T) {
	const old = "OldKey123"
	made := `{"apiKey":"` + old + `","userID":"42","oauth":true}`
	for name, tt := range map[string]struct {
		saved, env, flag string
		deleteStatus     int
		revoked          bool
		want             string // on stderr; "" means no warning
		oauth            bool   // saved afterwards
	}{
		"made by gotero":      {saved: made, revoked: true},
		"pasted":              {saved: `{"apiKey":"` + old + `","userID":"42"}`, want: "still works"},
		"also in environment": {saved: made, env: old, want: "still works"},
		"also in a flag":      {saved: made, flag: old, want: "still works"},
		"revoking fails":      {saved: made, deleteStatus: http.StatusInternalServerError, revoked: true, want: "/settings/keys"},
		"the same key":        {saved: `{"apiKey":"` + savedKey + `","userID":"42","oauth":true}`, oauth: true},
	} {
		t.Run(name, func(t *testing.T) {
			path := useConfig(t)
			writeConfig(t, path, tt.saved)
			z := serveZotero(t)
			z.keys[old] = "42"
			z.deleteStatus = tt.deleteStatus
			t.Setenv("ZOTERO_API_KEY", tt.env)
			set[io.Reader](t, &stdin, strings.NewReader(savedKey+"\n"))
			args := []string{"login"}
			if tt.flag != "" {
				args = []string{"-api-key", tt.flag, "login"}
			}
			code, out, errs := runCLI(t, args...)
			var want []string
			if tt.revoked {
				want = []string{old}
			}
			if code != 0 || !slices.Equal(deleted(z), want) || !strings.Contains(errs, tt.want) || strings.Contains(out+errs, old) {
				t.Fatalf("exit %d, revoked %q: %s%s", code, deleted(z), out, errs)
			}
			if tt.want == "" && strings.Contains(errs, "replaced") {
				t.Errorf("warned: %s", errs)
			}
			// A pasted key is never marked as one gotero made.
			if got := readConfig(t, path); got.APIKey != savedKey || got.OAuth != tt.oauth {
				t.Errorf("saved %+v", got)
			}
		})
	}
}

func TestLoginChecksWhereToSaveBeforeSigningIn(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T){
		"no config directory": func(t *testing.T) {
			set(t, &userConfigDir, func() (string, error) { return "", errors.New("no home") })
		},
		"a file in the way": func(t *testing.T) {
			path := useConfig(t)
			if err := os.WriteFile(filepath.Dir(path), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		for _, args := range [][]string{{"login"}, {"login", "-local"}} {
			t.Run(name+" "+strings.Join(args, " "), func(t *testing.T) {
				breakIt(t)
				z := serveZotero(t)
				set(t, &openBrowser, func(u string) error { t.Errorf("opened %s", u); return nil })
				set[io.Reader](t, &stdin, strings.NewReader(savedKey+"\n"))
				if code, _, errs := runCLI(t, args...); code != 1 || len(z.requests()) != 0 {
					t.Fatalf("exit %d, %d requests: %s", code, len(z.requests()), errs)
				}
			})
		}
	}
}
