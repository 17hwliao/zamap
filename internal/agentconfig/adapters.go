package agentconfig

import (
	"path/filepath"
	"strings"
)

var adapters = []*adapter{
	{
		id: "opencode", name: "OpenCode", protocol: "openai-chat", support: "full",
		notes:  []string{"写入 opencode.json；API Key 以明文保存在本机配置中", "使用 OpenAI Chat Completions 端点"},
		paths:  openCodePaths,
		read:   readOpenCode,
		edit:   editOpenCode,
		verify: verifyOpenCode,
	},
	{
		id: "claude-code", name: "Claude Code", protocol: "anthropic-messages", support: "full",
		notes:  []string{"写入 ~/.claude/settings.json 的 env 字段", "使用 Anthropic Messages 端点；输出上限固定为 4096"},
		paths:  claudeCodePaths,
		read:   readClaudeCode,
		edit:   editClaudeCode,
		verify: verifyClaudeCode,
	},
	{
		id: "codex", name: "Codex", protocol: "openai-responses", support: "full",
		notes:  []string{"写入 config.toml（wire_api = \"responses\"）与同目录 agentmesh-models.json", "支持模型热切换、思考强度（model_reasoning_effort）与多模态输入"},
		paths:  codexPaths,
		read:   readCodex,
		edit:   editCodex,
		verify: verifyCodex,
	},
	{
		id: "gemini-cli", name: "Gemini CLI", protocol: "gemini", support: "full",
		notes:  []string{"写入 ~/.gemini/settings.json 的 model.name 与 env.GOOGLE_GEMINI_BASE_URL", "使用 Gemini 原生 /v1beta/models 端点"},
		paths:  geminiPaths,
		read:   readGemini,
		edit:   editGemini,
		verify: verifyGemini,
	},
}

func openCodePaths(env Env) []string {
	var out []string
	if env.Home != "" {
		out = append(out,
			filepath.Join(env.Home, ".config", "opencode", "opencode.json"),
			filepath.Join(env.Home, ".config", "opencode", "opencode.jsonc"),
		)
	}
	for _, dir := range []string{env.AppData, env.LocalAppData} {
		if dir != "" {
			out = append(out,
				filepath.Join(dir, "opencode", "opencode.json"),
				filepath.Join(dir, "opencode", "opencode.jsonc"),
			)
		}
	}
	return out
}

func claudeCodePaths(env Env) []string {
	if env.Home == "" {
		return nil
	}
	return []string{filepath.Join(env.Home, ".claude", "settings.json")}
}

func codexPaths(env Env) []string {
	if strings.TrimSpace(env.CodexHome) != "" {
		return []string{filepath.Join(strings.TrimSpace(env.CodexHome), "config.toml")}
	}
	if env.Home == "" {
		return nil
	}
	return []string{filepath.Join(env.Home, ".codex", "config.toml")}
}

func geminiPaths(env Env) []string {
	if env.Home == "" {
		return nil
	}
	return []string{filepath.Join(env.Home, ".gemini", "settings.json")}
}

func readOpenCode(raw []byte) (Current, error) {
	if hasJSONComments(raw) {
		return Current{Model: jsonGet(raw, "model"), BaseURL: jsonGet(raw, "provider.agentmesh.options.baseURL")}, nil
	}
	current := Current{
		Model:   jsonGet(raw, "model"),
		BaseURL: jsonGet(raw, "provider.agentmesh.options.baseURL"),
	}
	if jsonGet(raw, "provider.agentmesh") != "" {
		current.Provider = "agentmesh"
	}
	return current, nil
}

func editOpenCode(raw []byte, target Target) ([]byte, []string, error) {
	out, err := prepareJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		out, err = jsonSet(out, "$schema", "https://opencode.ai/config.json")
		if err != nil {
			return nil, nil, err
		}
	}
	publicModel := "agentmesh/" + target.Model
	updates := []struct {
		path  string
		value any
	}{
		{"model", publicModel},
		{"small_model", publicModel},
		{"provider.agentmesh.npm", "@ai-sdk/openai-compatible"},
		{"provider.agentmesh.name", "AgentMesh"},
		{"provider.agentmesh.options.baseURL", target.BaseURL + "/v1"},
	}
	for _, update := range updates {
		out, err = jsonSet(out, update.path, update.value)
		if err != nil {
			return nil, nil, err
		}
	}
	apiKey := strings.TrimSpace(target.APIKey)
	if apiKey == "" {
		apiKey = jsonGet(raw, "provider.agentmesh.options.apiKey")
	}
	if apiKey == "" {
		apiKey = "{env:AGENTMESH_API_KEY}"
	}
	out, err = jsonSet(out, "provider.agentmesh.options.apiKey", apiKey)
	if err != nil {
		return nil, nil, err
	}
	out, err = jsonSetEscaped(out, "provider.agentmesh.models."+escapeJSONPath(target.Model)+".name", "AgentMesh "+target.Model)
	if err != nil {
		return nil, nil, err
	}
	out, err = jsonAppendString(out, "enabled_providers", "agentmesh")
	if err != nil {
		return nil, nil, err
	}
	var warnings []string
	if strings.TrimSpace(target.APIKey) == "" {
		warnings = append(warnings, "未提供 API Key，配置中使用 {env:AGENTMESH_API_KEY}；启动 OpenCode 前需要设置该环境变量。")
	}
	return prettyJSON(out), warnings, nil
}

func verifyOpenCode(current Current, target Target) bool {
	return current.Model == "agentmesh/"+target.Model && sameEndpoint(current.BaseURL, target.BaseURL+"/v1")
}

func readClaudeCode(raw []byte) (Current, error) {
	current := Current{
		Model:   jsonGet(raw, "env.ANTHROPIC_MODEL"),
		BaseURL: jsonGet(raw, "env.ANTHROPIC_BASE_URL"),
	}
	if current.Model == "" {
		current.Model = jsonGet(raw, "model")
	}
	return current, nil
}

func editClaudeCode(raw []byte, target Target) ([]byte, []string, error) {
	out, err := prepareJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	updates := []struct {
		path  string
		value string
	}{
		{"env.ANTHROPIC_BASE_URL", target.BaseURL},
		{"env.ANTHROPIC_MODEL", target.Model},
		{"env.ANTHROPIC_DEFAULT_HAIKU_MODEL", target.Model},
		{"env.ANTHROPIC_DEFAULT_SONNET_MODEL", target.Model},
		{"env.ANTHROPIC_DEFAULT_OPUS_MODEL", target.Model},
		{"env.CLAUDE_CODE_MAX_OUTPUT_TOKENS", "4096"},
		{"env.MAX_THINKING_TOKENS", "0"},
		{"env.CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1"},
	}
	if key := strings.TrimSpace(target.APIKey); key != "" {
		updates = append(updates, struct {
			path  string
			value string
		}{"env.ANTHROPIC_AUTH_TOKEN", key})
	}
	for _, update := range updates {
		out, err = jsonSet(out, update.path, update.value)
		if err != nil {
			return nil, nil, err
		}
	}
	var warnings []string
	if strings.TrimSpace(target.APIKey) == "" {
		warnings = append(warnings, "未提供 API Key，沿用配置中已有的认证变量；如果没有，Claude Code 会返回 401。")
	}
	if jsonGet(out, "env.ANTHROPIC_API_KEY") != "" {
		warnings = append(warnings, "配置中同时存在 ANTHROPIC_API_KEY；本网关会同时接受 x-api-key 和 Bearer，但建议只保留一种。")
	}
	return prettyJSON(out), warnings, nil
}

func verifyClaudeCode(current Current, target Target) bool {
	return current.Model == target.Model && sameEndpoint(current.BaseURL, target.BaseURL)
}

func readCodex(raw []byte) (Current, error) {
	provider := tomlGetTopLevel(raw, "model_provider")
	base := ""
	if provider != "" {
		base = tomlGetSection(raw, "model_providers."+provider, "base_url")
	}
	if base == "" {
		base = tomlGetSection(raw, "model_providers.agentmesh", "base_url")
	}
	return Current{
		Model:           tomlGetTopLevel(raw, "model"),
		BaseURL:         base,
		Provider:        provider,
		ReasoningEffort: tomlGetTopLevel(raw, "model_reasoning_effort"),
	}, nil
}

func editCodex(raw []byte, target Target) ([]byte, []string, error) {
	catalogPath := "agentmesh-models.json"
	if strings.TrimSpace(target.configPath) != "" {
		catalogPath = filepath.Join(filepath.Dir(target.configPath), "agentmesh-models.json")
	}
	out := tomlSetTopLevel(raw, "model", target.Model)
	if effort := strings.TrimSpace(target.ReasoningEffort); effort != "" {
		out = tomlSetTopLevel(out, "model_reasoning_effort", effort)
	}
	out = tomlSetTopLevel(out, "model_provider", "agentmesh")
	out = tomlSetTopLevel(out, "model_catalog_json", catalogPath)
	out = tomlSetSection(out, "model_providers.agentmesh", "name", "AgentMesh")
	out = tomlSetSection(out, "model_providers.agentmesh", "base_url", target.BaseURL+"/v1")
	out = tomlSetSection(out, "model_providers.agentmesh", "wire_api", "responses")

	var warnings []string
	if key := strings.TrimSpace(target.APIKey); key != "" {
		out = tomlDeleteSectionKey(out, "model_providers.agentmesh", "env_key")
		out = tomlSetSection(out, "model_providers.agentmesh", "experimental_bearer_token", key)
	} else if tomlGetSection(out, "model_providers.agentmesh", "experimental_bearer_token") == "" {
		out = tomlSetSection(out, "model_providers.agentmesh", "env_key", "AGENTMESH_API_KEY")
		warnings = append(warnings, "未传入 Client Key，已写入 env_key = \"AGENTMESH_API_KEY\"；传入 Key 时将直接写入 experimental_bearer_token。")
	}
	return out, warnings, nil
}

func verifyCodex(current Current, target Target) bool {
	return current.Model == target.Model &&
		current.Provider == "agentmesh" &&
		sameEndpoint(current.BaseURL, target.BaseURL+"/v1") &&
		(target.ReasoningEffort == "" || current.ReasoningEffort == target.ReasoningEffort)
}

func readGemini(raw []byte) (Current, error) {
	current := Current{
		Model:   jsonGet(raw, "model.name"),
		BaseURL: jsonGet(raw, "env.GOOGLE_GEMINI_BASE_URL"),
	}
	if current.BaseURL == "" {
		current.BaseURL = jsonGet(raw, "base_url")
	}
	if current.Model == "" {
		current.Model = jsonGet(raw, "model")
	}
	return current, nil
}

func editGemini(raw []byte, target Target) ([]byte, []string, error) {
	out, err := prepareJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	updates := []struct {
		path  string
		value any
	}{
		{"model.name", target.Model},
		{"env.GOOGLE_GEMINI_BASE_URL", target.BaseURL},
		{"security.auth.selectedType", "gemini-api-key"},
	}
	var warnings []string
	if key := strings.TrimSpace(target.APIKey); key != "" {
		updates = append(updates, struct {
			path  string
			value any
		}{"env.GEMINI_API_KEY", key})
	} else {
		warnings = append(warnings, "未提供 API Key，请在运行 Gemini CLI 前设置 GEMINI_API_KEY 环境变量。")
	}
	for _, u := range updates {
		out, err = jsonSet(out, u.path, u.value)
		if err != nil {
			return nil, nil, err
		}
	}
	return prettyJSON(out), warnings, nil
}

func verifyGemini(current Current, target Target) bool {
	return current.Model == target.Model && sameEndpoint(current.BaseURL, target.BaseURL)
}

func sameEndpoint(a, b string) bool {
	left, err := normalizeBaseURL(a)
	if err != nil {
		return false
	}
	right, err := normalizeBaseURL(b)
	if err != nil {
		return false
	}
	return strings.EqualFold(left, right)
}
