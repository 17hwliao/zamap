package router

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type sessionContextKey struct{}
type routeContextKey struct{}
type promptPreviewContextKey struct{}

// WithSessionID attaches a prompt-cache/session identifier to a request so the
// standalone resolver can apply session-affinity routing without changing the
// gateway's public Streamer contract.
func WithSessionID(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, strings.TrimSpace(sessionID))
}

func SessionID(ctx context.Context) string {
	value, _ := ctx.Value(sessionContextKey{}).(string)
	return value
}

// WithRouteContext attaches request metadata for rule-based and fit/intent routing.
func WithRouteContext(ctx context.Context, rc RouteContext) context.Context {
	return context.WithValue(ctx, routeContextKey{}, rc)
}

func GetRouteContext(ctx context.Context) RouteContext {
	value, _ := ctx.Value(routeContextKey{}).(RouteContext)
	return value
}

// WithPromptPreview attaches a short user prompt preview for intent classification.
func WithPromptPreview(ctx context.Context, preview string) context.Context {
	return context.WithValue(ctx, promptPreviewContextKey{}, strings.TrimSpace(preview))
}

func PromptPreview(ctx context.Context) string {
	value, _ := ctx.Value(promptPreviewContextKey{}).(string)
	return value
}

const (
	ModeOrder    = "order"
	ModeRotate   = "rotate"
	ModeUsage    = "usage"
	ModeWeight   = "weight"
	ModeSmart    = "smart"
	ModePace     = "pace"
	ModeFree     = "free"
	ModeFast     = "fast"
	ModeCheap    = "cheap"
	ModeExpiring = "expiring"
	ModeFit      = "fit"

	AffinityAuto    = "auto"
	AffinitySession = "session"
	AffinityTurn    = "turn"
	AffinityOff     = "off"
	AffinityStrict  = "strict"
)

var ErrGroupCycle = errors.New("routing_group_cycle")

// Candidate describes one routable target member inside a routing group.
type Candidate struct {
	ID             string
	Priority       int
	Weight         int
	UsageCount     int64
	QuotaRemaining float64   // 0..1 fraction remaining (for smart/pace/expiring)
	QuotaResetAt   time.Time // next reset timestamp (for smart/pace/expiring)
	CoolingDown    bool
	InputPrice     float64 // USD per 1M input tokens (<0 means unknown)
	OutputPrice    float64 // USD per 1M output tokens (<0 means unknown)
	IsFree         bool    // true if zero-cost or local free tier
	AvgLatencyMs   int64   // rolling average latency in ms (0 means unknown)
	ContextWindow  int     // max context tokens (0 means unknown)
}

// Planner orders candidates using Magpie-compatible routing strategies and
// maintains thread-safe round-robin & prompt-cache session affinity state.
type Planner struct {
	rotator  atomic.Uint64
	affMu    sync.RWMutex
	affinity map[string]affinityEntry
	affTTL   time.Duration
}

type affinityEntry struct {
	CandidateID string
	ExpiresAt   time.Time
}

func NewPlanner(affinityTTL time.Duration) *Planner {
	if affinityTTL <= 0 {
		affinityTTL = 5 * time.Minute
	}
	return &Planner{
		affinity: map[string]affinityEntry{},
		affTTL:   affinityTTL,
	}
}

// Order returns a prioritized candidate plan according to mode and optional
// session affinity. Cooling-down candidates are pushed to the tail.
func (p *Planner) Order(mode, affinityMode, sessionID string, candidates []Candidate, now time.Time) []Candidate {
	ordered, _ := p.OrderWithContext(mode, affinityMode, sessionID, RouteContext{}, candidates, now)
	return ordered
}

// OrderWithContext returns a prioritized candidate plan using both strategy and
// turn context (e.g. EstimatedTokens for fit), along with whether session affinity matched.
func (p *Planner) OrderWithContext(mode, affinityMode, sessionID string, routeCtx RouteContext, candidates []Candidate, now time.Time) ([]Candidate, bool) {
	if len(candidates) <= 1 {
		out := make([]Candidate, len(candidates))
		copy(out, candidates)
		return out, false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var active, cooling []Candidate
	for _, c := range candidates {
		if c.CoolingDown {
			cooling = append(cooling, c)
		} else {
			active = append(active, c)
		}
	}

	sortCandidates := func(list []Candidate) {
		switch strings.ToLower(strings.TrimSpace(mode)) {
		case ModeRotate:
			if len(list) > 1 {
				offset := int(p.rotator.Add(1)-1) % len(list)
				rotated := make([]Candidate, 0, len(list))
				rotated = append(rotated, list[offset:]...)
				rotated = append(rotated, list[:offset]...)
				copy(list, rotated)
			}
		case ModeUsage:
			sort.SliceStable(list, func(i, j int) bool {
				if list[i].UsageCount != list[j].UsageCount {
					return list[i].UsageCount < list[j].UsageCount
				}
				return list[i].Priority < list[j].Priority
			})
		case ModeWeight:
			sort.SliceStable(list, func(i, j int) bool {
				wi, wj := maxInt(list[i].Weight, 1), maxInt(list[j].Weight, 1)
				// Higher weight / (usage+1) goes first for smooth deterministic weighted distribution.
				lhs := float64(wi) / float64(list[i].UsageCount+1)
				rhs := float64(wj) / float64(list[j].UsageCount+1)
				if lhs != rhs {
					return lhs > rhs
				}
				return list[i].Priority < list[j].Priority
			})
		case ModeSmart:
			// Prefer candidates with remaining quota whose reset is soonest.
			sort.SliceStable(list, func(i, j int) bool {
				iHas := list[i].QuotaRemaining > 0
				jHas := list[j].QuotaRemaining > 0
				if iHas != jHas {
					return iHas
				}
				if !list[i].QuotaResetAt.Equal(list[j].QuotaResetAt) {
					if list[i].QuotaResetAt.IsZero() {
						return false
					}
					if list[j].QuotaResetAt.IsZero() {
						return true
					}
					return list[i].QuotaResetAt.Before(list[j].QuotaResetAt)
				}
				return list[i].Priority < list[j].Priority
			})
		case ModePace:
			// Prefer candidate with highest remaining quota per hour until reset.
			sort.SliceStable(list, func(i, j int) bool {
				pi := paceScore(list[i], now)
				pj := paceScore(list[j], now)
				if pi != pj {
					return pi > pj
				}
				return list[i].Priority < list[j].Priority
			})
		case ModeFree:
			// Prefer explicitly free or zero-cost candidates first, then cheapest, then priority.
			sort.SliceStable(list, func(i, j int) bool {
				fi, fj := isCandidateFree(list[i]), isCandidateFree(list[j])
				if fi != fj {
					return fi
				}
				ci, iKnown := candidateCost(list[i])
				cj, jKnown := candidateCost(list[j])
				if iKnown != jKnown {
					return iKnown
				}
				if iKnown && ci != cj {
					return ci < cj
				}
				return list[i].Priority < list[j].Priority
			})
		case ModeFast:
			// Prefer candidates with lowest measured latency (unknown latency goes after known).
			sort.SliceStable(list, func(i, j int) bool {
				iKnown, jKnown := list[i].AvgLatencyMs > 0, list[j].AvgLatencyMs > 0
				if iKnown != jKnown {
					return iKnown
				}
				if iKnown && list[i].AvgLatencyMs != list[j].AvgLatencyMs {
					return list[i].AvgLatencyMs < list[j].AvgLatencyMs
				}
				return list[i].Priority < list[j].Priority
			})
		case ModeCheap:
			// Prefer lowest combined token price (unknown price goes after known).
			sort.SliceStable(list, func(i, j int) bool {
				ci, iKnown := candidateCost(list[i])
				cj, jKnown := candidateCost(list[j])
				if iKnown != jKnown {
					return iKnown
				}
				if iKnown && ci != cj {
					return ci < cj
				}
				return list[i].Priority < list[j].Priority
			})
		case ModeExpiring:
			// Prefer candidates with quota remaining whose reset window expires soonest.
			sort.SliceStable(list, func(i, j int) bool {
				iActive := list[i].QuotaRemaining > 0 && !list[i].QuotaResetAt.IsZero()
				jActive := list[j].QuotaRemaining > 0 && !list[j].QuotaResetAt.IsZero()
				if iActive != jActive {
					return iActive
				}
				if iActive && !list[i].QuotaResetAt.Equal(list[j].QuotaResetAt) {
					return list[i].QuotaResetAt.Before(list[j].QuotaResetAt)
				}
				if !list[i].QuotaResetAt.Equal(list[j].QuotaResetAt) {
					if list[i].QuotaResetAt.IsZero() {
						return false
					}
					if list[j].QuotaResetAt.IsZero() {
						return true
					}
					return list[i].QuotaResetAt.Before(list[j].QuotaResetAt)
				}
				return list[i].Priority < list[j].Priority
			})
		case ModeFit:
			// Prefer candidates whose context window fits EstimatedTokens (tightest fit first),
			// pushing too-small windows behind sufficient ones.
			needed := routeCtx.EstimatedTokens
			sort.SliceStable(list, func(i, j int) bool {
				wi, wj := list[i].ContextWindow, list[j].ContextWindow
				if needed > 0 {
					iFits := wi >= needed
					jFits := wj >= needed
					if iFits != jFits {
						return iFits
					}
					if iFits && wi != wj {
						return wi < wj // smallest sufficient context window first
					}
					if !iFits && wi != wj {
						return wi > wj // largest available fallback
					}
				} else if wi != wj {
					if wi == 0 {
						return false
					}
					if wj == 0 {
						return true
					}
					return wi > wj
				}
				return list[i].Priority < list[j].Priority
			})
		default: // ModeOrder
			sort.SliceStable(list, func(i, j int) bool {
				if list[i].Priority != list[j].Priority {
					return list[i].Priority < list[j].Priority
				}
				return list[i].Weight > list[j].Weight
			})
		}
	}

	sortCandidates(active)
	sortCandidates(cooling)
	ordered := append(active, cooling...)

	// Apply prompt-cache session affinity if enabled.
	affinityHit := false
	affMode := strings.ToLower(strings.TrimSpace(affinityMode))
	if sessionID != "" && affMode != "" && affMode != AffinityOff {
		if stickyID, ok := p.lookupAffinity(sessionID, now); ok {
			for idx, c := range ordered {
				if c.ID == stickyID {
					if !c.CoolingDown {
						affinityHit = true
						if affMode == AffinityStrict {
							return []Candidate{c}, true
						}
						if idx > 0 {
							reordered := make([]Candidate, 0, len(ordered))
							reordered = append(reordered, c)
							reordered = append(reordered, ordered[:idx]...)
							reordered = append(reordered, ordered[idx+1:]...)
							ordered = reordered
						}
					}
					break
				}
			}
		}
	}
	return ordered, affinityHit
}

func isCandidateFree(c Candidate) bool {
	if c.IsFree {
		return true
	}
	cost, known := candidateCost(c)
	return known && cost == 0
}

func candidateCost(c Candidate) (float64, bool) {
	if c.IsFree {
		return 0, true
	}
	if c.InputPrice < 0 && c.OutputPrice < 0 {
		return 0, false
	}
	if c.InputPrice == 0 && c.OutputPrice == 0 {
		return 0, false
	}
	in, out := c.InputPrice, c.OutputPrice
	if in < 0 {
		in = 0
	}
	if out < 0 {
		out = 0
	}
	return in + out, true
}

// RecordAffinity pins sessionID to candidateID for the configured prompt-cache TTL.
func (p *Planner) RecordAffinity(sessionID, candidateID string, now time.Time) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(candidateID) == "" {
		return
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	p.affMu.Lock()
	p.affinity[sessionID] = affinityEntry{CandidateID: candidateID, ExpiresAt: now.Add(p.affTTL)}
	p.affMu.Unlock()
}

func (p *Planner) lookupAffinity(sessionID string, now time.Time) (string, bool) {
	p.affMu.RLock()
	entry, ok := p.affinity[sessionID]
	p.affMu.RUnlock()
	if !ok || now.After(entry.ExpiresAt) {
		return "", false
	}
	return entry.CandidateID, true
}

func paceScore(c Candidate, now time.Time) float64 {
	if c.QuotaRemaining <= 0 {
		return 0
	}
	if c.QuotaResetAt.IsZero() {
		return c.QuotaRemaining
	}
	hours := c.QuotaResetAt.Sub(now).Hours()
	if hours < 0.25 {
		hours = 0.25
	}
	return c.QuotaRemaining / hours
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// ExpandNestedGroups flattens nested routing groups into a de-duplicated list
// of leaf model IDs while detecting cycles.
func ExpandNestedGroups(root string, groups map[string][]string) ([]string, error) {
	visiting := map[string]bool{}
	seenLeaf := map[string]bool{}
	var out []string

	var walk func(name string) error
	walk = func(name string) error {
		members, isGroup := groups[name]
		if !isGroup {
			if !seenLeaf[name] {
				seenLeaf[name] = true
				out = append(out, name)
			}
			return nil
		}
		if visiting[name] {
			return ErrGroupCycle
		}
		visiting[name] = true
		defer delete(visiting, name)
		for _, m := range members {
			if err := walk(m); err != nil {
				return err
			}
		}
		return nil
	}

	if err := walk(root); err != nil {
		return nil, err
	}
	return out, nil
}

// RouteContext carries turn metadata evaluated by conditional routing rules.
type RouteContext struct {
	AgentID         string
	EstimatedTokens int
	HasImages       bool
	Reasoning       bool
	Intent          string
}

// RouteRule maps a matching request context to a target model or routing group.
type RouteRule struct {
	Name      string `json:"name"`
	AgentID   string `json:"agent_id,omitempty"`
	MinTokens int    `json:"min_tokens,omitempty"`
	HasImages *bool  `json:"has_images,omitempty"`
	Reasoning *bool  `json:"reasoning,omitempty"`
	Intent    string `json:"intent,omitempty"`
	Target    string `json:"target"`
}

// EvaluateRules returns the first matching rule's target, or ("", false).
func EvaluateRules(rules []RouteRule, ctx RouteContext) (string, bool) {
	rule, ok := EvaluateRulesWithMatch(rules, ctx)
	if !ok {
		return "", false
	}
	return rule.Target, true
}

// EvaluateRulesWithMatch returns the first matching rule, or (RouteRule{}, false).
func EvaluateRulesWithMatch(rules []RouteRule, ctx RouteContext) (RouteRule, bool) {
	for _, r := range rules {
		if r.AgentID != "" && !strings.EqualFold(r.AgentID, ctx.AgentID) {
			continue
		}
		if r.MinTokens > 0 && ctx.EstimatedTokens < r.MinTokens {
			continue
		}
		if r.HasImages != nil && *r.HasImages != ctx.HasImages {
			continue
		}
		if r.Reasoning != nil && *r.Reasoning != ctx.Reasoning {
			continue
		}
		if r.Intent != "" && !strings.EqualFold(r.Intent, ctx.Intent) {
			continue
		}
		if strings.TrimSpace(r.Target) != "" {
			return r, true
		}
	}
	return RouteRule{}, false
}
