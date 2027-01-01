package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// The OAuth client of released binaries, set with -ldflags "-X
// main.oauthClientKey=...". A secret inside a binary is not confidential.
var oauthClientKey, oauthClientSecret string

// signinPage is what the browser shows after zotero.org sends it back.
//
//go:embed signin.html
var signinPage string

var loginTimeout = 5 * time.Minute

// oauthClient returns the registered client from the environment or the build,
// or empty strings when there is none.
func oauthClient() (key, secret string) {
	key, secret = os.Getenv("ZOTERO_OAUTH_CLIENT_KEY"), os.Getenv("ZOTERO_OAUTH_CLIENT_SECRET")
	if key == "" || secret == "" {
		key, secret = oauthClientKey, oauthClientSecret
	}
	// A pasted value often brings a space or a line end along.
	key, secret = strings.TrimSpace(key), strings.TrimSpace(secret)
	if key == "" || secret == "" {
		return "", ""
	}
	return key, secret
}

// escape is the percent encoding of RFC 3986, which OAuth signs with.
func escape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// signatureBase is the string a request is signed over, RFC 5849 section
// 3.4.1. uri has no query; its parameters are in params.
func signatureBase(method, uri string, params url.Values) string {
	var pairs [][2]string
	for name, values := range params {
		for _, v := range values {
			pairs = append(pairs, [2]string{escape(name), escape(v)})
		}
	}
	slices.SortFunc(pairs, func(a, b [2]string) int { return slices.Compare(a[:], b[:]) })
	joined := make([]string, len(pairs))
	for i, p := range pairs {
		joined[i] = p[0] + "=" + p[1]
	}
	return method + "&" + escape(uri) + "&" + escape(strings.Join(joined, "&"))
}

// signature is the HMAC-SHA1 signature of a request, RFC 5849 section 3.4.2.
func signature(method, uri string, params url.Values, consumerSecret, tokenSecret string) string {
	mac := hmac.New(sha1.New, []byte(escape(consumerSecret)+"&"+escape(tokenSecret)))
	io.WriteString(mac, signatureBase(method, uri, params))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

type oauthSigner struct{ clientKey, clientSecret string }

// post sends a signed request and parses the form it answers with. The answer
// can hold the API key, so it never reaches an error.
func (o oauthSigner) post(ctx context.Context, endpoint, token, tokenSecret string, extra url.Values) (url.Values, error) {
	params := url.Values{
		"oauth_consumer_key": {o.clientKey}, "oauth_nonce": {rand.Text()}, "oauth_signature_method": {"HMAC-SHA1"},
		"oauth_timestamp": {strconv.FormatInt(time.Now().Unix(), 10)}, "oauth_version": {"1.0"},
	}
	if token != "" {
		params.Set("oauth_token", token)
	}
	maps.Copy(params, extra)
	params.Set("oauth_signature", signature(http.MethodPost, endpoint, params, o.clientSecret, tokenSecret))
	header := make([]string, 0, len(params))
	for _, name := range slices.Sorted(maps.Keys(params)) {
		header = append(header, name+`="`+escape(params.Get(name))+`"`)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "OAuth "+strings.Join(header, ", "))
	req.Header.Set("User-Agent", userAgent)
	resp, err := webClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		// Only these fixed texts are shown, never the answer itself.
		switch form, _ := url.ParseQuery(string(body)); form.Get("oauth_problem") {
		case "consumer_key_unknown":
			return nil, errors.New("zotero.org does not know this OAuth client key")
		case "signature_invalid":
			return nil, errors.New("zotero.org refused the signature; the OAuth client secret is probably wrong")
		}
		return nil, fmt.Errorf("zotero.org answered %d %s to the sign-in request", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	form, err := url.ParseQuery(string(body))
	if err != nil || form.Get("oauth_token_secret") == "" {
		return nil, errors.New("zotero.org gave an unexpected answer to the sign-in request")
	}
	return form, nil
}

// oauthLogin signs the user in through the browser with OAuth 1.0a and returns
// the API key, which Zotero sends as the access token secret.
func oauthLogin(ctx context.Context, stderr io.Writer, clientKey, clientSecret string) (apiKey, userID, username string, err error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", "", "", fmt.Errorf("listen for the browser's answer: %w", err)
	}
	defer ln.Close()
	path := "/" + rand.Text()

	signer := oauthSigner{clientKey, clientSecret}
	request, err := signer.post(ctx, zoteroWeb+"/oauth/request", "", "", url.Values{"oauth_callback": {"http://" + ln.Addr().String() + path}})
	if err != nil {
		return "", "", "", err
	}
	token := request.Get("oauth_token")
	if token == "" {
		return "", "", "", errors.New("zotero.org gave an unexpected answer to the sign-in request")
	}

	// The callback sends the verifier, or "" when access was not given.
	answer := make(chan string, 1)
	var answered atomic.Bool // only the first callback counts
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != path || q.Get("oauth_token") != token || answered.Swap(true) {
			http.NotFound(w, r)
			return
		}
		verifier, title, text := q.Get("oauth_verifier"), "Signed in", "You can close this tab."
		if verifier == "" {
			title, text = "Not signed in", "gotero was not given access. You can close this tab."
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
		strings.NewReplacer("{{title}}", title, "{{text}}", text).WriteString(w, signinPage)
		answer <- verifier
	})}
	go srv.Serve(ln)
	// Shutdown lets the page reach the browser before the program moves on.
	stop := func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if srv.Shutdown(sctx) != nil {
			srv.Close()
		}
	}
	defer stop()

	page := zoteroWeb + "/oauth/authorize?" + url.Values{
		"oauth_token": {token}, "name": {"gotero"}, "library_access": {"1"}, "notes_access": {"1"}, "write_access": {"1"},
	}.Encode()
	showPage(stderr, "Sign in at zotero.org:", page)

	var verifier string
	select {
	case verifier = <-answer:
	case <-ctx.Done():
		return "", "", "", ctx.Err()
	case <-time.After(loginTimeout):
		return "", "", "", fmt.Errorf("no answer from the browser in %s; run 'gotero login' again", loginTimeout)
	}
	stop()
	if verifier == "" {
		return "", "", "", errors.New("the sign-in was not approved at zotero.org")
	}

	access, err := signer.post(ctx, zoteroWeb+"/oauth/access", token, request.Get("oauth_token_secret"), url.Values{"oauth_verifier": {verifier}})
	if err != nil {
		return "", "", "", err
	}
	return access.Get("oauth_token_secret"), access.Get("userID"), access.Get("username"), nil
}
