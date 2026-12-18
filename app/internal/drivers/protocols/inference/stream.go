package inference

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"agent_deck/internal/drivers/protocols/ir"
)

const maxResponse = 4 << 20

// Some compatible services ignore stream=true and return JSON, occasionally
// even with an SSE content type. Inspect the body on the original request.
func responseReader(body io.Reader) (*bufio.Reader, bool) {
	r := bufio.NewReader(body)
	for i := 0; i < 4096; i++ {
		b, err := r.Peek(1)
		if err != nil {
			break
		}
		switch b[0] {
		case ' ', '\t', '\n', '\r':
			r.Discard(1)
		case 0xef:
			prefix, _ := r.Peek(3)
			if i != 0 || string(prefix) != "\xef\xbb\xbf" {
				return r, false
			}
			r.Discard(3)
		default:
			return r, b[0] == '{'
		}
	}
	return r, false
}

type streamState struct {
	text          strings.Builder
	onText        func(string)
	usage         ir.Usage
	stopped, done bool
}

var streamDecoders = map[ir.ProtocolFamily]func(*streamState, string, []byte) error{
	ir.FamilyOpenAIChat: (*streamState).chat,
	ir.FamilyResponses:  (*streamState).responses,
	ir.FamilyAnthropic:  (*streamState).anthropic,
	ir.FamilyGemini:     (*streamState).gemini,
}

func (s *streamState) emit(text string) error {
	if text == "" {
		return nil
	}
	if s.stopped || s.done || s.text.Len()+len(text) > maxResponse {
		return ErrResponse
	}
	s.text.WriteString(text)
	s.onText(text)
	return nil
}

func present(v json.RawMessage) bool {
	return len(v) > 0 && !bytes.Equal(v, []byte("null"))
}

// A stream must close cleanly after the protocol's own completion signal.
// A well-formed text prefix alone is never a completed reply.
func readStream(ctx context.Context, body io.Reader, codec ir.Codec, onText func(string)) (string, int64, error) {
	family := codec.Family()
	decoder := streamDecoders[family]
	usage, _ := codec.(ir.StreamUsageExtractor)
	state := &streamState{onText: onText}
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
		if derr := decoder(state, event, raw); derr != nil {
			return derr
		}
		if usage != nil {
			usage.MergeStreamUsage(raw, &state.usage)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	})
	if ctx.Err() != nil {
		return "", 0, ctx.Err()
	}
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			return "", 0, apiErr
		}
		return "", 0, ErrResponse
	}
	completed := state.done || (family == ir.FamilyOpenAIChat && state.stopped)
	if !completed || strings.TrimSpace(state.text.String()) == "" {
		return "", 0, ErrResponse
	}
	return state.text.String(), state.usage.InputTokens + state.usage.OutputTokens, nil
}

// Bound the stream, each line and each assembled event separately. A blank
// line dispatches one SSE event, including multiple data fields and CRLF.
func readEvents(ctx context.Context, body io.Reader, consume func(string, []byte) error) error {
	reader := &io.LimitedReader{R: body, N: 16<<20 + 1}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 8192), maxResponse)
	var event string
	var data bytes.Buffer
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if reader.N <= 0 {
			return ErrResponse
		}
		line := scanner.Bytes()
		if len(line) == 0 {
			if data.Len() > 0 {
				if err := consume(event, bytes.TrimSpace(data.Bytes())); err != nil {
					return err
				}
				data.Reset()
			}
			event = ""
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "", "id", "retry":
		case "event":
			event = string(value)
		case "data":
			if data.Len()+len(value)+1 > maxResponse {
				return ErrResponse
			}
			data.Write(value)
			data.WriteByte('\n')
		default:
			return ErrResponse
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if scanner.Err() != nil || data.Len() > 0 || event != "" || reader.N <= 0 {
		return ErrResponse
	}
	return nil
}
