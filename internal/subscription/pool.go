// Package subscription is an opt-in local-only subscription adapter framework.
// It never discovers browser cookies, keychains, credentials or provider accounts.
package subscription

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrDisabled    = errors.New("subscription_adapters_disabled")
	ErrLocalOnly   = errors.New("subscription_local_only")
	ErrUnavailable = errors.New("subscription_account_unavailable")
	ErrCooling     = errors.New("subscription_account_cooling")
)

type Access struct{ LocalKey, Loopback bool }
type Token struct {
	Value     string
	ExpiresAt time.Time
}
type Account struct {
	ID           string    `json:"id"`
	Provider     string    `json:"provider"`
	Revoked      bool      `json:"revoked"`
	CoolingUntil time.Time `json:"cooling_until"`
}
type Refresh func(context.Context) (Token, error)
type Revoke func(context.Context) error
type Invoke func(context.Context, string, []byte) ([]byte, error)
type flight struct {
	done  chan struct{}
	token Token
	err   error
}
type entry struct {
	account Account
	token   Token
	refresh Refresh
	revoke  Revoke
	invoke  Invoke
	flight  *flight
}
type AccountPool struct {
	mu       sync.Mutex
	enabled  bool
	now      func() time.Time
	accounts map[string]*entry
}

func New(enabled bool, now func() time.Time) *AccountPool {
	if now == nil {
		now = time.Now
	}
	return &AccountPool{enabled: enabled, now: now, accounts: map[string]*entry{}}
}
func (p *AccountPool) Enabled() bool { return p.enabled }
func (p *AccountPool) authorize(a Access) error {
	if !p.enabled {
		return ErrDisabled
	}
	if !a.LocalKey || !a.Loopback {
		return ErrLocalOnly
	}
	return nil
}

// Register requires explicit adapter code and credentials supplied by its owner.
// Replacing an account requires revoking it first; tokens never appear in List.
func (p *AccountPool) Register(a Account, t Token, refresh Refresh, revoke Revoke, invoke Invoke) error {
	if !p.enabled {
		return ErrDisabled
	}
	if strings.TrimSpace(a.ID) == "" || strings.ContainsAny(a.ID, "/\\") || a.Provider == "" || refresh == nil || revoke == nil {
		return fmt.Errorf("subscription_account_invalid")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if old := p.accounts[a.ID]; old != nil && !old.account.Revoked {
		return fmt.Errorf("subscription_account_exists")
	}
	a.Revoked = false
	a.CoolingUntil = time.Time{}
	p.accounts[a.ID] = &entry{account: a, token: t, refresh: refresh, revoke: revoke, invoke: invoke}
	return nil
}
func (p *AccountPool) List() []Account {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []Account{}
	for _, e := range p.accounts {
		out = append(out, e.account)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func (p *AccountPool) Token(ctx context.Context, id string, a Access) (Token, error) {
	if e := p.authorize(a); e != nil {
		return Token{}, e
	}
	p.mu.Lock()
	e := p.accounts[id]
	if e == nil || e.account.Revoked {
		p.mu.Unlock()
		return Token{}, ErrUnavailable
	}
	if p.now().Before(e.account.CoolingUntil) {
		p.mu.Unlock()
		return Token{}, ErrCooling
	}
	if e.token.Value != "" && p.now().Add(time.Minute).Before(e.token.ExpiresAt) {
		t := e.token
		p.mu.Unlock()
		return t, nil
	}
	f := e.flight
	if f == nil {
		f = &flight{done: make(chan struct{})}
		e.flight = f
		go p.refresh(id, e, f)
	}
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return Token{}, ctx.Err()
	case <-f.done:
		return f.token, f.err
	}
}
func (p *AccountPool) refresh(id string, e *entry, f *flight) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t, err := e.refresh(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.accounts[id] != e || e.account.Revoked {
		err = ErrUnavailable
	} else if p.now().Before(e.account.CoolingUntil) {
		err = ErrCooling
	} else if err == nil && (t.Value == "" || !t.ExpiresAt.After(p.now())) {
		err = fmt.Errorf("subscription_refresh_invalid_token")
	}
	if err == nil {
		e.token = t
		f.token = t
	}
	f.err = err
	e.flight = nil
	close(f.done)
}
func (p *AccountPool) Revoke(ctx context.Context, id string) error {
	if !p.enabled {
		return ErrDisabled
	}
	p.mu.Lock()
	e := p.accounts[id]
	if e == nil {
		p.mu.Unlock()
		return ErrUnavailable
	}
	if e.account.Revoked {
		p.mu.Unlock()
		return nil
	}
	e.account.Revoked = true
	e.token = Token{}
	fn := e.revoke
	p.mu.Unlock()
	return fn(ctx)
}
func (p *AccountPool) Report(id string, status int, retryAfter time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.accounts[id]
	if e == nil || e.account.Revoked {
		return
	}
	if status == 401 || status == 429 {
		if retryAfter <= 0 {
			retryAfter = time.Minute
		}
		if retryAfter > 24*time.Hour {
			retryAfter = 24 * time.Hour
		}
		e.account.CoolingUntil = p.now().Add(retryAfter)
		if status == 401 {
			e.token = Token{}
		}
	}
}
func (p *AccountPool) Call(ctx context.Context, id string, a Access, body []byte) ([]byte, error) {
	t, err := p.Token(ctx, id, a)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	e := p.accounts[id]
	if e == nil || e.account.Revoked {
		p.mu.Unlock()
		return nil, ErrUnavailable
	}
	fn := e.invoke
	p.mu.Unlock()
	if fn == nil {
		return nil, fmt.Errorf("subscription_adapter_not_implemented")
	}
	return fn(ctx, t.Value, body)
}
