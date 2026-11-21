//go:build !windows

package agentsessions

import "os"

func isReparsePoint(_ string, info os.FileInfo) bool {
	return info != nil && info.Mode()&os.ModeSymlink != 0
}
