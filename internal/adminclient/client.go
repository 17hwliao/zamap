// Package adminclient shares the loopback session/CSRF transport used by CLI and TUI.
package adminclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	Base string
	HTTP *http.Client
	csrf string
}

func New(base string) (*Client, error) {
	u, e := url.Parse(strings.TrimRight(base, "/"))
	if e != nil {
		return nil, e
	}
	ip := net.ParseIP(u.Hostname())
	if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || (u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback())) {
		return nil, fmt.Errorf("admin URL must be a loopback HTTP origin")
	}
	jar, _ := cookiejar.New(nil)
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 15 * time.Second, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (c *Client) Login(ctx context.Context, token string) error {
	var s struct {
		CSRF string `json:"csrf"`
	}
	if e := c.Do(ctx, "POST", "/admin/session", map[string]string{"token": token}, &s); e != nil {
		return e
	}
	if s.CSRF == "" {
		return fmt.Errorf("session did not return a CSRF token")
	}
	c.csrf = s.CSRF
	return nil
}
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, e := json.Marshal(in)
		if e != nil {
			return e
		}
		body = bytes.NewReader(b)
	}
	r, e := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if e != nil {
		return e
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", c.Base)
	if c.csrf != "" {
		r.Header.Set("X-CSRF-Token", c.csrf)
	}
	res, e := c.HTTP.Do(r)
	if e != nil {
		return fmt.Errorf("admin request failed (%s %s)", method, path)
	}
	defer res.Body.Close()
	b, e := io.ReadAll(io.LimitReader(res.Body, (8<<20)+1))
	if e != nil {
		return e
	}
	if len(b) > 8<<20 {
		return fmt.Errorf("admin response too large")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var v struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(b, &v)
		return fmt.Errorf("admin HTTP %d %s", res.StatusCode, v.Error.Code)
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}
