package standalone

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"agentmesh/internal/auth"
	"agentmesh/internal/catalog"
	"agentmesh/internal/provider/workbuddy"
)

type cachedProviderQuota struct {
	epoch            uint64
	providerRevision int
	credVersion      int
	summary          workbuddy.QuotaSummary
	fetchedAt        time.Time
	hasErr           bool
}

type inflightQuota struct {
	epoch            uint64
	providerRevision int
	credVersion      int
	done             chan struct{}
	summary          workbuddy.QuotaSummary
	fetchedAt        time.Time
}

type ClientKeyQuotaView struct {
	Name            string `json:"name"`
	DailyTokenUsed  int    `json:"daily_token_used"`
	DailyTokenLimit int    `json:"daily_token_limit"`
}

type ProviderQuotaView struct {
	ID      string                  `json:"id"`
	Name    string                  `json:"name"`
	Account string                  `json:"account"`
	Plan    string                  `json:"plan"`
	Status  string                  `json:"status"`
	Message string                  `json:"message,omitempty"`
	Windows []workbuddy.QuotaWindow `json:"windows"`
}

type ClientQuotaResponse struct {
	OK        bool                `json:"ok"`
	Key       ClientKeyQuotaView  `json:"key"`
	Providers []ProviderQuotaView `json:"providers"`
	UpdatedAt string              `json:"updated_at"`
}

type WorkBuddyDesktopImportInput struct {
	Site         string `json:"site"`
	Slug         string `json:"slug,omitempty"`
	Name         string `json:"name,omitempty"`
	BaseURL      string `json:"base_url,omitempty"`
	EnableModels *bool  `json:"enable_models,omitempty"`
	Confirm      bool   `json:"confirm"`
}

type WorkBuddyDesktopImportResult struct {
	Provider catalog.Provider        `json:"provider"`
	Account  string                  `json:"account"`
	Mask     string                  `json:"mask"`
	Models   []string                `json:"models"`
	Result   catalog.DiscoveryResult `json:"result"`
}

func (m *Manager) SetQuotaCachePolicy(ttl, refreshMin time.Duration) {
	m.quotaMu.Lock()
	defer m.quotaMu.Unlock()
	if ttl > 0 {
		m.quotaCacheTTL = ttl
	}
	if refreshMin >= 0 {
		m.quotaRefreshMin = refreshMin
	}
}

func (m *Manager) SetWorkBuddyRecentRenewTTL(ttl time.Duration) {
	if m != nil && m.wbRuntime != nil {
		m.wbRuntime.SetRecentRenewTTL(ttl)
	}
}

// persistRefreshedWorkBuddyCredential writes refreshed OAuth tokens to SQLite
// strictly with compare-and-swap semantics against the provider revision,
// credential ID, and credential version that initiated the refresh, preventing
// late refresh callbacks from overwriting an administrator's credential rotation.
func (m *Manager) persistRefreshedWorkBuddyCredential(providerID, expectedCredID string, expectedRevision, expectedCredVersion int, updated workbuddy.Credentials) (int, bool) {
	if m == nil || m.store == nil || m.keyring == nil ||
		strings.TrimSpace(providerID) == "" || strings.TrimSpace(expectedCredID) == "" ||
		expectedRevision <= 0 || expectedCredVersion <= 0 {
		return 0, false
	}
	raw, err := workbuddy.EncodeCredentials(updated)
	if err != nil {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	m.mu.Lock()
	defer m.mu.Unlock()

	tx, err := m.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, false
	}
	data, err := m.store.LoadData(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return 0, false
	}
	var prov catalog.Provider
	found := false
	for _, p := range data.Providers {
		if p.ID == providerID {
			prov, found = p, true
			break
		}
	}
	if !found || !workbuddy.IsWorkBuddyKind(prov.Kind) || prov.Revision != expectedRevision {
		_ = tx.Rollback()
		return 0, false
	}
	existing, hasExisting := data.Credentials[providerID]
	if !hasExisting || existing.ID != expectedCredID || existing.Version != expectedCredVersion {
		_ = tx.Rollback()
		return 0, false
	}
	now := time.Now().UTC()
	rotated, err := m.encryptCredential(prov.Kind, providerID, existing, raw, now)
	if err != nil {
		_ = tx.Rollback()
		return 0, false
	}
	rotated.ID = existing.ID
	rotated.CreatedAt = existing.CreatedAt
	if err := catalog.UpdateCredential(ctx, tx, rotated); err != nil {
		_ = tx.Rollback()
		return 0, false
	}
	if err := tx.Commit(); err != nil {
		return 0, false
	}
	return rotated.Version, true
}

func (m *Manager) ImportWorkBuddyDesktop(ctx context.Context, localAppData, homeDir string, input WorkBuddyDesktopImportInput) (WorkBuddyDesktopImportResult, error) {
	if !input.Confirm {
		return WorkBuddyDesktopImportResult{}, errors.New("workbuddy_import_requires_confirm")
	}
	site := strings.TrimSpace(input.Site)
	if site == "" {
		site = workbuddy.SiteCN
	}
	if !workbuddy.IsWorkBuddyKind(site) {
		return WorkBuddyDesktopImportResult{}, errors.New("provider_kind_invalid")
	}
	infoPath := workbuddy.DesktopInfoPath(site, localAppData, homeDir)
	cred, err := workbuddy.ReadDesktopAuth(site, infoPath)
	if err != nil {
		return WorkBuddyDesktopImportResult{}, err
	}
	encodedCred, err := workbuddy.EncodeCredentials(cred)
	if err != nil {
		return WorkBuddyDesktopImportResult{}, err
	}

	slug := strings.TrimSpace(input.Slug)
	if slug == "" {
		slug = site
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = workbuddy.DisplaySiteName(site)
	}
	baseURL := strings.TrimSpace(input.BaseURL)
	if baseURL == "" {
		baseURL = workbuddy.DefaultEndpoint(site)
	}
	enableModels := true
	if input.EnableModels != nil {
		enableModels = *input.EnableModels
	}

	data, err := m.loadData(ctx)
	if err != nil {
		return WorkBuddyDesktopImportResult{}, err
	}
	now := time.Now().UTC()
	var existing *catalog.Provider
	for i := range data.Providers {
		if data.Providers[i].Slug == slug {
			existing = &data.Providers[i]
			break
		}
	}

	var prov catalog.Provider
	if existing != nil {
		if existing.Kind != site {
			return WorkBuddyDesktopImportResult{}, catalog.ErrConflict
		}
		prov = *existing
		prov.Name = name
		if strings.TrimSpace(input.BaseURL) != "" {
			prov.BaseURL = baseURL
		}
		prov.Enabled = true
		prov.Revision++
		prov.UpdatedAt = now
	} else {
		prov = catalog.Provider{
			ID:        catalog.NewID("prv"),
			Slug:      slug,
			Name:      name,
			BaseURL:   baseURL,
			Kind:      site,
			AuthType:  catalog.AuthBearer,
			Enabled:   true,
			Revision:  1,
			CreatedAt: now,
			UpdatedAt: now,
		}
	}
	if err := validateProvider(prov, encodedCred, existing != nil && m.hasCredential(data, prov.ID)); err != nil {
		return WorkBuddyDesktopImportResult{}, err
	}
	existingCred := data.Credentials[prov.ID]
	encrypted, err := m.encryptCredential(site, prov.ID, existingCred, encodedCred, now)
	if err != nil {
		return WorkBuddyDesktopImportResult{}, err
	}

	builtIn := workbuddy.BuiltInModels(site)
	modelIDs := make([]string, 0, len(builtIn))
	catSpecs := make([]catalog.DiscoveredModelSpec, 0, len(builtIn))
	for _, s := range builtIn {
		modelIDs = append(modelIDs, s.ID)
		catSpecs = append(catSpecs, catalog.DiscoveredModelSpec{
			UpstreamID:      s.ID,
			Tools:           s.Tools,
			Vision:          s.Vision,
			ForceVisionOff:  workbuddy.ForceTextOnly(site, s.ID),
			MaxOutputTokens: s.MaxOutputTokens,
		})
	}

	var discResult catalog.DiscoveryResult
	err = m.mutateWithPostCommit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if existing == nil {
			if err := catalog.InsertProvider(ctx, tx, prov); err != nil {
				return err
			}
		} else {
			if err := catalog.UpdateProviderCAS(ctx, tx, prov, existing.Revision); err != nil {
				return err
			}
		}
		if existingCred.ID != "" {
			encrypted.ID = existingCred.ID
			encrypted.CreatedAt = existingCred.CreatedAt
			if err := catalog.UpdateCredential(ctx, tx, encrypted); err != nil {
				return err
			}
		} else {
			if err := catalog.InsertCredential(ctx, tx, encrypted); err != nil {
				return err
			}
		}
		var e error
		discResult, e = catalog.UpsertDiscoveredModelSpecs(ctx, tx, prov.ID, prov.Slug, catSpecs, now)
		if e != nil {
			return e
		}
		if enableModels {
			if _, e := tx.ExecContext(ctx, `UPDATE models SET enabled=1, updated_at=? WHERE provider_id=? AND stale=0`, now.Format(time.RFC3339Nano), prov.ID); e != nil {
				return e
			}
		}
		return nil
	}, func() {
		if m.wbRuntime != nil {
			m.wbRuntime.Clear(prov.ID)
		}
		m.invalidateQuotaCache(prov.ID)
	})
	if err != nil {
		return WorkBuddyDesktopImportResult{}, err
	}
	return WorkBuddyDesktopImportResult{
		Provider: prov,
		Account:  cred.DisplayAccount(),
		Mask:     cred.Mask(),
		Models:   modelIDs,
		Result:   discResult,
	}, nil
}

func (m *Manager) invalidateQuotaCache(providerID string) {
	m.quotaMu.Lock()
	m.quotaEpochs[providerID]++
	delete(m.quotaCache, providerID)
	delete(m.quotaInflight, providerID)
	m.quotaMu.Unlock()
}

func (a *App) handleUsageQuota(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	tenantID, ok := auth.TenantID(r.Context())
	if !ok || tenantID == "" {
		writeError(w, http.StatusUnauthorized, "auth_failed")
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("refresh")))
	refresh := q == "1" || q == "true"
	resp, err := a.manager.ClientQuota(r.Context(), tenantID, refresh)
	if err != nil {
		if err.Error() == "key_unavailable" {
			writeError(w, http.StatusUnauthorized, "auth_failed")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "quota_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (m *Manager) ClientQuota(ctx context.Context, keyID string, refresh bool) (ClientQuotaResponse, error) {
	snapshot := m.Snapshot()
	if snapshot == nil {
		return ClientQuotaResponse{}, errors.New("snapshot_unavailable")
	}
	key, ok := snapshot.KeyByID[keyID]
	if !ok || !key.Enabled {
		return ClientQuotaResponse{}, errors.New("key_unavailable")
	}

	used := m.KeyDailyUsage(key.ID)
	limit := effectiveDailyTokenLimit(key.DailyTokens, m.DailyTokenLimit())

	providers := make([]ProviderQuotaView, 0)
	var latest time.Time
	for _, pv := range snapshot.Providers {
		if !pv.Catalog.Enabled || pv.Quota == nil {
			continue
		}
		if !keyCanAccessProvider(snapshot, key, pv) {
			continue
		}
		summary, fetchedAt := m.fetchCachedProviderQuota(ctx, pv.Catalog.ID, pv.Catalog.Revision, pv.CredVersion, pv.Quota, refresh)
		if fetchedAt.After(latest) {
			latest = fetchedAt
		}
		windows := summary.Windows
		if windows == nil {
			windows = []workbuddy.QuotaWindow{}
		}
		providers = append(providers, ProviderQuotaView{
			ID:      pv.Catalog.Slug,
			Name:    pv.Catalog.Name,
			Account: summary.Account,
			Plan:    summary.Plan,
			Status:  summary.Status,
			Message: summary.Message,
			Windows: windows,
		})
	}
	if latest.IsZero() {
		latest = time.Now().UTC()
	}
	return ClientQuotaResponse{
		OK: true,
		Key: ClientKeyQuotaView{
			Name:            key.Name,
			DailyTokenUsed:  used,
			DailyTokenLimit: limit,
		},
		Providers: providers,
		UpdatedAt: latest.UTC().Format(time.RFC3339),
	}, nil
}

func (m *Manager) fetchCachedProviderQuota(
	ctx context.Context,
	providerID string,
	providerRevision int,
	credVersion int,
	fetcher QuotaFetcher,
	refresh bool,
) (workbuddy.QuotaSummary, time.Time) {
	now := time.Now().UTC()
	m.quotaMu.Lock()
	startEpoch := m.quotaEpochs[providerID]
	ttl := m.quotaCacheTTL
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	minRefresh := m.quotaRefreshMin
	if cached, ok := m.quotaCache[providerID]; ok &&
		cached.epoch == startEpoch &&
		cached.providerRevision == providerRevision &&
		cached.credVersion == credVersion {
		age := now.Sub(cached.fetchedAt)
		effectiveTTL := ttl
		if cached.hasErr && minRefresh > 0 && minRefresh < effectiveTTL {
			effectiveTTL = minRefresh
		}
		if !refresh && age < effectiveTTL {
			m.quotaMu.Unlock()
			return cached.summary, cached.fetchedAt
		}
		if refresh && minRefresh > 0 && age < minRefresh {
			m.quotaMu.Unlock()
			return cached.summary, cached.fetchedAt
		}
	}
	if call, ok := m.quotaInflight[providerID]; ok &&
		call.epoch == startEpoch &&
		call.providerRevision == providerRevision &&
		call.credVersion == credVersion {
		m.quotaMu.Unlock()
		select {
		case <-call.done:
			return call.summary, call.fetchedAt
		case <-ctx.Done():
			return workbuddy.QuotaSummary{Status: "error", Message: "request_canceled", Windows: []workbuddy.QuotaWindow{}}, time.Now().UTC()
		}
	}
	call := &inflightQuota{
		epoch:            startEpoch,
		providerRevision: providerRevision,
		credVersion:      credVersion,
		done:             make(chan struct{}),
	}
	m.quotaInflight[providerID] = call
	m.quotaMu.Unlock()

	fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	summary, err := fetcher.FetchQuota(fetchCtx)
	cancel()
	fetchedAt := time.Now().UTC()
	if summary.Windows == nil {
		summary.Windows = []workbuddy.QuotaWindow{}
	}
	if summary.Status == "" {
		if err != nil {
			summary.Status = "error"
		} else {
			summary.Status = "ok"
		}
	}

	m.quotaMu.Lock()
	call.summary = summary
	call.fetchedAt = fetchedAt
	if cur, ok := m.quotaInflight[providerID]; ok && cur == call {
		delete(m.quotaInflight, providerID)
	}
	// Only populate the cache if no provider rotation/invalidation occurred
	// while the billing HTTP call was in flight, and never overwrite a newer
	// provider revision with a delayed call from an older Snapshot.
	if m.quotaEpochs[providerID] == startEpoch {
		if existing, ok := m.quotaCache[providerID]; !ok || providerRevision >= existing.providerRevision {
			m.quotaCache[providerID] = cachedProviderQuota{
				epoch:            startEpoch,
				providerRevision: providerRevision,
				credVersion:      credVersion,
				summary:          summary,
				fetchedAt:        fetchedAt,
				hasErr:           err != nil,
			}
		}
	}
	close(call.done)
	m.quotaMu.Unlock()
	return summary, fetchedAt
}

func effectiveDailyTokenLimit(keyLimit, globalLimit int) int {
	switch {
	case keyLimit > 0 && globalLimit > 0:
		if keyLimit < globalLimit {
			return keyLimit
		}
		return globalLimit
	case keyLimit > 0:
		return keyLimit
	case globalLimit > 0:
		return globalLimit
	default:
		return 0
	}
}

func keyCanAccessProvider(snapshot *Snapshot, key catalog.ClientKey, pv ProviderView) bool {
	if len(key.ModelAllowlist) == 0 {
		return true
	}
	if modelAllowed(key, pv.Catalog.Slug+"/__probe__") {
		return true
	}
	for _, view := range snapshot.Models {
		if view.Provider.Catalog.ID == pv.Catalog.ID && modelAllowed(key, view.Catalog.PublicID) {
			return true
		}
	}
	for _, group := range snapshot.GroupList {
		if !modelAllowed(key, group) {
			continue
		}
		for _, member := range snapshot.routeModels(group) {
			if member.Provider.Catalog.ID == pv.Catalog.ID {
				return true
			}
		}
	}
	return false
}
