//go:build !darwin && !linux

package phonesync

// localHost is "" on Windows and elsewhere: whether the system answers multicast DNS for its name is not known, and a name the phone cannot resolve only slows its looking for the computer.
func localHost() string { return "" }
