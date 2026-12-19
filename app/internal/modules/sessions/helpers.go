package sessions

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"agent_deck/internal/core/env"

	_ "github.com/mattn/go-sqlite3"
)

const (
	// maxJSONLLineBytes 限制单行最大缓冲字节数，避免损坏超大行导致内存溢出
	maxJSONLLineBytes = 16 * 1024 * 1024
	// maxMetaScanLineBytes 限制首尾元数据快速扫描的单行上限（256 KiB），避免大体积图片/工具输出行造成 GB 级临时分配
	maxMetaScanLineBytes = 256 * 1024
	// defaultReaderBufSize 定义流式 JSONL 读取缓冲区大小
	defaultReaderBufSize = 256 * 1024
	// pooledReaderBufSize 定义元数据首尾扫描与流式解析复用的 64 KiB 读缓冲大小
	pooledReaderBufSize = 64 * 1024
	// titleMaxRunes 定义会话标题与大纲标题最大字符数
	titleMaxRunes = 80
	// summaryMaxRunes 定义会话摘要最大字符数
	summaryMaxRunes = 160
	// inputPreviewMaxRunes 定义工具输入预览最大字符数
	inputPreviewMaxRunes = 400
	// outputPreviewMaxLines 定义工具输出预览最大行数
	outputPreviewMaxLines = 12
	// outputPreviewMaxRunes 定义工具输出预览最大字符数
	outputPreviewMaxRunes = 1200
	// diffPreviewMaxRunes 定义差异预览最大字符数
	diffPreviewMaxRunes = 1200
)

// makeSessionKey 生成跨环境跨智能体的全局唯一会话键
func makeSessionKey(envID, agentID, sessionID string) string {
	return envID + ":" + agentID + ":" + sessionID
}

// initSessionMeta 使用环境与智能体基本信息初始化元数据骨架
func initSessionMeta(env envscan.Environment, agentID, agentName, sessionID, format string) SessionMeta {
	return SessionMeta{
		Key:       makeSessionKey(env.ID, agentID, sessionID),
		AgentID:   agentID,
		AgentName: agentName,
		EnvID:     env.ID,
		EnvLabel:  env.Label,
		SessionID: sessionID,
		Format:    format,
	}
}

// fillFileMeta 补充源文件大小、修改时间以及缺失的时间戳与标题兜底
func fillFileMeta(meta *SessionMeta, filePath string) {
	var size, mtimeMs int64
	if filePath != "" {
		if info, err := os.Stat(filePath); err == nil {
			size = info.Size()
			mtimeMs = info.ModTime().UnixMilli()
		}
	}
	fillFileMetaKnownStat(meta, filePath, size, mtimeMs)
}

// fillFileMetaKnownStat 使用已知文件大小与修改时间填充元数据，避免跨 WSL 9P 重复执行 os.Stat
func fillFileMetaKnownStat(meta *SessionMeta, filePath string, size, mtimeMs int64) {
	if meta.SourcePath == "" {
		meta.SourcePath = filePath
	}
	if size > 0 {
		meta.SourceSize = size
	}
	if mtimeMs > 0 {
		meta.SourceMtime = mtimeMs
	}
	if meta.LastActiveAt == 0 {
		if meta.CreatedAt > 0 {
			meta.LastActiveAt = meta.CreatedAt
		} else if meta.SourceMtime > 0 {
			meta.LastActiveAt = meta.SourceMtime
		}
	}
	if meta.CreatedAt == 0 {
		meta.CreatedAt = meta.LastActiveAt
	}
	if strings.TrimSpace(meta.Title) == "" {
		if base := pathBaseName(meta.ProjectDir); base != "" {
			meta.Title = base
		} else {
			meta.Title = meta.SessionID
		}
	}
	meta.Title = oneLineSummary(meta.Title, titleMaxRunes)
	if meta.Summary != "" {
		meta.Summary = oneLineSummary(meta.Summary, summaryMaxRunes)
	}
	if meta.FirstMessage != "" {
		meta.FirstMessage = oneLineSummary(meta.FirstMessage, summaryMaxRunes)
	}
	if meta.LastMessage != "" {
		meta.LastMessage = oneLineSummary(meta.LastMessage, summaryMaxRunes)
	}
	meta.EndStatus = normalizeEndStatus(meta.EndStatus)
	if revision := requiredSessionMetaVersion(meta.AgentID); meta.MetaVersion < revision {
		meta.MetaVersion = revision
	}
	if meta.Key == "" {
		meta.Key = makeSessionKey(meta.EnvID, meta.AgentID, meta.SessionID)
	}
}

// readLineBounded 使用 bufio.Reader 按行读取，兼容超大行并在超过上限时丢弃剩余字节
func readLineBounded(r *bufio.Reader, maxBytes int) ([]byte, bool, error) {
	var buf []byte
	truncated := false
	for {
		chunk, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if !truncated {
				remain := maxBytes - len(buf)
				if remain > 0 {
					if len(chunk) > remain {
						buf = append(buf, chunk[:remain]...)
						truncated = true
					} else {
						buf = append(buf, chunk...)
					}
				} else {
					truncated = true
				}
			}
			continue
		}
		if len(chunk) > 0 && !truncated {
			remain := maxBytes - len(buf)
			if remain > 0 {
				if len(chunk) > remain {
					buf = append(buf, chunk[:remain]...)
					truncated = true
				} else {
					buf = append(buf, chunk...)
				}
			} else {
				truncated = true
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(buf) == 0 && !truncated {
					return nil, false, io.EOF
				}
				return trimLineEnding(buf), truncated, nil
			}
			return nil, truncated, err
		}
		return trimLineEnding(buf), truncated, nil
	}
}

func trimLineEnding(b []byte) []byte {
	b = bytes.TrimSuffix(b, []byte("\n"))
	b = bytes.TrimSuffix(b, []byte("\r"))
	return b
}

// readJSONLLines 流式遍历 JSONL 文件的每一条非空行，支持高达 16MB 单行
func readJSONLLines(path string, fn func(line []byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return readJSONLReader(f, fn)
}

func readJSONLReader(source io.Reader, fn func(line []byte) error) error {
	reader := bufio.NewReaderSize(source, defaultReaderBufSize)
	for {
		line, truncated, err := readLineBounded(reader, maxJSONLLineBytes)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if truncated {
			continue
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		if cbErr := fn(trimmed); cbErr != nil {
			return cbErr
		}
	}
	return nil
}

var bufioReaderPool = sync.Pool{
	New: func() any {
		return bufio.NewReaderSize(nil, pooledReaderBufSize)
	},
}

func acquireBufioReader(r io.Reader) *bufio.Reader {
	br := bufioReaderPool.Get().(*bufio.Reader)
	br.Reset(r)
	return br
}

func releaseBufioReader(br *bufio.Reader) {
	if br == nil {
		return
	}
	br.Reset(nil)
	bufioReaderPool.Put(br)
}

var metaLineBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 8192)
		return &b
	},
}

// discardLine 使用 ReadSlice 零分配跳过当前行剩余字节直到换行或 EOF。
func discardLine(r *bufio.Reader) error {
	for {
		_, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return err
	}
}

// readLineBoundedScratch 按行读取并复用调用方缓冲；单次 ReadSlice 命中整行时零额外堆分配。
func readLineBoundedScratch(r *bufio.Reader, maxBytes int, scratch []byte) ([]byte, []byte, bool, error) {
	chunk, err := r.ReadSlice('\n')
	if err == nil {
		if len(chunk) <= maxBytes {
			return trimLineEnding(chunk), scratch, false, nil
		}
		return trimLineEnding(chunk[:maxBytes]), scratch, true, nil
	}
	if !errors.Is(err, bufio.ErrBufferFull) {
		if errors.Is(err, io.EOF) {
			if len(chunk) == 0 {
				return nil, scratch, false, io.EOF
			}
			if len(chunk) <= maxBytes {
				return trimLineEnding(chunk), scratch, false, nil
			}
			return trimLineEnding(chunk[:maxBytes]), scratch, true, nil
		}
		return nil, scratch, false, err
	}

	buf := scratch[:0]
	truncated := false
	appendChunk := func(c []byte) {
		if truncated || len(c) == 0 {
			return
		}
		remain := maxBytes - len(buf)
		if remain <= 0 {
			truncated = true
			return
		}
		if len(c) > remain {
			buf = append(buf, c[:remain]...)
			truncated = true
		} else {
			buf = append(buf, c...)
		}
	}
	appendChunk(chunk)
	for {
		chunk, err = r.ReadSlice('\n')
		appendChunk(chunk)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(buf) == 0 && !truncated {
					return nil, buf, false, io.EOF
				}
				return trimLineEnding(buf), buf, truncated, nil
			}
			return nil, buf, truncated, err
		}
		return trimLineEnding(buf), buf, truncated, nil
	}
}

// readHeadTailLines 读取文件前 headN 行与后 tailN 行，适配大文件快速元数据扫描
func readHeadTailLines(path string, headN, tailN int) ([]string, []string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}

	reader := acquireBufioReader(f)
	defer releaseBufioReader(reader)

	bufPtr := metaLineBufPool.Get().(*[]byte)
	scratch := (*bufPtr)[:0]
	defer func() {
		if cap(scratch) <= maxMetaScanLineBytes {
			*bufPtr = scratch[:0]
			metaLineBufPool.Put(bufPtr)
		}
	}()

	head := make([]string, 0, headN)
	const tailWindow int64 = 256 * 1024

	var (
		ring      []string
		ringStart int
		ringCount int
	)
	pushTail := func(s string) {
		if tailN <= 0 {
			return
		}
		if ring == nil {
			ring = make([]string, tailN)
		}
		if ringCount < tailN {
			ring[(ringStart+ringCount)%tailN] = s
			ringCount++
		} else {
			ring[ringStart] = s
			ringStart = (ringStart + 1) % tailN
		}
	}
	drainRing := func() []string {
		if ringCount == 0 {
			return nil
		}
		if ringStart == 0 {
			return ring[:ringCount]
		}
		out := make([]string, ringCount)
		first := copy(out, ring[ringStart:])
		copy(out[first:], ring[:ringStart])
		return out
	}

	if tailN <= 0 || info.Size() == 0 {
		for len(head) < headN {
			var (
				line      []byte
				truncated bool
				rerr      error
			)
			line, scratch, truncated, rerr = readLineBoundedScratch(reader, maxMetaScanLineBytes, scratch)
			if errors.Is(rerr, io.EOF) {
				break
			}
			if rerr != nil {
				return head, nil, rerr
			}
			if !truncated && len(bytes.TrimSpace(line)) > 0 {
				head = append(head, string(line))
			}
		}
		return head, nil, nil
	}

	// <= 256 KiB 文件单遍顺序读完首尾，避免二次 Seek 与重复读盘
	if info.Size() <= tailWindow {
		for {
			var (
				line      []byte
				truncated bool
				rerr      error
			)
			line, scratch, truncated, rerr = readLineBoundedScratch(reader, maxMetaScanLineBytes, scratch)
			if errors.Is(rerr, io.EOF) {
				break
			}
			if rerr != nil {
				if len(head) < headN {
					return head, nil, rerr
				}
				break
			}
			if truncated || len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			s := string(line)
			if len(head) < headN {
				head = append(head, s)
			}
			pushTail(s)
		}
		return head, drainRing(), nil
	}

	// 大文件：先读头部 headN 行，再 Seek 到末尾 256 KiB 窗口复用同一 pooled reader 读取尾部
	for len(head) < headN {
		var (
			line      []byte
			truncated bool
			rerr      error
		)
		line, scratch, truncated, rerr = readLineBoundedScratch(reader, maxMetaScanLineBytes, scratch)
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return head, nil, rerr
		}
		if !truncated && len(bytes.TrimSpace(line)) > 0 {
			head = append(head, string(line))
		}
	}

	start := info.Size() - tailWindow
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return head, nil, err
	}
	reader.Reset(f)
	// 零分配跳过可能从中间截断的第一行
	_ = discardLine(reader)
	for {
		var (
			line      []byte
			truncated bool
			rerr      error
		)
		line, scratch, truncated, rerr = readLineBoundedScratch(reader, maxMetaScanLineBytes, scratch)
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			break
		}
		if truncated || len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		pushTail(string(line))
	}
	return head, drainRing(), nil
}

// readTailBytes 读取文件末尾至多 maxBytes 字节，并返回是否从文件中间偏移开始
func readTailBytes(path string, maxBytes int64) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	size := info.Size()
	start := int64(0)
	if size > maxBytes {
		start = size - maxBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, false, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, false, err
	}
	return data, start > 0, nil
}

// parseTimestampMs 将 ISO 字符串或多种精度 Unix 数值统一解析为 Unix 毫秒时间戳
func parseTimestampMs(v any) int64 {
	switch val := v.(type) {
	case nil:
		return 0
	case int64:
		return normalizeUnixMs(val)
	case int:
		return normalizeUnixMs(int64(val))
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
			return 0
		}
		if val < 1e11 {
			return int64(val * 1000)
		}
		return normalizeUnixMs(int64(val))
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return normalizeUnixMs(i)
		}
		if f, err := val.Float64(); err == nil {
			return parseTimestampMs(f)
		}
		return 0
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return 0
		}
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return normalizeUnixMs(i)
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return parseTimestampMs(f)
		}
		layouts := []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02T15:04:05.999999999",
			"2006-01-02T15:04:05",
			"2006-01-02 15:04:05.999999999",
			"2006-01-02 15:04:05",
		}
		for _, layout := range layouts {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UnixMilli()
			}
		}
		return 0
	default:
		return 0
	}
}

func normalizeUnixMs(v int64) int64 {
	if v <= 0 {
		return 0
	}
	switch {
	case v < 1e11:
		return v * 1000
	case v > 1e17:
		return v / 1e6
	case v > 1e14:
		return v / 1000
	default:
		return v
	}
}

func asString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case json.Number:
		return s.String()
	default:
		return ""
	}
}

func asInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
		if f, err := n.Float64(); err == nil {
			return int64(f)
		}
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return i
		}
	}
	return 0
}

func asFloat64(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int64:
		return float64(n)
	case int:
		return float64(n)
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return f
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
			return f
		}
	}
	return 0
}

func asBool(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func strFromMap(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if s := strings.TrimSpace(asString(m[k])); s != "" {
			return s
		}
	}
	return ""
}

// extractAnyText 递归提取字符串、块数组或嵌套对象中的可读正文
func extractAnyText(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case []any:
		parts := make([]string, 0, len(val))
		for _, item := range val {
			if m, ok := item.(map[string]any); ok {
				typ := asString(m["type"])
				if typ == "image" || typ == "input_image" || typ == "thinking" || typ == "think" || typ == "redacted_thinking" || typ == "redactedThinking" || typ == "tool_use" || typ == "tool_result" {
					continue
				}
				if t := asString(m["text"]); strings.TrimSpace(t) != "" {
					parts = append(parts, t)
					continue
				}
				if c := extractAnyText(m["content"]); strings.TrimSpace(c) != "" {
					parts = append(parts, c)
				}
			} else if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		if t := asString(val["text"]); t != "" {
			return t
		}
		if c, ok := val["content"]; ok {
			return extractAnyText(c)
		}
		return ""
	default:
		return ""
	}
}

// truncateRunes 按 Unicode 字符数截断字符串并附加省略号
func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 1 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-1]) + "..."
}

// oneLineSummary 压缩空白换行为单行并截断到指定字符数
func oneLineSummary(s string, maxRunes int) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return truncateRunes(strings.Join(fields, " "), maxRunes)
}

// previewOutput 将工具输出截断为最多 maxLines 行且不超过 maxRunes 字符
func previewOutput(s string, maxLines, maxRunes int) string {
	trimmed := strings.TrimRight(s, "\r\n")
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	clipped := false
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[:maxLines]
		clipped = true
	}
	joined := strings.Join(lines, "\n")
	if maxRunes > 0 && utf8.RuneCountInString(joined) > maxRunes {
		return truncateRunes(joined, maxRunes)
	}
	if clipped {
		return joined + "\n..."
	}
	return joined
}

// previewInput 序列化工具参数为紧凑 JSON 并按上限截断
func previewInput(v any) string {
	if v == nil {
		return ""
	}
	switch raw := v.(type) {
	case string:
		return truncateRunes(strings.TrimSpace(raw), inputPreviewMaxRunes)
	default:
		b, err := json.Marshal(raw)
		if err != nil {
			return ""
		}
		return truncateRunes(string(b), inputPreviewMaxRunes)
	}
}

// pathBaseName 跨平台提取路径最后一段名称
func pathBaseName(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	s = strings.TrimRight(s, "/")
	if s == "" {
		return ""
	}
	idx := strings.LastIndex(s, "/")
	if idx < 0 {
		return s
	}
	return s[idx+1:]
}

// splitMCPName 拆分 mcp__<server>__<tool> 命名格式
func splitMCPName(rawName string) (server, tool string, ok bool) {
	if !strings.HasPrefix(rawName, "mcp__") {
		return "", "", false
	}
	rest := strings.TrimPrefix(rawName, "mcp__")
	idx := strings.Index(rest, "__")
	if idx <= 0 || idx+2 >= len(rest) {
		return "", "", false
	}
	return rest[:idx], rest[idx+2:], true
}

// refineShellKind 将 rg/grep/fd/find/ls 等只读搜索命令细化为 ToolSearch
func refineShellKind(cmd string) ToolKind {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return ToolShell
	}
	prog := strings.ToLower(pathBaseName(fields[0]))
	prog = strings.TrimSuffix(prog, ".exe")
	switch prog {
	case "rg", "grep", "fd", "find", "ls", "dir":
		return ToolSearch
	default:
		return ToolShell
	}
}

// classifyTool 按各官方 CLI 规范将原始工具名归一化为统一 ToolKind 与 MCP 服务名
func classifyTool(agentID, rawName, namespace string) (ToolKind, string) {
	if strings.HasPrefix(namespace, "mcp__") {
		server := strings.TrimRight(strings.TrimPrefix(namespace, "mcp__"), "_")
		return ToolMCP, server
	}
	if server, _, ok := splitMCPName(rawName); ok {
		return ToolMCP, server
	}

	switch agentID {
	case "claude":
		switch rawName {
		case "Bash":
			return ToolShell, ""
		case "Read":
			return ToolRead, ""
		case "Grep", "Glob", "ToolSearch", "ListAgents":
			return ToolSearch, ""
		case "Edit", "MultiEdit", "NotebookEdit":
			return ToolEdit, ""
		case "Write":
			return ToolWrite, ""
		case "WebFetch", "WebSearch":
			return ToolWeb, ""
		case "Agent", "Task", "SendMessage", "TaskStop":
			return ToolAgent, ""
		default:
			return ToolOther, ""
		}
	case "codex":
		switch rawName {
		case "exec", "exec_command", "shell", "local_shell", "write_stdin", "CommandExecution":
			return ToolShell, ""
		case "read_file":
			return ToolRead, ""
		case "apply_patch", "FileChange":
			return ToolEdit, ""
		case "write_file":
			return ToolWrite, ""
		case "web_search", "web_search_call", "open_page", "WebSearch":
			return ToolWeb, ""
		case "McpToolCall":
			return ToolMCP, ""
		case "spawn_agent", "send_message", "agent_message", "SubAgentActivity", "create_thread":
			return ToolAgent, ""
		default:
			if strings.HasPrefix(rawName, "web.") {
				return ToolWeb, ""
			}
			return ToolOther, ""
		}
	case "gemini", "qwen_code":
		switch rawName {
		case "run_shell_command":
			return ToolShell, ""
		case "read_file", "read_many_files":
			return ToolRead, ""
		case "grep_search", "glob", "list_directory", "search_file_content":
			return ToolSearch, ""
		case "replace", "edit":
			return ToolEdit, ""
		case "write_file":
			return ToolWrite, ""
		case "web_fetch", "google_web_search":
			return ToolWeb, ""
		default:
			if idx := strings.Index(rawName, "/"); idx > 0 {
				return ToolMCP, rawName[:idx]
			}
			return ToolOther, ""
		}
	case "opencode", "kilo_cli", "mimo_code", "zcode":
		switch rawName {
		case "bash":
			return ToolShell, ""
		case "read":
			return ToolRead, ""
		case "grep", "glob", "list", "ast_grep_search", "codesearch":
			return ToolSearch, ""
		case "edit", "patch":
			return ToolEdit, ""
		case "write":
			return ToolWrite, ""
		case "webfetch", "websearch":
			return ToolWeb, ""
		case "task", "background_output", "background_cancel":
			return ToolAgent, ""
		default:
			if idx := strings.Index(rawName, "_"); idx > 0 && rawName != "invalid" {
				return ToolMCP, rawName[:idx]
			}
			return ToolOther, ""
		}
	case "antigravity":
		switch rawName {
		case "run_command", "run_shell_command":
			return ToolShell, ""
		case "read_file", "view_file":
			return ToolRead, ""
		case "write_file", "write_to_file":
			return ToolWrite, ""
		case "edit_file", "replace_file_content", "multi_replace_file_content":
			return ToolEdit, ""
		case "grep_search", "find_by_name", "list_dir":
			return ToolSearch, ""
		case "search_web", "read_url_content":
			return ToolWeb, ""
		case "invoke_subagent", "send_message", "manage_subagents", "define_subagent", "swarm":
			return ToolAgent, ""
		}
	}

	lower := strings.ToLower(rawName)
	switch {
	case strings.HasPrefix(lower, "web") || strings.Contains(lower, "fetch") || strings.Contains(lower, "browser"):
		return ToolWeb, ""
	case strings.Contains(lower, "shell") || strings.Contains(lower, "bash") || strings.Contains(lower, "exec") || strings.Contains(lower, "terminal") || strings.Contains(lower, "command"):
		return ToolShell, ""
	case strings.HasPrefix(lower, "read") || strings.Contains(lower, "view_file"):
		return ToolRead, ""
	case strings.Contains(lower, "grep") || strings.Contains(lower, "glob") || strings.Contains(lower, "search") || strings.HasPrefix(lower, "find") || lower == "ls" || lower == "list":
		return ToolSearch, ""
	case strings.Contains(lower, "edit") || strings.Contains(lower, "patch") || strings.Contains(lower, "replace"):
		return ToolEdit, ""
	case strings.HasPrefix(lower, "write") || strings.Contains(lower, "create_file"):
		return ToolWrite, ""
	case strings.Contains(lower, "agent") || strings.Contains(lower, "subagent") || lower == "task":
		return ToolAgent, ""
	case strings.Contains(lower, "mcp"):
		return ToolMCP, ""
	default:
		return ToolOther, ""
	}
}

// buildToolCallBlock 根据工具名称和输入参数构造统一 ToolCall 块
func buildToolCallBlock(agentID, callID, rawName, namespace string, input any) SessionBlock {
	kind, server := classifyTool(agentID, rawName, namespace)
	inputMap := asMap(input)
	if inputMap == nil {
		if rawStr, ok := input.(string); ok {
			var parsed map[string]any
			if json.Unmarshal([]byte(rawStr), &parsed) == nil {
				inputMap = parsed
			}
		}
	}

	title := ""
	detail := ""
	var diff *DiffSummary

	switch kind {
	case ToolShell:
		cmd := extractCommandString(inputMap)
		if cmd != "" {
			kind = refineShellKind(cmd)
			title = oneLineSummary(cmd, 200)
		}
		detail = strFromMap(inputMap, "description", "workdir", "cwd", "working_directory")
	case ToolRead:
		title = strFromMap(inputMap, "file_path", "filePath", "AbsolutePath", "TargetFile", "Path", "path")
		offset := asInt64(inputMap["offset"])
		limit := asInt64(inputMap["limit"])
		if offset > 0 || limit > 0 {
			detail = fmt.Sprintf("offset=%d limit=%d", offset, limit)
		}
	case ToolWrite:
		path := strFromMap(inputMap, "file_path", "filePath", "TargetFile", "Path", "path")
		title = path
		if content := asString(inputMap["content"]); content != "" && path != "" {
			lines := countNonEmptyLines(content)
			diff = &DiffSummary{
				FilePath: path,
				Added:    lines,
				Removed:  0,
				Preview:  truncateRunes(content, diffPreviewMaxRunes),
			}
		}
	case ToolEdit:
		path := strFromMap(inputMap, "file_path", "filePath", "TargetFile", "Path", "path", "notebook_path")
		title = path
		oldStr := asString(inputMap["old_string"])
		newStr := asString(inputMap["new_string"])
		if oldStr == "" && newStr == "" {
			oldStr = asString(inputMap["Target"])
			newStr = asString(inputMap["Replacement"])
		}
		if path != "" && (oldStr != "" || newStr != "") {
			added, removed := estimateLineDiff(oldStr, newStr)
			diff = &DiffSummary{
				FilePath: path,
				Added:    added,
				Removed:  removed,
			}
		}
	case ToolSearch:
		pattern := strFromMap(inputMap, "pattern", "query", "Pattern", "Query", "q")
		scope := strFromMap(inputMap, "path", "glob", "SearchPath", "Path")
		if pattern != "" && scope != "" {
			title = oneLineSummary(pattern+" ("+scope+")", 200)
		} else {
			title = oneLineSummary(firstNonEmpty(pattern, scope), 200)
		}
		detail = strFromMap(inputMap, "output_mode")
	case ToolWeb:
		title = oneLineSummary(strFromMap(inputMap, "url", "URL", "query", "Query", "q"), 200)
	case ToolMCP:
		_, toolPart, ok := splitMCPName(rawName)
		if ok && server != "" {
			title = server + "/" + toolPart
		} else if server != "" {
			title = server + "/" + rawName
		} else {
			title = rawName
		}
		detail = firstStringFieldValue(inputMap)
	case ToolAgent:
		title = oneLineSummary(strFromMap(inputMap, "Role", "role", "description", "task_name", "prompt", "Prompt", "Recipient", "name"), 200)
		detail = strFromMap(inputMap, "model", "TypeName", "type_name")
	default:
		title = rawName
		detail = firstStringFieldValue(inputMap)
	}

	if title == "" {
		title = rawName
	}
	return SessionBlock{
		Type:         BlockToolCall,
		CallID:       callID,
		ToolName:     rawName,
		ToolKind:     kind,
		Title:        oneLineSummary(title, 200),
		Detail:       oneLineSummary(detail, 200),
		Server:       server,
		InputPreview: previewInput(input),
		Diff:         diff,
	}
}

func extractCommandString(m map[string]any) string {
	if m == nil {
		return ""
	}
	for _, key := range []string{"CommandLine", "command", "cmd", "chars"} {
		v, ok := m[key]
		if !ok {
			continue
		}
		switch val := v.(type) {
		case string:
			if strings.TrimSpace(val) != "" {
				return val
			}
		case []any:
			parts := make([]string, 0, len(val))
			for _, p := range val {
				if s := asString(p); s != "" {
					parts = append(parts, s)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, " ")
			}
		}
	}
	return ""
}

func firstStringFieldValue(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	for _, key := range []string{"path", "file_path", "filePath", "query", "url", "command", "title", "message", "text"} {
		if s := strings.TrimSpace(asString(m[key])); s != "" {
			return oneLineSummary(s, 120)
		}
	}
	return ""
}

// buildToolResultBlock 构造统一工具结果块，规范化状态为 ok/error/unknown
func buildToolResultBlock(callID, status, output string, durationMs int64) SessionBlock {
	normStatus := normalizeToolStatus(status)
	return SessionBlock{
		Type:          BlockToolResult,
		CallID:        callID,
		Status:        normStatus,
		OutputPreview: previewOutput(output, outputPreviewMaxLines, outputPreviewMaxRunes),
		DurationMs:    durationMs,
	}
}

func normalizeToolStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ok", "success", "completed", "done", "succeeded":
		return "ok"
	case "error", "failed", "fail", "invalid", "cancelled", "canceled", "interrupted", "aborted":
		return "error"
	default:
		return "unknown"
	}
}

func countNonEmptyLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(strings.TrimRight(s, "\n"), "\n") + 1
}

// estimateLineDiff 依据旧文本与新文本的行集粗算增删行数
func estimateLineDiff(oldStr, newStr string) (added, removed int) {
	oldLines := splitLinesNonEmpty(oldStr)
	newLines := splitLinesNonEmpty(newStr)
	counts := make(map[string]int, len(oldLines))
	for _, line := range oldLines {
		counts[line]++
	}
	for _, line := range newLines {
		if counts[line] > 0 {
			counts[line]--
		} else {
			added++
		}
	}
	for _, remain := range counts {
		removed += remain
	}
	return added, removed
}

func splitLinesNonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimRight(s, "\n"), "\n")
}

// countUnifiedDiff 统计 unified diff 文本的增删行数
func countUnifiedDiff(diffText string) (added, removed int) {
	for _, line := range strings.Split(diffText, "\n") {
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "@@") {
			continue
		}
		if strings.HasPrefix(line, "+") {
			added++
		} else if strings.HasPrefix(line, "-") {
			removed++
		}
	}
	return added, removed
}

// parseApplyPatchDiff 解析 Codex apply_patch 补丁格式，返回主文件与总增删统计
func parseApplyPatchDiff(patch string) *DiffSummary {
	var files []string
	added := 0
	removed := 0
	inAddFile := false

	for _, line := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "*** Add File:"):
			files = append(files, strings.TrimSpace(strings.TrimPrefix(line, "*** Add File:")))
			inAddFile = true
		case strings.HasPrefix(line, "*** Update File:"):
			files = append(files, strings.TrimSpace(strings.TrimPrefix(line, "*** Update File:")))
			inAddFile = false
		case strings.HasPrefix(line, "*** Delete File:"):
			files = append(files, strings.TrimSpace(strings.TrimPrefix(line, "*** Delete File:")))
			inAddFile = false
		case strings.HasPrefix(line, "*** Move to:"):
			if len(files) > 0 {
				files[len(files)-1] = strings.TrimSpace(strings.TrimPrefix(line, "*** Move to:"))
			}
		case strings.HasPrefix(line, "*** End Patch"):
			break
		case strings.HasPrefix(line, "***"):
			continue
		case len(files) > 0:
			if strings.HasPrefix(line, "+") {
				added++
			} else if strings.HasPrefix(line, "-") && !inAddFile {
				removed++
			}
		}
	}

	if len(files) == 0 && added == 0 && removed == 0 {
		return nil
	}
	uniqueFiles := dedupeDiffFileList(files)
	filePath := ""
	if len(uniqueFiles) == 1 {
		filePath = uniqueFiles[0]
	} else if len(uniqueFiles) > 1 {
		filePath = fmt.Sprintf("%s (+%d files)", uniqueFiles[0], len(uniqueFiles)-1)
	}
	return &DiffSummary{
		FilePath: filePath,
		Files:    uniqueFiles,
		Added:    added,
		Removed:  removed,
		Preview:  truncateRunes(patch, diffPreviewMaxRunes),
	}
}

func dedupeDiffFileList(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(files))
	out := make([]string, 0, len(files))
	for _, f := range files {
		trimmed := strings.TrimSpace(f)
		if trimmed == "" {
			continue
		}
		norm := normalizeDiffFileKey(trimmed)
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func normalizeDiffFileKey(fp string) string {
	s := strings.TrimSpace(strings.ReplaceAll(fp, `\`, "/"))
	s = strings.TrimPrefix(s, "./")
	return s
}

// projectPlainText 将结构化块投影为便于检索、复制和预览的纯文本
func projectPlainText(blocks []SessionBlock) string {
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case BlockText:
			if strings.TrimSpace(b.Text) != "" {
				parts = append(parts, b.Text)
			}
		case BlockToolCall:
			if b.Title != "" {
				parts = append(parts, fmt.Sprintf("[Tool: %s] %s", b.ToolName, b.Title))
			} else if b.ToolName != "" {
				parts = append(parts, fmt.Sprintf("[Tool: %s]", b.ToolName))
			}
		case BlockToolResult:
			if strings.TrimSpace(b.OutputPreview) != "" {
				parts = append(parts, b.OutputPreview)
			}
		case BlockDiff:
			if b.Diff != nil && b.Diff.FilePath != "" {
				parts = append(parts, fmt.Sprintf("[Diff: %s +%d/-%d]", b.Diff.FilePath, b.Diff.Added, b.Diff.Removed))
			}
		case BlockEvent:
			if strings.TrimSpace(b.Text) != "" {
				parts = append(parts, b.Text)
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

// finalizeSessionDetail 补齐消息纯文本、轮次 ID、Turn 大纲锚点与会话级聚合指标
func finalizeSessionDetail(meta SessionMeta, messages []SessionMessage) SessionDetail {
	cleaned := make([]SessionMessage, 0, len(messages))
	for _, msg := range messages {
		if msg.PlainText == "" && len(msg.Blocks) > 0 {
			msg.PlainText = projectPlainText(msg.Blocks)
		}
		if len(msg.Blocks) == 0 && strings.TrimSpace(msg.PlainText) == "" {
			continue
		}
		cleaned = append(cleaned, msg)
	}

	turns := make([]TurnAnchor, 0)
	turnSeq := 0
	currentTurn := "t0"
	seenTurn := make(map[string]bool)

	var totalIn, totalOut int64
	lastModel := meta.Model

	for i := range cleaned {
		msg := &cleaned[i]
		if msg.Role == "user" && !msg.Injected {
			if msg.TurnID == "" {
				turnSeq++
				currentTurn = fmt.Sprintf("t%d", turnSeq)
				msg.TurnID = currentTurn
			} else {
				currentTurn = msg.TurnID
			}
			if !seenTurn[msg.TurnID] {
				seenTurn[msg.TurnID] = true
				title := oneLineSummary(msg.PlainText, titleMaxRunes)
				if title == "" {
					title = msg.TurnID
				}
				turns = append(turns, TurnAnchor{
					TurnID:       msg.TurnID,
					MessageIndex: i,
					Title:        title,
					Timestamp:    msg.Timestamp,
				})
			}
		} else if msg.TurnID == "" {
			msg.TurnID = currentTurn
		}

		if msg.Meta != nil {
			totalIn += msg.Meta.InputTokens
			totalOut += msg.Meta.OutputTokens
			if msg.Meta.Model != "" {
				lastModel = msg.Meta.Model
			}
		}
	}

	meta.MessageCount = len(cleaned)
	if totalIn > 0 {
		meta.TotalInputTokens = totalIn
	}
	if totalOut > 0 {
		meta.TotalOutputTokens = totalOut
	}
	if lastModel != "" {
		meta.Model = lastModel
	}
	enrichMetaPreviewFromMessages(&meta, messages)

	return SessionDetail{
		Meta:     meta,
		Messages: cleaned,
		Turns:    turns,
	}
}

// normalizeEndStatus 将各 Agent 原生 stop_reason / finish / status 归一化为统一结束状态码
func normalizeEndStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "unknown":
		return SessionStatusUnknown
	case SessionStatusCompleted, "end_turn", "stop", "stop_sequence", "final_answer", "done", "finished", "success", "succeeded", "ok":
		return SessionStatusCompleted
	case SessionStatusWaitingReply:
		return SessionStatusWaitingReply
	case SessionStatusToolPending, "tool_use", "tool_calls", "tool-calls", "function_call", "function_calls":
		return SessionStatusToolPending
	case SessionStatusInterrupted, "cancelled", "canceled", "aborted", "abort", "user_abort", "user_cancelled":
		return SessionStatusInterrupted
	case SessionStatusMaxTokens, "length", "max_output_tokens", "token_limit":
		return SessionStatusMaxTokens
	case SessionStatusError, "failed", "fail", "invalid", "exception", "content_filter":
		return SessionStatusError
	default:
		return SessionStatusUnknown
	}
}

func isExplicitTerminalStatus(status string) bool {
	switch status {
	case SessionStatusInterrupted, SessionStatusError, SessionStatusMaxTokens:
		return true
	default:
		return false
	}
}

func isTerminalSystemMessage(msg SessionMessage) bool {
	for _, b := range msg.Blocks {
		if b.Type == BlockEvent {
			if b.Status == "error" || b.Status == "interrupted" {
				return true
			}
		}
	}
	return false
}

func extractMessagePrimaryText(msg SessionMessage) string {
	var textParts []string
	for _, b := range msg.Blocks {
		if b.Type == BlockText {
			if t := strings.TrimSpace(b.Text); t != "" {
				textParts = append(textParts, t)
			}
		}
	}
	if len(textParts) > 0 {
		return strings.Join(textParts, " ")
	}
	for i := len(msg.Blocks) - 1; i >= 0; i-- {
		b := msg.Blocks[i]
		switch b.Type {
		case BlockEvent:
			if t := strings.TrimSpace(b.Text); t != "" {
				return t
			}
		case BlockToolCall:
			if b.Title != "" && b.Title != b.ToolName {
				return fmt.Sprintf("[%s] %s", firstNonEmpty(b.ToolName, "Tool"), b.Title)
			}
			if b.ToolName != "" {
				return "[" + b.ToolName + "]"
			}
		case BlockToolResult:
			if t := strings.TrimSpace(b.OutputPreview); t != "" {
				return t
			}
		case BlockDiff:
			if b.Diff != nil && b.Diff.FilePath != "" {
				return fmt.Sprintf("[Diff] %s (+%d/-%d)", b.Diff.FilePath, b.Diff.Added, b.Diff.Removed)
			}
		}
	}
	return strings.TrimSpace(msg.PlainText)
}

// enrichMetaPreviewFromMessages 从完整结构化消息流中精确提取第一句话、最后一句话、最后角色与结束状态。
func enrichMetaPreviewFromMessages(meta *SessionMeta, messages []SessionMessage) {
	if meta == nil || len(messages) == 0 {
		return
	}

	// 1. 第一句用户真实发言
	for _, msg := range messages {
		if msg.Injected || msg.Role != "user" {
			continue
		}
		if t := oneLineSummary(extractMessagePrimaryText(msg), summaryMaxRunes); t != "" {
			meta.FirstMessage = t
			break
		}
	}

	// 2. 从尾部判定结束状态与最后一句有效内容
	var (
		lastMsg    string
		lastRole   string
		endStatus  string
		decidedEnd bool
	)
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		if msg.Injected {
			continue
		}
		if !decidedEnd {
			st := inferMessageEndStatus(msg)
			if st != SessionStatusUnknown {
				endStatus = st
				decidedEnd = true
			}
		}
		if lastMsg == "" {
			if msg.Role == "system" && !isTerminalSystemMessage(msg) {
				continue
			}
			rawPrimary := extractMessagePrimaryText(msg)
			if t := oneLineSummary(rawPrimary, summaryMaxRunes); t != "" {
				lastMsg = t
				lastRole = msg.Role
				if inferMessageEndStatus(msg) == SessionStatusInterrupted && msg.Role != "assistant" {
					lastRole = "system"
				} else if msg.Role == "assistant" {
					hasText := false
					hasTool := false
					for _, b := range msg.Blocks {
						if b.Type == BlockText && strings.TrimSpace(b.Text) != "" {
							hasText = true
							break
						}
						if b.Type == BlockToolCall || b.Type == BlockToolResult {
							hasTool = true
						}
					}
					if !hasText && hasTool {
						lastRole = "tool"
					}
				}
			}
		}
		if decidedEnd && lastMsg != "" {
			break
		}
	}

	if lastMsg != "" {
		meta.LastMessage = lastMsg
		meta.LastMessageRole = lastRole
	}
	if endStatus != SessionStatusUnknown {
		meta.EndStatus = endStatus
	}
	if meta.Summary == "" {
		meta.Summary = firstNonEmpty(meta.LastMessage, meta.FirstMessage)
	}
}

func inferMessageEndStatus(msg SessionMessage) string {
	// 优先识别明确中断事件
	for i := len(msg.Blocks) - 1; i >= 0; i-- {
		b := msg.Blocks[i]
		if (b.Type == BlockEvent || b.Type == BlockToolResult) && b.Status == "interrupted" {
			return SessionStatusInterrupted
		}
	}
	switch msg.Role {
	case "user":
		return SessionStatusWaitingReply
	case "tool":
		for i := len(msg.Blocks) - 1; i >= 0; i-- {
			b := msg.Blocks[i]
			if b.Type == BlockToolResult {
				if b.Status == "error" {
					return SessionStatusError
				}
				return SessionStatusToolPending
			}
		}
		return SessionStatusToolPending
	case "system":
		for i := len(msg.Blocks) - 1; i >= 0; i-- {
			b := msg.Blocks[i]
			if b.Type != BlockEvent {
				continue
			}
			if b.Status == "interrupted" {
				return SessionStatusInterrupted
			}
			if b.Status == "error" {
				return SessionStatusError
			}
		}
		// 普通的上下文压缩摘要、检查点、模型切换或 PR 提示等非错误系统事件不得误判为错误。
		return SessionStatusUnknown
	case "assistant":
		if msg.Meta != nil && msg.Meta.StopReason != "" {
			if st := normalizeEndStatus(msg.Meta.StopReason); st != SessionStatusUnknown {
				return st
			}
		}
		// 检查最后一个实质块（忽略思考块）
		for i := len(msg.Blocks) - 1; i >= 0; i-- {
			b := msg.Blocks[i]
			switch b.Type {
			case BlockEvent:
				if b.Status == "interrupted" {
					return SessionStatusInterrupted
				}
				if b.Status == "error" {
					return SessionStatusError
				}
			case BlockToolResult:
				if b.Status == "error" {
					return SessionStatusError
				}
				return SessionStatusToolPending
			case BlockToolCall:
				return SessionStatusToolPending
			case BlockText:
				if strings.TrimSpace(b.Text) != "" {
					return SessionStatusCompleted
				}
			}
		}
		if strings.TrimSpace(msg.PlainText) != "" {
			return SessionStatusCompleted
		}
		return SessionStatusUnknown
	default:
		return SessionStatusUnknown
	}
}

// buildSQLiteReadOnlyURI 构造跨平台安全的 SQLite 只读连接 URI
func buildSQLiteReadOnlyURI(dbPath string, immutable bool) string {
	slashPath := filepath.ToSlash(dbPath)
	// Windows 盘符路径需要以 /C:/... 形式编码到 file: URI
	if len(slashPath) >= 2 && slashPath[1] == ':' && !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	escaped := (&url.URL{Path: slashPath}).EscapedPath()
	params := []string{
		"mode=ro",
		"_busy_timeout=2000",
		"_query_only=1",
	}
	if immutable {
		params = append(params, "immutable=1")
	}
	return "file:" + escaped + "?" + strings.Join(params, "&")
}

// openSQLiteReadOnly 以只读方式打开第三方 Agent 的 SQLite 数据库，支持无 shm 的安全 immutable 回退
func openSQLiteReadOnly(dbPath string) (*sql.DB, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", buildSQLiteReadOnlyURI(dbPath, false))
	if err == nil {
		db.SetMaxOpenConns(1)
		var probe int
		if pingErr := db.QueryRow("SELECT 1 FROM sqlite_master LIMIT 1").Scan(&probe); pingErr == nil || errors.Is(pingErr, sql.ErrNoRows) {
			return db, nil
		}
		_ = db.Close()
	}

	// 若存在非空 -wal 文件，绝不用 immutable 模式以免漏读未 checkpoint 行
	if walInfo, walErr := os.Stat(dbPath + "-wal"); walErr == nil && walInfo.Size() > 0 {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("无法以只读模式访问带活跃 WAL 的数据库: %s", dbPath)
	}

	db, err = sql.Open("sqlite3", buildSQLiteReadOnlyURI(dbPath, true))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var probe int
	if pingErr := db.QueryRow("SELECT 1 FROM sqlite_master LIMIT 1").Scan(&probe); pingErr != nil && !errors.Is(pingErr, sql.ErrNoRows) {
		_ = db.Close()
		return nil, pingErr
	}
	return db, nil
}

// sqliteTableExists 判断 SQLite 数据库中指定表是否存在
func sqliteTableExists(db *sql.DB, tableName string) bool {
	var exists int
	err := db.QueryRow(
		"SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?)",
		tableName,
	).Scan(&exists)
	return err == nil && exists == 1
}

// sqliteTableColumns 返回指定 SQLite 表的小写列名集合，用于兼容不同客户端版本的 schema 差异
func sqliteTableColumns(db *sql.DB, tableName string) map[string]bool {
	cols := make(map[string]bool)
	rows, err := db.Query("PRAGMA table_info(" + tableName + ")")
	if err != nil {
		return cols
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name, typ string
			notnull   int
			dflt      sql.NullString
			pk        int
		)
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil && name != "" {
			cols[strings.ToLower(name)] = true
		}
	}
	return cols
}

// sqliteColumnExists 判断指定 SQLite 表中是否存在某列
func sqliteColumnExists(db *sql.DB, tableName, colName string) bool {
	return sqliteTableColumns(db, tableName)[strings.ToLower(colName)]
}

// readFilePreview 以有界上限读取文件内容，避免异常大文件在元数据扫描阶段引发内存峰值
func readFilePreview(path string, maxBytes int64) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	if maxBytes <= 0 {
		raw, rerr := io.ReadAll(f)
		return raw, false, rerr
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(raw)) > maxBytes {
		return raw[:maxBytes], true, nil
	}
	return raw, false, nil
}

// dedupeCleanPaths 对候选路径列表执行 Clean 与忽略大小写去重
func dedupeCleanPaths(paths ...string) []string {
	var out []string
	for _, p := range paths {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		clean := filepath.Clean(s)
		dup := false
		for _, exist := range out {
			if strings.EqualFold(exist, clean) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, clean)
		}
	}
	return out
}

// isNonEmptyMessageMeta 判断消息元数据是否包含任意有效字段
func isNonEmptyMessageMeta(m *MessageMeta) bool {
	if m == nil {
		return false
	}
	return m.Model != "" ||
		m.InputTokens > 0 ||
		m.OutputTokens > 0 ||
		m.CacheReadTokens > 0 ||
		m.CacheWriteTokens > 0 ||
		m.ReasoningTokens > 0 ||
		m.CostUSD > 0 ||
		m.StopReason != ""
}
