// Package tui implements a dependency-free, read-only terminal workbench.
package tui

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"

	"agentmesh/internal/adminclient"
)

var Tabs = []string{"Overview", "Agents", "Providers", "Groups", "Usage & Bills", "Sessions", "Library", "Sync & MCP"}
var paths = [][]string{{"/admin/state"}, {"/admin/agents"}, {"/admin/providers"}, {"/admin/routing-groups"}, {"/admin/usage", "/admin/bills"}, {"/admin/sessions"}, {"/admin/library"}, {"/admin/sync/config", "/admin/otlp", "/admin/memory"}}

type Panel struct {
	Rows    []string
	Error   string
	Updated time.Time
}
type State struct {
	Tab, Selected   int
	Query           string
	Searching, Quit bool
	Panels          [8]Panel
}
type Options struct {
	Client   *adminclient.Client
	Input    io.Reader
	Output   io.Writer
	Once     bool
	Interval time.Duration
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
func (s *State) Rows() []string {
	var out []string
	for _, r := range s.Panels[s.Tab].Rows {
		if strings.Contains(strings.ToLower(r), strings.ToLower(s.Query)) {
			out = append(out, r)
		}
	}
	return out
}

// Key returns true when the caller should refresh the current panel.
func (s *State) Key(key string) bool {
	if key == "\x03" {
		s.Quit = true
		return false
	}
	if s.Searching {
		switch key {
		case "\r", "\n", "\x1b":
			s.Searching = false
		case "\x7f", "\b":
			r := []rune(s.Query)
			if len(r) > 0 {
				s.Query = string(r[:len(r)-1])
			}
		default:
			if !strings.HasPrefix(key, "\x1b") {
				s.Query += clean(key)
			}
		}
		s.Selected = 0
		return false
	}
	changed := false
	switch key {
	case "q":
		s.Quit = true
	case "r":
		return true
	case "/":
		s.Searching = true
	case "\t", "\x1b[C":
		s.Tab = (s.Tab + 1) % 8
		changed = true
	case "\x1b[D":
		s.Tab = (s.Tab + 7) % 8
		changed = true
	case "\x1b[A", "k":
		if s.Selected > 0 {
			s.Selected--
		}
	case "\x1b[B", "j":
		if s.Selected+1 < len(s.Rows()) {
			s.Selected++
		}
	default:
		if len(key) == 1 && key[0] >= '1' && key[0] <= '8' {
			s.Tab = int(key[0] - '1')
			changed = true
		}
	}
	if changed {
		s.Selected = 0
		s.Query = ""
	}
	return changed
}
func safeValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		y := map[string]any{}
		for k, v := range x {
			lower := strings.ToLower(k)
			if strings.Contains(lower, "key") || strings.Contains(lower, "token") || strings.Contains(lower, "password") || strings.Contains(lower, "secret") {
				continue
			}
			y[k] = safeValue(v)
		}
		return y
	case []any:
		y := make([]any, len(x))
		for i, v := range x {
			y[i] = safeValue(v)
		}
		return y
	default:
		return v
	}
}
func rows(v any) []string {
	switch x := safeValue(v).(type) {
	case []any:
		var out []string
		for _, v := range x {
			b, _ := json.Marshal(v)
			out = append(out, clean(string(b)))
		}
		return out
	case map[string]any:
		var keys []string
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var out []string
		for _, k := range keys {
			if list, ok := x[k].([]any); ok {
				if len(list) == 0 {
					out = append(out, k+": (empty)")
				}
				for _, item := range list {
					b, _ := json.Marshal(item)
					out = append(out, k+": "+clean(string(b)))
				}
			} else {
				b, _ := json.Marshal(x[k])
				out = append(out, k+": "+clean(string(b)))
			}
		}
		return out
	default:
		return []string{"(empty)"}
	}
}
func (s *State) Refresh(ctx context.Context, c *adminclient.Client) {
	p := &s.Panels[s.Tab]
	var collected []string
	var errs []string
	for _, path := range paths[s.Tab] {
		var v any
		if e := c.Do(ctx, "GET", path, nil, &v); e != nil {
			errs = append(errs, e.Error())
			continue
		}
		collected = append(collected, rows(v)...)
	}
	if len(errs) == 0 || len(collected) > 0 {
		p.Rows = collected
		p.Updated = time.Now()
	}
	p.Error = strings.Join(errs, "; ")
	if s.Selected >= len(s.Rows()) {
		s.Selected = 0
	}
}
func (s *State) Render(ansi bool) string {
	var b strings.Builder
	if ansi {
		b.WriteString("\x1b[H\x1b[2J")
	}
	b.WriteString("ZAMAP • Local workbench\n")
	for i, t := range Tabs {
		if i == s.Tab {
			fmt.Fprintf(&b, "[%d %s] ", i+1, t)
		} else {
			fmt.Fprintf(&b, "%d %s  ", i+1, t)
		}
	}
	b.WriteString("\n\n" + Tabs[s.Tab] + "\n")
	p := s.Panels[s.Tab]
	if p.Error != "" {
		b.WriteString("Refresh failed (previous data retained): " + clean(p.Error) + "\n")
	}
	if !p.Updated.IsZero() {
		fmt.Fprintf(&b, "Updated %s\n", p.Updated.Format("15:04:05"))
	}
	filtered := s.Rows()
	if len(filtered) == 0 {
		b.WriteString("No entries.\n")
	}
	start := 0
	if ansi && s.Selected >= 15 {
		start = s.Selected - 14
	}
	for i := start; i < len(filtered); i++ {
		if ansi && i >= start+18 {
			break
		}
		prefix := "  "
		if i == s.Selected {
			prefix = "> "
		}
		r := filtered[i]
		if ansi {
			chars := []rune(r)
			if len(chars) > 140 {
				r = string(chars[:137]) + "..."
			}
		}
		b.WriteString(prefix + r + "\n")
	}
	fmt.Fprintf(&b, "\n1–8 / Tab / ←→ panels • ↑↓ select • / search • r refresh • q / Ctrl+C quit\nSearch: %s", clean(s.Query))
	if s.Searching {
		b.WriteString(" _")
	}
	b.WriteByte('\n')
	return b.String()
}
func Run(ctx context.Context, o Options) error {
	if o.Client == nil || o.Output == nil {
		return fmt.Errorf("TUI requires admin client and output")
	}
	if o.Input == nil {
		o.Input = strings.NewReader("")
	}
	in, inOK := o.Input.(*os.File)
	out, outOK := o.Output.(*os.File)
	interactive := inOK && outOK && isTerminal(in) && isTerminal(out) && !o.Once
	var s State
	if !interactive {
		for i := range Tabs {
			s.Tab = i
			s.Refresh(ctx, o.Client)
			if _, e := io.WriteString(o.Output, s.Render(false)); e != nil {
				return e
			}
		}
		return nil
	}
	restore, e := rawTerminal(in, out)
	if e != nil {
		return e
	}
	defer restore()
	defer io.WriteString(o.Output, "\x1b[?25h\n")
	io.WriteString(o.Output, "\x1b[?25l")
	if o.Interval <= 0 {
		o.Interval = 5 * time.Second
	}
	tick := time.NewTicker(o.Interval)
	defer tick.Stop()
	keys := make(chan string)
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer close(keys)
		r := bufio.NewReader(o.Input)
		for {
			ch, _, e := r.ReadRune()
			if e != nil {
				return
			}
			key := string(ch)
			if ch == 27 {
				next, e := r.ReadByte()
				if e != nil {
					return
				}
				key += string(next)
				if next == '[' {
					next, e = r.ReadByte()
					if e != nil {
						return
					}
					key += string(next)
				}
			}
			select {
			case keys <- key:
			case <-done:
				return
			}
		}
	}()
	s.Refresh(ctx, o.Client)
	for {
		if _, e := io.WriteString(o.Output, s.Render(true)); e != nil {
			return e
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			s.Refresh(ctx, o.Client)
		case k, ok := <-keys:
			if !ok {
				return nil
			}
			refresh := s.Key(k)
			if s.Quit {
				return nil
			}
			if refresh {
				s.Refresh(ctx, o.Client)
			}
		}
	}
}
