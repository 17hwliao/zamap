package platform

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultReleaseEndpoint           = "https://api.github.com/repos/17hwliao/zamap/releases/latest"
	CurrentVersion                   = "0.1.0"
	ChecksumsAssetName               = "checksums.txt"
	MaxUpdateBinaryBytes       int64 = 128 << 20 // 128 MiB
	maxChecksumsBytes          int64 = 1 << 20   // 1 MiB
	DefaultUpdateCheckInterval       = 12 * time.Hour
)

// ReleaseAsset describes one downloadable release artifact.
type ReleaseAsset struct {
	Name        string `json:"name"`
	DownloadURL string `json:"browser_download_url"`
	Size        int64  `json:"size"`
	Digest      string `json:"digest,omitempty"`
}

// UpdateCheckResult summarizes the outcome of checking for a newer Zamap release.
type UpdateCheckResult struct {
	CurrentVersion  string         `json:"current_version"`
	LatestVersion   string         `json:"latest_version"`
	UpdateAvailable bool           `json:"update_available"`
	ReleaseURL      string         `json:"release_url,omitempty"`
	PublishedAt     string         `json:"published_at,omitempty"`
	Assets          []ReleaseAsset `json:"assets,omitempty"`
}

// ApplyUpdateOptions configures an in-place self-update operation.
type ApplyUpdateOptions struct {
	CurrentVersion string
	Endpoint       string
	TargetPath     string
	GOOS           string
	GOARCH         string
	Client         *http.Client
	Force          bool
	renameFunc     func(oldpath, newpath string) error
}

// ApplyUpdateResult summarizes the outcome of an in-place self-update.
type ApplyUpdateResult struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version"`
	Updated         bool   `json:"updated"`
	TargetPath      string `json:"target_path"`
	BackupPath      string `json:"backup_path,omitempty"`
	AssetName       string `json:"asset_name,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	RestartRequired bool   `json:"restart_required"`
	ReleaseURL      string `json:"release_url,omitempty"`
}

// CheckUpdate queries a GitHub Releases API endpoint and compares semantic versions.
func CheckUpdate(ctx context.Context, currentVersion, endpoint string, client *http.Client) (UpdateCheckResult, error) {
	if strings.TrimSpace(currentVersion) == "" {
		currentVersion = CurrentVersion
	}
	if strings.TrimSpace(endpoint) == "" {
		endpoint = DefaultReleaseEndpoint
	}
	if err := validateUpdateURL(endpoint); err != nil {
		return UpdateCheckResult{}, err
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return UpdateCheckResult{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "zamap-updater")
	resp, err := client.Do(req)
	if err != nil {
		return UpdateCheckResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return UpdateCheckResult{}, fmt.Errorf("update_check_http_%d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return UpdateCheckResult{}, err
	}
	var rel struct {
		TagName     string         `json:"tag_name"`
		HTMLURL     string         `json:"html_url"`
		PublishedAt string         `json:"published_at"`
		Assets      []ReleaseAsset `json:"assets"`
	}
	if err := json.Unmarshal(body, &rel); err != nil {
		return UpdateCheckResult{}, err
	}
	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	curr := strings.TrimPrefix(strings.TrimSpace(currentVersion), "v")
	return UpdateCheckResult{
		CurrentVersion:  curr,
		LatestVersion:   latest,
		UpdateAvailable: CompareSemver(latest, curr) > 0,
		ReleaseURL:      rel.HTMLURL,
		PublishedAt:     rel.PublishedAt,
		Assets:          rel.Assets,
	}, nil
}

// ExpectedAssetName returns the canonical Zamap release binary filename for the given OS/arch.
func ExpectedAssetName(goos, goarch string) string {
	goos = strings.ToLower(strings.TrimSpace(goos))
	goarch = strings.ToLower(strings.TrimSpace(goarch))
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	name := fmt.Sprintf("zamap-%s-%s", goos, goarch)
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// FindAssetForPlatform locates the platform binary asset and optional checksums.txt asset.
func FindAssetForPlatform(assets []ReleaseAsset, goos, goarch string) (ReleaseAsset, *ReleaseAsset, error) {
	want := ExpectedAssetName(goos, goarch)
	var (
		binAsset      ReleaseAsset
		foundBin      bool
		checksumAsset *ReleaseAsset
	)
	for i := range assets {
		a := assets[i]
		name := strings.TrimSpace(a.Name)
		if name == want {
			binAsset = a
			foundBin = true
		} else if strings.EqualFold(name, ChecksumsAssetName) {
			cp := a
			checksumAsset = &cp
		}
	}
	if !foundBin {
		return ReleaseAsset{}, checksumAsset, fmt.Errorf("release_asset_not_found:%s", want)
	}
	return binAsset, checksumAsset, nil
}

// ParseChecksums parses a standard SHA-256 checksums file ("<64hex>  <filename>").
func ParseChecksums(raw string) map[string]string {
	out := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(strings.TrimPrefix(fields[0], "sha256:"))
		if !isValidSHA256Hex(digest) {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		name = filepath.Base(name)
		if name != "" && name != "." && name != string(filepath.Separator) {
			out[name] = digest
		}
	}
	return out
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validateUpdateURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || u.Host == "" {
		return errors.New("update_url_invalid")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if host == "localhost" {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		return errors.New("update_download_url_insecure")
	default:
		return errors.New("update_download_url_insecure")
	}
}

func downloadBytes(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, error) {
	if err := validateUpdateURL(rawURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "zamap-updater")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("update_download_http_%d", resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return nil, errors.New("update_binary_too_large")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("update_binary_too_large")
	}
	return data, nil
}

// ApplyUpdate checks for a newer release, downloads and verifies the SHA-256 checksum
// of the matching platform binary, and atomically replaces the target binary with rollback support.
func ApplyUpdate(ctx context.Context, opts ApplyUpdateOptions) (ApplyUpdateResult, error) {
	curr := strings.TrimSpace(opts.CurrentVersion)
	if curr == "" {
		curr = CurrentVersion
	}
	endpoint := strings.TrimSpace(opts.Endpoint)
	if endpoint == "" {
		endpoint = DefaultReleaseEndpoint
	}
	goos := strings.ToLower(strings.TrimSpace(opts.GOOS))
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.ToLower(strings.TrimSpace(opts.GOARCH))
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	targetPath := strings.TrimSpace(opts.TargetPath)
	if targetPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return ApplyUpdateResult{}, fmt.Errorf("update_resolve_executable: %w", err)
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
			exe = resolved
		}
		targetPath = exe
	}
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}

	check, err := CheckUpdate(ctx, curr, endpoint, client)
	if err != nil {
		return ApplyUpdateResult{}, err
	}
	if !check.UpdateAvailable && !opts.Force {
		return ApplyUpdateResult{
			CurrentVersion:  check.CurrentVersion,
			LatestVersion:   check.LatestVersion,
			Updated:         false,
			TargetPath:      targetPath,
			RestartRequired: false,
			ReleaseURL:      check.ReleaseURL,
		}, nil
	}

	binAsset, checksumAsset, err := FindAssetForPlatform(check.Assets, goos, goarch)
	if err != nil {
		return ApplyUpdateResult{}, err
	}
	if err := validateUpdateURL(binAsset.DownloadURL); err != nil {
		return ApplyUpdateResult{}, err
	}
	if binAsset.Size > MaxUpdateBinaryBytes {
		return ApplyUpdateResult{}, errors.New("update_binary_too_large")
	}

	expectedDigest := ""
	if checksumAsset != nil && strings.TrimSpace(checksumAsset.DownloadURL) != "" {
		rawChecksums, err := downloadBytes(ctx, client, checksumAsset.DownloadURL, maxChecksumsBytes)
		if err != nil {
			return ApplyUpdateResult{}, fmt.Errorf("update_checksums_download: %w", err)
		}
		sums := ParseChecksums(string(rawChecksums))
		expectedDigest = sums[binAsset.Name]
	}
	if expectedDigest == "" && strings.TrimSpace(binAsset.Digest) != "" {
		cand := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(binAsset.Digest), "sha256:"))
		if isValidSHA256Hex(cand) {
			expectedDigest = cand
		}
	}
	if !isValidSHA256Hex(expectedDigest) {
		return ApplyUpdateResult{}, errors.New("update_checksum_missing")
	}

	binaryData, err := downloadBytes(ctx, client, binAsset.DownloadURL, MaxUpdateBinaryBytes)
	if err != nil {
		return ApplyUpdateResult{}, err
	}
	if len(binaryData) == 0 {
		return ApplyUpdateResult{}, errors.New("update_binary_empty")
	}
	if err := VerifySHA256(binaryData, expectedDigest); err != nil {
		return ApplyUpdateResult{}, err
	}

	dir := filepath.Dir(targetPath)
	tmpFile, err := os.CreateTemp(dir, ".zamap-update-*.tmp")
	if err != nil {
		return ApplyUpdateResult{}, fmt.Errorf("update_create_temp: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(binaryData); err != nil {
		_ = tmpFile.Close()
		return ApplyUpdateResult{}, fmt.Errorf("update_write_temp: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return ApplyUpdateResult{}, fmt.Errorf("update_sync_temp: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return ApplyUpdateResult{}, fmt.Errorf("update_close_temp: %w", err)
	}
	if runtime.GOOS != "windows" && goos != "windows" {
		if err := os.Chmod(tmpPath, 0o755); err != nil {
			return ApplyUpdateResult{}, fmt.Errorf("update_chmod_temp: %w", err)
		}
	}

	rename := opts.renameFunc
	if rename == nil {
		rename = os.Rename
	}

	backupPath := ""
	useBackupSwap := goos == "windows" || runtime.GOOS == "windows"
	if useBackupSwap {
		backupPath = targetPath + ".old"
		_ = os.Remove(backupPath)
		hadExisting := false
		if _, statErr := os.Stat(targetPath); statErr == nil {
			hadExisting = true
			if err := rename(targetPath, backupPath); err != nil {
				return ApplyUpdateResult{}, fmt.Errorf("update_backup_current: %w", err)
			}
		}
		if err := rename(tmpPath, targetPath); err != nil {
			if hadExisting {
				_ = os.Rename(backupPath, targetPath)
			}
			return ApplyUpdateResult{}, fmt.Errorf("update_replace_binary: %w", err)
		}
		cleanupTmp = false
	} else {
		if err := rename(tmpPath, targetPath); err != nil {
			return ApplyUpdateResult{}, fmt.Errorf("update_replace_binary: %w", err)
		}
		cleanupTmp = false
	}

	return ApplyUpdateResult{
		CurrentVersion:  check.CurrentVersion,
		LatestVersion:   check.LatestVersion,
		Updated:         true,
		TargetPath:      targetPath,
		BackupPath:      backupPath,
		AssetName:       binAsset.Name,
		SHA256:          expectedDigest,
		RestartRequired: true,
		ReleaseURL:      check.ReleaseURL,
	}, nil
}

// CleanupOldBinary removes any leftover "<execPath>.old" binary created during a previous Windows update.
func CleanupOldBinary(execPath string) error {
	p := strings.TrimSpace(execPath)
	if p == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		p = exe
	}
	err := os.Remove(p + ".old")
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// UpdateWatcherConfig configures periodic background update checks.
type UpdateWatcherConfig struct {
	CurrentVersion         string
	Endpoint               string
	Interval               time.Duration
	DisableAutoUpdateCheck bool
	Client                 *http.Client
}

// UpdateWatcherStatus exposes cached background update check state without blocking callers.
type UpdateWatcherStatus struct {
	Enabled         bool               `json:"enabled"`
	IntervalSeconds int64              `json:"interval_seconds"`
	Checking        bool               `json:"checking"`
	LastCheckedAt   string             `json:"last_checked_at,omitempty"`
	LastError       string             `json:"last_error,omitempty"`
	Result          *UpdateCheckResult `json:"result,omitempty"`
}

// UpdateWatcher periodically checks for new releases and caches the result in memory.
// It never modifies binaries automatically; installation requires explicit user confirmation.
type UpdateWatcher struct {
	cfg     UpdateWatcherConfig
	mu      sync.RWMutex
	status  UpdateWatcherStatus
	started bool
	cancel  context.CancelFunc
}

// NewUpdateWatcher constructs a background release watcher.
func NewUpdateWatcher(cfg UpdateWatcherConfig) *UpdateWatcher {
	if strings.TrimSpace(cfg.CurrentVersion) == "" {
		cfg.CurrentVersion = CurrentVersion
	}
	if strings.TrimSpace(cfg.Endpoint) == "" {
		cfg.Endpoint = DefaultReleaseEndpoint
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultUpdateCheckInterval
	}
	return &UpdateWatcher{
		cfg: cfg,
		status: UpdateWatcherStatus{
			Enabled:         !cfg.DisableAutoUpdateCheck,
			IntervalSeconds: int64(cfg.Interval.Seconds()),
		},
	}
}

// Start launches the background check loop until ctx is cancelled or Stop is called.
func (w *UpdateWatcher) Start(ctx context.Context) {
	if w == nil || w.cfg.DisableAutoUpdateCheck {
		return
	}
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.started = true
	w.mu.Unlock()

	go func() {
		ticker := time.NewTicker(w.cfg.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				_, _ = w.CheckNow(runCtx)
			}
		}
	}()
}

// Stop stops the background check loop if running.
func (w *UpdateWatcher) Stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	cancel := w.cancel
	w.cancel = nil
	w.started = false
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// CheckNow executes a single update check and updates the cached status.
func (w *UpdateWatcher) CheckNow(ctx context.Context) (UpdateCheckResult, error) {
	w.mu.Lock()
	w.status.Checking = true
	w.mu.Unlock()

	res, err := CheckUpdate(ctx, w.cfg.CurrentVersion, w.cfg.Endpoint, w.cfg.Client)
	w.RecordResult(res, err)
	return res, err
}

// RecordResult stores an externally triggered check result into the watcher cache.
func (w *UpdateWatcher) RecordResult(res UpdateCheckResult, err error) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.status.Checking = false
	w.status.LastCheckedAt = time.Now().UTC().Format(time.RFC3339)
	if err != nil {
		w.status.LastError = err.Error()
		return
	}
	w.status.LastError = ""
	cp := res
	w.status.Result = &cp
}

// Status returns a snapshot of the cached watcher state without performing I/O.
func (w *UpdateWatcher) Status() UpdateWatcherStatus {
	if w == nil {
		return UpdateWatcherStatus{}
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	cp := w.status
	if w.status.Result != nil {
		resCopy := *w.status.Result
		cp.Result = &resCopy
	}
	return cp
}

// CompareSemver compares two dot-separated semantic versions (returns -1, 0, or +1).
func CompareSemver(a, b string) int {
	pa := parseSemverParts(a)
	pb := parseSemverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemverParts(v string) [3]int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		n, _ := strconv.Atoi(parts[i])
		out[i] = n
	}
	return out
}

// VerifySHA256 verifies data against an expected hex-encoded SHA-256 digest
// (optionally prefixed with "sha256:").
func VerifySHA256(data []byte, expectedHex string) error {
	expected := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(expectedHex), "sha256:")))
	if !isValidSHA256Hex(expected) {
		return errors.New("sha256_digest_invalid")
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) != 1 {
		return errors.New("sha256_mismatch")
	}
	return nil
}
