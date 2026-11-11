//go:build windows

// Package sysmem reads the machine's physical memory, for the load runner's
// memory log.
package sysmem

import (
	"syscall"
	"unsafe"
)

// memoryStatusEx is Windows' MEMORYSTATUSEX.
type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

// Physical returns total and available physical memory in bytes, and the
// percentage in use; ok is false if Windows didn't say.
func Physical() (total, avail uint64, loadPct int, ok bool) {
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	if proc.Find() != nil {
		return 0, 0, 0, false
	}
	m := memoryStatusEx{Length: uint32(unsafe.Sizeof(memoryStatusEx{}))}
	if r, _, _ := proc.Call(uintptr(unsafe.Pointer(&m))); r == 0 {
		return 0, 0, 0, false
	}
	return m.TotalPhys, m.AvailPhys, int(m.MemoryLoad), true
}
