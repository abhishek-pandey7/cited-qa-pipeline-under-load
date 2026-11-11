//go:build !windows

package awake

// KeepAwake is a no-op off Windows; use a tool such as systemd-inhibit or
// caffeinate around the run instead.
func KeepAwake() (release func(), err error) { return func() {}, nil }
