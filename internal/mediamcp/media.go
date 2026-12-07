package mediamcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Generator struct {
	Endpoint, APIKey string
	Client           *http.Client
}
type Request struct {
	Model          string `json:"model"`
	Prompt         string `json:"prompt"`
	Size           string `json:"size,omitempty"`
	N              int    `json:"n,omitempty"`
	ResponseFormat string `json:"response_format,omitempty"`
}
type Image struct {
	URL           string `json:"url,omitempty"`
	Base64        string `json:"b64_json,omitempty"`
	RevisedPrompt string `json:"revised_prompt,omitempty"`
}

type VideoRequest struct {
	Model       string `json:"model"`
	Prompt      string `json:"prompt"`
	Duration    int    `json:"duration,omitempty"`
	AspectRatio string `json:"aspect_ratio,omitempty"`
	Resolution  string `json:"resolution,omitempty"`
}

type Video struct {
	ID            string `json:"id,omitempty"`
	Status        string `json:"status,omitempty"`
	URL           string `json:"url,omitempty"`
	RevisedPrompt string `json:"revised_prompt,omitempty"`
}

func (g Generator) Generate(ctx context.Context, in Request) ([]Image, error) {
	if strings.TrimSpace(in.Prompt) == "" || len(in.Prompt) > 32768 || in.Model == "" || in.N < 0 || in.N > 4 {
		return nil, errors.New("image_arguments_invalid")
	}
	if in.N == 0 {
		in.N = 1
	}
	u, e := url.Parse(g.Endpoint)
	if e != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("image_endpoint_invalid")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/images/generations"
	b, e := json.Marshal(in)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(b))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/json")
	if g.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+g.APIKey)
	}
	c := g.Client
	if c == nil {
		c = &http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, e := c.Do(req)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New("image_upstream_status")
	}
	b, e = io.ReadAll(io.LimitReader(resp.Body, (24<<20)+1))
	if e != nil || len(b) > 24<<20 {
		return nil, errors.New("image_response_too_large")
	}
	var out struct {
		Data []Image `json:"data"`
	}
	if json.Unmarshal(b, &out) != nil || len(out.Data) == 0 {
		return nil, errors.New("image_response_invalid")
	}
	return out.Data, nil
}

func (g Generator) GenerateVideo(ctx context.Context, in VideoRequest) ([]Video, error) {
	if strings.TrimSpace(in.Prompt) == "" || len(in.Prompt) > 32768 || strings.TrimSpace(in.Model) == "" || in.Duration < 0 || in.Duration > 120 {
		return nil, errors.New("video_arguments_invalid")
	}
	u, e := url.Parse(g.Endpoint)
	if e != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("video_endpoint_invalid")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/videos/generations"
	b, e := json.Marshal(in)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(b))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/json")
	if g.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+g.APIKey)
	}
	c := g.Client
	if c == nil {
		c = &http.Client{Timeout: 120 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, e := c.Do(req)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New("video_upstream_status")
	}
	b, e = io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if e != nil || len(b) > 4<<20 {
		return nil, errors.New("video_response_too_large")
	}
	var listOut struct {
		Data []Video `json:"data"`
	}
	if json.Unmarshal(b, &listOut) == nil && len(listOut.Data) > 0 {
		return listOut.Data, nil
	}
	var single Video
	if json.Unmarshal(b, &single) == nil && (single.URL != "" || single.ID != "") {
		return []Video{single}, nil
	}
	return nil, errors.New("video_response_invalid")
}
