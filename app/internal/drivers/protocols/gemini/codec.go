package gemini

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"agent_deck/internal/drivers/protocols/ir"
)

// Codec 实现官方 Google Gemini generateContent / streamGenerateContent 协议驱动。
type Codec struct{}

// New 创建 Gemini 协议驱动实例。
func New() *Codec {
	return &Codec{}
}

// ParseModelPath 解析 /v1beta/models/{model}:{action} 路径，返回模型名与动作名。
func ParseModelPath(subPath string) (model, action string, ok bool) {
	if !strings.HasPrefix(subPath, "/v1beta/models/") {
		return "", "", false
	}
	tail := strings.TrimPrefix(subPath, "/v1beta/models/")
	colon := strings.LastIndexByte(tail, ':')
	if colon <= 0 || colon >= len(tail)-1 {
		return "", "", false
	}
	return tail[:colon], tail[colon+1:], true
}

func (c *Codec) ID() ir.ProtocolID {
	return ir.ProtocolGemini
}

func (c *Codec) Family() ir.ProtocolFamily {
	return ir.FamilyGemini
}

func (c *Codec) MatchInbound(method, subPath string, query url.Values) (ir.InboundMatch, bool) {
	if method != http.MethodPost {
		return ir.InboundMatch{}, false
	}
	model, action, ok := ParseModelPath(subPath)
	if !ok {
		return ir.InboundMatch{}, false
	}
	isStream := action == "streamGenerateContent" || (query != nil && strings.EqualFold(query.Get("alt"), "sse"))
	return ir.InboundMatch{
		Protocol:  ir.ProtocolGemini,
		PathModel: model,
		IsStream:  isStream,
		Matched:   true,
	}, true
}

func (c *Codec) BuildUpstreamURL(spec ir.UpstreamSpec, targetModel string, isStream, _ bool, rawQuery string) string {
	base := strings.TrimRight(strings.TrimSpace(spec.BaseURL), "/")
	model := strings.TrimPrefix(strings.TrimSpace(targetModel), "models/")
	action := "generateContent"
	if isStream {
		action = "streamGenerateContent"
	}
	var endpoint string
	if ir.HasExplicitAPIVersionPath(base) {
		endpoint = base + "/models/" + model + ":" + action
	} else {
		endpoint = base + "/v1beta/models/" + model + ":" + action
	}
	if isStream {
		vals, _ := url.ParseQuery(rawQuery)
		if vals == nil {
			vals = url.Values{}
		}
		vals.Del("key")
		vals.Set("alt", "sse")
		return endpoint + "?" + vals.Encode()
	}
	return endpoint
}

func (c *Codec) ApplyUpstreamHeaders(req *http.Request, _ http.Header, spec ir.UpstreamSpec, _, isStream bool) {
	req.Header.Set("Content-Type", "application/json")
	if isStream {
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Accept-Encoding", "identity")
	}
	if !ir.HasCustomAuthorization(spec.ExtraHeaders) && spec.APIKey != "" {
		req.Header.Set("x-goog-api-key", spec.APIKey)
	}
	ir.CopyExtraHeaders(req, spec.ExtraHeaders)
}

// PatchSameProtocolBody Gemini 模型由 URL 路径指定，正文零拷贝原样透传。
func (c *Codec) PatchSameProtocolBody(body []byte, _, _ string) []byte {
	return body
}

func (c *Codec) ExtractUsage(body []byte) ir.Usage {
	m, err := ir.DecodeJSONMap(body)
	if err != nil {
		return ir.Usage{}
	}
	return extractUsageMap(m["usageMetadata"])
}

// MergeStreamUsage 从 Gemini SSE 载荷（usageMetadata）中提取并更新 Usage。
func (c *Codec) MergeStreamUsage(data []byte, dst *ir.Usage) {
	if dst == nil {
		return
	}
	m, err := ir.DecodeJSONMap(data)
	if err != nil {
		return
	}
	u := extractUsageMap(m["usageMetadata"])
	if u.InputTokens > 0 || u.OutputTokens > 0 {
		*dst = u
	}
}

func extractUsageMap(raw any) ir.Usage {
	u := ir.AsMap(raw)
	if u == nil {
		return ir.Usage{}
	}
	var out ir.Usage
	out.InputTokens, _ = ir.AsInt64(u["promptTokenCount"])
	candidatesTokens, _ := ir.AsInt64(u["candidatesTokenCount"])
	out.ReasoningTokens, _ = ir.AsInt64(u["thoughtsTokenCount"])
	out.CacheReadTokens, _ = ir.AsInt64(u["cachedContentTokenCount"])
	out.OutputTokens = candidatesTokens + out.ReasoningTokens
	if out.OutputTokens == 0 {
		if total, ok := ir.AsInt64(u["totalTokenCount"]); ok && total > out.InputTokens {
			out.OutputTokens = total - out.InputTokens
		}
	}
	return out
}

func (c *Codec) DecodeRequest(body []byte, model string, isStream bool) (*ir.CanonicalRequest, error) {
	reqMap, err := ir.DecodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode gemini request: %w", err)
	}
	rawTop, err := ir.DecodeRawMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode gemini raw fields: %w", err)
	}

	resolvedModel := strings.TrimPrefix(strings.TrimSpace(model), "models/")
	if resolvedModel == "" {
		resolvedModel = strings.TrimPrefix(strings.TrimSpace(ir.AsString(reqMap["model"])), "models/")
	}

	out := &ir.CanonicalRequest{
		SourceProtocol: ir.ProtocolGemini,
		Model:          resolvedModel,
		Stream:         isStream,
	}

	for _, key := range []string{"systemInstruction", "system_instruction"} {
		if sysInst := ir.AsMap(reqMap[key]); sysInst != nil {
			for _, rawP := range ir.AsSlice(sysInst["parts"]) {
				if pm := ir.AsMap(rawP); pm != nil {
					if t := ir.AsString(pm["text"]); t != "" {
						out.SystemBlocks = append(out.SystemBlocks, ir.SystemBlock{Text: t})
					}
				}
			}
		}
	}

	pendingCallIDsByName := map[string][]string{}
	for _, rawContent := range ir.AsSlice(reqMap["contents"]) {
		cObj := ir.AsMap(rawContent)
		if cObj == nil {
			continue
		}
		role := "user"
		if strings.EqualFold(ir.AsString(cObj["role"]), "model") {
			role = "assistant"
		}
		blocks := decodeParts(ir.AsSlice(cObj["parts"]), pendingCallIDsByName)
		if len(blocks) > 0 {
			out.Messages = append(out.Messages, ir.CanonicalMessage{
				Role:   role,
				Blocks: blocks,
			})
		}
	}

	if genCfg := ir.AsMap(reqMap["generationConfig"]); genCfg != nil {
		if maxOut, ok := ir.AsInt64(genCfg["maxOutputTokens"]); ok && maxOut > 0 {
			out.MaxTokens = maxOut
		}
		if temp, ok := ir.AsFloat64(genCfg["temperature"]); ok {
			out.Temperature = &temp
		}
		if topP, ok := ir.AsFloat64(genCfg["topP"]); ok {
			out.TopP = &topP
		}
		if topK, ok := ir.AsInt64(genCfg["topK"]); ok {
			out.TopK = &topK
		}
		for _, item := range ir.AsSlice(genCfg["stopSequences"]) {
			if s := ir.AsString(item); s != "" {
				out.StopSequences = append(out.StopSequences, s)
			}
		}
		if tc := ir.AsMap(genCfg["thinkingConfig"]); tc != nil {
			out.Reasoning = decodeThinkingConfig(tc)
		}
	}

	if tools := ir.AsSlice(reqMap["tools"]); len(tools) > 0 {
		out.Tools = decodeGeminiTools(tools)
	}
	if toolCfg := ir.AsMap(reqMap["toolConfig"]); toolCfg != nil {
		out.ToolChoice = decodeGeminiToolConfig(toolCfg)
	}

	out.RawExtras = ir.ExtractRawExtras(
		rawTop,
		"model", "systemInstruction", "system_instruction", "contents",
		"generationConfig", "tools", "toolConfig",
	)
	return out, nil
}

func (c *Codec) EncodeRequest(req *ir.CanonicalRequest, targetModel string) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("encode gemini request: nil canonical request")
	}

	model := strings.TrimPrefix(strings.TrimSpace(targetModel), "models/")
	if model == "" {
		model = strings.TrimPrefix(strings.TrimSpace(req.Model), "models/")
	}

	sameSource := req.SourceProtocol == "" || req.SourceProtocol == ir.ProtocolGemini
	out := make(map[string]any, 8)
	if sameSource {
		ir.MergeRawExtras(out, req.RawExtras,
			"model", "systemInstruction", "system_instruction", "contents",
			"generationConfig", "tools", "toolConfig",
		)
	}

	stripBilling := req.SourceProtocol == ir.ProtocolAnthropicMessages
	sysParts := make([]string, 0, len(req.SystemBlocks)+1)
	if s := ir.SystemBlocksText(req.SystemBlocks, stripBilling); s != "" {
		sysParts = append(sysParts, s)
	}

	leadingSys := 0
	for _, msg := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		if role != "system" && role != "developer" {
			break
		}
		leadingSys++
		if s := collectTextBlocks(msg.Blocks, stripBilling); s != "" {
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

	// 收集全部 tool_use 的 callID -> name 映射，供 functionResponse 还原函数名
	toolNameByID := make(map[string]string)
	for _, msg := range req.Messages {
		for _, b := range msg.Blocks {
			if (b.Kind == ir.BlockToolUse || b.Kind == ir.BlockCustomTool) && b.ToolCallID != "" && b.ToolName != "" {
				toolNameByID[b.ToolCallID] = b.ToolName
			}
		}
	}

	contents := make([]map[string]any, 0, len(req.Messages))
	for i := leadingSys; i < len(req.Messages); i++ {
		msg := req.Messages[i]
		geminiRole := "user"
		if strings.EqualFold(strings.TrimSpace(msg.Role), "assistant") || strings.EqualFold(strings.TrimSpace(msg.Role), "model") {
			geminiRole = "model"
		}
		parts := encodeBlocksToParts(msg.Blocks, toolNameByID, sameSource)
		if len(parts) == 0 {
			continue
		}
		if len(contents) > 0 && ir.AsString(contents[len(contents)-1]["role"]) == geminiRole {
			existing := ir.AsSlice(contents[len(contents)-1]["parts"])
			contents[len(contents)-1]["parts"] = append(existing, parts...)
		} else {
			contents = append(contents, map[string]any{
				"role":  geminiRole,
				"parts": parts,
			})
		}
	}
	out["contents"] = contents

	if genCfg := encodeGenerationConfig(req, model); len(genCfg) > 0 {
		out["generationConfig"] = genCfg
	}
	if len(req.Tools) > 0 {
		if decls := encodeGeminiTools(req.Tools); len(decls) > 0 {
			out["tools"] = []any{
				map[string]any{"functionDeclarations": decls},
			}
		}
	}
	if req.ToolChoice != nil {
		if tc := encodeGeminiToolChoice(req.ToolChoice); tc != nil {
			out["toolConfig"] = tc
		}
	}

	return json.Marshal(out)
}

func (c *Codec) DecodeResponse(body []byte, reqModel string) (*ir.CanonicalResponse, error) {
	respMap, err := ir.DecodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode gemini response: %w", err)
	}
	rawTop, _ := ir.DecodeRawMap(body)

	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = strings.TrimSpace(ir.AsString(respMap["modelVersion"]))
	}
	id := ir.AsString(respMap["responseId"])
	if id == "" {
		id = ir.NextSynthID("gem")
	}
	usage := extractUsageMap(respMap["usageMetadata"])

	if pf := ir.AsMap(respMap["promptFeedback"]); pf != nil {
		if blockReason := ir.AsString(pf["blockReason"]); blockReason != "" {
			return &ir.CanonicalResponse{
				ID:         id,
				Model:      model,
				Role:       "assistant",
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Request blocked by Gemini safety filters: " + blockReason}},
				StopReason: "refusal",
				Usage:      usage,
			}, nil
		}
	}

	blocks := make([]ir.ContentBlock, 0, 4)
	hasToolUse := false
	finishReason := ""

	if candidates := ir.AsSlice(respMap["candidates"]); len(candidates) > 0 {
		if cand := ir.AsMap(candidates[0]); cand != nil {
			finishReason = ir.AsString(cand["finishReason"])
			if candContent := ir.AsMap(cand["content"]); candContent != nil {
				blocks = decodeParts(ir.AsSlice(candContent["parts"]), map[string][]string{})
				for _, b := range blocks {
					if b.Kind == ir.BlockToolUse {
						hasToolUse = true
					}
				}
			}
		}
	}

	stopReason := "end_turn"
	switch finishReason {
	case "MAX_TOKENS":
		stopReason = "max_tokens"
	case "SAFETY", "RECITATION", "SPII", "BLOCKLIST", "PROHIBITED_CONTENT":
		stopReason = "refusal"
	default:
		if hasToolUse {
			stopReason = "tool_use"
		}
	}

	return &ir.CanonicalResponse{
		ID:         id,
		Model:      model,
		Role:       "assistant",
		Blocks:     blocks,
		StopReason: stopReason,
		Usage:      usage,
		RawExtras:  ir.ExtractRawExtras(rawTop, "responseId", "modelVersion", "candidates", "usageMetadata", "promptFeedback"),
	}, nil
}

func (c *Codec) EncodeResponse(resp *ir.CanonicalResponse, reqModel string) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("encode gemini response: nil canonical response")
	}
	id := resp.ID
	if id == "" {
		id = ir.NextSynthID("gem")
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = resp.Model
	}
	parts := encodeBlocksToParts(resp.Blocks, map[string]string{}, false)
	finishReason := "STOP"
	switch resp.StopReason {
	case "max_tokens":
		finishReason = "MAX_TOKENS"
	case "refusal":
		finishReason = "SAFETY"
	}

	usageMeta := map[string]any{
		"promptTokenCount":     resp.Usage.InputTokens,
		"candidatesTokenCount": resp.Usage.OutputTokens,
		"totalTokenCount":      resp.Usage.InputTokens + resp.Usage.OutputTokens,
	}
	if resp.Usage.ReasoningTokens > 0 {
		usageMeta["thoughtsTokenCount"] = resp.Usage.ReasoningTokens
	}
	if resp.Usage.CacheReadTokens > 0 {
		usageMeta["cachedContentTokenCount"] = resp.Usage.CacheReadTokens
	}

	out := map[string]any{
		"responseId":   id,
		"modelVersion": model,
		"candidates": []any{
			map[string]any{
				"index": 0,
				"content": map[string]any{
					"role":  "model",
					"parts": parts,
				},
				"finishReason": finishReason,
			},
		},
		"usageMetadata": usageMeta,
	}
	return json.Marshal(out)
}

func decodeParts(rawParts []any, pendingCallIDsByName map[string][]string) []ir.ContentBlock {
	blocks := make([]ir.ContentBlock, 0, len(rawParts))
	for _, rawPart := range rawParts {
		part := ir.AsMap(rawPart)
		if part == nil {
			continue
		}
		if ir.AsBool(part["thought"]) {
			if t := ir.AsString(part["text"]); t != "" {
				blocks = append(blocks, ir.ContentBlock{
					Kind:             ir.BlockThinking,
					Thinking:         t,
					ThoughtSignature: ir.AsString(part["thoughtSignature"]),
				})
			}
			continue
		}
		if t := ir.AsString(part["text"]); t != "" {
			blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockText, Text: t})
			continue
		}
		if inline := ir.AsMap(part["inlineData"]); inline != nil {
			if data := ir.AsString(inline["data"]); data != "" {
				mt := ir.AsString(inline["mimeType"])
				if mt == "" {
					mt = "image/png"
				}
				blocks = append(blocks, ir.ContentBlock{
					Kind:       ir.BlockImage,
					SourceType: "base64",
					MediaType:  mt,
					Data:       data,
				})
			}
			continue
		}
		if fd := ir.AsMap(part["fileData"]); fd != nil {
			if u := ir.AsString(fd["fileUri"]); u != "" {
				mt := ir.AsString(fd["mimeType"])
				if mt == "" {
					mt = "image/png"
				}
				blocks = append(blocks, ir.ContentBlock{
					Kind:       ir.BlockImage,
					SourceType: "url",
					MediaType:  mt,
					URL:        u,
				})
			}
			continue
		}
		if fc := ir.AsMap(part["functionCall"]); fc != nil {
			name := ir.AsString(fc["name"])
			callID := ir.AsString(fc["id"])
			if callID == "" {
				callID = ir.NextSynthID("toolu_gem")
			}
			pendingCallIDsByName[name] = append(pendingCallIDsByName[name], callID)
			blocks = append(blocks, ir.ContentBlock{
				Kind:             ir.BlockToolUse,
				ToolCallID:       callID,
				ToolName:         name,
				ToolInput:        ir.AsMapOrEmpty(fc["args"]),
				ThoughtSignature: ir.AsString(part["thoughtSignature"]),
			})
			continue
		}
		if fr := ir.AsMap(part["functionResponse"]); fr != nil {
			name := ir.AsString(fr["name"])
			callID := ir.AsString(fr["id"])
			if callID == "" && len(pendingCallIDsByName[name]) > 0 {
				callID = pendingCallIDsByName[name][0]
				pendingCallIDsByName[name] = pendingCallIDsByName[name][1:]
			}
			if callID == "" {
				callID = ir.NextSynthID("toolu_gem")
			}
			respText := ""
			isErr := false
			if respMap := ir.AsMap(fr["response"]); respMap != nil {
				if r := ir.AsString(respMap["result"]); r != "" {
					respText = r
				} else if e := ir.AsString(respMap["error"]); e != "" {
					respText = e
					isErr = true
				} else if raw, merr := json.Marshal(respMap); merr == nil {
					respText = string(raw)
				}
			} else {
				respText = ir.ExtractToolResultText(fr["response"])
			}
			blocks = append(blocks, ir.ContentBlock{
				Kind:       ir.BlockToolResult,
				ToolCallID: callID,
				ToolName:   name,
				ToolOutput: respText,
				IsError:    isErr,
			})
			continue
		}
		if raw, err := json.Marshal(part); err == nil {
			blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockRaw, RawBlock: raw})
		}
	}
	return blocks
}

func encodeBlocksToParts(blocks []ir.ContentBlock, toolNameByID map[string]string, sameSource bool) []any {
	parts := make([]any, 0, len(blocks))
	pendingThoughtSig := ""
	attachedTurnFC := false
	for _, b := range blocks {
		switch b.Kind {
		case ir.BlockThinking:
			if b.ThoughtSignature != "" {
				pendingThoughtSig = b.ThoughtSignature
			}
			if b.Thinking != "" {
				p := map[string]any{"thought": true, "text": b.Thinking}
				if b.ThoughtSignature != "" {
					p["thoughtSignature"] = b.ThoughtSignature
				}
				parts = append(parts, p)
			}
		case ir.BlockText:
			if b.Text != "" {
				parts = append(parts, map[string]any{"text": b.Text})
			}
		case ir.BlockImage:
			if b.SourceType == "url" || (b.URL != "" && b.Data == "") {
				if b.URL != "" {
					mt := b.MediaType
					if mt == "" {
						mt = "image/png"
					}
					parts = append(parts, map[string]any{
						"fileData": map[string]any{"mimeType": mt, "fileUri": b.URL},
					})
				}
			} else if b.Data != "" {
				mt := b.MediaType
				if mt == "" {
					mt = "image/png"
				}
				parts = append(parts, map[string]any{
					"inlineData": map[string]any{"mimeType": mt, "data": b.Data},
				})
			}
		case ir.BlockToolUse, ir.BlockCustomTool:
			args := b.ToolInput
			if b.Kind == ir.BlockCustomTool || b.IsCustom {
				args = map[string]any{"input": b.RawInput}
			} else if len(args) == 0 && b.RawInput != "" {
				args = ir.ParseJSONArguments(b.RawInput)
			}
			if args == nil {
				args = map[string]any{}
			}
			fc := map[string]any{
				"name": b.ToolName,
				"args": args,
			}
			if b.ToolCallID != "" && !strings.HasPrefix(b.ToolCallID, "toolu_synth_") && !strings.HasPrefix(b.ToolCallID, "toolu_gem_") {
				fc["id"] = b.ToolCallID
			}
			part := map[string]any{"functionCall": fc}
			sig := strings.TrimSpace(b.ThoughtSignature)
			if sig == "" && !attachedTurnFC && pendingThoughtSig != "" {
				sig = pendingThoughtSig
			}
			if sig != "" {
				part["thoughtSignature"] = sig
			}
			attachedTurnFC = true
			parts = append(parts, part)
		case ir.BlockToolResult:
			name := b.ToolName
			if name == "" {
				name = toolNameByID[b.ToolCallID]
			}
			if name == "" {
				name = "tool"
			}
			respBody := map[string]any{"result": b.ToolOutput}
			if b.IsError {
				respBody = map[string]any{"error": b.ToolOutput}
			}
			fr := map[string]any{
				"name":     name,
				"response": respBody,
			}
			if b.ToolCallID != "" && !strings.HasPrefix(b.ToolCallID, "toolu_synth_") && !strings.HasPrefix(b.ToolCallID, "toolu_gem_") {
				fr["id"] = b.ToolCallID
			}
			parts = append(parts, map[string]any{"functionResponse": fr})
		case ir.BlockRaw:
			if sameSource && len(b.RawBlock) > 0 {
				copied := make([]byte, len(b.RawBlock))
				copy(copied, b.RawBlock)
				parts = append(parts, json.RawMessage(copied))
			}
		}
	}
	return parts
}

func decodeThinkingConfig(tc map[string]any) *ir.ReasoningConfig {
	budget, hasBudget := ir.AsInt64(tc["thinkingBudget"])
	level := strings.ToLower(strings.TrimSpace(ir.AsString(tc["thinkingLevel"])))
	includeThoughts := ir.AsBool(tc["includeThoughts"])
	if hasBudget && budget == 0 && level == "" {
		disabled := false
		return &ir.ReasoningConfig{Enabled: &disabled}
	}
	enabled := true
	return &ir.ReasoningConfig{
		Enabled:         &enabled,
		Effort:          level,
		BudgetTokens:    budget,
		IncludeThoughts: includeThoughts || budget > 0 || level != "",
	}
}

func encodeGenerationConfig(req *ir.CanonicalRequest, model string) map[string]any {
	cfg := map[string]any{}
	if req.MaxTokens > 0 {
		cfg["maxOutputTokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		cfg["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		cfg["topP"] = *req.TopP
	}
	if req.TopK != nil {
		cfg["topK"] = *req.TopK
	}
	if len(req.StopSequences) > 0 {
		cfg["stopSequences"] = req.StopSequences
	}
	if tc := encodeThinkingConfig(req.Reasoning, model); len(tc) > 0 {
		cfg["thinkingConfig"] = tc
	}
	return cfg
}

func encodeThinkingConfig(r *ir.ReasoningConfig, model string) map[string]any {
	if r == nil {
		return nil
	}
	name := ir.BaseModelName(model)
	if r.Enabled != nil && !*r.Enabled {
		if strings.HasPrefix(name, "gemini-2.5-flash") {
			return map[string]any{"thinkingBudget": 0}
		}
		return nil
	}
	effort := ir.ResolveReasoningEffort(r)
	if effort == "" && r.BudgetTokens <= 0 {
		return nil
	}
	if strings.HasPrefix(name, "gemini-3") || strings.HasPrefix(name, "gemini-4") {
		level := "high"
		switch effort {
		case "low":
			level = "low"
		case "medium":
			if strings.Contains(name, "pro") {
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
	budget := r.BudgetTokens
	if budget <= 0 {
		switch effort {
		case "low":
			budget = 1024
		case "medium":
			budget = 8192
		default:
			budget = 24576
		}
	}
	return map[string]any{
		"thinkingBudget":  budget,
		"includeThoughts": true,
	}
}

func decodeGeminiTools(tools []any) []ir.ToolDef {
	out := make([]ir.ToolDef, 0, len(tools))
	for _, rawT := range tools {
		tm := ir.AsMap(rawT)
		if tm == nil {
			continue
		}
		for _, rawDecl := range ir.AsSlice(tm["functionDeclarations"]) {
			decl := ir.AsMap(rawDecl)
			if decl == nil {
				continue
			}
			name := ir.AsString(decl["name"])
			if name == "" {
				continue
			}
			schema := ir.AsMap(decl["parametersJsonSchema"])
			if len(schema) == 0 {
				schema = ir.AsMap(decl["parameters_json_schema"])
			}
			if len(schema) == 0 {
				schema = normalizeGeminiSchemaToJSONSchema(ir.AsMap(decl["parameters"]))
			}
			if len(schema) == 0 {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			out = append(out, ir.ToolDef{
				Kind:        "function",
				Name:        name,
				Description: ir.AsString(decl["description"]),
				InputSchema: schema,
			})
		}
	}
	return out
}

func encodeGeminiTools(tools []ir.ToolDef) []any {
	decls := make([]any, 0, len(tools))
	for _, t := range tools {
		if t.Kind == "BatchTool" || t.Name == "" {
			continue
		}
		decl := map[string]any{"name": t.Name}
		if t.Kind == "custom" {
			desc, schema := ir.BuildCustomToolSchema(t)
			if desc != "" {
				decl["description"] = desc
			}
			decl["parameters"] = sanitizeGeminiSchema(schema)
		} else {
			if t.Description != "" {
				decl["description"] = t.Description
			}
			if len(t.InputSchema) > 0 {
				decl["parameters"] = sanitizeGeminiSchema(t.InputSchema)
			}
		}
		decls = append(decls, decl)
	}
	return decls
}

func decodeGeminiToolConfig(toolCfg map[string]any) *ir.ToolChoice {
	fcc := ir.AsMap(toolCfg["functionCallingConfig"])
	if fcc == nil {
		return nil
	}
	switch strings.ToUpper(ir.AsString(fcc["mode"])) {
	case "AUTO":
		return &ir.ToolChoice{Mode: "auto"}
	case "NONE":
		return &ir.ToolChoice{Mode: "none"}
	case "ANY":
		if allowed := ir.AsSlice(fcc["allowedFunctionNames"]); len(allowed) == 1 {
			if name := ir.AsString(allowed[0]); name != "" {
				return &ir.ToolChoice{Mode: "tool", ToolName: name, ToolKind: "function"}
			}
		}
		return &ir.ToolChoice{Mode: "any"}
	default:
		return nil
	}
}

func encodeGeminiToolChoice(tc *ir.ToolChoice) map[string]any {
	if tc == nil || tc.Mode == "" {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(tc.Mode)) {
	case "auto":
		return map[string]any{"functionCallingConfig": map[string]any{"mode": "AUTO"}}
	case "any", "required":
		return map[string]any{"functionCallingConfig": map[string]any{"mode": "ANY"}}
	case "none":
		return map[string]any{"functionCallingConfig": map[string]any{"mode": "NONE"}}
	case "tool", "function", "custom":
		if tc.ToolName == "" {
			return nil
		}
		return map[string]any{
			"functionCallingConfig": map[string]any{
				"mode":                 "ANY",
				"allowedFunctionNames": []string{tc.ToolName},
			},
		}
	default:
		return nil
	}
}

func sanitizeGeminiSchema(schema map[string]any) map[string]any {
	out := make(map[string]any, len(schema))
	for k, v := range schema {
		switch k {
		case "$schema", "additionalProperties", "$defs", "definitions", "exclusiveMinimum", "exclusiveMaximum", "$id", "default":
			continue
		case "const":
			out["enum"] = []any{v}
			continue
		case "type":
			if arr := ir.AsSlice(v); len(arr) > 0 {
				var primary string
				nullable := false
				for _, item := range arr {
					s := ir.AsString(item)
					if s == "null" {
						nullable = true
					} else if primary == "" {
						primary = s
					}
				}
				if primary != "" {
					out["type"] = primary
				}
				if nullable {
					out["nullable"] = true
				}
				continue
			}
		case "properties":
			if props := ir.AsMap(v); props != nil {
				cleaned := make(map[string]any, len(props))
				for pk, pv := range props {
					if pm := ir.AsMap(pv); pm != nil {
						cleaned[pk] = sanitizeGeminiSchema(pm)
					} else {
						cleaned[pk] = pv
					}
				}
				out["properties"] = cleaned
				continue
			}
		case "items":
			if im := ir.AsMap(v); im != nil {
				out["items"] = sanitizeGeminiSchema(im)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func normalizeGeminiSchemaToJSONSchema(schema map[string]any) map[string]any {
	if len(schema) == 0 {
		return nil
	}
	out := make(map[string]any, len(schema))
	for k, v := range schema {
		switch k {
		case "type":
			if s, ok := v.(string); ok {
				out[k] = strings.ToLower(strings.TrimSpace(s))
			} else {
				out[k] = v
			}
		case "properties":
			if props := ir.AsMap(v); props != nil {
				normProps := make(map[string]any, len(props))
				for pk, pv := range props {
					if pm := ir.AsMap(pv); pm != nil {
						normProps[pk] = normalizeGeminiSchemaToJSONSchema(pm)
					} else {
						normProps[pk] = pv
					}
				}
				out[k] = normProps
			}
		case "items":
			if im := ir.AsMap(v); im != nil {
				out[k] = normalizeGeminiSchemaToJSONSchema(im)
			} else {
				out[k] = v
			}
		case "anyOf", "oneOf", "allOf":
			if list := ir.AsSlice(v); len(list) > 0 {
				normList := make([]any, 0, len(list))
				for _, elem := range list {
					if em := ir.AsMap(elem); em != nil {
						normList = append(normList, normalizeGeminiSchemaToJSONSchema(em))
					} else {
						normList = append(normList, elem)
					}
				}
				out[k] = normList
			}
		default:
			out[k] = v
		}
	}
	return out
}

func collectTextBlocks(blocks []ir.ContentBlock, stripBilling bool) string {
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Kind != ir.BlockText || b.Text == "" {
			continue
		}
		t := b.Text
		if stripBilling && len(parts) == 0 {
			t = ir.StripLeadingBillingHeader(t)
		}
		if t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n")
}

var (
	_ ir.Codec                = (*Codec)(nil)
	_ ir.StreamUsageExtractor = (*Codec)(nil)
	_ ir.ResponseCodec        = (*Codec)(nil)
)
