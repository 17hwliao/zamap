//go:build windows

package platform

import "syscall"

const (
	keepAwakeSupported = true
	keepAwakeBackend   = "windows_set_thread_execution_state"

	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procSetThreadExecState  = kernel32.NewProc("SetThreadExecutionState")
)

func applySystemKeepAwake(enable bool) error {
	flags := uintptr(esContinuous)
	if enable {
		flags |= esSystemRequired
	}
	ret, _, err := procSetThreadExecState.Call(flags)
	if ret == 0 && err != nil && err != syscall.Errno(0) {
		return err
	}
	return nil
}
