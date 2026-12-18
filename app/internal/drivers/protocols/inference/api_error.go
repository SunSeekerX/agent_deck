package inference

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"agent_deck/internal/drivers/protocols/kiro"
)

const (
	maxAPIErrorBody    = 8 << 10
	maxAPIErrorCodeLen = 64
	maxAPIErrorMsgLen  = 256
)

// ErrContextOverflow indicates the provider rejected the request because the
// prompt or payload exceeded the model's context window or request size limit.
var ErrContextOverflow = errors.New("context_overflow")

// APIError preserves structured provider error metadata from HTTP error
// responses and mid-stream error frames while remaining compatible with
// errors.Is(err, ErrResponse) and errors.Is(err, ErrContextOverflow).
type APIError struct {
	StatusCode      int
	Code            string
	Message         string
	ContextOverflow bool
}

// Error returns a compact, secret-free human-readable description including
// HTTP status code (when available), provider error code, and sanitized message.
func (e *APIError) Error() string {
	if e == nil {
		return ErrResponse.Error()
	}
	var meta []string
	if e.StatusCode > 0 {
		meta = append(meta, fmt.Sprintf("HTTP %d", e.StatusCode))
	}
	if e.Code != "" {
		meta = append(meta, e.Code)
	}
	if e.ContextOverflow && !strings.Contains(strings.ToLower(e.Code), "context_length_exceeded") &&
		!strings.Contains(strings.ToLower(e.Message), "context_length_exceeded") {
		meta = append(meta, "context_length_exceeded")
	}

	prefix := "model stream error"
	if e.StatusCode > 0 {
		prefix = "model API error"
	}
	if len(meta) > 0 {
		prefix += " (" + strings.Join(meta, ", ") + ")"
	}

	msg := e.Message
	if msg == "" && e.StatusCode > 0 {
		msg = http.StatusText(e.StatusCode)
	}
	if msg == "" {
		return prefix
	}
	return prefix + ": " + msg
}

// Unwrap preserves backward compatibility with errors.Is(err, ErrResponse).
func (e *APIError) Unwrap() error {
	return ErrResponse
}

// Is matches ErrResponse and, when ContextOverflow is set, ErrContextOverflow.
func (e *APIError) Is(target error) bool {
	if e == nil {
		return false
	}
	if target == ErrResponse {
		return true
	}
	if target == ErrContextOverflow && e.ContextOverflow {
		return true
	}
	return false
}

var apiContextOverflowSignals = []string{
	"context_length_exceeded",
	"context_window_exceeded",
	"prompt is too long",
	"prompt_too_long",
	"maximum context length",
	"too many tokens",
	"too many input tokens",
	"input is too long",
	"input_too_long",
	"input exceeds",
	"exceeds the maximum",
	"exceeds the context",
	"exceeds model context",
	"token limit",
	"max_tokens_exceeded",
	"request too large",
	"request_too_large",
	"payload too large",
	"request entity too large",
	"context window",
	"content_too_large",
	"contentlengthexceeded",
	"string_above_max_length",
	"reduce the length of the messages",
}

func parseHTTPAPIError(statusCode int, raw []byte) *APIError {
	return parseAPIError(statusCode, raw, "")
}

func parseStreamAPIError(raw []byte) *APIError {
	return parseAPIError(0, raw, "")
}

func parseKiroStreamAPIError(f *kiro.EventStreamFrame) *APIError {
	if f == nil {
		return &APIError{}
	}
	return parseAPIError(0, f.Payload, f.ExceptionType())
}

func parseAPIError(statusCode int, raw []byte, fallbackCode string) *APIError {
	if len(raw) > maxAPIErrorBody {
		raw = raw[:maxAPIErrorBody]
	}
	trimmed := bytes.TrimSpace(raw)

	var code, errType, statusText, msg string
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		code, errType, statusText, msg = extractJSONErrorFields(trimmed)
	} else if len(trimmed) > 0 {
		msg = extractPlainErrorText(trimmed)
	}

	resolvedCode := firstNonEmpty(code, errType, statusText, stripAWSNamespace(fallbackCode))
	overflow := isContextOverflowError(statusCode, resolvedCode, code, errType, statusText, fallbackCode, msg, string(trimmed))

	sanCode := sanitizeAPIErrorText(resolvedCode, maxAPIErrorCodeLen)
	sanMsg := sanitizeAPIErrorText(msg, maxAPIErrorMsgLen)
	if sanMsg == "" && statusCode > 0 {
		sanMsg = http.StatusText(statusCode)
	}

	return &APIError{
		StatusCode:      statusCode,
		Code:            sanCode,
		Message:         sanMsg,
		ContextOverflow: overflow,
	}
}

type jsonErrorDetail struct {
	Code             json.RawMessage `json:"code"`
	Type             string          `json:"type"`
	Status           string          `json:"status"`
	Message          string          `json:"message"`
	MessageCap       string          `json:"Message"`
	Detail           string          `json:"detail"`
	ErrorDescription string          `json:"error_description"`
	Reason           string          `json:"reason"`
}

func extractJSONErrorFields(trimmed []byte) (code, errType, statusText, msg string) {
	// Gemini :streamGenerateContent HTTP errors may wrap the object in a JSON array.
	if trimmed[0] == '[' {
		var items []json.RawMessage
		if json.Unmarshal(trimmed, &items) == nil && len(items) > 0 {
			first := bytes.TrimSpace(items[0])
			if len(first) > 0 && first[0] == '{' {
				trimmed = first
			}
		}
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", "", "", ""
	}

	var env struct {
		Type             string          `json:"type"`
		Code             json.RawMessage `json:"code"`
		Status           string          `json:"status"`
		AWSType          string          `json:"__type"`
		Message          string          `json:"message"`
		MessageCap       string          `json:"Message"`
		Detail           json.RawMessage `json:"detail"`
		ErrorDescription string          `json:"error_description"`
		Reason           string          `json:"reason"`
		Error            json.RawMessage `json:"error"`
		Response         *struct {
			Status string          `json:"status"`
			Error  json.RawMessage `json:"error"`
		} `json:"response"`
	}
	if json.Unmarshal(trimmed, &env) != nil {
		return "", "", "", extractPlainErrorText(trimmed)
	}

	inspectNested := func(raw json.RawMessage) {
		b := bytes.TrimSpace(raw)
		if len(b) == 0 || bytes.Equal(b, []byte("null")) {
			return
		}
		if b[0] == '"' {
			var s string
			if json.Unmarshal(b, &s) == nil && s != "" && msg == "" {
				msg = s
			}
			return
		}
		if b[0] != '{' {
			return
		}
		var d jsonErrorDetail
		if json.Unmarshal(b, &d) != nil {
			return
		}
		if c := rawStringCode(d.Code); c != "" && code == "" {
			code = c
		}
		if d.Type != "" && !isGenericEnvelopeType(d.Type) && errType == "" {
			errType = d.Type
		}
		if d.Status != "" && !isGenericEnvelopeStatus(d.Status) && statusText == "" {
			statusText = d.Status
		}
		if m := firstNonEmpty(d.Message, d.MessageCap, d.Detail, d.ErrorDescription, d.Reason); m != "" && msg == "" {
			msg = m
		}
		// Only fall back to a numeric code when no textual code/type/status was present.
		if code == "" && errType == "" && statusText == "" {
			if nc := rawNumericCode(d.Code); nc != "" {
				code = nc
			}
		}
	}

	// OpenAI Responses response.failed nests error under response.error.
	if env.Response != nil && present(env.Response.Error) {
		inspectNested(env.Response.Error)
	}
	if present(env.Error) {
		inspectNested(env.Error)
	}

	if code == "" {
		if c := rawStringCode(env.Code); c != "" {
			code = c
		}
	}
	if errType == "" {
		if t := stripAWSNamespace(env.AWSType); t != "" {
			errType = t
		} else if env.Type != "" && !isGenericEnvelopeType(env.Type) {
			errType = env.Type
		}
	}
	if statusText == "" && env.Status != "" && !isGenericEnvelopeStatus(env.Status) {
		statusText = env.Status
	}
	if msg == "" {
		detailStr := ""
		if b := bytes.TrimSpace(env.Detail); len(b) > 0 {
			if b[0] == '"' {
				_ = json.Unmarshal(b, &detailStr)
			} else if !bytes.Equal(b, []byte("null")) {
				detailStr = string(b)
			}
		}
		msg = firstNonEmpty(env.Message, env.MessageCap, detailStr, env.ErrorDescription, env.Reason)
	}
	if code == "" && errType == "" && statusText == "" {
		if nc := rawNumericCode(env.Code); nc != "" {
			code = nc
		}
	}
	return code, errType, statusText, msg
}

func rawStringCode(raw json.RawMessage) string {
	b := bytes.TrimSpace(raw)
	if len(b) < 2 || b[0] != '"' {
		return ""
	}
	var s string
	if json.Unmarshal(b, &s) == nil {
		return strings.TrimSpace(s)
	}
	return ""
}

func rawNumericCode(raw json.RawMessage) string {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) || b[0] == '"' || b[0] == '{' || b[0] == '[' {
		return ""
	}
	return string(b)
}

func isGenericEnvelopeType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "error", "response.failed":
		return true
	default:
		return false
	}
}

func isGenericEnvelopeStatus(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "failed", "error":
		return true
	default:
		return false
	}
}

func stripAWSNamespace(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.LastIndexByte(s, '#'); idx >= 0 && idx+1 < len(s) {
		return strings.TrimSpace(s[idx+1:])
	}
	return s
}

func extractPlainErrorText(raw []byte) string {
	s := string(raw)
	low := strings.ToLower(s)
	if strings.Contains(low, "<html") || strings.Contains(low, "<!doctype") {
		if start := strings.Index(low, "<title>"); start >= 0 {
			rest := s[start+len("<title>"):]
			if end := strings.Index(strings.ToLower(rest), "</title>"); end >= 0 {
				return strings.TrimSpace(rest[:end])
			}
		}
		return ""
	}
	return s
}

func isContextOverflowError(statusCode int, fields ...string) bool {
	if statusCode == http.StatusRequestEntityTooLarge {
		return true
	}
	for _, f := range fields {
		if f == "" {
			continue
		}
		low := strings.ToLower(f)
		for _, sig := range apiContextOverflowSignals {
			if strings.Contains(low, sig) {
				return true
			}
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func sanitizeAPIErrorText(s string, maxBytes int) string {
	if s == "" {
		return ""
	}
	// Replace control characters / invalid UTF-8 and collapse runs of whitespace.
	var b strings.Builder
	b.Grow(min(len(s), maxBytes+16))
	prevSpace := true
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == utf8.RuneError && size == 1 {
			continue
		}
		if r < 0x20 || r == 0x7f {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if r == ' ' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" {
		return ""
	}
	cleaned = redactAPIErrorSecrets(cleaned)
	return truncateUTF8(cleaned, maxBytes)
}

func redactAPIErrorSecrets(s string) string {
	words := strings.Split(s, " ")
	for i := 0; i < len(words); i++ {
		w := words[i]
		low := strings.ToLower(w)

		// Redact "Bearer <token>"
		if low == "bearer" && i+1 < len(words) {
			words[i+1] = "[REDACTED]"
			i++
			continue
		}
		// Redact "Authorization: Bearer <token>" / "Authorization: <value>" / "x-api-key: <value>"
		if (low == "authorization:" || low == "x-api-key:" || low == "x-goog-api-key:") && i+1 < len(words) {
			nextLow := strings.ToLower(words[i+1])
			if low == "authorization:" && (nextLow == "bearer" || nextLow == "basic") && i+2 < len(words) {
				words[i+2] = "[REDACTED]"
				i += 2
				continue
			}
			words[i+1] = "[REDACTED]"
			i++
			continue
		}
		// Redact inline key=value or query parameter secrets (e.g. ?key=..., api_key=...)
		if eq := strings.IndexByte(w, '='); eq > 0 && eq+1 < len(w) {
			keyPart := w[:eq]
			if sep := strings.LastIndexAny(keyPart, "?&"); sep >= 0 {
				keyPart = keyPart[sep+1:]
			}
			k := strings.ToLower(strings.Trim(keyPart, `"'?,&{[`))
			if k == "api_key" || k == "apikey" || k == "key" || k == "access_token" || k == "token" || k == "authorization" {
				words[i] = w[:eq+1] + "[REDACTED]"
				continue
			}
		}
		// Redact recognizable API key prefixes
		core := strings.Trim(w, `"'.,;:()[]{}`)
		if looksLikeSecretToken(core) {
			words[i] = "[REDACTED]"
		}
	}
	return strings.Join(words, " ")
}

func looksLikeSecretToken(tok string) bool {
	switch {
	case strings.HasPrefix(tok, "sk-") && len(tok) >= 16:
		return true
	case strings.HasPrefix(tok, "AIza") && len(tok) >= 20:
		return true
	case strings.HasPrefix(tok, "AKIA") && len(tok) >= 16:
		return true
	case (strings.HasPrefix(tok, "ghp_") || strings.HasPrefix(tok, "gho_")) && len(tok) >= 20:
		return true
	default:
		return false
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	const ellipsis = "..."
	limit := maxBytes - len(ellipsis)
	if limit <= 0 {
		limit = maxBytes
	}
	cut := 0
	for i := range s {
		if i > limit {
			break
		}
		cut = i
	}
	if cut == 0 {
		return ellipsis
	}
	return strings.TrimRight(s[:cut], " ") + ellipsis
}

func wrapErrorRaw(raw json.RawMessage) []byte {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 {
		return nil
	}
	buf := make([]byte, 0, len(b)+10)
	buf = append(buf, `{"error":`...)
	buf = append(buf, b...)
	buf = append(buf, '}')
	return buf
}
