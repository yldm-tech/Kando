package phonesync

import (
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

// holdPort listens on loopback at a port the system picks, as another Kando holding the port phones know would, and gives the port.
func holdPort(t *testing.T) (net.Listener, int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l, l.Addr().(*net.TCPAddr).Port
}

// reachable reports whether something listens at port on loopback.
func reachable(port int) bool {
	conn, err := net.DialTimeout("tcp", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port)).String(), time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// A start that finds the port phones know held by a Kando just quit waits for it to let go, and listens there.
func TestAStartWaitsForThePortPhonesKnow(t *testing.T) {
	held, port := holdPort(t)
	go func() {
		time.Sleep(30 * time.Millisecond)
		held.Close()
	}()
	srv, err := Start(Config{Dir: t.TempDir(), Port: port, PortWait: 10 * time.Second, Source: fakeSource{}, Addrs: loopback, Logf: testLogf(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if srv.Port() != port {
		t.Fatalf("port %d, want %d, which was let go of within the wait", srv.Port(), port)
	}
	if addrs := srv.Addrs(); len(addrs) != 1 || int(addrs[0].Port()) != port {
		t.Fatalf("addresses %v, want only port %d", addrs, port)
	}
}

// A start that finds the port phones know held past the wait listens at another meanwhile, which pairings give, keeps trying the one phones know, and moves there once it is free, still listening at the other for phones paired meanwhile.
func TestAServerAwayFromThePortPhonesKnowGetsItBack(t *testing.T) {
	held, port := holdPort(t)
	var changes atomic.Int32
	srv, err := Start(Config{Dir: t.TempDir(), Port: port, PortWait: 20 * time.Millisecond, PortRetry: 10 * time.Millisecond, Source: fakeSource{}, Addrs: loopback, Changed: func() { changes.Add(1) }, Logf: testLogf(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	away := srv.Port()
	if away == 0 || away == port {
		t.Fatalf("port %d while %d is held", away, port)
	}
	if addrs := srv.Addrs(); len(addrs) != 1 || int(addrs[0].Port()) != away {
		t.Fatalf("addresses %v, want port %d, the one listened on", addrs, away)
	}
	if !reachable(away) {
		t.Fatalf("nothing listens at %d", away)
	}
	// Retries while the port stays held change nothing.
	time.Sleep(50 * time.Millisecond)
	if srv.Port() != away {
		t.Fatalf("port %d while %d is still held, want %d", srv.Port(), port, away)
	}
	before := changes.Load()
	held.Close()
	waitFor(t, "the port phones know", func() bool { return srv.Port() == port })
	if addrs := srv.Addrs(); len(addrs) != 1 || int(addrs[0].Port()) != port {
		t.Fatalf("addresses %v, want only port %d", addrs, port)
	}
	if changes.Load() == before {
		t.Fatal("the settings were not told the addresses changed")
	}
	if !reachable(port) || !reachable(away) {
		t.Fatalf("listening at %d: %v, at %d: %v; want both", port, reachable(port), away, reachable(away))
	}
	srv.Close()
	if reachable(port) || reachable(away) {
		t.Fatal("still listening once closed")
	}
}

// A first start, with no port phones know, listens at one the system picks, which stays the server's.
func TestAFirstStartTakesAPortTheSystemPicks(t *testing.T) {
	srv, err := Start(Config{Dir: t.TempDir(), PortWait: time.Hour, Source: fakeSource{}, Addrs: loopback, Logf: testLogf(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if srv.Port() == 0 || !reachable(srv.Port()) {
		t.Fatalf("port %d", srv.Port())
	}
}
