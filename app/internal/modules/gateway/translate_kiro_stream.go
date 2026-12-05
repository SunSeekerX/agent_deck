package gateway

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/drivers/protocols/kiro"
)

// StreamKiroToAnthropic 将 Kiro AWS EventStream 二进制帧流（或 JSON 回退响应）实时转换为 Anthropic Messages SSE 流。
func StreamKiroToAnthropic(upstream io.Reader, w http.ResponseWriter, flusher http.Flusher, reqModel string) (Usage, error) {
	var usage Usage
	msgID := nextSynthID("msg")
	model := strings.TrimSpace(reqModel)
	started := false
	stopped := false
	nextBlockIdx := 0
	activeBlockIdx := -1
	activeKind := ""
	activeToolID := ""
	hasToolUse := false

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
		activeKind = ""
		activeToolID = ""
		return writeSSEEvent(w, flusher, "content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": idx,
		})
	}

	openBlock := func(kind string) error {
		if err := ensureStarted(); err != nil {
			return err
		}
		if activeBlockIdx >= 0 && activeKind == kind {
			return nil
		}
		if err := closeActiveBlock(); err != nil {
			return err
		}
		activeBlockIdx = nextBlockIdx
		nextBlockIdx++
		activeKind = kind
		var cb map[string]any
		if kind == "thinking" {
			cb = map[string]any{"type": "thinking", "thinking": ""}
		} else {
			cb = map[string]any{"type": "text", "text": ""}
		}
		return writeSSEEvent(w, flusher, "content_block_start", map[string]any{
			"type":          "content_block_start",
			"index":         activeBlockIdx,
			"content_block": cb,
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
		stopReason := "end_turn"
		if hasToolUse {
			stopReason = "tool_use"
		}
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

	br := bufio.NewReader(upstream)
	// 检测上游是否回退返回了纯 JSON 响应（而非二进制 AWS EventStream 帧）
	peeked, peekErr := br.Peek(32)
	if len(bytes.TrimSpace(peeked)) > 0 && bytes.TrimSpace(peeked)[0] == '{' {
		raw, rerr := io.ReadAll(br)
		if rerr != nil {
			return usage, fmt.Errorf("read kiro json fallback response: %w", rerr)
		}
		canon, derr := kiro.New().DecodeResponse(raw, reqModel)
		if derr != nil {
			return usage, derr
		}
		usage = usageFromIR(canon.Usage)
		if canon.ID != "" {
			msgID = canon.ID
		}
		for _, blk := range canon.Blocks {
			switch blk.Kind {
			case ir.BlockThinking:
				if blk.Thinking != "" {
					if err := openBlock("thinking"); err != nil {
						return usage, err
					}
					if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": activeBlockIdx,
						"delta": map[string]any{"type": "thinking_delta", "thinking": blk.Thinking},
					}); err != nil {
						return usage, err
					}
				}
			case ir.BlockText:
				if blk.Text != "" {
					if err := openBlock("text"); err != nil {
						return usage, err
					}
					if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": activeBlockIdx,
						"delta": map[string]any{"type": "text_delta", "text": blk.Text},
					}); err != nil {
						return usage, err
					}
				}
			case ir.BlockToolUse, ir.BlockCustomTool:
				hasToolUse = true
				if err := ensureStarted(); err != nil {
					return usage, err
				}
				if err := closeActiveBlock(); err != nil {
					return usage, err
				}
				callID := blk.ToolCallID
				if callID == "" {
					callID = nextSynthID("toolu_kiro")
				}
				activeBlockIdx = nextBlockIdx
				nextBlockIdx++
				activeKind = "tool_use"
				activeToolID = callID
				if err := writeSSEEvent(w, flusher, "content_block_start", map[string]any{
					"type":  "content_block_start",
					"index": activeBlockIdx,
					"content_block": map[string]any{
						"type":  "tool_use",
						"id":    callID,
						"name":  blk.ToolName,
						"input": map[string]any{},
					},
				}); err != nil {
					return usage, err
				}
				rawArgs := blk.RawInput
				if rawArgs == "" && len(blk.ToolInput) > 0 {
					rawArgs = marshalArgumentsJSON(blk.ToolInput)
				}
				if rawArgs != "" {
					if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": activeBlockIdx,
						"delta": map[string]any{"type": "input_json_delta", "partial_json": rawArgs},
					}); err != nil {
						return usage, err
					}
				}
				if err := closeActiveBlock(); err != nil {
					return usage, err
				}
			}
		}
		return usage, emitFinish()
	}
	if peekErr != nil && !errors.Is(peekErr, io.EOF) && !errors.Is(peekErr, bufio.ErrBufferFull) && len(peeked) == 0 {
		return usage, fmt.Errorf("read kiro stream header: %w", peekErr)
	}

	for {
		frame, err := kiro.DecodeEventStreamFrame(br)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if started {
				stopped = true
				_ = writeSSEEvent(w, flusher, "error", map[string]any{
					"type": "error",
					"error": map[string]any{
						"type":    "api_error",
						"message": err.Error(),
					},
				})
			}
			return usage, fmt.Errorf("decode kiro eventstream frame: %w", err)
		}

		if frame.MessageType() == "exception" || frame.MessageType() == "error" {
			stopped = true
			errMsg := fmt.Sprintf("kiro eventstream %s %s: %s", frame.MessageType(), frame.ExceptionType(), strings.TrimSpace(string(frame.Payload)))
			_ = writeSSEEvent(w, flusher, "error", map[string]any{
				"type": "error",
				"error": map[string]any{
					"type":    "api_error",
					"message": errMsg,
				},
			})
			return usage, errors.New(errMsg)
		}
		if len(frame.Payload) == 0 {
			continue
		}
		payloadMap, derr := decodeJSONMap(frame.Payload)
		if derr != nil {
			continue
		}

		switch frame.EventType() {
		case "assistantResponseEvent":
			if content := asString(payloadMap["content"]); content != "" {
				if err := openBlock("text"); err != nil {
					return usage, err
				}
				if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": activeBlockIdx,
					"delta": map[string]any{
						"type": "text_delta",
						"text": content,
					},
				}); err != nil {
					return usage, err
				}
			}
		case "reasoningContentEvent":
			text := asString(payloadMap["text"])
			if text == "" {
				text = asString(payloadMap["content"])
			}
			if text != "" {
				if err := openBlock("thinking"); err != nil {
					return usage, err
				}
				if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": activeBlockIdx,
					"delta": map[string]any{
						"type":     "thinking_delta",
						"thinking": text,
					},
				}); err != nil {
					return usage, err
				}
			}
		case "toolUseEvent":
			hasToolUse = true
			callID := asString(payloadMap["toolUseId"])
			if activeKind != "tool_use" || (callID != "" && callID != activeToolID) {
				if err := ensureStarted(); err != nil {
					return usage, err
				}
				if err := closeActiveBlock(); err != nil {
					return usage, err
				}
				if callID == "" {
					callID = nextSynthID("toolu_kiro")
				}
				activeBlockIdx = nextBlockIdx
				nextBlockIdx++
				activeKind = "tool_use"
				activeToolID = callID
				if err := writeSSEEvent(w, flusher, "content_block_start", map[string]any{
					"type":  "content_block_start",
					"index": activeBlockIdx,
					"content_block": map[string]any{
						"type":  "tool_use",
						"id":    callID,
						"name":  asString(payloadMap["name"]),
						"input": map[string]any{},
					},
				}); err != nil {
					return usage, err
				}
			}
			var partialJSON string
			switch inp := payloadMap["input"].(type) {
			case string:
				partialJSON = inp
			case map[string]any:
				partialJSON = marshalArgumentsJSON(inp)
			}
			if partialJSON != "" {
				if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": activeBlockIdx,
					"delta": map[string]any{
						"type":         "input_json_delta",
						"partial_json": partialJSON,
					},
				}); err != nil {
					return usage, err
				}
			}
			if asBool(payloadMap["stop"]) {
				if err := closeActiveBlock(); err != nil {
					return usage, err
				}
			}
		case "meteringEvent", "metadataEvent":
			mergeKiroStreamUsage(&usage, payloadMap)
		}
	}

	if !started {
		return usage, fmt.Errorf("kiro stream ended without content: %w", io.ErrUnexpectedEOF)
	}
	if activeKind == "tool_use" {
		err := fmt.Errorf("kiro tool call %s ended without stop: %w", activeToolID, io.ErrUnexpectedEOF)
		_ = writeSSEEvent(w, flusher, "error", map[string]any{
			"type": "error", "error": map[string]any{"type": "api_error", "message": err.Error()},
		})
		return usage, err
	}
	return usage, emitFinish()
}

func mergeKiroStreamUsage(dst *Usage, payload map[string]any) {
	if dst == nil || payload == nil {
		return
	}
	u := asMap(payload["usage"])
	if u == nil {
		u = payload
	}
	if v, ok := asInt64(u["inputTokens"]); ok && v > 0 {
		dst.InputTokens = v
	} else if v, ok := asInt64(u["input_tokens"]); ok && v > 0 {
		dst.InputTokens = v
	}
	if v, ok := asInt64(u["outputTokens"]); ok && v > 0 {
		dst.OutputTokens = v
	} else if v, ok := asInt64(u["output_tokens"]); ok && v > 0 {
		dst.OutputTokens = v
	}
	if v, ok := asInt64(u["cacheReadInputTokens"]); ok && v > 0 {
		dst.CacheReadTokens = v
	}
	if v, ok := asInt64(u["cacheWriteInputTokens"]); ok && v > 0 {
		dst.CacheWriteTokens = v
	}
	if v, ok := asInt64(u["reasoningTokens"]); ok && v > 0 {
		dst.ReasoningTokens = v
	}
}
