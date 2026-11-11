//go:build windows

package awake

import (
	"runtime"
	"syscall"
)

// SetThreadExecutionState flags.
const (
	esContinuous      = 0x80000000
	esSystemRequired  = 0x00000001 // no idle sleep
	esDisplayRequired = 0x00000002 // no idle display-off, the idle path into Modern Standby
)

// KeepAwake asks Windows not to sleep or turn the display off while a run
// is in progress; the eval run lost a request to Modern Standby (15:52:24-
// 15:53:11 IST). The request is held by one OS thread, so a goroutine locks
// a thread for the whole run and clears the request on release. It can't
// stop a lid close, the power button or a critical battery.
func KeepAwake() (release func(), err error) {
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("SetThreadExecutionState")
	if err := proc.Find(); err != nil {
		return func() {}, err
	}
	started := make(chan error, 1)
	done, finished := make(chan struct{}), make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(finished)
		if r, _, e := proc.Call(uintptr(esContinuous | esSystemRequired | esDisplayRequired)); r == 0 {
			started <- e
			return
		}
		started <- nil
		<-done
		proc.Call(uintptr(esContinuous))
	}()
	if err := <-started; err != nil {
		return func() {}, err
	}
	return func() { close(done); <-finished }, nil
}
