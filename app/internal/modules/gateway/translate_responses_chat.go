package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// buildCustomToolFunctionSchema 将 Codex/Responses 的 type="custom" 自由格式工具映射为兼容 Function Tool 参数结构
func buildCustomToolFunctionSchema(t map[string]any) (name, desc string, schema map[string]any) {
	name = strings.TrimSpace(asString(t["name"]))
	desc = strings.TrimSpace(asString(t["description"]))
	if fmtObj := asMap(t["format"]); fmtObj != nil {
		if def := strings.TrimSpace(asString(fmtObj["definition"])); def != "" {
			if desc != "" {
				desc += "\n\nFormat grammar:\n" + def
			} else {
				desc = "Format grammar:\n" + def
			}
		}
	}
	schema = map[string]any{
		"type": "object",
		"properties": map[string]any{
			"input": map[string]any{
				"type":        "string",
				"description": "Raw text input for the custom tool.",
			},
		},
		"required": []string{"input"},
	}
	return name, desc, schema
}

// extractCustomToolNames 从原始 Responses 请求体中收集所有 type="custom" 的工具名，供响应回译为 custom_tool_call
func extractCustomToolNames(body []byte) map[string]bool {
	if len(body) == 0 || !bytes.Contains(body, []byte("custom")) {
		return nil
	}
	var doc struct {
		Tools []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &doc); err != nil || len(doc.Tools) == 0 {
		return nil
	}
	var out map[string]bool
	for _, t := range doc.Tools {
		if t.Type == "custom" {
			if name := strings.TrimSpace(t.Name); name != "" {
				if out == nil {
					out = map[string]bool{}
				}
				out[name] = true
			}
		}
	}
	return out
}

// unwrapCustomToolInput 将 {"input":"..."} 解包为 custom_tool_call 所需的原始文本 input
func unwrapCustomToolInput(rawArgs any) string {
	switch v := rawArgs.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "{") {
			if m, err := decodeJSONMap([]byte(trimmed)); err == nil {
				if inp, ok := m["input"].(string); ok {
					return inp
				}
			}
		}
		return v
	case map[string]any:
		if inp, ok := v["input"].(string); ok {
			return inp
		}
		return marshalArgumentsJSON(v)
	default:
		return marshalArgumentsJSON(v)
	}
}

// ResponsesToOpenAIChatReq 将 OpenAI/Grok Responses 请求转换为 OpenAI Chat Completions 请求
func ResponsesToOpenAIChatReq(body []byte, targetModel string) ([]byte, error) {
	req, err := decodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Responses request body: %w", err)
	}

	model := strings.TrimSpace(targetModel)
	if model == "" {
		model = strings.TrimSpace(asString(req["model"]))
	}

	messages := make([]any, 0, 8)
	if inst := strings.TrimSpace(asString(req["instructions"])); inst != "" {
		messages = append(messages, map[string]any{
			"role":    "system",
			"content": inst,
		})
	}

	switch inp := req["input"].(type) {
	case string:
		if inp != "" {
			messages = append(messages, map[string]any{"role": "user", "content": inp})
		}
	case []any:
		for _, rawItem := range inp {
			item := asMap(rawItem)
			if item == nil {
				continue
			}
			itemType := asString(item["type"])
			if itemType == "" && asString(item["role"]) != "" {
				itemType = "message"
			}
			switch itemType {
			case "message":
				role := normalizeResponsesRoleForChat(asString(item["role"]))
				content := convertResponsesMessageContentToChat(item["content"])
				messages = append(messages, map[string]any{
					"role":    role,
					"content": content,
				})

			case "function_call", "custom_tool_call":
				callID := asString(item["call_id"])
				if callID == "" {
					callID = asString(item["id"])
				}
				if callID == "" {
					callID = nextSynthID("call")
				}
				argsJSON := marshalArgumentsJSON(item["arguments"])
				if itemType == "custom_tool_call" {
					argsJSON = marshalArgumentsJSON(map[string]any{"input": asString(item["input"])})
				}
				tc := map[string]any{
					"id":   callID,
					"type": "function",
					"function": map[string]any{
						"name":      asString(item["name"]),
						"arguments": argsJSON,
					},
				}
				if len(messages) > 0 {
					if prev, ok := messages[len(messages)-1].(map[string]any); ok && asString(prev["role"]) == "assistant" {
						tcs := asSlice(prev["tool_calls"])
						prev["tool_calls"] = append(tcs, tc)
						continue
					}
				}
				messages = append(messages, map[string]any{
					"role":       "assistant",
					"content":    nil,
					"tool_calls": []any{tc},
				})
			case "function_call_output", "custom_tool_call_output":
				messages = append(messages, map[string]any{
					"role":         "tool",
					"tool_call_id": asString(item["call_id"]),
					"content":      extractToolResultText(item["output"]),
				})
			}
		}
	}

	out := map[string]any{
		"model":    model,
		"messages": messages,
	}

	if maxOut, ok := asInt64(req["max_output_tokens"]); ok && maxOut > 0 {
		if usesMaxCompletionTokens(model) {
			out["max_completion_tokens"] = maxOut
		} else {
			out["max_tokens"] = maxOut
		}
	}
	if v, ok := req["temperature"]; ok && v != nil {
		out["temperature"] = v
	}
	if v, ok := req["top_p"]; ok && v != nil {
		out["top_p"] = v
	}
	if asBool(req["stream"]) {
		out["stream"] = true
		out["stream_options"] = map[string]any{"include_usage": true}
	}
	if reasoning := asMap(req["reasoning"]); reasoning != nil {
		if effort := strings.TrimSpace(asString(reasoning["effort"])); effort != "" && supportsReasoningEffort(model, false) {
			out["reasoning_effort"] = effort
		}
	}

	if tools := asSlice(req["tools"]); len(tools) > 0 {
		chatTools := make([]any, 0, len(tools))
		for _, rawTool := range tools {
			t := asMap(rawTool)
			if t == nil {
				continue
			}
			toolType := asString(t["type"])
			switch toolType {
			case "function":
				name := asString(t["name"])
				if name == "" {
					continue
				}
				fn := map[string]any{"name": name}
				if desc := asString(t["description"]); desc != "" {
					fn["description"] = desc
				}
				if params := asMap(t["parameters"]); len(params) > 0 {
					fn["parameters"] = params
				} else {
					fn["parameters"] = map[string]any{"type": "object", "properties": map[string]any{}}
				}
				chatTools = append(chatTools, map[string]any{
					"type":     "function",
					"function": fn,
				})
			case "custom":
				name, desc, schema := buildCustomToolFunctionSchema(t)
				if name == "" {
					continue
				}
				fn := map[string]any{"name": name, "parameters": schema}
				if desc != "" {
					fn["description"] = desc
				}
				chatTools = append(chatTools, map[string]any{
					"type":     "function",
					"function": fn,
				})
			}
		}
		if len(chatTools) > 0 {
			out["tools"] = chatTools
		}
	}

	if tc := mapResponsesToolChoiceToChat(req["tool_choice"]); tc != nil {
		out["tool_choice"] = tc
	}

	return json.Marshal(out)
}

// normalizeResponsesRoleForChat 将 Responses 角色名归一为 OpenAI Chat 角色名
func normalizeResponsesRoleForChat(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "system", "developer":
		return "system"
	case "assistant":
		return "assistant"
	default:
		return "user"
	}
}

// convertResponsesMessageContentToChat 将 Responses message.content 转为 Chat content
func convertResponsesMessageContentToChat(content any) any {
	if s, ok := content.(string); ok {
		return s
	}
	parts := asSlice(content)
	if len(parts) == 0 {
		return ""
	}
	onlyText := true
	texts := make([]string, 0, len(parts))
	chatParts := make([]any, 0, len(parts))
	for _, rawPart := range parts {
		part := asMap(rawPart)
		if part == nil {
			continue
		}
		switch asString(part["type"]) {
		case "input_text", "output_text", "text":
			t := asString(part["text"])
			texts = append(texts, t)
			chatParts = append(chatParts, map[string]any{"type": "text", "text": t})
		case "input_image":
			u := asString(part["image_url"])
			if u != "" {
				onlyText = false
				chatParts = append(chatParts, map[string]any{
					"type":      "image_url",
					"image_url": map[string]any{"url": u},
				})
			}
		}
	}
	if onlyText {
		return strings.Join(texts, "\n")
	}
	return chatParts
}

// mapResponsesToolChoiceToChat 映射 Responses tool_choice 到 Chat 格式
func mapResponsesToolChoiceToChat(raw any) any {
	if raw == nil {
		return nil
	}
	if s, ok := raw.(string); ok && s != "" {
		return s
	}
	if m := asMap(raw); m != nil && (asString(m["type"]) == "function" || asString(m["type"]) == "custom") {
		if name := asString(m["name"]); name != "" {
			return map[string]any{
				"type":     "function",
				"function": map[string]any{"name": name},
			}
		}
	}
	return nil
}

// buildResponsesEnvelope 构造标准的 OpenAI Responses 顶层响应对象
func buildResponsesEnvelope(respID, model, status string, createdAt int64, output []any, usage Usage, incompleteReason string) map[string]any {
	if output == nil {
		output = []any{}
	}
	env := map[string]any{
		"id":         respID,
		"object":     "response",
		"created_at": createdAt,
		"status":     status,
		"model":      model,
		"output":     output,
		"usage":      buildResponsesUsageMap(usage),
	}
	if status == "incomplete" && incompleteReason != "" {
		env["incomplete_details"] = map[string]any{"reason": incompleteReason}
	}
	return env
}

// OpenAIChatToResponsesResp 将 OpenAI Chat 非流式响应转换为 OpenAI Responses 响应
func OpenAIChatToResponsesResp(body []byte, reqModel string) ([]byte, Usage, error) {
	return openAIChatToResponsesRespWithCustom(body, reqModel, nil)
}

func openAIChatToResponsesRespWithCustom(body []byte, reqModel string, customTools map[string]bool) ([]byte, Usage, error) {
	resp, err := decodeJSONMap(body)
	if err != nil {
		return nil, Usage{}, fmt.Errorf("failed to parse OpenAI Chat response: %w", err)
	}

	usage := extractOpenAIChatUsage(resp["usage"])
	respID := asString(resp["id"])
	if respID == "" {
		respID = nextSynthID("resp")
	} else if !strings.HasPrefix(respID, "resp_") {
		respID = "resp_" + respID
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = asString(resp["model"])
	}
	createdAt, ok := asInt64(resp["created"])
	if !ok || createdAt <= 0 {
		createdAt = time.Now().Unix()
	}

	output := make([]any, 0, 4)
	finishReason := ""

	if choices := asSlice(resp["choices"]); len(choices) > 0 {
		if choice := asMap(choices[0]); choice != nil {
			finishReason = asString(choice["finish_reason"])
			if msg := asMap(choice["message"]); msg != nil {
				if reasoning := extractChatReasoningText(msg); reasoning != "" {
					output = append(output, map[string]any{
						"id":   nextSynthID("rs"),
						"type": "reasoning",
						"summary": []any{
							map[string]any{"type": "summary_text", "text": reasoning},
						},
					})
				}
				if text := asString(msg["content"]); text != "" {
					output = append(output, map[string]any{
						"id":     nextSynthID("msg"),
						"type":   "message",
						"status": "completed",
						"role":   "assistant",
						"content": []any{
							map[string]any{
								"type":        "output_text",
								"text":        text,
								"annotations": []any{},
							},
						},
					})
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
					callID := asString(tc["id"])
					if callID == "" {
						callID = nextSynthID("call")
					}
					fnName := asString(fn["name"])
					if customTools[fnName] {
						output = append(output, map[string]any{
							"id":      nextSynthID("ctc"),
							"type":    "custom_tool_call",
							"status":  "completed",
							"call_id": callID,
							"name":    fnName,
							"input":   unwrapCustomToolInput(fn["arguments"]),
						})
					} else {
						output = append(output, map[string]any{
							"id":        nextSynthID("fc"),
							"type":      "function_call",
							"status":    "completed",
							"call_id":   callID,
							"name":      fnName,
							"arguments": marshalArgumentsJSON(fn["arguments"]),
						})
					}
				}
			}
		}
	}

	status := "completed"
	incompleteReason := ""
	if finishReason == "length" {
		status = "incomplete"
		incompleteReason = "max_output_tokens"
	} else if finishReason == "content_filter" {
		status = "incomplete"
		incompleteReason = "content_filter"
	}

	out := buildResponsesEnvelope(respID, model, status, createdAt, output, usage, incompleteReason)
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, usage, err
	}
	return encoded, usage, nil
}

// chatToRespToolState 记录 Chat 流式工具调用对应的 Responses function_call 状态
type chatToRespToolState struct {
	outputIndex int
	itemID      string
	callID      string
	name        string
	args        strings.Builder
	added       bool
	done        bool
}

// StreamOpenAIChatToResponses 将 OpenAI Chat SSE 流实时转换为 OpenAI Responses SSE 流
func StreamOpenAIChatToResponses(upstream io.Reader, w http.ResponseWriter, flusher http.Flusher, reqModel string) (Usage, error) {
	return streamOpenAIChatToResponsesWithCustom(upstream, w, flusher, reqModel, nil)
}

func streamOpenAIChatToResponsesWithCustom(upstream io.Reader, w http.ResponseWriter, flusher http.Flusher, reqModel string, customTools map[string]bool) (Usage, error) {
	var usage Usage
	respID := nextSynthID("resp")
	model := strings.TrimSpace(reqModel)
	createdAt := time.Now().Unix()
	started := false
	completed := false
	nextOutIdx := 0
	finishReason := ""

	var outputItems []any

	reasoningAdded := false
	reasoningDone := false
	reasoningOutIdx := -1
	reasoningItemID := ""
	var reasoningText strings.Builder

	textAdded := false
	textDone := false
	textOutIdx := -1
	textItemID := ""
	var messageText strings.Builder

	tools := make(map[int]*chatToRespToolState)

	ensureStarted := func() error {
		if started {
			return nil
		}
		started = true
		env := buildResponsesEnvelope(respID, model, "in_progress", createdAt, []any{}, Usage{}, "")
		if err := writeSSEEvent(w, flusher, "response.created", map[string]any{
			"type":     "response.created",
			"response": env,
		}); err != nil {
			return err
		}
		return writeSSEEvent(w, flusher, "response.in_progress", map[string]any{
			"type":     "response.in_progress",
			"response": env,
		})
	}

	closeReasoning := func() error {
		if !reasoningAdded || reasoningDone {
			return nil
		}
		reasoningDone = true
		full := reasoningText.String()
		item := map[string]any{
			"id":   reasoningItemID,
			"type": "reasoning",
			"summary": []any{
				map[string]any{"type": "summary_text", "text": full},
			},
		}
		outputItems = append(outputItems, item)
		if err := writeSSEEvent(w, flusher, "response.reasoning_summary_text.done", map[string]any{
			"type":          "response.reasoning_summary_text.done",
			"item_id":       reasoningItemID,
			"output_index":  reasoningOutIdx,
			"summary_index": 0,
			"text":          full,
		}); err != nil {
			return err
		}
		if err := writeSSEEvent(w, flusher, "response.reasoning_summary_part.done", map[string]any{
			"type":          "response.reasoning_summary_part.done",
			"item_id":       reasoningItemID,
			"output_index":  reasoningOutIdx,
			"summary_index": 0,
			"part":          map[string]any{"type": "summary_text", "text": full},
		}); err != nil {
			return err
		}
		return writeSSEEvent(w, flusher, "response.output_item.done", map[string]any{
			"type":         "response.output_item.done",
			"output_index": reasoningOutIdx,
			"item":         item,
		})
	}

	closeText := func() error {
		if !textAdded || textDone {
			return nil
		}
		textDone = true
		full := messageText.String()
		item := map[string]any{
			"id":     textItemID,
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []any{
				map[string]any{
					"type":        "output_text",
					"text":        full,
					"annotations": []any{},
				},
			},
		}
		outputItems = append(outputItems, item)
		if err := writeSSEEvent(w, flusher, "response.output_text.done", map[string]any{
			"type":          "response.output_text.done",
			"item_id":       textItemID,
			"output_index":  textOutIdx,
			"content_index": 0,
			"text":          full,
		}); err != nil {
			return err
		}
		if err := writeSSEEvent(w, flusher, "response.content_part.done", map[string]any{
			"type":          "response.content_part.done",
			"item_id":       textItemID,
			"output_index":  textOutIdx,
			"content_index": 0,
			"part": map[string]any{
				"type":        "output_text",
				"text":        full,
				"annotations": []any{},
			},
		}); err != nil {
			return err
		}
		return writeSSEEvent(w, flusher, "response.output_item.done", map[string]any{
			"type":         "response.output_item.done",
			"output_index": textOutIdx,
			"item":         item,
		})
	}

	closeTools := func() error {
		if len(tools) == 0 {
			return nil
		}
		indices := make([]int, 0, len(tools))
		for k := range tools {
			indices = append(indices, k)
		}
		sort.Ints(indices)
		for _, k := range indices {
			ts := tools[k]
			if !ts.added || ts.done {
				continue
			}
			ts.done = true
			args := ts.args.String()
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			if customTools[ts.name] {
				rawInput := unwrapCustomToolInput(args)
				item := map[string]any{
					"id":      ts.itemID,
					"type":    "custom_tool_call",
					"status":  "completed",
					"call_id": ts.callID,
					"name":    ts.name,
					"input":   rawInput,
				}
				outputItems = append(outputItems, item)
				if err := writeSSEEvent(w, flusher, "response.custom_tool_call_input.done", map[string]any{
					"type":         "response.custom_tool_call_input.done",
					"item_id":      ts.itemID,
					"output_index": ts.outputIndex,
					"input":        rawInput,
				}); err != nil {
					return err
				}
				if err := writeSSEEvent(w, flusher, "response.output_item.done", map[string]any{
					"type":         "response.output_item.done",
					"output_index": ts.outputIndex,
					"item":         item,
				}); err != nil {
					return err
				}
				continue
			}
			item := map[string]any{
				"id":        ts.itemID,
				"type":      "function_call",
				"status":    "completed",
				"call_id":   ts.callID,
				"name":      ts.name,
				"arguments": args,
			}
			outputItems = append(outputItems, item)
			if err := writeSSEEvent(w, flusher, "response.function_call_arguments.done", map[string]any{
				"type":         "response.function_call_arguments.done",
				"item_id":      ts.itemID,
				"output_index": ts.outputIndex,
				"arguments":    args,
			}); err != nil {
				return err
			}
			if err := writeSSEEvent(w, flusher, "response.output_item.done", map[string]any{
				"type":         "response.output_item.done",
				"output_index": ts.outputIndex,
				"item":         item,
			}); err != nil {
				return err
			}
		}
		return nil
	}

	emitFinish := func() error {
		if completed {
			return nil
		}
		completed = true
		if err := ensureStarted(); err != nil {
			return err
		}
		if err := closeReasoning(); err != nil {
			return err
		}
		if err := closeText(); err != nil {
			return err
		}
		if err := closeTools(); err != nil {
			return err
		}
		status := "completed"
		incompleteReason := ""
		evName := "response.completed"
		if finishReason == "length" {
			status = "incomplete"
			incompleteReason = "max_output_tokens"
			evName = "response.incomplete"
		}
		env := buildResponsesEnvelope(respID, model, status, createdAt, outputItems, usage, incompleteReason)
		return writeSSEEvent(w, flusher, evName, map[string]any{
			"type":     evName,
			"response": env,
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
			completed = true
			errMsg := extractStreamErrorMessage(chunk)
			env := buildResponsesEnvelope(respID, model, "failed", createdAt, outputItems, usage, "")
			env["error"] = map[string]any{"code": "upstream_error", "message": errMsg}
			_ = writeSSEEvent(w, flusher, "response.failed", map[string]any{
				"type":     "response.failed",
				"response": env,
			})
			return fmt.Errorf("upstream OpenAI Chat stream error: %s", errMsg)
		}
		if !started {
			if id := asString(chunk["id"]); id != "" {
				if strings.HasPrefix(id, "resp_") {
					respID = id
				} else {
					respID = "resp_" + id
				}
			}
			if model == "" {
				model = asString(chunk["model"])
			}
			if c, ok := asInt64(chunk["created"]); ok && c > 0 {
				createdAt = c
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

		if rText := extractChatReasoningText(delta); rText != "" {
			if err := ensureStarted(); err != nil {
				return err
			}
			if !reasoningAdded {
				reasoningAdded = true
				reasoningOutIdx = nextOutIdx
				nextOutIdx++
				reasoningItemID = nextSynthID("rs")
				if err := writeSSEEvent(w, flusher, "response.output_item.added", map[string]any{
					"type":         "response.output_item.added",
					"output_index": reasoningOutIdx,
					"item": map[string]any{
						"id":      reasoningItemID,
						"type":    "reasoning",
						"status":  "in_progress",
						"summary": []any{},
					},
				}); err != nil {
					return err
				}
				if err := writeSSEEvent(w, flusher, "response.reasoning_summary_part.added", map[string]any{
					"type":          "response.reasoning_summary_part.added",
					"item_id":       reasoningItemID,
					"output_index":  reasoningOutIdx,
					"summary_index": 0,
					"part":          map[string]any{"type": "summary_text", "text": ""},
				}); err != nil {
					return err
				}
			}
			reasoningText.WriteString(rText)
			if err := writeSSEEvent(w, flusher, "response.reasoning_summary_text.delta", map[string]any{
				"type":          "response.reasoning_summary_text.delta",
				"item_id":       reasoningItemID,
				"output_index":  reasoningOutIdx,
				"summary_index": 0,
				"delta":         rText,
			}); err != nil {
				return err
			}
		}

		if cText := asString(delta["content"]); cText != "" {
			if err := ensureStarted(); err != nil {
				return err
			}
			if err := closeReasoning(); err != nil {
				return err
			}
			if !textAdded {
				textAdded = true
				textOutIdx = nextOutIdx
				nextOutIdx++
				textItemID = nextSynthID("msg")
				if err := writeSSEEvent(w, flusher, "response.output_item.added", map[string]any{
					"type":         "response.output_item.added",
					"output_index": textOutIdx,
					"item": map[string]any{
						"id":      textItemID,
						"type":    "message",
						"status":  "in_progress",
						"role":    "assistant",
						"content": []any{},
					},
				}); err != nil {
					return err
				}
				if err := writeSSEEvent(w, flusher, "response.content_part.added", map[string]any{
					"type":          "response.content_part.added",
					"item_id":       textItemID,
					"output_index":  textOutIdx,
					"content_index": 0,
					"part": map[string]any{
						"type":        "output_text",
						"text":        "",
						"annotations": []any{},
					},
				}); err != nil {
					return err
				}
			}
			messageText.WriteString(cText)
			if err := writeSSEEvent(w, flusher, "response.output_text.delta", map[string]any{
				"type":          "response.output_text.delta",
				"item_id":       textItemID,
				"output_index":  textOutIdx,
				"content_index": 0,
				"delta":         cText,
			}); err != nil {
				return err
			}
		}

		for _, rawTC := range asSlice(delta["tool_calls"]) {
			tc := asMap(rawTC)
			if tc == nil {
				continue
			}
			if err := ensureStarted(); err != nil {
				return err
			}
			if err := closeReasoning(); err != nil {
				return err
			}
			if err := closeText(); err != nil {
				return err
			}
			tcIdx64, _ := asInt64(tc["index"])
			tcIdx := int(tcIdx64)
			ts, ok := tools[tcIdx]
			if !ok {
				ts = &chatToRespToolState{
					outputIndex: -1,
					itemID:      nextSynthID("fc"),
				}
				tools[tcIdx] = ts
			}
			if id := asString(tc["id"]); id != "" {
				ts.callID = id
			}
			var argDelta string
			if fn := asMap(tc["function"]); fn != nil {
				if name := asString(fn["name"]); name != "" {
					ts.name = name
				}
				argDelta = asString(fn["arguments"])
			}
			if !ts.added && ts.name != "" {
				if ts.callID == "" {
					ts.callID = nextSynthID("call")
				}
				ts.outputIndex = nextOutIdx
				nextOutIdx++
				ts.added = true
				if customTools[ts.name] {
					if err := writeSSEEvent(w, flusher, "response.output_item.added", map[string]any{
						"type":         "response.output_item.added",
						"output_index": ts.outputIndex,
						"item": map[string]any{
							"id":      ts.itemID,
							"type":    "custom_tool_call",
							"status":  "in_progress",
							"call_id": ts.callID,
							"name":    ts.name,
							"input":   "",
						},
					}); err != nil {
						return err
					}
				} else {
					if err := writeSSEEvent(w, flusher, "response.output_item.added", map[string]any{
						"type":         "response.output_item.added",
						"output_index": ts.outputIndex,
						"item": map[string]any{
							"id":        ts.itemID,
							"type":      "function_call",
							"status":    "in_progress",
							"call_id":   ts.callID,
							"name":      ts.name,
							"arguments": "",
						},
					}); err != nil {
						return err
					}
					if ts.args.Len() > 0 {
						buffered := ts.args.String()
						if err := writeSSEEvent(w, flusher, "response.function_call_arguments.delta", map[string]any{
							"type":         "response.function_call_arguments.delta",
							"item_id":      ts.itemID,
							"output_index": ts.outputIndex,
							"delta":        buffered,
						}); err != nil {
							return err
						}
					}
				}
			}
			if argDelta != "" {
				ts.args.WriteString(argDelta)
				if ts.added && !customTools[ts.name] {
					if err := writeSSEEvent(w, flusher, "response.function_call_arguments.delta", map[string]any{
						"type":         "response.function_call_arguments.delta",
						"item_id":      ts.itemID,
						"output_index": ts.outputIndex,
						"delta":        argDelta,
					}); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return usage, err
	}
	if !completed {
		if finishReason != "" {
			if err := emitFinish(); err != nil {
				return usage, err
			}
		} else {
			errMsg := "upstream Chat stream terminated prematurely (missing finish_reason or [DONE])"
			env := buildResponsesEnvelope(respID, model, "failed", createdAt, outputItems, usage, "")
			env["error"] = map[string]any{"code": "incomplete_stream", "message": errMsg}
			_ = writeSSEEvent(w, flusher, "response.failed", map[string]any{
				"type":     "response.failed",
				"response": env,
			})
			return usage, fmt.Errorf("%s", errMsg)
		}
	}
	return usage, nil
}

// ResponsesToAnthropicReq 将 OpenAI/Grok Responses 请求转换为 Anthropic Messages 请求
func ResponsesToAnthropicReq(body []byte, targetModel string) ([]byte, error) {
	req, err := decodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Responses request body: %w", err)
	}

	model := strings.TrimSpace(targetModel)
	if model == "" {
		model = strings.TrimSpace(asString(req["model"]))
	}

	sysParts := make([]string, 0, 2)
	if inst := strings.TrimSpace(asString(req["instructions"])); inst != "" {
		sysParts = append(sysParts, inst)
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

	switch inp := req["input"].(type) {
	case string:
		if inp != "" {
			appendMessage("user", []any{map[string]any{"type": "text", "text": inp}})
		}
	case []any:
		for _, rawItem := range inp {
			item := asMap(rawItem)
			if item == nil {
				continue
			}
			itemType := asString(item["type"])
			if itemType == "" && asString(item["role"]) != "" {
				itemType = "message"
			}
			switch itemType {
			case "message":
				rawRole := strings.ToLower(strings.TrimSpace(asString(item["role"])))
				if rawRole == "system" || rawRole == "developer" {
					text := extractToolResultText(item["content"])
					if text != "" {
						if len(messages) == 0 {
							sysParts = append(sysParts, text)
						} else {
							appendMessage("user", []any{map[string]any{"type": "text", "text": text}})
						}
					}
					continue
				}
				role := "user"
				if rawRole == "assistant" {
					role = "assistant"
				}
				blocks := convertResponsesContentToAnthropicBlocks(item["content"])
				appendMessage(role, blocks)

			case "reasoning":
				// 仅将确认为 Anthropic 原生签名（anth_sig: 前缀）的加密推理项还原为 Claude thinking 块，严禁把 OpenAI encrypted_content 伪装为 Anthropic 签名。
				rawEnc := asString(item["encrypted_content"])
				if strings.HasPrefix(rawEnc, anthropicNativeSigPrefix) {
					anthSig := strings.TrimPrefix(rawEnc, anthropicNativeSigPrefix)
					if anthSig != "" {
						appendMessage("assistant", []any{
							map[string]any{
								"type":      "thinking",
								"thinking":  extractResponsesReasoningItemText(item),
								"signature": anthSig,
							},
						})
					}
				}

			case "function_call", "custom_tool_call":
				callID := asString(item["call_id"])
				if callID == "" {
					callID = asString(item["id"])
				}
				if callID == "" {
					callID = nextSynthID("toolu")
				}
				var inputObj any
				if itemType == "custom_tool_call" {
					inputObj = map[string]any{"input": asString(item["input"])}
				} else {
					inputObj = parseJSONArguments(asString(item["arguments"]))
				}
				appendMessage("assistant", []any{
					map[string]any{
						"type":  "tool_use",
						"id":    callID,
						"name":  asString(item["name"]),
						"input": inputObj,
					},
				})

			case "function_call_output", "custom_tool_call_output":
				appendMessage("user", []any{
					map[string]any{
						"type":        "tool_result",
						"tool_use_id": asString(item["call_id"]),
						"content":     extractToolResultText(item["output"]),
					},
				})
			}
		}
	}

	maxTokens, ok := asInt64(req["max_output_tokens"])
	if !ok || maxTokens <= 0 {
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

	tc := mapResponsesToolChoiceToAnthropic(req["tool_choice"])
	forcedToolChoice := isForcedAnthropicToolChoice(tc)
	thinkingEnabled := false
	if !forcedToolChoice {
		if reasoning := asMap(req["reasoning"]); reasoning != nil {
			effort := strings.ToLower(strings.TrimSpace(asString(reasoning["effort"])))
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

	// Anthropic 启用 thinking 时不接受自定义 temperature / top_p，关闭时原样透传
	if !thinkingEnabled {
		if v, ok := req["temperature"]; ok && v != nil {
			out["temperature"] = v
		}
		if v, ok := req["top_p"]; ok && v != nil {
			out["top_p"] = v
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
			switch asString(t["type"]) {
			case "function":
				name := asString(t["name"])
				if name == "" {
					continue
				}
				schema := asMap(t["parameters"])
				if len(schema) == 0 {
					schema = map[string]any{"type": "object", "properties": map[string]any{}}
				}
				item := map[string]any{
					"name":         name,
					"input_schema": schema,
				}
				if desc := asString(t["description"]); desc != "" {
					item["description"] = desc
				}
				anthTools = append(anthTools, item)
			case "custom":
				name, desc, schema := buildCustomToolFunctionSchema(t)
				if name == "" {
					continue
				}
				item := map[string]any{
					"name":         name,
					"input_schema": schema,
				}
				if desc != "" {
					item["description"] = desc
				}
				anthTools = append(anthTools, item)
			}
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

// convertResponsesContentToAnthropicBlocks 将 Responses message content 转为 Anthropic 块数组
func convertResponsesContentToAnthropicBlocks(content any) []any {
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
		case "input_text", "output_text", "text":
			if t := asString(part["text"]); t != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": t})
			}
		case "input_image":
			u := asString(part["image_url"])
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

// mapResponsesToolChoiceToAnthropic 映射 Responses tool_choice 到 Anthropic 格式
func mapResponsesToolChoiceToAnthropic(raw any) any {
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
	if m := asMap(raw); m != nil && (asString(m["type"]) == "function" || asString(m["type"]) == "custom") {
		if name := asString(m["name"]); name != "" {
			return map[string]any{"type": "tool", "name": name}
		}
	}
	return nil
}

// extractAnthropicUsage 从 Anthropic usage 对象提取统一 Usage
func extractAnthropicUsage(raw any) Usage {
	u := asMap(raw)
	if u == nil {
		return Usage{}
	}
	var out Usage
	baseIn, _ := asInt64(u["input_tokens"])
	out.OutputTokens, _ = asInt64(u["output_tokens"])
	out.CacheReadTokens, _ = asInt64(u["cache_read_input_tokens"])
	out.CacheWriteTokens, _ = asInt64(u["cache_creation_input_tokens"])
	out.InputTokens = baseIn + out.CacheReadTokens + out.CacheWriteTokens
	return out
}

// AnthropicToResponsesResp 将 Anthropic 非流式响应转换为 OpenAI Responses 响应
func AnthropicToResponsesResp(body []byte, reqModel string) ([]byte, Usage, error) {
	return anthropicToResponsesRespWithCustom(body, reqModel, nil, true)
}

func anthropicToResponsesRespWithCustom(body []byte, reqModel string, customTools map[string]bool, tagNativeAnthropicSig bool) ([]byte, Usage, error) {
	resp, err := decodeJSONMap(body)
	if err != nil {
		return nil, Usage{}, fmt.Errorf("failed to parse Anthropic response: %w", err)
	}

	usage := extractAnthropicUsage(resp["usage"])
	respID := asString(resp["id"])
	if respID == "" {
		respID = nextSynthID("resp")
	} else if !strings.HasPrefix(respID, "resp_") {
		respID = "resp_" + respID
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = asString(resp["model"])
	}

	output := make([]any, 0, 4)
	for _, rawBlock := range asSlice(resp["content"]) {
		block := asMap(rawBlock)
		if block == nil {
			continue
		}
		switch asString(block["type"]) {
		case "thinking":
			t := asString(block["thinking"])
			sig := asString(block["signature"])
			if t != "" || sig != "" {
				summary := []any{}
				if t != "" {
					summary = []any{
						map[string]any{"type": "summary_text", "text": t},
					}
				}
				item := map[string]any{
					"id":      nextSynthID("rs"),
					"type":    "reasoning",
					"summary": summary,
				}
				if tagNativeAnthropicSig && sig != "" && !strings.HasPrefix(sig, responsesEncryptedSigPrefix) {
					item["encrypted_content"] = anthropicNativeSigPrefix + sig
				}
				output = append(output, item)
			}
		case "text":
			if t := asString(block["text"]); t != "" {
				output = append(output, map[string]any{
					"id":     nextSynthID("msg"),
					"type":   "message",
					"status": "completed",
					"role":   "assistant",
					"content": []any{
						map[string]any{
							"type":        "output_text",
							"text":        t,
							"annotations": []any{},
						},
					},
				})
			}
		case "tool_use":
			callID := asString(block["id"])
			if callID == "" {
				callID = nextSynthID("call")
			}
			fnName := asString(block["name"])
			if customTools[fnName] {
				output = append(output, map[string]any{
					"id":      nextSynthID("ctc"),
					"type":    "custom_tool_call",
					"status":  "completed",
					"call_id": callID,
					"name":    fnName,
					"input":   unwrapCustomToolInput(block["input"]),
				})
			} else {
				output = append(output, map[string]any{
					"id":        nextSynthID("fc"),
					"type":      "function_call",
					"status":    "completed",
					"call_id":   callID,
					"name":      fnName,
					"arguments": marshalArgumentsJSON(block["input"]),
				})
			}
		}
	}

	status := "completed"
	incompleteReason := ""
	if asString(resp["stop_reason"]) == "max_tokens" {
		status = "incomplete"
		incompleteReason = "max_output_tokens"
	}

	out := buildResponsesEnvelope(respID, model, status, time.Now().Unix(), output, usage, incompleteReason)
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, usage, err
	}
	return encoded, usage, nil
}

// anthToRespBlockState 记录 Anthropic 流式块到 Responses 输出项的映射状态
type anthToRespBlockState struct {
	kind        string // thinking | text | tool_use
	outputIndex int
	itemID      string
	callID      string
	name        string
	startInput  string
	accum       strings.Builder
	signature   strings.Builder
	done        bool
}

// StreamAnthropicToResponses 将 Anthropic Messages SSE 流实时转换为 OpenAI Responses SSE 流
func StreamAnthropicToResponses(upstream io.Reader, w http.ResponseWriter, flusher http.Flusher, reqModel string) (Usage, error) {
	return streamAnthropicToResponsesWithCustom(upstream, w, flusher, reqModel, nil, true)
}

func streamAnthropicToResponsesWithCustom(upstream io.Reader, w http.ResponseWriter, flusher http.Flusher, reqModel string, customTools map[string]bool, tagNativeAnthropicSig bool) (Usage, error) {
	var usage Usage
	respID := nextSynthID("resp")
	model := strings.TrimSpace(reqModel)
	createdAt := time.Now().Unix()
	started := false
	completed := false
	nextOutIdx := 0
	stopReason := ""

	blocks := make(map[int]*anthToRespBlockState)
	var outputItems []any

	ensureStarted := func() error {
		if started {
			return nil
		}
		started = true
		env := buildResponsesEnvelope(respID, model, "in_progress", createdAt, []any{}, Usage{}, "")
		if err := writeSSEEvent(w, flusher, "response.created", map[string]any{
			"type":     "response.created",
			"response": env,
		}); err != nil {
			return err
		}
		return writeSSEEvent(w, flusher, "response.in_progress", map[string]any{
			"type":     "response.in_progress",
			"response": env,
		})
	}

	closeBlock := func(st *anthToRespBlockState) error {
		if st == nil || st.done {
			return nil
		}
		st.done = true
		switch st.kind {
		case "thinking":
			full := st.accum.String()
			item := map[string]any{
				"id":   st.itemID,
				"type": "reasoning",
				"summary": []any{
					map[string]any{"type": "summary_text", "text": full},
				},
			}
			if sig := st.signature.String(); tagNativeAnthropicSig && sig != "" && !strings.HasPrefix(sig, responsesEncryptedSigPrefix) {
				item["encrypted_content"] = anthropicNativeSigPrefix + sig
			}
			outputItems = append(outputItems, item)
			if err := writeSSEEvent(w, flusher, "response.reasoning_summary_text.done", map[string]any{
				"type":          "response.reasoning_summary_text.done",
				"item_id":       st.itemID,
				"output_index":  st.outputIndex,
				"summary_index": 0,
				"text":          full,
			}); err != nil {
				return err
			}
			if err := writeSSEEvent(w, flusher, "response.reasoning_summary_part.done", map[string]any{
				"type":          "response.reasoning_summary_part.done",
				"item_id":       st.itemID,
				"output_index":  st.outputIndex,
				"summary_index": 0,
				"part":          map[string]any{"type": "summary_text", "text": full},
			}); err != nil {
				return err
			}
			return writeSSEEvent(w, flusher, "response.output_item.done", map[string]any{
				"type":         "response.output_item.done",
				"output_index": st.outputIndex,
				"item":         item,
			})

		case "text":
			full := st.accum.String()
			item := map[string]any{
				"id":     st.itemID,
				"type":   "message",
				"status": "completed",
				"role":   "assistant",
				"content": []any{
					map[string]any{
						"type":        "output_text",
						"text":        full,
						"annotations": []any{},
					},
				},
			}
			outputItems = append(outputItems, item)
			if err := writeSSEEvent(w, flusher, "response.output_text.done", map[string]any{
				"type":          "response.output_text.done",
				"item_id":       st.itemID,
				"output_index":  st.outputIndex,
				"content_index": 0,
				"text":          full,
			}); err != nil {
				return err
			}
			if err := writeSSEEvent(w, flusher, "response.content_part.done", map[string]any{
				"type":          "response.content_part.done",
				"item_id":       st.itemID,
				"output_index":  st.outputIndex,
				"content_index": 0,
				"part": map[string]any{
					"type":        "output_text",
					"text":        full,
					"annotations": []any{},
				},
			}); err != nil {
				return err
			}
			return writeSSEEvent(w, flusher, "response.output_item.done", map[string]any{
				"type":         "response.output_item.done",
				"output_index": st.outputIndex,
				"item":         item,
			})

		case "tool_use":
			args := st.accum.String()
			if strings.TrimSpace(args) == "" {
				if st.startInput != "" {
					args = st.startInput
				} else {
					args = "{}"
				}
			}
			if customTools[st.name] {
				rawInput := unwrapCustomToolInput(args)
				item := map[string]any{
					"id":      st.itemID,
					"type":    "custom_tool_call",
					"status":  "completed",
					"call_id": st.callID,
					"name":    st.name,
					"input":   rawInput,
				}
				outputItems = append(outputItems, item)
				if err := writeSSEEvent(w, flusher, "response.custom_tool_call_input.done", map[string]any{
					"type":         "response.custom_tool_call_input.done",
					"item_id":      st.itemID,
					"output_index": st.outputIndex,
					"input":        rawInput,
				}); err != nil {
					return err
				}
				return writeSSEEvent(w, flusher, "response.output_item.done", map[string]any{
					"type":         "response.output_item.done",
					"output_index": st.outputIndex,
					"item":         item,
				})
			}
			item := map[string]any{
				"id":        st.itemID,
				"type":      "function_call",
				"status":    "completed",
				"call_id":   st.callID,
				"name":      st.name,
				"arguments": args,
			}
			outputItems = append(outputItems, item)
			if err := writeSSEEvent(w, flusher, "response.function_call_arguments.done", map[string]any{
				"type":         "response.function_call_arguments.done",
				"item_id":      st.itemID,
				"output_index": st.outputIndex,
				"arguments":    args,
			}); err != nil {
				return err
			}
			return writeSSEEvent(w, flusher, "response.output_item.done", map[string]any{
				"type":         "response.output_item.done",
				"output_index": st.outputIndex,
				"item":         item,
			})
		}
		return nil
	}

	emitFinish := func() error {
		if completed {
			return nil
		}
		completed = true
		if err := ensureStarted(); err != nil {
			return err
		}
		indices := make([]int, 0, len(blocks))
		for k := range blocks {
			indices = append(indices, k)
		}
		sort.Ints(indices)
		for _, k := range indices {
			if err := closeBlock(blocks[k]); err != nil {
				return err
			}
		}
		status := "completed"
		incompleteReason := ""
		evName := "response.completed"
		if stopReason == "max_tokens" {
			status = "incomplete"
			incompleteReason = "max_output_tokens"
			evName = "response.incomplete"
		}
		env := buildResponsesEnvelope(respID, model, status, createdAt, outputItems, usage, incompleteReason)
		return writeSSEEvent(w, flusher, evName, map[string]any{
			"type":     evName,
			"response": env,
		})
	}

	mergeAnthropicUsage := func(raw any) {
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
		case "message_start":
			if msg := asMap(payload["message"]); msg != nil {
				if id := asString(msg["id"]); id != "" {
					if strings.HasPrefix(id, "resp_") {
						respID = id
					} else {
						respID = "resp_" + id
					}
				}
				if model == "" {
					model = asString(msg["model"])
				}
				mergeAnthropicUsage(msg["usage"])
			}
			return ensureStarted()

		case "content_block_start":
			if err := ensureStarted(); err != nil {
				return err
			}
			idx64, _ := asInt64(payload["index"])
			idx := int(idx64)
			cb := asMap(payload["content_block"])
			if cb == nil {
				return nil
			}
			cbType := asString(cb["type"])
			switch cbType {
			case "thinking":
				st := &anthToRespBlockState{
					kind:        "thinking",
					outputIndex: nextOutIdx,
					itemID:      nextSynthID("rs"),
				}
				nextOutIdx++
				blocks[idx] = st
				if err := writeSSEEvent(w, flusher, "response.output_item.added", map[string]any{
					"type":         "response.output_item.added",
					"output_index": st.outputIndex,
					"item": map[string]any{
						"id":      st.itemID,
						"type":    "reasoning",
						"status":  "in_progress",
						"summary": []any{},
					},
				}); err != nil {
					return err
				}
				if err := writeSSEEvent(w, flusher, "response.reasoning_summary_part.added", map[string]any{
					"type":          "response.reasoning_summary_part.added",
					"item_id":       st.itemID,
					"output_index":  st.outputIndex,
					"summary_index": 0,
					"part":          map[string]any{"type": "summary_text", "text": ""},
				}); err != nil {
					return err
				}
				if initText := asString(cb["thinking"]); initText != "" {
					st.accum.WriteString(initText)
					return writeSSEEvent(w, flusher, "response.reasoning_summary_text.delta", map[string]any{
						"type":          "response.reasoning_summary_text.delta",
						"item_id":       st.itemID,
						"output_index":  st.outputIndex,
						"summary_index": 0,
						"delta":         initText,
					})
				}

			case "text":
				st := &anthToRespBlockState{
					kind:        "text",
					outputIndex: nextOutIdx,
					itemID:      nextSynthID("msg"),
				}
				nextOutIdx++
				blocks[idx] = st
				if err := writeSSEEvent(w, flusher, "response.output_item.added", map[string]any{
					"type":         "response.output_item.added",
					"output_index": st.outputIndex,
					"item": map[string]any{
						"id":      st.itemID,
						"type":    "message",
						"status":  "in_progress",
						"role":    "assistant",
						"content": []any{},
					},
				}); err != nil {
					return err
				}
				if err := writeSSEEvent(w, flusher, "response.content_part.added", map[string]any{
					"type":          "response.content_part.added",
					"item_id":       st.itemID,
					"output_index":  st.outputIndex,
					"content_index": 0,
					"part": map[string]any{
						"type":        "output_text",
						"text":        "",
						"annotations": []any{},
					},
				}); err != nil {
					return err
				}
				if initText := asString(cb["text"]); initText != "" {
					st.accum.WriteString(initText)
					return writeSSEEvent(w, flusher, "response.output_text.delta", map[string]any{
						"type":          "response.output_text.delta",
						"item_id":       st.itemID,
						"output_index":  st.outputIndex,
						"content_index": 0,
						"delta":         initText,
					})
				}

			case "tool_use":
				callID := asString(cb["id"])
				if callID == "" {
					callID = nextSynthID("call")
				}
				startInput := ""
				if m := asMap(cb["input"]); len(m) > 0 {
					startInput = marshalArgumentsJSON(m)
				}
				fnName := asString(cb["name"])
				itemID := nextSynthID("fc")
				itemMap := map[string]any{
					"id":        itemID,
					"type":      "function_call",
					"status":    "in_progress",
					"call_id":   callID,
					"name":      fnName,
					"arguments": "",
				}
				if customTools[fnName] {
					itemID = nextSynthID("ctc")
					itemMap = map[string]any{
						"id":      itemID,
						"type":    "custom_tool_call",
						"status":  "in_progress",
						"call_id": callID,
						"name":    fnName,
						"input":   "",
					}
				}
				st := &anthToRespBlockState{
					kind:        "tool_use",
					outputIndex: nextOutIdx,
					itemID:      itemID,
					callID:      callID,
					name:        fnName,
					startInput:  startInput,
				}
				nextOutIdx++
				blocks[idx] = st
				return writeSSEEvent(w, flusher, "response.output_item.added", map[string]any{
					"type":         "response.output_item.added",
					"output_index": st.outputIndex,
					"item":         itemMap,
				})
			}

		case "content_block_delta":
			idx64, _ := asInt64(payload["index"])
			idx := int(idx64)
			st := blocks[idx]
			delta := asMap(payload["delta"])
			if st == nil || delta == nil {
				return nil
			}
			switch asString(delta["type"]) {
			case "thinking_delta":
				if t := asString(delta["thinking"]); t != "" {
					st.accum.WriteString(t)
					return writeSSEEvent(w, flusher, "response.reasoning_summary_text.delta", map[string]any{
						"type":          "response.reasoning_summary_text.delta",
						"item_id":       st.itemID,
						"output_index":  st.outputIndex,
						"summary_index": 0,
						"delta":         t,
					})
				}
			case "signature_delta":
				if sig := asString(delta["signature"]); sig != "" {
					st.signature.WriteString(sig)
				}
			case "text_delta":
				if t := asString(delta["text"]); t != "" {
					st.accum.WriteString(t)
					return writeSSEEvent(w, flusher, "response.output_text.delta", map[string]any{
						"type":          "response.output_text.delta",
						"item_id":       st.itemID,
						"output_index":  st.outputIndex,
						"content_index": 0,
						"delta":         t,
					})
				}
			case "input_json_delta":
				if pj := asString(delta["partial_json"]); pj != "" {
					st.accum.WriteString(pj)
					if customTools[st.name] {
						return nil
					}
					return writeSSEEvent(w, flusher, "response.function_call_arguments.delta", map[string]any{
						"type":         "response.function_call_arguments.delta",
						"item_id":      st.itemID,
						"output_index": st.outputIndex,
						"delta":        pj,
					})
				}
			}

		case "content_block_stop":
			idx64, _ := asInt64(payload["index"])
			return closeBlock(blocks[int(idx64)])

		case "message_delta":
			if d := asMap(payload["delta"]); d != nil {
				if sr := asString(d["stop_reason"]); sr != "" {
					stopReason = sr
				}
			}
			mergeAnthropicUsage(payload["usage"])

		case "error":
			completed = true
			errMsg := extractStreamErrorMessage(payload)
			env := buildResponsesEnvelope(respID, model, "failed", createdAt, outputItems, usage, "")
			env["error"] = map[string]any{"code": "upstream_error", "message": errMsg}
			_ = writeSSEEvent(w, flusher, "response.failed", map[string]any{
				"type":     "response.failed",
				"response": env,
			})
			return fmt.Errorf("upstream Anthropic stream error: %s", errMsg)

		case "message_stop":
			return emitFinish()
		}
		return nil
	})
	if err != nil {
		return usage, err
	}
	if !completed {
		errMsg := "upstream Anthropic stream terminated prematurely (missing message_stop)"
		env := buildResponsesEnvelope(respID, model, "failed", createdAt, outputItems, usage, "")
		env["error"] = map[string]any{"code": "incomplete_stream", "message": errMsg}
		_ = writeSSEEvent(w, flusher, "response.failed", map[string]any{
			"type":     "response.failed",
			"response": env,
		})
		return usage, fmt.Errorf("%s", errMsg)
	}
	return usage, nil
}
