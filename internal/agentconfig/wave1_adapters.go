package agentconfig

import (
	"path/filepath"
	"runtime"
	"strings"
)

func init() {
	adapters = append(adapters, wave1Adapters()...)
}

// wave1Adapters registers the 21 additional high-frequency AI-Agent adapters
// (bringing the built-in Wave 1 total to 25 agents across JSON, TOML, YAML,
// and .env configuration formats).
func wave1Adapters() []*adapter {
	return []*adapter{
		// --- YAML-based CLI agents ---
		{
			id: "goose", name: "Goose", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.config/goose/config.yaml；保留原有注释与键序"},
			paths:  func(env Env) []string { return xdgPaths(env, "goose", "config.yaml") },
			read:   readGoose,
			edit:   editGoose,
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "deepseek-harness", name: "DeepSeek Harness", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.dsh/config.yaml 的 model 与 provider.base_url"},
			paths:  func(env Env) []string { return homePaths(env, ".dsh", "config.yaml") },
			read:   readYAMLProviderAgent("provider"),
			edit:   editYAMLProviderAgent("provider", "/v1"),
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "hermes", name: "Hermes Agent", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.hermes/config.yaml 的 model 与 openai.base_url"},
			paths:  func(env Env) []string { return homePaths(env, ".hermes", "config.yaml") },
			read:   readYAMLProviderAgent("openai"),
			edit:   editYAMLProviderAgent("openai", "/v1"),
			verify: verifyBaseAndModel("/v1"),
		},

		// --- TOML-based CLI agents ---
		{
			id: "kimi-code", name: "Kimi Code", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.kimi/config.toml；保留注释与表结构"},
			paths:  func(env Env) []string { return homePaths(env, ".kimi", "config.toml") },
			read:   readKimiCode,
			edit:   editKimiCode,
			verify: verifyBaseAndModel("/v1"),
		},

		// --- .env-based CLI agents ---
		{
			id: "agy", name: "Antigravity CLI", protocol: "gemini", support: "full",
			notes:  []string{"写入 ~/.gemini/antigravity-cli/.env；保留原有环境变量与注释"},
			paths:  func(env Env) []string { return homePaths(env, ".gemini", "antigravity-cli", ".env") },
			read:   readAgyEnv,
			edit:   editAgyEnv,
			verify: verifyBaseAndModel(""),
		},

		// --- JSON-based CLI / Terminal agents ---
		{
			id: "cline", name: "Cline", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.cline/data/globalState.json 的 openAiBaseUrl 与 openAiModelId"},
			paths:  func(env Env) []string { return homePaths(env, ".cline", "data", "globalState.json") },
			read:   readJSONFields("openAiModelId", "openAiBaseUrl", "apiProvider"),
			edit:   editCline,
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "droid", name: "Droid", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.factory/config.json 的 custom_models 与 model"},
			paths:  func(env Env) []string { return homePaths(env, ".factory", "config.json") },
			read:   readJSONFields("model", "base_url", "provider"),
			edit:   editStandardOpenAIJSON("model", "base_url", "api_key", "provider", "zamap", "/v1"),
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "pi", name: "Pi", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.pi/agent/settings.json 的 defaultModel 与 providers.zamap"},
			paths:  func(env Env) []string { return homePaths(env, ".pi", "agent", "settings.json") },
			read:   readJSONFields("defaultModel", "providers.zamap.baseUrl", "defaultProvider"),
			edit:   editPiJSON,
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "oh-my-pi", name: "oh-my-pi", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.omp/agent/settings.json 的 defaultModel 与 providers.zamap"},
			paths:  func(env Env) []string { return homePaths(env, ".omp", "agent", "settings.json") },
			read:   readJSONFields("defaultModel", "providers.zamap.baseUrl", "defaultProvider"),
			edit:   editPiJSON,
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "qwen-code", name: "Qwen Code", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.qwen/settings.json 的 model 与 env.OPENAI_BASE_URL"},
			paths:  func(env Env) []string { return homePaths(env, ".qwen", "settings.json") },
			read:   readJSONFields("model", "env.OPENAI_BASE_URL", ""),
			edit:   editEnvBackedJSON("model", "env.OPENAI_BASE_URL", "env.OPENAI_API_KEY", "/v1"),
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "minimax-code", name: "MiniMax Code", protocol: "anthropic-messages", support: "full",
			notes:  []string{"写入 ~/.minimax/settings.json 的 env.ANTHROPIC_BASE_URL 与 env.ANTHROPIC_MODEL"},
			paths:  func(env Env) []string { return homePaths(env, ".minimax", "settings.json") },
			read:   readClaudeCode,
			edit:   editClaudeCode,
			verify: verifyClaudeCode,
		},
		{
			id: "cursor-cli", name: "Cursor CLI", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.cursor/cli-config.json 的 model 与 baseUrl"},
			paths:  func(env Env) []string { return homePaths(env, ".cursor", "cli-config.json") },
			read:   readJSONFields("model", "baseUrl", ""),
			edit:   editStandardOpenAIJSON("model", "baseUrl", "apiKey", "", "", "/v1"),
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "copilot-cli", name: "Copilot CLI", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.copilot/config.json 的 model 与 base_url"},
			paths:  func(env Env) []string { return homePaths(env, ".copilot", "config.json") },
			read:   readJSONFields("model", "base_url", ""),
			edit:   editStandardOpenAIJSON("model", "base_url", "api_key", "", "", "/v1"),
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "crush", name: "Crush", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.config/crush/crush.json 的 providers.zamap"},
			paths:  func(env Env) []string { return xdgPaths(env, "crush", "crush.json") },
			read:   readJSONFields("models.large.model", "providers.zamap.base_url", "models.large.provider"),
			edit:   editCrushJSON,
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "command-code", name: "Command Code", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.commandcode/config.json 的 model 与 base_url"},
			paths:  func(env Env) []string { return homePaths(env, ".commandcode", "config.json") },
			read:   readJSONFields("model", "base_url", ""),
			edit:   editStandardOpenAIJSON("model", "base_url", "api_key", "", "", "/v1"),
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "workbuddy", name: "WorkBuddy", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 ~/.workbuddy/config.json 的 model 与 base_url"},
			paths:  func(env Env) []string { return homePaths(env, ".workbuddy", "config.json") },
			read:   readJSONFields("model", "base_url", ""),
			edit:   editStandardOpenAIJSON("model", "base_url", "api_key", "", "", "/v1"),
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "codebuddy", name: "CodeBuddy", protocol: "anthropic-messages", support: "full",
			notes:  []string{"写入 ~/.codebuddy/settings.json 的 env.ANTHROPIC_BASE_URL 与 env.ANTHROPIC_MODEL"},
			paths:  func(env Env) []string { return homePaths(env, ".codebuddy", "settings.json") },
			read:   readClaudeCode,
			edit:   editClaudeCode,
			verify: verifyClaudeCode,
		},

		// --- IDE & Desktop JSON agents ---
		{
			id: "zed", name: "Zed", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 Zed settings.json 的 language_models.openai_compatible.zamap"},
			paths:  zedPaths,
			read:   readJSONFields("agent.default_model.model", "language_models.openai_compatible.zamap.api_url", "agent.default_model.provider"),
			edit:   editZedJSON,
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "vscode-chat", name: "VS Code Chat", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 VS Code User/settings.json 的 zamap OpenAI 兼容端点"},
			paths:  func(env Env) []string { return vscodePaths(env, "Code") },
			read:   readJSONFields("chat.languageModels.zamap.model", "chat.languageModels.zamap.url", ""),
			edit:   editVSCodeChatJSON,
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "vscodium-chat", name: "VSCodium Chat", protocol: "openai-chat", support: "full",
			notes:  []string{"写入 VSCodium User/settings.json 的 zamap OpenAI 兼容端点"},
			paths:  func(env Env) []string { return vscodePaths(env, "VSCodium") },
			read:   readJSONFields("chat.languageModels.zamap.model", "chat.languageModels.zamap.url", ""),
			edit:   editVSCodeChatJSON,
			verify: verifyBaseAndModel("/v1"),
		},
		{
			id: "claude-desktop", name: "Claude Desktop", protocol: "anthropic-messages", support: "full",
			notes:  []string{"写入 Claude Desktop claude_desktop_config.json 的 zamap 网关配置"},
			paths:  claudeDesktopPaths,
			read:   readJSONFields("zamap.model", "zamap.base_url", ""),
			edit:   editStandardOpenAIJSON("zamap.model", "zamap.base_url", "zamap.api_key", "", "", ""),
			verify: verifyBaseAndModel(""),
		},
	}
}

// --- Path helpers ---

func homePaths(env Env, parts ...string) []string {
	if env.Home == "" {
		return nil
	}
	elems := append([]string{env.Home}, parts...)
	return []string{filepath.Join(elems...)}
}

func xdgPaths(env Env, app, file string) []string {
	var out []string
	if env.Home != "" {
		out = append(out, filepath.Join(env.Home, ".config", app, file))
	}
	if env.AppData != "" {
		out = append(out, filepath.Join(env.AppData, app, file))
	}
	return out
}

func zedPaths(env Env) []string {
	var out []string
	if env.AppData != "" {
		out = append(out, filepath.Join(env.AppData, "Zed", "settings.json"))
	}
	if env.Home != "" {
		out = append(out, filepath.Join(env.Home, ".config", "zed", "settings.json"))
	}
	return out
}

func vscodePaths(env Env, variant string) []string {
	var out []string
	if env.AppData != "" {
		out = append(out, filepath.Join(env.AppData, variant, "User", "settings.json"))
	}
	if env.Home != "" {
		if runtime.GOOS == "darwin" {
			out = append(out, filepath.Join(env.Home, "Library", "Application Support", variant, "User", "settings.json"))
		}
		out = append(out, filepath.Join(env.Home, ".config", variant, "User", "settings.json"))
	}
	return out
}

func claudeDesktopPaths(env Env) []string {
	var out []string
	if env.AppData != "" {
		out = append(out, filepath.Join(env.AppData, "Claude", "claude_desktop_config.json"))
	}
	if env.Home != "" {
		out = append(out,
			filepath.Join(env.Home, "Library", "Application Support", "Claude", "claude_desktop_config.json"),
			filepath.Join(env.Home, ".config", "Claude", "claude_desktop_config.json"),
		)
	}
	return out
}

// --- Shared verification & JSON/YAML/TOML/.env editors ---

func verifyBaseAndModel(suffix string) func(Current, Target) bool {
	return func(cur Current, target Target) bool {
		return cur.Model == target.Model && sameEndpoint(cur.BaseURL, target.BaseURL+suffix)
	}
}

func readJSONFields(modelPath, baseURLPath, providerPath string) func([]byte) (Current, error) {
	return func(raw []byte) (Current, error) {
		cur := Current{
			Model:   jsonGet(raw, modelPath),
			BaseURL: jsonGet(raw, baseURLPath),
		}
		if providerPath != "" {
			cur.Provider = jsonGet(raw, providerPath)
		}
		return cur, nil
	}
}

func editStandardOpenAIJSON(modelPath, baseURLPath, apiKeyPath, providerPath, providerVal, urlSuffix string) func([]byte, Target) ([]byte, []string, error) {
	return func(raw []byte, target Target) ([]byte, []string, error) {
		out, err := prepareJSON(raw)
		if err != nil {
			return nil, nil, err
		}
		out, err = jsonSet(out, modelPath, target.Model)
		if err != nil {
			return nil, nil, err
		}
		out, err = jsonSet(out, baseURLPath, target.BaseURL+urlSuffix)
		if err != nil {
			return nil, nil, err
		}
		if providerPath != "" && providerVal != "" {
			out, err = jsonSet(out, providerPath, providerVal)
			if err != nil {
				return nil, nil, err
			}
		}
		var warnings []string
		if key := strings.TrimSpace(target.APIKey); key != "" && apiKeyPath != "" {
			out, err = jsonSet(out, apiKeyPath, key)
			if err != nil {
				return nil, nil, err
			}
		} else if apiKeyPath != "" {
			warnings = append(warnings, "未提供 API Key，沿用现有认证配置或环境变量。")
		}
		return prettyJSON(out), warnings, nil
	}
}

func editEnvBackedJSON(modelPath, baseURLPath, apiKeyPath, urlSuffix string) func([]byte, Target) ([]byte, []string, error) {
	return editStandardOpenAIJSON(modelPath, baseURLPath, apiKeyPath, "", "", urlSuffix)
}

func editCline(raw []byte, target Target) ([]byte, []string, error) {
	out, err := prepareJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	updates := []struct {
		path string
		val  any
	}{
		{"apiProvider", "openai"},
		{"openAiBaseUrl", target.BaseURL + "/v1"},
		{"openAiModelId", target.Model},
	}
	var warnings []string
	if key := strings.TrimSpace(target.APIKey); key != "" {
		updates = append(updates, struct {
			path string
			val  any
		}{"openAiApiKey", key})
	} else {
		warnings = append(warnings, "未提供 API Key，Cline 需配置 openAiApiKey 才能访问网关。")
	}
	for _, u := range updates {
		out, err = jsonSet(out, u.path, u.val)
		if err != nil {
			return nil, nil, err
		}
	}
	return prettyJSON(out), warnings, nil
}

func editPiJSON(raw []byte, target Target) ([]byte, []string, error) {
	out, err := prepareJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	updates := []struct {
		path string
		val  any
	}{
		{"defaultProvider", "zamap"},
		{"defaultModel", target.Model},
		{"providers.zamap.api", "openai-completions"},
		{"providers.zamap.baseUrl", target.BaseURL + "/v1"},
	}
	var warnings []string
	if key := strings.TrimSpace(target.APIKey); key != "" {
		updates = append(updates, struct {
			path string
			val  any
		}{"providers.zamap.apiKey", key})
	} else {
		warnings = append(warnings, "未提供 API Key，沿用环境变量或已有配置。")
	}
	for _, u := range updates {
		out, err = jsonSet(out, u.path, u.val)
		if err != nil {
			return nil, nil, err
		}
	}
	return prettyJSON(out), warnings, nil
}

func editCrushJSON(raw []byte, target Target) ([]byte, []string, error) {
	out, err := prepareJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	updates := []struct {
		path string
		val  any
	}{
		{"providers.zamap.type", "openai"},
		{"providers.zamap.base_url", target.BaseURL + "/v1"},
		{"models.large.provider", "zamap"},
		{"models.large.model", target.Model},
	}
	var warnings []string
	if key := strings.TrimSpace(target.APIKey); key != "" {
		updates = append(updates, struct {
			path string
			val  any
		}{"providers.zamap.api_key", key})
	} else {
		warnings = append(warnings, "未提供 API Key，请设置 ZAMAP_API_KEY 或传入客户端 Key。")
	}
	for _, u := range updates {
		out, err = jsonSet(out, u.path, u.val)
		if err != nil {
			return nil, nil, err
		}
	}
	return prettyJSON(out), warnings, nil
}

func editZedJSON(raw []byte, target Target) ([]byte, []string, error) {
	out, err := prepareJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	updates := []struct {
		path string
		val  any
	}{
		{"language_models.openai_compatible.zamap.api_url", target.BaseURL + "/v1"},
		{"agent.default_model.provider", "zamap"},
		{"agent.default_model.model", target.Model},
	}
	var warnings []string
	if key := strings.TrimSpace(target.APIKey); key != "" {
		updates = append(updates, struct {
			path string
			val  any
		}{"language_models.openai_compatible.zamap.api_key", key})
	} else {
		warnings = append(warnings, "未提供 API Key，请在 Zed 中填入 Zamap Client Key。")
	}
	for _, u := range updates {
		out, err = jsonSet(out, u.path, u.val)
		if err != nil {
			return nil, nil, err
		}
	}
	return prettyJSON(out), warnings, nil
}

func editVSCodeChatJSON(raw []byte, target Target) ([]byte, []string, error) {
	out, err := prepareJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	updates := []struct {
		path string
		val  any
	}{
		{"chat.languageModels.zamap.url", target.BaseURL + "/v1"},
		{"chat.languageModels.zamap.model", target.Model},
	}
	var warnings []string
	if key := strings.TrimSpace(target.APIKey); key != "" {
		updates = append(updates, struct {
			path string
			val  any
		}{"chat.languageModels.zamap.apiKey", key})
	}
	for _, u := range updates {
		out, err = jsonSet(out, u.path, u.val)
		if err != nil {
			return nil, nil, err
		}
	}
	return prettyJSON(out), warnings, nil
}

func readGoose(raw []byte) (Current, error) {
	return Current{
		Model:    yamlGetTopLevel(raw, "GOOSE_MODEL"),
		BaseURL:  yamlGetTopLevel(raw, "OPENAI_HOST"),
		Provider: yamlGetTopLevel(raw, "GOOSE_PROVIDER"),
	}, nil
}

func editGoose(raw []byte, target Target) ([]byte, []string, error) {
	out := yamlSetTopLevel(raw, "GOOSE_PROVIDER", "openai")
	out = yamlSetTopLevel(out, "GOOSE_MODEL", target.Model)
	out = yamlSetTopLevel(out, "OPENAI_HOST", target.BaseURL+"/v1")
	var warnings []string
	if key := strings.TrimSpace(target.APIKey); key != "" {
		out = yamlSetTopLevel(out, "OPENAI_API_KEY", key)
	} else {
		warnings = append(warnings, "未提供 API Key，请设置 OPENAI_API_KEY 环境变量。")
	}
	return out, warnings, nil
}

func readYAMLProviderAgent(section string) func([]byte) (Current, error) {
	return func(raw []byte) (Current, error) {
		return Current{
			Model:    yamlGetTopLevel(raw, "model"),
			BaseURL:  yamlGetNested(raw, section, "base_url"),
			Provider: section,
		}, nil
	}
}

func editYAMLProviderAgent(section, suffix string) func([]byte, Target) ([]byte, []string, error) {
	return func(raw []byte, target Target) ([]byte, []string, error) {
		out := yamlSetTopLevel(raw, "model", target.Model)
		out = yamlSetNested(out, section, "base_url", target.BaseURL+suffix)
		var warnings []string
		if key := strings.TrimSpace(target.APIKey); key != "" {
			out = yamlSetNested(out, section, "api_key", key)
		}
		return out, warnings, nil
	}
}

func readKimiCode(raw []byte) (Current, error) {
	return Current{
		Model:    tomlGetTopLevel(raw, "default_model"),
		BaseURL:  tomlGetSection(raw, "providers.zamap", "base_url"),
		Provider: "zamap",
	}, nil
}

func editKimiCode(raw []byte, target Target) ([]byte, []string, error) {
	out := tomlSetTopLevel(raw, "default_model", target.Model)
	out = tomlSetSection(out, "providers.zamap", "type", "openai_legacy")
	out = tomlSetSection(out, "providers.zamap", "base_url", target.BaseURL+"/v1")
	var warnings []string
	if key := strings.TrimSpace(target.APIKey); key != "" {
		out = tomlSetSection(out, "providers.zamap", "api_key", key)
	} else {
		warnings = append(warnings, "未提供 API Key，请设置 Kimi Code 的 providers.zamap.api_key。")
	}
	return out, warnings, nil
}

func readAgyEnv(raw []byte) (Current, error) {
	return Current{
		Model:   envGet(raw, "GEMINI_MODEL"),
		BaseURL: envGet(raw, "GOOGLE_GEMINI_BASE_URL"),
	}, nil
}

func editAgyEnv(raw []byte, target Target) ([]byte, []string, error) {
	out := envSet(raw, "GOOGLE_GEMINI_BASE_URL", target.BaseURL)
	out = envSet(out, "GEMINI_MODEL", target.Model)
	var warnings []string
	if key := strings.TrimSpace(target.APIKey); key != "" {
		out = envSet(out, "GEMINI_API_KEY", key)
	} else {
		warnings = append(warnings, "未提供 API Key，请在运行 agy 前设置 GEMINI_API_KEY。")
	}
	return out, warnings, nil
}
