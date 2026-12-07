// Package cloudsync transfers opaque encrypted archives. Encryption keys and
// plaintext configuration never reach a backend.
package cloudsync

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

const MaxArchiveBytes = 128 << 20

type Info struct {
	Size     int64  `json:"size"`
	ETag     string `json:"etag"`
	Modified string `json:"modified"`
}
type Backend interface {
	Push(context.Context, string, []byte) error
	Pull(context.Context, string) ([]byte, error)
	Stat(context.Context, string) (Info, error)
}

func objectURL(endpoint, name string) (*url.URL, error) {
	u, e := url.Parse(endpoint)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("sync_endpoint_invalid")
	}
	if name == "" || len(name) > 256 || strings.ContainsAny(name, "/\\\x00") || name == "." || name == ".." || !strings.HasSuffix(name, ".zmb") {
		return nil, errors.New("sync_name_invalid")
	}
	u.Path = path.Join(u.Path, name)
	u.RawPath = ""
	return u, nil
}
func client(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func perform(c *http.Client, r *http.Request) ([]byte, Info, error) {
	resp, e := client(c).Do(r)
	if e != nil {
		return nil, Info{}, e
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, Info{}, errors.New("sync_upstream_status")
	}
	info := Info{resp.ContentLength, resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")}
	if r.Method == http.MethodHead {
		return nil, info, nil
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, MaxArchiveBytes+1))
	if e != nil {
		return nil, info, e
	}
	if len(b) > MaxArchiveBytes {
		return nil, info, errors.New("sync_archive_too_large")
	}
	return b, info, nil
}
