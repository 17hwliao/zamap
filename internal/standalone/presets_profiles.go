package standalone

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"

	"agentmesh/internal/agentconfig"
	"agentmesh/internal/presets"
	"agentmesh/internal/pricing"
)

func (s *adminService) handlePresets(w http.ResponseWriter, r *http.Request) {
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, r *http.Request, session adminSession) {
		switch {
		case r.URL.Path == "/admin/presets" && r.Method == http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"data": presets.List()})
		case r.URL.Path == "/admin/presets/sync-modelsdev" && r.Method == http.MethodPost:
			var input struct {
				URL string `json:"url"`
			}
			if r.ContentLength != 0 {
				if err := decodeJSON(r, &input); err != nil {
					writeError(w, http.StatusBadRequest, "invalid_json")
					return
				}
			}
			cat, err := presets.FetchModelsDev(r.Context(), input.URL, nil)
			if err != nil {
				writeError(w, http.StatusBadGateway, err.Error())
				return
			}
			cachePath := filepath.Join(s.app.cfg.DataDir, "modelsdev-cache.json")
			_ = presets.SaveModelsDevCache(cachePath, cat)

			pricesUpdated := 0
			if s.app.prices != nil {
				seenModel := map[string]bool{}
				for _, entry := range cat.Models {
					if seenModel[entry.ModelID] || (entry.CostInput <= 0 && entry.CostOutput <= 0) {
						continue
					}
					seenModel[entry.ModelID] = true
					if err := s.app.prices.Put(r.Context(), pricing.Price{
						Model:      entry.ModelID,
						Currency:   "USD",
						Input:      entry.CostInput,
						Output:     entry.CostOutput,
						CacheRead:  entry.CostCacheRead,
						CacheWrite: entry.CostCacheWrite,
					}); err == nil {
						pricesUpdated++
					}
				}
			}

			modelsUpdated := 0
			if data, err := s.app.manager.ListData(r.Context()); err == nil {
				_ = s.app.manager.mutate(r.Context(), func(ctx context.Context, tx *sql.Tx) error {
					for _, mdl := range data.Models {
						entry, ok := cat.Lookup(mdl.PublicID, mdl.UpstreamID)
						if !ok {
							continue
						}
						maxOut := mdl.MaxOutputTokens
						if entry.MaxOutput > 0 {
							maxOut = entry.MaxOutput
						}
						if _, err := tx.ExecContext(ctx, `UPDATE models SET tools=?,vision=?,reasoning=?,context_limit=?,max_output_tokens=? WHERE id=?`,
							boolIntForSQL(entry.ToolCall || mdl.Tools),
							boolIntForSQL(entry.Vision || mdl.Vision),
							boolIntForSQL(entry.Reasoning || mdl.Reasoning),
							entry.ContextLimit,
							maxOut,
							mdl.ID); err == nil {
							modelsUpdated++
						}
					}
					return nil
				})
			}

			writeJSON(w, http.StatusOK, map[string]any{
				"synced_at":      cat.SyncedAt,
				"source":         cat.Source,
				"catalog_models": len(cat.Models),
				"prices_updated": pricesUpdated,
				"models_updated": modelsUpdated,
				"cache_path":     cachePath,
			})
		case r.URL.Path == "/admin/presets/import" && r.Method == http.MethodPost:
			var input struct {
				Source  string `json:"source"`
				Content string `json:"content"`
				Link    string `json:"link"`
				Confirm bool   `json:"confirm"`
			}
			if err := decodeJSON(r, &input); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			raw := input.Content
			if strings.TrimSpace(raw) == "" {
				raw = input.Link
			}
			imported, err := presets.ImportBySource(input.Source, []byte(raw))
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			if !input.Confirm {
				writeJSON(w, http.StatusOK, map[string]any{"preview": imported})
				return
			}
			var created []any
			enabled := true
			for _, imp := range imported {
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
				created = append(created, safeProvider(prov))
			}
			writeJSON(w, http.StatusCreated, map[string]any{"providers": created, "count": len(created)})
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
		backupDir := s.app.agentBackupDir()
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
