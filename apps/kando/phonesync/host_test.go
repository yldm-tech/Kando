package phonesync

import (
	"context"
	"sync/atomic"
	"testing"
)

func TestDotLocalIsTheFirstLabelUnderLocal(t *testing.T) {
	for name, want := range map[string]string{
		"Evans-MacBook-Pro\n":     "Evans-MacBook-Pro.local",
		"Evans-MacBook-Pro.local": "Evans-MacBook-Pro.local",
		"studio.lan":              "studio.local",
		"":                        "",
		"Evan's Mac":              "",
		"under_score":             "",
	} {
		if got := dotLocal(name); got != want {
			t.Errorf("dotLocal(%q) = %q, want %q", name, got, want)
		}
	}
}

// Hello tells a paired phone the computer's host name and where it listens now, so the phone finds it again once the router gives it another address; the name looked up again (as watch does every rescanEvery) is what hello tells from then on.
func TestHelloTellsTheHostNameAndAddresses(t *testing.T) {
	var host atomic.Value
	host.Store("Test-Mac.local")
	srv, err := Start(Config{Dir: t.TempDir(), Name: "Test Mac", Source: fakeSource{dir: t.TempDir()}, Jobs: &fakeJobs{}, Addrs: loopback, Host: func() string { return host.Load().(string) }, Logf: testLogf(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	if srv.Host() != "Test-Mac.local" {
		t.Fatalf("host %q", srv.Host())
	}
	c := client(t, srv, "")
	if _, err := pair(t, c, srv.NewOffer().Code); err != nil {
		t.Fatal(err)
	}
	h, err := c.Hello(context.Background())
	if err != nil || h.Host != "Test-Mac.local" || len(h.Addrs) != 1 || h.Addrs[0] != srv.Addrs()[0] {
		t.Fatalf("hello %+v, %v", h, err)
	}

	host.Store("Renamed-Mac.local")
	if !srv.lookUpHost() || srv.Host() != "Renamed-Mac.local" {
		t.Fatalf("host %q after the computer was renamed", srv.Host())
	}
	if srv.lookUpHost() {
		t.Fatal("the same name again counted as a change")
	}
	if h, err := c.Hello(context.Background()); err != nil || h.Host != "Renamed-Mac.local" {
		t.Fatalf("hello after the computer was renamed: %+v, %v", h, err)
	}
}

// A server given no Host tells no host name, as in tests and on systems that answer none.
func TestNoHostTellsNone(t *testing.T) {
	srv, _, _ := startTest(t)
	if srv.Host() != "" {
		t.Fatalf("host %q", srv.Host())
	}
}
