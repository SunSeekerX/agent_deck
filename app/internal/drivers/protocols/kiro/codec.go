package kiro

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"agent_deck/internal/drivers/protocols/ir"
)

const (
	defaultKiroOrigin      = "AI_EDITOR"
	defaultKiroTriggerType = "MANUAL"
)

// Codec 实现 Kiro / Amazon Q Developer AWS EventStream 协议驱动。
type Codec struct{}

// New 创建 Kiro AWS EventStream 协议驱动实例。
func New() *Codec {
	return &Codec{}
}

func (c *Codec) ID() ir.ProtocolID {
	return ir.ProtocolKiroEventStream
}

func (c *Codec) Family() ir.ProtocolFamily {
	return ir.FamilyKiro
}

func (c *Codec) MatchInbound(method, subPath string, _ url.Values) (ir.InboundMatch, bool) {
	if method != http.MethodPost {
		return ir.InboundMatch{}, false
	}
	switch subPath {
	case "/generateAssistantResponse", "/kiro/generateAssistantResponse", "/v1/kiro/messages":
		return ir.InboundMatch{
			Protocol: ir.ProtocolKiroEventStream,
			Matched:  true,
		}, true
	default:
		return ir.InboundMatch{}, false
	}
}

func (c *Codec) BuildUpstreamURL(spec ir.UpstreamSpec, _ string, _, _ bool, _ string) string {
	base := strings.TrimRight(strings.TrimSpace(spec.BaseURL), "/")
	lowBase := strings.ToLower(base)
	if strings.HasSuffix(lowBase, "/generateassistantresponse") {
		return base
	}
	return base + "/generateAssistantResponse"
}

func (c *Codec) ApplyUpstreamHeaders(req *http.Request, _ http.Header, spec ir.UpstreamSpec, _, _ bool) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", EventStreamContentType)
	req.Header.Set("Accept-Encoding", "identity")
	if !ir.HasCustomAuthorization(spec.ExtraHeaders) && spec.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+spec.APIKey)
	}
	req.Header.Set("x-amzn-codewhisperer-optout", "true")
	ir.CopyExtraHeaders(req, spec.ExtraHeaders)
}

// PatchSameProtocolBody 在同协议透传路径中按需替换 conversationState 内嵌的 modelId 字段。
func (c *Codec) PatchSameProtocolBody(body []byte, reqModel, targetModel string) []byte {
	if len(body) == 0 || targetModel == "" || targetModel == reqModel {
		return body
	}
	doc, err := ir.DecodeJSONMap(body)
	if err != nil {
		return body
	}
	state := ir.AsMap(doc["conversationState"])
	if state == nil {
		return body
	}
	changed := false
	if cur := ir.AsMap(state["currentMessage"]); cur != nil {
		if uim := ir.AsMap(cur["userInputMessage"]); uim != nil {
			uim["modelId"] = targetModel
			changed = true
		}
	}
	for _, rawH := range ir.AsSlice(state["history"]) {
		hm := ir.AsMap(rawH)
		if hm == nil {
			continue
		}
		if uim := ir.AsMap(hm["userInputMessage"]); uim != nil {
			if ir.AsString(uim["modelId"]) != "" {
				uim["modelId"] = targetModel
				changed = true
			}
		}
	}
	if !changed {
		return body
	}
	patched, err := json.Marshal(doc)
	if err != nil {
		return body
	}
	return patched
}

type kiroUsageInnerWire struct {
	InputTokens           int64 `json:"inputTokens"`
	InputTokensSnake      int64 `json:"input_tokens"`
	OutputTokens          int64 `json:"outputTokens"`
	OutputTokensSnake     int64 `json:"output_tokens"`
	CacheReadInputTokens  int64 `json:"cacheReadInputTokens"`
	CacheWriteInputTokens int64 `json:"cacheWriteInputTokens"`
	ReasoningTokens       int64 `json:"reasoningTokens"`
}

func (u kiroUsageInnerWire) toIR() ir.Usage {
	in := u.InputTokens
	if in == 0 {
		in = u.InputTokensSnake
	}
	out := u.OutputTokens
	if out == 0 {
		out = u.OutputTokensSnake
	}
	return ir.Usage{
		InputTokens:      in,
		OutputTokens:     out,
		CacheReadTokens:  u.CacheReadInputTokens,
		CacheWriteTokens: u.CacheWriteInputTokens,
		ReasoningTokens:  u.ReasoningTokens,
	}
}

func extractKiroUsageBytes(raw []byte) ir.Usage {
	if !bytes.Contains(raw, []byte("Token")) && !bytes.Contains(raw, []byte("token")) && !bytes.Contains(raw, []byte("usage")) && !ir.ContainsJSONEscapedIdent(raw) {
		return ir.Usage{}
	}
	var doc struct {
		Usage             *kiroUsageInnerWire `json:"usage"`
		InputTokens       int64               `json:"inputTokens"`
		InputTokensSnake  int64               `json:"input_tokens"`
		OutputTokens      int64               `json:"outputTokens"`
		OutputTokensSnake int64               `json:"output_tokens"`
	}
	if err := json.Unmarshal(raw, &doc); err == nil {
		if doc.Usage != nil {
			return doc.Usage.toIR()
		}
		in := doc.InputTokens
		if in == 0 {
			in = doc.InputTokensSnake
		}
		out := doc.OutputTokens
		if out == 0 {
			out = doc.OutputTokensSnake
		}
		return ir.Usage{InputTokens: in, OutputTokens: out}
	}
	if m, err := ir.DecodeJSONMap(raw); err == nil {
		return extractKiroUsageFromMap(m)
	}
	return ir.Usage{}
}

// ExtractUsage 从 Kiro AWS EventStream 二进制载荷或 JSON 响应中提取 Usage。
func (c *Codec) ExtractUsage(body []byte) ir.Usage {
	if len(body) == 0 {
		return ir.Usage{}
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		return extractKiroUsageBytes(trimmed)
	}
	frames, err := DecodeEventStreamAll(body)
	if err != nil && len(frames) == 0 {
		return ir.Usage{}
	}
	var usage ir.Usage
	for _, f := range frames {
		if len(f.Payload) == 0 {
			continue
		}
		u := extractKiroUsageBytes(f.Payload)
		if u.InputTokens > 0 {
			usage.InputTokens = u.InputTokens
		}
		if u.OutputTokens > 0 {
			usage.OutputTokens = u.OutputTokens
		}
		if u.CacheReadTokens > 0 {
			usage.CacheReadTokens = u.CacheReadTokens
		}
		if u.CacheWriteTokens > 0 {
			usage.CacheWriteTokens = u.CacheWriteTokens
		}
		if u.ReasoningTokens > 0 {
			usage.ReasoningTokens = u.ReasoningTokens
		}
	}
	return usage
}

func extractKiroUsageFromMap(m map[string]any) ir.Usage {
	var out ir.Usage
	if u := ir.AsMap(m["usage"]); u != nil {
		out.InputTokens, _ = ir.AsInt64(u["inputTokens"])
		if out.InputTokens == 0 {
			out.InputTokens, _ = ir.AsInt64(u["input_tokens"])
		}
		out.OutputTokens, _ = ir.AsInt64(u["outputTokens"])
		if out.OutputTokens == 0 {
			out.OutputTokens, _ = ir.AsInt64(u["output_tokens"])
		}
		out.CacheReadTokens, _ = ir.AsInt64(u["cacheReadInputTokens"])
		out.CacheWriteTokens, _ = ir.AsInt64(u["cacheWriteInputTokens"])
		out.ReasoningTokens, _ = ir.AsInt64(u["reasoningTokens"])
		return out
	}
	if in, ok := ir.AsInt64(m["inputTokens"]); ok {
		out.InputTokens = in
	}
	if outTok, ok := ir.AsInt64(m["outputTokens"]); ok {
		out.OutputTokens = outTok
	}
	if in, ok := ir.AsInt64(m["input_tokens"]); ok && out.InputTokens == 0 {
		out.InputTokens = in
	}
	if outTok, ok := ir.AsInt64(m["output_tokens"]); ok && out.OutputTokens == 0 {
		out.OutputTokens = outTok
	}
	return out
}

type kiroToolSpecWire struct {
	ToolSpecification *struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		InputSchema *struct {
			JSON json.RawMessage `json:"json"`
		} `json:"inputSchema"`
	} `json:"toolSpecification"`
}

type kiroToolResultWire struct {
	ToolUseID string `json:"toolUseId"`
	Status    string `json:"status"`
	Content   []struct {
		Text string `json:"text"`
	} `json:"content"`
}

type kiroUserInputWire struct {
	Content                 string `json:"content"`
	ModelID                 string `json:"modelId"`
	UserInputMessageContext *struct {
		Tools       []kiroToolSpecWire   `json:"tools"`
		ToolResults []kiroToolResultWire `json:"toolResults"`
	} `json:"userInputMessageContext"`
}

type kiroAssistantMsgWire struct {
	Content  string `json:"content"`
	ToolUses []struct {
		ToolUseID string          `json:"toolUseId"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
	} `json:"toolUses"`
}

type kiroConversationStateWire struct {
	ConversationID  string `json:"conversationId"`
	ChatTriggerType string `json:"chatTriggerType"`
	History         []struct {
		UserInputMessage         *kiroUserInputWire    `json:"userInputMessage"`
		AssistantResponseMessage *kiroAssistantMsgWire `json:"assistantResponseMessage"`
	} `json:"history"`
	CurrentMessage *struct {
		UserInputMessage *kiroUserInputWire `json:"userInputMessage"`
	} `json:"currentMessage"`
}

func (c *Codec) DecodeRequest(body []byte, model string, isStream bool) (*ir.CanonicalRequest, error) {
	rawTop, err := ir.DecodeRawMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode kiro request: %w", err)
	}

	rawState := bytes.TrimSpace(rawTop["conversationState"])
	if len(rawState) == 0 || rawState[0] != '{' {
		return nil, fmt.Errorf("decode kiro request: missing conversationState")
	}
	var state kiroConversationStateWire
	if err := json.Unmarshal(rawState, &state); err != nil {
		return nil, fmt.Errorf("decode kiro request: %w", err)
	}

	out := &ir.CanonicalRequest{
		SourceProtocol: ir.ProtocolKiroEventStream,
		Model:          strings.TrimSpace(model),
		Stream:         isStream,
	}

	for _, hm := range state.History {
		if hm.UserInputMessage != nil {
			if out.Model == "" {
				out.Model = strings.TrimSpace(hm.UserInputMessage.ModelID)
			}
			if msg, ok := decodeKiroUserInputWire(hm.UserInputMessage); ok {
				out.Messages = append(out.Messages, msg)
			}
		}
		if hm.AssistantResponseMessage != nil {
			if msg, ok := decodeKiroAssistantMsgWire(hm.AssistantResponseMessage); ok {
				out.Messages = append(out.Messages, msg)
			}
		}
	}

	if state.CurrentMessage != nil && state.CurrentMessage.UserInputMessage != nil {
		uim := state.CurrentMessage.UserInputMessage
		if mid := strings.TrimSpace(uim.ModelID); mid != "" {
			out.Model = mid
		}
		if uim.UserInputMessageContext != nil {
			out.Tools = decodeKiroToolsWire(uim.UserInputMessageContext.Tools)
		}
		if msg, ok := decodeKiroUserInputWire(uim); ok {
			out.Messages = append(out.Messages, msg)
		}
	}

	out.RawExtras = ir.ExtractRawExtras(rawTop, "conversationState")
	if state.ConversationID != "" {
		if out.RawExtras == nil {
			out.RawExtras = make(map[string]json.RawMessage)
		}
		if b, merr := json.Marshal(state.ConversationID); merr == nil {
			out.RawExtras["_kiro_conversation_id"] = b
		}
	}
	if state.ChatTriggerType != "" {
		if out.RawExtras == nil {
			out.RawExtras = make(map[string]json.RawMessage)
		}
		if b, merr := json.Marshal(state.ChatTriggerType); merr == nil {
			out.RawExtras["_kiro_chat_trigger_type"] = b
		}
	}
	return out, nil
}

func (c *Codec) EncodeRequest(req *ir.CanonicalRequest, targetModel string) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("encode kiro request: nil canonical request")
	}

	model := strings.TrimSpace(targetModel)
	if model == "" {
		model = strings.TrimSpace(req.Model)
	}

	sameSource := req.SourceProtocol == "" || req.SourceProtocol == ir.ProtocolKiroEventStream
	out := make(map[string]any, 4)
	if sameSource {
		ir.MergeRawExtras(out, req.RawExtras, "conversationState", "_kiro_conversation_id", "_kiro_chat_trigger_type")
	}

	convID := ""
	triggerType := defaultKiroTriggerType
	if sameSource && req.RawExtras != nil {
		if rawID, ok := req.RawExtras["_kiro_conversation_id"]; ok {
			_ = json.Unmarshal(rawID, &convID)
		}
		if rawTrig, ok := req.RawExtras["_kiro_chat_trigger_type"]; ok {
			var t string
			if json.Unmarshal(rawTrig, &t) == nil && t != "" {
				triggerType = t
			}
		}
	}
	if convID == "" {
		convID = ir.NextSynthID("conv")
	}

	stripBilling := req.SourceProtocol == ir.ProtocolAnthropicMessages
	sysText := ir.SystemBlocksText(req.SystemBlocks, stripBilling)

	// 规范化消息列表：确保系统提示词并入首条用户消息或独立前置轮次
	normMsgs := make([]ir.CanonicalMessage, 0, len(req.Messages)+1)
	for _, m := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role == "system" || role == "developer" {
			t := collectTextBlocks(m.Blocks, stripBilling)
			if t != "" {
				if sysText == "" {
					sysText = t
				} else {
					sysText += "\n\n" + t
				}
			}
			continue
		}
		normMsgs = append(normMsgs, m)
	}

	if sysText != "" {
		if len(normMsgs) > 0 && !strings.EqualFold(normMsgs[0].Role, "assistant") {
			prefixed := make([]ir.ContentBlock, 0, len(normMsgs[0].Blocks)+1)
			prefixed = append(prefixed, ir.ContentBlock{Kind: ir.BlockText, Text: sysText})
			prefixed = append(prefixed, normMsgs[0].Blocks...)
			normMsgs[0].Blocks = prefixed
		} else {
			normMsgs = append([]ir.CanonicalMessage{
				{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: sysText}}},
				{Role: "assistant", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "Understood."}}},
			}, normMsgs...)
		}
	}

	var history []any
	var currentMsg map[string]any

	if len(normMsgs) == 0 {
		currentMsg = buildKiroUserInputMessage("Continue.", model, nil, nil)
	} else {
		lastIdx := len(normMsgs) - 1
		for i := 0; i < lastIdx; i++ {
			m := normMsgs[i]
			if strings.EqualFold(m.Role, "assistant") {
				history = append(history, map[string]any{
					"assistantResponseMessage": encodeKiroAssistantMsg(m.Blocks),
				})
			} else {
				text, toolResults := splitKiroUserBlocks(m.Blocks)
				history = append(history, map[string]any{
					"userInputMessage": buildKiroUserInputMessage(text, model, nil, toolResults),
				})
			}
		}
		last := normMsgs[lastIdx]
		if strings.EqualFold(last.Role, "assistant") {
			history = append(history, map[string]any{
				"assistantResponseMessage": encodeKiroAssistantMsg(last.Blocks),
			})
			currentMsg = buildKiroUserInputMessage("Continue.", model, encodeKiroTools(req.Tools), nil)
		} else {
			text, toolResults := splitKiroUserBlocks(last.Blocks)
			currentMsg = buildKiroUserInputMessage(text, model, encodeKiroTools(req.Tools), toolResults)
		}
	}

	state := map[string]any{
		"chatTriggerType": triggerType,
		"conversationId":  convID,
		"currentMessage": map[string]any{
			"userInputMessage": currentMsg,
		},
	}
	if len(history) > 0 {
		state["history"] = history
	}
	out["conversationState"] = state
	return json.Marshal(out)
}

// DecodeResponse 将 Kiro AWS EventStream 二进制帧流或 JSON 响应解码为 CanonicalResponse。
func (c *Codec) DecodeResponse(body []byte, reqModel string) (*ir.CanonicalResponse, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("decode kiro response: empty body")
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		m, err := ir.DecodeJSONMap(trimmed)
		if err != nil {
			return nil, fmt.Errorf("decode kiro json response: %w", err)
		}
		blocks := make([]ir.ContentBlock, 0, 2)
		if content := ir.AsString(m["content"]); content != "" {
			blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockText, Text: content})
		}
		return &ir.CanonicalResponse{
			ID:         ir.NextSynthID("kiro"),
			Model:      reqModel,
			Role:       "assistant",
			Blocks:     blocks,
			StopReason: "end_turn",
			Usage:      extractKiroUsageFromMap(m),
		}, nil
	}

	frames, err := DecodeEventStreamAll(body)
	if err != nil {
		return nil, fmt.Errorf("decode kiro eventstream: %w", err)
	}

	var textBuf strings.Builder
	var thinkBuf strings.Builder
	type toolAcc struct {
		id    string
		name  string
		input strings.Builder
	}
	toolOrder := make([]string, 0)
	toolsByID := make(map[string]*toolAcc)
	var usage ir.Usage

	for _, f := range frames {
		if f.MessageType() == "exception" || f.MessageType() == "error" {
			return nil, fmt.Errorf("kiro eventstream exception %s: %s", f.ExceptionType(), string(f.Payload))
		}
		if len(f.Payload) == 0 {
			continue
		}
		payloadMap, merr := ir.DecodeJSONMap(f.Payload)
		if merr != nil {
			continue
		}
		switch f.EventType() {
		case "assistantResponseEvent":
			if s := ir.AsString(payloadMap["content"]); s != "" {
				textBuf.WriteString(s)
			}
		case "reasoningContentEvent":
			if s := ir.AsString(payloadMap["text"]); s != "" {
				thinkBuf.WriteString(s)
			} else if s := ir.AsString(payloadMap["content"]); s != "" {
				thinkBuf.WriteString(s)
			}
		case "toolUseEvent":
			callID := ir.AsString(payloadMap["toolUseId"])
			if callID == "" {
				callID = ir.NextSynthID("toolu_kiro")
			}
			acc, exists := toolsByID[callID]
			if !exists {
				acc = &toolAcc{id: callID}
				toolsByID[callID] = acc
				toolOrder = append(toolOrder, callID)
			}
			if name := ir.AsString(payloadMap["name"]); name != "" {
				acc.name = name
			}
			switch inp := payloadMap["input"].(type) {
			case string:
				acc.input.WriteString(inp)
			case map[string]any:
				acc.input.WriteString(ir.MarshalArgumentsJSON(inp))
			}
		case "meteringEvent", "metadataEvent":
			u := extractKiroUsageFromMap(payloadMap)
			if u.InputTokens > 0 {
				usage.InputTokens = u.InputTokens
			}
			if u.OutputTokens > 0 {
				usage.OutputTokens = u.OutputTokens
			}
			if u.CacheReadTokens > 0 {
				usage.CacheReadTokens = u.CacheReadTokens
			}
			if u.CacheWriteTokens > 0 {
				usage.CacheWriteTokens = u.CacheWriteTokens
			}
		}
	}

	blocks := make([]ir.ContentBlock, 0, 2+len(toolOrder))
	if thinkBuf.Len() > 0 {
		blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockThinking, Thinking: thinkBuf.String()})
	}
	if textBuf.Len() > 0 {
		blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockText, Text: textBuf.String()})
	}
	for _, id := range toolOrder {
		acc := toolsByID[id]
		rawArgs := acc.input.String()
		blocks = append(blocks, ir.ContentBlock{
			Kind:       ir.BlockToolUse,
			ToolCallID: acc.id,
			ToolName:   acc.name,
			ToolInput:  ir.ParseJSONArguments(rawArgs),
			RawInput:   rawArgs,
		})
	}

	stopReason := "end_turn"
	if len(toolOrder) > 0 {
		stopReason = "tool_use"
	}
	return &ir.CanonicalResponse{
		ID:         ir.NextSynthID("kiro"),
		Model:      reqModel,
		Role:       "assistant",
		Blocks:     blocks,
		StopReason: stopReason,
		Usage:      usage,
	}, nil
}

// EncodeResponse 将 CanonicalResponse 编码为标准 Kiro AWS EventStream 二进制帧流。
func (c *Codec) EncodeResponse(resp *ir.CanonicalResponse, _ string) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("encode kiro response: nil canonical response")
	}
	var out bytes.Buffer
	writeEvent := func(eventType string, payload any) error {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		frameBytes, err := EncodeEventStreamFrame(EventStreamFrame{
			Headers: []EventStreamHeader{
				StringHeader(":message-type", "event"),
				StringHeader(":event-type", eventType),
				StringHeader(":content-type", "application/json"),
			},
			Payload: raw,
		})
		if err != nil {
			return err
		}
		_, err = out.Write(frameBytes)
		return err
	}

	for _, b := range resp.Blocks {
		switch b.Kind {
		case ir.BlockThinking:
			if b.Thinking != "" {
				if err := writeEvent("reasoningContentEvent", map[string]any{"text": b.Thinking}); err != nil {
					return nil, err
				}
			}
		case ir.BlockText:
			if b.Text != "" {
				if err := writeEvent("assistantResponseEvent", map[string]any{"content": b.Text}); err != nil {
					return nil, err
				}
			}
		case ir.BlockToolUse, ir.BlockCustomTool:
			callID := b.ToolCallID
			if callID == "" {
				callID = ir.NextSynthID("toolu_kiro")
			}
			var rawArgs string
			if b.Kind == ir.BlockCustomTool || b.IsCustom {
				rawArgs = ir.MarshalArgumentsJSON(map[string]any{"input": b.RawInput})
			} else if b.RawInput != "" {
				rawArgs = b.RawInput
			} else {
				rawArgs = ir.MarshalArgumentsJSON(b.ToolInput)
			}
			if err := writeEvent("toolUseEvent", map[string]any{
				"toolUseId": callID,
				"name":      b.ToolName,
				"input":     rawArgs,
				"stop":      true,
			}); err != nil {
				return nil, err
			}
		}
	}

	if resp.Usage.InputTokens > 0 || resp.Usage.OutputTokens > 0 {
		if err := writeEvent("meteringEvent", map[string]any{
			"usage": map[string]any{
				"inputTokens":           resp.Usage.InputTokens,
				"outputTokens":          resp.Usage.OutputTokens,
				"cacheReadInputTokens":  resp.Usage.CacheReadTokens,
				"cacheWriteInputTokens": resp.Usage.CacheWriteTokens,
			},
		}); err != nil {
			return nil, err
		}
	}

	return out.Bytes(), nil
}

func decodeKiroUserInputWire(uim *kiroUserInputWire) (ir.CanonicalMessage, bool) {
	blocks := make([]ir.ContentBlock, 0, 2)
	if uim.UserInputMessageContext != nil {
		for _, tr := range uim.UserInputMessageContext.ToolResults {
			var parts []string
			for _, cm := range tr.Content {
				if cm.Text != "" {
					parts = append(parts, cm.Text)
				}
			}
			blocks = append(blocks, ir.ContentBlock{
				Kind:       ir.BlockToolResult,
				ToolCallID: tr.ToolUseID,
				ToolOutput: strings.Join(parts, "\n"),
				IsError:    strings.EqualFold(tr.Status, "error"),
			})
		}
	}
	if uim.Content != "" {
		blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockText, Text: uim.Content})
	}
	if len(blocks) == 0 {
		return ir.CanonicalMessage{}, false
	}
	return ir.CanonicalMessage{Role: "user", Blocks: blocks}, true
}

func decodeKiroAssistantMsgWire(arm *kiroAssistantMsgWire) (ir.CanonicalMessage, bool) {
	blocks := make([]ir.ContentBlock, 0, 2)
	if arm.Content != "" {
		blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockText, Text: arm.Content})
	}
	for _, tu := range arm.ToolUses {
		blocks = append(blocks, ir.ContentBlock{
			Kind:       ir.BlockToolUse,
			ToolCallID: tu.ToolUseID,
			ToolName:   tu.Name,
			ToolInput:  ir.RawMapOrEmpty(tu.Input),
		})
	}
	if len(blocks) == 0 {
		return ir.CanonicalMessage{}, false
	}
	return ir.CanonicalMessage{Role: "assistant", Blocks: blocks}, true
}

func decodeKiroToolsWire(rawTools []kiroToolSpecWire) []ir.ToolDef {
	if len(rawTools) == 0 {
		return nil
	}
	out := make([]ir.ToolDef, 0, len(rawTools))
	for _, tm := range rawTools {
		spec := tm.ToolSpecification
		if spec == nil || spec.Name == "" {
			continue
		}
		var schema map[string]any
		if spec.InputSchema != nil {
			schema = ir.RawMap(spec.InputSchema.JSON)
		}
		if len(schema) == 0 {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, ir.ToolDef{
			Kind:        "function",
			Name:        spec.Name,
			Description: spec.Description,
			InputSchema: schema,
		})
	}
	return out
}

func encodeKiroTools(tools []ir.ToolDef) []any {
	out := make([]any, 0, len(tools))
	for _, t := range tools {
		if t.Kind == "BatchTool" || t.Name == "" {
			continue
		}
		desc := t.Description
		schema := t.InputSchema
		if t.Kind == "custom" {
			desc, schema = ir.BuildCustomToolSchema(t)
		}
		if len(schema) == 0 {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		spec := map[string]any{
			"name":        t.Name,
			"inputSchema": map[string]any{"json": schema},
		}
		if desc != "" {
			spec["description"] = desc
		}
		out = append(out, map[string]any{"toolSpecification": spec})
	}
	return out
}

func splitKiroUserBlocks(blocks []ir.ContentBlock) (string, []any) {
	var texts []string
	var toolResults []any
	for _, b := range blocks {
		switch b.Kind {
		case ir.BlockText:
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
		case ir.BlockToolResult:
			status := "success"
			if b.IsError {
				status = "error"
			}
			toolResults = append(toolResults, map[string]any{
				"toolUseId": b.ToolCallID,
				"content":   []any{map[string]any{"text": b.ToolOutput}},
				"status":    status,
			})
		}
	}
	return strings.Join(texts, "\n"), toolResults
}

func buildKiroUserInputMessage(text, model string, tools, toolResults []any) map[string]any {
	if text == "" && len(toolResults) > 0 {
		text = "Tool results provided."
	}
	uim := map[string]any{
		"content": text,
		"origin":  defaultKiroOrigin,
	}
	if model != "" {
		uim["modelId"] = model
	}
	ctxObj := map[string]any{}
	if len(tools) > 0 {
		ctxObj["tools"] = tools
	}
	if len(toolResults) > 0 {
		ctxObj["toolResults"] = toolResults
	}
	if len(ctxObj) > 0 {
		uim["userInputMessageContext"] = ctxObj
	}
	return uim
}

func encodeKiroAssistantMsg(blocks []ir.ContentBlock) map[string]any {
	var texts []string
	var toolUses []any
	for _, b := range blocks {
		switch b.Kind {
		case ir.BlockText:
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
		case ir.BlockToolUse, ir.BlockCustomTool:
			callID := b.ToolCallID
			if callID == "" {
				callID = ir.NextSynthID("toolu_kiro")
			}
			input := b.ToolInput
			if b.Kind == ir.BlockCustomTool || b.IsCustom {
				input = map[string]any{"input": b.RawInput}
			} else if len(input) == 0 && b.RawInput != "" {
				input = ir.ParseJSONArguments(b.RawInput)
			}
			if input == nil {
				input = map[string]any{}
			}
			toolUses = append(toolUses, map[string]any{
				"toolUseId": callID,
				"name":      b.ToolName,
				"input":     input,
			})
		}
	}
	arm := map[string]any{
		"content": strings.Join(texts, ""),
	}
	if len(toolUses) > 0 {
		arm["toolUses"] = toolUses
	}
	return arm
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

// ExtractRequestMeta 从 Kiro conversationState 嵌套载荷中提取 modelId。
func (c *Codec) ExtractRequestMeta(body []byte) (string, bool) {
	if !bytes.Contains(body, []byte("conversationState")) {
		return "", false
	}
	var doc struct {
		ConversationState *struct {
			CurrentMessage *struct {
				UserInputMessage *struct {
					ModelID string `json:"modelId"`
				} `json:"userInputMessage"`
			} `json:"currentMessage"`
		} `json:"conversationState"`
	}
	if err := json.Unmarshal(body, &doc); err != nil || doc.ConversationState == nil ||
		doc.ConversationState.CurrentMessage == nil || doc.ConversationState.CurrentMessage.UserInputMessage == nil {
		return "", false
	}
	return strings.TrimSpace(doc.ConversationState.CurrentMessage.UserInputMessage.ModelID), false
}

var (
	_ ir.Codec                = (*Codec)(nil)
	_ ir.ResponseCodec        = (*Codec)(nil)
	_ ir.RequestMetaExtractor = (*Codec)(nil)
)
