package standalone

import (
	"os"
	"path/filepath"
)

// LockForMaintenance prevents configuration restoration racing a running server.
// The caller closes the returned handle before removing the lock file itself.
func LockForMaintenance(dir string) (*os.File, error) { return lockDataDir(dir) }

// PurgeLockedData removes the verified data directory while retaining its lock
// until every other entry has gone. It does not traverse directory symlinks.
func PurgeLockedData(dir string, lock *os.File) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == "agentmesh.lock" {
			continue
		}
		if err = os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	if err = lock.Close(); err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(dir, "agentmesh.lock")); err != nil {
		return err
	}
	return os.Remove(dir)
}
