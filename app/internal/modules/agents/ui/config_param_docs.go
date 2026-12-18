package ui

import (
	"strings"
	"unicode"

	"agent_deck/internal/kit/i18n"
)

// paramDoc 描述单个配置参数的通俗名称与一句话新手白话说明。
type paramDoc struct {
	Title       string
	Description string
	Known       bool
}

// sectionDoc 描述配置段落节的通俗用途说明。
type sectionDoc struct {
	Description string
	Known       bool
}

type paramDocKeys struct {
	titleKey string
	descKey  string
}

var paramDocRegistry = map[string]paramDocKeys{
	// Codex CLI (config.toml)
	"model":                          {"t_agents_param_model_title", "t_agents_param_model_desc"},
	"model_provider":                 {"t_agents_param_model_provider_title", "t_agents_param_model_provider_desc"},
	"model_reasoning_effort":         {"t_agents_param_reasoning_effort_title", "t_agents_param_reasoning_effort_desc"},
	"model_context_window":           {"t_agents_param_context_window_title", "t_agents_param_context_window_desc"},
	"model_auto_compact_token_limit": {"t_agents_param_auto_compact_limit_title", "t_agents_param_auto_compact_limit_desc"},
	"model_catalog_url":              {"t_agents_param_model_catalog_url_title", "t_agents_param_model_catalog_url_desc"},
	"api_key_model_discovery":        {"t_agents_param_api_key_model_discovery_title", "t_agents_param_api_key_model_discovery_desc"},
	"reasoning_effort":            {"t_agents_param_reasoning_effort_title", "t_agents_param_reasoning_effort_desc"},
	"model_reasoning_summary":     {"t_agents_param_reasoning_summary_title", "t_agents_param_reasoning_summary_desc"},
	"model_verbosity":             {"t_agents_param_verbosity_title", "t_agents_param_verbosity_desc"},
	"approval_policy":             {"t_agents_param_approval_policy_title", "t_agents_param_approval_policy_desc"},
	"sandbox_mode":                {"t_agents_param_sandbox_mode_title", "t_agents_param_sandbox_mode_desc"},
	"wire_api":                    {"t_agents_param_wire_api_title", "t_agents_param_wire_api_desc"},
	"preferred_auth_method":       {"t_agents_param_auth_method_title", "t_agents_param_auth_method_desc"},
	"auth_mode":                   {"t_agents_param_auth_method_title", "t_agents_param_auth_method_desc"},
	"web_search":                  {"t_agents_param_web_search_title", "t_agents_param_web_search_desc"},
	"web_search_request":          {"t_agents_param_web_search_title", "t_agents_param_web_search_desc"},
	"personality":                 {"t_agents_param_personality_title", "t_agents_param_personality_desc"},
	"hide_agent_reasoning":        {"t_agents_param_hide_reasoning_title", "t_agents_param_hide_reasoning_desc"},
	"show_raw_agent_reasoning":    {"t_agents_param_show_raw_reasoning_title", "t_agents_param_show_raw_reasoning_desc"},
	"disable_paste_burst":         {"t_agents_param_disable_paste_burst_title", "t_agents_param_disable_paste_burst_desc"},
	"disable_response_storage":    {"t_agents_param_disable_resp_storage_title", "t_agents_param_disable_resp_storage_desc"},
	"check_for_update_on_startup": {"t_agents_param_check_update_title", "t_agents_param_check_update_desc"},
	"file_opener":                 {"t_agents_param_file_opener_title", "t_agents_param_file_opener_desc"},
	"network_access":              {"t_agents_param_network_access_title", "t_agents_param_network_access_desc"},
	"writable_roots":              {"t_agents_param_writable_roots_title", "t_agents_param_writable_roots_desc"},
	"persistence":                 {"t_agents_param_history_persistence_title", "t_agents_param_history_persistence_desc"},
	"notifications":               {"t_agents_param_notifications_title", "t_agents_param_notifications_desc"},
	"base_url":                    {"t_agents_param_base_url_title", "t_agents_param_base_url_desc"},
	"env_key":                     {"t_agents_param_env_key_title", "t_agents_param_env_key_desc"},
	"http_headers":                {"t_agents_param_http_headers_title", "t_agents_param_http_headers_desc"},
	"request_max_retries":         {"t_agents_param_max_retries_title", "t_agents_param_max_retries_desc"},
	"stream_idle_timeout_ms":      {"t_agents_param_stream_idle_timeout_title", "t_agents_param_stream_idle_timeout_desc"},
	"experimental_use_rmcp_client": {"t_agents_param_rmcp_client_title", "t_agents_param_rmcp_client_desc"},
	"requires_openai_auth":        {"t_agents_param_requires_openai_auth_title", "t_agents_param_requires_openai_auth_desc"},
	"startup_timeout_sec":         {"t_agents_param_startup_timeout_title", "t_agents_param_startup_timeout_desc"},
	"unified_exec":                {"t_agents_param_unified_exec_title", "t_agents_param_unified_exec_desc"},
	"shell_snapshot":              {"t_agents_param_shell_snapshot_title", "t_agents_param_shell_snapshot_desc"},

	// Claude Code (settings.json)
	"anthropic_base_url":                       {"t_agents_param_anthropic_base_url_title", "t_agents_param_anthropic_base_url_desc"},
	"anthropic_auth_token":                     {"t_agents_param_anthropic_auth_token_title", "t_agents_param_anthropic_auth_token_desc"},
	"anthropic_api_key":                        {"t_agents_param_anthropic_api_key_title", "t_agents_param_anthropic_api_key_desc"},
	"anthropic_model":                          {"t_agents_param_anthropic_model_title", "t_agents_param_anthropic_model_desc"},
	"anthropic_small_fast_model":               {"t_agents_param_anthropic_fast_model_title", "t_agents_param_anthropic_fast_model_desc"},
	"api_timeout_ms":                           {"t_agents_param_api_timeout_ms_title", "t_agents_param_api_timeout_ms_desc"},
	"claude_code_max_output_tokens":            {"t_agents_param_claude_max_output_title", "t_agents_param_claude_max_output_desc"},
	"claude_autocompact_pct_override":          {"t_agents_param_auto_compact_limit_title", "t_agents_param_claude_compact_desc"},
	"agy_cli_auto_compact_override":            {"t_agents_param_auto_compact_limit_title", "t_agents_param_agy_compact_desc"},
	"claude_code_disable_nonessential_traffic": {"t_agents_param_claude_disable_traffic_title", "t_agents_param_claude_disable_traffic_desc"},
	"alwaysthinkingenabled":                    {"t_agents_param_always_thinking_title", "t_agents_param_always_thinking_desc"},
	"includecoauthoredby":                      {"t_agents_param_co_authored_title", "t_agents_param_co_authored_desc"},
	"cleanupperioddays":                        {"t_agents_param_cleanup_days_title", "t_agents_param_cleanup_days_desc"},
	"autoupdateschannel":                       {"t_agents_param_auto_updates_channel_title", "t_agents_param_auto_updates_channel_desc"},
	"defaultmode":                              {"t_agents_param_perm_default_mode_title", "t_agents_param_perm_default_mode_desc"},
	"statusline":                               {"t_agents_param_status_line_title", "t_agents_param_status_line_desc"},
	"enableallprojectmcpservers":               {"t_agents_param_enable_project_mcp_title", "t_agents_param_enable_project_mcp_desc"},

	// Gemini CLI / OpenCode / Kiro / Cursor / Universal
	"selectedauthtype": {"t_agents_param_selected_auth_type_title", "t_agents_param_selected_auth_type_desc"},
	"theme":            {"t_agents_param_theme_title", "t_agents_param_theme_desc"},
	"vimmode":          {"t_agents_param_vim_mode_title", "t_agents_param_vim_mode_desc"},
	"autoaccept":       {"t_agents_param_auto_accept_title", "t_agents_param_auto_accept_desc"},
	"sandbox":          {"t_agents_param_sandbox_title", "t_agents_param_sandbox_desc"},
	"checkpointing":    {"t_agents_param_checkpointing_title", "t_agents_param_checkpointing_desc"},
	"temperature":      {"t_agents_param_temperature_title", "t_agents_param_temperature_desc"},
	"max_tokens":       {"t_agents_param_max_tokens_title", "t_agents_param_max_tokens_desc"},
	"maxtokens":        {"t_agents_param_max_tokens_title", "t_agents_param_max_tokens_desc"},
	"timeout":          {"t_agents_param_timeout_title", "t_agents_param_timeout_desc"},
	"http_proxy":       {"t_agents_param_http_proxy_title", "t_agents_param_http_proxy_desc"},
	"https_proxy":      {"t_agents_param_http_proxy_title", "t_agents_param_http_proxy_desc"},
	"api_key":          {"t_agents_param_api_key_title", "t_agents_param_api_key_desc"},
	"apikey":           {"t_agents_param_api_key_title", "t_agents_param_api_key_desc"},
	"openai_api_key":   {"t_agents_param_api_key_title", "t_agents_param_api_key_desc"},
	"openai_base_url":  {"t_agents_param_base_url_title", "t_agents_param_base_url_desc"},
	"gemini_api_key":   {"t_agents_param_api_key_title", "t_agents_param_api_key_desc"},
	"enabled":          {"t_agents_param_enabled_title", "t_agents_param_enabled_desc"},
	"command":          {"t_agents_param_command_title", "t_agents_param_command_desc"},
	"url":              {"t_agents_param_url_title", "t_agents_param_url_desc"},
	"trust_level":      {"t_agents_param_trust_level_title", "t_agents_param_trust_level_desc"},
	"name":             {"t_agents_param_name_title", "t_agents_param_name_desc"},
	"path":             {"t_agents_param_path_title", "t_agents_param_path_desc"},
}

// resolveParamDoc 根据所属段落、参数键名与值类型返回多语言通俗标题与白话说明。
// 若为自定义或暂未收录的参数，则结合值类型与段落生成友好兜底提示，绝不留空。
func resolveParamDoc(section, key, kind string) paramDoc {
	normKey := normalizeParamLookupKey(key)
	normSec := strings.ToLower(strings.TrimSpace(section))

	// 上下文优先匹配（例如 permissions.defaultMode / history.persistence / tui.notifications）
	if normKey == "defaultmode" && strings.Contains(normSec, "permission") {
		return paramDoc{
			Title:       i18n.T("t_agents_param_perm_default_mode_title"),
			Description: i18n.T("t_agents_param_perm_default_mode_desc"),
			Known:       true,
		}
	}
	if keys, ok := paramDocRegistry[normKey]; ok {
		return paramDoc{
			Title:       i18n.T(keys.titleKey),
			Description: i18n.T(keys.descKey),
			Known:       true,
		}
	}

	// 未知/自定义参数兜底：按值类型 + 所属段落生成友好解释
	title := humanizeParamKey(key)
	secTrim := strings.TrimSpace(section)
	switch kind {
	case "bool":
		if secTrim != "" {
			return paramDoc{
				Title:       title,
				Description: i18n.Tf("t_agents_param_fallback_bool_sec", i18n.Args{"section": secTrim}),
			}
		}
		return paramDoc{Title: title, Description: i18n.T("t_agents_param_fallback_bool")}
	case "int", "float":
		if secTrim != "" {
			return paramDoc{
				Title:       title,
				Description: i18n.Tf("t_agents_param_fallback_num_sec", i18n.Args{"section": secTrim}),
			}
		}
		return paramDoc{Title: title, Description: i18n.T("t_agents_param_fallback_num")}
	default:
		if secTrim != "" {
			return paramDoc{
				Title:       title,
				Description: i18n.Tf("t_agents_param_fallback_str_sec", i18n.Args{"section": secTrim}),
			}
		}
		return paramDoc{Title: title, Description: i18n.T("t_agents_param_fallback_str")}
	}
}

// resolveParamOptionDoc 返回枚举参数指定选项值的简明多语言解释。
func resolveParamOptionDoc(section, key, optionVal string) string {
	normKey := normalizeParamLookupKey(key)
	val := strings.ToLower(strings.TrimSpace(optionVal))
	if val == "" {
		return ""
	}
	switch normKey {
	case "model_reasoning_effort", "reasoning_effort":
		switch val {
		case "minimal":
			return i18n.T("t_agents_param_opt_effort_minimal")
		case "low":
			return i18n.T("t_agents_param_opt_effort_low")
		case "medium":
			return i18n.T("t_agents_param_opt_effort_medium")
		case "high":
			return i18n.T("t_agents_param_opt_effort_high")
		case "xhigh":
			return i18n.T("t_agents_param_opt_effort_xhigh")
		}
	case "model_reasoning_summary":
		switch val {
		case "auto":
			return i18n.T("t_agents_param_opt_summary_auto")
		case "concise":
			return i18n.T("t_agents_param_opt_summary_concise")
		case "detailed":
			return i18n.T("t_agents_param_opt_summary_detailed")
		case "none":
			return i18n.T("t_agents_param_opt_summary_none")
		}
	case "model_verbosity":
		switch val {
		case "low":
			return i18n.T("t_agents_param_opt_verbosity_low")
		case "medium":
			return i18n.T("t_agents_param_opt_verbosity_medium")
		case "high":
			return i18n.T("t_agents_param_opt_verbosity_high")
		}
	case "approval_policy":
		switch val {
		case "on-request":
			return i18n.T("t_agents_param_opt_approval_on_request")
		case "untrusted":
			return i18n.T("t_agents_param_opt_approval_untrusted")
		case "on-failure":
			return i18n.T("t_agents_param_opt_approval_on_failure")
		case "never":
			return i18n.T("t_agents_param_opt_approval_never")
		}
	case "sandbox_mode":
		switch val {
		case "read-only":
			return i18n.T("t_agents_param_opt_sandbox_read_only")
		case "workspace-write":
			return i18n.T("t_agents_param_opt_sandbox_workspace_write")
		case "danger-full-access":
			return i18n.T("t_agents_param_opt_sandbox_danger_full_access")
		}
	case "wire_api":
		switch val {
		case "responses":
			return i18n.T("t_agents_param_opt_wire_responses")
		case "chat", "chat_completions", "chat-completions":
			return i18n.T("t_agents_param_opt_wire_chat")
		case "anthropic", "messages":
			return i18n.T("t_agents_param_opt_wire_anthropic")
		}
	case "preferred_auth_method", "auth_mode":
		switch val {
		case "api_key", "api-key", "apikey":
			return i18n.T("t_agents_param_opt_auth_api_key")
		case "chatgpt":
			return i18n.T("t_agents_param_opt_auth_chatgpt")
		case "oauth":
			return i18n.T("t_agents_param_opt_auth_oauth")
		case "auth_token", "bearer":
			return i18n.T("t_agents_param_opt_auth_token")
		case "none":
			return i18n.T("t_agents_param_opt_auth_none")
		}
	case "web_search":
		switch val {
		case "disabled":
			return i18n.T("t_agents_param_opt_web_disabled")
		case "cached":
			return i18n.T("t_agents_param_opt_web_cached")
		case "live":
			return i18n.T("t_agents_param_opt_web_live")
		}
	case "personality":
		switch val {
		case "pragmatic":
			return i18n.T("t_agents_param_opt_personality_pragmatic")
		case "friendly":
			return i18n.T("t_agents_param_opt_personality_friendly")
		case "none":
			return i18n.T("t_agents_param_opt_personality_none")
		}
	case "file_opener":
		switch val {
		case "vscode":
			return i18n.T("t_agents_param_opt_opener_vscode")
		case "vscode-insiders":
			return i18n.T("t_agents_param_opt_opener_vscode_insiders")
		case "cursor":
			return i18n.T("t_agents_param_opt_opener_cursor")
		case "windsurf":
			return i18n.T("t_agents_param_opt_opener_windsurf")
		case "none":
			return i18n.T("t_agents_param_opt_opener_none")
		}
	case "persistence":
		if section == "" || strings.Contains(strings.ToLower(section), "history") {
			switch val {
			case "save-all":
				return i18n.T("t_agents_param_opt_history_save_all")
			case "none":
				return i18n.T("t_agents_param_opt_history_none")
			}
		}
	case "autoupdateschannel":
		switch val {
		case "latest":
			return i18n.T("t_agents_param_opt_updates_latest")
		case "stable":
			return i18n.T("t_agents_param_opt_updates_stable")
		}
	case "defaultmode":
		switch val {
		case "default":
			return i18n.T("t_agents_param_opt_perm_default")
		case "acceptedits":
			return i18n.T("t_agents_param_opt_perm_accept_edits")
		case "plan":
			return i18n.T("t_agents_param_opt_perm_plan")
		case "bypasspermissions":
			return i18n.T("t_agents_param_opt_perm_bypass")
		case "dontask":
			return i18n.T("t_agents_param_opt_perm_dont_ask")
		}
	case "selectedauthtype":
		switch val {
		case "oauth-personal":
			return i18n.T("t_agents_param_opt_gemini_oauth")
		case "gemini-api-key":
			return i18n.T("t_agents_param_opt_gemini_api_key")
		case "vertex-ai":
			return i18n.T("t_agents_param_opt_gemini_vertex_ai")
		case "cloud-shell":
			return i18n.T("t_agents_param_opt_gemini_cloud_shell")
		}
	case "trust_level":
		switch val {
		case "trusted":
			return i18n.T("t_agents_param_opt_trust_trusted")
		case "untrusted":
			return i18n.T("t_agents_param_opt_trust_untrusted")
		}
	case "theme":
		switch val {
		case "dark":
			return i18n.T("t_agents_param_opt_theme_dark")
		case "light":
			return i18n.T("t_agents_param_opt_theme_light")
		case "system":
			return i18n.T("t_agents_param_opt_theme_system")
		}
	}
	return ""
}

// resolveSectionDoc 返回配置段落节的通俗用途解释。
func resolveSectionDoc(section string) sectionDoc {
	sec := strings.TrimSpace(section)
	if sec == "" {
		return sectionDoc{Description: i18n.T("t_agents_param_sec_root_desc"), Known: true}
	}
	low := strings.ToLower(sec)
	switch {
	case low == "model_providers" || strings.HasPrefix(low, "model_providers."):
		return sectionDoc{Description: i18n.T("t_agents_param_sec_providers_desc"), Known: true}
	case low == "mcp_servers" || strings.HasPrefix(low, "mcp_servers.") || low == "mcpservers" || strings.HasPrefix(low, "mcpservers."):
		return sectionDoc{Description: i18n.T("t_agents_param_sec_mcp_desc"), Known: true}
	case low == "profiles" || strings.HasPrefix(low, "profiles."):
		return sectionDoc{Description: i18n.T("t_agents_param_sec_profiles_desc"), Known: true}
	case low == "features" || strings.HasPrefix(low, "features."):
		return sectionDoc{Description: i18n.T("t_agents_param_sec_features_desc"), Known: true}
	case low == "sandbox_workspace_write" || strings.HasPrefix(low, "sandbox_workspace_write."):
		return sectionDoc{Description: i18n.T("t_agents_param_sec_sandbox_ww_desc"), Known: true}
	case low == "tui" || strings.HasPrefix(low, "tui."):
		return sectionDoc{Description: i18n.T("t_agents_param_sec_tui_desc"), Known: true}
	case low == "history" || strings.HasPrefix(low, "history."):
		return sectionDoc{Description: i18n.T("t_agents_param_sec_history_desc"), Known: true}
	case low == "env" || strings.HasPrefix(low, "env."):
		return sectionDoc{Description: i18n.T("t_agents_param_sec_env_desc"), Known: true}
	case low == "permissions" || strings.HasPrefix(low, "permissions."):
		return sectionDoc{Description: i18n.T("t_agents_param_sec_permissions_desc"), Known: true}
	case low == "hooks" || strings.HasPrefix(low, "hooks."):
		return sectionDoc{Description: i18n.T("t_agents_param_sec_hooks_desc"), Known: true}
	case low == "projects" || strings.HasPrefix(low, "projects."):
		return sectionDoc{Description: i18n.T("t_agents_param_sec_projects_desc"), Known: true}
	default:
		return sectionDoc{
			Description: i18n.Tf("t_agents_param_sec_custom_desc", i18n.Args{"section": sec}),
			Known:       false,
		}
	}
}

func normalizeParamLookupKey(key string) string {
	k := strings.TrimSpace(key)
	if idx := strings.LastIndexByte(k, '.'); idx >= 0 && idx+1 < len(k) {
		k = k[idx+1:]
	}
	return strings.ToLower(strings.TrimSpace(k))
}

func humanizeParamKey(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(k) + 4)
	capNext := true
	var prev rune
	for _, r := range k {
		if r == '_' || r == '-' || r == '.' {
			if b.Len() > 0 && prev != ' ' {
				b.WriteByte(' ')
				prev = ' '
			}
			capNext = true
			continue
		}
		if unicode.IsUpper(r) && prev != 0 && unicode.IsLower(prev) {
			b.WriteByte(' ')
		}
		if capNext {
			b.WriteRune(unicode.ToUpper(r))
			capNext = false
		} else {
			b.WriteRune(r)
		}
		prev = r
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return k
	}
	return out
}

// paramMatchesQuery 支持按原始键名、当前值、所属节名、通俗名称、白话说明与枚举项含义模糊检索。
func paramMatchesQuery(secName string, item visualParamItem, lowQuery string) bool {
	if lowQuery == "" {
		return true
	}
	if strings.Contains(strings.ToLower(item.Key), lowQuery) ||
		strings.Contains(strings.ToLower(item.StrVal), lowQuery) {
		return true
	}
	doc := resolveParamDoc(secName, item.Key, item.Kind)
	if strings.Contains(strings.ToLower(doc.Title), lowQuery) ||
		strings.Contains(strings.ToLower(doc.Description), lowQuery) {
		return true
	}
	for _, opt := range item.Options {
		if strings.Contains(strings.ToLower(opt), lowQuery) {
			return true
		}
		if optDesc := resolveParamOptionDoc(secName, item.Key, opt); optDesc != "" &&
			strings.Contains(strings.ToLower(optDesc), lowQuery) {
			return true
		}
	}
	return false
}
