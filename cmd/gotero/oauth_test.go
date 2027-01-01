package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// The base string example of RFC 5849 section 3.4.1.1.
func TestOAuthSignatureBase(t *testing.T) {
	p := url.Values{
		"b5": {"=%3D"}, "a3": {"a", "2 q"}, "c@": {""}, "a2": {"r b"}, "c2": {""},
		"oauth_consumer_key": {"9djdj82h48djs9d2"}, "oauth_token": {"kkk9d7dh3k39sjv7"}, "oauth_signature_method": {"HMAC-SHA1"},
		"oauth_timestamp": {"137131201"}, "oauth_nonce": {"7d8f3e4a"},
	}
	want := "POST&http%3A%2F%2Fexample.com%2Frequest&a2%3Dr%2520b%26a3%3D2%2520q%26a3%3Da%26b5%3D%253D%25253D%26c%2540%3D%26c2%3D" +
		"%26oauth_consumer_key%3D9djdj82h48djs9d2%26oauth_nonce%3D7d8f3e4a%26oauth_signature_method%3DHMAC-SHA1" +
		"%26oauth_timestamp%3D137131201%26oauth_token%3Dkkk9d7dh3k39sjv7"
	if got := signatureBase("POST", "http://example.com/request", p); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// The signed requests of RFC 5849 section 1.2 and OAuth Core 1.0a appendix
// A.5.
func TestOAuthSignature(t *testing.T) {
	params := func(consumer, token, timestamp, nonce string, extra ...string) url.Values {
		p := url.Values{"oauth_consumer_key": {consumer}, "oauth_signature_method": {"HMAC-SHA1"}, "oauth_timestamp": {timestamp}, "oauth_nonce": {nonce}}
		if token != "" {
			p.Set("oauth_token", token)
		}
		for i := 0; i < len(extra); i += 2 {
			p.Set(extra[i], extra[i+1])
		}
		return p
	}
	tests := []struct {
		method, uri, consumerSecret, tokenSecret, want string
		params                                         url.Values
	}{
		{"POST", "https://photos.example.net/initiate", "kd94hf93k423kf44", "", "74KNZJeDHnMBp0EMJ9ZHt/XKycU=",
			params("dpf43f3p2l4k3l03", "", "137131200", "wIjqoS", "oauth_callback", "http://printer.example.com/ready")},
		{"POST", "https://photos.example.net/token", "kd94hf93k423kf44", "hdhd0244k9j7ao03", "gKgrFCywp7rO0OXSjdot/IHF7IU=",
			params("dpf43f3p2l4k3l03", "hh5s93j4hdidpola", "137131201", "walatlh", "oauth_verifier", "hfdp7dh39dks9884")},
		{"GET", "http://photos.example.net/photos", "kd94hf93k423kf44", "pfkkdhi9sl3r4s00", "tR3+Ty81lMeYAr/Fid0kMTYa/WM=",
			params("dpf43f3p2l4k3l03", "nnch734d00sl2jdk", "1191242096", "kllo9940pd9333jh", "oauth_version", "1.0", "file", "vacation.jpg", "size", "original")},
	}
	for _, tt := range tests {
		if got := signature(tt.method, tt.uri, tt.params, tt.consumerSecret, tt.tokenSecret); got != tt.want {
			t.Errorf("%s %s: got %s, want %s", tt.method, tt.uri, got, tt.want)
		}
	}
}

const (
	clientKey    = "ClientKeyAbc"
	clientSecret = "ClientSecretXyz"
	requestToken = "RequestTokenDef"
	tokenSecret  = "TokenSecretGhi"
	verifier     = "Verifier123"
)

// oauthHeader checks a request's OAuth header and signature, and returns its
// parameters.
func oauthHeader(t *testing.T, r *http.Request, base, secret string) url.Values {
	t.Helper()
	list, ok := strings.CutPrefix(r.Header.Get("Authorization"), "OAuth ")
	if !ok {
		t.Errorf("Authorization %q", r.Header.Get("Authorization"))
	}
	p := url.Values{}
	for _, part := range strings.Split(list, ", ") {
		name, value, _ := strings.Cut(part, "=")
		v, err := url.PathUnescape(strings.Trim(value, `"`))
		if err != nil {
			t.Error(err)
		}
		p.Set(name, v)
	}
	got := p.Get("oauth_signature")
	p.Del("oauth_signature")
	if want := signature(r.Method, base+r.URL.Path, p, clientSecret, secret); got != want || p.Get("oauth_consumer_key") != clientKey ||
		p.Get("oauth_nonce") == "" || p.Get("oauth_timestamp") == "" {
		t.Errorf("%s: signature %q, want %q, parameters %v", r.URL.Path, got, want, p)
	}
	return p
}

// serveOAuth adds the three OAuth endpoints to a fake Zotero. It returns the
// callback the request token was asked for.
func serveOAuth(t *testing.T, z *fakeZoteroWeb) (callback func() string) {
	t.Helper()
	var asked string
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("POST /oauth/request", func(w http.ResponseWriter, r *http.Request) {
		asked = oauthHeader(t, r, srv.URL, "").Get("oauth_callback")
		io.WriteString(w, "oauth_token="+requestToken+"&oauth_token_secret="+tokenSecret+"&oauth_callback_confirmed=true")
	})
	mux.HandleFunc("POST /oauth/access", func(w http.ResponseWriter, r *http.Request) {
		z.accessAsked.Add(1)
		p := oauthHeader(t, r, srv.URL, tokenSecret)
		if p.Get("oauth_token") != requestToken || p.Get("oauth_verifier") != verifier {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, "oauth_token_secret="+savedKey)
			return
		}
		user := "&userID=42&username=jane"
		if z.anonymous {
			user = ""
		}
		io.WriteString(w, "oauth_token=x&oauth_token_secret="+savedKey+user)
	})
	mux.Handle("/", z)
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	set(t, &zoteroWeb, srv.URL)
	set(t, &zoteroAPI, srv.URL)
	set(t, &oauthClientKey, clientKey)
	set(t, &oauthClientSecret, clientSecret)
	return func() string { return asked }
}

// browser plays the user: it follows each query to the callback and returns
// what the last one answered.
func browser(t *testing.T, callback func() string, opened *string, queries ...string) <-chan string {
	t.Helper()
	answer := make(chan string, 1)
	set(t, &openBrowser, func(u string) error {
		*opened = u
		go func() {
			var last string
			for _, q := range queries {
				resp, err := http.Get(callback() + q)
				if err != nil {
					last = err.Error()
					continue
				}
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				last = resp.Status + " " + string(b)
			}
			answer <- last
		}()
		return nil
	})
	return answer
}

const approved = "?oauth_token=" + requestToken + "&oauth_verifier=" + verifier

func TestLoginWithOAuth(t *testing.T) {
	path := useConfig(t)
	z := serveZotero(t)
	callback := serveOAuth(t, z)
	var opened string
	answer := browser(t, callback, &opened,
		"?oauth_token=Wrong&oauth_verifier=x", "/other"+approved, approved)
	code, out, errs := runCLI(t, "login")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if got := <-answer; !strings.HasPrefix(got, "200 OK ") || !strings.Contains(got, "<h1>Signed in</h1>") || strings.Contains(got, "{{") || strings.Contains(got, verifier) {
		t.Errorf("callback answered %q", got)
	}
	u, err := url.Parse(callback())
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || len(u.Path) < 20 {
		t.Errorf("callback %q", callback())
	}
	want := "/oauth/authorize?library_access=1&name=gotero&notes_access=1&oauth_token=" + requestToken + "&write_access=1"
	if !strings.HasSuffix(opened, want) || !strings.Contains(errs, opened) {
		t.Errorf("opened %q", opened)
	}
	if got := readConfig(t, path); got.APIKey != savedKey || got.UserID != "42" || got.Username != "jane" || !got.OAuth {
		t.Errorf("saved %+v", got)
	}
	for _, secret := range []string{savedKey, clientSecret, tokenSecret, verifier} {
		if strings.Contains(out+errs, secret) {
			t.Errorf("printed a secret:\n%s%s", out, errs)
		}
	}
	// The listener is gone.
	if resp, err := http.Get(callback() + approved); err == nil {
		resp.Body.Close()
		t.Error("still listening")
	}
}

func TestLoginWithOAuthClientFromTheEnvironment(t *testing.T) {
	useConfig(t)
	z := serveZotero(t)
	callback := serveOAuth(t, z)
	set(t, &oauthClientKey, "")
	set(t, &oauthClientSecret, "")
	t.Setenv("ZOTERO_OAUTH_CLIENT_KEY", "  "+clientKey+"\r\n")
	t.Setenv("ZOTERO_OAUTH_CLIENT_SECRET", " "+clientSecret+"\n")
	var opened string
	browser(t, callback, &opened, approved)
	if code, _, errs := runCLI(t, "login"); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
}

func TestOAuthProblem(t *testing.T) {
	for problem, want := range map[string]string{
		"consumer_key_unknown": "does not know this OAuth client key",
		"signature_invalid":    "client secret is probably wrong",
		savedKey:               "401 Unauthorized",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, "oauth_problem="+problem)
		}))
		_, err := oauthSigner{clientKey, clientSecret}.post(t.Context(), srv.URL, "", "", nil)
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), savedKey) {
			t.Errorf("%s: %v", problem, err)
		}
	}
}

func TestLoginWithOAuthFailures(t *testing.T) {
	t.Run("refused by zotero", func(t *testing.T) {
		path := useConfig(t)
		callback := serveOAuth(t, serveZotero(t))
		var opened string
		browser(t, callback, &opened, "?oauth_token="+requestToken+"&oauth_verifier=wrong")
		code, _, errs := runCLI(t, "login")
		if code != 1 || !strings.Contains(errs, "401") || strings.Contains(errs, savedKey) || readConfig(t, path).APIKey != "" {
			t.Fatalf("exit %d: %s", code, errs)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		useConfig(t)
		serveOAuth(t, serveZotero(t))
		set(t, &loginTimeout, 20*time.Millisecond)
		code, _, errs := runCLI(t, "login")
		if code != 1 || !strings.Contains(errs, "no answer from the browser") {
			t.Fatalf("exit %d: %s", code, errs)
		}
	})
	t.Run("interrupted", func(t *testing.T) {
		useConfig(t)
		serveOAuth(t, serveZotero(t))
		ctx, cancel := context.WithCancel(t.Context())
		set(t, &openBrowser, func(string) error { cancel(); return nil })
		var out, errb bytes.Buffer
		if code := run(ctx, []string{"login"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "canceled") {
			t.Fatalf("exit %d: %s", code, errb.String())
		}
	})
}

// Zotero sends the browser back without a verifier when access is not given.
func TestLoginWithOAuthDenied(t *testing.T) {
	path := useConfig(t)
	z := serveZotero(t)
	callback := serveOAuth(t, z)
	set(t, &loginTimeout, 2*time.Second)
	var opened string
	answer := browser(t, callback, &opened, "?oauth_token="+requestToken)
	code, out, errs := runCLI(t, "login")
	if code != 1 || !strings.Contains(errs, "not approved") || strings.Contains(out, "Signed in") {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	if got := <-answer; !strings.HasPrefix(got, "200 OK ") || !strings.Contains(got, "<h1>Not signed in</h1>") {
		t.Errorf("callback answered %q", got)
	}
	if z.accessAsked.Load() != 0 || readConfig(t, path).APIKey != "" {
		t.Error("went on after the refusal")
	}
}

// A callback for another request token changes nothing: gotero keeps waiting.
func TestLoginWithOAuthWrongToken(t *testing.T) {
	path := useConfig(t)
	z := serveZotero(t)
	callback := serveOAuth(t, z)
	ctx, cancel := context.WithCancel(t.Context())
	var answers []string
	set(t, &openBrowser, func(string) error {
		go func() {
			defer cancel() // the user gives up
			for _, q := range []string{"?oauth_token=Wrong&oauth_verifier=" + verifier, "?oauth_token=Wrong", "?oauth_verifier=" + verifier} {
				resp, err := http.Get(callback() + q)
				if err != nil {
					t.Error(err)
					return
				}
				resp.Body.Close()
				answers = append(answers, resp.Status)
			}
		}()
		return nil
	})
	var out, errb bytes.Buffer
	if code := run(ctx, []string{"login"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "canceled") {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	<-ctx.Done()
	if !slices.Equal(answers, []string{"404 Not Found", "404 Not Found", "404 Not Found"}) {
		t.Errorf("answers %q", answers)
	}
	if z.accessAsked.Load() != 0 || readConfig(t, path).APIKey != "" {
		t.Error("accepted a wrong token")
	}
}
