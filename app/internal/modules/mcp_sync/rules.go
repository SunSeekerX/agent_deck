package syncmgr

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/model"
	"agent_deck/internal/kit/i18n"
)

// RuleFile 表示某个运行环境中特定 Agent 的全局提示词或规则文件
type RuleFile = model.RuleFile

const discoverRulesMaxWorkers = 6

// DiscoverRuleFiles 扫描全部环境下各主流 Agent 的全局提示词与规则文件（按目标路径受限并发扫描并保持稳定输出顺序）
func DiscoverRuleFiles(envs []envscan.Environment) []RuleFile {
	if len(envs) == 0 {
		return make([]RuleFile, 0)
	}
	tasks := make([]func() []RuleFile, 0, len(envs)*7)
	claudeTitle := i18n.T("t_err_sync_rule_claude")
	codexTitle := i18n.T("t_err_sync_rule_codex")
	geminiTitle := i18n.T("t_err_sync_rule_gemini")
	opencodeTitle := i18n.T("t_err_sync_rule_opencode")
	cursorTitle := i18n.T("t_err_sync_rule_cursor")

	for _, env := range envs {
		envCopy := env
		envLabel := envDisplayLabel(envCopy)
		addSingle := func(agentID, suffix, title, path string) {
			if strings.TrimSpace(path) == "" {
				return
			}
			tasks = append(tasks, func() []RuleFile {
				return []RuleFile{buildRuleFile(envCopy, envLabel, agentID, suffix, title, path)}
			})
		}

		addSingle("claude", "claude_md", claudeTitle, envCopy.JoinHome(".claude", "CLAUDE.md"))
		addSingle("codex", "agents_md", codexTitle, envCopy.JoinHome(".codex", "AGENTS.md"))
		addSingle("gemini", "gemini_md", geminiTitle, envCopy.JoinHome(".gemini", "GEMINI.md"))
		addSingle("opencode", "agents_md", opencodeTitle, envCopy.JoinXDGConfig("opencode", "AGENTS.md"))
		addSingle("cursor", "rules_md", cursorTitle, envCopy.JoinHome(".cursor", "rules.md"))

		// Kiro 扫描 ~/.kiro/steering/*.md，目录为空或不存在时回退默认 global.md
		tasks = append(tasks, func() []RuleFile {
			return discoverKiroRuleFiles(envCopy, envLabel)
		})
		// Antigravity 同时识别 ~/.gemini/antigravity/RULES.md 与 ~/.gemini/config/rules/AGENTS.md
		tasks = append(tasks, func() []RuleFile {
			return discoverAntigravityRuleFiles(envCopy, envLabel)
		})
	}

	if len(tasks) == 0 {
		return make([]RuleFile, 0)
	}
	results := make([][]RuleFile, len(tasks))
	workers := len(tasks)
	if workers > discoverRulesMaxWorkers {
		workers = discoverRulesMaxWorkers
	}
	if workers <= 1 {
		for i, fn := range tasks {
			results[i] = fn()
		}
	} else {
		jobs := make(chan int, len(tasks))
		for i := range tasks {
			jobs <- i
		}
		close(jobs)

		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for idx := range jobs {
					results[idx] = tasks[idx]()
				}
			}()
		}
		wg.Wait()
	}

	total := 0
	for _, chunk := range results {
		total += len(chunk)
	}
	out := make([]RuleFile, 0, total)
	for _, chunk := range results {
		out = append(out, chunk...)
	}
	return out
}

func discoverKiroRuleFiles(env envscan.Environment, envLabel string) []RuleFile {
	steeringDir := env.JoinHome(".kiro", "steering")
	if steeringDir == "" {
		return nil
	}
	entries, err := os.ReadDir(steeringDir)
	if err == nil {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			if strings.EqualFold(filepath.Ext(entry.Name()), ".md") {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		if len(names) > 0 {
			out := make([]RuleFile, 0, len(names))
			for _, name := range names {
				p := filepath.Join(steeringDir, name)
				out = append(out, buildRuleFile(
					env,
					envLabel,
					"kiro",
					strings.ToLower(name),
					i18n.Tf("t_err_sync_rule_kiro", i18n.Args{"name": name}),
					p,
				))
			}
			return out
		}
	}
	defaultPath := filepath.Join(steeringDir, "global.md")
	return []RuleFile{
		buildRuleFile(env, envLabel, "kiro", "global.md", i18n.Tf("t_err_sync_rule_kiro", i18n.Args{"name": "global.md"}), defaultPath),
	}
}

func discoverAntigravityRuleFiles(env envscan.Environment, envLabel string) []RuleFile {
	rulesPath := env.JoinHome(".gemini", "antigravity", "RULES.md")
	agentsPath := env.JoinHome(".gemini", "config", "rules", "AGENTS.md")
	if rulesPath == "" && agentsPath == "" {
		return nil
	}

	rulesExists := fileExists(rulesPath)
	agentsExists := fileExists(agentsPath)

	var out []RuleFile
	if rulesExists {
		out = append(out, buildRuleFile(env, envLabel, "antigravity", "rules_md", i18n.T("t_err_sync_rule_antigravity_rules"), rulesPath))
	}
	if agentsExists {
		out = append(out, buildRuleFile(env, envLabel, "antigravity", "agents_md", i18n.T("t_err_sync_rule_antigravity_agents"), agentsPath))
	}
	if len(out) > 0 {
		return out
	}

	// 两个候选路径均不存在时，按实际已存在的目录优先给出默认落盘路径
	if agentsPath != "" && dirExists(filepath.Dir(agentsPath)) {
		return []RuleFile{
			buildRuleFile(env, envLabel, "antigravity", "agents_md", i18n.T("t_err_sync_rule_antigravity_agents"), agentsPath),
		}
	}
	if rulesPath != "" {
		return []RuleFile{
			buildRuleFile(env, envLabel, "antigravity", "rules_md", i18n.T("t_err_sync_rule_antigravity_rules"), rulesPath),
		}
	}
	return nil
}

func buildRuleFile(env envscan.Environment, envLabel, agentID, suffix, title, path string) RuleFile {
	rf := RuleFile{
		ID:        fmt.Sprintf("%s:%s:%s", env.ID, agentID, suffix),
		AgentID:   agentID,
		AgentName: agentDisplayName(agentID),
		EnvID:     env.ID,
		EnvLabel:  envLabel,
		Title:     title,
		Path:      filepath.Clean(path),
	}
	info, err := os.Stat(rf.Path)
	if err != nil || info.IsDir() {
		return rf
	}
	rf.Exists = true
	rf.Size = info.Size()
	rf.ModTime = info.ModTime().UTC()
	if raw, rErr := os.ReadFile(rf.Path); rErr == nil {
		rf.Content = string(raw)
	}
	return rf
}

// SaveRuleFile 在创建历史快照后以原子方式保存全局规则文件
func SaveRuleFile(agentID, path, content, snapDir string, maxSnaps int) error {
	_, _, err := saveRuleFileWithMeta(agentID, path, content, snapDir, maxSnaps)
	return err
}

func saveRuleFileWithMeta(agentID, path, content, snapDir string, maxSnaps int) (appcfg.SnapshotMeta, bool, error) {
	targetPath := strings.TrimSpace(path)
	if targetPath == "" {
		return appcfg.SnapshotMeta{}, false, i18n.NewError("t_err_sync_rule_path_empty", "Rule file path cannot be empty", nil, nil)
	}
	targetPath = filepath.Clean(targetPath)
	normAgent := normalizeAgentID(agentID)
	if normAgent == "" {
		normAgent = "rules"
	}
	existedBefore := fileExists(targetPath)
	snapMeta, err := appcfg.CreateSnapshot(snapDir, normAgent, targetPath, maxSnaps)
	if err != nil {
		return appcfg.SnapshotMeta{}, existedBefore, i18n.NewError("t_err_sync_rule_snapshot_failed", "Failed to create rule file snapshot", nil, err)
	}
	if err := appcfg.AtomicWriteFile(targetPath, []byte(content), 0o644); err != nil {
		return snapMeta, existedBefore, i18n.NewError("t_err_sync_rule_write_failed", "Failed to atomically write rule file", nil, err)
	}
	return snapMeta, existedBefore, nil
}

// SyncRuleToTargets 将一份规则正文同步写入多个目标 Agent 规则文件，并记录写前存在状态与快照路径以支持全局历史回滚
func SyncRuleToTargets(content string, targets []RuleFile, snapDir string, maxSnaps int) []SyncReport {
	reports := make([]SyncReport, 0, len(targets))
	for _, target := range targets {
		report := SyncReport{
			AgentID:    normalizeAgentID(target.AgentID),
			EnvID:      target.EnvID,
			TargetPath: target.Path,
			Action:     "sync",
		}
		snapMeta, existedBefore, err := saveRuleFileWithMeta(target.AgentID, target.Path, content, snapDir, maxSnaps)
		report.ExistedBefore = existedBefore
		report.SnapshotPath = snapMeta.SnapPath
		if err != nil {
			report.Error = err.Error()
		} else {
			report.Success = true
		}
		reports = append(reports, report)
	}
	return reports
}
