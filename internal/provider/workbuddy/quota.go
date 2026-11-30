package workbuddy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const APIKeyUnknownCreditsNote = "credits unknown with an API key"

type QuotaWindow struct {
	Name      string  `json:"name"`
	Used      float64 `json:"used"`
	Limit     float64 `json:"limit"`
	Remaining float64 `json:"remaining"`
	Unit      string  `json:"unit"`
	ResetsAt  string  `json:"resets_at,omitempty"`
	ExpiresAt string  `json:"expires_at,omitempty"`
}

type QuotaSummary struct {
	Account string        `json:"account"`
	Plan    string        `json:"plan"`
	Status  string        `json:"status"`
	Message string        `json:"message,omitempty"`
	Windows []QuotaWindow `json:"windows"`
}

var planBaseCodes = map[string]bool{
	"TCACA_code_002_AkiJS3ZHF5": true,
	"TCACA_code_005_maRGyrHhw1": true,
	"TCACA_code_003_FAnt7lcmRT": true,
	"TCACA_code_023_4xbGhMrE6q": true,
	"TCACA_code_026_BaESVICNoi": true,
	"TCACA_code_027_0FCGVA6vSa": true,
	"TCACA_code_043_6oIkxT7Z0S": true,
	"TCACA_code_035_ArVxJcGDsm": true,
	"TCACA_code_039_KRcQj7wUat": true,
	"TCACA_code_040_mi9rCYg46x": true,
}

const cnFreeMonthlyCode = "TCACA_code_008_cfWoLwvjU4"

var beijingDateTimePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}$`)

func (a *Adapter) FetchQuota(ctx context.Context) (QuotaSummary, error) {
	cred := a.currentCredentials(ctx)
	if cred.Source == SourceKey {
		return QuotaSummary{
			Account: cred.DisplayAccount(),
			Plan:    "API Key",
			Status:  APIKeyUnknownCreditsNote,
			Message: APIKeyUnknownCreditsNote,
			Windows: []QuotaWindow{},
		}, nil
	}

	summary, status, headers, err := a.fetchMeterEndpoint(ctx, cred, "/billing/meter/get-user-resource-summary")
	if err != nil && status == http.StatusUnauthorized && IsInvalidTokenResponse(status, headers) && cred.CanRefresh(time.Now()) {
		if refreshed, rErr := a.runtime.RefreshSingleflight(ctx, a.client, a.providerID, a.credentialID, a.providerRevision, a.credentialVersion, a.site, a.baseURL, cred); rErr == nil {
			cred = refreshed
			summary, _, _, err = a.fetchMeterEndpoint(ctx, cred, "/billing/meter/get-user-resource-summary")
		}
	}

	// Enterprise accounts report their cycle quota on get-enterprise-user-usage.
	if cred.EnterpriseID != "" {
		entData, _, _, entErr := a.fetchMeterEndpoint(ctx, cred, "/billing/meter/get-enterprise-user-usage")
		if entErr == nil {
			if win, ok := parseEnterpriseWindow(entData); ok {
				return QuotaSummary{
					Account: cred.DisplayAccount(),
					Plan:    "Enterprise",
					Status:  "ok",
					Windows: []QuotaWindow{win},
				}, nil
			}
		}
	}

	if err != nil {
		return QuotaSummary{
			Account: cred.DisplayAccount(),
			Plan:    "Unknown",
			Status:  "error",
			Message: "billing_unavailable",
			Windows: []QuotaWindow{},
		}, err
	}

	parsed := parsePersonalQuota(a.site, cred, summary)
	if len(parsed.Windows) == 0 && cred.EnterpriseID != "" {
		parsed.Plan = "Enterprise"
	}
	return parsed, nil
}

func (a *Adapter) fetchMeterEndpoint(ctx context.Context, cred Credentials, path string) (map[string]any, int, http.Header, error) {
	endpoint := ResolveEndpoint(a.site, a.baseURL, cred)
	doReq := func(method string, body io.Reader) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, endpoint+path, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "WorkBuddy/"+AppVersion)
		req.Header.Set("Authorization", "Bearer "+cred.AccessToken)
		req.Header.Set("X-User-Id", cred.UID)
		req.Header.Set("X-Domain", DomainHeaderValue(a.site, endpoint, cred))
		req.Header.Set("X-Product", "SaaS")
		req.Header.Set("X-IDE-Type", "WorkBuddy")
		if cred.EnterpriseID != "" {
			req.Header.Set("X-Enterprise-Id", cred.EnterpriseID)
			req.Header.Set("X-Tenant-Id", cred.EnterpriseID)
		}
		return a.client.Do(req)
	}

	resp, err := doReq(http.MethodGet, nil)
	if err != nil {
		return nil, 0, nil, err
	}
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		resp, err = doReq(http.MethodPost, strings.NewReader("{}"))
		if err != nil {
			return nil, 0, nil, err
		}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, resp.Header, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, resp.Header, fmt.Errorf("billing status %d", resp.StatusCode)
	}

	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, resp.StatusCode, resp.Header, err
	}
	if code := int(numberToInt64(doc["code"])); code != 0 {
		return nil, resp.StatusCode, resp.Header, fmt.Errorf("billing code %d", code)
	}
	if data, ok := doc["data"].(map[string]any); ok {
		return data, resp.StatusCode, resp.Header, nil
	}
	return doc, resp.StatusCode, resp.Header, nil
}

func parsePersonalQuota(site string, cred Credentials, sum map[string]any) QuotaSummary {
	plan := firstNonEmptyString(sum["PlanName"], sum["plan"], sum["SubscriptionPackageName"])
	if plan == "" {
		if paid, _ := sum["IsPaidUser"].(bool); paid {
			plan = "Pro"
		} else {
			plan = "Free"
		}
	}

	subCode := firstNonEmptyString(sum["SubscriptionPackageCode"])
	isPlanPkg := func(code string) bool {
		if code == "" {
			return false
		}
		if code == subCode || planBaseCodes[code] {
			return true
		}
		return site == SiteCN && code == cnFreeMonthlyCode
	}

	type bucket struct {
		used      float64
		limit     float64
		remaining float64
		hasRem    bool
		resetsAt  string
		expiresAt string
	}
	var baseBucket, extraBucket bucket

	absorb := func(dst *bucket, m map[string]any) {
		total := parseFloatField(m["CycleTotalCapacity"])
		if total == 0 {
			total = parseFloatField(m["limit"])
		}
		used := parseFloatField(m["CycleUsedCapacity"])
		if used == 0 {
			used = parseFloatField(m["used"])
		}
		dst.limit += total
		dst.used += used
		if remRaw, ok := m["CycleRemainCapacity"]; ok && remRaw != nil && fmt.Sprint(remRaw) != "" {
			dst.remaining += parseFloatField(remRaw)
			dst.hasRem = true
		}
		if r := parseWorkBuddyTimestamp(m["CycleEndTime"], m["resets_at"], m["resetsAt"]); r != "" && (dst.resetsAt == "" || r < dst.resetsAt) {
			dst.resetsAt = r
		}
		if e := parseWorkBuddyTimestamp(m["DeductionEndTime"], m["ExpiredTime"], m["expires_at"], m["expiresAt"]); e != "" && (dst.expiresAt == "" || e < dst.expiresAt) {
			dst.expiresAt = e
		}
	}

	groups, _ := sum["CreditGroups"].([]any)
	usedGroups := false
	for _, gRaw := range groups {
		gm, _ := gRaw.(map[string]any)
		if gm == nil {
			continue
		}
		if parseFloatField(gm["CycleTotalCapacity"]) <= 0 {
			continue
		}
		usedGroups = true
		kind := firstNonEmptyString(gm["Kind"], gm["kind"])
		if kind == "plan_base" {
			absorb(&baseBucket, gm)
		} else {
			absorb(&extraBucket, gm)
		}
	}

	packages, _ := sum["Packages"].([]any)
	for _, pRaw := range packages {
		pm, _ := pRaw.(map[string]any)
		if pm == nil {
			continue
		}
		code := firstNonEmptyString(pm["PackageCode"])
		target := &extraBucket
		if isPlanPkg(code) || len(packages) == 1 {
			target = &baseBucket
		}
		if !usedGroups {
			absorb(target, pm)
		} else {
			// Still extract cycle reset / expiry timestamps from package metadata.
			if r := parseWorkBuddyTimestamp(pm["CycleEndTime"], pm["resets_at"]); r != "" && (target.resetsAt == "" || r < target.resetsAt) {
				target.resetsAt = r
			}
			if e := parseWorkBuddyTimestamp(pm["DeductionEndTime"], pm["ExpiredTime"], pm["expires_at"]); e != "" && (target.expiresAt == "" || e < target.expiresAt) {
				target.expiresAt = e
			}
		}
	}

	makeWin := func(name string, b bucket) QuotaWindow {
		rem := b.limit - b.used
		if b.hasRem {
			rem = b.remaining
		}
		if rem < 0 {
			rem = 0
		}
		return QuotaWindow{
			Name:      name,
			Used:      round2(b.used),
			Limit:     round2(b.limit),
			Remaining: round2(rem),
			Unit:      "credits",
			ResetsAt:  b.resetsAt,
			ExpiresAt: b.expiresAt,
		}
	}

	var windows []QuotaWindow
	if baseBucket.limit > 0 {
		windows = append(windows, makeWin("Credits", baseBucket))
	}
	if extraBucket.limit > 0 {
		name := "Extra credits"
		if len(windows) == 0 {
			name = "Credits"
		}
		windows = append(windows, makeWin(name, extraBucket))
	}

	return QuotaSummary{
		Account: cred.DisplayAccount(),
		Plan:    plan,
		Status:  "ok",
		Windows: windows,
	}
}

func parseEnterpriseWindow(data map[string]any) (QuotaWindow, bool) {
	limit := parseFloatField(data["limitNum"])
	if limit <= 0 {
		return QuotaWindow{}, false
	}
	used := parseFloatField(data["credit"])
	rem := limit - used
	if rem < 0 {
		rem = 0
	}
	return QuotaWindow{
		Name:      "Credits",
		Used:      round2(used),
		Limit:     round2(limit),
		Remaining: round2(rem),
		Unit:      "credits",
		ResetsAt:  parseWorkBuddyTimestamp(data["cycleResetTime"], data["resets_at"]),
		ExpiresAt: parseWorkBuddyTimestamp(data["expiredTime"], data["expires_at"]),
	}, true
}

func parseFloatField(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case json.Number:
		f, _ := x.Float64()
		return f
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	default:
		return 0
	}
}

func parseWorkBuddyTimestamp(candidates ...any) string {
	beijingLoc := time.FixedZone("CST", 8*3600)
	for _, c := range candidates {
		if c == nil {
			continue
		}
		if ms := numberToInt64(c); ms > 0 {
			if ms < 10_000_000_000 {
				ms *= 1000
			}
			return time.UnixMilli(ms).UTC().Format(time.RFC3339)
		}
		s, ok := c.(string)
		if !ok {
			continue
		}
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
		if beijingDateTimePattern.MatchString(s) {
			normalized := strings.ReplaceAll(s, "T", " ")
			if t, err := time.ParseInLocation("2006-01-02 15:04:05", normalized, beijingLoc); err == nil {
				return t.UTC().Format(time.RFC3339)
			}
		}
	}
	return ""
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
