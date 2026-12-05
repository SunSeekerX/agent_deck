package openaichat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"agent_deck/internal/drivers/protocols/ir"
)

// Codec 实现官方 OpenAI Chat Completions 协议驱动。
type Codec struct{}

func (c *Codec) ResponseIdentityPaths() [][]string {
	return [][]string{{"id"}}
}

// New 创建 OpenAI Chat Completions 协议驱动实例。
func New() *Codec {
	return &Codec{}
}

func (c *Codec) ID() ir.ProtocolID {
	return ir.ProtocolOpenAIChat
}

func (c *Codec) Family() ir.ProtocolFamily {
	return ir.FamilyOpenAIChat
}

func (c *Codec) MatchInbound(method, subPath string, _ url.Values) (ir.InboundMatch, bool) {
	if method == http.MethodPost && subPath == "/v1/chat/completions" {
		return ir.InboundMatch{
			Protocol: ir.ProtocolOpenAIChat,
			Matched:  true,
		}, true
	}
	return ir.InboundMatch{}, false
}

func (c *Codec) BuildUpstreamURL(spec ir.UpstreamSpec, _ string, _, _ bool, _ string) string {
	base := strings.TrimRight(strings.TrimSpace(spec.BaseURL), "/")
	lowBase := strings.ToLower(base)
	if strings.HasSuffix(lowBase, "/chat/completions") {
		return base
	}
	if ir.HasExplicitAPIVersionPath(base) {
		return base + "/chat/completions"
	}
	return base + "/v1/chat/completions"
}

func (c *Codec) ApplyUpstreamHeaders(req *http.Request, _ http.Header, spec ir.UpstreamSpec, _, isStream bool) {
	ir.ApplyDefaultUpstreamHeaders(req, spec, isStream)
}

func (c *Codec) PatchSameProtocolBody(body []byte, reqModel, targetModel string) []byte {
	return ir.PatchModelInBody(body, reqModel, targetModel)
}

func (c *Codec) ExtractUsage(body []byte) ir.Usage {
	m, err := ir.DecodeJSONMap(body)
	if err != nil {
		return ir.Usage{}
	}
	return extractUsageMap(m["usage"])
}

// MergeStreamUsage 从 OpenAI Chat SSE 载荷提取并更新 Usage。
func (c *Codec) MergeStreamUsage(data []byte, dst *ir.Usage) {
	if dst == nil {
		return
	}
	m, err := ir.DecodeJSONMap(data)
	if err != nil {
		return
	}
	u := extractUsageMap(m["usage"])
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
	out.InputTokens, _ = ir.AsInt64(u["prompt_tokens"])
	out.OutputTokens, _ = ir.AsInt64(u["completion_tokens"])
	if pd := ir.AsMap(u["prompt_tokens_details"]); pd != nil {
		out.CacheReadTokens, _ = ir.AsInt64(pd["cached_tokens"])
	}
	if cd := ir.AsMap(u["completion_tokens_details"]); cd != nil {
		out.ReasoningTokens, _ = ir.AsInt64(cd["reasoning_tokens"])
	}
	return out
}

func (c *Codec) DecodeRequest(body []byte, model string, isStream bool) (*ir.CanonicalRequest, error) {
	reqMap, err := ir.DecodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode openai_chat request: %w", err)
	}
	rawTop, err := ir.DecodeRawMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode openai_chat raw fields: %w", err)
	}

	resolvedModel := strings.TrimSpace(ir.AsString(reqMap["model"]))
	if resolvedModel == "" {
		resolvedModel = strings.TrimSpace(model)
	}

	out := &ir.CanonicalRequest{
		SourceProtocol: ir.ProtocolOpenAIChat,
		Model:          resolvedModel,
		Stream:         isStream || ir.AsBool(reqMap["stream"]),
	}

	for _, rawMsg := range ir.AsSlice(reqMap["messages"]) {
		msg := ir.AsMap(rawMsg)
		if msg == nil {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(ir.AsString(msg["role"])))
		switch role {
		case "system", "developer":
			text := ir.ExtractToolResultText(msg["content"])
			if text != "" {
				if len(out.Messages) == 0 {
					out.SystemBlocks = append(out.SystemBlocks, ir.SystemBlock{Text: text})
				} else {
					out.Messages = append(out.Messages, ir.CanonicalMessage{
						Role:   role,
						Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: text}},
					})
				}
			}
		case "user":
			blocks := decodeChatContent(msg["content"])
			if len(blocks) > 0 {
				out.Messages = append(out.Messages, ir.CanonicalMessage{Role: "user", Blocks: blocks})
			}
		case "assistant":
			blocks := make([]ir.ContentBlock, 0, 4)
			if rText := extractChatReasoning(msg); rText != "" {
				blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockThinking, Thinking: rText})
			}
			blocks = append(blocks, decodeChatContent(msg["content"])...)
			for _, rawTC := range ir.AsSlice(msg["tool_calls"]) {
				tc := ir.AsMap(rawTC)
				if tc == nil {
					continue
				}
				fn := ir.AsMap(tc["function"])
				if fn == nil {
					continue
				}
				callID := ir.AsString(tc["id"])
				if callID == "" {
					callID = ir.NextSynthID("call")
				}
				rawArgs := ir.AsString(fn["arguments"])
				blocks = append(blocks, ir.ContentBlock{
					Kind:       ir.BlockToolUse,
					ToolCallID: callID,
					ToolName:   ir.AsString(fn["name"]),
					ToolInput:  ir.ParseJSONArguments(rawArgs),
					RawInput:   rawArgs,
				})
			}
			if len(blocks) > 0 {
				out.Messages = append(out.Messages, ir.CanonicalMessage{Role: "assistant", Blocks: blocks})
			}
		case "tool":
			callID := ir.AsString(msg["tool_call_id"])
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
			out.Messages = append(out.Messages, ir.CanonicalMessage{
				Role: "user",
				Blocks: []ir.ContentBlock{{
					Kind:       ir.BlockToolResult,
					ToolCallID: callID,
					ToolOutput: ir.ExtractToolResultText(msg["content"]),
				}},
			})
		}
	}

	if maxComp, ok := ir.AsInt64(reqMap["max_completion_tokens"]); ok && maxComp > 0 {
		out.MaxTokens = maxComp
	} else if maxTok, ok := ir.AsInt64(reqMap["max_tokens"]); ok && maxTok > 0 {
		out.MaxTokens = maxTok
	}
	if temp, ok := ir.AsFloat64(reqMap["temperature"]); ok {
		out.Temperature = &temp
	}
	if topP, ok := ir.AsFloat64(reqMap["top_p"]); ok {
		out.TopP = &topP
	}
	if stop := reqMap["stop"]; stop != nil {
		switch s := stop.(type) {
		case string:
			if s != "" {
				out.StopSequences = []string{s}
			}
		case []any:
			for _, item := range s {
				if st := ir.AsString(item); st != "" {
					out.StopSequences = append(out.StopSequences, st)
				}
			}
		}
	}
	if effort := strings.ToLower(strings.TrimSpace(ir.AsString(reqMap["reasoning_effort"]))); effort != "" {
		enabled := true
		out.Reasoning = &ir.ReasoningConfig{
			Enabled: &enabled,
			Effort:  effort,
		}
	}
	if rawTools, ok := rawTop["tools"]; ok && len(rawTools) > 0 {
		out.Tools = decodeChatTools(rawTools)
	}
	if rawTC, ok := rawTop["tool_choice"]; ok && len(rawTC) > 0 {
		out.ToolChoice = decodeChatToolChoice(rawTC)
	}

	out.RawExtras = ir.ExtractRawExtras(
		rawTop,
		"model", "messages", "max_tokens", "max_completion_tokens",
		"temperature", "top_p", "stop", "stream", "reasoning_effort",
		"tools", "tool_choice",
	)
	return out, nil
}

func (c *Codec) EncodeRequest(req *ir.CanonicalRequest, targetModel string) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("encode openai_chat request: nil canonical request")
	}

	model := strings.TrimSpace(targetModel)
	if model == "" {
		model = strings.TrimSpace(req.Model)
	}

	sameSource := req.SourceProtocol == "" || req.SourceProtocol == ir.ProtocolOpenAIChat
	out := make(map[string]any, 16)
	if sameSource {
		ir.MergeRawExtras(out, req.RawExtras,
			"model", "messages", "max_tokens", "max_completion_tokens",
			"temperature", "top_p", "stop", "stream", "reasoning_effort",
			"tools", "tool_choice",
		)
	}

	messages := make([]any, 0, len(req.Messages)+1)
	stripBilling := req.SourceProtocol == ir.ProtocolAnthropicMessages
	if sysText := ir.SystemBlocksText(req.SystemBlocks, stripBilling); sysText != "" {
		messages = append(messages, map[string]any{
			"role":    "system",
			"content": sysText,
		})
	}

	for idx, msg := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		switch role {
		case "system", "developer":
			text := collectTextBlocks(msg.Blocks, stripBilling)
			if text != "" {
				mappedRole := role
				if !sameSource && idx > 0 {
					mappedRole = "user"
				} else if !sameSource {
					mappedRole = "system"
				}
				messages = append(messages, map[string]any{"role": mappedRole, "content": text})
			}
		case "assistant":
			if am := encodeAssistantToChat(msg.Blocks); am != nil {
				messages = append(messages, am)
			}
		default:
			messages = append(messages, encodeUserToChat(msg.Blocks)...)
		}
	}

	out["model"] = model
	out["messages"] = messages

	if req.MaxTokens > 0 {
		if ir.UsesMaxCompletionTokens(model) {
			out["max_completion_tokens"] = req.MaxTokens
		} else {
			out["max_tokens"] = req.MaxTokens
		}
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if len(req.StopSequences) > 0 {
		out["stop"] = req.StopSequences
	}
	if req.Stream {
		out["stream"] = true
		if _, exists := out["stream_options"]; !exists {
			out["stream_options"] = map[string]any{"include_usage": true}
		}
	}
	if effort := ir.ResolveReasoningEffort(req.Reasoning); effort != "" && (sameSource || ir.SupportsReasoningEffort(model, false)) {
		out["reasoning_effort"] = effort
	}
	if len(req.Tools) > 0 {
		if chatTools := encodeChatTools(req.Tools); len(chatTools) > 0 {
			out["tools"] = chatTools
		}
	}
	if req.ToolChoice != nil {
		if tc := encodeChatToolChoice(req.ToolChoice); tc != nil {
			out["tool_choice"] = tc
		}
	}

	return json.Marshal(out)
}

func (c *Codec) DecodeResponse(body []byte, reqModel string) (*ir.CanonicalResponse, error) {
	respMap, err := ir.DecodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode openai_chat response: %w", err)
	}
	rawTop, _ := ir.DecodeRawMap(body)

	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = strings.TrimSpace(ir.AsString(respMap["model"]))
	}
	id := ir.AsString(respMap["id"])
	if id == "" {
		id = ir.NextSynthID("chatcmpl")
	}

	blocks := make([]ir.ContentBlock, 0, 4)
	hasToolUse := false
	finishReason := ""

	if choices := ir.AsSlice(respMap["choices"]); len(choices) > 0 {
		if choice := ir.AsMap(choices[0]); choice != nil {
			finishReason = ir.AsString(choice["finish_reason"])
			if msg := ir.AsMap(choice["message"]); msg != nil {
				if reasoning := extractChatReasoning(msg); reasoning != "" {
					blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockThinking, Thinking: reasoning})
				}
				blocks = append(blocks, decodeChatContent(msg["content"])...)
				for _, rawTC := range ir.AsSlice(msg["tool_calls"]) {
					tc := ir.AsMap(rawTC)
					if tc == nil {
						continue
					}
					fn := ir.AsMap(tc["function"])
					if fn == nil {
						continue
					}
					hasToolUse = true
					callID := ir.AsString(tc["id"])
					if callID == "" {
						callID = ir.NextSynthID("call")
					}
					rawArgs := ir.AsString(fn["arguments"])
					blocks = append(blocks, ir.ContentBlock{
						Kind:       ir.BlockToolUse,
						ToolCallID: callID,
						ToolName:   ir.AsString(fn["name"]),
						ToolInput:  ir.ParseJSONArguments(rawArgs),
						RawInput:   rawArgs,
					})
				}
			}
		}
	}

	stopReason := "end_turn"
	switch finishReason {
	case "tool_calls", "function_call":
		stopReason = "tool_use"
	case "length":
		stopReason = "max_tokens"
	case "content_filter":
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
		Usage:      extractUsageMap(respMap["usage"]),
		RawExtras:  ir.ExtractRawExtras(rawTop, "id", "object", "created", "model", "choices", "usage"),
	}, nil
}

func (c *Codec) EncodeResponse(resp *ir.CanonicalResponse, reqModel string) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("encode openai_chat response: nil canonical response")
	}
	id := resp.ID
	if id == "" {
		id = ir.NextSynthID("chatcmpl")
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = resp.Model
	}
	msg := encodeAssistantToChat(resp.Blocks)
	if msg == nil {
		msg = map[string]any{"role": "assistant", "content": ""}
	}
	hasToolUse := len(ir.AsSlice(msg["tool_calls"])) > 0
	finishReason := "stop"
	switch resp.StopReason {
	case "tool_use":
		finishReason = "tool_calls"
	case "max_tokens":
		finishReason = "length"
	case "refusal":
		finishReason = "content_filter"
	default:
		if hasToolUse {
			finishReason = "tool_calls"
		}
	}

	usageMap := map[string]any{
		"prompt_tokens":     resp.Usage.InputTokens,
		"completion_tokens": resp.Usage.OutputTokens,
		"total_tokens":      resp.Usage.InputTokens + resp.Usage.OutputTokens,
	}
	if resp.Usage.CacheReadTokens > 0 {
		usageMap["prompt_tokens_details"] = map[string]any{"cached_tokens": resp.Usage.CacheReadTokens}
	}
	if resp.Usage.ReasoningTokens > 0 {
		usageMap["completion_tokens_details"] = map[string]any{"reasoning_tokens": resp.Usage.ReasoningTokens}
	}

	out := map[string]any{
		"id":      id,
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []any{
			map[string]any{
				"index":         0,
				"message":       msg,
				"finish_reason": finishReason,
			},
		},
		"usage": usageMap,
	}
	return json.Marshal(out)
}

func extractChatReasoning(obj map[string]any) string {
	if obj == nil {
		return ""
	}
	if s := ir.AsString(obj["reasoning_content"]); s != "" {
		return s
	}
	return ir.AsString(obj["reasoning"])
}

func decodeChatContent(content any) []ir.ContentBlock {
	if s, ok := content.(string); ok {
		if s == "" {
			return nil
		}
		return []ir.ContentBlock{{Kind: ir.BlockText, Text: s}}
	}
	parts := ir.AsSlice(content)
	if len(parts) == 0 {
		return nil
	}
	blocks := make([]ir.ContentBlock, 0, len(parts))
	for _, rawPart := range parts {
		part := ir.AsMap(rawPart)
		if part == nil {
			continue
		}
		switch ir.AsString(part["type"]) {
		case "text":
			if t := ir.AsString(part["text"]); t != "" {
				blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockText, Text: t})
			}
		case "image_url":
			img := ir.AsMap(part["image_url"])
			u := ir.AsString(part["url"])
			if img != nil && u == "" {
				u = ir.AsString(img["url"])
			}
			if mt, data, ok := ir.ParseDataURI(u); ok {
				blocks = append(blocks, ir.ContentBlock{
					Kind:       ir.BlockImage,
					SourceType: "base64",
					MediaType:  mt,
					Data:       data,
				})
			} else if u != "" {
				blocks = append(blocks, ir.ContentBlock{
					Kind:       ir.BlockImage,
					SourceType: "url",
					URL:        u,
				})
			}
		}
	}
	return blocks
}

func encodeUserToChat(blocks []ir.ContentBlock) []any {
	toolMsgs := make([]any, 0)
	userParts := make([]any, 0)
	textParts := make([]string, 0)
	onlyText := true

	for _, b := range blocks {
		switch b.Kind {
		case ir.BlockToolResult:
			toolMsgs = append(toolMsgs, map[string]any{
				"role":         "tool",
				"tool_call_id": b.ToolCallID,
				"content":      b.ToolOutput,
			})
		case ir.BlockText:
			textParts = append(textParts, b.Text)
			userParts = append(userParts, map[string]any{"type": "text", "text": b.Text})
		case ir.BlockImage:
			if b.SourceType == "url" || (b.URL != "" && b.Data == "") {
				if b.URL != "" {
					onlyText = false
					userParts = append(userParts, map[string]any{
						"type":      "image_url",
						"image_url": map[string]any{"url": b.URL},
					})
				}
			} else if b.Data != "" {
				mt := b.MediaType
				if mt == "" {
					mt = "image/png"
				}
				onlyText = false
				userParts = append(userParts, map[string]any{
					"type":      "image_url",
					"image_url": map[string]any{"url": fmt.Sprintf("data:%s;base64,%s", mt, b.Data)},
				})
			}
		}
	}

	res := make([]any, 0, len(toolMsgs)+1)
	res = append(res, toolMsgs...)
	if len(userParts) > 0 {
		if onlyText {
			res = append(res, map[string]any{"role": "user", "content": strings.Join(textParts, "\n")})
		} else {
			res = append(res, map[string]any{"role": "user", "content": userParts})
		}
	}
	return res
}

func encodeAssistantToChat(blocks []ir.ContentBlock) map[string]any {
	if len(blocks) == 0 {
		return nil
	}
	var texts []string
	var reasonings []string
	var toolCalls []any

	for _, b := range blocks {
		switch b.Kind {
		case ir.BlockText:
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
		case ir.BlockThinking:
			if b.Thinking != "" {
				reasonings = append(reasonings, b.Thinking)
			}
		case ir.BlockToolUse, ir.BlockCustomTool:
			callID := b.ToolCallID
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
			var args string
			if b.Kind == ir.BlockCustomTool || b.IsCustom {
				args = ir.MarshalArgumentsJSON(map[string]any{"input": b.RawInput})
			} else if b.RawInput != "" {
				args = b.RawInput
			} else {
				args = ir.MarshalArgumentsJSON(b.ToolInput)
			}
			toolCalls = append(toolCalls, map[string]any{
				"id":   callID,
				"type": "function",
				"function": map[string]any{
					"name":      b.ToolName,
					"arguments": args,
				},
			})
		}
	}

	msg := map[string]any{"role": "assistant"}
	if len(texts) > 0 {
		msg["content"] = strings.Join(texts, "")
	} else if len(toolCalls) > 0 {
		msg["content"] = nil
	} else {
		msg["content"] = ""
	}
	if len(reasonings) > 0 {
		msg["reasoning_content"] = strings.Join(reasonings, "\n")
	}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
	}
	return msg
}

func decodeChatTools(raw json.RawMessage) []ir.ToolDef {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	out := make([]ir.ToolDef, 0, len(items))
	for _, item := range items {
		m, err := ir.DecodeJSONMap(item)
		if err != nil {
			continue
		}
		fn := ir.AsMap(m["function"])
		if fn == nil {
			continue
		}
		name := ir.AsString(fn["name"])
		if name == "" {
			continue
		}
		out = append(out, ir.ToolDef{
			Kind:        "function",
			Name:        name,
			Description: ir.AsString(fn["description"]),
			InputSchema: ir.AsMap(fn["parameters"]),
		})
	}
	return out
}

func encodeChatTools(tools []ir.ToolDef) []any {
	out := make([]any, 0, len(tools))
	for _, t := range tools {
		if t.Kind == "BatchTool" || t.Name == "" {
			continue
		}
		fn := map[string]any{"name": t.Name}
		if t.Kind == "custom" {
			desc, schema := ir.BuildCustomToolSchema(t)
			if desc != "" {
				fn["description"] = desc
			}
			fn["parameters"] = schema
		} else {
			if t.Description != "" {
				fn["description"] = t.Description
			}
			schema := t.InputSchema
			if len(schema) == 0 {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			fn["parameters"] = schema
		}
		out = append(out, map[string]any{
			"type":     "function",
			"function": fn,
		})
	}
	return out
}

func decodeChatToolChoice(raw json.RawMessage) *ir.ToolChoice {
	var str string
	if err := json.Unmarshal(raw, &str); err == nil && str != "" {
		return &ir.ToolChoice{Mode: str}
	}
	m, err := ir.DecodeJSONMap(raw)
	if err != nil {
		return nil
	}
	if fn := ir.AsMap(m["function"]); fn != nil {
		if name := ir.AsString(fn["name"]); name != "" {
			return &ir.ToolChoice{Mode: "tool", ToolName: name, ToolKind: "function"}
		}
	}
	if name := ir.AsString(m["name"]); name != "" {
		return &ir.ToolChoice{Mode: "tool", ToolName: name, ToolKind: "function"}
	}
	return nil
}

func encodeChatToolChoice(tc *ir.ToolChoice) any {
	if tc == nil || tc.Mode == "" {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(tc.Mode)) {
	case "auto":
		return "auto"
	case "any", "required":
		return "required"
	case "none":
		return "none"
	case "tool", "function", "custom":
		if tc.ToolName == "" {
			return nil
		}
		return map[string]any{
			"type":     "function",
			"function": map[string]any{"name": tc.ToolName},
		}
	default:
		return nil
	}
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
