package platform

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultReleaseEndpoint = "https://api.github.com/repos/17hwliao/zamap/releases/latest"
	CurrentVersion         = "0.1.0"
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

// CheckUpdate queries a GitHub Releases API endpoint and compares semantic versions.
func CheckUpdate(ctx context.Context, currentVersion, endpoint string, client *http.Client) (UpdateCheckResult, error) {
	if strings.TrimSpace(currentVersion) == "" {
		currentVersion = CurrentVersion
	}
	if strings.TrimSpace(endpoint) == "" {
		endpoint = DefaultReleaseEndpoint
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
	if len(expected) != 64 {
		return errors.New("sha256_digest_invalid")
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) != 1 {
		return errors.New("sha256_mismatch")
	}
	return nil
}
