package gateway

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"agent_deck/internal/drivers/protocols/gemini"
	"agent_deck/internal/drivers/protocols/ir"
)

const (
	maxGeminiThoughtSigEntries = 1024
	geminiThoughtSigIDMarker   = "__gts_"
)

// encodeGeminiCallIDWithSig 将 Gemini 3 的 thoughtSignature 以纯 [A-Za-z0-9_-] 编码无损嵌入 tool_use.id，
// 使得客户端回传的历史消息即使在网关重启、热刷新或内存缓存清空后仍可无状态精准恢复签名。
func encodeGeminiCallIDWithSig(baseID, sig string) string {
	sig = strings.TrimSpace(sig)
	if sig == "" {
		return baseID
	}
	if strings.Contains(baseID, geminiThoughtSigIDMarker) {
		return baseID
	}
	return baseID + geminiThoughtSigIDMarker + base64.RawURLEncoding.EncodeToString([]byte(sig))
}

// decodeGeminiCallIDWithSig 从携带内嵌签名的 tool_use.id 还原原始 callID 与 thoughtSignature
func decodeGeminiCallIDWithSig(rawID string) (cleanID, sig string) {
	idx := strings.LastIndex(rawID, geminiThoughtSigIDMarker)
	if idx <= 0 {
		return rawID, ""
	}
	b, err := base64.RawURLEncoding.DecodeString(rawID[idx+len(geminiThoughtSigIDMarker):])
	if err != nil || len(b) == 0 {
		return rawID, ""
	}
	return rawID[:idx], string(b)
}

var (
	geminiThoughtSigMu    sync.RWMutex
	geminiThoughtSigByKey = map[string]string{}
	geminiThoughtSigOrder = make([]string, 0, maxGeminiThoughtSigEntries)
)

func geminiThoughtSigFallbackKey(name string, args map[string]any) string {
	return "fn:" + strings.TrimSpace(name) + "|" + marshalArgumentsJSON(args)
}

func rememberGeminiThoughtSignature(callID, name string, args map[string]any, sig string) {
	sig = strings.TrimSpace(sig)
	if sig == "" {
		return
	}
	storeKey := func(k string) {
		if k == "" {
			return
		}
		if _, exists := geminiThoughtSigByKey[k]; !exists {
			if len(geminiThoughtSigOrder) >= maxGeminiThoughtSigEntries {
				evict := geminiThoughtSigOrder[0]
				geminiThoughtSigOrder = geminiThoughtSigOrder[1:]
				delete(geminiThoughtSigByKey, evict)
			}
			geminiThoughtSigOrder = append(geminiThoughtSigOrder, k)
		}
		geminiThoughtSigByKey[k] = sig
	}
	geminiThoughtSigMu.Lock()
	defer geminiThoughtSigMu.Unlock()
	if id := strings.TrimSpace(callID); id != "" {
		storeKey("id:" + id)
	}
	if strings.TrimSpace(name) != "" {
		storeKey(geminiThoughtSigFallbackKey(name, args))
	}
}

func lookupGeminiThoughtSignature(callID, name string, args map[string]any) string {
	geminiThoughtSigMu.RLock()
	defer geminiThoughtSigMu.RUnlock()
	if id := strings.TrimSpace(callID); id != "" {
		if sig := geminiThoughtSigByKey["id:"+id]; sig != "" {
			return sig
		}
	}
	if strings.TrimSpace(name) != "" {
		if sig := geminiThoughtSigByKey[geminiThoughtSigFallbackKey(name, args)]; sig != "" {
			return sig
		}
	}
	return ""
}

// AnthropicToGeminiReq 将 Anthropic Messages 请求转换为 Google Gemini generateContent 请求
func AnthropicToGeminiReq(body []byte, targetModel string) ([]byte, error) {
	req, err := decodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Anthropic request body: %w", err)
	}

	model := strings.TrimSpace(targetModel)
	if model == "" {
		model = strings.TrimSpace(asString(req["model"]))
	}

	out := map[string]any{}

	// 按官方 SDK 契约构造 systemInstruction: {role:"user", parts:[{text:...}]}
	sysParts := make([]string, 0, 2)
	if s := extractAnthropicSystemText(req["system"]); s != "" {
		sysParts = append(sysParts, s)
	}

	rawMsgs := asSlice(req["messages"])
	leadingSystemCount := 0
	for _, rawMsg := range rawMsgs {
		msg := asMap(rawMsg)
		if msg == nil || asString(msg["role"]) != "system" {
			break
		}
		leadingSystemCount++
		if s := extractAnthropicSystemText(msg["content"]); s != "" {
			sysParts = append(sysParts, s)
		}
	}
	if len(sysParts) > 0 {
		out["systemInstruction"] = map[string]any{
			"role": "user",
			"parts": []any{
				map[string]any{"text": strings.Join(sysParts, "\n\n")},
			},
		}
	}

	// 预先收集所有 tool_use 的 id -> name 映射，供 Gemini functionResponse 填回函数名
	toolNameByID := make(map[string]string)
	for _, rawMsg := range rawMsgs {
		msg := asMap(rawMsg)
		if msg == nil || asString(msg["role"]) != "assistant" {
			continue
		}
		for _, rawBlock := range asSlice(msg["content"]) {
			block := asMap(rawBlock)
			if block != nil && asString(block["type"]) == "tool_use" {
				id := asString(block["id"])
				name := asString(block["name"])
				if id != "" && name != "" {
					toolNameByID[id] = name
				}
			}
		}
	}

	// 转换对话历史并合并相邻同角色消息，满足 Gemini user/model 交替约束
	contents := make([]map[string]any, 0, len(rawMsgs))
	for i := leadingSystemCount; i < len(rawMsgs); i++ {
		msg := asMap(rawMsgs[i])
		if msg == nil {
			continue
		}
		geminiRole := "user"
		if asString(msg["role"]) == "assistant" {
			geminiRole = "model"
		}
		parts := convertAnthropicContentToGeminiParts(msg["content"], toolNameByID, model)
		if len(parts) == 0 {
			continue
		}
		if len(contents) > 0 && asString(contents[len(contents)-1]["role"]) == geminiRole {
			existing := asSlice(contents[len(contents)-1]["parts"])
			contents[len(contents)-1]["parts"] = append(existing, parts...)
		} else {
			contents = append(contents, map[string]any{
				"role":  geminiRole,
				"parts": parts,
			})
		}
	}
	out["contents"] = contents

	if genCfg := buildGeminiGenerationConfig(req, model); len(genCfg) > 0 {
		out["generationConfig"] = genCfg
	}

	if err := validateForcedFunction(req); err != nil {
		return nil, err
	}
	if tools := asSlice(req["tools"]); len(tools) > 0 {
		decls := make([]any, 0, len(tools))
		schemaBudget := gemini.NewSchemaBudget(gemini.MaxRequestSchemaBytes)
		for _, rawTool := range tools {
			t := asMap(rawTool)
			if t == nil || isAnthropicServerToolType(asString(t["type"])) {
				continue
			}
			name := asString(t["name"])
			if name == "" {
				continue
			}
			decl := map[string]any{
				"name": name,
			}
			if desc := asString(t["description"]); desc != "" {
				decl["description"] = desc
			}
			if schema := asMap(t["input_schema"]); len(schema) > 0 {
				params, err := gemini.SanitizeSchemaWithBudget(schema, schemaBudget)
				if err != nil {
					return nil, err
				}
				decl["parameters"] = params
			}
			decls = append(decls, decl)
		}
		if len(decls) > 0 {
			out["tools"] = []any{
				map[string]any{"functionDeclarations": decls},
			}
		}
	}

	if toolCfg := mapAnthropicToolChoiceToGemini(req["tool_choice"]); toolCfg != nil {
		out["toolConfig"] = toolCfg
	}

	return json.Marshal(out)
}

// convertAnthropicContentToGeminiParts 将 Anthropic content 转为 Gemini parts 列表
func convertAnthropicContentToGeminiParts(content any, toolNameByID map[string]string, model string) []any {
	if s, ok := content.(string); ok {
		if s == "" {
			return nil
		}
		return []any{map[string]any{"text": s}}
	}
	blocks := asSlice(content)
	if len(blocks) == 0 {
		return nil
	}
	parts := make([]any, 0, len(blocks))
	pendingThoughtSig := ""
	pendingEmptyThoughtSig := ""
	attachedTurnFC := false
	needsGemini3Sig := gemini.IsGemini3OrNewer(model)
	isForeignGatewaySig := func(sig string) bool {
		return strings.HasPrefix(sig, responsesEncryptedSigPrefix) || strings.HasPrefix(sig, anthropicNativeSigPrefix)
	}
	flushPendingEmptySig := func() {
		if pendingEmptyThoughtSig != "" {
			parts = append(parts, map[string]any{"thought": true, "thoughtSignature": pendingEmptyThoughtSig})
			pendingEmptyThoughtSig = ""
		}
	}
	for _, rawBlock := range blocks {
		block := asMap(rawBlock)
		if block == nil {
			continue
		}
		kind := asString(block["type"])
		if kind != "text" && kind != "thinking" {
			flushPendingEmptySig()
		}
		switch kind {
		case "thinking":
			sig := asString(block["signature"])
			if original, ok := strings.CutPrefix(sig, ir.GeminiPartSignature); ok {
				flushPendingEmptySig()
				parts = append(parts, map[string]any{"text": "", "thoughtSignature": original})
				continue
			}
			if original, ok := strings.CutPrefix(sig, ir.GeminiTextSignature); ok {
				flushPendingEmptySig()
				pendingEmptyThoughtSig = original
				continue
			}
			if original, ok := strings.CutPrefix(sig, ir.GeminiThoughtSignature); ok {
				flushPendingEmptySig()
				parts = append(parts, map[string]any{"thought": true, "text": asString(block["thinking"]), "thoughtSignature": original})
				continue
			}
			if isForeignGatewaySig(sig) {
				sig = ""
			}
			if t := asString(block["thinking"]); t != "" {
				flushPendingEmptySig()
				if sig != "" {
					pendingThoughtSig = sig
				}
				p := map[string]any{"thought": true, "text": t}
				if sig != "" {
					p["thoughtSignature"] = sig
				}
				parts = append(parts, p)
			} else if sig != "" {
				flushPendingEmptySig()
				pendingEmptyThoughtSig = sig
				pendingThoughtSig = sig
			}
		case "text":
			if t := asString(block["text"]); t != "" {
				p := map[string]any{"text": t}
				// 将紧邻前置的空 thinking 签名载体精确绑定回该普通文本 Part，并清空 pending，避免漏传或串绑到后续 functionCall。
				if pendingEmptyThoughtSig != "" {
					p["thoughtSignature"] = pendingEmptyThoughtSig
					pendingEmptyThoughtSig = ""
					pendingThoughtSig = ""
				}
				parts = append(parts, p)
			}
		case "image":
			src := asMap(block["source"])
			if src == nil {
				continue
			}
			if asString(src["type"]) == "url" {
				if u := asString(src["url"]); u != "" {
					mediaType := asString(src["media_type"])
					if mediaType == "" {
						mediaType = "image/png"
					}
					parts = append(parts, map[string]any{
						"fileData": map[string]any{"mimeType": mediaType, "fileUri": u},
					})
				}
			} else if data := asString(src["data"]); data != "" {
				mediaType := asString(src["media_type"])
				if mediaType == "" {
					mediaType = "image/png"
				}
				parts = append(parts, map[string]any{
					"inlineData": map[string]any{"mimeType": mediaType, "data": data},
				})
			}
		case "tool_use":
			fcName := asString(block["name"])
			fcArgs := asMapOrEmpty(block["input"])
			rawID := asString(block["id"])
			cleanID, embeddedSig := decodeGeminiCallIDWithSig(rawID)
			fc := map[string]any{
				"name": fcName,
				"args": fcArgs,
			}
			if cleanID != "" && !strings.HasPrefix(cleanID, "toolu_synth_") && !strings.HasPrefix(cleanID, "toolu_gem_") {
				fc["id"] = cleanID
			}
			part := map[string]any{"functionCall": fc}
			// 按 Gemini 3 官方契约回传 thoughtSignature：优先取块内字段 / tool_use.id 无状态载体 / 内存缓存 / 本轮 thinking 签名
			sig := strings.TrimSpace(asString(block["thought_signature"]))
			if sig == "" {
				sig = strings.TrimSpace(asString(block["thoughtSignature"]))
			}
			if sig == "" {
				sig = embeddedSig
			}
			if sig == "" {
				sig = lookupGeminiThoughtSignature(rawID, fcName, fcArgs)
			}
			if sig == "" && cleanID != rawID {
				sig = lookupGeminiThoughtSignature(cleanID, fcName, fcArgs)
			}
			if isForeignGatewaySig(sig) {
				sig = ""
			}
			if sig != "" {
				if pendingEmptyThoughtSig != "" && pendingEmptyThoughtSig != sig {
					flushPendingEmptySig()
				}
				pendingEmptyThoughtSig = ""
			} else if pendingEmptyThoughtSig != "" {
				sig = pendingEmptyThoughtSig
				pendingEmptyThoughtSig = ""
				pendingThoughtSig = ""
			} else if !attachedTurnFC && pendingThoughtSig != "" {
				sig = pendingThoughtSig
			}
			if sig == "" && !attachedTurnFC && needsGemini3Sig {
				sig = gemini.SkipThoughtSignatureValidator
			}
			if sig != "" {
				part["thoughtSignature"] = sig
			}
			attachedTurnFC = true
			parts = append(parts, part)
		case "tool_result":
			rawCallID := asString(block["tool_use_id"])
			cleanCallID, _ := decodeGeminiCallIDWithSig(rawCallID)
			name := toolNameByID[rawCallID]
			if name == "" && cleanCallID != rawCallID {
				name = toolNameByID[cleanCallID]
			}
			if name == "" {
				name = "tool"
			}
			text := extractToolResultText(block["content"])
			respBody := map[string]any{"result": text}
			if asBool(block["is_error"]) {
				respBody = map[string]any{"error": text}
			}
			fr := map[string]any{
				"name":     name,
				"response": respBody,
			}
			if cleanCallID != "" && !strings.HasPrefix(cleanCallID, "toolu_synth_") && !strings.HasPrefix(cleanCallID, "toolu_gem_") {
				fr["id"] = cleanCallID
			}
			parts = append(parts, map[string]any{"functionResponse": fr})
		}
	}
	flushPendingEmptySig()
	return parts
}

// asMapOrEmpty 确保工具参数为非空 map，避免序列化出 null
func asMapOrEmpty(v any) map[string]any {
	if m := asMap(v); m != nil {
		return m
	}
	return map[string]any{}
}

// buildGeminiGenerationConfig 构造 Gemini generationConfig 及 thinkingConfig
func buildGeminiGenerationConfig(req map[string]any, model string) map[string]any {
	cfg := map[string]any{}
	if maxTokens, ok := asInt64(req["max_tokens"]); ok && maxTokens > 0 {
		cfg["maxOutputTokens"] = maxTokens
	}
	if v, ok := req["temperature"]; ok && v != nil {
		cfg["temperature"] = v
	}
	if v, ok := req["top_p"]; ok && v != nil {
		cfg["topP"] = v
	}
	if v, ok := req["top_k"]; ok && v != nil {
		cfg["topK"] = v
	}
	if v, ok := req["stop_sequences"]; ok && v != nil {
		cfg["stopSequences"] = v
	}
	if tc := buildGeminiThinkingConfig(req, model); len(tc) > 0 {
		cfg["thinkingConfig"] = tc
	}
	return cfg
}

// buildGeminiThinkingConfig 按模型代际将 Anthropic thinking 映射为 Gemini thinkingConfig
func buildGeminiThinkingConfig(req map[string]any, model string) map[string]any {
	if !gemini.SupportsThinking(model) {
		return nil
	}
	effort := resolveReasoningEffort(req)
	thinking := asMap(req["thinking"])
	if effort == "" && thinking == nil {
		return nil
	}
	name := baseModelName(model)
	if asString(thinking["type"]) == "disabled" {
		if strings.HasPrefix(name, "gemini-2.5-flash") {
			return map[string]any{"thinkingBudget": 0}
		}
		return nil
	}
	if effort == "" {
		return nil
	}

	if gemini.IsGemini3OrNewer(name) {
		level := "high"
		switch effort {
		case "minimal":
			if strings.Contains(name, "pro") {
				level = "low"
			} else {
				level = "minimal"
			}
		case "low":
			level = "low"
		case "medium":
			if strings.HasPrefix(name, "gemini-3-pro") {
				level = "high"
			} else {
				level = "medium"
			}
		}
		return map[string]any{
			"thinkingLevel":   level,
			"includeThoughts": true,
		}
	}

	budget := int64(8192)
	if b, ok := asInt64(thinking["budget_tokens"]); ok && b > 0 {
		budget = b
	} else {
		switch effort {
		case "minimal", "low":
			budget = 1024
		case "medium":
			budget = 8192
		default:
			budget = 24576
		}
	}
	budget = gemini.ClampThinkingBudget(name, budget)
	return map[string]any{
		"thinkingBudget":  budget,
		"includeThoughts": true,
	}
}

// mapAnthropicToolChoiceToGemini 映射 Anthropic tool_choice 到 Gemini toolConfig
func mapAnthropicToolChoiceToGemini(raw any) map[string]any {
	m := asMap(raw)
	if m == nil {
		return nil
	}
	switch asString(m["type"]) {
	case "auto":
		return map[string]any{"functionCallingConfig": map[string]any{"mode": "AUTO"}}
	case "any":
		return map[string]any{"functionCallingConfig": map[string]any{"mode": "ANY"}}
	case "none":
		return map[string]any{"functionCallingConfig": map[string]any{"mode": "NONE"}}
	case "tool":
		name := asString(m["name"])
		if name == "" {
			return nil
		}
		return map[string]any{
			"functionCallingConfig": map[string]any{
				"mode":                 "ANY",
				"allowedFunctionNames": []string{name},
			},
		}
	default:
		return nil
	}
}

// partThoughtSignature 兼容 camelCase thoughtSignature 与 snake_case thought_signature
func partThoughtSignature(part map[string]any) string {
	if sig := strings.TrimSpace(asString(part["thoughtSignature"])); sig != "" {
		return sig
	}
	return strings.TrimSpace(asString(part["thought_signature"]))
}

// extractGeminiUsage 从 Gemini usageMetadata 提取统一 Usage
func extractGeminiUsage(raw any) Usage {
	u := asMap(raw)
	if u == nil {
		return Usage{}
	}
	var out Usage
	promptTokens, _ := asInt64(u["promptTokenCount"])
	toolPromptTokens, _ := asInt64(u["toolUsePromptTokenCount"])
	out.InputTokens = promptTokens + toolPromptTokens
	candidatesTokens, _ := asInt64(u["candidatesTokenCount"])
	out.ReasoningTokens, _ = asInt64(u["thoughtsTokenCount"])
	out.CacheReadTokens, _ = asInt64(u["cachedContentTokenCount"])
	out.OutputTokens = candidatesTokens + out.ReasoningTokens
	if out.OutputTokens == 0 {
		if total, ok := asInt64(u["totalTokenCount"]); ok && total > out.InputTokens {
			out.OutputTokens = total - out.InputTokens
		}
	}
	return out
}

// mapGeminiFinishReasonToAnthropic 映射 Gemini finishReason 到 Anthropic stop_reason
func mapGeminiFinishReasonToAnthropic(reason string, hasToolUse bool) string {
	switch reason {
	case "MAX_TOKENS":
		return "max_tokens"
	case "SAFETY", "RECITATION", "SPII", "BLOCKLIST", "PROHIBITED_CONTENT",
		"IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "LANGUAGE":
		return "refusal"
	default:
		if hasToolUse {
			return "tool_use"
		}
		return "end_turn"
	}
}

// GeminiToAnthropicResp 将 Gemini 非流式响应转换为 Anthropic Messages 响应
func GeminiToAnthropicResp(body []byte, reqModel string) ([]byte, Usage, error) {
	resp, err := decodeJSONMap(body)
	if err != nil {
		return nil, Usage{}, fmt.Errorf("failed to parse Gemini response: %w", err)
	}

	usage := extractGeminiUsage(resp["usageMetadata"])
	msgID := asString(resp["responseId"])
	if msgID == "" {
		msgID = nextSynthID("msg")
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = asString(resp["modelVersion"])
	}

	if pf := asMap(resp["promptFeedback"]); pf != nil {
		if blockReason := asString(pf["blockReason"]); blockReason != "" {
			out := map[string]any{
				"id":            msgID,
				"type":          "message",
				"role":          "assistant",
				"content":       []any{map[string]any{"type": "text", "text": "Request blocked by Gemini safety filters: " + blockReason}},
				"model":         model,
				"stop_reason":   "refusal",
				"stop_sequence": nil,
				"usage":         buildAnthropicUsageMap(usage),
			}
			encoded, merr := json.Marshal(out)
			return encoded, usage, merr
		}
	}

	content := make([]any, 0, 4)
	hasToolUse := false
	finishReason := ""

	if candidates := asSlice(resp["candidates"]); len(candidates) > 0 {
		if cand := asMap(candidates[0]); cand != nil {
			finishReason = asString(cand["finishReason"])
			if candContent := asMap(cand["content"]); candContent != nil {
				for _, rawPart := range asSlice(candContent["parts"]) {
					part := asMap(rawPart)
					if part == nil {
						continue
					}
					if asBool(part["thought"]) {
						sig := partThoughtSignature(part)
						if t := asString(part["text"]); t != "" {
							block := map[string]any{
								"type":     "thinking",
								"thinking": t,
							}
							if sig != "" {
								block["signature"] = ir.GeminiThoughtSignature + sig
							}
							content = append(content, block)
						} else if sig != "" {

							content = append(content, map[string]any{
								"type":      "thinking",
								"thinking":  "",
								"signature": ir.GeminiThoughtSignature + sig,
							})
						}
						continue
					}
					if t := asString(part["text"]); t != "" {
						if sig := partThoughtSignature(part); sig != "" {
							content = append(content, map[string]any{
								"type":      "thinking",
								"thinking":  "",
								"signature": ir.GeminiTextSignature + sig,
							})
						}
						content = append(content, map[string]any{
							"type": "text",
							"text": t,
						})
						continue
					}
					if fc := asMap(part["functionCall"]); fc != nil {
						hasToolUse = true
						callID := asString(fc["id"])
						if callID == "" {
							callID = nextSynthID("toolu_synth")
						}
						fcName := asString(fc["name"])
						fcArgs := asMapOrEmpty(fc["args"])
						sig := partThoughtSignature(part)
						if sig != "" {
							callID = encodeGeminiCallIDWithSig(callID, sig)
							rememberGeminiThoughtSignature(callID, fcName, fcArgs, sig)
						}
						tuBlock := map[string]any{
							"type":  "tool_use",
							"id":    callID,
							"name":  fcName,
							"input": fcArgs,
						}
						if sig != "" {
							tuBlock["thought_signature"] = sig
						}
						content = append(content, tuBlock)
						continue
					}
					if sig := partThoughtSignature(part); sig != "" {
						content = append(content, map[string]any{
							"type":      "thinking",
							"thinking":  "",
							"signature": ir.GeminiPartSignature + sig,
						})
					}
				}
			}
		}
	}

	out := map[string]any{
		"id":            msgID,
		"type":          "message",
		"role":          "assistant",
		"content":       content,
		"model":         model,
		"stop_reason":   mapGeminiFinishReasonToAnthropic(finishReason, hasToolUse),
		"stop_sequence": nil,
		"usage":         buildAnthropicUsageMap(usage),
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, usage, err
	}
	return encoded, usage, nil
}

// StreamGeminiToAnthropic 将 Gemini SSE 流实时转换为 Anthropic Messages SSE 流
func StreamGeminiToAnthropic(upstream io.Reader, w http.ResponseWriter, flusher http.Flusher, reqModel string) (Usage, error) {
	var usage Usage
	msgID := nextSynthID("msg")
	model := strings.TrimSpace(reqModel)
	started := false
	stopped := false
	nextBlockIdx := 0
	activeBlockIdx := -1
	activeKind := ""
	hasToolUse := false
	finishReason := ""

	ensureStarted := func() error {
		if started {
			return nil
		}
		started = true
		return writeSSEEvent(w, flusher, "message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":            msgID,
				"type":          "message",
				"role":          "assistant",
				"content":       []any{},
				"model":         model,
				"stop_reason":   nil,
				"stop_sequence": nil,
				"usage": map[string]any{
					"input_tokens":  0,
					"output_tokens": 0,
				},
			},
		})
	}

	closeActiveBlock := func() error {
		if activeBlockIdx < 0 {
			return nil
		}
		idx := activeBlockIdx
		activeBlockIdx = -1
		activeKind = ""
		return writeSSEEvent(w, flusher, "content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": idx,
		})
	}

	openBlock := func(kind string) error {
		if err := ensureStarted(); err != nil {
			return err
		}
		if activeBlockIdx >= 0 && activeKind == kind {
			return nil
		}
		if err := closeActiveBlock(); err != nil {
			return err
		}
		activeBlockIdx = nextBlockIdx
		nextBlockIdx++
		activeKind = kind
		var cb map[string]any
		if kind == "thinking" {
			cb = map[string]any{"type": "thinking", "thinking": ""}
		} else {
			cb = map[string]any{"type": "text", "text": ""}
		}
		return writeSSEEvent(w, flusher, "content_block_start", map[string]any{
			"type":          "content_block_start",
			"index":         activeBlockIdx,
			"content_block": cb,
		})
	}

	emitFinish := func() error {
		if stopped {
			return nil
		}
		stopped = true
		if err := ensureStarted(); err != nil {
			return err
		}
		if err := closeActiveBlock(); err != nil {
			return err
		}
		stopReason := mapGeminiFinishReasonToAnthropic(finishReason, hasToolUse)
		if err := writeSSEEvent(w, flusher, "message_delta", map[string]any{
			"type": "message_delta",
			"delta": map[string]any{
				"stop_reason":   stopReason,
				"stop_sequence": nil,
			},
			"usage": buildAnthropicUsageMap(usage),
		}); err != nil {
			return err
		}
		return writeSSEEvent(w, flusher, "message_stop", map[string]any{
			"type": "message_stop",
		})
	}

	var irUsage ir.Usage
	err := readSSEStream(upstream, func(ev sseEvent) error {
		data := strings.TrimSpace(ev.Data)
		if data == "" || data == "[DONE]" {
			return nil
		}
		chunk, err := decodeJSONMap([]byte(data))
		if err != nil {
			return nil
		}
		if ev.Event == "error" || chunk["error"] != nil {
			stopped = true
			errMsg := extractStreamErrorMessage(chunk)
			_ = writeSSEEvent(w, flusher, "error", map[string]any{
				"type": "error",
				"error": map[string]any{
					"type":    "api_error",
					"message": errMsg,
				},
			})
			return fmt.Errorf("upstream Gemini stream error: %s", errMsg)
		}
		if !started {
			if id := asString(chunk["responseId"]); id != "" {
				msgID = id
			}
			if model == "" {
				model = asString(chunk["modelVersion"])
			}
		}
		if rawUsage := asMap(chunk["usageMetadata"]); rawUsage != nil {
			promptTokens, _ := asInt64(rawUsage["promptTokenCount"])
			toolPromptTokens, _ := asInt64(rawUsage["toolUsePromptTokenCount"])
			candidatesTokens, _ := asInt64(rawUsage["candidatesTokenCount"])
			thoughtsTokens, _ := asInt64(rawUsage["thoughtsTokenCount"])
			cachedTokens, _ := asInt64(rawUsage["cachedContentTokenCount"])
			totalTokens, _ := asInt64(rawUsage["totalTokenCount"])
			gemini.MergeUsageMetadata(&irUsage, promptTokens, toolPromptTokens, candidatesTokens, thoughtsTokens, cachedTokens, totalTokens)
			usage.InputTokens = irUsage.InputTokens
			usage.OutputTokens = irUsage.OutputTokens
			usage.CacheReadTokens = irUsage.CacheReadTokens
			usage.CacheWriteTokens = irUsage.CacheWriteTokens
			usage.ReasoningTokens = irUsage.ReasoningTokens
		}

		if pf := asMap(chunk["promptFeedback"]); pf != nil {
			if blockReason := asString(pf["blockReason"]); blockReason != "" {
				if err := openBlock("text"); err != nil {
					return err
				}
				if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": activeBlockIdx,
					"delta": map[string]any{
						"type": "text_delta",
						"text": "Request blocked by Gemini safety filters: " + blockReason,
					},
				}); err != nil {
					return err
				}
				finishReason = "SAFETY"
				return emitFinish()
			}
		}

		candidates := asSlice(chunk["candidates"])
		if len(candidates) == 0 {
			return nil
		}
		cand := asMap(candidates[0])
		if cand == nil {
			return nil
		}
		if fr := asString(cand["finishReason"]); fr != "" && fr != "FINISH_REASON_UNSPECIFIED" {
			finishReason = fr
		}
		candContent := asMap(cand["content"])
		if candContent == nil {
			return nil
		}
		for _, rawPart := range asSlice(candContent["parts"]) {
			part := asMap(rawPart)
			if part == nil {
				continue
			}
			if asBool(part["thought"]) {
				if t := asString(part["text"]); t != "" {
					if err := openBlock("thinking"); err != nil {
						return err
					}
					if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": activeBlockIdx,
						"delta": map[string]any{
							"type":     "thinking_delta",
							"thinking": t,
						},
					}); err != nil {
						return err
					}
				}
				if sig := partThoughtSignature(part); sig != "" {
					if err := openBlock("thinking"); err != nil {
						return err
					}
					if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": activeBlockIdx,
						"delta": map[string]any{
							"type":      "signature_delta",
							"signature": ir.GeminiThoughtSignature + sig,
						},
					}); err != nil {
						return err
					}
				}
				continue
			}
			if t := asString(part["text"]); t != "" {
				if sig := partThoughtSignature(part); sig != "" {
					if activeKind == "thinking" {
						if err := closeActiveBlock(); err != nil {
							return err
						}
					}
					if err := openBlock("thinking"); err != nil {
						return err
					}
					if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": activeBlockIdx,
						"delta": map[string]any{
							"type":      "signature_delta",
							"signature": ir.GeminiTextSignature + sig,
						},
					}); err != nil {
						return err
					}
				}
				if err := openBlock("text"); err != nil {
					return err
				}
				if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": activeBlockIdx,
					"delta": map[string]any{
						"type": "text_delta",
						"text": t,
					},
				}); err != nil {
					return err
				}
				continue
			}
			if fc := asMap(part["functionCall"]); fc != nil {
				hasToolUse = true
				if err := ensureStarted(); err != nil {
					return err
				}
				if err := closeActiveBlock(); err != nil {
					return err
				}
				idx := nextBlockIdx
				nextBlockIdx++
				callID := asString(fc["id"])
				if callID == "" {
					callID = nextSynthID("toolu_synth")
				}
				fcName := asString(fc["name"])
				fcArgs := asMapOrEmpty(fc["args"])
				sig := partThoughtSignature(part)
				if sig != "" {
					callID = encodeGeminiCallIDWithSig(callID, sig)
					rememberGeminiThoughtSignature(callID, fcName, fcArgs, sig)
				}
				tuBlock := map[string]any{
					"type":  "tool_use",
					"id":    callID,
					"name":  fcName,
					"input": map[string]any{},
				}
				if sig != "" {
					tuBlock["thought_signature"] = sig
				}
				if err := writeSSEEvent(w, flusher, "content_block_start", map[string]any{
					"type":          "content_block_start",
					"index":         idx,
					"content_block": tuBlock,
				}); err != nil {
					return err
				}
				argsJSON := marshalArgumentsJSON(fcArgs)
				if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": idx,
					"delta": map[string]any{
						"type":         "input_json_delta",
						"partial_json": argsJSON,
					},
				}); err != nil {
					return err
				}
				if err := writeSSEEvent(w, flusher, "content_block_stop", map[string]any{
					"type":  "content_block_stop",
					"index": idx,
				}); err != nil {
					return err
				}
				continue
			}
			if sig := partThoughtSignature(part); sig != "" {
				if activeKind == "thinking" {
					if err := closeActiveBlock(); err != nil {
						return err
					}
				}
				if err := openBlock("thinking"); err != nil {
					return err
				}
				if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": activeBlockIdx,
					"delta": map[string]any{
						"type":      "signature_delta",
						"signature": ir.GeminiPartSignature + sig,
					},
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return usage, err
	}
	if !stopped {
		if finishReason != "" {
			if err := emitFinish(); err != nil {
				return usage, err
			}
		} else {
			errMsg := "upstream Gemini stream terminated prematurely (missing finishReason)"
			_ = writeSSEEvent(w, flusher, "error", map[string]any{
				"type": "error",
				"error": map[string]any{
					"type":    "incomplete_stream",
					"message": errMsg,
				},
			})
			return usage, fmt.Errorf("%s", errMsg)
		}
	}
	return usage, nil
}
