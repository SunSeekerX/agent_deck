package openairesponses

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"agent_deck/internal/drivers/protocols/ir"
)

// Codec 实现官方 OpenAI Responses API 协议驱动。
type Codec struct{}

func (c *Codec) ResponseIdentityPaths() [][]string {
	return [][]string{{"response", "id"}, {"id"}}
}

// New 创建 OpenAI Responses 协议驱动实例。
func New() *Codec {
	return &Codec{}
}

func (c *Codec) ID() ir.ProtocolID {
	return ir.ProtocolOpenAIResponses
}

func (c *Codec) Family() ir.ProtocolFamily {
	return ir.FamilyResponses
}

func (c *Codec) MatchInbound(method, subPath string, _ url.Values) (ir.InboundMatch, bool) {
	if method != http.MethodPost {
		return ir.InboundMatch{}, false
	}
	switch subPath {
	case "/v1/responses", "/responses", "/backend-api/codex/responses":
		return ir.InboundMatch{
			Protocol: ir.ProtocolOpenAIResponses,
			Matched:  true,
		}, true
	default:
		return ir.InboundMatch{}, false
	}
}

func (c *Codec) BuildUpstreamURL(spec ir.UpstreamSpec, _ string, _, _ bool, _ string) string {
	return BuildURL(spec.BaseURL)
}

// BuildURL 按 Responses 协议规范拼接 /responses 端点地址，供同族驱动复用。
func BuildURL(rawBase string) string {
	base := strings.TrimRight(strings.TrimSpace(rawBase), "/")
	lowBase := strings.ToLower(base)
	if strings.HasSuffix(lowBase, "/responses") {
		return base
	}
	if ir.HasExplicitAPIVersionPath(base) {
		return base + "/responses"
	}
	return base + "/v1/responses"
}

var responsesPassthroughHeaderKeys = []string{
	"chatgpt-account-id",
	"originator",
	"session-id",
	"session_id",
	"thread-id",
	"x-client-request-id",
	"x-openai-subagent",
	"openai-organization",
	"openai-project",
	"openai-beta",
	"x-responsesapi-include-timing-metrics",
}

// IsChatGPTCodexBaseURL 判断目标地址是否为 ChatGPT Codex 专用后端（chatgpt.com/backend-api/codex）。
func IsChatGPTCodexBaseURL(rawBase string) bool {
	u, err := url.Parse(strings.TrimSpace(rawBase))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "chatgpt.com") &&
		strings.Contains(strings.ToLower(u.Path), "/backend-api/codex")
}

func (c *Codec) ApplyUpstreamHeaders(req *http.Request, incoming http.Header, spec ir.UpstreamSpec, _, isStream bool) {
	ir.ApplyDefaultUpstreamHeaders(req, spec, isStream)
	for _, k := range responsesPassthroughHeaderKeys {
		if req.Header.Get(k) == "" {
			if v := strings.TrimSpace(incoming.Get(k)); v != "" {
				req.Header.Set(k, v)
			}
		}
	}
	for k, vals := range incoming {
		if !strings.HasPrefix(strings.ToLower(k), "x-codex-") {
			continue
		}
		if req.Header.Get(k) != "" || len(vals) == 0 {
			continue
		}
		if v := strings.TrimSpace(vals[0]); v != "" {
			req.Header.Set(k, v)
		}
	}
	if IsChatGPTCodexBaseURL(spec.BaseURL) && req.Header.Get("originator") == "" {
		req.Header.Set("originator", "codex_cli_rs")
	}
}

var foreignAnthropicSigPrefixBytes = []byte("anth_sig:")

// StripForeignAnthropicReasoningItems 在切回同协议 Responses/Grok 上游时剔除网关人工标记的 anth_sig: 推理项，防止官方接口校验 encrypted_content 失败。
func StripForeignAnthropicReasoningItems(body []byte) []byte {
	if !bytes.Contains(body, foreignAnthropicSigPrefixBytes) && !ir.ContainsJSONEscapedIdent(body) {
		return body
	}
	doc, err := ir.DecodeJSONMap(body)
	if err != nil {
		return body
	}
	inputs := ir.AsSlice(doc["input"])
	if len(inputs) == 0 {
		return body
	}
	kept := make([]any, 0, len(inputs))
	changed := false
	for _, rawItem := range inputs {
		item := ir.AsMap(rawItem)
		if item != nil && ir.AsString(item["type"]) == "reasoning" && strings.HasPrefix(ir.AsString(item["encrypted_content"]), "anth_sig:") {
			changed = true
			continue
		}
		kept = append(kept, rawItem)
	}
	if !changed {
		return body
	}
	doc["input"] = kept
	encoded, err := json.Marshal(doc)
	if err != nil {
		return body
	}
	return encoded
}

func (c *Codec) PatchSameProtocolBody(body []byte, reqModel, targetModel string) []byte {
	body = StripForeignAnthropicReasoningItems(body)
	return ir.PatchModelInBody(body, reqModel, targetModel)
}

var usageKeyBytes = []byte(`"usage"`)

type responsesUsageWire struct {
	InputTokens        int64 `json:"input_tokens"`
	OutputTokens       int64 `json:"output_tokens"`
	InputTokensDetails *struct {
		CachedTokens     int64 `json:"cached_tokens"`
		CacheWriteTokens int64 `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails *struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func (w responsesUsageWire) toIR() ir.Usage {
	out := ir.Usage{
		InputTokens:  w.InputTokens,
		OutputTokens: w.OutputTokens,
	}
	if w.InputTokensDetails != nil {
		out.CacheReadTokens = w.InputTokensDetails.CachedTokens
		out.CacheWriteTokens = w.InputTokensDetails.CacheWriteTokens
	}
	if w.OutputTokensDetails != nil {
		out.ReasoningTokens = w.OutputTokensDetails.ReasoningTokens
	}
	return out
}

func extractUsageRaw(raw json.RawMessage) ir.Usage {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] != '{' {
		return ir.Usage{}
	}
	var w responsesUsageWire
	if err := json.Unmarshal(b, &w); err == nil {
		return w.toIR()
	}
	if m, err := ir.DecodeJSONMap(b); err == nil {
		return ExtractUsageMap(m)
	}
	return ir.Usage{}
}

func (c *Codec) ExtractUsage(body []byte) ir.Usage {
	if !ir.ContainsJSONMarkerOrEscapedIdent(body, usageKeyBytes) {
		return ir.Usage{}
	}
	var doc struct {
		Usage *responsesUsageWire `json:"usage"`
	}
	if err := json.Unmarshal(body, &doc); err == nil {
		if doc.Usage == nil {
			return ir.Usage{}
		}
		return doc.Usage.toIR()
	}
	m, err := ir.DecodeJSONMap(body)
	if err != nil {
		return ir.Usage{}
	}
	return ExtractUsageMap(m["usage"])
}

// MergeStreamUsage 从 Responses SSE 事件载荷（response.usage）中提取并更新 Usage。
func (c *Codec) MergeStreamUsage(data []byte, dst *ir.Usage) {
	if dst == nil || !ir.ContainsJSONMarkerOrEscapedIdent(data, usageKeyBytes) {
		return
	}
	var doc struct {
		Response *struct {
			Usage *responsesUsageWire `json:"usage"`
		} `json:"response"`
	}
	if err := json.Unmarshal(data, &doc); err == nil {
		if doc.Response != nil && doc.Response.Usage != nil {
			u := doc.Response.Usage.toIR()
			if u.InputTokens > 0 || u.OutputTokens > 0 {
				*dst = u
			}
		}
		return
	}
	m, err := ir.DecodeJSONMap(data)
	if err != nil {
		return
	}
	if respObj := ir.AsMap(m["response"]); respObj != nil {
		u := ExtractUsageMap(respObj["usage"])
		if u.InputTokens > 0 || u.OutputTokens > 0 {
			*dst = u
		}
	}
}

// ExtractUsageMap 从 Responses API usage 对象提取规范 Usage。
func ExtractUsageMap(raw any) ir.Usage {
	u := ir.AsMap(raw)
	if u == nil {
		return ir.Usage{}
	}
	var out ir.Usage
	out.InputTokens, _ = ir.AsInt64(u["input_tokens"])
	out.OutputTokens, _ = ir.AsInt64(u["output_tokens"])
	if inDet := ir.AsMap(u["input_tokens_details"]); inDet != nil {
		out.CacheReadTokens, _ = ir.AsInt64(inDet["cached_tokens"])
		out.CacheWriteTokens, _ = ir.AsInt64(inDet["cache_write_tokens"])
	}
	if outDet := ir.AsMap(u["output_tokens_details"]); outDet != nil {
		out.ReasoningTokens, _ = ir.AsInt64(outDet["reasoning_tokens"])
	}
	return out
}

func (c *Codec) DecodeRequest(body []byte, model string, isStream bool) (*ir.CanonicalRequest, error) {
	return DecodeRequestWithSource(body, model, isStream, ir.ProtocolOpenAIResponses)
}

// DecodeRequestWithSource 解码 Responses JSON 请求体并标记来源协议 ID，供 Grok Responses 复用。
func DecodeRequestWithSource(body []byte, model string, isStream bool, sourceProto ir.ProtocolID) (*ir.CanonicalRequest, error) {
	rawTop, err := ir.DecodeRawMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode responses request: %w", err)
	}

	resolvedModel := strings.TrimSpace(ir.RawString(rawTop["model"]))
	if resolvedModel == "" {
		resolvedModel = strings.TrimSpace(model)
	}

	out := &ir.CanonicalRequest{
		SourceProtocol:     sourceProto,
		Model:              resolvedModel,
		Stream:             isStream || ir.RawBool(rawTop["stream"]),
		PreviousResponseID: strings.TrimSpace(ir.RawString(rawTop["previous_response_id"])),
	}

	if inst := ir.RawString(rawTop["instructions"]); inst != "" {
		out.SystemBlocks = append(out.SystemBlocks, ir.SystemBlock{Text: inst})
	}

	if rawInput, ok := rawTop["input"]; ok && len(rawInput) > 0 {
		out.Messages = decodeInputItems(rawInput)
	}

	if maxOut, ok := ir.RawInt64(rawTop["max_output_tokens"]); ok && maxOut > 0 {
		out.MaxTokens = maxOut
	}
	if temp, ok := ir.RawFloat64(rawTop["temperature"]); ok {
		out.Temperature = &temp
	}
	if topP, ok := ir.RawFloat64(rawTop["top_p"]); ok {
		out.TopP = &topP
	}

	if rawReasoning, ok := rawTop["reasoning"]; ok && len(rawReasoning) > 0 {
		if rawRM, rerr := ir.DecodeRawMap(rawReasoning); rerr == nil {
			enabled := true
			out.Reasoning = &ir.ReasoningConfig{
				Enabled:   &enabled,
				Effort:    strings.TrimSpace(ir.RawString(rawRM["effort"])),
				RawExtras: ir.ExtractRawExtras(rawRM, "effort"),
			}
		}
	}

	if rawTools, ok := rawTop["tools"]; ok && len(rawTools) > 0 {
		out.Tools = decodeTools(rawTools)
	}
	if rawTC, ok := rawTop["tool_choice"]; ok && len(rawTC) > 0 {
		out.ToolChoice = decodeToolChoice(rawTC)
	}

	out.RawExtras = ir.ExtractRawExtras(
		rawTop,
		"model", "instructions", "input", "max_output_tokens",
		"temperature", "top_p", "stream", "reasoning",
		"tools", "tool_choice", "previous_response_id",
	)
	return out, nil
}

func (c *Codec) EncodeRequest(req *ir.CanonicalRequest, targetModel string) ([]byte, error) {
	return EncodeRequestWithOptions(req, targetModel, false)
}

// EncodeRequestWithOptions 将 CanonicalRequest 编码为 OpenAI/Grok Responses JSON 请求体。
func EncodeRequestWithOptions(req *ir.CanonicalRequest, targetModel string, isGrok bool) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("encode responses request: nil canonical request")
	}

	model := strings.TrimSpace(targetModel)
	if model == "" {
		model = strings.TrimSpace(req.Model)
	}

	sameFamily := req.SourceProtocol == "" ||
		req.SourceProtocol == ir.ProtocolOpenAIResponses ||
		req.SourceProtocol == ir.ProtocolGrokResponses

	out := make(map[string]any, 16)
	if sameFamily {
		ir.MergeRawExtras(out, req.RawExtras,
			"model", "instructions", "input", "max_output_tokens",
			"temperature", "top_p", "stream", "reasoning",
			"tools", "tool_choice", "previous_response_id",
		)
	}

	out["model"] = model

	stripBilling := req.SourceProtocol == ir.ProtocolAnthropicMessages
	instructions := ir.SystemBlocksText(req.SystemBlocks, stripBilling)
	customCallIDs := collectCustomToolCallIDs(req.Messages)
	inputItems := make([]any, 0, len(req.Messages)*2)
	conversationStarted := false

	for _, msg := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		switch role {
		case "system", "developer":
			text := collectTextBlocks(msg.Blocks, stripBilling)
			if text == "" {
				continue
			}
			if !conversationStarted && !sameFamily {
				if instructions == "" {
					instructions = text
				} else {
					instructions += "\n\n" + text
				}
			} else {
				mappedRole := role
				if !sameFamily {
					mappedRole = "user"
				}
				inputItems = append(inputItems, map[string]any{
					"type": "message",
					"role": mappedRole,
					"content": []any{
						map[string]any{"type": "input_text", "text": text},
					},
				})
			}
		case "assistant":
			conversationStarted = true
			inputItems = append(inputItems, encodeAssistantMessageToInput(msg.Blocks, sameFamily, isGrok)...)
		default:
			conversationStarted = true
			inputItems = append(inputItems, encodeUserMessageToInput(msg.Blocks, sameFamily, customCallIDs)...)
		}
	}

	if instructions != "" {
		out["instructions"] = instructions
	}
	out["input"] = inputItems

	if req.PreviousResponseID != "" {
		out["previous_response_id"] = req.PreviousResponseID
	}

	if req.MaxTokens > 0 {
		maxOut := req.MaxTokens
		if maxOut < ir.ResponsesMinMaxOutputTokens {
			maxOut = ir.ResponsesMinMaxOutputTokens
		}
		out["max_output_tokens"] = maxOut
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if req.Stream {
		out["stream"] = true
	}

	if effort := ir.ResolveReasoningEffort(req.Reasoning); effort != "" && (sameFamily || ir.SupportsReasoningEffort(model, isGrok)) {
		rObj := map[string]any{"effort": effort}
		if sameFamily && req.Reasoning != nil {
			ir.MergeRawExtras(rObj, req.Reasoning.RawExtras, "effort")
		}
		out["reasoning"] = rObj
	}

	if len(req.Tools) > 0 {
		if respTools := encodeTools(req.Tools, sameFamily); len(respTools) > 0 {
			out["tools"] = respTools
		}
	}
	if req.ToolChoice != nil {
		if tc := encodeToolChoice(req.ToolChoice, sameFamily); tc != nil {
			out["tool_choice"] = tc
		}
	}

	if isGrok {
		ir.SanitizeGrokResponsesBody(out)
	}

	return json.Marshal(out)
}

type responsesOutputItemWire struct {
	Type             string          `json:"type"`
	Status           string          `json:"status"`
	ID               string          `json:"id"`
	CallID           string          `json:"call_id"`
	Name             string          `json:"name"`
	Arguments        string          `json:"arguments"`
	Input            string          `json:"input"`
	EncryptedContent string          `json:"encrypted_content"`
	Summary          json.RawMessage `json:"summary"`
	Content          json.RawMessage `json:"content"`
}

func (c *Codec) DecodeResponse(body []byte, reqModel string) (*ir.CanonicalResponse, error) {
	rawTop, err := ir.DecodeRawMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode responses response: %w", err)
	}

	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = strings.TrimSpace(ir.RawString(rawTop["model"]))
	}
	id := ir.RawString(rawTop["id"])
	if id == "" {
		id = ir.NextSynthID("resp")
	}

	blocks := make([]ir.ContentBlock, 0, 4)
	hasToolUse := false

	unfinished := ir.RawString(rawTop["status"]) != "completed"
	var rawOutputItems []json.RawMessage
	if rawOut := bytes.TrimSpace(rawTop["output"]); len(rawOut) > 0 && rawOut[0] == '[' {
		if json.Unmarshal(rawOut, &rawOutputItems) != nil {
			unfinished = true
		}
	}
	for _, rawItem := range rawOutputItems {
		var item responsesOutputItemWire
		if json.Unmarshal(rawItem, &item) != nil {
			unfinished = true
			continue
		}
		if item.Status != "" && item.Status != "completed" {
			unfinished = true
		}
		switch item.Type {
		case "reasoning":
			text := extractReasoningItemTextRaw(item.Summary, item.Content)
			if text != "" || item.EncryptedContent != "" {
				var extras map[string]json.RawMessage
				if rawObj, rerr := ir.DecodeRawMap(rawItem); rerr == nil {
					extras = ir.ExtractRawExtras(rawObj, "type", "summary", "content", "encrypted_content", "status")
				}
				if item.ID != "" {
					if extras == nil {
						extras = make(map[string]json.RawMessage, 1)
					}
					if _, exists := extras["id"]; !exists {
						if rawID, merr := json.Marshal(item.ID); merr == nil {
							extras["id"] = rawID
						}
					}
				}
				blocks = append(blocks, ir.ContentBlock{
					Kind:             ir.BlockThinking,
					Thinking:         text,
					ThoughtSignature: item.EncryptedContent,
					RawExtras:        extras,
				})
			}
		case "message":
			var parts []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			}
			if rawContent := bytes.TrimSpace(item.Content); len(rawContent) > 0 && rawContent[0] == '[' {
				if json.Unmarshal(rawContent, &parts) != nil {
					unfinished = true
				}
			}
			for _, part := range parts {
				switch part.Type {
				case "output_text", "text":
					if part.Text != "" {
						blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockText, Text: part.Text})
					}
				case "refusal":
					unfinished = true
					if part.Refusal != "" {
						blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockText, Text: part.Refusal})
					}
				}
			}
		case "function_call":
			hasToolUse = true
			callID := item.CallID
			if callID == "" {
				callID = item.ID
			}
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
			blocks = append(blocks, ir.ContentBlock{
				Kind:       ir.BlockToolUse,
				ToolCallID: callID,
				ToolName:   item.Name,
				ToolInput:  ir.ParseJSONArguments(item.Arguments),
				RawInput:   item.Arguments,
			})
		case "custom_tool_call":
			hasToolUse = true
			callID := item.CallID
			if callID == "" {
				callID = item.ID
			}
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
			blocks = append(blocks, ir.ContentBlock{
				Kind:       ir.BlockCustomTool,
				ToolCallID: callID,
				ToolName:   item.Name,
				RawInput:   item.Input,
				IsCustom:   true,
			})
		}
	}

	stopReason := "end_turn"
	if ir.RawString(rawTop["status"]) == "incomplete" {
		if rawInc := bytes.TrimSpace(rawTop["incomplete_details"]); len(rawInc) > 0 && rawInc[0] == '{' {
			var inc struct {
				Reason string `json:"reason"`
			}
			if json.Unmarshal(rawInc, &inc) == nil {
				switch inc.Reason {
				case "max_output_tokens", "max_tokens", "max_prompt_tokens", "max_time_limit":
					stopReason = "max_tokens"
				case "content_filter":
					stopReason = "refusal"
				}
			}
		}
	} else if hasToolUse {
		stopReason = "tool_use"
	}

	return &ir.CanonicalResponse{
		Unfinished: unfinished,
		ID:         id,
		Model:      model,
		Role:       "assistant",
		Blocks:     blocks,
		StopReason: stopReason,
		Usage:      extractUsageRaw(rawTop["usage"]),
		RawExtras:  ir.ExtractRawExtras(rawTop, "id", "object", "created_at", "status", "model", "output", "usage", "incomplete_details"),
	}, nil
}

func (c *Codec) EncodeResponse(resp *ir.CanonicalResponse, reqModel string) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("encode responses response: nil canonical response")
	}
	id := resp.ID
	if id == "" {
		id = ir.NextSynthID("resp")
	} else if !strings.HasPrefix(id, "resp_") {
		id = "resp_" + id
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = resp.Model
	}
	output := make([]any, 0, len(resp.Blocks))
	for _, b := range resp.Blocks {
		switch b.Kind {
		case ir.BlockThinking:
			if b.Thinking != "" || b.ThoughtSignature != "" {
				rsID := ir.RawString(b.RawExtras["id"])
				if rsID == "" {
					rsID = ir.NextSynthID("rs")
				}
				summary := []any{}
				if b.Thinking != "" {
					summary = []any{
						map[string]any{"type": "summary_text", "text": b.Thinking},
					}
				}
				item := map[string]any{
					"id":      rsID,
					"type":    "reasoning",
					"summary": summary,
				}
				if b.ThoughtSignature != "" {
					item["encrypted_content"] = b.ThoughtSignature
				}
				output = append(output, item)
			}
		case ir.BlockText:
			if b.Text != "" {
				output = append(output, map[string]any{
					"id":     ir.NextSynthID("msg"),
					"type":   "message",
					"status": "completed",
					"role":   "assistant",
					"content": []any{
						map[string]any{"type": "output_text", "text": b.Text, "annotations": []any{}},
					},
				})
			}
		case ir.BlockCustomTool, ir.BlockToolUse:
			callID := b.ToolCallID
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
			if b.Kind == ir.BlockCustomTool || b.IsCustom {
				output = append(output, map[string]any{
					"id":      ir.NextSynthID("ctc"),
					"type":    "custom_tool_call",
					"status":  "completed",
					"call_id": callID,
					"name":    b.ToolName,
					"input":   customToolInputString(b),
				})
			} else {
				args := b.RawInput
				if args == "" {
					args = ir.MarshalArgumentsJSON(b.ToolInput)
				}
				output = append(output, map[string]any{
					"id":        ir.NextSynthID("fc"),
					"type":      "function_call",
					"status":    "completed",
					"call_id":   callID,
					"name":      b.ToolName,
					"arguments": args,
				})
			}
		}
	}

	status := "completed"
	env := map[string]any{
		"id":         id,
		"object":     "response",
		"created_at": time.Now().Unix(),
		"status":     status,
		"model":      model,
		"output":     output,
		"usage": map[string]any{
			"input_tokens":  resp.Usage.InputTokens,
			"output_tokens": resp.Usage.OutputTokens,
			"total_tokens":  resp.Usage.InputTokens + resp.Usage.OutputTokens,
			"input_tokens_details": map[string]any{
				"cached_tokens": resp.Usage.CacheReadTokens,
			},
			"output_tokens_details": map[string]any{
				"reasoning_tokens": resp.Usage.ReasoningTokens,
			},
		},
	}
	if resp.StopReason == "max_tokens" {
		env["status"] = "incomplete"
		env["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
	} else if resp.StopReason == "refusal" {
		env["status"] = "incomplete"
		env["incomplete_details"] = map[string]any{"reason": "content_filter"}
	}
	return json.Marshal(env)
}

func decodeInputItems(raw json.RawMessage) []ir.CanonicalMessage {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 {
		return nil
	}
	if b[0] == '"' {
		var str string
		if err := json.Unmarshal(b, &str); err == nil {
			if str == "" {
				return nil
			}
			return []ir.CanonicalMessage{{
				Role:   "user",
				Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: str}},
			}}
		}
		return nil
	}
	items := ir.RawSlice(b)
	if len(items) == 0 {
		return nil
	}
	msgs := make([]ir.CanonicalMessage, 0, len(items))
	for _, rawItem := range items {
		rawObj, err := ir.DecodeRawMap(rawItem)
		if err != nil {
			continue
		}
		itemType := ir.RawString(rawObj["type"])
		if itemType == "" && ir.RawString(rawObj["role"]) != "" {
			itemType = "message"
		}
		switch itemType {
		case "message":
			role := strings.ToLower(strings.TrimSpace(ir.RawString(rawObj["role"])))
			if role == "" {
				role = "user"
			}
			blocks := decodeMessagePartsRaw(rawObj["content"])
			msgs = append(msgs, ir.CanonicalMessage{
				Role:      role,
				Blocks:    blocks,
				RawExtras: ir.ExtractRawExtras(rawObj, "type", "role", "content"),
			})
		case "reasoning":
			msgs = append(msgs, ir.CanonicalMessage{
				Role: "assistant",
				Blocks: []ir.ContentBlock{{
					Kind:             ir.BlockThinking,
					Thinking:         extractReasoningItemTextRaw(rawObj["summary"], rawObj["content"]),
					ThoughtSignature: ir.RawString(rawObj["encrypted_content"]),
					RawExtras:        ir.ExtractRawExtras(rawObj, "type", "summary", "content", "encrypted_content"),
				}},
			})
		case "function_call":
			callID := ir.RawString(rawObj["call_id"])
			if callID == "" {
				callID = ir.RawString(rawObj["id"])
			}
			rawArgs := ir.RawString(rawObj["arguments"])
			msgs = append(msgs, ir.CanonicalMessage{
				Role: "assistant",
				Blocks: []ir.ContentBlock{{
					Kind:       ir.BlockToolUse,
					ToolCallID: callID,
					ToolName:   ir.RawString(rawObj["name"]),
					ToolInput:  ir.ParseJSONArguments(rawArgs),
					RawInput:   rawArgs,
					RawExtras:  ir.ExtractRawExtras(rawObj, "type", "call_id", "name", "arguments"),
				}},
			})
		case "custom_tool_call":
			callID := ir.RawString(rawObj["call_id"])
			if callID == "" {
				callID = ir.RawString(rawObj["id"])
			}
			rawIn := ir.RawString(rawObj["input"])
			msgs = append(msgs, ir.CanonicalMessage{
				Role: "assistant",
				Blocks: []ir.ContentBlock{{
					Kind:       ir.BlockCustomTool,
					ToolCallID: callID,
					ToolName:   ir.RawString(rawObj["name"]),
					RawInput:   rawIn,
					IsCustom:   true,
					RawExtras:  ir.ExtractRawExtras(rawObj, "type", "call_id", "name", "input"),
				}},
			})
		case "function_call_output", "custom_tool_call_output":
			msgs = append(msgs, ir.CanonicalMessage{
				Role: "user",
				Blocks: []ir.ContentBlock{{
					Kind:       ir.BlockToolResult,
					ToolCallID: ir.RawString(rawObj["call_id"]),
					ToolOutput: ir.RawExtractToolResultText(rawObj["output"]),
					IsCustom:   itemType == "custom_tool_call_output",
					RawExtras:  ir.ExtractRawExtras(rawObj, "type", "call_id", "output"),
				}},
			})
		default:
			copied := make([]byte, len(rawItem))
			copy(copied, rawItem)
			msgs = append(msgs, ir.CanonicalMessage{
				Role: "user",
				Blocks: []ir.ContentBlock{{
					Kind:     ir.BlockRaw,
					RawBlock: copied,
				}},
			})
		}
	}
	return msgs
}

type responsesPartWire struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL string `json:"image_url"`
	Filename string `json:"filename"`
	FileURL  string `json:"file_url"`
	FileData string `json:"file_data"`
}

func decodeMessagePartsRaw(raw json.RawMessage) []ir.ContentBlock {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 {
		return nil
	}
	if b[0] == '"' {
		var s string
		if json.Unmarshal(b, &s) == nil {
			if s == "" {
				return nil
			}
			return []ir.ContentBlock{{Kind: ir.BlockText, Text: s}}
		}
		return nil
	}
	rawParts := ir.RawSlice(b)
	if len(rawParts) == 0 {
		return nil
	}
	blocks := make([]ir.ContentBlock, 0, len(rawParts))
	for _, rawPart := range rawParts {
		pb := bytes.TrimSpace(rawPart)
		if len(pb) == 0 || pb[0] != '{' {
			continue
		}
		var part responsesPartWire
		if json.Unmarshal(pb, &part) != nil {
			continue
		}
		switch part.Type {
		case "input_text", "output_text", "text":
			blocks = append(blocks, ir.ContentBlock{
				Kind: ir.BlockText,
				Text: part.Text,
			})
		case "input_image":
			u := part.ImageURL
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
		case "input_file":
			fname := part.Filename
			if part.FileURL != "" {
				blocks = append(blocks, ir.ContentBlock{
					Kind:       ir.BlockDocument,
					SourceType: "url",
					URL:        part.FileURL,
					Filename:   fname,
				})
			} else if part.FileData != "" {
				mt, data, ok := ir.ParseDataURI(part.FileData)
				if !ok {
					mt = "application/pdf"
					data = part.FileData
				}
				blocks = append(blocks, ir.ContentBlock{
					Kind:       ir.BlockDocument,
					SourceType: "base64",
					MediaType:  mt,
					Data:       data,
					Filename:   fname,
				})
			}
		default:
			copied := make([]byte, len(pb))
			copy(copied, pb)
			blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockRaw, RawBlock: copied})
		}
	}
	return blocks
}

func collectCustomToolCallIDs(msgs []ir.CanonicalMessage) map[string]bool {
	var ids map[string]bool
	for _, msg := range msgs {
		for _, b := range msg.Blocks {
			if (b.Kind == ir.BlockCustomTool || (b.Kind == ir.BlockToolUse && b.IsCustom)) && b.ToolCallID != "" {
				if ids == nil {
					ids = make(map[string]bool)
				}
				ids[b.ToolCallID] = true
			}
		}
	}
	return ids
}

func customToolInputString(b ir.ContentBlock) string {
	if b.RawInput != "" {
		return b.RawInput
	}
	if len(b.ToolInput) == 0 {
		return ""
	}
	if len(b.ToolInput) == 1 {
		if s, ok := b.ToolInput["input"].(string); ok {
			return s
		}
	}
	return ir.MarshalArgumentsJSON(b.ToolInput)
}

func encodeUserMessageToInput(blocks []ir.ContentBlock, sameFamily bool, customCallIDs map[string]bool) []any {
	items := make([]any, 0, len(blocks))
	pending := make([]any, 0)
	flush := func() {
		if len(pending) == 0 {
			return
		}
		items = append(items, map[string]any{
			"type":    "message",
			"role":    "user",
			"content": pending,
		})
		pending = make([]any, 0)
	}

	for _, b := range blocks {
		switch b.Kind {
		case ir.BlockToolResult:
			flush()
			outType := "function_call_output"
			if b.IsCustom || customCallIDs[b.ToolCallID] {
				outType = "custom_tool_call_output"
			}
			item := map[string]any{
				"type":    outType,
				"call_id": b.ToolCallID,
				"output":  b.ToolOutput,
			}
			if sameFamily {
				ir.MergeRawExtras(item, b.RawExtras, "type", "call_id", "output")
			}
			items = append(items, item)
		case ir.BlockText:
			pending = append(pending, map[string]any{"type": "input_text", "text": b.Text})
		case ir.BlockImage:
			if b.SourceType == "url" || (b.URL != "" && b.Data == "") {
				if b.URL != "" {
					pending = append(pending, map[string]any{"type": "input_image", "image_url": b.URL})
				}
			} else if b.Data != "" {
				mt := b.MediaType
				if mt == "" {
					mt = "image/png"
				}
				pending = append(pending, map[string]any{
					"type":      "input_image",
					"image_url": fmt.Sprintf("data:%s;base64,%s", mt, b.Data),
				})
			}
		case ir.BlockDocument:
			fname := b.Filename
			if fname == "" {
				fname = "document.pdf"
			}
			if b.SourceType == "url" || (b.URL != "" && b.Data == "") {
				if b.URL != "" {
					pending = append(pending, map[string]any{"type": "input_file", "file_url": b.URL, "filename": fname})
				}
			} else if b.Data != "" {
				mt := b.MediaType
				if mt == "" {
					mt = "application/pdf"
				}
				pending = append(pending, map[string]any{
					"type":      "input_file",
					"file_data": fmt.Sprintf("data:%s;base64,%s", mt, b.Data),
					"filename":  fname,
				})
			}
		case ir.BlockRaw:
			if sameFamily && len(b.RawBlock) > 0 {
				flush()
				copied := make([]byte, len(b.RawBlock))
				copy(copied, b.RawBlock)
				items = append(items, json.RawMessage(copied))
			}
		}
	}
	flush()
	return items
}

func encodeAssistantMessageToInput(blocks []ir.ContentBlock, sameFamily, isGrok bool) []any {
	items := make([]any, 0, len(blocks))
	pending := make([]any, 0)
	flush := func() {
		if len(pending) == 0 {
			return
		}
		items = append(items, map[string]any{
			"type":    "message",
			"role":    "assistant",
			"content": pending,
		})
		pending = make([]any, 0)
	}

	for _, b := range blocks {
		switch b.Kind {
		case ir.BlockThinking:
			if (b.Thinking != "" || b.ThoughtSignature != "") && !isGrok {
				flush()
				summary := []any{}
				if b.Thinking != "" {
					summary = []any{
						map[string]any{"type": "summary_text", "text": b.Thinking},
					}
				}
				item := map[string]any{
					"type":    "reasoning",
					"summary": summary,
				}
				if b.ThoughtSignature != "" {
					item["encrypted_content"] = b.ThoughtSignature
				}
				if sameFamily {
					ir.MergeRawExtras(item, b.RawExtras, "type", "summary", "encrypted_content")
				}
				items = append(items, item)
			}
		case ir.BlockText:
			if b.Text != "" {
				pending = append(pending, map[string]any{"type": "output_text", "text": b.Text})
			}
		case ir.BlockCustomTool, ir.BlockToolUse:
			flush()
			callID := b.ToolCallID
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
			if b.Kind == ir.BlockCustomTool || b.IsCustom {
				item := map[string]any{
					"type":    "custom_tool_call",
					"call_id": callID,
					"name":    b.ToolName,
					"input":   customToolInputString(b),
				}
				if sameFamily {
					ir.MergeRawExtras(item, b.RawExtras, "type", "call_id", "name", "input")
				}
				items = append(items, item)
			} else {
				args := b.RawInput
				if args == "" {
					args = ir.MarshalArgumentsJSON(b.ToolInput)
				}
				item := map[string]any{
					"type":      "function_call",
					"call_id":   callID,
					"name":      b.ToolName,
					"arguments": args,
				}
				if sameFamily {
					ir.MergeRawExtras(item, b.RawExtras, "type", "call_id", "name", "arguments")
				}
				items = append(items, item)
			}
		case ir.BlockRaw:
			if sameFamily && len(b.RawBlock) > 0 {
				flush()
				copied := make([]byte, len(b.RawBlock))
				copy(copied, b.RawBlock)
				items = append(items, json.RawMessage(copied))
			}
		}
	}
	flush()
	return items
}

func decodeTools(raw json.RawMessage) []ir.ToolDef {
	items := ir.RawSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]ir.ToolDef, 0, len(items))
	for _, item := range items {
		rawObj, err := ir.DecodeRawMap(item)
		if err != nil {
			continue
		}
		kind := ir.RawString(rawObj["type"])
		if kind == "" {
			kind = "function"
		}
		out = append(out, ir.ToolDef{
			Kind:        kind,
			Name:        ir.RawString(rawObj["name"]),
			Description: ir.RawString(rawObj["description"]),
			InputSchema: ir.RawMap(rawObj["parameters"]),
			Format:      ir.RawMap(rawObj["format"]),
			RawExtras:   ir.ExtractRawExtras(rawObj, "type", "name", "description", "parameters", "format"),
		})
	}
	return out
}

func encodeTools(tools []ir.ToolDef, sameFamily bool) []any {
	out := make([]any, 0, len(tools))
	for _, t := range tools {
		if !sameFamily && t.Kind == "BatchTool" {
			continue
		}
		if t.Kind == "custom" {
			if t.Name == "" {
				continue
			}
			item := map[string]any{
				"type": "custom",
				"name": t.Name,
			}
			if t.Description != "" {
				item["description"] = t.Description
			}
			if len(t.Format) > 0 {
				item["format"] = t.Format
			}
			if sameFamily {
				ir.MergeRawExtras(item, t.RawExtras, "type", "name", "description", "format")
			}
			out = append(out, item)
			continue
		}
		if t.Kind != "" && t.Kind != "function" && sameFamily {
			item := map[string]any{"type": t.Kind}
			if t.Name != "" {
				item["name"] = t.Name
			}
			if t.Description != "" {
				item["description"] = t.Description
			}
			if len(t.InputSchema) > 0 {
				item["parameters"] = t.InputSchema
			}
			if len(t.Format) > 0 {
				item["format"] = t.Format
			}
			ir.MergeRawExtras(item, t.RawExtras, "type", "name", "description", "parameters", "format")
			out = append(out, item)
			continue
		}
		if t.Name == "" {
			continue
		}
		schema := t.InputSchema
		if len(schema) == 0 {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		item := map[string]any{
			"type":       "function",
			"name":       t.Name,
			"parameters": schema,
		}
		if t.Description != "" {
			item["description"] = t.Description
		}
		if sameFamily {
			ir.MergeRawExtras(item, t.RawExtras, "type", "name", "description", "parameters")
		}
		out = append(out, item)
	}
	return out
}

func decodeToolChoice(raw json.RawMessage) *ir.ToolChoice {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 {
		return nil
	}
	if b[0] == '"' {
		var str string
		if err := json.Unmarshal(b, &str); err == nil && str != "" {
			return &ir.ToolChoice{Mode: str}
		}
		return nil
	}
	rawObj, err := ir.DecodeRawMap(b)
	if err != nil {
		return nil
	}
	kind := ir.RawString(rawObj["type"])
	name := ir.RawString(rawObj["name"])
	if kind == "" && name == "" {
		return nil
	}
	return &ir.ToolChoice{
		Mode:      "tool",
		ToolName:  name,
		ToolKind:  kind,
		RawExtras: ir.ExtractRawExtras(rawObj, "type", "name"),
	}
}

func encodeToolChoice(tc *ir.ToolChoice, sameFamily bool) any {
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
		kind := tc.ToolKind
		if kind == "" {
			kind = "function"
		}
		item := map[string]any{"type": kind, "name": tc.ToolName}
		if sameFamily {
			ir.MergeRawExtras(item, tc.RawExtras, "type", "name")
		}
		return item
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

func extractReasoningItemTextRaw(rawSummary, rawContent json.RawMessage) string {
	decodeTextList := func(raw json.RawMessage) []string {
		b := bytes.TrimSpace(raw)
		if len(b) == 0 || b[0] != '[' {
			return nil
		}
		var items []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(b, &items) != nil {
			return nil
		}
		var out []string
		for _, it := range items {
			if it.Text != "" {
				out = append(out, it.Text)
			}
		}
		return out
	}
	parts := decodeTextList(rawSummary)
	if len(parts) == 0 {
		parts = decodeTextList(rawContent)
	}
	return strings.Join(parts, "\n")
}

var (
	_ ir.Codec                = (*Codec)(nil)
	_ ir.StreamUsageExtractor = (*Codec)(nil)
	_ ir.ResponseCodec        = (*Codec)(nil)
)
