package cloudsync

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type S3Backend struct {
	Endpoint, Bucket, Region, AccessKey, SecretKey, SessionToken string
	Client                                                       *http.Client
	Now                                                          func() time.Time
}

func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func mac(k []byte, s string) []byte {
	h := hmac.New(sha256.New, k)
	h.Write([]byte(s))
	return h.Sum(nil)
}
func escape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// SignV4 signs the actual host, escaped path, query and payload. The clock is
// injectable so signature vectors and S3-compatible endpoints can be tested.
func SignV4(r *http.Request, payload []byte, region, access, secret, token string, now time.Time) {
	now = now.UTC()
	date := now.Format("20060102")
	stamp := now.Format("20060102T150405Z")
	hash := digest(payload)
	r.Header.Set("X-Amz-Date", stamp)
	r.Header.Set("X-Amz-Content-Sha256", hash)
	if token != "" {
		r.Header.Set("X-Amz-Security-Token", token)
	}
	names := []string{"host", "x-amz-content-sha256", "x-amz-date"}
	headers := "host:" + r.URL.Host + "\nx-amz-content-sha256:" + hash + "\nx-amz-date:" + stamp + "\n"
	if token != "" {
		names = append(names, "x-amz-security-token")
		headers += "x-amz-security-token:" + token + "\n"
	}
	query := r.URL.Query()
	keys := make([]string, 0, len(query))
	for k := range query {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := []string{}
	for _, k := range keys {
		values := query[k]
		sort.Strings(values)
		for _, v := range values {
			pairs = append(pairs, escape(k)+"="+escape(v))
		}
	}
	signed := strings.Join(names, ";")
	segments := strings.Split(r.URL.Path, "/")
	for i := range segments {
		segments[i] = escape(segments[i])
	}
	canonicalPath := strings.Join(segments, "/")
	if canonicalPath == "" {
		canonicalPath = "/"
	}
	r.URL.RawPath = canonicalPath
	sort.Strings(pairs)
	canonical := strings.Join([]string{r.Method, canonicalPath, strings.Join(pairs, "&"), headers, signed, hash}, "\n")
	scope := date + "/" + region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + digest([]byte(canonical))
	k := mac([]byte("AWS4"+secret), date)
	k = mac(k, region)
	k = mac(k, "s3")
	k = mac(k, "aws4_request")
	sig := hex.EncodeToString(mac(k, toSign))
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+access+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}
func (b *S3Backend) request(ctx context.Context, method, name string, data []byte) ([]byte, Info, error) {
	if b.Bucket == "" || strings.ContainsAny(b.Bucket, "/\\?#%") || b.Bucket == "." || b.Bucket == ".." || b.AccessKey == "" || b.SecretKey == "" {
		return nil, Info{}, errors.New("sync_s3_config_invalid")
	}
	if len(data) > MaxArchiveBytes {
		return nil, Info{}, errors.New("sync_archive_too_large")
	}
	u, e := objectURL(strings.TrimRight(b.Endpoint, "/")+"/"+b.Bucket, name)
	if e != nil {
		return nil, Info{}, e
	}
	r, e := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(data))
	if e != nil {
		return nil, Info{}, e
	}
	region := b.Region
	if region == "" {
		region = "us-east-1"
	}
	now := time.Now()
	if b.Now != nil {
		now = b.Now()
	}
	SignV4(r, data, region, b.AccessKey, b.SecretKey, b.SessionToken, now)
	r.Header.Set("Content-Type", "application/octet-stream")
	return perform(b.Client, r)
}
func (b *S3Backend) Push(c context.Context, n string, d []byte) error {
	_, _, e := b.request(c, http.MethodPut, n, d)
	return e
}
func (b *S3Backend) Pull(c context.Context, n string) ([]byte, error) {
	d, _, e := b.request(c, http.MethodGet, n, nil)
	return d, e
}
func (b *S3Backend) Stat(c context.Context, n string) (Info, error) {
	_, i, e := b.request(c, http.MethodHead, n, nil)
	return i, e
}
