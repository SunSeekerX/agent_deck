package costledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/config"
)

// ModelPrice 描述单个模型每 100 万 Token 的美元参考单价
type ModelPrice struct {
	Model          string  `json:"model"`
	DisplayName    string  `json:"displayName,omitempty"`
	Provider       string  `json:"provider,omitempty"`
	InputPerM      float64 `json:"inputPerM"`
	OutputPerM     float64 `json:"outputPerM"`
	CacheReadPerM  float64 `json:"cacheReadPerM"`
	CacheWritePerM float64 `json:"cacheWritePerM"`
	ReasoningPerM  float64 `json:"reasoningPerM"`
	Estimated      bool    `json:"estimated,omitempty"`
	Custom         bool    `json:"custom,omitempty"`
}

// CustomPricingFile 是落盘于 <dataDir>/config/model_pricing.json 的用户自定义单价覆盖文件格式
type CustomPricingFile struct {
	Version   int                   `json:"version"`
	UpdatedAt time.Time             `json:"updatedAt,omitempty"`
	Models    map[string]ModelPrice `json:"models"`
}

// fallbackDefaultPrice 用于未知模型的合理兜底估算单价
var fallbackDefaultPrice = ModelPrice{
	Model:          "unknown",
	DisplayName:    "Estimated Default",
	Provider:       "Unknown",
	InputPerM:      1.50,
	OutputPerM:     6.00,
	CacheReadPerM:  0.30,
	CacheWritePerM: 1.875,
	ReasoningPerM:  6.00,
	Estimated:      true,
}

// builtinCatalog 按主流厂商与版本顺序维护内置离线单价表（美元 / 1M Tokens）
var builtinCatalog = []ModelPrice{
	// Anthropic Claude 4.5 / 4 / 3.7 / 3.5
	{Model: "claude-opus-4-5", DisplayName: "Claude Opus 4.5", Provider: "Anthropic", InputPerM: 5.00, OutputPerM: 25.00, CacheReadPerM: 0.50, CacheWritePerM: 6.25, ReasoningPerM: 25.00},
	{Model: "claude-opus-4-1", DisplayName: "Claude Opus 4.1", Provider: "Anthropic", InputPerM: 15.00, OutputPerM: 75.00, CacheReadPerM: 1.50, CacheWritePerM: 18.75, ReasoningPerM: 75.00},
	{Model: "claude-opus-4", DisplayName: "Claude Opus 4", Provider: "Anthropic", InputPerM: 15.00, OutputPerM: 75.00, CacheReadPerM: 1.50, CacheWritePerM: 18.75, ReasoningPerM: 75.00},
	{Model: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5", Provider: "Anthropic", InputPerM: 3.00, OutputPerM: 15.00, CacheReadPerM: 0.30, CacheWritePerM: 3.75, ReasoningPerM: 15.00},
	{Model: "claude-sonnet-4", DisplayName: "Claude Sonnet 4", Provider: "Anthropic", InputPerM: 3.00, OutputPerM: 15.00, CacheReadPerM: 0.30, CacheWritePerM: 3.75, ReasoningPerM: 15.00},
	{Model: "claude-3-7-sonnet", DisplayName: "Claude 3.7 Sonnet", Provider: "Anthropic", InputPerM: 3.00, OutputPerM: 15.00, CacheReadPerM: 0.30, CacheWritePerM: 3.75, ReasoningPerM: 15.00},
	{Model: "claude-3-5-sonnet", DisplayName: "Claude 3.5 Sonnet", Provider: "Anthropic", InputPerM: 3.00, OutputPerM: 15.00, CacheReadPerM: 0.30, CacheWritePerM: 3.75, ReasoningPerM: 15.00},
	{Model: "claude-haiku-4-5", DisplayName: "Claude Haiku 4.5", Provider: "Anthropic", InputPerM: 1.00, OutputPerM: 5.00, CacheReadPerM: 0.10, CacheWritePerM: 1.25, ReasoningPerM: 5.00},
	{Model: "claude-3-5-haiku", DisplayName: "Claude 3.5 Haiku", Provider: "Anthropic", InputPerM: 0.80, OutputPerM: 4.00, CacheReadPerM: 0.08, CacheWritePerM: 1.00, ReasoningPerM: 4.00},

	// OpenAI GPT-5 / 5.4 / 4.1 / 4o / o3 / o4-mini
	{Model: "gpt-5.4", DisplayName: "GPT-5.4", Provider: "OpenAI", InputPerM: 2.50, OutputPerM: 15.00, CacheReadPerM: 0.25, CacheWritePerM: 0, ReasoningPerM: 15.00},
	{Model: "gpt-5-codex", DisplayName: "GPT-5 Codex", Provider: "OpenAI", InputPerM: 1.25, OutputPerM: 10.00, CacheReadPerM: 0.125, CacheWritePerM: 0, ReasoningPerM: 10.00},
	{Model: "gpt-5", DisplayName: "GPT-5", Provider: "OpenAI", InputPerM: 1.25, OutputPerM: 10.00, CacheReadPerM: 0.125, CacheWritePerM: 0, ReasoningPerM: 10.00},
	{Model: "gpt-5-mini", DisplayName: "GPT-5 Mini", Provider: "OpenAI", InputPerM: 0.25, OutputPerM: 2.00, CacheReadPerM: 0.025, CacheWritePerM: 0, ReasoningPerM: 2.00},
	{Model: "gpt-5-nano", DisplayName: "GPT-5 Nano", Provider: "OpenAI", InputPerM: 0.05, OutputPerM: 0.40, CacheReadPerM: 0.005, CacheWritePerM: 0, ReasoningPerM: 0.40},
	{Model: "gpt-4.1", DisplayName: "GPT-4.1", Provider: "OpenAI", InputPerM: 2.00, OutputPerM: 8.00, CacheReadPerM: 0.50, CacheWritePerM: 0, ReasoningPerM: 8.00},
	{Model: "gpt-4.1-mini", DisplayName: "GPT-4.1 Mini", Provider: "OpenAI", InputPerM: 0.40, OutputPerM: 1.60, CacheReadPerM: 0.10, CacheWritePerM: 0, ReasoningPerM: 1.60},
	{Model: "gpt-4.1-nano", DisplayName: "GPT-4.1 Nano", Provider: "OpenAI", InputPerM: 0.10, OutputPerM: 0.40, CacheReadPerM: 0.025, CacheWritePerM: 0, ReasoningPerM: 0.40},
	{Model: "gpt-4o", DisplayName: "GPT-4o", Provider: "OpenAI", InputPerM: 2.50, OutputPerM: 10.00, CacheReadPerM: 1.25, CacheWritePerM: 0, ReasoningPerM: 10.00},
	{Model: "gpt-4o-mini", DisplayName: "GPT-4o Mini", Provider: "OpenAI", InputPerM: 0.15, OutputPerM: 0.60, CacheReadPerM: 0.075, CacheWritePerM: 0, ReasoningPerM: 0.60},
	{Model: "o3", DisplayName: "OpenAI o3", Provider: "OpenAI", InputPerM: 2.00, OutputPerM: 8.00, CacheReadPerM: 0.50, CacheWritePerM: 0, ReasoningPerM: 8.00},
	{Model: "o3-mini", DisplayName: "OpenAI o3-mini", Provider: "OpenAI", InputPerM: 1.10, OutputPerM: 4.40, CacheReadPerM: 0.55, CacheWritePerM: 0, ReasoningPerM: 4.40},
	{Model: "o4-mini", DisplayName: "OpenAI o4-mini", Provider: "OpenAI", InputPerM: 1.10, OutputPerM: 4.40, CacheReadPerM: 0.275, CacheWritePerM: 0, ReasoningPerM: 4.40},

	// Google Gemini 3 / 2.5
	{Model: "gemini-3-pro", DisplayName: "Gemini 3 Pro", Provider: "Google", InputPerM: 2.00, OutputPerM: 12.00, CacheReadPerM: 0.20, CacheWritePerM: 0, ReasoningPerM: 12.00},
	{Model: "gemini-3-flash", DisplayName: "Gemini 3 Flash", Provider: "Google", InputPerM: 0.50, OutputPerM: 3.00, CacheReadPerM: 0.05, CacheWritePerM: 0, ReasoningPerM: 3.00},
	{Model: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro", Provider: "Google", InputPerM: 1.25, OutputPerM: 10.00, CacheReadPerM: 0.125, CacheWritePerM: 0, ReasoningPerM: 10.00},
	{Model: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash", Provider: "Google", InputPerM: 0.30, OutputPerM: 2.50, CacheReadPerM: 0.03, CacheWritePerM: 0, ReasoningPerM: 2.50},
	{Model: "gemini-2.5-flash-lite", DisplayName: "Gemini 2.5 Flash-Lite", Provider: "Google", InputPerM: 0.10, OutputPerM: 0.40, CacheReadPerM: 0.01, CacheWritePerM: 0, ReasoningPerM: 0.40},

	// xAI Grok 4 / 3
	{Model: "grok-4", DisplayName: "Grok 4", Provider: "xAI", InputPerM: 3.00, OutputPerM: 15.00, CacheReadPerM: 0.75, CacheWritePerM: 0, ReasoningPerM: 15.00},
	{Model: "grok-4-fast", DisplayName: "Grok 4 Fast", Provider: "xAI", InputPerM: 0.20, OutputPerM: 0.50, CacheReadPerM: 0.05, CacheWritePerM: 0, ReasoningPerM: 0.50},
	{Model: "grok-3", DisplayName: "Grok 3", Provider: "xAI", InputPerM: 3.00, OutputPerM: 15.00, CacheReadPerM: 0.75, CacheWritePerM: 0, ReasoningPerM: 15.00},
	{Model: "grok-3-mini", DisplayName: "Grok 3 Mini", Provider: "xAI", InputPerM: 0.30, OutputPerM: 0.50, CacheReadPerM: 0.075, CacheWritePerM: 0, ReasoningPerM: 0.50},

	// DeepSeek R1 / V3
	{Model: "deepseek-r1", DisplayName: "DeepSeek R1", Provider: "DeepSeek", InputPerM: 0.55, OutputPerM: 2.19, CacheReadPerM: 0.14, CacheWritePerM: 0, ReasoningPerM: 2.19},
	{Model: "deepseek-v3", DisplayName: "DeepSeek V3", Provider: "DeepSeek", InputPerM: 0.28, OutputPerM: 0.42, CacheReadPerM: 0.028, CacheWritePerM: 0, ReasoningPerM: 0.42},

	// Alibaba Qwen 3 / 2.5
	{Model: "qwen3-coder", DisplayName: "Qwen3 Coder", Provider: "Qwen", InputPerM: 0.40, OutputPerM: 1.60, CacheReadPerM: 0.08, CacheWritePerM: 0, ReasoningPerM: 1.60},
	{Model: "qwen3", DisplayName: "Qwen3", Provider: "Qwen", InputPerM: 0.22, OutputPerM: 0.88, CacheReadPerM: 0.055, CacheWritePerM: 0, ReasoningPerM: 0.88},
	{Model: "qwen2.5-coder", DisplayName: "Qwen2.5 Coder", Provider: "Qwen", InputPerM: 0.20, OutputPerM: 0.60, CacheReadPerM: 0.05, CacheWritePerM: 0, ReasoningPerM: 0.60},
	{Model: "qwen2.5", DisplayName: "Qwen2.5", Provider: "Qwen", InputPerM: 0.20, OutputPerM: 0.60, CacheReadPerM: 0.05, CacheWritePerM: 0, ReasoningPerM: 0.60},

	// Moonshot Kimi K2
	{Model: "kimi-k2", DisplayName: "Kimi K2", Provider: "Moonshot", InputPerM: 0.60, OutputPerM: 2.50, CacheReadPerM: 0.15, CacheWritePerM: 0, ReasoningPerM: 2.50},

	// Zhipu GLM-4
	{Model: "glm-4.5", DisplayName: "GLM-4.5", Provider: "Zhipu", InputPerM: 0.60, OutputPerM: 2.20, CacheReadPerM: 0.11, CacheWritePerM: 0, ReasoningPerM: 2.20},
	{Model: "glm-4", DisplayName: "GLM-4", Provider: "Zhipu", InputPerM: 0.50, OutputPerM: 2.00, CacheReadPerM: 0.10, CacheWritePerM: 0, ReasoningPerM: 2.00},

	// MiniMax M2 / M1
	{Model: "minimax-m2", DisplayName: "MiniMax M2", Provider: "MiniMax", InputPerM: 0.30, OutputPerM: 1.20, CacheReadPerM: 0.03, CacheWritePerM: 0, ReasoningPerM: 1.20},
	{Model: "minimax-m1", DisplayName: "MiniMax M1", Provider: "MiniMax", InputPerM: 0.40, OutputPerM: 2.20, CacheReadPerM: 0.04, CacheWritePerM: 0, ReasoningPerM: 2.20},
}

var (
	builtinByID         map[string]ModelPrice
	builtinSortedPrefix []ModelPrice
)

func init() {
	builtinByID = make(map[string]ModelPrice, len(builtinCatalog))
	builtinSortedPrefix = make([]ModelPrice, len(builtinCatalog))
	copy(builtinSortedPrefix, builtinCatalog)
	for _, m := range builtinCatalog {
		builtinByID[m.Model] = m
	}
	// 按模型键长度降序排序，保证更具体的前缀（如 gpt-4o-mini / gemini-2.5-flash-lite）优先命中
	sort.Slice(builtinSortedPrefix, func(i, j int) bool {
		if len(builtinSortedPrefix[i].Model) != len(builtinSortedPrefix[j].Model) {
			return len(builtinSortedPrefix[i].Model) > len(builtinSortedPrefix[j].Model)
		}
		return builtinSortedPrefix[i].Model < builtinSortedPrefix[j].Model
	})
}

// BuiltinPricing 返回全部内置主流模型单价表的副本（按预设展示顺序）
func BuiltinPricing() []ModelPrice {
	out := make([]ModelPrice, len(builtinCatalog))
	copy(out, builtinCatalog)
	return out
}

// MergedPricing 将内置单价表与用户自定义覆盖合并返回（内置模型保留原序，新增自定义模型排在末尾）
func MergedPricing(overrides map[string]ModelPrice) []ModelPrice {
	normOverrides := normalizeOverrideMap(overrides)
	out := make([]ModelPrice, 0, len(builtinCatalog)+len(normOverrides))
	seen := make(map[string]bool, len(builtinCatalog))
	for _, base := range builtinCatalog {
		if ov, ok := normOverrides[base.Model]; ok {
			merged := sanitizePrice(ov)
			merged.Model = base.Model
			if merged.DisplayName == "" {
				merged.DisplayName = base.DisplayName
			}
			if merged.Provider == "" {
				merged.Provider = base.Provider
			}
			merged.Custom = true
			merged.Estimated = false
			out = append(out, merged)
		} else {
			out = append(out, base)
		}
		seen[base.Model] = true
	}
	var extras []ModelPrice
	for k, ov := range normOverrides {
		if seen[k] {
			continue
		}
		m := sanitizePrice(ov)
		m.Model = k
		if m.DisplayName == "" {
			m.DisplayName = k
		}
		if m.Provider == "" {
			m.Provider = "Custom"
		}
		m.Custom = true
		m.Estimated = false
		extras = append(extras, m)
	}
	sort.Slice(extras, func(i, j int) bool {
		return extras[i].Model < extras[j].Model
	})
	return append(out, extras...)
}

// NormalizeModelID 清洗厂商路由前缀、云区域前缀、变体标签与常见倒置别名，输出规范化小写模型 ID
func NormalizeModelID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	// 剥离 OpenRouter / OpenCode / 网关路由厂商路径段（如 anthropic/claude-sonnet-4-5）
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 && idx < len(s)-1 {
		s = s[idx+1:]
	}
	// 剥离 AWS Bedrock / GCP Vertex 区域与厂商前缀（如 us.anthropic.claude-sonnet-4-5-v1:0）
	for _, pfx := range []string{"us.anthropic.", "eu.anthropic.", "ap.anthropic.", "global.anthropic.", "anthropic."} {
		if strings.HasPrefix(s, pfx) {
			s = strings.TrimPrefix(s, pfx)
			break
		}
	}
	// 剥离 :thinking / :free / @20250514 等后缀
	if idx := strings.IndexAny(s, ":@"); idx > 0 {
		s = s[:idx]
	}
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.TrimSpace(s)

	// 常见官方/IDE 别名归一化
	aliasReplacements := []struct {
		prefix string
		target string
	}{
		{"claude-4.6-opus", "claude-opus-4-5"},
		{"claude-4-6-opus", "claude-opus-4-5"},
		{"claude-opus-4.6", "claude-opus-4-5"},
		{"claude-opus-4-6", "claude-opus-4-5"},
		{"claude-4.5-opus", "claude-opus-4-5"},
		{"claude-4-5-opus", "claude-opus-4-5"},
		{"claude-opus-4.5", "claude-opus-4-5"},
		{"claude-4.1-opus", "claude-opus-4-1"},
		{"claude-4-1-opus", "claude-opus-4-1"},
		{"claude-opus-4.1", "claude-opus-4-1"},
		{"claude-4-opus", "claude-opus-4"},
		{"claude-4.0-opus", "claude-opus-4"},
		{"claude-4.6-sonnet", "claude-sonnet-4-5"},
		{"claude-4-6-sonnet", "claude-sonnet-4-5"},
		{"claude-sonnet-4.6", "claude-sonnet-4-5"},
		{"claude-sonnet-4-6", "claude-sonnet-4-5"},
		{"claude-4.5-sonnet", "claude-sonnet-4-5"},
		{"claude-4-5-sonnet", "claude-sonnet-4-5"},
		{"claude-sonnet-4.5", "claude-sonnet-4-5"},
		{"claude-4-sonnet", "claude-sonnet-4"},
		{"claude-4.0-sonnet", "claude-sonnet-4"},
		{"claude-3.7-sonnet", "claude-3-7-sonnet"},
		{"claude-sonnet-3.7", "claude-3-7-sonnet"},
		{"claude-sonnet-3-7", "claude-3-7-sonnet"},
		{"claude-3.5-sonnet", "claude-3-5-sonnet"},
		{"claude-sonnet-3.5", "claude-3-5-sonnet"},
		{"claude-sonnet-3-5", "claude-3-5-sonnet"},
		{"claude-4.5-haiku", "claude-haiku-4-5"},
		{"claude-4-5-haiku", "claude-haiku-4-5"},
		{"claude-haiku-4.5", "claude-haiku-4-5"},
		{"claude-3.5-haiku", "claude-3-5-haiku"},
		{"claude-haiku-3.5", "claude-3-5-haiku"},
		{"claude-haiku-3-5", "claude-3-5-haiku"},
		{"deepseek-reasoner", "deepseek-r1"},
		{"deepseek-chat", "deepseek-v3"},
		{"qwen-3-coder", "qwen3-coder"},
		{"qwen-3", "qwen3"},
		{"qwen-2.5-coder", "qwen2.5-coder"},
		{"qwen-2.5", "qwen2.5"},
		{"moonshot-kimi-k2", "kimi-k2"},
		{"grok-code-fast", "grok-4-fast"},
		{"glm-4.6", "glm-4.5"},
	}
	for _, rep := range aliasReplacements {
		if hasModelPrefix(s, rep.prefix) {
			return rep.target + s[len(rep.prefix):]
		}
	}
	return s
}

func hasModelPrefix(model, prefix string) bool {
	if !strings.HasPrefix(model, prefix) {
		return false
	}
	if len(model) == len(prefix) {
		return true
	}
	next := model[len(prefix)]
	return next == '-' || next == '.' || next == '_' || next == '/' || next == ':'
}

// LookupPrice 按内置单价表精确或规范化前缀匹配模型单价；未知模型返回兜底估算并标记 Estimated=true
func LookupPrice(model string) ModelPrice {
	return LookupPriceWithOverrides(model, nil)
}

// PriceResolver 预编译用户自定义单价覆盖索引，并按模型原串记忆化查表，用于 BuildLedger 批量计算时零重复分配快速查表
type PriceResolver struct {
	rawOverrides  map[string]ModelPrice
	normOverrides map[string]ModelPrice
	sortedKeys    []string
	resolved      map[string]ModelPrice
}

// NewPriceResolver 构建可复用的高性能模型单价解析器
func NewPriceResolver(overrides map[string]ModelPrice) *PriceResolver {
	r := &PriceResolver{
		resolved: make(map[string]ModelPrice, 16),
	}
	if len(overrides) == 0 {
		return r
	}
	r.rawOverrides = make(map[string]ModelPrice, len(overrides))
	for k, v := range overrides {
		if lk := strings.ToLower(strings.TrimSpace(k)); lk != "" {
			cp := sanitizePrice(v)
			cp.Custom = true
			cp.Estimated = false
			r.rawOverrides[lk] = cp
		}
	}
	r.normOverrides = normalizeOverrideMap(overrides)
	r.sortedKeys = make([]string, 0, len(r.normOverrides))
	for k := range r.normOverrides {
		r.sortedKeys = append(r.sortedKeys, k)
	}
	sort.Slice(r.sortedKeys, func(i, j int) bool {
		if len(r.sortedKeys[i]) != len(r.sortedKeys[j]) {
			return len(r.sortedKeys[i]) > len(r.sortedKeys[j])
		}
		return r.sortedKeys[i] < r.sortedKeys[j]
	})
	return r
}

// Lookup 解析指定模型 ID 的生效单价（单次解析后在解析器内 O(1) 记忆化复用）
func (r *PriceResolver) Lookup(model string) ModelPrice {
	if r != nil {
		if p, ok := r.resolved[model]; ok {
			return p
		}
	}
	p := r.lookupUncached(model)
	if r != nil {
		if r.resolved == nil {
			r.resolved = make(map[string]ModelPrice, 16)
		}
		r.resolved[model] = p
	}
	return p
}

func (r *PriceResolver) lookupUncached(model string) ModelPrice {
	rawLower := strings.ToLower(strings.TrimSpace(model))
	norm := NormalizeModelID(model)

	if r != nil && len(r.normOverrides) > 0 {
		if rawLower != "" {
			if p, ok := r.rawOverrides[rawLower]; ok {
				return p
			}
		}
		if norm != "" {
			if p, ok := r.normOverrides[norm]; ok {
				return p
			}
		}
		for _, k := range r.sortedKeys {
			if (norm != "" && hasModelPrefix(norm, k)) || (rawLower != "" && hasModelPrefix(rawLower, k)) {
				return r.normOverrides[k]
			}
		}
	}

	if norm == "" || norm == "auto" || norm == "default" || norm == "unknown" {
		fb := fallbackDefaultPrice
		if norm != "" {
			fb.Model = norm
		}
		return fb
	}
	if p, ok := builtinByID[norm]; ok {
		return p
	}
	for _, p := range builtinSortedPrefix {
		if hasModelPrefix(norm, p.Model) {
			return p
		}
	}
	if p, ok := lookupByFamilyHeuristic(norm); ok {
		return p
	}
	fb := fallbackDefaultPrice
	fb.Model = norm
	return fb
}

// LookupPriceWithOverrides 优先匹配用户自定义单价覆盖，再匹配内置单价表，最后退化到合理兜底估算
func LookupPriceWithOverrides(model string, overrides map[string]ModelPrice) ModelPrice {
	return NewPriceResolver(overrides).Lookup(model)
}

func lookupByFamilyHeuristic(norm string) (ModelPrice, bool) {
	switch {
	case strings.Contains(norm, "claude"):
		switch {
		case strings.Contains(norm, "opus"):
			p := builtinByID["claude-opus-4-5"]
			p.Estimated = true
			return p, true
		case strings.Contains(norm, "haiku"):
			p := builtinByID["claude-haiku-4-5"]
			p.Estimated = true
			return p, true
		default:
			p := builtinByID["claude-sonnet-4-5"]
			p.Estimated = true
			return p, true
		}
	case strings.Contains(norm, "gemini"):
		if strings.Contains(norm, "flash") {
			p := builtinByID["gemini-2.5-flash"]
			p.Estimated = true
			return p, true
		}
		p := builtinByID["gemini-2.5-pro"]
		p.Estimated = true
		return p, true
	case strings.Contains(norm, "gpt-5"):
		if strings.Contains(norm, "mini") {
			p := builtinByID["gpt-5-mini"]
			p.Estimated = true
			return p, true
		}
		p := builtinByID["gpt-5"]
		p.Estimated = true
		return p, true
	case strings.Contains(norm, "grok"):
		if strings.Contains(norm, "mini") || strings.Contains(norm, "fast") {
			p := builtinByID["grok-4-fast"]
			p.Estimated = true
			return p, true
		}
		p := builtinByID["grok-4"]
		p.Estimated = true
		return p, true
	case strings.Contains(norm, "deepseek"):
		if strings.Contains(norm, "r1") || strings.Contains(norm, "reason") {
			p := builtinByID["deepseek-r1"]
			p.Estimated = true
			return p, true
		}
		p := builtinByID["deepseek-v3"]
		p.Estimated = true
		return p, true
	case strings.Contains(norm, "qwen"):
		p := builtinByID["qwen3-coder"]
		p.Estimated = true
		return p, true
	case strings.Contains(norm, "kimi"):
		p := builtinByID["kimi-k2"]
		p.Estimated = true
		return p, true
	case strings.Contains(norm, "glm"):
		p := builtinByID["glm-4.5"]
		p.Estimated = true
		return p, true
	case strings.Contains(norm, "minimax"):
		p := builtinByID["minimax-m2"]
		p.Estimated = true
		return p, true
	default:
		return ModelPrice{}, false
	}
}

// normalizedTokenUsage 表示按统一包含口径拆解后的互斥 Token 分项：
// 网关上报的 InputTokens 已包含 CacheReadTokens 与 CacheWriteTokens，
// OutputTokens 已包含 ReasoningTokens；同时兼容旧来源仅报缓存/推理分项的情况。
type normalizedTokenUsage struct {
	TotalInput         int64
	NonCachedInput     int64
	CacheRead          int64
	CacheWrite         int64
	TotalOutput        int64
	NonReasoningOutput int64
	Reasoning          int64
	TotalTokens        int64
}

func normalizeUsageBreakdown(inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens, reasoningTokens int64) normalizedTokenUsage {
	inTok := clampNonNegInt64(inputTokens)
	outTok := clampNonNegInt64(outputTokens)
	cacheRead := clampNonNegInt64(cacheReadTokens)
	cacheWrite := clampNonNegInt64(cacheWriteTokens)
	reasonTok := clampNonNegInt64(reasoningTokens)

	cachedSum := cacheRead + cacheWrite
	totalInput := inTok
	if cachedSum > totalInput {
		totalInput = cachedSum
	}
	nonCachedInput := totalInput - cachedSum
	if nonCachedInput < 0 {
		nonCachedInput = 0
	}

	totalOutput := outTok
	if reasonTok > totalOutput {
		totalOutput = reasonTok
	}
	nonReasoningOutput := totalOutput - reasonTok
	if nonReasoningOutput < 0 {
		nonReasoningOutput = 0
	}

	return normalizedTokenUsage{
		TotalInput:         totalInput,
		NonCachedInput:     nonCachedInput,
		CacheRead:          cacheRead,
		CacheWrite:         cacheWrite,
		TotalOutput:        totalOutput,
		NonReasoningOutput: nonReasoningOutput,
		Reasoning:          reasonTok,
		TotalTokens:        totalInput + totalOutput,
	}
}

// ComputeTokenCost 按互斥拆分口径计算指定 Token 细项对应的估算美元费用以及 Prompt Cache 相比原 Input 价省下的美元。
// InputTokens 已包含 CacheReadTokens + CacheWriteTokens，OutputTokens 已包含 ReasoningTokens，杜绝重复计价。
func ComputeTokenCost(price ModelPrice, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens, reasoningTokens int64) (totalUSD float64, cacheSavedUSD float64) {
	u := normalizeUsageBreakdown(inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens, reasoningTokens)
	p := sanitizePrice(price)
	reasonRate := p.ReasoningPerM
	if reasonRate <= 0 {
		reasonRate = p.OutputPerM
	}

	const perMillion = 1_000_000.0
	inputCost := (float64(u.NonCachedInput) / perMillion) * p.InputPerM
	cacheReadCost := (float64(u.CacheRead) / perMillion) * p.CacheReadPerM
	cacheWriteCost := (float64(u.CacheWrite) / perMillion) * p.CacheWritePerM
	outputCost := (float64(u.NonReasoningOutput) / perMillion) * p.OutputPerM
	reasoningCost := (float64(u.Reasoning) / perMillion) * reasonRate
	totalUSD = inputCost + cacheReadCost + cacheWriteCost + outputCost + reasoningCost

	if u.CacheRead > 0 && p.InputPerM > p.CacheReadPerM {
		cacheSavedUSD = (float64(u.CacheRead) / perMillion) * (p.InputPerM - p.CacheReadPerM)
	}
	return totalUSD, cacheSavedUSD
}

// CustomPricingPath 返回自定义模型单价覆盖文件的规范路径（<dataDir>/config/model_pricing.json）
func CustomPricingPath(dataDir string) string {
	base := strings.TrimSpace(dataDir)
	if base == "" {
		return ""
	}
	return filepath.Join(base, "config", "model_pricing.json")
}

// LoadCustomPricing 从 <dataDir>/config/model_pricing.json 加载用户自定义模型单价覆盖；文件不存在返回空映射
func LoadCustomPricing(dataDir string) (map[string]ModelPrice, error) {
	path := CustomPricingPath(dataDir)
	if path == "" {
		return map[string]ModelPrice{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]ModelPrice{}, nil
		}
		return map[string]ModelPrice{}, fmt.Errorf("read model_pricing.json: %w", err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return map[string]ModelPrice{}, nil
	}

	var file CustomPricingFile
	if uerr := json.Unmarshal([]byte(trimmed), &file); uerr == nil && file.Models != nil {
		return normalizeOverrideMap(file.Models), nil
	}

	// 兼容直接平铺的 map[string]ModelPrice 格式
	var flat map[string]ModelPrice
	if uerr := json.Unmarshal([]byte(trimmed), &flat); uerr != nil {
		return map[string]ModelPrice{}, fmt.Errorf("parse model_pricing.json: %w", uerr)
	}
	return normalizeOverrideMap(flat), nil
}

// SaveCustomPricing 以临时文件 + .bak 原子方式将用户自定义模型单价覆盖写入 <dataDir>/config/model_pricing.json
func SaveCustomPricing(dataDir string, overrides map[string]ModelPrice) error {
	path := CustomPricingPath(dataDir)
	if path == "" {
		return fmt.Errorf("dataDir cannot be empty")
	}
	cleaned := normalizeOverrideMap(overrides)
	doc := CustomPricingFile{
		Version:   1,
		UpdatedAt: time.Now().UTC(),
		Models:    cleaned,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal model_pricing.json: %w", err)
	}
	raw = append(raw, '\n')
	return appcfg.AtomicWriteFile(path, raw, 0o600)
}

func normalizeOverrideMap(in map[string]ModelPrice) map[string]ModelPrice {
	out := make(map[string]ModelPrice, len(in))
	for k, v := range in {
		key := NormalizeModelID(k)
		if key == "" {
			key = NormalizeModelID(v.Model)
		}
		if key == "" {
			continue
		}
		cp := sanitizePrice(v)
		cp.Model = key
		cp.Custom = true
		cp.Estimated = false
		out[key] = cp
	}
	return out
}

func sanitizePrice(p ModelPrice) ModelPrice {
	clamp := func(v float64) float64 {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0
		}
		return v
	}
	p.InputPerM = clamp(p.InputPerM)
	p.OutputPerM = clamp(p.OutputPerM)
	p.CacheReadPerM = clamp(p.CacheReadPerM)
	p.CacheWritePerM = clamp(p.CacheWritePerM)
	p.ReasoningPerM = clamp(p.ReasoningPerM)
	return p
}
