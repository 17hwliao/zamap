package standalone

import (
	"net/http"
	"path/filepath"
	"strings"

	"agentmesh/internal/agentconfig"
	"agentmesh/internal/presets"
)

func (s *adminService) handlePresets(w http.ResponseWriter, r *http.Request) {
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, r *http.Request, session adminSession) {
		switch {
		case r.URL.Path == "/admin/presets" && r.Method == http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"data": presets.List()})
		case r.URL.Path == "/admin/presets/import-link" && r.Method == http.MethodPost:
			var input struct {
				Link    string `json:"link"`
				Confirm bool   `json:"confirm"`
			}
			if err := decodeJSON(r, &input); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			imp, err := presets.ImportFromImportLink(input.Link)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			if !input.Confirm {
				writeJSON(w, http.StatusOK, map[string]any{"preview": imp})
				return
			}
			enabled := true
			prov, err := s.app.manager.CreateProvider(r.Context(), ProviderInput{
				Slug:     imp.Slug,
				Name:     imp.Name,
				BaseURL:  imp.BaseURL,
				Kind:     imp.Kind,
				AuthType: imp.AuthType,
				APIKey:   imp.APIKey,
				Enabled:  &enabled,
			})
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"provider": prov})
		default:
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	}, true)
}

func (s *adminService) handleProfiles(w http.ResponseWriter, r *http.Request) {
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, r *http.Request, session adminSession) {
		backupDir := filepath.Join(s.app.cfg.DataDir, "agent-backups")
		switch {
		case r.URL.Path == "/admin/profiles" && r.Method == http.MethodGet:
			items, err := agentconfig.ListProfiles(backupDir)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "profiles_list_failed")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"data": items})
		case r.URL.Path == "/admin/profiles" && r.Method == http.MethodPost:
			var input agentconfig.Profile
			if err := decodeJSON(r, &input); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			saved, err := agentconfig.SaveProfile(backupDir, input)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusCreated, saved)
		case strings.HasPrefix(r.URL.Path, "/admin/profiles/"):
			rest := strings.TrimPrefix(r.URL.Path, "/admin/profiles/")
			parts := strings.Split(rest, "/")
			name := strings.TrimSpace(parts[0])
			if name == "" {
				writeError(w, http.StatusNotFound, "not_found")
				return
			}
			if len(parts) == 1 && r.Method == http.MethodDelete {
				if err := agentconfig.DeleteProfile(backupDir, name); err != nil {
					writeError(w, http.StatusNotFound, err.Error())
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"deleted": name})
				return
			}
			if len(parts) == 2 && parts[1] == "apply" && r.Method == http.MethodPost {
				var input struct {
					BaseURL string `json:"base_url"`
					APIKey  string `json:"api_key"`
				}
				_ = decodeJSON(r, &input)
				base := strings.TrimSpace(input.BaseURL)
				if base == "" {
					base = s.app.dataURL
				}
				results, err := agentconfig.ApplyProfile(s.app.agentEnv(), backupDir, name, base, input.APIKey)
				if err != nil {
					writeError(w, http.StatusBadRequest, err.Error())
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"applied": results})
				return
			}
			writeError(w, http.StatusNotFound, "not_found")
		default:
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	}, true)
}
