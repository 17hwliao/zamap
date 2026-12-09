// Package presets provides Magpie-compatible built-in provider presets (40+
// vendors, coding plans, relays, and local model servers) and multi-source
// provider configuration importers.
package presets

import (
	"sort"
	"strings"

	"agentmesh/internal/catalog"
)

// Preset describes a well-known AI model provider with pre-populated defaults.
type Preset struct {
	Slug          string   `json:"slug"`
	Name          string   `json:"name"`
	Category      string   `json:"category"` // vendor, coding_plan, aggregator, cloud, local
	BaseURL       string   `json:"base_url"`
	Kind          string   `json:"kind"`
	AuthType      string   `json:"auth_type"`
	KeyEnv        string   `json:"key_env,omitempty"`
	DocsURL       string   `json:"docs_url,omitempty"`
	DefaultModels []string `json:"default_models,omitempty"`
}

var builtinPresets = []Preset{
	// --- Major Foundation Vendors ---
	{Slug: "openai", Name: "OpenAI", Category: "vendor", BaseURL: "https://api.openai.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "OPENAI_API_KEY", DefaultModels: []string{"gpt-5", "gpt-4.1", "o3", "o4-mini"}},
	{Slug: "anthropic", Name: "Anthropic", Category: "vendor", BaseURL: "https://api.anthropic.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "ANTHROPIC_API_KEY", DefaultModels: []string{"claude-opus-4-5", "claude-sonnet-4-5", "claude-haiku-4-5"}},
	{Slug: "gemini", Name: "Google Gemini", Category: "vendor", BaseURL: "https://generativelanguage.googleapis.com/v1beta", Kind: catalog.ProviderGemini, AuthType: catalog.AuthBearer, KeyEnv: "GEMINI_API_KEY", DefaultModels: []string{"gemini-2.5-pro", "gemini-2.5-flash"}},
	{Slug: "deepseek", Name: "DeepSeek", Category: "vendor", BaseURL: "https://api.deepseek.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "DEEPSEEK_API_KEY", DefaultModels: []string{"deepseek-chat", "deepseek-reasoner"}},
	{Slug: "xai", Name: "xAI (Grok)", Category: "vendor", BaseURL: "https://api.x.ai/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "XAI_API_KEY", DefaultModels: []string{"grok-4", "grok-3-mini"}},
	{Slug: "mistral", Name: "Mistral AI", Category: "vendor", BaseURL: "https://api.mistral.ai/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "MISTRAL_API_KEY", DefaultModels: []string{"mistral-large-latest", "codestral-latest"}},
	{Slug: "meta", Name: "Meta Model API", Category: "vendor", BaseURL: "https://api.llama.com/compat/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "LLAMA_API_KEY"},
	{Slug: "voyage", Name: "Voyage AI", Category: "vendor", BaseURL: "https://api.voyageai.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "VOYAGE_API_KEY"},

	// --- Chinese Vendors & Coding Plans ---
	{Slug: "kimi", Name: "Kimi (Moonshot)", Category: "coding_plan", BaseURL: "https://api.moonshot.cn/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "MOONSHOT_API_KEY", DefaultModels: []string{"kimi-k2.5", "moonshot-v1-auto"}},
	{Slug: "kimi-code", Name: "Kimi Code", Category: "coding_plan", BaseURL: "https://api.kimi.com/coding/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "KIMI_API_KEY"},
	{Slug: "zhipu", Name: "Zhipu GLM", Category: "coding_plan", BaseURL: "https://open.bigmodel.cn/api/paas/v4", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "ZHIPU_API_KEY", DefaultModels: []string{"glm-4.7", "glm-4.5-air"}},
	{Slug: "zhipu-coding", Name: "GLM Coding Plan", Category: "coding_plan", BaseURL: "https://open.bigmodel.cn/api/coding/paas/v4", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "ZHIPU_API_KEY"},
	{Slug: "minimax", Name: "MiniMax", Category: "coding_plan", BaseURL: "https://api.minimax.chat/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "MINIMAX_API_KEY", DefaultModels: []string{"MiniMax-M1"}},
	{Slug: "stepfun", Name: "StepFun", Category: "coding_plan", BaseURL: "https://api.stepfun.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "STEPFUN_API_KEY"},
	{Slug: "longcat", Name: "LongCat", Category: "coding_plan", BaseURL: "https://api.longcat.chat/openai/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "LONGCAT_API_KEY"},
	{Slug: "qwen", Name: "Qwen (DashScope / Bailian)", Category: "coding_plan", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "DASHSCOPE_API_KEY", DefaultModels: []string{"qwen3-coder-plus", "qwen-max"}},
	{Slug: "bailian-coding", Name: "Alibaba Bailian Coding Plan", Category: "coding_plan", BaseURL: "https://coding.dashscope.aliyuncs.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "DASHSCOPE_API_KEY"},
	{Slug: "ark", Name: "Volcengine Ark (Doubao)", Category: "coding_plan", BaseURL: "https://ark.cn-beijing.volces.com/api/v3", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "ARK_API_KEY"},
	{Slug: "ark-coding", Name: "Volcengine Ark Coding Plan", Category: "coding_plan", BaseURL: "https://ark.cn-beijing.volces.com/api/coding/v3", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "ARK_API_KEY"},
	{Slug: "qianfan", Name: "Baidu Qianfan", Category: "cloud", BaseURL: "https://qianfan.baidubce.com/v2", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "QIANFAN_API_KEY"},
	{Slug: "tencent", Name: "Tencent Cloud Hunyuan", Category: "cloud", BaseURL: "https://api.hunyuan.cloud.tencent.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "HUNYUAN_API_KEY"},
	{Slug: "huawei-maas", Name: "Huawei Cloud MaaS", Category: "cloud", BaseURL: "https://api.modelarts-maas.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "HUAWEI_MAAS_API_KEY"},
	{Slug: "siliconflow", Name: "SiliconFlow", Category: "aggregator", BaseURL: "https://api.siliconflow.cn/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "SILICONFLOW_API_KEY"},
	{Slug: "modelscope", Name: "ModelScope", Category: "aggregator", BaseURL: "https://api-inference.modelscope.cn/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "MODELSCOPE_API_KEY"},
	{Slug: "workbuddy", Name: "WorkBuddy (CN)", Category: "coding_plan", BaseURL: "https://copilot.tencent.com", Kind: catalog.ProviderWorkBuddy, AuthType: catalog.AuthBearer},
	{Slug: "workbuddy-ai", Name: "WorkBuddy AI (Global)", Category: "coding_plan", BaseURL: "https://www.codebuddy.ai", Kind: catalog.ProviderWorkBuddyAI, AuthType: catalog.AuthBearer},

	// --- Cloud, Inference & Aggregators ---
	{Slug: "openrouter", Name: "OpenRouter", Category: "aggregator", BaseURL: "https://openrouter.ai/api/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "OPENROUTER_API_KEY"},
	{Slug: "vercel-ai", Name: "Vercel AI Gateway", Category: "aggregator", BaseURL: "https://ai-gateway.vercel.sh/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "AI_GATEWAY_API_KEY"},
	{Slug: "groq", Name: "Groq", Category: "aggregator", BaseURL: "https://api.groq.com/openai/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "GROQ_API_KEY"},
	{Slug: "together", Name: "Together AI", Category: "aggregator", BaseURL: "https://api.together.xyz/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "TOGETHER_API_KEY"},
	{Slug: "fireworks", Name: "Fireworks AI", Category: "aggregator", BaseURL: "https://api.fireworks.ai/inference/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "FIREWORKS_API_KEY"},
	{Slug: "fireworks-nexus", Name: "Fireworks Nexus", Category: "aggregator", BaseURL: "https://api.fireworks.ai/nexus/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "FIREWORKS_API_KEY"},
	{Slug: "nebius", Name: "Nebius Token Factory", Category: "aggregator", BaseURL: "https://api.studio.nebius.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "NEBIUS_API_KEY"},
	{Slug: "gmi", Name: "GMI Cloud", Category: "aggregator", BaseURL: "https://api.gmi-serving.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "GMI_API_KEY"},
	{Slug: "nous", Name: "Nous Portal", Category: "aggregator", BaseURL: "https://inference-api.nousresearch.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "NOUS_API_KEY"},
	{Slug: "synthetic", Name: "Synthetic", Category: "aggregator", BaseURL: "https://api.synthetic.new/openai/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "SYNTHETIC_API_KEY"},
	{Slug: "nvidia-nim", Name: "NVIDIA NIM", Category: "cloud", BaseURL: "https://integrate.api.nvidia.com/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "NVIDIA_API_KEY"},
	{Slug: "cerebras", Name: "Cerebras", Category: "aggregator", BaseURL: "https://api.cerebras.ai/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "CEREBRAS_API_KEY"},
	{Slug: "sambanova", Name: "SambaNova", Category: "aggregator", BaseURL: "https://api.sambanova.ai/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "SAMBANOVA_API_KEY"},
	{Slug: "perplexity", Name: "Perplexity", Category: "vendor", BaseURL: "https://api.perplexity.ai", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, KeyEnv: "PERPLEXITY_API_KEY"},
	{Slug: "vertex", Name: "Google Vertex AI", Category: "cloud", BaseURL: "https://us-central1-aiplatform.googleapis.com/v1beta1", Kind: catalog.ProviderGemini, AuthType: catalog.AuthBearer},
	{Slug: "bedrock", Name: "Amazon Bedrock (OpenAI Compat)", Category: "cloud", BaseURL: "https://bedrock-runtime.us-east-1.amazonaws.com/openai/v1", Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer},

	// --- Local Model Servers ---
	{Slug: "ollama", Name: "Ollama (Local)", Category: "local", BaseURL: "http://127.0.0.1:11434/v1", Kind: catalog.ProviderOllama, AuthType: catalog.AuthNone},
	{Slug: "lmstudio", Name: "LM Studio (Local)", Category: "local", BaseURL: "http://127.0.0.1:1234/v1", Kind: catalog.ProviderLMStudio, AuthType: catalog.AuthNone},
}

// List returns all built-in provider presets sorted by slug.
func List() []Preset {
	out := make([]Preset, len(builtinPresets))
	copy(out, builtinPresets)
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// Find looks up a built-in preset by slug (case-insensitive).
func Find(slug string) (Preset, bool) {
	key := strings.ToLower(strings.TrimSpace(slug))
	for _, p := range builtinPresets {
		if p.Slug == key {
			return p, true
		}
	}
	return Preset{}, false
}
