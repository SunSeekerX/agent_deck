package registry

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"agent_deck/internal/kit/i18n"
)

const (
	CodexCatalogVersion = "0.179.0"

	// CodexCatalogMaxResponseBytes caps /models catalog responses across all model fetchers.
	// Large relay groups with 50+ Codex templates exceed 4 MiB uncompressed.
	CodexCatalogMaxResponseBytes = 16 << 20

	codexDefaultEffectiveWindowPercent = 95
	codexMinContextWindowTokens        = 4096
	codexMaxContextWindowTokens        = 2000000
	codexLongContextTierThreshold      = 272000
)

// Codex decodes the entire catalog before filtering its picker.
type CodexCatalogModel struct {
	Slug       string   `json:"slug"`
	Name       *string  `json:"display_name"`
	Visibility string   `json:"visibility"`
	API        *bool    `json:"supported_in_api"`
	Priority   *int32   `json:"priority"`
	Shell      string   `json:"shell_type"`
	Verbosity  *bool    `json:"support_verbosity"`
	Tools      []string `json:"experimental_supported_tools"`
	Truncation *struct {
		Mode  string  `json:"mode"`
		Limit *uint64 `json:"limit"`
	} `json:"truncation_policy"`
	Levels []struct {
		Effort      string  `json:"effort"`
		Description *string `json:"description"`
	} `json:"supported_reasoning_levels"`
	Instructions *string `json:"base_instructions"`
	Messages     *struct {
		Template *string `json:"instructions_template"`
	} `json:"model_messages"`
	CodexWindow
}

type CodexWindow struct {
	ContextWindow                 int64  `json:"context_window"`
	MaxContextWindow              int64  `json:"max_context_window"`
	EffectiveContextWindowPercent int64  `json:"effective_context_window_percent"`
	AutoCompactTokenLimit         *int64 `json:"auto_compact_token_limit"`
}

func (w CodexWindow) EffectivePercent() int64 {
	if w.EffectiveContextWindowPercent > 0 && w.EffectiveContextWindowPercent <= 100 {
		return w.EffectiveContextWindowPercent
	}
	return codexDefaultEffectiveWindowPercent
}

// Codex only clamps an override when the catalog supplies max_context_window.
func (w CodexWindow) Resolve(raw string) int64 {
	if raw == "" {
		if w.ContextWindow > 0 {
			return w.ContextWindow
		}
		return w.MaxContextWindow
	}
	n, _ := ParseCodexContextWindowInt(raw)
	if w.MaxContextWindow > 0 {
		return min(n, w.MaxContextWindow)
	}
	return n
}

func (w CodexWindow) DefaultUsableWindow() int64 {
	return w.Usable("")
}

func (w CodexWindow) MaxUsableWindow() int64 {
	if w.MaxContextWindow == 0 {
		return w.DefaultUsableWindow()
	}
	return CodexUsableWindowTokens(w.MaxContextWindow, w.EffectivePercent())
}

func (w CodexWindow) Usable(raw string) int64 {
	return CodexUsableWindowTokens(w.Resolve(raw), w.EffectivePercent())
}

func (w CodexWindow) DefaultCompactLimit(raw string) int64 {
	limit := w.Resolve(raw) * 9 / 10
	if w.AutoCompactTokenLimit != nil && (limit == 0 || *w.AutoCompactTokenLimit < limit) {
		return *w.AutoCompactTokenLimit
	}
	return limit
}

// CodexUsableWindowTokens converts a raw context window into the usable token window shown by Codex CLI.
func CodexUsableWindowTokens(rawWindow, effectivePercent int64) int64 {
	if rawWindow <= 0 {
		return 0
	}
	pct := effectivePercent
	if pct <= 0 || pct > 100 {
		pct = codexDefaultEffectiveWindowPercent
	}
	return rawWindow * pct / 100
}

// FormatCodexTokensShort formats a token count compactly to match Codex CLI status display (e.g. 258K, 828K, 1M).
func FormatCodexTokensShort(tokens int64) string {
	if tokens <= 0 {
		return ""
	}
	if tokens >= 1000000 && tokens%1000000 == 0 {
		return fmt.Sprintf("%dM", tokens/1000000)
	}
	if tokens >= 1000 {
		return fmt.Sprintf("%dK", (tokens+500)/1000)
	}
	return strconv.FormatInt(tokens, 10)
}

// NormalizeCodexContextWindow validates and canonicalizes a Codex model_context_window input.
// An empty string clears the override and restores the model catalog default.
func NormalizeCodexContextWindow(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	upper := strings.ToUpper(trimmed)
	var tokens int64
	if strings.HasSuffix(upper, "K") || strings.HasSuffix(upper, "M") {
		unit := upper[len(upper)-1]
		numStr := strings.TrimSpace(upper[:len(upper)-1])
		v, err := strconv.ParseFloat(numStr, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return "", i18n.NewError("t_err_codex_context_window_invalid", "Invalid context window. Enter an integer between 4096 and 2000000 (or shorthand like 872K, 1M).", nil, nil)
		}
		mult := 1000.0
		if unit == 'M' {
			mult = 1000000.0
		}
		tokens = int64(math.Round(v * mult))
	} else {
		parsed, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return "", i18n.NewError("t_err_codex_context_window_invalid", "Invalid context window. Enter an integer between 4096 and 2000000 (or shorthand like 872K, 1M).", nil, nil)
		}
		tokens = parsed
	}
	if tokens < codexMinContextWindowTokens || tokens > codexMaxContextWindowTokens {
		return "", i18n.NewError("t_err_codex_context_window_invalid", "Invalid context window. Enter an integer between 4096 and 2000000 (or shorthand like 872K, 1M).", nil, nil)
	}
	return strconv.FormatInt(tokens, 10), nil
}

// ParseCodexContextWindowInt parses a normalized or shorthand Codex context window into int64 tokens.
func ParseCodexContextWindowInt(raw string) (int64, bool) {
	norm, err := NormalizeCodexContextWindow(raw)
	if err != nil || norm == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(norm, 10, 64)
	return n, err == nil && n > 0
}

// CodexContextWindowPresetMatches reports whether a raw input matches a preset token value.
func CodexContextWindowPresetMatches(currentRaw, presetVal string) bool {
	curTrim := strings.TrimSpace(currentRaw)
	preTrim := strings.TrimSpace(presetVal)
	if curTrim == "" && preTrim == "" {
		return true
	}
	if curTrim == "" || preTrim == "" {
		return false
	}
	curNorm, err1 := NormalizeCodexContextWindow(curTrim)
	preNorm, err2 := NormalizeCodexContextWindow(preTrim)
	if err1 != nil || err2 != nil {
		return strings.EqualFold(curTrim, preTrim)
	}
	return curNorm == preNorm
}

type CodexWindowPreset struct {
	ID, Value, Label string
}

func (w CodexWindow) Presets() []CodexWindowPreset {
	items := []CodexWindowPreset{{"catalog", "", i18n.T("t_agents_ctxwin_preset_catalog")}}
	switch {
	case w.MaxContextWindow <= 0:
		items = append(items, CodexWindowPreset{"872k", "872000", "872K"})
	case w.MaxContextWindow > w.Resolve("") && w.MaxContextWindow >= codexMinContextWindowTokens && w.MaxContextWindow <= codexMaxContextWindowTokens:
		items = append(items, CodexWindowPreset{"unlock", strconv.FormatInt(w.MaxContextWindow, 10),
			i18n.Tf("t_agents_ctxwin_preset_unlock_fmt", i18n.Args{"window": FormatCodexTokensShort(w.MaxContextWindow)})})
	}
	if w.MaxContextWindow <= 0 || w.MaxContextWindow > 1000000 {
		items = append(items, CodexWindowPreset{"1m", "1000000", i18n.T("t_agents_ctxwin_preset_1m")})
	}
	return items
}

func (w CodexWindow) ExceedsStandardTier(raw string) bool {
	return raw != "" && w.Resolve(raw) > codexLongContextTierThreshold
}

func (w CodexWindow) CompactConflict(windowRaw, compactRaw string) bool {
	win := w.Resolve(windowRaw)
	if win <= 0 {
		return false
	}
	if compactRaw == "" {
		return w.DefaultCompactLimit(windowRaw)*2 < win
	}
	spec, _ := LookupAutoCompactSpec("codex")
	norm, err := NormalizeAutoCompactValue(spec, compactRaw)
	if err != nil {
		return false
	}
	compact, err := strconv.ParseInt(norm, 10, 64)
	return err == nil && compact > 0 && compact*2 < win
}

var ErrModelsResponseTooLarge = i18n.NewError("t_err_models_response_too_large", "Model list response exceeds the maximum supported size (16 MB).", nil, nil)

func ReadModelsResponse(body io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(body, CodexCatalogMaxResponseBytes+1))
	if len(raw) > CodexCatalogMaxResponseBytes {
		return nil, ErrModelsResponseTooLarge
	}
	return raw, err
}

func ParseCodexCatalog(raw []byte) ([]CodexCatalogModel, bool) {
	var doc struct {
		Models []CodexCatalogModel `json:"models"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Models == nil {
		return nil, false
	}
	visible := doc.Models[:0]
	for _, m := range doc.Models {
		if m.Slug == "" || m.Name == nil || m.API == nil || m.Priority == nil || m.Shell == "" || m.Verbosity == nil || m.Tools == nil || m.Levels == nil ||
			m.Truncation == nil || m.Truncation.Limit == nil || (m.Truncation.Mode != "tokens" && m.Truncation.Mode != "bytes") ||
			(m.Instructions == nil && (m.Messages == nil || m.Messages.Template == nil)) {
			return nil, false
		}
		switch m.Shell {
		case "default", "local", "shell_command", "unified_exec", "disabled":
		default:
			return nil, false
		}
		for _, level := range m.Levels {
			if level.Effort == "" || level.Description == nil {
				return nil, false
			}
		}
		switch m.Visibility {
		case "list":
			if *m.API {
				visible = append(visible, m)
			}
		case "hide", "none":
		default:
			return nil, false
		}
	}
	sort.SliceStable(visible, func(i, j int) bool { return *visible[i].Priority < *visible[j].Priority })
	return visible, true
}

func CodexCatalogProbeURL(raw, version string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	q := u.Query()
	q.Set("client_version", version)
	u.RawQuery = q.Encode()
	return u.String()
}

func SameModelEndpoint(a, b string) bool {
	normalize := func(raw string) string {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			return raw
		}
		u.Host = strings.ToLower(u.Host)
		u.Path = strings.TrimRight(u.Path, "/")
		u.RawPath = strings.TrimRight(u.RawPath, "/")
		return u.String()
	}
	return normalize(a) == normalize(b)
}
