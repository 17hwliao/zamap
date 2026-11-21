//go:build !windows

package agentconfig

import "os"

func isReparsePoint(os.FileInfo) bool { return false }
