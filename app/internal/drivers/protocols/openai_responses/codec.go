package openairesponses

import (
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
	if method == http.MethodPost && subPath == "/v1/responses" {
		return ir.InboundMatch{
			Protocol: ir.ProtocolOpenAIResponses,
			Matched:  true,
		}, true
	}
	return ir.InboundMatch{}, false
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
	return ExtractUsageMap(m["usage"])
}

// MergeStreamUsage 从 Responses SSE 事件载荷（response.usage）中提取并更新 Usage。
func (c *Codec) MergeStreamUsage(data []byte, dst *ir.Usage) {
	if dst == nil {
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
	reqMap, err := ir.DecodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode responses request: %w", err)
	}
	rawTop, err := ir.DecodeRawMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode responses raw fields: %w", err)
	}

	resolvedModel := strings.TrimSpace(ir.AsString(reqMap["model"]))
	if resolvedModel == "" {
		resolvedModel = strings.TrimSpace(model)
	}

	out := &ir.CanonicalRequest{
		SourceProtocol:     sourceProto,
		Model:              resolvedModel,
		Stream:             isStream || ir.AsBool(reqMap["stream"]),
		PreviousResponseID: strings.TrimSpace(ir.AsString(reqMap["previous_response_id"])),
	}

	if inst := ir.AsString(reqMap["instructions"]); inst != "" {
		out.SystemBlocks = append(out.SystemBlocks, ir.SystemBlock{Text: inst})
	}

	if rawInput, ok := rawTop["input"]; ok && len(rawInput) > 0 {
		out.Messages = decodeInputItems(rawInput)
	}

	if maxOut, ok := ir.AsInt64(reqMap["max_output_tokens"]); ok && maxOut > 0 {
		out.MaxTokens = maxOut
	}
	if temp, ok := ir.AsFloat64(reqMap["temperature"]); ok {
		out.Temperature = &temp
	}
	if topP, ok := ir.AsFloat64(reqMap["top_p"]); ok {
		out.TopP = &topP
	}

	if rawReasoning, ok := rawTop["reasoning"]; ok && len(rawReasoning) > 0 {
		if rm, rerr := ir.DecodeJSONMap(rawReasoning); rerr == nil {
			rawRM, _ := ir.DecodeRawMap(rawReasoning)
			enabled := true
			out.Reasoning = &ir.ReasoningConfig{
				Enabled:   &enabled,
				Effort:    strings.TrimSpace(ir.AsString(rm["effort"])),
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
			inputItems = append(inputItems, encodeUserMessageToInput(msg.Blocks, sameFamily)...)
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

func (c *Codec) DecodeResponse(body []byte, reqModel string) (*ir.CanonicalResponse, error) {
	respMap, err := ir.DecodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode responses response: %w", err)
	}
	rawTop, _ := ir.DecodeRawMap(body)

	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = strings.TrimSpace(ir.AsString(respMap["model"]))
	}
	id := ir.AsString(respMap["id"])
	if id == "" {
		id = ir.NextSynthID("resp")
	}

	blocks := make([]ir.ContentBlock, 0, 4)
	hasToolUse := false

	for _, rawItem := range ir.AsSlice(respMap["output"]) {
		item := ir.AsMap(rawItem)
		if item == nil {
			continue
		}
		switch ir.AsString(item["type"]) {
		case "reasoning":
			if text := extractReasoningItemText(item); text != "" {
				blocks = append(blocks, ir.ContentBlock{
					Kind:             ir.BlockThinking,
					Thinking:         text,
					ThoughtSignature: ir.AsString(item["encrypted_content"]),
				})
			}
		case "message":
			for _, rawPart := range ir.AsSlice(item["content"]) {
				part := ir.AsMap(rawPart)
				if part == nil {
					continue
				}
				switch ir.AsString(part["type"]) {
				case "output_text", "text":
					if t := ir.AsString(part["text"]); t != "" {
						blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockText, Text: t})
					}
				case "refusal":
					if t := ir.AsString(part["refusal"]); t != "" {
						blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockText, Text: t})
					}
				}
			}
		case "function_call":
			hasToolUse = true
			callID := ir.AsString(item["call_id"])
			if callID == "" {
				callID = ir.AsString(item["id"])
			}
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
			rawArgs := ir.AsString(item["arguments"])
			blocks = append(blocks, ir.ContentBlock{
				Kind:       ir.BlockToolUse,
				ToolCallID: callID,
				ToolName:   ir.AsString(item["name"]),
				ToolInput:  ir.ParseJSONArguments(rawArgs),
				RawInput:   rawArgs,
			})
		case "custom_tool_call":
			hasToolUse = true
			callID := ir.AsString(item["call_id"])
			if callID == "" {
				callID = ir.AsString(item["id"])
			}
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
			rawInput := ir.AsString(item["input"])
			blocks = append(blocks, ir.ContentBlock{
				Kind:       ir.BlockCustomTool,
				ToolCallID: callID,
				ToolName:   ir.AsString(item["name"]),
				RawInput:   rawInput,
				IsCustom:   true,
			})
		}
	}

	stopReason := "end_turn"
	if hasToolUse {
		stopReason = "tool_use"
	} else if ir.AsString(respMap["status"]) == "incomplete" {
		if inc := ir.AsMap(respMap["incomplete_details"]); inc != nil {
			switch ir.AsString(inc["reason"]) {
			case "max_output_tokens", "max_tokens":
				stopReason = "max_tokens"
			case "content_filter":
				stopReason = "refusal"
			}
		}
	}

	return &ir.CanonicalResponse{
		ID:         id,
		Model:      model,
		Role:       "assistant",
		Blocks:     blocks,
		StopReason: stopReason,
		Usage:      ExtractUsageMap(respMap["usage"]),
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
			if b.Thinking != "" {
				item := map[string]any{
					"id":   ir.NextSynthID("rs"),
					"type": "reasoning",
					"summary": []any{
						map[string]any{"type": "summary_text", "text": b.Thinking},
					},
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
		case ir.BlockCustomTool:
			callID := b.ToolCallID
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
			output = append(output, map[string]any{
				"id":      ir.NextSynthID("ctc"),
				"type":    "custom_tool_call",
				"status":  "completed",
				"call_id": callID,
				"name":    b.ToolName,
				"input":   b.RawInput,
			})
		case ir.BlockToolUse:
			callID := b.ToolCallID
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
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
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		if str == "" {
			return nil
		}
		return []ir.CanonicalMessage{{
			Role:   "user",
			Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: str}},
		}}
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	msgs := make([]ir.CanonicalMessage, 0, len(items))
	for _, rawItem := range items {
		item, err := ir.DecodeJSONMap(rawItem)
		if err != nil {
			continue
		}
		rawObj, _ := ir.DecodeRawMap(rawItem)
		itemType := ir.AsString(item["type"])
		if itemType == "" && ir.AsString(item["role"]) != "" {
			itemType = "message"
		}
		switch itemType {
		case "message":
			role := strings.ToLower(strings.TrimSpace(ir.AsString(item["role"])))
			if role == "" {
				role = "user"
			}
			blocks := decodeMessageParts(item["content"])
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
					Thinking:         extractReasoningItemText(item),
					ThoughtSignature: ir.AsString(item["encrypted_content"]),
					RawExtras:        ir.ExtractRawExtras(rawObj, "type", "summary", "content", "encrypted_content"),
				}},
			})
		case "function_call":
			callID := ir.AsString(item["call_id"])
			if callID == "" {
				callID = ir.AsString(item["id"])
			}
			rawArgs := ir.AsString(item["arguments"])
			msgs = append(msgs, ir.CanonicalMessage{
				Role: "assistant",
				Blocks: []ir.ContentBlock{{
					Kind:       ir.BlockToolUse,
					ToolCallID: callID,
					ToolName:   ir.AsString(item["name"]),
					ToolInput:  ir.ParseJSONArguments(rawArgs),
					RawInput:   rawArgs,
					RawExtras:  ir.ExtractRawExtras(rawObj, "type", "call_id", "name", "arguments"),
				}},
			})
		case "custom_tool_call":
			callID := ir.AsString(item["call_id"])
			if callID == "" {
				callID = ir.AsString(item["id"])
			}
			rawIn := ir.AsString(item["input"])
			msgs = append(msgs, ir.CanonicalMessage{
				Role: "assistant",
				Blocks: []ir.ContentBlock{{
					Kind:       ir.BlockCustomTool,
					ToolCallID: callID,
					ToolName:   ir.AsString(item["name"]),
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
					ToolCallID: ir.AsString(item["call_id"]),
					ToolOutput: ir.ExtractToolResultText(item["output"]),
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

func decodeMessageParts(content any) []ir.ContentBlock {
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
		case "input_text", "output_text", "text":
			blocks = append(blocks, ir.ContentBlock{
				Kind: ir.BlockText,
				Text: ir.AsString(part["text"]),
			})
		case "input_image":
			u := ir.AsString(part["image_url"])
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
			fname := ir.AsString(part["filename"])
			if u := ir.AsString(part["file_url"]); u != "" {
				blocks = append(blocks, ir.ContentBlock{
					Kind:       ir.BlockDocument,
					SourceType: "url",
					URL:        u,
					Filename:   fname,
				})
			} else if fd := ir.AsString(part["file_data"]); fd != "" {
				mt, data, ok := ir.ParseDataURI(fd)
				if !ok {
					mt = "application/pdf"
					data = fd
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
			if raw, err := json.Marshal(part); err == nil {
				blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockRaw, RawBlock: raw})
			}
		}
	}
	return blocks
}

func encodeUserMessageToInput(blocks []ir.ContentBlock, sameFamily bool) []any {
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
			if b.IsCustom {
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
			if b.Thinking != "" && !isGrok {
				flush()
				item := map[string]any{
					"type": "reasoning",
					"summary": []any{
						map[string]any{"type": "summary_text", "text": b.Thinking},
					},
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
		case ir.BlockCustomTool:
			flush()
			callID := b.ToolCallID
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
			item := map[string]any{
				"type":    "custom_tool_call",
				"call_id": callID,
				"name":    b.ToolName,
				"input":   b.RawInput,
			}
			if sameFamily {
				ir.MergeRawExtras(item, b.RawExtras, "type", "call_id", "name", "input")
			}
			items = append(items, item)
		case ir.BlockToolUse:
			flush()
			callID := b.ToolCallID
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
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
		rawObj, _ := ir.DecodeRawMap(item)
		kind := ir.AsString(m["type"])
		if kind == "" {
			kind = "function"
		}
		out = append(out, ir.ToolDef{
			Kind:        kind,
			Name:        ir.AsString(m["name"]),
			Description: ir.AsString(m["description"]),
			InputSchema: ir.AsMap(m["parameters"]),
			Format:      ir.AsMap(m["format"]),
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
			ir.MergeRawExtras(item, t.RawExtras, "type", "name", "description")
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
	var str string
	if err := json.Unmarshal(raw, &str); err == nil && str != "" {
		return &ir.ToolChoice{Mode: str}
	}
	m, err := ir.DecodeJSONMap(raw)
	if err != nil {
		return nil
	}
	rawObj, _ := ir.DecodeRawMap(raw)
	kind := ir.AsString(m["type"])
	name := ir.AsString(m["name"])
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

func extractReasoningItemText(item map[string]any) string {
	var parts []string
	for _, s := range ir.AsSlice(item["summary"]) {
		if sm := ir.AsMap(s); sm != nil {
			if t := ir.AsString(sm["text"]); t != "" {
				parts = append(parts, t)
			}
		}
	}
	if len(parts) == 0 {
		for _, c := range ir.AsSlice(item["content"]) {
			if cm := ir.AsMap(c); cm != nil {
				if t := ir.AsString(cm["text"]); t != "" {
					parts = append(parts, t)
				}
			}
		}
	}
	return strings.Join(parts, "\n")
}

var (
	_ ir.Codec                = (*Codec)(nil)
	_ ir.StreamUsageExtractor = (*Codec)(nil)
	_ ir.ResponseCodec        = (*Codec)(nil)
)
