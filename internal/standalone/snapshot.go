package standalone

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agentmesh/internal/catalog"
	"agentmesh/internal/otlp"
	"agentmesh/internal/pricing"
	"agentmesh/internal/privacy"
	"agentmesh/internal/provider"
	"agentmesh/internal/provider/ark"
	"agentmesh/internal/provider/gemini"
	"agentmesh/internal/provider/workbuddy"
	"agentmesh/internal/providerconfig"
	"agentmesh/internal/router"
	"agentmesh/internal/secrets"
)

type QuotaFetcher interface {
	FetchQuota(context.Context) (workbuddy.QuotaSummary, error)
}

type ProviderView struct {
	Catalog     catalog.Provider
	Adapter     provider.Provider
	Quota       QuotaFetcher
	Mask        string
	Error       string
	CredID      string
	CredVersion int
}

type ModelView struct {
	Catalog  catalog.Model
	Provider ProviderView
}

type Snapshot struct {
	Generation  int64
	Providers   []ProviderView
	AllModels   []catalog.Model
	Models      map[string]ModelView
	ModelList   []string
	Keys        []catalog.ClientKey
	KeyByID     map[string]catalog.ClientKey
	KeyByPrefix map[string]catalog.ClientKey
	Groups      map[string]catalog.RoutingGroup
	GroupList   []string
}

type Manager struct {
	exporter atomic.Pointer[otlp.Exporter]
	store    *catalog.Store
	keyring  *secrets.Keyring

	mu      sync.Mutex
	current atomic.Pointer[Snapshot]
	repair  atomic.Value

	privacySettings    atomic.Pointer[catalog.PrivacySettings]
	privacyDetector    atomic.Pointer[privacy.Detector]
	middlewareSettings atomic.Pointer[catalog.MiddlewareSettings]

	usageMu         sync.Mutex
	usage           map[string]*keyUsageWindow
	routeUsage      map[string]int64
	modelLatency    map[string]latencyStat
	dailyTokenLimit int

	planner *router.Planner
	traces  routingTraceRing
	privRec privacyRecordRing

	cooldownMu sync.RWMutex
	cooldowns  map[string]time.Time

	wbRuntime *workbuddy.RuntimeStore

	quotaMu         sync.Mutex
	quotaEpochs     map[string]uint64
	quotaCache      map[string]cachedProviderQuota
	quotaInflight   map[string]*inflightQuota
	quotaCacheTTL   time.Duration
	quotaRefreshMin time.Duration
}

func NewManager(store *catalog.Store, keyring *secrets.Keyring) *Manager {
	m := &Manager{
		store:           store,
		keyring:         keyring,
		usage:           map[string]*keyUsageWindow{},
		routeUsage:      map[string]int64{},
		modelLatency:    map[string]latencyStat{},
		planner:         router.NewPlanner(10 * time.Minute),
		cooldowns:       map[string]time.Time{},
		quotaEpochs:     map[string]uint64{},
		quotaCache:      map[string]cachedProviderQuota{},
		quotaInflight:   map[string]*inflightQuota{},
		quotaCacheTTL:   60 * time.Second,
		quotaRefreshMin: 5 * time.Second,
	}
	m.wbRuntime = workbuddy.NewRuntimeStore(func(providerID, credentialID string, providerRevision, credentialVersion int, updated workbuddy.Credentials) (int, bool) {
		return m.persistRefreshedWorkBuddyCredential(providerID, credentialID, providerRevision, credentialVersion, updated)
	})
	m.repair.Store("")
	m.loadCooldowns(context.Background())
	m.loadUsageCounters(context.Background())
	m.loadPrivacy(context.Background())
	m.loadMiddleware(context.Background())
	return m
}

func (m *Manager) SetDailyTokenLimit(limit int) {
	m.dailyTokenLimit = limit
}

func (m *Manager) Snapshot() *Snapshot {
	return m.current.Load()
}

func (m *Manager) Repair() string {
	value, _ := m.repair.Load().(string)
	return value
}

func (m *Manager) activateSnapshot(snapshot *Snapshot) {
	m.current.Store(snapshot)
	m.repair.Store("")
	if m.wbRuntime != nil && snapshot != nil {
		for _, pv := range snapshot.Providers {
			if workbuddy.IsWorkBuddyKind(pv.Catalog.Kind) {
				m.wbRuntime.ObserveActivation(pv.Catalog.ID, pv.Catalog.Revision, pv.CredID, pv.CredVersion)
			}
		}
	}
}

func (m *Manager) Reload(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := m.store.LoadData(ctx, m.store.DB)
	if err != nil {
		m.repair.Store("catalog_read_failed")
		return err
	}
	snapshot, err := BuildSnapshotWithRuntime(data, m.keyring, m.wbRuntime)
	if err != nil {
		m.repair.Store("snapshot_invalid")
		return err
	}
	m.activateSnapshot(snapshot)
	return nil
}

func (m *Manager) mutate(ctx context.Context, fn func(context.Context, *sql.Tx) error) error {
	return m.mutateWithPostCommit(ctx, fn, nil)
}

func (m *Manager) mutateWithPostCommit(ctx context.Context, fn func(context.Context, *sql.Tx) error, afterCommit func()) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, err := m.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(ctx, tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := catalog.IncrementGeneration(ctx, tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	data, err := m.store.LoadData(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	snapshot, err := BuildSnapshotWithRuntime(data, m.keyring, m.wbRuntime)
	if err != nil {
		_ = tx.Rollback()
		m.repair.Store("candidate_snapshot_invalid")
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if afterCommit != nil {
		afterCommit()
	}
	m.activateSnapshot(snapshot)
	return nil
}

func BuildSnapshot(data catalog.SnapshotData, keyring *secrets.Keyring) (*Snapshot, error) {
	return BuildSnapshotWithRuntime(data, keyring, nil)
}

func BuildSnapshotWithRuntime(data catalog.SnapshotData, keyring *secrets.Keyring, wbRuntime *workbuddy.RuntimeStore) (*Snapshot, error) {
	snapshot := &Snapshot{
		Generation:  data.Generation,
		Models:      map[string]ModelView{},
		KeyByID:     map[string]catalog.ClientKey{},
		KeyByPrefix: map[string]catalog.ClientKey{},
		Groups:      map[string]catalog.RoutingGroup{},
	}
	providers := map[string]*ProviderView{}
	for _, p := range data.Providers {
		view := ProviderView{Catalog: p}
		if credential, ok := data.Credentials[p.ID]; ok {
			view.Mask = credential.Mask
			view.CredID = credential.ID
			view.CredVersion = credential.Version
		}
		providers[p.ID] = &view
		snapshot.Providers = append(snapshot.Providers, view)
	}

	for index := range snapshot.Providers {
		p := &snapshot.Providers[index]
		if _, err := providerconfig.BaseURL(p.Catalog.BaseURL); err != nil {
			return nil, fmt.Errorf("invalid provider %s base URL", p.Catalog.Slug)
		}
		if err := rejectMetadataHost(p.Catalog.BaseURL); err != nil {
			return nil, fmt.Errorf("forbidden provider %s base URL", p.Catalog.Slug)
		}
		if err := validateLocalProvider(p.Catalog); err != nil {
			return nil, fmt.Errorf("invalid local provider %s: %w", p.Catalog.Slug, err)
		}
		if !p.Catalog.Enabled {
			continue
		}
		models := modelsForProvider(data.Models, p.Catalog.ID)
		isWB := workbuddy.IsWorkBuddyKind(p.Catalog.Kind)
		if len(models) == 0 && !isWB {
			continue
		}
		credential, exists := data.Credentials[p.Catalog.ID]
		var apiKey string
		if p.Catalog.AuthType == catalog.AuthBearer {
			if !exists {
				p.Error = "credential_missing"
				continue
			}
			plain, err := keyring.Decrypt(credential.Ciphertext, credential.Nonce, credential.KeyID, credentialAAD(p.Catalog.ID, credential.ID, credential.Version))
			if err != nil {
				p.Error = "credential_unreadable"
				continue
			}
			apiKey = string(plain)
		}
		aliases := map[string]string{}
		var vision, tools []string
		publicToPrivate := map[string]string{}
		for index, model := range models {
			if model.PublicID == "" || model.UpstreamID == "" || !strings.HasPrefix(model.PublicID, p.Catalog.Slug+"/") {
				return nil, fmt.Errorf("invalid model %s for provider %s", model.ID, p.Catalog.Slug)
			}
			privateAlias := fmt.Sprintf("model_%d", index)
			aliases[privateAlias] = model.UpstreamID
			publicToPrivate[model.PublicID] = privateAlias
			if model.Vision && !(isWB && workbuddy.ForceTextOnly(p.Catalog.Kind, model.UpstreamID)) {
				vision = append(vision, privateAlias)
			}
			if model.Tools {
				tools = append(tools, privateAlias)
			}
		}
		if isWB {
			wbAdapter, err := workbuddy.New(workbuddy.Config{
				ProviderID:        p.Catalog.ID,
				ProviderRevision:  p.Catalog.Revision,
				CredentialID:      credential.ID,
				CredentialVersion: credential.Version,
				Site:              p.Catalog.Kind,
				BaseURL:           p.Catalog.BaseURL,
				RawCredential:     apiKey,
				Models:            aliases,
				VisionModels:      vision,
				ToolModels:        tools,
				Runtime:           wbRuntime,
			}, providerHTTPClient(p.Catalog, 60*time.Second))
			if err != nil {
				return nil, fmt.Errorf("invalid provider %s: %w", p.Catalog.Slug, err)
			}
			p.Quota = wbAdapter
			if len(models) > 0 {
				p.Adapter = routedAdapter{Provider: wbAdapter, name: p.Catalog.Slug, publicToPrivate: publicToPrivate}
			}
			continue
		}
		if p.Catalog.Kind == catalog.ProviderGemini {
			gemAdapter, err := gemini.New(gemini.Config{
				BaseURL:      p.Catalog.BaseURL,
				APIKey:       apiKey,
				Name:         "gemini",
				Models:       aliases,
				NoAuth:       p.Catalog.AuthType == catalog.AuthNone,
				VisionModels: vision,
				ToolModels:   tools,
			}, providerHTTPClient(p.Catalog, 60*time.Second))
			if err != nil {
				return nil, fmt.Errorf("invalid provider %s: %w", p.Catalog.Slug, err)
			}
			p.Adapter = routedAdapter{Provider: gemAdapter, name: p.Catalog.Slug, publicToPrivate: publicToPrivate}
			continue
		}
		adapter, err := ark.New(ark.Config{
			BaseURL:      p.Catalog.BaseURL,
			APIKey:       apiKey,
			Name:         "compatible",
			Models:       aliases,
			NoAuth:       p.Catalog.AuthType == catalog.AuthNone,
			VisionModels: vision,
			ToolModels:   tools,
		}, providerHTTPClient(p.Catalog, 30*time.Second))
		if err != nil {
			return nil, fmt.Errorf("invalid provider %s", p.Catalog.Slug)
		}
		p.Adapter = routedAdapter{Provider: adapter, name: p.Catalog.Slug, publicToPrivate: publicToPrivate}
	}

	for index := range snapshot.Providers {
		p := snapshot.Providers[index]
		for _, model := range data.Models {
			if model.ProviderID != p.Catalog.ID || !model.Enabled || model.Stale || p.Adapter == nil {
				continue
			}
			if workbuddy.IsWorkBuddyKind(p.Catalog.Kind) && workbuddy.ForceTextOnly(p.Catalog.Kind, model.UpstreamID) {
				model.Vision = false
			}
			view := ModelView{Catalog: model, Provider: p}
			snapshot.Models[model.PublicID] = view
			snapshot.ModelList = append(snapshot.ModelList, model.PublicID)
		}
	}
	sort.Strings(snapshot.ModelList)
	allModels := make([]catalog.Model, len(data.Models))
	copy(allModels, data.Models)
	for i := range allModels {
		if pv := providers[allModels[i].ProviderID]; pv != nil && workbuddy.IsWorkBuddyKind(pv.Catalog.Kind) && workbuddy.ForceTextOnly(pv.Catalog.Kind, allModels[i].UpstreamID) {
			allModels[i].Vision = false
		}
	}
	snapshot.AllModels = allModels
	for _, key := range data.Keys {
		snapshot.Keys = append(snapshot.Keys, key)
		snapshot.KeyByID[key.ID] = key
		snapshot.KeyByPrefix[key.Prefix] = key
	}
	for _, group := range data.RoutingGroups {
		if !group.Enabled {
			continue
		}
		snapshot.Groups[group.Name] = group
		snapshot.GroupList = append(snapshot.GroupList, group.Name)
	}
	sort.Strings(snapshot.GroupList)
	return snapshot, nil
}

func modelsForProvider(models []catalog.Model, providerID string) []catalog.Model {
	out := make([]catalog.Model, 0)
	for _, model := range models {
		if model.ProviderID == providerID && model.Enabled && !model.Stale {
			out = append(out, model)
		}
	}
	return out
}

type routedAdapter struct {
	provider.Provider
	name            string
	publicToPrivate map[string]string
}

func (a routedAdapter) Name() string { return a.name }

func (a routedAdapter) SupportsImages(alias string) bool {
	private, ok := a.publicToPrivate[alias]
	if !ok {
		return false
	}
	value, ok := a.Provider.(interface{ SupportsImages(string) bool })
	return ok && value.SupportsImages(private)
}

func (a routedAdapter) SupportsTools(alias string) bool {
	private, ok := a.publicToPrivate[alias]
	if !ok {
		return false
	}
	value, ok := a.Provider.(interface{ SupportsTools(string) bool })
	return ok && value.SupportsTools(private)
}

func (a routedAdapter) BillingModel(alias string) string {
	private, ok := a.publicToPrivate[alias]
	if !ok {
		return ""
	}
	value, ok := a.Provider.(interface{ BillingModel(string) string })
	if !ok {
		return ""
	}
	return value.BillingModel(private)
}

func (a routedAdapter) Stream(ctx context.Context, request provider.ChatRequest, emit provider.Emit) error {
	private, ok := a.publicToPrivate[request.Model]
	if !ok {
		return provider.ErrProtocol
	}
	request.Model = private
	return a.Provider.Stream(ctx, request, emit)
}

type runtimeProvider struct {
	provider.Provider
	manager    *Manager
	providerID string
	model      string
	lastErr    *error
	route      *usageRoute
}

type usageRoute struct{ providerID, model string }

func (p *runtimeProvider) Stream(ctx context.Context, request provider.ChatRequest, emit provider.Emit) error {
	if p.route != nil {
		*p.route = usageRoute{p.providerID, p.model}
	}
	request.Model = p.model
	err := p.Provider.Stream(ctx, request, emit)
	if err != nil {
		if p.lastErr != nil {
			*p.lastErr = err
		}
		p.manager.recordCooldown(p.providerID, p.model, err)
		return err
	}
	p.manager.clearCooldown(p.providerID, p.model)
	return nil
}

func (p *runtimeProvider) SupportsImages(alias string) bool {
	alias = p.model
	value, ok := p.Provider.(interface{ SupportsImages(string) bool })
	return ok && value.SupportsImages(alias)
}

func (p *runtimeProvider) SupportsTools(alias string) bool {
	alias = p.model
	value, ok := p.Provider.(interface{ SupportsTools(string) bool })
	return ok && value.SupportsTools(alias)
}

type attemptRecorder struct {
	next     router.Observer
	provider string
	usage    *provider.Usage
	attempts int
}

func (*attemptRecorder) RouterObserverNonBlocking() {}

func (r *attemptRecorder) Observe(event router.AttemptEvent) {
	if event.Provider != "" {
		r.provider = event.Provider
		r.attempts++
	}
	if event.Usage != nil {
		usage := *event.Usage
		r.usage = &usage
	}
	if r.next != nil {
		r.next.Observe(event)
	}
}

type routePlanMeta struct {
	strategy    string
	matchedRule string
	intent      string
	affinityHit bool
}

type trackedStreamer struct {
	inner    router.Streamer
	recorder *attemptRecorder
	manager  *Manager
	keyID    string
	model    string
	agent    string
	plan     routePlanMeta
	lastErr  *error
	route    *usageRoute
}

func (s *trackedStreamer) LastUpstreamError() error {
	if s == nil || s.lastErr == nil {
		return nil
	}
	return *s.lastErr
}

func (s *trackedStreamer) Stream(ctx context.Context, request provider.ChatRequest, emit provider.Emit) error {
	started := time.Now()
	var usage provider.Usage
	var sawUsage bool
	err := s.inner.Stream(ctx, request, func(chunk provider.Chunk) error {
		if chunk.Usage != nil {
			usage = *chunk.Usage
			sawUsage = true
		}
		return emit(chunk)
	})
	result := "success"
	if err != nil {
		result = "error"
	}
	inputTokens, outputTokens := 0, 0
	if sawUsage {
		inputTokens, outputTokens = usage.InputTokens, usage.OutputTokens
	}
	providerID, model := s.recorder.provider, s.model
	if s.route != nil && s.route.model != "" {
		providerID, model = s.route.providerID, s.route.model
	}
	elapsed := time.Since(started)
	s.manager.recordUsageDetailed(context.Background(), s.keyID, providerID, model, inputTokens, outputTokens, usage.CachedInputTokens, usage.CacheWriteInputTokens, result)
	if err == nil {
		s.manager.recordModelLatency(providerID, model, elapsed.Milliseconds())
	}
	fallbacks := 0
	if s.recorder != nil && s.recorder.attempts > 1 {
		fallbacks = s.recorder.attempts - 1
	}
	s.manager.RecordRoutingTrace(RoutingTraceEntry{
		Timestamp:      started.UTC(),
		Agent:          s.agent,
		RequestedModel: s.model,
		SelectedModel:  model,
		Strategy:       s.plan.strategy,
		MatchedRule:    s.plan.matchedRule,
		Intent:         s.plan.intent,
		AffinityHit:    s.plan.affinityHit,
		FallbackCount:  fallbacks,
		LatencyMs:      elapsed.Milliseconds(),
		Status:         result,
	})
	if exporter := s.manager.exporter.Load(); exporter != nil {
		exporter.Record(otlp.Event{Model: model, Provider: providerID, Status: result, Started: started, Duration: elapsed, Input: int64(inputTokens), Output: int64(outputTokens)})
	}
	s.manager.Audit(context.Background(), s.keyID, "data_request", s.model, result,
		fmt.Sprintf("provider=%s input_tokens=%d output_tokens=%d", s.recorder.provider, inputTokens, outputTokens))
	return err
}

func (s *trackedStreamer) SupportsInput(request provider.ChatRequest) bool {
	value, ok := s.inner.(interface {
		SupportsInput(provider.ChatRequest) bool
	})
	return ok && value.SupportsInput(request)
}

type Resolver struct {
	manager *Manager
}

func NewResolver(manager *Manager) *Resolver { return &Resolver{manager: manager} }

func (r *Resolver) Streamer(ctx context.Context, tenantID, model string) (router.Streamer, bool) {
	return r.StreamerWithObserver(ctx, tenantID, model, nil)
}

func (r *Resolver) StreamerWithObserver(ctx context.Context, tenantID, model string, observer router.Observer) (router.Streamer, bool) {
	snapshot := r.manager.Snapshot()
	if snapshot == nil || ctx.Err() != nil {
		return nil, false
	}
	key, ok := snapshot.KeyByID[tenantID]
	if !ok || !key.Enabled {
		return nil, false
	}
	if !modelAllowed(key, model) {
		return nil, false
	}
	models, planMeta := snapshot.routeModelsPlannedWithMeta(ctx, r.manager, model, router.SessionID(ctx))
	if len(models) == 0 {
		return nil, false
	}
	var lastAttemptErr error
	route := &usageRoute{}
	providers := make([]provider.Provider, 0, len(models))
	for _, item := range models {
		if item.Provider.Adapter == nil || r.manager.cooldownActive(item.Provider.Catalog.ID, item.Catalog.PublicID) {
			continue
		}
		providers = append(providers, &runtimeProvider{
			Provider: item.Provider.Adapter, manager: r.manager,
			providerID: item.Provider.Catalog.ID, model: item.Catalog.PublicID,
			lastErr: &lastAttemptErr,
			route:   route,
		})
	}
	if len(providers) == 0 {
		return nil, false
	}
	recorder := &attemptRecorder{next: observer}
	routeCtx := router.GetRouteContext(ctx)
	return &trackedStreamer{
		inner: router.NewWithObserver(providers, recorder), recorder: recorder,
		manager: r.manager, keyID: tenantID, model: model,
		agent:   routeCtx.AgentID,
		plan:    planMeta,
		lastErr: &lastAttemptErr,
		route:   route,
	}, true
}

func (r *Resolver) Models(ctx context.Context, tenantID string) ([]string, error) {
	snapshot := r.manager.Snapshot()
	if snapshot == nil {
		return nil, errors.New("snapshot_unavailable")
	}
	key, ok := snapshot.KeyByID[tenantID]
	if !ok || !key.Enabled {
		return nil, errors.New("key_unavailable")
	}
	out := make([]string, 0, len(snapshot.ModelList)+len(snapshot.GroupList))
	for _, model := range snapshot.ModelList {
		if modelAllowed(key, model) {
			out = append(out, model)
		}
	}
	for _, group := range snapshot.GroupList {
		if modelAllowed(key, group) {
			out = append(out, group)
		}
	}
	return out, nil
}

func (r *Resolver) VisibleProviders(ctx context.Context, tenantID string) []provider.Provider {
	snapshot := r.manager.Snapshot()
	if snapshot == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []provider.Provider
	for _, p := range snapshot.Providers {
		if p.Adapter != nil && !seen[p.Catalog.ID] {
			seen[p.Catalog.ID] = true
			out = append(out, p.Adapter)
		}
	}
	return out
}

func (s *Snapshot) routeModels(model string) []ModelView {
	if view, ok := s.Models[model]; ok {
		return []ModelView{view}
	}
	group, ok := s.Groups[model]
	if !ok && strings.HasPrefix(model, "group/") {
		group, ok = s.Groups[strings.TrimPrefix(model, "group/")]
	}
	if !ok {
		return nil
	}
	members := append([]catalog.RoutingMember(nil), group.Members...)
	sort.SliceStable(members, func(i, j int) bool {
		if members[i].Priority != members[j].Priority {
			return members[i].Priority < members[j].Priority
		}
		return members[i].Weight > members[j].Weight
	})
	out := make([]ModelView, 0, len(members))
	for _, member := range members {
		if !member.Enabled {
			continue
		}
		for _, view := range s.Models {
			if view.Catalog.ID == member.ModelID && view.Provider.Adapter != nil {
				out = append(out, view)
				break
			}
		}
	}
	return out
}

// routeModelsPlanned expands nested routing groups, applies the group's
// Magpie-compatible strategy and session affinity, and returns candidates in
// the order the fallback router should try them.
func (s *Snapshot) routeModelsPlanned(m *Manager, model, sessionID string) []ModelView {
	models, _ := s.routeModelsPlannedWithMeta(context.Background(), m, model, sessionID)
	return models
}

func (s *Snapshot) routeModelsPlannedWithMeta(ctx context.Context, m *Manager, model, sessionID string) ([]ModelView, routePlanMeta) {
	if view, ok := s.Models[model]; ok {
		return []ModelView{view}, routePlanMeta{strategy: "direct"}
	}
	groupName := model
	group, ok := s.Groups[groupName]
	if !ok && strings.HasPrefix(model, "group/") {
		groupName = strings.TrimPrefix(model, "group/")
		group, ok = s.Groups[groupName]
	}
	if !ok {
		return nil, routePlanMeta{}
	}
	routeCtx := router.GetRouteContext(ctx)
	planMeta := routePlanMeta{strategy: group.Strategy}
	if strings.TrimSpace(planMeta.strategy) == "" {
		planMeta.strategy = router.ModeOrder
	}

	// Evaluate conditional routing rules (including optional intent classification).
	if len(group.Rules) > 0 {
		rules := make([]router.RouteRule, 0, len(group.Rules))
		for _, r := range group.Rules {
			rules = append(rules, router.RouteRule{
				Name:      r.Name,
				AgentID:   r.AgentID,
				MinTokens: r.MinTokens,
				HasImages: r.HasImages,
				Reasoning: r.Reasoning,
				Intent:    r.Intent,
				Target:    r.Target,
			})
		}
		if routeCtx.Intent == "" && strings.TrimSpace(group.IntentModel) != "" {
			intents := router.CollectRuleIntents(rules)
			if len(intents) > 0 {
				if preview := router.PromptPreview(ctx); preview != "" {
					routeCtx.Intent = classifyIntentWithModel(ctx, s, group.IntentModel, intents, preview)
					planMeta.intent = routeCtx.Intent
				}
			}
		} else {
			planMeta.intent = routeCtx.Intent
		}
		if matched, found := router.EvaluateRulesWithMatch(rules, routeCtx); found {
			planMeta.matchedRule = matched.Name
			if planMeta.matchedRule == "" {
				planMeta.matchedRule = matched.Target
			}
			target := strings.TrimSpace(matched.Target)
			if target != "" && target != groupName && target != "group/"+groupName {
				if view, exists := s.Models[target]; exists {
					return []ModelView{view}, planMeta
				}
				for _, view := range s.Models {
					if view.Catalog.ID == target && view.Provider.Adapter != nil {
						return []ModelView{view}, planMeta
					}
				}
				cleanTarget := strings.TrimPrefix(target, "group/")
				if _, exists := s.Groups[cleanTarget]; exists {
					subModels, subMeta := s.routeModelsPlannedWithMeta(ctx, m, cleanTarget, sessionID)
					if len(subModels) > 0 {
						subMeta.matchedRule = planMeta.matchedRule
						if planMeta.intent != "" {
							subMeta.intent = planMeta.intent
						}
						return subModels, subMeta
					}
				}
			}
		}
	}

	byID := make(map[string]ModelView, len(s.Models))
	for _, view := range s.Models {
		byID[view.Catalog.ID] = view
		byID[view.Catalog.PublicID] = view
	}
	groups := make(map[string][]string, len(s.Groups))
	meta := make(map[string]catalog.RoutingMember)
	for name, item := range s.Groups {
		members := append([]catalog.RoutingMember(nil), item.Members...)
		sort.SliceStable(members, func(i, j int) bool {
			if members[i].Priority != members[j].Priority {
				return members[i].Priority < members[j].Priority
			}
			return members[i].Weight > members[j].Weight
		})
		for _, member := range members {
			if !member.Enabled {
				continue
			}
			target := strings.TrimPrefix(member.ModelID, "group/")
			groups[name] = append(groups[name], target)
			if _, isModel := byID[target]; isModel {
				if _, exists := meta[target]; !exists || name == groupName {
					meta[target] = member
				}
			}
		}
	}
	leaves, err := router.ExpandNestedGroups(groupName, groups)
	if err != nil {
		return nil, planMeta
	}
	priceMap := make(map[string]pricing.Price, len(pricing.Builtin))
	for _, p := range pricing.Builtin {
		priceMap[strings.ToLower(p.Model)] = p
	}
	candidates := make([]router.Candidate, 0, len(leaves))
	views := make(map[string]ModelView, len(leaves))
	for _, leaf := range leaves {
		view, exists := byID[leaf]
		if !exists || view.Provider.Adapter == nil {
			continue
		}
		member := meta[leaf]
		if member.Weight <= 0 {
			member.Weight = 1
		}
		isFree := view.Provider.Catalog.Kind == catalog.ProviderOllama || view.Provider.Catalog.Kind == catalog.ProviderLMStudio
		inPrice, outPrice := -1.0, -1.0
		if p, ok := lookupModelPrice(priceMap, view.Catalog.UpstreamID, view.Catalog.PublicID); ok {
			inPrice, outPrice = p.Input, p.Output
			if p.Currency == "CNY" {
				inPrice /= pricing.USDToCNY
				outPrice /= pricing.USDToCNY
			}
			if inPrice == 0 && outPrice == 0 {
				isFree = true
			}
		}
		candidates = append(candidates, router.Candidate{
			ID:            view.Catalog.ID,
			Priority:      member.Priority,
			Weight:        member.Weight,
			UsageCount:    m.routeUsageCount(view.Provider.Catalog.ID, view.Catalog.PublicID),
			CoolingDown:   m.cooldownActive(view.Provider.Catalog.ID, view.Catalog.PublicID),
			InputPrice:    inPrice,
			OutputPrice:   outPrice,
			IsFree:        isFree,
			AvgLatencyMs:  m.avgModelLatencyMs(view.Provider.Catalog.ID, view.Catalog.PublicID),
			ContextWindow: view.Catalog.ContextLimit,
		})
		views[view.Catalog.ID] = view
	}
	if len(candidates) == 0 {
		return nil, planMeta
	}
	strategy := planMeta.strategy
	affinity := group.AffinityMode
	if strings.TrimSpace(affinity) == "" {
		affinity = router.AffinityAuto
	}
	now := time.Now().UTC()
	ordered, affHit := m.planner.OrderWithContext(strategy, affinity, sessionID, routeCtx, candidates, now)
	planMeta.affinityHit = affHit
	if sessionID != "" && affinity != router.AffinityOff && len(ordered) > 0 && !ordered[0].CoolingDown {
		m.planner.RecordAffinity(sessionID, ordered[0].ID, now)
	}
	out := make([]ModelView, 0, len(ordered))
	for _, candidate := range ordered {
		if candidate.CoolingDown {
			continue
		}
		if view, exists := views[candidate.ID]; exists {
			out = append(out, view)
		}
	}
	return out, planMeta
}

func lookupModelPrice(prices map[string]pricing.Price, upstreamID, publicID string) (pricing.Price, bool) {
	if p, ok := prices[strings.ToLower(strings.TrimSpace(upstreamID))]; ok {
		return p, true
	}
	if p, ok := prices[strings.ToLower(strings.TrimSpace(publicID))]; ok {
		return p, true
	}
	if idx := strings.LastIndex(publicID, "/"); idx >= 0 {
		if p, ok := prices[strings.ToLower(strings.TrimSpace(publicID[idx+1:]))]; ok {
			return p, true
		}
	}
	return pricing.Price{}, false
}

func (m *Manager) routeUsageCount(providerID, model string) int64 {
	m.usageMu.Lock()
	defer m.usageMu.Unlock()
	return m.routeUsage[providerID+"\x00"+model]
}

func (m *Manager) incrementRouteUsage(providerID, model string) {
	m.usageMu.Lock()
	m.routeUsage[providerID+"\x00"+model]++
	m.usageMu.Unlock()
}

func (m *Manager) AffinityEnabled() bool {
	snapshot := m.Snapshot()
	if snapshot == nil {
		return false
	}
	for _, group := range snapshot.Groups {
		mode := strings.ToLower(strings.TrimSpace(group.AffinityMode))
		if mode != "" && mode != router.AffinityOff {
			return true
		}
	}
	return false
}

func modelAllowed(key catalog.ClientKey, model string) bool {
	if len(key.ModelAllowlist) == 0 {
		return true
	}
	candidates := []string{model}
	if strings.HasPrefix(model, "group/") {
		candidates = append(candidates, strings.TrimPrefix(model, "group/"))
	} else if !strings.Contains(model, "/") {
		candidates = append(candidates, "group/"+model)
	}
	for _, allowed := range key.ModelAllowlist {
		for _, cand := range candidates {
			if allowed == cand || (strings.HasSuffix(allowed, "/*") && strings.HasPrefix(cand, strings.TrimSuffix(allowed, "*"))) {
				return true
			}
		}
	}
	return false
}

func credentialAAD(providerID, credentialID string, version int) string {
	return fmt.Sprintf("%s/%s/%d", providerID, credentialID, version)
}

func (m *Manager) authenticate(prefix string, digest []byte) (catalog.ClientKey, bool) {
	snapshot := m.Snapshot()
	if snapshot == nil {
		return catalog.ClientKey{}, false
	}
	key, ok := snapshot.KeyByPrefix[prefix]
	if !ok || !key.Enabled || key.RevokedAt != nil || len(key.Hash) != len(digest) {
		return catalog.ClientKey{}, false
	}
	var diff byte
	for index := range digest {
		diff |= key.Hash[index] ^ digest[index]
	}
	if diff != 0 {
		return catalog.ClientKey{}, false
	}
	if key.ExpiresAt != nil && !key.ExpiresAt.After(time.Now()) {
		return catalog.ClientKey{}, false
	}
	return key, true
}
