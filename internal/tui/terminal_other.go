//go:build !windows && !linux && !darwin

package tui

import (
	"fmt"
	"os"
)

func isTerminal(f *os.File) bool { return false }
func rawTerminal(in, out *os.File) (func(), error) {
	return nil, fmt.Errorf("use --once on this platform")
}
