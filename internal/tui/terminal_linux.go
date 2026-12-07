package tui

import (
	"os"
	"syscall"
	"unsafe"
)

func term(f *os.File) (syscall.Termios, error) {
	var t syscall.Termios
	_, _, e := syscall.Syscall6(syscall.SYS_IOCTL, f.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&t)), 0, 0, 0)
	if e != 0 {
		return t, e
	}
	return t, nil
}
func isTerminal(f *os.File) bool { _, e := term(f); return e == nil }
func rawTerminal(in, out *os.File) (func(), error) {
	old, e := term(in)
	if e != nil {
		return nil, e
	}
	t := old
	t.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.ISIG
	t.Iflag &^= syscall.ICRNL | syscall.IXON
	t.Cc[syscall.VMIN] = 1
	t.Cc[syscall.VTIME] = 0
	_, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, in.Fd(), syscall.TCSETS, uintptr(unsafe.Pointer(&t)), 0, 0, 0)
	if errno != 0 {
		return nil, errno
	}
	return func() {
		syscall.Syscall6(syscall.SYS_IOCTL, in.Fd(), syscall.TCSETS, uintptr(unsafe.Pointer(&old)), 0, 0, 0)
	}, nil
}
