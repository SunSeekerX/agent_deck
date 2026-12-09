package sessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"agent_deck/internal/core/env"
)

const (
	antigravityAgentID   = "antigravity"
	antigravityAgentName = "Antigravity"
)

type antigravityRootSpec struct {
	brainDir  string
	resumable bool
}

// scanAntigravity 扫描 ~/.gemini/antigravity*/brain/<uuid>/.system_generated/logs/transcript*.jsonl
func scanAntigravity(env envscan.Environment) []SessionMeta {
	return scanAntigravityCached(env, nil)
}

func scanAntigravityCached(env envscan.Environment, cache *scanCache) []SessionMeta {
	roots := discoverAntigravityRoots(env)
	type agyDirCand struct {
		id        string
		logsDir   string
		resumable bool
	}
	var dirCands []agyDirCand
	for _, spec := range roots {
		entries, err := os.ReadDir(spec.brainDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			id := entry.Name()
			if !isValidAntigravityID(id) {
				continue
			}
			dirCands = append(dirCands, agyDirCand{
				id:        id,
				logsDir:   filepath.Join(spec.brainDir, id, ".system_generated", "logs"),
				resumable: spec.resumable,
			})
		}
	}
	if len(dirCands) == 0 {
		return nil
	}

	type agyCand struct {
		id         string
		sourcePath string // 完整详情优先使用 transcript_full.jsonl
		metaPath   string // 元数据快速扫描优先使用紧凑版 transcript.jsonl，避免扫描期读取超大全文
		resumable  bool
		size       int64
		mtimeMs    int64
	}
	probed := make([]agyCand, len(dirCands))
	if len(dirCands) == 1 {
		dc := dirCands[0]
		src, mp, sz, mt := pickAntigravityTranscriptFiles(dc.logsDir)
		probed[0] = agyCand{id: dc.id, sourcePath: src, metaPath: mp, resumable: dc.resumable, size: sz, mtimeMs: mt}
	} else {
		statWorkers := 8
		if len(dirCands) < statWorkers {
			statWorkers = len(dirCands)
		}
		statJobs := make(chan int, len(dirCands))
		var statWG sync.WaitGroup
		for w := 0; w < statWorkers; w++ {
			statWG.Add(1)
			go func() {
				defer statWG.Done()
				for idx := range statJobs {
					dc := dirCands[idx]
					src, mp, sz, mt := pickAntigravityTranscriptFiles(dc.logsDir)
					probed[idx] = agyCand{
						id:         dc.id,
						sourcePath: src,
						metaPath:   mp,
						resumable:  dc.resumable,
						size:       sz,
						mtimeMs:    mt,
					}
				}
			}()
		}
		for i := range dirCands {
			statJobs <- i
		}
		close(statJobs)
		statWG.Wait()
	}

	var (
		results []SessionMeta
		misses  []agyCand
		seen    = make(map[string]bool, len(probed))
	)
	for _, cand := range probed {
		if cand.sourcePath == "" || seen[cand.id] {
			continue
		}
		seen[cand.id] = true
		if cached, ok := cache.hit(env, cand.sourcePath, cand.size, cand.mtimeMs); ok {
			results = append(results, cached)
			continue
		}
		misses = append(misses, cand)
	}
	if len(misses) == 0 {
		return results
	}

	missMetas := make([]SessionMeta, len(misses))
	missOK := make([]bool, len(misses))
	if len(misses) == 1 {
		cand := misses[0]
		missMetas[0], missOK[0] = parseAntigravityMetaFast(env, cand.id, cand.sourcePath, cand.metaPath, cand.resumable, cand.size, cand.mtimeMs)
	} else {
		workers := 8
		if len(misses) < workers {
			workers = len(misses)
		}
		jobs := make(chan int, len(misses))
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					cand := misses[idx]
					missMetas[idx], missOK[idx] = parseAntigravityMetaFast(env, cand.id, cand.sourcePath, cand.metaPath, cand.resumable, cand.size, cand.mtimeMs)
				}
			}()
		}
		for i := range misses {
			jobs <- i
		}
		close(jobs)
		wg.Wait()
	}
	for i, ok := range missOK {
		if ok {
			results = append(results, missMetas[i])
		}
	}
	return results
}

func discoverAntigravityRoots(env envscan.Environment) []antigravityRootSpec {
	geminiDir := env.JoinHome(".gemini")
	if geminiDir == "" {
		return nil
	}
	preferred := []struct {
		name      string
		resumable bool
	}{
		{"antigravity-cli", true},
		{"antigravity", false},
		{"antigravity-ide", false},
		{"antigravity-acp", false},
	}

	var specs []antigravityRootSpec
	added := make(map[string]bool)
	for _, p := range preferred {
		brain := filepath.Join(geminiDir, p.name, "brain")
		if info, err := os.Stat(brain); err == nil && info.IsDir() {
			added[strings.ToLower(p.name)] = true
			specs = append(specs, antigravityRootSpec{brainDir: brain, resumable: p.resumable})
		}
	}

	// 动态发现其余 ~/.gemini/antigravity* 目录
	if entries, err := os.ReadDir(geminiDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			lower := strings.ToLower(e.Name())
			if !strings.HasPrefix(lower, "antigravity") || added[lower] {
				continue
			}
			brain := filepath.Join(geminiDir, e.Name(), "brain")
			if info, err := os.Stat(brain); err == nil && info.IsDir() {
				added[lower] = true
				specs = append(specs, antigravityRootSpec{brainDir: brain, resumable: false})
			}
		}
	}
	return specs
}

func pickAntigravityTranscriptFiles(logsDir string) (sourcePath, metaPath string, size, mtimeMs int64) {
	fullPath := filepath.Join(logsDir, "transcript_full.jsonl")
	compactPath := filepath.Join(logsDir, "transcript.jsonl")

	fullInfo, fullErr := os.Stat(fullPath)
	compactInfo, compactErr := os.Stat(compactPath)
	hasFull := fullErr == nil && !fullInfo.IsDir()
	hasCompact := compactErr == nil && !compactInfo.IsDir()

	switch {
	case hasFull && hasCompact:
		return fullPath, compactPath, fullInfo.Size(), fullInfo.ModTime().UnixMilli()
	case hasFull:
		return fullPath, fullPath, fullInfo.Size(), fullInfo.ModTime().UnixMilli()
	case hasCompact:
		return compactPath, compactPath, compactInfo.Size(), compactInfo.ModTime().UnixMilli()
	default:
		return "", "", 0, 0
	}
}

func isValidAntigravityID(id string) bool {
	if id == "" {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

type antigravityStep struct {
	index int64
	data  map[string]any
}

func readAntigravitySteps(path string) ([]antigravityStep, error) {
	byIndex := make(map[int64]map[string]any)
	var fallbackIdx int64 = 1_000_000_000

	err := readJSONLLines(path, func(line []byte) error {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		if rawIdx, ok := rec["step_index"]; ok {
			idx := asInt64(rawIdx)
			byIndex[idx] = rec
		} else {
			byIndex[fallbackIdx] = rec
			fallbackIdx++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	steps := make([]antigravityStep, 0, len(byIndex))
	for idx, rec := range byIndex {
		steps = append(steps, antigravityStep{index: idx, data: rec})
	}
	sort.Slice(steps, func(i, j int) bool {
		return steps[i].index < steps[j].index
	})
	return steps, nil
}

// parseAntigravityMetaFast 仅读取首尾窗口行提取标题、模型、首尾句、结束状态与时间戳，避免扫描阶段整文件读入数十 MB 的 transcript_full.jsonl
func parseAntigravityMetaFast(env envscan.Environment, sessionID, sourcePath, metaPath string, resumable bool, size, mtimeMs int64) (SessionMeta, bool) {
	head, tail, err := readHeadTailLines(metaPath, 30, 40)
	if err != nil || (len(head) == 0 && len(tail) == 0) {
		return SessionMeta{}, false
	}

	var (
		firstPrompt  string
		lastMsg      string
		lastRole     string
		endStatus    string
		decidedEnd   bool
		model        string
		projectDir   string
		createdAt    int64
		lastActiveAt int64
	)

	inspectCommon := func(rec map[string]any) {
		ts := parseTimestampMs(firstNonNil(rec["timestamp"], rec["created_at"], rec["ts"]))
		if ts > 0 {
			if createdAt == 0 || ts < createdAt {
				createdAt = ts
			}
			if ts > lastActiveAt {
				lastActiveAt = ts
			}
		}
		if model == "" {
			if m := asString(rec["model"]); m != "" && !strings.EqualFold(m, "unknown") {
				model = m
			}
		}
		if projectDir == "" {
			projectDir = strFromMap(rec, "workspace", "cwd", "project_dir")
		}
	}

	for _, line := range head {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		inspectCommon(rec)
		if firstPrompt == "" && asString(rec["type"]) == "USER_INPUT" {
			prompt := extractAntigravityUserRequest(asString(rec["content"]))
			if prompt != "" {
				firstPrompt = prompt
			}
		}
	}

	for i := len(tail) - 1; i >= 0; i-- {
		var rec map[string]any
		if json.Unmarshal([]byte(tail[i]), &rec) != nil {
			continue
		}
		inspectCommon(rec)
		stepType := asString(rec["type"])
		source := asString(rec["source"])
		statusRaw := strings.ToUpper(strings.TrimSpace(asString(rec["status"])))

		switch {
		case stepType == "USER_INPUT":
			prompt := extractAntigravityUserRequest(asString(rec["content"]))
			if prompt != "" {
				if !decidedEnd {
					endStatus = SessionStatusWaitingReply
					decidedEnd = true
				}
				if lastMsg == "" {
					lastMsg = prompt
					lastRole = "user"
				}
			}
		case stepType == "ERROR_MESSAGE":
			errText := firstNonEmpty(asString(rec["error"]), asString(rec["content"]))
			if !decidedEnd {
				endStatus = SessionStatusError
				decidedEnd = true
			}
			if lastMsg == "" && errText != "" {
				lastMsg = errText
				lastRole = "system"
			}
		case stepType == "PLANNER_RESPONSE" || source == "MODEL":
			content := strings.TrimSpace(asString(rec["content"]))
			calls := asSlice(rec["tool_calls"])
			if !decidedEnd {
				switch statusRaw {
				case "CANCELLED", "CANCELED", "INTERRUPTED":
					endStatus = SessionStatusInterrupted
					decidedEnd = true
				case "ERROR", "INVALID", "FAILED":
					endStatus = SessionStatusError
					decidedEnd = true
				default:
					if len(calls) > 0 && content == "" {
						endStatus = SessionStatusToolPending
						decidedEnd = true
					} else if content != "" {
						endStatus = SessionStatusCompleted
						decidedEnd = true
					}
				}
			}
			if lastMsg == "" {
				if content != "" {
					lastMsg = content
					lastRole = "assistant"
				} else if len(calls) > 0 {
					if c := asMap(calls[len(calls)-1]); c != nil {
						name := firstNonEmpty(asString(c["name"]), "Tool")
						lastMsg = "[" + name + "]"
						lastRole = "tool"
					}
				}
			}
		case stepType == "GENERIC":
			errText := strings.TrimSpace(asString(rec["error"]))
			content := strings.TrimSpace(extractAnyText(rec["content"]))
			if !decidedEnd {
				switch {
				case statusRaw == "CANCELLED" || statusRaw == "CANCELED" || statusRaw == "INTERRUPTED":
					endStatus = SessionStatusInterrupted
					decidedEnd = true
				case statusRaw == "ERROR" || statusRaw == "INVALID" || errText != "":
					endStatus = SessionStatusError
					decidedEnd = true
				default:
					endStatus = SessionStatusToolPending
					decidedEnd = true
				}
			}
			if lastMsg == "" {
				if txt := firstNonEmpty(content, errText); txt != "" {
					lastMsg = txt
					lastRole = "tool"
				}
			}
		}
	}

	meta := initSessionMeta(env, antigravityAgentID, antigravityAgentName, sessionID, "antigravity-jsonl")
	meta.Title = firstPrompt
	meta.Summary = firstNonEmpty(lastMsg, firstPrompt)
	meta.FirstMessage = firstPrompt
	meta.LastMessage = lastMsg
	meta.LastMessageRole = lastRole
	meta.EndStatus = endStatus
	meta.ProjectDir = projectDir
	meta.Model = model
	meta.CreatedAt = createdAt
	meta.LastActiveAt = lastActiveAt
	if resumable {
		meta.ResumeCommand = "agy --conversation=" + QuoteShellArg(env, sessionID)
	}
	if size > 0 || mtimeMs > 0 {
		fillFileMetaKnownStat(&meta, sourcePath, size, mtimeMs)
	} else {
		fillFileMeta(&meta, sourcePath)
	}
	return meta, true
}

func extractAntigravityUserRequest(raw string) string {
	const openTag = "<USER_REQUEST>"
	const closeTag = "</USER_REQUEST>"
	if start := strings.Index(raw, openTag); start >= 0 {
		rest := raw[start+len(openTag):]
		if end := strings.Index(rest, closeTag); end >= 0 {
			return strings.TrimSpace(rest[:end])
		}
		return strings.TrimSpace(rest)
	}
	return strings.TrimSpace(raw)
}

type agyPendingCall struct {
	id      string
	rawName string
}

// loadAntigravity 解析 Antigravity transcript.jsonl 的完整步骤流
func loadAntigravity(meta SessionMeta) (SessionDetail, error) {
	steps, err := readAntigravitySteps(meta.SourcePath)
	if err != nil {
		return SessionDetail{}, err
	}

	var (
		messages     []SessionMessage
		pendingCalls []agyPendingCall
		currentModel string
	)

	for _, step := range steps {
		rec := step.data
		ts := parseTimestampMs(firstNonNil(rec["timestamp"], rec["created_at"], rec["ts"]))
		stepType := asString(rec["type"])
		source := asString(rec["source"])

		role := "system"
		injected := false
		var blocks []SessionBlock

		switch {
		case stepType == "USER_INPUT":
			role = "user"
			pendingCalls = nil
			content := extractAntigravityUserRequest(asString(rec["content"]))
			if content != "" {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: content})
			}

		case stepType == "GENERIC" || (len(pendingCalls) > 0 && isAntigravityTypedToolResult(rec, pendingCalls[0].rawName)):
			role = "tool"
			callID := "step-" + strconv.FormatInt(step.index, 10) + "-result"
			if len(pendingCalls) > 0 {
				callID = pendingCalls[0].id
				pendingCalls = pendingCalls[1:]
			}
			content := extractAnyText(rec["content"])
			errText := asString(rec["error"])
			output := content
			if strings.TrimSpace(output) == "" {
				output = errText
			}
			statusRaw := strings.ToUpper(strings.TrimSpace(asString(rec["status"])))
			status := "unknown"
			switch {
			case statusRaw == "CANCELLED" || statusRaw == "CANCELED" || statusRaw == "INTERRUPTED":
				status = "interrupted"
			case stepType == "ERROR_MESSAGE" || statusRaw == "ERROR" || statusRaw == "INVALID" || errText != "":
				status = "error"
			case statusRaw == "DONE":
				status = "ok"
			}
			if status == "interrupted" {
				blocks = append(blocks, SessionBlock{Type: BlockEvent, Status: "interrupted", Text: firstNonEmpty(output, errText, "Interrupted")})
			} else {
				blocks = append(blocks, buildToolResultBlock(callID, status, output, 0))
			}

		case stepType == "PLANNER_RESPONSE" || source == "MODEL":
			role = "assistant"
			pendingCalls = nil
			if thinking := strings.TrimSpace(asString(rec["thinking"])); thinking != "" {
				blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: thinking})
			}
			if content := strings.TrimSpace(asString(rec["content"])); content != "" {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: content})
			}
			for idx, rawCall := range asSlice(rec["tool_calls"]) {
				call := asMap(rawCall)
				if call == nil {
					continue
				}
				callID := firstNonEmpty(asString(call["id"]), "step-"+strconv.FormatInt(step.index, 10)+"-call-"+strconv.Itoa(idx))
				rawName := firstNonEmpty(asString(call["name"]), "unknown")
				if rawName == "unknown" {
					if fn := asMap(call["function"]); fn != nil {
						rawName = firstNonEmpty(asString(fn["name"]), "unknown")
					}
				}
				pendingCalls = append(pendingCalls, agyPendingCall{id: callID, rawName: rawName})
				blocks = append(blocks, buildToolCallBlock(antigravityAgentID, callID, rawName, "", call["args"]))
			}

		case stepType == "SYSTEM_MESSAGE":
			role = "system"
			injected = source == "SYSTEM_SDK"
			text := strings.TrimSpace(asString(rec["content"]))
			if text != "" {
				blocks = append(blocks, SessionBlock{Type: BlockEvent, Text: oneLineSummary(text, 240)})
			}

		case stepType == "CHECKPOINT":
			role = "system"
			if content := strings.TrimSpace(asString(rec["content"])); content != "" {
				blocks = append(blocks, SessionBlock{Type: BlockEvent, Text: truncateRunes(content, 400)})
			}

		case stepType == "ERROR_MESSAGE":
			role = "system"
			errMsg := firstNonEmpty(asString(rec["error"]), asString(rec["content"]), "Error")
			blocks = append(blocks, SessionBlock{Type: BlockEvent, Status: "error", Text: errMsg})

		default:
			if content := strings.TrimSpace(asString(rec["content"])); content != "" {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: content})
			}
		}

		msgMeta := extractAntigravityMessageMeta(rec, currentModel, role == "assistant")
		if len(blocks) == 0 && (msgMeta == nil || normalizeEndStatus(msgMeta.StopReason) == SessionStatusUnknown) {
			continue
		}

		if msgMeta != nil && msgMeta.Model != "" {
			currentModel = msgMeta.Model
		}
		messages = append(messages, SessionMessage{
			ID:        strconv.FormatInt(step.index, 10),
			Role:      role,
			Timestamp: ts,
			Injected:  injected,
			Blocks:    blocks,
			Meta:      msgMeta,
		})
	}

	return finalizeSessionDetail(meta, messages), nil
}

func isAntigravityTypedToolResult(rec map[string]any, rawName string) bool {
	kind := asString(rec["type"])
	if kind == "ERROR_MESSAGE" && firstNonEmpty(asString(rec["source"]), "SYSTEM") == "SYSTEM" {
		return true
	}
	if asString(rec["source"]) != "MODEL" || kind == "PLANNER_RESPONSE" {
		return false
	}
	switch rawName {
	case "replace_file_content", "edit_file", "multi_replace_file_content", "write_to_file", "write_file":
		return kind == "CODE_ACTION"
	case "list_dir":
		return kind == "LIST_DIRECTORY"
	case "run_command", "run_shell_command":
		return kind == "RUN_COMMAND" || kind == "RUN_SHELL_COMMAND"
	default:
		return strings.EqualFold(kind, rawName)
	}
}

func extractAntigravityMessageMeta(rec map[string]any, inheritedModel string, isAssistant bool) *MessageMeta {
	model := asString(rec["model"])
	if strings.EqualFold(strings.TrimSpace(model), "unknown") {
		model = ""
	}
	if model == "" && isAssistant {
		model = inheritedModel
	}
	stopReason := ""
	if isAssistant {
		if statusRaw := strings.TrimSpace(asString(rec["status"])); statusRaw != "" {
			if st := normalizeEndStatus(statusRaw); isExplicitTerminalStatus(st) {
				stopReason = statusRaw
			}
		}
	}
	m := &MessageMeta{
		Model:            model,
		InputTokens:      asInt64(rec["input_tokens"]),
		OutputTokens:     asInt64(rec["output_tokens"]),
		CacheReadTokens:  asInt64(rec["cache_read_tokens"]),
		CacheWriteTokens: asInt64(rec["cache_write_tokens"]),
		ReasoningTokens:  asInt64(rec["reasoning_tokens"]),
		StopReason:       stopReason,
	}
	if !isNonEmptyMessageMeta(m) {
		return nil
	}
	return m
}
