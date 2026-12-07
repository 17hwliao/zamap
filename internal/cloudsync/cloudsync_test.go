package cloudsync

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBackendRoundTrips(t *testing.T) {
	for _, kind := range []string{"webdav", "s3"} {
		t.Run(kind, func(t *testing.T) {
			var stored []byte
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if kind == "webdav" {
					u, p, ok := r.BasicAuth()
					if !ok || u != "user" || p != "password" {
						t.Error("missing basic auth")
					}
				} else {
					if !strings.Contains(r.Header.Get("Authorization"), "Credential=access/20261207/test/s3/aws4_request") || r.Header.Get("X-Amz-Content-Sha256") == "" {
						t.Error("bad S3 signature", r.Header)
					}
				}
				switch r.Method {
				case http.MethodPut:
					var b bytes.Buffer
					_, _ = b.ReadFrom(r.Body)
					stored = b.Bytes()
					w.WriteHeader(201)
				case http.MethodGet:
					w.Write(stored)
				case http.MethodHead:
					w.Header().Set("Content-Length", fmt.Sprint(len(stored)))
					w.Header().Set("ETag", "test")
				}
			}))
			defer s.Close()
			var b Backend = &WebDAVBackend{Endpoint: s.URL + "/dir", Username: "user", Password: "password"}
			if kind == "s3" {
				b = &S3Backend{Endpoint: s.URL, Bucket: "bucket", Region: "test", AccessKey: "access", SecretKey: "secret", Now: func() time.Time { return time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC) }}
			}
			ctx := context.Background()
			payload := []byte("ZMB1opaque")
			if e := b.Push(ctx, "test archive.zmb", payload); e != nil {
				t.Fatal(e)
			}
			got, e := b.Pull(ctx, "test archive.zmb")
			if e != nil || !bytes.Equal(got, payload) {
				t.Fatalf("%q %v", got, e)
			}
			info, e := b.Stat(ctx, "test archive.zmb")
			if e != nil || info.Size != int64(len(payload)) || info.ETag != "test" {
				t.Fatalf("%+v %v", info, e)
			}
			if e = b.Push(ctx, "../escape.zmb", payload); e == nil {
				t.Fatal("traversal accepted")
			}
		})
	}
}
func TestSignatureStableAndPayloadBound(t *testing.T) {
	r, _ := http.NewRequest("PUT", "https://example.com/bucket/a%20b.zmb", nil)
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	SignV4(r, []byte("ZMB1"), "us-east-1", "access", "secret", "", now)
	first := r.Header.Get("Authorization")
	// Independent Node crypto/HMAC reference vector, not a call back into
	// the signing implementation under test.
	if !strings.HasSuffix(first, "Signature=fcba79465f3a0be1e048bc63e1da5e39570e27ef08d7f2b12afeeba659c671f0") {
		t.Fatal(first)
	}
	if !strings.Contains(first, "SignedHeaders=host;x-amz-content-sha256;x-amz-date") {
		t.Fatal(first)
	}
	SignV4(r, []byte("ZMB2"), "us-east-1", "access", "secret", "", now)
	if first == r.Header.Get("Authorization") {
		t.Fatal("signature not bound to payload")
	}
	plus, _ := http.NewRequest("PUT", "https://example.com/bucket/a+b.zmb", nil)
	SignV4(plus, nil, "us-east-1", "access", "secret", "", now)
	if plus.URL.EscapedPath() != "/bucket/a%2Bb.zmb" {
		t.Fatal(plus.URL)
	}
}
