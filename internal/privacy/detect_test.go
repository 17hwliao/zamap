package privacy

import (
	"slices"
	"testing"
)

func TestDetectorCategories(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		category string
	}{
		{"api key", "token sk-proj-abcdefghijklmnop1234", CategoryAPIKey},
		{"private key", "-----BEGIN PRIVATE KEY-----\nZmFrZQ==\n-----END PRIVATE KEY-----", CategoryPrivateKey},
		{"jwt", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signature123", CategoryJWT},
		{"email", "alice@example.com", CategoryEmail},
		{"bank card", "4111 1111 1111 1111", CategoryBankCard},
		{"cn id", "11010519491231002X", CategoryCNID},
		{"phone", "13800138000", CategoryPhone},
		{"public ipv4", "8.8.8.8", CategoryIPv4},
		{"password", "password=hunter2", CategoryPassword},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			matches := NewDetector(DefaultCategories(), nil).Detect(test.text)
			if !hasCategory(matches, test.category) {
				t.Fatalf("Detect(%q) = %+v, want category %s", test.text, matches, test.category)
			}
		})
	}
}

func TestDetectorRejectsInvalidCandidates(t *testing.T) {
	tests := []struct {
		text     string
		category string
	}{
		{"4111 1111 1111 1112", CategoryBankCard},
		{"110105194912310021", CategoryCNID},
		{"192.168.1.1", CategoryIPv4},
		{"127.0.0.1", CategoryIPv4},
	}
	for _, test := range tests {
		matches := NewDetector(DefaultCategories(), nil).Detect(test.text)
		if hasCategory(matches, test.category) {
			t.Fatalf("Detect(%q) = %+v, want no %s match", test.text, matches, test.category)
		}
	}
}

func TestDetectorCustomWordsAndDisabledCategories(t *testing.T) {
	detector := NewDetector([]string{CategoryCustom}, []string{"Falcon", "Project Falcon"})
	matches := detector.Detect("Project Falcon is confidential; Falcon only elsewhere")
	if len(matches) != 2 {
		t.Fatalf("custom matches = %+v, want 2 non-overlapping matches", matches)
	}
	if matches[0].Category != CategoryCustom || matches[0].End-matches[0].Start != len("Project Falcon") {
		t.Fatalf("longest custom word was not selected: %+v", matches[0])
	}

	disabled := NewDetector([]string{CategoryEmail}, nil)
	if matches := disabled.Detect("alice@example.com and 8.8.8.8"); len(matches) != 1 || matches[0].Category != CategoryEmail {
		t.Fatalf("disabled categories produced %+v", matches)
	}
}

func TestDetectorOverlapPrefersLongestAndDoesNotOverlap(t *testing.T) {
	detector := NewDetector(DefaultCategories(), nil)
	matches := detector.Detect("contact alice@example.com or 13800138000")
	for index := 1; index < len(matches); index++ {
		if matches[index].Start < matches[index-1].End {
			t.Fatalf("overlapping matches: %+v", matches)
		}
	}
	if !hasCategory(matches, CategoryEmail) || !hasCategory(matches, CategoryPhone) {
		t.Fatalf("missing expected categories: %+v", matches)
	}
}

func hasCategory(matches []Match, category string) bool {
	return slices.ContainsFunc(matches, func(match Match) bool { return match.Category == category })
}
