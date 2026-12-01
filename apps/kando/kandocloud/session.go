package kandocloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// renewAhead is how long before the access token expires a Session renews it, so a request does not go out with a token that runs out on the way.
const renewAhead = time.Minute

// renewTimeout bounds a renewal, which runs apart from the request that asked for it (Session.Access).
const renewTimeout = 30 * time.Second

// Session is a sign-in in use, safe on any goroutine: it hands out its access token to every request, and renews it once for all the requests that need a new one at the same time, as the token is about to expire or was refused. Kando Cloud rotates the refresh token on each renewal and revokes the whole sign-in when a rotated one is used again, so two renewals must never run at once with the same refresh token: a request refused with a token an earlier renewal replaced already gets the newer one at once, and every request waits for a renewal under way.
//
// A renewal keeps the new tokens (SessionHooks.Persist) before it hands out the new access token, as the refresh token it used is spent from then on: one handed out first, and the app ending before the new refresh token is kept, would leave a sign-in that can never be renewed. When Persist fails the session still uses the new tokens, as the kept ones are spent either way, and says so (PersistFailed).
type Session struct {
	cfg   Config
	hooks SessionHooks

	mu       sync.Mutex
	tokens   Tokens
	renewing chan struct{}
	err      error
	now      func() time.Time
}

// SessionHooks is what a Session tells the app, each on the goroutine of the request that renewed: Persist keeps the tokens of a renewal before their access token is handed out; Ended hears that Kando Cloud no longer takes the sign-in, once; PersistFailed hears that keeping a renewal failed, and nil once keeping one worked again.
type SessionHooks struct {
	Persist       func(Tokens) error
	Ended         func(err error)
	PersistFailed func(err error)
}

// NewSession uses tokens, which Login gave, or a refresh token the app kept, without an access token, which the first request then gets.
func NewSession(cfg Config, tokens Tokens, hooks SessionHooks) *Session {
	return &Session{cfg: cfg.withDefaults(), tokens: tokens, hooks: hooks, now: time.Now}
}

// Tokens is the sign-in as the session holds it now.
func (s *Session) Tokens() Tokens {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens
}

// Access is the access token to send: the one the session holds while it is not about to expire, or, with rejected, a token Kando Cloud refused, a renewed one. rejected that is not the token the session holds was replaced by a renewal already and gets the one it holds. ctx bounds the wait for a renewal under way, while the renewal itself goes on apart from it (renewTimeout), so a request that gives up does not leave the rotated refresh token unread. After the sign-in ended, every request gets ErrSignedOut.
func (s *Session) Access(ctx context.Context, rejected string) (string, error) {
	s.mu.Lock()
	for s.renewing != nil {
		wait := s.renewing
		s.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		s.mu.Lock()
	}
	if s.err != nil {
		err := s.err
		s.mu.Unlock()
		return "", err
	}
	stale := rejected != "" && rejected == s.tokens.Access
	expiring := s.tokens.Access == "" || (!s.tokens.Expires.IsZero() && !s.now().Add(renewAhead).Before(s.tokens.Expires))
	if !stale && !expiring {
		access := s.tokens.Access
		s.mu.Unlock()
		return access, nil
	}
	done := make(chan struct{})
	s.renewing = done
	refresh := s.tokens.Refresh
	s.mu.Unlock()

	renewCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), renewTimeout)
	next, err := Refresh(renewCtx, s.cfg, refresh)
	cancel()
	var persistErr error
	if err == nil && s.hooks.Persist != nil {
		persistErr = s.hooks.Persist(next)
	}

	s.mu.Lock()
	s.renewing = nil
	close(done)
	switch {
	case errors.Is(err, ErrSignedOut):
		s.err = ErrSignedOut
		s.mu.Unlock()
		if s.hooks.Ended != nil {
			s.hooks.Ended(err)
		}
		return "", ErrSignedOut
	case err != nil && !stale && s.tokens.Access != "" && s.now().Before(s.tokens.Expires):
		// A token about to expire that could not be renewed now still works until it does.
		access := s.tokens.Access
		s.mu.Unlock()
		return access, nil
	case err != nil:
		s.mu.Unlock()
		return "", err
	}
	s.tokens = next
	s.mu.Unlock()
	if s.hooks.PersistFailed != nil {
		s.hooks.PersistFailed(persistErr)
	}
	return next.Access, nil
}

// End stops the session: every request after it gets ErrSignedOut, as after signing out. A renewal under way is waited for, so its tokens are the ones End returns to revoke.
func (s *Session) End() Tokens {
	s.mu.Lock()
	for s.renewing != nil {
		wait := s.renewing
		s.mu.Unlock()
		<-wait
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	s.err = ErrSignedOut
	return s.tokens
}

// get sends GET path with the session's access token and reads the answer into out (send).
func (s *Session) get(ctx context.Context, path string, out any) error {
	return s.send(ctx, http.MethodGet, path, nil, out)
}

// send sends method path, with body as JSON when it is not nil, with the session's access token, renewed once when Kando Cloud refuses it, and reads the answer into out. A token refused right after it was renewed is ErrSignedOut, as the account behind it is gone.
func (s *Session) send(ctx context.Context, method, path string, body []byte, out any) error {
	rejected := ""
	for range 2 {
		access, err := s.Access(ctx, rejected)
		if err != nil {
			return err
		}
		var content io.Reader
		if body != nil {
			content = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, s.cfg.Base+path, content)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+access)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := s.cfg.Client.Do(req)
		if err != nil {
			return err
		}
		if res.StatusCode == http.StatusUnauthorized {
			res.Body.Close()
			rejected = access
			continue
		}
		err = readAnswer(res, out)
		res.Body.Close()
		return err
	}
	s.end()
	return ErrSignedOut
}

// end has the session end as Kando Cloud refused even a renewed access token, telling the app once.
func (s *Session) end() {
	s.mu.Lock()
	ended := s.err == nil
	s.err = ErrSignedOut
	s.mu.Unlock()
	if ended && s.hooks.Ended != nil {
		s.hooks.Ended(ErrSignedOut)
	}
}

func readAnswer(res *http.Response, out any) error {
	if res.StatusCode/100 != 2 {
		return errorOf(res)
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, maxAnswer)).Decode(out); err != nil {
		return fmt.Errorf("kandocloud: the answer does not read: %w", err)
	}
	return nil
}
