package assistant

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/ir"
	"github.com/google/uuid"
	"golang.org/x/net/html"
)

const (
	toolMaxReadBytes   = 64 << 10
	toolMaxFileLoad    = 512 << 10
	toolMaxWriteBytes  = 2 << 20
	toolMaxUndoBytes   = 8 << 20
	toolMaxDirEntries  = 200
	toolMaxSearchHits  = 80
	toolMaxSearchFile  = 2 << 20
	toolMaxWebText     = 32 << 10
	toolMaxDiffBytes   = 16 << 10
	toolMaxOutputBytes = 64 << 10
)

type toolContext struct {
	rt                *Runtime
	dataDir           string
	threadID          string
	turnID            string
	req               Request
	primarySource     Source
	workDir           string
	allowedPaths      map[string]bool
	disabledGroups    map[string]bool
	disabledTools     map[string]bool
	customTools       map[string]CustomToolSpec
	customOrder       []string
	disabledCustom    map[string]bool
	mcpDefs           []ir.ToolDef
	mcpToolNames      map[string]bool
	skills            []SkillRef
	teamBoard         *TeamBoard
	planActive        *atomic.Bool
	isPlanMode        func() bool
	readOnly          bool
	scheduledMode     bool
	onStepUpdate      func(stepID string, fn func(*AgentStep))
	onSubagentUsage   func(u ir.Usage, costUSD float64)
	onService         func(ServiceHit)
	onTodosUpdate     func(items []TodoItem)
	onTeamTasksUpdate func(tasks []TeamTask)
	onPlanState       func(ps PlanState)
	onWaitingPlan     func(stepID string, ps PlanState)
	onFinishPlan      func(ps PlanState)
	onClearPlanWait   func()
	onWaitingQuestion func(stepID string, q UserQuestion)
	onClearQuestion   func()
}

func (tc *toolContext) isPlanActive() bool {
	if tc == nil {
		return false
	}
	if tc.planActive != nil && tc.planActive.Load() {
		return true
	}
	return tc.isPlanMode != nil && tc.isPlanMode()
}

func (tc *toolContext) setPlanActive(active bool) {
	if tc != nil && tc.planActive != nil {
		tc.planActive.Store(active)
	}
}

func newToolContext(rt *Runtime, dataDir string, req Request, src Source, readOnly bool, onStepUpdate func(string, func(*AgentStep))) *toolContext {
	allowed := make(map[string]bool, len(req.Paths))
	for _, p := range req.Paths {
		if p != "" {
			allowed[strings.ToLower(filepath.Clean(p))] = true
		}
	}
	disabledGroups := make(map[string]bool, len(req.DisabledToolGroups))
	for _, g := range req.DisabledToolGroups {
		norm := strings.ToLower(strings.TrimSpace(g))
		if isKnownToolGroup(norm) {
			disabledGroups[norm] = true
		}
	}
	disabledTools := make(map[string]bool, len(req.DisabledTools))
	for _, name := range req.DisabledTools {
		norm := strings.ToLower(strings.TrimSpace(name))
		if isBuiltinToolName(norm) {
			disabledTools[norm] = true
		}
	}
	var customTools map[string]CustomToolSpec
	var customOrder []string
	var disabledCustom map[string]bool
	if !readOnly && len(req.CustomTools) > 0 {
		customTools = make(map[string]CustomToolSpec, len(req.CustomTools))
		disabledCustom = make(map[string]bool)
		for _, ct := range req.CustomTools {
			norm := ct.Normalized()
			if ValidateCustomTool(norm) != nil {
				continue
			}
			if !norm.Enabled {
				disabledCustom[norm.Name] = true
				continue
			}
			if _, exists := customTools[norm.Name]; exists {
				continue
			}
			customTools[norm.Name] = norm
			customOrder = append(customOrder, norm.Name)
		}
	}
	return &toolContext{
		rt:             rt,
		dataDir:        dataDir,
		req:            req,
		primarySource:  src,
		workDir:        strings.TrimSpace(req.WorkDir),
		allowedPaths:   allowed,
		disabledGroups: disabledGroups,
		disabledTools:  disabledTools,
		customTools:    customTools,
		customOrder:    customOrder,
		disabledCustom: disabledCustom,
		readOnly:       readOnly,
		onStepUpdate:   onStepUpdate,
	}
}

func isScheduledBlockedTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "send_notification", "submit_web_form", "propose_schedule":
		return true
	}
	return false
}

func scheduledBlockedToolError(name string) error {
	return fmt.Errorf(
		"tool %q is unavailable during scheduled task execution; return the deliverable text in your final response so the scheduler's unified Review -> Grace -> Delivery pipeline handles external delivery safely without bypassing approval or double-sending",
		name,
	)
}

func (tc *toolContext) isBuiltinEnabled(name string) bool {
	if tc == nil {
		return true
	}
	if tc.disabledTools[name] {
		return false
	}
	if grp := ToolGroupOf(name); grp != "" && tc.disabledGroups[grp] {
		return false
	}
	return true
}

// fileApprovalSnapshot captures the immutable pre-approval disk hash and exact
// planned file bytes shown to the user in the approval diff preview.
type fileApprovalSnapshot struct {
	targetPath     string
	existed        bool
	beforeSHA256   string
	plannedContent []byte
	afterSHA256    string
}

type preparedTool struct {
	stepTitle      string
	stepSummary    string
	stepKind       string
	risk           RiskLevel
	safeReadExec   bool
	serial         bool
	approvalAction string
	approvalDetail string
	approvalDanger bool
	approvalSnap   *fileApprovalSnapshot
	outboundKey    string
	diff           string
	immediate      bool
	immediateOut   string
	resultBlocks   []ir.ContentBlock
	execute        func(ctx context.Context, step *AgentStep) (string, error)
}

func toolSchemaObj(props map[string]any, required ...string) map[string]any {
	out := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func harnessToolDefs(tc *toolContext) []ir.ToolDef {
	extraByName := make(map[string]ir.ToolDef, 4)
	for _, d := range ExtraHarnessToolDefs() {
		extraByName[d.Name] = d
	}

	readDefs := []ir.ToolDef{
		{
			Kind:        "function",
			Name:        "list_dir",
			Description: "List files and folders in a local directory (defaults to working directory). Bounded to 200 entries.",
			InputSchema: toolSchemaObj(map[string]any{
				"path":      map[string]any{"type": "string", "description": "Directory path (absolute or relative to working directory). Optional if working directory is set."},
				"recursive": map[string]any{"type": "boolean", "description": "List subdirectories recursively."},
				"max_depth": map[string]any{"type": "integer", "description": "Max recursion depth (1 to 3)."},
			}),
		},
		{
			Kind:        "function",
			Name:        "read_file",
			Description: "Read a local text, source code, config, or Office (.docx/.xlsx/.pptx) file with line numbers.",
			InputSchema: toolSchemaObj(map[string]any{
				"path":       map[string]any{"type": "string", "description": "File path (absolute or relative to working directory)."},
				"start_line": map[string]any{"type": "integer", "description": "Optional 1-based start line."},
				"end_line":   map[string]any{"type": "integer", "description": "Optional 1-based end line (inclusive)."},
			}, "path"),
		},
		{
			Kind:        "function",
			Name:        "search_files",
			Description: "Search text or regex across files in a directory. Skips binaries, .git, and node_modules. Up to 80 matches.",
			InputSchema: toolSchemaObj(map[string]any{
				"query":          map[string]any{"type": "string", "description": "Text or regex pattern to search for."},
				"path":           map[string]any{"type": "string", "description": "Directory to search (defaults to working directory)."},
				"glob":           map[string]any{"type": "string", "description": "Optional filename glob filter such as '*.go' or '*.md'."},
				"regex":          map[string]any{"type": "boolean", "description": "Interpret query as a regular expression."},
				"case_sensitive": map[string]any{"type": "boolean", "description": "Enable case-sensitive matching."},
			}, "query"),
		},
		extraByName["glob"],
		extraByName["read_image"],
		{
			Kind:        "function",
			Name:        "fetch_web",
			Description: "Fetch a public HTTP/HTTPS web page and extract readable text and links.",
			InputSchema: toolSchemaObj(map[string]any{
				"url":         map[string]any{"type": "string", "description": "Public http:// or https:// URL."},
				"use_browser": map[string]any{"type": "boolean", "description": "Use isolated headless browser fallback for DOM inspection or link navigation."},
				"link":        map[string]any{"type": "string", "description": "Optional exact visible link text to follow on the page."},
			}, "url"),
		},
		extraByName["web_search"],
	}
	if tc.readOnly {
		filtered := make([]ir.ToolDef, 0, len(readDefs))
		for _, def := range readDefs {
			if tc.isBuiltinEnabled(def.Name) {
				filtered = append(filtered, def)
			}
		}
		return filtered
	}

	defs := append(readDefs,
		ir.ToolDef{
			Kind:        "function",
			Name:        "write_file",
			Description: "Create or overwrite a local text file atomically with automatic undo backup.",
			InputSchema: toolSchemaObj(map[string]any{
				"path":    map[string]any{"type": "string", "description": "Target file path."},
				"content": map[string]any{"type": "string", "description": "Complete UTF-8 file content."},
			}, "path", "content"),
		},
		ir.ToolDef{
			Kind:        "function",
			Name:        "edit_file",
			Description: "Replace an exact target snippet in an existing file atomically with diff preview and undo backup.",
			InputSchema: toolSchemaObj(map[string]any{
				"path":        map[string]any{"type": "string", "description": "Target file path."},
				"target":      map[string]any{"type": "string", "description": "Exact existing text to replace."},
				"replacement": map[string]any{"type": "string", "description": "Replacement text."},
				"replace_all": map[string]any{"type": "boolean", "description": "Replace every occurrence instead of requiring a single match."},
			}, "path", "target", "replacement"),
		},
		extraByName["multi_edit"],
		ir.ToolDef{
			Kind:        "function",
			Name:        "organize_folder",
			Description: "Organize files in a directory into subfolders safely with zero-overwrite moves and one-click undo. Omit plan to group by extension.",
			InputSchema: toolSchemaObj(map[string]any{
				"path": map[string]any{"type": "string", "description": "Directory to organize (defaults to working directory)."},
				"plan": map[string]any{
					"type":        "array",
					"description": "Optional explicit grouping [{name, folder}]. Omit to group automatically by file extension.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name":   map[string]any{"type": "string"},
							"folder": map[string]any{"type": "string"},
						},
						"required": []string{"name", "folder"},
					},
				},
			}),
		},
		ir.ToolDef{
			Kind:        "function",
			Name:        "submit_web_form",
			Description: "Submit a public HTTPS POST form after user approval.",
			InputSchema: toolSchemaObj(map[string]any{
				"url":    map[string]any{"type": "string", "description": "Public https:// page URL containing the form."},
				"fields": map[string]any{"type": "object", "description": "Key-value map of form field names to values."},
			}, "url", "fields"),
		},
		ir.ToolDef{
			Kind:        "function",
			Name:        "run_command",
			Description: "Run a bounded local shell command (default timeout 30s, max 120s, output capped at 32KB).",
			InputSchema: toolSchemaObj(map[string]any{
				"command":         map[string]any{"type": "string", "description": "Shell command line to run."},
				"cwd":             map[string]any{"type": "string", "description": "Working directory (defaults to workspace working directory)."},
				"timeout_seconds": map[string]any{"type": "integer", "description": "Timeout in seconds (1 to 120, default 30)."},
				"shell":           map[string]any{"type": "string", "enum": []string{"auto", "cmd", "powershell"}, "description": "Optional shell selector on Windows."},
			}, "command"),
		},
		ir.ToolDef{
			Kind:        "function",
			Name:        "spawn_subagent",
			Description: "Launch 1 to 4 parallel read-only subagents to investigate files, code, or web sources concurrently.",
			InputSchema: toolSchemaObj(map[string]any{
				"tasks": map[string]any{
					"type":        "array",
					"description": "1 to 4 independent tasks to execute in parallel.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"role":    map[string]any{"type": "string", "description": "Short role name such as 'researcher', 'auditor', or 'reviewer'."},
							"prompt":  map[string]any{"type": "string", "description": "Focused task instructions for this subagent."},
							"context": map[string]any{"type": "string", "description": "Optional extra context snippet."},
						},
						"required": []string{"role", "prompt"},
					},
				},
			}, "tasks"),
		},
		ir.ToolDef{
			Kind:        "function",
			Name:        "propose_schedule",
			Description: "Present an interactive recurring schedule proposal card for the user to confirm. Does not create a schedule until confirmed.",
			InputSchema: toolSchemaObj(map[string]any{
				"title":            map[string]any{"type": "string", "description": "Short title for the recurring task."},
				"instruction":      map[string]any{"type": "string", "description": "Prompt instruction to execute on each run."},
				"repeat":           map[string]any{"type": "string", "enum": []string{"daily", "weekdays", "weekly", "monthly"}, "description": "Recurrence cadence."},
				"hour":             map[string]any{"type": "integer", "description": "Local hour (0 to 23)."},
				"minute":           map[string]any{"type": "integer", "description": "Local minute (0 to 59)."},
				"day":              map[string]any{"type": "integer", "description": "Weekday (0=Sun..6=Sat) for weekly, or day of month (1..31) for monthly."},
				"paths":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional absolute file/folder paths."},
				"web_url":          map[string]any{"type": "string", "description": "Optional public URL to inspect on each run."},
				"delivery_channel": map[string]any{"type": "string", "enum": []string{"", "feishu", "wecom", "dingtalk", "webhook", "smtp"}, "description": "Optional notification channel."},
				"delivery_address": map[string]any{"type": "string", "description": "Optional webhook URL or recipient email."},
			}, "title", "instruction", "repeat", "hour"),
		},
		ir.ToolDef{
			Kind:        "function",
			Name:        "list_schedules",
			Description: "List existing recurring scheduled tasks and their status.",
			InputSchema: toolSchemaObj(map[string]any{}),
		},
		ir.ToolDef{
			Kind:        "function",
			Name:        "send_notification",
			Description: "Send a notification message via Feishu, WeCom, DingTalk, Webhook, or SMTP after user approval.",
			InputSchema: toolSchemaObj(map[string]any{
				"channel":  map[string]any{"type": "string", "enum": []string{"feishu", "wecom", "dingtalk", "webhook", "smtp"}, "description": "Delivery channel."},
				"address":  map[string]any{"type": "string", "description": "Webhook HTTPS URL or recipient email address."},
				"message":  map[string]any{"type": "string", "description": "Message text to send."},
				"secret":   map[string]any{"type": "string", "description": "Optional Feishu/DingTalk signing secret."},
				"server":   map[string]any{"type": "string", "description": "SMTP host:port (465 or 587) when channel is smtp."},
				"account":  map[string]any{"type": "string", "description": "SMTP sender email when channel is smtp."},
				"password": map[string]any{"type": "string", "description": "SMTP password when channel is smtp."},
			}, "channel", "address", "message"),
		},
		ir.ToolDef{
			Kind:        "function",
			Name:        "export_artifact",
			Description: "Export a Markdown report, text file, email draft (.eml), or calendar invite (.ics) into the assistant exports folder.",
			InputSchema: toolSchemaObj(map[string]any{
				"kind":       map[string]any{"type": "string", "enum": []string{"markdown", "text", "mail", "calendar"}, "description": "Export file type."},
				"title":      map[string]any{"type": "string", "description": "Document, email, or event title."},
				"content":    map[string]any{"type": "string", "description": "Body content."},
				"start_time": map[string]any{"type": "string", "description": "RFC3339 start time required when kind is calendar."},
			}, "kind", "title", "content"),
		},
	)
	defs = append(defs, JobToolDefs()...)
	defs = append(defs, TeamToolDefs()...)
	defs = append(defs, PlanToolDefs()...)
	defs = append(defs, TodoToolDef(), AskUserToolDef())
	if !tc.req.DisableMemory {
		defs = append(defs, memoryToolDefs()...)
	}
	if len(tc.skills) > 0 {
		defs = append(defs, useSkillToolDef())
	}

	if tc.req.AllowCLIDelegate && tc.isBuiltinEnabled("delegate_cli") && tc.rt != nil {
		if clis := tc.rt.cliSources(); len(clis) > 0 {
			labels := make([]string, 0, len(clis))
			for _, c := range clis {
				labels = append(labels, c.Label)
			}
			defs = append(defs, ir.ToolDef{
				Kind:        "function",
				Name:        "delegate_cli",
				Description: "Delegate a subtask to an installed local CLI agent (" + strings.Join(labels, ", ") + ") on demand.",
				InputSchema: toolSchemaObj(map[string]any{
					"cli_id": map[string]any{"type": "string", "description": "Optional CLI source ID or display name. Defaults to the first installed CLI."},
					"prompt": map[string]any{"type": "string", "description": "Task prompt to send to the local CLI."},
					"system": map[string]any{"type": "string", "description": "Optional system guidance."},
				}, "prompt"),
			})
		}
	}

	seen := make(map[string]bool, len(defs)+len(tc.customOrder)+len(tc.mcpDefs))
	out := make([]ir.ToolDef, 0, len(defs)+len(tc.customOrder)+len(tc.mcpDefs))
	for _, def := range defs {
		if def.Name == "" || seen[def.Name] {
			continue
		}
		if !tc.scheduleAllows(def.Name) {
			continue
		}
		if tc.isBuiltinEnabled(def.Name) {
			seen[def.Name] = true
			out = append(out, def)
		}
	}
	for _, name := range tc.customOrder {
		if seen[name] || !tc.scheduleAllows(name) {
			continue
		}
		seen[name] = true
		out = append(out, customToolToDef(tc.customTools[name]))
	}
	if !tc.req.DisableMCPBridge {
		for _, md := range tc.mcpDefs {
			if md.Name == "" || seen[md.Name] || !tc.scheduleAllows(md.Name) {
				continue
			}
			seen[md.Name] = true
			out = append(out, md)
		}
	}
	return out
}

func memoryToolDefs() []ir.ToolDef {
	return []ir.ToolDef{
		{
			Kind:        "function",
			Name:        "memory_read",
			Description: "Read persistent cross-session Markdown memory for 'global', 'project', or 'all' scopes.",
			InputSchema: toolSchemaObj(map[string]any{
				"scope": map[string]any{"type": "string", "enum": []string{"global", "project", "all"}, "description": "Memory scope to read (default 'all')."},
			}),
		},
		{
			Kind:        "function",
			Name:        "memory_write",
			Description: "Persist durable preferences, project conventions, or key facts to cross-session Markdown memory (global or project scope).",
			InputSchema: toolSchemaObj(map[string]any{
				"scope":   map[string]any{"type": "string", "enum": []string{"global", "project"}, "description": "Target memory scope ('global' or 'project')."},
				"mode":    map[string]any{"type": "string", "enum": []string{"append", "replace"}, "description": "Append a new note or replace the full scope file (default 'append')."},
				"content": map[string]any{"type": "string", "description": "Concise Markdown memory text to store."},
			}, "scope", "content"),
		},
		{
			Kind:        "function",
			Name:        "memory_search",
			Description: "Search across global and current project persistent memory files for matching lines.",
			InputSchema: toolSchemaObj(map[string]any{
				"query": map[string]any{"type": "string", "description": "Case-insensitive search query."},
			}, "query"),
		},
	}
}

func useSkillToolDef() ir.ToolDef {
	return ir.ToolDef{
		Kind:        "function",
		Name:        "use_skill",
		Description: "Load the full SKILL.md instructions of an available skill by its slug from <available_skills>.",
		InputSchema: toolSchemaObj(map[string]any{
			"slug": map[string]any{"type": "string", "description": "Skill slug identifier."},
		}, "slug"),
	}
}

func customToolToDef(ct CustomToolSpec) ir.ToolDef {
	props := make(map[string]any, len(ct.Params))
	var required []string
	for _, p := range ct.Params {
		prop := map[string]any{"type": "string"}
		if p.Description != "" {
			prop["description"] = p.Description
		}
		props[p.Name] = prop
		if p.Required {
			required = append(required, p.Name)
		}
	}
	return ir.ToolDef{
		Kind:        "function",
		Name:        ct.Name,
		Description: ct.Description,
		InputSchema: toolSchemaObj(props, required...),
	}
}

func toolRisk(name string) RiskLevel {
	switch name {
	case "list_dir", "read_file", "search_files", "glob", "read_image",
		"fetch_web", "web_search",
		"spawn_subagent", "propose_schedule", "list_schedules",
		"enter_plan_mode", "exit_plan_mode", "todo_write", "ask_user_question",
		"team_task_create", "team_task_list", "team_task_update",
		"job_list", "job_output",
		"memory_read", "memory_search",
		"use_skill":
		return RiskRead
	case "write_file", "edit_file", "multi_edit", "organize_folder", "export_artifact", "memory_write":
		return RiskWrite
	case "run_command", "job_start", "job_kill", "delegate_cli":
		return RiskExec
	case "submit_web_form", "send_notification":
		return RiskExternal
	default:
		return RiskExternal
	}
}

func prepareToolCall(ctx context.Context, tc *toolContext, name string, rawArgs map[string]any) (*preparedTool, error) {
	if tc.readOnly {
		switch name {
		case "list_dir", "read_file", "search_files", "glob", "read_image", "fetch_web", "web_search":
		default:
			return nil, fmt.Errorf("tool %q is not available to read-only subagents", name)
		}
	}
	if !tc.scheduleAllows(name) {
		return nil, scheduledBlockedToolError(name)
	}
	if isBuiltinToolName(name) && !tc.isBuiltinEnabled(name) {
		return nil, fmt.Errorf("tool %q is disabled in assistant settings", name)
	}
	switch name {
	case "list_dir":
		return prepareListDir(tc, rawArgs)
	case "read_file":
		return prepareReadFile(tc, rawArgs)
	case "search_files":
		return prepareSearchFiles(tc, rawArgs)
	case "glob":
		return prepareGlob(tc, rawArgs)
	case "read_image":
		return prepareReadImage(tc, rawArgs)
	case "write_file":
		return prepareWriteFile(tc, rawArgs)
	case "edit_file":
		return prepareEditFile(tc, rawArgs)
	case "multi_edit":
		return prepareMultiEdit(tc, rawArgs)
	case "organize_folder":
		return prepareOrganizeFolder(ctx, tc, rawArgs)
	case "fetch_web":
		return prepareFetchWeb(tc, rawArgs)
	case "web_search":
		return prepareWebSearch(tc, rawArgs)
	case "submit_web_form":
		return prepareSubmitWebForm(ctx, tc, rawArgs)
	case "run_command":
		return prepareRunCommand(tc, rawArgs)
	case "job_start", "job_list", "job_output", "job_kill":
		return prepareJobTool(tc, name, rawArgs)
	case "spawn_subagent":
		return prepareSpawnSubagent(tc, rawArgs)
	case "team_task_create", "team_task_list", "team_task_update":
		return prepareTeamTool(tc, name, rawArgs)
	case "enter_plan_mode":
		return prepareEnterPlanMode(tc, rawArgs)
	case "exit_plan_mode":
		return prepareExitPlanMode(tc, rawArgs)
	case "todo_write":
		return prepareTodoWrite(tc, rawArgs)
	case "ask_user_question":
		return prepareAskUserQuestion(tc, rawArgs)
	case "memory_read", "memory_write", "memory_search":
		if tc.req.DisableMemory {
			return nil, fmt.Errorf("tool %q is disabled in assistant settings", name)
		}
		return prepareMemoryTool(tc, name, rawArgs)
	case "use_skill":
		return prepareUseSkill(tc, rawArgs)
	case "propose_schedule":
		return prepareProposeSchedule(tc, rawArgs)
	case "list_schedules":
		return prepareListSchedules(tc)
	case "send_notification":
		return prepareSendNotification(tc, rawArgs)
	case "export_artifact":
		return prepareExportArtifact(tc, rawArgs)
	case "delegate_cli":
		return prepareDelegateCLI(tc, rawArgs)
	default:
		if ct, ok := tc.customTools[name]; ok {
			return prepareCustomTool(tc, ct, rawArgs)
		}
		if tc.disabledCustom[name] {
			return nil, fmt.Errorf("custom tool %q is disabled in assistant settings", name)
		}
		if tc.req.DisableMCPBridge && strings.HasPrefix(name, "mcp_") {
			return nil, fmt.Errorf("MCP tool %q is disabled in assistant settings", name)
		}
		if !tc.req.DisableMCPBridge && !tc.readOnly && tc.rt != nil && tc.rt.mcp != nil &&
			(tc.mcpToolNames[name] || strings.HasPrefix(name, "mcp_")) {
			return prepareMCPTool(tc, name, rawArgs)
		}
		return nil, fmt.Errorf("unknown tool %q", name)
	}
}

func argString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	default:
		return fmt.Sprint(x)
	}
}

// argStringStrict requires key to be explicitly present in m with a non-nil string value.
// An explicit empty string ("") is accepted; missing keys, nil values, and non-strings fail.
func argStringStrict(m map[string]any, key string) (string, error) {
	if m == nil {
		return "", fmt.Errorf("missing required parameter %q", key)
	}
	v, ok := m[key]
	if !ok || v == nil {
		return "", fmt.Errorf("missing required parameter %q", key)
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("parameter %q must be a string", key)
	}
	return s, nil
}

// validateToolArgs strictly validates args against def.InputSchema's required
// keys and declared JSON Schema property types before preview, approval, or execution.
func validateToolArgs(def ir.ToolDef, args map[string]any) error {
	if len(def.InputSchema) == 0 {
		return nil
	}
	return validateSchemaObject(def.Name, "", def.InputSchema, args)
}

func validateSchemaObject(toolName, pathPrefix string, schema map[string]any, obj map[string]any) error {
	reqKeys := extractRequiredKeys(schema["required"])
	props, _ := schema["properties"].(map[string]any)

	reqSet := make(map[string]bool, len(reqKeys))
	for _, k := range reqKeys {
		reqSet[k] = true
		label := schemaFieldLabel(pathPrefix, k)
		if obj == nil {
			return fmt.Errorf("invalid arguments for %s: missing required parameter %q", toolName, label)
		}
		val, exists := obj[k]
		if !exists || val == nil {
			return fmt.Errorf("invalid arguments for %s: missing required parameter %q", toolName, label)
		}
	}

	if len(props) == 0 || obj == nil {
		return nil
	}
	for k, val := range obj {
		propRaw, ok := props[k]
		if !ok {
			continue
		}
		propSchema, ok := propRaw.(map[string]any)
		if !ok {
			continue
		}
		label := schemaFieldLabel(pathPrefix, k)
		if val == nil {
			if reqSet[k] {
				return fmt.Errorf("invalid arguments for %s: required parameter %q must not be null", toolName, label)
			}
			continue
		}
		if err := validateSchemaValue(toolName, label, propSchema, val); err != nil {
			return err
		}
	}
	return nil
}

func validateSchemaValue(toolName, label string, propSchema map[string]any, val any) error {
	types := extractSchemaTypes(propSchema["type"])
	if len(types) > 0 {
		matched := false
		for _, typ := range types {
			if matchesSchemaType(typ, val) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("invalid arguments for %s: parameter %q must have type %s", toolName, label, strings.Join(types, "|"))
		}
	}

	if itemSchema, ok := propSchema["items"].(map[string]any); ok {
		rv := reflect.ValueOf(val)
		if rv.IsValid() && rv.Kind() == reflect.Slice {
			for i := 0; i < rv.Len(); i++ {
				elem := rv.Index(i).Interface()
				elemLabel := fmt.Sprintf("%s[%d]", label, i)
				if elem == nil {
					return fmt.Errorf("invalid arguments for %s: parameter %q must not be null", toolName, elemLabel)
				}
				if itemTypes := extractSchemaTypes(itemSchema["type"]); len(itemTypes) > 0 {
					elemMatch := false
					for _, t := range itemTypes {
						if matchesSchemaType(t, elem) {
							elemMatch = true
							break
						}
					}
					if !elemMatch {
						return fmt.Errorf("invalid arguments for %s: parameter %q must have type %s", toolName, elemLabel, strings.Join(itemTypes, "|"))
					}
				}
				if m, ok := asStringAnyMap(elem); ok {
					if err := validateSchemaObject(toolName, elemLabel, itemSchema, m); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func extractRequiredKeys(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, el := range v {
			if s, ok := el.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func extractSchemaTypes(raw any) []string {
	switch v := raw.(type) {
	case string:
		if s := strings.TrimSpace(v); s != "" {
			return []string{s}
		}
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, el := range v {
			if s, ok := el.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}

func matchesSchemaType(typ string, val any) bool {
	if val == nil {
		return typ == "null"
	}
	switch typ {
	case "string":
		_, ok := val.(string)
		return ok
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "integer":
		switch n := val.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			return true
		case float64:
			return !math.IsNaN(n) && !math.IsInf(n, 0) && n == math.Trunc(n)
		case float32:
			f := float64(n)
			return !math.IsNaN(f) && !math.IsInf(f, 0) && f == math.Trunc(f)
		case json.Number:
			_, err := n.Int64()
			return err == nil
		}
		return false
	case "number":
		switch n := val.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			return true
		case float64:
			return !math.IsNaN(n) && !math.IsInf(n, 0)
		case float32:
			f := float64(n)
			return !math.IsNaN(f) && !math.IsInf(f, 0)
		case json.Number:
			_, err := n.Float64()
			return err == nil
		}
		return false
	case "array":
		rv := reflect.ValueOf(val)
		return rv.IsValid() && (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array)
	case "object":
		rv := reflect.ValueOf(val)
		return rv.IsValid() && (rv.Kind() == reflect.Map || rv.Kind() == reflect.Struct)
	default:
		return true
	}
}

func asStringAnyMap(val any) (map[string]any, bool) {
	if m, ok := val.(map[string]any); ok {
		return m, true
	}
	if m, ok := val.(map[string]string); ok {
		out := make(map[string]any, len(m))
		for k, v := range m {
			out[k] = v
		}
		return out, true
	}
	return nil, false
}

func schemaFieldLabel(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

func sha256Bytes(data []byte) string {
	return digest(data)
}

func sha256File(path string) (hash string, existed bool, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", true, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", true, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", true, err
	}
	return hex.EncodeToString(h.Sum(nil)), true, nil
}

func verifyApprovalSnapshot(snap *fileApprovalSnapshot) error {
	if snap == nil {
		return nil
	}
	curSHA, curExisted, err := sha256File(snap.targetPath)
	if err != nil {
		return fmt.Errorf("verify file state before write: %w", err)
	}
	if curExisted != snap.existed || (curExisted && curSHA != snap.beforeSHA256) {
		return fmt.Errorf("%w: file %s modified on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(snap.targetPath))
	}
	return nil
}

func argBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.EqualFold(strings.TrimSpace(x), "true")
	}
	return false
}

func argInt(m map[string]any, key string, fallback int) int {
	if m == nil {
		return fallback
	}
	v, ok := m[key]
	if !ok || v == nil {
		return fallback
	}
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return int(n)
		}
	}
	return fallback
}

func argStringSlice(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func resolveToolPath(tc *toolContext, raw string, defaultWorkDir bool) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		if defaultWorkDir && tc.workDir != "" {
			p = tc.workDir
		} else {
			return "", errors.New("path is required when no working directory is configured")
		}
	}
	if len(p) > 4096 || !utf8.ValidString(p) || strings.IndexByte(p, 0) >= 0 {
		return "", ErrScope
	}
	if !filepath.IsAbs(p) {
		if tc.workDir == "" {
			return "", errors.New("relative path requires a configured working directory; provide an absolute path")
		}
		p = filepath.Join(tc.workDir, p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", ErrScope
	}
	return filepath.Clean(abs), nil
}

func isHardBlockedWritePath(abs string, dataDir string) bool {
	norm := strings.ToLower(filepath.ToSlash(filepath.Clean(abs)))
	blockedPrefixes := []string{
		"c:/windows",
		"c:/program files",
		"c:/program files (x86)",
		"c:/programdata",
		"c:/system volume information",
		"c:/$recycle.bin",
		"c:/recovery",
		"/etc",
		"/usr",
		"/bin",
		"/sbin",
		"/boot",
		"/dev",
		"/proc",
		"/sys",
		"/system",
		"/library",
	}
	for _, prefix := range blockedPrefixes {
		if norm == prefix || strings.HasPrefix(norm, prefix+"/") {
			return true
		}
	}
	// Protect Git internals from accidental corruption.
	for _, gitPart := range []string{"/.git/objects", "/.git/refs", "/.git/hooks", "/.git/head", "/.git/config", "/.git/index"} {
		if strings.Contains(norm, gitPart) {
			return true
		}
	}
	// Protect encrypted assistant data store and undo backups from tool writes.
	if dataDir != "" {
		storeRoot := strings.ToLower(filepath.ToSlash(filepath.Clean(filepath.Join(dataDir, "assistant"))))
		exportsRoot := storeRoot + "/exports"
		if (norm == storeRoot || strings.HasPrefix(norm, storeRoot+"/")) &&
			norm != exportsRoot && !strings.HasPrefix(norm, exportsRoot+"/") {
			return true
		}
	}
	return false
}

func isSensitiveCredentialPath(abs string, tc *toolContext) bool {
	clean := strings.ToLower(filepath.Clean(abs))
	if tc != nil && tc.allowedPaths[clean] {
		return false
	}
	base := strings.ToLower(filepath.Base(clean))
	if base == ".env.example" || strings.HasSuffix(base, ".env.example") {
		return false
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") || base == ".npmrc" || base == ".netrc" || base == ".pypirc" {
		return true
	}
	if base == "id_rsa" || base == "id_ed25519" || base == "id_ecdsa" || base == "id_dsa" {
		return true
	}
	switch filepath.Ext(base) {
	case ".pem", ".key", ".p12", ".pfx", ".jks", ".keystore":
		return true
	}
	if strings.HasPrefix(base, ".") {
		// Allow common non-secret developer dotfiles.
		switch base {
		case ".gitignore", ".gitattributes", ".editorconfig", ".dockerignore", ".prettierrc", ".eslintrc", ".golangci.yml", ".golangci.yaml":
			return false
		}
	}
	return !eligible(filepath.Base(abs))
}

func skipSearchDir(name string) bool {
	switch strings.ToLower(name) {
	case ".git", "node_modules", ".svn", ".hg", "__pycache__", ".venv", "venv", "target", ".idea", ".vs":
		return true
	}
	return false
}

// 1. list_dir
func prepareListDir(tc *toolContext, args map[string]any) (*preparedTool, error) {
	abs, err := resolveToolPath(tc, argString(args, "path"), true)
	if err != nil {
		return nil, err
	}
	recursive := argBool(args, "recursive")
	maxDepth := argInt(args, "max_depth", 1)
	if recursive && argInt(args, "max_depth", 0) == 0 {
		maxDepth = 2
	}
	if maxDepth < 1 {
		maxDepth = 1
	}
	if maxDepth > 3 {
		maxDepth = 3
	}
	return &preparedTool{
		stepTitle: "List " + filepath.Base(abs),
		stepKind:  "tool",
		risk:      RiskRead,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			info, err := os.Stat(abs)
			if err != nil {
				return "", fmt.Errorf("cannot access directory: %w", err)
			}
			if !info.IsDir() {
				return "", fmt.Errorf("%s is not a directory", abs)
			}
			var lines []string
			truncated := false
			var walk func(dir string, relPrefix string, depth int) error
			walk = func(dir string, relPrefix string, depth int) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				entries, err := os.ReadDir(dir)
				if err != nil {
					return err
				}
				slices.SortFunc(entries, func(a, b os.DirEntry) int {
					if a.IsDir() != b.IsDir() {
						if a.IsDir() {
							return -1
						}
						return 1
					}
					return strings.Compare(strings.ToLower(a.Name()), strings.ToLower(b.Name()))
				})
				for _, e := range entries {
					if len(lines) >= toolMaxDirEntries {
						truncated = true
						return nil
					}
					name := e.Name()
					rel := name
					if relPrefix != "" {
						rel = filepath.ToSlash(filepath.Join(relPrefix, name))
					}
					if e.IsDir() {
						if depth > 1 && skipSearchDir(name) {
							continue
						}
						lines = append(lines, "[DIR]  "+rel+"/")
						if recursive && depth < maxDepth && !skipSearchDir(name) {
							if err := walk(filepath.Join(dir, name), rel, depth+1); err != nil {
								return err
							}
						}
					} else {
						sizeStr := ""
						if fi, err := e.Info(); err == nil {
							sizeStr = fmt.Sprintf(" (%d B)", fi.Size())
						}
						lines = append(lines, "[FILE] "+rel+sizeStr)
					}
				}
				return nil
			}
			if err := walk(abs, "", 1); err != nil {
				return "", err
			}
			var out strings.Builder
			fmt.Fprintf(&out, "Directory: %s (%d entries)\n", abs, len(lines))
			for _, l := range lines {
				out.WriteString(l)
				out.WriteByte('\n')
			}
			if truncated {
				fmt.Fprintf(&out, "... [truncated at %d entries]\n", toolMaxDirEntries)
			}
			step.Summary = fmt.Sprintf("%d entries in %s", len(lines), filepath.Base(abs))
			return out.String(), nil
		},
	}, nil
}

// 2. read_file
func prepareReadFile(tc *toolContext, args map[string]any) (*preparedTool, error) {
	abs, err := resolveToolPath(tc, argString(args, "path"), false)
	if err != nil {
		return nil, err
	}
	if isSensitiveCredentialPath(abs, tc) {
		return nil, fmt.Errorf("reading sensitive credential file %q is blocked unless explicitly attached", filepath.Base(abs))
	}
	startLine := argInt(args, "start_line", 1)
	endLine := argInt(args, "end_line", 0)
	if startLine < 1 {
		startLine = 1
	}
	return &preparedTool{
		stepTitle: "Read " + filepath.Base(abs),
		stepKind:  "tool",
		risk:      RiskRead,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			f, err := os.Open(abs)
			if err != nil {
				return "", fmt.Errorf("open file: %w", err)
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				return "", err
			}
			if info.IsDir() {
				return "", fmt.Errorf("%s is a directory; use list_dir instead", abs)
			}
			if info.Size() > maxFileSize {
				return "", fmt.Errorf("file too large (%d bytes, max %d)", info.Size(), maxFileSize)
			}
			var raw []byte
			ext := extension(abs)
			switch ext {
			case ".docx", ".xlsx", ".pptx":
				raw, err = readOffice(ctx, f, info.Size(), ext)
				if err != nil {
					return "", fmt.Errorf("parse office document: %w", err)
				}
			default:
				raw, err = io.ReadAll(io.LimitReader(f, toolMaxFileLoad+1))
				if err != nil {
					return "", err
				}
				if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
					return "", errors.New("binary or non-UTF-8 file cannot be read as text")
				}
			}
			text := strings.TrimPrefix(string(raw), "\ufeff")
			text = strings.ReplaceAll(text, "\r\n", "\n")
			lines := strings.Split(text, "\n")
			totalLines := len(lines)
			if startLine > totalLines {
				return fmt.Sprintf("File %s has %d lines; start_line %d is past end.", abs, totalLines, startLine), nil
			}
			last := totalLines
			if endLine > 0 && endLine < last {
				last = endLine
			}
			if last < startLine {
				last = startLine
			}
			var out strings.Builder
			fmt.Fprintf(&out, "File: %s (lines %d-%d of %d)\n", abs, startLine, last, totalLines)
			truncated := len(raw) > toolMaxFileLoad
			for i := startLine; i <= last; i++ {
				line := fmt.Sprintf("%d: %s\n", i, lines[i-1])
				if out.Len()+len(line) > toolMaxReadBytes {
					truncated = true
					break
				}
				out.WriteString(line)
			}
			if truncated {
				fmt.Fprintf(&out, "... [truncated, total %d lines]\n", totalLines)
			}
			step.Summary = fmt.Sprintf("%s (%d lines)", filepath.Base(abs), totalLines)
			return out.String(), nil
		},
	}, nil
}

// 3. search_files
func prepareSearchFiles(tc *toolContext, args map[string]any) (*preparedTool, error) {
	query := argString(args, "query")
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("query is required")
	}
	abs, err := resolveToolPath(tc, argString(args, "path"), true)
	if err != nil {
		return nil, err
	}
	glob := strings.TrimSpace(argString(args, "glob"))
	useRegex := argBool(args, "regex")
	caseSensitive := argBool(args, "case_sensitive")
	var re *regexp.Regexp
	if useRegex {
		pat := query
		if !caseSensitive {
			pat = "(?i)" + pat
		}
		re, err = regexp.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf("invalid regex: %w", err)
		}
	}
	needle := query
	if !caseSensitive {
		needle = strings.ToLower(query)
	}
	return &preparedTool{
		stepTitle: "Search " + truncateRunes(query, 28),
		stepKind:  "tool",
		risk:      RiskRead,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			info, err := os.Stat(abs)
			if err != nil {
				return "", err
			}
			if !info.IsDir() {
				return "", fmt.Errorf("%s is not a directory", abs)
			}
			var hits []string
			scanned := 0
			truncated := false
			stopErr := errors.New("stop")
			walkErr := filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if d.IsDir() {
					if p != abs && skipSearchDir(d.Name()) {
						return filepath.SkipDir
					}
					return nil
				}
				if !d.Type().IsRegular() {
					return nil
				}
				if glob != "" {
					if ok, _ := filepath.Match(glob, d.Name()); !ok {
						return nil
					}
				}
				if isSensitiveCredentialPath(p, tc) {
					return nil
				}
				fi, err := d.Info()
				if err != nil || fi.Size() == 0 || fi.Size() > toolMaxSearchFile {
					return nil
				}
				data, err := os.ReadFile(p)
				if err != nil {
					return nil
				}
				probe := data
				if len(probe) > 512 {
					probe = probe[:512]
				}
				if bytes.IndexByte(probe, 0) >= 0 || !utf8.Valid(data) {
					return nil
				}
				scanned++
				rel, _ := filepath.Rel(abs, p)
				rel = filepath.ToSlash(rel)
				lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
				for idx, line := range lines {
					var matched bool
					if re != nil {
						matched = re.MatchString(line)
					} else if caseSensitive {
						matched = strings.Contains(line, needle)
					} else {
						matched = strings.Contains(strings.ToLower(line), needle)
					}
					if matched {
						hits = append(hits, fmt.Sprintf("%s:%d: %s", rel, idx+1, truncateRunes(strings.TrimSpace(line), 240)))
						if len(hits) >= toolMaxSearchHits {
							truncated = true
							return stopErr
						}
					}
				}
				return nil
			})
			if walkErr != nil && !errors.Is(walkErr, stopErr) {
				return "", walkErr
			}
			var out strings.Builder
			fmt.Fprintf(&out, "Matches: %d (scanned %d files in %s)\n", len(hits), scanned, abs)
			for _, h := range hits {
				out.WriteString(h)
				out.WriteByte('\n')
			}
			if truncated {
				fmt.Fprintf(&out, "... [truncated at %d matches]\n", toolMaxSearchHits)
			}
			step.Summary = fmt.Sprintf("%d matches across %d files", len(hits), scanned)
			return out.String(), nil
		},
	}, nil
}

// 4. write_file
func prepareWriteFile(tc *toolContext, args map[string]any) (*preparedTool, error) {
	pathStr, err := argStringStrict(args, "path")
	if err != nil {
		return nil, err
	}
	abs, err := resolveToolPath(tc, pathStr, false)
	if err != nil {
		return nil, err
	}
	if isHardBlockedWritePath(abs, tc.dataDir) {
		return nil, fmt.Errorf("writing to protected path %q is not allowed", abs)
	}
	content, err := argStringStrict(args, "content")
	if err != nil {
		return nil, err
	}
	if len(content) > toolMaxWriteBytes || !utf8.ValidString(content) || strings.IndexByte(content, 0) >= 0 {
		return nil, ErrLimit
	}
	oldText := ""
	existed := false
	beforeSHA := ""
	if fi, statErr := os.Lstat(abs); statErr == nil {
		if fi.IsDir() {
			return nil, fmt.Errorf("%s is a directory", abs)
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", abs)
		}
		existed = true
		if fi.Size() <= toolMaxFileLoad {
			raw, rerr := os.ReadFile(abs)
			if rerr != nil {
				return nil, fmt.Errorf("read existing file for preview: %w", rerr)
			}
			beforeSHA = sha256Bytes(raw)
			if utf8.Valid(raw) {
				oldText = string(raw)
			}
		} else {
			h, _, herr := sha256File(abs)
			if herr != nil {
				return nil, fmt.Errorf("hash existing file for preview: %w", herr)
			}
			beforeSHA = h
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("stat target file: %w", statErr)
	}
	plannedBytes := []byte(content)
	snap := &fileApprovalSnapshot{
		targetPath:     abs,
		existed:        existed,
		beforeSHA256:   beforeSHA,
		plannedContent: plannedBytes,
		afterSHA256:    sha256Bytes(plannedBytes),
	}
	diff := unifiedDiff(filepath.Base(abs), oldText, content)
	outsideWorkDir := tc.workDir != "" && !isPathWithin(abs, tc.workDir)
	action := "create_file"
	if existed {
		action = "overwrite_file"
	}
	return &preparedTool{
		stepTitle:      "Write " + filepath.Base(abs),
		stepKind:       "tool",
		risk:           RiskWrite,
		approvalAction: action,
		approvalDetail: abs,
		approvalDanger: outsideWorkDir,
		approvalSnap:   snap,
		diff:           diff,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if err := verifyApprovalSnapshot(snap); err != nil {
				return "", err
			}
			bakPath, prevExisted, err := createUndoBackupChecked(tc.dataDir, abs, snap)
			if err != nil {
				return "", fmt.Errorf("create undo backup: %w", err)
			}
			if err := os.MkdirAll(filepath.Dir(abs), 0755); err != nil {
				if bakPath != "" {
					_ = os.Remove(bakPath)
				}
				return "", fmt.Errorf("create parent dir: %w", err)
			}
			if err := writeProjectFileChecked(abs, snap.plannedContent, 0600, snap.existed, snap.beforeSHA256); err != nil {
				return "", fmt.Errorf("write file: %w", recordWriteFailure(step, abs, bakPath, snap.beforeSHA256, err))
			}
			step.Undoable = true
			step.UndoTargetPath = abs
			step.UndoExisted = prevExisted
			step.UndoBackupPath = bakPath
			step.UndoBeforeSHA256 = snap.beforeSHA256
			step.UndoAfterSHA256 = snap.afterSHA256
			step.Summary = fmt.Sprintf("Wrote %d bytes to %s", len(snap.plannedContent), filepath.Base(abs))
			return fmt.Sprintf("Successfully wrote %d bytes to %s", len(snap.plannedContent), abs), nil
		},
	}, nil
}

// 5. edit_file
func prepareEditFile(tc *toolContext, args map[string]any) (*preparedTool, error) {
	pathStr, err := argStringStrict(args, "path")
	if err != nil {
		return nil, err
	}
	abs, err := resolveToolPath(tc, pathStr, false)
	if err != nil {
		return nil, err
	}
	if isHardBlockedWritePath(abs, tc.dataDir) {
		return nil, fmt.Errorf("editing protected path %q is not allowed", abs)
	}
	target, err := argStringStrict(args, "target")
	if err != nil {
		return nil, err
	}
	replacement, err := argStringStrict(args, "replacement")
	if err != nil {
		return nil, err
	}
	replaceAll := argBool(args, "replace_all")
	if target == "" {
		return nil, errors.New("target text must not be empty")
	}
	if !utf8.ValidString(target) || !utf8.ValidString(replacement) || strings.IndexByte(replacement, 0) >= 0 {
		return nil, ErrInput
	}
	fi, statErr := os.Lstat(abs)
	if statErr != nil {
		return nil, fmt.Errorf("read file for edit: %w", statErr)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrScope, filepath.Base(abs))
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("read file for edit: %w", err)
	}
	if len(raw) > toolMaxWriteBytes || bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return nil, errors.New("file is binary or exceeds editable size limit")
	}
	beforeSHA := sha256Bytes(raw)
	oldText := string(raw)
	count := strings.Count(oldText, target)
	if count == 0 {
		return nil, errors.New("target text not found in file; read the file first to obtain exact content")
	}
	if !replaceAll && count > 1 {
		return nil, fmt.Errorf("target text matched %d occurrences; provide more surrounding context or set replace_all=true", count)
	}
	var previewNew string
	appliedCount := 1
	if replaceAll {
		previewNew = strings.ReplaceAll(oldText, target, replacement)
		appliedCount = count
	} else {
		previewNew = strings.Replace(oldText, target, replacement, 1)
	}
	plannedBytes := []byte(previewNew)
	if len(plannedBytes) > toolMaxWriteBytes {
		return nil, ErrLimit
	}
	snap := &fileApprovalSnapshot{
		targetPath:     abs,
		existed:        true,
		beforeSHA256:   beforeSHA,
		plannedContent: plannedBytes,
		afterSHA256:    sha256Bytes(plannedBytes),
	}
	diff := unifiedDiff(filepath.Base(abs), oldText, previewNew)
	outsideWorkDir := tc.workDir != "" && !isPathWithin(abs, tc.workDir)
	return &preparedTool{
		stepTitle:      "Edit " + filepath.Base(abs),
		stepKind:       "tool",
		risk:           RiskWrite,
		approvalAction: "edit_file",
		approvalDetail: abs,
		approvalDanger: outsideWorkDir,
		approvalSnap:   snap,
		diff:           diff,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if err := verifyApprovalSnapshot(snap); err != nil {
				return "", err
			}
			bakPath, _, err := createUndoBackupChecked(tc.dataDir, abs, snap)
			if err != nil {
				return "", fmt.Errorf("create undo backup: %w", err)
			}
			if err := writeProjectFileChecked(abs, snap.plannedContent, 0600, true, snap.beforeSHA256); err != nil {
				return "", fmt.Errorf("write edited file: %w", recordWriteFailure(step, abs, bakPath, snap.beforeSHA256, err))
			}
			step.Undoable = true
			step.UndoTargetPath = abs
			step.UndoExisted = true
			step.UndoBackupPath = bakPath
			step.UndoBeforeSHA256 = snap.beforeSHA256
			step.UndoAfterSHA256 = snap.afterSHA256
			step.Summary = fmt.Sprintf("Edited %s (%d replacement(s))", filepath.Base(abs), appliedCount)
			return fmt.Sprintf("Successfully edited %s (%d replacement(s))", abs, appliedCount), nil
		},
	}, nil
}

// 6. organize_folder
func prepareOrganizeFolder(ctx context.Context, tc *toolContext, args map[string]any) (*preparedTool, error) {
	abs, err := resolveToolPath(tc, argString(args, "path"), true)
	if err != nil {
		return nil, err
	}
	if isHardBlockedWritePath(abs, tc.dataDir) {
		return nil, fmt.Errorf("organizing protected directory %q is not allowed", abs)
	}
	var customItems []MovePlanItem
	if rawPlan, ok := args["plan"]; ok && rawPlan != nil {
		b, merr := json.Marshal(rawPlan)
		if merr != nil {
			return nil, fmt.Errorf("invalid plan: %w", merr)
		}
		if uerr := json.Unmarshal(b, &customItems); uerr != nil {
			return nil, fmt.Errorf("parse plan items: %w", uerr)
		}
	}
	var moves []Move
	if len(customItems) > 0 {
		moves, err = PlanCustomMoves(ctx, abs, customItems)
	} else {
		moves, err = PlanAutoMoves(ctx, abs)
	}
	if err != nil {
		return nil, fmt.Errorf("plan folder moves: %w", err)
	}
	if len(moves) == 0 {
		return &preparedTool{
			stepTitle:    "Organize " + filepath.Base(abs),
			stepSummary:  "No eligible files to move",
			stepKind:     "tool",
			risk:         RiskRead,
			immediate:    true,
			immediateOut: fmt.Sprintf("No eligible files to move in %s.", abs),
		}, nil
	}
	var preview strings.Builder
	fmt.Fprintf(&preview, "Directory: %s (%d moves)\n", abs, len(moves))
	for i, m := range moves {
		if i >= 40 {
			fmt.Fprintf(&preview, "... and %d more moves\n", len(moves)-i)
			break
		}
		fmt.Fprintf(&preview, "  %s -> %s\n", m.Name, filepath.ToSlash(m.Destination))
	}
	planned := slices.Clone(moves)
	return &preparedTool{
		stepTitle:      fmt.Sprintf("Organize %s (%d files)", filepath.Base(abs), len(planned)),
		stepKind:       "tool",
		risk:           RiskWrite,
		approvalAction: "organize_folder",
		approvalDetail: fmt.Sprintf("%s (%d files)", abs, len(planned)),
		diff:           preview.String(),
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if err := ApplyAndCommitMoves(ctx, abs, planned); err != nil {
				return "", fmt.Errorf("apply folder moves: %w", err)
			}
			afterHashes := make(map[string]string, len(planned))
			for _, m := range planned {
				destPath := filepath.Clean(filepath.Join(abs, m.Destination))
				if h, existed, herr := sha256File(destPath); herr == nil && existed {
					afterHashes[destPath] = h
				}
			}
			step.Undoable = true
			step.UndoMoveRoot = abs
			step.UndoMoves = slices.Clone(planned)
			step.UndoMoveAfterHashes = afterHashes
			step.Summary = fmt.Sprintf("Moved %d files in %s", len(planned), filepath.Base(abs))
			return fmt.Sprintf("Successfully organized %d files in %s.\n%s", len(planned), abs, preview.String()), nil
		},
	}, nil
}

// 7. fetch_web
func prepareFetchWeb(tc *toolContext, args map[string]any) (*preparedTool, error) {
	rawURL := strings.TrimSpace(argString(args, "url"))
	u, err := publicURL(rawURL)
	if err != nil {
		return nil, errors.New("url must be a valid public http:// or https:// address")
	}
	useBrowser := argBool(args, "use_browser")
	linkText := strings.TrimSpace(argString(args, "link"))
	return &preparedTool{
		stepTitle: "Fetch " + u.Host,
		stepKind:  "tool",
		risk:      RiskRead,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if useBrowser || linkText != "" {
				p, err := tc.rt.browser(ctx, Web{URL: rawURL, Link: linkText}, "", false)
				if err != nil {
					return "", fmt.Errorf("browser fetch failed: %w", err)
				}
				body := truncateBytes(p.Text, toolMaxWebText)
				step.Summary = fmt.Sprintf("Fetched %s (%d bytes)", p.Origin, len(body))
				return fmt.Sprintf("URL: %s\n\n%s", p.Origin, body), nil
			}
			finalURL, markup, err := readPage(ctx, tc.rt.client, u)
			if err != nil {
				return "", fmt.Errorf("http fetch failed: %w", err)
			}
			text, err := pageText(markup)
			if err != nil {
				return "", fmt.Errorf("extract page text: %w", err)
			}
			links := extractPageLinks(finalURL, markup, 30)
			var out strings.Builder
			fmt.Fprintf(&out, "URL: %s\n\n%s", finalURL.String(), truncateBytes(text, toolMaxWebText))
			if len(links) > 0 {
				out.WriteString("\n\n--- Links ---\n")
				for _, l := range links {
					out.WriteString(l)
					out.WriteByte('\n')
				}
			}
			step.Summary = fmt.Sprintf("Fetched %s (%d bytes, %d links)", finalURL.Host, len(text), len(links))
			return out.String(), nil
		},
	}, nil
}

func extractPageLinks(base *url.URL, markup string, limit int) []string {
	root, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if len(out) >= limit {
			return
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			var href string
			for _, a := range n.Attr {
				if a.Key == "href" {
					href = strings.TrimSpace(a.Val)
					break
				}
			}
			if href != "" && !strings.HasPrefix(href, "#") && !strings.HasPrefix(strings.ToLower(href), "javascript:") {
				if resolved, err := base.Parse(href); err == nil && (resolved.Scheme == "http" || resolved.Scheme == "https") {
					s := resolved.String()
					if !seen[s] {
						seen[s] = true
						label := strings.Join(strings.Fields(nodeInnerText(n)), " ")
						if label != "" {
							out = append(out, fmt.Sprintf("- %s: %s", truncateRunes(label, 60), s))
						} else {
							out = append(out, "- "+s)
						}
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}

func nodeInnerText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			b.WriteByte(' ')
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// 8. submit_web_form
func prepareSubmitWebForm(ctx context.Context, tc *toolContext, args map[string]any) (*preparedTool, error) {
	rawURL := strings.TrimSpace(argString(args, "url"))
	u, err := publicURL(rawURL)
	if err != nil || u.Scheme != "https" {
		return nil, errors.New("submit_web_form requires a public https:// URL")
	}
	fieldsText, err := parseFormFieldsArg(args["fields"])
	if err != nil || strings.TrimSpace(fieldsText) == "" {
		return nil, errors.New("fields must be a non-empty key-value object or name=value lines")
	}
	w := Web{URL: rawURL, Fields: fieldsText}
	preview, err := w.FormPreview("")
	if err != nil {
		return nil, fmt.Errorf("invalid form fields: %w", err)
	}
	inspected, err := tc.rt.browser(ctx, w, "", false)
	if err != nil {
		return nil, fmt.Errorf("inspect form before approval: %w", err)
	}
	if inspected.Action == "" || inspected.FormHash == "" {
		return nil, errors.New("matching POST form not found on page")
	}
	detail := fmt.Sprintf("POST %s (from %s)", inspected.Action, u.Host)
	outboundKey := "submit_web_form\x00" + strings.TrimSpace(inspected.Action) + "\x00" + digest([]byte(fieldsText))
	return &preparedTool{
		stepTitle:      "Submit form on " + u.Host,
		stepKind:       "tool",
		risk:           RiskExternal,
		approvalAction: "submit_web_form",
		approvalDetail: detail,
		approvalDanger: true,
		outboundKey:    outboundKey,
		diff:           fmt.Sprintf("Target: %s\nAction: %s\n\n%s", rawURL, inspected.Action, preview),
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if _, err := tc.rt.browser(ctx, w, "", true, inspected.Action, inspected.FormHash); err != nil {
				if !confirmedNoDelivery(err) {
					step.DeliveryUncertain = true
				}
				return "", fmt.Errorf("submit form: %w", err)
			}
			step.Summary = "Submitted form to " + u.Host
			return fmt.Sprintf("Form submitted successfully to %s.", inspected.Action), nil
		},
	}, nil
}

func parseFormFieldsArg(raw any) (string, error) {
	switch v := raw.(type) {
	case string:
		return v, nil
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		for _, k := range keys {
			val := fmt.Sprint(v[k])
			if strings.ContainsAny(k, "\r\n=") || strings.ContainsAny(val, "\r\n") {
				return "", ErrInput
			}
			fmt.Fprintf(&b, "%s=%s\n", k, val)
		}
		return b.String(), nil
	default:
		return "", ErrInput
	}
}

// 9. run_command
func prepareRunCommand(tc *toolContext, args map[string]any) (*preparedTool, error) {
	cmdText := strings.TrimSpace(argString(args, "command"))
	if cmdText == "" {
		return nil, errors.New("command is required")
	}
	cwd := strings.TrimSpace(argString(args, "cwd"))
	if cwd == "" {
		cwd = tc.workDir
	} else {
		var err error
		cwd, err = resolveToolPath(tc, cwd, false)
		if err != nil {
			return nil, err
		}
	}
	timeoutSec := argInt(args, "timeout_seconds", int(defaultExecTimeout/time.Second))
	shell := argString(args, "shell")
	req := ExecRequest{
		Command: cmdText,
		WorkDir: cwd,
		Shell:   shell,
		Timeout: time.Duration(timeoutSec) * time.Second,
		MaxOut:  defaultExecMaxOut,
	}
	norm, err := normalizeExecRequest(req)
	if err != nil {
		return nil, fmt.Errorf("invalid command request: %w", err)
	}
	return &preparedTool{
		stepTitle:      "Run " + truncateRunes(cmdText, 40),
		stepKind:       "tool",
		risk:           RiskExec,
		safeReadExec:   isSafeReadOnlyCommand(cmdText),
		approvalAction: "run_command",
		approvalDetail: fmt.Sprintf("[%s] %s", norm.WorkDir, cmdText),
		approvalDanger: isDangerousCommand(cmdText),
		diff:           fmt.Sprintf("cwd: %s\ntimeout: %s\ncommand: %s", norm.WorkDir, norm.Timeout, cmdText),
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			res, err := execBoundedCommand(ctx, norm)
			return finalizeExecToolResult(step, res, err)
		},
	}, nil
}

// 10. spawn_subagent -> implemented in harness_subagent.go

// 11. propose_schedule
func prepareProposeSchedule(tc *toolContext, args map[string]any) (*preparedTool, error) {
	title := strings.TrimSpace(argString(args, "title"))
	instr := strings.TrimSpace(argString(args, "instruction"))
	repeat := strings.ToLower(strings.TrimSpace(argString(args, "repeat")))
	hour := argInt(args, "hour", -1)
	minute := argInt(args, "minute", 0)
	day := argInt(args, "day", 0)
	if title == "" || instr == "" {
		return nil, errors.New("title and instruction are required")
	}
	sched := Schedule{Repeat: repeat, Hour: hour, Minute: minute, Day: day}
	if !sched.Valid() {
		return nil, fmt.Errorf("invalid schedule (%s %02d:%02d day=%d)", repeat, hour, minute, day)
	}
	paths := argStringSlice(args, "paths")
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("schedule path must be absolute: %s", p)
		}
	}
	webURL := strings.TrimSpace(argString(args, "web_url"))
	if webURL != "" {
		if _, err := publicURL(webURL); err != nil {
			return nil, errors.New("web_url must be a valid public URL")
		}
	}
	ch := Channel(strings.ToLower(strings.TrimSpace(argString(args, "delivery_channel"))))
	addr := strings.TrimSpace(argString(args, "delivery_address"))
	switch ch {
	case Draft, Feishu, WeCom, DingTalk, Webhook, SMTP:
	default:
		return nil, fmt.Errorf("unsupported delivery_channel %q", ch)
	}
	prop := &ScheduleProposal{
		WorkDir:         tc.workDir,
		PlanMode:        tc.isPlanActive(),
		Title:           truncateRunes(title, 120),
		Instruction:     instr,
		Repeat:          repeat,
		Hour:            hour,
		Minute:          minute,
		Day:             day,
		Paths:           paths,
		WebURL:          webURL,
		DeliveryChannel: ch,
		DeliveryAddress: addr,
	}
	return &preparedTool{
		stepTitle: "Schedule: " + prop.Title,
		stepKind:  "schedule",
		risk:      RiskRead,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			step.Kind = "schedule"
			step.ScheduleProposal = prop.clone()
			step.Summary = fmt.Sprintf("%s %02d:%02d (awaiting user confirmation)", prop.Repeat, prop.Hour, prop.Minute)
			return fmt.Sprintf("Schedule proposal '%s' (%s at %02d:%02d) has been presented to the user as an interactive confirmation card. Inform the user they can click Confirm to activate it.", prop.Title, prop.Repeat, prop.Hour, prop.Minute), nil
		},
	}, nil
}

// 12. list_schedules
func prepareListSchedules(tc *toolContext) (*preparedTool, error) {
	return &preparedTool{
		stepTitle: "List scheduled tasks",
		stepKind:  "tool",
		risk:      RiskRead,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			tasks := tc.rt.listTasks()
			if len(tasks) == 0 {
				step.Summary = "0 scheduled tasks"
				return "No scheduled tasks exist yet.", nil
			}
			var out strings.Builder
			fmt.Fprintf(&out, "Scheduled tasks (%d):\n", len(tasks))
			for _, t := range tasks {
				status := string(t.Current.Phase)
				if t.Paused {
					status += " (paused)"
				}
				nextStr := "none"
				if !t.Next.IsZero() {
					nextStr = t.Next.Local().Format("2006-01-02 15:04")
				}
				cadence := "one-shot"
				if t.Schedule.Valid() {
					cadence = fmt.Sprintf("%s %02d:%02d", t.Schedule.Repeat, t.Schedule.Hour, t.Schedule.Minute)
				}
				fmt.Fprintf(&out, "- id=%s | cadence=%s | next=%s | status=%s | task=%s\n",
					t.ID, cadence, nextStr, status, truncateRunes(t.Request.Instruction, 100))
			}
			step.Summary = fmt.Sprintf("%d scheduled tasks", len(tasks))
			return out.String(), nil
		},
	}, nil
}

// 13. send_notification
func prepareSendNotification(tc *toolContext, args map[string]any) (*preparedTool, error) {
	ch := Channel(strings.ToLower(strings.TrimSpace(argString(args, "channel"))))
	addr := strings.TrimSpace(argString(args, "address"))
	msg := argString(args, "message")
	d := Delivery{
		Channel:  ch,
		Address:  addr,
		Secret:   argString(args, "secret"),
		Server:   strings.TrimSpace(argString(args, "server")),
		Account:  strings.TrimSpace(argString(args, "account")),
		Password: argString(args, "password"),
	}
	runID := uuid.NewString()
	if err := checkMessage(runID, msg); err != nil {
		return nil, errors.New("message must be non-empty valid UTF-8 within length limits")
	}
	switch ch {
	case Feishu, WeCom, DingTalk, Webhook:
		u, err := publicURL(addr)
		if err != nil || u.Scheme != "https" || !d.allows(u) {
			return nil, fmt.Errorf("invalid %s webhook URL", ch)
		}
		if ch == WeCom && len(msg) > 2048 {
			return nil, errors.New("WeCom message exceeds 2048-byte limit")
		}
	case SMTP:
		if !validRecipient(d.Address) || !validRecipient(d.Account) || d.Password == "" {
			return nil, errors.New("SMTP requires valid address, account, and password")
		}
		if _, _, err := smtpEndpoint(d.Server); err != nil {
			return nil, errors.New("SMTP server must be public host:465 or host:587")
		}
	default:
		return nil, fmt.Errorf("unsupported notification channel %q", ch)
	}
	dest := d.Destination()
	outboundKey := "send_notification\x00" + string(ch) + "\x00" + strings.ToLower(strings.TrimSpace(addr)) + "\x00" + digest([]byte(msg))
	return &preparedTool{
		stepTitle:      fmt.Sprintf("Send %s notification", ch),
		stepKind:       "tool",
		risk:           RiskExternal,
		approvalAction: "send_notification",
		approvalDetail: fmt.Sprintf("%s -> %s", ch, dest),
		approvalDanger: true,
		outboundKey:    outboundKey,
		diff:           fmt.Sprintf("Channel: %s\nDestination: %s\n\n%s", ch, dest, truncateRunes(msg, 1200)),
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			var err error
			if ch == SMTP {
				err = tc.rt.sendMail(ctx, d, runID, msg)
			} else {
				err = postWebhook(ctx, tc.rt.client, d, runID, msg, time.Now())
			}
			if err != nil {
				if !confirmedNoDelivery(err) {
					step.DeliveryUncertain = true
				}
				return "", fmt.Errorf("send notification failed: %w", err)
			}
			step.Summary = fmt.Sprintf("Sent via %s to %s", ch, dest)
			return fmt.Sprintf("Notification delivered via %s to %s.", ch, dest), nil
		},
	}, nil
}

// 14. export_artifact
func prepareExportArtifact(tc *toolContext, args map[string]any) (*preparedTool, error) {
	if tc.dataDir == "" {
		return nil, errors.New("data directory is not configured for exports")
	}
	kind := strings.ToLower(strings.TrimSpace(argString(args, "kind")))
	title := strings.TrimSpace(argString(args, "title"))
	content := argString(args, "content")
	startStr := strings.TrimSpace(argString(args, "start_time"))
	if title == "" || content == "" {
		return nil, errors.New("title and content are required")
	}
	if !validDraftText(title) {
		return nil, ErrInput
	}
	var ext, body string
	switch kind {
	case "markdown", "md":
		var err error
		ext, body, err = DraftFile("markdown", title, content, time.Time{})
		if err != nil {
			return nil, err
		}
	case "text", "result":
		var err error
		ext, body, err = DraftFile("result", title, content, time.Time{})
		if err != nil {
			return nil, err
		}
	case "mail":
		var err error
		ext, body, err = DraftFile("mail", title, content, time.Time{})
		if err != nil {
			return nil, err
		}
	case "calendar":
		start, err := time.Parse(time.RFC3339, startStr)
		if err != nil {
			return nil, errors.New("calendar export requires RFC3339 start_time")
		}
		ext, body, err = DraftFile("calendar", title, content, start)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported export kind %q (use markdown, text, mail, or calendar)", kind)
	}
	return &preparedTool{
		stepTitle:      fmt.Sprintf("Export %s (%s)", title, ext),
		stepKind:       "tool",
		risk:           RiskWrite,
		approvalAction: "export_artifact",
		approvalDetail: fmt.Sprintf("%s (%s)", title, ext),
		diff:           truncateRunes(body, 2000),
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			var dest string
			var err error
			if ext == ".md" {
				dest, err = writeMarkdownExport(tc.dataDir, body)
			} else {
				dest, err = OpenableResult(tc.dataDir, ext, body)
			}
			if err != nil {
				return "", fmt.Errorf("export artifact: %w", err)
			}
			step.Undoable = true
			step.UndoTargetPath = dest
			step.UndoExisted = false
			step.UndoBeforeSHA256 = ""
			step.UndoAfterSHA256 = sha256Bytes([]byte(body))
			step.Summary = "Exported " + filepath.Base(dest)
			return fmt.Sprintf("Exported artifact to %s", dest), nil
		},
	}, nil
}

func writeMarkdownExport(dir, body string) (string, error) {
	return OpenableResult(dir, ".md", body)
}

// 15. delegate_cli
func prepareDelegateCLI(tc *toolContext, args map[string]any) (*preparedTool, error) {
	if !tc.req.AllowCLIDelegate {
		return nil, errors.New("CLI delegation is disabled for this request")
	}
	clis := tc.rt.cliSources()
	if len(clis) == 0 {
		return nil, errors.New("no installed CLI delegate is available")
	}
	promptText := strings.TrimSpace(argString(args, "prompt"))
	if promptText == "" {
		return nil, errors.New("prompt is required")
	}
	systemText := strings.TrimSpace(argString(args, "system"))
	want := strings.TrimSpace(argString(args, "cli_id"))
	chosen := clis[0]
	if want != "" {
		found := false
		for _, c := range clis {
			if c.ID == want || strings.EqualFold(c.Label, want) {
				chosen = c
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("CLI delegate %q not found", want)
		}
	}
	return &preparedTool{
		stepTitle:      "Delegate to " + chosen.Label,
		stepKind:       "tool",
		risk:           RiskExec,
		approvalAction: "delegate_cli",
		approvalDetail: fmt.Sprintf("%s (%s)", chosen.Label, chosen.Target),
		diff:           truncateRunes(promptText, 1200),
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			ans, err := chosen.Generate(ctx, systemText, promptText)
			if err != nil {
				return "", fmt.Errorf("CLI delegate %s failed: %w", chosen.Label, err)
			}
			step.Summary = fmt.Sprintf("%s returned %d chars", chosen.Label, len(ans.Text))
			return truncateBytes(ans.Text, toolMaxOutputBytes), nil
		},
	}, nil
}

// 16. user-defined custom tools (command | http)
var customLoopbackClient = loopbackCustomToolClient()

func loopbackCustomToolClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext:            loopbackOnlyDial,
			MaxResponseHeaderBytes: 64 << 10,
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  25 * time.Second,
			IdleConnTimeout:        15 * time.Second,
		},
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func loopbackOnlyDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, ErrTarget
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, ErrTarget
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	for _, ip := range ips {
		if ip.Zone() != "" || !ip.Unmap().IsLoopback() {
			continue
		}
		if c, derr := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); derr == nil {
			return c, nil
		}
	}
	return nil, ErrTarget
}

func prepareCustomTool(tc *toolContext, ct CustomToolSpec, rawArgs map[string]any) (*preparedTool, error) {
	values, err := extractCustomToolValues(ct, rawArgs)
	if err != nil {
		return nil, err
	}
	switch ct.Kind {
	case "command":
		return prepareCustomCommandTool(tc, ct, values)
	case "http":
		return prepareCustomHTTPTool(tc, ct, values)
	default:
		return nil, fmt.Errorf("unsupported custom tool kind %q", ct.Kind)
	}
}

func extractCustomToolValues(ct CustomToolSpec, rawArgs map[string]any) (map[string]string, error) {
	values := make(map[string]string, max(len(ct.Params), len(rawArgs)))
	if len(ct.Params) > 0 {
		for _, p := range ct.Params {
			val := argString(rawArgs, p.Name)
			if !utf8.ValidString(val) || strings.IndexByte(val, 0) >= 0 || len(val) > maxExecCommandLen {
				return nil, fmt.Errorf("custom tool %q parameter %q is invalid or too long", ct.Name, p.Name)
			}
			if p.Required && strings.TrimSpace(val) == "" {
				return nil, fmt.Errorf("custom tool %q requires parameter %q", ct.Name, p.Name)
			}
			values[p.Name] = val
		}
		return values, nil
	}
	if len(rawArgs) == 0 {
		return values, nil
	}
	keys := make([]string, 0, len(rawArgs))
	for k := range rawArgs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !customToolParamRe.MatchString(k) {
			continue
		}
		if len(values) >= MaxCustomToolParams {
			break
		}
		val := argString(rawArgs, k)
		if !utf8.ValidString(val) || strings.IndexByte(val, 0) >= 0 || len(val) > maxExecCommandLen {
			return nil, fmt.Errorf("custom tool %q parameter %q is invalid or too long", ct.Name, k)
		}
		values[k] = val
	}
	return values, nil
}

func lookupCustomArg(values map[string]string, key string) (string, bool) {
	if v, ok := values[key]; ok {
		return v, true
	}
	for k, v := range values {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}

const disallowedShellSubChars = "\r\n\x00|&;<>`$()%^!\"'"

func expandCustomCommandTemplate(tmpl string, values map[string]string) (string, error) {
	var subErr error
	out := customPlaceholderRe.ReplaceAllStringFunc(tmpl, func(match string) string {
		if subErr != nil {
			return match
		}
		key := match[2 : len(match)-2]
		val, _ := lookupCustomArg(values, key)
		if strings.ContainsAny(val, disallowedShellSubChars) {
			subErr = fmt.Errorf("parameter %q contains disallowed shell metacharacters for inline {{%s}}; use AGENT_TOOL_ARG_%s env var instead", key, key, strings.ToUpper(key))
			return ""
		}
		return val
	})
	if subErr != nil {
		return "", subErr
	}
	return out, nil
}

func prepareCustomCommandTool(tc *toolContext, ct CustomToolSpec, values map[string]string) (*preparedTool, error) {
	expandedCmd, err := expandCustomCommandTemplate(ct.Command, values)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	extraEnv := make([]string, 0, len(keys))
	for _, k := range keys {
		extraEnv = append(extraEnv, "AGENT_TOOL_ARG_"+strings.ToUpper(k)+"="+values[k])
	}
	req := ExecRequest{
		Command: expandedCmd,
		WorkDir: tc.workDir,
		Shell:   "auto",
		Timeout: defaultExecTimeout,
		MaxOut:  defaultExecMaxOut,
		Env:     extraEnv,
	}
	norm, err := normalizeExecRequest(req)
	if err != nil {
		return nil, fmt.Errorf("invalid custom command tool %q: %w", ct.Name, err)
	}
	return &preparedTool{
		stepTitle:      "Tool: " + ct.Name,
		stepKind:       "tool",
		risk:           ct.EffectiveRisk(),
		approvalAction: "custom_tool:" + ct.Name,
		approvalDetail: fmt.Sprintf("[%s] %s", norm.WorkDir, expandedCmd),
		approvalDanger: isDangerousCommand(expandedCmd),
		diff:           fmt.Sprintf("custom tool: %s\ncwd: %s\ntimeout: %s\ncommand: %s", ct.Name, norm.WorkDir, norm.Timeout, expandedCmd),
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			res, err := execBoundedCommand(ctx, norm)
			return finalizeExecToolResult(step, res, err)
		},
	}, nil
}

func expandCustomURLTemplate(rawURL string, values map[string]string) (string, bool, error) {
	baseU, isLoopback, err := validateCustomToolURL(rawURL)
	if err != nil {
		return "", false, err
	}
	sep := strings.Index(rawURL, "://")
	rest := rawURL[sep+3:]
	authEnd := strings.IndexAny(rest, "/?#")
	if authEnd < 0 {
		return rawURL, isLoopback, nil
	}
	prefix := rawURL[:sep+3+authEnd]
	tail := rest[authEnd:]

	var pathPart, queryPart, fragPart string
	if hashIdx := strings.IndexByte(tail, '#'); hashIdx >= 0 {
		fragPart = tail[hashIdx:]
		tail = tail[:hashIdx]
	}
	if qIdx := strings.IndexByte(tail, '?'); qIdx >= 0 {
		pathPart = tail[:qIdx]
		queryPart = tail[qIdx:]
	} else {
		pathPart = tail
	}

	expandedPath := customPlaceholderRe.ReplaceAllStringFunc(pathPart, func(match string) string {
		val, _ := lookupCustomArg(values, match[2:len(match)-2])
		return url.PathEscape(val)
	})
	expandedQuery := customPlaceholderRe.ReplaceAllStringFunc(queryPart, func(match string) string {
		val, _ := lookupCustomArg(values, match[2:len(match)-2])
		return url.QueryEscape(val)
	})
	expandedFrag := customPlaceholderRe.ReplaceAllStringFunc(fragPart, func(match string) string {
		val, _ := lookupCustomArg(values, match[2:len(match)-2])
		return url.QueryEscape(val)
	})

	expanded := prefix + expandedPath + expandedQuery + expandedFrag
	finalU, finalLoopback, err := validateCustomToolURL(expanded)
	if err != nil {
		return "", false, err
	}
	if !sameOrigin(baseU, finalU) || finalLoopback != isLoopback {
		return "", false, errors.New("expanded URL changed target origin")
	}
	return expanded, finalLoopback, nil
}

func escapeJSONStringContent(s string) string {
	b, err := json.Marshal(s)
	if err != nil || len(b) < 2 {
		return ""
	}
	return string(b[1 : len(b)-1])
}

func buildCustomHTTPBody(ct CustomToolSpec, values map[string]string) ([]byte, string, error) {
	tmpl := strings.TrimSpace(ct.BodyTemplate)
	if tmpl == "" {
		raw, err := json.Marshal(values)
		if err != nil {
			return nil, "", err
		}
		return raw, "application/json", nil
	}
	isJSON := strings.HasPrefix(tmpl, "{") || strings.HasPrefix(tmpl, "[")
	expanded := customPlaceholderRe.ReplaceAllStringFunc(tmpl, func(match string) string {
		val, _ := lookupCustomArg(values, match[2:len(match)-2])
		if isJSON {
			return escapeJSONStringContent(val)
		}
		return val
	})
	if isJSON {
		return []byte(expanded), "application/json", nil
	}
	return []byte(expanded), "text/plain; charset=utf-8", nil
}

func prepareCustomHTTPTool(tc *toolContext, ct CustomToolSpec, values map[string]string) (*preparedTool, error) {
	method := strings.ToUpper(strings.TrimSpace(ct.Method))
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodPost {
		return nil, fmt.Errorf("unsupported HTTP method %q", method)
	}
	expandedURL, isLoopback, err := expandCustomURLTemplate(ct.URL, values)
	if err != nil {
		return nil, fmt.Errorf("invalid custom HTTP tool URL: %w", err)
	}
	var bodyBytes []byte
	var contentType string
	if method == http.MethodPost {
		bodyBytes, contentType, err = buildCustomHTTPBody(ct, values)
		if err != nil {
			return nil, fmt.Errorf("build custom HTTP request body: %w", err)
		}
	}
	diffText := fmt.Sprintf("custom tool: %s\n%s %s", ct.Name, method, expandedURL)
	if len(bodyBytes) > 0 {
		diffText += "\n\n" + truncateRunes(string(bodyBytes), 1200)
	}
	return &preparedTool{
		stepTitle:      "Tool: " + ct.Name,
		stepKind:       "tool",
		risk:           ct.EffectiveRisk(),
		approvalAction: "custom_tool:" + ct.Name,
		approvalDetail: fmt.Sprintf("%s %s", method, expandedURL),
		approvalDanger: method == http.MethodPost,
		diff:           diffText,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			var bodyReader io.Reader
			if len(bodyBytes) > 0 {
				bodyReader = bytes.NewReader(bodyBytes)
			}
			req, err := http.NewRequestWithContext(ctx, method, expandedURL, bodyReader)
			if err != nil {
				return "", fmt.Errorf("build request: %w", err)
			}
			req.Header.Set("Accept", "application/json, text/plain, */*")
			if contentType != "" {
				req.Header.Set("Content-Type", contentType)
			}
			client := customLoopbackClient
			if !isLoopback {
				if tc.rt != nil && tc.rt.client != nil {
					client = tc.rt.client
				} else {
					client = publicClient()
				}
			}
			resp, err := client.Do(req)
			if err != nil {
				return "", fmt.Errorf("HTTP request failed: %w", err)
			}
			defer resp.Body.Close()

			raw, err := io.ReadAll(io.LimitReader(resp.Body, defaultExecMaxOut+1))
			if err != nil {
				return "", fmt.Errorf("read HTTP response: %w", err)
			}
			truncated := len(raw) > defaultExecMaxOut
			if truncated {
				raw = raw[:defaultExecMaxOut]
			}
			body := strings.ToValidUTF8(capUTF8Bytes(string(raw), defaultExecMaxOut), "\ufffd")

			var out strings.Builder
			fmt.Fprintf(&out, "status: %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
			if ctHeader := strings.TrimSpace(resp.Header.Get("Content-Type")); ctHeader != "" {
				fmt.Fprintf(&out, "\ncontent_type: %s", ctHeader)
			}
			if truncated {
				out.WriteString("\ntruncated: true")
			}
			if body != "" {
				out.WriteString("\n\n")
				out.WriteString(body)
			}
			step.Summary = fmt.Sprintf("HTTP %d (%d bytes)", resp.StatusCode, len(raw))
			return out.String(), nil
		},
	}, nil
}

func finalizeExecToolResult(step *AgentStep, res ExecResult, execErr error) (string, error) {
	hasResult := execErr == nil || res.TimedOut || res.ExitCode != 0 || res.DurationMs > 0 || res.Stdout != "" || res.Stderr != ""
	var execErrTyped *ExecError
	if errors.As(execErr, &execErrTyped) {
		hasResult = true
	}
	formatted := ""
	if hasResult {
		formatted = formatExecResult(res)
	}
	if res.TimedOut {
		step.Summary = fmt.Sprintf("timed out after %dms", res.DurationMs)
		if execErr == nil {
			execErr = fmt.Errorf("command timed out after %dms", res.DurationMs)
		}
		return formatted, execErr
	}
	if execErr != nil {
		if hasResult {
			step.Summary = fmt.Sprintf("exit %d (%dms)", res.ExitCode, res.DurationMs)
		}
		return formatted, execErr
	}
	step.Summary = fmt.Sprintf("exit %d (%dms)", res.ExitCode, res.DurationMs)
	if res.ExitCode != 0 {
		return formatted, fmt.Errorf("command exited with code %d", res.ExitCode)
	}
	return formatted, nil
}

func createUndoBackup(dataDir, targetAbs string) (string, bool, error) {
	return createUndoBackupChecked(dataDir, targetAbs, nil)
}

func createUndoBackupChecked(dataDir, targetAbs string, snap *fileApprovalSnapshot) (string, bool, error) {
	info, err := os.Lstat(targetAbs)
	if errors.Is(err, os.ErrNotExist) {
		if snap != nil && snap.existed {
			return "", false, fmt.Errorf("%w: file %s modified on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(targetAbs))
		}
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if snap != nil && !snap.existed {
		return "", true, fmt.Errorf("%w: file %s modified on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(targetAbs))
	}
	if !info.Mode().IsRegular() {
		return "", false, ErrScope
	}
	if info.Size() > toolMaxUndoBytes {
		return "", true, ErrLimit
	}
	raw, err := os.ReadFile(targetAbs)
	if err != nil {
		return "", true, err
	}
	if snap != nil && sha256Bytes(raw) != snap.beforeSHA256 {
		return "", true, fmt.Errorf("%w: file %s modified on disk since approval preview; refusing write to protect newer changes", ErrConflict, filepath.Base(targetAbs))
	}
	if dataDir == "" {
		return "", true, ErrStore
	}
	undoDir := filepath.Join(dataDir, "assistant", "undo")
	if err := os.MkdirAll(undoDir, 0700); err != nil {
		return "", true, err
	}
	bakPath := filepath.Join(undoDir, uuid.NewString()+".bak")
	if err := appcfg.AtomicWriteFile(bakPath, raw, 0600); err != nil {
		return "", true, err
	}
	return bakPath, true, nil
}

func isPathWithin(path, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes-1]) + "…"
}

func truncateBytes(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n... [truncated]"
}

// unifiedDiff builds a compact unified diff preview between oldText and newText.
func unifiedDiff(label, oldText, newText string) string {
	if oldText == newText {
		return "(no changes)"
	}
	oldLines := splitLines(oldText)
	newLines := splitLines(newText)
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", label, label)

	// Fast prefix/suffix trim keeps diff computation O(changed) for typical targeted edits.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	const ctxLines = 3
	hunkOldStart := max(0, prefix-ctxLines)
	hunkNewStart := max(0, prefix-ctxLines)
	hunkOldEnd := min(len(oldLines), oldEnd+ctxLines)
	hunkNewEnd := min(len(newLines), newEnd+ctxLines)

	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", hunkOldStart+1, hunkOldEnd-hunkOldStart, hunkNewStart+1, hunkNewEnd-hunkNewStart)
	for i := hunkOldStart; i < prefix; i++ {
		writeDiffLine(&b, ' ', oldLines[i])
	}
	for i := prefix; i < oldEnd; i++ {
		writeDiffLine(&b, '-', oldLines[i])
	}
	for i := prefix; i < newEnd; i++ {
		writeDiffLine(&b, '+', newLines[i])
	}
	for i := oldEnd; i < hunkOldEnd; i++ {
		writeDiffLine(&b, ' ', oldLines[i])
	}
	return truncateBytes(b.String(), toolMaxDiffBytes)
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func writeDiffLine(b *strings.Builder, prefix byte, line string) {
	if b.Len() >= toolMaxDiffBytes {
		return
	}
	b.WriteByte(prefix)
	b.WriteString(line)
	b.WriteByte('\n')
}

// 17. glob
func prepareGlob(tc *toolContext, args map[string]any) (*preparedTool, error) {
	pattern := strings.TrimSpace(argString(args, "pattern"))
	if pattern == "" {
		return nil, errors.New("pattern is required")
	}
	abs, err := resolveToolPath(tc, argString(args, "path"), true)
	if err != nil {
		return nil, err
	}
	maxRes := argInt(args, "max_results", maxGlobResults)
	if maxRes <= 0 || maxRes > maxGlobResults {
		maxRes = maxGlobResults
	}
	return &preparedTool{
		stepTitle: "Glob " + truncateRunes(pattern, 32),
		stepKind:  "tool",
		risk:      RiskRead,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			matches, err := GlobFiles(ctx, abs, pattern, maxRes)
			if err != nil {
				return "", err
			}
			var out strings.Builder
			fmt.Fprintf(&out, "Glob %q in %s (%d matches)\n", pattern, abs, len(matches))
			for _, m := range matches {
				out.WriteString(m)
				out.WriteByte('\n')
			}
			if len(matches) >= maxRes {
				fmt.Fprintf(&out, "... [truncated at %d matches]\n", maxRes)
			}
			step.Summary = fmt.Sprintf("%d matches for %s", len(matches), truncateRunes(pattern, 32))
			return out.String(), nil
		},
	}, nil
}

// 18. multi_edit
func prepareMultiEdit(tc *toolContext, args map[string]any) (*preparedTool, error) {
	pathStr, err := argStringStrict(args, "path")
	if err != nil {
		return nil, err
	}
	abs, err := resolveToolPath(tc, pathStr, false)
	if err != nil {
		return nil, err
	}
	if isHardBlockedWritePath(abs, tc.dataDir) {
		return nil, fmt.Errorf("editing protected path %q is not allowed", abs)
	}
	hunks, err := parseStrictEditHunksArg(args["edits"])
	if err != nil {
		return nil, err
	}
	if len(hunks) > maxMultiEditHunks {
		return nil, fmt.Errorf("too many edit hunks (%d, max %d): %w", len(hunks), maxMultiEditHunks, ErrLimit)
	}
	fi, statErr := os.Lstat(abs)
	if statErr != nil {
		return nil, fmt.Errorf("read file for multi_edit: %w", statErr)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrScope, filepath.Base(abs))
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("read file for multi_edit: %w", err)
	}
	if len(raw) > toolMaxWriteBytes || bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return nil, errors.New("file is binary or exceeds editable size limit")
	}
	beforeSHA := sha256Bytes(raw)
	oldText := string(raw)
	updated := oldText
	totalReplacements := 0
	for i, h := range hunks {
		if h.Target == "" {
			return nil, fmt.Errorf("hunk #%d target must not be empty", i+1)
		}
		if !utf8.ValidString(h.Target) || !utf8.ValidString(h.Replacement) || strings.IndexByte(h.Replacement, 0) >= 0 {
			return nil, fmt.Errorf("hunk #%d contains invalid UTF-8 or NUL byte: %w", i+1, ErrInput)
		}
		count := strings.Count(updated, h.Target)
		if count == 0 {
			return nil, fmt.Errorf("hunk #%d target not found in file; no edits were applied", i+1)
		}
		if !h.ReplaceAll && count > 1 {
			return nil, fmt.Errorf("hunk #%d target matched %d occurrences; provide more surrounding context or set replace_all=true", i+1, count)
		}
		if h.ReplaceAll {
			updated = strings.ReplaceAll(updated, h.Target, h.Replacement)
			totalReplacements += count
		} else {
			updated = strings.Replace(updated, h.Target, h.Replacement, 1)
			totalReplacements++
		}
		if len(updated) > toolMaxWriteBytes {
			return nil, fmt.Errorf("result after hunk #%d exceeds max editable size: %w", i+1, ErrLimit)
		}
	}
	plannedBytes := []byte(updated)
	snap := &fileApprovalSnapshot{
		targetPath:     abs,
		existed:        true,
		beforeSHA256:   beforeSHA,
		plannedContent: plannedBytes,
		afterSHA256:    sha256Bytes(plannedBytes),
	}
	diff := unifiedDiff(filepath.Base(abs), oldText, updated)
	appliedHunks := len(hunks)
	outsideWorkDir := tc.workDir != "" && !isPathWithin(abs, tc.workDir)
	return &preparedTool{
		stepTitle:      fmt.Sprintf("Multi-edit %s (%d hunks)", filepath.Base(abs), appliedHunks),
		stepKind:       "tool",
		risk:           RiskWrite,
		approvalAction: "multi_edit",
		approvalDetail: abs,
		approvalDanger: outsideWorkDir,
		approvalSnap:   snap,
		diff:           diff,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if err := verifyApprovalSnapshot(snap); err != nil {
				return "", err
			}
			bakPath, _, err := createUndoBackupChecked(tc.dataDir, abs, snap)
			if err != nil {
				return "", fmt.Errorf("create undo backup: %w", err)
			}
			if err := writeProjectFileChecked(abs, snap.plannedContent, 0600, true, snap.beforeSHA256); err != nil {
				return "", fmt.Errorf("write edited file: %w", recordWriteFailure(step, abs, bakPath, snap.beforeSHA256, err))
			}
			step.Undoable = true
			step.UndoTargetPath = abs
			step.UndoExisted = true
			step.UndoBackupPath = bakPath
			step.UndoBeforeSHA256 = snap.beforeSHA256
			step.UndoAfterSHA256 = snap.afterSHA256
			step.Summary = fmt.Sprintf("Edited %s (%d hunks, %d replacement(s))", filepath.Base(abs), appliedHunks, totalReplacements)
			return fmt.Sprintf("Successfully applied %d edit hunks (%d replacement(s)) to %s", appliedHunks, totalReplacements, abs), nil
		},
	}, nil
}

func parseStrictEditHunksArg(raw any) ([]EditHunk, error) {
	if raw == nil {
		return nil, errors.New("edits array is required")
	}
	switch v := raw.(type) {
	case []EditHunk:
		return ParseEditHunksArg(v)
	case []map[string]any:
		if len(v) == 0 {
			return nil, errors.New("edits array must not be empty")
		}
		out := make([]EditHunk, 0, len(v))
		for i, m := range v {
			target, err := argStringStrict(m, "target")
			if err != nil {
				return nil, fmt.Errorf("edit #%d: %w", i+1, err)
			}
			replacement, err := argStringStrict(m, "replacement")
			if err != nil {
				return nil, fmt.Errorf("edit #%d: %w", i+1, err)
			}
			out = append(out, EditHunk{
				Target:      target,
				Replacement: replacement,
				ReplaceAll:  argBool(m, "replace_all"),
			})
		}
		return out, nil
	case []any:
		if len(v) == 0 {
			return nil, errors.New("edits array must not be empty")
		}
		out := make([]EditHunk, 0, len(v))
		for i, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("edit #%d must be an object", i+1)
			}
			target, err := argStringStrict(m, "target")
			if err != nil {
				return nil, fmt.Errorf("edit #%d: %w", i+1, err)
			}
			replacement, err := argStringStrict(m, "replacement")
			if err != nil {
				return nil, fmt.Errorf("edit #%d: %w", i+1, err)
			}
			out = append(out, EditHunk{
				Target:      target,
				Replacement: replacement,
				ReplaceAll:  argBool(m, "replace_all"),
			})
		}
		return out, nil
	default:
		return ParseEditHunksArg(raw)
	}
}

// 19. read_image
func prepareReadImage(tc *toolContext, args map[string]any) (*preparedTool, error) {
	abs, err := resolveToolPath(tc, argString(args, "path"), false)
	if err != nil {
		return nil, err
	}
	var pt *preparedTool
	pt = &preparedTool{
		stepTitle: "Read image " + filepath.Base(abs),
		stepKind:  "tool",
		risk:      RiskRead,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			blk, size, err := BuildImageContentBlock(abs)
			if err != nil {
				return "", err
			}
			pt.resultBlocks = []ir.ContentBlock{blk}
			step.Summary = fmt.Sprintf("%s (%s, %d B)", filepath.Base(abs), blk.MediaType, size)
			return fmt.Sprintf("Loaded image %s (%s, %d bytes) for visual inspection.", filepath.Base(abs), blk.MediaType, size), nil
		},
	}
	return pt, nil
}

// 20. web_search
func prepareWebSearch(tc *toolContext, args map[string]any) (*preparedTool, error) {
	query := strings.TrimSpace(argString(args, "query"))
	if query == "" {
		return nil, errors.New("query is required")
	}
	maxRes := argInt(args, "max_results", defaultWebSearchMax)
	return &preparedTool{
		stepTitle: "Web search: " + truncateRunes(query, 36),
		stepKind:  "tool",
		risk:      RiskRead,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			var client *http.Client
			if tc.rt != nil {
				client = tc.rt.client
			}
			out, err := WebSearchPublic(ctx, client, query, maxRes)
			if err != nil {
				return "", err
			}
			step.Summary = "Searched web for " + truncateRunes(query, 40)
			return out, nil
		},
	}, nil
}

// 21. enter_plan_mode & exit_plan_mode
func prepareEnterPlanMode(tc *toolContext, args map[string]any) (*preparedTool, error) {
	title, reason := ParseEnterPlanArgs(args)
	stepTitle := "Enter plan mode"
	if title != "" {
		stepTitle = "Plan: " + truncateRunes(title, 48)
	}
	return &preparedTool{
		stepTitle: stepTitle,
		stepKind:  "plan",
		risk:      RiskRead,
		serial:    true,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			step.Kind = "plan"
			tc.setPlanActive(true)
			ps := PlanState{
				Active:    true,
				Status:    PlanDrafting,
				Title:     title,
				UpdatedAt: time.Now(),
			}
			psCopy := ps.Clone()
			step.PlanState = &psCopy
			if tc.onPlanState != nil {
				tc.onPlanState(ps)
			}
			step.Summary = "Entered read-only plan mode"
			if reason != "" {
				return fmt.Sprintf("Plan Mode is now active (read-only). Reason: %s\nInspect files with read-only tools and call exit_plan_mode with your completed Markdown plan for user approval.", reason), nil
			}
			return "Plan Mode is now active (read-only). Inspect files with read-only tools and call exit_plan_mode with your completed Markdown plan for user approval.", nil
		},
	}, nil
}

func prepareExitPlanMode(tc *toolContext, args map[string]any) (*preparedTool, error) {
	if tc.rt == nil || tc.rt.plans == nil {
		return nil, errors.New("plan broker is not initialized")
	}
	title, markdown, err := ParseExitPlanArgs(args)
	if err != nil {
		return nil, err
	}
	return &preparedTool{
		stepTitle: "Submit plan: " + truncateRunes(title, 44),
		stepKind:  "plan",
		risk:      RiskRead,
		serial:    true,
		diff:      truncateBytes(markdown, toolMaxDiffBytes),
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			step.Kind = "plan"
			waitingState := PlanState{
				Active:    true,
				Status:    PlanAwaitingApproval,
				Title:     title,
				Markdown:  markdown,
				UpdatedAt: time.Now(),
			}
			type waitResult struct {
				dec PlanDecision
				err error
			}
			resCh := make(chan waitResult, 1)
			go func() {
				dec, werr := tc.rt.plans.Wait(ctx, tc.threadID, step.ID, title, markdown)
				resCh <- waitResult{dec: dec, err: werr}
			}()

			var res waitResult
			resolvedEarly := false
			for !tc.rt.plans.HasPending(tc.threadID, step.ID) {
				select {
				case res = <-resCh:
					resolvedEarly = true
				default:
					runtime.Gosched()
				}
				if resolvedEarly {
					break
				}
			}

			if !resolvedEarly {
				if tc.onStepUpdate != nil {
					ws := waitingState.Clone()
					tc.onStepUpdate(step.ID, func(st *AgentStep) {
						st.Kind = "plan"
						st.Status = StepWaitingApproval
						st.Diff = truncateBytes(markdown, toolMaxDiffBytes)
						st.PlanState = &ws
					})
				}
				if tc.onWaitingPlan != nil {
					tc.onWaitingPlan(step.ID, waitingState)
				}
				res = <-resCh
			}

			if res.err != nil {
				if tc.onClearPlanWait != nil {
					tc.onClearPlanWait()
				}
				return "", res.err
			}

			finalState := PlanState{
				Title:     title,
				Markdown:  markdown,
				Feedback:  res.dec.Feedback,
				UpdatedAt: time.Now(),
			}
			if res.dec.Approved {
				tc.setPlanActive(false)
				finalState.Active = false
				finalState.Status = PlanApproved
				step.Summary = "Plan approved: " + truncateRunes(title, 60)
			} else {
				tc.setPlanActive(true)
				finalState.Active = true
				finalState.Status = PlanRejected
				step.Summary = "Plan revision requested"
			}
			psCopy := finalState.Clone()
			step.PlanState = &psCopy
			if tc.onFinishPlan != nil {
				tc.onFinishPlan(finalState)
			}
			return FormatPlanDecisionResult(title, res.dec), nil
		},
	}, nil
}

// 22. todo_write
func prepareTodoWrite(tc *toolContext, args map[string]any) (*preparedTool, error) {
	items, err := ParseTodoWriteArgs(args)
	if err != nil {
		return nil, err
	}
	return &preparedTool{
		stepTitle: fmt.Sprintf("Update checklist (%d items)", len(items)),
		stepKind:  "todo",
		risk:      RiskRead,
		serial:    true,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			step.Kind = "todo"
			if tc.onTodosUpdate != nil {
				tc.onTodosUpdate(items)
			}
			doneCount := 0
			for _, it := range items {
				if it.Status == TodoCompleted {
					doneCount++
				}
			}
			step.Summary = fmt.Sprintf("%d/%d completed", doneCount, len(items))
			return FormatTodoSummary(items), nil
		},
	}, nil
}

// 23. ask_user_question
func prepareAskUserQuestion(tc *toolContext, args map[string]any) (*preparedTool, error) {
	if tc.rt == nil || tc.rt.questions == nil {
		return nil, errors.New("question broker is not initialized")
	}
	uq, err := ParseAskUserQuestionArgs(args)
	if err != nil {
		return nil, err
	}
	return &preparedTool{
		stepTitle: "Question: " + truncateRunes(uq.Question, 48),
		stepKind:  "question",
		risk:      RiskRead,
		serial:    true,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			step.Kind = "question"
			qPending := uq.Clone()
			if qPending.ID == "" {
				qPending.ID = step.ID
			}
			type waitResult struct {
				resolved UserQuestion
				err      error
			}
			resCh := make(chan waitResult, 1)
			go func() {
				resolved, werr := tc.rt.questions.Wait(ctx, tc.threadID, step.ID, qPending)
				resCh <- waitResult{resolved: resolved, err: werr}
			}()

			var res waitResult
			resolvedEarly := false
			for !tc.rt.questions.HasPending(tc.threadID, step.ID) {
				select {
				case res = <-resCh:
					resolvedEarly = true
				default:
					runtime.Gosched()
				}
				if resolvedEarly {
					break
				}
			}

			if !resolvedEarly {
				if tc.onStepUpdate != nil {
					qc := qPending.Clone()
					tc.onStepUpdate(step.ID, func(st *AgentStep) {
						st.Kind = "question"
						st.Status = StepWaitingApproval
						st.Question = &qc
					})
				}
				if tc.onWaitingQuestion != nil {
					tc.onWaitingQuestion(step.ID, qPending)
				}
				res = <-resCh
			}

			if tc.onClearQuestion != nil {
				tc.onClearQuestion()
			}
			if res.err != nil {
				return "", res.err
			}
			ansCopy := res.resolved.Clone()
			step.Question = &ansCopy
			step.Summary = "Answered: " + truncateRunes(res.resolved.Answer, 80)
			return FormatUserQuestionResult(res.resolved), nil
		},
	}, nil
}

// 24. team_task_create / team_task_list / team_task_update
func prepareTeamTool(tc *toolContext, name string, args map[string]any) (*preparedTool, error) {
	if tc.teamBoard == nil {
		return nil, errors.New("team board is not initialized")
	}
	title := name
	switch name {
	case "team_task_create":
		t := strings.TrimSpace(argString(args, "title"))
		if t == "" {
			return nil, errors.New("task title is required")
		}
		title = "Create task: " + truncateRunes(t, 40)
	case "team_task_list":
		title = "List team tasks"
	case "team_task_update":
		id := strings.TrimSpace(argString(args, "id"))
		if id == "" {
			return nil, errors.New("task id is required")
		}
		title = "Update task " + id
	}
	return &preparedTool{
		stepTitle: title,
		stepKind:  "team",
		risk:      RiskRead,
		serial:    name != "team_task_list",
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			step.Kind = "team"
			out, err := ExecuteTeamTool(tc.teamBoard, name, args)
			if err != nil {
				return "", err
			}
			if name != "team_task_list" && tc.onTeamTasksUpdate != nil {
				tc.onTeamTasksUpdate(tc.teamBoard.Snapshot())
			}
			step.Summary = fmt.Sprintf("%d team task(s)", len(tc.teamBoard.ListTasks()))
			return out, nil
		},
	}, nil
}

// 25. job_start / job_list / job_output / job_kill
func prepareJobTool(tc *toolContext, name string, args map[string]any) (*preparedTool, error) {
	if tc.rt == nil || tc.rt.jobs == nil {
		return nil, errors.New("job manager is not initialized")
	}
	switch name {
	case "job_start":
		cmdText := strings.TrimSpace(argString(args, "command"))
		if cmdText == "" {
			return nil, errors.New("command is required")
		}
		cwd := strings.TrimSpace(argString(args, "cwd"))
		if cwd == "" {
			cwd = tc.workDir
		} else {
			var err error
			cwd, err = resolveToolPath(tc, cwd, false)
			if err != nil {
				return nil, err
			}
		}
		timeoutSec := argInt(args, "timeout_seconds", defaultJobTimeoutSec)
		if timeoutSec <= 0 {
			timeoutSec = defaultJobTimeoutSec
		}
		if timeoutSec > maxJobTimeoutSec {
			timeoutSec = maxJobTimeoutSec
		}
		execArgs := map[string]any{
			"command":         cmdText,
			"cwd":             cwd,
			"timeout_seconds": timeoutSec,
			"conversation_id": tc.threadID,
		}
		return &preparedTool{
			stepTitle:      "Start job: " + truncateRunes(cmdText, 36),
			stepKind:       "tool",
			risk:           RiskExec,
			safeReadExec:   isSafeReadOnlyCommand(cmdText),
			approvalAction: "job_start",
			approvalDetail: fmt.Sprintf("[%s] %s", cwd, cmdText),
			approvalDanger: isDangerousCommand(cmdText),
			diff:           fmt.Sprintf("cwd: %s\ntimeout: %ds\ncommand: %s", cwd, timeoutSec, cmdText),
			execute: func(ctx context.Context, step *AgentStep) (string, error) {
				out, err := ExecuteJobTool(tc.rt.jobs, ctx, cwd, name, execArgs)
				if err != nil {
					return "", err
				}
				step.Summary = truncateRunes(out, 96)
				return out, nil
			},
		}, nil

	case "job_list":
		return &preparedTool{
			stepTitle: "List background jobs",
			stepKind:  "tool",
			risk:      RiskRead,
			execute: func(ctx context.Context, step *AgentStep) (string, error) {
				out, err := ExecuteJobTool(tc.rt.jobs, ctx, tc.workDir, name, args)
				if err != nil {
					return "", err
				}
				step.Summary = fmt.Sprintf("%d job(s)", len(tc.rt.jobs.List()))
				return out, nil
			},
		}, nil

	case "job_output":
		id := strings.TrimSpace(argString(args, "id"))
		if id == "" {
			return nil, errors.New("job id is required")
		}
		return &preparedTool{
			stepTitle: "Inspect job " + id,
			stepKind:  "tool",
			risk:      RiskRead,
			execute: func(ctx context.Context, step *AgentStep) (string, error) {
				out, err := ExecuteJobTool(tc.rt.jobs, ctx, tc.workDir, name, args)
				if err != nil {
					return "", err
				}
				step.Summary = "Inspected " + id
				return out, nil
			},
		}, nil

	case "job_kill":
		id := strings.TrimSpace(argString(args, "id"))
		if id == "" {
			return nil, errors.New("job id is required")
		}
		return &preparedTool{
			stepTitle:      "Kill job " + id,
			stepKind:       "tool",
			risk:           RiskExec,
			approvalAction: "job_kill",
			approvalDetail: id,
			execute: func(ctx context.Context, step *AgentStep) (string, error) {
				out, err := ExecuteJobTool(tc.rt.jobs, ctx, tc.workDir, name, args)
				if err != nil {
					return "", err
				}
				step.Summary = "Terminated " + id
				return out, nil
			},
		}, nil

	default:
		return nil, fmt.Errorf("unknown job tool %q", name)
	}
}

// 26. memory_read / memory_write / memory_search
func prepareMemoryTool(tc *toolContext, name string, args map[string]any) (*preparedTool, error) {
	if strings.TrimSpace(tc.dataDir) == "" {
		return nil, errors.New("data directory is not configured for persistent memory")
	}
	switch name {
	case "memory_read":
		scopeStr := strings.ToLower(strings.TrimSpace(argString(args, "scope")))
		if scopeStr == "" {
			scopeStr = "all"
		}
		if scopeStr != "all" && scopeStr != string(MemoryGlobal) && scopeStr != string(MemoryProject) {
			return nil, fmt.Errorf("invalid memory scope %q (use global, project, or all)", scopeStr)
		}
		return &preparedTool{
			stepTitle: "Read memory (" + scopeStr + ")",
			stepKind:  "tool",
			risk:      RiskRead,
			execute: func(ctx context.Context, step *AgentStep) (string, error) {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				if scopeStr == "all" {
					var sections []string
					if gText, gPath, err := ReadMemory(tc.dataDir, tc.workDir, MemoryGlobal); err == nil && strings.TrimSpace(gText) != "" {
						sections = append(sections, fmt.Sprintf("[global] %s\n%s", filepath.ToSlash(gPath), strings.TrimSpace(gText)))
					}
					if tc.workDir != "" {
						if pText, pPath, err := ReadMemory(tc.dataDir, tc.workDir, MemoryProject); err == nil && strings.TrimSpace(pText) != "" {
							sections = append(sections, fmt.Sprintf("[project] %s\n%s", filepath.ToSlash(pPath), strings.TrimSpace(pText)))
						}
					}
					if len(sections) == 0 {
						step.Summary = "Memory is empty"
						return "No persistent memory stored yet.", nil
					}
					step.Summary = fmt.Sprintf("Read %d memory scope(s)", len(sections))
					return strings.Join(sections, "\n\n"), nil
				}
				sc := MemoryScope(scopeStr)
				text, path, err := ReadMemory(tc.dataDir, tc.workDir, sc)
				if err != nil {
					return "", err
				}
				if strings.TrimSpace(text) == "" {
					step.Summary = "No " + scopeStr + " memory"
					return fmt.Sprintf("No %s memory stored yet (%s).", scopeStr, filepath.ToSlash(path)), nil
				}
				step.Summary = fmt.Sprintf("Read %s memory (%d B)", scopeStr, len(text))
				return fmt.Sprintf("[%s] %s\n%s", scopeStr, filepath.ToSlash(path), strings.TrimSpace(text)), nil
			},
		}, nil

	case "memory_write":
		scopeStr := strings.ToLower(strings.TrimSpace(argString(args, "scope")))
		if scopeStr == "" {
			if tc.workDir != "" {
				scopeStr = string(MemoryProject)
			} else {
				scopeStr = string(MemoryGlobal)
			}
		}
		sc := MemoryScope(scopeStr)
		if sc != MemoryGlobal && sc != MemoryProject {
			return nil, fmt.Errorf("invalid memory scope %q (use global or project)", scopeStr)
		}
		targetPath := MemoryPath(tc.dataDir, tc.workDir, sc)
		if targetPath == "" {
			return nil, fmt.Errorf("cannot resolve %s memory path (working directory required for project scope)", scopeStr)
		}
		mode := strings.ToLower(strings.TrimSpace(argString(args, "mode")))
		if mode == "" {
			mode = "append"
		}
		if mode != "append" && mode != "replace" {
			return nil, fmt.Errorf("invalid memory write mode %q (use append or replace)", mode)
		}
		content := argString(args, "content")
		if !utf8.ValidString(content) || strings.IndexByte(content, 0) >= 0 {
			return nil, ErrInput
		}
		if mode == "append" && strings.TrimSpace(content) == "" {
			return nil, errors.New("content is required when appending to memory")
		}
		return &preparedTool{
			stepTitle:      fmt.Sprintf("Write %s memory (%s)", scopeStr, mode),
			stepKind:       "tool",
			risk:           RiskWrite,
			approvalAction: "memory_write",
			approvalDetail: fmt.Sprintf("%s (%s): %s", scopeStr, mode, filepath.Base(targetPath)),
			diff:           fmt.Sprintf("scope: %s\nmode: %s\n\n%s", scopeStr, mode, truncateRunes(content, 2000)),
			execute: func(ctx context.Context, step *AgentStep) (string, error) {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				p, err := WriteMemory(tc.dataDir, tc.workDir, sc, mode, content)
				if err != nil {
					return "", err
				}
				step.Summary = fmt.Sprintf("Saved %s memory (%s)", scopeStr, mode)
				return fmt.Sprintf("Saved %s memory (%s) to %s.", scopeStr, mode, filepath.ToSlash(p)), nil
			},
		}, nil

	case "memory_search":
		query := strings.TrimSpace(argString(args, "query"))
		if query == "" {
			return nil, errors.New("query is required")
		}
		return &preparedTool{
			stepTitle: "Search memory: " + truncateRunes(query, 32),
			stepKind:  "tool",
			risk:      RiskRead,
			execute: func(ctx context.Context, step *AgentStep) (string, error) {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				res, err := SearchMemory(tc.dataDir, tc.workDir, query)
				if err != nil {
					return "", err
				}
				if strings.TrimSpace(res) == "" {
					step.Summary = "0 memory matches"
					return fmt.Sprintf("No memory matches found for %q.", query), nil
				}
				step.Summary = "Found memory matches for " + truncateRunes(query, 32)
				return res, nil
			},
		}, nil

	default:
		return nil, fmt.Errorf("unknown memory tool %q", name)
	}
}

// 27. use_skill
func prepareUseSkill(tc *toolContext, args map[string]any) (*preparedTool, error) {
	rawSlug := strings.TrimSpace(argString(args, "slug"))
	if rawSlug == "" {
		return nil, errors.New("skill slug is required")
	}
	want := NormalizeSkillSlug(rawSlug)
	skills := tc.skills
	if len(skills) == 0 && tc.rt != nil {
		skills = tc.rt.SkillsForWorkDir(tc.workDir)
	}
	var found *SkillRef
	for i := range skills {
		if skills[i].Slug == want || strings.EqualFold(skills[i].Name, rawSlug) {
			sk := skills[i]
			found = &sk
			break
		}
	}
	if found == nil {
		return nil, fmt.Errorf("skill %q not found in available skills", rawSlug)
	}
	skill := *found
	return &preparedTool{
		stepTitle: "Skill: " + skill.Slug,
		stepKind:  "tool",
		risk:      RiskRead,
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			body, err := LoadSkillBody(skill)
			if err != nil {
				return "", err
			}
			step.Summary = fmt.Sprintf("Loaded skill %s (%d B)", skill.Slug, len(body))
			return fmt.Sprintf("<skill slug=%q name=%q>\n%s\n</skill>", skill.Slug, skill.Name, body), nil
		},
	}, nil
}

// 28. Dynamic MCP tools
func prepareMCPTool(tc *toolContext, name string, args map[string]any) (*preparedTool, error) {
	if tc.rt == nil || tc.rt.mcp == nil {
		return nil, errors.New("MCP bridge is not initialized")
	}
	return &preparedTool{
		stepTitle:      "MCP: " + name,
		stepKind:       "mcp",
		risk:           RiskExternal,
		approvalAction: "mcp:" + name,
		approvalDetail: name,
		diff:           marshalCompactArgs(args, ""),
		execute: func(ctx context.Context, step *AgentStep) (string, error) {
			step.Kind = "mcp"
			var out string
			var err error
			if tc.scheduledMode {
				grant, ok := tc.req.scheduledTool(name)
				if !ok {
					return "", ErrScope
				}
				out, err = tc.rt.mcp.invokeTool(ctx, name, mcpToolRoute{ServerID: grant.ServerID, ToolName: grant.RemoteName}, args, &grant)
			} else {
				out, err = tc.rt.mcp.CallTool(ctx, name, args)
			}
			if err != nil {
				return out, err
			}
			step.Summary = fmt.Sprintf("MCP %s (%d B)", name, len(out))
			return out, nil
		},
	}, nil
}
