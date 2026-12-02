// Package kandocloudtest is a fake Kando Cloud for tests: the desktop sign-in with its loopback redirect and PKCE, the tokens with rotating refresh tokens whose reuse revokes the whole sign-in, logout, GET /v1/me, GET /v1/me/plus and POST /v1/billing/checkout, as apps/api of kando-cloud answers them. It skips Google: GET /v1/auth/authorize sends the browser straight back to the loopback redirect with a code. Other endpoints a test needs, as Kando Hosted's, are added with Handle.
package kandocloudtest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Account is the account the fake signs everyone in to.
var Account = struct{ ID, Name, Email string }{"acct_0123456789", "Mika", "mika@example.com"}

// NoPlus is GET /v1/me/plus for an account that never had Kando Plus, neither the monthly plan nor lifetime, while nothing is on sale.
const NoPlus = `{"active":false,"plan_name":"","renews_at":null,"expires_at":null,"grace_until":null,"delete_at":null,"allowance":{"total_usd":0,"used_usd":0,"resets_at":null},"hosted":{"quota_bytes":0,"used_bytes":0},"manage_url":null,"pay_url":null,"subscription_status":null,"lifetime":false,"lifetime_since":null,"monthly_active":false,"monthly_expires_at":null}`

// Server is the fake. Its zero state signs in anyone who asks and answers NoPlus.
type Server struct {
	*httptest.Server
	extra *http.ServeMux

	mu       sync.Mutex
	deny     bool
	plus     string
	bought   []string
	fail     map[string]int
	requests map[string]int
	codes    map[string]grant
	refresh  map[string]*refreshToken
	access   map[string]bool
	issued   int
}

// grant is an authorization code: the redirect and the PKCE challenge it is bound to.
type grant struct{ redirect, challenge string }

// refreshToken is one refresh token: its sign-in (family), and whether it was rotated or revoked.
type refreshToken struct {
	family           int
	rotated, revoked bool
}

// New starts the fake, closed when t ends.
func New(t testing.TB) *Server {
	s := &Server{extra: http.NewServeMux(), plus: NoPlus, fail: map[string]int{}, requests: map[string]int{}, codes: map[string]grant{}, refresh: map[string]*refreshToken{}, access: map[string]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Handle adds an endpoint, as Kando Hosted's, which Bearer checks the access token of.
func (s *Server) Handle(pattern string, h http.HandlerFunc) { s.extra.HandleFunc(pattern, h) }

// SetPlus has GET /v1/me/plus answer body.
func (s *Server) SetPlus(body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plus = body
}

// CheckoutURL is the address of the fake's hosted checkout of plan, which POST /v1/billing/checkout answers.
func (s *Server) CheckoutURL(plan string) string { return s.URL + "/pay/" + plan }

// Checkouts are the plans POST /v1/billing/checkout was asked for, in order.
func (s *Server) Checkouts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.bought)
}

// Fail has path answer status, with the error code Kando Cloud gives for it; 0 answers it again.
func (s *Server) Fail(path string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if status == 0 {
		delete(s.fail, path)
		return
	}
	s.fail[path] = status
}

// Deny has the next sign-ins refused in the browser, as the user pressing Cancel at Google.
func (s *Server) Deny(deny bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deny = deny
}

// Requests is how many requests reached path.
func (s *Server) Requests(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[path]
}

// ExpireAccess makes every access token given so far invalid, as 15 minutes passing.
func (s *Server) ExpireAccess() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.access = map[string]bool{}
}

// Revoked reports whether the sign-in refresh belongs to was revoked, by logging out or by reusing a rotated refresh token; a refresh token the fake never gave counts as revoked.
func (s *Server) Revoked(refresh string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.refresh[refresh]
	return !ok || r.revoked
}

// Issue signs in without the browser and gives the tokens, for a test that starts signed in.
func (s *Server) Issue() (access, refresh string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.issued++
	return s.tokens(s.issued)
}

// Bearer reports whether r carries a valid access token, answering 401 as Kando Cloud does when it does not.
func (s *Server) Bearer(w http.ResponseWriter, r *http.Request) bool {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	ok := s.access[token]
	s.mu.Unlock()
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		Error(w, http.StatusUnauthorized, "unauthorized")
	}
	return ok
}

// Error answers status with code, as Kando Cloud's errors are.
func Error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error":{"code":%q,"message":"fake"}}`, code)
}

// Browse is the browser: it opens link, the sign-in page, and follows it back to the app's loopback redirect.
func Browse(link string) error {
	res, err := http.Get(link)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the sign-in ended with HTTP %d", res.StatusCode)
	}
	return nil
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests[r.URL.Path]++
	status := s.fail[r.URL.Path]
	s.mu.Unlock()
	if status != 0 {
		code := map[int]string{http.StatusTooManyRequests: "rate_limited", http.StatusServiceUnavailable: "unavailable", http.StatusConflict: "plus_active"}[status]
		if code == "" {
			code = "internal"
		}
		Error(w, status, code)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/authorize":
		s.authorize(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/token":
		s.token(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/logout":
		_ = r.ParseForm()
		s.mu.Lock()
		if t, ok := s.refresh[r.PostForm.Get("refresh_token")]; ok {
			s.revoke(t.family)
		}
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
		if s.Bearer(w, r) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": Account.ID, "name": Account.Name, "email": Account.Email, "created_at": "2026-11-01T00:00:00Z", "identities": []any{map[string]string{"provider": "google", "email": Account.Email}}})
		}
	case r.Method == http.MethodGet && r.URL.Path == "/v1/me/plus":
		if s.Bearer(w, r) {
			s.mu.Lock()
			body := s.plus
			s.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, body)
		}
	case r.Method == http.MethodPost && r.URL.Path == "/v1/billing/checkout":
		if s.Bearer(w, r) {
			s.checkout(w, r)
		}
	default:
		if h, pattern := s.extra.Handler(r); pattern != "" {
			h.ServeHTTP(w, r)
			return
		}
		Error(w, http.StatusNotFound, "not_found")
	}
}

// checkout answers the hosted checkout of the plan the body names, as Kando Cloud does: monthly or lifetime, monthly for an empty body.
func (s *Server) checkout(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Plan string `json:"plan"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil && err != io.EOF {
		Error(w, http.StatusBadRequest, "invalid_request")
		return
	}
	plan := in.Plan
	if plan == "" {
		plan = "monthly"
	}
	if plan != "monthly" && plan != "lifetime" {
		Error(w, http.StatusBadRequest, "invalid_plan")
		return
	}
	s.mu.Lock()
	s.bought = append(s.bought, plan)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"url": s.CheckoutURL(plan)})
}

// authorize checks the request as Kando Cloud does, a loopback redirect and an S256 challenge, and sends the browser back to the redirect with a code, or with access_denied while Deny.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirect, challenge := q.Get("redirect_uri"), q.Get("code_challenge")
	u, err := url.Parse(redirect)
	if err != nil {
		Error(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if host, _, _ := net.SplitHostPort(u.Host); u.Scheme != "http" || (host != "127.0.0.1" && host != "::1") {
		Error(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if q.Get("code_challenge_method") != "S256" || len(challenge) != 43 || q.Get("state") == "" {
		Error(w, http.StatusBadRequest, "invalid_request")
		return
	}
	back := u.Query()
	s.mu.Lock()
	if s.deny {
		back.Set("error", "access_denied")
	} else {
		code := random()
		s.codes[code] = grant{redirect: redirect, challenge: challenge}
		back.Set("code", code)
	}
	s.mu.Unlock()
	back.Set("state", q.Get("state"))
	u.RawQuery = back.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		Error(w, http.StatusBadRequest, "invalid_request")
		return
	}
	f := r.PostForm
	s.mu.Lock()
	defer s.mu.Unlock()
	var family int
	switch f.Get("grant_type") {
	case "authorization_code":
		g, ok := s.codes[f.Get("code")]
		delete(s.codes, f.Get("code"))
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if !ok || g.redirect != f.Get("redirect_uri") || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			Error(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		s.issued++
		family = s.issued
	case "refresh_token":
		t, ok := s.refresh[f.Get("refresh_token")]
		switch {
		case !ok || t.revoked:
			Error(w, http.StatusBadRequest, "invalid_grant")
			return
		case t.rotated:
			// Reuse of a rotated refresh token revokes the whole sign-in.
			s.revoke(t.family)
			Error(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		t.rotated = true
		family = t.family
	default:
		Error(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	access, refresh := s.tokens(family)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int((15 * time.Minute).Seconds()), "refresh_token": refresh})
}

// tokens gives a new access token and a new refresh token of family. Call with mu held.
func (s *Server) tokens(family int) (access, refresh string) {
	access, refresh = "at-"+random(), "rt-"+random()
	s.access[access] = true
	s.refresh[refresh] = &refreshToken{family: family}
	return access, refresh
}

// revoke revokes every refresh token of family. Call with mu held.
func (s *Server) revoke(family int) {
	for _, t := range s.refresh {
		if t.family == family {
			t.revoked = true
		}
	}
}

func random() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
