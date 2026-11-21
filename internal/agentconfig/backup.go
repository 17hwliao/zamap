package agentconfig

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type backupMeta struct {
	ID        string    `json:"id"`
	AgentID   string    `json:"agent_id"`
	Path      string    `json:"path"`
	Existed   bool      `json:"existed"`
	CreatedAt time.Time `json:"created_at"`
}

func writeBackup(dataDir, agentID, path string, original []byte, existed bool) (Backup, error) {
	id := time.Now().UTC().Format("20060102T150405.000000000Z")
	root := filepath.Join(dataDir, "agent-backups", agentID, id)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return Backup{}, err
	}
	meta := backupMeta{ID: id, AgentID: agentID, Path: path, Existed: existed, CreatedAt: time.Now().UTC()}
	if existed {
		if err := writeConfigAtomic(filepath.Join(root, "original"), original); err != nil {
			return Backup{}, err
		}
	}
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return Backup{}, err
	}
	if err := writeConfigAtomic(filepath.Join(root, "meta.json"), append(raw, '\n')); err != nil {
		return Backup{}, err
	}
	return Backup{ID: meta.ID, AgentID: meta.AgentID, Path: meta.Path, Existed: meta.Existed, CreatedAt: meta.CreatedAt}, nil
}

func readBackupMeta(dir string) (Backup, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return Backup{}, err
	}
	var meta backupMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return Backup{}, err
	}
	return Backup{ID: meta.ID, AgentID: meta.AgentID, Path: meta.Path, Existed: meta.Existed, CreatedAt: meta.CreatedAt}, nil
}

func restoreBackup(dataDir string, backup Backup) error {
	root := filepath.Join(dataDir, "agent-backups", backup.AgentID, backup.ID)
	if !backup.Existed {
		err := os.Remove(backup.Path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	raw, err := os.ReadFile(filepath.Join(root, "original"))
	if err != nil {
		return err
	}
	return writeConfigAtomic(backup.Path, raw)
}
