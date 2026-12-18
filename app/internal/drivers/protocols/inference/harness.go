package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/drivers/protocols/kiro"
)

const defaultTurnMaxTokens int64 = 8192

// TurnRequest configures one structured model turn with optional tools and reasoning.
type TurnRequest struct {
	System     string
	Messages   []ir.CanonicalMessage
	Tools      []ir.ToolDef
	ToolChoice *ir.ToolChoice
	MaxTokens  int64               // <= 0 defaults to 8192
	Reasoning  *ir.ReasoningConfig // optional
}

// TurnCallbacks receives incremental streaming updates during RunTurn.
// Any callback may be nil.
type TurnCallbacks struct {
	OnResolved      func(target, upstream string)
	OnThinkingDelta func(delta string)
	OnTextDelta     func(delta string)
	OnToolCallStart func(id, name string)
	OnToolCallDelta func(id, argsDelta string)
	OnUsage         func(u ir.Usage)
}

// TurnResponse is the finalized assistant turn produced by RunTurn.
type TurnResponse struct {
	Blocks           []ir.ContentBlock // ordered: BlockThinking, BlockText, BlockToolUse
	StopReason       string            // "end_turn", "tool_use", "max_tokens", "stop_sequence"
	Usage            ir.Usage
	Partial          bool   // true when StopReason == "max_tokens"
	ResolvedTarget   string // actual upstream endpoint reported by local AgentDeck gateway
	ResolvedUpstream string // actual upstream name reported by local AgentDeck gateway
}

// RunTurn executes one full inference turn across any registered protocol,
// streaming thinking, text, tool calls, and token usage to cb when supported.
func (m Model) RunTurn(ctx context.Context, req TurnRequest, cb TurnCallbacks) (TurnResponse, error) {
	if !m.Valid() || validateTurnRequest(req) != nil {
		return TurnResponse{}, ErrResponse
	}
	spec := m.Upstream
	codec, _ := registry.Get(spec.Protocol)
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultTurnMaxTokens
	}
	family := codec.Family()
	supportsSSE := turnStreamDecoders[family] != nil
	isKiro := family == ir.FamilyKiro

	canon := &ir.CanonicalRequest{
		Model:          m.Name,
		MaxTokens:      maxTokens,
		SourceProtocol: spec.Protocol,
		Stream:         supportsSSE,
		Messages:       req.Messages,
		Tools:          req.Tools,
		ToolChoice:     req.ToolChoice,
		Reasoning:      req.Reasoning,
	}
	if req.System != "" {
		canon.SystemBlocks = []ir.SystemBlock{{Text: req.System}}
	}
	configureStatelessResponsesExtras(canon, family, spec.Protocol)

	data, err := codec.EncodeRequest(canon, m.Name)
	if err != nil {
		return TurnResponse{}, ErrResponse
	}
	endpoint := codec.BuildUpstreamURL(spec, m.Name, supportsSSE, false, "")
	call, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return TurnResponse{}, ErrResponse
	}
	codec.ApplyUpstreamHeaders(call, nil, spec, true, supportsSSE)
	call.Header.Set("Content-Type", "application/json")
	if call.Header.Get("Accept") == "" && !isKiro {
		call.Header.Set("Accept", "application/json")
	}

	client := httpClient
	if supportsSSE || isKiro {
		client = streamHTTPClient
	}
	res, err := client.Do(call)
	if err != nil {
		if ctx.Err() != nil {
			return TurnResponse{}, ctx.Err()
		}
		return TurnResponse{}, ErrResponse
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 || res.StatusCode == http.StatusPartialContent {
		rawErr, _ := io.ReadAll(io.LimitReader(res.Body, maxAPIErrorBody))
		if ctx.Err() != nil {
			return TurnResponse{}, ctx.Err()
		}
		return TurnResponse{}, parseHTTPAPIError(res.StatusCode, rawErr)
	}

	resolvedTarget, resolvedUpstream := m.resolveGatewayResponseTarget(res.Header, cb.OnResolved)
	if cb.OnResolved != nil && !strings.HasPrefix(m.ID, "gateway:") {
		cb.OnResolved(m.Endpoint(), m.Label)
	}
	attachResolved := func(resp TurnResponse, runErr error) (TurnResponse, error) {
		if resolvedTarget != "" {
			resp.ResolvedTarget = resolvedTarget
		}
		if resolvedUpstream != "" {
			resp.ResolvedUpstream = resolvedUpstream
		}
		return resp, runErr
	}

	var body io.Reader = res.Body
	if supportsSSE {
		reader, isJSON := responseReader(res.Body)
		if ctx.Err() != nil {
			return attachResolved(TurnResponse{}, ctx.Err())
		}
		if !isJSON {
			return attachResolved(readTurnStream(ctx, reader, codec, cb))
		}
		body = reader
	} else if isKiro {
		reader, isJSON := responseReader(res.Body)
		if ctx.Err() != nil {
			return attachResolved(TurnResponse{}, ctx.Err())
		}
		if !isJSON {
			return attachResolved(readKiroTurnStream(ctx, reader, cb))
		}
		body = reader
	}

	raw, err := io.ReadAll(io.LimitReader(body, maxResponse+1))
	if ctx.Err() != nil {
		return attachResolved(TurnResponse{}, ctx.Err())
	}
	if err != nil || len(raw) > maxResponse {
		return attachResolved(TurnResponse{}, ErrResponse)
	}
	decoded, err := codec.(ir.ResponseCodec).DecodeResponse(raw, m.Name)
	if err != nil {
		return attachResolved(TurnResponse{}, ErrResponse)
	}
	return attachResolved(finalizeDecodedTurn(ctx, decoded, cb))
}

func validateTurnRequest(req TurnRequest) error {
	if !utf8.ValidString(req.System) || len(req.Messages) == 0 {
		return ErrResponse
	}
	for _, msg := range req.Messages {
		if (msg.Role != "user" && msg.Role != "assistant") || len(msg.Blocks) == 0 {
			return ErrResponse
		}
		for _, b := range msg.Blocks {
			switch b.Kind {
			case ir.BlockText:
				if !utf8.ValidString(b.Text) {
					return ErrResponse
				}
			case ir.BlockThinking:
				if !utf8.ValidString(b.Thinking) || !utf8.ValidString(b.ThoughtSignature) {
					return ErrResponse
				}
			case ir.BlockToolUse, ir.BlockCustomTool:
				if !utf8.ValidString(b.ToolCallID) || !utf8.ValidString(b.ToolName) || !utf8.ValidString(b.RawInput) || !utf8.ValidString(b.ThoughtSignature) {
					return ErrResponse
				}
			case ir.BlockToolResult:
				if !utf8.ValidString(b.ToolCallID) || !utf8.ValidString(b.ToolName) || !utf8.ValidString(b.ToolOutput) {
					return ErrResponse
				}
			case ir.BlockImage, ir.BlockDocument:
				if !utf8.ValidString(b.SourceType) || !utf8.ValidString(b.MediaType) || !utf8.ValidString(b.URL) || !utf8.ValidString(b.Filename) {
					return ErrResponse
				}
			case ir.BlockRaw:
				if len(b.RawBlock) == 0 {
					return ErrResponse
				}
			default:
				return ErrResponse
			}
		}
	}
	for _, t := range req.Tools {
		if strings.TrimSpace(t.Name) == "" || !utf8.ValidString(t.Name) || !utf8.ValidString(t.Description) {
			return ErrResponse
		}
	}
	if req.ToolChoice != nil {
		if !utf8.ValidString(req.ToolChoice.Mode) || !utf8.ValidString(req.ToolChoice.ToolName) || !utf8.ValidString(req.ToolChoice.ToolKind) {
			return ErrResponse
		}
	}
	return nil
}

func validTurnStopReason(reason string) bool {
	switch reason {
	case "end_turn", "tool_use", "max_tokens", "stop_sequence":
		return true
	default:
		return false
	}
}

func hasNonZeroUsage(u ir.Usage) bool {
	return u.InputTokens != 0 || u.OutputTokens != 0 || u.CacheReadTokens != 0 || u.CacheWriteTokens != 0 || u.ReasoningTokens != 0
}

func finalizeDecodedTurn(ctx context.Context, decoded *ir.CanonicalResponse, cb TurnCallbacks) (TurnResponse, error) {
	if decoded == nil {
		return TurnResponse{}, ErrResponse
	}
	if present(decoded.RawExtras["error"]) {
		return TurnResponse{}, parseStreamAPIError(wrapErrorRaw(decoded.RawExtras["error"]))
	}
	if !validTurnStopReason(decoded.StopReason) {
		return TurnResponse{}, ErrResponse
	}
	if decoded.Unfinished && decoded.StopReason != "max_tokens" {
		return TurnResponse{}, ErrResponse
	}

	var thinkingBlocks []ir.ContentBlock
	var textBlocks []ir.ContentBlock
	var toolBlocks []ir.ContentBlock

	for _, part := range decoded.Blocks {
		switch part.Kind {
		case ir.BlockThinking:
			if part.Thinking != "" || part.ThoughtSignature != "" {
				thinkingBlocks = append(thinkingBlocks, part)
			}
		case ir.BlockText:
			if part.Text != "" {
				textBlocks = append(textBlocks, part)
			}
		case ir.BlockToolUse, ir.BlockCustomTool:
			if part.ToolName == "" {
				return TurnResponse{}, ErrResponse
			}
			callID := part.ToolCallID
			if callID == "" {
				callID = ir.NextSynthID("call")
			}
			isCustom := part.Kind == ir.BlockCustomTool || part.IsCustom
			toolInput := part.ToolInput
			rawInput := part.RawInput
			if toolInput == nil {
				if isCustom {
					toolInput = parseCustomToolInput(rawInput)
				} else {
					toolInput = ir.ParseJSONArguments(rawInput)
				}
			}
			if rawInput == "" && len(toolInput) > 0 {
				rawInput = ir.MarshalArgumentsJSON(toolInput)
			}
			toolBlocks = append(toolBlocks, ir.ContentBlock{
				Kind:             ir.BlockToolUse,
				ToolCallID:       callID,
				ToolName:         part.ToolName,
				ToolInput:        toolInput,
				RawInput:         rawInput,
				ThoughtSignature: part.ThoughtSignature,
				IsCustom:         isCustom,
				RawExtras:        part.RawExtras,
			})
		case ir.BlockRaw:
			// Ignore opaque vendor blocks such as redacted_thinking.
		default:
			return TurnResponse{}, ErrResponse
		}
	}

	stopReason := decoded.StopReason
	partial := stopReason == "max_tokens"
	if len(toolBlocks) > 0 && stopReason == "end_turn" {
		stopReason = "tool_use"
	}
	if stopReason == "tool_use" && len(toolBlocks) == 0 {
		return TurnResponse{}, ErrResponse
	}

	blocks := make([]ir.ContentBlock, 0, len(thinkingBlocks)+len(textBlocks)+len(toolBlocks))
	blocks = append(blocks, thinkingBlocks...)
	blocks = append(blocks, textBlocks...)
	blocks = append(blocks, toolBlocks...)
	if len(blocks) == 0 {
		return TurnResponse{}, ErrResponse
	}

	for _, b := range thinkingBlocks {
		if b.Thinking != "" && cb.OnThinkingDelta != nil {
			cb.OnThinkingDelta(b.Thinking)
		}
	}
	for _, b := range textBlocks {
		if b.Text != "" && cb.OnTextDelta != nil {
			cb.OnTextDelta(b.Text)
		}
	}
	for _, b := range toolBlocks {
		if cb.OnToolCallStart != nil {
			cb.OnToolCallStart(b.ToolCallID, b.ToolName)
		}
		if cb.OnToolCallDelta != nil {
			args := b.RawInput
			if args == "" {
				args = ir.MarshalArgumentsJSON(b.ToolInput)
			}
			if args != "" {
				cb.OnToolCallDelta(b.ToolCallID, args)
			}
		}
	}
	if cb.OnUsage != nil && hasNonZeroUsage(decoded.Usage) {
		cb.OnUsage(decoded.Usage)
	}
	if ctx.Err() != nil {
		return TurnResponse{}, ctx.Err()
	}

	return TurnResponse{
		Blocks:     blocks,
		StopReason: stopReason,
		Usage:      decoded.Usage,
		Partial:    partial,
	}, nil
}

func parseCustomToolInput(raw string) map[string]any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}
	}
	if obj, err := ir.DecodeJSONMap([]byte(trimmed)); err == nil {
		return obj
	}
	return map[string]any{"input": raw}
}

type turnToolBuilder struct {
	id               string
	name             string
	rawInput         strings.Builder
	inputMap         map[string]any
	thoughtSignature string
	isCustom         bool
	started          bool
	explicitUnstop   bool
}

type turnStreamState struct {
	cb         TurnCallbacks
	usage      ir.Usage
	stopReason string
	stopped    bool
	done       bool
	partial    bool
	totalBytes int

	thinkingBlocks    []ir.ContentBlock
	activeThinking    bool
	activeThinkBuf    strings.Builder
	activeThinkSig    string
	activeThinkID     string
	activeThinkExtras map[string]json.RawMessage
	respThinkByID     map[string]int
	thoughtSignature  string

	text strings.Builder

	tools          []*turnToolBuilder
	toolByBlockIdx map[int]*turnToolBuilder
	toolByItemID   map[string]*turnToolBuilder

	anthropicBlocks map[int]string
}

func newTurnStreamState(cb TurnCallbacks) *turnStreamState {
	return &turnStreamState{
		cb:              cb,
		respThinkByID:   make(map[string]int),
		toolByBlockIdx:  make(map[int]*turnToolBuilder),
		toolByItemID:    make(map[string]*turnToolBuilder),
		anthropicBlocks: make(map[int]string),
	}
}

var turnStreamDecoders = map[ir.ProtocolFamily]func(*turnStreamState, string, []byte) error{
	ir.FamilyOpenAIChat: (*turnStreamState).chat,
	ir.FamilyResponses:  (*turnStreamState).responses,
	ir.FamilyAnthropic:  (*turnStreamState).anthropic,
	ir.FamilyGemini:     (*turnStreamState).gemini,
}

func (s *turnStreamState) accountBytes(n int) error {
	if s.totalBytes+n > maxResponse {
		return ErrResponse
	}
	s.totalBytes += n
	return nil
}

func (s *turnStreamState) emitText(delta string) error {
	if delta == "" {
		return nil
	}
	if err := s.accountBytes(len(delta)); err != nil {
		return err
	}
	s.text.WriteString(delta)
	if s.cb.OnTextDelta != nil {
		s.cb.OnTextDelta(delta)
	}
	return nil
}

func (s *turnStreamState) emitThinking(delta string) error {
	if delta == "" {
		return nil
	}
	if err := s.accountBytes(len(delta)); err != nil {
		return err
	}
	s.activeThinking = true
	s.activeThinkBuf.WriteString(delta)
	if s.cb.OnThinkingDelta != nil {
		s.cb.OnThinkingDelta(delta)
	}
	return nil
}

func (s *turnStreamState) flushThinking() {
	if !s.activeThinking && s.activeThinkBuf.Len() == 0 && s.activeThinkSig == "" && s.activeThinkID == "" && len(s.activeThinkExtras) == 0 {
		return
	}
	if s.activeThinkBuf.Len() > 0 || s.activeThinkSig != "" {
		extras := cloneRawExtrasMap(s.activeThinkExtras)
		if s.activeThinkID != "" {
			if extras == nil {
				extras = make(map[string]json.RawMessage, 1)
			}
			if _, exists := extras["id"]; !exists {
				if rawID, err := json.Marshal(s.activeThinkID); err == nil {
					extras["id"] = rawID
				}
			}
		}
		s.thinkingBlocks = append(s.thinkingBlocks, ir.ContentBlock{
			Kind:             ir.BlockThinking,
			Thinking:         s.activeThinkBuf.String(),
			ThoughtSignature: s.activeThinkSig,
			RawExtras:        extras,
		})
		if s.activeThinkID != "" {
			s.respThinkByID[s.activeThinkID] = len(s.thinkingBlocks) - 1
		}
	}
	s.activeThinking = false
	s.activeThinkBuf.Reset()
	s.activeThinkSig = ""
	s.activeThinkID = ""
	s.activeThinkExtras = nil
}

func cloneRawExtrasMap(src map[string]json.RawMessage) map[string]json.RawMessage {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]json.RawMessage, len(src))
	for k, v := range src {
		if len(v) == 0 {
			continue
		}
		copied := make([]byte, len(v))
		copy(copied, v)
		dst[k] = copied
	}
	return dst
}

func mergeRawExtrasInto(dst *map[string]json.RawMessage, src map[string]json.RawMessage) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[string]json.RawMessage, len(src))
	}
	for k, v := range src {
		if len(v) == 0 {
			continue
		}
		copied := make([]byte, len(v))
		copy(copied, v)
		(*dst)[k] = copied
	}
}

func extractReasoningItemExtras(raw json.RawMessage, id string) map[string]json.RawMessage {
	var extras map[string]json.RawMessage
	if b := bytes.TrimSpace(raw); len(b) > 0 && b[0] == '{' {
		if rawObj, err := ir.DecodeRawMap(b); err == nil {
			extras = ir.ExtractRawExtras(rawObj, "type", "summary", "content", "encrypted_content", "status")
		}
	}
	if id != "" {
		if extras == nil {
			extras = make(map[string]json.RawMessage, 1)
		}
		if _, exists := extras["id"]; !exists {
			if rawID, err := json.Marshal(id); err == nil {
				extras["id"] = rawID
			}
		}
	}
	return extras
}

func (s *turnStreamState) startTool(tb *turnToolBuilder) {
	if tb == nil || tb.started || tb.name == "" {
		return
	}
	if tb.id == "" {
		tb.id = ir.NextSynthID("call")
	}
	tb.started = true
	if s.cb.OnToolCallStart != nil {
		s.cb.OnToolCallStart(tb.id, tb.name)
	}
}

func (s *turnStreamState) emitToolDelta(tb *turnToolBuilder, delta string) error {
	if tb == nil || delta == "" {
		return nil
	}
	if err := s.accountBytes(len(delta)); err != nil {
		return err
	}
	if tb.id == "" {
		tb.id = ir.NextSynthID("call")
	}
	tb.rawInput.WriteString(delta)
	if s.cb.OnToolCallDelta != nil {
		s.cb.OnToolCallDelta(tb.id, delta)
	}
	return nil
}

func (s *turnStreamState) notifyUsage(prev ir.Usage) {
	if s.usage != prev && s.cb.OnUsage != nil {
		s.cb.OnUsage(s.usage)
	}
}

func (s *turnStreamState) finalize() (TurnResponse, error) {
	s.flushThinking()

	if s.thoughtSignature != "" {
		attached := false
		for _, b := range s.thinkingBlocks {
			if b.ThoughtSignature != "" {
				attached = true
				break
			}
		}
		if !attached {
			for _, tb := range s.tools {
				if tb.thoughtSignature != "" {
					attached = true
					break
				}
			}
		}
		if !attached {
			if len(s.thinkingBlocks) > 0 {
				s.thinkingBlocks[len(s.thinkingBlocks)-1].ThoughtSignature = s.thoughtSignature
			} else if len(s.tools) > 0 {
				s.tools[0].thoughtSignature = s.thoughtSignature
			} else {
				s.thinkingBlocks = append(s.thinkingBlocks, ir.ContentBlock{
					Kind:             ir.BlockThinking,
					ThoughtSignature: s.thoughtSignature,
				})
			}
		}
	}

	toolBlocks := make([]ir.ContentBlock, 0, len(s.tools))
	for _, tb := range s.tools {
		if tb.explicitUnstop || tb.name == "" {
			return TurnResponse{}, ErrResponse
		}
		callID := tb.id
		if callID == "" {
			callID = ir.NextSynthID("call")
		}
		rawInput := tb.rawInput.String()
		var toolInput map[string]any
		if strings.TrimSpace(rawInput) == "" {
			if tb.inputMap != nil {
				toolInput = tb.inputMap
				if len(toolInput) > 0 {
					rawInput = ir.MarshalArgumentsJSON(toolInput)
				}
			} else {
				toolInput = map[string]any{}
			}
		} else if tb.isCustom {
			toolInput = parseCustomToolInput(rawInput)
		} else {
			toolInput = ir.ParseJSONArguments(rawInput)
		}
		toolBlocks = append(toolBlocks, ir.ContentBlock{
			Kind:             ir.BlockToolUse,
			ToolCallID:       callID,
			ToolName:         tb.name,
			ToolInput:        toolInput,
			RawInput:         rawInput,
			ThoughtSignature: tb.thoughtSignature,
			IsCustom:         tb.isCustom,
		})
	}

	stopReason := s.stopReason
	if stopReason == "" {
		if len(toolBlocks) > 0 {
			stopReason = "tool_use"
		} else {
			stopReason = "end_turn"
		}
	}
	if !validTurnStopReason(stopReason) {
		return TurnResponse{}, ErrResponse
	}
	if len(toolBlocks) > 0 && stopReason == "end_turn" {
		stopReason = "tool_use"
	}
	if stopReason == "tool_use" && len(toolBlocks) == 0 {
		return TurnResponse{}, ErrResponse
	}

	blocks := make([]ir.ContentBlock, 0, len(s.thinkingBlocks)+1+len(toolBlocks))
	blocks = append(blocks, s.thinkingBlocks...)
	if s.text.Len() > 0 {
		blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockText, Text: s.text.String()})
	}
	blocks = append(blocks, toolBlocks...)
	if len(blocks) == 0 {
		return TurnResponse{}, ErrResponse
	}

	return TurnResponse{
		Blocks:     blocks,
		StopReason: stopReason,
		Usage:      s.usage,
		Partial:    s.partial || stopReason == "max_tokens",
	}, nil
}

func readTurnStream(ctx context.Context, body io.Reader, codec ir.Codec, cb TurnCallbacks) (TurnResponse, error) {
	family := codec.Family()
	decoder := turnStreamDecoders[family]
	usageExtractor, _ := codec.(ir.StreamUsageExtractor)
	state := newTurnStreamState(cb)
	err := readEvents(ctx, body, func(event string, raw []byte) error {
		if event == "error" {
			return parseStreamAPIError(raw)
		}
		if bytes.Equal(raw, []byte("[DONE]")) {
			if family != ir.FamilyOpenAIChat || state.done || !state.stopped {
				return ErrResponse
			}
			state.done = true
			return nil
		}
		if !utf8.Valid(raw) {
			return ErrResponse
		}
		if err := decoder(state, event, raw); err != nil {
			return err
		}
		if usageExtractor != nil {
			prev := state.usage
			usageExtractor.MergeStreamUsage(raw, &state.usage)
			state.notifyUsage(prev)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	})
	if ctx.Err() != nil {
		return TurnResponse{}, ctx.Err()
	}
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			return TurnResponse{}, apiErr
		}
		return TurnResponse{}, ErrResponse
	}
	completed := state.done || (family == ir.FamilyOpenAIChat && state.stopped)
	if !completed {
		return TurnResponse{}, ErrResponse
	}
	return state.finalize()
}

func (s *turnStreamState) anthropic(event string, data []byte) error {
	var chunk struct {
		Type  string          `json:"type"`
		Index int             `json:"index"`
		Error json.RawMessage `json:"error"`
		Block struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			Thinking  string          `json:"thinking"`
			Signature string          `json:"signature"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
		} `json:"content_block"`
		Delta struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			Thinking    string `json:"thinking"`
			Signature   string `json:"signature"`
			PartialJSON string `json:"partial_json"`
			StopReason  string `json:"stop_reason"`
		} `json:"delta"`
	}
	if s.done || json.Unmarshal(data, &chunk) != nil {
		return ErrResponse
	}
	if present(chunk.Error) || chunk.Type == "error" {
		return parseStreamAPIError(data)
	}
	if !matches(event, chunk.Type) {
		return ErrResponse
	}
	switch chunk.Type {
	case "message_start", "ping":
	case "content_block_start":
		s.anthropicBlocks[chunk.Index] = chunk.Block.Type
		switch chunk.Block.Type {
		case "text":
			if s.stopped {
				return ErrResponse
			}
			return s.emitText(chunk.Block.Text)
		case "thinking":
			if s.stopped {
				return ErrResponse
			}
			s.flushThinking()
			s.activeThinking = true
			if chunk.Block.Signature != "" {
				s.activeThinkSig = chunk.Block.Signature
			}
			return s.emitThinking(chunk.Block.Thinking)
		case "redacted_thinking":
			// Accepted silently; encrypted thinking is not user-visible text.
		case "tool_use":
			if s.stopped || chunk.Block.Name == "" {
				return ErrResponse
			}
			callID := chunk.Block.ID
			if callID == "" {
				callID = ir.NextSynthID("toolu")
			}
			tb := &turnToolBuilder{id: callID, name: chunk.Block.Name}
			if m := ir.RawMap(chunk.Block.Input); len(m) > 0 {
				tb.inputMap = m
			}
			s.tools = append(s.tools, tb)
			s.toolByBlockIdx[chunk.Index] = tb
			s.startTool(tb)
		default:
			return ErrResponse
		}
	case "content_block_delta":
		if s.stopped {
			return ErrResponse
		}
		switch chunk.Delta.Type {
		case "text_delta":
			return s.emitText(chunk.Delta.Text)
		case "thinking_delta":
			return s.emitThinking(chunk.Delta.Thinking)
		case "signature_delta":
			if err := s.accountBytes(len(chunk.Delta.Signature)); err != nil {
				return err
			}
			s.activeThinking = true
			s.activeThinkSig += chunk.Delta.Signature
		case "input_json_delta":
			tb := s.toolByBlockIdx[chunk.Index]
			if tb == nil {
				return ErrResponse
			}
			return s.emitToolDelta(tb, chunk.Delta.PartialJSON)
		case "citations_delta":
		default:
			return ErrResponse
		}
	case "content_block_stop":
		if s.anthropicBlocks[chunk.Index] == "thinking" {
			s.flushThinking()
		}
	case "message_delta":
		switch chunk.Delta.StopReason {
		case "end_turn", "tool_use", "stop_sequence":
			s.stopReason = chunk.Delta.StopReason
			s.stopped = true
		case "max_tokens":
			s.stopReason = "max_tokens"
			s.partial = true
			s.stopped = true
		default:
			return ErrResponse
		}
	case "message_stop":
		if !s.stopped {
			return ErrResponse
		}
		s.done = true
	default:
		return ErrResponse
	}
	return nil
}

func (s *turnStreamState) chat(_ string, data []byte) error {
	var chunk struct {
		Error   json.RawMessage `json:"error"`
		Choices []struct {
			Index        int    `json:"index"`
			FinishReason string `json:"finish_reason"`
			Delta        struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				Reasoning        string `json:"reasoning"`
				Refusal          string `json:"refusal"`
				ToolCalls        []struct {
					Index    int    `json:"index"`
					ID       string `json:"id"`
					Function *struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
				FunctionCall *struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function_call"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if s.done || json.Unmarshal(data, &chunk) != nil {
		return ErrResponse
	}
	if present(chunk.Error) {
		return parseStreamAPIError(data)
	}
	if len(chunk.Choices) > 1 {
		return ErrResponse
	}
	if len(chunk.Choices) == 0 {
		return nil // Usage chunk may arrive after the final choice and before [DONE].
	}
	c := chunk.Choices[0]
	if s.stopped || c.Index != 0 || c.Delta.Refusal != "" {
		return ErrResponse
	}
	reasoning := c.Delta.ReasoningContent
	if reasoning == "" {
		reasoning = c.Delta.Reasoning
	}
	if err := s.emitThinking(reasoning); err != nil {
		return err
	}
	if err := s.emitText(c.Delta.Content); err != nil {
		return err
	}
	for _, tc := range c.Delta.ToolCalls {
		tb := s.toolByBlockIdx[tc.Index]
		if tb == nil {
			tb = &turnToolBuilder{id: tc.ID}
			s.tools = append(s.tools, tb)
			s.toolByBlockIdx[tc.Index] = tb
		}
		if tc.ID != "" && tb.id == "" {
			tb.id = tc.ID
		}
		if tc.Function != nil {
			if tc.Function.Name != "" {
				if tb.name == "" {
					tb.name = tc.Function.Name
				} else if !tb.started {
					tb.name += tc.Function.Name
				}
			}
			s.startTool(tb)
			if err := s.emitToolDelta(tb, tc.Function.Arguments); err != nil {
				return err
			}
		}
	}
	if c.Delta.FunctionCall != nil {
		tb := s.toolByBlockIdx[0]
		if tb == nil {
			tb = &turnToolBuilder{id: ir.NextSynthID("call")}
			s.tools = append(s.tools, tb)
			s.toolByBlockIdx[0] = tb
		}
		if c.Delta.FunctionCall.Name != "" && tb.name == "" {
			tb.name = c.Delta.FunctionCall.Name
		}
		s.startTool(tb)
		if err := s.emitToolDelta(tb, c.Delta.FunctionCall.Arguments); err != nil {
			return err
		}
	}
	switch c.FinishReason {
	case "":
	case "stop":
		s.stopReason = "end_turn"
		s.stopped = true
	case "tool_calls", "function_call":
		s.stopReason = "tool_use"
		s.stopped = true
	case "length":
		s.stopReason = "max_tokens"
		s.partial = true
		s.stopped = true
	default:
		return ErrResponse
	}
	return nil
}

type turnResponsePart struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Refusal string `json:"refusal"`
}

type turnResponseItem struct {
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

func extractTurnReasoningText(rawSummary, rawContent json.RawMessage) string {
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

func decodeTurnResponseParts(raw json.RawMessage) ([]turnResponsePart, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return nil, true
	}
	if b[0] != '[' {
		return nil, false
	}
	var parts []turnResponsePart
	if json.Unmarshal(b, &parts) != nil {
		return nil, false
	}
	return parts, true
}

func (s *turnStreamState) lookupResponsesTool(itemID, callID string, outputIdx *int) *turnToolBuilder {
	if itemID != "" {
		if tb := s.toolByItemID[itemID]; tb != nil {
			return tb
		}
	}
	if callID != "" {
		if tb := s.toolByItemID[callID]; tb != nil {
			return tb
		}
	}
	if outputIdx != nil {
		if tb := s.toolByBlockIdx[*outputIdx]; tb != nil {
			return tb
		}
	}
	return nil
}

func (s *turnStreamState) registerResponsesTool(tb *turnToolBuilder, itemID, callID string, outputIdx *int) {
	if itemID != "" {
		s.toolByItemID[itemID] = tb
	}
	if callID != "" {
		s.toolByItemID[callID] = tb
	}
	if outputIdx != nil {
		s.toolByBlockIdx[*outputIdx] = tb
	}
}

func (s *turnStreamState) upsertResponsesTool(item turnResponseItem, outputIdx *int) error {
	isCustom := item.Type == "custom_tool_call"
	tb := s.lookupResponsesTool(item.ID, item.CallID, outputIdx)
	if tb == nil {
		id := item.CallID
		if id == "" {
			id = item.ID
		}
		if id == "" {
			id = ir.NextSynthID("call")
		}
		tb = &turnToolBuilder{
			id:       id,
			name:     item.Name,
			isCustom: isCustom,
		}
		s.tools = append(s.tools, tb)
	} else {
		if item.CallID != "" {
			tb.id = item.CallID
		}
		if tb.name == "" && item.Name != "" {
			tb.name = item.Name
		}
		if isCustom {
			tb.isCustom = true
		}
	}
	s.registerResponsesTool(tb, item.ID, item.CallID, outputIdx)
	s.startTool(tb)

	fullArgs := item.Arguments
	if isCustom {
		fullArgs = item.Input
	}
	if fullArgs != "" && tb.rawInput.Len() == 0 {
		if err := s.emitToolDelta(tb, fullArgs); err != nil {
			return err
		}
	}
	return nil
}

func (s *turnStreamState) reconcileResponsesReasoning(item turnResponseItem, rawItem json.RawMessage) error {
	text := extractTurnReasoningText(item.Summary, item.Content)
	if item.EncryptedContent != "" {
		s.thoughtSignature = item.EncryptedContent
	}
	extras := extractReasoningItemExtras(rawItem, item.ID)

	matchIdx := -1
	if item.ID != "" {
		if idx, ok := s.respThinkByID[item.ID]; ok && idx >= 0 && idx < len(s.thinkingBlocks) {
			matchIdx = idx
		}
	}
	if matchIdx < 0 {
		for i := range s.thinkingBlocks {
			b := &s.thinkingBlocks[i]
			if item.EncryptedContent != "" && b.ThoughtSignature == item.EncryptedContent {
				matchIdx = i
				break
			}
			if item.ID == "" && text != "" && b.Thinking == text {
				matchIdx = i
				break
			}
		}
	}

	if matchIdx >= 0 {
		b := &s.thinkingBlocks[matchIdx]
		if b.ThoughtSignature == "" && item.EncryptedContent != "" {
			b.ThoughtSignature = item.EncryptedContent
		}
		mergeRawExtrasInto(&b.RawExtras, extras)
		if b.Thinking == "" && text != "" {
			if err := s.accountBytes(len(text)); err != nil {
				return err
			}
			b.Thinking = text
			if s.cb.OnThinkingDelta != nil {
				s.cb.OnThinkingDelta(text)
			}
		}
		if item.ID != "" {
			s.respThinkByID[item.ID] = matchIdx
		}
		return nil
	}

	if text == "" && item.EncryptedContent == "" {
		return nil
	}
	if text != "" {
		if err := s.accountBytes(len(text)); err != nil {
			return err
		}
		if s.cb.OnThinkingDelta != nil {
			s.cb.OnThinkingDelta(text)
		}
	}
	s.thinkingBlocks = append(s.thinkingBlocks, ir.ContentBlock{
		Kind:             ir.BlockThinking,
		Thinking:         text,
		ThoughtSignature: item.EncryptedContent,
		RawExtras:        extras,
	})
	if item.ID != "" {
		s.respThinkByID[item.ID] = len(s.thinkingBlocks) - 1
	}
	return nil
}

func (s *turnStreamState) responses(event string, data []byte) error {
	var chunk struct {
		Type        string           `json:"type"`
		Error       json.RawMessage  `json:"error"`
		Delta       json.RawMessage  `json:"delta"`
		OutputIndex *int             `json:"output_index"`
		ItemID      string           `json:"item_id"`
		CallID      string           `json:"call_id"`
		Name        string           `json:"name"`
		Arguments   string           `json:"arguments"`
		Input       string           `json:"input"`
		Part        turnResponsePart `json:"part"`
		Item        json.RawMessage  `json:"item"`
		Response    struct {
			Status            string            `json:"status"`
			Error             json.RawMessage   `json:"error"`
			Output            []json.RawMessage `json:"output"`
			IncompleteDetails *struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
		} `json:"response"`
	}
	if s.done || json.Unmarshal(data, &chunk) != nil {
		return ErrResponse
	}
	if present(chunk.Error) || present(chunk.Response.Error) || chunk.Type == "error" || chunk.Type == "response.failed" {
		return parseStreamAPIError(data)
	}
	if !matches(event, chunk.Type) {
		return ErrResponse
	}
	switch chunk.Type {
	case "response.refusal.delta", "response.refusal.done":
		return ErrResponse
	case "response.created", "response.in_progress", "response.queued",
		"response.output_text.done", "response.output_text.annotation.added",
		"response.metadata", "codex.response.metadata", "response.doom_loop_check":
	case "response.content_part.added", "response.content_part.done":
		if chunk.Part.Type == "refusal" {
			return ErrResponse
		}
		if chunk.Part.Type != "" && chunk.Part.Type != "output_text" && chunk.Part.Type != "reasoning_text" && chunk.Part.Type != "summary_text" && chunk.Part.Type != "text" {
			return ErrResponse
		}
	case "response.output_text.delta":
		var delta string
		if json.Unmarshal(chunk.Delta, &delta) != nil {
			return ErrResponse
		}
		return s.emitText(delta)
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		var delta string
		if json.Unmarshal(chunk.Delta, &delta) != nil {
			return ErrResponse
		}
		if chunk.ItemID != "" && s.activeThinkID != "" && chunk.ItemID != s.activeThinkID {
			s.flushThinking()
		}
		if s.activeThinkID == "" && chunk.ItemID != "" {
			s.activeThinkID = chunk.ItemID
		}
		return s.emitThinking(delta)
	case "response.output_item.added":
		var item turnResponseItem
		if len(chunk.Item) == 0 || json.Unmarshal(chunk.Item, &item) != nil {
			return ErrResponse
		}
		switch item.Type {
		case "message":
			if item.Status == "failed" {
				return ErrResponse
			}
			parts, ok := decodeTurnResponseParts(item.Content)
			if !ok {
				return ErrResponse
			}
			for _, part := range parts {
				if part.Type == "refusal" {
					return ErrResponse
				}
			}
		case "reasoning":
			s.flushThinking()
			s.activeThinking = true
			s.activeThinkID = item.ID
			s.activeThinkExtras = extractReasoningItemExtras(chunk.Item, item.ID)
			if item.EncryptedContent != "" {
				s.activeThinkSig = item.EncryptedContent
				s.thoughtSignature = item.EncryptedContent
			}
		case "function_call", "custom_tool_call":
			return s.upsertResponsesTool(item, chunk.OutputIndex)
		default:
			return ErrResponse
		}
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		var delta string
		if json.Unmarshal(chunk.Delta, &delta) != nil {
			return ErrResponse
		}
		isCustom := chunk.Type == "response.custom_tool_call_input.delta"
		tb := s.lookupResponsesTool(chunk.ItemID, chunk.CallID, chunk.OutputIndex)
		if tb == nil {
			id := chunk.CallID
			if id == "" {
				id = chunk.ItemID
			}
			if id == "" {
				id = ir.NextSynthID("call")
			}
			tb = &turnToolBuilder{
				id:       id,
				name:     chunk.Name,
				isCustom: isCustom,
			}
			s.tools = append(s.tools, tb)
			s.registerResponsesTool(tb, chunk.ItemID, chunk.CallID, chunk.OutputIndex)
			s.startTool(tb)
		} else if isCustom {
			tb.isCustom = true
		}
		return s.emitToolDelta(tb, delta)
	case "response.function_call_arguments.done", "response.custom_tool_call_input.done":
		isCustom := chunk.Type == "response.custom_tool_call_input.done"
		tb := s.lookupResponsesTool(chunk.ItemID, chunk.CallID, chunk.OutputIndex)
		if tb == nil {
			if chunk.CallID == "" && chunk.ItemID == "" && chunk.Name == "" {
				return nil
			}
			id := chunk.CallID
			if id == "" {
				id = chunk.ItemID
			}
			if id == "" {
				id = ir.NextSynthID("call")
			}
			tb = &turnToolBuilder{
				id:       id,
				name:     chunk.Name,
				isCustom: isCustom,
			}
			s.tools = append(s.tools, tb)
			s.registerResponsesTool(tb, chunk.ItemID, chunk.CallID, chunk.OutputIndex)
		} else {
			if tb.name == "" && chunk.Name != "" {
				tb.name = chunk.Name
			}
			if isCustom {
				tb.isCustom = true
			}
		}
		s.startTool(tb)
		fullArgs := chunk.Arguments
		if isCustom {
			fullArgs = chunk.Input
		}
		if fullArgs != "" && tb.rawInput.Len() == 0 {
			return s.emitToolDelta(tb, fullArgs)
		}
	case "response.output_item.done":
		var item turnResponseItem
		if len(chunk.Item) == 0 || json.Unmarshal(chunk.Item, &item) != nil {
			return ErrResponse
		}
		switch item.Type {
		case "message":
			if item.Status == "failed" {
				return ErrResponse
			}
			parts, ok := decodeTurnResponseParts(item.Content)
			if !ok {
				return ErrResponse
			}
			for _, part := range parts {
				if part.Type == "refusal" {
					return ErrResponse
				}
			}
		case "reasoning":
			if item.ID != "" && s.activeThinkID != "" && item.ID != s.activeThinkID {
				s.flushThinking()
			}
			s.activeThinking = true
			if item.ID != "" {
				s.activeThinkID = item.ID
			}
			mergeRawExtrasInto(&s.activeThinkExtras, extractReasoningItemExtras(chunk.Item, item.ID))
			if item.EncryptedContent != "" {
				s.activeThinkSig = item.EncryptedContent
				s.thoughtSignature = item.EncryptedContent
			}
			if s.activeThinkBuf.Len() == 0 {
				if text := extractTurnReasoningText(item.Summary, item.Content); text != "" {
					if err := s.emitThinking(text); err != nil {
						return err
					}
				}
			}
			s.flushThinking()
		case "function_call", "custom_tool_call":
			return s.upsertResponsesTool(item, chunk.OutputIndex)
		default:
			return ErrResponse
		}
	case "response.completed", "response.incomplete":
		status := chunk.Response.Status
		if status == "" && chunk.Type == "response.incomplete" {
			status = "incomplete"
		}
		isIncomplete := chunk.Type == "response.incomplete" || status == "incomplete"
		if isIncomplete {
			reason := ""
			if chunk.Response.IncompleteDetails != nil {
				reason = chunk.Response.IncompleteDetails.Reason
			}
			if reason != "max_output_tokens" && reason != "max_tokens" {
				return ErrResponse
			}
			s.partial = true
			s.stopReason = "max_tokens"
		} else if status != "completed" {
			return ErrResponse
		}

		s.flushThinking()

		var finalText strings.Builder
		for _, rawItem := range chunk.Response.Output {
			var item turnResponseItem
			if json.Unmarshal(rawItem, &item) != nil {
				return ErrResponse
			}
			if !s.partial && item.Status != "" && item.Status != "completed" {
				return ErrResponse
			}
			switch item.Type {
			case "reasoning":
				if err := s.reconcileResponsesReasoning(item, rawItem); err != nil {
					return err
				}
			case "message":
				parts, ok := decodeTurnResponseParts(item.Content)
				if !ok {
					return ErrResponse
				}
				for _, part := range parts {
					if part.Type == "refusal" {
						return ErrResponse
					}
					if part.Type != "output_text" && part.Type != "text" {
						return ErrResponse
					}
					finalText.WriteString(part.Text)
				}
			case "function_call", "custom_tool_call":
				if err := s.upsertResponsesTool(item, nil); err != nil {
					return err
				}
			default:
				return ErrResponse
			}
		}

		if finalText.Len() > 0 {
			suffix, ok := strings.CutPrefix(finalText.String(), s.text.String())
			if !ok {
				return ErrResponse
			}
			if err := s.emitText(suffix); err != nil {
				return err
			}
		}

		if !s.partial {
			if len(s.tools) > 0 {
				s.stopReason = "tool_use"
			} else {
				s.stopReason = "end_turn"
			}
		}
		s.done = true
	default:
		if !strings.HasPrefix(chunk.Type, "response.reasoning_") {
			return ErrResponse
		}
	}
	return nil
}

func (s *turnStreamState) gemini(_ string, data []byte) error {
	var chunk struct {
		Error          json.RawMessage `json:"error"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
		Candidates []struct {
			Index        int    `json:"index"`
			FinishReason string `json:"finishReason"`
			Content      struct {
				Parts []struct {
					Text             string `json:"text"`
					Thought          bool   `json:"thought"`
					ThoughtSignature string `json:"thoughtSignature"`
					FunctionCall     *struct {
						ID   string          `json:"id"`
						Name string          `json:"name"`
						Args json.RawMessage `json:"args"`
					} `json:"functionCall"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if json.Unmarshal(data, &chunk) != nil {
		return ErrResponse
	}
	if present(chunk.Error) {
		return parseStreamAPIError(data)
	}
	if chunk.PromptFeedback.BlockReason != "" || len(chunk.Candidates) > 1 {
		return ErrResponse
	}
	if len(chunk.Candidates) == 0 {
		return nil
	}
	c := chunk.Candidates[0]
	if s.done || c.Index != 0 {
		return ErrResponse
	}
	for _, p := range c.Content.Parts {
		if p.Thought {
			if p.Text != "" {
				if err := s.emitThinking(p.Text); err != nil {
					return err
				}
			}
			if p.ThoughtSignature != "" {
				s.activeThinking = true
				s.activeThinkSig = p.ThoughtSignature
				s.thoughtSignature = p.ThoughtSignature
			}
			continue
		}
		if p.FunctionCall != nil {
			if p.FunctionCall.Name == "" {
				if p.ThoughtSignature != "" {
					s.attachGeminiSignature(p.ThoughtSignature)
				}
				continue
			}
			callID := p.FunctionCall.ID
			if callID == "" {
				callID = ir.NextSynthID("toolu_gem")
			}
			argsMap := ir.RawMapOrEmpty(p.FunctionCall.Args)
			rawArgs := strings.TrimSpace(string(p.FunctionCall.Args))
			if rawArgs == "" || rawArgs == "null" {
				rawArgs = "{}"
			}
			tb := &turnToolBuilder{
				id:               callID,
				name:             p.FunctionCall.Name,
				inputMap:         argsMap,
				thoughtSignature: p.ThoughtSignature,
			}
			s.tools = append(s.tools, tb)
			s.startTool(tb)
			if err := s.emitToolDelta(tb, rawArgs); err != nil {
				return err
			}
			continue
		}
		if p.Text != "" {
			if err := s.emitText(p.Text); err != nil {
				return err
			}
			if p.ThoughtSignature != "" {
				s.attachGeminiSignature(p.ThoughtSignature)
			}
			continue
		}
		if p.ThoughtSignature != "" {
			s.attachGeminiSignature(p.ThoughtSignature)
		}
	}
	switch c.FinishReason {
	case "":
	case "STOP":
		if len(s.tools) > 0 {
			s.stopReason = "tool_use"
		} else {
			s.stopReason = "end_turn"
		}
		s.done = true
	case "MAX_TOKENS":
		s.stopReason = "max_tokens"
		s.partial = true
		s.done = true
	default:
		return ErrResponse
	}
	return nil
}

func (s *turnStreamState) attachGeminiSignature(sig string) {
	s.thoughtSignature = sig
	if s.activeThinking && s.activeThinkSig == "" {
		s.activeThinkSig = sig
		return
	}
	if len(s.tools) > 0 && s.tools[len(s.tools)-1].thoughtSignature == "" {
		s.tools[len(s.tools)-1].thoughtSignature = sig
	}
}

func readKiroTurnStream(ctx context.Context, body io.Reader, cb TurnCallbacks) (TurnResponse, error) {
	limited := &io.LimitedReader{R: body, N: 16<<20 + 1}
	state := newTurnStreamState(cb)
	frameCount := 0

	for {
		f, err := kiro.DecodeEventStreamFrame(limited)
		if errors.Is(err, io.EOF) {
			break
		}
		if ctx.Err() != nil {
			return TurnResponse{}, ctx.Err()
		}
		if err != nil {
			return TurnResponse{}, ErrResponse
		}
		if limited.N <= 0 {
			return TurnResponse{}, ErrResponse
		}
		frameCount++
		if f.MessageType() == "exception" || f.MessageType() == "error" {
			return TurnResponse{}, parseKiroStreamAPIError(f)
		}
		if len(f.Payload) == 0 {
			continue
		}
		if !utf8.Valid(f.Payload) {
			return TurnResponse{}, ErrResponse
		}
		payloadMap, merr := ir.DecodeJSONMap(f.Payload)
		if merr != nil {
			continue
		}
		switch f.EventType() {
		case "invalidStateEvent":
			return TurnResponse{}, ErrResponse
		case "assistantResponseEvent":
			if content := ir.AsString(payloadMap["content"]); content != "" {
				if err := state.emitText(html.UnescapeString(content)); err != nil {
					return TurnResponse{}, err
				}
			}
			if err := applyKiroStopReason(state, payloadMap); err != nil {
				return TurnResponse{}, err
			}
		case "messageStopEvent", "messageStop":
			if err := applyKiroStopReason(state, payloadMap); err != nil {
				return TurnResponse{}, err
			}
		case "reasoningContentEvent":
			delta := ir.AsString(payloadMap["text"])
			if delta == "" {
				delta = ir.AsString(payloadMap["content"])
			}
			if delta != "" {
				if err := state.emitThinking(delta); err != nil {
					return TurnResponse{}, err
				}
			}
			sig := ir.AsString(payloadMap["signature"])
			if sig == "" {
				sig = ir.AsString(payloadMap["thoughtSignature"])
			}
			if sig != "" {
				state.activeThinking = true
				state.activeThinkSig = sig
				state.thoughtSignature = sig
			}
		case "toolUseEvent":
			callID := ir.AsString(payloadMap["toolUseId"])
			if callID == "" {
				callID = ir.NextSynthID("toolu_kiro")
			}
			tb := state.toolByItemID[callID]
			if tb == nil {
				tb = &turnToolBuilder{id: callID}
				state.tools = append(state.tools, tb)
				state.toolByItemID[callID] = tb
			}
			if name := ir.AsString(payloadMap["name"]); name != "" {
				tb.name = name
			}
			state.startTool(tb)
			switch inp := payloadMap["input"].(type) {
			case string:
				if err := state.emitToolDelta(tb, inp); err != nil {
					return TurnResponse{}, err
				}
			case map[string]any:
				tb.inputMap = inp
				if err := state.emitToolDelta(tb, ir.MarshalArgumentsJSON(inp)); err != nil {
					return TurnResponse{}, err
				}
			}
			if rawStop, exists := payloadMap["stop"]; exists {
				if stopped, ok := rawStop.(bool); ok {
					tb.explicitUnstop = !stopped
				}
			}
		case "meteringEvent", "metadataEvent":
			prev := state.usage
			mergeKiroUsageMap(payloadMap, &state.usage)
			state.notifyUsage(prev)
			if err := applyKiroStopReason(state, payloadMap); err != nil {
				return TurnResponse{}, err
			}
		}
		if ctx.Err() != nil {
			return TurnResponse{}, ctx.Err()
		}
	}

	if ctx.Err() != nil {
		return TurnResponse{}, ctx.Err()
	}
	if frameCount == 0 {
		return TurnResponse{}, ErrResponse
	}
	return state.finalize()
}

func applyKiroStopReason(state *turnStreamState, payloadMap map[string]any) error {
	rawSR := ir.AsString(payloadMap["stopReason"])
	if rawSR == "" {
		rawSR = ir.AsString(payloadMap["stop_reason"])
	}
	sr := strings.ToUpper(strings.TrimSpace(rawSR))
	if sr == "" {
		return nil
	}
	switch sr {
	case "END_TURN":
		state.stopReason = "end_turn"
	case "STOP_SEQUENCE":
		state.stopReason = "stop_sequence"
	case "TOOL_USE":
		state.stopReason = "tool_use"
	case "MAX_TOKENS", "LENGTH":
		state.stopReason = "max_tokens"
		state.partial = true
	case "CONTENT_FILTERED", "GUARDRAIL_INTERVENED", "REFUSAL":
		return ErrResponse
	default:
		return ErrResponse
	}
	return nil
}

func mergeKiroUsageMap(m map[string]any, dst *ir.Usage) {
	if dst == nil || m == nil {
		return
	}
	u := kiro.ExtractUsageFromMap(m)
	if u.InputTokens > 0 {
		dst.InputTokens = u.InputTokens
	}
	if u.OutputTokens > 0 {
		dst.OutputTokens = u.OutputTokens
	}
	if u.CacheReadTokens > 0 {
		dst.CacheReadTokens = u.CacheReadTokens
	}
	if u.CacheWriteTokens > 0 {
		dst.CacheWriteTokens = u.CacheWriteTokens
	}
	if u.ReasoningTokens > 0 {
		dst.ReasoningTokens = u.ReasoningTokens
	}
}
