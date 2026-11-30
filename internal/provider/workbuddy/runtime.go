package workbuddy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// RefreshPersistFunc persists a refreshed OAuth credential only when the
// provider revision, credential ID, and credential version still match the
// state that initiated the refresh, returning the newly persisted version.
type RefreshPersistFunc func(providerID, credentialID string, providerRevision, credentialVersion int, cred Credentials) (int, bool)

type inflightRefresh struct {
	done chan struct{}
	cred Credentials
	err  error
}

type cachedState struct {
	epoch             uint64
	credID            string
	providerRevision  int
	credentialVersion int
	cred              Credentials
	accountsResolved  bool
	updatedAt         time.Time
}

// RuntimeStore keeps mutable OAuth token state, singleflight refresh locks,
// and enterprise account lookups outside immutable control-plane Snapshots.
type RuntimeStore struct {
	mu             sync.Mutex
	epochs         map[string]uint64
	latestRevision map[string]int
	states         map[string]*cachedState
	inflight       map[string]*inflightRefresh
	recentRenew    map[string]cachedState
	recentRenewTTL time.Duration
	onRefreshed    RefreshPersistFunc
}

func NewRuntimeStore(onRefreshed RefreshPersistFunc) *RuntimeStore {
	return &RuntimeStore{
		epochs:         map[string]uint64{},
		latestRevision: map[string]int{},
		states:         map[string]*cachedState{},
		inflight:       map[string]*inflightRefresh{},
		recentRenew:    map[string]cachedState{},
		recentRenewTTL: 30 * time.Second,
		onRefreshed:    onRefreshed,
	}
}

func (s *RuntimeStore) SetRecentRenewTTL(ttl time.Duration) {
	if s == nil || ttl < 0 {
		return
	}
	s.mu.Lock()
	s.recentRenewTTL = ttl
	s.mu.Unlock()
}

// ObserveActivation records the provider revision and credential version of an
// activated (committed) Snapshot. It must never be called during candidate
// Snapshot compilation before transaction commit.
func (s *RuntimeStore) ObserveActivation(providerID string, providerRevision int, credID string, credVersion int) {
	if s == nil || providerID == "" || providerRevision <= 0 {
		return
	}
	s.mu.Lock()
	if providerRevision > s.latestRevision[providerID] {
		s.latestRevision[providerID] = providerRevision
	}
	if st, ok := s.states[providerID]; ok && st.providerRevision > 0 && st.providerRevision < providerRevision {
		if credID != "" && st.credID == credID && credVersion > 0 && st.credentialVersion == credVersion {
			// Metadata-only provider update (e.g. display name) with identical credential
			// version: promote the cached token state to the new provider revision.
			st.providerRevision = providerRevision
		} else {
			delete(s.states, providerID)
		}
	}
	s.mu.Unlock()
}

// Clear advances the provider's runtime epoch and evicts cached token/account
// state so any in-flight refresh or account lookup from a previous credential
// generation cannot write back stale state.
func (s *RuntimeStore) Clear(providerID string) {
	if s == nil || providerID == "" {
		return
	}
	prefix := providerID + "\n"
	s.mu.Lock()
	s.epochs[providerID]++
	delete(s.states, providerID)
	for k := range s.recentRenew {
		if strings.HasPrefix(k, prefix) {
			delete(s.recentRenew, k)
		}
	}
	s.mu.Unlock()
}

func (s *RuntimeStore) Current(providerID, credID string, providerRevision int, base Credentials) Credentials {
	if s == nil || base.Source == SourceKey {
		return base
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if providerRevision > s.latestRevision[providerID] {
		s.latestRevision[providerID] = providerRevision
	}
	st, ok := s.states[providerID]
	if !ok {
		return base
	}
	if st.epoch != s.epochs[providerID] {
		delete(s.states, providerID)
		return base
	}
	// Only evict cached state when the caller proves a strictly newer provider
	// revision; a delayed caller holding an older Snapshot must return its own
	// base credentials without erasing the active revision's cached tokens.
	if providerRevision > 0 && st.providerRevision > 0 {
		if providerRevision < st.providerRevision {
			return base
		}
		if providerRevision > st.providerRevision {
			delete(s.states, providerID)
			return base
		}
	}
	if s.latestRevision[providerID] > 0 && providerRevision < s.latestRevision[providerID] {
		return base
	}
	if credID != "" && st.credID != "" && st.credID != credID {
		return base
	}
	if providerRevision == 0 && st.providerRevision == 0 {
		if base.AccessToken != "" && base.ExpiresAtMs > st.cred.ExpiresAtMs && base.AccessToken != st.cred.AccessToken {
			return base
		}
	}
	return mergeTokenUpdate(base, st.cred)
}

// RefreshSingleflight performs a singleflight POST /v2/plugin/auth/token/refresh
// scoped to the provider's current epoch/revision, rejecting stale write-backs
// if the provider credential was rotated before or during the refresh.
func (s *RuntimeStore) RefreshSingleflight(
	ctx context.Context,
	client *http.Client,
	providerID, credID string,
	providerRevision, credentialVersion int,
	site, configuredBaseURL string,
	cred Credentials,
) (Credentials, error) {
	if !cred.CanRefresh(time.Now()) {
		return cred, errors.New("workbuddy_refresh_unavailable")
	}
	if s == nil {
		return doRefreshRequest(ctx, client, site, configuredBaseURL, cred)
	}

	s.mu.Lock()
	if providerRevision > s.latestRevision[providerID] {
		s.latestRevision[providerID] = providerRevision
	}
	startEpoch := s.epochs[providerID]
	isStaleCaller := s.latestRevision[providerID] > 0 && providerRevision < s.latestRevision[providerID]
	expectedVer := credentialVersion
	if !isStaleCaller {
		if st, ok := s.states[providerID]; ok && st.epoch == startEpoch && st.providerRevision == providerRevision && st.credentialVersion > expectedVer {
			expectedVer = st.credentialVersion
		}
	}
	renewTTL := s.recentRenewTTL
	flightKey := fmt.Sprintf("%s\n%d\n%s\n%d\n%d\n%s\n%s", providerID, startEpoch, credID, providerRevision, expectedVer, site, cred.RefreshToken)
	if !isStaleCaller && renewTTL > 0 {
		if recent, ok := s.recentRenew[flightKey]; ok && time.Since(recent.updatedAt) < renewTTL {
			merged := mergeTokenUpdate(cred, recent.cred)
			s.states[providerID] = &cachedState{
				epoch:             startEpoch,
				credID:            credID,
				providerRevision:  providerRevision,
				credentialVersion: recent.credentialVersion,
				cred:              merged,
				updatedAt:         time.Now(),
			}
			s.mu.Unlock()
			return merged, nil
		}
	}
	if existing, ok := s.inflight[flightKey]; ok {
		s.mu.Unlock()
		select {
		case <-existing.done:
			if existing.err != nil {
				return cred, existing.err
			}
			return mergeTokenUpdate(cred, existing.cred), nil
		case <-ctx.Done():
			return cred, ctx.Err()
		}
	}
	flight := &inflightRefresh{done: make(chan struct{})}
	s.inflight[flightKey] = flight
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.inflight, flightKey)
		s.mu.Unlock()
		close(flight.done)
	}()

	updated, err := doRefreshRequest(ctx, client, site, configuredBaseURL, cred)
	flight.cred, flight.err = updated, err
	if err != nil {
		return cred, err
	}

	s.mu.Lock()
	staleNow := s.epochs[providerID] != startEpoch ||
		(s.latestRevision[providerID] > 0 && providerRevision < s.latestRevision[providerID])
	cb := s.onRefreshed
	s.mu.Unlock()
	if staleNow {
		return updated, nil
	}

	persistedVer := expectedVer
	if cb != nil && updated.Source != SourceKey {
		if newVer, ok := cb(providerID, credID, providerRevision, expectedVer, updated); ok && newVer > persistedVer {
			persistedVer = newVer
		} else if !ok && providerID != "" && credID != "" && providerRevision > 0 {
			// Database CAS rejected stale refresh (e.g. concurrent rotation).
			return updated, nil
		}
	}

	s.mu.Lock()
	if s.epochs[providerID] == startEpoch &&
		(s.latestRevision[providerID] == 0 || providerRevision >= s.latestRevision[providerID]) {
		if st, exists := s.states[providerID]; !exists || st.providerRevision <= providerRevision {
			now := time.Now()
			nextState := cachedState{
				epoch:             startEpoch,
				credID:            credID,
				providerRevision:  providerRevision,
				credentialVersion: persistedVer,
				cred:              updated,
				updatedAt:         now,
			}
			if s.recentRenewTTL > 0 {
				s.recentRenew[flightKey] = nextState
			}
			stateCopy := nextState
			s.states[providerID] = &stateCopy
		}
	}
	s.mu.Unlock()
	return updated, nil
}

func doRefreshRequest(ctx context.Context, client *http.Client, site, configuredBaseURL string, cred Credentials) (Credentials, error) {
	endpoint := ResolveEndpoint(site, configuredBaseURL, cred)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/v2/plugin/auth/token/refresh", strings.NewReader("{}"))
	if err != nil {
		return cred, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "WorkBuddy/"+AppVersion)
	req.Header.Set("X-Refresh-Token", cred.RefreshToken)
	req.Header.Set("X-Auth-Refresh-Source", "plugin")
	req.Header.Set("X-Domain", DomainHeaderValue(site, endpoint, cred))
	if cred.EnterpriseID != "" {
		req.Header.Set("X-Enterprise-Id", cred.EnterpriseID)
		req.Header.Set("X-Tenant-Id", cred.EnterpriseID)
	}

	resp, err := client.Do(req)
	if err != nil {
		return cred, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return cred, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return cred, ClassifyError(resp.StatusCode, resp.Header, body)
	}

	var env struct {
		Code any            `json:"code"`
		Msg  string         `json:"msg"`
		Data map[string]any `json:"data"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&env); err != nil {
		return cred, errors.New("workbuddy_refresh_invalid_json")
	}
	if code := int(numberToInt64(env.Code)); code != 0 {
		return cred, ClassifyError(http.StatusUnauthorized, resp.Header, body)
	}
	data := env.Data
	if data == nil {
		var flat map[string]any
		dec2 := json.NewDecoder(bytes.NewReader(body))
		dec2.UseNumber()
		_ = dec2.Decode(&flat)
		data = flat
	}
	access := firstNonEmptyString(data["accessToken"], data["access_token"])
	if access == "" {
		return cred, errors.New("workbuddy_refresh_empty_token")
	}
	nowMs := time.Now().UnixMilli()
	next := cred
	next.AccessToken = access
	if rt := firstNonEmptyString(data["refreshToken"], data["refresh_token"]); rt != "" {
		next.RefreshToken = rt
		next.RefreshExpiresAtMs = resolveExpiryMs(data["refreshExpiresAt"], nil, nil, data["refreshExpiresIn"], nil, nowMs)
		if next.RefreshExpiresAtMs == 0 {
			next.RefreshExpiresAtMs = jwtExpiryMs(rt)
		}
	}
	if d := firstNonEmptyString(data["domain"]); d != "" {
		next.Domain = d
	}
	if tt := firstNonEmptyString(data["tokenType"], data["token_type"]); tt != "" {
		next.TokenType = tt
	}
	if exp := resolveExpiryMs(data["expiresAt"], nil, nil, data["expiresIn"], data["expires_in"], nowMs); exp > 0 {
		next.ExpiresAtMs = exp
	}
	return next, nil
}

// EnsureAccountResolved inspects GET /v2/plugin/accounts once per session when
// UID or enterprise details need to be resolved (e.g. enterprise OAuth account).
func (s *RuntimeStore) EnsureAccountResolved(
	ctx context.Context,
	client *http.Client,
	providerID, credID string,
	providerRevision int,
	site, configuredBaseURL string,
	cred Credentials,
) Credentials {
	if cred.Source == SourceKey || cred.AccessToken == "" {
		return cred
	}
	needLookup := cred.UID == "" ||
		(cred.EnterpriseID != "" && cred.EnterpriseName == "") ||
		(cred.EnterpriseID == "" && strings.ToLower(cred.AccountType) != "" && strings.ToLower(cred.AccountType) != "personal")
	if !needLookup {
		return cred
	}
	var startEpoch uint64
	if s != nil {
		s.mu.Lock()
		if providerRevision > s.latestRevision[providerID] {
			s.latestRevision[providerID] = providerRevision
		}
		startEpoch = s.epochs[providerID]
		st := s.states[providerID]
		if st != nil && st.epoch == startEpoch && st.accountsResolved &&
			(credID == "" || st.credID == "" || st.credID == credID) &&
			(providerRevision == 0 || st.providerRevision == 0 || st.providerRevision == providerRevision) {
			merged := mergeTokenUpdate(cred, st.cred)
			s.mu.Unlock()
			return merged
		}
		s.mu.Unlock()
	}

	resolved, err := fetchPluginAccount(ctx, client, site, configuredBaseURL, cred)
	if s != nil {
		s.mu.Lock()
		if s.epochs[providerID] == startEpoch &&
			(s.latestRevision[providerID] == 0 || providerRevision >= s.latestRevision[providerID]) {
			st := s.states[providerID]
			if st == nil || st.epoch != startEpoch {
				st = &cachedState{
					epoch:            startEpoch,
					credID:           credID,
					providerRevision: providerRevision,
					cred:             cred,
				}
				s.states[providerID] = st
			}
			if st.providerRevision == 0 || st.providerRevision == providerRevision {
				if err == nil {
					st.accountsResolved = true
					st.cred = resolved
					st.updatedAt = time.Now()
				}
			}
		}
		s.mu.Unlock()
	}
	if err != nil {
		return cred
	}
	return resolved
}

func fetchPluginAccount(ctx context.Context, client *http.Client, site, configuredBaseURL string, cred Credentials) (Credentials, error) {
	endpoint := ResolveEndpoint(site, configuredBaseURL, cred)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/v2/plugin/accounts", nil)
	if err != nil {
		return cred, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "WorkBuddy/"+AppVersion)
	req.Header.Set("Authorization", "Bearer "+cred.AccessToken)
	req.Header.Set("X-Domain", DomainHeaderValue(site, endpoint, cred))
	if cred.EnterpriseID != "" {
		req.Header.Set("X-Enterprise-Id", cred.EnterpriseID)
		req.Header.Set("X-Tenant-Id", cred.EnterpriseID)
	}

	resp, err := client.Do(req)
	if err != nil {
		return cred, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return cred, fmt.Errorf("accounts status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return cred, err
	}
	var env struct {
		Code any `json:"code"`
		Data struct {
			Accounts []struct {
				UID            string `json:"uid"`
				Nickname       string `json:"nickname"`
				EnterpriseID   string `json:"enterpriseId"`
				EnterpriseName string `json:"enterpriseName"`
				Type           string `json:"type"`
				LastLogin      bool   `json:"lastLogin"`
			} `json:"accounts"`
		} `json:"data"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&env); err != nil || int(numberToInt64(env.Code)) != 0 {
		return cred, errors.New("accounts decode failed")
	}

	accounts := env.Data.Accounts
	if len(accounts) == 0 {
		return cred, nil
	}
	next := cred
	for _, acc := range accounts {
		if next.UID != "" && acc.UID != next.UID {
			continue
		}
		if next.EnterpriseID != "" && strings.TrimSpace(acc.EnterpriseID) == next.EnterpriseID {
			if next.UID == "" {
				next.UID = strings.TrimSpace(acc.UID)
			}
			if next.EnterpriseName == "" {
				next.EnterpriseName = strings.TrimSpace(acc.EnterpriseName)
			}
			if next.Nickname == "" {
				next.Nickname = strings.TrimSpace(acc.Nickname)
			}
			return next, nil
		}
	}
	for _, acc := range accounts {
		if next.UID != "" && acc.UID != next.UID {
			continue
		}
		if strings.TrimSpace(acc.EnterpriseID) != "" && (acc.LastLogin || strings.EqualFold(acc.Type, next.AccountType) || len(accounts) == 1) {
			if next.UID == "" {
				next.UID = strings.TrimSpace(acc.UID)
			}
			next.EnterpriseID = strings.TrimSpace(acc.EnterpriseID)
			next.EnterpriseName = strings.TrimSpace(acc.EnterpriseName)
			if next.Nickname == "" {
				next.Nickname = strings.TrimSpace(acc.Nickname)
			}
			return next, nil
		}
	}
	if next.UID == "" && len(accounts) > 0 {
		pick := accounts[0]
		for _, acc := range accounts {
			if acc.LastLogin {
				pick = acc
				break
			}
		}
		next.UID = strings.TrimSpace(pick.UID)
		if next.Nickname == "" {
			next.Nickname = strings.TrimSpace(pick.Nickname)
		}
		if strings.TrimSpace(pick.EnterpriseID) != "" {
			next.EnterpriseID = strings.TrimSpace(pick.EnterpriseID)
			next.EnterpriseName = strings.TrimSpace(pick.EnterpriseName)
		}
	}
	return next, nil
}

func mergeTokenUpdate(base, updated Credentials) Credentials {
	out := base
	if updated.AccessToken != "" {
		out.AccessToken = updated.AccessToken
	}
	if updated.RefreshToken != "" {
		out.RefreshToken = updated.RefreshToken
	}
	if updated.ExpiresAtMs > 0 {
		out.ExpiresAtMs = updated.ExpiresAtMs
	}
	if updated.RefreshExpiresAtMs > 0 {
		out.RefreshExpiresAtMs = updated.RefreshExpiresAtMs
	}
	if updated.Domain != "" {
		out.Domain = updated.Domain
	}
	if updated.UID != "" {
		out.UID = updated.UID
	}
	if updated.EnterpriseID != "" {
		out.EnterpriseID = updated.EnterpriseID
	}
	if updated.EnterpriseName != "" {
		out.EnterpriseName = updated.EnterpriseName
	}
	if updated.Nickname != "" {
		out.Nickname = updated.Nickname
	}
	return out
}
