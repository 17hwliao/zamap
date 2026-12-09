// Command zamap runs the Zamap standalone AI-agent gateway, local workbench,
// and CLI management utilities.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"agentmesh/internal/agentconfig"
	"agentmesh/internal/platform"
	"agentmesh/internal/presets"
	"agentmesh/internal/standalone"
)

var version = "0.1.0-dev"

func main() {
	_ = platform.CleanupOldBinary("")
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return runServe(nil, stdout, stderr)
	}
	switch args[0] {
	case "serve", "start":
		return runServe(args[1:], stdout, stderr)
	case "provider", "group", "quota", "bills", "web", "tui":
		return runControl(args[0], args[1:], stdout, stderr)
	case "uninstall":
		return runUninstall(args[1:], stdout, stderr)
	case "version", "-v", "--version":
		fmt.Fprintf(stdout, "zamap %s\n", version)
		return 0
	case "agents":
		return runAgents(args[1:], stdout, stderr)
	case "save":
		return runSaveProfile(args[1:], stdout, stderr)
	case "use":
		return runUseProfile(args[1:], stdout, stderr)
	case "profiles":
		return runProfiles(args[1:], stdout, stderr)
	case "presets":
		return runPresets(args[1:], stdout, stderr)
	case "search", "tool", "sync":
		return runPlatform(args[0], args[1:], stdout, stderr)
	case "update":
		return runUpdate(args[1:], stdout, stderr)
	case "autostart":
		return runAutoStart(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		if strings.HasPrefix(args[0], "-") {
			return runServe(args, stdout, stderr)
		}
		if len(args) >= 2 {
			id := agentAlias(args[0])
			for _, a := range agentconfig.List(agentconfig.Env{Home: os.TempDir()}) {
				if a.ID == id {
					return runAgents(append([]string{"connect", "--agent", id, "--model", args[1]}, args[2:]...), stdout, stderr)
				}
			}
		}
		fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Zamap — Standalone AI-Agent Gateway & Local Control Plane")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  zamap [serve] [flags]                       Start the local gateway and admin workbench")
	fmt.Fprintln(w, "  zamap agents [list|versions|preview|connect|drift|disconnect|rollback]  Manage local AI-agent configs")
	fmt.Fprintln(w, "  zamap save <name>                           Save all connected agents as a named profile")
	fmt.Fprintln(w, "  zamap use <name>                            Switch all agents to a saved profile")
	fmt.Fprintln(w, "  zamap profiles [list|delete]                Manage saved profiles")
	fmt.Fprintln(w, "  zamap presets                               List all 44+ built-in provider presets")
	fmt.Fprintln(w, "  zamap version                               Show version information")
	fmt.Fprintln(w, "  zamap update [--check|--apply] [--endpoint URL]  Check or apply verified GitHub Release update")
	fmt.Fprintln(w, "  zamap autostart enable|disable|status       Manage OS login autostart")
	fmt.Fprintln(w, "  zamap <agent-or-alias> <model> [flags]        Connect an agent to a model")
	fmt.Fprintln(w, "  zamap provider add <preset> <api-key> | list | import --from claude-code|opencode|link")
	fmt.Fprintln(w, "  zamap group add <name> --models m1,m2 [--strategy smart] [--affinity auto] | list")
	fmt.Fprintln(w, "  zamap quota | bills [--currency USD|CNY]      Quotas, usage and estimated bills")
	fmt.Fprintln(w, "  zamap web | tui [--once] [--admin-url URL]    Workbench URL or terminal workbench")
	fmt.Fprintln(w, "  zamap uninstall [--dry-run] [--purge]         Restore connected agent configuration")
	fmt.Fprintln(w, "  zamap search [flags] <query>                 Search configured sources through MCP")
	fmt.Fprintln(w, "  zamap tool [flags] <name> <json-args>         Call an authenticated MCP tool")
	fmt.Fprintln(w, "  zamap sync push|pull [flags]                 Sync encrypted configuration (running gateway)")
	fmt.Fprintln(w, "  zamap help                 Show this help message")
}

func defaultDataDir() string {
	if env := strings.TrimSpace(os.Getenv("ZAMAP_DATA_DIR")); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join(".", ".zamap")
	}
	return filepath.Join(home, ".zamap")
}

func runServe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("zamap serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", defaultDataDir(), "standalone data directory")
	dataAddr := fs.String("addr", "127.0.0.1:18080", "gateway data-plane listen address (loopback)")
	adminAddr := fs.String("admin-addr", "127.0.0.1:18081", "admin workbench listen address (loopback)")
	allowLAN := fs.Bool("allow-lan", false, "allow the data plane to bind an RFC1918 address or 0.0.0.0 (admin stays loopback)")
	requireAdminToken := fs.Bool("require-admin-token", false, "require explicit admin token instead of automatic local session")
	rotateLocalKey := fs.Bool("rotate-local-key", false, "rotate the local API key and exit")
	resetAdminToken := fs.Bool("reset-admin-token", false, "reset the admin token and exit")
	backupDir := fs.String("backup-dir", "", "back up the data directory and exit")
	restoreDir := fs.String("restore-dir", "", "restore data from a backup directory before start")
	backupFile := fs.String("backup-file", "", "write an encrypted .zmb archive and exit")
	restoreFile := fs.String("restore-file", "", "restore from an encrypted .zmb archive before start")
	backupPassphraseEnv := fs.String("backup-passphrase-env", "", "environment variable holding the .zmb passphrase")
	maxConcurrent := fs.Int("max-concurrent", 0, "maximum concurrent data requests (0 = unlimited)")
	ipRPM := fs.Int("ip-rpm", 0, "maximum data requests per client IP per minute (0 = unlimited)")
	maxBodyBytes := fs.Int64("max-body-bytes", 0, "maximum data request body size in bytes (0 = unlimited)")
	dailyTokenLimit := fs.Int("daily-token-limit", 0, "global daily token ceiling (0 = unlimited)")
	subscriptionAdapters := fs.Bool("enable-subscription-adapters", false, "experimental local-only subscription adapter framework (explicit registration required)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	passphrase := ""
	if *backupPassphraseEnv != "" {
		if !validEnvName(*backupPassphraseEnv) {
			fmt.Fprintf(stderr, "zamap error: backup-passphrase-env must be a valid environment variable name\n")
			return 2
		}
		passphrase = os.Getenv(*backupPassphraseEnv)
	}
	if strings.TrimSpace(passphrase) == "" {
		if _, isSet := os.LookupEnv("ZAMAP_BACKUP_PASSPHRASE"); isSet {
			passphrase = os.Getenv("ZAMAP_BACKUP_PASSPHRASE")
		}
	}
	if *restoreFile != "" {
		if strings.TrimSpace(passphrase) == "" {
			fmt.Fprintf(stderr, "zamap error: restore-file requires --backup-passphrase-env or ZAMAP_BACKUP_PASSPHRASE\n")
			return 2
		}
		if err := standalone.RestoreEncrypted(*restoreFile, *dataDir, passphrase); err != nil {
			fmt.Fprintf(stderr, "zamap error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Restored encrypted backup %s -> %s\n", *restoreFile, *dataDir)
		return 0
	}
	if *backupFile != "" {
		if strings.TrimSpace(passphrase) == "" {
			fmt.Fprintf(stderr, "zamap error: backup-file requires --backup-passphrase-env or ZAMAP_BACKUP_PASSPHRASE\n")
			return 2
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *backupFile != "" {
		app, err := standalone.New(ctx, standalone.Config{
			DataDir: *dataDir, DataAddr: *dataAddr, AdminAddr: *adminAddr, AllowLANListen: *allowLAN,
			Stdout: stdout, Stderr: stderr,
		})
		if err != nil {
			fmt.Fprintf(stderr, "zamap error: %v\n", err)
			return 1
		}
		defer app.Close(context.Background())
		if err := app.BackupEncrypted(ctx, *backupFile, passphrase); err != nil {
			fmt.Fprintf(stderr, "zamap error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Wrote encrypted backup %s\n", *backupFile)
		return 0
	}
	err := standalone.Run(ctx, standalone.Config{
		EnableSubscriptionAdapters: *subscriptionAdapters,
		DataDir:                    *dataDir,
		DataAddr:                   *dataAddr,
		AdminAddr:                  *adminAddr,
		AllowLANListen:             *allowLAN,
		RequireAdminToken:          *requireAdminToken,
		RotateLocalKey:             *rotateLocalKey,
		ResetAdminToken:            *resetAdminToken,
		BackupDir:                  *backupDir,
		RestoreDir:                 *restoreDir,
		MaxConcurrent:              *maxConcurrent,
		IPRequestsPerMinute:        *ipRPM,
		MaxBodyBytes:               *maxBodyBytes,
		DailyTokenLimit:            *dailyTokenLimit,
		Version:                    version,
		Stdout:                     stdout,
		Stderr:                     stderr,
	})
	if err != nil {
		fmt.Fprintf(stderr, "zamap error: %v\n", err)
		return 1
	}
	return 0
}

func validEnvName(name string) bool {
	if name == "" {
		return false
	}
	for index, char := range name {
		isLetter := (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || char == '_'
		if index == 0 && !isLetter {
			return false
		}
		if !isLetter && !(char >= '0' && char <= '9') {
			return false
		}
	}
	return true
}

func runAgents(args []string, stdout, stderr io.Writer) int {
	sub := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	env := agentconfig.DefaultEnv()
	switch sub {
	case "versions":
		fs := flag.NewFlagSet("zamap agents versions", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			if err == flag.ErrHelp {
				return 0
			}
			return 2
		}
		items := platform.ScanAgentCLIVersions(context.Background(), nil)
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(items)
			return 0
		}
		for _, it := range items {
			state := "not-installed"
			ver := "-"
			if it.Installed {
				state = "installed"
				if it.Version != "" {
					ver = it.Version
				}
			}
			fmt.Fprintf(stdout, "%-14s %-13s version=%-14s upgrade: %s\n", it.Agent, state, ver, it.UpgradeCommand)
		}
		return 0
	case "list":
		fs := flag.NewFlagSet("zamap agents list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		states := agentconfig.List(env)
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(states)
			return 0
		}
		for _, st := range states {
			status := "not-found"
			if st.Exists {
				status = "detected"
			}
			model := st.Current.Model
			if model == "" {
				model = "-"
			}
			fmt.Fprintf(stdout, "%-16s %-18s %-10s %-10s model=%s\n", st.ID, st.Protocol, st.Support, status, model)
		}
		return 0
	case "preview", "apply", "connect":
		fs := flag.NewFlagSet("zamap agents "+sub, flag.ContinueOnError)
		fs.SetOutput(stderr)
		agentID := fs.String("agent", "", "agent ID (e.g. claude-code, codex, opencode, gemini-cli, goose)")
		model := fs.String("model", "", "public model ID (e.g. provider/model)")
		baseURL := fs.String("base-url", "http://127.0.0.1:18080", "gateway base URL")
		apiKey := fs.String("api-key", os.Getenv("ZAMAP_API_KEY"), "gateway API key (defaults to ZAMAP_API_KEY)")
		effort := fs.String("effort", "", "reasoning effort (low|medium|high)")
		backupDir := fs.String("backup-dir", defaultAgentBackupDir(), "backup directory for apply/connect")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if strings.TrimSpace(*agentID) == "" || strings.TrimSpace(*model) == "" {
			fmt.Fprintln(stderr, "usage: zamap agents "+sub+" --agent <id> --model <model> [--base-url http://127.0.0.1:18080] [--api-key <key>]")
			return 2
		}
		target := agentconfig.Target{
			Model:           *model,
			BaseURL:         *baseURL,
			APIKey:          *apiKey,
			ReasoningEffort: *effort,
		}
		if sub == "preview" {
			change, err := agentconfig.Preview(env, *agentID, target)
			if err != nil {
				fmt.Fprintf(stderr, "preview failed: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Agent: %s\nPath:  %s\nChanged: %v\n", change.AgentID, change.Path, change.Changed)
			if change.Diff != "" {
				fmt.Fprintln(stdout, change.Diff)
			}
			for _, w := range change.Warnings {
				fmt.Fprintf(stdout, "Warning: %s\n", w)
			}
			return 0
		}
		res, err := agentconfig.Connect(env, *backupDir, *agentID, target)
		if err != nil {
			fmt.Fprintf(stderr, "%s failed: %v\n", sub, err)
			return 1
		}
		fmt.Fprintf(stdout, "Connected %s -> %s (backup=%s, verified=%v)\n", res.AgentID, res.Path, res.BackupID, res.Verified)
		return 0
	case "drift":
		fs := flag.NewFlagSet("zamap agents drift", flag.ContinueOnError)
		fs.SetOutput(stderr)
		agentID := fs.String("agent", "", "agent ID")
		backupDir := fs.String("backup-dir", defaultAgentBackupDir(), "backup directory")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if strings.TrimSpace(*agentID) == "" {
			fmt.Fprintln(stderr, "usage: zamap agents drift --agent <id>")
			return 2
		}
		st, err := agentconfig.Drift(env, *backupDir, *agentID)
		if err != nil {
			fmt.Fprintf(stderr, "drift failed: %v\n", err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
		return 0
	case "disconnect":
		fs := flag.NewFlagSet("zamap agents disconnect", flag.ContinueOnError)
		fs.SetOutput(stderr)
		agentID := fs.String("agent", "", "agent ID")
		backupDir := fs.String("backup-dir", defaultAgentBackupDir(), "backup directory")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if strings.TrimSpace(*agentID) == "" {
			fmt.Fprintln(stderr, "usage: zamap agents disconnect --agent <id>")
			return 2
		}
		res, err := agentconfig.Disconnect(env, *backupDir, *agentID)
		if err != nil {
			fmt.Fprintf(stderr, "disconnect failed: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Disconnected %s -> restored %s (backup=%s)\n", res.AgentID, res.Path, res.BackupID)
		return 0
	case "rollback":
		fs := flag.NewFlagSet("zamap agents rollback", flag.ContinueOnError)
		fs.SetOutput(stderr)
		agentID := fs.String("agent", "", "agent ID")
		backupID := fs.String("backup-id", "", "backup ID to restore")
		backupDir := fs.String("backup-dir", defaultAgentBackupDir(), "backup directory")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if strings.TrimSpace(*agentID) == "" || strings.TrimSpace(*backupID) == "" {
			fmt.Fprintln(stderr, "usage: zamap agents rollback --agent <id> --backup-id <id>")
			return 2
		}
		res, err := agentconfig.Rollback(env, *backupDir, *agentID, *backupID)
		if err != nil {
			fmt.Fprintf(stderr, "rollback failed: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Rolled back %s -> %s (backup=%s)\n", res.AgentID, res.Path, res.BackupID)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown agents subcommand %q (expected: list, preview, connect, drift, disconnect, rollback)\n", sub)
		return 2
	}
}

func runSaveProfile(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("zamap save", flag.ContinueOnError)
	fs.SetOutput(stderr)
	desc := fs.String("desc", "", "profile description")
	backupDir := fs.String("backup-dir", defaultAgentBackupDir(), "backup directory")
	if err := fs.Parse(flagsFirst(args)); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "usage: zamap save <name> [--desc ...]")
		return 2
	}
	p, err := agentconfig.SaveProfile(*backupDir, agentconfig.Profile{Name: fs.Arg(0), Description: *desc})
	if err != nil {
		fmt.Fprintf(stderr, "save profile failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Saved profile %q (%d agents)\n", p.Name, len(p.Agents))
	return 0
}

func runUseProfile(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("zamap use", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("base-url", "http://127.0.0.1:18080", "default gateway base URL")
	apiKey := fs.String("api-key", os.Getenv("ZAMAP_API_KEY"), "gateway API key (defaults to ZAMAP_API_KEY)")
	backupDir := fs.String("backup-dir", defaultAgentBackupDir(), "backup directory")
	if err := fs.Parse(flagsFirst(args)); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "usage: zamap use <name> [--base-url ...] [--api-key ...]")
		return 2
	}
	results, err := agentconfig.ApplyProfile(agentconfig.DefaultEnv(), *backupDir, fs.Arg(0), *baseURL, *apiKey)
	if err != nil {
		fmt.Fprintf(stderr, "use profile failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Applied profile %q to %d agents\n", fs.Arg(0), len(results))
	return 0
}

func runProfiles(args []string, stdout, stderr io.Writer) int {
	sub := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	backupDir := defaultAgentBackupDir()
	switch sub {
	case "list":
		profiles, err := agentconfig.ListProfiles(backupDir)
		if err != nil {
			fmt.Fprintf(stderr, "list profiles failed: %v\n", err)
			return 1
		}
		for _, p := range profiles {
			fmt.Fprintf(stdout, "%-20s agents=%-3d updated=%s\n", p.Name, len(p.Agents), p.UpdatedAt.Format("2006-01-02 15:04"))
		}
		return 0
	case "delete":
		if len(rest) < 1 {
			fmt.Fprintln(stderr, "usage: zamap profiles delete <name>")
			return 2
		}
		if err := agentconfig.DeleteProfile(backupDir, rest[0]); err != nil {
			fmt.Fprintf(stderr, "delete profile failed: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Deleted profile %q\n", rest[0])
		return 0
	default:
		fmt.Fprintf(stderr, "unknown profiles subcommand %q (expected: list, delete)\n", sub)
		return 2
	}
}

func runPresets(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("zamap presets", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	items := presets.List()
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(items)
		return 0
	}
	for _, p := range items {
		fmt.Fprintf(stdout, "%-18s %-12s %-18s %s\n", p.Slug, p.Category, p.Kind, p.BaseURL)
	}
	return 0
}

func runUpdate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("zamap update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	check := fs.Bool("check", false, "check for latest release without modifying binary")
	apply := fs.Bool("apply", false, "download, verify SHA-256, and replace the current binary in place")
	endpoint := fs.String("endpoint", platform.DefaultReleaseEndpoint, "GitHub releases API endpoint")
	urlAlias := fs.String("url", "", "alias for --endpoint")
	targetPath := fs.String("target", "", "override target binary path (defaults to current executable)")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	ep := strings.TrimSpace(*endpoint)
	if strings.TrimSpace(*urlAlias) != "" {
		ep = strings.TrimSpace(*urlAlias)
	}
	if *apply && *check {
		fmt.Fprintln(stderr, "zamap update: --check and --apply cannot be combined")
		return 2
	}
	if *apply {
		res, err := platform.ApplyUpdate(context.Background(), platform.ApplyUpdateOptions{
			CurrentVersion: version,
			Endpoint:       ep,
			TargetPath:     *targetPath,
		})
		if err != nil {
			fmt.Fprintf(stderr, "zamap update apply failed: %v\n", err)
			return 1
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(res)
			return 0
		}
		if res.Updated {
			fmt.Fprintf(stdout, "Updated Zamap: %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.TargetPath)
			if res.BackupPath != "" {
				fmt.Fprintf(stdout, "Previous binary backed up to %s\n", res.BackupPath)
			}
			fmt.Fprintln(stdout, "Restart Zamap to use the new version.")
		} else {
			fmt.Fprintf(stdout, "Zamap is already up to date (%s)\n", res.CurrentVersion)
		}
		return 0
	}
	res, err := platform.CheckUpdate(context.Background(), version, ep, nil)
	if err != nil {
		fmt.Fprintf(stderr, "zamap update check failed: %v\n", err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}
	if res.UpdateAvailable {
		fmt.Fprintf(stdout, "Update available: %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.ReleaseURL)
	} else {
		fmt.Fprintf(stdout, "Zamap is up to date (%s)\n", res.CurrentVersion)
	}
	return 0
}

func runAutoStart(args []string, stdout, stderr io.Writer) int {
	sub := "status"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("zamap autostart", flag.ContinueOnError)
	fs.SetOutput(stderr)
	targetDir := fs.String("dir", "", "override autostart directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(rest); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	mgr := platform.AutoStartManager{TargetDir: *targetDir}
	var (
		st  platform.AutoStartStatus
		err error
	)
	switch sub {
	case "enable":
		st, err = mgr.Enable()
	case "disable":
		st, err = mgr.Disable()
	case "status":
		st, err = mgr.Status()
	default:
		fmt.Fprintf(stderr, "unknown autostart subcommand %q (expected: enable, disable, status)\n", sub)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "zamap autostart failed: %v\n", err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
		return 0
	}
	fmt.Fprintf(stdout, "autostart=%t os=%s path=%s\n", st.Enabled, st.OS, st.TargetPath)
	return 0
}
