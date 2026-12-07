package standalone

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"agentmesh/internal/cloudsync"
	"agentmesh/internal/memory"
	"agentmesh/internal/otlp"
	"agentmesh/internal/pricing"
	"agentmesh/internal/provider"
	"agentmesh/internal/searchmcp"
)

type encryptedSetting struct {
	Ciphertext []byte `json:"ciphertext"`
	Nonce      []byte `json:"nonce"`
	KeyID      string `json:"key_id"`
}

func (a *App) saveSetting(ctx context.Context, name string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	cipher, nonce, key, e := a.keyring.Encrypt(b, "platform/"+name)
	if e != nil {
		return e
	}
	b, e = json.Marshal(encryptedSetting{cipher, nonce, key})
	if e != nil {
		return e
	}
	return a.store.SetMeta(ctx, "platform/"+name, string(b))
}
func (a *App) loadSetting(ctx context.Context, name string, out any) error {
	b, e := a.store.GetMeta(ctx, "platform/"+name)
	if e != nil || b == "" {
		return e
	}
	var s encryptedSetting
	if json.Unmarshal([]byte(b), &s) != nil {
		return errors.New("platform_config_invalid")
	}
	plain, e := a.keyring.Decrypt(s.Ciphertext, s.Nonce, s.KeyID, "platform/"+name)
	if e != nil {
		return e
	}
	return json.Unmarshal(plain, out)
}
func (a *App) initPlatform(ctx context.Context) error {
	var e error
	a.memories, e = memory.New(ctx, a.store.DB)
	if e != nil {
		return e
	}
	a.prices, e = pricing.New(ctx, a.store.DB)
	if e != nil {
		return e
	}
	a.sessions.Estimate = a.prices.EstimateCost
	var sources []searchmcp.Source
	if e = a.loadSetting(ctx, "search", &sources); e != nil {
		return e
	}
	a.search = &searchmcp.Engine{Sources: sources}
	var cfg otlp.Config
	if e = a.loadSetting(ctx, "otlp", &cfg); e != nil {
		return e
	}
	exporter, e := otlp.New(cfg)
	if e != nil {
		return e
	}
	a.manager.exporter.Store(exporter)
	return nil
}

type SyncConfig struct {
	Backend      string `json:"backend"`
	Endpoint     string `json:"endpoint"`
	Username     string `json:"username,omitempty"`
	Password     string `json:"password,omitempty"`
	Bucket       string `json:"bucket,omitempty"`
	Region       string `json:"region,omitempty"`
	AccessKey    string `json:"access_key,omitempty"`
	SecretKey    string `json:"secret_key,omitempty"`
	SessionToken string `json:"session_token,omitempty"`
	Owner        string `json:"owner,omitempty"`
	Repo         string `json:"repo,omitempty"`
	Branch       string `json:"branch,omitempty"`
	PathPrefix   string `json:"path_prefix,omitempty"`
	Token        string `json:"token,omitempty"`
	Name         string `json:"name"`
}

func (c SyncConfig) backend() (cloudsync.Backend, error) {
	if c.Name == "" || !strings.HasSuffix(c.Name, ".zmb") || strings.ContainsAny(c.Name, "/\\\x00") || len(c.Name) > 256 {
		return nil, errors.New("sync_name_invalid")
	}
	if c.Backend == "github" {
		endpoint := strings.TrimSpace(c.Endpoint)
		if endpoint == "" {
			endpoint = cloudsync.DefaultGitHubAPIBase
		}
		u, e := url.Parse(endpoint)
		if e != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, errors.New("sync_endpoint_invalid")
		}
		if strings.TrimSpace(c.Owner) == "" || strings.TrimSpace(c.Repo) == "" || strings.TrimSpace(c.Token) == "" {
			return nil, errors.New("sync_github_config_invalid")
		}
		return &cloudsync.GitHubBackend{
			APIBase:    endpoint,
			Owner:      c.Owner,
			Repo:       c.Repo,
			Branch:     c.Branch,
			PathPrefix: c.PathPrefix,
			Token:      c.Token,
		}, nil
	}
	u, e := url.Parse(c.Endpoint)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("sync_endpoint_invalid")
	}
	switch c.Backend {
	case "webdav":
		return &cloudsync.WebDAVBackend{Endpoint: c.Endpoint, Username: c.Username, Password: c.Password}, nil
	case "s3":
		if c.Bucket == "" || c.AccessKey == "" || c.SecretKey == "" || strings.ContainsAny(c.Bucket, "/\\?#%") || c.Bucket == "." || c.Bucket == ".." {
			return nil, errors.New("sync_s3_config_invalid")
		}
		return &cloudsync.S3Backend{Endpoint: c.Endpoint, Bucket: c.Bucket, Region: c.Region, AccessKey: c.AccessKey, SecretKey: c.SecretKey, SessionToken: c.SessionToken}, nil
	default:
		return nil, errors.New("sync_backend_invalid")
	}
}

const credentialMask = "********"

func mask(v string) string {
	if v != "" {
		return credentialMask
	}
	return ""
}

type Bill struct {
	Key              string        `json:"key_id,omitempty"`
	Provider         string        `json:"provider_id,omitempty"`
	Model            string        `json:"model,omitempty"`
	Requests         int64         `json:"requests"`
	Usage            pricing.Usage `json:"usage"`
	USD              float64       `json:"usd"`
	CNY              float64       `json:"cny"`
	UnpricedRequests int64         `json:"unpriced_requests"`
}

func (a *App) bills(ctx context.Context, group string) ([]Bill, error) {
	if group == "" {
		group = "model"
	}
	if group != "key" && group != "provider" && group != "model" && group != "all" {
		return nil, errors.New("bill_group_invalid")
	}
	rows, e := a.store.DB.QueryContext(ctx, `SELECT key_id,provider_id,model,COUNT(*),SUM(input_tokens),SUM(output_tokens),SUM(cache_read_tokens),SUM(cache_write_tokens) FROM usage_events GROUP BY key_id,provider_id,model ORDER BY key_id,provider_id,model`)
	if e != nil {
		return nil, e
	}
	var raw []Bill
	for rows.Next() {
		var b Bill
		if e = rows.Scan(&b.Key, &b.Provider, &b.Model, &b.Requests, &b.Usage.Input, &b.Usage.Output, &b.Usage.CacheRead, &b.Usage.CacheWrite); e != nil {
			rows.Close()
			return nil, e
		}
		raw = append(raw, b)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	prices, e := a.prices.List(ctx)
	if e != nil {
		return nil, e
	}
	priceByModel := map[string]pricing.Price{}
	for _, p := range prices {
		priceByModel[p.Model] = p
	}
	out := []Bill{}
	indexes := map[string]int{}
	snapshot := a.manager.Snapshot()
	for _, b := range raw {
		if snapshot != nil {
			for _, provider := range snapshot.Providers {
				if b.Provider == provider.Catalog.Slug {
					b.Provider = provider.Catalog.ID
					break
				}
			}
		}
		model := b.Model
		if snapshot != nil {
			if v, ok := snapshot.Models[model]; ok {
				model = v.Catalog.UpstreamID
			}
		}
		p, known := priceByModel[b.Model]
		if !known {
			p, known = priceByModel[model]
		}
		if known {
			b.USD, e = pricing.Cost(p, b.Usage, "USD")
			if e == nil {
				b.CNY, _ = pricing.Cost(p, b.Usage, "CNY")
			} else {
				b.UnpricedRequests = b.Requests
			}
		} else {
			b.UnpricedRequests = b.Requests
		}
		key := b.Model
		switch group {
		case "key":
			key = b.Key
			b.Model = ""
			b.Provider = ""
		case "provider":
			key = b.Provider
			b.Key = ""
			b.Model = ""
		case "model":
			b.Key = ""
			b.Provider = ""
		case "all":
			key = b.Key + "\x00" + b.Provider + "\x00" + b.Model
		}
		if idx, ok := indexes[key]; ok {
			v := &out[idx]
			v.Requests += b.Requests
			v.Usage.Input += b.Usage.Input
			v.Usage.Output += b.Usage.Output
			v.Usage.CacheRead += b.Usage.CacheRead
			v.Usage.CacheWrite += b.Usage.CacheWrite
			v.USD += b.USD
			v.CNY += b.CNY
			v.UnpricedRequests += b.UnpricedRequests
		} else {
			indexes[key] = len(out)
			out = append(out, b)
		}
	}
	return out, nil
}
func (s *adminService) handlePlatform(w http.ResponseWriter, r *http.Request) {
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, r *http.Request, _ adminSession) {
		a := s.app
		ctx := r.Context()
		var out any
		var err error
		switch r.URL.Path {
		case "/admin/memory/distill":
			if r.Method != http.MethodPost {
				writeError(w, 405, "method_not_allowed")
				return
			}
			var in struct {
				Transcript string `json:"transcript"`
				Model      string `json:"model"`
				Project    string `json:"project"`
				Agent      string `json:"agent"`
			}
			if decodeJSON(r, &in) != nil {
				err = errors.New("memory_distill_invalid")
			} else {
				var saved []memory.Memory
				saved, err = a.distillMemories(ctx, in.Transcript, in.Model, in.Project, in.Agent)
				out = map[string]any{"saved": saved, "count": len(saved)}
			}
		case "/admin/memory":
			switch r.Method {
			case http.MethodGet:
				out, err = a.memories.List(ctx, memory.Filter{Query: r.URL.Query().Get("q"), Project: r.URL.Query().Get("project"), Agent: r.URL.Query().Get("agent")})
			case http.MethodPost, http.MethodPut:
				var m memory.Memory
				if decodeJSON(r, &m) != nil {
					err = errors.New("memory_invalid")
				} else {
					out, err = a.memories.Save(ctx, m)
				}
			case http.MethodDelete:
				err = a.memories.Delete(ctx, r.URL.Query().Get("id"))
				out = map[string]bool{"deleted": err == nil}
			default:
				writeError(w, 405, "method_not_allowed")
				return
			}
		case "/admin/prices":
			switch r.Method {
			case http.MethodGet:
				var p []pricing.Price
				p, err = a.prices.List(ctx)
				out = map[string]any{"data": p, "usd_to_cny": pricing.USDToCNY, "estimated": true}
			case http.MethodPut:
				var p pricing.Price
				if decodeJSON(r, &p) != nil {
					err = errors.New("price_invalid")
				} else {
					err = a.prices.Put(ctx, p)
					out = map[string]bool{"saved": err == nil}
				}
			default:
				writeError(w, 405, "method_not_allowed")
				return
			}
		case "/admin/bills":
			if r.Method != http.MethodGet {
				writeError(w, 405, "method_not_allowed")
				return
			}
			var b []Bill
			b, err = a.bills(ctx, r.URL.Query().Get("group_by"))
			out = map[string]any{"data": b, "estimated": true, "usd_to_cny": pricing.USDToCNY}
		case "/admin/tools/config":
			a.toolsMu.Lock()
			defer a.toolsMu.Unlock()
			switch r.Method {
			case http.MethodGet:
				var sources []searchmcp.Source
				err = a.loadSetting(ctx, "search", &sources)
				for i := range sources {
					for j := range sources[i].Keys {
						sources[i].Keys[j] = credentialMask
					}
				}
				out = map[string]any{"sources": sources}
			case http.MethodPut:
				var in struct {
					Sources []searchmcp.Source `json:"sources"`
				}
				if decodeJSON(r, &in) != nil {
					err = errors.New("search_config_invalid")
				} else {
					err = searchmcp.Validate(in.Sources)
					if err == nil {
						for _, v := range in.Sources {
							for _, k := range v.Keys {
								if k == credentialMask {
									err = errors.New("search_supply_real_keys")
								}
							}
						}
					}
					if err == nil {
						err = a.saveSetting(ctx, "search", in.Sources)
					}
					if err == nil {
						a.search = &searchmcp.Engine{Sources: in.Sources}
						out = map[string]bool{"saved": true}
					}
				}
			default:
				writeError(w, 405, "method_not_allowed")
				return
			}
		case "/admin/otlp":
			a.platformMu.Lock()
			defer a.platformMu.Unlock()
			switch r.Method {
			case http.MethodGet:
				var c otlp.Config
				err = a.loadSetting(ctx, "otlp", &c)
				out = c
			case http.MethodPut:
				var c otlp.Config
				if decodeJSON(r, &c) != nil {
					err = errors.New("otlp_config_invalid")
				} else if err = otlp.Validate(c); err == nil {
					err = a.saveSetting(ctx, "otlp", c)
					if err == nil {
						var exporter *otlp.Exporter
						exporter, err = otlp.New(c)
						if err == nil {
							old := a.manager.exporter.Swap(exporter)
							go func() {
								closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
								defer cancel()
								_ = old.Close(closeCtx)
							}()
							out = map[string]bool{"saved": true}
						}
					}
				}
			default:
				writeError(w, 405, "method_not_allowed")
				return
			}
		case "/admin/sync/config":
			a.platformMu.Lock()
			defer a.platformMu.Unlock()
			switch r.Method {
			case http.MethodGet:
				var c SyncConfig
				err = a.loadSetting(ctx, "sync", &c)
				c.Password = mask(c.Password)
				c.SecretKey = mask(c.SecretKey)
				c.SessionToken = mask(c.SessionToken)
				c.AccessKey = mask(c.AccessKey)
				c.Token = mask(c.Token)
				out = c
			case http.MethodPut:
				var c, old SyncConfig
				if decodeJSON(r, &c) != nil {
					err = errors.New("sync_config_invalid")
				} else if err = a.loadSetting(ctx, "sync", &old); err == nil {
					if c.Password == credentialMask {
						c.Password = old.Password
					}
					if c.SecretKey == credentialMask {
						c.SecretKey = old.SecretKey
					}
					if c.AccessKey == credentialMask {
						c.AccessKey = old.AccessKey
					}
					if c.SessionToken == credentialMask {
						c.SessionToken = old.SessionToken
					}
					if c.Token == credentialMask {
						c.Token = old.Token
					}
					_, err = c.backend()
					if err == nil {
						err = a.saveSetting(ctx, "sync", c)
						out = map[string]bool{"saved": err == nil}
					}
				}
			default:
				writeError(w, 405, "method_not_allowed")
				return
			}
		case "/admin/sync/push", "/admin/sync/pull":
			if r.Method != http.MethodPost {
				writeError(w, 405, "method_not_allowed")
				return
			}
			var in struct {
				Passphrase string `json:"passphrase"`
			}
			if decodeJSON(r, &in) != nil || strings.TrimSpace(in.Passphrase) == "" {
				err = errors.New("zmb_passphrase_required")
			} else if r.URL.Path == "/admin/sync/push" {
				err = a.SyncPush(ctx, in.Passphrase)
			} else {
				err = a.SyncPull(ctx, in.Passphrase)
			}
			out = map[string]bool{"synced": err == nil}
		default:
			writeError(w, 404, "not_found")
			return
		}
		if err != nil {
			writeError(w, 400, toolError(err))
			return
		}
		writeJSON(w, 200, out)
	}, true)
}

func (a *App) distillMemories(ctx context.Context, transcript, modelName, project, agent string) ([]memory.Memory, error) {
	snap := a.manager.Snapshot()
	if snap == nil {
		return nil, errors.New("snapshot_unavailable")
	}
	var target ModelView
	found := false
	if strings.TrimSpace(modelName) != "" {
		if models := snap.routeModels(strings.TrimSpace(modelName)); len(models) > 0 {
			target, found = models[0], true
		}
	} else if len(snap.ModelList) > 0 {
		if view, ok := snap.Models[snap.ModelList[0]]; ok && view.Provider.Adapter != nil {
			target, found = view, true
		}
	}
	if !found || target.Provider.Adapter == nil {
		return nil, errors.New("memory_distill_model_unavailable")
	}
	if strings.TrimSpace(agent) == "" {
		agent = "distill"
	}
	return a.memories.Distill(ctx, transcript, project, agent, func(callCtx context.Context, prompt string) (string, error) {
		var sb strings.Builder
		err := target.Provider.Adapter.Stream(callCtx, provider.ChatRequest{
			Model: target.Catalog.PublicID,
			Messages: []provider.Message{
				{Role: "user", Content: prompt},
			},
			MaxTokens: 1024,
		}, func(chunk provider.Chunk) error {
			sb.WriteString(chunk.Delta)
			return nil
		})
		if err != nil {
			return "", err
		}
		return sb.String(), nil
	})
}
