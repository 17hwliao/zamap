package workbuddy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	SourceDesktop = "desktop"
	SourceOAuth   = "oauth"
	SourceKey     = "key"

	maxAuthFileBytes = 1 << 20
)

var (
	ErrInvalidCredentials = errors.New("workbuddy_credentials_invalid")
	ErrDesktopEncrypted   = errors.New("workbuddy_desktop_auth_encrypted")
	ErrDesktopNotSignedIn = errors.New("workbuddy_desktop_not_signed_in")
	ErrSiteMismatch       = errors.New("workbuddy_site_domain_mismatch")
)

var (
	cloudHostedPatterns = []*regexp.Regexp{
		regexp.MustCompile(`^[a-z0-9-]+\.sso\.copilot\.tencent\.com$`),
		regexp.MustCompile(`^[a-z0-9-]+\.copilot\.qq\.com$`),
		regexp.MustCompile(`^[a-z0-9-]+\.sso\.codebuddy\.cn$`),
	}
	ioaHosts = map[string]bool{
		"tencent.sso.copilot.tencent.com": true,
		"tencent.sso.codebuddy.cn":        true,
	}
)

type Credentials struct {
	Source             string `json:"source"`
	UID                string `json:"uid,omitempty"`
	AccessToken        string `json:"access_token,omitempty"`
	RefreshToken       string `json:"refresh_token,omitempty"`
	ExpiresAtMs        int64  `json:"expires_at_ms,omitempty"`
	RefreshExpiresAtMs int64  `json:"refresh_expires_at_ms,omitempty"`
	Domain             string `json:"domain,omitempty"`
	TokenType          string `json:"token_type,omitempty"`
	EnterpriseID       string `json:"enterprise_id,omitempty"`
	EnterpriseName     string `json:"enterprise_name,omitempty"`
	AccountType        string `json:"account_type,omitempty"`
	Nickname           string `json:"nickname,omitempty"`
	APIKey             string `json:"api_key,omitempty"`
}

func EncodeCredentials(c Credentials) (string, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func ParseCredentials(raw string) (Credentials, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Credentials{}, ErrInvalidCredentials
	}
	if !strings.HasPrefix(trimmed, "{") {
		if strings.ContainsAny(trimmed, " \t\r\n") {
			return Credentials{}, ErrInvalidCredentials
		}
		suffix := trimmed
		if len(suffix) > 8 {
			suffix = suffix[len(suffix)-8:]
		}
		return Credentials{
			Source:      SourceKey,
			UID:         "anonymous_" + suffix,
			AccessToken: trimmed,
			APIKey:      trimmed,
		}, nil
	}

	var doc map[string]any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return Credentials{}, ErrInvalidCredentials
	}

	nowMs := time.Now().UnixMilli()

	// Check if already serialized in our canonical Credentials JSON shape or
	// desktop .info shape {"auth": {...}, "account": {...}} or OAuth shape.
	if authObj, ok := doc["auth"].(map[string]any); ok {
		return parseDesktopMap(authObj, asMap(doc["account"]), nowMs)
	}

	if isSealedValue(doc["accessToken"]) || isSealedValue(doc["access_token"]) || isSealedValue(doc["access"]) ||
		isSealedValue(doc["refreshToken"]) || isSealedValue(doc["refresh_token"]) || isSealedValue(doc["refresh"]) {
		return Credentials{}, ErrDesktopEncrypted
	}

	source := firstNonEmptyString(doc["source"])
	apiKey := firstNonEmptyString(doc["api_key"], doc["apiKey"], doc["key"])
	if source == SourceKey || (source == "" && apiKey != "" && firstNonEmptyString(doc["accessToken"], doc["access_token"], doc["access"]) == "") {
		if apiKey == "" {
			return Credentials{}, ErrInvalidCredentials
		}
		suffix := apiKey
		if len(suffix) > 8 {
			suffix = suffix[len(suffix)-8:]
		}
		return Credentials{
			Source:      SourceKey,
			UID:         "anonymous_" + suffix,
			AccessToken: apiKey,
			APIKey:      apiKey,
		}, nil
	}

	access := firstNonEmptyString(doc["access_token"], doc["accessToken"], doc["access"])
	refresh := firstNonEmptyString(doc["refresh_token"], doc["refreshToken"], doc["refresh"])
	if access == "" && refresh == "" {
		return Credentials{}, ErrInvalidCredentials
	}
	if source != SourceDesktop {
		source = SourceOAuth
	}
	expiresAt := resolveExpiryMs(doc["expires_at_ms"], doc["expiresAt"], doc["expires"], doc["expiresIn"], doc["expires_in"], nowMs)
	refreshExpiresAt := resolveExpiryMs(doc["refresh_expires_at_ms"], doc["refreshExpiresAt"], nil, doc["refreshExpiresIn"], doc["refresh_expires_in"], nowMs)
	if refreshExpiresAt == 0 && refresh != "" {
		refreshExpiresAt = jwtExpiryMs(refresh)
	}
	return Credentials{
		Source:             source,
		UID:                firstNonEmptyString(doc["uid"]),
		AccessToken:        access,
		RefreshToken:       refresh,
		ExpiresAtMs:        expiresAt,
		RefreshExpiresAtMs: refreshExpiresAt,
		Domain:             firstNonEmptyString(doc["domain"]),
		TokenType:          firstNonEmptyString(doc["token_type"], doc["tokenType"]),
		EnterpriseID:       firstNonEmptyString(doc["enterprise_id"], doc["enterpriseId"]),
		EnterpriseName:     firstNonEmptyString(doc["enterprise_name"], doc["enterpriseName"]),
		AccountType:        firstNonEmptyString(doc["account_type"], doc["type"]),
		Nickname:           firstNonEmptyString(doc["nickname"], doc["accountId"]),
	}, nil
}

func parseDesktopMap(authObj, accountObj map[string]any, nowMs int64) (Credentials, error) {
	if isSealedValue(authObj["accessToken"]) || isSealedValue(authObj["refreshToken"]) {
		return Credentials{}, ErrDesktopEncrypted
	}
	access := firstNonEmptyString(authObj["accessToken"])
	uid := firstNonEmptyString(accountObj["uid"])
	if access == "" || uid == "" {
		return Credentials{}, ErrDesktopNotSignedIn
	}
	refresh := firstNonEmptyString(authObj["refreshToken"])
	expiresAt := resolveExpiryMs(authObj["expiresAt"], nil, nil, authObj["expiresIn"], nil, nowMs)
	refreshExpiresAt := resolveExpiryMs(authObj["refreshExpiresAt"], nil, nil, authObj["refreshExpiresIn"], nil, nowMs)
	if refreshExpiresAt == 0 && refresh != "" {
		refreshExpiresAt = jwtExpiryMs(refresh)
	}
	nickname := firstNonEmptyString(accountObj["nickname"])
	return Credentials{
		Source:             SourceDesktop,
		UID:                uid,
		AccessToken:        access,
		RefreshToken:       refresh,
		ExpiresAtMs:        expiresAt,
		RefreshExpiresAtMs: refreshExpiresAt,
		Domain:             firstNonEmptyString(authObj["domain"]),
		TokenType:          firstNonEmptyString(authObj["tokenType"]),
		EnterpriseID:       firstNonEmptyString(accountObj["enterpriseId"]),
		EnterpriseName:     firstNonEmptyString(accountObj["enterpriseName"]),
		AccountType:        firstNonEmptyString(accountObj["type"]),
		Nickname:           nickname,
	}, nil
}

// DesktopInfoPath returns the OS-specific read-only WorkBuddy desktop sign-in
// file path (%LOCALAPPDATA%/CodeBuddyExtension/Data/Public/auth/<id>.info on Windows).
func DesktopInfoPath(site, localAppData, homeDir string) string {
	authID := "workbuddy-desktop"
	if site == SiteAI {
		authID = "workbuddy-desktop-ai"
	}
	var base string
	switch runtime.GOOS {
	case "windows":
		if strings.TrimSpace(localAppData) != "" {
			base = filepath.Join(localAppData, "CodeBuddyExtension")
		} else if strings.TrimSpace(homeDir) != "" {
			base = filepath.Join(homeDir, "AppData", "Local", "CodeBuddyExtension")
		}
	case "darwin":
		if strings.TrimSpace(homeDir) != "" {
			base = filepath.Join(homeDir, "Library", "Application Support", "CodeBuddyExtension")
		}
	default:
		if strings.TrimSpace(homeDir) != "" {
			base = filepath.Join(homeDir, ".local", "share", "CodeBuddyExtension")
		}
	}
	if base == "" {
		return ""
	}
	return filepath.Join(base, "Data", "Public", "auth", authID+".info")
}

// ReadDesktopAuth reads a WorkBuddy desktop .info file strictly in read-only
// mode without modifying or touching the source file.
func ReadDesktopAuth(site, path string) (Credentials, error) {
	if strings.TrimSpace(path) == "" {
		return Credentials{}, ErrDesktopNotSignedIn
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Credentials{}, ErrDesktopNotSignedIn
		}
		return Credentials{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return Credentials{}, ErrInvalidCredentials
	}
	if info.Size() <= 0 || info.Size() > maxAuthFileBytes {
		return Credentials{}, ErrInvalidCredentials
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Credentials{}, err
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return Credentials{}, ErrInvalidCredentials
	}
	authObj := asMap(doc["auth"])
	if authObj == nil {
		return Credentials{}, ErrDesktopNotSignedIn
	}
	cred, err := parseDesktopMap(authObj, asMap(doc["account"]), time.Now().UnixMilli())
	if err != nil {
		return Credentials{}, err
	}
	if err := ValidateSiteDomain(site, cred.Domain); err != nil {
		return Credentials{}, err
	}
	return cred, nil
}

func ValidateSiteDomain(site, domain string) error {
	d := strings.ToLower(strings.TrimSpace(domain))
	if d == "" {
		return nil
	}
	isCN := strings.HasSuffix(d, ".tencent.com") || d == "copilot.tencent.com" ||
		strings.HasSuffix(d, ".qq.com") || strings.HasSuffix(d, ".codebuddy.cn") || d == "codebuddy.cn"
	isAI := strings.HasSuffix(d, ".workbuddy.ai") || d == "workbuddy.ai" || d == "www.workbuddy.ai"
	if site == SiteAI && isCN {
		return ErrSiteMismatch
	}
	if site == SiteCN && isAI {
		return ErrSiteMismatch
	}
	return nil
}

// EnterpriseEndpoint resolves enterprise cloud-hosted domains for WorkBuddy
// while keeping Tencent iOA hosts (tencent.sso.*) and API keys on the site's
// standard endpoint.
func EnterpriseEndpoint(site string, cred Credentials) string {
	base := DefaultEndpoint(site)
	if cred.Source == SourceKey {
		return base
	}
	d := strings.ToLower(strings.TrimSpace(cred.Domain))
	if d == "" || ioaHosts[d] {
		return base
	}
	for _, re := range cloudHostedPatterns {
		if re.MatchString(d) {
			return "https://" + d
		}
	}
	return base
}

// ResolveEndpoint returns the target base URL without trailing /v1 or /v2.
// Custom mock/loopback URLs are preserved for isolated testing; default site
// endpoints automatically apply enterprise cloud-hosted domain routing.
func ResolveEndpoint(site, configuredBaseURL string, cred Credentials) string {
	trimmed := strings.TrimRight(strings.TrimSpace(configuredBaseURL), "/")
	trimmed = strings.TrimSuffix(trimmed, "/v2")
	trimmed = strings.TrimSuffix(trimmed, "/v1")
	defaultBase := DefaultEndpoint(site)
	if trimmed == "" || strings.EqualFold(trimmed, defaultBase) {
		return EnterpriseEndpoint(site, cred)
	}
	return trimmed
}

func DomainHeaderValue(site, endpoint string, cred Credentials) string {
	if strings.TrimSpace(cred.Domain) != "" {
		return strings.TrimSpace(cred.Domain)
	}
	if parsed, err := url.Parse(endpoint + "/v2"); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	if parsed, err := url.Parse(DefaultEndpoint(site)); err == nil {
		return parsed.Host
	}
	return "copilot.tencent.com"
}

func (c Credentials) Mask() string {
	switch c.Source {
	case SourceKey:
		return "wb_key:****" + tailChars(c.APIKey, 4)
	case SourceDesktop:
		return "wb_desktop:****" + tailChars(c.UID, 4)
	default:
		if c.UID != "" {
			return "wb_oauth:****" + tailChars(c.UID, 4)
		}
		return "wb_oauth:****"
	}
}

// DisplayAccount formats a safe display label without ever exposing UID,
// tokens, or API keys.
func (c Credentials) DisplayAccount() string {
	if c.Source == SourceKey {
		return "API Key"
	}
	tier := "个人版"
	if strings.TrimSpace(c.EnterpriseID) != "" {
		if strings.TrimSpace(c.EnterpriseName) != "" {
			tier = strings.TrimSpace(c.EnterpriseName)
		} else {
			tier = "企业版"
		}
	}
	nick := strings.TrimSpace(c.Nickname)
	if nick != "" && nick != c.UID {
		return fmt.Sprintf("%s · %s", nick, tier)
	}
	return tier
}

func (c Credentials) NeedsProactiveRefresh(now time.Time) bool {
	if c.Source != SourceOAuth || c.RefreshToken == "" {
		return false
	}
	if c.RefreshExpiresAtMs > 0 && now.UnixMilli() >= c.RefreshExpiresAtMs {
		return false
	}
	if c.ExpiresAtMs <= 0 {
		return false
	}
	// Refresh 60 seconds before expiry.
	return now.UnixMilli() >= c.ExpiresAtMs-60_000
}

func (c Credentials) CanRefresh(now time.Time) bool {
	if c.Source == SourceKey || c.RefreshToken == "" {
		return false
	}
	if c.RefreshExpiresAtMs > 0 && now.UnixMilli() >= c.RefreshExpiresAtMs {
		return false
	}
	return true
}

func tailChars(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func isSealedValue(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return false
	}
	_, encrypted := m["$wbEncrypted"]
	return encrypted
}

func firstNonEmptyString(values ...any) string {
	for _, v := range values {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func resolveExpiryMs(atMs, altAtMs, altExpires, inSec, altInSec any, nowMs int64) int64 {
	for _, candidate := range []any{atMs, altAtMs, altExpires} {
		if n := numberToInt64(candidate); n > 0 {
			// Distinguish seconds vs milliseconds timestamps.
			if n < 10_000_000_000 {
				return n * 1000
			}
			return n
		}
	}
	for _, candidate := range []any{inSec, altInSec} {
		if n := numberToInt64(candidate); n > 0 {
			return nowMs + n*1000
		}
	}
	return 0
}

func numberToInt64(v any) int64 {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return int64(f)
		}
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case string:
		var num json.Number = json.Number(strings.TrimSpace(x))
		if i, err := num.Int64(); err == nil {
			return i
		}
	}
	return 0
}

func jwtExpiryMs(token string) int64 {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return 0
	}
	decoded, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0
	}
	var claims map[string]any
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.UseNumber()
	if dec.Decode(&claims) != nil {
		return 0
	}
	exp := numberToInt64(claims["exp"])
	if exp > 0 {
		return exp * 1000
	}
	return 0
}
