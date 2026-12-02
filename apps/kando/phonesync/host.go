package phonesync

import (
	"strings"

	psync "kando/packages/sync"
)

// LocalHost is the computer's name on the local network, which its phones look for it at once the router gave it another address (psync.PairURL.Host, psync.Hello.Host), "" when it has none a phone could resolve: on macOS the Bonjour name the system answers for (localHost), on Linux the host name under .local while Avahi answers for it, and none elsewhere.
func LocalHost() string {
	return localHost()
}

// dotLocal is name's first label under .local, "" when that is no local host name (psync.ValidLocalHost).
func dotLocal(name string) string {
	label, _, _ := strings.Cut(strings.TrimSpace(name), ".")
	if h := label + ".local"; psync.ValidLocalHost(h) {
		return h
	}
	return ""
}
