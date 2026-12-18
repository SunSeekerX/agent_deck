package sessions

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/env"
	"gopkg.in/yaml.v3"
)

// scanExtra 扫描第二梯队与生态扩展 Agent
func scanExtra(env envscan.Environment) []SessionMeta {
	return scanExtraCached(env, nil)
}

func scanExtraCached(env envscan.Environment, cache *scanCache) []SessionMeta {
	tasks := []func() []SessionMeta{
		func() []SessionMeta { return scanCopilot(env, cache) },
		func() []SessionMeta { return scanClineFamily(env, "cline", "Cline", "saoudrizwan.claude-dev", cache) },
		func() []SessionMeta {
			return scanClineFamily(env, "roo", "Roo Code", "rooveterinaryinc.roo-cline", cache)
		},
		func() []SessionMeta {
			return scanClineFamily(env, "kilocode", "Kilo Code", "kilocode.kilo-code", cache)
		},
		func() []SessionMeta { return scanHermes(env, cache) },
		func() []SessionMeta { return scanPiFamily(env, "pi", "Pi", ".pi", cache) },
		func() []SessionMeta { return scanPiFamily(env, "omp", "Oh My Pi", ".omp", cache) },
		func() []SessionMeta { return scanKimi(env, cache) },
		func() []SessionMeta { return scanOpenClaw(env, cache) },
		func() []SessionMeta { return scanAider(env, cache) },
		func() []SessionMeta { return scanGoose(env, cache) },
		func() []SessionMeta { return scanKiloCLI(env, cache) },
		func() []SessionMeta { return scanMimoCode(env, cache) },
		func() []SessionMeta { return scanZCode(env, cache) },
		func() []SessionMeta { return scanContinue(env, cache) },
		func() []SessionMeta { return scanQwenCode(env, cache) },
		func() []SessionMeta { return scanCrush(env, cache) },
		func() []SessionMeta { return scanMCode(env, cache) },
		func() []SessionMeta { return scanMistralVibe(env, cache) },
		func() []SessionMeta { return scanZed(env, cache) },
		func() []SessionMeta { return scanDSH(env, cache) },
	}
	buckets := make([][]SessionMeta, len(tasks))
	const workers = 6
	jobs := make(chan int, len(tasks))
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				buckets[idx] = tasks[idx]()
			}
		}()
	}
	for i := range tasks {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	total := 0
	for _, b := range buckets {
		total += len(b)
	}
	if total == 0 {
		return nil
	}
	all := make([]SessionMeta, 0, total)
	for _, b := range buckets {
		all = append(all, b...)
	}
	return all
}

// loadExtra 按 AgentID 分发加载第二梯队及生态扩展会话详情
func loadExtra(meta SessionMeta) (SessionDetail, error) {
	switch meta.AgentID {
	case "copilot":
		return loadCopilot(meta)
	case "cline", "roo", "kilocode":
		return loadClineFamily(meta)
	case "hermes":
		return loadHermes(meta)
	case "pi", "omp", "openclaw":
		return loadPiStyleJSONL(meta)
	case "kimi":
		return loadKimi(meta)
	case "aider":
		return loadAider(meta)
	case "goose":
		return loadGoose(meta)
	case "kilo_cli":
		return loadKiloCLI(meta)
	case "mimo_code":
		return loadMimoCode(meta)
	case "zcode":
		return loadZCode(meta)
	case "continue":
		return loadContinue(meta)
	case "qwen_code":
		return loadQwenCode(meta)
	case "crush":
		return loadCrush(meta)
	case "mcode":
		return loadMCode(meta)
	case "mistral_vibe":
		return loadMistralVibe(meta)
	case "zed":
		return loadZed(meta)
	case "dsh":
		return loadDSH(meta)
	default:
		return SessionDetail{}, fmt.Errorf("不支持的会话类型: %s", meta.AgentID)
	}
}

// ─── Copilot CLI ──────────────────────────────────────────────────────────

func scanCopilot(env envscan.Environment, cache *scanCache) []SessionMeta {
	root := env.JoinHome(".copilot", "session-state")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	dirNames := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			dirNames = append(dirNames, entry.Name())
		}
	}
	if len(dirNames) == 0 {
		return nil
	}

	scanOne := func(dirName string) (SessionMeta, bool) {
		dir := filepath.Join(root, dirName)
		eventsPath := filepath.Join(dir, "events.jsonl")
		evInfo, err := os.Stat(eventsPath)
		if err != nil {
			return SessionMeta{}, false
		}
		evSize := evInfo.Size()
		evMtime := evInfo.ModTime().UnixMilli()
		if cached, hit := cache.hit(env, eventsPath, evSize, evMtime); hit {
			return cached, true
		}
		var ws struct {
			ID        string `yaml:"id"`
			CWD       string `yaml:"cwd"`
			Name      string `yaml:"name"`
			Summary   string `yaml:"summary"`
			CreatedAt string `yaml:"created_at"`
			UpdatedAt string `yaml:"updated_at"`
		}
		if rawWS, err := os.ReadFile(filepath.Join(dir, "workspace.yaml")); err == nil {
			_ = yaml.Unmarshal(rawWS, &ws)
		}

		head, tail, err := readHeadTailLines(eventsPath, 32, 24)
		if err != nil {
			return SessionMeta{}, false
		}
		sessionID := strings.TrimSpace(ws.ID)
		projectDir := strings.TrimSpace(ws.CWD)
		createdAt := parseTimestampMs(ws.CreatedAt)
		updatedAt := parseTimestampMs(ws.UpdatedAt)
		firstPrompt := ""
		lastMsg := ""
		lastRole := ""
		endStatus := ""
		decidedEnd := false

		for _, line := range head {
			var ev map[string]any
			if json.Unmarshal([]byte(line), &ev) != nil {
				continue
			}
			data := asMap(ev["data"])
			switch asString(ev["type"]) {
			case "session.start":
				if data != nil {
					if sessionID == "" {
						sessionID = asString(data["sessionId"])
					}
					if projectDir == "" {
						if ctx := asMap(data["context"]); ctx != nil {
							projectDir = asString(ctx["cwd"])
						}
					}
					if createdAt == 0 {
						createdAt = parseTimestampMs(data["startTime"])
					}
				}
			case "user.message":
				if firstPrompt == "" && data != nil && data["parentToolCallId"] == nil {
					firstPrompt = strings.TrimSpace(asString(data["content"]))
				}
			}
		}

		for i := len(tail) - 1; i >= 0; i-- {
			var ev map[string]any
			if json.Unmarshal([]byte(tail[i]), &ev) != nil {
				continue
			}
			if ts := parseTimestampMs(ev["timestamp"]); ts > updatedAt {
				updatedAt = ts
			}
			data := asMap(ev["data"])
			if data == nil || data["parentToolCallId"] != nil {
				continue
			}
			switch asString(ev["type"]) {
			case "assistant.message":
				text := strings.TrimSpace(asString(data["content"]))
				reqs := asSlice(data["toolRequests"])
				if text != "" {
					if !decidedEnd {
						endStatus = SessionStatusCompleted
						decidedEnd = true
					}
					if lastMsg == "" {
						lastMsg = text
						lastRole = "assistant"
					}
				} else if len(reqs) > 0 {
					if !decidedEnd {
						endStatus = SessionStatusToolPending
						decidedEnd = true
					}
					if lastMsg == "" {
						if r := asMap(reqs[len(reqs)-1]); r != nil {
							lastMsg = "[" + firstNonEmpty(asString(r["name"]), "Tool") + "]"
							lastRole = "assistant"
						}
					}
				}
			case "user.message":
				if text := strings.TrimSpace(asString(data["content"])); text != "" {
					if !decidedEnd {
						endStatus = SessionStatusWaitingReply
						decidedEnd = true
					}
					if lastMsg == "" {
						lastMsg = text
						lastRole = "user"
					}
				}
			case "tool.execution_complete":
				succ, hasSucc := data["success"].(bool)
				errStr := strings.TrimSpace(asString(data["error"]))
				if !decidedEnd {
					if (hasSucc && !succ) || errStr != "" {
						endStatus = SessionStatusError
					} else {
						endStatus = SessionStatusToolPending
					}
					decidedEnd = true
				}
				if lastMsg == "" {
					if out := firstNonEmpty(errStr, extractAnyText(data["result"])); out != "" {
						lastMsg = out
						lastRole = "tool"
					}
				}
			}
		}

		if sessionID == "" {
			sessionID = dirName
		}
		meta := initSessionMeta(env, "copilot", "GitHub Copilot CLI", sessionID, "copilot-jsonl")
		meta.Title = firstNonEmpty(ws.Name, firstPrompt)
		meta.Summary = firstNonEmpty(ws.Summary, lastMsg, firstPrompt)
		meta.FirstMessage = firstPrompt
		meta.LastMessage = lastMsg
		meta.LastMessageRole = lastRole
		meta.EndStatus = endStatus
		meta.ProjectDir = projectDir
		meta.CreatedAt = createdAt
		meta.LastActiveAt = updatedAt
		meta.ResumeCommand = "copilot --resume " + QuoteShellArg(env, sessionID)
		fillFileMetaKnownStat(&meta, eventsPath, evSize, evMtime)
		return meta, true
	}

	metas := make([]SessionMeta, len(dirNames))
	okFlags := make([]bool, len(dirNames))
	if len(dirNames) <= 4 {
		for i, name := range dirNames {
			metas[i], okFlags[i] = scanOne(name)
		}
	} else {
		workers := 4
		jobs := make(chan int, len(dirNames))
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					metas[idx], okFlags[idx] = scanOne(dirNames[idx])
				}
			}()
		}
		for i := range dirNames {
			jobs <- i
		}
		close(jobs)
		wg.Wait()
	}

	results := make([]SessionMeta, 0, len(dirNames))
	for i, ok := range okFlags {
		if ok {
			results = append(results, metas[i])
		}
	}
	return results
}

func loadCopilot(meta SessionMeta) (SessionDetail, error) {
	var messages []SessionMessage
	err := readJSONLLines(meta.SourcePath, func(line []byte) error {
		var ev map[string]any
		if json.Unmarshal(line, &ev) != nil {
			return nil
		}
		data := asMap(ev["data"])
		if data == nil || data["parentToolCallId"] != nil {
			return nil
		}
		ts := parseTimestampMs(ev["timestamp"])
		switch asString(ev["type"]) {
		case "user.message":
			if text := strings.TrimSpace(asString(data["content"])); text != "" {
				messages = append(messages, SessionMessage{
					Role:      "user",
					Timestamp: ts,
					Blocks:    []SessionBlock{{Type: BlockText, Text: text}},
				})
			}
		case "assistant.message":
			var blocks []SessionBlock
			if text := strings.TrimSpace(asString(data["content"])); text != "" {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: text})
			}
			for _, rawReq := range asSlice(data["toolRequests"]) {
				req := asMap(rawReq)
				if req == nil {
					continue
				}
				name := firstNonEmpty(asString(req["name"]), "tool")
				callID := firstNonEmpty(asString(req["toolCallId"]), asString(req["id"]))
				blocks = append(blocks, buildToolCallBlock("copilot", callID, name, "", req["arguments"]))
			}
			if len(blocks) > 0 {
				messages = append(messages, SessionMessage{
					Role:      "assistant",
					Timestamp: ts,
					Blocks:    blocks,
				})
			}
		case "tool.execution_complete":
			callID := firstNonEmpty(asString(data["toolCallId"]), asString(data["id"]))
			out := firstNonEmpty(extractAnyText(data["result"]), asString(data["error"]))
			status := "ok"
			if succ, ok := data["success"].(bool); (ok && !succ) || asString(data["error"]) != "" {
				status = "error"
			}
			messages = append(messages, SessionMessage{
				Role:      "tool",
				Timestamp: ts,
				Blocks:    []SessionBlock{buildToolResultBlock(callID, status, out, 0)},
			})
		}
		return nil
	})
	if err != nil {
		return SessionDetail{}, err
	}
	return finalizeSessionDetail(meta, messages), nil
}

// ─── Cline / Roo Code ─────────────────────────────────────────────────────

func scanClineFamily(env envscan.Environment, agentID, agentName, extID string, cache *scanCache) []SessionMeta {
	editors := []string{"Code", "Cursor", "Windsurf", "Code - Insiders"}
	var results []SessionMeta
	seen := make(map[string]bool)

	for _, editor := range editors {
		tasksDir := env.JoinAppData(editor, "User", "globalStorage", extID, "tasks")
		entries, err := os.ReadDir(tasksDir)
		if err != nil {
			continue
		}
		taskIDs := make([]string, 0, len(entries))
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			taskID := entry.Name()
			if seen[taskID] {
				continue
			}
			taskIDs = append(taskIDs, taskID)
		}
		if len(taskIDs) == 0 {
			continue
		}
		scanTask := func(taskID string) (SessionMeta, bool) {
			histPath := filepath.Join(tasksDir, taskID, "api_conversation_history.json")
			hInfo, err := os.Stat(histPath)
			if err != nil {
				return SessionMeta{}, false
			}
			hSize := hInfo.Size()
			hMtime := hInfo.ModTime().UnixMilli()
			if cached, hit := cache.hit(env, histPath, hSize, hMtime); hit {
				return cached, true
			}
			raw, err := os.ReadFile(histPath)
			if err != nil {
				return SessionMeta{}, false
			}
			var list []map[string]any
			if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
				return SessionMeta{}, false
			}
			firstPrompt := ""
			for _, m := range list {
				if asString(m["role"]) == "user" {
					if t := strings.TrimSpace(extractAnyText(m["content"])); t != "" {
						firstPrompt = t
						break
					}
				}
			}
			lastMsg := ""
			lastRole := ""
			endStatus := ""
			for i := len(list) - 1; i >= 0; i-- {
				role := strings.ToLower(asString(list[i]["role"]))
				if role != "user" && role != "assistant" {
					continue
				}
				text := strings.TrimSpace(extractAnyText(list[i]["content"]))
				if text != "" {
					lastMsg = text
					lastRole = role
					if role == "assistant" {
						endStatus = SessionStatusCompleted
					} else {
						endStatus = SessionStatusWaitingReply
					}
					break
				}
			}
			meta := initSessionMeta(env, agentID, agentName, taskID, agentID+"-json")
			meta.Title = firstPrompt
			meta.Summary = firstNonEmpty(lastMsg, firstPrompt)
			meta.FirstMessage = firstPrompt
			meta.LastMessage = lastMsg
			meta.LastMessageRole = lastRole
			meta.EndStatus = endStatus
			meta.MessageCount = len(list)
			if created, err := strconv.ParseInt(taskID, 10, 64); err == nil {
				meta.CreatedAt = normalizeUnixMs(created)
			}
			fillFileMetaKnownStat(&meta, histPath, hSize, hMtime)
			return meta, true
		}

		metas := make([]SessionMeta, len(taskIDs))
		okFlags := make([]bool, len(taskIDs))
		if len(taskIDs) <= 4 {
			for i, tid := range taskIDs {
				metas[i], okFlags[i] = scanTask(tid)
			}
		} else {
			workers := 4
			jobs := make(chan int, len(taskIDs))
			var wg sync.WaitGroup
			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for idx := range jobs {
						metas[idx], okFlags[idx] = scanTask(taskIDs[idx])
					}
				}()
			}
			for i := range taskIDs {
				jobs <- i
			}
			close(jobs)
			wg.Wait()
		}
		for i, ok := range okFlags {
			if ok && !seen[taskIDs[i]] {
				seen[taskIDs[i]] = true
				results = append(results, metas[i])
			}
		}
	}
	return results
}

func loadClineFamily(meta SessionMeta) (SessionDetail, error) {
	raw, err := os.ReadFile(meta.SourcePath)
	if err != nil {
		return SessionDetail{}, err
	}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		return SessionDetail{}, err
	}

	messages := make([]SessionMessage, 0, len(list))
	for _, item := range list {
		role := firstNonEmpty(strings.ToLower(asString(item["role"])), "assistant")
		var blocks []SessionBlock
		switch content := item["content"].(type) {
		case string:
			if strings.TrimSpace(content) != "" {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: content})
			}
		case []any:
			for _, rawBlk := range content {
				blk := asMap(rawBlk)
				if blk == nil {
					continue
				}
				switch asString(blk["type"]) {
				case "text":
					if t := strings.TrimSpace(asString(blk["text"])); t != "" {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
					}
				case "thinking":
					if t := strings.TrimSpace(asString(blk["thinking"])); t != "" {
						blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
					}
				case "tool_use":
					blocks = append(blocks, buildToolCallBlock(meta.AgentID, asString(blk["id"]), asString(blk["name"]), "", blk["input"]))
				case "tool_result":
					status := "ok"
					if asBool(blk["is_error"]) {
						status = "error"
					}
					blocks = append(blocks, buildToolResultBlock(asString(blk["tool_use_id"]), status, extractAnyText(blk["content"]), 0))
				}
			}
		}
		if len(blocks) > 0 {
			messages = append(messages, SessionMessage{
				Role:      role,
				Timestamp: parseTimestampMs(item["ts"]),
				Blocks:    blocks,
			})
		}
	}
	return finalizeSessionDetail(meta, messages), nil
}

// ─── Hermes ───────────────────────────────────────────────────────────────

func scanHermes(env envscan.Environment, cache *scanCache) []SessionMeta {
	hermesDir := env.JoinHome(".hermes")
	if hermesDir == "" {
		return nil
	}
	var results []SessionMeta
	seen := make(map[string]bool)

	// 1. 优先读取 ~/.hermes/state.db（命中库级缓存时跳过打开 SQLite）
	dbPath := filepath.Join(hermesDir, "state.db")
	if dbSz, dbMt, ok := effectiveSQLiteStat(dbPath); ok {
		if cached, hit := cache.hitMulti(env, "hermes", dbPath, dbSz, dbMt); hit {
			for _, m := range cached {
				seen[m.SessionID] = true
				results = append(results, m)
			}
		} else if db, err := openSQLiteReadOnly(dbPath); err == nil {
			if sqliteTableExists(db, "sessions") {
				rows, qerr := db.Query("SELECT id, COALESCE(title, ''), COALESCE(model, ''), COALESCE(created_at, 0), COALESCE(updated_at, 0) FROM sessions ORDER BY rowid DESC LIMIT 300")
				if qerr == nil {
					var dbMetas []SessionMeta
					for rows.Next() {
						var id, title, model string
						var created, updated any
						if rows.Scan(&id, &title, &model, &created, &updated) != nil || strings.TrimSpace(id) == "" {
							continue
						}
						seen[id] = true
						meta := initSessionMeta(env, "hermes", "Hermes", id, "hermes-sqlite")
						meta.Title = strings.TrimSpace(title)
						meta.Summary = meta.Title
						meta.Model = strings.TrimSpace(model)
						meta.CreatedAt = parseTimestampMs(created)
						meta.LastActiveAt = parseTimestampMs(updated)
						meta.SourcePath = "sqlite:" + dbPath + ":" + id
						meta.SourceSize = dbSz
						meta.SourceMtime = dbMt
						dbMetas = append(dbMetas, meta)
					}
					_ = rows.Close()
					enrichHermesSQLitePreviews(db, dbMetas)
					for i := range dbMetas {
						fillFileMeta(&dbMetas[i], "")
					}
					results = append(results, dbMetas...)
				} else {
					for _, m := range cache.fallbackMulti(env, "hermes", dbPath) {
						seen[m.SessionID] = true
						results = append(results, m)
					}
				}
			}
			_ = db.Close()
		} else {
			for _, m := range cache.fallbackMulti(env, "hermes", dbPath) {
				seen[m.SessionID] = true
				results = append(results, m)
			}
		}
	}

	// 2. 回退读取 ~/.hermes/sessions/*.jsonl
	sessDir := filepath.Join(hermesDir, "sessions")
	if entries, err := os.ReadDir(sessDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".jsonl") {
				continue
			}
			fullPath := filepath.Join(sessDir, e.Name())
			id := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
			if seen[id] {
				continue
			}
			if info, ierr := e.Info(); ierr == nil {
				if cached, hit := cache.hit(env, fullPath, info.Size(), info.ModTime().UnixMilli()); hit {
					seen[id] = true
					results = append(results, cached)
					continue
				}
			}
			head, tail, err := readHeadTailLines(fullPath, 10, 20)
			if err != nil {
				continue
			}
			firstUser := ""
			for _, line := range head {
				var rec map[string]any
				if json.Unmarshal([]byte(line), &rec) == nil && asString(rec["role"]) == "user" {
					if t := strings.TrimSpace(extractAnyText(rec["content"])); t != "" {
						firstUser = t
						break
					}
				}
			}
			lastMsg, lastRole, endStatus := "", "", ""
			for i := len(tail) - 1; i >= 0; i-- {
				var rec map[string]any
				if json.Unmarshal([]byte(tail[i]), &rec) != nil {
					continue
				}
				role := strings.ToLower(asString(rec["role"]))
				if role != "user" && role != "assistant" && role != "tool" {
					continue
				}
				text := strings.TrimSpace(extractAnyText(rec["content"]))
				if text != "" {
					lastMsg = text
					lastRole = role
					switch role {
					case "assistant":
						endStatus = SessionStatusCompleted
					case "user":
						endStatus = SessionStatusWaitingReply
					case "tool":
						endStatus = SessionStatusToolPending
					}
					break
				}
			}
			seen[id] = true
			meta := initSessionMeta(env, "hermes", "Hermes", id, "hermes-jsonl")
			meta.Title = firstUser
			meta.Summary = firstNonEmpty(lastMsg, firstUser)
			meta.FirstMessage = firstUser
			meta.LastMessage = lastMsg
			meta.LastMessageRole = lastRole
			meta.EndStatus = endStatus
			fillFileMeta(&meta, fullPath)
			results = append(results, meta)
		}
	}
	return results
}

func enrichHermesSQLitePreviews(db *sql.DB, list []SessionMeta) {
	if db == nil || len(list) == 0 || !sqliteTableExists(db, "messages") {
		return
	}
	idxByID := make(map[string]int, len(list))
	for i := range list {
		idxByID[list[i].SessionID] = i
	}
	rows, err := db.Query(`
		WITH ranked AS (
			SELECT session_id, LOWER(COALESCE(role, '')) AS role, COALESCE(content, '') AS content,
			       ROW_NUMBER() OVER (PARTITION BY session_id, CASE WHEN LOWER(COALESCE(role, '')) = 'user' THEN 1 ELSE 0 END ORDER BY rowid ASC) AS rn_user,
			       ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY rowid DESC) AS rn_last
			FROM messages
			WHERE LOWER(COALESCE(role, '')) IN ('user', 'assistant', 'tool')
			  AND TRIM(COALESCE(content, '')) <> ''
		)
		SELECT session_id, role, content,
		       CASE WHEN role = 'user' AND rn_user = 1 THEN 1 ELSE 0 END AS is_first,
		       CASE WHEN rn_last = 1 THEN 1 ELSE 0 END AS is_last
		FROM ranked
		WHERE (role = 'user' AND rn_user = 1) OR rn_last = 1
	`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var sessID, role, content string
		var isFirst, isLast int
		if rows.Scan(&sessID, &role, &content, &isFirst, &isLast) != nil {
			continue
		}
		idx, ok := idxByID[sessID]
		if !ok {
			continue
		}
		content = strings.TrimSpace(strings.TrimPrefix(content, "\x00json:"))
		if content == "" {
			continue
		}
		if isFirst == 1 && list[idx].FirstMessage == "" {
			list[idx].FirstMessage = content
		}
		if isLast == 1 {
			list[idx].LastMessage = content
			list[idx].LastMessageRole = role
			switch role {
			case "assistant":
				list[idx].EndStatus = SessionStatusCompleted
			case "user":
				list[idx].EndStatus = SessionStatusWaitingReply
			case "tool":
				list[idx].EndStatus = SessionStatusToolPending
			}
		}
	}
}

func loadHermes(meta SessionMeta) (SessionDetail, error) {
	if dbPath, sessID, ok := parseOpenCodeSQLiteSource(meta.SourcePath, meta.SessionID); ok {
		db, err := openSQLiteReadOnly(dbPath)
		if err != nil {
			return SessionDetail{}, err
		}
		defer db.Close()
		if !sqliteTableExists(db, "messages") {
			return finalizeSessionDetail(meta, nil), nil
		}
		rows, err := db.Query("SELECT role, COALESCE(content, ''), COALESCE(created_at, 0) FROM messages WHERE session_id = ? ORDER BY rowid ASC", sessID)
		if err != nil {
			return SessionDetail{}, err
		}
		defer rows.Close()
		var messages []SessionMessage
		for rows.Next() {
			var role, content string
			var ts any
			if rows.Scan(&role, &content, &ts) != nil {
				continue
			}
			content = strings.TrimPrefix(content, "\x00json:")
			if strings.TrimSpace(content) == "" {
				continue
			}
			messages = append(messages, SessionMessage{
				Role:      firstNonEmpty(role, "assistant"),
				Timestamp: parseTimestampMs(ts),
				Injected:  role == "system",
				Blocks:    []SessionBlock{{Type: BlockText, Text: content}},
			})
		}
		return finalizeSessionDetail(meta, messages), nil
	}

	var messages []SessionMessage
	err := readJSONLLines(meta.SourcePath, func(line []byte) error {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		role := firstNonEmpty(asString(rec["role"]), "assistant")
		var blocks []SessionBlock
		if t := strings.TrimSpace(extractAnyText(rec["content"])); t != "" {
			if role == "tool" {
				blocks = append(blocks, buildToolResultBlock(asString(rec["tool_call_id"]), "ok", t, 0))
			} else {
				blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
			}
		}
		blocks = append(blocks, parseOpenAIToolCalls("hermes", rec["tool_calls"])...)
		if len(blocks) > 0 {
			messages = append(messages, SessionMessage{
				Role:      role,
				Timestamp: parseTimestampMs(rec["timestamp"]),
				Injected:  role == "system",
				Blocks:    blocks,
			})
		}
		return nil
	})
	if err != nil {
		return SessionDetail{}, err
	}
	return finalizeSessionDetail(meta, messages), nil
}

// ─── Pi / Oh My Pi / OpenClaw ─────────────────────────────────────────────

func scanPiFamily(env envscan.Environment, agentID, agentName, dotDir string, cache *scanCache) []SessionMeta {
	candidates := []string{
		env.JoinHome(dotDir, "agent", "sessions"),
		env.JoinHome(dotDir, "sessions"),
	}
	var results []SessionMeta
	seen := make(map[string]bool)

	for _, root := range candidates {
		if root == "" {
			continue
		}
		if _, err := os.Stat(root); err != nil {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".jsonl") {
				return nil
			}
			if info, ierr := d.Info(); ierr == nil {
				if cached, hit := cache.hit(env, path, info.Size(), info.ModTime().UnixMilli()); hit && !seen[cached.SessionID] {
					seen[cached.SessionID] = true
					results = append(results, cached)
					return nil
				}
			}
			meta, ok := parsePiStyleMeta(env, agentID, agentName, path, nil)
			if !ok || seen[meta.SessionID] {
				return nil
			}
			seen[meta.SessionID] = true
			results = append(results, meta)
			return nil
		})
	}
	return results
}

func scanOpenClaw(env envscan.Environment, cache *scanCache) []SessionMeta {
	roots := []string{
		env.JoinHome(".openclaw", "agents"),
		env.JoinHome(".clawdbot", "agents"),
	}
	var results []SessionMeta
	seen := make(map[string]bool)

	for _, agentsDir := range roots {
		agentEntries, err := os.ReadDir(agentsDir)
		if err != nil {
			continue
		}
		for _, ae := range agentEntries {
			if !ae.IsDir() {
				continue
			}
			sessDir := filepath.Join(agentsDir, ae.Name(), "sessions")
			entries, err := os.ReadDir(sessDir)
			if err != nil {
				continue
			}
			var displayNames map[string]string
			loadedNames := false
			for _, e := range entries {
				if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".jsonl") {
					continue
				}
				path := filepath.Join(sessDir, e.Name())
				if info, ierr := e.Info(); ierr == nil {
					if cached, hit := cache.hit(env, path, info.Size(), info.ModTime().UnixMilli()); hit && !seen[cached.SessionID] {
						seen[cached.SessionID] = true
						results = append(results, cached)
						continue
					}
				}
				if !loadedNames {
					displayNames = loadOpenClawDisplayNames(filepath.Join(sessDir, "sessions.json"))
					loadedNames = true
				}
				meta, ok := parsePiStyleMeta(env, "openclaw", "OpenClaw", path, displayNames)
				if !ok || seen[meta.SessionID] {
					continue
				}
				seen[meta.SessionID] = true
				results = append(results, meta)
			}
		}
	}
	return results
}

func loadOpenClawDisplayNames(indexPath string) map[string]string {
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		return nil
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	names := make(map[string]string)
	for _, v := range doc {
		entry := asMap(v)
		if entry == nil {
			continue
		}
		if id, name := asString(entry["sessionId"]), strings.TrimSpace(asString(entry["displayName"])); id != "" && name != "" {
			names[id] = name
		}
	}
	return names
}

func parsePiStyleMeta(env envscan.Environment, agentID, agentName, path string, displayNames map[string]string) (SessionMeta, bool) {
	head, tail, err := readHeadTailLines(path, 25, 25)
	if err != nil || len(head) == 0 {
		return SessionMeta{}, false
	}

	var (
		sessionID    string
		projectDir   string
		title        string
		firstUser    string
		lastMsg      string
		lastRole     string
		endStatus    string
		decidedEnd   bool
		createdAt    int64
		lastActiveAt int64
	)

	for _, line := range head {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		switch asString(rec["type"]) {
		case "session":
			sessionID = firstNonEmpty(sessionID, asString(rec["id"]))
			projectDir = firstNonEmpty(projectDir, asString(rec["cwd"]))
			title = firstNonEmpty(title, asString(rec["title"]))
			if createdAt == 0 {
				createdAt = parseTimestampMs(rec["timestamp"])
			}
		case "title":
			title = firstNonEmpty(asString(rec["title"]), title)
		case "message":
			if msg := asMap(rec["message"]); msg != nil && asString(msg["role"]) == "user" && firstUser == "" {
				firstUser = strings.TrimSpace(extractAnyText(msg["content"]))
			}
		}
	}

	for i := len(tail) - 1; i >= 0; i-- {
		var rec map[string]any
		if json.Unmarshal([]byte(tail[i]), &rec) != nil {
			continue
		}
		if lastActiveAt == 0 {
			lastActiveAt = parseTimestampMs(rec["timestamp"])
		}
		if asString(rec["type"]) == "session_info" {
			if name := strings.TrimSpace(asString(rec["name"])); name != "" {
				title = name
			}
		}
		if asString(rec["type"]) == "message" {
			if msg := asMap(rec["message"]); msg != nil {
				role := firstNonEmpty(asString(msg["role"]), "assistant")
				if role == "toolResult" {
					role = "tool"
				}
				if role == "user" || role == "assistant" || role == "tool" {
					text := strings.TrimSpace(extractAnyText(msg["content"]))
					if !decidedEnd {
						if role == "tool" {
							if asBool(msg["isError"]) {
								endStatus = SessionStatusError
							} else {
								endStatus = SessionStatusToolPending
							}
							decidedEnd = true
						} else if role == "user" && text != "" {
							endStatus = SessionStatusWaitingReply
							decidedEnd = true
						} else if role == "assistant" {
							if st := normalizeEndStatus(asString(msg["stopReason"])); st != SessionStatusUnknown {
								endStatus = st
								decidedEnd = true
							} else if text != "" {
								endStatus = SessionStatusCompleted
								decidedEnd = true
							}
						}
					}
					if lastMsg == "" && text != "" {
						lastMsg = text
						lastRole = role
					}
				}
			}
		}
	}

	if sessionID == "" {
		sessionID = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	if displayNames != nil && displayNames[sessionID] != "" {
		title = displayNames[sessionID]
	}

	meta := initSessionMeta(env, agentID, agentName, sessionID, agentID+"-jsonl")
	meta.Title = firstNonEmpty(title, firstUser)
	meta.Summary = firstNonEmpty(lastMsg, firstUser, title)
	meta.FirstMessage = firstUser
	meta.LastMessage = lastMsg
	meta.LastMessageRole = lastRole
	meta.EndStatus = endStatus
	meta.ProjectDir = projectDir
	meta.CreatedAt = createdAt
	meta.LastActiveAt = lastActiveAt
	if agentID == "pi" {
		cmdPath := WSLPathForCommand(env, path)
		meta.ResumeCommand = "pi --session " + QuoteShellArg(env, cmdPath)
	} else if agentID == "omp" {
		cmdPath := WSLPathForCommand(env, path)
		meta.ResumeCommand = "omp --resume " + QuoteShellArg(env, cmdPath)
	}
	fillFileMeta(&meta, path)
	return meta, true
}

func loadPiStyleJSONL(meta SessionMeta) (SessionDetail, error) {
	var messages []SessionMessage
	err := readJSONLLines(meta.SourcePath, func(line []byte) error {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		ts := parseTimestampMs(rec["timestamp"])
		switch asString(rec["type"]) {
		case "message":
			msgObj := asMap(rec["message"])
			if msgObj == nil {
				return nil
			}
			role := firstNonEmpty(asString(msgObj["role"]), "assistant")
			var blocks []SessionBlock
			switch content := msgObj["content"].(type) {
			case string:
				if strings.TrimSpace(content) != "" {
					if role == "toolResult" || role == "tool" {
						role = "tool"
						status := "ok"
						if asBool(msgObj["isError"]) {
							status = "error"
						}
						blocks = append(blocks, buildToolResultBlock(asString(msgObj["toolCallId"]), status, content, 0))
					} else {
						blocks = append(blocks, SessionBlock{Type: BlockText, Text: content})
					}
				}
			case []any:
				for _, rawItem := range content {
					item := asMap(rawItem)
					if item == nil {
						continue
					}
					switch asString(item["type"]) {
					case "text":
						if t := strings.TrimSpace(asString(item["text"])); t != "" {
							blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
						}
					case "thinking":
						if t := strings.TrimSpace(firstNonEmpty(asString(item["thinking"]), asString(item["text"]))); t != "" {
							blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
						}
					case "toolCall":
						blocks = append(blocks, buildToolCallBlock(meta.AgentID, asString(item["id"]), asString(item["name"]), "", item["arguments"]))
					}
				}
				if role == "toolResult" {
					role = "tool"
					out := extractAnyText(content)
					status := "ok"
					if asBool(msgObj["isError"]) {
						status = "error"
					}
					blocks = []SessionBlock{buildToolResultBlock(asString(msgObj["toolCallId"]), status, out, 0)}
				}
			}
			var msgMeta *MessageMeta
			if role == "assistant" {
				mm := &MessageMeta{
					Model:      asString(msgObj["model"]),
					StopReason: asString(msgObj["stopReason"]),
				}
				if isNonEmptyMessageMeta(mm) {
					msgMeta = mm
				}
			}
			if len(blocks) > 0 || (msgMeta != nil && normalizeEndStatus(msgMeta.StopReason) != SessionStatusUnknown) {
				messages = append(messages, SessionMessage{
					ID:        asString(rec["id"]),
					Role:      role,
					Timestamp: ts,
					Injected:  role == "system",
					Blocks:    blocks,
					Meta:      msgMeta,
				})
			}
		case "compaction":
			if sum := strings.TrimSpace(asString(rec["summary"])); sum != "" {
				messages = append(messages, SessionMessage{
					Role:      "system",
					Timestamp: ts,
					Blocks:    []SessionBlock{{Type: BlockEvent, Text: truncateRunes(sum, 400)}},
				})
			}
		}
		return nil
	})
	if err != nil {
		return SessionDetail{}, err
	}
	return finalizeSessionDetail(meta, messages), nil
}

// ─── Kimi Code ────────────────────────────────────────────────────────────

func pickKimiSessionFile(dir string) (string, os.FileInfo, bool) {
	candidates := []string{
		filepath.Join(dir, "agents", "main", "wire.jsonl"),
		filepath.Join(dir, "context.jsonl"),
		filepath.Join(dir, "wire.jsonl"),
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, info, true
		}
	}
	return "", nil, false
}

func extractKimiText(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case []any:
		parts := make([]string, 0, len(val))
		for _, item := range val {
			if m := asMap(item); m != nil {
				pt := strings.ToLower(asString(m["type"]))
				if pt == "think" || pt == "thinking" || pt == "image" || pt == "input_image" {
					continue
				}
				if t := asString(m["text"]); strings.TrimSpace(t) != "" {
					parts = append(parts, t)
					continue
				}
				if c := extractKimiText(m["content"]); strings.TrimSpace(c) != "" {
					parts = append(parts, c)
				}
			} else if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		pt := strings.ToLower(asString(val["type"]))
		if pt == "think" || pt == "thinking" {
			return ""
		}
		if t := asString(val["text"]); strings.TrimSpace(t) != "" {
			return t
		}
		if c, ok := val["content"]; ok {
			return extractKimiText(c)
		}
		return ""
	default:
		return ""
	}
}

func mapKimiTurnEndStatus(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "completed", "done", "success", "finished":
		return SessionStatusCompleted
	case "cancelled", "canceled", "aborted", "interrupted", "blocked":
		return SessionStatusInterrupted
	case "failed", "error":
		return SessionStatusError
	default:
		return normalizeEndStatus(reason)
	}
}

func parseKimiMessageObject(msg map[string]any, ts int64) (SessionMessage, bool) {
	if msg == nil {
		return SessionMessage{}, false
	}
	role := strings.ToLower(strings.TrimSpace(asString(msg["role"])))
	if role == "" || strings.HasPrefix(role, "_") {
		return SessionMessage{}, false
	}
	if role != "user" && role != "assistant" && role != "tool" && role != "system" {
		return SessionMessage{}, false
	}

	callID := firstNonEmpty(asString(msg["toolCallId"]), asString(msg["tool_call_id"]), asString(msg["id"]))
	isErr := asBool(msg["isError"]) || asBool(msg["is_error"])

	if role == "tool" {
		out := strings.TrimSpace(extractKimiText(msg["content"]))
		status := "ok"
		if isErr {
			status = "error"
		}
		if out == "" && callID == "" && !isErr {
			return SessionMessage{}, false
		}
		return SessionMessage{
			ID:        asString(msg["id"]),
			Role:      "tool",
			Timestamp: ts,
			Blocks:    []SessionBlock{buildToolResultBlock(callID, status, out, 0)},
		}, true
	}

	var blocks []SessionBlock
	switch content := msg["content"].(type) {
	case string:
		if strings.TrimSpace(content) != "" {
			blocks = append(blocks, SessionBlock{Type: BlockText, Text: content})
		}
	case []any:
		for _, rawPart := range content {
			if s, ok := rawPart.(string); ok {
				if strings.TrimSpace(s) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: s})
				}
				continue
			}
			part := asMap(rawPart)
			if part == nil {
				continue
			}
			switch strings.ToLower(asString(part["type"])) {
			case "text":
				if t := asString(part["text"]); strings.TrimSpace(t) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			case "think", "thinking":
				if t := firstNonEmpty(asString(part["think"]), asString(part["thinking"]), asString(part["text"])); t != "" {
					blocks = append(blocks, SessionBlock{Type: BlockThinking, Text: t})
				}
			case "tool_call", "toolcall", "tool_use":
				tcID := firstNonEmpty(asString(part["id"]), asString(part["toolCallId"]), asString(part["tool_call_id"]))
				tcName := firstNonEmpty(asString(part["name"]), "tool")
				tcArgs := firstNonNil(part["arguments"], part["input"])
				blocks = append(blocks, buildToolCallBlock("kimi", tcID, tcName, "", tcArgs))
			case "tool_result", "toolresult":
				trID := firstNonEmpty(asString(part["toolCallId"]), asString(part["tool_call_id"]), asString(part["tool_use_id"]), asString(part["id"]))
				st := "ok"
				if asBool(part["isError"]) || asBool(part["is_error"]) {
					st = "error"
				}
				blocks = append(blocks, buildToolResultBlock(trID, st, extractKimiText(firstNonNil(part["content"], part["output"], part["text"])), 0))
			default:
				if t := asString(part["text"]); strings.TrimSpace(t) != "" {
					blocks = append(blocks, SessionBlock{Type: BlockText, Text: t})
				}
			}
		}
	}

	if rawCalls := firstNonNil(msg["toolCalls"], msg["tool_calls"]); rawCalls != nil {
		blocks = append(blocks, parseOpenAIToolCalls("kimi", rawCalls)...)
	}

	var msgMeta *MessageMeta
	if role == "assistant" {
		mm := &MessageMeta{
			Model:      asString(msg["model"]),
			StopReason: firstNonEmpty(asString(msg["stopReason"]), asString(msg["stop_reason"]), asString(msg["finish_reason"])),
		}
		if usage := asMap(msg["usage"]); usage != nil {
			mm.InputTokens = asInt64(firstNonNil(usage["inputTokens"], usage["input_tokens"], usage["promptTokens"], usage["prompt_tokens"]))
			mm.OutputTokens = asInt64(firstNonNil(usage["outputTokens"], usage["output_tokens"], usage["completionTokens"], usage["completion_tokens"]))
			mm.CacheReadTokens = asInt64(firstNonNil(usage["cacheReadTokens"], usage["cache_read_tokens"], usage["cachedTokens"]))
			mm.CacheWriteTokens = asInt64(firstNonNil(usage["cacheWriteTokens"], usage["cache_write_tokens"]))
			mm.ReasoningTokens = asInt64(firstNonNil(usage["reasoningTokens"], usage["reasoning_tokens"]))
		}
		if isNonEmptyMessageMeta(mm) {
			msgMeta = mm
		}
	}

	if len(blocks) == 0 {
		return SessionMessage{}, false
	}
	return SessionMessage{
		ID:        asString(msg["id"]),
		Role:      role,
		Timestamp: ts,
		Injected:  role == "system",
		Blocks:    blocks,
		Meta:      msgMeta,
	}, true
}

func scanKimi(env envscan.Environment, cache *scanCache) []SessionMeta {
	roots := []string{
		env.JoinHome(".kimi-code", "sessions"),
		env.JoinHome(".kimi", "sessions"),
	}
	var results []SessionMeta
	seen := make(map[string]bool)

	for _, sessionsRoot := range roots {
		workspaces, err := os.ReadDir(sessionsRoot)
		if err != nil {
			continue
		}
		for _, ws := range workspaces {
			if !ws.IsDir() {
				continue
			}
			entries, err := os.ReadDir(filepath.Join(sessionsRoot, ws.Name()))
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				dir := filepath.Join(sessionsRoot, ws.Name(), e.Name())
				sessPath, wInfo, ok := pickKimiSessionFile(dir)
				if !ok {
					continue
				}
				if cached, hit := cache.hit(env, sessPath, wInfo.Size(), wInfo.ModTime().UnixMilli()); hit && !seen[cached.SessionID] {
					seen[cached.SessionID] = true
					results = append(results, cached)
					continue
				}
				var state map[string]any
				for _, sp := range []string{
					filepath.Join(dir, "state.json"),
					filepath.Join(dir, "session-meta", "state.json"),
					filepath.Join(dir, "metadata.json"),
				} {
					if raw, _, rerr := readFilePreview(sp, 2*1024*1024); rerr == nil {
						if json.Unmarshal(raw, &state) == nil {
							break
						}
					}
				}
				if state != nil && asBool(state["archived"]) {
					continue
				}
				id := e.Name()
				if seen[id] {
					continue
				}
				seen[id] = true
				meta := initSessionMeta(env, "kimi", "Kimi Code", id, "kimi-jsonl")
				if state != nil {
					meta.Title = strFromMap(state, "title")
					meta.Summary = strFromMap(state, "lastPrompt", "title")
					meta.ProjectDir = strFromMap(state, "cwd", "workDir", "work_dir")
					meta.Model = strFromMap(state, "model")
					meta.CreatedAt = parseTimestampMs(firstNonNil(state["createdAt"], state["created_at"]))
					meta.LastActiveAt = parseTimestampMs(firstNonNil(state["updatedAt"], state["updated_at"], state["wire_mtime"]))
				}
				if head, tail, werr := readHeadTailLines(sessPath, 24, 24); werr == nil {
					for _, line := range head {
						var rec map[string]any
						if json.Unmarshal([]byte(line), &rec) != nil {
							continue
						}
						if meta.CreatedAt == 0 {
							meta.CreatedAt = parseTimestampMs(firstNonNil(rec["time"], rec["timestamp"], rec["ts"]))
						}
						if meta.ProjectDir == "" {
							meta.ProjectDir = strFromMap(rec, "cwd", "workDir", "work_dir")
						}
						rt := asString(rec["type"])
						payload := asMap(rec["payload"])
						if payload == nil {
							payload = rec
						}
						switch rt {
						case "context.append_message":
							if msg := asMap(rec["message"]); msg != nil {
								if meta.Model == "" {
									meta.Model = asString(msg["model"])
								}
								if meta.FirstMessage == "" && strings.EqualFold(asString(msg["role"]), "user") {
									meta.FirstMessage = strings.TrimSpace(extractKimiText(msg["content"]))
								}
							}
						case "turn.prompt":
							if meta.FirstMessage == "" {
								meta.FirstMessage = strings.TrimSpace(extractKimiText(firstNonNil(rec["input"], payload["input"], rec["content"], payload["content"])))
							}
						case "user", "user.message", "prompt":
							if meta.FirstMessage == "" {
								meta.FirstMessage = strings.TrimSpace(extractKimiText(firstNonNil(payload["content"], payload["text"], payload["prompt"])))
							}
						case "":
							if msg := asMap(rec["message"]); msg != nil && asString(msg["type"]) == "TurnBegin" {
								if p := asMap(msg["payload"]); p != nil && meta.FirstMessage == "" {
									meta.FirstMessage = strings.TrimSpace(extractKimiText(firstNonNil(p["user_input"], p["input"], p["content"])))
								}
							} else if strings.EqualFold(asString(rec["role"]), "user") && meta.FirstMessage == "" {
								meta.FirstMessage = strings.TrimSpace(extractKimiText(rec["content"]))
							}
						}
					}

					decidedEnd := false
					for i := len(tail) - 1; i >= 0; i-- {
						var rec map[string]any
						if json.Unmarshal([]byte(tail[i]), &rec) != nil {
							continue
						}
						if ts := parseTimestampMs(firstNonNil(rec["time"], rec["timestamp"], rec["ts"])); ts > meta.LastActiveAt {
							meta.LastActiveAt = ts
						}
						rt := asString(rec["type"])
						payload := asMap(rec["payload"])
						if payload == nil {
							payload = rec
						}
						switch rt {
						case "turn.ended":
							if !decidedEnd {
								if st := mapKimiTurnEndStatus(firstNonEmpty(asString(rec["reason"]), asString(payload["reason"]))); st != SessionStatusUnknown {
									meta.EndStatus = st
									decidedEnd = true
								}
							}
						case "context.append_message":
							if msg := asMap(rec["message"]); msg != nil {
								if meta.Model == "" {
									meta.Model = asString(msg["model"])
								}
								parsed, ok := parseKimiMessageObject(msg, 0)
								if !ok || parsed.Injected {
									continue
								}
								if !decidedEnd {
									if st := inferMessageEndStatus(parsed); st != SessionStatusUnknown {
										meta.EndStatus = st
										decidedEnd = true
									}
								}
								if meta.LastMessage == "" {
									if txt := strings.TrimSpace(extractMessagePrimaryText(parsed)); txt != "" {
										meta.LastMessage = txt
										meta.LastMessageRole = parsed.Role
									}
								}
							}
						case "turn.prompt":
							if t := strings.TrimSpace(extractKimiText(firstNonNil(rec["input"], payload["input"], rec["content"], payload["content"]))); t != "" {
								if !decidedEnd {
									meta.EndStatus = SessionStatusWaitingReply
									decidedEnd = true
								}
								if meta.LastMessage == "" {
									meta.LastMessage = t
									meta.LastMessageRole = "user"
								}
							}
						case "assistant", "assistant.message", "response":
							if t := strings.TrimSpace(extractKimiText(firstNonNil(payload["content"], payload["text"]))); t != "" {
								if !decidedEnd {
									meta.EndStatus = SessionStatusCompleted
									decidedEnd = true
								}
								if meta.LastMessage == "" {
									meta.LastMessage = t
									meta.LastMessageRole = "assistant"
								}
							}
						case "user", "user.message", "prompt":
							if t := strings.TrimSpace(extractKimiText(firstNonNil(payload["content"], payload["text"], payload["prompt"]))); t != "" {
								if !decidedEnd {
									meta.EndStatus = SessionStatusWaitingReply
									decidedEnd = true
								}
								if meta.LastMessage == "" {
									meta.LastMessage = t
									meta.LastMessageRole = "user"
								}
							}
						case "":
							if msg := asMap(rec["message"]); msg != nil && asString(msg["type"]) != "" {
								p := asMap(msg["payload"])
								switch asString(msg["type"]) {
								case "TurnEnd":
									if !decidedEnd {
										meta.EndStatus = SessionStatusCompleted
										decidedEnd = true
									}
								case "ContentPart":
									if p != nil && strings.EqualFold(asString(p["type"]), "text") {
										if t := strings.TrimSpace(asString(p["text"])); t != "" {
											if !decidedEnd {
												meta.EndStatus = SessionStatusCompleted
												decidedEnd = true
											}
											if meta.LastMessage == "" {
												meta.LastMessage = t
												meta.LastMessageRole = "assistant"
											}
										}
									}
								case "ToolCall":
									if !decidedEnd {
										meta.EndStatus = SessionStatusToolPending
										decidedEnd = true
									}
								case "ToolResult":
									if p != nil {
										rv := asMap(p["return_value"])
										isErr := asBool(p["is_error"]) || (rv != nil && asBool(rv["is_error"]))
										if !decidedEnd {
											if isErr {
												meta.EndStatus = SessionStatusError
											} else {
												meta.EndStatus = SessionStatusToolPending
											}
											decidedEnd = true
										}
										if meta.LastMessage == "" {
											var rvOut, rvMsg string
											if rv != nil {
												rvOut = extractKimiText(rv["output"])
												rvMsg = asString(rv["message"])
											}
											if t := firstNonEmpty(rvOut, rvMsg, extractKimiText(p["output"]), extractKimiText(p["content"])); t != "" {
												meta.LastMessage = t
												meta.LastMessageRole = "tool"
											}
										}
									}
								case "TurnBegin":
									if p != nil {
										if t := strings.TrimSpace(extractKimiText(firstNonNil(p["user_input"], p["input"], p["content"]))); t != "" {
											if !decidedEnd {
												meta.EndStatus = SessionStatusWaitingReply
												decidedEnd = true
											}
											if meta.LastMessage == "" {
												meta.LastMessage = t
												meta.LastMessageRole = "user"
											}
										}
									}
								}
							} else if parsed, ok := parseKimiMessageObject(rec, 0); ok && !parsed.Injected {
								if !decidedEnd {
									if st := inferMessageEndStatus(parsed); st != SessionStatusUnknown {
										meta.EndStatus = st
										decidedEnd = true
									}
								}
								if meta.LastMessage == "" {
									if txt := strings.TrimSpace(extractMessagePrimaryText(parsed)); txt != "" {
										meta.LastMessage = txt
										meta.LastMessageRole = parsed.Role
									}
								}
							}
						}
					}
				}
				meta.Title = firstNonEmpty(meta.Title, meta.FirstMessage)
				meta.Summary = firstNonEmpty(meta.Summary, meta.LastMessage, meta.FirstMessage)
				meta.ResumeCommand = "kimi --session " + QuoteShellArg(env, id)
				fillFileMetaKnownStat(&meta, sessPath, wInfo.Size(), wInfo.ModTime().UnixMilli())
				results = append(results, meta)
			}
		}
	}
	return results
}

func loadKimi(meta SessionMeta) (SessionDetail, error) {
	var (
		messages          []SessionMessage
		pendingPromptText string
		pendingPromptTS   int64
		legacyBlocks      []SessionBlock
		legacyTS          int64
		lastTurnEndStatus string
	)

	flushPendingPrompt := func() {
		if strings.TrimSpace(pendingPromptText) != "" {
			messages = append(messages, SessionMessage{
				Role:      "user",
				Timestamp: pendingPromptTS,
				Blocks:    []SessionBlock{{Type: BlockText, Text: pendingPromptText}},
			})
		}
		pendingPromptText = ""
		pendingPromptTS = 0
	}

	flushLegacyAssistant := func() {
		if len(legacyBlocks) > 0 {
			for i := range legacyBlocks {
				if legacyBlocks[i].Type == BlockText || legacyBlocks[i].Type == BlockThinking {
					legacyBlocks[i].Text = strings.TrimSpace(legacyBlocks[i].Text)
				}
			}
			messages = append(messages, SessionMessage{
				Role:      "assistant",
				Timestamp: legacyTS,
				Blocks:    legacyBlocks,
			})
		}
		legacyBlocks = nil
		legacyTS = 0
	}

	appendLegacyCoalesced := func(bType BlockType, text string, ts int64) {
		if text == "" {
			return
		}
		if legacyTS == 0 {
			legacyTS = ts
		}
		if n := len(legacyBlocks); n > 0 && legacyBlocks[n-1].Type == bType {
			legacyBlocks[n-1].Text += text
			return
		}
		legacyBlocks = append(legacyBlocks, SessionBlock{Type: bType, Text: text})
	}

	err := readJSONLLines(meta.SourcePath, func(line []byte) error {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		ts := parseTimestampMs(firstNonNil(rec["time"], rec["timestamp"], rec["ts"]))
		recType := asString(rec["type"])
		payload := asMap(rec["payload"])
		if payload == nil {
			payload = rec
		}

		switch recType {
		case "context.append_message":
			flushLegacyAssistant()
			msgObj := asMap(rec["message"])
			if msgObj == nil {
				return nil
			}
			role := strings.ToLower(strings.TrimSpace(asString(msgObj["role"])))
			if role == "user" {
				// context.append_message 的 user 消息为权威记录，清除同一轮的 turn.prompt 避免重复
				pendingPromptText = ""
				pendingPromptTS = 0
			} else {
				flushPendingPrompt()
			}
			if parsed, ok := parseKimiMessageObject(msgObj, ts); ok {
				if parsed.Meta == nil && role == "assistant" {
					if usage := asMap(rec["usage"]); usage != nil {
						mm := &MessageMeta{
							Model:        asString(rec["model"]),
							InputTokens:  asInt64(firstNonNil(usage["inputTokens"], usage["input_tokens"])),
							OutputTokens: asInt64(firstNonNil(usage["outputTokens"], usage["output_tokens"])),
						}
						if isNonEmptyMessageMeta(mm) {
							parsed.Meta = mm
						}
					}
				}
				messages = append(messages, parsed)
			}

		case "turn.prompt":
			flushLegacyAssistant()
			flushPendingPrompt()
			if t := strings.TrimSpace(extractKimiText(firstNonNil(rec["input"], payload["input"], rec["content"], payload["content"]))); t != "" {
				pendingPromptText = t
				pendingPromptTS = ts
			}

		case "turn.ended":
			flushLegacyAssistant()
			flushPendingPrompt()
			reason := firstNonEmpty(asString(rec["reason"]), asString(payload["reason"]))
			st := mapKimiTurnEndStatus(reason)
			if st != SessionStatusUnknown {
				lastTurnEndStatus = st
			}
			switch st {
			case SessionStatusInterrupted:
				messages = append(messages, SessionMessage{
					Role:      "system",
					Timestamp: ts,
					Blocks:    []SessionBlock{{Type: BlockEvent, Status: "interrupted", Text: "Turn " + firstNonEmpty(reason, "cancelled")}},
				})
			case SessionStatusError:
				errText := firstNonEmpty(asString(rec["error"]), asString(payload["error"]), "Turn "+firstNonEmpty(reason, "failed"))
				messages = append(messages, SessionMessage{
					Role:      "system",
					Timestamp: ts,
					Blocks:    []SessionBlock{{Type: BlockEvent, Status: "error", Text: errText}},
				})
			}

		case "user", "user.message", "prompt":
			flushLegacyAssistant()
			flushPendingPrompt()
			if t := strings.TrimSpace(extractKimiText(firstNonNil(payload["content"], payload["text"], payload["prompt"]))); t != "" {
				messages = append(messages, SessionMessage{
					Role:      "user",
					Timestamp: ts,
					Blocks:    []SessionBlock{{Type: BlockText, Text: t}},
				})
			}

		case "assistant", "assistant.message", "response":
			flushLegacyAssistant()
			flushPendingPrompt()
			if t := strings.TrimSpace(extractKimiText(firstNonNil(payload["content"], payload["text"]))); t != "" {
				messages = append(messages, SessionMessage{
					Role:      "assistant",
					Timestamp: ts,
					Blocks:    []SessionBlock{{Type: BlockText, Text: t}},
				})
			}

		default:
			// 兼容旧版 ~/.kimi/sessions/<hash>/<sid>/wire.jsonl（{"timestamp": float, "message": {"type": "TurnBegin"|..., "payload": ...}}）
			if recType == "" {
				if msg := asMap(rec["message"]); msg != nil && asString(msg["type"]) != "" {
					p := asMap(msg["payload"])
					switch asString(msg["type"]) {
					case "TurnBegin":
						flushLegacyAssistant()
						flushPendingPrompt()
						if p != nil {
							if t := strings.TrimSpace(extractKimiText(firstNonNil(p["user_input"], p["input"], p["content"]))); t != "" {
								messages = append(messages, SessionMessage{
									Role:      "user",
									Timestamp: ts,
									Blocks:    []SessionBlock{{Type: BlockText, Text: t}},
								})
							}
						}
					case "ContentPart":
						flushPendingPrompt()
						if p != nil {
							rawStr := func(v any) string {
								s, _ := v.(string)
								return s
							}
							switch strings.ToLower(asString(p["type"])) {
							case "text":
								appendLegacyCoalesced(BlockText, rawStr(p["text"]), ts)
							case "think", "thinking":
								chunk := rawStr(p["think"])
								if chunk == "" {
									chunk = rawStr(p["thinking"])
								}
								if chunk == "" {
									chunk = rawStr(p["text"])
								}
								appendLegacyCoalesced(BlockThinking, chunk, ts)
							}
						}
					case "ToolCall":
						flushPendingPrompt()
						if p != nil {
							if legacyTS == 0 {
								legacyTS = ts
							}
							legacyBlocks = append(legacyBlocks, parseOpenAIToolCalls("kimi", []any{p})...)
						}
					case "ToolResult":
						flushLegacyAssistant()
						flushPendingPrompt()
						if p != nil {
							callID := firstNonEmpty(asString(p["tool_call_id"]), asString(p["toolCallId"]), asString(p["id"]))
							rv := asMap(p["return_value"])
							isErr := asBool(p["is_error"]) || (rv != nil && asBool(rv["is_error"]))
							status := "ok"
							if isErr {
								status = "error"
							}
							var rvOut, rvMsg string
							if rv != nil {
								rvOut = extractKimiText(rv["output"])
								rvMsg = asString(rv["message"])
							}
							out := firstNonEmpty(rvOut, rvMsg, extractKimiText(p["output"]), extractKimiText(p["content"]))
							messages = append(messages, SessionMessage{
								Role:      "tool",
								Timestamp: ts,
								Blocks:    []SessionBlock{buildToolResultBlock(callID, status, out, 0)},
							})
						}
					case "TurnEnd":
						flushLegacyAssistant()
						lastTurnEndStatus = SessionStatusCompleted
					}
					return nil
				}
			}
			// 兼容旧版 ~/.kimi/sessions/<hash>/<sid>/context.jsonl（直接 OpenAI 风格 JSONL）
			if parsed, ok := parseKimiMessageObject(rec, ts); ok {
				flushLegacyAssistant()
				flushPendingPrompt()
				messages = append(messages, parsed)
			}
		}
		return nil
	})
	if err != nil {
		return SessionDetail{}, err
	}
	flushLegacyAssistant()
	flushPendingPrompt()
	detail := finalizeSessionDetail(meta, messages)
	if lastTurnEndStatus != SessionStatusUnknown {
		if detail.Meta.EndStatus == SessionStatusUnknown || (lastTurnEndStatus == SessionStatusCompleted && !isExplicitTerminalStatus(detail.Meta.EndStatus)) {
			detail.Meta.EndStatus = lastTurnEndStatus
		}
	}
	return detail, nil
}

// ─── Aider ────────────────────────────────────────────────────────────────

func scanAider(env envscan.Environment, cache *scanCache) []SessionMeta {
	histPath := env.JoinHome(".aider.chat.history.md")
	if histPath == "" {
		return nil
	}
	hInfo, err := os.Stat(histPath)
	if err != nil || hInfo.IsDir() || hInfo.Size() == 0 {
		return nil
	}
	if cached, hit := cache.hitMulti(env, "aider", histPath, hInfo.Size(), hInfo.ModTime().UnixMilli()); hit {
		return cached
	}
	raw, err := os.ReadFile(histPath)
	if err != nil || len(raw) == 0 {
		return nil
	}
	sections := splitAiderHistorySections(string(raw))
	results := make([]SessionMeta, 0, len(sections))
	for i, sec := range sections {
		sessionID := fmt.Sprintf("aider-%d", i+1)
		if sec.startedAt > 0 {
			sessionID = "aider-" + strconv.FormatInt(sec.startedAt, 10)
		}
		meta := initSessionMeta(env, "aider", "Aider", sessionID, "aider-md")
		meta.Title = sec.title
		meta.Summary = sec.title
		meta.CreatedAt = sec.startedAt
		meta.LastActiveAt = sec.startedAt
		meta.MessageCount = len(sec.messages)
		enrichMetaPreviewFromMessages(&meta, sec.messages)
		meta.SourcePath = histPath
		fillFileMeta(&meta, histPath)
		results = append(results, meta)
	}
	return results
}

type aiderSection struct {
	startedAt int64
	title     string
	messages  []SessionMessage
}

func splitAiderHistorySections(content string) []aiderSection {
	var sections []aiderSection
	var current *aiderSection
	var curRole string
	var curLines []string

	flushMsg := func() {
		if current == nil {
			return
		}
		text := strings.TrimSpace(strings.Join(curLines, "\n"))
		if text != "" && curRole != "" {
			if curRole == "user" && current.title == "" {
				current.title = text
			}
			current.messages = append(current.messages, SessionMessage{
				Role:      curRole,
				Timestamp: current.startedAt,
				Blocks:    []SessionBlock{{Type: BlockText, Text: text}},
			})
		}
		curLines = nil
	}

	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "# aider chat started at ") {
			flushMsg()
			if current != nil && len(current.messages) > 0 {
				sections = append(sections, *current)
			}
			tsRaw := strings.TrimSpace(strings.TrimPrefix(line, "# aider chat started at "))
			var ts int64
			if parsed, err := time.Parse("2006-01-02 15:04:05", tsRaw); err == nil {
				ts = parsed.UnixMilli()
			}
			current = &aiderSection{startedAt: ts}
			curRole = ""
			curLines = nil
			continue
		}
		if current == nil {
			current = &aiderSection{}
		}
		if strings.HasPrefix(line, "#### ") {
			flushMsg()
			curRole = "user"
			curLines = []string{strings.TrimSpace(strings.TrimPrefix(line, "#### "))}
			continue
		}
		if curRole == "user" && strings.TrimSpace(line) == "" && len(curLines) > 0 {
			flushMsg()
			curRole = "assistant"
			continue
		}
		if curRole == "" && strings.TrimSpace(line) != "" {
			curRole = "assistant"
		}
		if curRole != "" {
			curLines = append(curLines, line)
		}
	}
	flushMsg()
	if current != nil && len(current.messages) > 0 {
		sections = append(sections, *current)
	}
	return sections
}

func loadAider(meta SessionMeta) (SessionDetail, error) {
	raw, err := os.ReadFile(meta.SourcePath)
	if err != nil {
		return SessionDetail{}, err
	}
	sections := splitAiderHistorySections(string(raw))
	for i, sec := range sections {
		id := fmt.Sprintf("aider-%d", i+1)
		if sec.startedAt > 0 {
			id = "aider-" + strconv.FormatInt(sec.startedAt, 10)
		}
		if id == meta.SessionID {
			return finalizeSessionDetail(meta, sec.messages), nil
		}
	}
	if len(sections) > 0 {
		return finalizeSessionDetail(meta, sections[len(sections)-1].messages), nil
	}
	return finalizeSessionDetail(meta, nil), nil
}
