package cloudsync

import (
	"bytes"
	"context"
	"errors"
	"net/http"
)

type WebDAVBackend struct {
	Endpoint, Username, Password string
	Client                       *http.Client
}

func (b *WebDAVBackend) request(ctx context.Context, method, name string, data []byte) ([]byte, Info, error) {
	if len(data) > MaxArchiveBytes {
		return nil, Info{}, errors.New("sync_archive_too_large")
	}
	u, e := objectURL(b.Endpoint, name)
	if e != nil {
		return nil, Info{}, e
	}
	r, e := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(data))
	if e != nil {
		return nil, Info{}, e
	}
	r.SetBasicAuth(b.Username, b.Password)
	r.Header.Set("Content-Type", "application/octet-stream")
	return perform(b.Client, r)
}
func (b *WebDAVBackend) Push(c context.Context, n string, d []byte) error {
	_, _, e := b.request(c, http.MethodPut, n, d)
	return e
}
func (b *WebDAVBackend) Pull(c context.Context, n string) ([]byte, error) {
	d, _, e := b.request(c, http.MethodGet, n, nil)
	return d, e
}
func (b *WebDAVBackend) Stat(c context.Context, n string) (Info, error) {
	_, i, e := b.request(c, http.MethodHead, n, nil)
	return i, e
}
