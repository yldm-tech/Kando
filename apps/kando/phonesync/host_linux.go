package phonesync

import "os"

// localHost is the host name under .local while Avahi runs, which answers for it on the local network; "" without it, as nothing else answers multicast DNS for the name by default.
func localHost() string {
	for _, socket := range []string{"/run/avahi-daemon/socket", "/var/run/avahi-daemon/socket"} {
		if _, err := os.Stat(socket); err == nil {
			name, err := os.Hostname()
			if err != nil {
				return ""
			}
			return dotLocal(name)
		}
	}
	return ""
}
