package agentconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var (
	ErrNotConnected    = errors.New("agentconfig_not_connected")
	ErrProfileNotFound = errors.New("agentconfig_profile_not_found")
	ErrProfileInvalid  = errors.New("agentconfig_profile_invalid")
)

// AppliedRecord tracks the last Zamap-managed write for one agent so Drift and
// Disconnect know the exact pre-connection backup and expected config digest.
type AppliedRecord struct {
	AgentID         string    `json:"agent_id"`
	Path            string    `json:"path"`
	Model           string    `json:"model"`
	BaseURL         string    `json:"base_url"`
	ReasoningEffort string    `json:"reasoning_effort,omitempty"`
	OriginalBackup  string    `json:"original_backup_id"`
	LastBackup      string    `json:"last_backup_id"`
	WrittenSHA256   string    `json:"written_sha256"`
	AppliedAt       time.Time `json:"applied_at"`
}

// DriftStatus compares an agent's current on-disk config against the last
// AppliedRecord written by Zamap.
type DriftStatus struct {
	AgentID            string `json:"agent_id"`
	Connected          bool   `json:"connected"`
	Drifted            bool   `json:"drifted"`
	ModifiedExternally bool   `json:"modified_externally"`
	ExpectedModel      string `json:"expected_model,omitempty"`
	ActualModel        string `json:"actual_model,omitempty"`
	ExpectedBaseURL    string `json:"expected_base_url,omitempty"`
	ActualBaseURL      string `json:"actual_base_url,omitempty"`
	OriginalBackupID   string `json:"original_backup_id,omitempty"`
}

// ProfileAgentEntry stores one agent's saved configuration in a Profile.
type ProfileAgentEntry struct {
	Model           string `json:"model"`
	BaseURL         string `json:"base_url,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

// Profile saves a multi-agent model configuration under one name (e.g. "work",
// "budget", "focus") so all agents can be switched in one operation.
type Profile struct {
	Name        string                       `json:"name"`
	Description string                       `json:"description,omitempty"`
	Agents      map[string]ProfileAgentEntry `json:"agents"`
	UpdatedAt   time.Time                    `json:"updated_at"`
}

type appliedLedger struct {
	Records map[string]AppliedRecord `json:"records"`
}

type profileStore struct {
	Profiles map[string]Profile `json:"profiles"`
}

func ledgerPath(backupDir string) string {
	return filepath.Join(backupDir, "applied.json")
}

func profilesPath(backupDir string) string {
	return filepath.Join(backupDir, "profiles.json")
}

func loadLedger(backupDir string) (appliedLedger, error) {
	ledger := appliedLedger{Records: map[string]AppliedRecord{}}
	raw, err := os.ReadFile(ledgerPath(backupDir))
	if errors.Is(err, os.ErrNotExist) {
		return ledger, nil
	}
	if err != nil {
		return ledger, err
	}
	if err := json.Unmarshal(raw, &ledger); err != nil {
		return appliedLedger{Records: map[string]AppliedRecord{}}, err
	}
	if ledger.Records == nil {
		ledger.Records = map[string]AppliedRecord{}
	}
	return ledger, nil
}

func saveLedger(backupDir string, ledger appliedLedger) error {
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return writeConfigAtomic(ledgerPath(backupDir), encoded)
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Connect applies target to an agent and records the applied ledger + original
// pre-connection stash backup so Drift and Disconnect work deterministically.
func Connect(env Env, backupDir, id string, target Target) (ApplyResult, error) {
	res, err := Apply(env, backupDir, id, target)
	if err != nil {
		return res, err
	}
	after, err := readConfig(res.Path)
	if err != nil {
		return res, err
	}
	ledger, err := loadLedger(backupDir)
	if err != nil {
		return res, err
	}
	origBackup := res.BackupID
	if prev, ok := ledger.Records[id]; ok && prev.OriginalBackup != "" {
		origBackup = prev.OriginalBackup
	}
	ledger.Records[id] = AppliedRecord{
		AgentID:         id,
		Path:            res.Path,
		Model:           target.Model,
		BaseURL:         target.BaseURL,
		ReasoningEffort: target.ReasoningEffort,
		OriginalBackup:  origBackup,
		LastBackup:      res.BackupID,
		WrittenSHA256:   sha256Hex(after),
		AppliedAt:       time.Now().UTC(),
	}
	if err := saveLedger(backupDir, ledger); err != nil {
		return res, err
	}
	return res, nil
}

// Drift checks whether a connected agent's on-disk config still matches what
// Zamap wrote.
func Drift(env Env, backupDir, id string) (DriftStatus, error) {
	ad, err := findAdapter(id)
	if err != nil {
		return DriftStatus{}, err
	}
	ledger, err := loadLedger(backupDir)
	if err != nil {
		return DriftStatus{}, err
	}
	rec, ok := ledger.Records[id]
	if !ok {
		return DriftStatus{AgentID: id, Connected: false}, nil
	}
	status := DriftStatus{
		AgentID:          id,
		Connected:        true,
		ExpectedModel:    rec.Model,
		ExpectedBaseURL:  rec.BaseURL,
		OriginalBackupID: rec.OriginalBackup,
	}
	raw, err := readConfig(rec.Path)
	if err != nil {
		status.Drifted = true
		status.ModifiedExternally = true
		return status, nil
	}
	if sha256Hex(raw) != rec.WrittenSHA256 {
		status.ModifiedExternally = true
	}
	if ad.read != nil {
		if cur, err := ad.read(raw); err == nil {
			status.ActualModel = cur.Model
			status.ActualBaseURL = cur.BaseURL
			if cur.Model != rec.Model && cur.Model != "agentmesh/"+rec.Model {
				status.Drifted = true
			}
		} else {
			status.Drifted = true
		}
	}
	if status.ModifiedExternally {
		status.Drifted = true
	}
	return status, nil
}

// Disconnect restores an agent's exact pre-Zamap configuration from its
// stashed OriginalBackup and removes the agent from the applied ledger.
func Disconnect(env Env, backupDir, id string) (ApplyResult, error) {
	ledger, err := loadLedger(backupDir)
	if err != nil {
		return ApplyResult{}, err
	}
	rec, ok := ledger.Records[id]
	if !ok || rec.OriginalBackup == "" {
		return ApplyResult{}, ErrNotConnected
	}
	res, err := Rollback(env, backupDir, id, rec.OriginalBackup)
	if err != nil {
		return ApplyResult{}, err
	}
	delete(ledger.Records, id)
	if err := saveLedger(backupDir, ledger); err != nil {
		return res, err
	}
	return res, nil
}

func loadProfiles(backupDir string) (profileStore, error) {
	store := profileStore{Profiles: map[string]Profile{}}
	raw, err := os.ReadFile(profilesPath(backupDir))
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return store, err
	}
	if err := json.Unmarshal(raw, &store); err != nil {
		return profileStore{Profiles: map[string]Profile{}}, err
	}
	if store.Profiles == nil {
		store.Profiles = map[string]Profile{}
	}
	return store, nil
}

func saveProfiles(backupDir string, store profileStore) error {
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return writeConfigAtomic(profilesPath(backupDir), encoded)
}

// SaveProfile persists a named profile. If p.Agents is empty, it snapshots all
// currently connected agents from applied.json.
func SaveProfile(backupDir string, p Profile) (Profile, error) {
	name := strings.TrimSpace(p.Name)
	if name == "" || len(name) > 64 {
		return Profile{}, ErrProfileInvalid
	}
	if len(p.Agents) == 0 {
		ledger, err := loadLedger(backupDir)
		if err != nil {
			return Profile{}, err
		}
		p.Agents = make(map[string]ProfileAgentEntry, len(ledger.Records))
		for id, rec := range ledger.Records {
			p.Agents[id] = ProfileAgentEntry{
				Model:           rec.Model,
				BaseURL:         rec.BaseURL,
				ReasoningEffort: rec.ReasoningEffort,
			}
		}
	}
	p.Name = name
	p.UpdatedAt = time.Now().UTC()
	store, err := loadProfiles(backupDir)
	if err != nil {
		return Profile{}, err
	}
	store.Profiles[name] = p
	if err := saveProfiles(backupDir, store); err != nil {
		return Profile{}, err
	}
	return p, nil
}

func ListProfiles(backupDir string) ([]Profile, error) {
	store, err := loadProfiles(backupDir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(store.Profiles))
	for name := range store.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Profile, 0, len(names))
	for _, name := range names {
		out = append(out, store.Profiles[name])
	}
	return out, nil
}

func DeleteProfile(backupDir, name string) error {
	store, err := loadProfiles(backupDir)
	if err != nil {
		return err
	}
	if _, ok := store.Profiles[name]; !ok {
		return ErrProfileNotFound
	}
	delete(store.Profiles, name)
	return saveProfiles(backupDir, store)
}

// ApplyProfile switches every agent recorded in the named profile in one move.
func ApplyProfile(env Env, backupDir, name, defaultBaseURL, apiKey string) ([]ApplyResult, error) {
	store, err := loadProfiles(backupDir)
	if err != nil {
		return nil, err
	}
	profile, ok := store.Profiles[strings.TrimSpace(name)]
	if !ok {
		return nil, ErrProfileNotFound
	}
	ids := make([]string, 0, len(profile.Agents))
	for id := range profile.Agents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	results := make([]ApplyResult, 0, len(ids))
	for _, id := range ids {
		entry := profile.Agents[id]
		base := entry.BaseURL
		if strings.TrimSpace(base) == "" {
			base = defaultBaseURL
		}
		res, err := Connect(env, backupDir, id, Target{
			Model:           entry.Model,
			BaseURL:         base,
			APIKey:          apiKey,
			ReasoningEffort: entry.ReasoningEffort,
		})
		if err != nil {
			return results, err
		}
		results = append(results, res)
	}
	return results, nil
}
