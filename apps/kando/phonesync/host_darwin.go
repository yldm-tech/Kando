package phonesync

import (
	"context"
	"os"
	"os/exec"
	"time"
)

// localHost is the Mac's LocalHostName under .local, the name mDNSResponder answers for on the local network, as System Settings › General › Sharing shows it, else the host name when that is one under .local.
func localHost() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--get", "LocalHostName").Output(); err == nil {
		if h := dotLocal(string(out)); h != "" {
			return h
		}
	}
	if name, err := os.Hostname(); err == nil && dotLocal(name) == name {
		return name
	}
	return ""
}
