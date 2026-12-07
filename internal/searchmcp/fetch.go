package searchmcp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var ErrForbidden = errors.New("fetch_url_forbidden")

type Resolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}
type Fetcher struct {
	Resolver    Resolver
	DialContext func(context.Context, string, string) (net.Conn, error)
}
type Page struct {
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	Body        string `json:"body"`
}

// PublicIP excludes non-routable, translated, shared, documentation and
// multicast ranges in addition to private and local networks.
func PublicIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() {
		return false
	}
	for _, raw := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "2001::/32", "2001:db8::/32", "2002::/16", "fec0::/10"} {
		if netip.MustParsePrefix(raw).Contains(a) {
			return false
		}
	}
	return true
}
func (f *Fetcher) resolve(ctx context.Context, host string) ([]net.IPAddr, error) {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" || host == "metadata" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") || strings.Contains(host, "metadata.google") {
		return nil, ErrForbidden
	}
	r := f.Resolver
	if r == nil {
		r = net.DefaultResolver
	}
	ips, e := r.LookupIPAddr(ctx, host)
	if e != nil {
		return nil, e
	}
	if len(ips) == 0 {
		return nil, ErrForbidden
	}
	for _, ip := range ips {
		if ip.Zone != "" || !PublicIP(ip.IP) {
			return nil, ErrForbidden
		}
	}
	return ips, nil
}
func (f *Fetcher) validate(ctx context.Context, u *url.URL) error {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Hostname() == "" || strings.Contains(u.Hostname(), "%") {
		return ErrForbidden
	}
	_, e := f.resolve(ctx, u.Hostname())
	return e
}
func (f *Fetcher) Fetch(ctx context.Context, raw string) (Page, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	u, e := url.Parse(raw)
	if e != nil {
		return Page{}, ErrForbidden
	}
	if e = f.validate(ctx, u); e != nil {
		return Page{}, e
	}
	dial := f.DialContext
	if dial == nil {
		dial = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, e := net.SplitHostPort(address)
		if e != nil {
			return nil, ErrForbidden
		}
		ips, e := f.resolve(ctx, host)
		if e != nil {
			return nil, e
		}
		// Dial the validated IP directly; no second DNS lookup can rebind it.
		var last error
		for _, ip := range ips {
			c, e := dial(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if e == nil {
				return c, nil
			}
			last = e
		}
		return nil, last
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 {
			return errors.New("fetch_redirect_limit")
		}
		return f.validate(r.Context(), r.URL)
	}}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if e != nil {
		return Page{}, e
	}
	req.Header.Set("User-Agent", "Zamap/1.0 web_fetch")
	resp, e := client.Do(req)
	if e != nil {
		return Page{}, e
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Page{}, errors.New("fetch_upstream_status")
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if e != nil {
		return Page{}, e
	}
	if len(b) > 1<<20 {
		return Page{}, errors.New("fetch_body_too_large")
	}
	return Page{URL: resp.Request.URL.String(), ContentType: resp.Header.Get("Content-Type"), Body: string(b)}, nil
}
