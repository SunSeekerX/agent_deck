package ui

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/quickstart/model_fetch"
	"agent_deck/internal/modules/quickstart/relay_dir"
)

// quickstartTargetMeta 描述第 1 步可选的新手目标客户端元数据
type quickstartTargetMeta struct {
	ID          string
	TitleKey    string
	DescKey     string
	Category    string // cli | desktop | ide
	BadgeKind   string // recommended | desktop | ide | extension | manual | ""
	Protocol    appcfg.Protocol
	CLICommand  string
	IsDesktop   bool
	Featured    bool
	Recommended bool
	ManualOnly  bool
	Keywords    string
}

var quickstartTargets = []quickstartTargetMeta{
	// 精选主力客户端（8 款，置顶展示）
	{ID: "claude", TitleKey: "t_quickstart_target_claude", DescKey: "t_quickstart_target_claude_desc", Category: "cli", BadgeKind: "recommended", Protocol: appcfg.ProtocolAnthropicMessages, CLICommand: "claude", Featured: true, Recommended: true, Keywords: "claude code anthropic cli"},
	{ID: "codex", TitleKey: "t_quickstart_target_codex", DescKey: "t_quickstart_target_codex_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIResponses, CLICommand: "codex", Featured: true, Keywords: "openai codex cli responses"},
	{ID: "codex_desktop", TitleKey: "t_quickstart_target_codex_desktop", DescKey: "t_quickstart_target_codex_desktop_desc", Category: "desktop", BadgeKind: "desktop", Protocol: appcfg.ProtocolOpenAIResponses, IsDesktop: true, Featured: true, Keywords: "openai codex desktop app windows store"},
	{ID: "claude_desktop", TitleKey: "t_quickstart_target_claude_desktop", DescKey: "t_quickstart_target_claude_desktop_desc", Category: "desktop", BadgeKind: "desktop", Protocol: appcfg.ProtocolAnthropicMessages, IsDesktop: true, Featured: true, Keywords: "anthropic claude desktop 3p gateway"},
	{ID: "gemini", TitleKey: "t_quickstart_target_gemini", DescKey: "t_quickstart_target_gemini_desc", Category: "cli", Protocol: appcfg.ProtocolGemini, CLICommand: "gemini", Featured: true, Keywords: "google gemini cli"},
	{ID: "opencode", TitleKey: "t_quickstart_target_opencode", DescKey: "t_quickstart_target_opencode_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "opencode", Featured: true, Keywords: "opencode anomaly cli"},
	{ID: "grokbuild", TitleKey: "t_quickstart_target_grokbuild", DescKey: "t_quickstart_target_grokbuild_desc", Category: "cli", Protocol: appcfg.ProtocolGrokResponses, CLICommand: "grok", Featured: true, Keywords: "xai grok build cli"},
	{ID: "universal", TitleKey: "t_quickstart_target_universal", DescKey: "t_quickstart_target_universal_desc", Category: "cli", Protocol: appcfg.ProtocolAnthropicMessages, Featured: true, Keywords: "universal all in one claude codex gemini"},

	// 终端 CLI 编程智能体（20 款）
	{ID: "antigravity_cli", TitleKey: "t_quickstart_target_antigravity", DescKey: "t_quickstart_target_antigravity_desc", Category: "cli", Protocol: appcfg.ProtocolGemini, CLICommand: "agy", Keywords: "google antigravity agy cli"},
	{ID: "droid", TitleKey: "t_quickstart_target_droid", DescKey: "t_quickstart_target_droid_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "droid", Keywords: "factory droid cli"},
	{ID: "pi", TitleKey: "t_quickstart_target_pi", DescKey: "t_quickstart_target_pi_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "pi", Keywords: "pi coding agent badlogic"},
	{ID: "omp", TitleKey: "t_quickstart_target_omp", DescKey: "t_quickstart_target_omp_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "omp", Keywords: "oh my pi omp cli"},
	{ID: "kimi", TitleKey: "t_quickstart_target_kimi", DescKey: "t_quickstart_target_kimi_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "kimi", Keywords: "moonshot kimi cli code"},
	{ID: "qwen_code", TitleKey: "t_quickstart_target_qwen_code", DescKey: "t_quickstart_target_qwen_code_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "qwen", Keywords: "alibaba qwen code cli"},
	{ID: "copilot", TitleKey: "t_quickstart_target_copilot", DescKey: "t_quickstart_target_copilot_desc", Category: "cli", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "copilot", ManualOnly: true, Keywords: "github copilot cli byok"},
	{ID: "codebuddy", TitleKey: "t_quickstart_target_codebuddy", DescKey: "t_quickstart_target_codebuddy_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "codebuddy", Keywords: "tencent codebuddy cli"},
	{ID: "crush", TitleKey: "t_quickstart_target_crush", DescKey: "t_quickstart_target_crush_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "crush", Keywords: "charm crush cli"},
	{ID: "goose", TitleKey: "t_quickstart_target_goose", DescKey: "t_quickstart_target_goose_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "goose", Keywords: "block goose cli"},
	{ID: "openclaw", TitleKey: "t_quickstart_target_openclaw", DescKey: "t_quickstart_target_openclaw_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "openclaw", Keywords: "openclaw agent cli"},
	{ID: "zcode_cli", TitleKey: "t_quickstart_target_zcode_cli", DescKey: "t_quickstart_target_zcode_cli_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "zcode", Keywords: "zhipu zcode cli"},
	{ID: "aider", TitleKey: "t_quickstart_target_aider", DescKey: "t_quickstart_target_aider_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "aider", Keywords: "aider git pair programming cli"},
	{ID: "forge", TitleKey: "t_quickstart_target_forge", DescKey: "t_quickstart_target_forge_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "forge", Keywords: "forgecode forge cli"},
	{ID: "kode", TitleKey: "t_quickstart_target_kode", DescKey: "t_quickstart_target_kode_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "kode", Keywords: "shareai kode cli"},
	{ID: "mcode", TitleKey: "t_quickstart_target_mcode", DescKey: "t_quickstart_target_mcode_desc", Category: "cli", Protocol: appcfg.ProtocolAnthropicMessages, CLICommand: "mcode", Keywords: "minimax mcode cli"},
	{ID: "openhands", TitleKey: "t_quickstart_target_openhands", DescKey: "t_quickstart_target_openhands_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "openhands", Keywords: "openhands all hands cli"},
	{ID: "openinterpreter", TitleKey: "t_quickstart_target_openinterpreter", DescKey: "t_quickstart_target_openinterpreter_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "interpreter", Keywords: "open interpreter cli"},
	{ID: "hermes", TitleKey: "t_quickstart_target_hermes", DescKey: "t_quickstart_target_hermes_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "hermes", Keywords: "nous hermes agent cli"},
	{ID: "dsh", TitleKey: "t_quickstart_target_dsh", DescKey: "t_quickstart_target_dsh_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "dsh web", Keywords: "deepseek harness dsh web"},

	// 桌面端与多通道智能体（7 款 + 上方 2 款精选 = 9 款）
	{ID: "opencode_desktop", TitleKey: "t_quickstart_target_opencode_desktop", DescKey: "t_quickstart_target_opencode_desktop_desc", Category: "desktop", BadgeKind: "desktop", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, Keywords: "opencode desktop app anomaly"},
	{ID: "goose_desktop", TitleKey: "t_quickstart_target_goose_desktop", DescKey: "t_quickstart_target_goose_desktop_desc", Category: "desktop", BadgeKind: "desktop", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, Keywords: "block goose desktop app"},
	{ID: "openclaw_desktop", TitleKey: "t_quickstart_target_openclaw_desktop", DescKey: "t_quickstart_target_openclaw_desktop_desc", Category: "desktop", BadgeKind: "desktop", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, Keywords: "openclaw desktop app agent platform"},
	{ID: "workbuddy", TitleKey: "t_quickstart_target_workbuddy", DescKey: "t_quickstart_target_workbuddy_desc", Category: "desktop", BadgeKind: "desktop", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, Keywords: "tencent workbuddy desktop"},
	{ID: "zcode", TitleKey: "t_quickstart_target_zcode", DescKey: "t_quickstart_target_zcode_desc", Category: "desktop", BadgeKind: "desktop", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, Keywords: "zhipu zcode desktop"},
	{ID: "warp", TitleKey: "t_quickstart_target_warp", DescKey: "t_quickstart_target_warp_desc", Category: "desktop", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, ManualOnly: true, Keywords: "warp terminal ai"},
	{ID: "dyad", TitleKey: "t_quickstart_target_dyad", DescKey: "t_quickstart_target_dyad_desc", Category: "desktop", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, ManualOnly: true, Keywords: "dyad app builder desktop"},

	// IDE 与编辑器扩展（10 款）
	{ID: "vscode_claude", TitleKey: "t_quickstart_target_vscode_claude", DescKey: "t_quickstart_target_vscode_claude_desc", Category: "ide", BadgeKind: "extension", Protocol: appcfg.ProtocolAnthropicMessages, IsDesktop: true, Keywords: "vscode visual studio code cursor claude extension plugin"},
	{ID: "cursor", TitleKey: "t_quickstart_target_cursor", DescKey: "t_quickstart_target_cursor_desc", Category: "ide", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, ManualOnly: true, Keywords: "cursor ide native openai"},
	{ID: "zed", TitleKey: "t_quickstart_target_zed", DescKey: "t_quickstart_target_zed_desc", Category: "ide", BadgeKind: "ide", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, Keywords: "zed editor ide"},
	{ID: "cline", TitleKey: "t_quickstart_target_cline", DescKey: "t_quickstart_target_cline_desc", Category: "ide", BadgeKind: "extension", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "cline", Keywords: "cline vscode extension cli"},
	{ID: "roo", TitleKey: "t_quickstart_target_roo", DescKey: "t_quickstart_target_roo_desc", Category: "ide", BadgeKind: "extension", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, Keywords: "roo code cline vscode extension"},
	{ID: "kilocode", TitleKey: "t_quickstart_target_kilocode", DescKey: "t_quickstart_target_kilocode_desc", Category: "ide", BadgeKind: "extension", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "kilo", Keywords: "kilo kilocode vscode extension cli"},
	{ID: "continue", TitleKey: "t_quickstart_target_continue", DescKey: "t_quickstart_target_continue_desc", Category: "ide", BadgeKind: "extension", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "cn", Keywords: "continue dev vscode jetbrains extension cli"},
	{ID: "trae_cn", TitleKey: "t_quickstart_target_trae_cn", DescKey: "t_quickstart_target_trae_cn_desc", Category: "ide", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, ManualOnly: true, Keywords: "trae bytedance ide"},
	{ID: "qoder", TitleKey: "t_quickstart_target_qoder", DescKey: "t_quickstart_target_qoder_desc", Category: "ide", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, ManualOnly: true, Keywords: "qoder alibaba ide"},
	{ID: "jetbrains", TitleKey: "t_quickstart_target_jetbrains", DescKey: "t_quickstart_target_jetbrains_desc", Category: "ide", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, ManualOnly: true, Keywords: "jetbrains intellij idea pycharm goland webstorm ai assistant"},

	// 扩展终端 CLI 智能体生态（22 款，追加在既有 45 项之后以保持稳定索引）
	{ID: "cline_cli", TitleKey: "t_quickstart_target_cline_cli", DescKey: "t_quickstart_target_cline_cli_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "cline", Keywords: "cline cli autonomous coding agent"},
	{ID: "kilo_cli", TitleKey: "t_quickstart_target_kilo_cli", DescKey: "t_quickstart_target_kilo_cli_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "kilo", Keywords: "kilo kilocode cli agent"},
	{ID: "mimo_code", TitleKey: "t_quickstart_target_mimo_code", DescKey: "t_quickstart_target_mimo_code_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "mimo", Keywords: "xiaomi mimo code cli mimocode"},
	{ID: "mistral_vibe", TitleKey: "t_quickstart_target_mistral_vibe", DescKey: "t_quickstart_target_mistral_vibe_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "vibe", Keywords: "mistral vibe devstral cli"},
	{ID: "trae_cli", TitleKey: "t_quickstart_target_trae_cli", DescKey: "t_quickstart_target_trae_cli_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "trae-cli", Keywords: "bytedance trae agent cli"},
	{ID: "qoder_cli", TitleKey: "t_quickstart_target_qoder_cli", DescKey: "t_quickstart_target_qoder_cli_desc", Category: "cli", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "qodercli", ManualOnly: true, Keywords: "alibaba qoder cli qodercli"},
	{ID: "amp", TitleKey: "t_quickstart_target_amp", DescKey: "t_quickstart_target_amp_desc", Category: "cli", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "amp", ManualOnly: true, Keywords: "sourcegraph amp ampcode cli"},
	{ID: "auggie", TitleKey: "t_quickstart_target_auggie", DescKey: "t_quickstart_target_auggie_desc", Category: "cli", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "auggie", ManualOnly: true, Keywords: "augment code auggie cli"},
	{ID: "junie", TitleKey: "t_quickstart_target_junie", DescKey: "t_quickstart_target_junie_desc", Category: "cli", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "junie", ManualOnly: true, Keywords: "jetbrains junie cli"},
	{ID: "every_code", TitleKey: "t_quickstart_target_every_code", DescKey: "t_quickstart_target_every_code_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIResponses, CLICommand: "coder", Keywords: "every code coder codex fork cli responses"},
	{ID: "gptme", TitleKey: "t_quickstart_target_gptme", DescKey: "t_quickstart_target_gptme_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "gptme", Keywords: "gptme terminal python agent cli"},
	{ID: "nanocoder", TitleKey: "t_quickstart_target_nanocoder", DescKey: "t_quickstart_target_nanocoder_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "nanocoder", Keywords: "nano collective nanocoder cli"},
	{ID: "jcode", TitleKey: "t_quickstart_target_jcode", DescKey: "t_quickstart_target_jcode_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "jcode", Keywords: "jcode rust coding agent cli"},
	{ID: "claurst", TitleKey: "t_quickstart_target_claurst", DescKey: "t_quickstart_target_claurst_desc", Category: "cli", Protocol: appcfg.ProtocolAnthropicMessages, CLICommand: "claurst", Keywords: "claurst rust claude code cli"},
	{ID: "claw_code", TitleKey: "t_quickstart_target_claw_code", DescKey: "t_quickstart_target_claw_code_desc", Category: "cli", Protocol: appcfg.ProtocolAnthropicMessages, CLICommand: "claw", Keywords: "claw code rust harness cli"},
	{ID: "codewhale", TitleKey: "t_quickstart_target_codewhale", DescKey: "t_quickstart_target_codewhale_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "codewhale", Keywords: "codewhale deepseek tui rust cli"},
	{ID: "ante", TitleKey: "t_quickstart_target_ante", DescKey: "t_quickstart_target_ante_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "ante", Keywords: "antigma ante rust harness cli"},
	{ID: "openharness", TitleKey: "t_quickstart_target_openharness", DescKey: "t_quickstart_target_openharness_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "oh", Keywords: "hkuds openharness oh cli"},
	{ID: "zeroclaw", TitleKey: "t_quickstart_target_zeroclaw", DescKey: "t_quickstart_target_zeroclaw_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "zeroclaw", Keywords: "zeroclaw rust agent cli"},
	{ID: "picoclaw", TitleKey: "t_quickstart_target_picoclaw", DescKey: "t_quickstart_target_picoclaw_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "picoclaw", Keywords: "sipeed picoclaw go agent cli"},
	{ID: "nanobot", TitleKey: "t_quickstart_target_nanobot", DescKey: "t_quickstart_target_nanobot_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "nanobot", Keywords: "hkuds nanobot python agent cli"},
	{ID: "letta_code", TitleKey: "t_quickstart_target_letta_code", DescKey: "t_quickstart_target_letta_code_desc", Category: "cli", Protocol: appcfg.ProtocolOpenAIChat, CLICommand: "letta", Keywords: "letta code memory agent cli"},

	// 扩展桌面客户端生态（5 款）
	{ID: "mimo_desktop", TitleKey: "t_quickstart_target_mimo_desktop", DescKey: "t_quickstart_target_mimo_desktop_desc", Category: "desktop", BadgeKind: "desktop", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, Keywords: "xiaomi mimo desktop app mimocode"},
	{ID: "zeroclaw_desktop", TitleKey: "t_quickstart_target_zeroclaw_desktop", DescKey: "t_quickstart_target_zeroclaw_desktop_desc", Category: "desktop", BadgeKind: "desktop", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, Keywords: "zeroclaw desktop app tauri"},
	{ID: "chatbox", TitleKey: "t_quickstart_target_chatbox", DescKey: "t_quickstart_target_chatbox_desc", Category: "desktop", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, ManualOnly: true, Keywords: "chatbox desktop ai client"},
	{ID: "cherry_studio", TitleKey: "t_quickstart_target_cherry_studio", DescKey: "t_quickstart_target_cherry_studio_desc", Category: "desktop", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, ManualOnly: true, Keywords: "cherry studio desktop ai client"},
	{ID: "lobehub", TitleKey: "t_quickstart_target_lobehub", DescKey: "t_quickstart_target_lobehub_desc", Category: "desktop", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, ManualOnly: true, Keywords: "lobehub lobechat desktop ai client"},

	// 扩展 IDE 生态（1 款）
	{ID: "void", TitleKey: "t_quickstart_target_void", DescKey: "t_quickstart_target_void_desc", Category: "ide", BadgeKind: "manual", Protocol: appcfg.ProtocolOpenAIChat, IsDesktop: true, ManualOnly: true, Keywords: "void editor open source vscode ide"},
}

// quickstartSyncModalState 控制内置中转站目录的在线同步与自定义新增弹窗
type quickstartSyncModalState struct {
	Open         bool
	Busy         bool
	FeedURLDraft string
	StatusMsg    string
	ErrMsg       string
	EditID       string
	AddName      string
	AddBaseURL   string
	AddHomepage  string
	AddProtocol  string // all | anthropic | openai_responses | gemini
}

// quickstartImportModalState 控制 agentdeck:// 与 ccswitch:// 链接粘贴导入弹窗
type quickstartImportModalState struct {
	Open   bool
	RawURI string
	Parsed *relaydir.ImportPayload
	ErrMsg string
}

// quickstartModelPickerState 控制第 4 步可搜索模型下拉选择面板状态
type quickstartModelPickerState struct {
	Open   bool
	Field  string // model | fast | codex | gemini
	Search string
}

type quickstartLookPathCacheKey struct {
	targetID  string
	envID     string
	cmd       string
	checkedAt int64
}

type quickstartRelayFilterCacheKey struct {
	relayDirPtr *relaydir.Manager
	relayRev    uint64
	targetID    string
	tierFilter  string
	search      string
	preferCN    bool
}

type quickstartModelOptsCacheKey struct {
	fetchSeq       uint64
	targetID       string
	field          string
	query          string
	includeNonChat bool
	proto          appcfg.Protocol
	resPtr         *modelfetch.FetchResult
	resLen         int
	hasLive        bool
}

// quickstartDraftFingerprint 是可值比较的完整写入草稿指纹，覆盖全部影响 QuickstartApplyRequest 的配置项。
type quickstartDraftFingerprint struct {
	PreviewPath              string
	ZeroClawAgent            string
	EnvID                    string
	EnvKind                  envscan.Kind
	EnvHomeDir               string
	TargetID                 string
	ProviderID               string
	ProviderName             string
	BaseURL                  string
	ClaudeBaseURL            string
	CodexBaseURL             string
	GeminiBaseURL            string
	APIKey                   string
	Model                    string
	FastModel                string
	CodexModel               string
	GeminiModel              string
	ClaudeAuthMode           string
	SyncVSCodePlugin         bool
	DisableClaude1M          bool
	CodexReasoningEffort     string
	CodexContextWindow       string
	CodexContextWindowEdited bool
	CodexSandboxMode         string
	CodexApprovalPolicy      string
	CodexWindowsSandbox      string
	WireAPI                  string
}

func quickstartDraftFingerprintOf(req registry.QuickstartApplyRequest) quickstartDraftFingerprint {
	return quickstartDraftFingerprint{
		PreviewPath:              req.PreviewPath,
		ZeroClawAgent:            req.ZeroClawAgent,
		EnvID:                    req.Env.ID,
		EnvKind:                  req.Env.Kind,
		EnvHomeDir:               req.Env.HomeDir,
		TargetID:                 req.TargetID,
		ProviderID:               req.ProviderID,
		ProviderName:             req.ProviderName,
		BaseURL:                  req.BaseURL,
		ClaudeBaseURL:            req.ClaudeBaseURL,
		CodexBaseURL:             req.CodexBaseURL,
		GeminiBaseURL:            req.GeminiBaseURL,
		APIKey:                   req.APIKey,
		Model:                    req.Model,
		FastModel:                req.FastModel,
		CodexModel:               req.CodexModel,
		GeminiModel:              req.GeminiModel,
		ClaudeAuthMode:           req.ClaudeAuthMode,
		SyncVSCodePlugin:         req.SyncVSCodePlugin,
		DisableClaude1M:          req.DisableClaude1M,
		CodexReasoningEffort:     req.CodexReasoningEffort,
		CodexContextWindow:       req.CodexContextWindow,
		CodexContextWindowEdited: req.CodexContextWindowEdited,
		CodexSandboxMode:         req.CodexSandboxMode,
		CodexApprovalPolicy:      req.CodexApprovalPolicy,
		CodexWindowsSandbox:      req.CodexWindowsSandbox,
		WireAPI:                  req.WireAPI,
	}
}

// quickstartModelOption 描述模型下拉选择面板中的单条候选项
type quickstartModelOption struct {
	ID          string
	OwnedBy     string
	Recommended bool
}

// quickstartUIState 持有 5 步新手快速引导模块的全部可交互与异步状态
type quickstartPreviewKey struct {
	env          envscan.Environment
	target       string
	providerName string
	syncVSCode   bool
}
type quickstartUIState struct {
	previewKey    quickstartPreviewKey
	previewSeq    uint64
	previewBusy   bool
	previewReady  bool
	previewErr    string
	preview       registry.QuickstartTargetPreview
	zeroClawAgent string
	Initialized   bool
	Step          int // 1..5

	// Step 1: 目标客户端与环境
	TargetID         string
	TargetCategory   string // all | featured | cli | desktop | ide
	TargetSearch     string
	EnvID            string
	SyncVSCodePlugin bool
	ProtocolRegDone  bool

	// Step 2: 乱环境体检
	DoctorBusy           bool
	DoctorFixing         bool
	DoctorScanned        bool
	DoctorSeq            uint64
	Doctor               doctorReport
	DoctorNote           string
	SelectedConflictKeys map[string]bool

	// Step 3: 安装与镜像
	PreferChinaMirror bool
	MirrorTouched     bool
	InstallCheckedAt  time.Time

	// Step 4: 中转站目录 + API Key + 实时拉取模型
	Step4SplitRatio            float32
	Step4SplitTouched          bool
	Step4CompactRelaysExpanded bool
	Step4RenderedBodyH         float32
	Step4RenderedCompact       bool
	LayoutRootH                float32
	LayoutHeaderH              float32
	LayoutDockH                float32
	RelaySearch                string
	RelayTierFilter            string // "" | featured_ecosystem | relay_verified | cn_cloud | official | self_hosted | community
	SelectedRelayID            string
	SelectedRelayName          string
	SelectedAdapter            relaydir.AdapterKind
	SelectedLineURL            string
	LineProbing                bool
	LineSeq                    uint64
	LineResults                []relaydir.LineProbeResult

	BaseURL                  string
	LastBaseURL              string
	ClaudeBaseURL            string
	CodexBaseURL             string
	GeminiBaseURL            string
	APIKey                   string
	LastAPIKey               string
	LastModel                string
	LastFastModel            string
	LastCodexModel           string
	LastGeminiModel          string
	ModelUserRev             uint64
	FastModelUserRev         uint64
	CodexModelUserRev        uint64
	GeminiModelUserRev       uint64
	ShowAPIKey               bool
	Model                    string
	FastModel                string
	CodexModel               string
	GeminiModel              string
	ModelSearch              string
	ShowAdvanced             bool
	ClaudeAuthMode           string // auth_token | api_key
	DisableClaude1M          bool
	CodexReasoning           string // high | medium | low | xhigh
	CodexContextWindow       string
	CodexContextWindowEdited bool
	CodexSandbox             string // workspace-write | danger-full-access | read-only
	CodexApproval            string // on-request | untrusted | never
	CodexWindowsSandbox      string // ""（保留已有；缺失时默认写入 unelevated）| unelevated | elevated

	FetchingModels      bool
	FetchSeq            uint64
	FetchResult         *modelfetch.FetchResult
	FetchErr            string
	FetchResultsByProto map[appcfg.Protocol]*modelfetch.FetchResult
	FetchErrByProto     map[appcfg.Protocol]string
	IncludeNonChat      bool
	ModelsExpanded      bool
	InspectResult       *modelfetch.KeyInspectResult
	SelectedGroup       string // llysc 分组标识（"" 或 "common" 表示统一路由）
	UseAccRoute         bool   // 是否优先使用中转站返回的国内加速专线地址

	// Step 5: 写前预览 + 原子落盘 + 探活 + 启动
	DraftRev              uint64
	SaveGen               uint64
	SavingGen             uint64
	Saving                bool
	SaveResult            *registry.QuickstartApplyResult
	SavedDraftValid       bool
	SavedDraftGen         uint64
	SavedDraftFingerprint quickstartDraftFingerprint
	ReloadPlan            *registry.ClientReloadPlan
	SaveErr               string
	Probing               bool
	ProbeSeq              uint64
	ProbeResult           *modelfetch.ProbeResult
	LaunchWorkDir         string

	// 弹窗
	SyncModal   quickstartSyncModalState
	ImportModal quickstartImportModalState
	ModelPicker quickstartModelPickerState

	// 渲染热路径缓存（零帧内 exec.LookPath / 零帧内深拷贝排序 / 零帧内全量模型过滤）
	lookPathCacheValid       bool
	lookPathCacheKey         quickstartLookPathCacheKey
	lookPathCacheFound       bool
	lookPathCachePath        string
	lookPathProbeSeq         uint64
	lookPathProbeInFlight    bool
	lookPathProbeKey         quickstartLookPathCacheKey
	relayFilterCacheValid    bool
	relayFilterCacheKey      quickstartRelayFilterCacheKey
	relayFilterCache         []relaydir.RelayEntry
	modelOptsCacheValid      bool
	modelOptsCacheKey        quickstartModelOptsCacheKey
	modelOptsCache           []quickstartModelOption
	modelOptsCacheLive       bool
	modelOptsCacheExactMatch bool
}

func (m *Module) initQuickstartWorkspace() {
	if m.relayDir == nil {
		dirPath := ""
		if !m.isDemo() && strings.TrimSpace(m.dataDir()) != "" {
			dirPath = filepath.Join(m.dataDir(), "relay_dir")
		}
		m.relayDir = relaydir.NewManager(dirPath)
	}
	qs := &m.state
	if qs.Initialized {
		return
	}
	qs.Initialized = true
	qs.Step = 1
	qs.TargetID = "claude"
	qs.TargetCategory = "all"
	qs.SyncVSCodePlugin = true
	qs.ClaudeAuthMode = "auth_token"
	qs.CodexReasoning = "high"
	qs.CodexSandbox = "workspace-write"
	qs.CodexApproval = "on-request"
	qs.CodexWindowsSandbox = ""
	qs.Model = "claude-sonnet-4-5-20250929"
	qs.FastModel = "claude-haiku-4-5-20251001"
	qs.CodexModel = "gpt-5.4"
	qs.GeminiModel = "gemini-2.5-pro"
	m.syncQuickstartModelEditTrackers()
	qs.ProtocolRegDone = relaydir.IsAgentDeckProtocolRegistered()
	qs.SyncModal.FeedURLDraft = strings.TrimSpace(m.cfg().RelayDir.FeedURL)
	qs.SyncModal.AddProtocol = "all"

	if env := m.quickstartActiveEnv(); env.ID != "" {
		qs.ShowAPIKey = false
		qs.EnvID = env.ID
		qs.LaunchWorkDir = env.HomeDir
	}
	if m.isDemo() {
		m.seedDemoQuickstart()
	}
}

func (m *Module) seedDemoQuickstart() {
	if m.relayDir != nil {
		if entry, ok := m.relayDir.FindByID("nexus_llysc"); ok {
			m.selectQuickstartRelay(entry)
		}
	}
	m.seedDemoDoctor()
}

func (m *Module) seedDemoDoctor() {
	qs := &m.state
	qs.DoctorScanned = true
	qs.Doctor = doctorReport{
		TargetID:             qs.TargetID,
		Env:                  m.quickstartActiveEnv(),
		CheckedAt:            time.Now(),
		PSExecutionPolicy:    "RemoteSigned",
		RecommendChinaMirror: false,
		Checks: []doctorCheckItem{
			{ID: "ps_policy", Severity: doctorOK, Title: i18n.Lookup("t_doctor_ps_policy_title", "PowerShell Script Execution Policy"), Detail: i18n.Tf("t_doctor_ps_policy_ok", i18n.Args{"policy": "RemoteSigned"})},
			{ID: "env_conflicts", Severity: doctorOK, Title: i18n.Lookup("t_doctor_env_conflicts_title", "Conflicting Legacy Environment Variables"), Detail: i18n.Lookup("t_doctor_env_conflicts_ok", "No conflicting AI API environment variables found")},
			{ID: "node", Severity: doctorOK, Title: i18n.Lookup("t_doctor_node_title", "Node.js & npm Runtime"), Detail: i18n.Tf("t_doctor_node_ok", i18n.Args{"version": "22.14.0"})},
		},
	}
}

func (m *Module) ensureQuickstartReady() {
	m.initQuickstartWorkspace()
	if !m.isDemo() && !m.state.DoctorScanned && !m.state.DoctorBusy {
		m.runQuickstartDoctorAsync(true)
	}
}

// quickstartSelectableEnvs 返回快速引导真正支持安全写入的本机与 WSL 环境（严格排除未走 SFTP 的 SSH 远端主机）
func (m *Module) quickstartSelectableEnvs() []envscan.Environment {
	var all []envscan.Environment
	if m.host != nil {
		all = m.host.Environments()
	}
	out := make([]envscan.Environment, 0, len(all))
	for _, e := range all {
		if e.Kind == envscan.KindSSH {
			continue
		}
		out = append(out, e)
	}
	if len(out) > 0 {
		return out
	}
	home, _ := os.UserHomeDir()
	return []envscan.Environment{{
		ID:        "local",
		Kind:      envscan.KindWindows,
		Label:     "Local",
		HomeDir:   home,
		IsPrimary: true,
		Available: true,
	}}
}

func (m *Module) quickstartActiveEnv() envscan.Environment {
	selectable := m.quickstartSelectableEnvs()
	if m.state.EnvID != "" {
		for _, e := range selectable {
			if e.ID == m.state.EnvID {
				return e
			}
		}
	}
	for _, e := range selectable {
		if e.IsPrimary {
			return e
		}
	}
	return selectable[0]
}

func (m *Module) setQuickstartEnv(env envscan.Environment) {
	if env.Kind == envscan.KindSSH {
		return
	}
	qs := &m.state
	if qs.EnvID == env.ID && qs.LaunchWorkDir != "" {
		return
	}
	if qs.EnvID != env.ID {
		qs.CodexContextWindow = ""
		qs.CodexContextWindowEdited = false
		m.invalidateQuickstartModelAndInspectState(false)
	}
	qs.ShowAPIKey = false
	qs.EnvID = env.ID
	qs.LaunchWorkDir = env.HomeDir
	qs.DoctorSeq++
	qs.DoctorBusy = false
	qs.DoctorScanned = false
	qs.Doctor = doctorReport{}
	qs.SelectedConflictKeys = nil
	m.invalidateQuickstartSaveState()
	qs.ProbeSeq++
	qs.Probing = false
	qs.ProbeResult = nil
	qs.lookPathCacheValid = false
	if !m.isDemo() {
		m.refreshQuickstartLookPathAsync()
		m.runQuickstartDoctorAsync(qs.Step == 2)
	}
}

func (m *Module) quickstartDraftFingerprint() quickstartDraftFingerprint {
	return quickstartDraftFingerprintOf(m.buildQuickstartApplyRequest())
}

// Editing invalidates the displayed result, not an already accepted save.
func (m *Module) invalidateQuickstartSaveState() {
	qs := &m.state
	qs.DraftRev++
	m.bumpSaveGen()
	m.failedSaveKind = ""
	qs.Saving = false
	qs.SavingGen = 0
	qs.SaveResult = nil
	qs.ReloadPlan = nil
	qs.SaveErr = ""
	qs.SavedDraftValid = false
	qs.SavedDraftGen = 0
	qs.SavedDraftFingerprint = quickstartDraftFingerprint{}
}

func (m *Module) reconcileQuickstartDraftState() {
	qs := &m.state
	if qs.SavedDraftValid && qs.SavedDraftFingerprint != m.quickstartDraftFingerprint() {
		m.invalidateQuickstartSaveState()
	}
}

func (m *Module) hasCurrentQuickstartSaveResult(req registry.QuickstartApplyRequest) bool {
	qs := &m.state
	if qs.SaveResult == nil {
		return false
	}
	if qs.SavedDraftValid && qs.SavedDraftFingerprint != quickstartDraftFingerprintOf(req) {
		return false
	}
	return true
}

func (m *Module) hasCurrentQuickstartReloadPlan(req registry.QuickstartApplyRequest) bool {
	qs := &m.state
	if qs.ReloadPlan == nil {
		return false
	}
	if qs.SavedDraftValid && qs.SavedDraftFingerprint != quickstartDraftFingerprintOf(req) {
		return false
	}
	return true
}

func (m *Module) setQuickstartSyncVSCodePlugin(enabled bool) {
	if m.state.SyncVSCodePlugin == enabled {
		return
	}
	m.state.SyncVSCodePlugin = enabled
	m.invalidateQuickstartSaveState()
}

func (m *Module) setQuickstartClaudeAuthMode(mode string) {
	if m.state.ClaudeAuthMode == mode {
		return
	}
	m.state.ShowAPIKey = false
	m.state.ClaudeAuthMode = mode
	m.invalidateQuickstartSaveState()
}

func (m *Module) setQuickstartDisableClaude1M(disabled bool) {
	if m.state.DisableClaude1M == disabled {
		return
	}
	m.state.DisableClaude1M = disabled
	m.invalidateQuickstartSaveState()
}

func (m *Module) setQuickstartCodexReasoning(effort string) {
	if m.state.CodexReasoning == effort {
		return
	}
	m.state.CodexReasoning = effort
	m.invalidateQuickstartSaveState()
}

func (m *Module) setQuickstartCodexContextWindow(window string, edited bool) {
	if m.state.CodexContextWindow == window && m.state.CodexContextWindowEdited == edited {
		return
	}
	m.state.CodexContextWindow = window
	m.state.CodexContextWindowEdited = edited
	m.invalidateQuickstartSaveState()
}

func (qs *quickstartUIState) setCodexBaseURL(rawURL string) {
	next := formatBaseURLForQuickstartTarget("codex", rawURL)
	if !registry.SameModelEndpoint(qs.CodexBaseURL, next) {
		qs.CodexContextWindow = ""
		qs.CodexContextWindowEdited = false
	}
	qs.CodexBaseURL = next
}

func (m *Module) quickstartCodexWindow() registry.CodexWindow {
	modelID := strings.TrimSpace(m.state.Model)
	if m.state.TargetID == "universal" {
		modelID = strings.TrimSpace(m.state.CodexModel)
	}
	if res := m.state.FetchResultsByProto[appcfg.ProtocolOpenAIResponses]; res != nil && modelID != "" {
		for _, item := range res.Models {
			if strings.EqualFold(item.ID, modelID) {
				return registry.CodexWindow{
					ContextWindow:                 int64(item.ContextWindow),
					MaxContextWindow:              int64(item.MaxContextWindow),
					EffectiveContextWindowPercent: int64(item.EffectiveWindowPercent),
					AutoCompactTokenLimit:         item.AutoCompactTokenLimit,
				}
			}
		}
	}
	return registry.CodexWindow{}
}

func (m *Module) setQuickstartCodexWindowsSandbox(mode string) {
	if m.state.CodexWindowsSandbox == mode {
		return
	}
	m.state.CodexWindowsSandbox = mode
	m.invalidateQuickstartSaveState()
}

func normalizeQuickstartUITargetID(id string) string {
	s := strings.ToLower(strings.TrimSpace(id))
	switch s {
	case "antigravity":
		return "antigravity_cli"
	case "trae":
		return "trae_cn"
	}
	return s
}

func (m *Module) quickstartTargetMetaByID(id string) quickstartTargetMeta {
	norm := normalizeQuickstartUITargetID(id)
	for _, t := range quickstartTargets {
		if strings.EqualFold(t.ID, norm) {
			return t
		}
	}
	return quickstartTargets[0]
}

func (m *Module) hasQuickstartTarget(id string) bool {
	norm := normalizeQuickstartUITargetID(id)
	for _, t := range quickstartTargets {
		if strings.EqualFold(t.ID, norm) {
			return true
		}
	}
	return false
}

func (m *Module) quickstartTargetCategoryCount(cat string) int {
	switch cat {
	case "", "all":
		return len(quickstartTargets)
	case "featured":
		n := 0
		for _, t := range quickstartTargets {
			if t.Featured {
				n++
			}
		}
		return n
	default:
		n := 0
		for _, t := range quickstartTargets {
			if t.Category == cat {
				n++
			}
		}
		return n
	}
}

func (m *Module) quickstartFilteredTargets() []quickstartTargetMeta {
	qs := &m.state
	q := strings.ToLower(strings.TrimSpace(qs.TargetSearch))
	cat := qs.TargetCategory
	if cat == "" {
		cat = "all"
	}
	out := make([]quickstartTargetMeta, 0, len(quickstartTargets))
	for _, t := range quickstartTargets {
		// 输入关键词时跨分类全局检索，避免漏掉其它分类的客户端
		if q == "" {
			if cat == "featured" && !t.Featured {
				continue
			}
			if cat != "all" && cat != "featured" && t.Category != cat {
				continue
			}
		} else {
			hay := strings.ToLower(t.ID + " " + t.Keywords + " " + i18n.T(t.TitleKey) + " " + i18n.T(t.DescKey))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

func (m *Module) invalidateQuickstartModelAndInspectState(clearLines bool) {
	qs := &m.state
	qs.FetchSeq++
	qs.ProbeSeq++
	qs.FetchingModels = false
	qs.FetchResult = nil
	qs.FetchErr = ""
	qs.FetchResultsByProto = nil
	qs.FetchErrByProto = nil
	qs.ModelsExpanded = false
	qs.InspectResult = nil
	qs.SelectedGroup = ""
	qs.UseAccRoute = false
	qs.Probing = false
	qs.ProbeResult = nil
	m.invalidateQuickstartSaveState()
	if clearLines {
		qs.LineSeq++
		qs.LineProbing = false
		qs.LineResults = nil
		qs.SelectedLineURL = ""
	}
}

// formatBaseURLForQuickstartTarget 确保 Codex 目标的地址自动对齐 /v1 路径，避免 /responses 拼路径失败
func formatBaseURLForQuickstartTarget(targetID, rawURL string) string {
	switch strings.ToLower(strings.TrimSpace(targetID)) {
	case "codex", "codex_desktop", "every_code":
		return registry.NormalizeQuickstartOpenAIBaseURL(rawURL)
	default:
		return strings.TrimRight(strings.TrimSpace(rawURL), "/")
	}
}

// syncQuickstartDerivedBaseURLs 在手动编辑地址、选择分组或切换线路后同步刷新隐藏的多协议地址，确保预览与实际写入绝对一致
func (m *Module) syncQuickstartDerivedBaseURLs(rawURL string) {
	qs := &m.state
	norm := strings.TrimSpace(rawURL)
	if norm != qs.LastBaseURL {
		qs.ShowAPIKey = false
	}
	qs.BaseURL = norm
	qs.LastBaseURL = norm
	switch qs.TargetID {
	case "claude", "claude_desktop", "vscode_claude", "claurst", "claw_code":
		qs.ClaudeBaseURL = norm
	case "codex", "codex_desktop", "every_code":
		qs.setCodexBaseURL(norm)
	case "gemini", "antigravity", "antigravity_cli":
		qs.GeminiBaseURL = norm
	case "universal":
		qs.ClaudeBaseURL = norm
		qs.setCodexBaseURL(norm)
		qs.GeminiBaseURL = norm
	}
}

// applyQuickstartSelectedLineURL 切换测速线路时同步更新 BaseURL、派生地址并失效旧探活/保存态
func (m *Module) applyQuickstartSelectedLineURL(lineURL string) {
	qs := &m.state
	inspection := qs.InspectResult
	m.invalidateQuickstartModelAndInspectState(false)
	qs.InspectResult = inspection
	formatted := formatBaseURLForQuickstartTarget(qs.TargetID, lineURL)
	m.syncQuickstartDerivedBaseURLs(formatted)
	qs.SelectedLineURL = formatted
	qs.ProbeSeq++
	qs.Probing = false
	qs.ProbeResult = nil
	m.invalidateQuickstartSaveState()
}

// applyQuickstartGroupURL 点击中转站分组或统一路由按钮时同步更新 BaseURL 与派生地址
func (m *Module) applyQuickstartGroupURL(groupID, rawURL string) {
	qs := &m.state
	inspection := qs.InspectResult
	useAcc := qs.UseAccRoute
	m.invalidateQuickstartModelAndInspectState(false)
	qs.InspectResult = inspection
	qs.SelectedGroup = groupID
	qs.UseAccRoute = useAcc
	formatted := formatBaseURLForQuickstartTarget(qs.TargetID, rawURL)
	m.syncQuickstartDerivedBaseURLs(formatted)
	qs.SelectedLineURL = formatted
	qs.ProbeSeq++
	qs.Probing = false
	qs.ProbeResult = nil
	m.invalidateQuickstartSaveState()
}

func quickstartInspectHasAccRoute(ins *modelfetch.KeyInspectResult) bool {
	if ins == nil {
		return false
	}
	if strings.TrimSpace(ins.UnifiedAccURL) != "" {
		return true
	}
	for _, g := range ins.Groups {
		for _, ep := range g.AccEndpoints {
			if strings.TrimSpace(ep) != "" {
				return true
			}
		}
	}
	return false
}

func quickstartGroupEndpointURL(ins *modelfetch.KeyInspectResult, groupID, targetID string, useAcc bool) string {
	if ins == nil {
		return ""
	}
	targetProto := quickstartTargetProtocol(targetID)
	pickFromMap := func(epMap map[appcfg.Protocol]string) string {
		if len(epMap) == 0 {
			return ""
		}
		if ep := strings.TrimSpace(epMap[targetProto]); ep != "" {
			return ep
		}
		for _, anyEP := range epMap {
			if ep := strings.TrimSpace(anyEP); ep != "" {
				return ep
			}
		}
		return ""
	}
	if groupID == "" || groupID == "common" {
		if useAcc && strings.TrimSpace(ins.UnifiedAccURL) != "" {
			return strings.TrimSpace(ins.UnifiedAccURL)
		}
		if strings.TrimSpace(ins.UnifiedBaseURL) != "" {
			return strings.TrimSpace(ins.UnifiedBaseURL)
		}
	}
	for _, g := range ins.Groups {
		if g.ID == groupID {
			if useAcc {
				if ep := pickFromMap(g.AccEndpoints); ep != "" {
					return ep
				}
			}
			if ep := pickFromMap(g.Endpoints); ep != "" {
				return ep
			}
			if ep := pickFromMap(g.AccEndpoints); ep != "" {
				return ep
			}
		}
	}
	if useAcc && strings.TrimSpace(ins.UnifiedAccURL) != "" {
		return strings.TrimSpace(ins.UnifiedAccURL)
	}
	return strings.TrimSpace(ins.UnifiedBaseURL)
}

func (m *Module) toggleQuickstartAccRoute() {
	qs := &m.state
	if !quickstartInspectHasAccRoute(qs.InspectResult) {
		return
	}
	nextAcc := !qs.UseAccRoute
	qs.UseAccRoute = nextAcc
	grp := qs.SelectedGroup
	if grp == "" {
		grp = "common"
	}
	if nextURL := quickstartGroupEndpointURL(qs.InspectResult, grp, qs.TargetID, nextAcc); nextURL != "" {
		m.applyQuickstartGroupURL(grp, nextURL)
	}
	if nextAcc {
		m.toast(i18n.T("t_quickstart_acc_route_chip"), i18n.T("t_quickstart_acc_route_enabled"), "success")
	} else {
		m.toast(i18n.T("t_quickstart_acc_route_chip"), i18n.T("t_quickstart_acc_route_disabled"), "info")
	}
}

func (m *Module) copyQuickstartShareLink() {
	qs := &m.state
	endpoint := formatBaseURLForQuickstartTarget(qs.TargetID, qs.BaseURL)
	if endpoint == "" {
		m.toast(i18n.T("t_quickstart_err_missing_url"), "", "warning")
		return
	}
	uri := relaydir.BuildAgentDeckImportURI(relaydir.ImportPayload{
		App:       qs.TargetID,
		Name:      strings.TrimSpace(qs.SelectedRelayName),
		Endpoint:  endpoint,
		Model:     strings.TrimSpace(qs.Model),
		FastModel: strings.TrimSpace(qs.FastModel),
		Group:     strings.TrimSpace(qs.SelectedGroup),
	})
	m.copyTextToClipboard(i18n.T("t_quickstart_share_link_label"), uri)
}

// useLocalGatewayEndpoint 当本地代理网关正在运行时，一键将当前目标端点指向本地聚合网关
func (m *Module) useLocalGatewayEndpoint() {
	gw, ok := m.gatewayRuntime()
	if !ok || !gw.Running() {
		return
	}
	addr := strings.TrimSpace(gw.Addr())
	if addr == "" {
		return
	}
	if !strings.HasPrefix(addr, "http://") && !strings.HasPrefix(addr, "https://") {
		addr = "http://" + addr
	}
	formatted := formatBaseURLForQuickstartTarget(m.state.TargetID, addr)
	m.invalidateQuickstartModelAndInspectState(true)
	m.state.SelectedRelayID = ""
	m.state.SelectedRelayName = i18n.T("t_gateway_header_title")
	m.state.SelectedAdapter = relaydir.AdapterGeneric
	m.syncQuickstartDerivedBaseURLs(formatted)
	m.state.SelectedLineURL = formatted
	if tok := strings.TrimSpace(m.cfg().Gateway.AuthToken); tok != "" && strings.TrimSpace(m.state.APIKey) == "" {
		m.state.ShowAPIKey = false
		m.state.APIKey = tok
		m.state.LastAPIKey = tok
	}
	m.toast(i18n.T("t_gateway_copy_addr"), formatted, "success")
}

// reconcileQuickstartEndpointEdits 检测用户是否手动编辑了 BaseURL 或 APIKey；一旦变更立即失效旧站点模型/分组/余额/适配器状态
func (m *Module) reconcileQuickstartEndpointEdits() {
	qs := &m.state
	curURL := strings.TrimSpace(qs.BaseURL)
	curKey := strings.TrimSpace(qs.APIKey)

	if curURL != qs.LastBaseURL {
		qs.ShowAPIKey = false
		qs.LastBaseURL = curURL
		m.invalidateQuickstartModelAndInspectState(false)
		switch qs.TargetID {
		case "claude", "claude_desktop", "vscode_claude", "claurst", "claw_code":
			qs.ClaudeBaseURL = curURL
		case "codex", "codex_desktop", "every_code":
			qs.setCodexBaseURL(curURL)
		case "gemini", "antigravity", "antigravity_cli":
			qs.GeminiBaseURL = curURL
		case "universal":
			qs.ClaudeBaseURL = curURL
			qs.setCodexBaseURL(curURL)
			qs.GeminiBaseURL = curURL
		}
		matchedOK := false
		if curURL != "" && m.relayDir != nil {
			if matched, ok := m.relayDir.MatchByBaseURL(curURL); ok {
				matchedOK = true
				if qs.SelectedRelayID != matched.ID {
					qs.LineSeq++
					qs.LineProbing = false
					qs.LineResults = nil
					qs.SelectedLineURL = ""
				}
				qs.SelectedRelayID = matched.ID
				qs.SelectedRelayName = matched.Name
				qs.SelectedAdapter = matched.Adapter
			}
		}
		if !matchedOK {
			qs.SelectedRelayID = ""
			qs.SelectedRelayName = ""
			qs.SelectedAdapter = relaydir.AdapterGeneric
			qs.LineSeq++
			qs.LineProbing = false
			qs.LineResults = nil
			qs.SelectedLineURL = ""
		}
	}

	if curKey != qs.LastAPIKey {
		qs.LastAPIKey = curKey
		m.invalidateQuickstartModelAndInspectState(false)
	}
	m.reconcileQuickstartModelEdits(true)
	m.reconcileQuickstartDraftState()
}

func (m *Module) reconcileQuickstartModelEdits(userEdit bool) {
	qs := &m.state
	changed := false
	if curModel := strings.TrimSpace(qs.Model); curModel != qs.LastModel {
		qs.LastModel = curModel
		if userEdit {
			qs.ModelUserRev++
		}
		changed = true
		qs.ProbeSeq++
		qs.Probing = false
		qs.ProbeResult = nil
	}
	if curFast := strings.TrimSpace(qs.FastModel); curFast != qs.LastFastModel {
		qs.LastFastModel = curFast
		if userEdit {
			qs.FastModelUserRev++
		}
		changed = true
	}
	if curCodex := strings.TrimSpace(qs.CodexModel); curCodex != qs.LastCodexModel {
		qs.LastCodexModel = curCodex
		if userEdit {
			qs.CodexModelUserRev++
		}
		changed = true
	}
	if curGemini := strings.TrimSpace(qs.GeminiModel); curGemini != qs.LastGeminiModel {
		qs.LastGeminiModel = curGemini
		if userEdit {
			qs.GeminiModelUserRev++
		}
		changed = true
	}
	if changed {
		m.invalidateQuickstartSaveState()
	}
}

func (m *Module) syncQuickstartModelEditTrackers() {
	qs := &m.state
	qs.LastModel = strings.TrimSpace(qs.Model)
	qs.LastFastModel = strings.TrimSpace(qs.FastModel)
	qs.LastCodexModel = strings.TrimSpace(qs.CodexModel)
	qs.LastGeminiModel = strings.TrimSpace(qs.GeminiModel)
}

func (m *Module) setQuickstartTarget(targetID string) {
	meta := m.quickstartTargetMetaByID(targetID)
	qs := &m.state
	qs.ShowAPIKey = false
	if qs.TargetID != meta.ID {
		qs.CodexContextWindow = ""
		qs.CodexContextWindowEdited = false
	}
	qs.TargetID = meta.ID
	m.invalidateQuickstartModelAndInspectState(true)
	qs.DoctorSeq++
	qs.DoctorBusy = false
	qs.DoctorScanned = false
	qs.Doctor = doctorReport{}
	qs.SelectedConflictKeys = nil
	lowModel := strings.ToLower(strings.TrimSpace(qs.Model))
	switch meta.ID {
	case "codex", "codex_desktop", "every_code", "pi", "omp", "qwen_code", "hermes":
		if lowModel == "" || strings.HasPrefix(lowModel, "claude-") || strings.HasPrefix(lowModel, "gemini-") || strings.HasPrefix(lowModel, "grok-") || strings.HasPrefix(lowModel, "deepseek-") || strings.HasPrefix(lowModel, "kimi-") || strings.HasPrefix(lowModel, "devstral") || strings.HasPrefix(lowModel, "mistral-") || strings.HasPrefix(lowModel, "mimo-") {
			qs.Model = "gpt-5.4"
		}
	case "gemini", "antigravity", "antigravity_cli":
		if lowModel == "" || !strings.Contains(lowModel, "gemini") {
			qs.Model = "gemini-2.5-pro"
		}
	case "grokbuild":
		if lowModel == "" || !strings.Contains(lowModel, "grok") {
			qs.Model = "grok-code-fast-1"
		}
	case "kimi":
		if lowModel == "" || strings.HasPrefix(lowModel, "claude-") || strings.HasPrefix(lowModel, "gemini-") || strings.HasPrefix(lowModel, "gpt-") || strings.HasPrefix(lowModel, "deepseek-") || strings.HasPrefix(lowModel, "devstral") || strings.HasPrefix(lowModel, "mistral-") || strings.HasPrefix(lowModel, "mimo-") {
			qs.Model = "kimi-k2.5"
		}
	case "dsh", "codewhale":
		if lowModel == "" || strings.HasPrefix(lowModel, "claude-") || strings.HasPrefix(lowModel, "gemini-") || strings.HasPrefix(lowModel, "gpt-") || strings.HasPrefix(lowModel, "kimi-") || strings.HasPrefix(lowModel, "devstral") || strings.HasPrefix(lowModel, "mistral-") || strings.HasPrefix(lowModel, "mimo-") {
			qs.Model = "deepseek-chat"
		}
	case "mistral_vibe":
		if lowModel == "" || strings.HasPrefix(lowModel, "claude-") || strings.HasPrefix(lowModel, "gemini-") || strings.HasPrefix(lowModel, "gpt-") || strings.HasPrefix(lowModel, "grok-") || strings.HasPrefix(lowModel, "deepseek-") || strings.HasPrefix(lowModel, "kimi-") || strings.HasPrefix(lowModel, "mimo-") {
			qs.Model = "devstral-2"
		}
	case "mimo_code", "mimo_desktop":
		if lowModel == "" || strings.HasPrefix(lowModel, "claude-") || strings.HasPrefix(lowModel, "gemini-") || strings.HasPrefix(lowModel, "gpt-") || strings.HasPrefix(lowModel, "grok-") || strings.HasPrefix(lowModel, "deepseek-") || strings.HasPrefix(lowModel, "kimi-") || strings.HasPrefix(lowModel, "devstral") || strings.HasPrefix(lowModel, "mistral-") {
			qs.Model = "mimo-v2.6-pro"
		}
	case "claude", "claude_desktop", "vscode_claude", "claurst", "claw_code", "universal":
		if lowModel == "" || strings.HasPrefix(lowModel, "gpt-") || strings.HasPrefix(lowModel, "gemini-") || strings.HasPrefix(lowModel, "grok-") || strings.HasPrefix(lowModel, "deepseek-") || strings.HasPrefix(lowModel, "kimi-") || strings.HasPrefix(lowModel, "devstral") || strings.HasPrefix(lowModel, "mistral-") || strings.HasPrefix(lowModel, "mimo-") {
			qs.Model = "claude-sonnet-4-5-20250929"
		}
	default:
		if lowModel == "" {
			qs.Model = "claude-sonnet-4-5"
		}
	}
	if qs.SelectedRelayID != "" && m.relayDir != nil {
		if entry, ok := m.relayDir.FindByID(qs.SelectedRelayID); ok {
			m.applyRelayURLsForTarget(entry)
		}
	}
	m.syncQuickstartModelEditTrackers()
	qs.lookPathCacheValid = false
	if !m.isDemo() {
		m.refreshQuickstartLookPathAsync()
		m.runQuickstartDoctorAsync(false)
	}
}

func (m *Module) selectQuickstartRelay(entry relaydir.RelayEntry) {
	qs := &m.state
	m.invalidateQuickstartModelAndInspectState(true)
	qs.ShowAPIKey = false
	qs.SelectedRelayID = entry.ID
	qs.SelectedRelayName = entry.Name
	qs.SelectedAdapter = entry.Adapter
	m.applyRelayURLsForTarget(entry)

	meta := m.quickstartTargetMetaByID(qs.TargetID)
	switch meta.Protocol {
	case appcfg.ProtocolOpenAIResponses:
		if mod := strings.TrimSpace(entry.DefaultModels[appcfg.ProtocolOpenAIResponses]); mod != "" {
			qs.Model = mod
		}
	case appcfg.ProtocolGemini:
		if mod := strings.TrimSpace(entry.DefaultModels[appcfg.ProtocolGemini]); mod != "" {
			qs.Model = mod
		}
	case appcfg.ProtocolGrokResponses:
		if mod := strings.TrimSpace(entry.DefaultModels[appcfg.ProtocolGrokResponses]); mod != "" {
			qs.Model = mod
		}
	case appcfg.ProtocolAnthropicMessages:
		if mod := strings.TrimSpace(entry.DefaultModels[appcfg.ProtocolAnthropicMessages]); mod != "" {
			qs.Model = mod
		} else if mod := strings.TrimSpace(entry.DefaultModels[appcfg.ProtocolOpenAIChat]); mod != "" {
			qs.Model = mod
		}
		if fm := strings.TrimSpace(entry.FastModels[appcfg.ProtocolAnthropicMessages]); fm != "" {
			qs.FastModel = fm
		}
	default:
		if mod := strings.TrimSpace(entry.DefaultModels[appcfg.ProtocolOpenAIChat]); mod != "" {
			qs.Model = mod
		} else if mod := strings.TrimSpace(entry.DefaultModels[appcfg.ProtocolAnthropicMessages]); mod != "" {
			qs.Model = mod
		} else if mod := strings.TrimSpace(entry.DefaultModels[appcfg.ProtocolOpenAIResponses]); mod != "" {
			qs.Model = mod
		}
	}
	if strings.EqualFold(entry.ClaudeAPIKeyField, "ANTHROPIC_API_KEY") {
		qs.ClaudeAuthMode = "api_key"
	} else if strings.EqualFold(entry.ClaudeAPIKeyField, "ANTHROPIC_AUTH_TOKEN") {
		qs.ClaudeAuthMode = "auth_token"
	}
	if qs.TargetID == "universal" {
		if cm := strings.TrimSpace(entry.DefaultModels[appcfg.ProtocolOpenAIResponses]); cm != "" {
			qs.CodexModel = cm
		}
		if gm := strings.TrimSpace(entry.DefaultModels[appcfg.ProtocolGemini]); gm != "" {
			qs.GeminiModel = gm
		}
	}
	m.syncQuickstartModelEditTrackers()
}

func (m *Module) applyRelayURLsForTarget(entry relaydir.RelayEntry) {
	qs := &m.state
	pick := func(protos ...appcfg.Protocol) string {
		for _, pr := range protos {
			if u := strings.TrimSpace(entry.EndpointForProtocol(pr)); u != "" {
				return u
			}
		}
		for _, u := range entry.Endpoints {
			if strings.TrimSpace(u) != "" {
				return strings.TrimSpace(u)
			}
		}
		return ""
	}
	qs.ClaudeBaseURL = pick(appcfg.ProtocolAnthropicMessages, appcfg.ProtocolOpenAIChat, appcfg.ProtocolOpenAIResponses)
	qs.setCodexBaseURL(pick(appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat, appcfg.ProtocolAnthropicMessages))
	qs.GeminiBaseURL = pick(appcfg.ProtocolGemini, appcfg.ProtocolOpenAIChat, appcfg.ProtocolAnthropicMessages)

	meta := m.quickstartTargetMetaByID(qs.TargetID)
	switch qs.TargetID {
	case "claude", "claude_desktop", "vscode_claude", "claurst", "claw_code", "universal":
		qs.BaseURL = qs.ClaudeBaseURL
	case "codex", "codex_desktop", "every_code":
		qs.BaseURL = qs.CodexBaseURL
	case "gemini", "antigravity", "antigravity_cli":
		qs.BaseURL = qs.GeminiBaseURL
	case "grokbuild":
		qs.BaseURL = pick(appcfg.ProtocolGrokResponses, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat)
	default:
		if meta.Protocol == appcfg.ProtocolAnthropicMessages {
			qs.BaseURL = qs.ClaudeBaseURL
		} else {
			qs.BaseURL = pick(appcfg.ProtocolOpenAIChat, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolAnthropicMessages)
		}
	}
	qs.LastBaseURL = strings.TrimSpace(qs.BaseURL)
	qs.SelectedLineURL = qs.BaseURL
}

func (m *Module) quickstartFilteredRelays() []relaydir.RelayEntry {
	if m.relayDir == nil {
		return nil
	}
	preferCN := i18n.PreferChineseRegion(m.effectiveLocale())
	key := quickstartRelayFilterCacheKey{
		relayDirPtr: m.relayDir,
		relayRev:    m.relayDir.Revision(),
		targetID:    m.state.TargetID,
		tierFilter:  m.state.RelayTierFilter,
		search:      m.state.RelaySearch,
		preferCN:    preferCN,
	}
	if m.state.relayFilterCacheValid && m.state.relayFilterCacheKey == key {
		return m.state.relayFilterCache
	}

	var proto appcfg.Protocol
	switch m.state.TargetID {
	case "claude", "claude_desktop", "vscode_claude", "claurst", "claw_code":
		proto = appcfg.ProtocolAnthropicMessages
	case "codex", "codex_desktop", "every_code":
		proto = appcfg.ProtocolOpenAIResponses
	case "gemini", "antigravity", "antigravity_cli":
		proto = appcfg.ProtocolGemini
	case "grokbuild":
		proto = appcfg.ProtocolGrokResponses
	}
	var tier relaydir.Tier
	onlyTemplates := false
	switch m.state.RelayTierFilter {
	case "self_hosted":
		onlyTemplates = true
	case "":
		tier = ""
	default:
		tier = relaydir.Tier(m.state.RelayTierFilter)
	}
	list := m.relayDir.List(relaydir.FilterOptions{
		Tier:         tier,
		Protocol:     proto,
		Query:        m.state.RelaySearch,
		PreferCN:     preferCN,
		TemplatesTop: onlyTemplates,
	})
	result := list
	if onlyTemplates {
		var filtered []relaydir.RelayEntry
		for _, e := range list {
			if e.IsTemplate {
				filtered = append(filtered, e)
			}
		}
		result = filtered
	}
	m.state.relayFilterCacheValid = true
	m.state.relayFilterCacheKey = key
	m.state.relayFilterCache = result
	return result
}

func (m *Module) runQuickstartDoctorAsync(probeNetwork bool) {
	env := m.quickstartActiveEnv()
	targetID := m.state.TargetID
	m.state.DoctorSeq++
	seq := m.state.DoctorSeq
	m.state.DoctorBusy = true
	m.state.DoctorNote = ""

	if m.isDemo() {
		m.state.DoctorBusy = false
		m.state.DoctorScanned = true
		return
	}

	ignoredVars := append([]string(nil), m.cfg().IgnoredDoctorEnvVars...)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		defer cancel()
		dr := runQuickstartDoctor(ctx, targetID, env, probeNetwork, ignoredVars)
		m.updateUI(func() {
			// 仅当序号、目标客户端与运行环境三者均未变更时才提交，彻底防止旧目标体检覆盖新目标
			if m.state.DoctorSeq != seq || m.state.TargetID != targetID || m.quickstartActiveEnv().ID != env.ID {
				return
			}
			m.state.Doctor = dr
			m.syncSelectedConflictsFromDoctor()
			m.state.DoctorBusy = false
			m.state.DoctorScanned = true
			m.state.InstallCheckedAt = time.Now()
			m.refreshQuickstartLookPathAsync()
			if probeNetwork && !m.state.MirrorTouched {
				m.state.PreferChinaMirror = dr.RecommendChinaMirror
			}
		})
	}()
}

func quickstartConflictKey(c envConflictItem) string {
	return string(c.Scope) + ":" + strings.ToUpper(strings.TrimSpace(c.Name))
}

func (m *Module) syncSelectedConflictsFromDoctor() {
	qs := &m.state
	prev := qs.SelectedConflictKeys
	next := make(map[string]bool, len(qs.Doctor.Conflicts))
	for _, c := range qs.Doctor.Conflicts {
		k := quickstartConflictKey(c)
		if prev != nil {
			if chosen, exists := prev[k]; exists {
				next[k] = chosen
				continue
			}
		}
		// 认证/路由覆盖变量默认勾选清理；个人偏好类变量默认保留不勾选
		next[k] = !c.IsPreference
	}
	qs.SelectedConflictKeys = next
}

func (m *Module) isQuickstartConflictSelected(c envConflictItem) bool {
	if m.state.SelectedConflictKeys == nil {
		return !c.IsPreference
	}
	v, ok := m.state.SelectedConflictKeys[quickstartConflictKey(c)]
	if !ok {
		return !c.IsPreference
	}
	return v
}

func (m *Module) toggleQuickstartConflict(c envConflictItem) {
	if m.state.SelectedConflictKeys == nil {
		m.syncSelectedConflictsFromDoctor()
	}
	k := quickstartConflictKey(c)
	m.state.SelectedConflictKeys[k] = !m.isQuickstartConflictSelected(c)
}

func (m *Module) setAllQuickstartConflictsSelected(selected bool) {
	if m.state.SelectedConflictKeys == nil {
		m.state.SelectedConflictKeys = map[string]bool{}
	}
	for _, c := range m.state.Doctor.Conflicts {
		m.state.SelectedConflictKeys[quickstartConflictKey(c)] = selected
	}
}

func (m *Module) selectedQuickstartConflicts() []envConflictItem {
	var out []envConflictItem
	for _, c := range m.state.Doctor.Conflicts {
		if m.isQuickstartConflictSelected(c) {
			out = append(out, c)
		}
	}
	return out
}

func (m *Module) ignoreQuickstartEnvVar(name string) {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if upper == "" {
		return
	}
	for _, existing := range m.cfg().IgnoredDoctorEnvVars {
		if strings.EqualFold(strings.TrimSpace(existing), upper) {
			return
		}
	}
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			cfg.IgnoredDoctorEnvVars = append(cfg.IgnoredDoctorEnvVars, upper)
		})
		m.host.SaveConfigAsync()
	}
	m.reapplyIgnoredConflictsLocally()
	m.toast(i18n.T("t_quickstart_conflict_ignored_toast"), upper, "info")
}

func (m *Module) unignoreQuickstartEnvVar(name string) {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if upper == "" {
		return
	}
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			next := make([]string, 0, len(cfg.IgnoredDoctorEnvVars))
			for _, existing := range cfg.IgnoredDoctorEnvVars {
				if !strings.EqualFold(strings.TrimSpace(existing), upper) {
					next = append(next, existing)
				}
			}
			cfg.IgnoredDoctorEnvVars = next
		})
		m.host.SaveConfigAsync()
	}
	m.reapplyIgnoredConflictsLocally()
	if !m.isDemo() {
		m.runQuickstartDoctorAsync(false)
	}
}

func (m *Module) reapplyIgnoredConflictsLocally() {
	all := make([]envConflictItem, 0, len(m.state.Doctor.Conflicts)+len(m.state.Doctor.IgnoredConflicts))
	all = append(all, m.state.Doctor.Conflicts...)
	all = append(all, m.state.Doctor.IgnoredConflicts...)
	active, ignored := filterIgnoredEnvConflicts(all, m.cfg().IgnoredDoctorEnvVars)
	m.state.Doctor.Conflicts = active
	m.state.Doctor.IgnoredConflicts = ignored
	m.syncSelectedConflictsFromDoctor()
}

func (m *Module) cleanSelectedQuickstartConflictsAsync() {
	selected := m.selectedQuickstartConflicts()
	if len(selected) == 0 {
		m.toast(i18n.T("t_quickstart_conflicts_none_selected"), "", "info")
		return
	}
	m.applyQuickstartDoctorFixAsync(doctorCheckItem{
		ID:      "env_conflicts",
		Title:   i18n.T("t_doctor_env_conflicts_title"),
		FixKind: fixCleanEnvConflicts,
	})
}

func (m *Module) applyQuickstartDoctorFixAsync(chk doctorCheckItem) {
	if m.state.DoctorFixing {
		return
	}
	if chk.FixKind == fixRunCommand && strings.TrimSpace(chk.FixArg) != "" {
		m.runQuickstartTerminalCommand(chk.Title, chk.FixArg)
		return
	}
	conflicts := m.selectedQuickstartConflicts()
	if chk.FixKind == fixCleanEnvConflicts && len(conflicts) == 0 {
		m.toast(i18n.T("t_quickstart_conflicts_none_selected"), "", "info")
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), chk.Title, "info")
		return
	}
	m.state.DoctorFixing = true
	env := m.quickstartActiveEnv()
	snapDir := m.snapDir()
	dataDir := m.dataDir()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var err error
		var msg string
		var savedRec *appcfg.ChangeRecord
		switch chk.FixKind {
		case fixPSExecutionPolicy:
			var rbEntry appcfg.RollbackFileEntry
			rbEntry, err = fixDoctorPSExecutionPolicyWithBackup(ctx, snapDir)
			msg = i18n.T("t_quickstart_fix_ps_done")
			if rbEntry.SnapshotPath != "" {
				rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
					Category:    "env",
					Action:      i18n.T("t_doctor_ps_policy_title"),
					ActionCode:  "ps_exec_policy",
					AgentID:     "windows_env",
					AgentName:   i18n.T("t_doctor_ps_policy_title"),
					EnvID:       env.ID,
					EnvLabel:    env.Label,
					TargetPath:  rbEntry.TargetPath,
					Summary:     i18n.T("t_quickstart_fix_ps_done"),
					Files:       []appcfg.RollbackFileEntry{rbEntry},
					CanRollback: true,
				})
				savedRec = &rec
			}
		case fixCleanEnvConflicts:
			var res doctorEnvMutationResult
			res, err = cleanDoctorAgentEnvConflicts(conflicts, snapDir)
			if err == nil && res.Changed {
				msg = i18n.T("t_quickstart_fix_env_done")
				if res.BackupPath != "" {
					rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
						Category:    "env",
						Action:      i18n.T("t_doctor_env_conflicts_title"),
						ActionCode:  "env_clean",
						AgentID:     "windows_env",
						AgentName:   i18n.T("t_doctor_env_conflicts_title"),
						EnvID:       env.ID,
						EnvLabel:    env.Label,
						TargetPath:  res.TargetPath,
						Summary:     res.Summary,
						Files:       []appcfg.RollbackFileEntry{{TargetPath: res.TargetPath, SnapshotPath: res.BackupPath, ExistedBefore: true, Kind: doctorEnvSnapshotKind}},
						CanRollback: true,
					})
					savedRec = &rec
				}
			}
		case fixSetGitBashPath:
			var res doctorEnvMutationResult
			res, err = setDoctorUserEnvVarWithBackup("CLAUDE_CODE_GIT_BASH_PATH", chk.FixArg, snapDir)
			msg = i18n.T("t_quickstart_fix_git_bash_done")
			if err == nil && res.Changed && res.BackupPath != "" {
				rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
					Category:    "env",
					Action:      i18n.T("t_doctor_fix_git_bash_btn"),
					ActionCode:  "env_set",
					AgentID:     "windows_env",
					AgentName:   i18n.T("t_doctor_git_title"),
					EnvID:       env.ID,
					EnvLabel:    env.Label,
					TargetPath:  res.TargetPath,
					Summary:     res.Summary,
					Files:       []appcfg.RollbackFileEntry{{TargetPath: res.TargetPath, SnapshotPath: res.BackupPath, ExistedBefore: true, Kind: doctorEnvSnapshotKind}},
					CanRollback: true,
				})
				savedRec = &rec
			}
		case fixAppendUserPath:
			var res doctorPathUpdateResult
			res, err = appendDoctorUserPathWithBackup(chk.FixArg, snapDir)
			msg = i18n.T("t_quickstart_fix_path_done")
			if err == nil && res.Changed && res.BackupPath != "" {
				rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
					Category:     "env",
					Action:       i18n.T("t_doctor_fix_append_path_btn"),
					ActionCode:   "path_append",
					AgentID:      "windows_env",
					AgentName:    i18n.T("t_doctor_path_title"),
					EnvID:        env.ID,
					EnvLabel:     env.Label,
					TargetPath:   `HKCU\Environment\Path`,
					SnapshotPath: res.BackupPath,
					Summary:      i18n.Tf("t_env_changelog_path_summary", i18n.Args{"label": chk.Title, "dir": res.Dir}),
				})
				savedRec = &rec
			}
		case fixSwitchNpmMirror:
			err = setDoctorNpmRegistry(ctx, env, chk.FixArg)
			msg = i18n.T("t_quickstart_fix_mirror_done")
		}
		m.updateUI(func() {
			m.state.DoctorFixing = false
			if savedRec != nil && m.host != nil {
				m.host.RecordChange(*savedRec)
			}
			if err != nil {
				m.toast(i18n.T("t_quickstart_fix_failed"), i18n.FormatError(err), "error")
				return
			}
			if msg == "" {
				msg = chk.Title
			}
			m.toast(i18n.T("t_quickstart_fix_ok"), msg, "success")
			m.runQuickstartDoctorAsync(false)
		})
	}()
}

func (m *Module) fixAllSafeQuickstartIssuesAsync() {
	if m.state.DoctorFixing {
		return
	}
	var safeChecks []doctorCheckItem
	for _, chk := range m.state.Doctor.Checks {
		if chk.SafeAutoFix && chk.FixKind != fixNone && chk.FixKind != fixRunCommand {
			safeChecks = append(safeChecks, chk)
		}
	}
	if len(safeChecks) == 0 {
		m.toast(i18n.T("t_quickstart_fix_all_none"), "", "info")
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_quickstart_fix_ok"), "info")
		return
	}
	m.state.DoctorFixing = true
	env := m.quickstartActiveEnv()
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	var userConflicts []envConflictItem
	for _, c := range m.selectedQuickstartConflicts() {
		if !c.RequiresUAC && !c.IsPreference {
			userConflicts = append(userConflicts, c)
		}
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		fixed := 0
		var lastErr error
		var savedRecs []appcfg.ChangeRecord
		for _, chk := range safeChecks {
			var err error
			switch chk.FixKind {
			case fixPSExecutionPolicy:
				var rbEntry appcfg.RollbackFileEntry
				rbEntry, err = fixDoctorPSExecutionPolicyWithBackup(ctx, snapDir)
				if rbEntry.SnapshotPath != "" {
					rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
						Category:    "env",
						Action:      i18n.T("t_doctor_ps_policy_title"),
						ActionCode:  "ps_exec_policy",
						AgentID:     "windows_env",
						AgentName:   i18n.T("t_doctor_ps_policy_title"),
						EnvID:       env.ID,
						EnvLabel:    env.Label,
						TargetPath:  rbEntry.TargetPath,
						Summary:     i18n.T("t_quickstart_fix_ps_done"),
						Files:       []appcfg.RollbackFileEntry{rbEntry},
						CanRollback: true,
					})
					savedRecs = append(savedRecs, rec)
				}
			case fixCleanEnvConflicts:
				if len(userConflicts) > 0 {
					var res doctorEnvMutationResult
					res, err = cleanDoctorAgentEnvConflicts(userConflicts, snapDir)
					if err == nil && res.Changed && res.BackupPath != "" {
						rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
							Category:    "env",
							Action:      i18n.T("t_doctor_env_conflicts_title"),
							ActionCode:  "env_clean",
							AgentID:     "windows_env",
							AgentName:   i18n.T("t_doctor_env_conflicts_title"),
							EnvID:       env.ID,
							EnvLabel:    env.Label,
							TargetPath:  res.TargetPath,
							Summary:     res.Summary,
							Files:       []appcfg.RollbackFileEntry{{TargetPath: res.TargetPath, SnapshotPath: res.BackupPath, ExistedBefore: true, Kind: doctorEnvSnapshotKind}},
							CanRollback: true,
						})
						savedRecs = append(savedRecs, rec)
					}
				}
			case fixSetGitBashPath:
				var res doctorEnvMutationResult
				res, err = setDoctorUserEnvVarWithBackup("CLAUDE_CODE_GIT_BASH_PATH", chk.FixArg, snapDir)
				if err == nil && res.Changed && res.BackupPath != "" {
					rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
						Category:    "env",
						Action:      i18n.T("t_doctor_fix_git_bash_btn"),
						ActionCode:  "env_set",
						AgentID:     "windows_env",
						AgentName:   i18n.T("t_doctor_git_title"),
						EnvID:       env.ID,
						EnvLabel:    env.Label,
						TargetPath:  res.TargetPath,
						Summary:     res.Summary,
						Files:       []appcfg.RollbackFileEntry{{TargetPath: res.TargetPath, SnapshotPath: res.BackupPath, ExistedBefore: true, Kind: doctorEnvSnapshotKind}},
						CanRollback: true,
					})
					savedRecs = append(savedRecs, rec)
				}
			case fixAppendUserPath:
				var res doctorPathUpdateResult
				res, err = appendDoctorUserPathWithBackup(chk.FixArg, snapDir)
				if err == nil && res.Changed && res.BackupPath != "" {
					rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
						Category:     "env",
						Action:       i18n.T("t_doctor_fix_append_path_btn"),
						ActionCode:   "path_append",
						AgentID:      "windows_env",
						AgentName:    i18n.T("t_doctor_path_title"),
						EnvID:        env.ID,
						EnvLabel:     env.Label,
						TargetPath:   `HKCU\Environment\Path`,
						SnapshotPath: res.BackupPath,
						Summary:      i18n.Tf("t_env_changelog_path_summary", i18n.Args{"label": chk.Title, "dir": res.Dir}),
					})
					savedRecs = append(savedRecs, rec)
				}
			case fixSwitchNpmMirror:
				err = setDoctorNpmRegistry(ctx, env, chk.FixArg)
			}
			if err != nil {
				lastErr = err
			} else {
				fixed++
			}
		}
		m.updateUI(func() {
			m.state.DoctorFixing = false
			if m.host != nil {
				for _, rec := range savedRecs {
					m.host.RecordChange(rec)
				}
			}
			if lastErr != nil {
				m.toast(i18n.T("t_quickstart_fix_failed"), i18n.FormatError(lastErr), "warning")
			} else {
				m.toast(i18n.T("t_quickstart_fix_ok"), i18n.Tf("t_quickstart_fix_all_done", i18n.Args{"count": fixed}), "success")
			}
			m.runQuickstartDoctorAsync(false)
		})
	}()
}

func (m *Module) runQuickstartTerminalCommand(title, cmd string) {
	m.runQuickstartTerminalCommandWithEnv(title, cmd, nil)
}

func (m *Module) runQuickstartTerminalCommandWithEnv(title, cmd string, extraEnv map[string]string) {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return
	}
	env := m.quickstartActiveEnv()
	var termPort host.TerminalPort
	if m.host != nil {
		termPort = m.host.Terminal()
	}
	if m.isDemo() || termPort == nil {
		m.copyTextToClipboard(title, trimmed)
		return
	}
	workDir := strings.TrimSpace(m.state.LaunchWorkDir)
	if workDir == "" {
		workDir = env.HomeDir
	}
	if err := termPort.Open(host.TerminalLaunchRequest{
		Title:    title,
		WorkDir:  workDir,
		Command:  trimmed,
		Env:      env,
		ExtraEnv: extraEnv,
	}); err != nil {
		m.toast(i18n.T("t_quickstart_launch_failed"), i18n.FormatError(err), "error")
	}
}

func findQuickstartAgent(agents []registry.DiscoveredAgent, envID, agentID string) (registry.DiscoveredAgent, bool) {
	agentID = registry.QuickstartAgentID(agentID)
	for _, ag := range agents {
		if ag.Env.ID == envID && strings.EqualFold(ag.Spec.ID, agentID) {
			return ag, true
		}
	}
	return registry.DiscoveredAgent{}, false
}

func (m *Module) quickstartTargetInstallStatus() (installed bool, version, location string) {
	qs := &m.state
	env := m.quickstartActiveEnv()
	target := qs.TargetID

	lookupID := target
	switch target {
	case "vscode_claude":
		lookupID = "claude"
	}
	isDedicatedDesktop := target == "codex_desktop" || target == "claude_desktop"

	if agentPort, ok := m.agentRuntime(); ok {
		agents := agentPort.Agents()
		versions := agentPort.AgentVersions()
		if target == "universal" {
			var found []string
			for _, sub := range []string{"claude", "codex", "gemini"} {
				for _, ag := range agents {
					if ag.Env.ID == env.ID && strings.EqualFold(ag.Spec.ID, sub) && (ag.HasCLI || ag.Installed) {
						v := ""
						if vi, exists := versions[ag.Key]; exists && vi.InstalledVersion != "" {
							v = vi.InstalledVersion
						}
						if v != "" {
							found = append(found, sub+" "+v)
						} else {
							found = append(found, sub)
						}
						break
					}
				}
			}
			if len(found) > 0 {
				return len(found) == 3, strings.Join(found, " / "), ""
			}
		}
		if ag, found := findQuickstartAgent(agents, env.ID, lookupID); found {
			if isDedicatedDesktop {
				if ag.HasDesktopApp {
					ver := ag.AppVersion
					if ver == "" {
						if vi, exists := versions[ag.Key]; exists {
							ver = vi.InstalledVersion
						}
					}
					return true, ver, ag.AppExePath
				}
			} else if ag.HasCLI || ag.HasDesktopApp || ag.Installed {
				installed = true
				location = ag.CLIPath
				if location == "" {
					location = ag.AppExePath
				}
				if vi, exists := versions[ag.Key]; exists && vi.InstalledVersion != "" {
					version = vi.InstalledVersion
				} else if ag.AppVersion != "" {
					version = ag.AppVersion
				}
			}
		}
	}

	// 桌面端客户端绝不回退为 CLI 安装检测，避免只有 codex CLI 时误报 Codex Desktop 已安装
	if isDedicatedDesktop {
		return false, "", ""
	}
	if !installed && env.Kind != envscan.KindWSL {
		meta := m.quickstartTargetMetaByID(target)
		if cmdName := strings.Fields(meta.CLICommand); len(cmdName) > 0 {
			key := quickstartLookPathCacheKey{
				targetID:  target,
				envID:     env.ID,
				cmd:       cmdName[0],
				checkedAt: qs.InstallCheckedAt.UnixNano(),
			}
			if qs.lookPathCacheValid && qs.lookPathCacheKey == key {
				if qs.lookPathCacheFound && qs.lookPathCachePath != "" {
					return true, "", qs.lookPathCachePath
				}
				return false, "", ""
			}
			if !m.isDemo() && (!qs.lookPathProbeInFlight || qs.lookPathProbeKey != key) {
				m.probeQuickstartLookPathAsync(key)
			}
		}
	}
	return installed, version, location
}

func (m *Module) recheckQuickstartInstallAsync() {
	m.state.InstallCheckedAt = time.Now()
	m.state.lookPathCacheValid = false
	m.refreshQuickstartLookPathAsync()
	m.runQuickstartDoctorAsync(false)
	if agentPort, ok := m.agentRuntime(); ok {
		agentPort.RefreshAgents()
	} else if m.host != nil {
		m.host.RefreshAll()
	}
}

func (m *Module) refreshQuickstartLookPathAsync() {
	if m.isDemo() {
		return
	}
	qs := &m.state
	env := m.quickstartActiveEnv()
	target := qs.TargetID
	if target == "codex_desktop" || target == "claude_desktop" || env.Kind == envscan.KindWSL {
		return
	}
	meta := m.quickstartTargetMetaByID(target)
	cmdName := strings.Fields(meta.CLICommand)
	if len(cmdName) == 0 {
		return
	}
	key := quickstartLookPathCacheKey{
		targetID:  target,
		envID:     env.ID,
		cmd:       cmdName[0],
		checkedAt: qs.InstallCheckedAt.UnixNano(),
	}
	if qs.lookPathCacheValid && qs.lookPathCacheKey == key {
		return
	}
	if qs.lookPathProbeInFlight && qs.lookPathProbeKey == key {
		return
	}
	m.probeQuickstartLookPathAsync(key)
}

func (m *Module) probeQuickstartLookPathAsync(key quickstartLookPathCacheKey) {
	qs := &m.state
	qs.lookPathProbeSeq++
	seq := qs.lookPathProbeSeq
	qs.lookPathProbeInFlight = true
	qs.lookPathProbeKey = key
	go func() {
		p, err := exec.LookPath(key.cmd)
		found := err == nil && strings.TrimSpace(p) != ""
		resolved := strings.TrimSpace(p)
		m.updateUI(func() {
			if m.state.lookPathProbeSeq != seq {
				return
			}
			m.state.lookPathProbeInFlight = false
			m.state.lookPathCacheValid = true
			m.state.lookPathCacheKey = key
			m.state.lookPathCacheFound = found
			m.state.lookPathCachePath = resolved
		})
	}()
}

func quickstartTargetProtocol(targetID string) appcfg.Protocol {
	switch strings.ToLower(strings.TrimSpace(targetID)) {
	case "claude", "claude_desktop", "vscode_claude", "mcode", "claurst", "claw_code", "universal":
		return appcfg.ProtocolAnthropicMessages
	case "codex", "codex_desktop", "every_code":
		return appcfg.ProtocolOpenAIResponses
	case "gemini", "antigravity", "antigravity_cli":
		return appcfg.ProtocolGemini
	case "grokbuild":
		return appcfg.ProtocolGrokResponses
	default:
		return appcfg.ProtocolOpenAIChat
	}
}

// buildQuickstartLineProbeCandidates 仅按当前目标协议构造测速候选线路，并自动保留当前路由协议路径（如 /api/common 或 /v1）
func buildQuickstartLineProbeCandidates(entry relaydir.RelayEntry, targetID, currentBaseURL string) []string {
	targetProto := quickstartTargetProtocol(targetID)
	protoEndpoint := strings.TrimSpace(entry.EndpointForProtocol(targetProto))
	if protoEndpoint == "" && targetProto != appcfg.ProtocolOpenAIResponses {
		protoEndpoint = strings.TrimSpace(entry.EndpointForProtocol(appcfg.ProtocolOpenAIChat))
	}
	activeURL := strings.TrimSpace(currentBaseURL)
	routePath := ""
	for _, ref := range []string{activeURL, protoEndpoint} {
		if ref == "" {
			continue
		}
		if u, err := url.Parse(ref); err == nil {
			p := strings.TrimRight(u.Path, "/")
			if p != "" && p != "/" {
				routePath = p
				break
			}
		}
	}

	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		s := strings.TrimRight(strings.TrimSpace(raw), "/")
		if s == "" {
			return
		}
		key := strings.ToLower(s)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, s)
	}

	if activeURL != "" {
		add(formatBaseURLForQuickstartTarget(targetID, activeURL))
	}
	if protoEndpoint != "" {
		add(formatBaseURLForQuickstartTarget(targetID, protoEndpoint))
	}
	for _, cand := range entry.EndpointCandidates {
		c := strings.TrimRight(strings.TrimSpace(cand), "/")
		if c == "" {
			continue
		}
		u, err := url.Parse(c)
		if err != nil || u.Scheme == "" || u.Host == "" {
			continue
		}
		cPath := strings.TrimRight(u.Path, "/")
		if cPath == "" || cPath == "/" {
			u.Path, u.RawPath = routePath, ""
			c = strings.TrimRight(u.String(), "/")
		} else {
			allowedPath := cPath == routePath
			if ep, err := url.Parse(protoEndpoint); err == nil && strings.TrimRight(ep.Path, "/") == cPath {
				allowedPath = true
			}
			if !allowedPath {
				continue
			}
		}
		add(formatBaseURLForQuickstartTarget(targetID, c))
	}
	return out
}

func (m *Module) probeQuickstartRelayLinesAsync() {
	if m.relayDir == nil || m.state.SelectedRelayID == "" {
		return
	}
	entry, ok := m.relayDir.FindByID(m.state.SelectedRelayID)
	if !ok {
		return
	}
	urls := buildQuickstartLineProbeCandidates(entry, m.state.TargetID, m.state.BaseURL)
	if len(urls) == 0 {
		return
	}
	m.state.LineSeq++
	seq := m.state.LineSeq
	relayID := entry.ID
	targetID := m.state.TargetID
	m.state.LineProbing = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		results := relaydir.ProbeEntryLines(ctx, urls, nil)
		m.updateUI(func() {
			if m.state.LineSeq != seq || m.state.SelectedRelayID != relayID || m.state.TargetID != targetID {
				return
			}
			m.state.LineProbing = false
			m.state.LineResults = results
			if len(results) > 0 && results[0].Reachable {
				m.toast(i18n.T("t_quickstart_line_probe_done"), fmt.Sprintf("%s · %dms", results[0].URL, results[0].LatencyMs), "success")
			}
		})
	}()
}

type quickstartProtoFetchTarget struct {
	Proto   appcfg.Protocol
	BaseURL string
}

func (m *Module) quickstartFetchTargets(baseURL string) []quickstartProtoFetchTarget {
	qs := &m.state
	req := m.buildQuickstartApplyRequest()
	if qs.TargetID == "universal" {
		return []quickstartProtoFetchTarget{
			{Proto: appcfg.ProtocolAnthropicMessages, BaseURL: firstNonEmpty(req.ClaudeBaseURL, baseURL)},
			{Proto: appcfg.ProtocolOpenAIResponses, BaseURL: firstNonEmpty(req.CodexBaseURL, formatBaseURLForQuickstartTarget("codex", baseURL))},
			{Proto: appcfg.ProtocolGemini, BaseURL: firstNonEmpty(req.GeminiBaseURL, baseURL)},
		}
	}
	return []quickstartProtoFetchTarget{
		{Proto: registry.QuickstartProtocol(req), BaseURL: baseURL},
	}
}

func (m *Module) fetchQuickstartModelsAndInspectAsync() {
	m.reconcileQuickstartEndpointEdits()
	baseURL := strings.TrimSpace(m.state.BaseURL)
	apiKey := strings.TrimSpace(m.state.APIKey)
	if baseURL == "" {
		m.toast(i18n.T("t_quickstart_err_missing_url"), "", "warning")
		return
	}
	if apiKey == "" {
		m.toast(i18n.T("t_quickstart_err_missing_key"), "", "warning")
		return
	}

	targets := m.quickstartFetchTargets(baseURL)
	mainProto := targets[0].Proto
	// 始终基于当前 BaseURL 核对适配器归属，杜绝把自定义站点 Key 发往旧站点固定余额接口
	adapter := relaydir.AdapterGeneric
	if m.relayDir != nil {
		if matched, ok := m.relayDir.MatchByBaseURL(baseURL); ok {
			adapter = matched.Adapter
		}
	}

	if m.isDemo() {
		m.state.FetchErr = ""
		m.state.FetchErrByProto = map[appcfg.Protocol]string{}
		if m.state.TargetID == "universal" {
			claudeRes := &modelfetch.FetchResult{
				Models:         []modelfetch.ModelInfo{{ID: "claude-opus-4-6", OwnedBy: "anthropic"}, {ID: "claude-sonnet-4-5-20250929", OwnedBy: "anthropic"}, {ID: "claude-haiku-4-5-20251001", OwnedBy: "anthropic"}},
				LatencyMs:      136,
				UsedURL:        targets[0].BaseURL,
				ProtocolScoped: true,
			}
			codexRes := &modelfetch.FetchResult{
				Models:         []modelfetch.ModelInfo{{ID: "gpt-5.4", OwnedBy: "openai"}, {ID: "gpt-5.3-codex", OwnedBy: "openai"}, {ID: "gpt-5.1-codex-mini", OwnedBy: "openai"}},
				LatencyMs:      142,
				UsedURL:        targets[1].BaseURL,
				ProtocolScoped: true,
			}
			geminiRes := &modelfetch.FetchResult{
				Models:         []modelfetch.ModelInfo{{ID: "gemini-2.5-pro", OwnedBy: "google"}, {ID: "gemini-2.5-flash", OwnedBy: "google"}},
				LatencyMs:      148,
				UsedURL:        targets[2].BaseURL,
				ProtocolScoped: true,
			}
			m.state.FetchResultsByProto = map[appcfg.Protocol]*modelfetch.FetchResult{
				appcfg.ProtocolAnthropicMessages: claudeRes,
				appcfg.ProtocolOpenAIResponses:   codexRes,
				appcfg.ProtocolGemini:            geminiRes,
			}
			m.state.FetchResult = claudeRes
			m.toast(i18n.T("t_quickstart_models_fetched_title"), i18n.Tf("t_quickstart_models_fetched_desc", i18n.Args{"count": 8}), "success")
			return
		}
		demoRes := &modelfetch.FetchResult{
			Models:    []modelfetch.ModelInfo{{ID: "claude-opus-4-6"}, {ID: "claude-sonnet-4-5-20250929"}, {ID: "claude-haiku-4-5-20251001"}, {ID: "gpt-5.4"}, {ID: "gemini-2.5-pro"}},
			LatencyMs: 142,
			UsedURL:   baseURL,
		}
		m.state.FetchResult = demoRes
		m.state.FetchResultsByProto = map[appcfg.Protocol]*modelfetch.FetchResult{mainProto: demoRes}
		m.toast(i18n.T("t_quickstart_models_fetched_title"), i18n.Tf("t_quickstart_models_fetched_desc", i18n.Args{"count": 5}), "success")
		return
	}

	m.state.FetchSeq++
	seq := m.state.FetchSeq
	targetID := m.state.TargetID
	includeNonChat := m.state.IncludeNonChat
	// 记录刷新发起时刻的各模型修订号与快照，避免迟到回调覆盖用户在刷新期间主动确认或编辑的模型
	snapModelRev := m.state.ModelUserRev
	snapFastRev := m.state.FastModelUserRev
	snapCodexRev := m.state.CodexModelUserRev
	snapGeminiRev := m.state.GeminiModelUserRev
	snapModel := strings.TrimSpace(m.state.Model)
	snapFast := strings.TrimSpace(m.state.FastModel)
	snapCodex := strings.TrimSpace(m.state.CodexModel)
	snapGemini := strings.TrimSpace(m.state.GeminiModel)

	m.state.FetchingModels = true
	m.state.FetchErr = ""
	probeCodex := targetID == "codex" || targetID == "codex_desktop" || targetID == "universal"
	var codexVersion string
	if probeCodex {
		if port, ok := m.agentRuntime(); ok {
			id := targetID
			if id == "universal" {
				id = "codex"
			}
			if ag, found := findQuickstartAgent(port.Agents(), m.quickstartActiveEnv().ID, id); found {
				codexVersion = port.AgentVersions()[ag.Key].InstalledVersion
			}
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		type protoOutcome struct {
			proto appcfg.Protocol
			res   modelfetch.FetchResult
			err   error
		}
		outcomes := make([]protoOutcome, len(targets))
		var (
			wg      sync.WaitGroup
			inspect modelfetch.KeyInspectResult
		)
		for idx, tgt := range targets {
			iCopy, tCopy := idx, tgt
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := modelfetch.FetchModels(ctx, modelfetch.FetchRequest{
					ProbeCodex:     probeCodex,
					CodexVersion:   codexVersion,
					Protocol:       tCopy.Proto,
					BaseURL:        tCopy.BaseURL,
					APIKey:         apiKey,
					IncludeNonChat: includeNonChat,
					Timeout:        12 * time.Second,
				})
				outcomes[iCopy] = protoOutcome{proto: tCopy.Proto, res: res, err: err}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			inspect = modelfetch.InspectKey(ctx, baseURL, apiKey, adapter, nil)
		}()
		wg.Wait()

		m.updateUI(func() {
			if m.state.FetchSeq != seq ||
				strings.TrimSpace(m.state.BaseURL) != baseURL ||
				strings.TrimSpace(m.state.APIKey) != apiKey ||
				m.state.TargetID != targetID {
				return
			}
			m.state.FetchingModels = false
			m.state.ModelsExpanded = false

			byProto := make(map[appcfg.Protocol]*modelfetch.FetchResult, len(outcomes))
			errByProto := make(map[appcfg.Protocol]string, len(outcomes))
			uniqueModels := make(map[string]struct{})
			anySuccess := false
			var firstErr string
			for _, oc := range outcomes {
				frCopy := oc.res
				if oc.err != nil {
					errStr := oc.err.Error()
					errByProto[oc.proto] = errStr
					if firstErr == "" {
						firstErr = errStr
					}
					// 拉取失败且无任何模型时，不写入空目录结果以免误判为成功的空目录
					if len(frCopy.Models) > 0 {
						byProto[oc.proto] = &frCopy
						anySuccess = true
					}
				} else {
					byProto[oc.proto] = &frCopy
					anySuccess = true
				}
				for _, modInfo := range frCopy.Models {
					uniqueModels[modInfo.ID] = struct{}{}
				}
			}
			m.state.FetchResultsByProto = byProto
			m.state.FetchErrByProto = errByProto
			m.state.FetchResult = byProto[mainProto]
			if mainErr := errByProto[mainProto]; mainErr != "" {
				m.state.FetchErr = mainErr
			} else if !anySuccess {
				m.state.FetchErr = firstErr
			} else {
				m.state.FetchErr = ""
			}

			if inspect.Balance.Supported || len(inspect.Groups) > 0 || quickstartInspectHasAccRoute(&inspect) {
				ir := inspect
				m.state.InspectResult = &ir
			} else {
				m.state.InspectResult = nil
			}

			// 仅当用户在刷新期间未手动选择/编辑某模型字段时，才自动填充推荐模型
			m.reconcileQuickstartModelEdits(true)
			if mainRes := byProto[mainProto]; mainRes != nil && len(mainRes.Models) > 0 {
				primary, fast := modelfetch.RecommendModels(mainRes.Models, mainProto)
				if m.state.ModelUserRev == snapModelRev && strings.TrimSpace(m.state.Model) == snapModel {
					if primary != "" {
						m.state.Model = primary
					} else {
						m.state.Model = mainRes.Models[0].ID
					}
				}
				if fast != "" &&
					(m.state.TargetID == "claude" || m.state.TargetID == "vscode_claude" || m.state.TargetID == "crush" || m.state.TargetID == "kilocode" || m.state.TargetID == "kilo_cli" || m.state.TargetID == "universal") &&
					m.state.FastModelUserRev == snapFastRev && strings.TrimSpace(m.state.FastModel) == snapFast {
					m.state.FastModel = fast
				}
			}
			if targetID == "universal" {
				if codexRes := byProto[appcfg.ProtocolOpenAIResponses]; codexRes != nil && len(codexRes.Models) > 0 &&
					m.state.CodexModelUserRev == snapCodexRev && strings.TrimSpace(m.state.CodexModel) == snapCodex {
					primary, _ := modelfetch.RecommendModels(codexRes.Models, appcfg.ProtocolOpenAIResponses)
					if primary != "" {
						m.state.CodexModel = primary
					} else {
						m.state.CodexModel = codexRes.Models[0].ID
					}
				}
				if geminiRes := byProto[appcfg.ProtocolGemini]; geminiRes != nil && len(geminiRes.Models) > 0 &&
					m.state.GeminiModelUserRev == snapGeminiRev && strings.TrimSpace(m.state.GeminiModel) == snapGemini {
					primary, _ := modelfetch.RecommendModels(geminiRes.Models, appcfg.ProtocolGemini)
					if primary != "" {
						m.state.GeminiModel = primary
					} else {
						m.state.GeminiModel = geminiRes.Models[0].ID
					}
				}
			}

			m.reconcileQuickstartModelEdits(false)
			if !anySuccess && len(uniqueModels) == 0 && firstErr != "" {
				m.toast(i18n.T("t_quickstart_models_fetch_failed"), firstErr, "warning")
			} else {
				m.toast(i18n.T("t_quickstart_models_fetched_title"), i18n.Tf("t_quickstart_models_fetched_desc", i18n.Args{"count": len(uniqueModels)}), "success")
			}
		})
	}()
}

func previewKeyFor(req registry.QuickstartApplyRequest) quickstartPreviewKey {
	return quickstartPreviewKey{req.Env, req.TargetID, req.ProviderName, req.SyncVSCodePlugin}
}
func (m *Module) refreshTargetPreview(req registry.QuickstartApplyRequest) {
	qs := &m.state
	key := previewKeyFor(req)
	if key == qs.previewKey && qs.previewReady && m.hasCurrentQuickstartSaveResult(req) {
		return
	}
	qs.previewKey = key
	qs.previewSeq++
	seq := qs.previewSeq
	qs.previewBusy, qs.previewReady = true, false
	qs.zeroClawAgent, qs.previewErr = "", ""
	qs.preview = registry.QuickstartTargetPreview{}
	if !registry.NeedsQuickstartInspection(req.TargetID) {
		qs.previewBusy = false
		qs.previewReady = true
		qs.preview.Paths = registry.StaticQuickstartPaths(req)
		return
	}
	go func() {
		preview, err := registry.InspectQuickstartTarget(registry.QuickstartApplyRequest{TargetID: key.target, Env: key.env, ProviderName: key.providerName, SyncVSCodePlugin: key.syncVSCode})
		m.updateUI(func() {
			if qs.previewSeq != seq || qs.previewKey != key {
				return
			}
			qs.previewBusy = false
			if err != nil {
				qs.previewErr = i18n.FormatError(err)
				return
			}
			qs.preview = preview
			qs.previewReady = true
			if len(preview.AgentNames) == 1 {
				qs.zeroClawAgent = preview.AgentNames[0]
			}
		})
	}()
}

func (m *Module) buildQuickstartApplyRequest() registry.QuickstartApplyRequest {
	qs := &m.state
	baseURL := formatBaseURLForQuickstartTarget(qs.TargetID, qs.BaseURL)
	var claudeURL, codexURL, geminiURL string
	if qs.TargetID == "universal" {
		claudeURL = strings.TrimSpace(qs.ClaudeBaseURL)
		if claudeURL == "" {
			claudeURL = baseURL
		}
		codexURL = formatBaseURLForQuickstartTarget("codex", strings.TrimSpace(qs.CodexBaseURL))
		if codexURL == "" {
			codexURL = formatBaseURLForQuickstartTarget("codex", baseURL)
		}
		geminiURL = strings.TrimSpace(qs.GeminiBaseURL)
		if geminiURL == "" {
			geminiURL = baseURL
		}
	}
	req := registry.QuickstartApplyRequest{
		TargetID:                 qs.TargetID,
		Env:                      m.quickstartActiveEnv(),
		ProviderID:               qs.SelectedRelayID,
		ProviderName:             qs.SelectedRelayName,
		BaseURL:                  baseURL,
		ClaudeBaseURL:            claudeURL,
		CodexBaseURL:             codexURL,
		GeminiBaseURL:            geminiURL,
		APIKey:                   strings.TrimSpace(qs.APIKey),
		Model:                    strings.TrimSpace(qs.Model),
		FastModel:                strings.TrimSpace(qs.FastModel),
		CodexModel:               strings.TrimSpace(qs.CodexModel),
		GeminiModel:              strings.TrimSpace(qs.GeminiModel),
		ClaudeAuthMode:           qs.ClaudeAuthMode,
		SyncVSCodePlugin:         qs.SyncVSCodePlugin,
		DisableClaude1M:          qs.DisableClaude1M,
		CodexReasoningEffort:     qs.CodexReasoning,
		CodexContextWindow:       qs.CodexContextWindow,
		CodexContextWindowEdited: qs.CodexContextWindowEdited,
		CodexSandboxMode:         qs.CodexSandbox,
		CodexApprovalPolicy:      qs.CodexApproval,
		CodexWindowsSandbox:      qs.CodexWindowsSandbox,
		WireAPI:                  "responses",
	}
	if res := qs.FetchResultsByProto[appcfg.ProtocolOpenAIResponses]; res != nil {
		expected := baseURL
		if qs.TargetID == "universal" {
			expected = codexURL
		}
		if registry.SameModelEndpoint(res.BaseURL, expected) {
			req.CodexCatalogURL = res.CodexCatalogURL
			req.CodexCatalogUnsupported = res.CodexCatalogURL == ""
		}
	}
	if qs.previewReady && qs.previewKey == previewKeyFor(req) {
		if len(qs.preview.Paths) > 0 && registry.NeedsQuickstartInspection(req.TargetID) {
			req.PreviewPath = qs.preview.Paths[0]
		}
		req.ZeroClawAgent = qs.zeroClawAgent
	}
	return req
}

type queuedQuickstartSave struct {
	gen         uint64
	kind        string // "apply" | "restore_claude_desktop_1p"
	req         registry.QuickstartApplyRequest
	reqFP       quickstartDraftFingerprint
	env         envscan.Environment
	snapDir     string
	maxSnaps    int
	dataDir     string
	targetLabel string
	applyFn     func(registry.QuickstartApplyRequest, string, int) (registry.QuickstartApplyResult, error)
}

func (m *Module) bumpSaveGen() uint64 {
	m.state.SaveGen++
	return m.state.SaveGen
}

func (m *Module) enqueueQuickstartSave(job queuedQuickstartSave) {
	m.failedSaveKind = ""
	m.saveMu.Lock()
	n := len(m.pendingSave)
	if n > 0 && job.kind == "apply" && m.pendingSave[n-1].kind == job.kind &&
		m.pendingSave[n-1].req.TargetID == job.req.TargetID &&
		m.pendingSave[n-1].req.Env.ID == job.req.Env.ID &&
		m.pendingSave[n-1].req.Env.HomeDir == job.req.Env.HomeDir {
		m.pendingSave[n-1] = job
	} else {
		m.pendingSave = append(m.pendingSave, job)
	}
	if !m.saveWorkerRunning {
		m.saveWorkerRunning = true
		m.saveDone = make(chan struct{})
		go m.runQuickstartSaveWorker()
	}
	m.saveMu.Unlock()
}

func (m *Module) runQuickstartSaveWorker() {
	for {
		m.saveMu.Lock()
		if len(m.pendingSave) == 0 {
			m.saveWorkerRunning = false
			close(m.saveDone)
			m.saveDone = nil
			m.saveMu.Unlock()
			return
		}
		job := m.pendingSave[0]
		m.pendingSave[0] = queuedQuickstartSave{}
		m.pendingSave = m.pendingSave[1:]
		if len(m.pendingSave) == 0 {
			m.pendingSave = nil
		}
		m.saveCallbacks++
		m.saveMu.Unlock()

		switch job.kind {
		case "apply":
			m.executeQuickstartApplyJob(job)
		case "restore_claude_desktop_1p":
			m.executeRestoreClaudeDesktop1PJob(job)
		}
	}
}

func (m *Module) finishSaveCallback() {
	m.saveMu.Lock()
	m.saveCallbacks--
	m.saveMu.Unlock()
}

func (m *Module) applyQuickstartConfigAsync() {
	if m.state.Saving {
		return
	}
	m.reconcileQuickstartEndpointEdits()
	req := m.buildQuickstartApplyRequest()
	if req.BaseURL == "" {
		m.state.SaveErr = i18n.T("t_quickstart_err_missing_url")
		m.toast(i18n.T("t_quickstart_err_missing_url"), "", "warning")
		m.bumpStep()
		return
	}
	if req.APIKey == "" {
		m.state.SaveErr = i18n.T("t_quickstart_err_missing_key")
		m.toast(i18n.T("t_quickstart_err_missing_key"), "", "warning")
		m.bumpStep()
		return
	}

	reqFP := quickstartDraftFingerprintOf(req)
	saveGen := m.bumpSaveGen()

	if m.isDemo() {
		paths := registry.PreviewQuickstartTargetPaths(req)
		m.state.SaveResult = &registry.QuickstartApplyResult{
			TargetID:     req.TargetID,
			WrittenPaths: paths,
			ReloadHint:   i18n.T("t_quickstart_save_demo_ok"),
		}
		m.state.SavedDraftValid = true
		m.state.SavedDraftGen = saveGen
		m.state.SavedDraftFingerprint = reqFP
		m.state.SaveErr = ""
		m.toast(i18n.T("t_quickstart_save_ok_title"), i18n.T("t_quickstart_save_demo_ok"), "success")
		m.bumpStep()
		return
	}

	m.state.Saving = true
	m.state.SavingGen = saveGen
	m.state.SaveErr = ""
	m.bumpStep()
	applyFn := m.applyConfigFn
	if applyFn == nil {
		applyFn = registry.ApplyQuickstartConfig
	}

	m.enqueueQuickstartSave(queuedQuickstartSave{
		gen:         saveGen,
		kind:        "apply",
		req:         req,
		reqFP:       reqFP,
		snapDir:     m.snapDir(),
		maxSnaps:    m.cfg().EffectiveMaxSnapshots(),
		dataDir:     m.dataDir(),
		targetLabel: i18n.T(m.quickstartTargetMetaByID(req.TargetID).TitleKey),
		applyFn:     applyFn,
	})
}

func (m *Module) executeQuickstartApplyJob(job queuedQuickstartSave) {
	req := job.req
	saveGen := job.gen
	reqFP := job.reqFP
	res, err := job.applyFn(req, job.snapDir, job.maxSnaps)
	var savedRec *appcfg.ChangeRecord
	var reloadPlan *registry.ClientReloadPlan
	if err == nil && (m.host == nil || !m.host.DisableDesktop()) {
		reloadAgentID := firstNonEmpty(res.TargetID, req.TargetID)
		pl := registry.EvaluateClientReload(registry.ClientReloadRequest{
			AgentID:          reloadAgentID,
			AgentName:        job.targetLabel,
			Env:              req.Env,
			ChangeKind:       registry.ChangeKindConfig,
			ChangedAt:        time.Now(),
			WrittenPaths:     res.WrittenPaths,
			ConfigRemovedEnv: res.ClaudeRemovedEnv,
			SyncVSCodePlugin: req.SyncVSCodePlugin,
		})
		reloadPlan = &pl
	}
	if len(res.WrittenPaths) > 0 {
		summary := i18n.Tf("t_quickstart_changelog_summary", i18n.Args{"target": job.targetLabel, "count": len(res.WrittenPaths)})
		if err != nil {
			summary = i18n.Tf("t_quickstart_recovery_required", i18n.Args{"count": len(res.WrittenPaths)})
		}
		rec, _ := appcfg.AppendChangeLog(job.dataDir, appcfg.ChangeRecord{
			Category:    "config",
			Action:      i18n.T("t_quickstart_changelog_action"),
			ActionCode:  "quickstart_apply",
			AgentID:     req.TargetID,
			AgentName:   job.targetLabel,
			EnvID:       req.Env.ID,
			EnvLabel:    req.Env.Label,
			TargetPath:  res.WrittenPaths[0],
			Summary:     summary,
			Files:       res.RollbackFiles,
			CanRollback: len(res.RollbackFiles) > 0,
		})
		savedRec = &rec
	}
	m.updateUI(func() {
		defer m.finishSaveCallback()
		if m.state.SavingGen == saveGen {
			m.state.Saving = false
			m.state.SavingGen = 0
		}
		if savedRec != nil && m.host != nil {
			m.host.RecordChange(*savedRec)
		}
		if err == nil {
			if agentPort, ok := m.agentRuntime(); ok {
				agentPort.RefreshAgents()
			} else if m.host != nil {
				m.host.RefreshAll()
			}
		}

		// 校验提交代次、草稿指纹与目标环境均未发生变化；过期回调安全忽略，绝不覆写当前视图。
		curReq := m.buildQuickstartApplyRequest()
		if m.state.SaveGen != saveGen || quickstartDraftFingerprintOf(curReq) != reqFP || curReq.Env.ID != req.Env.ID {
			m.bumpStep()
			return
		}

		if err != nil {
			m.failedSaveKind = job.kind
			m.state.SaveResult = nil
			m.state.ReloadPlan = nil
			m.state.SavedDraftValid = false
			m.state.SavedDraftGen = 0
			m.state.SavedDraftFingerprint = quickstartDraftFingerprint{}
			m.state.SaveErr = i18n.FormatError(err)
			m.toast(i18n.T("t_quickstart_save_failed"), m.state.SaveErr, "error")
			m.bumpStep()
			return
		}
		cp := res
		m.state.SaveResult = &cp
		m.state.ReloadPlan = reloadPlan
		m.state.SaveErr = ""
		m.state.SavedDraftValid = true
		m.state.SavedDraftGen = saveGen
		m.state.SavedDraftFingerprint = reqFP
		m.toast(i18n.T("t_quickstart_save_ok_title"), i18n.Tf("t_quickstart_save_ok_desc", i18n.Args{"count": len(res.WrittenPaths)}), "success")
		if reloadPlan != nil {
			if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
				reloadPort.PromptClientReload(*reloadPlan)
			}
		}
		m.bumpStep()
	})
}

func (m *Module) restoreClaudeDesktop1PAsync() {
	if m.state.Saving {
		return
	}
	env := m.quickstartActiveEnv()
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_quickstart_cd_1p_ok"), "info")
		return
	}
	saveGen := m.bumpSaveGen()
	m.state.Saving = true
	m.state.SavingGen = saveGen
	m.bumpStep()
	m.enqueueQuickstartSave(queuedQuickstartSave{
		gen:      saveGen,
		kind:     "restore_claude_desktop_1p",
		env:      env,
		snapDir:  m.snapDir(),
		maxSnaps: m.cfg().EffectiveMaxSnapshots(),
	})
}

func (m *Module) executeRestoreClaudeDesktop1PJob(job queuedQuickstartSave) {
	saveGen := job.gen
	env := job.env
	cdRes, err := registry.RestoreClaudeDesktop1P(env, job.snapDir, job.maxSnaps)
	var reloadPlan *registry.ClientReloadPlan
	if err == nil && (m.host == nil || !m.host.DisableDesktop()) {
		pl := registry.EvaluateClientReload(registry.ClientReloadRequest{
			AgentID:      "claude_desktop",
			AgentName:    "Claude Desktop",
			Env:          env,
			ChangeKind:   registry.ChangeKindConfig,
			ChangedAt:    time.Now(),
			WrittenPaths: cdRes.WrittenPaths,
		})
		reloadPlan = &pl
	}
	m.updateUI(func() {
		defer m.finishSaveCallback()
		if m.state.SavingGen == saveGen {
			m.state.Saving = false
			m.state.SavingGen = 0
		}
		if m.state.SaveGen != saveGen || m.quickstartActiveEnv().ID != env.ID || m.state.TargetID != "claude_desktop" {
			m.bumpStep()
			return
		}
		if err != nil {
			m.failedSaveKind = job.kind
			m.state.SaveErr = i18n.FormatError(err)
			m.toast(i18n.T("t_quickstart_save_failed"), i18n.FormatError(err), "error")
			m.bumpStep()
			return
		}
		m.state.SaveErr = ""
		m.state.ReloadPlan = reloadPlan
		m.toast(i18n.T("t_quickstart_cd_1p_ok"), "", "success")
		if reloadPlan != nil {
			if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
				reloadPort.PromptClientReload(*reloadPlan)
			}
		}
		m.bumpStep()
	})
}

func (m *Module) probeQuickstartConnectionAsync() {
	m.reconcileQuickstartEndpointEdits()
	baseURL := registry.QuickstartProbeBaseURL(m.buildQuickstartApplyRequest())
	apiKey := strings.TrimSpace(m.state.APIKey)
	if baseURL == "" || apiKey == "" {
		m.toast(i18n.T("t_quickstart_err_missing_key"), "", "warning")
		return
	}
	proto := registry.QuickstartProtocol(m.buildQuickstartApplyRequest())
	model := strings.TrimSpace(m.state.Model)
	targetID := m.state.TargetID

	if m.isDemo() {
		m.state.ProbeResult = &modelfetch.ProbeResult{
			OK:         true,
			Category:   modelfetch.ProbeOK,
			StatusCode: 200,
			LatencyMs:  168,
			UsedURL:    baseURL,
			ModelCount: 5,
		}
		m.toast(i18n.T("t_quickstart_probe_ok_title"), "168ms", "success")
		return
	}

	m.state.ProbeSeq++
	seq := m.state.ProbeSeq
	m.state.Probing = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res := modelfetch.ProbeConnection(ctx, modelfetch.FetchRequest{
			Protocol: proto,
			BaseURL:  baseURL,
			APIKey:   apiKey,
			Model:    model,
			Timeout:  12 * time.Second,
		})
		m.updateUI(func() {
			if m.state.ProbeSeq != seq || m.state.TargetID != targetID ||
				strings.TrimSpace(m.state.Model) != model || strings.TrimSpace(m.state.APIKey) != apiKey ||
				registry.QuickstartProbeBaseURL(m.buildQuickstartApplyRequest()) != baseURL {
				if m.state.ProbeSeq == seq {
					m.state.Probing = false
				}
				return
			}
			m.state.Probing = false
			cp := res
			m.state.ProbeResult = &cp
			if res.OK {
				m.toast(i18n.T("t_quickstart_probe_ok_title"), fmt.Sprintf("%dms · HTTP %d", res.LatencyMs, res.StatusCode), "success")
			} else {
				m.toast(i18n.T("t_quickstart_probe_fail_title"), localizeProbeDiagnosis(res), "warning")
			}
		})
	}()
}

func localizeProbeDiagnosis(res modelfetch.ProbeResult) string {
	switch res.Category {
	case modelfetch.ProbeOK:
		return i18n.Tf("t_quickstart_probe_diag_ok", i18n.Args{"ms": res.LatencyMs, "status": res.StatusCode})
	case modelfetch.ProbeAuth:
		return i18n.T("t_quickstart_probe_diag_auth")
	case modelfetch.ProbeQuota:
		return i18n.T("t_quickstart_probe_diag_quota")
	case modelfetch.ProbeNotFound:
		return i18n.T("t_quickstart_probe_diag_not_found")
	case modelfetch.ProbeRateLimit:
		return i18n.T("t_quickstart_probe_diag_rate_limit")
	case modelfetch.ProbeServerError:
		return i18n.Tf("t_quickstart_probe_diag_server", i18n.Args{"status": res.StatusCode})
	default:
		return i18n.Tf("t_quickstart_probe_diag_network", i18n.Args{"msg": res.Detail})
	}
}

func formatBalanceDisplay(b modelfetch.BalanceInfo) string {
	if !b.Supported {
		return ""
	}
	if b.Unlimited {
		return "Unlimited"
	}
	sym := "$"
	if strings.EqualFold(b.Currency, "CNY") || strings.EqualFold(b.Currency, "RMB") {
		sym = "¥"
	}
	if b.Total > 0 {
		return fmt.Sprintf("%s%.2f / %s%.2f", sym, b.Remaining, sym, b.Total)
	}
	return fmt.Sprintf("%s%.2f", sym, b.Remaining)
}

func buildQuickstartLaunchCommand(targetID, defaultCmd, model string, isWindows bool) string {
	cmd := strings.TrimSpace(defaultCmd)
	if cmd == "" {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(targetID), "omp") {
		m := strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(strings.TrimSpace(model))
		if m != "" {
			m = "relay/" + m
			if isWindows {
				return cmd + " --model " + registry.QuotePowerShellLiteral(m)
			}
			return cmd + " --model '" + strings.ReplaceAll(m, "'", `'\''`) + "'"
		}
	}
	return cmd
}

func (m *Module) launchQuickstartTarget() {
	qs := &m.state
	meta := m.quickstartTargetMetaByID(qs.TargetID)
	req := m.buildQuickstartApplyRequest()
	runtimeEnv := registry.QuickstartRuntimeEnv(req)
	env := m.quickstartActiveEnv()

	if meta.CLICommand != "" {
		cmd := buildQuickstartLaunchCommand(qs.TargetID, meta.CLICommand, qs.Model, env.Kind != envscan.KindWSL)
		cmd, startupEnv := registry.AgentCLIStartup(qs.TargetID, cmd, env)
		if startupEnv != nil {
			runtimeEnv = startupEnv
		}
		m.runQuickstartTerminalCommandWithEnv(i18n.T(meta.TitleKey), cmd, runtimeEnv)
		return
	}
	if qs.TargetID == "universal" {
		m.runQuickstartTerminalCommandWithEnv(i18n.T("t_quickstart_target_claude"), "claude", runtimeEnv)
		return
	}
	if agentPort, ok := m.agentRuntime(); ok {
		if ag, found := findQuickstartAgent(agentPort.Agents(), env.ID, qs.TargetID); found && ag.CanLaunchApp() {
			if err := registry.LaunchDesktopAppWithEnv(ag.AppExePath, qs.LaunchWorkDir, runtimeEnv); err != nil {
				m.toast(i18n.T("t_quickstart_launch_failed"), i18n.FormatError(err), "error")
			} else {
				m.toast(i18n.T("t_quickstart_launch_ok"), ag.AppDisplayName, "success")
			}
			return
		}
	}
	plan := buildRecommendedInstallPlan(qs.TargetID, env, qs.PreferChinaMirror)
	if plan.StoreURL != "" {
		m.openExternalURL(i18n.T(meta.TitleKey), plan.StoreURL)
	} else if plan.DownloadURL != "" {
		m.openExternalURL(i18n.T(meta.TitleKey), plan.DownloadURL)
	}
}

// HandleImportURI 接收冷启动命令行参数或第二实例转发的 agentdeck:// / ccswitch:// 深度导入链接
func (m *Module) HandleImportURI(rawURI string) {
	trimmed := strings.TrimSpace(rawURI)
	if trimmed == "" {
		return
	}
	m.updateUI(func() {
		m.initQuickstartWorkspace()
		m.applyImportURIInUI(trimmed, true)
	})
}

func (m *Module) applyImportURIInUI(rawURI string, switchToQuickstart bool) bool {
	payload, err := relaydir.ParseImportURI(rawURI)
	if err != nil {
		m.state.ImportModal.ErrMsg = err.Error()
		m.toast(i18n.T("t_quickstart_import_fail"), err.Error(), "error")
		return false
	}
	return m.applyImportPayloadInUI(payload, switchToQuickstart)
}

func (m *Module) applyImportPayloadInUI(payload relaydir.ImportPayload, switchToQuickstart bool) bool {
	qs := &m.state
	m.invalidateQuickstartModelAndInspectState(true)
	if payload.App != "" && m.hasQuickstartTarget(payload.App) {
		m.setQuickstartTarget(payload.App)
	}
	if payload.Endpoint != "" {
		formatted := formatBaseURLForQuickstartTarget(qs.TargetID, payload.Endpoint)
		m.syncQuickstartDerivedBaseURLs(formatted)
		qs.SelectedLineURL = formatted
	}
	if payload.APIKey != "" {
		qs.ShowAPIKey = false
		qs.APIKey = payload.APIKey
		qs.LastAPIKey = strings.TrimSpace(payload.APIKey)
	}
	if payload.Model != "" {
		qs.Model = payload.Model
		qs.LastModel = strings.TrimSpace(payload.Model)
	}
	if payload.HaikuModel != "" {
		qs.FastModel = payload.HaikuModel
	} else if payload.FastModel != "" {
		qs.FastModel = payload.FastModel
	}
	m.syncQuickstartModelEditTrackers()
	if payload.Group != "" {
		qs.SelectedGroup = payload.Group
	}
	matchedRelay := false
	if m.relayDir != nil && payload.Endpoint != "" {
		if matched, ok := m.relayDir.MatchByBaseURL(payload.Endpoint); ok {
			qs.SelectedRelayID = matched.ID
			qs.SelectedRelayName = matched.Name
			qs.SelectedAdapter = matched.Adapter
			matchedRelay = true
		}
	}
	if !matchedRelay {
		qs.SelectedRelayID = ""
		qs.SelectedAdapter = relaydir.AdapterGeneric
	}
	if payload.Name != "" {
		qs.SelectedRelayName = payload.Name
	}
	qs.ImportModal.Open = false
	qs.ImportModal.ErrMsg = ""
	cp := payload
	qs.ImportModal.Parsed = &cp
	qs.Step = 4
	if switchToQuickstart {
		m.navigateSelf()
	}
	m.toast(i18n.T("t_quickstart_import_ok"), payload.Name, "success")
	return true
}

func (m *Module) registerAgentDeckProtocolAction() {
	if m.isDemo() {
		m.state.ProtocolRegDone = true
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_quickstart_proto_reg_ok"), "info")
		return
	}
	exe, err := os.Executable()
	if err != nil {
		m.toast(i18n.T("t_quickstart_proto_reg_fail"), err.Error(), "error")
		return
	}
	if err := relaydir.RegisterAgentDeckProtocol(exe); err != nil {
		m.toast(i18n.T("t_quickstart_proto_reg_fail"), err.Error(), "error")
		return
	}
	m.state.ProtocolRegDone = true
	m.toast(i18n.T("t_quickstart_proto_reg_ok"), "agentdeck://v1/import", "success")
}

func (m *Module) syncRelayDirectoryOnlineAsync() {
	if m.relayDir == nil || m.state.SyncModal.Busy {
		return
	}
	feedURL := strings.TrimSpace(m.state.SyncModal.FeedURLDraft)
	if feedURL == "" {
		m.state.SyncModal.ErrMsg = i18n.T("t_relaydir_sync_err_empty_url")
		return
	}
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			cfg.RelayDir.FeedURL = feedURL
		})
		m.host.SaveConfigAsync()
	}

	if m.isDemo() {
		m.state.SyncModal.StatusMsg = i18n.T("t_relaydir_sync_up_to_date")
		m.state.SyncModal.ErrMsg = ""
		return
	}
	m.state.SyncModal.Busy = true
	m.state.SyncModal.ErrMsg = ""
	m.state.SyncModal.StatusMsg = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		updated, version, err := m.relayDir.CheckAndFetchOnline(ctx, feedURL)
		st := m.relayDir.Status(feedURL)
		m.updateUI(func() {
			m.state.SyncModal.Busy = false
			if err != nil {
				m.state.SyncModal.ErrMsg = err.Error()
				return
			}
			if updated {
				m.state.SyncModal.StatusMsg = i18n.Tf("t_relaydir_sync_updated", i18n.Args{
					"version": version,
					"count":   st.OnlineCount,
				})
				m.toast(i18n.T("t_relaydir_sync_title"), m.state.SyncModal.StatusMsg, "success")
			} else {
				m.state.SyncModal.StatusMsg = i18n.T("t_relaydir_sync_up_to_date")
			}
		})
	}()
}

func (m *Module) userCustomRelayEntries() []relaydir.RelayEntry {
	if m.relayDir == nil {
		return nil
	}
	all := m.relayDir.List(relaydir.FilterOptions{IncludeDown: true})
	var out []relaydir.RelayEntry
	for _, e := range all {
		if e.UserCustom {
			out = append(out, e)
		}
	}
	return out
}

func primaryEndpointOfRelay(e relaydir.RelayEntry) string {
	for _, pr := range []appcfg.Protocol{
		appcfg.ProtocolAnthropicMessages,
		appcfg.ProtocolOpenAIResponses,
		appcfg.ProtocolOpenAIChat,
		appcfg.ProtocolGemini,
	} {
		if ep := strings.TrimSpace(e.Endpoints[pr]); ep != "" {
			return ep
		}
	}
	for _, ep := range e.Endpoints {
		if trimmed := strings.TrimSpace(ep); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func (m *Module) startEditCustomUserRelay(e relaydir.RelayEntry) {
	sm := &m.state.SyncModal
	sm.EditID = e.ID
	sm.AddName = e.Name
	sm.AddBaseURL = primaryEndpointOfRelay(e)
	sm.AddHomepage = e.Homepage
	sm.AddProtocol = "all"
	if len(e.Protocols) == 1 {
		switch e.Protocols[0] {
		case appcfg.ProtocolAnthropicMessages:
			sm.AddProtocol = "anthropic"
		case appcfg.ProtocolGemini:
			sm.AddProtocol = "gemini"
		case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat:
			sm.AddProtocol = "openai_responses"
		}
	}
	sm.ErrMsg = ""
	sm.StatusMsg = ""
}

func (m *Module) cancelEditCustomUserRelay() {
	sm := &m.state.SyncModal
	sm.EditID = ""
	sm.AddName = ""
	sm.AddBaseURL = ""
	sm.AddHomepage = ""
	sm.ErrMsg = ""
}

func (m *Module) deleteCustomUserRelayEntry(e relaydir.RelayEntry) {
	if m.relayDir == nil {
		return
	}
	sm := &m.state.SyncModal
	if err := m.relayDir.DeleteUserEntry(e.ID); err != nil {
		sm.ErrMsg = i18n.FormatError(err)
		return
	}
	if sm.EditID == e.ID {
		m.cancelEditCustomUserRelay()
	}
	sm.ErrMsg = ""
	sm.StatusMsg = i18n.T("t_relaydir_custom_deleted")
	m.toast(i18n.T("t_relaydir_custom_deleted"), e.Name, "info")
}

func (m *Module) addCustomUserRelayEntry() {
	if m.relayDir == nil {
		return
	}
	sm := &m.state.SyncModal
	name := strings.TrimSpace(sm.AddName)
	baseURL := strings.TrimSpace(sm.AddBaseURL)
	if name == "" || baseURL == "" {
		sm.ErrMsg = i18n.T("t_relaydir_custom_err_required")
		return
	}
	endpoints := map[appcfg.Protocol]string{}
	var protos []appcfg.Protocol
	switch sm.AddProtocol {
	case "anthropic":
		endpoints[appcfg.ProtocolAnthropicMessages] = baseURL
		protos = []appcfg.Protocol{appcfg.ProtocolAnthropicMessages}
	case "openai_responses":
		endpoints[appcfg.ProtocolOpenAIResponses] = baseURL
		endpoints[appcfg.ProtocolOpenAIChat] = baseURL
		protos = []appcfg.Protocol{appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat}
	case "gemini":
		endpoints[appcfg.ProtocolGemini] = baseURL
		protos = []appcfg.Protocol{appcfg.ProtocolGemini}
	default:
		endpoints[appcfg.ProtocolAnthropicMessages] = baseURL
		endpoints[appcfg.ProtocolOpenAIResponses] = baseURL
		endpoints[appcfg.ProtocolOpenAIChat] = baseURL
		endpoints[appcfg.ProtocolGemini] = baseURL
		protos = []appcfg.Protocol{appcfg.ProtocolAnthropicMessages, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat, appcfg.ProtocolGemini}
	}
	entry := relaydir.RelayEntry{
		ID:        strings.TrimSpace(sm.EditID),
		Name:      name,
		Tier:      relaydir.TierCommunity,
		Homepage:  strings.TrimSpace(sm.AddHomepage),
		Endpoints: endpoints,
		Protocols: protos,
		Adapter:   relaydir.AdapterGeneric,
	}
	isEdit := strings.TrimSpace(sm.EditID) != ""
	var err error
	if isEdit {
		err = m.relayDir.UpdateUserEntry(entry)
	} else {
		err = m.relayDir.AddUserEntry(entry)
	}
	if err != nil {
		sm.ErrMsg = i18n.FormatError(err)
		return
	}
	sm.EditID = ""
	sm.AddName = ""
	sm.AddBaseURL = ""
	sm.AddHomepage = ""
	sm.ErrMsg = ""
	if isEdit {
		sm.StatusMsg = i18n.T("t_relaydir_custom_updated")
		m.toast(i18n.T("t_relaydir_custom_updated"), name, "success")
	} else {
		sm.StatusMsg = i18n.T("t_relaydir_custom_added")
		m.toast(i18n.T("t_relaydir_custom_added"), name, "success")
	}
}

func (m *Module) quickstartStep4DefaultSplitRatio(bodyH float32) float32 {
	qs := &m.state
	if bodyH <= 0 {
		return 70
	}
	if bodyH < 390 {
		return 54
	}
	wantBottom := float32(194)
	if qs.FetchErr != "" {
		wantBottom += 52
	}
	if qs.InspectResult != nil && (qs.InspectResult.Balance.Supported || len(qs.InspectResult.Groups) > 0 || quickstartInspectHasAccRoute(qs.InspectResult)) {
		wantBottom += 58
	}
	if qs.ShowAdvanced {
		wantBottom += 60
	}
	if qs.TargetID == "universal" {
		wantBottom += 24
	}
	ratio := float32(100) * (bodyH - wantBottom) / bodyH
	if ratio < 50 {
		ratio = 50
	}
	if ratio > 76 {
		ratio = 76
	}
	return ratio
}

func (m *Module) quickstartProtocolForField(field string) appcfg.Protocol {
	qs := &m.state
	if qs.TargetID == "universal" {
		switch field {
		case "codex":
			return appcfg.ProtocolOpenAIResponses
		case "gemini":
			return appcfg.ProtocolGemini
		default:
			return appcfg.ProtocolAnthropicMessages
		}
	}
	return registry.QuickstartProtocol(m.buildQuickstartApplyRequest())
}

func (m *Module) quickstartFetchStateForField(field string) (res *modelfetch.FetchResult, errMsg string, hasLive bool) {
	qs := &m.state
	proto := m.quickstartProtocolForField(field)
	mainProto := registry.QuickstartProtocol(m.buildQuickstartApplyRequest())

	if len(qs.FetchResultsByProto) > 0 || len(qs.FetchErrByProto) > 0 {
		if r, ok := qs.FetchResultsByProto[proto]; ok {
			res = r
		}
		if e, ok := qs.FetchErrByProto[proto]; ok {
			errMsg = e
		}
		// 若调用方直接替换了主 FetchResult（与分槽指针不同），主协议字段以最新 FetchResult 为准
		if proto == mainProto && qs.FetchResult != nil && qs.FetchResult != res {
			res = qs.FetchResult
			errMsg = qs.FetchErr
		}
	} else if qs.FetchResult != nil {
		// 兼容直接设置 qs.FetchResult 的旧调用方：全套模式下仅在未按协议过滤或协议一致时复用
		if proto == mainProto || !qs.FetchResult.ProtocolScoped {
			res = qs.FetchResult
			errMsg = qs.FetchErr
		}
	}

	if res != nil && (len(res.Models) > 0 || strings.TrimSpace(errMsg) == "") {
		hasLive = true
	}
	return res, errMsg, hasLive
}

func (m *Module) openQuickstartModelPicker(field string) {
	if field == "" {
		field = "model"
	}
	m.state.ModelPicker.Open = true
	m.state.ModelPicker.Field = field
	m.state.ModelPicker.Search = ""
	m.bumpModal()
}

func (m *Module) quickstartModelFieldLabel(field string) string {
	switch field {
	case "fast":
		return i18n.T("t_quickstart_field_fast_model")
	case "codex":
		return i18n.T("t_quickstart_field_codex_model")
	case "gemini":
		return i18n.T("t_quickstart_field_gemini_model")
	default:
		return i18n.T("t_quickstart_field_model")
	}
}

func (m *Module) quickstartModelFieldValue(field string) string {
	switch field {
	case "fast":
		return m.state.FastModel
	case "codex":
		return m.state.CodexModel
	case "gemini":
		return m.state.GeminiModel
	default:
		return m.state.Model
	}
}

func (m *Module) applyQuickstartModelSelection(field, modelID string) {
	id := strings.TrimSpace(modelID)
	if id == "" {
		return
	}
	qs := &m.state
	switch field {
	case "fast":
		qs.FastModel = id
		qs.FastModelUserRev++
	case "codex":
		qs.CodexModel = id
		qs.CodexModelUserRev++
	case "gemini":
		qs.GeminiModel = id
		qs.GeminiModelUserRev++
	default:
		qs.Model = id
		qs.ModelUserRev++
	}
	m.reconcileQuickstartModelEdits(false)
	qs.ModelPicker.Open = false
	m.reconcileQuickstartEndpointEdits()
	m.bumpModal()
	m.bumpStep()
}

func (m *Module) quickstartLiveModelCount() int {
	qs := &m.state
	if len(qs.FetchResultsByProto) > 0 {
		seen := make(map[string]struct{})
		for _, res := range qs.FetchResultsByProto {
			if res == nil {
				continue
			}
			for _, item := range res.Models {
				seen[item.ID] = struct{}{}
			}
		}
		return len(seen)
	}
	if qs.FetchResult == nil {
		return 0
	}
	return len(qs.FetchResult.Models)
}

func (m *Module) quickstartLiveModelCountForField(field string) (count int, hasLive bool) {
	res, _, live := m.quickstartFetchStateForField(field)
	if !live || res == nil {
		return 0, false
	}
	return len(res.Models), true
}

func (m *Module) quickstartModelOptionsForField(field, query string) ([]quickstartModelOption, bool) {
	opts, isLive, _ := m.quickstartModelOptionsAndExactMatch(field, query)
	return opts, isLive
}

func (m *Module) quickstartModelOptionsAndExactMatch(field, query string) ([]quickstartModelOption, bool, bool) {
	qs := &m.state
	q := strings.ToLower(strings.TrimSpace(query))
	res, _, hasLive := m.quickstartFetchStateForField(field)
	proto := m.quickstartProtocolForField(field)
	resLen := 0
	if res != nil {
		resLen = len(res.Models)
	}
	key := quickstartModelOptsCacheKey{
		fetchSeq:       qs.FetchSeq,
		targetID:       qs.TargetID,
		field:          field,
		query:          q,
		includeNonChat: qs.IncludeNonChat,
		proto:          proto,
		resPtr:         res,
		resLen:         resLen,
		hasLive:        hasLive,
	}
	if qs.modelOptsCacheValid && qs.modelOptsCacheKey == key {
		return qs.modelOptsCache, qs.modelOptsCacheLive, qs.modelOptsCacheExactMatch
	}

	matches := func(id, ownedBy string) bool {
		if q == "" {
			return true
		}
		if strings.Contains(strings.ToLower(id), q) {
			return true
		}
		return ownedBy != "" && strings.Contains(strings.ToLower(ownedBy), q)
	}

	var (
		out          []quickstartModelOption
		exactMatched bool
	)
	if hasLive {
		if res == nil || len(res.Models) == 0 {
			// 接口已成功返回空目录或全部被非对话规则过滤，严禁悄然混入内置预设模型
			qs.modelOptsCacheValid = true
			qs.modelOptsCacheKey = key
			qs.modelOptsCache = nil
			qs.modelOptsCacheLive = true
			qs.modelOptsCacheExactMatch = false
			return nil, true, false
		}
		recPrimary, recFast := modelfetch.RecommendModels(res.Models, proto)
		bucket0 := make([]quickstartModelOption, 0, 4)
		bucket1 := make([]quickstartModelOption, 0, 16)
		bucket2 := make([]quickstartModelOption, 0, len(res.Models))
		for _, item := range res.Models {
			if !matches(item.ID, item.OwnedBy) {
				continue
			}
			if q != "" && strings.EqualFold(item.ID, q) {
				exactMatched = true
			}
			opt := quickstartModelOption{
				ID:      item.ID,
				OwnedBy: strings.TrimSpace(item.OwnedBy),
			}
			isRec := (field == "model" && recPrimary != "" && item.ID == recPrimary) ||
				(field == "fast" && recFast != "" && item.ID == recFast) ||
				((field == "codex" || field == "gemini") && recPrimary != "" && item.ID == recPrimary)
			if isRec {
				opt.Recommended = true
				bucket0 = append(bucket0, opt)
				continue
			}
			if quickstartModelPreferredForField(field, qs.TargetID, item.ID) {
				bucket1 = append(bucket1, opt)
			} else {
				bucket2 = append(bucket2, opt)
			}
		}
		out = make([]quickstartModelOption, 0, len(bucket0)+len(bucket1)+len(bucket2))
		out = append(out, bucket0...)
		out = append(out, bucket1...)
		out = append(out, bucket2...)
	} else {
		presets := quickstartPresetModelsForField(field, qs.TargetID)
		out = make([]quickstartModelOption, 0, len(presets))
		for _, opt := range presets {
			if matches(opt.ID, opt.OwnedBy) {
				if q != "" && strings.EqualFold(opt.ID, q) {
					exactMatched = true
				}
				out = append(out, opt)
			}
		}
	}

	qs.modelOptsCacheValid = true
	qs.modelOptsCacheKey = key
	qs.modelOptsCache = out
	qs.modelOptsCacheLive = hasLive
	qs.modelOptsCacheExactMatch = exactMatched
	return out, hasLive, exactMatched
}

func quickstartModelPreferredForField(field, targetID, modelID string) bool {
	low := strings.ToLower(modelID)
	switch field {
	case "fast":
		return strings.Contains(low, "haiku") ||
			strings.Contains(low, "mini") ||
			strings.Contains(low, "flash") ||
			strings.Contains(low, "fast") ||
			strings.Contains(low, "lite")
	case "codex":
		return strings.Contains(low, "codex") ||
			strings.Contains(low, "gpt-5") ||
			strings.Contains(low, "gpt-4") ||
			strings.HasPrefix(low, "o3") ||
			strings.HasPrefix(low, "o4")
	case "gemini":
		return strings.Contains(low, "gemini")
	default:
		switch targetID {
		case "claude", "claude_desktop", "vscode_claude", "claurst", "claw_code", "universal":
			return strings.Contains(low, "claude")
		case "codex", "codex_desktop", "every_code":
			return strings.Contains(low, "codex") || strings.Contains(low, "gpt-5") || strings.Contains(low, "gpt-4")
		case "gemini", "antigravity", "antigravity_cli":
			return strings.Contains(low, "gemini")
		case "grokbuild":
			return strings.Contains(low, "grok")
		case "kimi":
			return strings.Contains(low, "kimi") || strings.Contains(low, "moonshot")
		case "dsh", "codewhale":
			return strings.Contains(low, "deepseek")
		case "mistral_vibe":
			return strings.Contains(low, "devstral") || strings.Contains(low, "mistral") || strings.Contains(low, "codestral")
		case "mimo_code", "mimo_desktop":
			return strings.Contains(low, "mimo")
		default:
			return strings.Contains(low, "claude") || strings.Contains(low, "gpt-5") || strings.Contains(low, "gemini")
		}
	}
}

func quickstartPresetModelsForField(field, targetID string) []quickstartModelOption {
	switch field {
	case "fast":
		return []quickstartModelOption{
			{ID: "claude-haiku-4-5-20251001", OwnedBy: "anthropic", Recommended: true},
			{ID: "claude-3-5-haiku-20241022", OwnedBy: "anthropic"},
			{ID: "claude-sonnet-4-5-20250929", OwnedBy: "anthropic"},
			{ID: "gpt-5.1-codex-mini", OwnedBy: "openai"},
			{ID: "gemini-2.5-flash", OwnedBy: "google"},
		}
	case "codex":
		return []quickstartModelOption{
			{ID: "gpt-5.4", OwnedBy: "openai", Recommended: true},
			{ID: "gpt-5.3-codex", OwnedBy: "openai"},
			{ID: "gpt-5.2-codex", OwnedBy: "openai"},
			{ID: "gpt-5.1-codex-mini", OwnedBy: "openai"},
			{ID: "gpt-5", OwnedBy: "openai"},
			{ID: "gpt-4.1", OwnedBy: "openai"},
			{ID: "o3", OwnedBy: "openai"},
			{ID: "o4-mini", OwnedBy: "openai"},
		}
	case "gemini":
		return []quickstartModelOption{
			{ID: "gemini-2.5-pro", OwnedBy: "google", Recommended: true},
			{ID: "gemini-2.5-flash", OwnedBy: "google"},
			{ID: "gemini-3-pro-preview", OwnedBy: "google"},
			{ID: "gemini-2.0-flash", OwnedBy: "google"},
		}
	}

	switch targetID {
	case "codex", "codex_desktop", "every_code", "pi", "omp", "qwen_code", "hermes":
		return []quickstartModelOption{
			{ID: "gpt-5.4", OwnedBy: "openai", Recommended: true},
			{ID: "gpt-5.3-codex", OwnedBy: "openai"},
			{ID: "gpt-5.2-codex", OwnedBy: "openai"},
			{ID: "gpt-5.1-codex-mini", OwnedBy: "openai"},
			{ID: "gpt-5", OwnedBy: "openai"},
			{ID: "claude-sonnet-4-5-20250929", OwnedBy: "anthropic"},
			{ID: "gemini-2.5-pro", OwnedBy: "google"},
			{ID: "deepseek-chat", OwnedBy: "deepseek"},
		}
	case "gemini", "antigravity", "antigravity_cli":
		return []quickstartModelOption{
			{ID: "gemini-2.5-pro", OwnedBy: "google", Recommended: true},
			{ID: "gemini-2.5-flash", OwnedBy: "google"},
			{ID: "gemini-3-pro-preview", OwnedBy: "google"},
			{ID: "gemini-2.0-flash", OwnedBy: "google"},
		}
	case "grokbuild":
		return []quickstartModelOption{
			{ID: "grok-code-fast-1", OwnedBy: "xai", Recommended: true},
			{ID: "grok-4", OwnedBy: "xai"},
			{ID: "grok-3", OwnedBy: "xai"},
			{ID: "grok-3-mini", OwnedBy: "xai"},
		}
	case "kimi":
		return []quickstartModelOption{
			{ID: "kimi-k2.5", OwnedBy: "moonshot", Recommended: true},
			{ID: "kimi-k2-thinking", OwnedBy: "moonshot"},
			{ID: "moonshot-v1-128k", OwnedBy: "moonshot"},
		}
	case "dsh", "codewhale":
		return []quickstartModelOption{
			{ID: "deepseek-chat", OwnedBy: "deepseek", Recommended: true},
			{ID: "deepseek-reasoner", OwnedBy: "deepseek"},
		}
	case "mistral_vibe":
		return []quickstartModelOption{
			{ID: "devstral-2", OwnedBy: "mistral", Recommended: true},
			{ID: "mistral-medium-3.5", OwnedBy: "mistral"},
			{ID: "claude-sonnet-4-5-20250929", OwnedBy: "anthropic"},
			{ID: "gpt-5.4", OwnedBy: "openai"},
			{ID: "deepseek-chat", OwnedBy: "deepseek"},
		}
	case "mimo_code", "mimo_desktop":
		return []quickstartModelOption{
			{ID: "mimo-v2.6-pro", OwnedBy: "xiaomi", Recommended: true},
			{ID: "mimo-v2.6-flash", OwnedBy: "xiaomi"},
			{ID: "claude-sonnet-4-5-20250929", OwnedBy: "anthropic"},
			{ID: "gpt-5.4", OwnedBy: "openai"},
			{ID: "deepseek-chat", OwnedBy: "deepseek"},
		}
	case "claude", "claude_desktop", "vscode_claude", "claurst", "claw_code":
		return []quickstartModelOption{
			{ID: "claude-sonnet-4-5-20250929", OwnedBy: "anthropic", Recommended: true},
			{ID: "claude-opus-4-6", OwnedBy: "anthropic"},
			{ID: "claude-opus-4-5-20251101", OwnedBy: "anthropic"},
			{ID: "claude-sonnet-4-20250514", OwnedBy: "anthropic"},
			{ID: "claude-haiku-4-5-20251001", OwnedBy: "anthropic"},
		}
	default:
		return []quickstartModelOption{
			{ID: "claude-sonnet-4-5-20250929", OwnedBy: "anthropic", Recommended: true},
			{ID: "claude-opus-4-6", OwnedBy: "anthropic"},
			{ID: "gpt-5.4", OwnedBy: "openai"},
			{ID: "gpt-5.3-codex", OwnedBy: "openai"},
			{ID: "gemini-2.5-pro", OwnedBy: "google"},
			{ID: "deepseek-chat", OwnedBy: "deepseek"},
			{ID: "kimi-k2.5", OwnedBy: "moonshot"},
		}
	}
}
