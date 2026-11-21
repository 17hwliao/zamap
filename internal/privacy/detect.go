package privacy

import (
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	CategoryAPIKey     = "api_key"
	CategoryPrivateKey = "private_key"
	CategoryJWT        = "jwt"
	CategoryEmail      = "email"
	CategoryBankCard   = "bank_card"
	CategoryCNID       = "cn_id"
	CategoryPhone      = "phone"
	CategoryIPv4       = "ipv4"
	CategoryPassword   = "password"
	CategoryCustom     = "custom"
)

// DefaultCategories is the set used when privacy masking is first enabled.
func DefaultCategories() []string {
	return []string{
		CategoryAPIKey, CategoryPrivateKey, CategoryJWT, CategoryEmail,
		CategoryBankCard, CategoryCNID, CategoryPhone, CategoryIPv4,
		CategoryPassword, CategoryCustom,
	}
}

type Match struct {
	Start    int
	End      int
	Category string
}

type Detector struct {
	enabled map[string]bool
	custom  []*regexp.Regexp
}

func NewDetector(categories, customWords []string) *Detector {
	detector := &Detector{enabled: map[string]bool{}}
	for _, category := range categories {
		detector.enabled[category] = true
	}
	words := append([]string(nil), customWords...)
	sort.Slice(words, func(i, j int) bool { return len(words[i]) > len(words[j]) })
	for _, word := range words {
		word = strings.TrimSpace(word)
		if word == "" || len(word) > 128 {
			continue
		}
		pattern, err := regexp.Compile("(?i)" + regexp.QuoteMeta(word))
		if err == nil {
			detector.custom = append(detector.custom, pattern)
		}
	}
	return detector
}

type detectRule struct {
	category string
	pattern  *regexp.Regexp
	group    int
	validate func(string) bool
}

var detectRules = []detectRule{
	{CategoryAPIKey, regexp.MustCompile(`\b(?:sk|pk|rk|agm|ghp|gho|ghs|github_pat|xox[abp])[-_A-Za-z0-9]{16,}\b`), 0, nil},
	{CategoryAPIKey, regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`), 0, nil},
	{CategoryPrivateKey, regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`), 0, nil},
	{CategoryJWT, regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`), 0, nil},
	{CategoryEmail, regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`), 0, nil},
	{CategoryBankCard, regexp.MustCompile(`\b(?:\d[ -]?){13,19}\b`), 0, validLuhn},
	{CategoryCNID, regexp.MustCompile(`\b\d{17}[\dXx]\b`), 0, validCNID},
	{CategoryPhone, regexp.MustCompile(`\b(?:\+?86[- ]?)?1[3-9]\d{9}\b`), 0, nil},
	{CategoryIPv4, regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`), 0, publicIPv4},
	{CategoryPassword, regexp.MustCompile(`(?i)(?:password|passwd|pwd|secret|token)\s*[:=]\s*["']?([A-Za-z0-9._~!@#$%^&*+\-]{6,})`), 1, nil},
}

// Detect returns non-overlapping matches, preferring the longest match when
// several rules start at the same byte.
func (d *Detector) Detect(text string) []Match {
	if d == nil || len(text) == 0 {
		return nil
	}
	var matches []Match
	for _, rule := range detectRules {
		if !d.enabled[rule.category] {
			continue
		}
		if rule.group == 0 {
			for _, loc := range rule.pattern.FindAllStringIndex(text, -1) {
				value := text[loc[0]:loc[1]]
				if rule.validate != nil && !rule.validate(value) {
					continue
				}
				matches = append(matches, Match{Start: loc[0], End: loc[1], Category: rule.category})
			}
			continue
		}
		for _, loc := range rule.pattern.FindAllStringSubmatchIndex(text, -1) {
			if len(loc) < 2*(rule.group+1) || loc[2*rule.group] < 0 {
				continue
			}
			start, end := loc[2*rule.group], loc[2*rule.group+1]
			value := text[start:end]
			if rule.validate != nil && !rule.validate(value) {
				continue
			}
			matches = append(matches, Match{Start: start, End: end, Category: rule.category})
		}
	}
	if d.enabled[CategoryCustom] {
		for _, pattern := range d.custom {
			for _, loc := range pattern.FindAllStringIndex(text, -1) {
				matches = append(matches, Match{Start: loc[0], End: loc[1], Category: CategoryCustom})
			}
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Start != matches[j].Start {
			return matches[i].Start < matches[j].Start
		}
		return matches[i].End > matches[j].End
	})
	out := matches[:0]
	lastEnd := -1
	for _, match := range matches {
		if match.Start < lastEnd || match.End <= match.Start {
			continue
		}
		out = append(out, match)
		lastEnd = match.End
	}
	return out
}

func validLuhn(value string) bool {
	digits := strings.NewReplacer(" ", "", "-", "").Replace(value)
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum, double := 0, false
	for index := len(digits) - 1; index >= 0; index-- {
		if digits[index] < '0' || digits[index] > '9' {
			return false
		}
		digit := int(digits[index] - '0')
		if double {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
		double = !double
	}
	return sum%10 == 0
}

func validCNID(value string) bool {
	if len(value) != 18 {
		return false
	}
	weights := []int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
	sum := 0
	for index := 0; index < 17; index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
		digit, _ := strconv.Atoi(string(value[index]))
		sum += digit * weights[index]
	}
	expected := "10X98765432"[sum%11]
	actual := value[17]
	if actual == 'x' {
		actual = 'X'
	}
	return actual == expected
}

func publicIPv4(value string) bool {
	ip := net.ParseIP(value)
	if ip == nil || ip.To4() == nil {
		return false
	}
	return !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified()
}
