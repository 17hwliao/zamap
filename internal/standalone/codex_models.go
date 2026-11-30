package standalone

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"

	"agentmesh/internal/auth"
	"agentmesh/internal/catalog"
	"agentmesh/internal/codexcatalog"
	"agentmesh/internal/provider/workbuddy"
)

func (a *App) handleCodexModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	tenantID, ok := auth.TenantID(r.Context())
	if !ok || tenantID == "" {
		writeError(w, http.StatusUnauthorized, "auth_failed")
		return
	}
	// Accept optional ?client_version= query parameter sent by Codex CLI / app-server.
	_ = r.URL.Query().Get("client_version")

	sources, err := a.manager.CodexSourceModelsForKey(tenantID)
	if err != nil {
		if err.Error() == "key_unavailable" {
			writeError(w, http.StatusUnauthorized, "auth_failed")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "catalog_unavailable")
		return
	}
	cat := codexcatalog.Build(sources, "")
	writeJSON(w, http.StatusOK, cat)
}

func (m *Manager) CodexSourceModelsForKey(keyID string) ([]codexcatalog.SourceModel, error) {
	snapshot := m.Snapshot()
	if snapshot == nil {
		return nil, fmt.Errorf("snapshot_unavailable")
	}
	key, ok := snapshot.KeyByID[keyID]
	if !ok || !key.Enabled {
		return nil, fmt.Errorf("key_unavailable")
	}
	return buildCodexSourcesFromSnapshot(snapshot, &key), nil
}

func (m *Manager) RenderCodexCatalogJSON(preferredEffort, ensureSlug string) ([]byte, error) {
	return m.renderCodexCatalogJSON(preferredEffort, ensureSlug, "")
}

// RenderCodexCatalogJSONForKey applies the same Client Key model allowlist to
// the static Codex catalog that GET /v1/codex/models already applies.
func (m *Manager) RenderCodexCatalogJSONForKey(preferredEffort, ensureSlug, apiKey string) ([]byte, error) {
	return m.renderCodexCatalogJSON(preferredEffort, ensureSlug, apiKey)
}

func (m *Manager) renderCodexCatalogJSON(preferredEffort, ensureSlug, apiKey string) ([]byte, error) {
	var sources []codexcatalog.SourceModel
	var key *catalog.ClientKey
	if snapshot := m.Snapshot(); snapshot != nil {
		key = clientKeyForPlaintext(snapshot, apiKey)
		sources = buildCodexSourcesFromSnapshot(snapshot, key)
	}
	ensureSlug = strings.TrimSpace(ensureSlug)
	if ensureSlug != "" && (key == nil || modelAllowed(*key, ensureSlug)) {
		found := false
		for _, s := range sources {
			if s.Slug == ensureSlug {
				found = true
				break
			}
		}
		if !found {
			sources = append([]codexcatalog.SourceModel{fallbackSourceModel(ensureSlug)}, sources...)
		}
	}
	return codexcatalog.MarshalJSONBytes(sources, preferredEffort)
}

func clientKeyForPlaintext(snapshot *Snapshot, apiKey string) *catalog.ClientKey {
	apiKey = strings.TrimSpace(apiKey)
	if snapshot == nil || apiKey == "" {
		return nil
	}
	digest := sha256.Sum256([]byte(apiKey))
	for _, key := range snapshot.Keys {
		if len(key.Hash) == len(digest) && bytes.Equal(key.Hash, digest[:]) {
			matched := key
			return &matched
		}
	}
	return nil
}

func buildCodexSourcesFromSnapshot(snapshot *Snapshot, key *catalog.ClientKey) []codexcatalog.SourceModel {
	if snapshot == nil {
		return nil
	}
	out := make([]codexcatalog.SourceModel, 0, len(snapshot.ModelList)+len(snapshot.GroupList))

	// Routing groups first (`group/<name>`), followed by concrete `<provider>/<model>` entries.
	for _, groupName := range snapshot.GroupList {
		slug := "group/" + groupName
		if key != nil && !modelAllowed(*key, slug) {
			continue
		}
		members := snapshot.routeModels(groupName)
		if len(members) == 0 {
			continue
		}
		out = append(out, buildGroupSourceModel(groupName, members))
	}

	for _, publicID := range snapshot.ModelList {
		if key != nil && !modelAllowed(*key, publicID) {
			continue
		}
		view, ok := snapshot.Models[publicID]
		if !ok {
			continue
		}
		out = append(out, buildModelViewSource(view))
	}
	return out
}

func buildModelViewSource(view ModelView) codexcatalog.SourceModel {
	provKind := view.Provider.Catalog.Kind
	provName := strings.TrimSpace(view.Provider.Catalog.Name)
	if provName == "" {
		provName = view.Provider.Catalog.Slug
	}
	upstream := view.Catalog.UpstreamID
	vision := view.Catalog.Vision
	ctxWin := codexcatalog.DefaultContextWindow
	displayName := fmt.Sprintf("%s (%s)", upstream, provName)
	var efforts []string
	defaultEffort := ""

	if workbuddy.IsWorkBuddyKind(provKind) {
		if spec, ok := workbuddy.LookupModelSpec(provKind, upstream); ok {
			if spec.DisplayName != "" {
				displayName = fmt.Sprintf("%s (%s)", spec.DisplayName, provName)
			}
			if spec.ContextWindow > 0 {
				ctxWin = spec.ContextWindow
			}
			efforts = append([]string(nil), spec.Efforts...)
			defaultEffort = spec.DefaultEffort
		}
		if workbuddy.ForceTextOnly(provKind, upstream) {
			vision = false
		}
	}

	return codexcatalog.SourceModel{
		Slug:          view.Catalog.PublicID,
		DisplayName:   displayName,
		ProviderKind:  provKind,
		UpstreamID:    upstream,
		Vision:        vision,
		Tools:         view.Catalog.Tools,
		ContextWindow: ctxWin,
		Efforts:       efforts,
		DefaultEffort: defaultEffort,
	}
}

func buildGroupSourceModel(groupName string, members []ModelView) codexcatalog.SourceModel {
	vision := false
	tools := false
	minCtx := 0
	var efforts []string
	seenEffort := map[string]bool{}
	defaultEffort := ""

	for i, member := range members {
		ms := buildModelViewSource(member)
		if ms.Vision {
			vision = true
		}
		if ms.Tools {
			tools = true
		}
		if ms.ContextWindow > 0 && (minCtx == 0 || ms.ContextWindow < minCtx) {
			minCtx = ms.ContextWindow
		}
		if i == 0 && ms.DefaultEffort != "" {
			defaultEffort = ms.DefaultEffort
		}
		effList := ms.Efforts
		if len(effList) == 0 {
			effList = []string{"low", "medium", "high"}
		}
		for _, ef := range effList {
			if !seenEffort[ef] {
				seenEffort[ef] = true
				efforts = append(efforts, ef)
			}
		}
	}
	if minCtx <= 0 {
		minCtx = codexcatalog.DefaultContextWindow
	}
	return codexcatalog.SourceModel{
		Slug:          "group/" + groupName,
		DisplayName:   fmt.Sprintf("%s (Routing Group)", groupName),
		Description:   fmt.Sprintf("AgentMesh routing group %s (%d active member(s))", groupName, len(members)),
		Vision:        vision,
		Tools:         tools,
		ContextWindow: minCtx,
		Efforts:       efforts,
		DefaultEffort: defaultEffort,
	}
}

func fallbackSourceModel(slug string) codexcatalog.SourceModel {
	provPart, modelPart, hasSlash := strings.Cut(slug, "/")
	if hasSlash && workbuddy.IsWorkBuddyKind(provPart) {
		if spec, ok := workbuddy.LookupModelSpec(provPart, modelPart); ok {
			vision := spec.Vision
			if workbuddy.ForceTextOnly(provPart, modelPart) {
				vision = false
			}
			return codexcatalog.SourceModel{
				Slug:          slug,
				DisplayName:   fmt.Sprintf("%s (%s)", spec.DisplayName, workbuddy.DisplaySiteName(provPart)),
				ProviderKind:  provPart,
				UpstreamID:    modelPart,
				Vision:        vision,
				Tools:         true,
				ContextWindow: spec.ContextWindow,
				Efforts:       spec.Efforts,
				DefaultEffort: spec.DefaultEffort,
			}
		}
	}
	return codexcatalog.SourceModel{
		Slug:          slug,
		DisplayName:   slug,
		Vision:        true,
		Tools:         true,
		ContextWindow: codexcatalog.DefaultContextWindow,
		Efforts:       []string{"low", "medium", "high"},
		DefaultEffort: "medium",
	}
}
