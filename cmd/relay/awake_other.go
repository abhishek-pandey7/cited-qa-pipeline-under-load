//go:build !windows

package main

// keepAwake is a no-op off Windows; use a tool such as systemd-inhibit or
// caffeinate around the run instead.
func keepAwake() (release func(), err error) { return func() {}, nil }
