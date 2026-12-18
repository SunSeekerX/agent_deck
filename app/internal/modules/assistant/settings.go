package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
)

const (
	SendKeyEnter     = "enter"
	SendKeyCtrlEnter = "ctrl_enter"

	MaxStepsUnlimited       = -1
	UnlimitedStepsSafetyCap = 256

	DefaultMaxSteps      = 64
	MaxAllowedSteps      = 256
	DefaultContextTurns  = 12
	MaxContextTurns      = 100
	MaxRequestImages     = 8
	MaxSystemPromptBytes = 8192
	MaxCustomTools       = 32
	MaxCustomToolParams  = 24
	maxSettingsFileBytes = 1 << 20
)

var (
	customToolNameRe    = regexp.MustCompile(`^[a-z][a-z0-9_]{1,47}$`)
	customToolParamRe   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,47}$`)
	customPlaceholderRe = regexp.MustCompile(`\{\{([a-zA-Z][a-zA-Z0-9_]{0,47})\}\}`)
)

// CustomToolParam defines one named string input for a user-defined custom tool.
type CustomToolParam struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// CustomToolSpec describes a user-configured local command or HTTP tool exposed to the Harness.
type CustomToolSpec struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"` // ^[a-z][a-z0-9_]{1,47}$ (cannot shadow built-in tool names)
	Description  string            `json:"description"`
	Kind         string            `json:"kind"` // "command" | "http"
	Command      string            `json:"command,omitempty"`
	Method       string            `json:"method,omitempty"` // GET | POST (default GET)
	URL          string            `json:"url,omitempty"`
	BodyTemplate string            `json:"body_template,omitempty"`
	Params       []CustomToolParam `json:"params,omitempty"`
	Risk         RiskLevel         `json:"risk,omitempty"` // default RiskExec for command, RiskExternal for POST / RiskRead for GET
	Enabled      bool              `json:"enabled"`
}

// Settings holds persisted user preferences for the native Assistant Harness.
// No credentials or secrets are stored here.
type Settings struct {
	DefaultEngine       string           `json:"default_engine,omitempty"`
	DefaultReviewer     string           `json:"default_reviewer,omitempty"`
	PermissionMode      PermissionMode   `json:"permission_mode,omitempty"`
	Reasoning           ReasoningLevel   `json:"reasoning,omitempty"`
	DefaultWorkDir      string           `json:"default_work_dir,omitempty"`
	SendKey             string           `json:"send_key,omitempty"`      // "enter" (default) | "ctrl_enter"
	SystemPrompt        string           `json:"system_prompt,omitempty"` // <= 8192 bytes
	MaxSteps            int              `json:"max_steps,omitempty"`     // default 64; allowed -1 (unlimited up to 256) or 1..256
	ContextTurns        int              `json:"context_turns,omitempty"` // default -1 (full model window); allowed -1 or 1..100
	ExpandThinking      bool             `json:"expand_thinking,omitempty"`
	AllowCLIDelegate    bool             `json:"allow_cli_delegate,omitempty"`
	DisableCLIDelegate  bool             `json:"disable_cli_delegate,omitempty"`
	DisableAutoCompact  bool             `json:"disable_auto_compact,omitempty"`
	DisableProjectRules bool             `json:"disable_project_rules,omitempty"`
	DisableMemory       bool             `json:"disable_memory,omitempty"`
	DisableMCPBridge       bool             `json:"disable_mcp_bridge,omitempty"`
	DisableHooks           bool             `json:"disable_hooks,omitempty"`
	DisableLocalAgentReuse bool             `json:"disable_local_agent_reuse,omitempty"`
	DisabledToolGroups     []string         `json:"disabled_tool_groups,omitempty"`
	DisabledTools       []string         `json:"disabled_tools,omitempty"`
	CustomTools         []CustomToolSpec `json:"custom_tools,omitempty"`
}

// CLIDelegateEnabled reports whether the native Harness is allowed to call delegate_cli.
func (s Settings) CLIDelegateEnabled() bool { return !s.DisableCLIDelegate }

// AutoCompactEnabled reports whether automatic context compaction is active.
func (s Settings) AutoCompactEnabled() bool { return !s.DisableAutoCompact }

// ProjectRulesEnabled reports whether cascading AGENTS.md/CLAUDE.md injection is active.
func (s Settings) ProjectRulesEnabled() bool { return !s.DisableProjectRules }

// MemoryEnabled reports whether cross-session persistent MEMORY.md prompt and tools are active.
func (s Settings) MemoryEnabled() bool { return !s.DisableMemory }

// MCPBridgeEnabled reports whether native MCP server tools are exposed to the Harness.
func (s Settings) MCPBridgeEnabled() bool { return !s.DisableMCPBridge }

// HooksEnabled reports whether lifecycle command hooks (PreToolUse/PostToolUse/Stop) are active.
func (s Settings) HooksEnabled() bool { return !s.DisableHooks }

// LocalAgentReuseEnabled reports whether local installed Agent API configs are exposed to the Assistant.
func (s Settings) LocalAgentReuseEnabled() bool { return !s.DisableLocalAgentReuse }

// DefaultSettings returns the canonical out-of-the-box Assistant settings (max power, full freedom).
func DefaultSettings() Settings {
	return Settings{
		PermissionMode:   PermAuto,
		Reasoning:        ReasoningAuto,
		SendKey:          SendKeyEnter,
		MaxSteps:         MaxStepsUnlimited,
		ContextTurns:     ContextTurnsUnlimited,
		AllowCLIDelegate: true,
	}
}

// FailSafeSettings returns locked-down safe settings engaged whenever an existing
// settings.json cannot be read or parsed, preventing silent reset to PermAuto/YOLO defaults.
func FailSafeSettings() Settings {
	return Settings{
		PermissionMode:     PermSafe,
		Reasoning:          ReasoningAuto,
		SendKey:            SendKeyEnter,
		MaxSteps:           DefaultMaxSteps,
		ContextTurns:       DefaultContextTurns,
		AllowCLIDelegate:   false,
		DisableCLIDelegate: true,
		DisableMCPBridge:       true,
		DisableHooks:           true,
		DisableLocalAgentReuse: true,
		DisabledToolGroups:     BuiltinToolGroups(),
	}
}

// BuiltinToolGroups returns the toggleable built-in Harness tool groups in display order.
func BuiltinToolGroups() []string {
	return []string{"files", "web", "shell", "subagent", "schedule", "notify"}
}

// ToolGroupOf maps a built-in Harness tool name to its group identifier, or "" if unknown.
func ToolGroupOf(toolName string) string {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "list_dir", "read_file", "search_files", "glob", "write_file", "edit_file", "multi_edit", "read_image", "organize_folder", "export_artifact":
		return "files"
	case "fetch_web", "web_search", "submit_web_form":
		return "web"
	case "run_command", "job_start", "job_list", "job_output", "job_kill":
		return "shell"
	case "spawn_subagent", "team_task_create", "team_task_list", "team_task_update":
		return "subagent"
	case "propose_schedule", "list_schedules":
		return "schedule"
	case "send_notification":
		return "notify"
	case "delegate_cli":
		return "cli"
	default:
		return ""
	}
}

func isKnownToolGroup(g string) bool {
	switch g {
	case "files", "web", "shell", "subagent", "schedule", "notify":
		return true
	}
	return false
}

func isCoreHarnessBuiltin(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "enter_plan_mode", "exit_plan_mode", "todo_write", "ask_user_question",
		"memory_read", "memory_write", "memory_search", "use_skill":
		return true
	}
	return false
}

func isBuiltinToolName(name string) bool {
	return ToolGroupOf(name) != "" || isCoreHarnessBuiltin(name)
}

func isValidRiskLevel(r RiskLevel) bool {
	switch r {
	case RiskRead, RiskWrite, RiskExec, RiskExternal:
		return true
	}
	return false
}

// EffectiveRisk resolves the default risk classification for a custom tool.
func (ct CustomToolSpec) EffectiveRisk() RiskLevel {
	if isValidRiskLevel(ct.Risk) {
		return ct.Risk
	}
	switch strings.ToLower(strings.TrimSpace(ct.Kind)) {
	case "command":
		return RiskExec
	case "http":
		if strings.EqualFold(strings.TrimSpace(ct.Method), "POST") {
			return RiskExternal
		}
		return RiskRead
	default:
		return RiskExternal
	}
}

// Normalized returns a cleaned copy of ct with trimmed fields and default Method/Risk populated.
func (ct CustomToolSpec) Normalized() CustomToolSpec {
	out := ct
	out.ID = strings.TrimSpace(out.ID)
	out.Name = strings.TrimSpace(out.Name)
	out.Description = capUTF8Bytes(strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(out.Description, ""), "\x00", "")), 1024)
	out.Kind = strings.ToLower(strings.TrimSpace(out.Kind))
	out.Command = strings.TrimSpace(out.Command)
	out.URL = strings.TrimSpace(out.URL)
	out.BodyTemplate = strings.TrimSpace(out.BodyTemplate)
	switch out.Kind {
	case "command":
		out.Method = ""
		out.URL = ""
		out.BodyTemplate = ""
	case "http":
		out.Command = ""
		out.Method = strings.ToUpper(strings.TrimSpace(out.Method))
		if out.Method == "" {
			out.Method = "GET"
		}
	}
	if out.ID == "" && out.Name != "" {
		out.ID = out.Name
	}
	if len(out.Params) > 0 {
		params := make([]CustomToolParam, 0, len(out.Params))
		for _, p := range out.Params {
			p.Name = strings.TrimSpace(p.Name)
			p.Description = capUTF8Bytes(strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(p.Description, ""), "\x00", "")), 512)
			params = append(params, p)
		}
		out.Params = params
	} else {
		out.Params = nil
	}
	if out.Risk == "" || !isValidRiskLevel(out.Risk) {
		out.Risk = out.EffectiveRisk()
	}
	return out
}

// ValidateCustomTool checks a CustomToolSpec for naming, safety, and structural correctness.
func ValidateCustomTool(ct CustomToolSpec) error {
	if !customToolNameRe.MatchString(ct.Name) {
		return fmt.Errorf("%w: tool name must match ^[a-z][a-z0-9_]{1,47}$", ErrInput)
	}
	if isBuiltinToolName(ct.Name) {
		return fmt.Errorf("%w: tool name %q collides with built-in tool", ErrInput, ct.Name)
	}
	desc := strings.TrimSpace(ct.Description)
	if desc == "" || len(desc) > 1024 || !utf8.ValidString(desc) || strings.IndexByte(desc, 0) >= 0 {
		return fmt.Errorf("%w: tool description is required and must be valid UTF-8", ErrInput)
	}
	if ct.Risk != "" && !isValidRiskLevel(ct.Risk) {
		return fmt.Errorf("%w: invalid risk level %q", ErrInput, ct.Risk)
	}
	if len(ct.Params) > MaxCustomToolParams {
		return fmt.Errorf("%w: too many parameters (max %d)", ErrLimit, MaxCustomToolParams)
	}
	seenParam := make(map[string]bool, len(ct.Params))
	for _, p := range ct.Params {
		if !customToolParamRe.MatchString(p.Name) {
			return fmt.Errorf("%w: invalid parameter name %q", ErrInput, p.Name)
		}
		upper := strings.ToUpper(p.Name)
		if seenParam[upper] {
			return fmt.Errorf("%w: duplicate parameter name %q", ErrInput, p.Name)
		}
		seenParam[upper] = true
		if len(p.Description) > 512 || !utf8.ValidString(p.Description) || strings.IndexByte(p.Description, 0) >= 0 {
			return fmt.Errorf("%w: invalid description for parameter %q", ErrInput, p.Name)
		}
	}

	switch strings.ToLower(strings.TrimSpace(ct.Kind)) {
	case "command":
		cmd := strings.TrimSpace(ct.Command)
		if cmd == "" || len(cmd) > maxExecCommandLen || !utf8.ValidString(cmd) || strings.IndexByte(cmd, 0) >= 0 {
			return fmt.Errorf("%w: command is required and must be valid UTF-8", ErrInput)
		}
	case "http":
		method := strings.ToUpper(strings.TrimSpace(ct.Method))
		if method != "" && method != "GET" && method != "POST" {
			return fmt.Errorf("%w: HTTP method must be GET or POST", ErrInput)
		}
		if _, _, err := validateCustomToolURL(strings.TrimSpace(ct.URL)); err != nil {
			return fmt.Errorf("%w: %v", ErrInput, err)
		}
		if len(ct.BodyTemplate) > 16384 || !utf8.ValidString(ct.BodyTemplate) || strings.IndexByte(ct.BodyTemplate, 0) >= 0 {
			return fmt.Errorf("%w: invalid body template", ErrInput)
		}
	default:
		return fmt.Errorf("%w: tool kind must be command or http", ErrInput)
	}
	return nil
}

// validateCustomToolURL verifies that raw is either a public https:// URL or a loopback http(s):// URL,
// and ensures template placeholders {{...}} never appear in the scheme or authority (host/port).
func validateCustomToolURL(raw string) (*url.URL, bool, error) {
	if raw == "" || len(raw) > 4096 || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\\\r\n\t\x00") {
		return nil, false, errors.New("URL must be a valid single-line HTTPS or localhost URL")
	}
	sep := strings.Index(raw, "://")
	if sep <= 0 {
		return nil, false, errors.New("URL must include http:// or https:// scheme")
	}
	schemePart := raw[:sep]
	if strings.ContainsAny(schemePart, "{}") {
		return nil, false, errors.New("placeholders are not allowed in URL scheme")
	}
	rest := raw[sep+3:]
	authEnd := strings.IndexAny(rest, "/?#")
	var authorityPart, tailPart string
	if authEnd < 0 {
		authorityPart = rest
	} else {
		authorityPart = rest[:authEnd]
		tailPart = rest[authEnd:]
	}
	if authorityPart == "" || strings.ContainsAny(authorityPart, "{}@") {
		return nil, false, errors.New("placeholders and credentials are not allowed in URL host")
	}
	sanitizedTail := customPlaceholderRe.ReplaceAllString(tailPart, "x")
	sanitized := schemePart + "://" + authorityPart + sanitizedTail

	u, err := url.Parse(sanitized)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return nil, false, errors.New("malformed URL")
	}
	if port := u.Port(); port != "" {
		if n, perr := strconv.ParseUint(port, 10, 16); perr != nil || n == 0 {
			return nil, false, errors.New("invalid URL port")
		}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	isLoopback := host == "localhost"
	if !isLoopback {
		if ip, perr := netip.ParseAddr(host); perr == nil && ip.Zone() == "" && ip.Unmap().IsLoopback() {
			isLoopback = true
		}
	}
	if isLoopback {
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, false, errors.New("localhost URL must use http:// or https://")
		}
		return u, true, nil
	}
	if u.Scheme != "https" {
		return nil, false, errors.New("remote endpoint URL must use https://")
	}
	pub, err := publicURL(sanitized)
	if err != nil {
		return nil, false, errors.New("endpoint URL must be a public https:// host or localhost")
	}
	return pub, false, nil
}

// IsToolGroupEnabled reports whether a built-in tool group (or "cli") is currently enabled.
func (s Settings) IsToolGroupEnabled(group string) bool {
	g := strings.ToLower(strings.TrimSpace(group))
	if g == "cli" {
		return !s.DisableCLIDelegate
	}
	if !isKnownToolGroup(g) {
		return false
	}
	for _, d := range s.DisabledToolGroups {
		if strings.EqualFold(strings.TrimSpace(d), g) {
			return false
		}
	}
	return true
}

// SetToolGroupEnabled returns a copy of s with the specified built-in group toggled on or off.
func (s Settings) SetToolGroupEnabled(group string, on bool) Settings {
	g := strings.ToLower(strings.TrimSpace(group))
	if g == "cli" {
		s.DisableCLIDelegate = !on
		s.AllowCLIDelegate = on
		return s
	}
	if !isKnownToolGroup(g) {
		return s
	}
	disabled := make(map[string]bool, len(s.DisabledToolGroups)+1)
	for _, d := range s.DisabledToolGroups {
		norm := strings.ToLower(strings.TrimSpace(d))
		if isKnownToolGroup(norm) {
			disabled[norm] = true
		}
	}
	if on {
		delete(disabled, g)
	} else {
		disabled[g] = true
	}
	var out []string
	for _, grp := range BuiltinToolGroups() {
		if disabled[grp] {
			out = append(out, grp)
		}
	}
	s.DisabledToolGroups = out
	return s
}

// ValidateStrict validates an already-persisted Settings payload strictly so
// an existing settings.json with missing/invalid permission_mode or malformed
// fields cannot silently fall back to PermAuto (YOLO) defaults.
func (s Settings) ValidateStrict() error {
	switch s.PermissionMode {
	case PermSafe, PermWriteConfirm, PermAuto:
	default:
		return fmt.Errorf("%w: missing or invalid permission_mode %q", ErrInput, s.PermissionMode)
	}
	if s.Reasoning != "" && !s.Reasoning.Valid() {
		return fmt.Errorf("%w: invalid reasoning level %q", ErrInput, s.Reasoning)
	}
	if s.SendKey != "" && s.SendKey != SendKeyEnter && s.SendKey != SendKeyCtrlEnter {
		return fmt.Errorf("%w: invalid send_key %q", ErrInput, s.SendKey)
	}
	if (s.MaxSteps < 0 && s.MaxSteps != MaxStepsUnlimited) || s.MaxSteps > MaxAllowedSteps {
		return fmt.Errorf("%w: invalid max_steps %d", ErrLimit, s.MaxSteps)
	}
	if (s.ContextTurns < 0 && s.ContextTurns != ContextTurnsUnlimited) || s.ContextTurns > MaxContextTurns {
		return fmt.Errorf("%w: invalid context_turns %d", ErrLimit, s.ContextTurns)
	}
	if len(s.SystemPrompt) > MaxSystemPromptBytes || !utf8.ValidString(s.SystemPrompt) || strings.IndexByte(s.SystemPrompt, 0) >= 0 {
		return fmt.Errorf("%w: invalid system_prompt", ErrLimit)
	}
	if len(s.DisabledToolGroups) > 16 {
		return fmt.Errorf("%w: too many disabled_tool_groups (%d)", ErrLimit, len(s.DisabledToolGroups))
	}
	for _, g := range s.DisabledToolGroups {
		norm := strings.ToLower(strings.TrimSpace(g))
		if !isKnownToolGroup(norm) {
			return fmt.Errorf("%w: unknown disabled_tool_groups entry %q", ErrInput, g)
		}
	}
	if len(s.DisabledTools) > 64 {
		return fmt.Errorf("%w: too many disabled_tools (%d)", ErrLimit, len(s.DisabledTools))
	}
	for _, name := range s.DisabledTools {
		norm := strings.ToLower(strings.TrimSpace(name))
		if !isBuiltinToolName(norm) {
			return fmt.Errorf("%w: unknown disabled_tools entry %q", ErrInput, name)
		}
	}
	if len(s.CustomTools) > MaxCustomTools {
		return fmt.Errorf("%w: too many custom_tools (%d)", ErrLimit, len(s.CustomTools))
	}
	seenCustom := make(map[string]bool, len(s.CustomTools))
	for _, ct := range s.CustomTools {
		if err := ValidateCustomTool(ct); err != nil {
			return fmt.Errorf("invalid custom tool %q: %w", ct.Name, err)
		}
		if seenCustom[ct.Name] {
			return fmt.Errorf("%w: duplicate custom tool %q", ErrInput, ct.Name)
		}
		seenCustom[ct.Name] = true
	}
	return nil
}

// Normalized validates and clamps every Settings field to safe defaults without mutating caller slices.
func (s Settings) Normalized() Settings {
	out := s
	out.DefaultEngine = capUTF8Bytes(strings.TrimSpace(out.DefaultEngine), 256)
	out.DefaultReviewer = capUTF8Bytes(strings.TrimSpace(out.DefaultReviewer), 256)

	if out.PermissionMode == "" || !out.PermissionMode.Valid() {
		out.PermissionMode = PermAuto
	}
	if out.Reasoning == "" || !out.Reasoning.Valid() {
		out.Reasoning = ReasoningAuto
	}

	out.DefaultWorkDir = strings.TrimSpace(out.DefaultWorkDir)
	if out.DefaultWorkDir != "" && (!filepath.IsAbs(out.DefaultWorkDir) || len(out.DefaultWorkDir) > 4096 || strings.IndexByte(out.DefaultWorkDir, 0) >= 0) {
		out.DefaultWorkDir = ""
	}

	switch out.SendKey {
	case SendKeyEnter, SendKeyCtrlEnter:
	default:
		out.SendKey = SendKeyEnter
	}

	sp := strings.ReplaceAll(strings.ToValidUTF8(out.SystemPrompt, ""), "\x00", "")
	out.SystemPrompt = strings.TrimSpace(capUTF8Bytes(strings.TrimSpace(sp), MaxSystemPromptBytes))

	out.MaxSteps = normalizeMaxSteps(out.MaxSteps)
	out.ContextTurns = normalizeContextTurns(out.ContextTurns)
	out.AllowCLIDelegate = !out.DisableCLIDelegate

	if len(out.DisabledToolGroups) > 0 {
		disabled := make(map[string]bool, len(out.DisabledToolGroups))
		for _, g := range out.DisabledToolGroups {
			norm := strings.ToLower(strings.TrimSpace(g))
			if isKnownToolGroup(norm) {
				disabled[norm] = true
			}
		}
		var groups []string
		for _, grp := range BuiltinToolGroups() {
			if disabled[grp] {
				groups = append(groups, grp)
			}
		}
		out.DisabledToolGroups = groups
	} else {
		out.DisabledToolGroups = nil
	}

	if len(out.DisabledTools) > 0 {
		seen := make(map[string]bool, len(out.DisabledTools))
		var tools []string
		for _, name := range out.DisabledTools {
			norm := strings.ToLower(strings.TrimSpace(name))
			if isBuiltinToolName(norm) && !seen[norm] {
				seen[norm] = true
				tools = append(tools, norm)
			}
		}
		slices.Sort(tools)
		out.DisabledTools = tools
	} else {
		out.DisabledTools = nil
	}

	if len(out.CustomTools) > 0 {
		seen := make(map[string]bool, len(out.CustomTools))
		var cleaned []CustomToolSpec
		for _, ct := range out.CustomTools {
			norm := ct.Normalized()
			if ValidateCustomTool(norm) != nil || seen[norm.Name] {
				continue
			}
			seen[norm.Name] = true
			cleaned = append(cleaned, norm)
			if len(cleaned) >= MaxCustomTools {
				break
			}
		}
		out.CustomTools = cleaned
	} else {
		out.CustomTools = nil
	}

	return out
}

func normalizeMaxSteps(n int) int {
	if n == MaxStepsUnlimited || n <= 0 {
		return MaxStepsUnlimited
	}
	if n > MaxAllowedSteps {
		return MaxAllowedSteps
	}
	return n
}

func effectiveMaxSteps(n int) int {
	if n == MaxStepsUnlimited || n <= 0 {
		return UnlimitedStepsSafetyCap
	}
	if n > MaxAllowedSteps {
		return MaxAllowedSteps
	}
	return n
}

func normalizeContextTurns(n int) int {
	if n == ContextTurnsUnlimited || n <= 0 {
		return ContextTurnsUnlimited
	}
	if n > MaxContextTurns {
		return MaxContextTurns
	}
	return n
}

func effectiveContextTurns(n int) int {
	if n <= 0 {
		return DefaultContextTurns
	}
	if n > MaxContextTurns {
		return MaxContextTurns
	}
	return n
}

func capUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func cloneCustomTools(in []CustomToolSpec) []CustomToolSpec {
	if len(in) == 0 {
		return nil
	}
	out := make([]CustomToolSpec, len(in))
	for i := range in {
		out[i] = in[i]
		out[i].Params = slices.Clone(in[i].Params)
	}
	return out
}

// LoadSettings reads <dir>/assistant/settings.json as plain JSON (zero DPAPI).
// Missing files return DefaultSettings(), nil.
// Existing files that cannot be read or parsed return FailSafeSettings() and a non-nil error.
func LoadSettings(dir string) (Settings, error) {
	if strings.TrimSpace(dir) == "" {
		return FailSafeSettings(), fmt.Errorf("settings load failed (fail-safe engaged): %w", ErrInput)
	}
	p := filepath.Join(dir, "assistant", "settings.json")
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultSettings(), nil
	}
	if err != nil {
		return FailSafeSettings(), fmt.Errorf("settings load failed (fail-safe engaged): %w: %w", ErrStore, err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxSettingsFileBytes {
		return FailSafeSettings(), fmt.Errorf("settings load failed (fail-safe engaged): %w: invalid settings file size or type", ErrStore)
	}
	f, err := os.Open(p)
	if err != nil {
		return FailSafeSettings(), fmt.Errorf("settings load failed (fail-safe engaged): %w: %w", ErrStore, err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return FailSafeSettings(), fmt.Errorf("settings load failed (fail-safe engaged): %w: settings file changed during open", ErrStore)
	}
	raw, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || int64(len(raw)) != info.Size() {
		if err != nil {
			return FailSafeSettings(), fmt.Errorf("settings load failed (fail-safe engaged): %w: %w", ErrStore, err)
		}
		return FailSafeSettings(), fmt.Errorf("settings load failed (fail-safe engaged): %w: short read", ErrStore)
	}
	var s Settings
	if err := json.Unmarshal(raw, &s); err != nil {
		return FailSafeSettings(), fmt.Errorf("%w: settings invalid (fail-safe engaged): %v", ErrStore, err)
	}
	if err := s.ValidateStrict(); err != nil {
		return FailSafeSettings(), fmt.Errorf("%w: settings invalid (fail-safe engaged): %v", ErrStore, err)
	}
	return s.Normalized(), nil
}

// SaveSettings normalizes s and atomically writes <dir>/assistant/settings.json (mode 0600).
func SaveSettings(dir string, s Settings) error {
	if strings.TrimSpace(dir) == "" {
		return ErrInput
	}
	norm := s.Normalized()
	data, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		return ErrStore
	}
	data = append(data, '\n')
	root := filepath.Join(dir, "assistant")
	if err := os.MkdirAll(root, 0700); err != nil {
		return ErrStore
	}
	if err := appcfg.AtomicWriteFile(filepath.Join(root, "settings.json"), data, 0600); err != nil {
		return ErrStore
	}
	return nil
}
