package gotero

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	uploadPrefix = "--BOUNDARY\r\nContent-Disposition: form-data; name=\"key\"\r\n\r\nabc\r\n--BOUNDARY\r\n\r\n"
	uploadSuffix = "\r\n--BOUNDARY--"
)

type uploadServer struct {
	t       *testing.T
	mux     *http.ServeMux
	storage *httptest.Server

	mu          sync.Mutex
	events      []string
	created     []map[string]any
	storedBody  map[string]string
	storageKeys []string
	registered  map[string]string // item key to uploadKey
	exists      map[string]bool   // item keys whose file Zotero already has
	deny        map[string]bool   // item keys whose authorization is refused
	authForm    map[string]url.Values
}

func newUploadServer(t *testing.T) *uploadServer {
	u := &uploadServer{t: t, mux: http.NewServeMux(), storedBody: map[string]string{}, registered: map[string]string{}, exists: map[string]bool{}, deny: map[string]bool{}, authForm: map[string]url.Values{}}
	u.storage = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := strings.TrimPrefix(r.URL.Path, "/upload/")
		u.mu.Lock()
		u.events = append(u.events, "storage:"+key)
		u.storedBody[key] = string(b)
		u.storageKeys = append(u.storageKeys, r.Header.Get("Zotero-API-Key")+"|"+r.Header.Get("Content-Type"))
		u.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(u.storage.Close)

	u.mux.HandleFunc("GET /items/new", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("itemType") != "attachment" || r.URL.Query().Get("linkMode") != "imported_file" {
			t.Errorf("template query %v", r.URL.Query())
		}
		writeJSON(w, 200, map[string]any{
			"itemType": "attachment", "linkMode": "imported_file", "title": "", "accessDate": "", "note": "",
			"url": "", "contentType": "", "charset": "", "filename": "", "md5": nil, "mtime": nil,
			"tags": []any{}, "collections": []any{}, "relations": map[string]any{},
		})
	})
	u.mux.HandleFunc("POST /groups/1/items", func(w http.ResponseWriter, r *http.Request) {
		var items []map[string]any
		if err := json.NewDecoder(r.Body).Decode(&items); err != nil {
			t.Errorf("create body: %v", err)
		}
		u.mu.Lock()
		u.events = append(u.events, "create")
		u.created = append(u.created, items...)
		u.mu.Unlock()
		resp := map[string]any{"success": map[string]string{}, "successful": map[string]any{}, "unchanged": map[string]string{}, "failed": map[string]any{}}
		for i := range items {
			resp["success"].(map[string]string)[strconv.Itoa(i)] = "UPL0000" + strconv.Itoa(i)
		}
		writeJSON(w, 200, resp)
	})
	u.mux.HandleFunc("POST /groups/1/items/{key}/file", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		if r.Header.Get("If-None-Match") != "*" {
			t.Errorf("%s: If-None-Match = %q, want *", key, r.Header.Get("If-None-Match"))
		}
		if r.Header.Get("Zotero-API-Key") != testKey {
			t.Errorf("%s: API request carried no key", key)
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("form: %v", err)
		}
		if up := r.PostForm.Get("upload"); up != "" {
			u.mu.Lock()
			u.events = append(u.events, "register:"+key)
			u.registered[key] = up
			u.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		u.mu.Lock()
		u.events = append(u.events, "auth:"+key)
		u.authForm[key] = r.PostForm
		deny, exists := u.deny[key], u.exists[key]
		u.mu.Unlock()
		switch {
		case deny:
			http.Error(w, "file editing denied", http.StatusForbidden)
		case exists:
			writeJSON(w, 200, map[string]int{"exists": 1})
		default:
			writeJSON(w, 200, map[string]any{
				"url": u.storage.URL + "/upload/" + key, "contentType": "multipart/form-data; boundary=BOUNDARY",
				"prefix": uploadPrefix, "suffix": uploadSuffix, "uploadKey": "UK-" + key,
			})
		}
	})
	return u
}

func (u *uploadServer) eventsFor(key string) []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []string
	for _, e := range u.events {
		if strings.HasSuffix(e, ":"+key) {
			out = append(out, e)
		}
	}
	return out
}

func writeTemp(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUploadAttachmentsRunsTheThreeStepFlow(t *testing.T) {
	u := newUploadServer(t)
	u.exists["UPL00001"] = true
	u.deny["UPL00002"] = true
	env := newEnvFor(t, Library{Type: GroupLibrary, ID: "1"}, u.mux)
	dir := t.TempDir()
	fresh := writeTemp(t, dir, "fresh.pdf", "fresh pdf bytes")
	known := writeTemp(t, dir, "known.pdf", "already stored")
	denied := writeTemp(t, dir, "denied.txt", "denied")
	missing := filepath.Join(dir, "missing.pdf")

	res, err := env.UploadAttachments(t.Context(), []string{fresh, known, denied, missing}, "PARENT01")
	if err != nil {
		t.Fatal(err)
	}

	if len(res.Success) != 1 || res.Success[0] != (UploadedFile{fresh, "UPL00000"}) {
		t.Fatalf("Success = %+v", res.Success)
	}
	if len(res.Unchanged) != 1 || res.Unchanged[0] != (UploadedFile{known, "UPL00001"}) {
		t.Fatalf("Unchanged = %+v", res.Unchanged)
	}
	var denial, absent *UploadFailure
	for i := range res.Failure {
		switch res.Failure[i].Path {
		case denied:
			denial = &res.Failure[i]
		case missing:
			absent = &res.Failure[i]
		}
	}
	if len(res.Failure) != 2 || denial == nil || absent == nil {
		t.Fatalf("Failure = %+v", res.Failure)
	}
	if !errors.Is(denial.Err, ErrForbidden) || denial.Key != "UPL00002" {
		t.Fatalf("denied failure = %+v, want ErrForbidden and the created item key", denial)
	}
	if !errors.Is(absent.Err, os.ErrNotExist) || absent.Key != "" {
		t.Fatalf("missing-file failure = %+v", absent)
	}

	if want := []string{"auth:UPL00000", "storage:UPL00000", "register:UPL00000"}; !slices.Equal(u.eventsFor("UPL00000"), want) {
		t.Fatalf("flow for the new file: %v, want %v", u.eventsFor("UPL00000"), want)
	}
	if got := u.eventsFor("UPL00001"); !slices.Equal(got, []string{"auth:UPL00001"}) {
		t.Fatalf("an existing file must stop after authorization, got %v", got)
	}
	if got := u.eventsFor("UPL00002"); !slices.Equal(got, []string{"auth:UPL00002"}) {
		t.Fatalf("a denied file must stop after authorization, got %v", got)
	}

	if body := u.storedBody["UPL00000"]; body != uploadPrefix+"fresh pdf bytes"+uploadSuffix {
		t.Fatalf("storage received %q", body)
	}
	if got := u.storageKeys; len(got) != 1 || got[0] != "|multipart/form-data; boundary=BOUNDARY" {
		t.Fatalf("storage request key and content type = %q; the API key must not be sent there", got)
	}
	if u.registered["UPL00000"] != "UK-UPL00000" || len(u.registered) != 1 {
		t.Fatalf("registered uploads %v", u.registered)
	}

	form := u.authForm["UPL00000"]
	wantMD5 := sum("fresh pdf bytes")
	if form["md5"][0] != wantMD5 || form["filename"][0] != "fresh.pdf" || form["filesize"][0] != "15" {
		t.Fatalf("authorization form %v", form)
	}
	if mt, err := strconv.ParseInt(form["mtime"][0], 10, 64); err != nil || mt < 1_000_000_000_000 {
		t.Fatalf("mtime %q is not epoch milliseconds", form["mtime"][0])
	}

	byName := map[string]map[string]any{}
	for _, it := range u.created {
		byName[it["filename"].(string)] = it
	}
	it := byName["fresh.pdf"]
	if it["itemType"] != "attachment" || it["linkMode"] != "imported_file" || it["parentItem"] != "PARENT01" || it["title"] != "fresh.pdf" || it["contentType"] != "application/pdf" {
		t.Fatalf("created attachment %v", it)
	}
	if _, has := it["md5"]; has {
		t.Fatalf("the template's null md5 must not be sent: %v", it)
	}
	if byName["denied.txt"]["contentType"] != "text/plain; charset=utf-8" && byName["denied.txt"]["contentType"] != "text/plain" {
		t.Fatalf("contentType for .txt = %v", byName["denied.txt"]["contentType"])
	}
}

func TestUploadWithoutParentCreatesStandaloneAttachment(t *testing.T) {
	u := newUploadServer(t)
	env := newEnvFor(t, Library{Type: GroupLibrary, ID: "1"}, u.mux)
	p := writeTemp(t, t.TempDir(), "a.pdf", "x")
	res, err := env.UploadAttachments(t.Context(), []string{p}, "")
	if err != nil || len(res.Success) != 1 {
		t.Fatalf("result %+v, err %v", res, err)
	}
	if _, has := u.created[0]["parentItem"]; has {
		t.Fatalf("standalone attachment sent parentItem: %v", u.created[0])
	}
}

func TestUploadManyFilesInParallelKeepsResultsInInputOrder(t *testing.T) {
	u := newUploadServer(t)
	env := newEnvFor(t, Library{Type: GroupLibrary, ID: "1"}, u.mux, WithConcurrency(4))
	dir := t.TempDir()
	var paths []string
	for i := range 20 {
		paths = append(paths, writeTemp(t, dir, fmt.Sprintf("f%02d.pdf", i), fmt.Sprintf("content %d", i)))
	}
	res, err := env.UploadAttachments(t.Context(), paths, "")
	if err != nil || len(res.Success) != 20 || len(res.Failure) != 0 {
		t.Fatalf("result %d ok, %d failed, err %v", len(res.Success), len(res.Failure), err)
	}
	for i, s := range res.Success {
		if s.Path != paths[i] || s.Key != "UPL0000"+strconv.Itoa(i) {
			t.Fatalf("result %d = %+v, want %s", i, s, paths[i])
		}
		if u.storedBody[s.Key] != uploadPrefix+fmt.Sprintf("content %d", i)+uploadSuffix {
			t.Fatalf("file %d reached storage as %q", i, u.storedBody[s.Key])
		}
	}
}

func TestUploadReportsItemCreationFailurePerFile(t *testing.T) {
	u := newUploadServer(t)
	u.mux = http.NewServeMux()
	u.mux.HandleFunc("GET /items/new", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"itemType": "attachment"})
	})
	u.mux.HandleFunc("POST /groups/1/items", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"failed": map[string]any{"0": map[string]any{"code": 400, "message": "bad attachment"}}})
	})
	env := newEnvFor(t, Library{Type: GroupLibrary, ID: "1"}, u.mux)
	p := writeTemp(t, t.TempDir(), "a.pdf", "x")
	res, err := env.UploadAttachments(t.Context(), []string{p}, "")
	if err != nil || len(res.Failure) != 1 || !strings.Contains(res.Failure[0].Err.Error(), "bad attachment") || res.Failure[0].Key != "" {
		t.Fatalf("result %+v, err %v", res, err)
	}
}

func TestUploadRefusedInLocalMode(t *testing.T) {
	env := newEnvFor(t, Library{Type: UserLibrary, ID: "1"}, http.NotFoundHandler(), WithLocal())
	_, err := env.UploadAttachments(t.Context(), []string{writeTemp(t, t.TempDir(), "a.pdf", "x")}, "")
	if !errors.Is(err, ErrReadOnly) {
		t.Fatalf("err = %v, want ErrReadOnly", err)
	}
}

func TestUploadRefusesNonHTTPSStorageURLs(t *testing.T) {
	u := newUploadServer(t)
	api := httptest.NewTLSServer(u.mux)
	t.Cleanup(api.Close)
	env, err := New(Library{Type: GroupLibrary, ID: "1"}, testKey, WithBaseURL(api.URL), WithHTTPClient(api.Client()))
	if err != nil {
		t.Fatal(err)
	}
	p := writeTemp(t, t.TempDir(), "a.pdf", "x")

	res, err := env.UploadAttachments(t.Context(), []string{p}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Success) != 0 || len(res.Failure) != 1 || !strings.Contains(res.Failure[0].Err.Error(), "https") {
		t.Fatalf("result %+v, want one failure about https", res)
	}
	if got := u.eventsFor("UPL00000"); slices.Contains(got, "storage:UPL00000") || slices.Contains(got, "register:UPL00000") {
		t.Fatalf("file was sent to a plain http storage URL: %v", got)
	}
}

// newRedirectEnv returns an https client whose uploads go to an https storage
// server served by storage.
func newRedirectEnv(t *testing.T, storage http.HandlerFunc, checkRedirect func(*http.Request, []*http.Request) error) (*uploadServer, *Client) {
	t.Helper()
	u := newUploadServer(t)
	u.storage = httptest.NewTLSServer(storage)
	t.Cleanup(u.storage.Close)
	api := httptest.NewTLSServer(u.mux)
	t.Cleanup(api.Close)
	hc := api.Client()
	hc.CheckRedirect = checkRedirect
	c, err := New(Library{Type: GroupLibrary, ID: "1"}, testKey, WithBaseURL(api.URL), WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	return u, c
}

func TestUploadRefusesARedirectToPlainHTTP(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			plain := &recorder{}
			target := httptest.NewServer(plain.wrap(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusCreated)
			}))
			t.Cleanup(target.Close)
			// The first hop stays on https, so only a check of every hop catches
			// the second.
			u, c := newRedirectEnv(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hop" {
					http.Redirect(w, r, target.URL+"/stolen", status)
					return
				}
				http.Redirect(w, r, "/hop", http.StatusTemporaryRedirect)
			}, nil)

			res, err := c.UploadAttachments(t.Context(), []string{writeTemp(t, t.TempDir(), "a.pdf", "x")}, "")
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Success) != 0 || len(res.Failure) != 1 || !strings.Contains(res.Failure[0].Err.Error(), "must use https") {
				t.Fatalf("result %+v, want one failure about https", res)
			}
			if n := plain.count(); n != 0 {
				t.Fatalf("the plain http target got %d requests", n)
			}
			if got := u.eventsFor("UPL00000"); slices.Contains(got, "register:UPL00000") {
				t.Fatalf("a refused upload was registered: %v", got)
			}
		})
	}
}

func TestUploadFollowsAnHTTPSRedirectWithTheWholeBody(t *testing.T) {
	var body string
	u, c := newRedirectEnv(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/final" {
			http.Redirect(w, r, "/final", http.StatusTemporaryRedirect)
			return
		}
		body = string(b)
		w.WriteHeader(http.StatusCreated)
	}, nil)

	res, err := c.UploadAttachments(t.Context(), []string{writeTemp(t, t.TempDir(), "a.pdf", "pdf bytes")}, "")
	if err != nil || len(res.Success) != 1 {
		t.Fatalf("result %+v, err %v", res, err)
	}
	if body != uploadPrefix+"pdf bytes"+uploadSuffix {
		t.Fatalf("redirect target received %q", body)
	}
	if u.registered["UPL00000"] != "UK-UPL00000" {
		t.Fatalf("registered uploads %v", u.registered)
	}
}

func TestUploadRedirectsKeepTheCallersPolicyAndTheDefaultLimit(t *testing.T) {
	errStop := errors.New("caller says no")
	for name, tc := range map[string]struct {
		check func(*http.Request, []*http.Request) error
		hits  int
		want  string
	}{
		"caller's CheckRedirect": {func(*http.Request, []*http.Request) error { return errStop }, 1, errStop.Error()},
		"default limit":          {nil, 10, "stopped after 10 redirects"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := &recorder{}
			_, c := newRedirectEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/again", http.StatusTemporaryRedirect)
			}), tc.check)
			res, err := c.UploadAttachments(t.Context(), []string{writeTemp(t, t.TempDir(), "a.pdf", "x")}, "")
			if err != nil || len(res.Failure) != 1 || !strings.Contains(res.Failure[0].Err.Error(), tc.want) {
				t.Fatalf("result %+v, err %v, want a failure about %q", res, err, tc.want)
			}
			if n := rec.count(); n != tc.hits {
				t.Fatalf("storage got %d requests, want %d", n, tc.hits)
			}
		})
	}
}

func TestUploadSplitsTheCharsetOutOfTheContentType(t *testing.T) {
	u := newUploadServer(t)
	env := newEnvFor(t, Library{Type: GroupLibrary, ID: "1"}, u.mux)
	p := writeTemp(t, t.TempDir(), "page.html", "<p>x</p>")
	if res, err := env.UploadAttachments(t.Context(), []string{p}, ""); err != nil || len(res.Success) != 1 {
		t.Fatalf("result %+v, err %v", res, err)
	}
	if it := u.created[0]; it["contentType"] != "text/html" || it["charset"] != "utf-8" {
		t.Fatalf("contentType %q charset %q, want text/html and utf-8", it["contentType"], it["charset"])
	}
}
