package library

import (
	"os"
	"path/filepath"
	"strings"
)

var reparseCheck = isReparsePoint

func ensureSafePath(path string) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return ErrAgentUnavailable
	}
	if !filepath.IsAbs(absolute) {
		return ErrAgentUnavailable
	}
	volume := filepath.VolumeName(absolute)
	current := volume + string(os.PathSeparator)
	rest := strings.TrimPrefix(absolute, current)
	for _, part := range strings.Split(rest, string(os.PathSeparator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 || reparseCheck(current, info) {
			return ErrAgentUnavailable
		}
		if !info.IsDir() && current != absolute {
			return ErrAgentUnavailable
		}
	}
	return nil
}
