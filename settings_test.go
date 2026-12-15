package gotero

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

const settingsBody = `{"tagColors":{"value":[{"name":"todo","color":"#FF6666"}],"version":12},"lastPageIndex_u_ABCD2345":{"value":5,"version":30}}`

func settingsHandler() http.HandlerFunc {
	return conditional(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "42")
		switch {
		case strings.HasSuffix(r.URL.Path, "/settings"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(settingsBody))
		case strings.HasSuffix(r.URL.Path, "/settings/tagColors"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"value":[{"name":"todo","color":"#FF6666"}],"version":12}`))
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestSettingsReturnsEverySettingAndTheLibraryVersion(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(settingsHandler()))

	got, version, err := env.Settings(t.Context())
	if err != nil || version != 42 || len(got) != 2 {
		t.Fatalf("Settings = %v, %d, %v", got, version, err)
	}
	var colors []map[string]string
	if err := json.Unmarshal(got["tagColors"].Value, &colors); err != nil || len(colors) != 1 || colors[0]["name"] != "todo" || got["tagColors"].Version != 12 {
		t.Fatalf("tagColors = %+v (%v)", got["tagColors"], err)
	}
	if string(got["lastPageIndex_u_ABCD2345"].Value) != "5" || got["lastPageIndex_u_ABCD2345"].Version != 30 {
		t.Fatalf("lastPageIndex = %+v", got["lastPageIndex_u_ABCD2345"])
	}
	r := rec.all()[0]
	if r.Method != "GET" || r.Path != "/groups/1/settings" || len(r.Query) != 0 || r.Header.Get("If-Modified-Since-Version") != "" {
		t.Fatalf("request %s %s %v %v", r.Method, r.Path, r.Query, r.Header)
	}
}

func TestSettingsOfAnEmptyLibraryIsANonNilMap(t *testing.T) {
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "3")
		w.WriteHeader(http.StatusOK)
	}))
	got, version, err := env.Settings(t.Context())
	if err != nil || got == nil || len(got) != 0 || version != 3 {
		t.Fatalf("Settings = %#v, %d, %v", got, version, err)
	}
}

func TestSettingReadsOneAndMissingIsNotFound(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(settingsHandler()))
	ctx := t.Context()

	s, err := env.Setting(ctx, "tagColors")
	if err != nil || s.Version != 12 || !strings.Contains(string(s.Value), `"#FF6666"`) {
		t.Fatalf("Setting = %+v, %v", s, err)
	}
	if r := rec.all()[0]; r.Method != "GET" || r.Path != "/groups/1/settings/tagColors" {
		t.Fatalf("request %s %s", r.Method, r.Path)
	}
	if _, err := env.Setting(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing setting err = %v, want ErrNotFound", err)
	}
	before := rec.count()
	if _, err := env.Setting(ctx, ""); err == nil || rec.count() != before {
		t.Fatalf("an empty key must fail without a request (err %v)", err)
	}
}

func TestSettingsUseTheUserPrefixForUserLibraries(t *testing.T) {
	rec := &recorder{}
	env := newEnvFor(t, Library{Type: UserLibrary, ID: "5"}, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "9")
		w.WriteHeader(http.StatusNoContent)
	}))
	ctx := t.Context()
	val := json.RawMessage(`1`)

	_, _, _ = env.Settings(ctx)
	_, _ = env.Setting(ctx, "k")
	if _, err := env.SetSettings(ctx, map[string]Setting{"k": {Value: val}}, IfVersion(9)); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DeleteSetting(ctx, "k", IfVersion(9)); err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /users/5/settings", "GET /users/5/settings/k", "POST /users/5/settings", "DELETE /users/5/settings"}
	reqs := rec.all()
	if len(reqs) != len(want) {
		t.Fatalf("server saw %d requests, want %d", len(reqs), len(want))
	}
	for i, r := range reqs {
		if got := r.Method + " " + r.Path; got != want[i] {
			t.Errorf("request %d = %s, want %s", i, got, want[i])
		}
	}
}

func TestConditionalSettingsReads(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(settingsHandler()))
	ctx := t.Context()

	_, version, err := env.Settings(ctx, IfModifiedSince(41))
	if err != nil || version != 42 {
		t.Fatalf("Settings(41) = %d, %v", version, err)
	}
	got, version, err := env.Settings(ctx, IfModifiedSince(42))
	requireNotModified(t, err)
	if got != nil || version != 0 {
		t.Fatalf("a 304 returned %v, %d", got, version)
	}
	_, err = env.Setting(ctx, "tagColors", IfModifiedSince(42))
	requireNotModified(t, err)

	reqs := rec.all()
	if len(reqs) != 3 {
		t.Fatalf("server saw %d requests, want 3 (a 304 is not retried)", len(reqs))
	}
	for i, want := range []string{"41", "42", "42"} {
		if got := reqs[i].Header.Get("If-Modified-Since-Version"); got != want || len(reqs[i].Query) != 0 {
			t.Errorf("request %d: header %q query %v, want header %q and no query", i, got, reqs[i].Query, want)
		}
	}
}

func TestSetSettingsPostsValuesUnderTheLibraryVersion(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "31")
		w.WriteHeader(http.StatusNoContent)
	}))
	v, err := env.SetSettings(t.Context(), map[string]Setting{
		"tagColors":                {Value: json.RawMessage(`[{"name":"todo","color":"#FF6666"}]`), Version: 12},
		"lastPageIndex_u_ABCD2345": {Value: json.RawMessage(`5`)},
	}, IfVersion(30))
	if err != nil || v != 31 {
		t.Fatalf("SetSettings = %d, %v", v, err)
	}
	reqs := rec.all()
	if len(reqs) != 1 {
		t.Fatalf("server saw %d requests, want 1", len(reqs))
	}
	r := reqs[0]
	if r.Method != "POST" || r.Path != "/groups/1/settings" || len(r.Query) != 0 {
		t.Fatalf("request %s %s %v", r.Method, r.Path, r.Query)
	}
	if r.Header.Get("If-Unmodified-Since-Version") != "30" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Zotero-Write-Token") != "" {
		t.Fatalf("headers %v", r.Header)
	}
	var sent map[string]map[string]json.RawMessage
	if err := json.Unmarshal(r.Body, &sent); err != nil {
		t.Fatalf("body %s: %v", r.Body, err)
	}
	if len(sent) != 2 || string(sent["tagColors"]["version"]) != "12" || !strings.Contains(string(sent["tagColors"]["value"]), "#FF6666") {
		t.Fatalf("body %s", r.Body)
	}
	if string(sent["lastPageIndex_u_ABCD2345"]["value"]) != "5" {
		t.Fatalf("body %s", r.Body)
	}
	if _, has := sent["lastPageIndex_u_ABCD2345"]["version"]; has {
		t.Fatalf("a Setting with Version 0 must send no version: %s", r.Body)
	}
}

func TestSetSettingsFetchesTheLibraryVersionWhenNoneIsGiven(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Last-Modified-Version", "77")
			writeJSON(w, 200, []any{})
			return
		}
		w.Header().Set("Last-Modified-Version", "78")
		w.WriteHeader(http.StatusNoContent)
	}))
	v, err := env.SetSettings(t.Context(), map[string]Setting{"k": {Value: json.RawMessage(`"v"`)}})
	if err != nil || v != 78 {
		t.Fatalf("SetSettings = %d, %v", v, err)
	}
	reqs := rec.all()
	if len(reqs) != 2 || reqs[0].Method != "GET" || reqs[1].Method != "POST" || reqs[1].Header.Get("If-Unmodified-Since-Version") != "77" {
		t.Fatalf("want a version lookup then a POST under 77, got %+v", reqs)
	}
}

func TestSetSettingsMaps412AndRefusesBadInputWithoutARequest(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Library has been modified since specified version", http.StatusPreconditionFailed)
	}))
	ctx := t.Context()

	if _, err := env.SetSettings(ctx, map[string]Setting{"k": {Value: json.RawMessage(`1`)}}, IfVersion(5)); !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("err = %v, want ErrPreconditionFailed", err)
	}
	before := rec.count()
	if _, err := env.SetSettings(ctx, map[string]Setting{"k": {}}, IfVersion(5)); err == nil {
		t.Fatal("a setting with no value must be refused")
	}
	if _, err := env.SetSettings(ctx, map[string]Setting{"": {Value: json.RawMessage(`1`)}}, IfVersion(5)); err == nil {
		t.Fatal("a setting with no key must be refused")
	}
	if v, err := env.SetSettings(ctx, nil, IfVersion(5)); err != nil || v != 5 {
		t.Fatalf("an empty write = %d, %v, want a no-op", v, err)
	}
	if rec.count() != before {
		t.Fatalf("refused writes sent %d requests", rec.count()-before)
	}
}

func TestDeleteSettingSendsSettingKeyUnderTheLibraryVersion(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Last-Modified-Version", "70")
			writeJSON(w, 200, []any{})
			return
		}
		w.Header().Set("Last-Modified-Version", "71")
		w.WriteHeader(http.StatusNoContent)
	}))
	ctx := t.Context()

	v, err := env.DeleteSetting(ctx, "tagColors", IfVersion(66))
	if err != nil || v != 71 {
		t.Fatalf("DeleteSetting = %d, %v", v, err)
	}
	r := rec.all()[0]
	if r.Method != "DELETE" || r.Path != "/groups/1/settings" || r.Query.Get("settingKey") != "tagColors" || r.Header.Get("If-Unmodified-Since-Version") != "66" {
		t.Fatalf("request %s %s %v %q", r.Method, r.Path, r.Query, r.Header.Get("If-Unmodified-Since-Version"))
	}

	if _, err := env.DeleteSetting(ctx, "tagColors"); err != nil {
		t.Fatal(err)
	}
	reqs := rec.all()
	if len(reqs) != 3 || reqs[1].Method != "GET" || reqs[2].Method != "DELETE" || reqs[2].Header.Get("If-Unmodified-Since-Version") != "70" {
		t.Fatalf("without IfVersion want a lookup then a delete under 70, got %+v", reqs[1:])
	}

	before := rec.count()
	if _, err := env.DeleteSetting(ctx, ""); err == nil || rec.count() != before {
		t.Fatalf("an empty key must fail without a request (err %v)", err)
	}
}

func TestDeleteSettingMaps412(t *testing.T) {
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "stale", http.StatusPreconditionFailed)
	}))
	if _, err := env.DeleteSetting(t.Context(), "tagColors", IfVersion(3)); !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("err = %v, want ErrPreconditionFailed", err)
	}
}

func TestSetSettingsTreatsJSONNullAsMissing(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	ctx := t.Context()
	for _, v := range []string{"null", " null\n", "\t", ""} {
		if _, err := env.SetSettings(ctx, map[string]Setting{"k": {Value: json.RawMessage(v)}}, IfVersion(5)); err == nil {
			t.Errorf("SetSettings with value %q succeeded", v)
		}
	}
	if rec.count() != 0 {
		t.Fatalf("refused settings sent %d requests", rec.count())
	}
	for _, v := range []string{"0", "false", `""`, "[]", "{}"} {
		if _, err := env.SetSettings(ctx, map[string]Setting{"k": {Value: json.RawMessage(v)}}, IfVersion(5)); err != nil {
			t.Errorf("SetSettings with value %s = %v", v, err)
		}
	}
}

func TestSettingKeysThatAreNotPlainNamesAreRefusedWithoutARequest(t *testing.T) {
	rec := &recorder{}
	env := newEnv(t, rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified-Version", "9")
		writeJSON(w, http.StatusOK, map[string]any{})
	}))
	ctx := t.Context()
	for _, key := range []string{"a,tagColors", "a b", "a/b", "..", ".", "a.b", "a%2Cb", "tag-colors", "é"} {
		if _, err := env.DeleteSetting(ctx, key, IfVersion(9)); err == nil {
			t.Errorf("DeleteSetting(%q) succeeded", key)
		}
		if _, err := env.SetSettings(ctx, map[string]Setting{key: {Value: json.RawMessage(`1`)}}, IfVersion(9)); err == nil {
			t.Errorf("SetSettings(%q) succeeded", key)
		}
		if _, err := env.Setting(ctx, key); err == nil {
			t.Errorf("Setting(%q) succeeded", key)
		}
	}
	if n := rec.count(); n != 0 {
		t.Fatalf("refused keys sent %d requests", n)
	}
	for _, key := range []string{"tagColors", "lastPageIndex_u_ABCD2345", "A_9"} {
		if _, err := env.DeleteSetting(ctx, key, IfVersion(9)); err != nil {
			t.Errorf("DeleteSetting(%q) = %v", key, err)
		}
	}
}
