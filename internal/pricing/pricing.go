// Package pricing estimates list-price costs, not provider invoices. Prices
// are per million tokens; deployments can override the bundled snapshot.
package pricing

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sort"
	"strings"
)

const USDToCNY = 7.2 // explicit estimate, not a live exchange rate
type Price struct {
	Model      string  `json:"model"`
	Currency   string  `json:"currency"`
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
	Custom     bool    `json:"custom"`
}

// Input includes cache reads and writes. Cache counters are subsets of Input.
type Usage struct {
	Input      int64 `json:"input_tokens"`
	Output     int64 `json:"output_tokens"`
	CacheRead  int64 `json:"cache_read_tokens"`
	CacheWrite int64 `json:"cache_write_tokens"`
}
type Store struct{ DB *sql.DB }

var ErrUnknownModel = errors.New("price_model_unknown")
var Builtin = []Price{
	{Model: "gpt-4o", Currency: "USD", Input: 2.5, Output: 10, CacheRead: 1.25, CacheWrite: 2.5},
	{Model: "gpt-4o-mini", Currency: "USD", Input: .15, Output: .6, CacheRead: .075, CacheWrite: .15},
	{Model: "gpt-4.1", Currency: "USD", Input: 2, Output: 8, CacheRead: .5, CacheWrite: 2},
	{Model: "gpt-4.1-mini", Currency: "USD", Input: .4, Output: 1.6, CacheRead: .1, CacheWrite: .4},
	{Model: "gpt-5", Currency: "USD", Input: 1.25, Output: 10, CacheRead: .125, CacheWrite: 1.25},
	{Model: "o3", Currency: "USD", Input: 2, Output: 8, CacheRead: .5, CacheWrite: 2},
	{Model: "claude-sonnet-4-5", Currency: "USD", Input: 3, Output: 15, CacheRead: .3, CacheWrite: 3.75},
	{Model: "claude-opus-4-1", Currency: "USD", Input: 15, Output: 75, CacheRead: 1.5, CacheWrite: 18.75},
	{Model: "claude-haiku-4-5", Currency: "USD", Input: 1, Output: 5, CacheRead: .1, CacheWrite: 1.25},
	{Model: "gemini-2.5-pro", Currency: "USD", Input: 1.25, Output: 10, CacheRead: .125, CacheWrite: 1.25},
	{Model: "gemini-2.5-flash", Currency: "USD", Input: .3, Output: 2.5, CacheRead: .03, CacheWrite: .3},
	{Model: "deepseek-chat", Currency: "USD", Input: .28, Output: .42, CacheRead: .028, CacheWrite: .28},
	{Model: "deepseek-reasoner", Currency: "USD", Input: .28, Output: .42, CacheRead: .028, CacheWrite: .28},
	{Model: "kimi-k2", Currency: "CNY", Input: 4, Output: 16, CacheRead: 1, CacheWrite: 4},
	{Model: "glm-4.5", Currency: "CNY", Input: 2, Output: 8, CacheRead: .4, CacheWrite: 2},
	{Model: "qwen-plus", Currency: "CNY", Input: .8, Output: 2, CacheRead: .16, CacheWrite: .8},
	{Model: "MiniMax-M2", Currency: "USD", Input: .3, Output: 1.2, CacheRead: .03, CacheWrite: .3},
}

func New(ctx context.Context, db *sql.DB) (*Store, error) {
	_, e := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS model_prices(model TEXT PRIMARY KEY,currency TEXT NOT NULL,input REAL NOT NULL,output REAL NOT NULL,cache_read REAL NOT NULL,cache_write REAL NOT NULL)`)
	return &Store{db}, e
}
func Validate(p Price) error {
	if strings.TrimSpace(p.Model) == "" || len(p.Model) > 256 || (p.Currency != "USD" && p.Currency != "CNY") {
		return errors.New("price_invalid")
	}
	for _, v := range []float64{p.Input, p.Output, p.CacheRead, p.CacheWrite} {
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return errors.New("price_invalid")
		}
	}
	return nil
}
func (s *Store) Put(ctx context.Context, p Price) error {
	if e := Validate(p); e != nil {
		return e
	}
	_, e := s.DB.ExecContext(ctx, `INSERT INTO model_prices(model,currency,input,output,cache_read,cache_write) VALUES(?,?,?,?,?,?) ON CONFLICT(model) DO UPDATE SET currency=excluded.currency,input=excluded.input,output=excluded.output,cache_read=excluded.cache_read,cache_write=excluded.cache_write`, p.Model, p.Currency, p.Input, p.Output, p.CacheRead, p.CacheWrite)
	return e
}
func (s *Store) List(ctx context.Context) ([]Price, error) {
	m := map[string]Price{}
	for _, p := range Builtin {
		m[p.Model] = p
	}
	if s != nil && s.DB != nil {
		rows, e := s.DB.QueryContext(ctx, `SELECT model,currency,input,output,cache_read,cache_write FROM model_prices`)
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		for rows.Next() {
			var p Price
			if e = rows.Scan(&p.Model, &p.Currency, &p.Input, &p.Output, &p.CacheRead, &p.CacheWrite); e != nil {
				return nil, e
			}
			p.Custom = true
			m[p.Model] = p
		}
		if e = rows.Err(); e != nil {
			return nil, e
		}
	}
	out := make([]Price, 0, len(m))
	for _, p := range m {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out, nil
}
func Cost(p Price, u Usage, currency string) (float64, error) {
	if currency != "USD" && currency != "CNY" {
		return 0, errors.New("price_currency_invalid")
	}
	if u.Input < 0 || u.Output < 0 || u.CacheRead < 0 || u.CacheWrite < 0 || u.CacheRead > u.Input || u.CacheWrite > u.Input-u.CacheRead {
		return 0, errors.New("price_usage_invalid")
	}
	v := (float64(u.Input-u.CacheRead-u.CacheWrite)*p.Input + float64(u.Output)*p.Output + float64(u.CacheRead)*p.CacheRead + float64(u.CacheWrite)*p.CacheWrite) / 1e6
	if currency != p.Currency {
		if currency == "CNY" {
			v *= USDToCNY
		} else {
			v /= USDToCNY
		}
	}
	return v, nil
}
func (s *Store) EstimateCost(ctx context.Context, model string, u Usage, currency string) (float64, error) {
	prices, e := s.List(ctx)
	if e != nil {
		return 0, e
	}
	for _, p := range prices {
		if p.Model == model {
			return Cost(p, u, currency)
		}
	}
	return 0, ErrUnknownModel
}
func EstimateCost(model string, u Usage, currency string) (float64, error) {
	return (*Store)(nil).EstimateCost(context.Background(), model, u, currency)
}
