//go:build !windows

// Package sysmem reads the machine's physical memory, for the load runner's
// memory log.
package sysmem

// Physical isn't implemented off Windows: ok is false.
func Physical() (total, avail uint64, loadPct int, ok bool) { return 0, 0, 0, false }
