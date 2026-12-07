package standalone

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"agentmesh/internal/catalog"
	"agentmesh/internal/library"
)

type LibraryAssetInput struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
	Enabled     *bool  `json:"enabled"`
}

type LibraryApplyInput struct {
	Agents     []string `json:"agents"`
	Confirm    bool     `json:"confirm"`
	ProjectDir string   `json:"project_dir,omitempty"`
}

type LibraryRollbackInput struct {
	Agents     []string `json:"agents"`
	Force      bool     `json:"force"`
	ProjectDir string   `json:"project_dir,omitempty"`
}

type LibraryPreviewInput struct {
	Agent      string `json:"agent"`
	ProjectDir string `json:"project_dir,omitempty"`
}

type LibraryView struct {
	Assets   []catalog.LibraryAsset   `json:"assets"`
	Bindings []catalog.LibraryBinding `json:"bindings"`
	Targets  []library.Target         `json:"targets"`
}

func (a *App) ListLibrary(ctx context.Context) (LibraryView, error) {
	assets, err := a.store.ListLibraryAssets(ctx)
	if err != nil {
		return LibraryView{}, err
	}
	bindings, err := a.store.ListLibraryBindings(ctx, "")
	if err != nil {
		return LibraryView{}, err
	}
	if assets == nil {
		assets = []catalog.LibraryAsset{}
	}
	if bindings == nil {
		bindings = []catalog.LibraryBinding{}
	}
	return LibraryView{
		Assets: assets, Bindings: bindings, Targets: library.Targets(a.libraryEnv),
	}, nil
}

func (a *App) CreateLibraryAsset(ctx context.Context, input LibraryAssetInput) (catalog.LibraryAsset, error) {
	now := time.Now().UTC()
	asset, err := normalizeLibraryAsset(input, nil, now)
	if err != nil {
		return catalog.LibraryAsset{}, err
	}
	if err := a.store.CreateLibraryAsset(ctx, asset); err != nil {
		return catalog.LibraryAsset{}, err
	}
	return asset, nil
}

func (a *App) UpdateLibraryAsset(ctx context.Context, id string, input LibraryAssetInput) (catalog.LibraryAsset, error) {
	current, err := a.store.GetLibraryAsset(ctx, id)
	if err != nil {
		return catalog.LibraryAsset{}, err
	}
	asset, err := normalizeLibraryAsset(input, &current, time.Now().UTC())
	if err != nil {
		return catalog.LibraryAsset{}, err
	}
	if err := a.store.UpdateLibraryAsset(ctx, asset); err != nil {
		return catalog.LibraryAsset{}, err
	}
	return asset, nil
}

func (a *App) DeleteLibraryAsset(ctx context.Context, id string) error {
	if _, err := a.store.GetLibraryAsset(ctx, id); err != nil {
		return err
	}
	return a.store.DeleteLibraryAsset(ctx, id)
}

func (a *App) libraryEnvFor(projectDir string) library.Env {
	env := a.libraryEnv
	if strings.TrimSpace(projectDir) != "" {
		env.ProjectDir = strings.TrimSpace(projectDir)
	}
	return env
}

func (a *App) PreviewLibraryAsset(ctx context.Context, id, agentID string) (library.Change, error) {
	return a.PreviewLibraryAssetInProject(ctx, id, agentID, "")
}

func (a *App) PreviewLibraryAssetInProject(ctx context.Context, id, agentID, projectDir string) (library.Change, error) {
	asset, err := a.store.GetLibraryAsset(ctx, id)
	if err != nil {
		return library.Change{}, err
	}
	return library.PreviewByKind(a.libraryEnvFor(projectDir), strings.TrimSpace(agentID), asset.ID, asset.Kind, asset.Name, asset.Content)
}

func (a *App) ApplyLibraryAsset(ctx context.Context, id string, agents []string, confirm bool) ([]library.Result, error) {
	return a.ApplyLibraryAssetInProject(ctx, id, agents, confirm, "")
}

func (a *App) ApplyLibraryAssetInProject(ctx context.Context, id string, agents []string, confirm bool, projectDir string) ([]library.Result, error) {
	if !confirm {
		return nil, errors.New("library_apply_requires_confirm")
	}
	asset, err := a.store.GetLibraryAsset(ctx, id)
	if err != nil {
		return nil, err
	}
	if !asset.Enabled {
		return nil, errors.New("library_asset_disabled")
	}
	agents = uniqueStrings(agents)
	if len(agents) == 0 {
		return nil, errors.New("library_agents_required")
	}
	env := a.libraryEnvFor(projectDir)
	for _, agentID := range agents {
		if _, err := library.PreviewByKind(env, agentID, asset.ID, asset.Kind, asset.Name, asset.Content); err != nil {
			return nil, err
		}
	}
	existing, err := a.store.ListLibraryBindings(ctx, asset.ID)
	if err != nil {
		return nil, err
	}
	previous := map[string]catalog.LibraryBinding{}
	for _, binding := range existing {
		previous[binding.AgentID] = binding
	}
	results := make([]library.Result, 0, len(agents))
	for _, agentID := range agents {
		result, err := library.ApplyByKind(env, a.cfg.DataDir, agentID, asset.ID, asset.Kind, asset.Name, asset.Content)
		if err != nil {
			return results, err
		}
		createdFile := result.Created
		if binding, ok := previous[agentID]; ok && !binding.CreatedFile {
			createdFile = false
		}
		binding := catalog.LibraryBinding{
			AssetID: asset.ID, AgentID: agentID, Path: result.Path,
			ContentHash: result.BlockHash, CreatedFile: createdFile, AppliedAt: time.Now().UTC(),
		}
		if err := a.store.UpsertLibraryBinding(ctx, binding); err != nil {
			return results, err
		}
		results = append(results, result)
	}
	return results, nil
}

func (a *App) RollbackLibraryAsset(ctx context.Context, id string, agents []string, force bool) ([]library.RollbackResult, error) {
	return a.RollbackLibraryAssetInProject(ctx, id, agents, force, "")
}

func (a *App) RollbackLibraryAssetInProject(ctx context.Context, id string, agents []string, force bool, projectDir string) ([]library.RollbackResult, error) {
	asset, err := a.store.GetLibraryAsset(ctx, id)
	if err != nil {
		return nil, err
	}
	agents = uniqueStrings(agents)
	if len(agents) == 0 {
		return nil, errors.New("library_agents_required")
	}
	existing, err := a.store.ListLibraryBindings(ctx, asset.ID)
	if err != nil {
		return nil, err
	}
	previous := map[string]catalog.LibraryBinding{}
	for _, binding := range existing {
		previous[binding.AgentID] = binding
	}
	env := a.libraryEnvFor(projectDir)
	results := make([]library.RollbackResult, 0, len(agents))
	for _, agentID := range agents {
		binding := previous[agentID]
		result, err := library.RollbackByKind(env, a.cfg.DataDir, agentID, asset.ID, asset.Kind, asset.Name, binding.ContentHash, force)
		if err != nil {
			return results, err
		}
		if err := a.store.DeleteLibraryBinding(ctx, asset.ID, agentID); err != nil {
			return results, err
		}
		results = append(results, result)
	}
	return results, nil
}

func normalizeLibraryAsset(input LibraryAssetInput, current *catalog.LibraryAsset, now time.Time) (catalog.LibraryAsset, error) {
	asset := catalog.LibraryAsset{ID: catalog.NewID("lib"), CreatedAt: now, UpdatedAt: now, Enabled: true}
	if current != nil {
		asset = *current
		asset.UpdatedAt = now
	}
	if value := strings.TrimSpace(input.Kind); value != "" {
		asset.Kind = value
	}
	if asset.Kind == "" {
		asset.Kind = library.KindInstruction
	}
	if !library.IsSupportedKind(asset.Kind) {
		return catalog.LibraryAsset{}, errors.New("library_kind_unsupported")
	}
	if value := strings.TrimSpace(input.Name); value != "" {
		asset.Name = value
	}
	asset.Name = strings.TrimSpace(asset.Name)
	if asset.Name == "" {
		return catalog.LibraryAsset{}, errors.New("library_name_required")
	}
	if len(asset.Name) > 80 {
		return catalog.LibraryAsset{}, errors.New("library_name_invalid")
	}
	if input.Description != "" || current == nil {
		asset.Description = strings.TrimSpace(input.Description)
	}
	if len(asset.Description) > 300 {
		return catalog.LibraryAsset{}, errors.New("library_description_invalid")
	}
	if input.Content != "" || current == nil {
		asset.Content = input.Content
	}
	if err := library.ValidateAssetContent(asset.Kind, asset.Name, asset.Content); err != nil {
		return catalog.LibraryAsset{}, errors.New("library_content_invalid")
	}
	if input.Enabled != nil {
		asset.Enabled = *input.Enabled
	}
	return asset, nil
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func (s *adminService) handleLibrary(w http.ResponseWriter, r *http.Request) {
	mutation := r.Method != http.MethodGet && r.Method != http.MethodHead
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, r *http.Request, _ adminSession) {
		parts := adminParts(r.URL.Path, "library")
		switch {
		case len(parts) == 0 && r.Method == http.MethodGet:
			view, err := s.app.ListLibrary(r.Context())
			if err != nil {
				writeOperationError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, view)
		case len(parts) == 0 && r.Method == http.MethodPost:
			var input LibraryAssetInput
			if err := decodeJSON(r, &input); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			asset, err := s.app.CreateLibraryAsset(r.Context(), input)
			if err != nil {
				writeOperationError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{"asset": asset})
		case len(parts) == 1 && r.Method == http.MethodGet:
			asset, err := s.app.store.GetLibraryAsset(r.Context(), parts[0])
			if err != nil {
				writeOperationError(w, err)
				return
			}
			bindings, err := s.app.store.ListLibraryBindings(r.Context(), parts[0])
			if err != nil {
				writeOperationError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"asset": asset, "bindings": bindings})
		case len(parts) == 1 && r.Method == http.MethodPatch:
			var input LibraryAssetInput
			if err := decodeJSON(r, &input); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			asset, err := s.app.UpdateLibraryAsset(r.Context(), parts[0], input)
			if err != nil {
				writeOperationError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"asset": asset})
		case len(parts) == 1 && r.Method == http.MethodDelete:
			if err := s.app.DeleteLibraryAsset(r.Context(), parts[0]); err != nil {
				writeOperationError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case len(parts) == 2 && parts[1] == "preview" && r.Method == http.MethodPost:
			var input LibraryPreviewInput
			if err := decodeJSON(r, &input); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			change, err := s.app.PreviewLibraryAssetInProject(r.Context(), parts[0], input.Agent, input.ProjectDir)
			if err != nil {
				writeOperationError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"change": change})
		case len(parts) == 2 && parts[1] == "apply" && r.Method == http.MethodPost:
			var input LibraryApplyInput
			if err := decodeJSON(r, &input); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			results, err := s.app.ApplyLibraryAssetInProject(r.Context(), parts[0], input.Agents, input.Confirm, input.ProjectDir)
			if err != nil {
				writeOperationError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"results": results})
		case len(parts) == 2 && parts[1] == "rollback" && r.Method == http.MethodPost:
			var input LibraryRollbackInput
			if err := decodeJSON(r, &input); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			results, err := s.app.RollbackLibraryAssetInProject(r.Context(), parts[0], input.Agents, input.Force, input.ProjectDir)
			if err != nil {
				writeOperationError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"results": results})
		default:
			writeError(w, http.StatusNotFound, "not_found")
		}
	}, mutation)
}
