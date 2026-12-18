package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

// AnthropicToOpenAIChatReq 将 Anthropic Messages 请求转换为 OpenAI Chat Completions 请求
func AnthropicToOpenAIChatReq(body []byte, targetModel string) ([]byte, error) {
	req, err := decodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Anthropic request body: %w", err)
	}

	model := strings.TrimSpace(targetModel)
	if model == "" {
		model = strings.TrimSpace(asString(req["model"]))
	}

	messages := make([]any, 0, 8)
	if sysText := extractAnthropicSystemText(req["system"]); sysText != "" {
		messages = append(messages, map[string]any{
			"role":    "system",
			"content": sysText,
		})
	}

	for idx, rawMsg := range asSlice(req["messages"]) {
		msg := asMap(rawMsg)
		if msg == nil {
			continue
		}
		role := asString(msg["role"])
		content := msg["content"]
		switch role {
		case "system":
			sysText := extractAnthropicSystemText(content)
			if sysText != "" {
				mappedRole := "system"
				if idx > 0 {
					// 对话中途追加的 system 消息降级为 user，避免打断前缀缓存
					mappedRole = "user"
				}
				messages = append(messages, map[string]any{
					"role":    mappedRole,
					"content": sysText,
				})
			}
		case "user":
			messages = append(messages, convertAnthropicUserToOpenAIChat(content)...)
		case "assistant":
			if converted := convertAnthropicAssistantToOpenAIChat(content); converted != nil {
				messages = append(messages, converted)
			}
		default:
			if s, ok := content.(string); ok {
				messages = append(messages, map[string]any{"role": "user", "content": s})
			}
		}
	}

	out := map[string]any{
		"model":    model,
		"messages": messages,
	}

	if maxTokens, ok := asInt64(req["max_tokens"]); ok && maxTokens > 0 {
		if usesMaxCompletionTokens(model) {
			out["max_completion_tokens"] = maxTokens
		} else {
			out["max_tokens"] = maxTokens
		}
	}
	if v, ok := req["temperature"]; ok && v != nil {
		out["temperature"] = v
	}
	if v, ok := req["top_p"]; ok && v != nil {
		out["top_p"] = v
	}
	if v, ok := req["stop_sequences"]; ok && v != nil {
		out["stop"] = v
	}
	if asBool(req["stream"]) {
		out["stream"] = true
		out["stream_options"] = map[string]any{"include_usage": true}
	}

	if effort := resolveReasoningEffort(req); effort != "" && supportsReasoningEffort(model, false) {
		out["reasoning_effort"] = effort
	}

	if err := validateForcedFunction(req); err != nil {
		return nil, err
	}
	if tools := asSlice(req["tools"]); len(tools) > 0 {
		chatTools := make([]any, 0, len(tools))
		for _, item := range tools {
			t := asMap(item)
			if t == nil || isAnthropicServerToolType(asString(t["type"])) {
				continue
			}
			name := asString(t["name"])
			if name == "" {
				continue
			}
			fn := map[string]any{
				"name": name,
			}
			if desc := asString(t["description"]); desc != "" {
				fn["description"] = desc
			}
			schema := asMap(t["input_schema"])
			if len(schema) == 0 {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			fn["parameters"] = schema
			chatTools = append(chatTools, map[string]any{
				"type":     "function",
				"function": fn,
			})
		}
		if len(chatTools) > 0 {
			out["tools"] = chatTools
		}
	}

	if tc := mapAnthropicToolChoiceToChat(req["tool_choice"]); tc != nil {
		out["tool_choice"] = tc
	}

	return json.Marshal(out)
}

// convertAnthropicUserToOpenAIChat 拆分 user 消息中的 tool_result 为独立 role=tool 消息
func convertAnthropicUserToOpenAIChat(content any) []any {
	if s, ok := content.(string); ok {
		return []any{map[string]any{"role": "user", "content": s}}
	}
	blocks := asSlice(content)
	if len(blocks) == 0 {
		return nil
	}

	toolMsgs := make([]any, 0)
	userParts := make([]any, 0)
	onlyText := true
	textParts := make([]string, 0)

	for _, rawBlock := range blocks {
		block := asMap(rawBlock)
		if block == nil {
			continue
		}
		switch asString(block["type"]) {
		case "tool_result":
			callID := asString(block["tool_use_id"])
			text := extractToolResultText(block["content"])
			toolMsgs = append(toolMsgs, map[string]any{
				"role":         "tool",
				"tool_call_id": callID,
				"content":      text,
			})
		case "text":
			t := asString(block["text"])
			textParts = append(textParts, t)
			userParts = append(userParts, map[string]any{"type": "text", "text": t})
		case "image":
			if imgPart := anthropicImageToChatPart(block); imgPart != nil {
				onlyText = false
				userParts = append(userParts, imgPart)
			}
		}
	}

	res := make([]any, 0, len(toolMsgs)+1)
	res = append(res, toolMsgs...)
	if len(userParts) > 0 {
		if onlyText {
			res = append(res, map[string]any{
				"role":    "user",
				"content": strings.Join(textParts, "\n"),
			})
		} else {
			res = append(res, map[string]any{
				"role":    "user",
				"content": userParts,
			})
		}
	}
	return res
}

// anthropicImageToChatPart 将 Anthropic image 块转换为 OpenAI Chat image_url 内容段
func anthropicImageToChatPart(block map[string]any) map[string]any {
	src := asMap(block["source"])
	if src == nil {
		return nil
	}
	switch asString(src["type"]) {
	case "url":
		u := asString(src["url"])
		if u == "" {
			return nil
		}
		return map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": u},
		}
	default:
		data := asString(src["data"])
		if data == "" {
			return nil
		}
		mediaType := asString(src["media_type"])
		if mediaType == "" {
			mediaType = "image/png"
		}
		return map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": fmt.Sprintf("data:%s;base64,%s", mediaType, data)},
		}
	}
}

// convertAnthropicAssistantToOpenAIChat 将 Anthropic assistant 块转换为 Chat assistant 消息与 tool_calls
func convertAnthropicAssistantToOpenAIChat(content any) map[string]any {
	if s, ok := content.(string); ok {
		return map[string]any{"role": "assistant", "content": s}
	}
	blocks := asSlice(content)
	if len(blocks) == 0 {
		return nil
	}

	var texts []string
	var reasoningParts []string
	var toolCalls []any

	for _, rawBlock := range blocks {
		block := asMap(rawBlock)
		if block == nil {
			continue
		}
		switch asString(block["type"]) {
		case "text":
			if t := asString(block["text"]); t != "" {
				texts = append(texts, t)
			}
		case "thinking":
			if t := asString(block["thinking"]); t != "" {
				reasoningParts = append(reasoningParts, t)
			}
		case "tool_use":
			id := asString(block["id"])
			if id == "" {
				id = nextSynthID("call")
			}
			toolCalls = append(toolCalls, map[string]any{
				"id":   id,
				"type": "function",
				"function": map[string]any{
					"name":      asString(block["name"]),
					"arguments": marshalArgumentsJSON(block["input"]),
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
	if len(reasoningParts) > 0 {
		msg["reasoning_content"] = strings.Join(reasoningParts, "\n")
	}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
	}
	return msg
}

// mapAnthropicToolChoiceToChat 映射 Anthropic tool_choice 到 OpenAI Chat 格式
func mapAnthropicToolChoiceToChat(raw any) any {
	m := asMap(raw)
	if m == nil {
		return nil
	}
	switch asString(m["type"]) {
	case "auto":
		return "auto"
	case "any":
		return "required"
	case "none":
		return "none"
	case "tool":
		name := asString(m["name"])
		if name == "" {
			return nil
		}
		return map[string]any{
			"type":     "function",
			"function": map[string]any{"name": name},
		}
	default:
		return nil
	}
}

// extractOpenAIChatUsage 提取 OpenAI Chat 响应中的标准 Usage 明细
func extractOpenAIChatUsage(raw any) Usage {
	u := asMap(raw)
	if u == nil {
		return Usage{}
	}
	var out Usage
	out.InputTokens, _ = asInt64(u["prompt_tokens"])
	out.OutputTokens, _ = asInt64(u["completion_tokens"])
	if pd := asMap(u["prompt_tokens_details"]); pd != nil {
		out.CacheReadTokens, _ = asInt64(pd["cached_tokens"])
	}
	if cd := asMap(u["completion_tokens_details"]); cd != nil {
		out.ReasoningTokens, _ = asInt64(cd["reasoning_tokens"])
	}
	return out
}

// mapOpenAIFinishReasonToAnthropic 将 Chat finish_reason 映射为 Anthropic stop_reason
func mapOpenAIFinishReasonToAnthropic(reason string, hasToolUse bool) string {
	switch reason {
	case "tool_calls", "function_call":
		return "tool_use"
	case "length":
		return "max_tokens"
	case "content_filter":
		return "refusal"
	case "stop":
		if hasToolUse {
			return "tool_use"
		}
		return "end_turn"
	default:
		if hasToolUse {
			return "tool_use"
		}
		return "end_turn"
	}
}

// extractChatReasoningText 从 Chat message 或 delta 中提取推理文本
func extractChatReasoningText(obj map[string]any) string {
	if obj == nil {
		return ""
	}
	if s := asString(obj["reasoning_content"]); s != "" {
		return s
	}
	if s := asString(obj["reasoning"]); s != "" {
		return s
	}
	return ""
}

// OpenAIChatToAnthropicResp 将 OpenAI Chat 非流式响应转换为 Anthropic Messages 响应
func OpenAIChatToAnthropicResp(body []byte, reqModel string) ([]byte, Usage, error) {
	resp, err := decodeJSONMap(body)
	if err != nil {
		return nil, Usage{}, fmt.Errorf("failed to parse OpenAI Chat response: %w", err)
	}

	usage := extractOpenAIChatUsage(resp["usage"])
	msgID := asString(resp["id"])
	if msgID == "" {
		msgID = nextSynthID("msg")
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = asString(resp["model"])
	}

	content := make([]any, 0, 4)
	hasToolUse := false
	finishReason := ""

	if choices := asSlice(resp["choices"]); len(choices) > 0 {
		if choice := asMap(choices[0]); choice != nil {
			finishReason = asString(choice["finish_reason"])
			if msg := asMap(choice["message"]); msg != nil {
				if reasoning := extractChatReasoningText(msg); reasoning != "" {
					content = append(content, map[string]any{
						"type":     "thinking",
						"thinking": reasoning,
					})
				}
				switch c := msg["content"].(type) {
				case string:
					if c != "" {
						content = append(content, map[string]any{
							"type": "text",
							"text": c,
						})
					}
				case []any:
					for _, item := range c {
						part := asMap(item)
						if part == nil {
							continue
						}
						if t := asString(part["text"]); t != "" {
							content = append(content, map[string]any{
								"type": "text",
								"text": t,
							})
						}
					}
				}
				for _, rawTC := range asSlice(msg["tool_calls"]) {
					tc := asMap(rawTC)
					if tc == nil {
						continue
					}
					fn := asMap(tc["function"])
					if fn == nil {
						continue
					}
					hasToolUse = true
					callID := asString(tc["id"])
					if callID == "" {
						callID = nextSynthID("toolu")
					}
					content = append(content, map[string]any{
						"type":  "tool_use",
						"id":    callID,
						"name":  asString(fn["name"]),
						"input": parseJSONArguments(asString(fn["arguments"])),
					})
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
		"stop_reason":   mapOpenAIFinishReasonToAnthropic(finishReason, hasToolUse),
		"stop_sequence": nil,
		"usage":         buildAnthropicUsageMap(usage),
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, usage, err
	}
	return encoded, usage, nil
}

// chatStreamToolBlock 记录流式工具调用对应的 Anthropic 内容块状态
type chatStreamToolBlock struct {
	blockIndex int
	id         string
	name       string
	started    bool
	closed     bool
	pendingArg strings.Builder
}

// StreamOpenAIChatToAnthropic 将 OpenAI Chat SSE 流实时转换为 Anthropic Messages SSE 流
func StreamOpenAIChatToAnthropic(upstream io.Reader, w http.ResponseWriter, flusher http.Flusher, reqModel string) (Usage, error) {
	var usage Usage
	msgID := nextSynthID("msg")
	model := strings.TrimSpace(reqModel)
	started := false
	stopped := false
	nextBlockIdx := 0

	thinkingIdx := -1
	textIdx := -1
	activeBlockIdx := -1
	activeToolKey := -1
	toolBlocks := make(map[int]*chatStreamToolBlock)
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
		activeToolKey = -1
		if thinkingIdx == idx {
			thinkingIdx = -1
		}
		if textIdx == idx {
			textIdx = -1
		}
		for _, tb := range toolBlocks {
			if tb.blockIndex == idx && !tb.closed {
				tb.closed = true
			}
		}
		return writeSSEEvent(w, flusher, "content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": idx,
		})
	}

	flushPendingTools := func() error {
		indices := make([]int, 0, len(toolBlocks))
		for k := range toolBlocks {
			indices = append(indices, k)
		}
		sort.Ints(indices)
		for _, k := range indices {
			tb := toolBlocks[k]
			if tb.started {
				if !tb.closed {
					tb.closed = true
					if activeBlockIdx == tb.blockIndex {
						activeBlockIdx = -1
						activeToolKey = -1
					}
					if err := writeSSEEvent(w, flusher, "content_block_stop", map[string]any{
						"type":  "content_block_stop",
						"index": tb.blockIndex,
					}); err != nil {
						return err
					}
				}
				continue
			}
			if tb.name == "" && tb.pendingArg.Len() == 0 {
				continue
			}
			if err := ensureStarted(); err != nil {
				return err
			}
			if err := closeActiveBlock(); err != nil {
				return err
			}
			if tb.id == "" {
				tb.id = nextSynthID("toolu")
			}
			tb.blockIndex = nextBlockIdx
			nextBlockIdx++
			tb.started = true
			if err := writeSSEEvent(w, flusher, "content_block_start", map[string]any{
				"type":  "content_block_start",
				"index": tb.blockIndex,
				"content_block": map[string]any{
					"type":  "tool_use",
					"id":    tb.id,
					"name":  tb.name,
					"input": map[string]any{},
				},
			}); err != nil {
				return err
			}
			if tb.pendingArg.Len() > 0 {
				buffered := tb.pendingArg.String()
				tb.pendingArg.Reset()
				if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": tb.blockIndex,
					"delta": map[string]any{
						"type":         "input_json_delta",
						"partial_json": buffered,
					},
				}); err != nil {
					return err
				}
			}
			tb.closed = true
			if err := writeSSEEvent(w, flusher, "content_block_stop", map[string]any{
				"type":  "content_block_stop",
				"index": tb.blockIndex,
			}); err != nil {
				return err
			}
		}
		return nil
	}

	openThinking := func() error {
		if err := ensureStarted(); err != nil {
			return err
		}
		if thinkingIdx >= 0 && activeBlockIdx == thinkingIdx {
			return nil
		}
		if err := closeActiveBlock(); err != nil {
			return err
		}
		thinkingIdx = nextBlockIdx
		nextBlockIdx++
		activeBlockIdx = thinkingIdx
		return writeSSEEvent(w, flusher, "content_block_start", map[string]any{
			"type":  "content_block_start",
			"index": thinkingIdx,
			"content_block": map[string]any{
				"type":     "thinking",
				"thinking": "",
			},
		})
	}

	openText := func() error {
		if err := ensureStarted(); err != nil {
			return err
		}
		if textIdx >= 0 && activeBlockIdx == textIdx {
			return nil
		}
		if err := closeActiveBlock(); err != nil {
			return err
		}
		textIdx = nextBlockIdx
		nextBlockIdx++
		activeBlockIdx = textIdx
		return writeSSEEvent(w, flusher, "content_block_start", map[string]any{
			"type":  "content_block_start",
			"index": textIdx,
			"content_block": map[string]any{
				"type": "text",
				"text": "",
			},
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
		if err := flushPendingTools(); err != nil {
			return err
		}

		stopReason := mapOpenAIFinishReasonToAnthropic(finishReason, hasToolUse)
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

	err := readSSEStream(upstream, func(ev sseEvent) error {
		data := strings.TrimSpace(ev.Data)
		if data == "" {
			return nil
		}
		if data == "[DONE]" {
			return emitFinish()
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
			return fmt.Errorf("upstream OpenAI Chat stream error: %s", errMsg)
		}
		if !started {
			if id := asString(chunk["id"]); id != "" {
				msgID = id
			}
			if model == "" {
				model = asString(chunk["model"])
			}
		}
		if rawUsage := chunk["usage"]; rawUsage != nil {
			u := extractOpenAIChatUsage(rawUsage)
			if u.InputTokens > 0 || u.OutputTokens > 0 || u.CacheReadTokens > 0 || u.ReasoningTokens > 0 {
				usage = u
			}
		}

		choices := asSlice(chunk["choices"])
		if len(choices) == 0 {
			return nil
		}
		choice := asMap(choices[0])
		if choice == nil {
			return nil
		}
		if fr := asString(choice["finish_reason"]); fr != "" {
			finishReason = fr
		}
		delta := asMap(choice["delta"])
		if delta == nil {
			return nil
		}

		if reasoning := extractChatReasoningText(delta); reasoning != "" {
			if err := openThinking(); err != nil {
				return err
			}
			if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": thinkingIdx,
				"delta": map[string]any{
					"type":     "thinking_delta",
					"thinking": reasoning,
				},
			}); err != nil {
				return err
			}
		}

		if text := asString(delta["content"]); text != "" {
			if err := openText(); err != nil {
				return err
			}
			if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": textIdx,
				"delta": map[string]any{
					"type": "text_delta",
					"text": text,
				},
			}); err != nil {
				return err
			}
		}

		for _, rawTC := range asSlice(delta["tool_calls"]) {
			tc := asMap(rawTC)
			if tc == nil {
				continue
			}
			hasToolUse = true
			tcIdx64, _ := asInt64(tc["index"])
			tcIdx := int(tcIdx64)
			tb, ok := toolBlocks[tcIdx]
			if !ok {
				tb = &chatStreamToolBlock{blockIndex: -1}
				toolBlocks[tcIdx] = tb
			}
			if id := asString(tc["id"]); id != "" {
				tb.id = id
			}
			var argDelta string
			if fn := asMap(tc["function"]); fn != nil {
				if name := asString(fn["name"]); name != "" {
					tb.name = name
				}
				argDelta = asString(fn["arguments"])
			}

			// 仅允许当前唯一未关闭的活跃工具块实时流式输出，避免并行工具交错增量破坏 Anthropic 顺序块语义
			if !tb.started && tb.name != "" && activeToolKey < 0 {
				if err := ensureStarted(); err != nil {
					return err
				}
				if err := closeActiveBlock(); err != nil {
					return err
				}
				if tb.id == "" {
					tb.id = nextSynthID("toolu")
				}
				tb.blockIndex = nextBlockIdx
				nextBlockIdx++
				tb.started = true
				activeBlockIdx = tb.blockIndex
				activeToolKey = tcIdx
				if err := writeSSEEvent(w, flusher, "content_block_start", map[string]any{
					"type":  "content_block_start",
					"index": tb.blockIndex,
					"content_block": map[string]any{
						"type":  "tool_use",
						"id":    tb.id,
						"name":  tb.name,
						"input": map[string]any{},
					},
				}); err != nil {
					return err
				}
				if tb.pendingArg.Len() > 0 {
					buffered := tb.pendingArg.String()
					tb.pendingArg.Reset()
					if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": tb.blockIndex,
						"delta": map[string]any{
							"type":         "input_json_delta",
							"partial_json": buffered,
						},
					}); err != nil {
						return err
					}
				}
			}

			if argDelta != "" {
				if tb.started && !tb.closed && activeToolKey == tcIdx {
					if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": tb.blockIndex,
						"delta": map[string]any{
							"type":         "input_json_delta",
							"partial_json": argDelta,
						},
					}); err != nil {
						return err
					}
				} else {
					tb.pendingArg.WriteString(argDelta)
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
			errMsg := "upstream OpenAI Chat stream terminated prematurely (missing finish_reason or [DONE])"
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
