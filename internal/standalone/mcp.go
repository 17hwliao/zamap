package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"agentmesh/internal/identity"
	"agentmesh/internal/mediamcp"
	"agentmesh/internal/memory"
	"agentmesh/internal/searchmcp"
)

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func toolDefinitions() []toolDefinition {
	makeTool := func(name, desc string, fields map[string]string, required ...string) toolDefinition {
		if required == nil {
			required = []string{}
		}
		props := map[string]any{}
		for k, v := range fields {
			props[k] = map[string]string{"type": v}
		}
		return toolDefinition{name, desc, map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}}
	}
	return []toolDefinition{
		makeTool("web_search", "Search configured web sources", map[string]string{"query": "string"}, "query"),
		makeTool("web_fetch", "Fetch a public HTTP(S) page (1 MiB limit)", map[string]string{"url": "string"}, "url"),
		makeTool("generate_image", "Generate an image through a configured model", map[string]string{"model": "string", "prompt": "string", "size": "string", "n": "integer", "response_format": "string"}, "model", "prompt"),
		makeTool("generate_video", "Generate a video through a configured model", map[string]string{"model": "string", "prompt": "string", "duration": "integer", "aspect_ratio": "string", "resolution": "string"}, "model", "prompt"),
		makeTool("memory_save", "Save or update shared local memory", map[string]string{"id": "string", "project": "string", "agent": "string", "content": "string", "tags": "array"}, "content"),
		makeTool("memory_search", "Search shared local memory", map[string]string{"query": "string", "project": "string", "agent": "string", "limit": "integer"}),
		makeTool("memory_delete", "Delete shared local memory by ID", map[string]string{"id": "string"}, "id"),
	}
}
func decodeArgs(raw json.RawMessage, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if e := d.Decode(out); e != nil {
		return errors.New("tool_arguments_invalid")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return errors.New("tool_arguments_invalid")
	}
	return nil
}
func (a *App) callTool(ctx context.Context, name string, raw json.RawMessage) (any, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	if raw[0] != '{' {
		return nil, errors.New("tool_arguments_invalid")
	}
	switch name {
	case "web_search":
		var in struct {
			Query string `json:"query"`
		}
		if e := decodeArgs(raw, &in); e != nil {
			return nil, e
		}
		a.toolsMu.Lock()
		engine := a.search
		a.toolsMu.Unlock()
		if engine == nil {
			return nil, errors.New("search_sources_unavailable")
		}
		return engine.Search(ctx, in.Query)
	case "web_fetch":
		var in struct {
			URL string `json:"url"`
		}
		if e := decodeArgs(raw, &in); e != nil {
			return nil, e
		}
		return (&searchmcp.Fetcher{}).Fetch(ctx, in.URL)
	case "generate_image":
		var in mediamcp.Request
		if e := decodeArgs(raw, &in); e != nil {
			return nil, e
		}
		snap := a.manager.Snapshot()
		if snap == nil {
			return nil, errors.New("image_model_unavailable")
		}
		model, ok := snap.Models[in.Model]
		if !ok || !model.Catalog.Enabled || !model.Provider.Catalog.Enabled {
			return nil, errors.New("image_model_unavailable")
		}
		if p, exists := identity.FromContext(ctx); exists {
			key := snap.KeyByID[p.ID]
			if !modelAllowed(key, in.Model) {
				return nil, errors.New("model_forbidden")
			}
		}
		if model.Provider.Catalog.Kind != "openai_compatible" && model.Provider.Catalog.Kind != "lmstudio" {
			return nil, errors.New("image_provider_incompatible")
		}
		p, key, e := a.manager.providerMaterial(ctx, model.Catalog.ProviderID)
		if e != nil {
			return nil, e
		}
		in.Model = model.Catalog.UpstreamID
		return (mediamcp.Generator{Endpoint: p.BaseURL, APIKey: key}).Generate(ctx, in)
	case "generate_video":
		var in mediamcp.VideoRequest
		if e := decodeArgs(raw, &in); e != nil {
			return nil, e
		}
		snap := a.manager.Snapshot()
		if snap == nil {
			return nil, errors.New("video_model_unavailable")
		}
		model, ok := snap.Models[in.Model]
		if !ok || !model.Catalog.Enabled || !model.Provider.Catalog.Enabled {
			return nil, errors.New("video_model_unavailable")
		}
		if p, exists := identity.FromContext(ctx); exists {
			key := snap.KeyByID[p.ID]
			if !modelAllowed(key, in.Model) {
				return nil, errors.New("model_forbidden")
			}
		}
		if model.Provider.Catalog.Kind != "openai_compatible" && model.Provider.Catalog.Kind != "lmstudio" {
			return nil, errors.New("video_provider_incompatible")
		}
		p, key, e := a.manager.providerMaterial(ctx, model.Catalog.ProviderID)
		if e != nil {
			return nil, e
		}
		in.Model = model.Catalog.UpstreamID
		return (mediamcp.Generator{Endpoint: p.BaseURL, APIKey: key}).GenerateVideo(ctx, in)
	case "memory_save":
		var in struct {
			ID      string   `json:"id"`
			Project string   `json:"project"`
			Agent   string   `json:"agent"`
			Content string   `json:"content"`
			Tags    []string `json:"tags"`
		}
		if e := decodeArgs(raw, &in); e != nil {
			return nil, e
		}
		return a.memories.Save(ctx, memory.Memory{ID: in.ID, Project: in.Project, Agent: in.Agent, Content: in.Content, Tags: in.Tags})
	case "memory_search":
		var in struct {
			Query   string `json:"query"`
			Project string `json:"project"`
			Agent   string `json:"agent"`
			Limit   int    `json:"limit"`
		}
		if e := decodeArgs(raw, &in); e != nil {
			return nil, e
		}
		return a.memories.Search(ctx, memory.Filter{Query: in.Query, Project: in.Project, Agent: in.Agent, Limit: in.Limit})
	case "memory_delete":
		var in struct {
			ID string `json:"id"`
		}
		if e := decodeArgs(raw, &in); e != nil {
			return nil, e
		}
		if in.ID == "" {
			return nil, errors.New("tool_arguments_invalid")
		}
		e := a.memories.Delete(ctx, in.ID)
		return map[string]bool{"deleted": e == nil}, e
	default:
		return nil, errors.New("tool_not_found")
	}
}
func (a *App) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method_not_allowed")
		return
	}
	var in struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	id := json.RawMessage("null")
	fail := func(code int, msg string) {
		writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
	}
	if e != nil || len(raw) > 1<<20 || !json.Valid(raw) {
		fail(-32700, "Parse error")
		return
	}
	if json.Unmarshal(raw, &in) != nil || in.JSONRPC != "2.0" || in.Method == "" {
		fail(-32600, "Invalid Request")
		return
	}
	if len(in.ID) > 0 {
		var v any
		if json.Unmarshal(in.ID, &v) != nil {
			fail(-32600, "Invalid Request")
			return
		}
		switch v.(type) {
		case string, float64, nil:
			id = in.ID
		default:
			fail(-32600, "Invalid Request")
			return
		}
	}
	// Notifications must not execute tools or generate a JSON-RPC response.
	if len(in.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var result any
	switch in.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]string{"name": "zamap", "version": "0.1.0"}, "capabilities": map[string]any{"tools": map[string]any{}}}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		defs := toolDefinitions()
		for i := range defs {
			if defs[i].Name == "memory_save" {
				props := defs[i].InputSchema["properties"].(map[string]any)
				props["tags"] = map[string]any{"type": "array", "items": map[string]string{"type": "string"}}
			}
		}
		result = map[string]any{"tools": defs}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if decodeArgs(in.Params, &p) != nil || p.Name == "" {
			fail(-32602, "Invalid params")
			return
		}
		value, err := a.callTool(r.Context(), p.Name, p.Arguments)
		text := ""
		if err != nil {
			text = toolError(err)
		} else {
			encoded, _ := json.Marshal(value)
			text = string(encoded)
		}
		result = map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}, "isError": err != nil}
	default:
		fail(-32601, "Method not found")
		return
	}
	writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}
func toolError(e error) string {
	if errors.Is(e, searchmcp.ErrForbidden) {
		return "fetch_url_forbidden"
	}
	s := e.Error()
	if !strings.ContainsAny(s, " /:\n\r") && len(s) < 100 {
		return s
	}
	return "tool_execution_failed"
}
