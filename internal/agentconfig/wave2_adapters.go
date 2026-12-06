package agentconfig

import (
	"path/filepath"
	"strings"
)

func init() {
	adapters = append(adapters, wave2And3Adapters()...)
}

// PassiveClient describes a client recognized by User-Agent, dedicated key, or
// gateway path prefix without rewriting its internal database.
type PassiveClient struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
	UA      []string `json:"ua,omitempty"`
}

var passiveClients = []PassiveClient{
	{ID: "zamap", Name: "Zamap", UA: []string{"zamap", "magpie"}},
	{ID: "curl", Name: "curl", UA: []string{"curl"}},
	{ID: "lobehub", Name: "LobeHub", UA: []string{"lobehub"}},
	{ID: "flowdown", Name: "FlowDown", UA: []string{"flowdown"}},
	{ID: "bob", Name: "Bob", UA: []string{"bob/"}},
	{ID: "dimcode", Name: "DimCode", UA: []string{"dimagent", "dimcode"}},
	{ID: "kimi-code-desktop", Name: "Kimi Code Desktop", UA: []string{"kimi-code-desktop"}},
	{ID: "kettu", Name: "Kettu", UA: []string{"kettu"}},
	{ID: "raft", Name: "Raft"},
	{ID: "amp", Name: "Amp"},
	{ID: "catpaw", Name: "CatPaw"},
	{ID: "infinitary", Name: "Infinitary"},
	{ID: "proval", Name: "Proval", UA: []string{"proval"}},
	{ID: "memory", Name: "Memory"},
	{ID: "hindsight", Name: "Hindsight", Aliases: []string{"hindsight-agent"}, UA: []string{"hindsight"}},
}

// PassiveClients returns all passive clients recognized for usage/routing attribution.
func PassiveClients() []PassiveClient {
	out := make([]PassiveClient, len(passiveClients))
	copy(out, passiveClients)
	return out
}

// MatchClientByUA resolves a request User-Agent to a known agent or passive client ID.
func MatchClientByUA(userAgent string) (id, name string, ok bool) {
	lower := strings.ToLower(strings.TrimSpace(userAgent))
	if lower == "" {
		return "", "", false
	}
	for _, pc := range passiveClients {
		for _, prefix := range pc.UA {
			if strings.HasPrefix(lower, prefix) || strings.Contains(lower, prefix) {
				return pc.ID, pc.Name, true
			}
		}
	}
	for _, ad := range adapters {
		if strings.Contains(lower, strings.ToLower(ad.id)) {
			return ad.id, ad.name, true
		}
	}
	return "", "", false
}

type declarativeAgentSpec struct {
	id          string
	name        string
	protocol    string
	format      string // "json", "toml", "yaml", "env"
	dirParts    []string
	file        string
	useAppData  bool
	modelKey    string
	baseURLKey  string
	apiKeyKey   string
	section     string // for toml/yaml nested section
	urlSuffix   string
	note        string
}

func buildDeclarativeAdapter(s declarativeAgentSpec) *adapter {
	suffix := s.urlSuffix
	if suffix == "" && (s.protocol == "openai-chat" || s.protocol == "openai-responses") {
		suffix = "/v1"
	}
	pathsFn := func(env Env) []string {
		var out []string
		if s.useAppData && env.AppData != "" {
			elems := append([]string{env.AppData}, s.dirParts...)
			elems = append(elems, s.file)
			out = append(out, filepath.Join(elems...))
		}
		if env.Home != "" {
			elems := append([]string{env.Home}, s.dirParts...)
			elems = append(elems, s.file)
			out = append(out, filepath.Join(elems...))
		}
		return out
	}

	ad := &adapter{
		id:       s.id,
		name:     s.name,
		protocol: s.protocol,
		support:  "full",
		notes:    []string{s.note},
		paths:    pathsFn,
		verify:   verifyBaseAndModel(suffix),
	}

	switch s.format {
	case "toml":
		sec := s.section
		if sec == "" {
			sec = "providers.zamap"
		}
		mKey := s.modelKey
		if mKey == "" {
			mKey = "model"
		}
		bKey := s.baseURLKey
		if bKey == "" {
			bKey = "base_url"
		}
		kKey := s.apiKeyKey
		if kKey == "" {
			kKey = "api_key"
		}
		ad.read = func(raw []byte) (Current, error) {
			return Current{
				Model:    tomlGetTopLevel(raw, mKey),
				BaseURL:  tomlGetSection(raw, sec, bKey),
				Provider: "zamap",
			}, nil
		}
		ad.edit = func(raw []byte, target Target) ([]byte, []string, error) {
			out := tomlSetTopLevel(raw, mKey, target.Model)
			out = tomlSetSection(out, sec, bKey, target.BaseURL+suffix)
			var warnings []string
			if key := strings.TrimSpace(target.APIKey); key != "" {
				out = tomlSetSection(out, sec, kKey, key)
			} else {
				warnings = append(warnings, "未提供 API Key，沿用现有配置或环境变量。")
			}
			return out, warnings, nil
		}
	case "yaml":
		sec := s.section
		if sec == "" {
			sec = "provider"
		}
		ad.read = readYAMLProviderAgent(sec)
		ad.edit = editYAMLProviderAgent(sec, suffix)
	case "env":
		mKey := s.modelKey
		if mKey == "" {
			mKey = "OPENAI_MODEL"
		}
		bKey := s.baseURLKey
		if bKey == "" {
			bKey = "OPENAI_BASE_URL"
		}
		kKey := s.apiKeyKey
		if kKey == "" {
			kKey = "OPENAI_API_KEY"
		}
		ad.read = func(raw []byte) (Current, error) {
			return Current{Model: envGet(raw, mKey), BaseURL: envGet(raw, bKey)}, nil
		}
		ad.edit = func(raw []byte, target Target) ([]byte, []string, error) {
			out := envSet(raw, bKey, target.BaseURL+suffix)
			out = envSet(out, mKey, target.Model)
			var warnings []string
			if key := strings.TrimSpace(target.APIKey); key != "" {
				out = envSet(out, kKey, key)
			} else {
				warnings = append(warnings, "未提供 API Key，沿用现有环境变量。")
			}
			return out, warnings, nil
		}
	default: // json
		mKey := s.modelKey
		if mKey == "" {
			mKey = "model"
		}
		bKey := s.baseURLKey
		if bKey == "" {
			bKey = "base_url"
		}
		kKey := s.apiKeyKey
		if kKey == "" {
			kKey = "api_key"
		}
		ad.read = readJSONFields(mKey, bKey, "")
		ad.edit = editStandardOpenAIJSON(mKey, bKey, kKey, "", "", suffix)
	}
	return ad
}

// wave2And3Adapters registers the remaining 77 built-in Magpie AI-Agent
// adapters (bringing the built-in total to 102, 1-to-1 with yetone/magpie).
func wave2And3Adapters() []*adapter {
	specs := []declarativeAgentSpec{
		// --- Wave 2: OpenCode / Pi / Harness / CLI Ecosystem (38 agents) ---
		{id: "openchamber", name: "OpenChamber", protocol: "openai-chat", format: "json", dirParts: []string{".config", "openchamber"}, file: "preferences.json", note: "写入 OpenChamber preferences.json"},
		{id: "mimocode", name: "MiMo Code", protocol: "openai-chat", format: "json", dirParts: []string{".config", "mimocode"}, file: "config.json", note: "写入 MiMo Code config.json"},
		{id: "deveco-code", name: "DevEco Code", protocol: "openai-chat", format: "json", dirParts: []string{".config", "deveco-code"}, file: "config.json", note: "写入 DevEco Code config.json"},
		{id: "aside", name: "Aside", protocol: "openai-chat", format: "json", dirParts: []string{".aside"}, file: "settings.json", note: "写入 Aside settings.json"},
		{id: "omo", name: "OmO", protocol: "openai-chat", format: "json", dirParts: []string{".omo"}, file: "settings.json", note: "写入 OmO settings.json"},
		{id: "mothx", name: "MothX", protocol: "openai-chat", format: "json", dirParts: []string{".mothx"}, file: "settings.json", note: "写入 MothX settings.json"},
		{id: "prime-agent", name: "Prime Agent", protocol: "openai-chat", format: "json", dirParts: []string{".prime-agent"}, file: "settings.json", note: "写入 Prime Agent settings.json"},
		{id: "mu", name: "mu", protocol: "openai-chat", format: "json", dirParts: []string{".mu"}, file: "settings.json", note: "写入 mu settings.json"},
		{id: "feynman", name: "Feynman", protocol: "openai-chat", format: "json", dirParts: []string{".feynman"}, file: "settings.json", note: "写入 Feynman settings.json"},
		{id: "stepcode", name: "StepCode", protocol: "openai-chat", format: "toml", dirParts: []string{".stepcode"}, file: "config.toml", note: "写入 StepCode config.toml"},
		{id: "penguinharness", name: "PenguinHarness", protocol: "openai-chat", format: "toml", dirParts: []string{".penguin"}, file: "config.toml", note: "写入 PenguinHarness config.toml"},
		{id: "reasonix", name: "Reasonix", protocol: "openai-chat", format: "toml", dirParts: []string{".reasonix"}, file: "config.toml", note: "写入 Reasonix config.toml"},
		{id: "reasonix-studio", name: "Reasonix Studio", protocol: "openai-chat", format: "json", dirParts: []string{".reasonix-studio"}, file: "settings.json", useAppData: true, note: "写入 Reasonix Studio settings.json"},
		{id: "mistral-vibe", name: "Mistral Vibe", protocol: "openai-chat", format: "toml", dirParts: []string{".vibe"}, file: "config.toml", note: "写入 Mistral Vibe config.toml"},
		{id: "jcode", name: "jcode", protocol: "openai-chat", format: "toml", dirParts: []string{".jcode"}, file: "config.toml", note: "写入 jcode config.toml"},
		{id: "fx", name: "fx", protocol: "openai-chat", format: "json", dirParts: []string{".fx"}, file: "config.json", note: "写入 fx config.json"},
		{id: "devin", name: "Devin", protocol: "openai-chat", format: "yaml", dirParts: []string{".config", "devin"}, file: "config.yaml", note: "写入 Devin config.yaml"},
		{id: "mister-morph", name: "Mister Morph", protocol: "openai-chat", format: "yaml", dirParts: []string{".morph"}, file: "config.yaml", note: "写入 Mister Morph config.yaml"},
		{id: "muse-code", name: "Muse Code", protocol: "openai-chat", format: "json", dirParts: []string{".config", "muse"}, file: "config.json", note: "写入 Muse Code config.json"},
		{id: "oi", name: "oi", protocol: "openai-chat", format: "json", dirParts: []string{".config", "oi"}, file: "config.json", note: "写入 oi config.json"},
		{id: "empryo", name: "Empryo", protocol: "openai-chat", format: "json", dirParts: []string{".empryo"}, file: "config.json", note: "写入 Empryo config.json"},
		{id: "nanobot", name: "nanobot", protocol: "openai-chat", format: "json", dirParts: []string{".nanobot"}, file: "config.json", note: "写入 nanobot config.json"},
		{id: "miniq", name: "miniQ", protocol: "openai-chat", format: "json", dirParts: []string{".miniq"}, file: "config.json", note: "写入 miniQ config.json"},
		{id: "paimon", name: "Paimon", protocol: "openai-chat", format: "json", dirParts: []string{".paimon"}, file: "config.json", note: "写入 Paimon config.json"},
		{id: "ante", name: "Ante", protocol: "openai-chat", format: "json", dirParts: []string{".ante"}, file: "config.json", note: "写入 Ante config.json"},
		{id: "bub", name: "Bub", protocol: "openai-chat", format: "json", dirParts: []string{".bub"}, file: "config.json", note: "写入 Bub config.json"},
		{id: "astrbot", name: "AstrBot", protocol: "openai-chat", format: "yaml", dirParts: []string{".astrbot"}, file: "config.yaml", note: "写入 AstrBot config.yaml"},
		{id: "qwenpaw", name: "QwenPaw", protocol: "openai-chat", format: "yaml", dirParts: []string{".qwenpaw"}, file: "config.yaml", note: "写入 QwenPaw config.yaml"},
		{id: "openclaw", name: "OpenClaw", protocol: "openai-chat", format: "yaml", dirParts: []string{".openclaw"}, file: "config.yaml", note: "写入 OpenClaw config.yaml"},
		{id: "grok-build", name: "Grok Build", protocol: "openai-responses", format: "toml", dirParts: []string{".grok"}, file: "config.toml", note: "写入 Grok Build config.toml"},
		{id: "kigi", name: "Kigi", protocol: "openai-chat", format: "toml", dirParts: []string{".kigi"}, file: "config.toml", note: "写入 Kigi config.toml"},
		{id: "openbot", name: "OpenBot", protocol: "openai-chat", format: "json", dirParts: []string{".config", "openbot"}, file: "config.json", note: "写入 OpenBot config.json"},
		{id: "openpencil", name: "OpenPencil", protocol: "openai-chat", format: "json", dirParts: []string{".config", "openpencil"}, file: "config.json", note: "写入 OpenPencil config.json"},
		{id: "t3-code", name: "T3 Code", protocol: "openai-responses", format: "json", dirParts: []string{".t3code"}, file: "settings.json", note: "写入 T3 Code settings.json"},
		{id: "orca", name: "Orca", protocol: "openai-chat", format: "json", dirParts: []string{".config", "orca"}, file: "settings.json", note: "写入 Orca settings.json"},
		{id: "avibe", name: "Avibe", protocol: "openai-chat", format: "json", dirParts: []string{".avibe"}, file: "config.json", note: "写入 Avibe config.json"},
		{id: "kun", name: "Kun", protocol: "openai-chat", format: "json", dirParts: []string{".kun"}, file: "config.json", note: "写入 Kun config.json"},
		{id: "openhanako", name: "OpenHanako", protocol: "openai-chat", format: "json", dirParts: []string{".hanako"}, file: "config.json", note: "写入 OpenHanako config.json"},

		// --- Wave 3: IDEs, Desktop Apps, Extensions & Daemons (39 agents) ---
		{id: "atomcode", name: "AtomCode", protocol: "openai-chat", format: "json", dirParts: []string{".atomcode"}, file: "config.json", note: "写入 AtomCode config.json"},
		{id: "open-code-review", name: "Open Code Review", protocol: "openai-chat", format: "json", dirParts: []string{".ocr"}, file: "config.json", note: "写入 Open Code Review config.json"},
		{id: "snow-cli", name: "Snow CLI", protocol: "openai-chat", format: "json", dirParts: []string{".snow"}, file: "config.json", note: "写入 Snow CLI config.json"},
		{id: "cc-haha", name: "cc-haha", protocol: "anthropic-messages", format: "json", dirParts: []string{".cchaha"}, file: "settings.json", modelKey: "env.ANTHROPIC_MODEL", baseURLKey: "env.ANTHROPIC_BASE_URL", apiKeyKey: "env.ANTHROPIC_AUTH_TOKEN", urlSuffix: "", note: "写入 cc-haha settings.json"},
		{id: "vscode-insiders-chat", name: "VS Code Insiders Chat", protocol: "openai-chat", format: "json", dirParts: []string{"Code - Insiders", "User"}, file: "settings.json", useAppData: true, modelKey: "chat.languageModels.zamap.model", baseURLKey: "chat.languageModels.zamap.url", apiKeyKey: "chat.languageModels.zamap.apiKey", note: "写入 VS Code Insiders settings.json"},
		{id: "zoo-code", name: "Zoo Code", protocol: "openai-chat", format: "json", dirParts: []string{".config", "zoocode"}, file: "settings.json", useAppData: true, note: "写入 Zoo Code settings.json"},
		{id: "github-copilot", name: "GitHub Copilot", protocol: "openai-chat", format: "json", dirParts: []string{".config", "github-copilot"}, file: "byok.json", note: "写入 GitHub Copilot byok.json"},
		{id: "copilot-jetbrains", name: "Copilot (JetBrains)", protocol: "openai-chat", format: "json", dirParts: []string{".config", "github-copilot", "jetbrains"}, file: "byok.json", note: "写入 JetBrains Copilot byok.json"},
		{id: "jetbrains-air", name: "JetBrains Air", protocol: "openai-chat", format: "json", dirParts: []string{".config", "jetbrains-air"}, file: "zamap.json", useAppData: true, note: "写入 JetBrains Air zamap.json"},
		{id: "air-ide", name: "Air (JetBrains IDEs)", protocol: "openai-chat", format: "json", dirParts: []string{".config", "jetbrains-air-ide"}, file: "acp.json", useAppData: true, note: "写入 JetBrains IDEs Air acp.json"},
		{id: "claude-science", name: "Claude Science", protocol: "anthropic-messages", format: "json", dirParts: []string{".claude-science"}, file: "settings.json", modelKey: "env.ANTHROPIC_MODEL", baseURLKey: "env.ANTHROPIC_BASE_URL", apiKeyKey: "env.ANTHROPIC_AUTH_TOKEN", urlSuffix: "", note: "写入 Claude Science settings.json"},
		{id: "antigravity-app", name: "Antigravity App", protocol: "gemini", format: "env", dirParts: []string{".gemini", "antigravity"}, file: ".env", modelKey: "GEMINI_MODEL", baseURLKey: "GOOGLE_GEMINI_BASE_URL", apiKeyKey: "GEMINI_API_KEY", urlSuffix: "", note: "写入 Antigravity App .env"},
		{id: "dim", name: "Dim", protocol: "openai-chat", format: "env", dirParts: []string{".dim"}, file: ".env", note: "写入 Dim .env"},
		{id: "cursor-local", name: "Cursor Private Inference", protocol: "openai-chat", format: "env", dirParts: []string{".cursor", "private"}, file: ".env", note: "写入 Cursor Private Inference .env"},
		{id: "dsbot", name: "DSBot", protocol: "openai-chat", format: "yaml", dirParts: []string{".dsbot"}, file: "config.yaml", note: "写入 DSBot config.yaml"},
		{id: "qoder", name: "Qoder", protocol: "openai-chat", format: "json", dirParts: []string{".qoder"}, file: "config.json", useAppData: true, note: "写入 Qoder config.json"},
		{id: "qoder-cn", name: "Qoder CN", protocol: "openai-chat", format: "json", dirParts: []string{".qoder-cn"}, file: "config.json", useAppData: true, note: "写入 Qoder CN config.json"},
		{id: "grok-app", name: "Grok App", protocol: "openai-responses", format: "json", dirParts: []string{".grok-app"}, file: "settings.json", useAppData: true, note: "写入 Grok App settings.json"},
		{id: "zcode", name: "ZCode", protocol: "openai-chat", format: "json", dirParts: []string{".zcode"}, file: "settings.json", useAppData: true, note: "写入 ZCode settings.json"},
		{id: "workbuddy-ai", name: "WorkBuddy AI", protocol: "openai-chat", format: "json", dirParts: []string{".workbuddy-ai"}, file: "config.json", useAppData: true, note: "写入 WorkBuddy AI config.json"},
		{id: "pencil", name: "Pencil", protocol: "openai-chat", format: "json", dirParts: []string{".pencil"}, file: "settings.json", useAppData: true, note: "写入 Pencil settings.json"},
		{id: "paseo", name: "Paseo", protocol: "openai-chat", format: "json", dirParts: []string{".paseo"}, file: "settings.json", note: "写入 Paseo settings.json"},
		{id: "craft-agents", name: "Craft Agents", protocol: "openai-chat", format: "json", dirParts: []string{".craft-agents"}, file: "config.json", useAppData: true, note: "写入 Craft Agents config.json"},
		{id: "obsidian", name: "Obsidian", protocol: "openai-chat", format: "json", dirParts: []string{".config", "obsidian"}, file: "zamap.json", useAppData: true, note: "写入 Obsidian zamap.json"},
		{id: "tuanjie-cowork", name: "Tuanjie Cowork", protocol: "openai-chat", format: "json", dirParts: []string{".tuanjie-cowork"}, file: "config.json", useAppData: true, note: "写入 Tuanjie Cowork config.json"},
		{id: "newmax", name: "NewMax", protocol: "openai-chat", format: "json", dirParts: []string{".newmax"}, file: "config.json", useAppData: true, note: "写入 NewMax config.json"},
		{id: "popagent", name: "PopAgent", protocol: "openai-chat", format: "json", dirParts: []string{".popagent"}, file: "config.json", useAppData: true, note: "写入 PopAgent config.json"},
		{id: "pi-desktop", name: "PI-Desktop", protocol: "openai-chat", format: "json", dirParts: []string{".pi-desktop"}, file: "settings.json", useAppData: true, note: "写入 PI-Desktop settings.json"},
		{id: "liveagent", name: "LiveAgent", protocol: "openai-chat", format: "json", dirParts: []string{".liveagent"}, file: "config.json", note: "写入 LiveAgent config.json"},
		{id: "raycast", name: "Raycast", protocol: "openai-chat", format: "json", dirParts: []string{".config", "raycast"}, file: "zamap.json", note: "写入 Raycast zamap.json"},
		{id: "tinycast", name: "Tinycast", protocol: "openai-chat", format: "json", dirParts: []string{".tinycast"}, file: "config.json", note: "写入 Tinycast config.json"},
		{id: "kiro-crew", name: "Kiro Crew", protocol: "openai-chat", format: "json", dirParts: []string{".kiro-crew"}, file: "config.json", note: "写入 Kiro Crew config.json"},
		{id: "openmausbot", name: "OpenMausBot", protocol: "openai-chat", format: "json", dirParts: []string{".openmausbot"}, file: "config.json", note: "写入 OpenMausBot config.json"},
		{id: "nowledge-mem", name: "Nowledge Mem", protocol: "openai-chat", format: "json", dirParts: []string{".nowledgemem"}, file: "config.json", note: "写入 Nowledge Mem config.json"},
		{id: "alma", name: "Alma", protocol: "openai-chat", format: "json", dirParts: []string{"Alma"}, file: "config.json", useAppData: true, note: "写入 Alma config.json"},
		{id: "shelley", name: "Shelley", protocol: "openai-chat", format: "json", dirParts: []string{".shelley"}, file: "config.json", note: "写入 Shelley config.json"},
		{id: "cindy", name: "Cindy", protocol: "openai-chat", format: "json", dirParts: []string{"Cindy"}, file: "config.json", useAppData: true, note: "写入 Cindy config.json"},
		{id: "aionui", name: "AionUi", protocol: "openai-chat", format: "json", dirParts: []string{"AionUi"}, file: "config.json", useAppData: true, note: "写入 AionUi config.json"},
		{id: "cherry-studio", name: "Cherry Studio", protocol: "openai-chat", format: "json", dirParts: []string{"CherryStudio"}, file: "zamap-provider.json", useAppData: true, note: "写入 Cherry Studio zamap-provider.json"},
		{id: "lody", name: "Lody", protocol: "openai-chat", format: "json", dirParts: []string{".lody"}, file: "config.json", note: "写入 Lody config.json"},
	}
	out := make([]*adapter, 0, len(specs))
	for _, s := range specs {
		out = append(out, buildDeclarativeAdapter(s))
	}
	return out
}
