package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenAIChatToAnthropicReq 将 OpenAI Chat Completions 请求转换为 Anthropic Messages 请求（作为跨协议中转枢纽）
func OpenAIChatToAnthropicReq(body []byte, targetModel string) ([]byte, error) {
	req, err := decodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("failed to parse OpenAI Chat request body: %w", err)
	}

	model := strings.TrimSpace(targetModel)
	if model == "" {
		model = strings.TrimSpace(asString(req["model"]))
	}

	sysParts := make([]string, 0, 2)
	messages := make([]map[string]any, 0, 8)
	appendMessage := func(role string, blocks []any) {
		if len(blocks) == 0 {
			return
		}
		if len(messages) > 0 && asString(messages[len(messages)-1]["role"]) == role {
			existing := asSlice(messages[len(messages)-1]["content"])
			messages[len(messages)-1]["content"] = append(existing, blocks...)
			return
		}
		messages = append(messages, map[string]any{
			"role":    role,
			"content": blocks,
		})
	}

	for _, rawMsg := range asSlice(req["messages"]) {
		msg := asMap(rawMsg)
		if msg == nil {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(asString(msg["role"])))
		switch role {
		case "system", "developer":
			text := extractToolResultText(msg["content"])
			if text != "" {
				if len(messages) == 0 {
					sysParts = append(sysParts, text)
				} else {
					appendMessage("user", []any{map[string]any{"type": "text", "text": text}})
				}
			}
		case "user":
			blocks := convertOpenAIChatContentToAnthropicBlocks(msg["content"])
			appendMessage("user", blocks)
		case "assistant":
			var blocks []any
			// OpenAI Chat 历史 reasoning 无 Anthropic 加密 signature，直接发 thinking 块会被 Anthropic 400 拒绝，故不注入无签名 thinking 块。
			blocks = append(blocks, convertOpenAIChatContentToAnthropicBlocks(msg["content"])...)
			for _, rawTC := range asSlice(msg["tool_calls"]) {
				tc := asMap(rawTC)
				if tc == nil {
					continue
				}
				fn := asMap(tc["function"])
				if fn == nil {
					continue
				}
				callID := asString(tc["id"])
				if callID == "" {
					callID = nextSynthID("toolu")
				}
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    callID,
					"name":  asString(fn["name"]),
					"input": parseJSONArguments(asString(fn["arguments"])),
				})
			}
			appendMessage("assistant", blocks)
		case "tool":
			callID := asString(msg["tool_call_id"])
			if callID == "" {
				callID = nextSynthID("toolu")
			}
			appendMessage("user", []any{
				map[string]any{
					"type":        "tool_result",
					"tool_use_id": callID,
					"content":     extractToolResultText(msg["content"]),
				},
			})
		}
	}

	maxTokens, ok := asInt64(req["max_completion_tokens"])
	if !ok || maxTokens <= 0 {
		maxTokens, _ = asInt64(req["max_tokens"])
	}
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	out := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"messages":   messages,
	}
	if len(sysParts) > 0 {
		out["system"] = strings.Join(sysParts, "\n\n")
	}

	tc := mapOpenAIChatToolChoiceToAnthropic(req["tool_choice"])
	forcedToolChoice := isForcedAnthropicToolChoice(tc)
	thinkingEnabled := false
	if !forcedToolChoice {
		if effort := strings.ToLower(strings.TrimSpace(asString(req["reasoning_effort"]))); effort != "" {
			var budget int64
			switch effort {
			case "minimal":
				budget = 1024
			case "low":
				budget = 2048
			case "medium":
				budget = 8192
			case "high", "xhigh", "max":
				budget = 16384
			}
			if budget > 0 {
				thinkingEnabled = true
				if maxTokens <= budget {
					maxTokens = budget + 4096
					out["max_tokens"] = maxTokens
				}
				out["thinking"] = map[string]any{
					"type":          "enabled",
					"budget_tokens": budget,
				}
			}
		}
	}

	if !thinkingEnabled {
		if v, ok := req["temperature"]; ok && v != nil {
			out["temperature"] = v
		}
		if v, ok := req["top_p"]; ok && v != nil {
			out["top_p"] = v
		}
	}
	if stop := req["stop"]; stop != nil {
		switch s := stop.(type) {
		case string:
			if s != "" {
				out["stop_sequences"] = []string{s}
			}
		case []any:
			if len(s) > 0 {
				out["stop_sequences"] = s
			}
		}
	}
	if asBool(req["stream"]) {
		out["stream"] = true
	}

	if tools := asSlice(req["tools"]); len(tools) > 0 {
		anthTools := make([]any, 0, len(tools))
		for _, rawTool := range tools {
			t := asMap(rawTool)
			if t == nil {
				continue
			}
			fn := asMap(t["function"])
			if fn == nil {
				continue
			}
			name := asString(fn["name"])
			if name == "" {
				continue
			}
			schema := asMap(fn["parameters"])
			if len(schema) == 0 {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			item := map[string]any{
				"name":         name,
				"input_schema": schema,
			}
			if desc := asString(fn["description"]); desc != "" {
				item["description"] = desc
			}
			anthTools = append(anthTools, item)
		}
		if len(anthTools) > 0 {
			out["tools"] = anthTools
		}
	}

	if tc != nil {
		out["tool_choice"] = tc
	}

	return json.Marshal(out)
}

func convertOpenAIChatContentToAnthropicBlocks(content any) []any {
	if s, ok := content.(string); ok {
		if s == "" {
			return nil
		}
		return []any{map[string]any{"type": "text", "text": s}}
	}
	parts := asSlice(content)
	if len(parts) == 0 {
		return nil
	}
	blocks := make([]any, 0, len(parts))
	for _, rawPart := range parts {
		part := asMap(rawPart)
		if part == nil {
			continue
		}
		switch asString(part["type"]) {
		case "text":
			if t := asString(part["text"]); t != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": t})
			}
		case "image_url":
			img := asMap(part["image_url"])
			u := asString(part["url"])
			if img != nil && u == "" {
				u = asString(img["url"])
			}
			if strings.HasPrefix(u, "data:") {
				if comma := strings.Index(u, ","); comma > 5 {
					meta := u[5:comma]
					mediaType := strings.TrimSuffix(meta, ";base64")
					if mediaType == "" {
						mediaType = "image/png"
					}
					blocks = append(blocks, map[string]any{
						"type": "image",
						"source": map[string]any{
							"type":       "base64",
							"media_type": mediaType,
							"data":       u[comma+1:],
						},
					})
				}
			} else if u != "" {
				blocks = append(blocks, map[string]any{
					"type": "image",
					"source": map[string]any{
						"type": "url",
						"url":  u,
					},
				})
			}
		}
	}
	return blocks
}

func mapOpenAIChatToolChoiceToAnthropic(raw any) any {
	if raw == nil {
		return nil
	}
	if s, ok := raw.(string); ok {
		switch s {
		case "auto":
			return map[string]any{"type": "auto"}
		case "required":
			return map[string]any{"type": "any"}
		case "none":
			return map[string]any{"type": "none"}
		}
		return nil
	}
	if m := asMap(raw); m != nil {
		if fn := asMap(m["function"]); fn != nil {
			if name := asString(fn["name"]); name != "" {
				return map[string]any{"type": "tool", "name": name}
			}
		}
		if name := asString(m["name"]); name != "" {
			return map[string]any{"type": "tool", "name": name}
		}
	}
	return nil
}

// mapAnthropicStopReasonToOpenAI 将 Anthropic stop_reason 映射为 OpenAI Chat finish_reason
func mapAnthropicStopReasonToOpenAI(stopReason string, hasToolUse bool) string {
	switch stopReason {
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "length"
	case "refusal":
		return "content_filter"
	default:
		if hasToolUse {
			return "tool_calls"
		}
		return "stop"
	}
}

// AnthropicToOpenAIChatResp 将 Anthropic 非流式响应转换为 OpenAI Chat Completions 响应
func AnthropicToOpenAIChatResp(body []byte, reqModel string) ([]byte, Usage, error) {
	resp, err := decodeJSONMap(body)
	if err != nil {
		return nil, Usage{}, fmt.Errorf("failed to parse Anthropic response: %w", err)
	}
	usage := extractAnthropicUsage(resp["usage"])
	chatID := asString(resp["id"])
	if chatID == "" {
		chatID = nextSynthID("chatcmpl")
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = asString(resp["model"])
	}

	var texts []string
	var thinkings []string
	var toolCalls []any

	for _, rawBlock := range asSlice(resp["content"]) {
		block := asMap(rawBlock)
		if block == nil {
			continue
		}
		switch asString(block["type"]) {
		case "thinking":
			if t := asString(block["thinking"]); t != "" {
				thinkings = append(thinkings, t)
			}
		case "text":
			if t := asString(block["text"]); t != "" {
				texts = append(texts, t)
			}
		case "tool_use":
			callID := asString(block["id"])
			if callID == "" {
				callID = nextSynthID("call")
			}
			toolCalls = append(toolCalls, map[string]any{
				"id":   callID,
				"type": "function",
				"function": map[string]any{
					"name":      asString(block["name"]),
					"arguments": marshalArgumentsJSON(block["input"]),
				},
			})
		}
	}

	msg := map[string]any{
		"role": "assistant",
	}
	if len(texts) > 0 {
		msg["content"] = strings.Join(texts, "")
	} else if len(toolCalls) > 0 {
		msg["content"] = nil
	} else {
		msg["content"] = ""
	}
	if len(thinkings) > 0 {
		msg["reasoning_content"] = strings.Join(thinkings, "\n")
	}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
	}

	finishReason := mapAnthropicStopReasonToOpenAI(asString(resp["stop_reason"]), len(toolCalls) > 0)
	out := map[string]any{
		"id":      chatID,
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
		"usage": map[string]any{
			"prompt_tokens":     usage.InputTokens,
			"completion_tokens": usage.OutputTokens,
			"total_tokens":      usage.InputTokens + usage.OutputTokens,
		},
	}
	encoded, merr := json.Marshal(out)
	if merr != nil {
		return nil, usage, merr
	}
	return encoded, usage, nil
}

// StreamAnthropicToOpenAIChat 将 Anthropic Messages SSE 流实时转换为 OpenAI Chat Completions SSE 流
func StreamAnthropicToOpenAIChat(upstream io.Reader, w http.ResponseWriter, flusher http.Flusher, reqModel string) (Usage, error) {
	var usage Usage
	chatID := nextSynthID("chatcmpl")
	model := strings.TrimSpace(reqModel)
	created := time.Now().Unix()
	sentRole := false
	finished := false
	stopReason := ""
	hasToolUse := false
	nextToolIdx := 0

	type anthToolMap struct {
		toolIdx int
	}
	toolByBlock := map[int]*anthToolMap{}

	writeChunk := func(delta map[string]any, finish any, u map[string]any) error {
		chunk := map[string]any{
			"id":      chatID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []any{
				map[string]any{
					"index":         0,
					"delta":         delta,
					"finish_reason": finish,
				},
			},
		}
		if u != nil {
			chunk["usage"] = u
		}
		return writeSSEDataOnly(w, flusher, chunk)
	}

	ensureRole := func() error {
		if sentRole {
			return nil
		}
		sentRole = true
		return writeChunk(map[string]any{"role": "assistant", "content": ""}, nil, nil)
	}

	emitFinish := func() error {
		if finished {
			return nil
		}
		finished = true
		if err := ensureRole(); err != nil {
			return err
		}
		fr := mapAnthropicStopReasonToOpenAI(stopReason, hasToolUse)
		u := map[string]any{
			"prompt_tokens":     usage.InputTokens,
			"completion_tokens": usage.OutputTokens,
			"total_tokens":      usage.InputTokens + usage.OutputTokens,
		}
		if err := writeChunk(map[string]any{}, fr, u); err != nil {
			return err
		}
		if _, err := io.WriteString(w, "data: [DONE]\n\n"); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}

	mergeUsage := func(raw any) {
		u := asMap(raw)
		if u == nil {
			return
		}
		baseIn := usage.InputTokens - usage.CacheReadTokens - usage.CacheWriteTokens
		if baseIn < 0 {
			baseIn = 0
		}
		hasInputOrCache := false
		if v, ok := asInt64(u["cache_read_input_tokens"]); ok && v >= 0 {
			usage.CacheReadTokens = v
			hasInputOrCache = true
		}
		if v, ok := asInt64(u["cache_creation_input_tokens"]); ok && v >= 0 {
			usage.CacheWriteTokens = v
			hasInputOrCache = true
		}
		if v, ok := asInt64(u["input_tokens"]); ok && v >= 0 {
			baseIn = v
			hasInputOrCache = true
		}
		if hasInputOrCache {
			usage.InputTokens = baseIn + usage.CacheReadTokens + usage.CacheWriteTokens
		}
		if v, ok := asInt64(u["output_tokens"]); ok && v > 0 {
			usage.OutputTokens = v
		}
	}

	err := readSSEStream(upstream, func(ev sseEvent) error {
		data := strings.TrimSpace(ev.Data)
		if data == "" || data == "[DONE]" {
			return nil
		}
		payload, err := decodeJSONMap([]byte(data))
		if err != nil {
			return nil
		}
		evType := asString(payload["type"])
		if evType == "" {
			evType = ev.Event
		}

		switch evType {
		case "error":
			finished = true
			errMsg := extractStreamErrorMessage(payload)
			_ = writeSSEDataOnly(w, flusher, map[string]any{
				"error": map[string]any{"type": "upstream_error", "message": errMsg},
			})
			return fmt.Errorf("upstream stream error: %s", errMsg)

		case "message_start":
			if msg := asMap(payload["message"]); msg != nil {
				if id := asString(msg["id"]); id != "" {
					chatID = id
				}
				if model == "" {
					model = asString(msg["model"])
				}
				mergeUsage(msg["usage"])
			}
			return ensureRole()

		case "content_block_start":
			if err := ensureRole(); err != nil {
				return err
			}
			idx64, _ := asInt64(payload["index"])
			idx := int(idx64)
			cb := asMap(payload["content_block"])
			if cb == nil {
				return nil
			}
			switch asString(cb["type"]) {
			case "tool_use":
				hasToolUse = true
				tIdx := nextToolIdx
				nextToolIdx++
				toolByBlock[idx] = &anthToolMap{toolIdx: tIdx}
				callID := asString(cb["id"])
				if callID == "" {
					callID = nextSynthID("call")
				}
				initArgs := ""
				if m := asMap(cb["input"]); len(m) > 0 {
					initArgs = marshalArgumentsJSON(m)
				}
				return writeChunk(map[string]any{
					"tool_calls": []any{
						map[string]any{
							"index": tIdx,
							"id":    callID,
							"type":  "function",
							"function": map[string]any{
								"name":      asString(cb["name"]),
								"arguments": initArgs,
							},
						},
					},
				}, nil, nil)
			case "text":
				if t := asString(cb["text"]); t != "" {
					return writeChunk(map[string]any{"content": t}, nil, nil)
				}
			case "thinking":
				if t := asString(cb["thinking"]); t != "" {
					return writeChunk(map[string]any{"reasoning_content": t}, nil, nil)
				}
			}

		case "content_block_delta":
			if err := ensureRole(); err != nil {
				return err
			}
			idx64, _ := asInt64(payload["index"])
			idx := int(idx64)
			delta := asMap(payload["delta"])
			if delta == nil {
				return nil
			}
			switch asString(delta["type"]) {
			case "text_delta":
				if t := asString(delta["text"]); t != "" {
					return writeChunk(map[string]any{"content": t}, nil, nil)
				}
			case "thinking_delta":
				if t := asString(delta["thinking"]); t != "" {
					return writeChunk(map[string]any{"reasoning_content": t}, nil, nil)
				}
			case "input_json_delta":
				if tm := toolByBlock[idx]; tm != nil {
					if pj := asString(delta["partial_json"]); pj != "" {
						return writeChunk(map[string]any{
							"tool_calls": []any{
								map[string]any{
									"index": tm.toolIdx,
									"function": map[string]any{
										"arguments": pj,
									},
								},
							},
						}, nil, nil)
					}
				}
			}

		case "message_delta":
			if d := asMap(payload["delta"]); d != nil {
				if sr := asString(d["stop_reason"]); sr != "" {
					stopReason = sr
				}
			}
			mergeUsage(payload["usage"])

		case "message_stop":
			return emitFinish()
		}
		return nil
	})
	if err != nil {
		return usage, err
	}
	if !finished {
		errMsg := "upstream Anthropic stream terminated prematurely (missing message_stop)"
		_ = writeSSEDataOnly(w, flusher, map[string]any{
			"error": map[string]any{"type": "incomplete_stream", "message": errMsg},
		})
		return usage, fmt.Errorf("%s", errMsg)
	}
	return usage, nil
}

// GeminiToAnthropicReq 将 Google Gemini generateContent 请求转换为 Anthropic Messages 请求（供跨协议中转）
func GeminiToAnthropicReq(body []byte, pathModel string, isStream bool) ([]byte, error) {
	req, err := decodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Gemini request body: %w", err)
	}

	model := strings.TrimPrefix(strings.TrimSpace(pathModel), "models/")
	if model == "" {
		model = strings.TrimSpace(asString(req["model"]))
	}

	var sysParts []string
	if sysInst := asMap(req["systemInstruction"]); sysInst != nil {
		for _, rawP := range asSlice(sysInst["parts"]) {
			if pm := asMap(rawP); pm != nil {
				if t := asString(pm["text"]); t != "" {
					sysParts = append(sysParts, t)
				}
			}
		}
	}
	if sysInst := asMap(req["system_instruction"]); sysInst != nil {
		for _, rawP := range asSlice(sysInst["parts"]) {
			if pm := asMap(rawP); pm != nil {
				if t := asString(pm["text"]); t != "" {
					sysParts = append(sysParts, t)
				}
			}
		}
	}

	messages := make([]map[string]any, 0, 8)
	appendMessage := func(role string, blocks []any) {
		if len(blocks) == 0 {
			return
		}
		if len(messages) > 0 && asString(messages[len(messages)-1]["role"]) == role {
			existing := asSlice(messages[len(messages)-1]["content"])
			messages[len(messages)-1]["content"] = append(existing, blocks...)
			return
		}
		messages = append(messages, map[string]any{
			"role":    role,
			"content": blocks,
		})
	}

	// 追踪未提供 id 的 functionCall 顺序，以便与后续 functionResponse 按函数名配对
	pendingCallIDsByName := map[string][]string{}

	for _, rawContent := range asSlice(req["contents"]) {
		cObj := asMap(rawContent)
		if cObj == nil {
			continue
		}
		role := "user"
		if strings.EqualFold(asString(cObj["role"]), "model") {
			role = "assistant"
		}
		var blocks []any
		for _, rawPart := range asSlice(cObj["parts"]) {
			part := asMap(rawPart)
			if part == nil {
				continue
			}
			if asBool(part["thought"]) {
				// Anthropic Messages API 要求请求历史中的 thinking 块必须带有效签名；无签名或 Gemini 思考块若无签名直接跳过避免 400。
				sig := partThoughtSignature(part)
				if sig != "" {
					if t := asString(part["text"]); t != "" {
						blocks = append(blocks, map[string]any{"type": "thinking", "thinking": t, "signature": sig})
					} else if len(blocks) > 0 {
						if prev := asMap(blocks[len(blocks)-1]); prev != nil && asString(prev["type"]) == "thinking" && asString(prev["signature"]) == "" {
							prev["signature"] = sig
						}
					}
				}
				continue
			}
			if t := asString(part["text"]); t != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": t})
				continue
			}
			if inline := asMap(part["inlineData"]); inline != nil {
				if data := asString(inline["data"]); data != "" {
					mt := asString(inline["mimeType"])
					if mt == "" {
						mt = "image/png"
					}
					blocks = append(blocks, map[string]any{
						"type": "image",
						"source": map[string]any{
							"type":       "base64",
							"media_type": mt,
							"data":       data,
						},
					})
				}
				continue
			}
			if fd := asMap(part["fileData"]); fd != nil {
				if u := asString(fd["fileUri"]); u != "" {
					mt := asString(fd["mimeType"])
					if mt == "" {
						mt = "image/png"
					}
					blocks = append(blocks, map[string]any{
						"type": "image",
						"source": map[string]any{
							"type":       "url",
							"media_type": mt,
							"url":        u,
						},
					})
				}
				continue
			}
			if fc := asMap(part["functionCall"]); fc != nil {
				name := asString(fc["name"])
				callID := asString(fc["id"])
				if callID == "" {
					callID = nextSynthID("toolu_gem")
				}
				pendingCallIDsByName[name] = append(pendingCallIDsByName[name], callID)
				blk := map[string]any{
					"type":  "tool_use",
					"id":    callID,
					"name":  name,
					"input": asMapOrEmpty(fc["args"]),
				}
				if sig := partThoughtSignature(part); sig != "" {
					blk["thought_signature"] = sig
					rememberGeminiThoughtSignature(callID, name, asMapOrEmpty(fc["args"]), sig)
				}
				blocks = append(blocks, blk)
				continue
			}
			if fr := asMap(part["functionResponse"]); fr != nil {
				name := asString(fr["name"])
				callID := asString(fr["id"])
				if callID == "" && len(pendingCallIDsByName[name]) > 0 {
					callID = pendingCallIDsByName[name][0]
					pendingCallIDsByName[name] = pendingCallIDsByName[name][1:]
				}
				if callID == "" {
					callID = nextSynthID("toolu_gem")
				}
				respText := ""
				if respMap := asMap(fr["response"]); respMap != nil {
					if r := asString(respMap["result"]); r != "" {
						respText = r
					} else if e := asString(respMap["error"]); e != "" {
						respText = e
					} else if raw, merr := json.Marshal(respMap); merr == nil {
						respText = string(raw)
					}
				} else {
					respText = extractToolResultText(fr["response"])
				}
				blocks = append(blocks, map[string]any{
					"type":        "tool_result",
					"tool_use_id": callID,
					"content":     respText,
				})
			}
		}
		appendMessage(role, blocks)
	}

	maxTokens := int64(4096)
	out := map[string]any{
		"model":    model,
		"messages": messages,
	}
	if len(sysParts) > 0 {
		out["system"] = strings.Join(sysParts, "\n\n")
	}

	var anthToolChoice map[string]any
	var allowedToolSet map[string]struct{}
	if toolCfg := asMap(req["toolConfig"]); toolCfg != nil {
		if fcc := asMap(toolCfg["functionCallingConfig"]); fcc != nil {
			allowed := asSlice(fcc["allowedFunctionNames"])
			if len(allowed) > 0 {
				allowedToolSet = make(map[string]struct{}, len(allowed))
				for _, rawName := range allowed {
					if name := strings.TrimSpace(asString(rawName)); name != "" {
						allowedToolSet[name] = struct{}{}
					}
				}
			}
			switch strings.ToUpper(asString(fcc["mode"])) {
			case "AUTO", "VALIDATED":
				// Gemini VALIDATED 模式允许自然语言回答或受白名单约束的函数调用，不强制调用工具也不关闭 thinking
				anthToolChoice = map[string]any{"type": "auto"}
			case "NONE":
				anthToolChoice = map[string]any{"type": "none"}
			case "ANY":
				if len(allowedToolSet) == 1 {
					for name := range allowedToolSet {
						anthToolChoice = map[string]any{"type": "tool", "name": name}
					}
				} else {
					anthToolChoice = map[string]any{"type": "any"}
				}
			}
		}
	}

	thinkingEnabled := false
	if genCfg := asMap(req["generationConfig"]); genCfg != nil {
		if m, ok := asInt64(genCfg["maxOutputTokens"]); ok && m > 0 {
			maxTokens = m
		}
		if !isForcedAnthropicToolChoice(anthToolChoice) {
			if tc := asMap(genCfg["thinkingConfig"]); tc != nil {
				budget, _ := asInt64(tc["thinkingBudget"])
				level := strings.ToLower(strings.TrimSpace(asString(tc["thinkingLevel"])))
				if budget == 0 && level != "" {
					switch level {
					case "minimal":
						budget = 1024
					case "low":
						budget = 2048
					case "medium":
						budget = 8192
					case "high", "xhigh", "max":
						budget = 16384
					}
				}
				if budget > 0 {
					thinkingEnabled = true
					if maxTokens <= budget {
						maxTokens = budget + 4096
					}
					out["thinking"] = map[string]any{
						"type":          "enabled",
						"budget_tokens": budget,
					}
				}
			}
		}
		if !thinkingEnabled {
			if v, ok := genCfg["temperature"]; ok && v != nil {
				out["temperature"] = v
			}
			if v, ok := genCfg["topP"]; ok && v != nil {
				out["top_p"] = v
			}
			if v, ok := genCfg["topK"]; ok && v != nil {
				out["top_k"] = v
			}
		}
		if v, ok := genCfg["stopSequences"]; ok && v != nil {
			out["stop_sequences"] = v
		}
	}
	out["max_tokens"] = maxTokens
	if isStream {
		out["stream"] = true
	}

	if tools := asSlice(req["tools"]); len(tools) > 0 {
		var anthTools []any
		for _, rawT := range tools {
			tm := asMap(rawT)
			if tm == nil {
				continue
			}
			for _, rawDecl := range asSlice(tm["functionDeclarations"]) {
				decl := asMap(rawDecl)
				if decl == nil {
					continue
				}
				name := asString(decl["name"])
				if name == "" {
					continue
				}
				// 遵守 Gemini allowedFunctionNames 白名单：存在多工具白名单时仅暴露被允许的工具，严禁扩大模型工具调用权限。
				if len(allowedToolSet) > 0 {
					if _, ok := allowedToolSet[name]; !ok {
						continue
					}
				}
				schema := asMap(decl["parametersJsonSchema"])
				if len(schema) == 0 {
					schema = asMap(decl["parameters_json_schema"])
				}
				if len(schema) == 0 {
					schema = normalizeGeminiSchemaToJSONSchema(asMap(decl["parameters"]))
				}
				if len(schema) == 0 {
					schema = map[string]any{"type": "object", "properties": map[string]any{}}
				}
				item := map[string]any{
					"name":         name,
					"input_schema": schema,
				}
				if desc := asString(decl["description"]); desc != "" {
					item["description"] = desc
				}
				anthTools = append(anthTools, item)
			}
		}
		if len(anthTools) > 0 {
			out["tools"] = anthTools
		}
	}

	if anthToolChoice != nil {
		out["tool_choice"] = anthToolChoice
	}

	return json.Marshal(out)
}

func mapAnthropicStopReasonToGemini(stopReason string) string {
	switch stopReason {
	case "max_tokens":
		return "MAX_TOKENS"
	case "refusal":
		return "SAFETY"
	default:
		return "STOP"
	}
}

func buildGeminiUsageMap(u Usage) map[string]any {
	candidatesTokens := u.OutputTokens - u.ReasoningTokens
	if candidatesTokens < 0 {
		candidatesTokens = 0
	}
	out := map[string]any{
		"promptTokenCount":     u.InputTokens,
		"candidatesTokenCount": candidatesTokens,
		"totalTokenCount":      u.InputTokens + u.OutputTokens,
	}
	if u.CacheReadTokens > 0 {
		out["cachedContentTokenCount"] = u.CacheReadTokens
	}
	if u.ReasoningTokens > 0 {
		out["thoughtsTokenCount"] = u.ReasoningTokens
	}
	return out
}

// AnthropicToGeminiResp 将 Anthropic 非流式响应转换为 Google Gemini generateContent 响应
func AnthropicToGeminiResp(body []byte, reqModel string) ([]byte, Usage, error) {
	resp, err := decodeJSONMap(body)
	if err != nil {
		return nil, Usage{}, fmt.Errorf("failed to parse Anthropic response: %w", err)
	}
	usage := extractAnthropicUsage(resp["usage"])
	respID := asString(resp["id"])
	if respID == "" {
		respID = nextSynthID("gem")
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = asString(resp["model"])
	}

	parts := make([]any, 0, 4)
	for _, rawBlock := range asSlice(resp["content"]) {
		block := asMap(rawBlock)
		if block == nil {
			continue
		}
		switch asString(block["type"]) {
		case "thinking":
			if t := asString(block["thinking"]); t != "" {
				p := map[string]any{"thought": true, "text": t}
				if sig := asString(block["signature"]); sig != "" {
					p["thoughtSignature"] = sig
				}
				parts = append(parts, p)
			}
		case "text":
			if t := asString(block["text"]); t != "" {
				parts = append(parts, map[string]any{"text": t})
			}
		case "tool_use":
			fc := map[string]any{
				"name": asString(block["name"]),
				"args": asMapOrEmpty(block["input"]),
			}
			if id := asString(block["id"]); id != "" {
				fc["id"] = id
			}
			parts = append(parts, map[string]any{"functionCall": fc})
		}
	}

	out := map[string]any{
		"responseId":   respID,
		"modelVersion": model,
		"candidates": []any{
			map[string]any{
				"index": 0,
				"content": map[string]any{
					"role":  "model",
					"parts": parts,
				},
				"finishReason": mapAnthropicStopReasonToGemini(asString(resp["stop_reason"])),
			},
		},
		"usageMetadata": buildGeminiUsageMap(usage),
	}
	encoded, merr := json.Marshal(out)
	if merr != nil {
		return nil, usage, merr
	}
	return encoded, usage, nil
}

// StreamAnthropicToGemini 将 Anthropic Messages SSE 流实时转换为 Gemini SSE 流
func StreamAnthropicToGemini(upstream io.Reader, w http.ResponseWriter, flusher http.Flusher, reqModel string) (Usage, error) {
	var usage Usage
	respID := nextSynthID("gem")
	model := strings.TrimSpace(reqModel)
	stopReason := ""
	finished := false

	type gemToolBuf struct {
		callID string
		name   string
		args   strings.Builder
	}
	tools := map[int]*gemToolBuf{}

	emitGeminiChunk := func(parts []any, finishReason string, includeUsage bool) error {
		cand := map[string]any{
			"index": 0,
			"content": map[string]any{
				"role":  "model",
				"parts": parts,
			},
		}
		if finishReason != "" {
			cand["finishReason"] = finishReason
		}
		chunk := map[string]any{
			"responseId":   respID,
			"modelVersion": model,
			"candidates":   []any{cand},
		}
		if includeUsage {
			chunk["usageMetadata"] = buildGeminiUsageMap(usage)
		}
		return writeSSEDataOnly(w, flusher, chunk)
	}

	emitFinish := func() error {
		if finished {
			return nil
		}
		finished = true
		return emitGeminiChunk([]any{}, mapAnthropicStopReasonToGemini(stopReason), true)
	}

	mergeUsage := func(raw any) {
		u := asMap(raw)
		if u == nil {
			return
		}
		baseIn := usage.InputTokens - usage.CacheReadTokens - usage.CacheWriteTokens
		if baseIn < 0 {
			baseIn = 0
		}
		hasInputOrCache := false
		if v, ok := asInt64(u["cache_read_input_tokens"]); ok && v >= 0 {
			usage.CacheReadTokens = v
			hasInputOrCache = true
		}
		if v, ok := asInt64(u["cache_creation_input_tokens"]); ok && v >= 0 {
			usage.CacheWriteTokens = v
			hasInputOrCache = true
		}
		if v, ok := asInt64(u["input_tokens"]); ok && v >= 0 {
			baseIn = v
			hasInputOrCache = true
		}
		if hasInputOrCache {
			usage.InputTokens = baseIn + usage.CacheReadTokens + usage.CacheWriteTokens
		}
		if v, ok := asInt64(u["output_tokens"]); ok && v > 0 {
			usage.OutputTokens = v
		}
	}

	err := readSSEStream(upstream, func(ev sseEvent) error {
		data := strings.TrimSpace(ev.Data)
		if data == "" || data == "[DONE]" {
			return nil
		}
		payload, err := decodeJSONMap([]byte(data))
		if err != nil {
			return nil
		}
		evType := asString(payload["type"])
		if evType == "" {
			evType = ev.Event
		}

		switch evType {
		case "error":
			finished = true
			errMsg := extractStreamErrorMessage(payload)
			_ = writeSSEDataOnly(w, flusher, map[string]any{
				"error": map[string]any{"code": 502, "message": errMsg, "status": "INTERNAL"},
			})
			return fmt.Errorf("upstream stream error: %s", errMsg)

		case "message_start":
			if msg := asMap(payload["message"]); msg != nil {
				if id := asString(msg["id"]); id != "" {
					respID = id
				}
				if model == "" {
					model = asString(msg["model"])
				}
				mergeUsage(msg["usage"])
			}

		case "content_block_start":
			idx64, _ := asInt64(payload["index"])
			idx := int(idx64)
			cb := asMap(payload["content_block"])
			if cb == nil {
				return nil
			}
			switch asString(cb["type"]) {
			case "tool_use":
				tb := &gemToolBuf{
					callID: asString(cb["id"]),
					name:   asString(cb["name"]),
				}
				if m := asMap(cb["input"]); len(m) > 0 {
					tb.args.WriteString(marshalArgumentsJSON(m))
				}
				tools[idx] = tb
			case "text":
				if t := asString(cb["text"]); t != "" {
					return emitGeminiChunk([]any{map[string]any{"text": t}}, "", false)
				}
			case "thinking":
				if t := asString(cb["thinking"]); t != "" {
					return emitGeminiChunk([]any{map[string]any{"thought": true, "text": t}}, "", false)
				}
			}

		case "content_block_delta":
			idx64, _ := asInt64(payload["index"])
			idx := int(idx64)
			delta := asMap(payload["delta"])
			if delta == nil {
				return nil
			}
			switch asString(delta["type"]) {
			case "text_delta":
				if t := asString(delta["text"]); t != "" {
					return emitGeminiChunk([]any{map[string]any{"text": t}}, "", false)
				}
			case "thinking_delta":
				if t := asString(delta["thinking"]); t != "" {
					return emitGeminiChunk([]any{map[string]any{"thought": true, "text": t}}, "", false)
				}
			case "signature_delta":
				if sig := asString(delta["signature"]); sig != "" {
					return emitGeminiChunk([]any{map[string]any{"thought": true, "thoughtSignature": sig}}, "", false)
				}
			case "input_json_delta":
				if tb := tools[idx]; tb != nil {
					tb.args.WriteString(asString(delta["partial_json"]))
				}
			}

		case "content_block_stop":
			idx64, _ := asInt64(payload["index"])
			idx := int(idx64)
			if tb := tools[idx]; tb != nil {
				delete(tools, idx)
				fc := map[string]any{
					"name": tb.name,
					"args": parseJSONArguments(tb.args.String()),
				}
				if tb.callID != "" {
					fc["id"] = tb.callID
				}
				return emitGeminiChunk([]any{map[string]any{"functionCall": fc}}, "", false)
			}

		case "message_delta":
			if d := asMap(payload["delta"]); d != nil {
				if sr := asString(d["stop_reason"]); sr != "" {
					stopReason = sr
				}
			}
			mergeUsage(payload["usage"])

		case "message_stop":
			return emitFinish()
		}
		return nil
	})
	if err != nil {
		return usage, err
	}
	if !finished {
		errMsg := "upstream Anthropic stream terminated prematurely (missing message_stop)"
		_ = writeSSEDataOnly(w, flusher, map[string]any{
			"error": map[string]any{"code": 502, "message": errMsg, "status": "INTERNAL"},
		})
		return usage, fmt.Errorf("%s", errMsg)
	}
	return usage, nil
}

// normalizeGeminiSchemaToJSONSchema 将 Gemini OpenAPI 风格大写类型（OBJECT/STRING/ARRAY 等）递归归一化为标准 JSON Schema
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
			if props := asMap(v); props != nil {
				normProps := make(map[string]any, len(props))
				for pk, pv := range props {
					if pm := asMap(pv); pm != nil {
						normProps[pk] = normalizeGeminiSchemaToJSONSchema(pm)
					} else {
						normProps[pk] = pv
					}
				}
				out[k] = normProps
			}
		case "items":
			if im := asMap(v); im != nil {
				out[k] = normalizeGeminiSchemaToJSONSchema(im)
			} else {
				out[k] = v
			}
		case "anyOf", "oneOf", "allOf":
			if list := asSlice(v); len(list) > 0 {
				normList := make([]any, 0, len(list))
				for _, elem := range list {
					if em := asMap(elem); em != nil {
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

// writeSSEDataOnly 写入不带 event: 行的标准 data-only SSE 帧（用于 OpenAI Chat 与 Gemini 流式协议）
func writeSSEDataOnly(w http.ResponseWriter, flusher http.Flusher, payload any) error {
	if rewriter, ok := w.(interface{ rewriteToolCalls(any) error }); ok {
		if err := rewriter.rewriteToolCalls(payload); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
		return err
	}
	if flusher != nil {
		flusher.Flush()
	}
	return nil
}

// extractStreamErrorMessage 从 Anthropic / OpenAI / Responses / Gemini 错误事件体中提取可读错误信息
func extractStreamErrorMessage(payload map[string]any) string {
	if errObj := asMap(payload["error"]); errObj != nil {
		if m := asString(errObj["message"]); m != "" {
			if t := firstNonEmptyStr(asString(errObj["type"]), asString(errObj["code"])); t != "" {
				return t + ": " + m
			}
			return m
		}
	}
	if respObj := asMap(payload["response"]); respObj != nil {
		if errObj := asMap(respObj["error"]); errObj != nil {
			if m := asString(errObj["message"]); m != "" {
				if c := asString(errObj["code"]); c != "" {
					return c + ": " + m
				}
				return m
			}
		}
	}
	if m := asString(payload["message"]); m != "" {
		return m
	}
	return "upstream stream failed"
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
