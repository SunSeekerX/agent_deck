package anthropic

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"agent_deck/internal/drivers/protocols/ir"
)

// Codec 实现官方 Anthropic Messages 协议驱动。
type Codec struct{}

func (c *Codec) ResponseIdentityPaths() [][]string {
	return [][]string{{"message", "id"}, {"id"}}
}

// New 创建 Anthropic Messages 协议驱动实例。
func New() *Codec {
	return &Codec{}
}

func (c *Codec) ID() ir.ProtocolID {
	return ir.ProtocolAnthropicMessages
}

func (c *Codec) Family() ir.ProtocolFamily {
	return ir.FamilyAnthropic
}

func (c *Codec) MatchInbound(method, subPath string, _ url.Values) (ir.InboundMatch, bool) {
	if method != http.MethodPost {
		return ir.InboundMatch{}, false
	}
	switch subPath {
	case "/v1/messages":
		return ir.InboundMatch{
			Protocol: ir.ProtocolAnthropicMessages,
			Matched:  true,
		}, true
	case "/v1/messages/count_tokens":
		return ir.InboundMatch{
			Protocol:      ir.ProtocolAnthropicMessages,
			IsCountTokens: true,
			Matched:       true,
		}, true
	default:
		return ir.InboundMatch{}, false
	}
}

func (c *Codec) BuildUpstreamURL(spec ir.UpstreamSpec, _ string, _, isCountTokens bool, _ string) string {
	base := strings.TrimRight(strings.TrimSpace(spec.BaseURL), "/")
	lowBase := strings.ToLower(base)
	suffix := "/messages"
	if isCountTokens {
		suffix = "/messages/count_tokens"
	}
	if strings.HasSuffix(lowBase, suffix) {
		return base
	}
	if ir.HasExplicitAPIVersionPath(base) {
		return base + suffix
	}
	return base + "/v1" + suffix
}

func (c *Codec) ApplyUpstreamHeaders(req *http.Request, incoming http.Header, spec ir.UpstreamSpec, sameProto, isStream bool) {
	req.Header.Set("Content-Type", "application/json")
	if isStream {
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Accept-Encoding", "identity")
	}

	hasCustomAuth := ir.HasCustomAuthorization(spec.ExtraHeaders)
	bearerHint := false
	for k, v := range spec.ExtraHeaders {
		if strings.EqualFold(strings.TrimSpace(k), "X-Anthropic-Auth") && strings.EqualFold(strings.TrimSpace(v), "bearer") {
			bearerHint = true
			break
		}
	}

	if hasCustomAuth {
		// ExtraHeaders 已显式提供 Authorization，不注入冲突的 x-api-key
	} else if bearerHint {
		if spec.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+spec.APIKey)
		}
	} else if spec.APIKey != "" {
		req.Header.Set("x-api-key", spec.APIKey)
	}

	ver := strings.TrimSpace(incoming.Get("anthropic-version"))
	if ver == "" {
		ver = ir.DefaultAnthropicVersion
	}
	req.Header.Set("anthropic-version", ver)
	if sameProto {
		if beta := strings.TrimSpace(incoming.Get("anthropic-beta")); beta != "" {
			req.Header.Set("anthropic-beta", beta)
		}
	}

	ir.CopyExtraHeaders(req, spec.ExtraHeaders)
}

func (c *Codec) PatchSameProtocolBody(body []byte, reqModel, targetModel string) []byte {
	return ir.PatchModelInBody(body, reqModel, targetModel)
}

var usageKeyBytes = []byte(`"usage"`)

type anthropicUsageWire struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
}

func (u anthropicUsageWire) toIR() ir.Usage {
	return ir.Usage{
		InputTokens:      u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadInputTokens,
		CacheWriteTokens: u.CacheCreationInputTokens,
	}
}

func extractUsageRaw(raw json.RawMessage) ir.Usage {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] != '{' {
		return ir.Usage{}
	}
	var w anthropicUsageWire
	if err := json.Unmarshal(b, &w); err == nil {
		return w.toIR()
	}
	if m, err := ir.DecodeJSONMap(b); err == nil {
		return extractUsageMap(m)
	}
	return ir.Usage{}
}

func (c *Codec) ExtractUsage(body []byte) ir.Usage {
	if !ir.ContainsJSONMarkerOrEscapedIdent(body, usageKeyBytes) {
		return ir.Usage{}
	}
	var doc struct {
		Usage *anthropicUsageWire `json:"usage"`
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
	return extractUsageMap(m["usage"])
}

// MergeStreamUsage 从同协议 Anthropic SSE 事件载荷中增量合并 Token 统计。
func (c *Codec) MergeStreamUsage(data []byte, dst *ir.Usage) {
	if dst == nil || !ir.ContainsJSONMarkerOrEscapedIdent(data, usageKeyBytes) {
		return
	}
	var doc struct {
		Message *struct {
			Usage *anthropicUsageWire `json:"usage"`
		} `json:"message"`
		Usage *anthropicUsageWire `json:"usage"`
	}
	if err := json.Unmarshal(data, &doc); err == nil {
		if doc.Message != nil && doc.Message.Usage != nil {
			u := doc.Message.Usage.toIR()
			if u.InputTokens > 0 {
				dst.InputTokens = u.InputTokens
				dst.CacheReadTokens = u.CacheReadTokens
				dst.CacheWriteTokens = u.CacheWriteTokens
			}
			if u.OutputTokens > 0 {
				dst.OutputTokens = u.OutputTokens
			}
		}
		if doc.Usage != nil {
			if doc.Usage.CacheReadInputTokens > 0 {
				dst.CacheReadTokens = doc.Usage.CacheReadInputTokens
			}
			if doc.Usage.CacheCreationInputTokens > 0 {
				dst.CacheWriteTokens = doc.Usage.CacheCreationInputTokens
			}
			if doc.Usage.OutputTokens > 0 {
				dst.OutputTokens = doc.Usage.OutputTokens
			}
			if doc.Usage.InputTokens > 0 {
				dst.InputTokens = doc.Usage.InputTokens + dst.CacheReadTokens + dst.CacheWriteTokens
			}
		}
		return
	}
	m, err := ir.DecodeJSONMap(data)
	if err != nil {
		return
	}
	if msg := ir.AsMap(m["message"]); msg != nil {
		u := extractUsageMap(msg["usage"])
		if u.InputTokens > 0 {
			dst.InputTokens = u.InputTokens
			dst.CacheReadTokens = u.CacheReadTokens
			dst.CacheWriteTokens = u.CacheWriteTokens
		}
		if u.OutputTokens > 0 {
			dst.OutputTokens = u.OutputTokens
		}
	}
	if rawU := ir.AsMap(m["usage"]); rawU != nil {
		if v, ok := ir.AsInt64(rawU["cache_read_input_tokens"]); ok && v > 0 {
			dst.CacheReadTokens = v
		}
		if v, ok := ir.AsInt64(rawU["cache_creation_input_tokens"]); ok && v > 0 {
			dst.CacheWriteTokens = v
		}
		if v, ok := ir.AsInt64(rawU["output_tokens"]); ok && v > 0 {
			dst.OutputTokens = v
		}
		if v, ok := ir.AsInt64(rawU["input_tokens"]); ok && v > 0 {
			dst.InputTokens = v + dst.CacheReadTokens + dst.CacheWriteTokens
		}
	}
}

func extractUsageMap(raw any) ir.Usage {
	u := ir.AsMap(raw)
	if u == nil {
		return ir.Usage{}
	}
	var out ir.Usage
	baseIn, _ := ir.AsInt64(u["input_tokens"])
	out.OutputTokens, _ = ir.AsInt64(u["output_tokens"])
	out.CacheReadTokens, _ = ir.AsInt64(u["cache_read_input_tokens"])
	out.CacheWriteTokens, _ = ir.AsInt64(u["cache_creation_input_tokens"])
	out.InputTokens = baseIn + out.CacheReadTokens + out.CacheWriteTokens
	return out
}

func (c *Codec) DecodeRequest(body []byte, model string, isStream bool) (*ir.CanonicalRequest, error) {
	rawTop, err := ir.DecodeRawMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode anthropic request: %w", err)
	}

	resolvedModel := strings.TrimSpace(ir.RawString(rawTop["model"]))
	if resolvedModel == "" {
		resolvedModel = strings.TrimSpace(model)
	}

	out := &ir.CanonicalRequest{
		SourceProtocol: ir.ProtocolAnthropicMessages,
		Model:          resolvedModel,
		Stream:         isStream || ir.RawBool(rawTop["stream"]),
	}

	if rawSys, ok := rawTop["system"]; ok && len(rawSys) > 0 {
		out.SystemBlocks = decodeSystemBlocks(rawSys)
	}

	if msgList := ir.RawSlice(rawTop["messages"]); len(msgList) > 0 {
		out.Messages = make([]ir.CanonicalMessage, 0, len(msgList))
		for _, rawMsg := range msgList {
			if cm, ok := decodeMessage(rawMsg); ok {
				out.Messages = append(out.Messages, cm)
			}
		}
	}

	if maxTokens, ok := ir.RawInt64(rawTop["max_tokens"]); ok && maxTokens > 0 {
		out.MaxTokens = maxTokens
	}
	if temp, ok := ir.RawFloat64(rawTop["temperature"]); ok {
		out.Temperature = &temp
	}
	if topP, ok := ir.RawFloat64(rawTop["top_p"]); ok {
		out.TopP = &topP
	}
	if topK, ok := ir.RawInt64(rawTop["top_k"]); ok {
		out.TopK = &topK
	}
	if stops := ir.RawStringSlice(rawTop["stop_sequences"]); len(stops) > 0 {
		out.StopSequences = stops
	}

	if rawTools, ok := rawTop["tools"]; ok && len(rawTools) > 0 {
		out.Tools = decodeTools(rawTools)
	}
	if rawTC, ok := rawTop["tool_choice"]; ok && len(rawTC) > 0 {
		out.ToolChoice = decodeToolChoice(rawTC)
	}
	out.Reasoning = decodeReasoning(rawTop["thinking"], rawTop["output_config"])

	out.RawExtras = ir.ExtractRawExtras(
		rawTop,
		"model", "system", "messages", "max_tokens",
		"temperature", "top_p", "top_k", "stop_sequences",
		"stream", "tools", "tool_choice", "thinking",
	)
	return out, nil
}

func (c *Codec) EncodeRequest(req *ir.CanonicalRequest, targetModel string) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("encode anthropic request: nil canonical request")
	}

	model := strings.TrimSpace(targetModel)
	if model == "" {
		model = strings.TrimSpace(req.Model)
	}

	sameSource := req.SourceProtocol == "" || req.SourceProtocol == ir.ProtocolAnthropicMessages
	out := make(map[string]any, 16)
	if sameSource {
		ir.MergeRawExtras(out, req.RawExtras,
			"model", "system", "messages", "max_tokens",
			"temperature", "top_p", "top_k", "stop_sequences",
			"stream", "tools", "tool_choice", "thinking",
		)
	}

	out["model"] = model

	if len(req.SystemBlocks) > 0 {
		if sysVal := encodeSystemBlocks(req.SystemBlocks, sameSource); sysVal != nil {
			out["system"] = sysVal
		}
	}

	msgs := encodeMessages(req.Messages, sameSource)
	out["messages"] = msgs

	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	thinkingEnabled := false
	if thinkingObj, budget, enabled := encodeReasoning(req.Reasoning, sameSource); thinkingObj != nil {
		out["thinking"] = thinkingObj
		thinkingEnabled = enabled
		if enabled && budget > 0 && maxTokens <= budget {
			maxTokens = budget + 4096
		}
	}
	out["max_tokens"] = maxTokens

	if !thinkingEnabled && req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if req.TopK != nil {
		out["top_k"] = *req.TopK
	}
	if len(req.StopSequences) > 0 {
		out["stop_sequences"] = req.StopSequences
	}
	if req.Stream {
		out["stream"] = true
	}

	if len(req.Tools) > 0 {
		if encodedTools := encodeTools(req.Tools, sameSource); len(encodedTools) > 0 {
			out["tools"] = encodedTools
		}
	}
	if req.ToolChoice != nil {
		if tc := encodeToolChoice(req.ToolChoice, sameSource); tc != nil {
			out["tool_choice"] = tc
		}
	}

	return json.Marshal(out)
}

func (c *Codec) DecodeResponse(body []byte, reqModel string) (*ir.CanonicalResponse, error) {
	rawTop, err := ir.DecodeRawMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode anthropic response: %w", err)
	}

	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = strings.TrimSpace(ir.RawString(rawTop["model"]))
	}
	id := ir.RawString(rawTop["id"])
	if id == "" {
		id = ir.NextSynthID("msg")
	}
	role := ir.RawString(rawTop["role"])
	if role == "" {
		role = "assistant"
	}

	var blocks []ir.ContentBlock
	if rawContent, ok := rawTop["content"]; ok {
		blocks = decodeContentBlocks(rawContent)
	}

	return &ir.CanonicalResponse{
		ID:         id,
		Model:      model,
		Role:       role,
		Blocks:     blocks,
		StopReason: ir.RawString(rawTop["stop_reason"]),
		Usage:      extractUsageRaw(rawTop["usage"]),
		RawExtras:  ir.ExtractRawExtras(rawTop, "id", "type", "role", "content", "model", "stop_reason", "stop_sequence", "usage"),
	}, nil
}

func (c *Codec) EncodeResponse(resp *ir.CanonicalResponse, reqModel string) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("encode anthropic response: nil canonical response")
	}
	id := resp.ID
	if id == "" {
		id = ir.NextSynthID("msg")
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = resp.Model
	}
	role := resp.Role
	if role == "" {
		role = "assistant"
	}
	content := make([]any, 0, len(resp.Blocks))
	hasToolUse := false
	for _, b := range resp.Blocks {
		if blk := encodeContentBlock(b, false); blk != nil {
			if b.Kind == ir.BlockToolUse || b.Kind == ir.BlockCustomTool {
				hasToolUse = true
			}
			content = append(content, blk)
		}
	}
	stopReason := resp.StopReason
	if stopReason == "" {
		if hasToolUse {
			stopReason = "tool_use"
		} else {
			stopReason = "end_turn"
		}
	}
	inputTokens := resp.Usage.InputTokens
	if resp.Usage.CacheReadTokens > 0 && inputTokens >= resp.Usage.CacheReadTokens {
		inputTokens -= resp.Usage.CacheReadTokens
	}
	usageMap := map[string]any{
		"input_tokens":  inputTokens,
		"output_tokens": resp.Usage.OutputTokens,
	}
	if resp.Usage.CacheReadTokens > 0 {
		usageMap["cache_read_input_tokens"] = resp.Usage.CacheReadTokens
	}
	if resp.Usage.CacheWriteTokens > 0 {
		usageMap["cache_creation_input_tokens"] = resp.Usage.CacheWriteTokens
	}

	out := map[string]any{
		"id":            id,
		"type":          "message",
		"role":          role,
		"content":       content,
		"model":         model,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage":         usageMap,
	}
	return json.Marshal(out)
}

func decodeSystemBlocks(raw json.RawMessage) []ir.SystemBlock {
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
			return []ir.SystemBlock{{Text: str}}
		}
		return nil
	}
	items := ir.RawSlice(b)
	if len(items) == 0 {
		return nil
	}
	out := make([]ir.SystemBlock, 0, len(items))
	for _, item := range items {
		rawItem, err := ir.DecodeRawMap(item)
		if err != nil {
			continue
		}
		sb := ir.SystemBlock{
			Text:         ir.RawString(rawItem["text"]),
			CacheControl: ir.RawMap(rawItem["cache_control"]),
			RawExtras:    ir.ExtractRawExtras(rawItem, "type", "text", "cache_control"),
		}
		out = append(out, sb)
	}
	return out
}

func encodeSystemBlocks(blocks []ir.SystemBlock, sameSource bool) any {
	if len(blocks) == 0 {
		return nil
	}
	needsArray := len(blocks) > 1
	for _, b := range blocks {
		if len(b.CacheControl) > 0 || len(b.RawExtras) > 0 {
			needsArray = true
			break
		}
	}
	if !needsArray {
		return blocks[0].Text
	}
	arr := make([]any, 0, len(blocks))
	for _, b := range blocks {
		item := map[string]any{
			"type": "text",
			"text": b.Text,
		}
		if sameSource && len(b.CacheControl) > 0 {
			item["cache_control"] = b.CacheControl
		}
		if sameSource {
			ir.MergeRawExtras(item, b.RawExtras, "type", "text", "cache_control")
		}
		arr = append(arr, item)
	}
	return arr
}

type anthropicMediaSourceWire struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
	URL       string `json:"url"`
}

func decodeMediaSource(raw json.RawMessage) (anthropicMediaSourceWire, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] != '{' {
		return anthropicMediaSourceWire{}, false
	}
	var src anthropicMediaSourceWire
	if err := json.Unmarshal(b, &src); err != nil {
		return anthropicMediaSourceWire{}, false
	}
	return src, true
}

func decodeMessage(raw json.RawMessage) (ir.CanonicalMessage, bool) {
	rawMsg, err := ir.DecodeRawMap(raw)
	if err != nil {
		return ir.CanonicalMessage{}, false
	}
	cm := ir.CanonicalMessage{
		Role:      ir.RawString(rawMsg["role"]),
		RawExtras: ir.ExtractRawExtras(rawMsg, "role", "content"),
	}
	if rawContent, ok := rawMsg["content"]; ok {
		cm.Blocks = decodeContentBlocks(rawContent)
	}
	return cm, true
}

func decodeContentBlocks(raw json.RawMessage) []ir.ContentBlock {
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
			return []ir.ContentBlock{{Kind: ir.BlockText, Text: str}}
		}
		return nil
	}
	items := ir.RawSlice(b)
	if len(items) == 0 {
		return nil
	}
	blocks := make([]ir.ContentBlock, 0, len(items))
	for _, item := range items {
		rawItem, err := ir.DecodeRawMap(item)
		if err != nil {
			continue
		}
		cc := ir.RawMap(rawItem["cache_control"])
		switch ir.RawString(rawItem["type"]) {
		case "text":
			blocks = append(blocks, ir.ContentBlock{
				Kind:         ir.BlockText,
				Text:         ir.RawString(rawItem["text"]),
				CacheControl: cc,
				RawExtras:    ir.ExtractRawExtras(rawItem, "type", "text", "cache_control"),
			})
		case "thinking":
			blocks = append(blocks, ir.ContentBlock{
				Kind:             ir.BlockThinking,
				Thinking:         ir.RawString(rawItem["thinking"]),
				ThoughtSignature: ir.RawString(rawItem["signature"]),
				CacheControl:     cc,
				RawExtras:        ir.ExtractRawExtras(rawItem, "type", "thinking", "signature", "cache_control"),
			})
		case "image":
			src, ok := decodeMediaSource(rawItem["source"])
			if !ok {
				continue
			}
			blocks = append(blocks, ir.ContentBlock{
				Kind:         ir.BlockImage,
				SourceType:   src.Type,
				MediaType:    src.MediaType,
				Data:         src.Data,
				URL:          src.URL,
				CacheControl: cc,
				RawExtras:    ir.ExtractRawExtras(rawItem, "type", "source", "cache_control"),
			})
		case "document":
			src, ok := decodeMediaSource(rawItem["source"])
			if !ok {
				continue
			}
			fname := ir.RawString(rawItem["title"])
			if fname == "" {
				fname = ir.RawString(rawItem["filename"])
			}
			blocks = append(blocks, ir.ContentBlock{
				Kind:         ir.BlockDocument,
				SourceType:   src.Type,
				MediaType:    src.MediaType,
				Data:         src.Data,
				URL:          src.URL,
				Filename:     fname,
				CacheControl: cc,
				RawExtras:    ir.ExtractRawExtras(rawItem, "type", "source", "title", "filename", "cache_control"),
			})
		case "tool_use":
			sig := strings.TrimSpace(ir.RawString(rawItem["thought_signature"]))
			if sig == "" {
				sig = strings.TrimSpace(ir.RawString(rawItem["thoughtSignature"]))
			}
			blocks = append(blocks, ir.ContentBlock{
				Kind:             ir.BlockToolUse,
				ToolCallID:       ir.RawString(rawItem["id"]),
				ToolName:         ir.RawString(rawItem["name"]),
				ToolInput:        ir.RawMapOrEmpty(rawItem["input"]),
				ThoughtSignature: sig,
				CacheControl:     cc,
				RawExtras:        ir.ExtractRawExtras(rawItem, "type", "id", "name", "input", "thought_signature", "thoughtSignature", "cache_control"),
			})
		case "tool_result":
			blocks = append(blocks, ir.ContentBlock{
				Kind:         ir.BlockToolResult,
				ToolCallID:   ir.RawString(rawItem["tool_use_id"]),
				ToolOutput:   ir.RawExtractToolResultText(rawItem["content"]),
				IsError:      ir.RawBool(rawItem["is_error"]),
				CacheControl: cc,
				RawExtras:    ir.ExtractRawExtras(rawItem, "type", "tool_use_id", "content", "is_error", "cache_control"),
			})
		default:
			copied := make([]byte, len(item))
			copy(copied, item)
			blocks = append(blocks, ir.ContentBlock{
				Kind:     ir.BlockRaw,
				RawBlock: copied,
			})
		}
	}
	return blocks
}

func encodeMessages(msgs []ir.CanonicalMessage, sameSource bool) []map[string]any {
	out := make([]map[string]any, 0, len(msgs))
	appendMsg := func(role string, blocks []any, extras map[string]json.RawMessage) {
		if len(blocks) == 0 {
			return
		}
		if !sameSource && len(out) > 0 && ir.AsString(out[len(out)-1]["role"]) == role {
			existing := ir.AsSlice(out[len(out)-1]["content"])
			out[len(out)-1]["content"] = append(existing, blocks...)
			return
		}
		item := map[string]any{
			"role":    role,
			"content": blocks,
		}
		if sameSource {
			ir.MergeRawExtras(item, extras, "role", "content")
		}
		out = append(out, item)
	}

	for _, msg := range msgs {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		switch role {
		case "assistant":
			role = "assistant"
		case "system", "developer":
			if sameSource {
				role = "system"
			} else {
				role = "user"
			}
		default:
			role = "user"
		}
		blocks := make([]any, 0, len(msg.Blocks))
		for _, b := range msg.Blocks {
			if encoded := encodeContentBlock(b, sameSource); encoded != nil {
				blocks = append(blocks, encoded)
			}
		}
		appendMsg(role, blocks, msg.RawExtras)
	}
	return out
}

func encodeContentBlock(b ir.ContentBlock, sameSource bool) any {
	switch b.Kind {
	case ir.BlockText:
		if b.Text == "" && !sameSource {
			return nil
		}
		m := map[string]any{"type": "text", "text": b.Text}
		if sameSource && len(b.CacheControl) > 0 {
			m["cache_control"] = b.CacheControl
		}
		if sameSource {
			ir.MergeRawExtras(m, b.RawExtras, "type", "text", "cache_control")
		}
		return m

	case ir.BlockThinking:
		if b.Thinking == "" {
			return nil
		}
		m := map[string]any{"type": "thinking", "thinking": b.Thinking}
		if b.ThoughtSignature != "" {
			m["signature"] = b.ThoughtSignature
		}
		if sameSource && len(b.CacheControl) > 0 {
			m["cache_control"] = b.CacheControl
		}
		if sameSource {
			ir.MergeRawExtras(m, b.RawExtras, "type", "thinking", "signature", "cache_control")
		}
		return m

	case ir.BlockImage:
		src := map[string]any{}
		if b.SourceType == "url" || (b.URL != "" && b.Data == "") {
			if b.URL == "" {
				return nil
			}
			src["type"] = "url"
			src["url"] = b.URL
			if b.MediaType != "" {
				src["media_type"] = b.MediaType
			}
		} else {
			if b.Data == "" {
				return nil
			}
			mt := b.MediaType
			if mt == "" {
				mt = "image/png"
			}
			src["type"] = "base64"
			src["media_type"] = mt
			src["data"] = b.Data
		}
		m := map[string]any{"type": "image", "source": src}
		if sameSource && len(b.CacheControl) > 0 {
			m["cache_control"] = b.CacheControl
		}
		if sameSource {
			ir.MergeRawExtras(m, b.RawExtras, "type", "source", "cache_control")
		}
		return m

	case ir.BlockDocument:
		src := map[string]any{}
		if b.SourceType == "url" || (b.URL != "" && b.Data == "") {
			if b.URL == "" {
				return nil
			}
			src["type"] = "url"
			src["url"] = b.URL
		} else {
			if b.Data == "" {
				return nil
			}
			mt := b.MediaType
			if mt == "" {
				mt = "application/pdf"
			}
			src["type"] = "base64"
			src["media_type"] = mt
			src["data"] = b.Data
		}
		m := map[string]any{"type": "document", "source": src}
		if b.Filename != "" {
			m["title"] = b.Filename
		}
		if sameSource && len(b.CacheControl) > 0 {
			m["cache_control"] = b.CacheControl
		}
		if sameSource {
			ir.MergeRawExtras(m, b.RawExtras, "type", "source", "title", "cache_control")
		}
		return m

	case ir.BlockToolUse, ir.BlockCustomTool:
		callID := b.ToolCallID
		if callID == "" {
			callID = ir.NextSynthID("toolu")
		}
		var inputObj any
		if b.Kind == ir.BlockCustomTool || b.IsCustom {
			if b.RawInput != "" {
				inputObj = map[string]any{"input": b.RawInput}
			} else if len(b.ToolInput) > 0 {
				inputObj = b.ToolInput
			} else {
				inputObj = map[string]any{"input": ""}
			}
		} else if len(b.ToolInput) > 0 {
			inputObj = b.ToolInput
		} else if b.RawInput != "" {
			inputObj = ir.ParseJSONArguments(b.RawInput)
		} else {
			inputObj = map[string]any{}
		}
		m := map[string]any{
			"type":  "tool_use",
			"id":    callID,
			"name":  b.ToolName,
			"input": inputObj,
		}
		if b.ThoughtSignature != "" {
			m["thought_signature"] = b.ThoughtSignature
		}
		if sameSource && len(b.CacheControl) > 0 {
			m["cache_control"] = b.CacheControl
		}
		if sameSource {
			ir.MergeRawExtras(m, b.RawExtras, "type", "id", "name", "input", "thought_signature", "cache_control")
		}
		return m

	case ir.BlockToolResult:
		callID := b.ToolCallID
		if callID == "" {
			callID = ir.NextSynthID("toolu")
		}
		m := map[string]any{
			"type":        "tool_result",
			"tool_use_id": callID,
			"content":     b.ToolOutput,
		}
		if b.IsError {
			m["is_error"] = true
		}
		if sameSource && len(b.CacheControl) > 0 {
			m["cache_control"] = b.CacheControl
		}
		if sameSource {
			ir.MergeRawExtras(m, b.RawExtras, "type", "tool_use_id", "content", "is_error", "cache_control")
		}
		return m

	case ir.BlockRaw:
		if sameSource && len(b.RawBlock) > 0 {
			copied := make([]byte, len(b.RawBlock))
			copy(copied, b.RawBlock)
			return json.RawMessage(copied)
		}
		return nil

	default:
		return nil
	}
}

func decodeTools(raw json.RawMessage) []ir.ToolDef {
	items := ir.RawSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]ir.ToolDef, 0, len(items))
	for _, item := range items {
		rawItem, err := ir.DecodeRawMap(item)
		if err != nil {
			continue
		}
		kind := ir.RawString(rawItem["type"])
		if kind == "" {
			kind = "function"
		}
		out = append(out, ir.ToolDef{
			Kind:         kind,
			Name:         ir.RawString(rawItem["name"]),
			Description:  ir.RawString(rawItem["description"]),
			InputSchema:  ir.RawMap(rawItem["input_schema"]),
			CacheControl: ir.RawMap(rawItem["cache_control"]),
			RawExtras:    ir.ExtractRawExtras(rawItem, "type", "name", "description", "input_schema", "cache_control"),
		})
	}
	return out
}

func encodeTools(tools []ir.ToolDef, sameSource bool) []any {
	out := make([]any, 0, len(tools))
	for _, t := range tools {
		if t.Name == "" && !sameSource {
			continue
		}
		if !sameSource && t.Kind == "BatchTool" {
			continue
		}
		item := map[string]any{}
		if sameSource && t.Kind != "" && t.Kind != "function" {
			item["type"] = t.Kind
		}
		if t.Name != "" {
			item["name"] = t.Name
		}
		if t.Kind == "custom" {
			desc, schema := ir.BuildCustomToolSchema(t)
			if desc != "" {
				item["description"] = desc
			}
			item["input_schema"] = schema
		} else {
			if t.Description != "" {
				item["description"] = t.Description
			}
			if len(t.InputSchema) > 0 {
				item["input_schema"] = t.InputSchema
			} else if t.Name != "" {
				item["input_schema"] = map[string]any{"type": "object", "properties": map[string]any{}}
			}
		}
		if sameSource && len(t.CacheControl) > 0 {
			item["cache_control"] = t.CacheControl
		}
		if sameSource {
			ir.MergeRawExtras(item, t.RawExtras, "type", "name", "description", "input_schema", "cache_control")
		}
		out = append(out, item)
	}
	return out
}

func decodeToolChoice(raw json.RawMessage) *ir.ToolChoice {
	rawMap, err := ir.DecodeRawMap(raw)
	if err != nil {
		return nil
	}
	mode := ir.RawString(rawMap["type"])
	if mode == "" {
		return nil
	}
	return &ir.ToolChoice{
		Mode:      mode,
		ToolName:  ir.RawString(rawMap["name"]),
		RawExtras: ir.ExtractRawExtras(rawMap, "type", "name"),
	}
}

func encodeToolChoice(tc *ir.ToolChoice, sameSource bool) any {
	if tc == nil || tc.Mode == "" {
		return nil
	}
	var out map[string]any
	switch strings.ToLower(strings.TrimSpace(tc.Mode)) {
	case "auto":
		out = map[string]any{"type": "auto"}
	case "any", "required":
		out = map[string]any{"type": "any"}
	case "none":
		out = map[string]any{"type": "none"}
	case "tool", "function", "custom":
		if tc.ToolName == "" {
			return nil
		}
		out = map[string]any{"type": "tool", "name": tc.ToolName}
	default:
		if !sameSource {
			return nil
		}
		out = map[string]any{"type": tc.Mode}
		if tc.ToolName != "" {
			out["name"] = tc.ToolName
		}
	}
	if sameSource {
		ir.MergeRawExtras(out, tc.RawExtras, "type", "name")
	}
	return out
}

func decodeReasoning(rawThinking json.RawMessage, rawOutputConfig json.RawMessage) *ir.ReasoningConfig {
	var cfg *ir.ReasoningConfig
	ensure := func() *ir.ReasoningConfig {
		if cfg == nil {
			cfg = &ir.ReasoningConfig{}
		}
		return cfg
	}

	if len(rawThinking) > 0 {
		if rawMap, err := ir.DecodeRawMap(rawThinking); err == nil {
			c := ensure()
			switch ir.RawString(rawMap["type"]) {
			case "enabled":
				t := true
				c.Enabled = &t
				c.IncludeThoughts = true
			case "disabled":
				f := false
				c.Enabled = &f
			case "adaptive":
				t := true
				c.Enabled = &t
				c.Adaptive = true
				c.IncludeThoughts = true
			}
			if b, ok := ir.RawInt64(rawMap["budget_tokens"]); ok && b > 0 {
				c.BudgetTokens = b
			}
			c.RawExtras = ir.ExtractRawExtras(rawMap, "type", "budget_tokens")
		}
	}

	if outRaw := bytes.TrimSpace(rawOutputConfig); len(outRaw) > 0 && outRaw[0] == '{' {
		var outCfg struct {
			Effort string `json:"effort"`
		}
		if json.Unmarshal(outRaw, &outCfg) == nil {
			if effort := strings.ToLower(strings.TrimSpace(outCfg.Effort)); effort != "" {
				c := ensure()
				c.Effort = effort
			}
		}
	}
	return cfg
}

func encodeReasoning(cfg *ir.ReasoningConfig, sameSource bool) (map[string]any, int64, bool) {
	if cfg == nil {
		return nil, 0, false
	}
	if cfg.Enabled != nil && !*cfg.Enabled {
		if sameSource {
			m := map[string]any{"type": "disabled"}
			ir.MergeRawExtras(m, cfg.RawExtras, "type", "budget_tokens")
			return m, 0, false
		}
		return nil, 0, false
	}
	if cfg.Adaptive {
		m := map[string]any{"type": "adaptive"}
		if sameSource {
			ir.MergeRawExtras(m, cfg.RawExtras, "type", "budget_tokens")
		}
		return m, cfg.BudgetTokens, true
	}
	budget := cfg.BudgetTokens
	if budget <= 0 && cfg.Effort != "" {
		budget = ir.ReasoningBudgetFromEffort(cfg.Effort)
	}
	if budget <= 0 && cfg.Enabled != nil && *cfg.Enabled {
		budget = 8192
	}
	if budget > 0 {
		m := map[string]any{
			"type":          "enabled",
			"budget_tokens": budget,
		}
		if sameSource {
			ir.MergeRawExtras(m, cfg.RawExtras, "type", "budget_tokens")
		}
		return m, budget, true
	}
	return nil, 0, false
}

var (
	_ ir.Codec                = (*Codec)(nil)
	_ ir.StreamUsageExtractor = (*Codec)(nil)
	_ ir.ResponseCodec        = (*Codec)(nil)
)
