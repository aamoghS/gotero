package gotero

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	testLocalKey = "local-key-abcdefabcdefabcdefabcd"
	testServerID = "sPMHtLD6HHBd"
)

// localWriteServer mimics the Zotero 10 local API: GET /api/ reports the
// server ID, and every write must carry it and the local key.
func localWriteServer(t *testing.T, rec *recorder, serverID string) (*http.ServeMux, http.HandlerFunc) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/{$}", func(w http.ResponseWriter, r *http.Request) {
		if serverID != "" {
			w.Header().Set("Zotero-Server-ID", serverID)
		}
		w.Header().Set("Zotero-API-Version", "3")
		w.WriteHeader(http.StatusOK)
	})
	return mux, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		if !isRead(r.Method) && r.URL.Path != "/api/local/authorize" && r.Header.Get("Zotero-API-Key") != testLocalKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !isRead(r.Method) && r.Header.Get("Zotero-Server-ID") != serverID {
			w.WriteHeader(http.StatusPreconditionRequired)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func newLocalEnv(t *testing.T, h http.Handler, opts ...Option) *testEnv {
	t.Helper()
	env := newEnvFor(t, Library{Type: UserLibrary, ID: "0"}, h, opts...)
	// newEnvFor points at the server root; the local API lives under /api.
	c, err := New(Library{Type: UserLibrary, ID: "0"}, testKey, append([]Option{WithBaseURL(env.srv.URL + "/api")}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	c.now, c.sleep = env.clock.Now, env.clock.Sleep
	env.Client = c
	return env
}

func TestLocalKeyEnablesWritesWithServerIDAndKeyOnWritesOnly(t *testing.T) {
	rec := &recorder{}
	mux, h := localWriteServer(t, rec, testServerID)
	var creates atomic.Int32
	mux.HandleFunc("POST /api/users/0/collections", func(w http.ResponseWriter, r *http.Request) {
		creates.Add(1)
		writeJSON(w, 200, map[string]any{"success": map[string]string{"0": "COLL0001"}, "successful": map[string]any{}, "unchanged": map[string]any{}, "failed": map[string]any{}})
	})
	mux.HandleFunc("GET /api/users/0/collections", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, []any{}) })
	env := newLocalEnv(t, h, WithLocalKey(testLocalKey))
	ctx := t.Context()

	for range 2 {
		res, err := env.CreateCollections(ctx, []CollectionData{{Name: "x"}})
		if err != nil {
			t.Fatal(err)
		}
		if res.Success[0] != "COLL0001" {
			t.Fatalf("result %+v", res)
		}
	}
	if _, err := env.Collections(nil).Page(ctx); err != nil {
		t.Fatal(err)
	}
	if creates.Load() != 2 {
		t.Fatalf("%d creates reached the server, want 2", creates.Load())
	}
	idReads := 0
	for _, r := range rec.all() {
		if r.Header.Get("Zotero-API-Key") == testKey {
			t.Fatalf("the zotero.org key passed to New reached the local API: %s %s", r.Method, r.Path)
		}
		switch {
		case r.Path == "/api/":
			idReads++
		case isRead(r.Method):
			if r.Header.Get("Zotero-API-Key") != "" || r.Header.Get("Zotero-Server-ID") != "" {
				t.Fatalf("read %s carried write credentials: %v", r.Path, r.Header)
			}
		}
	}
	if idReads != 1 {
		t.Fatalf("server ID read %d times, want once and cached", idReads)
	}
}

func TestLocalWritesFailClearlyOnZoteroBefore10(t *testing.T) {
	rec := &recorder{}
	_, h := localWriteServer(t, rec, "")
	env := newLocalEnv(t, h, WithLocalKey(testLocalKey))
	_, err := env.CreateCollections(t.Context(), []CollectionData{{Name: "x"}})
	if err == nil || !strings.Contains(err.Error(), "Zotero 10") {
		t.Fatalf("err = %v, want a Zotero 10 hint", err)
	}
	for _, r := range rec.all() {
		if !isRead(r.Method) {
			t.Fatalf("write %s %s sent without a server ID", r.Method, r.Path)
		}
	}
	// A failed lookup is not cached.
	if _, err := env.CreateCollections(t.Context(), []CollectionData{{Name: "x"}}); err == nil {
		t.Fatal("second write succeeded without a server ID")
	}
	if n := rec.count(); n != 2 {
		t.Fatalf("%d requests, want 2 server ID lookups", n)
	}
}

func TestLocal401IsErrUnauthorized(t *testing.T) {
	rec := &recorder{}
	_, h := localWriteServer(t, rec, testServerID)
	env := newLocalEnv(t, h, WithLocalKey("wrong-key"))
	_, err := env.CreateCollections(t.Context(), []CollectionData{{Name: "x"}})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("err = %v, want ErrUnauthorized", err)
	}
}

func TestAuthorizeLocal(t *testing.T) {
	rec := &recorder{}
	mux, h := localWriteServer(t, rec, testServerID)
	deny := false
	mux.HandleFunc("POST /api/local/authorize", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["appName"] != "my app" {
			t.Errorf("authorize body %v %v", body, err)
		}
		if deny {
			writeJSON(w, 403, map[string]bool{"denied": true})
			return
		}
		writeJSON(w, 200, map[string]any{"key": testLocalKey, "remember": true})
	})
	env := newLocalEnv(t, h, WithLocal())
	ctx := t.Context()

	k, err := env.AuthorizeLocal(ctx, "my app")
	if err != nil {
		t.Fatal(err)
	}
	if k.Key != testLocalKey || !k.Remember {
		t.Fatalf("key %+v", k)
	}
	for _, r := range rec.all() {
		if r.Path == "/api/local/authorize" && r.Header.Get("Zotero-API-Key") != "" {
			t.Fatal("authorize sent a key")
		}
	}
	deny = true
	if _, err := env.AuthorizeLocal(ctx, "my app"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("denied err = %v, want ErrForbidden", err)
	}
	if _, err := env.AuthorizeLocal(ctx, ""); err == nil {
		t.Fatal("empty app name accepted")
	}

	// Without a local key the client is still read-only for other writes.
	if _, err := env.CreateCollections(ctx, []CollectionData{{Name: "x"}}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("err = %v, want ErrReadOnly", err)
	}

	web := newEnv(t, http.NotFoundHandler())
	if _, err := web.AuthorizeLocal(ctx, "my app"); err == nil {
		t.Fatal("AuthorizeLocal ran on a zotero.org client")
	}
}

func TestLocalUploadFollowsTheRelativeUploadURL(t *testing.T) {
	rec := &recorder{}
	mux, h := localWriteServer(t, rec, testServerID)
	dir := t.TempDir()
	path := filepath.Join(dir, "paper.pdf")
	if err := os.WriteFile(path, []byte("%PDF local"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := md5.Sum([]byte("%PDF local"))
	var stored, registered string

	mux.HandleFunc("GET /api/items/new", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"itemType": "attachment", "linkMode": "imported_file", "title": "", "contentType": "", "filename": ""})
	})
	mux.HandleFunc("POST /api/users/0/items", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"success": map[string]string{"0": "LOCAL001"}, "successful": map[string]any{}, "unchanged": map[string]any{}, "failed": map[string]any{}})
	})
	mux.HandleFunc("POST /api/users/0/items/LOCAL001/file", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if k := r.PostForm.Get("upload"); k != "" {
			registered = k
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.PostForm.Get("md5") != hex.EncodeToString(sum[:]) {
			t.Errorf("md5 %q", r.PostForm.Get("md5"))
		}
		writeJSON(w, 200, map[string]any{"url": "/api/local/uploads/UPKEY1", "uploadKey": "UPKEY1", "contentType": "application/pdf", "prefix": "", "suffix": ""})
	})
	mux.HandleFunc("POST /api/local/uploads/UPKEY1", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		stored = string(b)
		w.WriteHeader(http.StatusCreated)
	})
	env := newLocalEnv(t, h, WithLocalKey(testLocalKey))

	res, err := env.UploadAttachments(t.Context(), []string{path}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Success) != 1 || len(res.Failure) != 0 {
		t.Fatalf("result %+v", res)
	}
	if stored != "%PDF local" || registered != "UPKEY1" {
		t.Fatalf("stored %q registered %q", stored, registered)
	}
}

func TestSettingsSince(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "9")
		writeJSON(w, 200, map[string]any{"tagColors": map[string]any{"value": []any{}, "version": 8}})
	}))
	ctx := t.Context()
	got, v, err := env.Settings(ctx, Since(7))
	if err != nil {
		t.Fatal(err)
	}
	if v != 9 || len(got) != 1 {
		t.Fatalf("got %v version %d", got, v)
	}
	if q := rec.all()[0].Query.Get("since"); q != "7" {
		t.Fatalf("since = %q, want 7", q)
	}
	if _, _, err := env.Settings(ctx); err != nil {
		t.Fatal(err)
	}
	if rec.all()[1].Query.Has("since") {
		t.Fatal("since sent without Since")
	}
	if _, err := env.Setting(ctx, "tagColors", Since(7)); err == nil {
		t.Fatal("Setting accepted Since")
	}
	if rec.count() != 2 {
		t.Fatalf("%d requests, want 2", rec.count())
	}
}

func TestCollectionIfModified(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Modified-Since-Version") == "5" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		writeJSON(w, 200, map[string]any{"key": "COLL0001", "version": 6, "data": map[string]any{"key": "COLL0001", "name": "Papers"}})
	}))
	ctx := t.Context()
	if _, err := env.CollectionIfModified(ctx, "COLL0001", 5); !errors.Is(err, ErrNotModified) {
		t.Fatalf("err = %v, want ErrNotModified", err)
	}
	col, err := env.CollectionIfModified(ctx, "COLL0001", 4)
	if err != nil || col.Version != 6 {
		t.Fatalf("col %+v err %v", col, err)
	}
	if _, err := env.Collection(ctx, "COLL0001"); err != nil {
		t.Fatal(err)
	}
	if h := rec.all()[2].Header.Get("If-Modified-Since-Version"); h != "" {
		t.Fatalf("Collection sent If-Modified-Since-Version %q", h)
	}
	if _, err := env.CollectionIfModified(ctx, "..", 1); err == nil {
		t.Fatal("dot key accepted")
	}
}
