package standalone

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"agentmesh/internal/catalog"
	"agentmesh/internal/router"
)

type RoutingMemberInput struct {
	ModelID  string `json:"model_id"`
	Priority int    `json:"priority"`
	Weight   int    `json:"weight"`
	Enabled  *bool  `json:"enabled,omitempty"`
}

type RoutingGroupInput struct {
	Name         string                `json:"name"`
	Description  string                `json:"description"`
	Strategy     string                `json:"strategy"`
	AffinityMode string                `json:"affinity_mode"`
	IntentModel  string                `json:"intent_model,omitempty"`
	Rules        []catalog.RoutingRule `json:"rules,omitempty"`
	Enabled      *bool                 `json:"enabled,omitempty"`
	Members      []RoutingMemberInput  `json:"members"`
}

var groupNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func (m *Manager) UpsertRoutingGroup(ctx context.Context, input RoutingGroupInput) (catalog.RoutingGroup, error) {
	name := strings.TrimSpace(input.Name)
	if !groupNamePattern.MatchString(name) {
		return catalog.RoutingGroup{}, errors.New("routing_group_name_invalid")
	}
	data, err := m.loadData(ctx)
	if err != nil {
		return catalog.RoutingGroup{}, err
	}
	knownModels := map[string]bool{}
	knownPublic := map[string]bool{}
	knownGroups := map[string]bool{}
	for _, model := range data.Models {
		knownModels[model.ID] = true
		knownPublic[model.PublicID] = true
		if model.PublicID == name {
			return catalog.RoutingGroup{}, errors.New("routing_group_name_conflicts_with_model")
		}
	}
	for _, group := range data.RoutingGroups {
		knownGroups[group.Name] = true
	}
	if len(input.Members) == 0 {
		return catalog.RoutingGroup{}, errors.New("routing_group_members_required")
	}
	strategy, err := normalizeRoutingStrategy(input.Strategy)
	if err != nil {
		return catalog.RoutingGroup{}, err
	}
	affinity, err := normalizeAffinityMode(input.AffinityMode)
	if err != nil {
		return catalog.RoutingGroup{}, err
	}
	seen := map[string]bool{}
	members := make([]catalog.RoutingMember, 0, len(input.Members))
	for _, member := range input.Members {
		target := strings.TrimSpace(member.ModelID)
		if strings.HasPrefix(target, "group/") {
			target = strings.TrimPrefix(target, "group/")
		}
		if !knownModels[target] && !knownGroups[target] {
			return catalog.RoutingGroup{}, errors.New("routing_group_member_invalid")
		}
		if seen[target] {
			return catalog.RoutingGroup{}, errors.New("routing_group_member_invalid")
		}
		seen[target] = true
		enabled := true
		if member.Enabled != nil {
			enabled = *member.Enabled
		}
		weight := member.Weight
		if weight <= 0 {
			weight = 1
		}
		members = append(members, catalog.RoutingMember{
			Group: name, ModelID: target, Priority: member.Priority, Weight: weight, Enabled: enabled,
		})
	}
	groups := make(map[string][]string, len(data.RoutingGroups)+1)
	for _, group := range data.RoutingGroups {
		for _, member := range group.Members {
			groups[group.Name] = append(groups[group.Name], member.ModelID)
		}
	}
	groups[name] = groups[name][:0]
	for _, member := range members {
		groups[name] = append(groups[name], member.ModelID)
	}
	if _, err := router.ExpandNestedGroups(name, groups); err != nil {
		if errors.Is(err, router.ErrGroupCycle) {
			return catalog.RoutingGroup{}, errors.New("routing_group_cycle")
		}
		return catalog.RoutingGroup{}, errors.New("routing_group_member_invalid")
	}
	intentModel := strings.TrimSpace(input.IntentModel)
	if intentModel != "" {
		cleanIntent := strings.TrimPrefix(intentModel, "group/")
		if !knownModels[cleanIntent] && !knownPublic[cleanIntent] && !knownGroups[cleanIntent] {
			return catalog.RoutingGroup{}, errors.New("routing_group_intent_model_invalid")
		}
	}
	rules := make([]catalog.RoutingRule, 0, len(input.Rules))
	for _, rule := range input.Rules {
		rule.Name = strings.TrimSpace(rule.Name)
		rule.AgentID = strings.TrimSpace(rule.AgentID)
		rule.Intent = strings.TrimSpace(rule.Intent)
		rule.Target = strings.TrimSpace(rule.Target)
		if rule.Target == "" {
			return catalog.RoutingGroup{}, errors.New("routing_group_rule_target_required")
		}
		cleanTarget := strings.TrimPrefix(rule.Target, "group/")
		if !knownModels[cleanTarget] && !knownPublic[cleanTarget] && !knownGroups[cleanTarget] && cleanTarget != name {
			return catalog.RoutingGroup{}, errors.New("routing_group_rule_target_invalid")
		}
		rules = append(rules, rule)
	}
	rulesJSONBytes, err := json.Marshal(rules)
	if err != nil {
		return catalog.RoutingGroup{}, err
	}
	rulesJSON := string(rulesJSONBytes)
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	err = m.mutate(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO routing_groups(name,description,strategy,affinity_mode,rules_json,intent_model,enabled)
			VALUES(?,?,?,?,?,?,?) ON CONFLICT(name) DO UPDATE SET description=excluded.description,
			strategy=excluded.strategy,affinity_mode=excluded.affinity_mode,rules_json=excluded.rules_json,
			intent_model=excluded.intent_model,enabled=excluded.enabled`,
			name, input.Description, strategy, affinity, rulesJSON, intentModel, boolIntForSQL(enabled)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM routing_members WHERE group_name=?`, name); err != nil {
			return err
		}
		for _, member := range members {
			if _, err := tx.ExecContext(ctx, `INSERT INTO routing_members
				(group_name,model_id,priority,weight,enabled) VALUES(?,?,?,?,?)`,
				member.Group, member.ModelID, member.Priority, member.Weight, boolIntForSQL(member.Enabled)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return catalog.RoutingGroup{}, err
	}
	return catalog.RoutingGroup{
		Name: name, Description: input.Description, Strategy: strategy,
		AffinityMode: affinity, IntentModel: intentModel, Rules: rules,
		Enabled: enabled, Members: members,
	}, nil
}

func normalizeRoutingStrategy(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return router.ModeOrder, nil
	}
	switch value {
	case router.ModeOrder, router.ModeRotate, router.ModeUsage, router.ModeWeight, router.ModeSmart, router.ModePace,
		router.ModeFree, router.ModeFast, router.ModeCheap, router.ModeExpiring, router.ModeFit:
		return value, nil
	default:
		return "", errors.New("routing_group_strategy_invalid")
	}
}

func normalizeAffinityMode(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return router.AffinityAuto, nil
	}
	switch value {
	case router.AffinityAuto, router.AffinitySession, router.AffinityTurn, router.AffinityOff, router.AffinityStrict:
		return value, nil
	default:
		return "", errors.New("routing_group_affinity_invalid")
	}
}

func (m *Manager) DeleteRoutingGroup(ctx context.Context, name string) error {
	return m.mutate(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM routing_members WHERE group_name=?`, name); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM routing_groups WHERE name=?`, name)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return catalog.ErrNotFound
		}
		return nil
	})
}

type UsageSummary struct {
	Rows      []UsageRow         `json:"rows"`
	Cooldowns []CooldownRow      `json:"cooldowns"`
	Window    UsageWindowSummary `json:"window"`
}

type UsageRow struct {
	KeyID        string `json:"key_id"`
	ProviderID   string `json:"provider_id"`
	Model        string `json:"model"`
	Requests     int    `json:"requests"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
}

type CooldownRow struct {
	ProviderID string    `json:"provider_id"`
	Model      string    `json:"model"`
	Until      time.Time `json:"until"`
	Reason     string    `json:"reason"`
}

type UsageWindowSummary struct {
	MinuteRequests int `json:"minute_requests"`
	DayRequests    int `json:"day_requests"`
	DayTokens      int `json:"day_tokens"`
}

func (m *Manager) UsageSummary(ctx context.Context) (UsageSummary, error) {
	day := time.Now().UTC().Truncate(24 * time.Hour)
	rows, err := m.store.DB.QueryContext(ctx, `SELECT key_id,provider_id,model,COUNT(*),
		COALESCE(SUM(input_tokens),0),COALESCE(SUM(output_tokens),0)
		FROM usage_events WHERE created_at>=? GROUP BY key_id,provider_id,model
		ORDER BY COUNT(*) DESC,model LIMIT 100`, day.Format(time.RFC3339Nano))
	if err != nil {
		return UsageSummary{}, err
	}
	defer rows.Close()
	out := UsageSummary{}
	for rows.Next() {
		var row UsageRow
		if err := rows.Scan(&row.KeyID, &row.ProviderID, &row.Model, &row.Requests, &row.InputTokens, &row.OutputTokens); err != nil {
			return UsageSummary{}, err
		}
		out.Rows = append(out.Rows, row)
	}
	m.usageMu.Lock()
	for _, window := range m.usage {
		out.Window.MinuteRequests += window.minuteReq
		out.Window.DayRequests += window.dayReq
		out.Window.DayTokens += window.dayTokens
	}
	m.usageMu.Unlock()
	coolRows, err := m.store.DB.QueryContext(ctx, `SELECT provider_id,model,until,reason
		FROM cooldowns WHERE until>? ORDER BY until`, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return UsageSummary{}, err
	}
	defer coolRows.Close()
	for coolRows.Next() {
		var row CooldownRow
		var until string
		if err := coolRows.Scan(&row.ProviderID, &row.Model, &until, &row.Reason); err != nil {
			return UsageSummary{}, err
		}
		row.Until, _ = time.Parse(time.RFC3339Nano, until)
		out.Cooldowns = append(out.Cooldowns, row)
	}
	return out, nil
}

func boolIntForSQL(value bool) int {
	if value {
		return 1
	}
	return 0
}
