package registry

import (
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
)

// builtinPresets 维护内置常用供应商与本地推理引擎/网关预设
var builtinPresets = []ProviderPreset{
	{
		ID:          "anthropic_official",
		Name:        "Anthropic Official",
		Vendor:      "Anthropic",
		Description: "Anthropic 官方直连（Messages 协议）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "https://api.anthropic.com",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "claude-sonnet-4-5",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "claude-haiku-4-5",
		},
		Official: true,
		Tags:     []string{"official", "claude"},
	},
	{
		ID:          "openai_official",
		Name:        "OpenAI Official",
		Vendor:      "OpenAI",
		Description: "OpenAI 官方直连（支持 Responses 与 Chat Completions）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIResponses: "https://api.openai.com/v1",
			appcfg.ProtocolOpenAIChat:      "https://api.openai.com/v1",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIResponses: "gpt-5.4",
			appcfg.ProtocolOpenAIChat:      "gpt-5.4",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIResponses: "gpt-5-mini",
			appcfg.ProtocolOpenAIChat:      "gpt-5-mini",
		},
		WireAPI:  "responses",
		Official: true,
		Tags:     []string{"official", "openai", "codex"},
	},
	{
		ID:          "google_gemini_official",
		Name:        "Google Gemini Official",
		Vendor:      "Google",
		Description: "Google AI Studio 官方 Gemini API",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolGemini, appcfg.ProtocolOpenAIChat},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolGemini:     "https://generativelanguage.googleapis.com",
			appcfg.ProtocolOpenAIChat: "https://generativelanguage.googleapis.com/v1beta/openai",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolGemini:     "gemini-2.5-pro",
			appcfg.ProtocolOpenAIChat: "gemini-2.5-pro",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolGemini:     "gemini-2.5-flash",
			appcfg.ProtocolOpenAIChat: "gemini-2.5-flash",
		},
		Official: true,
		Tags:     []string{"official", "google", "gemini"},
	},
	{
		ID:          "xai_grok_official",
		Name:        "xAI Grok Official",
		Vendor:      "xAI",
		Description: "xAI 官方 Grok API（支持 Responses 与 OpenAI 兼容接口）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolGrokResponses, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolGrokResponses:   "https://api.x.ai/v1",
			appcfg.ProtocolOpenAIResponses: "https://api.x.ai/v1",
			appcfg.ProtocolOpenAIChat:      "https://api.x.ai/v1",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolGrokResponses:   "grok-4.7",
			appcfg.ProtocolOpenAIResponses: "grok-4.7",
			appcfg.ProtocolOpenAIChat:      "grok-4.7",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolGrokResponses:   "grok-4-fast",
			appcfg.ProtocolOpenAIResponses: "grok-4-fast",
			appcfg.ProtocolOpenAIChat:      "grok-4-fast",
		},
		WireAPI:  "responses",
		Official: true,
		Tags:     []string{"official", "xai", "grok"},
	},
	{
		ID:          "openrouter",
		Name:        "OpenRouter",
		Vendor:      "OpenRouter",
		Description: "全球多模型统一聚合入口，支持 OpenAI 与 Anthropic 协议",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "https://openrouter.ai/api/v1",
			appcfg.ProtocolOpenAIResponses:   "https://openrouter.ai/api/v1",
			appcfg.ProtocolAnthropicMessages: "https://openrouter.ai/api",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "anthropic/claude-sonnet-4-5",
			appcfg.ProtocolOpenAIResponses:   "openai/gpt-5.4",
			appcfg.ProtocolAnthropicMessages: "anthropic/claude-sonnet-4-5",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "google/gemini-2.5-flash",
			appcfg.ProtocolOpenAIResponses:   "openai/gpt-5-mini",
			appcfg.ProtocolAnthropicMessages: "anthropic/claude-haiku-4-5",
		},
		WireAPI: "chat",
		Tags:    []string{"aggregator", "global"},
	},
	{
		ID:          "deepseek",
		Name:        "DeepSeek",
		Vendor:      "DeepSeek",
		Description: "深度求索官方 API（提供 OpenAI 与 Anthropic 兼容端点）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "https://api.deepseek.com/v1",
			appcfg.ProtocolAnthropicMessages: "https://api.deepseek.com/anthropic",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "deepseek-reasoner",
			appcfg.ProtocolAnthropicMessages: "deepseek-chat",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "deepseek-chat",
			appcfg.ProtocolAnthropicMessages: "deepseek-chat",
		},
		WireAPI: "chat",
		Tags:    []string{"cn", "coding"},
	},
	{
		ID:          "moonshot_kimi",
		Name:        "Moonshot Kimi",
		Vendor:      "Moonshot AI",
		Description: "月之暗面 Kimi 开放平台（支持 OpenAI 与 Anthropic 兼容模式）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "https://api.moonshot.cn/v1",
			appcfg.ProtocolAnthropicMessages: "https://api.moonshot.cn/anthropic",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "kimi-k2-thinking",
			appcfg.ProtocolAnthropicMessages: "kimi-k2-thinking",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "kimi-k2-turbo-preview",
			appcfg.ProtocolAnthropicMessages: "kimi-k2-turbo-preview",
		},
		WireAPI: "chat",
		Tags:    []string{"cn", "kimi"},
	},
	{
		ID:          "zhipu_glm",
		Name:        "智谱 GLM",
		Vendor:      "Zhipu AI",
		Description: "智谱开放平台 BigModel（支持 OpenAI、Anthropic 与 Responses 接口）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolAnthropicMessages, appcfg.ProtocolOpenAIResponses},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "https://open.bigmodel.cn/api/paas/v4",
			appcfg.ProtocolAnthropicMessages: "https://open.bigmodel.cn/api/anthropic",
			appcfg.ProtocolOpenAIResponses:   "https://open.bigmodel.cn/api/paas/v4",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "glm-4.7",
			appcfg.ProtocolAnthropicMessages: "glm-4.7",
			appcfg.ProtocolOpenAIResponses:   "glm-4.7",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "glm-4.5-air",
			appcfg.ProtocolAnthropicMessages: "glm-4.5-air",
			appcfg.ProtocolOpenAIResponses:   "glm-4.5-air",
		},
		WireAPI: "chat",
		Tags:    []string{"cn", "glm"},
	},
	{
		ID:          "minimax",
		Name:        "MiniMax",
		Vendor:      "MiniMax",
		Description: "MiniMax 开放平台（支持 Anthropic 与 OpenAI 协议）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolAnthropicMessages, appcfg.ProtocolOpenAIChat},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "https://api.minimaxi.com/anthropic",
			appcfg.ProtocolOpenAIChat:        "https://api.minimaxi.com/v1",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "MiniMax-M2.5",
			appcfg.ProtocolOpenAIChat:        "MiniMax-M2.5",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "MiniMax-M2.5-highspeed",
			appcfg.ProtocolOpenAIChat:        "MiniMax-M2.5-highspeed",
		},
		WireAPI: "chat",
		Tags:    []string{"cn", "minimax"},
	},
	{
		ID:          "siliconflow",
		Name:        "SiliconFlow 硅基流动",
		Vendor:      "SiliconFlow",
		Description: "硅基流动推理平台，汇聚主流开源大模型",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "https://api.siliconflow.cn/v1",
			appcfg.ProtocolAnthropicMessages: "https://api.siliconflow.cn/v1",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "deepseek-ai/DeepSeek-R1",
			appcfg.ProtocolAnthropicMessages: "deepseek-ai/DeepSeek-V3",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "Qwen/Qwen3-32B",
			appcfg.ProtocolAnthropicMessages: "Qwen/Qwen3-32B",
		},
		WireAPI: "chat",
		Tags:    []string{"cn", "aggregator"},
	},
	{
		ID:          "volcengine_ark",
		Name:        "火山方舟",
		Vendor:      "Volcengine",
		Description: "字节跳动火山方舟大模型平台（豆包 / Coding Plan）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "https://ark.cn-beijing.volces.com/api/v3",
			appcfg.ProtocolOpenAIResponses:   "https://ark.cn-beijing.volces.com/api/v3",
			appcfg.ProtocolAnthropicMessages: "https://ark.cn-beijing.volces.com/api/coding",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "doubao-seed-code",
			appcfg.ProtocolOpenAIResponses:   "doubao-seed-code",
			appcfg.ProtocolAnthropicMessages: "doubao-seed-code",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "doubao-1-5-lite-32k",
			appcfg.ProtocolOpenAIResponses:   "doubao-1-5-lite-32k",
			appcfg.ProtocolAnthropicMessages: "doubao-1-5-lite-32k",
		},
		WireAPI: "responses",
		Tags:    []string{"cn", "volcengine"},
	},
	{
		ID:          "aliyun_bailian",
		Name:        "阿里百炼",
		Vendor:      "Alibaba Cloud",
		Description: "阿里云百炼 DashScope 平台（通义千问 Qwen / Qwen3-Coder）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolAnthropicMessages, appcfg.ProtocolOpenAIResponses},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "https://dashscope.aliyuncs.com/compatible-mode/v1",
			appcfg.ProtocolAnthropicMessages: "https://dashscope.aliyuncs.com/apps/anthropic",
			appcfg.ProtocolOpenAIResponses:   "https://dashscope.aliyuncs.com/api/v2/apps/protocols/compatible-mode/v1",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "qwen3-coder-plus",
			appcfg.ProtocolAnthropicMessages: "qwen3-coder-plus",
			appcfg.ProtocolOpenAIResponses:   "qwen3-coder-plus",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "qwen-turbo",
			appcfg.ProtocolAnthropicMessages: "qwen-turbo",
			appcfg.ProtocolOpenAIResponses:   "qwen-turbo",
		},
		WireAPI: "chat",
		Tags:    []string{"cn", "qwen"},
	},
	{
		ID:          "aws_bedrock",
		Name:        "AWS Bedrock",
		Vendor:      "AWS",
		Description: "Amazon Bedrock 托管 Claude 与多模型推理服务",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "https://bedrock-runtime.us-east-1.amazonaws.com",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "us.anthropic.claude-sonnet-4-5-v1:0",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "us.anthropic.claude-haiku-4-5-v1:0",
		},
		Official: true,
		Tags:     []string{"cloud", "enterprise", "aws"},
	},
	{
		ID:          "groq",
		Name:        "Groq",
		Vendor:      "Groq",
		Description: "Groq LPU 超低延迟 OpenAI 兼容推理服务",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat: "https://api.groq.com/openai/v1",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat: "llama-3.3-70b-versatile",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat: "llama-3.1-8b-instant",
		},
		WireAPI: "chat",
		Tags:    []string{"fast", "global"},
	},
	{
		ID:          "together_ai",
		Name:        "Together AI",
		Vendor:      "Together AI",
		Description: "Together AI 开源模型云端高速推理平台",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat: "https://api.together.xyz/v1",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat: "deepseek-ai/DeepSeek-V3",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat: "meta-llama/Llama-3.3-70B-Instruct-Turbo",
		},
		WireAPI: "chat",
		Tags:    []string{"global", "opensource"},
	},
	{
		ID:          "azure_openai",
		Name:        "Azure OpenAI",
		Vendor:      "Microsoft",
		Description: "微软 Azure OpenAI 企业托管端点（需替换为实际资源域名）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIResponses: "https://<resource>.openai.azure.com/openai/v1",
			appcfg.ProtocolOpenAIChat:      "https://<resource>.openai.azure.com/openai/v1",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIResponses: "gpt-5.4",
			appcfg.ProtocolOpenAIChat:      "gpt-5.4",
		},
		WireAPI:  "responses",
		Official: true,
		Tags:     []string{"cloud", "enterprise", "azure"},
	},
	{
		ID:          "google_vertex",
		Name:        "Google Vertex AI",
		Vendor:      "Google Cloud",
		Description: "Google Cloud Vertex AI 企业推理平台",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolGemini, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolGemini:            "https://us-central1-aiplatform.googleapis.com",
			appcfg.ProtocolAnthropicMessages: "https://us-east5-aiplatform.googleapis.com",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolGemini:            "gemini-2.5-pro",
			appcfg.ProtocolAnthropicMessages: "claude-sonnet-4-5@20250929",
		},
		Official: true,
		Tags:     []string{"cloud", "enterprise", "gcp"},
	},
	{
		ID:          "xiaomi_mimo",
		Name:        "小米 MiMo",
		Vendor:      "Xiaomi",
		Description: "小米 MiMo 开放平台 API（支持 OpenAI 与 Anthropic 兼容格式）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "https://api.xiaomimimo.com/v1",
			appcfg.ProtocolAnthropicMessages: "https://api.xiaomimimo.com/anthropic",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "mimo-v2-flash",
			appcfg.ProtocolAnthropicMessages: "mimo-v2-flash",
		},
		WireAPI: "chat",
		Tags:    []string{"cn", "mimo"},
	},
	{
		ID:          "strata_local",
		Name:        "Strata 本地引擎",
		Vendor:      "Strata",
		Description: "本机 Strata 高速混合推理服务（默认端口 8080，支持 OpenAI / Responses / Anthropic 三协议与 MTP / Vision）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolAnthropicMessages, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "http://127.0.0.1:8080",
			appcfg.ProtocolOpenAIResponses:   "http://127.0.0.1:8080/v1",
			appcfg.ProtocolOpenAIChat:        "http://127.0.0.1:8080/v1",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "qwen4-35b-a3b-dealignai",
			appcfg.ProtocolOpenAIResponses:   "qwen4-35b-a3b-dealignai",
			appcfg.ProtocolOpenAIChat:        "qwen4-35b-a3b-dealignai",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "qwen4-35b-a3b-dealignai",
			appcfg.ProtocolOpenAIResponses:   "qwen4-35b-a3b-dealignai",
			appcfg.ProtocolOpenAIChat:        "qwen4-35b-a3b-dealignai",
		},
		WireAPI: "responses",
		Tags:    []string{"local", "offline", "strata"},
	},
	{
		ID:          "llamacpp_local",
		Name:        "llama.cpp / ik_llama 本地",
		Vendor:      "llama.cpp",
		Description: "本机 llama-server 推理服务（默认端口 8080，通用 GGUF / MoE / 视觉模型）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "http://127.0.0.1:8080/v1",
			appcfg.ProtocolOpenAIResponses:   "http://127.0.0.1:8080/v1",
			appcfg.ProtocolAnthropicMessages: "http://127.0.0.1:8080",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "local-gguf-model",
			appcfg.ProtocolOpenAIResponses:   "local-gguf-model",
			appcfg.ProtocolAnthropicMessages: "local-gguf-model",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "local-gguf-model",
			appcfg.ProtocolOpenAIResponses:   "local-gguf-model",
			appcfg.ProtocolAnthropicMessages: "local-gguf-model",
		},
		WireAPI: "responses",
		Tags:    []string{"local", "offline", "gguf"},
	},
	{
		ID:          "ollama_local",
		Name:        "Ollama 本地",
		Vendor:      "Ollama",
		Description: "本机 Ollama 推理服务（默认端口 11434）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "http://127.0.0.1:11434/v1",
			appcfg.ProtocolOpenAIResponses:   "http://127.0.0.1:11434/v1",
			appcfg.ProtocolAnthropicMessages: "http://127.0.0.1:11434",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "qwen3-coder:30b",
			appcfg.ProtocolOpenAIResponses:   "qwen3-coder:30b",
			appcfg.ProtocolAnthropicMessages: "qwen3-coder:30b",
		},
		FastModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "qwen3:8b",
			appcfg.ProtocolOpenAIResponses:   "qwen3:8b",
			appcfg.ProtocolAnthropicMessages: "qwen3:8b",
		},
		WireAPI: "responses",
		Tags:    []string{"local", "offline"},
	},
	{
		ID:          "lmstudio_local",
		Name:        "LM Studio 本地",
		Vendor:      "LM Studio",
		Description: "本机 LM Studio 推理服务（默认端口 1234）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "http://127.0.0.1:1234/v1",
			appcfg.ProtocolOpenAIResponses:   "http://127.0.0.1:1234/v1",
			appcfg.ProtocolAnthropicMessages: "http://127.0.0.1:1234",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "local-model",
			appcfg.ProtocolOpenAIResponses:   "local-model",
			appcfg.ProtocolAnthropicMessages: "local-model",
		},
		WireAPI: "responses",
		Tags:    []string{"local", "offline"},
	},
	{
		ID:          "vllm_local",
		Name:        "vLLM 本地/服务器",
		Vendor:      "vLLM",
		Description: "本机或局域网 vLLM 高并发推理服务（默认端口 8000）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "http://127.0.0.1:8000/v1",
			appcfg.ProtocolOpenAIResponses:   "http://127.0.0.1:8000/v1",
			appcfg.ProtocolAnthropicMessages: "http://127.0.0.1:8000",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "Qwen/Qwen3-Coder-30B-A3B-Instruct",
			appcfg.ProtocolOpenAIResponses:   "Qwen/Qwen3-Coder-30B-A3B-Instruct",
			appcfg.ProtocolAnthropicMessages: "Qwen/Qwen3-Coder-30B-A3B-Instruct",
		},
		WireAPI: "responses",
		Tags:    []string{"local", "server", "vllm"},
	},
	{
		ID:          "sglang_local",
		Name:        "SGLang 本地/服务器",
		Vendor:      "SGLang",
		Description: "本机或局域网 SGLang 高吞吐推理服务（默认端口 30000）",
		Protocols:   []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolAnthropicMessages},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "http://127.0.0.1:30000/v1",
			appcfg.ProtocolOpenAIResponses:   "http://127.0.0.1:30000/v1",
			appcfg.ProtocolAnthropicMessages: "http://127.0.0.1:30000",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolOpenAIChat:        "Qwen/Qwen3-Coder-30B-A3B-Instruct",
			appcfg.ProtocolOpenAIResponses:   "Qwen/Qwen3-Coder-30B-A3B-Instruct",
			appcfg.ProtocolAnthropicMessages: "Qwen/Qwen3-Coder-30B-A3B-Instruct",
		},
		WireAPI: "responses",
		Tags:    []string{"local", "server", "sglang"},
	},
	{
		ID:          "agentdeck_gateway",
		Name:        "AgentDeck 本地网关",
		Vendor:      "AgentDeck",
		Description: "接入 AgentDeck 内置本地路由与多上游聚合转换网关（默认 127.0.0.1:18787）",
		Protocols: []appcfg.Protocol{
			appcfg.ProtocolAnthropicMessages,
			appcfg.ProtocolOpenAIResponses,
			appcfg.ProtocolOpenAIChat,
			appcfg.ProtocolGemini,
			appcfg.ProtocolGrokResponses,
		},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "http://127.0.0.1:18787",
			appcfg.ProtocolOpenAIResponses:   "http://127.0.0.1:18787/v1",
			appcfg.ProtocolOpenAIChat:        "http://127.0.0.1:18787/v1",
			appcfg.ProtocolGemini:            "http://127.0.0.1:18787",
			appcfg.ProtocolGrokResponses:     "http://127.0.0.1:18787/v1",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "claude-sonnet-4-5",
			appcfg.ProtocolOpenAIResponses:   "gpt-5.4",
			appcfg.ProtocolOpenAIChat:        "gpt-5.4",
			appcfg.ProtocolGemini:            "gemini-2.5-pro",
			appcfg.ProtocolGrokResponses:     "grok-4.7",
		},
		WireAPI: "responses",
		Tags:    []string{"gateway", "local", "proxy"},
	},
	{
		ID:          "custom_relay",
		Name:        "自定义中转",
		Vendor:      "Custom",
		Description: "自建或第三方 API 中转站模板，按实际地址与密钥填写",
		Protocols: []appcfg.Protocol{
			appcfg.ProtocolAnthropicMessages,
			appcfg.ProtocolOpenAIResponses,
			appcfg.ProtocolOpenAIChat,
			appcfg.ProtocolGemini,
			appcfg.ProtocolGrokResponses,
		},
		BaseURLs: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "https://your-relay.example",
			appcfg.ProtocolOpenAIResponses:   "https://your-relay.example/v1",
			appcfg.ProtocolOpenAIChat:        "https://your-relay.example/v1",
			appcfg.ProtocolGemini:            "https://your-relay.example",
			appcfg.ProtocolGrokResponses:     "https://your-relay.example/v1",
		},
		DefaultModels: map[appcfg.Protocol]string{
			appcfg.ProtocolAnthropicMessages: "claude-sonnet-4-5",
			appcfg.ProtocolOpenAIResponses:   "gpt-5.4",
			appcfg.ProtocolOpenAIChat:        "gpt-5.4",
			appcfg.ProtocolGemini:            "gemini-2.5-pro",
			appcfg.ProtocolGrokResponses:     "grok-4.7",
		},
		WireAPI: "responses",
		Tags:    []string{"custom", "relay"},
	},
}

// BuiltInPresets 返回全部内置供应商预设的当前语言本地化深拷贝列表
func BuiltInPresets() []ProviderPreset {
	out := make([]ProviderPreset, len(builtinPresets))
	for i, p := range builtinPresets {
		out[i] = cloneProviderPreset(p)
	}
	return out
}

// PresetsForProtocol 返回支持指定协议的内置供应商预设本地化列表；协议为空时返回全部预设
func PresetsForProtocol(p appcfg.Protocol) []ProviderPreset {
	if p == "" {
		return BuiltInPresets()
	}
	out := make([]ProviderPreset, 0, len(builtinPresets))
	for _, preset := range builtinPresets {
		for _, supported := range preset.Protocols {
			if supported == p {
				out = append(out, cloneProviderPreset(preset))
				break
			}
		}
	}
	return out
}

// LocalizeProviderPreset 按当前全局活跃语言返回 ProviderPreset 的本地化深拷贝
func LocalizeProviderPreset(src ProviderPreset) ProviderPreset {
	return cloneProviderPreset(src)
}

func cloneProviderPreset(src ProviderPreset) ProviderPreset {
	dst := src
	if id := strings.ToLower(strings.TrimSpace(src.ID)); id != "" {
		dst.Name = i18n.Lookup("t_registry_preset_"+id+"_name", dst.Name)
		dst.Description = i18n.Lookup("t_registry_preset_"+id+"_desc", dst.Description)
	}
	if len(src.Protocols) > 0 {
		dst.Protocols = append([]appcfg.Protocol(nil), src.Protocols...)
	}
	if len(src.Tags) > 0 {
		dst.Tags = append([]string(nil), src.Tags...)
	}
	if len(src.BaseURLs) > 0 {
		dst.BaseURLs = make(map[appcfg.Protocol]string, len(src.BaseURLs))
		for k, v := range src.BaseURLs {
			dst.BaseURLs[k] = v
		}
	}
	if len(src.DefaultModels) > 0 {
		dst.DefaultModels = make(map[appcfg.Protocol]string, len(src.DefaultModels))
		for k, v := range src.DefaultModels {
			dst.DefaultModels[k] = v
		}
	}
	if len(src.FastModels) > 0 {
		dst.FastModels = make(map[appcfg.Protocol]string, len(src.FastModels))
		for k, v := range src.FastModels {
			dst.FastModels[k] = v
		}
	}
	return dst
}
