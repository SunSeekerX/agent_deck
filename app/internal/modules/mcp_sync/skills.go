package syncmgr

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/model"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
)

// SkillEntry 描述某个环境下指定 Agent 的技能目录与 SKILL.md 元信息
type SkillEntry = model.SkillEntry

type skillRootSpec struct {
	agentID string
	dirPath string
}

type skillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

const discoverSkillsMaxWorkers = 6

type skillRootJob struct {
	env      envscan.Environment
	envLabel string
	root     skillRootSpec
}

// DiscoverSkills 扫描全部环境下各 Agent 的 skills 目录并解析 SKILL.md（按目录受限并发扫描并稳定排序）
func DiscoverSkills(envs []envscan.Environment) []SkillEntry {
	if len(envs) == 0 {
		return make([]SkillEntry, 0)
	}
	jobsList := make([]skillRootJob, 0, len(envs)*8)
	for _, env := range envs {
		envLabel := envDisplayLabel(env)
		for _, root := range envSkillRoots(env) {
			jobsList = append(jobsList, skillRootJob{
				env:      env,
				envLabel: envLabel,
				root:     root,
			})
		}
	}
	if len(jobsList) == 0 {
		return make([]SkillEntry, 0)
	}

	results := make([][]SkillEntry, len(jobsList))
	workers := len(jobsList)
	if workers > discoverSkillsMaxWorkers {
		workers = discoverSkillsMaxWorkers
	}
	if workers <= 1 {
		for i, job := range jobsList {
			results[i] = scanSkillsDir(job.env, job.envLabel, job.root.agentID, job.root.dirPath, false)
		}
	} else {
		jobs := make(chan int, len(jobsList))
		for i := range jobsList {
			jobs <- i
		}
		close(jobs)

		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for idx := range jobs {
					job := jobsList[idx]
					results[idx] = scanSkillsDir(job.env, job.envLabel, job.root.agentID, job.root.dirPath, false)
				}
			}()
		}
		wg.Wait()
	}

	total := 0
	for _, chunk := range results {
		total += len(chunk)
	}
	out := make([]SkillEntry, 0, total)
	for _, chunk := range results {
		out = append(out, chunk...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].EnvID != out[j].EnvID {
			return out[i].EnvID < out[j].EnvID
		}
		if out[i].AgentID != out[j].AgentID {
			return out[i].AgentID < out[j].AgentID
		}
		li := strings.ToLower(out[i].Name)
		lj := strings.ToLower(out[j].Name)
		if li != lj {
			return li < lj
		}
		return out[i].DirPath < out[j].DirPath
	})
	return out
}

// StagedSkillSnapshot captures an immutable temporary copy of a Skill directory before
// security inspection, binding the security report to the exact files that will be distributed.
type StagedSkillSnapshot struct {
	cleanupOnce sync.Once
	StageDir    string
	SkillName   string
	DirName     string
	SourceEnvID string
	SourceDir   string
	DiskHash    string
	CacheFP     string
	Report      ContentSecurityReport
}

// Cleanup removes the temporary staging directory if it has not been cleaned up yet.
func (s *StagedSkillSnapshot) Cleanup() {
	if s == nil {
		return
	}
	s.cleanupOnce.Do(func() {
		if s.StageDir != "" {
			_ = os.RemoveAll(s.StageDir)
			s.StageDir = ""
		}
	})
}

// StageAndScanSkillForDistribution snapshots skill.DirPath into an isolated temporary directory first,
// then runs static security scanning strictly against that snapshot so subsequent mutations to the
// live source directory cannot smuggle uninspected content into target Agents.
func StageAndScanSkillForDistribution(skill SkillEntry) (*StagedSkillSnapshot, error) {
	return StageAndScanSkillForDistributionContext(context.Background(), skill)
}

func StageAndScanSkillForDistributionContext(ctx context.Context, skill SkillEntry) (*StagedSkillSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	srcRaw := strings.TrimSpace(skill.DirPath)
	if srcRaw == "" {
		return nil, i18n.NewError("t_err_sync_skill_src_empty", "Source skill directory cannot be empty", nil, nil)
	}
	srcAbs, err := filepath.Abs(filepath.Clean(srcRaw))
	if err != nil {
		return nil, i18n.NewError("t_err_sync_skill_src_resolve", "Failed to resolve source skill path", nil, err)
	}
	srcInfo, err := os.Stat(srcAbs)
	if err != nil {
		return nil, i18n.NewError("t_err_sync_skill_src_read", "Failed to read source skill directory", nil, err)
	}
	if !srcInfo.IsDir() {
		return nil, i18n.NewError("t_err_sync_skill_src_not_dir", "Source skill path is not a directory: {path}", i18n.Args{"path": srcAbs}, nil)
	}
	if err := validateNoPathTraversalToken(skill.Name); err != nil {
		return nil, i18n.NewError("t_err_sync_skill_invalid_name", "Invalid skill name", nil, err)
	}
	dirName := strings.TrimSpace(filepath.Base(srcAbs))
	if err := validateSingleDirSegment(dirName); err != nil {
		return nil, i18n.NewError("t_err_sync_skill_invalid_dir_name", "Invalid source skill directory name", nil, err)
	}

	stageDir, err := os.MkdirTemp(appcfg.TempDir(), "agent_deck_skill_stage_*")
	if err != nil {
		return nil, i18n.NewError("t_err_sync_skill_mkdir_stage", "Failed to create skill staging directory", nil, err)
	}
	srcCanonical, err := filepath.EvalSymlinks(srcAbs)
	if err != nil {
		_ = os.RemoveAll(stageDir)
		return nil, err
	}
	if err := copyDirSafeContext(ctx, srcCanonical, srcCanonical, stageDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return nil, err
	}

	stagedMD, _, hasMD := findSkillMD(stageDir)
	if !hasMD {
		_ = os.RemoveAll(stageDir)
		return nil, fmt.Errorf("skill snapshot is missing SKILL.md")
	}
	stagedEntry := skill
	stagedEntry.DirPath = stageDir
	stagedEntry.SkillMDPath = stagedMD
	if hasMD {
		// Force ScanSkillEntry to inspect the actual staged SKILL.md on disk, not stale in-memory text.
		stagedEntry.Content = ""
	}
	rep := ScanSkillEntryContext(ctx, stagedEntry)
	diskHash, err := computeSkillDiskFingerprintContext(ctx, stageDir)
	if err != nil {
		_ = os.RemoveAll(stageDir)
		return nil, err
	}

	// Only record the UI cache key when the live source directory still matches the scanned snapshot.
	cacheFP := ""
	if sourceHash, hashErr := computeSkillDiskFingerprintContext(ctx, srcCanonical); hashErr == nil && sourceHash == diskHash {
		cacheFP = ComputeSkillSecurityFingerprint(skill)
	}
	if err := ctx.Err(); err != nil {
		_ = os.RemoveAll(stageDir)
		return nil, err
	}

	return &StagedSkillSnapshot{
		StageDir:    stageDir,
		SkillName:   skill.Name,
		DirName:     dirName,
		SourceEnvID: skill.EnvID,
		SourceDir:   srcAbs,
		DiskHash:    diskHash,
		CacheFP:     cacheFP,
		Report:      rep,
	}, nil
}

// CopySkillToAgent 将指定 Skill 目录安全复制同步到目标 Agent 的 skills 目录
func CopySkillToAgent(skill SkillEntry, targetAgentID string, env envscan.Environment) (string, error) {
	srcRaw := strings.TrimSpace(skill.DirPath)
	if srcRaw == "" {
		return "", i18n.NewError("t_err_sync_skill_src_empty", "Source skill directory cannot be empty", nil, nil)
	}
	srcAbs, err := filepath.Abs(filepath.Clean(srcRaw))
	if err != nil {
		return "", i18n.NewError("t_err_sync_skill_src_resolve", "Failed to resolve source skill path", nil, err)
	}
	dirName := strings.TrimSpace(filepath.Base(srcAbs))
	return copySkillDirToAgent(srcAbs, dirName, skill.Name, srcAbs, targetAgentID, env)
}

func copySkillDirToAgent(srcDir, dirName, skillName, conflictOriginDir, targetAgentID string, env envscan.Environment) (string, error) {
	srcRaw := strings.TrimSpace(srcDir)
	if srcRaw == "" {
		return "", i18n.NewError("t_err_sync_skill_src_empty", "Source skill directory cannot be empty", nil, nil)
	}
	srcAbs, err := filepath.Abs(filepath.Clean(srcRaw))
	if err != nil {
		return "", i18n.NewError("t_err_sync_skill_src_resolve", "Failed to resolve source skill path", nil, err)
	}
	srcInfo, err := os.Stat(srcAbs)
	if err != nil {
		return "", i18n.NewError("t_err_sync_skill_src_read", "Failed to read source skill directory", nil, err)
	}
	if !srcInfo.IsDir() {
		return "", i18n.NewError("t_err_sync_skill_src_not_dir", "Source skill path is not a directory: {path}", i18n.Args{"path": srcAbs}, nil)
	}

	targetRoot, ok := skillTargetRootDir(targetAgentID, env)
	if !ok || strings.TrimSpace(targetRoot) == "" {
		return "", i18n.NewError("t_err_sync_skill_target_unsupported", "Unsupported target agent or skills directory unavailable: {agent}", i18n.Args{"agent": targetAgentID}, nil)
	}
	targetRootAbs, err := filepath.Abs(filepath.Clean(targetRoot))
	if err != nil {
		return "", i18n.NewError("t_err_sync_skill_target_resolve", "Failed to resolve target skills directory", nil, err)
	}

	// 若调用方传入了显式 Skill 名称且含路径穿越字符，立即拒绝
	if err := validateNoPathTraversalToken(skillName); err != nil {
		return "", i18n.NewError("t_err_sync_skill_invalid_name", "Invalid skill name", nil, err)
	}

	dirName = strings.TrimSpace(dirName)
	if err := validateSingleDirSegment(dirName); err != nil {
		return "", i18n.NewError("t_err_sync_skill_invalid_dir_name", "Invalid source skill directory name", nil, err)
	}

	dstDir := filepath.Clean(filepath.Join(targetRootAbs, dirName))
	if !isStrictChildPath(targetRootAbs, dstDir) {
		return "", i18n.NewError("t_err_sync_skill_path_escape", "Target path escapes skills root; copy rejected: {path}", i18n.Args{"path": dstDir}, nil)
	}

	srcCanonical := canonicalPath(srcAbs)
	dstCanonical := canonicalPath(dstDir)
	if isSameOrNestedPath(srcCanonical, dstCanonical) {
		return "", i18n.NewError("t_err_sync_skill_self_or_nested", "Cannot copy skill onto itself or into a nested subdirectory: {src} -> {dst}", i18n.Args{"src": srcAbs, "dst": dstDir}, nil)
	}
	if strings.TrimSpace(conflictOriginDir) != "" {
		originCanonical := canonicalPath(conflictOriginDir)
		if isSameOrNestedPath(originCanonical, dstCanonical) {
			return "", i18n.NewError("t_err_sync_skill_self_or_nested", "Cannot copy skill onto itself or into a nested subdirectory: {src} -> {dst}", i18n.Args{"src": conflictOriginDir, "dst": dstDir}, nil)
		}
	}

	if err := os.MkdirAll(targetRootAbs, 0o755); err != nil {
		return "", i18n.NewError("t_err_sync_skill_mkdir_root", "Failed to create target skills root directory", nil, err)
	}

	// 先复制到目标根目录下的临时暂存目录，全部完成后再原子替换，防止半写损坏
	stageDir, err := os.MkdirTemp(targetRootAbs, ".agent_deck_skill_*")
	if err != nil {
		return "", i18n.NewError("t_err_sync_skill_mkdir_stage", "Failed to create skill staging directory", nil, err)
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	if err := copyDirSafe(srcAbs, srcCanonical, stageDir); err != nil {
		return "", err
	}

	var backupDir string
	if _, statErr := os.Lstat(dstDir); statErr == nil {
		backupDir = dstDir + ".agent_deck_old_" + fmt.Sprintf("%d", time.Now().UnixNano())
		if err := os.Rename(dstDir, backupDir); err != nil {
			return "", i18n.NewError("t_err_sync_skill_move_old", "Failed to move existing target skill directory before replacing", nil, err)
		}
	}
	if err := os.Rename(stageDir, dstDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, dstDir)
		}
		return "", i18n.NewError("t_err_sync_skill_commit", "Failed to finalize target skill directory", nil, err)
	}
	cleanupStage = false
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	return dstDir, nil
}

// SupportedSkillAgents 返回支持 Skills 发现与分发的全部规范 Agent 标识（含共享 SSOT "agents" 与内置目录中声明了 SkillsRelPath 的全部 Agent）。
func SupportedSkillAgents() []string {
	core := []string{
		"agents",
		"claude",
		"codex",
		"gemini",
		"antigravity",
		"kiro",
		"cursor",
		"grokbuild",
		"opencode",
	}
	seen := make(map[string]bool, len(core)+32)
	out := make([]string, 0, len(core)+32)
	for _, id := range core {
		seen[id] = true
		out = append(out, id)
	}
	for _, spec := range registry.Catalog() {
		if strings.TrimSpace(spec.SkillsRelPath) == "" {
			continue
		}
		norm := normalizeAgentID(spec.ID)
		if norm == "" {
			norm = strings.ToLower(strings.TrimSpace(spec.ID))
		}
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out
}

func envSkillRoots(env envscan.Environment) []skillRootSpec {
	candidates := []skillRootSpec{
		{agentID: "claude", dirPath: env.JoinHome(".claude", "skills")},
		{agentID: "codex", dirPath: env.JoinHome(".codex", "skills")},
		{agentID: "gemini", dirPath: env.JoinHome(".gemini", "skills")},
		{agentID: "antigravity", dirPath: env.JoinHome(".gemini", "config", "skills")},
		{agentID: "kiro", dirPath: env.JoinHome(".kiro", "skills")},
		{agentID: "grokbuild", dirPath: env.JoinHome(".grok", "skills")},
		{agentID: "cursor", dirPath: env.JoinHome(".cursor", "skills")},
		{agentID: "agents", dirPath: env.JoinHome(".agents", "skills")},
	}
	seenPaths := make(map[string]bool, 32)
	out := make([]skillRootSpec, 0, len(candidates)+16)
	appendRoot := func(agentID, dirPath string) {
		if strings.TrimSpace(dirPath) == "" {
			return
		}
		key := normalizedPathKey(dirPath)
		if key == "" || seenPaths[key] {
			return
		}
		seenPaths[key] = true
		out = append(out, skillRootSpec{agentID: agentID, dirPath: dirPath})
	}
	for _, c := range candidates {
		appendRoot(c.agentID, c.dirPath)
	}

	// 旧目录仅作为兼容读取来源，分发和新建使用目录声明的主路径。
	appendRoot("antigravity", env.JoinHome(".gemini", "antigravity", "skills"))
	appendRoot("cursor", env.JoinHome(".cursor", "skills-cursor"))

	for _, spec := range registry.Catalog() {
		rel := strings.TrimSpace(spec.SkillsRelPath)
		if rel == "" {
			continue
		}
		dirPath := resolveCatalogRelPath(env, rel)
		if dirPath == "" {
			continue
		}
		key := normalizedPathKey(dirPath)
		if key == "" || seenPaths[key] {
			continue
		}
		normID := normalizeAgentID(spec.ID)
		if normID == "" {
			normID = strings.ToLower(strings.TrimSpace(spec.ID))
		}
		appendRoot(normID, dirPath)
	}
	return out
}

func skillTargetRootDir(agentID string, env envscan.Environment) (string, bool) {
	rawID := strings.ToLower(strings.TrimSpace(agentID))
	norm := normalizeAgentID(rawID)
	switch norm {
	case "claude":
		p := env.JoinHome(".claude", "skills")
		return p, p != ""
	case "codex":
		p := env.JoinHome(".codex", "skills")
		return p, p != ""
	case "gemini":
		p := env.JoinHome(".gemini", "skills")
		return p, p != ""
	case "kiro":
		p := env.JoinHome(".kiro", "skills")
		return p, p != ""
	case "grokbuild":
		p := env.JoinHome(".grok", "skills")
		return p, p != ""
	case "agents", "shared":
		p := env.JoinHome(".agents", "skills")
		return p, p != ""
	}
	if rawID != "" {
		if spec, ok := registry.FindSpec(rawID); ok && strings.TrimSpace(spec.SkillsRelPath) != "" {
			p := resolveCatalogRelPath(env, spec.SkillsRelPath)
			return p, p != ""
		}
	}
	if norm != "" && norm != rawID {
		if spec, ok := registry.FindSpec(norm); ok && strings.TrimSpace(spec.SkillsRelPath) != "" {
			p := resolveCatalogRelPath(env, spec.SkillsRelPath)
			return p, p != ""
		}
	}
	return "", false
}

func scanSkillsDir(env envscan.Environment, envLabel, agentID, rootDir string, forceReadOnly bool) []SkillEntry {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return nil
	}
	out := make([]SkillEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		fullPath := filepath.Join(rootDir, name)
		// 扫描内置 .system 子目录并标记为只读
		if name == ".system" {
			if dirExists(fullPath) {
				out = append(out, scanSkillsDir(env, envLabel, agentID, fullPath, true)...)
			}
			continue
		}
		if strings.HasPrefix(name, ".") {
			continue
		}
		isSymlink := entry.Type()&os.ModeSymlink != 0
		if !entry.IsDir() {
			if !isSymlink || !dirExists(fullPath) {
				continue
			}
		}

		skillMDPath, mdInfo, ok := findSkillMD(fullPath)
		if !ok {
			continue
		}
		rawBytes, rErr := os.ReadFile(skillMDPath)
		if rErr != nil {
			continue
		}
		fm, body := parseSkillMarkdown(string(rawBytes))
		skillName := strings.TrimSpace(fm.Name)
		if skillName == "" {
			skillName = name
		}
		readOnly := forceReadOnly || isSymlink || mdInfo.Mode()&0o200 == 0
		idSuffix := name
		base := rootDir
		if forceReadOnly {
			idSuffix = ".system/" + name
			base = filepath.Dir(rootDir)
		}
		if (agentID == "cursor" && filepath.Base(base) == "skills-cursor") ||
			(agentID == "antigravity" && filepath.Base(filepath.Dir(base)) == "antigravity") {
			idSuffix = ".legacy/" + idSuffix
		}
		out = append(out, SkillEntry{
			ID:          fmt.Sprintf("%s:%s:%s", env.ID, agentID, idSuffix),
			Name:        skillName,
			Description: strings.TrimSpace(fm.Description),
			AgentID:     agentID,
			AgentName:   agentDisplayName(agentID),
			EnvID:       env.ID,
			EnvLabel:    envLabel,
			DirPath:     filepath.Clean(fullPath),
			SkillMDPath: filepath.Clean(skillMDPath),
			Content:     body,
			ModTime:     mdInfo.ModTime().UTC(),
			ReadOnly:    readOnly,
		})
	}
	return out
}

func findSkillMD(skillDir string) (string, os.FileInfo, bool) {
	for _, candidate := range []string{"SKILL.md", "skill.md"} {
		p := filepath.Join(skillDir, candidate)
		info, err := os.Stat(p)
		if err == nil && !info.IsDir() {
			return p, info, true
		}
	}
	return "", nil, false
}

// parseSkillMarkdown 解析 SKILL.md 的 YAML frontmatter 与 Markdown 正文
func parseSkillMarkdown(raw string) (skillFrontmatter, string) {
	// 去除 UTF-8 BOM 并统一换行便于分割 frontmatter
	cleaned := strings.TrimPrefix(raw, "\ufeff")
	normalized := strings.ReplaceAll(cleaned, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return skillFrontmatter{}, cleaned
	}

	endIdx := -1
	for i := 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "---" || trimmed == "..." {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return skillFrontmatter{}, cleaned
	}

	fmBlock := strings.Join(lines[1:endIdx], "\n")
	var fm skillFrontmatter
	if err := yaml.Unmarshal([]byte(fmBlock), &fm); err != nil {
		// 容错处理手写 YAML 中 description 含未加引号冒号的常见情况
		fm = fallbackParseFrontmatter(lines[1:endIdx])
	}
	body := strings.TrimLeft(strings.Join(lines[endIdx+1:], "\n"), "\n")
	return fm, body
}

func fallbackParseFrontmatter(lines []string) skillFrontmatter {
	var fm skillFrontmatter
	for _, line := range lines {
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:idx]))
		v := strings.TrimSpace(line[idx+1:])
		v = strings.Trim(v, `"'`)
		switch k {
		case "name":
			if fm.Name == "" {
				fm.Name = v
			}
		case "description":
			if fm.Description == "" {
				fm.Description = v
			}
		}
	}
	return fm
}

func copyDirSafe(srcAbs, srcCanonical, dstStage string) error {
	return copyDirSafeContext(context.Background(), srcAbs, srcCanonical, dstStage)
}

func copyDirSafeContext(ctx context.Context, srcAbs, srcCanonical, dstStage string) error {
	return filepath.WalkDir(srcAbs, func(curPath string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcAbs, curPath)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if err := validateRelSubPath(rel); err != nil {
			return err
		}

		dstPath := filepath.Join(dstStage, rel)
		if !isStrictChildPath(dstStage, dstPath) {
			return i18n.NewError("t_err_sync_skill_copy_escape", "Out-of-bounds copy path detected: {path}", i18n.Args{"path": rel}, nil)
		}

		// 检查符号链接，严禁跟随指向源目录外部的链接
		if d.Type()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(curPath)
			if err != nil {
				return i18n.NewError("t_err_sync_skill_symlink_resolve", "Failed to resolve symlink {path}", i18n.Args{"path": rel}, err)
			}
			resolvedAbs, err := filepath.Abs(filepath.Clean(resolved))
			if err != nil {
				return err
			}
			if !isStrictChildPath(srcCanonical, resolvedAbs) && !samePath(srcCanonical, resolvedAbs) {
				return i18n.NewError("t_err_sync_skill_symlink_outside", "Symlink pointing outside source directory rejected: {path}", i18n.Args{"path": rel}, nil)
			}
			info, err := os.Stat(resolvedAbs)
			if err != nil {
				return err
			}
			if info.IsDir() {
				return i18n.NewError("t_err_sync_skill_symlink_dir", "Nested directory symlinks are not supported: {path}", i18n.Args{"path": rel}, nil)
			}
			return copySingleFileContext(ctx, resolvedAbs, dstPath, info.Mode().Perm())
		}

		if d.IsDir() {
			return os.MkdirAll(dstPath, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		return copySingleFileContext(ctx, curPath, dstPath, info.Mode().Perm())
	})
}

func copySingleFile(srcPath, dstPath string, perm os.FileMode) error {
	return copySingleFileContext(context.Background(), srcPath, dstPath, perm)
}

type skillContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r skillContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func copySingleFileContext(ctx context.Context, srcPath, dstPath string, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	if perm == 0 {
		perm = 0o644
	}
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, skillContextReader{ctx: ctx, r: in}); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func validateNoPathTraversalToken(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil
	}
	if strings.ContainsRune(trimmed, 0) {
		return i18n.NewError("t_err_sync_path_null_byte", "Contains illegal null character", nil, nil)
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, `/\:`) {
		return i18n.NewError("t_err_sync_path_traversal", "Contains path traversal or separator: {token}", i18n.Args{"token": trimmed}, nil)
	}
	return nil
}

func validateSingleDirSegment(seg string) error {
	if seg == "" || seg == "." || seg == ".." || strings.ContainsRune(seg, 0) || strings.ContainsAny(seg, `/\:`) {
		return i18n.NewError("t_err_sync_invalid_dir_name", "Invalid directory name: {name}", i18n.Args{"name": seg}, nil)
	}
	return nil
}

func validateRelSubPath(rel string) error {
	clean := filepath.Clean(rel)
	if clean == "." || clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return i18n.NewError("t_err_sync_invalid_rel_path", "Invalid relative subpath: {path}", i18n.Args{"path": rel}, nil)
	}
	return nil
}

func canonicalPath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	// 目标尚不存在时尝试解析其父目录符号链接以保证比对准确
	parent := filepath.Dir(clean)
	if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
		return filepath.Clean(filepath.Join(resolvedParent, filepath.Base(clean)))
	}
	return clean
}

func samePath(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func isStrictChildPath(base, target string) bool {
	cBase := filepath.Clean(base)
	cTarget := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		rel, err := filepath.Rel(strings.ToLower(cBase), strings.ToLower(cTarget))
		if err != nil {
			return false
		}
		return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
	}
	rel, err := filepath.Rel(cBase, cTarget)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func isSameOrNestedPath(a, b string) bool {
	return samePath(a, b) || isStrictChildPath(a, b) || isStrictChildPath(b, a)
}
