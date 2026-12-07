package agentconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type companionFileState struct {
	path    string
	before  []byte
	after   []byte
	existed bool
}

func backupAgentFolder(id string) string {
	if strings.HasPrefix(id, "wsl:") {
		return "wsl-" + sha256Hex([]byte(id))
	}
	return id
}

type companionBackup struct {
	Path    string `json:"path"`
	File    string `json:"file,omitempty"`
	Existed bool   `json:"existed"`
}

type backupMeta struct {
	ID         string            `json:"id"`
	AgentID    string            `json:"agent_id"`
	Path       string            `json:"path"`
	Existed    bool              `json:"existed"`
	CreatedAt  time.Time         `json:"created_at"`
	Companions []companionBackup `json:"companions,omitempty"`
}

func writeBackupWithCompanions(dataDir, agentID, path string, original []byte, existed bool, companions []companionFileState) (Backup, error) {
	id := time.Now().UTC().Format("20060102T150405.000000000Z")
	root := filepath.Join(dataDir, "agent-backups", backupAgentFolder(agentID), id)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return Backup{}, err
	}
	meta := backupMeta{ID: id, AgentID: agentID, Path: path, Existed: existed, CreatedAt: time.Now().UTC()}
	if existed {
		if err := writeConfigAtomic(filepath.Join(root, "original"), original); err != nil {
			return Backup{}, err
		}
	}
	for idx, comp := range companions {
		entry := companionBackup{Path: comp.path, Existed: comp.existed}
		if comp.existed {
			fileName := fmt.Sprintf("companion_%d", idx)
			if err := writeConfigAtomic(filepath.Join(root, fileName), comp.before); err != nil {
				return Backup{}, err
			}
			entry.File = fileName
		}
		meta.Companions = append(meta.Companions, entry)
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
	meta, err := readFullBackupMeta(dir)
	if err != nil {
		return Backup{}, err
	}
	return Backup{ID: meta.ID, AgentID: meta.AgentID, Path: meta.Path, Existed: meta.Existed, CreatedAt: meta.CreatedAt}, nil
}

func readFullBackupMeta(dir string) (backupMeta, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return backupMeta{}, err
	}
	var meta backupMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return backupMeta{}, err
	}
	return meta, nil
}

func restoreBackup(dataDir string, backup Backup) error {
	root := filepath.Join(dataDir, "agent-backups", backupAgentFolder(backup.AgentID), backup.ID)
	meta, err := readFullBackupMeta(root)
	if err != nil {
		return err
	}
	for _, comp := range meta.Companions {
		if err := rejectUnsafePath(comp.Path); err != nil {
			return err
		}
		if !comp.Existed {
			if rErr := os.Remove(comp.Path); rErr != nil && !errors.Is(rErr, os.ErrNotExist) {
				return rErr
			}
			continue
		}
		compRaw, rErr := os.ReadFile(filepath.Join(root, filepath.Base(comp.File)))
		if rErr != nil {
			return rErr
		}
		if rErr := writeConfigAtomic(comp.Path, compRaw); rErr != nil {
			return rErr
		}
	}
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
