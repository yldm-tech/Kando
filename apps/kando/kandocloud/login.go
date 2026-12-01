package kandocloud

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"kando/apps/kando/locales"

	"golang.org/x/oauth2"
)

// Tokens is a sign-in: the access token, which Kando Cloud's endpoints take for 15 minutes, when it expires, and the refresh token, which gets new ones for 90 days and is rotated on each use. Only the refresh token is kept across launches; the access token lives in memory.
type Tokens struct {
	Access  string
	Expires time.Time
	Refresh string
}

// Valid reports whether t can be used: it has a refresh token, which gets an access token when there is none.
func (t Tokens) Valid() bool { return t.Refresh != "" }

// Browser is how a sign-in reaches the user: Open opens the sign-in page in the browser, and Language, a tag of locales.Interface, is the language of the page the browser lands on once it is done. Language is read on the loopback server's goroutine, so it is a tag rather than a scope.
type Browser struct {
	Open     func(link string) error
	Language string
}

// callbackPath is the loopback redirect's path.
const callbackPath = "/callback"

// Login signs in to Kando Cloud in the browser: it listens on a loopback port, opens GET /v1/auth/authorize with that redirect, a PKCE challenge (S256) and a state, waits for the browser to come back with a code and the same state, and exchanges the code with the verifier (RFC 8252 for native apps). ctx bounds the whole of it, the user's time in the browser included. Open's error comes back as it is, so the caller can tell the browser not opening from the rest.
func Login(ctx context.Context, cfg Config, b Browser) (Tokens, error) {
	cfg = cfg.withDefaults()
	if b.Open == nil {
		return Tokens{}, errors.New("kandocloud: no way to open the browser")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Tokens{}, err
	}
	redirect := fmt.Sprintf("http://127.0.0.1:%d%s", ln.Addr().(*net.TCPAddr).Port, callbackPath)
	verifier := oauth2.GenerateVerifier()
	state := randomState()
	q := url.Values{
		"redirect_uri":          {redirect},
		"code_challenge":        {oauth2.S256ChallengeFromVerifier(verifier)},
		"code_challenge_method": {"S256"},
		"state":                 {state},
		"provider":              {"google"},
	}
	authorize := cfg.Base + "/v1/auth/authorize?" + q.Encode()

	type result struct {
		code string
		err  error
	}
	ch := make(chan result, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != callbackPath {
			http.NotFound(w, r)
			return
		}
		query := r.URL.Query()
		send := func(res result) {
			select {
			case ch <- res:
			default:
			}
		}
		// A request without this sign-in's state is someone else's, as a page that tries to sign this computer in to another account: it is refused and the sign-in goes on waiting.
		if query.Get("state") != state {
			http.Error(w, "state mismatch", http.StatusBadRequest)
			return
		}
		switch e := query.Get("error"); {
		case e == "access_denied":
			http.Error(w, "denied", http.StatusBadRequest)
			send(result{err: ErrDenied})
			return
		case e != "":
			http.Error(w, "failed", http.StatusBadRequest)
			send(result{err: ErrSignInFailed})
			return
		}
		code := query.Get("code")
		if code == "" {
			http.Error(w, "missing code", http.StatusBadRequest)
			send(result{err: errors.New("kandocloud: the sign-in came back without a code")})
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		msgs := locales.In(b.Language)
		_, _ = io.WriteString(w, "<!doctype html><meta charset=utf-8><title>"+html.EscapeString(msgs.CloudSignedInTitle())+"</title><p>"+html.EscapeString(msgs.CloudSignedIn())+"</p>")
		send(result{code: code})
	})}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shut, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
	}()

	if err := b.Open(authorize); err != nil {
		return Tokens{}, err
	}
	var code string
	select {
	case <-ctx.Done():
		return Tokens{}, ctx.Err()
	case got := <-ch:
		if got.err != nil {
			return Tokens{}, got.err
		}
		code = got.code
	}
	return token(ctx, cfg, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect}, "code_verifier": {verifier}})
}

// Refresh exchanges refresh for new tokens; the refresh token is rotated, so refresh is spent once this returns, whether or not its answer is kept. A refresh token Kando Cloud does not take is ErrSignedOut.
func Refresh(ctx context.Context, cfg Config, refresh string) (Tokens, error) {
	if refresh == "" {
		return Tokens{}, ErrSignedOut
	}
	return token(ctx, cfg.withDefaults(), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
}

// Logout has Kando Cloud revoke the sign-in of refresh, with every refresh token rotated from it.
func Logout(ctx context.Context, cfg Config, refresh string) error {
	cfg = cfg.withDefaults()
	res, err := postForm(ctx, cfg, "/v1/auth/logout", url.Values{"refresh_token": {refresh}})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return errorOf(res)
	}
	return nil
}

// tokenAnswer is POST /v1/auth/token's answer.
type tokenAnswer struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

// token posts form to POST /v1/auth/token and reads the tokens it answers.
func token(ctx context.Context, cfg Config, form url.Values) (Tokens, error) {
	sent := time.Now()
	res, err := postForm(ctx, cfg, "/v1/auth/token", form)
	if err != nil {
		return Tokens{}, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return Tokens{}, errorOf(res)
	}
	var a tokenAnswer
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, maxAnswer)).Decode(&a); err != nil {
		return Tokens{}, fmt.Errorf("kandocloud: the tokens do not read: %w", err)
	}
	if a.AccessToken == "" || a.RefreshToken == "" || !strings.EqualFold(a.TokenType, "Bearer") {
		return Tokens{}, errors.New("kandocloud: the answer has no bearer tokens")
	}
	t := Tokens{Access: a.AccessToken, Refresh: a.RefreshToken}
	if a.ExpiresIn > 0 {
		// Counted from when the request was sent, so the time it took makes the token expire sooner rather than later.
		t.Expires = sent.Add(time.Duration(a.ExpiresIn) * time.Second)
	}
	return t, nil
}

func postForm(ctx context.Context, cfg Config, path string, form url.Values) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Base+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	return cfg.Client.Do(req)
}

func randomState() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf) // crypto/rand.Read never fails (Go 1.24+)
	return hex.EncodeToString(buf)
}
