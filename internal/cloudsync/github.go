package cloudsync

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

const DefaultGitHubAPIBase = "https://api.github.com"

// GitHubBackend stores opaque encrypted .zmb archives in a GitHub repository
// using the GitHub Contents API (pure standard library HTTP).
type GitHubBackend struct {
	APIBase    string
	Owner      string
	Repo       string
	Branch     string
	PathPrefix string
	Token      string
	Client     *http.Client
}

func (g *GitHubBackend) contentURL(name string) (string, error) {
	if strings.TrimSpace(g.Owner) == "" || strings.TrimSpace(g.Repo) == "" ||
		strings.ContainsAny(g.Owner, "/\\?#%") || strings.ContainsAny(g.Repo, "/\\?#%") {
		return "", errors.New("sync_github_repo_invalid")
	}
	if strings.TrimSpace(g.Token) == "" {
		return "", errors.New("sync_github_token_required")
	}
	if name == "" || len(name) > 256 || strings.ContainsAny(name, "/\\\x00") || name == "." || name == ".." || !strings.HasSuffix(name, ".zmb") {
		return "", errors.New("sync_name_invalid")
	}
	apiBase := strings.TrimSpace(g.APIBase)
	if apiBase == "" {
		apiBase = DefaultGitHubAPIBase
	}
	u, err := url.Parse(apiBase)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("sync_endpoint_invalid")
	}
	cleanPrefix := strings.Trim(strings.TrimSpace(g.PathPrefix), "/")
	if strings.Contains(cleanPrefix, "..") || strings.ContainsAny(cleanPrefix, "\\\x00") {
		return "", errors.New("sync_path_invalid")
	}
	filePath := name
	if cleanPrefix != "" {
		filePath = cleanPrefix + "/" + name
	}
	u.Path = path.Join(u.Path, "repos", g.Owner, g.Repo, "contents", filePath)
	u.RawPath = ""
	if strings.TrimSpace(g.Branch) != "" {
		q := u.Query()
		q.Set("ref", strings.TrimSpace(g.Branch))
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

type githubContentResp struct {
	SHA      string `json:"sha"`
	Size     int64  `json:"size"`
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
}

func (g *GitHubBackend) getContent(ctx context.Context, name string) (githubContentResp, int, error) {
	endpoint, err := g.contentURL(name)
	if err != nil {
		return githubContentResp{}, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return githubContentResp{}, 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("User-Agent", "zamap-cloudsync")
	resp, err := client(g.Client).Do(req)
	if err != nil {
		return githubContentResp{}, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return githubContentResp{}, http.StatusNotFound, errors.New("sync_not_found")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return githubContentResp{}, resp.StatusCode, errors.New("sync_upstream_status")
	}
	// Base64 expands by ~4/3 plus JSON overhead.
	limit := int64(MaxArchiveBytes*2) + (1 << 20)
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return githubContentResp{}, resp.StatusCode, err
	}
	if int64(len(raw)) > limit {
		return githubContentResp{}, resp.StatusCode, errors.New("sync_archive_too_large")
	}
	var doc githubContentResp
	if err := json.Unmarshal(raw, &doc); err != nil {
		return githubContentResp{}, resp.StatusCode, errors.New("sync_response_invalid")
	}
	return doc, resp.StatusCode, nil
}

func (g *GitHubBackend) Push(ctx context.Context, name string, data []byte) error {
	if len(data) > MaxArchiveBytes {
		return errors.New("sync_archive_too_large")
	}
	endpoint, err := g.contentURL(name)
	if err != nil {
		return err
	}
	// Strip ?ref= for PUT body; branch goes in JSON payload.
	putURL, _ := url.Parse(endpoint)
	putURL.RawQuery = ""

	var existingSHA string
	if doc, status, err := g.getContent(ctx, name); err == nil {
		existingSHA = doc.SHA
	} else if status != http.StatusNotFound && status != 0 {
		return err
	}

	payload := map[string]any{
		"message": fmt.Sprintf("zamap: sync encrypted backup %s", name),
		"content": base64.StdEncoding.EncodeToString(data),
	}
	if strings.TrimSpace(g.Branch) != "" {
		payload["branch"] = strings.TrimSpace(g.Branch)
	}
	if existingSHA != "" {
		payload["sha"] = existingSHA
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("User-Agent", "zamap-cloudsync")
	resp, err := client(g.Client).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("sync_upstream_status")
	}
	return nil
}

func (g *GitHubBackend) Pull(ctx context.Context, name string) ([]byte, error) {
	doc, _, err := g.getContent(ctx, name)
	if err != nil {
		return nil, err
	}
	cleaned := strings.ReplaceAll(strings.ReplaceAll(doc.Content, "\n", ""), "\r", "")
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, errors.New("sync_response_invalid")
	}
	if len(decoded) > MaxArchiveBytes {
		return nil, errors.New("sync_archive_too_large")
	}
	return decoded, nil
}

func (g *GitHubBackend) Stat(ctx context.Context, name string) (Info, error) {
	doc, _, err := g.getContent(ctx, name)
	if err != nil {
		return Info{}, err
	}
	return Info{Size: doc.Size, ETag: doc.SHA}, nil
}
