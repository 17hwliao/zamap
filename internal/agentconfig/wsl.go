package agentconfig

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

type WSLRunner func(context.Context, ...string) ([]byte, error)
type WSLDiscovery struct {
	Runner WSLRunner
	// Root maps a validated distro and Linux home to its UNC root. Tests supply
	// fixture directories, so no test requires Windows, WSL or network shares.
	Root      func(distro, home string) string
	mu        sync.RWMutex
	states    []State
	adapters  map[string]*adapter
	running   bool
	refreshed time.Time
}

var wslName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var defaultWSL = &WSLDiscovery{}

func runWSL(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "wsl.exe", args...)
	cmd.WaitDelay = 100 * time.Millisecond
	return cmd.Output()
}
func decodeWSL(raw []byte) string {
	if len(raw) > 1 && (raw[0] == 255 && raw[1] == 254 || raw[1] == 0) {
		if raw[0] == 255 {
			raw = raw[2:]
		}
		units := make([]uint16, 0, len(raw)/2)
		for len(raw) >= 2 {
			units = append(units, binary.LittleEndian.Uint16(raw))
			raw = raw[2:]
		}
		return string(utf16.Decode(units))
	}
	return string(raw)
}
func WSLHomePath(distro, home string) (string, error) {
	if !wslName.MatchString(distro) || strings.Contains(distro, "..") || strings.ContainsAny(home, "\\\x00\r\n:") {
		return "", ErrUnsafePath
	}
	parts := strings.Split(strings.TrimPrefix(home, "/"), "/")
	if home != "/root" && (len(parts) != 2 || parts[0] != "home" || !wslName.MatchString(parts[1]) || strings.Contains(parts[1], "..")) {
		return "", ErrUnsafePath
	}
	return `\\wsl$\` + distro + strings.ReplaceAll(home, "/", `\`), nil
}
func MapWSLGateway(raw, host string) (string, error) {
	u, e := url.Parse(raw)
	if e != nil {
		return "", e
	}
	if u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1" {
		ip := net.ParseIP(host)
		if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
			return "", errors.New("wsl_gateway_unavailable")
		}
		if port := u.Port(); port != "" {
			u.Host = net.JoinHostPort(host, port)
		} else {
			u.Host = host
		}
	}
	return u.String(), nil
}

// Refresh immediately returns; all subprocesses and filesystem probes run in
// the background under one shared 3s budget. List only reads cached values.
func (d *WSLDiscovery) Refresh(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	d.mu.Lock()
	if d.running {
		d.mu.Unlock()
		close(done)
		return done
	}
	d.running = true
	d.mu.Unlock()
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		states, ads := d.discover(ctx)
		d.mu.Lock()
		d.states = states
		d.adapters = ads
		d.running = false
		d.refreshed = time.Now()
		d.mu.Unlock()
	}()
	return done
}
func (d *WSLDiscovery) List() []State {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]State, len(d.states))
	copy(out, d.states)
	return out
}
func (d *WSLDiscovery) discover(ctx context.Context) ([]State, map[string]*adapter) {
	ads := map[string]*adapter{}
	runner := d.Runner
	if runner == nil {
		runner = runWSL
	}
	raw, e := runner(ctx, "--list", "--quiet")
	if e != nil {
		return nil, ads
	}
	var states []State
	for _, line := range strings.Split(decodeWSL(raw), "\n") {
		distro := strings.TrimSpace(line)
		if !wslName.MatchString(distro) || strings.Contains(distro, "..") || ctx.Err() != nil {
			continue
		}
		meta, e := runner(ctx, "--distribution", distro, "--exec", "sh", "-c", `printf '%s\n' "$HOME"; ip -4 route show default | awk 'NR==1 {print $3}'`)
		if e != nil {
			continue
		}
		parts := strings.Split(strings.TrimSpace(string(meta)), "\n")
		if len(parts) < 1 {
			continue
		}
		home, host := strings.TrimSpace(parts[0]), ""
		if len(parts) > 1 {
			host = strings.TrimSpace(parts[1])
		}
		root, e := WSLHomePath(distro, home)
		if e != nil {
			continue
		}
		if d.Root != nil {
			root = d.Root(distro, home)
		}
		for _, base := range adapters {
			if ctx.Err() != nil {
				break
			}
			paths := base.paths(Env{Home: root})
			var path string
			var raw []byte
			for _, p := range paths {
				if ctx.Err() != nil {
					break
				}
				if d.Root != nil {
					if rejectUnsafePath(p) != nil {
						continue
					}
					raw, e = readConfig(p)
				} else {
					// Probe through a cancellable WSL process, never through a
					// potentially hanging UNC filesystem call on the List path.
					rel, err := filepath.Rel(root, p)
					if err != nil || strings.HasPrefix(rel, "..") {
						continue
					}
					linuxPath := home + "/" + strings.ReplaceAll(rel, `\`, "/")
					raw, e = runner(ctx, "--distribution", distro, "--exec", "sh", "-c", `p=$1; test -f "$p" || exit 1; a=$p; while test "$a" != /; do test ! -L "$a" || exit 1; a=${a%/*}; test -n "$a" || a=/; done; head -c 2097153 "$p"`, "zamap-probe", linuxPath)
				}
				if e == nil && len(raw) <= maxConfigBytes {
					path = p
					break
				}
			}
			if path == "" {
				continue
			}
			cur, e := base.read(raw)
			if e != nil {
				continue
			}
			id := "wsl:" + distro + ":" + base.id
			state := State{ID: id, Name: base.name + " (WSL " + distro + ")", Protocol: base.protocol, Support: base.support, ConfigPath: path, Exists: true, Current: cur, Notes: []string{"WSL gateway access requires a reachable listener; NAT mode uses the Windows host address."}}
			clone := *base
			clone.id = id
			clone.name = state.Name
			fixed := path
			clone.paths = func(Env) []string { return []string{fixed} }
			original := base
			gateway := host
			clone.edit = func(b []byte, t Target) ([]byte, []string, error) {
				mapped, e := MapWSLGateway(t.BaseURL, gateway)
				if e != nil {
					return nil, nil, e
				}
				t.BaseURL = mapped
				out, warnings, err := original.edit(b, t)
				if err == nil && original.id == "codex" {
					out = tomlSetTopLevel(out, "model_catalog_json", home+"/.codex/agentmesh-models.json")
				}
				return out, warnings, err
			}
			clone.verify = func(c Current, t Target) bool {
				mapped, e := MapWSLGateway(t.BaseURL, gateway)
				if e != nil {
					return false
				}
				t.BaseURL = mapped
				return original.verify(c, t)
			}
			ads[id] = &clone
			states = append(states, state)
		}
	}
	return states, ads
}
func cachedWSLStates() []State {
	if runtime.GOOS != "windows" {
		return nil
	}
	defaultWSL.mu.RLock()
	refresh := !defaultWSL.running && time.Since(defaultWSL.refreshed) > 5*time.Minute
	defaultWSL.mu.RUnlock()
	if refresh {
		defaultWSL.Refresh(context.Background())
	}
	return defaultWSL.List()
}
func cachedWSLAdapter(id string) *adapter {
	defaultWSL.mu.RLock()
	defer defaultWSL.mu.RUnlock()
	return defaultWSL.adapters[id]
}
