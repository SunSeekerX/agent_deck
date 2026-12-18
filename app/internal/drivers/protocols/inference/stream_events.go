package inference

import (
	"encoding/json"
	"strings"
)

func (s *streamState) chat(_ string, data []byte) error {
	var chunk struct {
		Error   json.RawMessage
		Choices []struct {
			Index  int
			Finish string `json:"finish_reason"`
			Delta  struct {
				Content  string
				Refusal  string
				Calls    []json.RawMessage `json:"tool_calls"`
				Function json.RawMessage   `json:"function_call"`
			}
		}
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
		return nil // Usage can arrive between the final choice and [DONE].
	}
	c := chunk.Choices[0]
	if s.stopped || c.Index != 0 || c.Delta.Refusal != "" || len(c.Delta.Calls) > 0 || present(c.Delta.Function) || c.Finish != "" && c.Finish != "stop" {
		return ErrResponse
	}
	if err := s.emit(c.Delta.Content); err != nil {
		return err
	}
	s.stopped = c.Finish == "stop"
	return nil
}

func (s *streamState) anthropic(event string, data []byte) error {
	var chunk struct {
		Type  string
		Error json.RawMessage
		Block struct{ Type, Text string } `json:"content_block"`
		Delta struct {
			Type, Text string
			Stop       string `json:"stop_reason"`
		}
	}
	if json.Unmarshal(data, &chunk) != nil || s.done {
		return ErrResponse
	}
	if present(chunk.Error) || chunk.Type == "error" {
		return parseStreamAPIError(data)
	}
	if !matches(event, chunk.Type) {
		return ErrResponse
	}
	switch chunk.Type {
	case "message_start", "ping", "content_block_stop":
	case "content_block_start":
		switch chunk.Block.Type {
		case "text":
			return s.emit(chunk.Block.Text)
		case "thinking", "redacted_thinking":
		default:
			return ErrResponse
		}
	case "content_block_delta":
		switch chunk.Delta.Type {
		case "text_delta":
			return s.emit(chunk.Delta.Text)
		case "thinking_delta", "signature_delta", "citations_delta":
		default:
			return ErrResponse
		}
	case "message_delta":
		if chunk.Delta.Stop != "end_turn" && chunk.Delta.Stop != "stop_sequence" {
			return ErrResponse
		}
		s.stopped = true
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

func (s *streamState) gemini(_ string, data []byte) error {
	var chunk struct {
		Error          json.RawMessage
		PromptFeedback struct{ BlockReason string }
		Candidates     []struct {
			Index        int
			FinishReason string
			Content      struct {
				Parts []struct {
					Text                                                                                        string
					Thought                                                                                     bool
					FunctionCall, FunctionResponse, ExecutableCode, CodeExecutionResult, ToolCall, ToolResponse json.RawMessage
				}
			}
		}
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
	if s.done || c.Index != 0 || c.FinishReason != "" && c.FinishReason != "STOP" {
		return ErrResponse
	}
	for _, p := range c.Content.Parts {
		if present(p.FunctionCall) || present(p.FunctionResponse) || present(p.ExecutableCode) || present(p.CodeExecutionResult) || present(p.ToolCall) || present(p.ToolResponse) {
			return ErrResponse
		}
		if !p.Thought {
			if err := s.emit(p.Text); err != nil {
				return err
			}
		}
	}
	s.done = c.FinishReason == "STOP"
	return nil
}

type responsePart struct{ Type, Text string }
type responseItem struct {
	Type, Status string
	Content      []responsePart
}

func matches(event, kind string) bool {
	return event == "" || event == "message" || event == kind
}

func (s *streamState) responses(event string, data []byte) error {
	var chunk struct {
		Type     string
		Error    json.RawMessage
		Delta    json.RawMessage
		Part     responsePart
		Item     responseItem
		Response struct {
			Status string
			Error  json.RawMessage
			Output []responseItem
		}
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
	case "response.created", "response.in_progress", "response.queued", "response.output_text.done", "response.output_text.annotation.added":
	case "response.content_part.added", "response.content_part.done":
		if chunk.Part.Type != "output_text" && chunk.Part.Type != "reasoning_text" {
			return ErrResponse
		}
	case "response.output_item.added", "response.output_item.done":
		if chunk.Item.Type != "message" && chunk.Item.Type != "reasoning" || chunk.Item.Status == "incomplete" {
			return ErrResponse
		}
		if chunk.Item.Type == "message" {
			for _, part := range chunk.Item.Content {
				if part.Type != "output_text" {
					return ErrResponse
				}
			}
		}
	case "response.output_text.delta":
		var text string
		if json.Unmarshal(chunk.Delta, &text) != nil {
			return ErrResponse
		}
		return s.emit(text)
	case "response.completed":
		if chunk.Response.Status != "completed" {
			return ErrResponse
		}
		// The final snapshot often repeats the entire response. Only emit a
		// previously unseen suffix, and reject a contradictory snapshot.
		var final strings.Builder
		for _, item := range chunk.Response.Output {
			if item.Status != "" && item.Status != "completed" {
				return ErrResponse
			}
			if item.Type == "reasoning" {
				continue
			}
			if item.Type != "message" {
				return ErrResponse
			}
			for _, part := range item.Content {
				if part.Type != "output_text" {
					return ErrResponse
				}
				final.WriteString(part.Text)
			}
		}
		if final.Len() != 0 {
			suffix, ok := strings.CutPrefix(final.String(), s.text.String())
			if !ok || s.emit(suffix) != nil {
				return ErrResponse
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
