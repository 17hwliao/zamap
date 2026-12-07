package tui

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var consoleDLL = syscall.NewLazyDLL("kernel32.dll")
var getMode = consoleDLL.NewProc("GetConsoleMode")
var setMode = consoleDLL.NewProc("SetConsoleMode")

func mode(f *os.File) (uint32, bool) {
	var m uint32
	r, _, _ := getMode.Call(f.Fd(), uintptr(unsafe.Pointer(&m)))
	return m, r != 0
}
func isTerminal(f *os.File) bool { _, ok := mode(f); return ok }
func rawTerminal(in, out *os.File) (func(), error) {
	im, ok := mode(in)
	if !ok {
		return nil, fmt.Errorf("input is not a console")
	}
	om, ok := mode(out)
	if !ok {
		return nil, fmt.Errorf("output is not a console")
	}
	r, _, e := setMode.Call(in.Fd(), uintptr((im&^0x0007)|0x0200))
	if r == 0 {
		return nil, e
	}
	r, _, e = setMode.Call(out.Fd(), uintptr(om|0x0004))
	if r == 0 {
		setMode.Call(in.Fd(), uintptr(im))
		return nil, e
	}
	return func() { setMode.Call(in.Fd(), uintptr(im)); setMode.Call(out.Fd(), uintptr(om)) }, nil
}
