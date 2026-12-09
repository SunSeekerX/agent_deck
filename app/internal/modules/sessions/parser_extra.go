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

// scanExtra 扫描第二梯队 Agent（Copilot / Cline / Roo / Hermes / Pi / OMP / Kimi / OpenClaw / Aider）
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
		func() []SessionMeta { return scanHermes(env, cache) },
		func() []SessionMeta { return scanPiFamily(env, "pi", "Pi", ".pi", cache) },
		func() []SessionMeta { return scanPiFamily(env, "omp", "Oh My Pi", ".omp", cache) },
		func() []SessionMeta { return scanKimi(env, cache) },
		func() []SessionMeta { return scanOpenClaw(env, cache) },
		func() []SessionMeta { return scanAider(env, cache) },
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

// loadExtra 按 AgentID 分发加载第二梯队会话详情
func loadExtra(meta SessionMeta) (SessionDetail, error) {
	switch meta.AgentID {
	case "copilot":
		return loadCopilot(meta)
	case "cline", "roo":
		return loadClineFamily(meta)
	case "hermes":
		return loadHermes(meta)
	case "pi", "omp", "openclaw":
		return loadPiStyleJSONL(meta)
	case "kimi":
		return loadKimi(meta)
	case "aider":
		return loadAider(meta)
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
				wirePath := filepath.Join(dir, "agents", "main", "wire.jsonl")
				wInfo, err := os.Stat(wirePath)
				if err != nil {
					continue
				}
				if cached, hit := cache.hit(env, wirePath, wInfo.Size(), wInfo.ModTime().UnixMilli()); hit && !seen[cached.SessionID] {
					seen[cached.SessionID] = true
					results = append(results, cached)
					continue
				}
				var state map[string]any
				for _, sp := range []string{filepath.Join(dir, "state.json"), filepath.Join(dir, "session-meta", "state.json")} {
					if raw, rerr := os.ReadFile(sp); rerr == nil {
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
					meta.ProjectDir = strFromMap(state, "cwd", "workDir")
					meta.CreatedAt = parseTimestampMs(state["createdAt"])
					meta.LastActiveAt = parseTimestampMs(state["updatedAt"])
				}
				if head, tail, werr := readHeadTailLines(wirePath, 16, 16); werr == nil {
					for _, line := range head {
						var rec map[string]any
						if json.Unmarshal([]byte(line), &rec) != nil {
							continue
						}
						rt := asString(rec["type"])
						payload := asMap(rec["payload"])
						if payload == nil {
							payload = rec
						}
						if rt == "user" || rt == "user.message" || rt == "prompt" || asString(rec["role"]) == "user" {
							if t := strings.TrimSpace(extractAnyText(firstNonNil(payload["content"], payload["text"], payload["prompt"]))); t != "" {
								meta.FirstMessage = t
								break
							}
						}
					}
					for i := len(tail) - 1; i >= 0; i-- {
						var rec map[string]any
						if json.Unmarshal([]byte(tail[i]), &rec) != nil {
							continue
						}
						rt := asString(rec["type"])
						payload := asMap(rec["payload"])
						if payload == nil {
							payload = rec
						}
						role := ""
						switch {
						case rt == "assistant" || rt == "assistant.message" || rt == "response" || asString(rec["role"]) == "assistant":
							role = "assistant"
						case rt == "user" || rt == "user.message" || rt == "prompt" || asString(rec["role"]) == "user":
							role = "user"
						}
						if role == "" {
							continue
						}
						if t := strings.TrimSpace(extractAnyText(firstNonNil(payload["content"], payload["text"], payload["prompt"]))); t != "" {
							meta.LastMessage = t
							meta.LastMessageRole = role
							if role == "assistant" {
								meta.EndStatus = SessionStatusCompleted
							} else {
								meta.EndStatus = SessionStatusWaitingReply
							}
							break
						}
					}
				}
				meta.ResumeCommand = "kimi --session " + QuoteShellArg(env, id)
				fillFileMeta(&meta, wirePath)
				results = append(results, meta)
			}
		}
	}
	return results
}

func loadKimi(meta SessionMeta) (SessionDetail, error) {
	var messages []SessionMessage
	err := readJSONLLines(meta.SourcePath, func(line []byte) error {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			return nil
		}
		ts := parseTimestampMs(firstNonNil(rec["timestamp"], rec["ts"]))
		recType := asString(rec["type"])
		payload := asMap(rec["payload"])
		if payload == nil {
			payload = rec
		}

		switch recType {
		case "user", "user.message", "prompt":
			if t := strings.TrimSpace(extractAnyText(firstNonNil(payload["content"], payload["text"], payload["prompt"]))); t != "" {
				messages = append(messages, SessionMessage{
					Role:      "user",
					Timestamp: ts,
					Blocks:    []SessionBlock{{Type: BlockText, Text: t}},
				})
			}
		case "assistant", "assistant.message", "response":
			if t := strings.TrimSpace(extractAnyText(firstNonNil(payload["content"], payload["text"]))); t != "" {
				messages = append(messages, SessionMessage{
					Role:      "assistant",
					Timestamp: ts,
					Blocks:    []SessionBlock{{Type: BlockText, Text: t}},
				})
			}
		default:
			if role := asString(rec["role"]); role == "user" || role == "assistant" {
				if t := strings.TrimSpace(extractAnyText(rec["content"])); t != "" {
					messages = append(messages, SessionMessage{
						Role:      role,
						Timestamp: ts,
						Blocks:    []SessionBlock{{Type: BlockText, Text: t}},
					})
				}
			}
		}
		return nil
	})
	if err != nil {
		return SessionDetail{}, err
	}
	return finalizeSessionDetail(meta, messages), nil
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
