package gotero

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
		if r.URL.Path == "/api/local/authorize" && r.Header.Get("Zotero-API-Key") != "" {
			w.WriteHeader(http.StatusUnauthorized) // a stale key blocks a new one
			return
		}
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

	// A client that already holds a (possibly used-up) key can still ask for
	// a new one: authorize never sends it.
	deny = false
	keyed := newLocalEnv(t, h, WithLocalKey("used-up-key"))
	if k, err := keyed.AuthorizeLocal(ctx, "my app"); err != nil || k.Key != testLocalKey {
		t.Fatalf("authorize with a stale key: %+v %v", k, err)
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

func TestAuthorizeLocalDoesNotRetryTooManyDialogs(t *testing.T) {
	rec := &recorder{}
	mux, h := localWriteServer(t, rec, testServerID)
	var calls atomic.Int32
	mux.HandleFunc("POST /api/local/authorize", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	env := newLocalEnv(t, h, WithLocal())
	if _, err := env.AuthorizeLocal(t.Context(), "my app"); !errors.Is(err, ErrTooManyRequests) {
		t.Fatalf("err = %v, want ErrTooManyRequests", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("authorize sent %d times; each retry would open another dialog", calls.Load())
	}
}

func TestConcurrentLocalWritesLookUpTheServerIDOnce(t *testing.T) {
	rec := &recorder{}
	mux, h := localWriteServer(t, rec, testServerID)
	mux.HandleFunc("DELETE /api/users/0/collections", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "2")
		w.WriteHeader(http.StatusNoContent)
	})
	env := newLocalEnv(t, h, WithLocalKey(testLocalKey))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := env.DeleteCollections(t.Context(), []string{"COLL0001"}, IfVersion(1)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	lookups := 0
	for _, r := range rec.all() {
		if r.Path == "/api/" {
			lookups++
		}
	}
	if lookups != 1 {
		t.Fatalf("%d server ID lookups, want 1", lookups)
	}
}

func TestLocalServerIDIsLookedUpAgainAfter412(t *testing.T) {
	rec := &recorder{}
	var id atomic.Value
	id.Store("FIRSTID1")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Zotero-Server-ID", id.Load().(string))
	})
	mux.HandleFunc("DELETE /api/users/0/collections", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Zotero-Server-ID") != id.Load().(string) {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	env := newLocalEnv(t, rec.wrap(mux.ServeHTTP), WithLocalKey(testLocalKey))
	ctx := t.Context()
	del := func() error { _, err := env.DeleteCollections(ctx, []string{"COLL0001"}, IfVersion(1)); return err }
	if err := del(); err != nil {
		t.Fatal(err)
	}
	id.Store("SECONDID") // Zotero restarted with another ID
	if err := del(); !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("err = %v, want ErrPreconditionFailed", err)
	}
	if err := del(); err != nil {
		t.Fatalf("write after 412 did not pick up the new server ID: %v", err)
	}
}

func TestLocalWriteCredentialsStayOnTheAPIHost(t *testing.T) {
	var elsewhere []http.Header
	var mu sync.Mutex
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		elsewhere = append(elsewhere, r.Header.Clone())
		mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/upload") {
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(other.Close)

	rec := &recorder{}
	mux, h := localWriteServer(t, rec, testServerID)
	mux.HandleFunc("DELETE /api/users/0/collections", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/moved", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("GET /api/items/new", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"itemType": "attachment", "linkMode": "imported_file", "title": "", "contentType": "", "filename": ""})
	})
	mux.HandleFunc("POST /api/users/0/items", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"success": map[string]string{"0": "LOCAL001"}, "successful": map[string]any{}, "unchanged": map[string]any{}, "failed": map[string]any{}})
	})
	mux.HandleFunc("POST /api/users/0/items/LOCAL001/file", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("upload") != "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, 200, map[string]any{"url": other.URL + "/upload/K", "uploadKey": "K", "contentType": "application/pdf"})
	})
	env := newLocalEnv(t, h, WithLocalKey(testLocalKey))
	ctx := t.Context()

	_, _ = env.DeleteCollections(ctx, []string{"COLL0001"}, IfVersion(1))
	path := filepath.Join(t.TempDir(), "a.pdf")
	if err := os.WriteFile(path, []byte("%PDF"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = env.UploadAttachments(ctx, []string{path}, "")

	mu.Lock()
	defer mu.Unlock()
	if len(elsewhere) == 0 {
		t.Fatal("nothing reached the other host; the test proves nothing")
	}
	for _, hd := range elsewhere {
		if hd.Get("Zotero-API-Key") != "" || hd.Get("Zotero-Server-ID") != "" {
			t.Fatalf("local write credentials reached another host: %v", hd)
		}
	}
}
