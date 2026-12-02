package sync

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	gosync "sync"
	"testing"
	"time"
)

// gone is an address on loopback nothing listens at any more, as the one a phone paired with once the router gave the desktop another.
func gone(t *testing.T) netip.AddrPort {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := netip.MustParseAddrPort(l.Addr().String())
	l.Close()
	return addr
}

// libraryDesktop serves one library over TLS on loopback, as a desktop does, and answers its address and fingerprint.
func libraryDesktop(t *testing.T) (netip.AddrPort, []byte) {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Libraries{Libraries: []Library{{ID: "lib"}}})
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return netip.MustParseAddrPort(strings.TrimPrefix(srv.URL, "https://")), Fingerprint(srv.Certificate().Raw)
}

// A desktop the network gave another address is found at the address it last said it listens at, the client keeps that one, tells Moved, and opens its next connections there first.
func TestClientFindsTheDesktopAtAnotherAddress(t *testing.T) {
	fastBounds(t)
	now, fp := libraryDesktop(t)
	paired := gone(t)
	c := NewClient(paired, fp, "tok")
	t.Cleanup(c.Close)
	var mu gosync.Mutex
	var moves []netip.AddrPort
	c.Moved = func(a netip.AddrPort) {
		mu.Lock()
		moves = append(moves, a)
		mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.Libraries(ctx); err == nil {
		t.Fatal("a desktop gone from its address answered there")
	}
	c.SetReach("", []netip.AddrPort{now})
	if libs, err := c.Libraries(ctx); err != nil || len(libs) != 1 {
		t.Fatalf("libraries at the desktop's new address: %+v, %v", libs, err)
	}
	if c.Reached() != now {
		t.Fatalf("reached %v, want %v", c.Reached(), now)
	}
	mu.Lock()
	if len(moves) != 1 || moves[0] != now {
		t.Fatalf("moves %v, want [%v]", moves, now)
	}
	mu.Unlock()
	if got := c.targets(); got[0] != now.String() || got[1] != paired.String() {
		t.Fatalf("targets %v: the address reached goes first, then the one paired with", got)
	}
}

// A desktop is found by its host name at the port it listens at, and the client keeps the address the name led to.
func TestClientFindsTheDesktopByItsHostName(t *testing.T) {
	fastBounds(t)
	now, fp := libraryDesktop(t)
	// localhost stands for the desktop's name on the local network, set past SetReach, which takes only .local names; the client dials it at the port of the address it paired with, which no longer answers.
	paired := netip.AddrPortFrom(netip.MustParseAddr("192.0.2.1"), now.Port())
	c := NewClient(paired, fp, "tok")
	t.Cleanup(c.Close)
	c.mu.Lock()
	c.host = "localhost"
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if libs, err := c.Libraries(ctx); err != nil || len(libs) != 1 {
		t.Fatalf("libraries by the desktop's host name: %+v, %v", libs, err)
	}
	if got := c.Reached(); got.Port() != now.Port() || !got.Addr().IsLoopback() {
		t.Fatalf("reached %v, want loopback at %d", got, now.Port())
	}
}

// Another desktop at an address the client tries is not taken for the paired one: its certificate is not the one pinned, so the client keeps trying, and fails with ErrFingerprint when the address it knew answers with another certificate and none answers with the pinned one.
func TestClientTakesNoOtherDesktopAtAnotherAddress(t *testing.T) {
	fastBounds(t)
	other, _ := libraryDesktop(t)
	stranger, _ := libraryDesktop(t)
	// httptest's servers share one certificate: the paired desktop's is another.
	c := NewClient(other, Fingerprint([]byte("the paired desktop's certificate")), "tok")
	t.Cleanup(c.Close)
	c.SetReach("", []netip.AddrPort{stranger})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.Libraries(ctx); !errors.Is(err, ErrFingerprint) {
		t.Fatalf("libraries of desktops with other certificates: %v, want ErrFingerprint", err)
	}
	if c.Reached() != other {
		t.Fatalf("reached %v, want still %v", c.Reached(), other)
	}
}

// The others are tried only once the address last reached fails or is slow: a desktop that answers where it was is not looked for elsewhere.
func TestDialFirstTriesTheOthersOnlyWhenTheFirstFailsOrLags(t *testing.T) {
	// tried is read only after the first dial, before any other is started.
	var mu gosync.Mutex
	var tried []string
	dial := func(fail map[string]bool, slow map[string]bool) func(context.Context, string) (net.Conn, error) {
		return func(ctx context.Context, target string) (net.Conn, error) {
			mu.Lock()
			tried = append(tried, target)
			mu.Unlock()
			if slow[target] {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			if fail[target] {
				return nil, errors.New("refused: " + target)
			}
			a, b := net.Pipe()
			b.Close()
			return a, nil
		}
	}
	ctx := context.Background()
	targets := []string{"a", "b", "c"}

	conn, err := dialFirst(ctx, targets, time.Hour, dial(nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	mu.Lock()
	if len(tried) != 1 {
		t.Fatalf("tried %v for a first address that answers", tried)
	}
	mu.Unlock()

	conn, err = dialFirst(ctx, targets, time.Hour, dial(map[string]bool{"a": true, "b": true}, nil))
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()

	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err = dialFirst(tctx, targets, 10*time.Millisecond, dial(nil, map[string]bool{"a": true}))
	if err != nil {
		t.Fatalf("a slow first address held up the others: %v", err)
	}
	conn.Close()

	_, err = dialFirst(ctx, targets, time.Hour, dial(map[string]bool{"a": true, "b": true, "c": true}, nil))
	if err == nil || err.Error() != "refused: a" {
		t.Fatalf("error %v, want the first address's", err)
	}
}

// The host name SetReach is given is kept only when it is a local one.
func TestSetReachKeepsOnlyALocalHostName(t *testing.T) {
	c := NewClient(netip.MustParseAddrPort("192.168.1.20:52817"), Fingerprint(nil), "")
	c.SetReach("evil.example.com", nil)
	if got := c.targets(); len(got) != 1 {
		t.Fatalf("targets %v with a host name on the internet", got)
	}
	c.SetReach("Evans-MacBook-Pro.local", []netip.AddrPort{netip.MustParseAddrPort("192.168.1.30:52817"), netip.MustParseAddrPort("192.168.1.30:60000")})
	want := []string{"192.168.1.20:52817", "192.168.1.30:52817", "192.168.1.30:60000", "Evans-MacBook-Pro.local:52817", "Evans-MacBook-Pro.local:60000"}
	if got := c.targets(); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("targets %v, want %v", got, want)
	}
}
