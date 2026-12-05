package sessions

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/kit/i18n"
)

// ExportMarkdown 将完整会话详情导出为结构化 Markdown 文档
func ExportMarkdown(detail SessionDetail) string {
	var b strings.Builder

	title := firstNonEmpty(detail.Meta.Title, detail.Meta.SessionID, i18n.T("t_export_untitled_session"))
	b.WriteString("# ")
	b.WriteString(title)
	b.WriteString("\n\n")

	// 会话元信息清单
	fmt.Fprintf(&b, "| %s | %s |\n", i18n.T("t_export_col_field"), i18n.T("t_export_col_value"))
	b.WriteString("| --- | --- |\n")
	writeMetaRow(&b, i18n.T("t_export_field_agent"), firstNonEmpty(detail.Meta.AgentName, detail.Meta.AgentID))
	writeMetaRow(&b, i18n.T("t_export_field_env"), firstNonEmpty(detail.Meta.EnvLabel, detail.Meta.EnvID))
	writeMetaRow(&b, i18n.T("t_export_field_session_id"), detail.Meta.SessionID)
	if detail.Meta.ProjectDir != "" {
		writeMetaRow(&b, i18n.T("t_export_field_project_dir"), "`"+detail.Meta.ProjectDir+"`")
	}
	if detail.Meta.Model != "" {
		writeMetaRow(&b, i18n.T("t_export_field_model"), "`"+detail.Meta.Model+"`")
	}
	if detail.Meta.CreatedAt > 0 {
		writeMetaRow(&b, i18n.T("t_export_field_created_at"), formatExportTime(detail.Meta.CreatedAt))
	}
	if detail.Meta.LastActiveAt > 0 {
		writeMetaRow(&b, i18n.T("t_export_field_last_active_at"), formatExportTime(detail.Meta.LastActiveAt))
	}
	writeMetaRow(&b, i18n.T("t_export_field_message_count"), fmt.Sprintf("%d", len(detail.Messages)))
	if detail.Meta.TotalInputTokens > 0 || detail.Meta.TotalOutputTokens > 0 {
		writeMetaRow(&b, i18n.T("t_export_field_tokens"), i18n.Tf("t_export_value_tokens", i18n.Args{
			"in":  detail.Meta.TotalInputTokens,
			"out": detail.Meta.TotalOutputTokens,
		}))
	}
	if detail.Meta.ResumeCommand != "" {
		writeMetaRow(&b, i18n.T("t_export_field_resume_cmd"), "`"+detail.Meta.ResumeCommand+"`")
	}
	b.WriteString("\n")

	if len(detail.Turns) > 0 {
		fmt.Fprintf(&b, "## %s\n\n", i18n.T("t_export_section_outline"))
		for i, t := range detail.Turns {
			b.WriteString(fmt.Sprintf("%d. [%s] %s\n", i+1, t.TurnID, t.Title))
		}
		b.WriteString("\n---\n\n")
	}

	for _, msg := range detail.Messages {
		roleLabel := exportRoleLabel(msg.Role)
		if msg.Injected {
			roleLabel += " (" + i18n.T("t_export_role_injected") + ")"
		}
		b.WriteString("## ")
		b.WriteString(roleLabel)
		if msg.Timestamp > 0 {
			b.WriteString(" · ")
			b.WriteString(formatExportTime(msg.Timestamp))
		}
		b.WriteString("\n\n")

		if len(msg.Blocks) == 0 && strings.TrimSpace(msg.PlainText) != "" {
			b.WriteString(msg.PlainText)
			b.WriteString("\n\n")
		} else {
			for _, blk := range msg.Blocks {
				writeMarkdownBlock(&b, blk)
			}
		}

		if msg.Meta != nil && isNonEmptyMessageMeta(msg.Meta) {
			var parts []string
			if msg.Meta.Model != "" {
				parts = append(parts, i18n.T("t_export_meta_model")+": `"+msg.Meta.Model+"`")
			}
			if msg.Meta.InputTokens > 0 || msg.Meta.OutputTokens > 0 {
				parts = append(parts, fmt.Sprintf("%s: in=%d out=%d", i18n.T("t_export_meta_tokens"), msg.Meta.InputTokens, msg.Meta.OutputTokens))
			}
			if msg.Meta.CacheReadTokens > 0 {
				parts = append(parts, fmt.Sprintf("cache_read=%d", msg.Meta.CacheReadTokens))
			}
			if msg.Meta.ReasoningTokens > 0 {
				parts = append(parts, fmt.Sprintf("reasoning=%d", msg.Meta.ReasoningTokens))
			}
			if msg.Meta.CostUSD > 0 {
				parts = append(parts, fmt.Sprintf("%s: $%.4f", i18n.T("t_export_meta_cost"), msg.Meta.CostUSD))
			}
			if msg.Meta.StopReason != "" {
				parts = append(parts, i18n.T("t_export_meta_stop")+": `"+msg.Meta.StopReason+"`")
			}
			if len(parts) > 0 {
				b.WriteString("> ")
				b.WriteString(strings.Join(parts, " | "))
				b.WriteString("\n\n")
			}
		}
	}

	return strings.TrimRight(b.String(), "\n") + "\n"
}

func writeMetaRow(b *strings.Builder, label, value string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	b.WriteString("| ")
	b.WriteString(label)
	b.WriteString(" | ")
	b.WriteString(strings.ReplaceAll(value, "|", "\\|"))
	b.WriteString(" |\n")
}

func exportRoleLabel(role string) string {
	switch role {
	case "user":
		return i18n.T("t_export_role_user")
	case "assistant":
		return i18n.T("t_export_role_assistant")
	case "tool":
		return i18n.T("t_export_role_tool")
	case "system":
		return i18n.T("t_export_role_system")
	default:
		return role
	}
}

func writeMarkdownBlock(b *strings.Builder, blk SessionBlock) {
	switch blk.Type {
	case BlockText:
		if strings.TrimSpace(blk.Text) != "" {
			b.WriteString(blk.Text)
			b.WriteString("\n\n")
		}

	case BlockThinking:
		summary := i18n.T("t_export_block_thinking")
		if blk.Summary != "" {
			summary = i18n.Tf("t_export_block_thinking_summary", i18n.Args{"summary": oneLineSummary(blk.Summary, 80)})
		}
		if blk.DurationMs > 0 {
			summary += fmt.Sprintf(" (%dms)", blk.DurationMs)
		}
		b.WriteString("<details>\n<summary>")
		b.WriteString(summary)
		b.WriteString("</summary>\n\n")
		if blk.Redacted && strings.TrimSpace(blk.Text) == "" {
			b.WriteString(i18n.T("t_export_block_thinking_redacted") + "\n")
		} else {
			b.WriteString(strings.TrimSpace(blk.Text))
			b.WriteString("\n")
		}
		b.WriteString("\n</details>\n\n")

	case BlockToolCall:
		header := fmt.Sprintf("**[%s · %s]** `%s`", i18n.T("t_export_block_tool_call"), blk.ToolKind, blk.ToolName)
		if blk.Title != "" && blk.Title != blk.ToolName {
			header += " — " + blk.Title
		}
		if blk.Server != "" {
			header += fmt.Sprintf(" (MCP: `%s`)", blk.Server)
		}
		b.WriteString(header)
		b.WriteString("\n\n")
		if blk.Detail != "" {
			fmt.Fprintf(b, "- %s: %s\n", i18n.T("t_export_block_detail"), blk.Detail)
		}
		if blk.Diff != nil {
			fmt.Fprintf(b, "- %s: `%s` (+%d / -%d)\n", i18n.T("t_export_block_file_changes"), blk.Diff.FilePath, blk.Diff.Added, blk.Diff.Removed)
		}
		if blk.InputPreview != "" {
			b.WriteString("\n```json\n")
			b.WriteString(blk.InputPreview)
			b.WriteString("\n```\n\n")
		} else {
			b.WriteString("\n")
		}

	case BlockToolResult:
		fmt.Fprintf(b, "**[%s · %s]**", i18n.T("t_export_block_tool_result"), firstNonEmpty(blk.Status, "unknown"))
		if blk.CallID != "" {
			b.WriteString(" `")
			b.WriteString(blk.CallID)
			b.WriteString("`")
		}
		if blk.DurationMs > 0 {
			b.WriteString(fmt.Sprintf(" (%dms)", blk.DurationMs))
		}
		b.WriteString("\n\n")
		if strings.TrimSpace(blk.OutputPreview) != "" {
			b.WriteString("```text\n")
			b.WriteString(blk.OutputPreview)
			b.WriteString("\n```\n\n")
		}

	case BlockDiff:
		if blk.Diff != nil {
			fmt.Fprintf(b, "**[%s]** `%s` (+%d / -%d)\n\n", i18n.T("t_export_block_diff"), blk.Diff.FilePath, blk.Diff.Added, blk.Diff.Removed)
			if blk.Diff.Preview != "" {
				b.WriteString("```diff\n")
				b.WriteString(blk.Diff.Preview)
				b.WriteString("\n```\n\n")
			}
		}

	case BlockEvent:
		if strings.TrimSpace(blk.Text) != "" {
			fmt.Fprintf(b, "> [%s] ", i18n.T("t_export_block_event"))
			b.WriteString(strings.ReplaceAll(strings.TrimSpace(blk.Text), "\n", "\n> "))
			b.WriteString("\n\n")
		}
	}
}

func formatExportTime(unixMs int64) string {
	return time.UnixMilli(unixMs).UTC().Format(time.RFC3339)
}

// ExportJSON 将完整会话详情序列化为缩进良好的 JSON 字节流
func ExportJSON(detail SessionDetail) ([]byte, error) {
	return json.MarshalIndent(detail, "", "  ")
}
