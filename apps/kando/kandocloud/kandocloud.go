// Package kandocloud is Kando's side of Kando Cloud, Kando's own backend: the Kando account, signed in with OAuth 2.0 authorization code and PKCE through the system browser and a loopback redirect (Login), its tokens and their renewal (Session), what the account has (FetchMe, FetchPlus), and the checkout where Kando Plus is bought (Checkout). Kando Plus, its AI allowance and Kando Hosted are Kando Cloud's; nothing here names another product's account.
//
// The API is at DefaultBase, or at the address KANDO_CLOUD_URL names (ConfigFromEnv), which a test or a server under development sets; every path is /v1/… under it. Errors are {"error": {"code", "message"}}; the message stays out of the errors this package returns, only the code goes in (Error), so a log or a page never shows what the server worded.
package kandocloud

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"kando/packages/media"
)

// DefaultBase is Kando Cloud's API.
const DefaultBase = "https://kando.yldm.ai/api"

// EnvBase is the environment variable that points Kando at another Kando Cloud, for testing: an https address, or http on this computer.
const EnvBase = "KANDO_CLOUD_URL"

var (
	// ErrSignedOut is Kando Cloud no longer taking the sign-in: the refresh token is invalid, expired, revoked or reused (invalid_grant), or an access token just renewed is refused too.
	ErrSignedOut = errors.New("kandocloud: the sign-in is no longer valid")
	// ErrRateLimited is Kando Cloud answering 429: the app asked too often and waits before it asks again.
	ErrRateLimited = errors.New("kandocloud: asked too often")
	// ErrDenied is the sign-in refused in the browser (access_denied).
	ErrDenied = errors.New("kandocloud: the sign-in was refused")
	// ErrSignInFailed is the browser coming back from Kando Cloud with an error other than a refusal, as its sign-in provider failing.
	ErrSignInFailed = errors.New("kandocloud: the sign-in failed on Kando Cloud's side")
	// ErrUnavailable is Kando Cloud answering 503, as a sign-in provider that is not configured or the database down.
	ErrUnavailable = errors.New("kandocloud: unavailable")
)

// Error is an answer of Kando Cloud that is not one of the errors above: its status and its error code, without its message.
type Error struct {
	Status int
	Code   string
}

func (e *Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("kandocloud: HTTP %d", e.Status)
	}
	return fmt.Sprintf("kandocloud: HTTP %d (%s)", e.Status, e.Code)
}

// Config is where Kando Cloud is and how it is reached.
type Config struct {
	// Base is the API's address, "" for DefaultBase.
	Base string
	// Client sends the requests, nil for one that gives up after 30 seconds.
	Client *http.Client
}

// ConfigFromEnv is DefaultBase, or the address EnvBase names when it is https, or http on this computer, as the refresh token goes there.
func ConfigFromEnv() Config {
	if base := ValidBase(os.Getenv(EnvBase)); base != "" {
		return Config{Base: base}
	}
	return Config{}
}

// ValidBase is raw without a trailing slash when it is an address the sign-in may go to: https, or http on this computer; "" otherwise.
func ValidBase(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if raw == "" || err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && media.LocalEndpoint(raw)) {
		return ""
	}
	return raw
}

func (c Config) withDefaults() Config {
	if c.Base = strings.TrimRight(c.Base, "/"); c.Base == "" {
		c.Base = DefaultBase
	}
	if c.Client == nil {
		c.Client = &http.Client{Timeout: 30 * time.Second}
	}
	return c
}

// API is the address of path, which starts with /v1/, under the API.
func (c Config) API(path string) string { return c.withDefaults().Base + path }

// AccountSite is the account site, where Kando Plus is subscribed to: /account/ on the API's host.
func (c Config) AccountSite() string {
	u, err := url.Parse(c.withDefaults().Base)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/account/"
}

// OnAccountSite reports whether link is a page of the account site (AccountSite), where a checkout comes back to once it is paid or abandoned.
func (c Config) OnAccountSite(link string) bool {
	site, err := url.Parse(c.AccountSite())
	if err != nil || site.Host == "" {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || !strings.EqualFold(u.Scheme, site.Scheme) || !strings.EqualFold(u.Host, site.Host) {
		return false
	}
	return u.Path == strings.TrimSuffix(site.Path, "/") || strings.HasPrefix(u.Path, site.Path)
}

// PlanSite is the account site with plan, PlanMonthly or PlanLifetime, preselected as what is bought.
func (c Config) PlanSite(plan string) string {
	site := c.AccountSite()
	if site == "" {
		return ""
	}
	return site + "?" + url.Values{"plan": {plan}}.Encode()
}

// ManageSite is the account site's page where Kando Plus is managed or canceled.
func (c Config) ManageSite() string { return c.AccountSite() + "manage/" }

// ReturnLink reports whether link is the one the account site opens once Kando Plus was subscribed to or managed there, kando://plus, with or without a query, which brings the user back to Kando.
func ReturnLink(link string) bool {
	u, err := url.Parse(strings.TrimSpace(link))
	return err == nil && strings.EqualFold(u.Scheme, "kando") && strings.EqualFold(strings.Trim(u.Host+u.Opaque+u.Path, "/"), "plus")
}

// maxAnswer is the most of an answer read: tokens, an account or Kando Plus.
const maxAnswer = 64 << 10

// errorOf is the error of an answer that is not 2xx, read from its body: its code only.
func errorOf(res *http.Response) error {
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(nil, res.Body, maxAnswer)).Decode(&body)
	code := body.Error.Code
	switch {
	case res.StatusCode == http.StatusTooManyRequests:
		return ErrRateLimited
	case res.StatusCode == http.StatusServiceUnavailable && code != "":
		return fmt.Errorf("%w (%s)", ErrUnavailable, code)
	case res.StatusCode == http.StatusServiceUnavailable:
		return ErrUnavailable
	case code == "invalid_grant":
		return ErrSignedOut
	}
	return &Error{Status: res.StatusCode, Code: code}
}
