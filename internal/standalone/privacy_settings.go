package standalone

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"agentmesh/internal/catalog"
	"agentmesh/internal/privacy"
)

const (
	PrivacyActionMask  = "mask"
	PrivacyActionWarn  = "warn"
	PrivacyActionBlock = "block"
)

var privacyCategorySet = func() map[string]bool {
	out := map[string]bool{}
	for _, category := range privacy.DefaultCategories() {
		out[category] = true
	}
	return out
}()

func defaultPrivacySettings() catalog.PrivacySettings {
	return catalog.PrivacySettings{
		Enabled:    false,
		Action:     PrivacyActionMask,
		Categories: privacy.DefaultCategories(),
	}
}

func (m *Manager) loadPrivacy(ctx context.Context) {
	settings, err := catalog.GetPrivacySettings(ctx, m.store.DB)
	if err != nil {
		settings = defaultPrivacySettings()
	}
	settings, _ = normalizePrivacySettings(settings)
	m.storePrivacy(settings)
}

func (m *Manager) storePrivacy(settings catalog.PrivacySettings) {
	copy := settings
	copy.Categories = append([]string(nil), settings.Categories...)
	copy.CustomWords = append([]string(nil), settings.CustomWords...)
	copy.NeverMask = append([]string(nil), settings.NeverMask...)
	copy.KeyProfiles = cloneKeyPrivacyOverrides(settings.KeyProfiles)
	m.privacySettings.Store(&copy)
	m.privacyDetector.Store(privacy.NewDetector(copy.Categories, copy.CustomWords))
}

func (m *Manager) PrivacySettings() catalog.PrivacySettings {
	settings := m.privacySettings.Load()
	if settings == nil {
		return defaultPrivacySettings()
	}
	copy := *settings
	copy.Categories = append([]string(nil), settings.Categories...)
	copy.CustomWords = append([]string(nil), settings.CustomWords...)
	copy.NeverMask = append([]string(nil), settings.NeverMask...)
	copy.KeyProfiles = cloneKeyPrivacyOverrides(settings.KeyProfiles)
	return copy
}

func (m *Manager) PrivacyDetector() *privacy.Detector {
	return m.privacyDetector.Load()
}

func (m *Manager) SavePrivacySettings(ctx context.Context, input catalog.PrivacySettings) (catalog.PrivacySettings, error) {
	settings, err := normalizePrivacySettings(input)
	if err != nil {
		return catalog.PrivacySettings{}, err
	}
	settings.UpdatedAt = time.Now().UTC()
	if err := catalog.SavePrivacySettings(ctx, m.store.DB, settings); err != nil {
		return catalog.PrivacySettings{}, err
	}
	m.storePrivacy(settings)
	return settings, nil
}

func (m *Manager) RecordPrivacyEvent(ctx context.Context, keyID, action string, categories []string, matches int) error {
	if matches <= 0 || len(categories) == 0 {
		return nil
	}
	return catalog.InsertPrivacyEvent(ctx, m.store.DB, keyID, action, categories, matches)
}

func (m *Manager) PrivacyEvents(ctx context.Context, limit int) ([]catalog.PrivacyEvent, error) {
	return catalog.ListPrivacyEvents(ctx, m.store.DB, limit)
}

func normalizePrivacySettings(settings catalog.PrivacySettings) (catalog.PrivacySettings, error) {
	settings.Action = strings.ToLower(strings.TrimSpace(settings.Action))
	if settings.Action == "" {
		settings.Action = PrivacyActionMask
	}
	if settings.Action != PrivacyActionMask && settings.Action != PrivacyActionWarn && settings.Action != PrivacyActionBlock {
		return catalog.PrivacySettings{}, errors.New("privacy_action_invalid")
	}
	if settings.Categories == nil {
		settings.Categories = privacy.DefaultCategories()
	}
	seen := map[string]bool{}
	categories := make([]string, 0, len(settings.Categories))
	for _, category := range settings.Categories {
		category = strings.ToLower(strings.TrimSpace(category))
		if category == "" || seen[category] {
			continue
		}
		if !privacyCategorySet[category] {
			return catalog.PrivacySettings{}, fmt.Errorf("privacy_category_invalid: %s", category)
		}
		seen[category] = true
		categories = append(categories, category)
	}
	slices.Sort(categories)
	settings.Categories = categories

	if len(settings.CustomWords) > 200 {
		return catalog.PrivacySettings{}, errors.New("privacy_custom_words_limit")
	}
	words := make([]string, 0, len(settings.CustomWords))
	seenWords := map[string]bool{}
	for _, word := range settings.CustomWords {
		word = strings.TrimSpace(word)
		if word == "" || len(word) > 128 || seenWords[word] {
			continue
		}
		seenWords[word] = true
		words = append(words, word)
	}
	settings.CustomWords = words

	if len(settings.NeverMask) > 500 {
		return catalog.PrivacySettings{}, errors.New("privacy_never_mask_limit")
	}
	neverMask := make([]string, 0, len(settings.NeverMask))
	seenNever := map[string]bool{}
	for _, value := range settings.NeverMask {
		value = strings.TrimSpace(value)
		if value == "" || len(value) > 256 || seenNever[value] {
			continue
		}
		seenNever[value] = true
		neverMask = append(neverMask, value)
	}
	settings.NeverMask = neverMask

	if len(settings.KeyProfiles) > 500 {
		return catalog.PrivacySettings{}, errors.New("privacy_key_profiles_limit")
	}
	profiles := make(map[string]catalog.KeyPrivacyOverride, len(settings.KeyProfiles))
	for keyID, override := range settings.KeyProfiles {
		keyID = strings.TrimSpace(keyID)
		if keyID == "" {
			continue
		}
		override.Action = strings.ToLower(strings.TrimSpace(override.Action))
		if override.Action != "" && override.Action != PrivacyActionMask &&
			override.Action != PrivacyActionWarn && override.Action != PrivacyActionBlock {
			return catalog.PrivacySettings{}, errors.New("privacy_action_invalid")
		}
		if override.Enabled == nil && override.Action == "" {
			continue
		}
		profiles[keyID] = override
	}
	settings.KeyProfiles = profiles
	return settings, nil
}

func cloneKeyPrivacyOverrides(value map[string]catalog.KeyPrivacyOverride) map[string]catalog.KeyPrivacyOverride {
	if value == nil {
		return nil
	}
	out := make(map[string]catalog.KeyPrivacyOverride, len(value))
	for key, item := range value {
		if item.Enabled != nil {
			enabled := *item.Enabled
			item.Enabled = &enabled
		}
		out[key] = item
	}
	return out
}

// privacyPolicyFor resolves the effective policy for one client key, applying
// its per-key profile on top of the global settings.
func privacyPolicyFor(settings catalog.PrivacySettings, keyID string) (enabled bool, action string) {
	enabled, action = settings.Enabled, settings.Action
	if override, ok := settings.KeyProfiles[keyID]; ok {
		if override.Enabled != nil {
			enabled = *override.Enabled
		}
		if override.Action != "" {
			action = override.Action
		}
	}
	return enabled, action
}

// privacyNeverMasked reports whether the exact detected value is whitelisted.
func privacyNeverMasked(settings catalog.PrivacySettings, value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	for _, allowed := range settings.NeverMask {
		if allowed == value {
			return true
		}
	}
	return false
}
