package searchmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type resolverFunc func(context.Context, string) ([]net.IPAddr, error)

func (f resolverFunc) LookupIPAddr(c context.Context, s string) ([]net.IPAddr, error) { return f(c, s) }
func TestSearchProviders(t *testing.T) {
	if len(SupportedKinds()) != 12 {
		t.Fatalf("expected 12 supported search kinds, got %d", len(SupportedKinds()))
	}
	for _, kind := range SupportedKinds() {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if kind == "brave" && r.Header.Get("X-Subscription-Token") != "secret" {
					t.Error("missing brave key")
				}
				if kind == "exa" && r.Header.Get("x-api-key") != "secret" {
					t.Error("missing exa key")
				}
				if kind == "you" && r.Header.Get("X-API-Key") != "secret" {
					t.Error("missing you key")
				}
				if kind == "tavily" {
					var b map[string]any
					_ = json.NewDecoder(r.Body).Decode(&b)
					if b["api_key"] != "secret" || b["query"] != "hello world" {
						t.Error(b)
					}
				}
				result := `[{"title":"one","url":"https://example.com","content":"answer"}]`
				switch kind {
				case "brave":
					fmt.Fprint(w, `{"web":{"results":`+result+`}}`)
				case "jina", "firecrawl":
					fmt.Fprint(w, `{"data":`+result+`}`)
				case "you":
					fmt.Fprint(w, `{"hits":[{"title":"one","url":"https://example.com","snippets":["answer"]}]}`)
				case "deepseek", "yuanbao":
					fmt.Fprint(w, `{"choices":[{"message":{"content":"answer"}}]}`)
				case "doubao":
					fmt.Fprint(w, `{"output":[{"content":[{"text":"answer"}]}]}`)
				default:
					fmt.Fprint(w, `{"results":`+result+`}`)
				}
			}))
			defer server.Close()
			engine := Engine{Sources: []Source{{Kind: kind, Endpoint: server.URL, Keys: []string{"secret"}}}}
			got, e := engine.Search(context.Background(), "hello world")
			if e != nil || len(got) != 1 || got[0].Content != "answer" {
				t.Fatalf("%+v %v", got, e)
			}
		})
	}
}
func TestKeyRotationAndCooldown(t *testing.T) {
	var keys []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Authorization")
		keys = append(keys, key)
		if key == "Bearer bad" {
			w.WriteHeader(429)
			return
		}
		fmt.Fprint(w, `{"results":[]}`)
	}))
	defer server.Close()
	e := Engine{Sources: []Source{{Kind: "custom", Endpoint: server.URL, Keys: []string{"bad", "good"}, Strategy: "order"}}}
	for range 2 {
		if _, err := e.Search(context.Background(), "x"); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(keys, ",") != "Bearer bad,Bearer good,Bearer good" {
		t.Fatal(keys)
	}
	keys = nil
	e = Engine{Sources: []Source{{Kind: "custom", Endpoint: server.URL, Keys: []string{"a", "b"}, Strategy: "rotate"}}}
	for range 2 {
		_, _ = e.Search(context.Background(), "x")
	}
	if strings.Join(keys, ",") != "Bearer a,Bearer b" {
		t.Fatal(keys)
	}
}
func TestFetchForbidden(t *testing.T) {
	f := &Fetcher{}
	for _, u := range []string{"file:///etc/passwd", "http://127.0.0.1", "http://10.0.0.1", "http://169.254.169.254", "http://[::1]", "http://[fc00::1]", "http://[::ffff:127.0.0.1]", "http://metadata.google.internal", "http://user:password@example.com"} {
		if _, e := f.Fetch(context.Background(), u); !errors.Is(e, ErrForbidden) {
			t.Errorf("%s: %v", u, e)
		}
	}
}
func publicResolver(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
}
func TestPinnedFetchLimitsRedirectAndRebinding(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/large":
			fmt.Fprint(w, strings.Repeat("x", (1<<20)+1))
		case "/private":
			http.Redirect(w, r, "http://127.0.0.1/private", 302)
		case "/loop":
			http.Redirect(w, r, "/loop", 302)
		default:
			fmt.Fprint(w, "ok")
		}
	}))
	defer server.Close()
	var dials atomic.Int32
	f := &Fetcher{Resolver: resolverFunc(publicResolver), DialContext: func(c context.Context, n, a string) (net.Conn, error) {
		dials.Add(1)
		if !strings.HasPrefix(a, "93.184.216.34:") {
			t.Errorf("unvalidated dial %s", a)
		}
		return (&net.Dialer{}).DialContext(c, n, strings.TrimPrefix(server.URL, "http://"))
	}}
	if p, e := f.Fetch(context.Background(), "http://public.test/ok"); e != nil || p.Body != "ok" {
		t.Fatalf("%+v %v", p, e)
	}
	if _, e := f.Fetch(context.Background(), "http://public.test/large"); e == nil {
		t.Fatal("oversize accepted")
	}
	if _, e := f.Fetch(context.Background(), "http://public.test/loop"); e == nil {
		t.Fatal("redirect loop accepted")
	}
	f.Resolver = resolverFunc(func(c context.Context, h string) ([]net.IPAddr, error) {
		if h == "127.0.0.1" {
			return []net.IPAddr{{IP: net.ParseIP(h)}}, nil
		}
		return publicResolver(c, h)
	})
	if _, e := f.Fetch(context.Background(), "http://public.test/private"); !errors.Is(e, ErrForbidden) {
		t.Fatal(e)
	}
	var lookups atomic.Int32
	f.Resolver = resolverFunc(func(c context.Context, h string) ([]net.IPAddr, error) {
		if lookups.Add(1) > 1 {
			return []net.IPAddr{{IP: net.ParseIP("10.0.0.1")}}, nil
		}
		return publicResolver(c, h)
	})
	before := dials.Load()
	if _, e := f.Fetch(context.Background(), "http://rebind.test/"); !errors.Is(e, ErrForbidden) {
		t.Fatal(e)
	}
	if dials.Load() != before {
		t.Fatal("rebound dial occurred")
	}
	f.Resolver = resolverFunc(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}, {IP: net.ParseIP("192.168.0.1")}}, nil
	})
	if _, e := f.Fetch(context.Background(), "http://mixed.test"); !errors.Is(e, ErrForbidden) {
		t.Fatal(e)
	}
}
