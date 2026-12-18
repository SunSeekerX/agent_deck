package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	secretvault "agent_deck/internal/kit/secret_vault"
	syncmgr "agent_deck/internal/modules/mcp_sync"
)

// mcpModalState holds the Add / Edit MCP server form modal state.
type mcpModalState struct {
	Open        bool
	EditIndex   int // -1 means adding new server
	Name        string
	Transport   string // stdio | http | sse
	Command     string
	ArgsText    string
	URL         string
	EnvText     string
	HeadersText string
	ErrMsg      string
}

type mcpSyncRiskItem struct {
	ServerID   string
	ServerName string
	Summary    string
}

// mcpSyncPreviewModalState holds the full-sync change preview and opt-in removal modal state.
type mcpSyncPreviewModalState struct {
	Open            bool
	Loading         bool
	Executing       bool
	PlanSeq         uint64
	Env             envscan.Environment
	Plan            syncmgr.MCPSyncPlan
	IncludeRemovals bool // defaults to false; unchecked tools keep existing entries unless explicitly opted in
	RiskyServers    []mcpSyncRiskItem
}

// mcpSecurityUIState holds MCP target env, audit cache, paste/template modals,
// Skills creation/distribution, project assets cache, and Hooks & Permissions Security state.
type mcpSecurityUIState struct {
	MCPTargetEnvID string
	ExpandedAgents map[string]bool

	AuditResults  map[string]syncmgr.MCPAuditResult
	AuditBusy     map[string]bool
	AuditAllBusy  bool
	SkillSecCache map[string]syncmgr.ContentSecurityReport

	RuleSecRuleID  string
	RuleSecBufPtr  any
	RuleSecVersion uint64
	RuleSecContent string
	RuleSecReport  syncmgr.ContentSecurityReport

	SkillRenderID            string
	SkillRenderContent       string
	SkillRenderCheckedAt     time.Time
	SkillRenderScanning      bool
	SkillRenderGen           uint64
	SkillRenderReportSkillID string
	SkillRenderReport        syncmgr.ContentSecurityReport
	SkillDistributeBusy      bool
	PendingSkillSnapshot     *syncmgr.StagedSkillSnapshot

	ModalRevealSecrets bool
	ModalHydratedOpen  bool
	ModalHydratedIdx   int
	ModalEnvCache      mcpModalPreviewCache
	ModalHeadersCache  mcpModalPreviewCache

	PasteModalOpen    bool
	PasteRawText      string
	PasteErrMsg       string
	TemplateModalOpen bool

	SkillTargetEnvID string
	SkillPreferLink  bool
	NewSkillOpen     bool
	NewSkillAgent    string
	NewSkillEnvID    string
	NewSkillDirName  string
	NewSkillName     string
	NewSkillDesc     string
	NewSkillBody     string
	NewSkillErr      string

	ProjectAssets      map[string]syncmgr.ProjectAssetsReport
	ProjectAssetsBusy  bool
	ProjectAssetsSig   string
	SelectedProjectDir string

	SecEnvID         string
	SecScopeProject  string
	SecLoadedKey     string
	SecLoading       bool
	SecSaving        bool
	SecLoadErr       string
	ClaudeSec        syncmgr.ClaudeSecurityConfig
	CodexSec         syncmgr.CodexSecurityConfig
	ClaudeDirty      bool
	CodexDirty       bool
	PermBucket       string // allow | ask | deny
	PermRuleInput    string
	HookActiveEvent  string // PreToolUse | PostToolUse | Notification | Stop
	HookMatcherInput string
	HookCommandInput string
	HookTimeoutInput string
}

// mcpModalPreviewCache memoizes sensitive-key detection and masked secret previews
// for the MCP Add/Edit modal keyed by (editIdx, rawText) to avoid per-frame parsing and DPAPI calls.
type mcpModalPreviewCache struct {
	valid        bool
	editIdx      int
	raw          string
	hasSensitive bool
	maskedValid  bool
	masked       string
}

func (c *mcpModalPreviewCache) hasSensitiveKV(editIdx int, raw string, isHeaders bool) bool {
	if c.valid && c.editIdx == editIdx && c.raw == raw {
		return c.hasSensitive
	}
	c.valid = true
	c.editIdx = editIdx
	c.raw = raw
	c.hasSensitive = hasSensitiveMCPKVText(raw, isHeaders)
	c.maskedValid = false
	c.masked = ""
	return c.hasSensitive
}

func (c *mcpModalPreviewCache) maskedPreview(editIdx int, raw string, isHeaders bool) string {
	if c.valid && c.editIdx == editIdx && c.raw == raw && c.maskedValid {
		return c.masked
	}
	if !c.valid || c.editIdx != editIdx || c.raw != raw {
		c.valid = true
		c.editIdx = editIdx
		c.raw = raw
		c.hasSensitive = hasSensitiveMCPKVText(raw, isHeaders)
	}
	c.masked = maskedMCPPreviewText(raw, isHeaders)
	c.maskedValid = true
	return c.masked
}

func (ctrl *Controller) ensureMCPSecUI() *mcpSecurityUIState {
	if ctrl.secUI == nil {
		ctrl.secUI = &mcpSecurityUIState{
			ExpandedAgents:   map[string]bool{},
			AuditResults:     map[string]syncmgr.MCPAuditResult{},
			AuditBusy:        map[string]bool{},
			ProjectAssets:    map[string]syncmgr.ProjectAssetsReport{},
			SkillPreferLink:  true,
			NewSkillAgent:    "agents",
			PermBucket:       "deny",
			HookActiveEvent:  "PreToolUse",
			HookTimeoutInput: "15",
			ClaudeSec: syncmgr.ClaudeSecurityConfig{
				Hooks: map[string][]syncmgr.ClaudeHookMatcher{},
			},
		}
	}
	if ctrl.secUI.ExpandedAgents == nil {
		ctrl.secUI.ExpandedAgents = map[string]bool{}
	}
	if ctrl.secUI.AuditResults == nil {
		ctrl.secUI.AuditResults = map[string]syncmgr.MCPAuditResult{}
	}
	if ctrl.secUI.AuditBusy == nil {
		ctrl.secUI.AuditBusy = map[string]bool{}
	}
	if ctrl.secUI.ProjectAssets == nil {
		ctrl.secUI.ProjectAssets = map[string]syncmgr.ProjectAssetsReport{}
	}
	if ctrl.secUI.ClaudeSec.Hooks == nil {
		ctrl.secUI.ClaudeSec.Hooks = map[string][]syncmgr.ClaudeHookMatcher{}
	}
	return ctrl.secUI
}

// --- Public state accessors & modal triggers ---

// MCPServers returns a shallow copy of configured MCP servers.
func (ctrl *Controller) MCPServers() []appcfg.MCPServerConfig {
	return append([]appcfg.MCPServerConfig(nil), ctrl.mcpServers...)
}

// RuleFiles returns a shallow copy of discovered rule files.
func (ctrl *Controller) RuleFiles() []syncmgr.RuleFile {
	return append([]syncmgr.RuleFile(nil), ctrl.ruleFiles...)
}

// Skills returns a shallow copy of discovered skills.
func (ctrl *Controller) Skills() []syncmgr.SkillEntry {
	return append([]syncmgr.SkillEntry(nil), ctrl.skills...)
}

// ReloadAssets implements host.RulesRuntimePort by triggering fresh local, WSL, and remote asset discovery.
func (ctrl *Controller) ReloadAssets() {
	if ctrl.isDemo() {
		return
	}
	ctrl.syncFromHostSources()
	ctrl.refreshLocalDiscoveryForEnvsAsync(nil)
}

// SetProjectFolders sets workspace project roots shown in Project Assets and Security Scope.
func (ctrl *Controller) SetProjectFolders(folders []ProjectFolder) {
	ctrl.folders = append([]ProjectFolder(nil), folders...)
	ctrl.assetsRev.Bump()
	ctrl.rulesRev.Bump()
	ctrl.secRev.Bump()
}

// OpenAddMCPModal opens the Add MCP Server modal.
func (ctrl *Controller) OpenAddMCPModal() {
	st := ctrl.ensureMCPSecUI()
	st.ModalRevealSecrets = false
	st.ModalHydratedOpen = true
	st.ModalHydratedIdx = -1
	ctrl.mcpModal = mcpModalState{Open: true, EditIndex: -1, Transport: "stdio"}
	ctrl.modalRev.Bump()
}

// OpenEditMCPModal opens the Edit MCP Server modal for the server at idx.
func (ctrl *Controller) OpenEditMCPModal(idx int) {
	ctrl.openMCPEditor(idx)
	ctrl.modalRev.Bump()
}

// OpenPasteMCPModal opens the Paste JSON MCP import modal.
func (ctrl *Controller) OpenPasteMCPModal() {
	st := ctrl.ensureMCPSecUI()
	st.PasteModalOpen = true
	st.PasteErrMsg = ""
	ctrl.modalRev.Bump()
}

// OpenTemplateMCPModal opens the Official MCP Templates library modal.
func (ctrl *Controller) OpenTemplateMCPModal() {
	st := ctrl.ensureMCPSecUI()
	st.TemplateModalOpen = true
	ctrl.modalRev.Bump()
}

// OpenHooksSecurityModal opens the Hooks & Permissions Security overlay modal.
func (ctrl *Controller) OpenHooksSecurityModal() {
	ctrl.ensureSecurityConfigLoaded(false)
	ctrl.secModal = true
	ctrl.modalRev.Bump()
}

// OpenNewSkillModal opens the Create New Skill modal.
func (ctrl *Controller) OpenNewSkillModal() {
	ctrl.openNewSkillModal()
	ctrl.modalRev.Bump()
}

// --- Sync from HostConfig / AgentRuntimePort / local disk discovery ---

func (ctrl *Controller) syncFromHostSources() {
	if ctrl.host != nil {
		if cfgMCP := ctrl.host.Config().MCPServers; len(cfgMCP) > 0 {
			ctrl.mcpServers = cloneConfiguredMCPServers(cfgMCP)
		}
	}
	if port, ok := ctrl.agentRuntime(); ok && port != nil {
		if len(ctrl.mcpServers) == 0 {
			if list := port.MCPServers(); len(list) > 0 {
				ctrl.mcpServers = cloneConfiguredMCPServers(list)
			}
		}
		if len(ctrl.ruleFiles) == 0 {
			if rules := port.RuleFiles(); len(rules) > 0 {
				ctrl.ruleFiles = append([]syncmgr.RuleFile(nil), rules...)
			}
		}
		if len(ctrl.skills) == 0 {
			if sks := port.Skills(); len(sks) > 0 {
				ctrl.skills = append([]syncmgr.SkillEntry(nil), sks...)
			}
		}
	}
	ctrl.loadWorkspaceFoldersFromDisk()
	if ctrl.selectedRuleID == "" && len(ctrl.ruleFiles) > 0 {
		ctrl.selectRuleFile(ctrl.ruleFiles[0])
	}
}

func (ctrl *Controller) loadWorkspaceFoldersFromDisk() {
	if len(ctrl.folders) > 0 || ctrl.isDemo() {
		return
	}
	dir := strings.TrimSpace(ctrl.dataDir())
	if dir == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, "config", "code_workspace.json"))
	if err != nil || len(raw) == 0 {
		return
	}
	var doc struct {
		Folders []ProjectFolder `json:"folders"`
	}
	if json.Unmarshal(raw, &doc) == nil && len(doc.Folders) > 0 {
		ctrl.folders = doc.Folders
	}
}

func isRemoteRuleFile(rf syncmgr.RuleFile) bool {
	if _, _, ok := parseRemoteURI(rf.Path); ok {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(rf.EnvID)), "ssh:")
}

func (ctrl *Controller) mergeRemoteMCPServers(remoteList []appcfg.MCPServerConfig) {
	if len(remoteList) == 0 {
		return
	}
	existing := make(map[string]bool, len(ctrl.mcpServers))
	for _, srv := range ctrl.mcpServers {
		if id := strings.ToLower(strings.TrimSpace(srv.ID)); id != "" {
			existing["id:"+id] = true
		}
		if name := strings.ToLower(strings.TrimSpace(srv.Name)); name != "" {
			existing["name:"+name] = true
		}
	}
	for _, srv := range remoteList {
		idKey := "id:" + strings.ToLower(strings.TrimSpace(srv.ID))
		nameKey := "name:" + strings.ToLower(strings.TrimSpace(srv.Name))
		if (srv.ID != "" && existing[idKey]) || (srv.Name != "" && existing[nameKey]) {
			continue
		}
		cloned := deepCloneMCPServer(srv)
		cloned.Env = protectMCPMap(cloned.Env)
		cloned.Headers = protectMCPMap(cloned.Headers)
		ctrl.mcpServers = append(ctrl.mcpServers, cloned)
		if srv.ID != "" {
			existing[idKey] = true
		}
		if srv.Name != "" {
			existing[nameKey] = true
		}
	}
}

func mergeRulesDedup(base []syncmgr.RuleFile, extras []syncmgr.RuleFile) []syncmgr.RuleFile {
	out := make([]syncmgr.RuleFile, 0, len(base)+len(extras))
	seen := make(map[string]bool, len(base)+len(extras))
	add := func(rf syncmgr.RuleFile) {
		key := strings.TrimSpace(rf.ID)
		if key == "" {
			key = strings.TrimSpace(rf.EnvID) + "|" + strings.TrimSpace(rf.Path)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, rf)
	}
	for _, rf := range base {
		add(rf)
	}
	for _, rf := range extras {
		add(rf)
	}
	return out
}

func (ctrl *Controller) mergeRemoteHostSync(ev host.RemoteHostSyncEvent) {
	envID := strings.TrimSpace(ev.Env.ID)
	incomingRules := make([]syncmgr.RuleFile, 0, len(ev.Rules))
	for _, rf := range ev.Rules {
		if strings.TrimSpace(rf.EnvID) == "" && envID != "" {
			rf.EnvID = envID
		}
		if strings.TrimSpace(rf.EnvLabel) == "" && ev.Env.Label != "" {
			rf.EnvLabel = ev.Env.Label
		}
		incomingRules = append(incomingRules, rf)
	}

	var remoteSnap registry.RemoteDiscoverySnapshot
	hasSnap := false
	if prov, ok := host.UseService[registry.RemoteDiscoveryProvider](ctrl.host); ok && prov != nil {
		remoteSnap = prov.RemoteSnapshot()
		hasSnap = true
	}
	if len(incomingRules) == 0 && hasSnap && envID != "" {
		for _, rf := range remoteSnap.Rules {
			if rf.EnvID == envID {
				incomingRules = append(incomingRules, rf)
			}
		}
	}

	kept := make([]syncmgr.RuleFile, 0, len(ctrl.ruleFiles))
	for _, rf := range ctrl.ruleFiles {
		if envID != "" && rf.EnvID == envID {
			continue
		}
		kept = append(kept, rf)
	}
	ctrl.ruleFiles = mergeRulesDedup(kept, incomingRules)
	if hasSnap && len(remoteSnap.MCPServers) > 0 {
		ctrl.mergeRemoteMCPServers(remoteSnap.MCPServers)
	}
	if ctrl.selectedRuleID == "" && len(ctrl.ruleFiles) > 0 {
		ctrl.selectRuleFile(ctrl.ruleFiles[0])
	} else {
		ctrl.reconcileRulesSelection()
	}
}

func (ctrl *Controller) refreshLocalDiscoveryAsync() {
	ctrl.refreshLocalDiscoveryForEnvsAsync(nil)
}

func (ctrl *Controller) refreshLocalDiscoveryForEnvsAsync(explicitEnvs []envscan.Environment) {
	if ctrl.isDemo() {
		return
	}
	if ctrl.scanning && len(explicitEnvs) == 0 {
		return
	}
	rawEnvs := explicitEnvs
	if len(rawEnvs) == 0 {
		rawEnvs = ctrl.environments()
	}
	localEnvs := make([]envscan.Environment, 0, len(rawEnvs))
	for _, env := range rawEnvs {
		if env.Kind == envscan.KindSSH {
			continue
		}
		localEnvs = append(localEnvs, env)
	}
	if len(localEnvs) == 0 {
		if prov, ok := host.UseService[registry.RemoteDiscoveryProvider](ctrl.host); ok && prov != nil {
			snap := prov.RemoteSnapshot()
			if len(snap.Rules) > 0 {
				var nonRemote []syncmgr.RuleFile
				for _, rf := range ctrl.ruleFiles {
					if !isRemoteRuleFile(rf) {
						nonRemote = append(nonRemote, rf)
					}
				}
				ctrl.ruleFiles = mergeRulesDedup(nonRemote, snap.Rules)
				if ctrl.selectedRuleID == "" && len(ctrl.ruleFiles) > 0 {
					ctrl.selectRuleFile(ctrl.ruleFiles[0])
				} else {
					ctrl.reconcileRulesSelection()
				}
			}
			ctrl.mergeRemoteMCPServers(snap.MCPServers)
		}
		return
	}

	ctrl.scanSeq++
	seq := ctrl.scanSeq
	ctrl.scanning = true
	shouldImportMCP := len(ctrl.mcpServers) == 0
	run := func() {
		rules := syncmgr.DiscoverRuleFiles(localEnvs)
		skills := syncmgr.DiscoverSkills(localEnvs)
		var importedMCP []appcfg.MCPServerConfig
		if shouldImportMCP {
			importedMCP, _ = syncmgr.ImportAllMCPServers(localEnvs)
			for i := range importedMCP {
				importedMCP[i].Env = protectMCPMap(importedMCP[i].Env)
				importedMCP[i].Headers = protectMCPMap(importedMCP[i].Headers)
			}
		}
		var remoteSnap registry.RemoteDiscoverySnapshot
		hasRemote := false
		if prov, ok := host.UseService[registry.RemoteDiscoveryProvider](ctrl.host); ok && prov != nil {
			remoteSnap = prov.RemoteSnapshot()
			hasRemote = true
		}
		ctrl.updateUI(func() {
			if ctrl.scanSeq != seq {
				return
			}
			ctrl.scanning = false
			var remoteRules []syncmgr.RuleFile
			if hasRemote && (len(remoteSnap.Rules) > 0 || len(remoteSnap.Envs) > 0) {
				remoteRules = append([]syncmgr.RuleFile(nil), remoteSnap.Rules...)
			} else {
				for _, rf := range ctrl.ruleFiles {
					if isRemoteRuleFile(rf) {
						remoteRules = append(remoteRules, rf)
					}
				}
			}
			ctrl.ruleFiles = mergeRulesDedup(rules, remoteRules)
			ctrl.skills = skills
			if len(ctrl.mcpServers) == 0 && len(importedMCP) > 0 {
				ctrl.mcpServers = importedMCP
			}
			if hasRemote && len(remoteSnap.MCPServers) > 0 {
				ctrl.mergeRemoteMCPServers(remoteSnap.MCPServers)
			}
			if ctrl.selectedRuleID == "" && len(ctrl.ruleFiles) > 0 {
				ctrl.selectRuleFile(ctrl.ruleFiles[0])
			} else {
				ctrl.reconcileRulesSelection()
			}
		})
	}
	if ctrl.host != nil && ctrl.host.DisableDesktop() {
		run()
	} else {
		go run()
	}
}

// --- Demo data ---

func (ctrl *Controller) loadDemoData() {
	now := time.Now()
	winLocalLabel := i18n.T("t_demo_env_windows_local")

	ctrl.mcpServers = []appcfg.MCPServerConfig{
		{
			ID: "filesystem", Name: "filesystem", Transport: "stdio", Command: "npx",
			Args:          []string{"-y", "@modelcontextprotocol/server-filesystem", `D:\code`},
			EnabledAgents: map[string]bool{"claude": true, "codex": true, "cursor": true, "antigravity": true},
		},
		{
			ID: "context7", Name: "context7", Transport: "http", URL: "https://mcp.context7.com/mcp",
			EnabledAgents: map[string]bool{"claude": true, "gemini": true, "opencode": true, "kiro": true},
		},
		{
			ID: "github", Name: "github", Transport: "stdio", Command: "npx",
			Args:          []string{"-y", "@modelcontextprotocol/server-github"},
			Env:           map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": "ghp_demo_masked"},
			EnabledAgents: map[string]bool{"claude": true, "codex": true, "grokbuild": true},
		},
		{
			ID: "playwright", Name: "playwright", Transport: "stdio", Command: "npx",
			Args:          []string{"-y", "@playwright/mcp@latest"},
			EnabledAgents: map[string]bool{"claude": true, "cursor": true},
		},
	}

	ctrl.ruleFiles = []syncmgr.RuleFile{
		{
			ID: "windows:claude:claude_md", AgentID: "claude", AgentName: "Claude Code",
			EnvID: "windows", EnvLabel: winLocalLabel, Title: i18n.T("t_demo_rule_claude_title"),
			Path: `C:\Users\demo\.claude\CLAUDE.md`, Exists: true, Size: 245, ModTime: now.Add(-2 * time.Hour),
			Content: i18n.T("t_demo_rule_claude_content"),
		},
		{
			ID: "windows:codex:agents_md", AgentID: "codex", AgentName: "Codex CLI",
			EnvID: "windows", EnvLabel: winLocalLabel, Title: i18n.T("t_demo_rule_codex_title"),
			Path: `C:\Users\demo\.codex\AGENTS.md`, Exists: true, Size: 186, ModTime: now.Add(-4 * time.Hour),
			Content: i18n.T("t_demo_rule_codex_content"),
		},
		{
			ID: "windows:gemini:gemini_md", AgentID: "gemini", AgentName: "Gemini CLI",
			EnvID: "windows", EnvLabel: winLocalLabel, Title: i18n.T("t_demo_rule_gemini_title"),
			Path: `C:\Users\demo\.gemini\GEMINI.md`, Exists: true, Size: 142, ModTime: now.Add(-12 * time.Hour),
			Content: i18n.T("t_demo_rule_gemini_content"),
		},
	}

	ctrl.skills = []syncmgr.SkillEntry{
		{
			ID: "sk-1", Name: "protocol-audit", Description: i18n.T("t_demo_skill_s1_desc"),
			AgentID: "claude", AgentName: "Claude Code", EnvID: "windows", EnvLabel: winLocalLabel,
			DirPath: `C:\Users\demo\.claude\skills\protocol-audit`, SkillMDPath: `C:\Users\demo\.claude\skills\protocol-audit\SKILL.md`,
			ModTime: now.Add(-24 * time.Hour),
			Content: i18n.T("t_demo_skill_s1_content"),
		},
		{
			ID: "sk-2", Name: "ui-snapshot-review", Description: i18n.T("t_demo_skill_s2_desc"),
			AgentID: "codex", AgentName: "Codex CLI", EnvID: "windows", EnvLabel: winLocalLabel,
			DirPath: `C:\Users\demo\.codex\skills\ui-snapshot-review`, SkillMDPath: `C:\Users\demo\.codex\skills\ui-snapshot-review\SKILL.md`,
			ModTime: now.Add(-48 * time.Hour),
			Content: i18n.T("t_demo_skill_s2_content"),
		},
		{
			ID: "sk-3", Name: "sqlite-fts-tuning", Description: i18n.T("t_demo_skill_s3_desc"),
			AgentID: "antigravity", AgentName: "Antigravity", EnvID: "windows", EnvLabel: winLocalLabel,
			DirPath: `C:\Users\demo\.gemini\antigravity\skills\sqlite-fts-tuning`, SkillMDPath: `C:\Users\demo\.gemini\antigravity\skills\sqlite-fts-tuning\SKILL.md`,
			ModTime: now.Add(-72 * time.Hour),
			Content: i18n.T("t_demo_skill_s3_content"),
		},
	}

	if len(ctrl.folders) == 0 {
		ctrl.folders = []ProjectFolder{
			{ID: "demo-proj-1", Name: "agent_deck", Path: `D:\code\ssx\agent_deck`},
		}
	}

	if len(ctrl.ruleFiles) > 0 && ctrl.selectedRuleID == "" {
		ctrl.selectRuleFile(ctrl.ruleFiles[0])
	}
	if len(ctrl.skills) > 0 && ctrl.selectedSkillID == "" {
		ctrl.selectedSkillID = ctrl.skills[0].ID
	}
	ctrl.ensureProjectAssetsLoaded(true)
	ctrl.ensureSecurityConfigLoaded(true)
}

func (ctrl *Controller) refreshDemoLocalizedData() {
	wasDirty := ctrl.ruleDirty
	prevRuleID := ctrl.selectedRuleID
	ctrl.loadDemoData()
	if !wasDirty && prevRuleID != "" {
		ctrl.selectedRuleID = prevRuleID
		if rf, _, ok := ctrl.findSelectedRule(); ok {
			ctrl.selectRuleFile(rf)
		}
	}
}

// --- Environment helpers ---

func (ctrl *Controller) primaryTargetEnv() envscan.Environment {
	envs := ctrl.environments()
	for _, env := range envs {
		if env.IsPrimary {
			return env
		}
	}
	if len(envs) > 0 {
		return envs[0]
	}
	return envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows"}
}

func (ctrl *Controller) targetEnvByID(envID string) envscan.Environment {
	if envID != "" {
		for _, env := range ctrl.environments() {
			if env.ID == envID {
				return env
			}
		}
	}
	return ctrl.primaryTargetEnv()
}

func (ctrl *Controller) localSelectableEnvs() []envscan.Environment {
	envs := ctrl.environments()
	out := make([]envscan.Environment, 0, len(envs))
	seen := map[string]bool{}
	for _, env := range envs {
		if env.Kind == envscan.KindSSH {
			continue
		}
		if env.ID == "" || seen[env.ID] {
			continue
		}
		seen[env.ID] = true
		out = append(out, env)
	}
	if len(out) == 0 {
		out = append(out, ctrl.primaryTargetEnv())
	}
	return out
}

func (ctrl *Controller) mcpSelectedTargetEnv() envscan.Environment {
	st := ctrl.ensureMCPSecUI()
	envs := ctrl.localSelectableEnvs()
	if st.MCPTargetEnvID != "" {
		for _, env := range envs {
			if env.ID == st.MCPTargetEnvID {
				return env
			}
		}
	}
	primary := ctrl.primaryTargetEnv()
	st.MCPTargetEnvID = primary.ID
	return primary
}

func (ctrl *Controller) skillSelectedTargetEnv(fallbackEnvID string) envscan.Environment {
	st := ctrl.ensureMCPSecUI()
	envs := ctrl.localSelectableEnvs()
	if st.SkillTargetEnvID != "" {
		for _, env := range envs {
			if env.ID == st.SkillTargetEnvID {
				return env
			}
		}
	}
	if fallbackEnvID != "" {
		for _, env := range envs {
			if env.ID == fallbackEnvID {
				st.SkillTargetEnvID = env.ID
				return env
			}
		}
	}
	primary := ctrl.primaryTargetEnv()
	st.SkillTargetEnvID = primary.ID
	return primary
}

func (ctrl *Controller) secSelectedTargetEnv() envscan.Environment {
	st := ctrl.ensureMCPSecUI()
	envs := ctrl.localSelectableEnvs()
	if st.SecEnvID != "" {
		for _, env := range envs {
			if env.ID == st.SecEnvID {
				return env
			}
		}
	}
	primary := ctrl.primaryTargetEnv()
	st.SecEnvID = primary.ID
	return primary
}

// --- MCP Secret Vault & KV Helpers ---

func isSensitiveMCPKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return false
	}
	for _, tok := range []string{"TOKEN", "KEY", "SECRET", "PASSWORD", "PASSWD", "AUTH", "CREDENTIAL", "BEARER", "COOKIE"} {
		if strings.Contains(upper, tok) {
			return true
		}
	}
	return false
}

func formatMCPKVLines(m map[string]string, sep string, unprotect bool) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		v := m[k]
		if unprotect && secretvault.IsProtected(v) {
			if plain, err := secretvault.Unprotect(v); err == nil {
				v = plain
			}
		}
		lines = append(lines, k+sep+v)
	}
	return strings.Join(lines, "\n")
}

func parseMCPEnvLines(raw string) map[string]string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\r", "\n")
	out := map[string]string{}
	for _, line := range strings.Split(normalized, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseMCPHeaderLines(raw string) map[string]string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\r", "\n")
	out := map[string]string{}
	for _, line := range strings.Split(normalized, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			k, v, ok = strings.Cut(line, "=")
		}
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func protectMCPMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		val := strings.TrimSpace(v)
		if val != "" && isSensitiveMCPKey(k) && !secretvault.IsProtected(val) {
			if enc, err := secretvault.Protect(val); err == nil && enc != "" {
				val = enc
			}
		}
		out[k] = val
	}
	return out
}

func hasSensitiveMCPMap(m map[string]string) bool {
	for k, v := range m {
		if isSensitiveMCPKey(k) && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func hasSensitiveMCPKVText(raw string, isHeaders bool) bool {
	var parsed map[string]string
	if isHeaders {
		parsed = parseMCPHeaderLines(raw)
	} else {
		parsed = parseMCPEnvLines(raw)
	}
	return hasSensitiveMCPMap(parsed)
}

func maskedMCPPreviewText(raw string, isHeaders bool) string {
	var parsed map[string]string
	sep := "="
	if isHeaders {
		parsed = parseMCPHeaderLines(raw)
		sep = ": "
	} else {
		parsed = parseMCPEnvLines(raw)
	}
	if len(parsed) == 0 {
		return ""
	}
	keys := make([]string, 0, len(parsed))
	for k := range parsed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		v := parsed[k]
		if isSensitiveMCPKey(k) && v != "" {
			if secretvault.IsProtected(v) {
				if plain, err := secretvault.Unprotect(v); err == nil {
					v = plain
				}
			}
			v = uikit.MaskSecret(v)
		}
		lines = append(lines, k+sep+v)
	}
	return strings.Join(lines, "\n")
}

func (ctrl *Controller) syncMCPModalOnOpen() {
	st := ctrl.ensureMCPSecUI()
	if !ctrl.mcpModal.Open {
		st.ModalHydratedOpen = false
		st.ModalHydratedIdx = -2
		return
	}
	if st.ModalHydratedOpen && st.ModalHydratedIdx == ctrl.mcpModal.EditIndex {
		return
	}
	st.ModalHydratedOpen = true
	st.ModalHydratedIdx = ctrl.mcpModal.EditIndex
	idx := ctrl.mcpModal.EditIndex
	if idx >= 0 && idx < len(ctrl.mcpServers) {
		srv := ctrl.mcpServers[idx]
		if strings.TrimSpace(ctrl.mcpModal.EnvText) == "" && len(srv.Env) > 0 {
			ctrl.mcpModal.EnvText = formatMCPKVLines(srv.Env, "=", true)
		}
		if strings.TrimSpace(ctrl.mcpModal.HeadersText) == "" && len(srv.Headers) > 0 {
			ctrl.mcpModal.HeadersText = formatMCPKVLines(srv.Headers, ": ", true)
		}
	}
	st.ModalRevealSecrets = false
}

func (ctrl *Controller) openMCPEditor(idx int) {
	if idx < 0 || idx >= len(ctrl.mcpServers) {
		return
	}
	st := ctrl.ensureMCPSecUI()
	srv := ctrl.mcpServers[idx]
	ctrl.mcpModal = mcpModalState{
		Open:        true,
		EditIndex:   idx,
		Name:        srv.Name,
		Transport:   firstNonEmpty(srv.Transport, "stdio"),
		Command:     srv.Command,
		ArgsText:    formatCommandArgs(srv.Args),
		URL:         srv.URL,
		EnvText:     formatMCPKVLines(srv.Env, "=", true),
		HeadersText: formatMCPKVLines(srv.Headers, ": ", true),
	}
	st.ModalHydratedOpen = true
	st.ModalHydratedIdx = idx
	st.ModalRevealSecrets = false
	ctrl.modalRev.Bump()
}

func (ctrl *Controller) commitMCPModal() {
	name := strings.TrimSpace(ctrl.mcpModal.Name)
	if name == "" {
		ctrl.mcpModal.ErrMsg = i18n.T("t_modals_mcp_err_name_required")
		ctrl.modalRev.Bump()
		return
	}
	st := ctrl.ensureMCPSecUI()
	parsedArgs := splitCommandArgs(ctrl.mcpModal.ArgsText)
	parsedEnv := parseMCPEnvLines(ctrl.mcpModal.EnvText)
	parsedHeaders := parseMCPHeaderLines(ctrl.mcpModal.HeadersText)
	if idx := ctrl.mcpModal.EditIndex; idx >= 0 && idx < len(ctrl.mcpServers) {
		prev := ctrl.mcpServers[idx]
		if prev.URL != strings.TrimSpace(ctrl.mcpModal.URL) && len(prev.Headers) > 0 {
			resolved := syncmgr.ResolveMCPServerSecrets(prev)
			parsedHeaders = syncmgr.HeadersForEndpoint(prev.URL, ctrl.mcpModal.URL, resolved.Headers, parsedHeaders)
		}
	}
	if !ctrl.isDemo() {
		parsedEnv = protectMCPMap(parsedEnv)
		parsedHeaders = protectMCPMap(parsedHeaders)
	}

	if ctrl.mcpModal.EditIndex >= 0 && ctrl.mcpModal.EditIndex < len(ctrl.mcpServers) {
		existing := ctrl.mcpServers[ctrl.mcpModal.EditIndex]
		hydrated := st.ModalHydratedOpen && st.ModalHydratedIdx == ctrl.mcpModal.EditIndex
		existing.Name = name
		existing.Transport = firstNonEmpty(ctrl.mcpModal.Transport, "stdio")
		existing.Command = strings.TrimSpace(ctrl.mcpModal.Command)
		existing.Args = parsedArgs
		if existing.URL != strings.TrimSpace(ctrl.mcpModal.URL) {
			existing.Headers = nil
		}
		existing.URL = strings.TrimSpace(ctrl.mcpModal.URL)
		if hydrated || strings.TrimSpace(ctrl.mcpModal.EnvText) != "" {
			existing.Env = parsedEnv
		}
		if hydrated || strings.TrimSpace(ctrl.mcpModal.HeadersText) != "" {
			existing.Headers = parsedHeaders
		}
		ctrl.mcpServers[ctrl.mcpModal.EditIndex] = existing
		ctrl.closeMCPModal()
		st.ModalHydratedOpen = false
		st.ModalHydratedIdx = -2
		ctrl.saveMCPServersToConfig()
		ctrl.modalRev.Bump()
		ctrl.mcpRev.Bump()
		uikit.BumpChrome()
		ctrl.toast(i18n.T("t_modals_mcp_toast_saved"), existing.Name, "success")
		return
	}
	srv := appcfg.MCPServerConfig{
		ID:            strings.ToLower(strings.ReplaceAll(name, " ", "_")),
		Name:          name,
		Transport:     firstNonEmpty(ctrl.mcpModal.Transport, "stdio"),
		Command:       strings.TrimSpace(ctrl.mcpModal.Command),
		Args:          parsedArgs,
		URL:           strings.TrimSpace(ctrl.mcpModal.URL),
		Env:           parsedEnv,
		Headers:       parsedHeaders,
		EnabledAgents: map[string]bool{"claude": true, "codex": true},
	}
	ctrl.mcpServers = append(ctrl.mcpServers, srv)
	ctrl.closeMCPModal()
	st.ModalHydratedOpen = false
	st.ModalHydratedIdx = -2
	ctrl.saveMCPServersToConfig()
	ctrl.modalRev.Bump()
	ctrl.mcpRev.Bump()
	uikit.BumpChrome()
	ctrl.toast(i18n.T("t_modals_mcp_toast_saved"), srv.Name, "success")
}

// --- MCP Import / Sync / Audit / Delete / Paste / Templates ---

func (ctrl *Controller) importMCPAsync() {
	if ctrl.isDemo() {
		ctrl.toast(i18n.T("t_mcp_toast_demo_mode"), i18n.Tf("t_mcp_toast_demo_loaded", i18n.Args{"count": len(ctrl.mcpServers)}), "info")
		return
	}
	envs := append([]envscan.Environment(nil), ctrl.environments()...)
	go func() {
		found, err := syncmgr.ImportAllMCPServers(envs)
		for i := range found {
			found[i].Env = protectMCPMap(found[i].Env)
			found[i].Headers = protectMCPMap(found[i].Headers)
		}
		ctrl.updateUI(func() {
			if err != nil {
				ctrl.toast(i18n.T("t_mcp_toast_import_warn"), i18n.FormatError(err), "warning")
			}
			if len(found) == 0 {
				ctrl.toast(i18n.T("t_mcp_toast_import_empty_title"), i18n.T("t_mcp_toast_import_empty_desc"), "info")
				return
			}
			merged, added, updated := syncmgr.MergeMCPServers(ctrl.mcpServers, found)
			ctrl.mcpServers = merged
			ctrl.saveMCPServersToConfig()
			ctrl.toast(
				i18n.T("t_mcp_toast_import_done_title"),
				i18n.Tf("t_mcp_toast_import_merged_desc", i18n.Args{"added": added, "updated": updated, "total": len(merged)}),
				"success",
			)
		})
	}()
}

func (ctrl *Controller) syncSingleMCPAsync(srv appcfg.MCPServerConfig, agentID string, enabled bool) {
	env := ctrl.mcpSelectedTargetEnv()
	if ctrl.isDemo() {
		action := i18n.T("t_mcp_action_sync_enable")
		if !enabled {
			action = i18n.T("t_mcp_action_remove")
		}
		ctrl.toast(i18n.T("t_mcp_toast_demo_sync"), i18n.Tf("t_mcp_toast_demo_sync_desc", i18n.Args{
			"server": srv.Name,
			"agent":  shortAgentName(agentID) + " (" + shortEnvChipLabel(env) + ")",
			"action": action,
		}), "success")
		return
	}
	snapDir := ctrl.snapDir()
	dataDir := ctrl.dataDir()
	maxSnaps := ctrl.cfg().EffectiveMaxSnapshots()
	srvCopy := deepCloneMCPServer(srv)
	go func() {
		rep := syncmgr.SyncMCPServerToAgent(srvCopy, agentID, env, enabled, snapDir, maxSnaps)
		var savedRec *appcfg.ChangeRecord
		if rep.Success && rep.Action != "skip" && rep.TargetPath != "" {
			verb := i18n.T("t_mcp_verb_enable")
			if !enabled {
				verb = i18n.T("t_mcp_verb_remove")
			}
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "mcp",
				Action:       i18n.T("t_history_action_mcp_sync"),
				ActionCode:   "mcp_sync",
				AgentID:      agentID,
				AgentName:    shortAgentName(agentID),
				EnvID:        env.ID,
				EnvLabel:     env.Label,
				TargetPath:   rep.TargetPath,
				SnapshotPath: rep.SnapshotPath,
				Files:        []appcfg.RollbackFileEntry{rep.RollbackEntry()},
				Summary: i18n.Tf("t_mcp_changelog_single_summary", i18n.Args{
					"verb":      verb,
					"name":      srvCopy.Name,
					"transport": firstNonEmpty(srvCopy.Transport, "stdio"),
				}),
				CanRollback: !rep.ExistedBefore || rep.SnapshotPath != "",
			})
			savedRec = &rec
		}
		var reloadPlan *registry.ClientReloadPlan
		if rep.Success && rep.Action != "skip" && rep.TargetPath != "" && (ctrl.host == nil || !ctrl.host.DisableDesktop()) {
			pl := registry.EvaluateClientReload(registry.ClientReloadRequest{
				AgentID:      agentID,
				AgentName:    shortAgentName(agentID),
				Env:          env,
				ChangeKind:   registry.ChangeKindMCP,
				ChangedAt:    time.Now(),
				WrittenPaths: []string{rep.TargetPath},
			})
			reloadPlan = &pl
		}
		ctrl.updateUI(func() {
			if !rep.Success {
				ctrl.toast(i18n.T("t_mcp_toast_sync_failed"), rep.AgentID+": "+rep.Error, "error")
				return
			}
			if savedRec != nil {
				ctrl.recordChange(*savedRec)
			}
			ctrl.toast(i18n.T("t_mcp_toast_sync_ok"), fmt.Sprintf("%s -> %s (%s)", srvCopy.Name, shortAgentName(agentID), shortEnvChipLabel(env)), "success")
			if reloadPlan != nil {
				if reloadPort, ok := host.UseService[registry.ClientReloadPort](ctrl.host); ok && reloadPort != nil {
					reloadPort.PromptClientReload(*reloadPlan)
				}
			}
		})
	}()
}

func (ctrl *Controller) collectMCPSyncRisks(servers []appcfg.MCPServerConfig) []mcpSyncRiskItem {
	st := ctrl.ensureMCPSecUI()
	var risky []mcpSyncRiskItem
	for _, srv := range servers {
		if srv.Disabled {
			continue
		}
		key := firstNonEmpty(srv.ID, srv.Name)
		if res, ok := st.AuditResults[key]; ok && syncmgr.HasHighMCPAuditSecurityRisks(res) {
			risky = append(risky, mcpSyncRiskItem{
				ServerID:   key,
				ServerName: firstNonEmpty(srv.Name, key),
				Summary:    formatMCPAuditRiskSummary(res),
			})
		}
	}
	return risky
}

func buildDemoMCPSyncPlan(servers []appcfg.MCPServerConfig, env envscan.Environment, agents []string) syncmgr.MCPSyncPlan {
	locked := make([]appcfg.MCPServerConfig, len(servers))
	for i, srv := range servers {
		locked[i] = deepCloneMCPServer(srv)
	}
	plan := syncmgr.MCPSyncPlan{
		EnvID:    env.ID,
		EnvLabel: firstNonEmpty(env.Label, env.ID),
		Env:      env,
		Agents:   append([]string(nil), agents...),
		Servers:  locked,
	}
	byAgentMap := make(map[string]*syncmgr.MCPAgentSyncPlan)
	for _, srv := range locked {
		if srv.Disabled {
			continue
		}
		srvID := firstNonEmpty(srv.ID, srv.Name)
		srvName := firstNonEmpty(srv.Name, srvID)
		for _, agID := range agents {
			if !srv.EnabledAgents[agID] {
				continue
			}
			targetPath, _, _ := syncmgr.MCPTargetPath(agID, env)
			item := syncmgr.MCPPlannedItem{
				AgentID:    agID,
				AgentName:  shortAgentName(agID),
				TargetPath: targetPath,
				ServerID:   srvID,
				ServerName: srvName,
				Action:     syncmgr.MCPPlanAdd,
			}
			plan.Adds = append(plan.Adds, item)
			agPlan, ok := byAgentMap[agID]
			if !ok {
				agPlan = &syncmgr.MCPAgentSyncPlan{
					AgentID:    agID,
					AgentName:  shortAgentName(agID),
					TargetPath: targetPath,
				}
				byAgentMap[agID] = agPlan
			}
			agPlan.Adds = append(agPlan.Adds, item)
		}
	}
	for _, agID := range agents {
		if agPlan, ok := byAgentMap[agID]; ok {
			plan.ByAgent = append(plan.ByAgent, *agPlan)
		}
	}
	return plan
}

// OpenSyncAllMCPPreview computes a read-only sync diff plan in the background and opens the preview confirmation modal.
func (ctrl *Controller) OpenSyncAllMCPPreview() {
	env := ctrl.mcpSelectedTargetEnv()
	agents := syncmgr.SupportedMCPAgents()
	servers := make([]appcfg.MCPServerConfig, 0, len(ctrl.mcpServers))
	for _, srv := range ctrl.mcpServers {
		servers = append(servers, deepCloneMCPServer(srv))
	}
	risky := ctrl.collectMCPSyncRisks(servers)
	seq := ctrl.syncPreview.PlanSeq + 1

	if ctrl.isDemo() {
		ctrl.syncPreview = mcpSyncPreviewModalState{
			Open:            true,
			Loading:         false,
			Executing:       false,
			PlanSeq:         seq,
			Env:             env,
			Plan:            buildDemoMCPSyncPlan(servers, env, agents),
			IncludeRemovals: false,
			RiskyServers:    risky,
		}
		ctrl.modalRev.Bump()
		return
	}

	ctrl.syncPreview = mcpSyncPreviewModalState{
		Open:            true,
		Loading:         true,
		Executing:       false,
		PlanSeq:         seq,
		Env:             env,
		IncludeRemovals: false,
		RiskyServers:    risky,
	}
	ctrl.modalRev.Bump()

	go func() {
		plan := syncmgr.PlanSyncAllMCP(servers, env, agents)
		ctrl.updateUI(func() {
			if !ctrl.syncPreview.Open || ctrl.syncPreview.PlanSeq != seq {
				return
			}
			ctrl.syncPreview.Loading = false
			ctrl.syncPreview.Plan = plan
		})
	}()
}

// commitSyncAllMCPPreview executes the locked preview plan with the explicit RemoveUnchecked choice.
func (ctrl *Controller) commitSyncAllMCPPreview() {
	st := &ctrl.syncPreview
	if !st.Open || st.Loading || st.Executing {
		return
	}
	plan := st.Plan
	removeUnchecked := st.IncludeRemovals && plan.HasRemovals()
	st.Open = false
	st.Executing = false
	ctrl.modalRev.Bump()
	ctrl.executeSyncAllMCPPlanAsync(plan, removeUnchecked)
}

func (ctrl *Controller) executeSyncAllMCPPlanAsync(plan syncmgr.MCPSyncPlan, removeUnchecked bool) {
	env := plan.Env
	if env.ID == "" {
		env = ctrl.mcpSelectedTargetEnv()
		plan.Env = env
	}
	if ctrl.isDemo() {
		ctrl.toast(i18n.T("t_mcp_toast_demo_sync_all"), i18n.Tf("t_mcp_toast_demo_sync_all_desc", i18n.Args{"count": len(plan.Servers)}), "success")
		return
	}
	servers := make([]appcfg.MCPServerConfig, 0, len(plan.Servers))
	for _, s := range plan.Servers {
		servers = append(servers, deepCloneMCPServer(s))
	}
	agents := append([]string(nil), plan.Agents...)
	if len(agents) == 0 {
		agents = syncmgr.SupportedMCPAgents()
	}
	lockedPlan := plan
	lockedPlan.Env = env
	lockedPlan.Servers = servers
	lockedPlan.Agents = agents
	lockedPlan.Removes = append([]syncmgr.MCPPlannedItem(nil), plan.Removes...)
	seq := ctrl.syncPreview.PlanSeq
	snapDir := ctrl.snapDir()
	dataDir := ctrl.dataDir()
	maxSnaps := ctrl.cfg().EffectiveMaxSnapshots()
	go func() {
		reports := syncmgr.ExecuteMCPSyncPlan(lockedPlan, snapDir, maxSnaps, removeUnchecked)
		if len(reports) == 1 && reports[0].Action == "conflict" {
			ctrl.updateUI(func() {
				ctrl.toast(i18n.T("t_mcp_toast_sync_failed"), reports[0].Error, "warning")
				if ctrl.syncPreview.PlanSeq == seq && !ctrl.syncPreview.Open && ctrl.mcpSelectedTargetEnv().ID == env.ID {
					ctrl.OpenSyncAllMCPPreview()
				}
			})
			return
		}
		okCnt, failCnt := 0, 0
		var firstErr string
		loggedTargets := map[string]bool{}
		for _, r := range reports {
			if r.Success && r.Action == "skip" {
				continue
			}
			if r.Success {
				okCnt++
				targetKey := r.AgentID + "\x00" + r.TargetPath
				if r.TargetPath != "" && !loggedTargets[targetKey] {
					loggedTargets[targetKey] = true
					_, _ = appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
						Category:     "mcp",
						Action:       i18n.T("t_history_action_mcp_sync_all"),
						ActionCode:   "mcp_sync_all",
						AgentID:      r.AgentID,
						AgentName:    shortAgentName(r.AgentID),
						EnvID:        env.ID,
						EnvLabel:     env.Label,
						TargetPath:   r.TargetPath,
						SnapshotPath: r.SnapshotPath,
						Files:        []appcfg.RollbackFileEntry{r.RollbackEntry()},
						Summary:      i18n.Tf("t_mcp_changelog_all_summary", i18n.Args{"count": len(servers)}),
						CanRollback:  !r.ExistedBefore || r.SnapshotPath != "",
					})
				}
			} else {
				failCnt++
				if firstErr == "" {
					firstErr = r.AgentID + ": " + r.Error
				}
			}
		}
		var subReqs []registry.ClientReloadRequest
		checkedReloadAgents := map[string]bool{}
		now := time.Now()
		if ctrl.host == nil || !ctrl.host.DisableDesktop() {
			for _, r := range reports {
				if !r.Success || r.Action == "skip" || r.TargetPath == "" || checkedReloadAgents[r.AgentID] {
					continue
				}
				checkedReloadAgents[r.AgentID] = true
				subReqs = append(subReqs, registry.ClientReloadRequest{
					AgentID:      r.AgentID,
					AgentName:    shortAgentName(r.AgentID),
					Env:          env,
					ChangeKind:   registry.ChangeKindMCP,
					ChangedAt:    now,
					WrittenPaths: []string{r.TargetPath},
				})
			}
		}
		var mergedReload *registry.ClientReloadPlan
		if len(subReqs) > 0 {
			m := registry.EvaluateClientReload(registry.ClientReloadRequest{
				AgentID:     "mcp_sync_all",
				AgentName:   "MCP",
				Env:         env,
				ChangeKind:  registry.ChangeKindMCP,
				ChangedAt:   now,
				SubRequests: subReqs,
			})
			if m.ShouldPromptModal() {
				mergedReload = &m
			}
		}
		ctrl.updateUI(func() {
			if ctrl.host != nil {
				ctrl.host.RefreshChangeLogs()
			}
			if failCnt > 0 {
				ctrl.toast(i18n.T("t_mcp_toast_sync_partial_failed"), i18n.Tf("t_mcp_toast_sync_partial_failed_desc", i18n.Args{
					"ok":   okCnt,
					"fail": failCnt,
					"err":  firstErr,
				}), "warning")
			} else if okCnt == 0 {
				ctrl.toast(i18n.T("t_mcp_toast_sync_all_up_to_date"), i18n.Tf("t_mcp_toast_sync_all_up_to_date_desc", i18n.Args{
					"env": shortEnvChipLabel(env),
				}), "info")
			} else {
				ctrl.toast(i18n.T("t_mcp_toast_sync_all_done"), i18n.Tf("t_mcp_toast_sync_all_done_desc", i18n.Args{"count": okCnt}), "success")
			}
			if mergedReload != nil {
				if reloadPort, ok := host.UseService[registry.ClientReloadPort](ctrl.host); ok && reloadPort != nil {
					reloadPort.PromptClientReload(*mergedReload)
				}
			}
		})
	}()
}

func (ctrl *Controller) auditSingleMCPAsync(srv appcfg.MCPServerConfig) {
	st := ctrl.ensureMCPSecUI()
	key := firstNonEmpty(srv.ID, srv.Name)
	if key == "" || st.AuditBusy[key] {
		return
	}
	if ctrl.isDemo() {
		res := demoMCPAuditResult(srv)
		st.AuditResults[key] = res
		ctrl.toast(
			i18n.T("t_mcp_audit_toast_single_done"),
			i18n.Tf("t_mcp_audit_toast_single_desc", i18n.Args{
				"name":    srv.Name,
				"latency": res.LatencyMs,
				"tools":   res.ToolCount,
				"tokens":  res.EstimatedContextTokens,
			}),
			"success",
		)
		return
	}
	st.AuditBusy[key] = true
	srvCopy := deepCloneMCPServer(srv)
	fpPath := ctrl.mcpFingerprintsPath()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		res := syncmgr.AuditMCPServer(ctx, srvCopy)
		_ = syncmgr.EvaluateAndRecordMCPFingerprint(fpPath, &res)
		ctrl.updateUI(func() {
			cur := ctrl.ensureMCPSecUI()
			delete(cur.AuditBusy, key)
			if prev, hadPrev := cur.AuditResults[key]; hadPrev {
				preserveUnresolvedAuditRisks(prev, &res)
			}
			cur.AuditResults[key] = res
			if res.Reachable {
				kind := "success"
				if syncmgr.HasHighMCPAuditSecurityRisks(res) {
					kind = "error"
				} else if res.HighContextWarning || len(res.SecurityFindings) > 0 {
					kind = "warning"
				}
				if res.RugPullDetected {
					ctrl.toast(
						i18n.T("t_mcp_sec_rug_pull_toast_title"),
						i18n.Tf("t_mcp_sec_rug_pull_toast_desc", i18n.Args{
							"name": srvCopy.Name,
							"diff": strings.Join(res.RugPullDiff[:min(len(res.RugPullDiff), 3)], "; "),
						}),
						"error",
					)
				} else {
					ctrl.toast(
						i18n.T("t_mcp_audit_toast_single_done"),
						i18n.Tf("t_mcp_audit_toast_single_desc", i18n.Args{
							"name":    srvCopy.Name,
							"latency": res.LatencyMs,
							"tools":   res.ToolCount,
							"tokens":  res.EstimatedContextTokens,
						}),
						kind,
					)
				}
			} else {
				ctrl.toast(i18n.T("t_mcp_audit_toast_single_fail"), srvCopy.Name+": "+res.Error, "error")
			}
		})
	}()
}

func (ctrl *Controller) auditAllMCPAsync() {
	st := ctrl.ensureMCPSecUI()
	if st.AuditAllBusy || len(ctrl.mcpServers) == 0 {
		return
	}
	if ctrl.isDemo() {
		okCnt, warnCnt := 0, 0
		for _, srv := range ctrl.mcpServers {
			r := demoMCPAuditResult(srv)
			st.AuditResults[firstNonEmpty(srv.ID, srv.Name)] = r
			if r.Reachable {
				okCnt++
			}
			if r.HighContextWarning {
				warnCnt++
			}
		}
		ctrl.toast(
			i18n.T("t_mcp_audit_toast_all_done"),
			i18n.Tf("t_mcp_audit_toast_all_desc", i18n.Args{"ok": okCnt, "total": len(ctrl.mcpServers), "warn": warnCnt}),
			"success",
		)
		return
	}
	st.AuditAllBusy = true
	servers := make([]appcfg.MCPServerConfig, 0, len(ctrl.mcpServers))
	for _, s := range ctrl.mcpServers {
		servers = append(servers, deepCloneMCPServer(s))
	}
	fpPath := ctrl.mcpFingerprintsPath()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		results := syncmgr.AuditAllMCPServers(ctx, servers)
		_ = syncmgr.EvaluateAndRecordMCPFingerprintsBatch(fpPath, results)
		ctrl.updateUI(func() {
			cur := ctrl.ensureMCPSecUI()
			cur.AuditAllBusy = false
			okCnt, warnCnt, secCnt := 0, 0, 0
			for k, r := range results {
				if prev, hadPrev := cur.AuditResults[k]; hadPrev {
					preserveUnresolvedAuditRisks(prev, &r)
				}
				cur.AuditResults[k] = r
				if r.Reachable {
					okCnt++
				}
				if r.HighContextWarning {
					warnCnt++
				}
				if syncmgr.HasHighMCPAuditSecurityRisks(r) {
					secCnt++
				}
			}
			kind := "success"
			if secCnt > 0 {
				kind = "error"
			} else if warnCnt > 0 || okCnt < len(servers) {
				kind = "warning"
			}
			ctrl.toast(
				i18n.T("t_mcp_audit_toast_all_done"),
				i18n.Tf("t_mcp_audit_toast_all_desc", i18n.Args{"ok": okCnt, "total": len(servers), "warn": warnCnt + secCnt}),
				kind,
			)
		})
	}()
}

func demoMCPAuditResult(srv appcfg.MCPServerConfig) syncmgr.MCPAuditResult {
	lower := strings.ToLower(srv.Name)
	tools := 6
	tokens := 720
	latency := int64(24)
	if strings.Contains(lower, "playwright") || strings.Contains(lower, "github") {
		tools = 24
		tokens = 2640
		latency = 42
	} else if srv.Transport == "http" || srv.Transport == "sse" {
		tools = 4
		tokens = 480
		latency = 86
	}
	return syncmgr.MCPAuditResult{
		ServerID:               firstNonEmpty(srv.ID, srv.Name),
		ServerName:             srv.Name,
		Transport:              firstNonEmpty(srv.Transport, "stdio"),
		Reachable:              true,
		LatencyMs:              latency,
		ToolCount:              tools,
		EstimatedContextTokens: tokens,
		HighContextWarning:     tokens > syncmgr.HighContextTokensThreshold,
		CheckedAt:              time.Now().UTC(),
	}
}

func (ctrl *Controller) syncMCPServerAcrossEnabledAsync(srv appcfg.MCPServerConfig, enabled bool, isDelete bool) {
	env := ctrl.mcpSelectedTargetEnv()
	var targets []string
	for _, agID := range syncmgr.SupportedMCPAgents() {
		if srv.EnabledAgents[agID] {
			targets = append(targets, agID)
		}
	}
	if len(targets) == 0 {
		if isDelete {
			ctrl.toast(i18n.T("t_mcp_toast_removed"), srv.Name, "info")
		}
		return
	}
	if ctrl.isDemo() {
		if isDelete {
			ctrl.toast(i18n.T("t_mcp_toast_removed_synced"), i18n.Tf("t_mcp_toast_removed_synced_desc", i18n.Args{"name": srv.Name, "count": len(targets), "env": shortEnvChipLabel(env)}), "info")
		} else {
			ctrl.toast(i18n.T("t_mcp_toast_toggle_synced"), i18n.Tf("t_mcp_toast_toggle_synced_desc", i18n.Args{"name": srv.Name, "count": len(targets), "env": shortEnvChipLabel(env)}), "success")
		}
		return
	}

	snapDir := ctrl.snapDir()
	dataDir := ctrl.dataDir()
	maxSnaps := ctrl.cfg().EffectiveMaxSnapshots()
	srvCopy := deepCloneMCPServer(srv)
	go func() {
		okCnt, failCnt := 0, 0
		var firstErr string
		var records []appcfg.ChangeRecord
		verb := i18n.T("t_mcp_verb_enable")
		if !enabled {
			verb = i18n.T("t_mcp_verb_remove")
		}
		for _, agID := range targets {
			rep := syncmgr.SyncMCPServerToAgent(srvCopy, agID, env, enabled, snapDir, maxSnaps)
			if rep.Success && rep.Action == "skip" {
				continue
			}
			if rep.Success {
				okCnt++
				if rep.TargetPath != "" {
					rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
						Category:     "mcp",
						Action:       i18n.T("t_history_action_mcp_sync"),
						ActionCode:   "mcp_sync",
						AgentID:      agID,
						AgentName:    shortAgentName(agID),
						EnvID:        env.ID,
						EnvLabel:     env.Label,
						TargetPath:   rep.TargetPath,
						SnapshotPath: rep.SnapshotPath,
						Files:        []appcfg.RollbackFileEntry{rep.RollbackEntry()},
						Summary: i18n.Tf("t_mcp_changelog_single_summary", i18n.Args{
							"verb":      verb,
							"name":      srvCopy.Name,
							"transport": firstNonEmpty(srvCopy.Transport, "stdio"),
						}),
						CanRollback: !rep.ExistedBefore || rep.SnapshotPath != "",
					})
					records = append(records, rec)
				}
			} else {
				failCnt++
				if firstErr == "" {
					firstErr = rep.AgentID + ": " + rep.Error
				}
			}
		}
		ctrl.updateUI(func() {
			for _, rec := range records {
				ctrl.recordChange(rec)
			}
			if failCnt > 0 {
				ctrl.toast(i18n.T("t_mcp_toast_sync_partial_failed"), i18n.Tf("t_mcp_toast_sync_partial_failed_desc", i18n.Args{"ok": okCnt, "fail": failCnt, "err": firstErr}), "warning")
				return
			}
			if isDelete {
				ctrl.toast(i18n.T("t_mcp_toast_removed_synced"), i18n.Tf("t_mcp_toast_removed_synced_desc", i18n.Args{"name": srvCopy.Name, "count": okCnt, "env": shortEnvChipLabel(env)}), "info")
			} else {
				ctrl.toast(i18n.T("t_mcp_toast_toggle_synced"), i18n.Tf("t_mcp_toast_toggle_synced_desc", i18n.Args{"name": srvCopy.Name, "count": okCnt, "env": shortEnvChipLabel(env)}), "success")
			}
		})
	}()
}

func (ctrl *Controller) confirmDeleteMCPServer(idx int) {
	if idx < 0 || idx >= len(ctrl.mcpServers) {
		return
	}
	srv := ctrl.mcpServers[idx]
	env := ctrl.mcpSelectedTargetEnv()
	enabledCount := 0
	for _, en := range srv.EnabledAgents {
		if en {
			enabledCount++
		}
	}
	ctrl.confirm(host.ConfirmSpec{
		Title: i18n.T("t_mcp_confirm_del_title"),
		Message: i18n.Tf("t_mcp_confirm_del_msg", i18n.Args{
			"name":  srv.Name,
			"count": enabledCount,
			"env":   shortEnvChipLabel(env),
		}),
		ConfirmLabel: i18n.T("t_mcp_btn_delete"),
		Danger:       true,
		OnConfirm: func() {
			targetIdx := -1
			for i := range ctrl.mcpServers {
				if ctrl.mcpServers[i].ID == srv.ID && ctrl.mcpServers[i].Name == srv.Name {
					targetIdx = i
					break
				}
			}
			if targetIdx < 0 {
				return
			}
			removed := ctrl.mcpServers[targetIdx]
			ctrl.mcpServers = append(ctrl.mcpServers[:targetIdx], ctrl.mcpServers[targetIdx+1:]...)
			if ctrl.secUI != nil {
				delete(ctrl.secUI.AuditResults, firstNonEmpty(removed.ID, removed.Name))
			}
			ctrl.saveMCPServersToConfig()
			ctrl.syncMCPServerAcrossEnabledAsync(removed, false, true)
			ctrl.mcpRev.Bump()
			uikit.BumpChrome()
		},
	})
}

func (ctrl *Controller) commitMCPPasteModal() {
	st := ctrl.ensureMCPSecUI()
	parsed, err := syncmgr.ParseMCPJSONSnippet(st.PasteRawText)
	if err != nil {
		st.PasteErrMsg = i18n.FormatError(err)
		ctrl.modalRev.Bump()
		return
	}
	for i := range parsed {
		parsed[i].Env = protectMCPMap(parsed[i].Env)
		parsed[i].Headers = protectMCPMap(parsed[i].Headers)
	}
	merged, added, updated := syncmgr.MergeMCPServers(ctrl.mcpServers, parsed)
	ctrl.mcpServers = merged
	ctrl.saveMCPServersToConfig()
	st.PasteModalOpen = false
	st.PasteRawText = ""
	st.PasteErrMsg = ""
	ctrl.modalRev.Bump()
	ctrl.mcpRev.Bump()
	uikit.BumpChrome()
	ctrl.toast(
		i18n.T("t_mcp_paste_toast_done"),
		i18n.Tf("t_mcp_paste_toast_desc", i18n.Args{"added": added, "updated": updated}),
		"success",
	)
}

func (ctrl *Controller) addMCPFromTemplate(tpl syncmgr.MCPTemplate) {
	st := ctrl.ensureMCPSecUI()
	for i, existing := range ctrl.mcpServers {
		if strings.EqualFold(existing.ID, tpl.Server.ID) || strings.EqualFold(existing.Name, tpl.Server.Name) {
			st.TemplateModalOpen = false
			ctrl.openMCPEditor(i)
			ctrl.modalRev.Bump()
			ctrl.toast(i18n.T("t_mcp_tpl_toast_exists"), tpl.Name, "info")
			return
		}
	}
	srv := tpl.Server
	if srv.Env != nil {
		srv.Env = protectMCPMap(cloneStringMap(srv.Env))
	}
	if srv.Headers != nil {
		srv.Headers = protectMCPMap(cloneStringMap(srv.Headers))
	}
	if srv.EnabledAgents != nil {
		cp := make(map[string]bool, len(srv.EnabledAgents))
		for k, v := range srv.EnabledAgents {
			cp[k] = v
		}
		srv.EnabledAgents = cp
	}
	ctrl.mcpServers = append(ctrl.mcpServers, srv)
	newIdx := len(ctrl.mcpServers) - 1
	ctrl.saveMCPServersToConfig()
	st.TemplateModalOpen = false
	ctrl.modalRev.Bump()
	ctrl.mcpRev.Bump()
	uikit.BumpChrome()
	ctrl.toast(i18n.T("t_mcp_tpl_toast_added"), tpl.Name, "success")
	if len(tpl.RequiredEnv) > 0 {
		ctrl.openMCPEditor(newIdx)
		ctrl.modalRev.Bump()
	}
}

// --- Skills Create / Delete / Distribute ---

func (ctrl *Controller) openNewSkillModal() {
	st := ctrl.ensureMCPSecUI()
	st.NewSkillOpen = true
	if st.NewSkillAgent == "" {
		st.NewSkillAgent = "agents"
	}
	if st.NewSkillEnvID == "" {
		st.NewSkillEnvID = ctrl.primaryTargetEnv().ID
	}
	st.NewSkillDirName = ""
	st.NewSkillName = ""
	st.NewSkillDesc = ""
	st.NewSkillBody = ""
	st.NewSkillErr = ""
	ctrl.modalRev.Bump()
}

func (ctrl *Controller) commitNewSkillModal() {
	st := ctrl.ensureMCPSecUI()
	dirName := strings.TrimSpace(st.NewSkillDirName)
	if dirName == "" {
		st.NewSkillErr = i18n.T("t_rules_skill_err_dir_required")
		ctrl.modalRev.Bump()
		return
	}
	env := ctrl.targetEnvByID(st.NewSkillEnvID)
	agentID := firstNonEmpty(st.NewSkillAgent, "agents")
	displayName := firstNonEmpty(strings.TrimSpace(st.NewSkillName), dirName)
	desc := strings.TrimSpace(st.NewSkillDesc)
	body := strings.TrimSpace(st.NewSkillBody)

	if ctrl.isDemo() {
		newSk := syncmgr.SkillEntry{
			ID:          fmt.Sprintf("%s:%s:%s", env.ID, agentID, dirName),
			Name:        displayName,
			Description: desc,
			AgentID:     agentID,
			AgentName:   shortAgentName(agentID),
			EnvID:       env.ID,
			EnvLabel:    shortEnvChipLabel(env),
			DirPath:     filepath.Join(env.HomeDir, ".agents", "skills", dirName),
			SkillMDPath: filepath.Join(env.HomeDir, ".agents", "skills", dirName, "SKILL.md"),
			Content:     firstNonEmpty(body, "# "+displayName),
			ModTime:     time.Now().UTC(),
		}
		ctrl.skills = append([]syncmgr.SkillEntry{newSk}, ctrl.skills...)
		ctrl.selectedSkillID = newSk.ID
		st.NewSkillOpen = false
		ctrl.modalRev.Bump()
		ctrl.skillsRev.Bump()
		ctrl.rulesRev.Bump()
		uikit.BumpChrome()
		ctrl.toast(i18n.T("t_rules_skill_toast_created"), displayName, "success")
		return
	}

	st.NewSkillOpen = false
	ctrl.modalRev.Bump()
	go func() {
		createdPath, err := syncmgr.CreateSkillFile(agentID, env, dirName, displayName, desc, body)
		ctrl.updateUI(func() {
			if err != nil {
				ctrl.toast(i18n.T("t_rules_skill_toast_create_failed"), i18n.FormatError(err), "error")
				return
			}
			ctrl.toast(i18n.T("t_rules_skill_toast_created"), createdPath, "success")
			ctrl.refreshLocalDiscoveryAsync()
		})
	}()
}

func (ctrl *Controller) confirmDeleteSkill(sk syncmgr.SkillEntry) {
	ctrl.confirm(host.ConfirmSpec{
		Title: i18n.T("t_rules_skill_del_title"),
		Message: i18n.Tf("t_rules_skill_del_msg", i18n.Args{
			"name": sk.Name,
			"path": sk.DirPath,
		}),
		ConfirmLabel: i18n.T("t_rules_skill_btn_delete"),
		Danger:       true,
		OnConfirm: func() {
			if ctrl.isDemo() {
				next := make([]syncmgr.SkillEntry, 0, len(ctrl.skills))
				for _, item := range ctrl.skills {
					if item.ID != sk.ID {
						next = append(next, item)
					}
				}
				ctrl.skills = next
				ctrl.reconcileRulesSelection()
				ctrl.toast(i18n.T("t_rules_skill_toast_deleted"), sk.Name, "info")
				ctrl.skillsRev.Bump()
				ctrl.rulesRev.Bump()
				uikit.BumpChrome()
				return
			}
			env := ctrl.targetEnvByID(sk.EnvID)
			go func() {
				err := syncmgr.DeleteSkillDir(sk, env)
				ctrl.updateUI(func() {
					if err != nil {
						ctrl.toast(i18n.T("t_rules_skill_toast_delete_failed"), i18n.FormatError(err), "error")
						return
					}
					ctrl.toast(i18n.T("t_rules_skill_toast_deleted"), sk.Name, "info")
					ctrl.refreshLocalDiscoveryAsync()
				})
			}()
		},
	})
}

func (ctrl *Controller) distributeStagedSkillAsync(snap *syncmgr.StagedSkillSnapshot, sk syncmgr.SkillEntry, targetAgent string, targetEnv envscan.Environment, preferLink bool) {
	if ctrl.isDemo() || snap == nil {
		if snap != nil {
			snap.Cleanup()
		}
		ctrl.distributeSkillAsync(sk, targetAgent, targetEnv, preferLink)
		return
	}
	go func() {
		defer snap.Cleanup()
		dst, mode, err := syncmgr.DistributeStagedSkill(snap, targetAgent, targetEnv, preferLink)
		ctrl.updateUI(func() {
			if err != nil {
				ctrl.toast(i18n.T("t_rules_toast_copy_skill_failed"), i18n.FormatError(err), "error")
				return
			}
			modeLabel := i18n.T("t_rules_skill_mode_copy")
			if mode == "symlink" {
				modeLabel = i18n.T("t_rules_skill_mode_link")
			}
			ctrl.toast(
				i18n.T("t_rules_toast_copy_skill_done"),
				fmt.Sprintf("[%s] %s", modeLabel, dst),
				"success",
			)
			ctrl.refreshLocalDiscoveryAsync()
		})
	}()
}

func (ctrl *Controller) distributeSkillAsync(sk syncmgr.SkillEntry, targetAgent string, targetEnv envscan.Environment, preferLink bool) {
	if ctrl.isDemo() {
		mode := i18n.T("t_rules_skill_mode_copy")
		if preferLink && sk.EnvID == targetEnv.ID && targetAgent != "agents" {
			mode = i18n.T("t_rules_skill_mode_link")
		}
		ctrl.toast(i18n.T("t_rules_toast_demo_copy_done"), fmt.Sprintf("%s -> %s (%s · %s)", sk.Name, shortAgentName(targetAgent), shortEnvChipLabel(targetEnv), mode), "success")
		return
	}
	go func() {
		dst, mode, err := syncmgr.DistributeSkillViaLink(sk, targetAgent, targetEnv, preferLink)
		ctrl.updateUI(func() {
			if err != nil {
				ctrl.toast(i18n.T("t_rules_toast_copy_skill_failed"), i18n.FormatError(err), "error")
				return
			}
			modeLabel := i18n.T("t_rules_skill_mode_copy")
			if mode == "symlink" {
				modeLabel = i18n.T("t_rules_skill_mode_link")
			}
			ctrl.toast(
				i18n.T("t_rules_toast_copy_skill_done"),
				fmt.Sprintf("[%s] %s", modeLabel, dst),
				"success",
			)
			ctrl.refreshLocalDiscoveryAsync()
		})
	}()
}

// --- Project Assets ---

func (ctrl *Controller) projectFoldersSignature() string {
	parts := make([]string, 0, len(ctrl.folders))
	for _, f := range ctrl.folders {
		parts = append(parts, filepath.Clean(f.Path))
	}
	return strings.Join(parts, "\x00")
}

func (ctrl *Controller) ensureProjectAssetsLoaded(force bool) {
	ctrl.loadWorkspaceFoldersFromDisk()
	st := ctrl.ensureMCPSecUI()
	sig := ctrl.projectFoldersSignature()
	if !force && (st.ProjectAssetsBusy || st.ProjectAssetsSig == sig) {
		return
	}
	st.ProjectAssetsSig = sig
	if len(ctrl.folders) == 0 {
		st.ProjectAssets = map[string]syncmgr.ProjectAssetsReport{}
		st.SelectedProjectDir = ""
		return
	}
	if st.SelectedProjectDir == "" {
		st.SelectedProjectDir = ctrl.folders[0].Path
	}

	if ctrl.isDemo() {
		next := make(map[string]syncmgr.ProjectAssetsReport, len(ctrl.folders))
		for _, f := range ctrl.folders {
			rep := syncmgr.ProjectAssetsReport{
				ProjectDir:   f.Path,
				ProjectName:  firstNonEmpty(f.Name, filepath.Base(f.Path)),
				ExistingCnt:  3,
				RuleCount:    2,
				SkillCount:   1,
				HasMCPConfig: false,
				Assets: []syncmgr.ProjectAsset{
					{ID: f.Path + ":CLAUDE.md", Kind: "rule", AgentID: "claude", Name: "CLAUDE.md", RelPath: "CLAUDE.md", AbsPath: filepath.Join(f.Path, "CLAUDE.md"), Exists: true, Size: 1820},
					{ID: f.Path + ":AGENTS.md", Kind: "rule", AgentID: "codex", Name: "AGENTS.md", RelPath: "AGENTS.md", AbsPath: filepath.Join(f.Path, "AGENTS.md"), Exists: true, Size: 2450},
					{ID: f.Path + ":GEMINI.md", Kind: "rule", AgentID: "gemini", Name: "GEMINI.md", RelPath: "GEMINI.md", AbsPath: filepath.Join(f.Path, "GEMINI.md"), Exists: false},
					{ID: f.Path + ":.mcp.json", Kind: "mcp", AgentID: "claude", Name: ".mcp.json", RelPath: ".mcp.json", AbsPath: filepath.Join(f.Path, ".mcp.json"), Exists: false},
					{ID: f.Path + ":.cursor/rules/project.mdc", Kind: "cursor_rule", AgentID: "cursor", Name: "project.mdc", RelPath: ".cursor/rules/project.mdc", AbsPath: filepath.Join(f.Path, ".cursor", "rules", "project.mdc"), Exists: false},
					{ID: f.Path + ":.claude/skills/release/SKILL.md", Kind: "skill", AgentID: "claude", Name: "release-check", RelPath: ".claude/skills/release/SKILL.md", AbsPath: filepath.Join(f.Path, ".claude", "skills", "release", "SKILL.md"), Exists: true, Size: 940},
				},
			}
			next[f.Path] = rep
		}
		st.ProjectAssets = next
		return
	}

	dirs := make([]string, 0, len(ctrl.folders))
	for _, f := range ctrl.folders {
		if strings.TrimSpace(f.Path) != "" {
			dirs = append(dirs, f.Path)
		}
	}
	st.ProjectAssetsBusy = true
	go func() {
		next := make(map[string]syncmgr.ProjectAssetsReport, len(dirs))
		for _, d := range dirs {
			next[d] = syncmgr.DiscoverProjectAssets(d)
		}
		ctrl.updateUI(func() {
			cur := ctrl.ensureMCPSecUI()
			cur.ProjectAssetsBusy = false
			cur.ProjectAssets = next
		})
	}()
}

func (ctrl *Controller) openProjectAssetInEditor(absPath string) {
	if strings.TrimSpace(absPath) == "" || ctrl.host == nil {
		return
	}
	if ed := ctrl.host.Editor(); ed != nil {
		_ = ed.OpenFile(host.EditorOpenRequest{Path: absPath})
	}
	ctrl.host.SetSidebarMode("workspace")
}

func (ctrl *Controller) createProjectAssetAsync(projectDir, relPath string) {
	if ctrl.isDemo() {
		st := ctrl.ensureMCPSecUI()
		rep := st.ProjectAssets[projectDir]
		for i := range rep.Assets {
			if rep.Assets[i].RelPath == relPath {
				rep.Assets[i].Exists = true
				rep.Assets[i].Size = 256
				rep.ExistingCnt++
				if rep.Assets[i].Kind == "mcp" {
					rep.HasMCPConfig = true
				}
				break
			}
		}
		st.ProjectAssets[projectDir] = rep
		ctrl.toast(i18n.T("t_proj_assets_toast_created"), relPath, "success")
		return
	}
	snapDir := ctrl.snapDir()
	maxSnaps := ctrl.cfg().EffectiveMaxSnapshots()
	go func() {
		created, err := syncmgr.CreateProjectAssetTemplate(projectDir, relPath, snapDir, maxSnaps)
		ctrl.updateUI(func() {
			if err != nil {
				ctrl.toast(i18n.T("t_proj_assets_toast_create_failed"), i18n.FormatError(err), "error")
				return
			}
			ctrl.toast(i18n.T("t_proj_assets_toast_created"), created, "success")
			ctrl.ensureProjectAssetsLoaded(true)
			ctrl.openProjectAssetInEditor(created)
		})
	}()
}

// --- Hooks & Permissions Security ---

func (ctrl *Controller) ensureSecurityConfigLoaded(force bool) {
	st := ctrl.ensureMCPSecUI()
	env := ctrl.secSelectedTargetEnv()
	key := env.ID + "\x00" + st.SecScopeProject
	if !force && (st.SecLoading || st.SecLoadedKey == key) {
		return
	}
	st.SecLoadedKey = key
	st.SecLoadErr = ""

	claudePath := syncmgr.ClaudeSettingsPath(env, st.SecScopeProject)
	codexPath := syncmgr.CodexConfigPath(env)

	if ctrl.isDemo() {
		st.ClaudeSec = syncmgr.ClaudeSecurityConfig{
			Path:   claudePath,
			Exists: true,
			Permissions: syncmgr.ClaudePermissions{
				Allow: []string{"Read", "Bash(go test *)"},
				Ask:   []string{"Bash(git push *)"},
				Deny:  []string{"Bash(rm -rf *)"},
			},
			Hooks: map[string][]syncmgr.ClaudeHookMatcher{
				"Notification": {
					{
						Matcher: "",
						Hooks: []syncmgr.ClaudeHookCommand{
							{Type: "command", Command: `agent_deck.exe notify --source claude --event notification || printf '\a'`, Timeout: 5},
						},
					},
				},
			},
		}
		st.CodexSec = syncmgr.CodexSecurityConfig{
			Path:           codexPath,
			Exists:         true,
			ApprovalPolicy: "on-request",
			SandboxMode:    "workspace-write",
			WindowsSandbox: "unelevated",
		}
		st.ClaudeDirty = false
		st.CodexDirty = false
		return
	}

	st.SecLoading = true
	go func() {
		claudeCfg, cErr := syncmgr.LoadClaudeSecurityConfig(claudePath)
		codexCfg, xErr := syncmgr.LoadCodexSecurityConfig(codexPath)
		ctrl.updateUI(func() {
			cur := ctrl.ensureMCPSecUI()
			cur.SecLoading = false
			if cur.SecLoadedKey != key {
				return
			}
			var errs []string
			if cErr != nil {
				errs = append(errs, "Claude: "+i18n.FormatError(cErr))
			} else {
				cur.ClaudeSec = claudeCfg
			}
			if xErr != nil {
				errs = append(errs, "Codex: "+i18n.FormatError(xErr))
			} else {
				cur.CodexSec = codexCfg
			}
			if cur.ClaudeSec.Hooks == nil {
				cur.ClaudeSec.Hooks = map[string][]syncmgr.ClaudeHookMatcher{}
			}
			cur.SecLoadErr = strings.Join(errs, " | ")
			cur.ClaudeDirty = false
			cur.CodexDirty = false
		})
	}()
}

func (ctrl *Controller) saveClaudeSecurityAsync() {
	st := ctrl.ensureMCPSecUI()
	if st.SecSaving {
		return
	}
	env := ctrl.secSelectedTargetEnv()
	targetPath := firstNonEmpty(st.ClaudeSec.Path, syncmgr.ClaudeSettingsPath(env, st.SecScopeProject))
	if ctrl.isDemo() {
		st.ClaudeSec.Exists = true
		st.ClaudeDirty = false
		ctrl.toast(i18n.T("t_sec_toast_claude_saved"), targetPath, "success")
		return
	}
	cfgCopy := deepCloneClaudeSecurity(st.ClaudeSec)
	snapDir := ctrl.snapDir()
	dataDir := ctrl.dataDir()
	maxSnaps := ctrl.cfg().EffectiveMaxSnapshots()
	st.SecSaving = true
	go func() {
		rep, err := syncmgr.SaveClaudeSecurityConfig(targetPath, cfgCopy, snapDir, maxSnaps)
		var savedRec *appcfg.ChangeRecord
		if err == nil && rep.Success && rep.TargetPath != "" {
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "security",
				Action:       i18n.T("t_sec_changelog_claude_action"),
				ActionCode:   "claude_security_save",
				AgentID:      "claude",
				AgentName:    "Claude Code",
				EnvID:        env.ID,
				EnvLabel:     env.Label,
				TargetPath:   rep.TargetPath,
				SnapshotPath: rep.SnapshotPath,
				Files:        []appcfg.RollbackFileEntry{rep.RollbackEntry()},
				Summary:      i18n.T("t_sec_changelog_claude_summary"),
				CanRollback:  !rep.ExistedBefore || rep.SnapshotPath != "",
			})
			savedRec = &rec
		}
		ctrl.updateUI(func() {
			cur := ctrl.ensureMCPSecUI()
			cur.SecSaving = false
			if err != nil {
				ctrl.toast(i18n.T("t_sec_toast_save_failed"), i18n.FormatError(err), "error")
				return
			}
			if savedRec != nil {
				ctrl.recordChange(*savedRec)
			}
			cur.ClaudeSec.Exists = true
			cur.ClaudeDirty = false
			ctrl.toast(i18n.T("t_sec_toast_claude_saved"), rep.TargetPath, "success")
		})
	}()
}

func (ctrl *Controller) saveCodexSecurityAsync() {
	st := ctrl.ensureMCPSecUI()
	if st.SecSaving {
		return
	}
	env := ctrl.secSelectedTargetEnv()
	targetPath := firstNonEmpty(st.CodexSec.Path, syncmgr.CodexConfigPath(env))
	if ctrl.isDemo() {
		st.CodexSec.Exists = true
		st.CodexDirty = false
		ctrl.toast(i18n.T("t_sec_toast_codex_saved"), targetPath, "success")
		return
	}
	cfgCopy := st.CodexSec
	snapDir := ctrl.snapDir()
	dataDir := ctrl.dataDir()
	maxSnaps := ctrl.cfg().EffectiveMaxSnapshots()
	st.SecSaving = true
	go func() {
		rep, err := syncmgr.SaveCodexSecurityConfig(targetPath, cfgCopy, snapDir, maxSnaps)
		var savedRec *appcfg.ChangeRecord
		if err == nil && rep.Success && rep.TargetPath != "" {
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "security",
				Action:       i18n.T("t_sec_changelog_codex_action"),
				ActionCode:   "codex_security_save",
				AgentID:      "codex",
				AgentName:    "Codex CLI",
				EnvID:        env.ID,
				EnvLabel:     env.Label,
				TargetPath:   rep.TargetPath,
				SnapshotPath: rep.SnapshotPath,
				Files:        []appcfg.RollbackFileEntry{rep.RollbackEntry()},
				Summary: i18n.Tf("t_sec_changelog_codex_summary", i18n.Args{
					"approval": firstNonEmpty(cfgCopy.ApprovalPolicy, "default"),
					"sandbox":  firstNonEmpty(cfgCopy.SandboxMode, "default"),
				}),
				CanRollback: !rep.ExistedBefore || rep.SnapshotPath != "",
			})
			savedRec = &rec
		}
		ctrl.updateUI(func() {
			cur := ctrl.ensureMCPSecUI()
			cur.SecSaving = false
			if err != nil {
				ctrl.toast(i18n.T("t_sec_toast_save_failed"), i18n.FormatError(err), "error")
				return
			}
			if savedRec != nil {
				ctrl.recordChange(*savedRec)
			}
			cur.CodexSec.Exists = true
			cur.CodexDirty = false
			ctrl.toast(i18n.T("t_sec_toast_codex_saved"), rep.TargetPath, "success")
		})
	}()
}

func (ctrl *Controller) applySecurityPreset(preset syncmgr.SecurityPreset) {
	st := ctrl.ensureMCPSecUI()
	title := i18n.T(preset.TitleKey)
	if title == "" || title == preset.TitleKey {
		title = preset.DefaultTitle
	}
	if preset.Target == "codex" {
		next, changed := syncmgr.ApplySecurityPresetToCodex(st.CodexSec, preset.ID)
		st.CodexSec = next
		if changed {
			st.CodexDirty = true
			ctrl.secRev.Bump()
			ctrl.saveCodexSecurityAsync()
		} else {
			ctrl.toast(i18n.T("t_sec_preset_already_applied"), title, "info")
		}
		return
	}
	next, changed := syncmgr.ApplySecurityPresetToClaude(st.ClaudeSec, preset.ID)
	st.ClaudeSec = next
	if changed {
		st.ClaudeDirty = true
		ctrl.secRev.Bump()
		ctrl.saveClaudeSecurityAsync()
	} else {
		ctrl.toast(i18n.T("t_sec_preset_already_applied"), title, "info")
	}
}

// --- Pure helpers ---

func parsePositiveTimeout(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func parseRemoteURI(uri string) (hostID, remotePath string, ok bool) {
	s := strings.TrimSpace(uri)
	var rest string
	switch {
	case strings.HasPrefix(s, "sftp://"):
		rest = strings.TrimPrefix(s, "sftp://")
	case strings.HasPrefix(s, "ssh://"):
		rest = strings.TrimPrefix(s, "ssh://")
	default:
		return "", "", false
	}
	h, p, found := strings.Cut(rest, "/")
	if !found || strings.TrimSpace(h) == "" {
		return "", "", false
	}
	return h, "/" + p, true
}

func matchesEnvFilter(envID, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" || f == "all" {
		return true
	}
	id := strings.ToLower(strings.TrimSpace(envID))
	switch f {
	case "windows":
		return id == "windows" || (!strings.HasPrefix(id, "wsl:") && !strings.HasPrefix(id, "ssh:"))
	case "wsl":
		return strings.HasPrefix(id, "wsl:")
	case "ssh":
		return strings.HasPrefix(id, "ssh:")
	default:
		return id == f
	}
}

func isWSLEnvID(envID string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(envID)), "wsl:")
}

func shortEnvChipLabel(env envscan.Environment) string {
	switch env.Kind {
	case envscan.KindWindows:
		if env.OSVersion != "" {
			return "Windows " + strings.Fields(env.OSVersion)[0]
		}
		return "Windows"
	case envscan.KindWSL:
		name := strings.TrimSpace(env.Distro)
		if name != "" {
			if env.OSVersion != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(env.OSVersion)) {
				name += " " + env.OSVersion
			}
			return "WSL · " + name
		}
		return firstNonEmpty(env.Label, "WSL")
	case envscan.KindSSH:
		if strings.TrimSpace(env.SSHHost) != "" {
			return "SSH · " + env.SSHHost
		}
		return firstNonEmpty(env.Label, "SSH")
	default:
		return firstNonEmpty(env.Label, env.ID)
	}
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func cloneConfiguredMCPServers(src []appcfg.MCPServerConfig) []appcfg.MCPServerConfig {
	out := make([]appcfg.MCPServerConfig, len(src))
	for i, srv := range src {
		out[i] = deepCloneMCPServer(srv)
	}
	return out
}

func deepCloneMCPServer(src appcfg.MCPServerConfig) appcfg.MCPServerConfig {
	dst := src
	if len(src.Args) > 0 {
		dst.Args = append([]string{}, src.Args...)
	}
	dst.Env = cloneStringMap(src.Env)
	dst.Headers = cloneStringMap(src.Headers)
	if len(src.EnabledAgents) > 0 {
		dst.EnabledAgents = make(map[string]bool, len(src.EnabledAgents))
		for k, v := range src.EnabledAgents {
			canonical := syncmgr.NormalizeAgentID(k)
			dst.EnabledAgents[canonical] = dst.EnabledAgents[canonical] || v
		}
	}
	return dst
}

func deepCloneClaudeSecurity(src syncmgr.ClaudeSecurityConfig) syncmgr.ClaudeSecurityConfig {
	dst := syncmgr.ClaudeSecurityConfig{
		Path:   src.Path,
		Exists: src.Exists,
		Permissions: syncmgr.ClaudePermissions{
			Allow: append([]string{}, src.Permissions.Allow...),
			Ask:   append([]string{}, src.Permissions.Ask...),
			Deny:  append([]string{}, src.Permissions.Deny...),
		},
		Hooks: make(map[string][]syncmgr.ClaudeHookMatcher, len(src.Hooks)),
	}
	for ev, matchers := range src.Hooks {
		cp := make([]syncmgr.ClaudeHookMatcher, len(matchers))
		for i, m := range matchers {
			cp[i] = syncmgr.ClaudeHookMatcher{
				Matcher: m.Matcher,
				Hooks:   append([]syncmgr.ClaudeHookCommand{}, m.Hooks...),
			}
		}
		dst.Hooks[ev] = cp
	}
	return dst
}
