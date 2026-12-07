package standalone

import (
	"crypto/tls"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"agentmesh/internal/catalog"
	"agentmesh/internal/telemetry"
)

// ValidateProxyURL validates an optional provider-scoped HTTP/HTTPS/SOCKS5 proxy URL.
func ValidateProxyURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, "\r\n\t\x00") {
		return "", errors.New("provider_proxy_url_invalid")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", errors.New("provider_proxy_url_invalid")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return trimmed, nil
	default:
		return "", errors.New("provider_proxy_url_scheme_unsupported")
	}
}

// MaskProxyURL hides any embedded proxy password before returning it in admin APIs.
func MaskProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if parsed.User != nil {
		if _, hasPass := parsed.User.Password(); hasPass {
			parsed.User = url.UserPassword(parsed.User.Username(), "REDACTED")
			return strings.Replace(parsed.String(), ":REDACTED@", ":****@", 1)
		}
	}
	return parsed.String()
}

func providerHTTPClient(provider catalog.Provider, timeout time.Duration) *http.Client {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	transport := base.Clone()
	if proxyRaw := strings.TrimSpace(provider.ProxyURL); proxyRaw != "" {
		if parsed, err := url.Parse(proxyRaw); err == nil && parsed.Host != "" {
			transport.Proxy = http.ProxyURL(parsed)
		}
	}
	if provider.TLSInsecure {
		config := &tls.Config{}
		if transport.TLSClientConfig != nil {
			config = transport.TLSClientConfig.Clone()
		}
		// #nosec G402 -- this is an explicit local setting for self-signed
		// AgentMesh endpoints; it is never implied by the URL scheme.
		config.InsecureSkipVerify = true
		transport.TLSClientConfig = config
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: telemetry.Transport{Base: transport},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
