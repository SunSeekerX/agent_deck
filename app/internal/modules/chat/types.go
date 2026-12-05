package chatarena

import (
	"net/http"
	"strings"
	"time"

	"agent_deck/internal/core/config"
)

const (
	// SourceGateway routes requests through the local AgentDeck proxy gateway (/v1/chat/completions).
	SourceGateway = "gateway"
	// SourceDirect sends requests directly to the configured upstream provider endpoint.
	SourceDirect = "direct"
)

// ArenaMessage represents a single role/content turn in an Arena conversation.
type ArenaMessage struct {
	Role    string `json:"role"`    // system | user | assistant
	Content string `json:"content"`
}

// ArenaColumn configures one model contender column in the multi-model Arena.
type ArenaColumn struct {
	ID           string            `json:"id"`
	Label        string            `json:"label"`
	SourceKind   string            `json:"sourceKind"` // gateway | direct
	Protocol     appcfg.Protocol   `json:"protocol"`
	BaseURL      string            `json:"baseUrl"`
	APIKey       string            `json:"apiKey,omitempty"`
	Model        string            `json:"model"`
	ExtraHeaders map[string]string `json:"extraHeaders,omitempty"`
	Temperature  float64           `json:"temperature,omitempty"`
	MaxTokens    int               `json:"maxTokens,omitempty"`
	HTTPClient   *http.Client      `json:"-"`
}

// ArenaResponse stores the final output and latency/usage metrics for one Arena column.
type ArenaResponse struct {
	ColumnID     string  `json:"columnId"`
	Model        string  `json:"model"`
	Content      string  `json:"content"`
	TTFTMs       int64   `json:"ttftMs"`
	TotalMs      int64   `json:"totalMs"`
	InputTokens  int64   `json:"inputTokens"`
	OutputTokens int64   `json:"outputTokens"`
	EstCostUSD   float64 `json:"estCostUsd"`
	Error        string  `json:"error,omitempty"`
	Canceled     bool    `json:"canceled,omitempty"`
	Done         bool    `json:"done"`
}

// ModelPricing defines per-million-token USD pricing for rough client-side cost estimation.
type ModelPricing struct {
	InputPerMTok  float64
	OutputPerMTok float64
}

type pricingRule struct {
	match   string
	pricing ModelPricing
}

// Ordered from most-specific model identifiers to general family prefixes.
var builtinModelPricing = []pricingRule{
	{match: "claude-opus-4", pricing: ModelPricing{InputPerMTok: 15.0, OutputPerMTok: 75.0}},
	{match: "claude-3-opus", pricing: ModelPricing{InputPerMTok: 15.0, OutputPerMTok: 75.0}},
	{match: "claude-sonnet-4", pricing: ModelPricing{InputPerMTok: 3.0, OutputPerMTok: 15.0}},
	{match: "claude-3-7-sonnet", pricing: ModelPricing{InputPerMTok: 3.0, OutputPerMTok: 15.0}},
	{match: "claude-3-5-sonnet", pricing: ModelPricing{InputPerMTok: 3.0, OutputPerMTok: 15.0}},
	{match: "claude-haiku-4", pricing: ModelPricing{InputPerMTok: 0.8, OutputPerMTok: 4.0}},
	{match: "claude-3-5-haiku", pricing: ModelPricing{InputPerMTok: 0.8, OutputPerMTok: 4.0}},
	{match: "claude-3-haiku", pricing: ModelPricing{InputPerMTok: 0.25, OutputPerMTok: 1.25}},
	{match: "gpt-5-mini", pricing: ModelPricing{InputPerMTok: 0.25, OutputPerMTok: 2.0}},
	{match: "gpt-5-nano", pricing: ModelPricing{InputPerMTok: 0.05, OutputPerMTok: 0.4}},
	{match: "gpt-5", pricing: ModelPricing{InputPerMTok: 1.25, OutputPerMTok: 10.0}},
	{match: "gpt-4.1-mini", pricing: ModelPricing{InputPerMTok: 0.4, OutputPerMTok: 1.6}},
	{match: "gpt-4.1-nano", pricing: ModelPricing{InputPerMTok: 0.1, OutputPerMTok: 0.4}},
	{match: "gpt-4.1", pricing: ModelPricing{InputPerMTok: 2.0, OutputPerMTok: 8.0}},
	{match: "gpt-4o-mini", pricing: ModelPricing{InputPerMTok: 0.15, OutputPerMTok: 0.6}},
	{match: "gpt-4o", pricing: ModelPricing{InputPerMTok: 2.5, OutputPerMTok: 10.0}},
	{match: "o4-mini", pricing: ModelPricing{InputPerMTok: 1.1, OutputPerMTok: 4.4}},
	{match: "o3-mini", pricing: ModelPricing{InputPerMTok: 1.1, OutputPerMTok: 4.4}},
	{match: "o3", pricing: ModelPricing{InputPerMTok: 2.0, OutputPerMTok: 8.0}},
	{match: "codex-mini", pricing: ModelPricing{InputPerMTok: 1.5, OutputPerMTok: 6.0}},
	{match: "gemini-2.5-pro", pricing: ModelPricing{InputPerMTok: 1.25, OutputPerMTok: 10.0}},
	{match: "gemini-2.5-flash", pricing: ModelPricing{InputPerMTok: 0.15, OutputPerMTok: 0.6}},
	{match: "gemini-2.0-flash", pricing: ModelPricing{InputPerMTok: 0.1, OutputPerMTok: 0.4}},
	{match: "gemini-1.5-pro", pricing: ModelPricing{InputPerMTok: 1.25, OutputPerMTok: 5.0}},
	{match: "deepseek-reasoner", pricing: ModelPricing{InputPerMTok: 0.55, OutputPerMTok: 2.19}},
	{match: "deepseek-r1", pricing: ModelPricing{InputPerMTok: 0.55, OutputPerMTok: 2.19}},
	{match: "deepseek-chat", pricing: ModelPricing{InputPerMTok: 0.27, OutputPerMTok: 1.1}},
	{match: "deepseek-v3", pricing: ModelPricing{InputPerMTok: 0.27, OutputPerMTok: 1.1}},
	{match: "grok-3-mini", pricing: ModelPricing{InputPerMTok: 0.3, OutputPerMTok: 0.5}},
	{match: "grok-3", pricing: ModelPricing{InputPerMTok: 3.0, OutputPerMTok: 15.0}},
	{match: "grok-4", pricing: ModelPricing{InputPerMTok: 3.0, OutputPerMTok: 15.0}},
	{match: "qwen", pricing: ModelPricing{InputPerMTok: 0.4, OutputPerMTok: 1.2}},
	{match: "glm", pricing: ModelPricing{InputPerMTok: 0.5, OutputPerMTok: 2.0}},
	{match: "kimi", pricing: ModelPricing{InputPerMTok: 0.6, OutputPerMTok: 2.5}},
}

// LookupModelPricing resolves known public API pricing for a model name.
func LookupModelPricing(model string) (ModelPricing, bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return ModelPricing{}, false
	}
	if idx := strings.LastIndex(m, "/"); idx >= 0 && idx+1 < len(m) {
		m = m[idx+1:]
	}
	for _, rule := range builtinModelPricing {
		if strings.Contains(m, rule.match) {
			return rule.pricing, true
		}
	}
	return ModelPricing{}, false
}

// EstimateCostUSD estimates the USD cost for input/output tokens on a model.
func EstimateCostUSD(model string, inputTokens, outputTokens int64) float64 {
	if inputTokens <= 0 && outputTokens <= 0 {
		return 0
	}
	pr, ok := LookupModelPricing(model)
	if !ok {
		return 0
	}
	inCost := (float64(maxInt64(0, inputTokens)) / 1_000_000.0) * pr.InputPerMTok
	outCost := (float64(maxInt64(0, outputTokens)) / 1_000_000.0) * pr.OutputPerMTok
	return inCost + outCost
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// HandoffTurn captures a compact user/assistant turn excerpt for session handoff.
type HandoffTurn struct {
	Index         int    `json:"index"`
	UserText      string `json:"userText"`
	AssistantText string `json:"assistantText"`
	Timestamp     int64  `json:"timestamp,omitempty"`
}

// HandoffPackage is a structured, portable context summary extracted from an Agent session.
type HandoffPackage struct {
	Title           string        `json:"title"`
	SourceAgentID   string        `json:"sourceAgentId"`
	SourceAgentName string        `json:"sourceAgentName"`
	EnvID           string        `json:"envId"`
	EnvLabel        string        `json:"envLabel"`
	SessionID       string        `json:"sessionId"`
	ProjectDir      string        `json:"projectDir"`
	Model           string        `json:"model,omitempty"`
	GeneratedAt     time.Time     `json:"generatedAt"`
	GoalSummary     string        `json:"goalSummary"`
	ModifiedFiles   []string      `json:"modifiedFiles,omitempty"`
	KeyDecisions    []string      `json:"keyDecisions,omitempty"`
	Errors          []string      `json:"errors,omitempty"`
	RecentTurns     []HandoffTurn `json:"recentTurns,omitempty"`
	TodoItems       []string      `json:"todoItems,omitempty"`
	Markdown        string        `json:"markdown"`
}
