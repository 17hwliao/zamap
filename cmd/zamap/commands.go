package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agentmesh/internal/adminclient"
	"agentmesh/internal/agentconfig"
	"agentmesh/internal/presets"
	"agentmesh/internal/standalone"
	"agentmesh/internal/tui"
)

var aliases = map[string]string{"claude": "claude-code", "gemini": "gemini-cli", "vscode": "vscode-chat", "cursor": "cursor-cli", "kimi": "kimi-code", "qwen": "qwen-code", "minimax": "minimax-code"}

func agentAlias(id string) string {
	if v, ok := aliases[id]; ok {
		return v
	}
	return id
}

func defaultAgentBackupDir() string {
	root := defaultDataDir()
	canonical := filepath.Join(root, "agent-backups")
	if _, err := os.Stat(filepath.Join(canonical, "applied.json")); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(filepath.Join(root, "applied.json")); err == nil {
			return root
		}
	}
	return canonical
}

// flagsFirst lets documented positional-first commands also accept trailing flags.
func flagsFirst(args []string, bools ...string) []string {
	b := map[string]bool{}
	for _, v := range bools {
		b[v] = true
	}
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && !b[strings.TrimLeft(a, "-")] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			pos = append(pos, a)
		}
	}
	return append(flags, pos...)
}

func runControl(command string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("zamap "+command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	base := fs.String("admin-url", "http://127.0.0.1:18081", "running loopback admin origin")
	tokenEnv := fs.String("admin-token-env", "ZAMAP_ADMIN_TOKEN", "admin token environment variable")
	from := fs.String("from", "", "import source: claude-code|opencode|link")
	file := fs.String("file", "", "source configuration file (read only)")
	link := fs.String("link", "", "zamap://import link")
	models := fs.String("models", "", "comma separated public model IDs or group/name")
	strategy := fs.String("strategy", "smart", "routing strategy")
	affinity := fs.String("affinity", "auto", "affinity mode")
	currency := fs.String("currency", "USD", "USD or CNY")
	once := fs.Bool("once", false, "one TUI snapshot")
	if e := fs.Parse(flagsFirst(args, "once")); e != nil {
		if e == flag.ErrHelp {
			return 0
		}
		return 2
	}
	fail := func(e error) int { fmt.Fprintln(stderr, "zamap error:", e); return 1 }
	if command == "web" {
		c, e := adminclient.New(*base)
		if e != nil {
			return fail(e)
		}
		fmt.Fprintln(stdout, c.Base+"/admin/")
		return 0
	}
	if !validEnvName(*tokenEnv) {
		return fail(errors.New("invalid admin token environment variable"))
	}
	c, e := adminclient.New(*base)
	if e != nil {
		return fail(e)
	}
	ctx := context.Background()
	if e = c.Login(ctx, os.Getenv(*tokenEnv)); e != nil {
		return fail(e)
	}
	if command == "tui" {
		if e = tui.Run(ctx, tui.Options{Client: c, Input: os.Stdin, Output: stdout, Once: *once}); e != nil {
			return fail(e)
		}
		return 0
	}
	var result any
	switch command {
	case "quota":
		var keys, usage any
		if e = c.Do(ctx, "GET", "/admin/client-keys", nil, &keys); e == nil {
			e = c.Do(ctx, "GET", "/admin/usage", nil, &usage)
		}
		result = map[string]any{"limits": keys, "usage": usage}
	case "bills":
		if *currency != "USD" && *currency != "CNY" {
			return fail(errors.New("currency must be USD or CNY"))
		}
		var bills struct {
			Data []standalone.Bill `json:"data"`
		}
		e = c.Do(ctx, "GET", "/admin/bills", nil, &bills)
		if e == nil {
			fmt.Fprintln(stdout, "Estimated bills (not provider invoices):", *currency)
			for _, b := range bills.Data {
				cost := b.USD
				if *currency == "CNY" {
					cost = b.CNY
				}
				fmt.Fprintf(stdout, "%s requests=%d estimated=%.6f %s unpriced=%d\n", b.Model, b.Requests, cost, *currency, b.UnpricedRequests)
			}
			return 0
		}
	case "provider":
		action := fs.Arg(0)
		switch action {
		case "list":
			e = c.Do(ctx, "GET", "/admin/providers", nil, &result)
		case "add":
			if fs.NArg() != 3 {
				return fail(errors.New("usage: zamap provider add <preset> <api-key>"))
			}
			p, ok := presets.Find(fs.Arg(1))
			if !ok {
				return fail(errors.New("unknown preset"))
			}
			enabled := true
			e = c.Do(ctx, "POST", "/admin/providers", standalone.ProviderInput{Slug: p.Slug, Name: p.Name, BaseURL: p.BaseURL, Kind: p.Kind, AuthType: p.AuthType, APIKey: fs.Arg(2), Enabled: &enabled}, &result)
		case "import":
			var items []presets.ImportedProvider
			if *from == "link" {
				raw := *link
				if raw == "" {
					raw = fs.Arg(1)
				}
				var p presets.ImportedProvider
				p, e = presets.ImportFromImportLink(raw)
				items = []presets.ImportedProvider{p}
			} else {
				path := *file
				if path == "" {
					home, _ := os.UserHomeDir()
					if *from == "claude-code" {
						path = filepath.Join(home, ".claude", "settings.json")
					} else if *from == "opencode" {
						path = filepath.Join(home, ".config", "opencode", "opencode.json")
					}
				}
				if *from != "claude-code" && *from != "opencode" {
					return fail(errors.New("from must be claude-code, opencode or link"))
				}
				var raw []byte
				raw, e = os.ReadFile(path)
				if e == nil {
					if *from == "claude-code" {
						items, e = presets.ImportFromClaudeCode(raw)
					} else {
						items, e = presets.ImportFromOpenCode(raw)
					}
				}
			}
			if e != nil {
				return fail(e)
			}
			sort.Slice(items, func(i, j int) bool { return items[i].Slug < items[j].Slug })
			var imported []string
			for _, p := range items {
				enabled := true
				e = c.Do(ctx, "POST", "/admin/providers", standalone.ProviderInput{Slug: p.Slug, Name: p.Name, BaseURL: p.BaseURL, Kind: p.Kind, AuthType: p.AuthType, APIKey: p.APIKey, Enabled: &enabled}, nil)
				if e != nil {
					return fail(fmt.Errorf("import stopped after %d providers: %w", len(imported), e))
				}
				imported = append(imported, p.Slug)
			}
			result = map[string]any{"imported": imported}
		default:
			return fail(errors.New("usage: zamap provider add|list|import"))
		}
	case "group":
		if fs.Arg(0) == "list" {
			e = c.Do(ctx, "GET", "/admin/routing-groups", nil, &result)
		} else if fs.Arg(0) == "add" && fs.NArg() == 2 && *models != "" {
			var all struct {
				Data []struct {
					ID       string `json:"id"`
					PublicID string `json:"public_id"`
				} `json:"data"`
			}
			e = c.Do(ctx, "GET", "/admin/models", nil, &all)
			if e != nil {
				return fail(e)
			}
			ids := map[string]string{}
			for _, m := range all.Data {
				ids[m.PublicID] = m.ID
				ids[m.ID] = m.ID
			}
			in := standalone.RoutingGroupInput{Name: fs.Arg(1), Strategy: *strategy, AffinityMode: *affinity}
			for i, m := range strings.Split(*models, ",") {
				m = strings.TrimSpace(m)
				if id, ok := ids[m]; ok {
					m = id
				}
				in.Members = append(in.Members, standalone.RoutingMemberInput{ModelID: m, Priority: i, Weight: 1})
			}
			e = c.Do(ctx, "POST", "/admin/routing-groups", in, &result)
		} else {
			return fail(errors.New("usage: zamap group add <name> --models m1,m2 | list"))
		}
	default:
		return fail(errors.New("unsupported control command"))
	}
	if e != nil {
		return fail(e)
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if e = enc.Encode(result); e != nil {
		return fail(e)
	}
	return 0
}

func runUninstall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("zamap uninstall", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("data-dir", defaultDataDir(), "Zamap data directory")
	dry := fs.Bool("dry-run", false, "show restore plan without changes")
	purge := fs.Bool("purge", false, "remove data after every agent was restored")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	root, e := filepath.Abs(*dir)
	if e != nil {
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "unexpected uninstall arguments")
		return 2
	}
	if *purge {
		if resolved, err := filepath.EvalSymlinks(root); err == nil && !strings.EqualFold(resolved, root) {
			fmt.Fprintln(stderr, "refusing purge through a directory link")
			return 1
		}
		home, _ := os.UserHomeDir()
		cwd, _ := os.Getwd()
		for _, protected := range []string{home, cwd} {
			rel, err := filepath.Rel(root, protected)
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				fmt.Fprintln(stderr, "refusing purge of a protected directory or its ancestor")
				return 1
			}
		}
		if info, err := os.Lstat(root); err == nil && info.Mode()&os.ModeSymlink != 0 {
			fmt.Fprintln(stderr, "refusing purge through a directory link")
			return 1
		}
	}
	var maintenance *os.File
	if !*dry {
		if _, err := os.Stat(root); err == nil {
			maintenance, e = standalone.LockForMaintenance(root)
			if e != nil {
				fmt.Fprintln(stderr, "stop the running gateway before uninstall:", e)
				return 1
			}
			defer maintenance.Close()
		} else if !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	// Read both historical layouts. Never discard backups after a failed restore.
	type restore struct {
		dir, id string
		at      time.Time
	}
	var plan []restore
	for _, b := range []string{filepath.Join(root, "agent-backups"), root} {
		raw, e := os.ReadFile(filepath.Join(b, "applied.json"))
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			fmt.Fprintln(stderr, e)
			return 1
		}
		var ledger struct {
			Records map[string]agentconfig.AppliedRecord `json:"records"`
		}
		if json.Unmarshal(raw, &ledger) != nil {
			fmt.Fprintln(stderr, "invalid applied ledger; data preserved")
			return 1
		}
		for id, record := range ledger.Records {
			plan = append(plan, restore{dir: b, id: id, at: record.AppliedAt})
		}
	}
	sort.Slice(plan, func(i, j int) bool {
		// Undo newer connections first, including the two historical layouts.
		if plan[i].id == plan[j].id && !plan[i].at.Equal(plan[j].at) {
			return plan[i].at.After(plan[j].at)
		}
		if plan[i].id != plan[j].id {
			return plan[i].id < plan[j].id
		}
		if plan[i].dir == plan[j].dir {
			return plan[i].id < plan[j].id
		}
		return plan[i].dir < plan[j].dir
	})
	for _, p := range plan {
		fmt.Fprintf(stdout, "Restore %s from %s\n", p.id, p.dir)
		if !*dry {
			if _, e = agentconfig.Disconnect(agentconfig.DefaultEnv(), p.dir, p.id); e != nil {
				fmt.Fprintf(stderr, "restore %s failed: %v; data preserved\n", p.id, e)
				return 1
			}
		}
	}
	if *purge {
		home, _ := os.UserHomeDir()
		cwd, _ := os.Getwd()
		if root == filepath.VolumeName(root)+string(os.PathSeparator) || strings.EqualFold(root, home) || strings.EqualFold(root, cwd) {
			fmt.Fprintln(stderr, "refusing unsafe purge directory")
			return 1
		}
		fmt.Fprintln(stdout, "Purge data:", root)
		if !*dry {
			if maintenance != nil {
				e = standalone.PurgeLockedData(root, maintenance)
			}
			if e != nil {
				fmt.Fprintln(stderr, e)
				return 1
			}
		}
	}
	fmt.Fprintf(stdout, "%d agent restore(s); dry-run=%v; purge=%v. Remove the standalone binary manually when no longer running.\n", len(plan), *dry, *purge)
	return 0
}
