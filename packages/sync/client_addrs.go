package sync

import (
	"context"
	"crypto/tls"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"
)

// Where a client finds its desktop. A phone pairs with the addresses the desktop had then, but a computer's address on its network is the router's to give, and a new lease moves it while Kando keeps its port. The desktop says its name on the local network (Hello.Host, PairURL.Host) and where it listens now (Hello.Addrs), which the phone keeps and hands the client (SetReach). The client opens each connection where it last reached the desktop first; when that fails, or has not answered within otherAfter, it tries the others at once, the desktop's other addresses and its host name at the port of each, and keeps the first whose certificate is the one pinned. Trying another address is safe because the pin is the check: a connection to anything but the paired desktop fails its handshake.

// otherAfter is how long a connection to the address last reached may take before the client tries the desktop's others besides it: on the phone's network a desktop answers within milliseconds, so it only delays the others while that address is out of reach, and the whole try stays within the caller's deadline.
var otherAfter = 300 * time.Millisecond

// SetReach tells the client where else the desktop may answer than where it last did: host, its name on the local network ("" for none; any name that is not a local one, ValidLocalHost, is left out), and addrs, the addresses it listened on when it last said. Safe from any goroutine.
func (c *Client) SetReach(host string, addrs []netip.AddrPort) {
	if !ValidLocalHost(host) {
		host = ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.host, c.addrs = host, slices.Clone(addrs)
}

// Reached is the address the client last opened a connection at, Addr before it opened any.
func (c *Client) Reached() netip.AddrPort {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reached
}

// targets are where a connection is tried, as "host:port": the address last reached first, then Addr, then addrs, then the host name at the port of each of them, each once.
func (c *Client) targets() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	known := append([]netip.AddrPort{c.reached, c.Addr}, c.addrs...)
	var out []string
	add := func(t string) {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	for _, a := range known {
		if a.IsValid() {
			add(a.String())
		}
	}
	if c.host != "" {
		for _, a := range known {
			if a.IsValid() {
				add(net.JoinHostPort(c.host, strconv.Itoa(int(a.Port()))))
			}
		}
	}
	return out
}

// dialTLS opens a connection to the desktop for the client's transport over TLS with config, the transport's pinned one: at the targets, the first first, and keeps where it reached it, telling Moved when that changed.
func (c *Client) dialTLS(ctx context.Context, config *tls.Config) (net.Conn, error) {
	conn, err := dialFirst(ctx, c.targets(), otherAfter, func(ctx context.Context, target string) (net.Conn, error) {
		return dialPinned(ctx, target, config)
	})
	if err != nil {
		return nil, err
	}
	at, err := netip.ParseAddrPort(conn.RemoteAddr().String())
	if err != nil {
		return conn, nil
	}
	at = netip.AddrPortFrom(at.Addr().Unmap(), at.Port())
	c.mu.Lock()
	moved := at != c.reached
	c.reached = at
	c.mu.Unlock()
	if moved && c.Moved != nil {
		c.Moved(at)
	}
	return conn, nil
}

// dialPinned opens a connection to target and shakes hands over TLS with config, which pins the desktop's certificate (newHTTPClient), offering HTTP/2 as the transport would, within dialFor and handshakeFor.
func dialPinned(ctx context.Context, target string, config *tls.Config) (net.Conn, error) {
	raw, err := (&net.Dialer{Timeout: dialFor, KeepAlive: 15 * time.Second}).DialContext(ctx, "tcp", target)
	if err != nil {
		return nil, err
	}
	config = config.Clone()
	if !slices.Contains(config.NextProtos, "h2") {
		config.NextProtos = []string{"h2", "http/1.1"}
	}
	conn := tls.Client(raw, config)
	hctx, cancel := context.WithTimeout(ctx, handshakeFor)
	defer cancel()
	if err := conn.HandshakeContext(hctx); err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

// dialFirst dials targets[0], and the rest at once besides it when it fails or has not answered within after, and answers the first connection opened, closing any other that opens. When none does it answers targets[0]'s error, which says best why the desktop is out of reach: the others are only guesses.
func dialFirst(ctx context.Context, targets []string, after time.Duration, dial func(context.Context, string) (net.Conn, error)) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		i    int
		conn net.Conn
		err  error
	}
	results := make(chan result, len(targets))
	started, pending := 0, 0
	start := func(i int) {
		pending++
		go func() {
			conn, err := dial(ctx, targets[i])
			results <- result{i, conn, err}
		}()
	}
	rest := func() {
		for ; started < len(targets); started++ {
			start(started)
		}
	}
	start(0)
	started = 1
	timer := time.NewTimer(after)
	defer timer.Stop()
	var first error
	for pending > 0 {
		select {
		case <-timer.C:
			rest()
		case r := <-results:
			pending--
			if r.err == nil {
				cancel()
				go func(n int) {
					for range n {
						if late := <-results; late.conn != nil {
							late.conn.Close()
						}
					}
				}(pending)
				return r.conn, nil
			}
			if r.i == 0 {
				first = r.err
				rest()
			}
		}
	}
	return nil, first
}
