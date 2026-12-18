package sessions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	// DefaultAutoBodyIndexDays 生产态启动自动正文索引覆盖的最近活跃天数窗口
	DefaultAutoBodyIndexDays = 30
	// DefaultAutoBodyIndexLimit 生产态启动单轮自动正文索引的最大会话条数
	DefaultAutoBodyIndexLimit = 200
	// LargeSessionSampleThresholdBytes 单文件超过 20 MB 时不再整文件解析，改用首尾随机采样提取索引正文
	LargeSessionSampleThresholdBytes int64 = 20 * 1024 * 1024
	// LargeSessionSampleEdgeBytes 超大单文件首尾各自采样的字节窗口大小（256 KB + 256 KB）
	LargeSessionSampleEdgeBytes = 256 * 1024
)

type aiderSectionSpan struct {
	sessionID string
	start     int64
	end       int64
	hasBody   bool
}

type aiderIndexCacheKey struct {
	path    string
	size    int64
	mtimeNs int64
}

type aiderIndexCacheEntry struct {
	byID     map[string]aiderSectionSpan
	lastUsed time.Time
}

var (
	aiderIndexCacheMu         sync.Mutex
	aiderIndexCache           = map[aiderIndexCacheKey]aiderIndexCacheEntry{}
	aiderSectionFullScanCount atomic.Int64
)

const maxAiderIndexCacheEntries = 32

// ExtractSessionBodyForIndex 提取用于全文检索的会话正文：
// - 常规文件（<= 20 MB）及 SQLite 来源：完整调用 LoadDetail + ExtractDetailPlainText；
// - 超大单文件（> 20 MB）：仅随机读取首尾各 256 KB 窗口抽取文本，避免后台索引读爆磁盘或内存；
// - 多文件会话（如 Grok summary.json + chat_history.jsonl、OpenCode message/ + part/）按实际大正文文件总和判断与采样；
// - 共享多会话单文件（如 Aider .aider.chat.history.md）缓存文件区段偏移索引，未超阈值的单会话走无截断标准解析，超阈值单会话严格限定在当前会话区段内采样。
func ExtractSessionBodyForIndex(meta SessionMeta) (SessionMeta, string, bool, error) {
	return extractSessionBodyForIndexWithThreshold(meta, LargeSessionSampleThresholdBytes, LargeSessionSampleEdgeBytes)
}

// ExtractCompleteSessionBodyForIndex 手动补全始终解析完整正文，不使用超大文件首尾采样。
func ExtractCompleteSessionBodyForIndex(meta SessionMeta) (SessionMeta, string, bool, error) {
	text, err := extractCompleteBodyText(meta)
	return meta, text, false, err
}

func extractSessionBodyForIndexWithThreshold(meta SessionMeta, thresholdBytes int64, edgeBytes int) (SessionMeta, string, bool, error) {
	src := strings.TrimSpace(meta.SourcePath)
	if src == "" {
		return meta, "", false, os.ErrNotExist
	}

	// 1. 共享多会话 Markdown 文件（如 Aider）：使用 (path, mtime, size) 区段索引缓存避免 N 条会话重复扫盘 N 遍；
	//    单会话区段超过阈值才采样（sampled=true），未超阈值则仅读取本区段字节并走无截断标准解析（sampled=false）。
	if meta.Format == "aider-md" {
		if thresholdBytes > 0 && edgeBytes > 0 {
			info, err := os.Stat(src)
			if err != nil {
				return meta, "", false, err
			}
			if !info.IsDir() && info.Size() > thresholdBytes {
				text, wasSampled, serr := extractAiderSessionSection(src, info, meta, thresholdBytes, edgeBytes)
				if serr != nil {
					return meta, "", wasSampled, serr
				}
				return meta, text, wasSampled, nil
			}
		}
		return ExtractCompleteSessionBodyForIndex(meta)
	}

	// 2. 其他共享数据库/多会话文件来源（SQLite / Cursor VSCDB / StoreDB 等）走专用隔离解析器
	if isVirtualSQLiteSource(src) || meta.Format == "cursor-storedb" || extractMultiSourceFilePath(meta) != "" {
		return ExtractCompleteSessionBodyForIndex(meta)
	}

	// 2.5 文件型 OpenCode 多文件会话（SourcePath 仅指向 session/*.json，真正正文在 message/<sid> 与 part/<msgId>）
	if meta.AgentID == opencodeAgentID && thresholdBytes > 0 && edgeBytes > 0 {
		if sampled, ok, serr := sampleOpenCodeMultiFilesIfLarge(meta, thresholdBytes, edgeBytes); ok {
			return meta, sampled, true, serr
		}
	}

	// 3. 多文件会话（如 Grok：SourcePath 是小型 summary.json，真正的大体积正文在同目录 chat_history.jsonl）
	samplePath := resolveBodySampleTargetPath(meta, src)

	if thresholdBytes > 0 && edgeBytes > 0 && !strings.EqualFold(filepath.Ext(samplePath), ".zstd") {
		info, err := os.Stat(samplePath)
		if err != nil {
			return meta, "", false, err
		}
		if !info.IsDir() && info.Size() > thresholdBytes {
			sampled, serr := sampleFileRangePlainText(samplePath, 0, info.Size(), edgeBytes)
			if serr != nil {
				return meta, "", true, serr
			}
			return meta, sampled, true, nil
		}
	}

	return ExtractCompleteSessionBodyForIndex(meta)
}

func resolveBodySampleTargetPath(meta SessionMeta, src string) string {
	if meta.Format == "grok-jsonl" || meta.AgentID == grokAgentID || meta.AgentID == "grokbuild" {
		chatPath := filepath.Join(filepath.Dir(src), "chat_history.jsonl")
		if info, err := os.Stat(chatPath); err == nil && !info.IsDir() {
			return chatPath
		}
	}
	return src
}

type openCodeBodyFile struct {
	path string
	size int64
}

// sampleOpenCodeMultiFilesIfLarge 统计并采样 OpenCode 会话的 message/<sid> 与真正承载正文的 part/<msgId> 目录：
// - 若 message + part 总大小不超过 thresholdBytes，返回 ok=false 交由完整提取流程；
// - 若总大小超过 thresholdBytes，按序采样首部与尾部的 part/message 正文文件（超大单文件走首尾随机读），避免遗漏 part 正文或读爆内存。
func sampleOpenCodeMultiFilesIfLarge(meta SessionMeta, thresholdBytes int64, edgeBytes int) (string, bool, error) {
	root := findOpenCodeStorageRoot(meta.SourcePath)
	if root == "" {
		return "", false, nil
	}
	msgDir := filepath.Join(root, "message", meta.SessionID)
	entries, err := os.ReadDir(msgDir)
	if err != nil {
		return "", false, nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	var (
		orderedFiles []openCodeBodyFile
		totalSize    int64
	)
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			continue
		}
		msgPath := filepath.Join(msgDir, entry.Name())
		info, ierr := entry.Info()
		if ierr != nil {
			continue
		}
		msgSize := info.Size()
		totalSize += msgSize

		// 先解析出该消息对应的 part/<msgID>/*.json 正文文件，再一并计入总大小与有序采样列表
		var partFiles []openCodeBodyFile
		if msgSize <= 2*1024*1024 {
			if raw, rerr := os.ReadFile(msgPath); rerr == nil {
				var msgMeta struct {
					ID string `json:"id"`
				}
				if json.Unmarshal(raw, &msgMeta) == nil {
					id := strings.TrimSpace(msgMeta.ID)
					if id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\`) {
						partDir := filepath.Join(root, "part", id)
						if pEntries, perr := os.ReadDir(partDir); perr == nil {
							sort.Slice(pEntries, func(i, j int) bool { return pEntries[i].Name() < pEntries[j].Name() })
							for _, pe := range pEntries {
								if pe.IsDir() || !strings.EqualFold(filepath.Ext(pe.Name()), ".json") {
									continue
								}
								if pInfo, pierr := pe.Info(); pierr == nil {
									totalSize += pInfo.Size()
									partFiles = append(partFiles, openCodeBodyFile{
										path: filepath.Join(partDir, pe.Name()),
										size: pInfo.Size(),
									})
								}
							}
						}
					}
				}
			}
		}

		// 将承载实际对话正文的 part 文件放在同条消息记录中，确保首尾采样优先提取正文而非仅元数据
		if len(partFiles) > 0 {
			orderedFiles = append(orderedFiles, partFiles...)
		} else {
			orderedFiles = append(orderedFiles, openCodeBodyFile{path: msgPath, size: msgSize})
		}
	}

	if totalSize <= thresholdBytes || len(orderedFiles) == 0 {
		return "", false, nil
	}

	extractOpenCodeUnit := func(bf openCodeBodyFile) string {
		if bf.size <= 0 {
			return ""
		}
		if bf.size > int64(edgeBytes) {
			txt, err := sampleFileRangePlainText(bf.path, 0, bf.size, edgeBytes)
			if err == nil {
				return txt
			}
			return ""
		}
		raw, err := os.ReadFile(bf.path)
		if err != nil {
			return ""
		}
		var sb strings.Builder
		var obj any
		if json.Unmarshal(raw, &obj) == nil {
			collectSampledJSONStrings(&sb, obj, 0)
		}
		if sb.Len() == 0 {
			appendSampledWindow(&sb, trimValidUTF8Prefix(raw))
		}
		return strings.TrimSpace(sb.String())
	}

	var headSB strings.Builder
	usedHead := -1
	for i := 0; i < len(orderedFiles) && headSB.Len() < edgeBytes; i++ {
		if txt := extractOpenCodeUnit(orderedFiles[i]); txt != "" {
			if headSB.Len() > 0 {
				headSB.WriteByte('\n')
			}
			headSB.WriteString(txt)
		}
		usedHead = i
	}

	var tailParts []string
	tailLen := 0
	for i := len(orderedFiles) - 1; i > usedHead && tailLen < edgeBytes; i-- {
		if txt := extractOpenCodeUnit(orderedFiles[i]); txt != "" {
			tailParts = append(tailParts, txt)
			tailLen += len(txt)
		}
	}
	// 反转尾部片段以保持时间正序
	for i, j := 0, len(tailParts)-1; i < j; i, j = i+1, j-1 {
		tailParts[i], tailParts[j] = tailParts[j], tailParts[i]
	}

	var combined strings.Builder
	if headSB.Len() > 0 {
		combined.WriteString(headSB.String())
	}
	for _, part := range tailParts {
		if combined.Len() > 0 {
			combined.WriteByte('\n')
		}
		combined.WriteString(part)
	}
	return strings.TrimSpace(combined.String()), true, nil
}

// getAiderSectionIndex 获取共享 .aider.chat.history.md 的各会话字节偏移映射表，
// 同一文件（path+size+mtime 不变）在多会话连续索引时仅扫描整文件 1 遍，后续全部 O(1) 命中缓存。
func getAiderSectionIndex(path string, info os.FileInfo) (map[string]aiderSectionSpan, error) {
	cleanPath := filepath.Clean(path)
	key := aiderIndexCacheKey{
		path:    cleanPath,
		size:    info.Size(),
		mtimeNs: info.ModTime().UnixNano(),
	}

	aiderIndexCacheMu.Lock()
	if entry, ok := aiderIndexCache[key]; ok {
		entry.lastUsed = time.Now()
		aiderIndexCache[key] = entry
		aiderIndexCacheMu.Unlock()
		return entry.byID, nil
	}
	aiderIndexCacheMu.Unlock()

	byID, err := scanAiderSectionSpans(cleanPath)
	if err != nil {
		return nil, err
	}
	aiderSectionFullScanCount.Add(1)

	aiderIndexCacheMu.Lock()
	// 清理同路径旧 mtime/size 的过时缓存项
	for k := range aiderIndexCache {
		if k.path == cleanPath && k != key {
			delete(aiderIndexCache, k)
		}
	}
	if len(aiderIndexCache) >= maxAiderIndexCacheEntries {
		var oldestKey aiderIndexCacheKey
		var oldestTime time.Time
		first := true
		for k, v := range aiderIndexCache {
			if first || v.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.lastUsed
				first = false
			}
		}
		delete(aiderIndexCache, oldestKey)
	}
	aiderIndexCache[key] = aiderIndexCacheEntry{
		byID:     byID,
		lastUsed: time.Now(),
	}
	aiderIndexCacheMu.Unlock()
	return byID, nil
}

func scanAiderSectionSpans(path string) (map[string]aiderSectionSpan, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	reader := bufio.NewReaderSize(f, 256*1024)
	var (
		offset   int64
		byID     = map[string]aiderSectionSpan{}
		cur      *aiderSectionSpan
		secIndex int
	)

	const headerPrefix = "# aider chat started at "
	flushCurrent := func(endOffset int64) {
		if cur == nil {
			return
		}
		cur.end = endOffset
		if cur.hasBody && cur.end > cur.start {
			secIndex++
			if cur.sessionID == "" {
				cur.sessionID = fmt.Sprintf("aider-%d", secIndex)
			}
			byID[cur.sessionID] = *cur
		}
		cur = nil
	}

	for {
		lineStart := offset
		line, rerr := reader.ReadBytes('\n')
		offset += int64(len(line))
		if len(line) > 0 {
			trimmed := strings.TrimRight(string(line), "\r\n")
			if strings.HasPrefix(trimmed, headerPrefix) {
				flushCurrent(lineStart)
				tsRaw := strings.TrimSpace(strings.TrimPrefix(trimmed, headerPrefix))
				sid := ""
				if parsed, perr := time.Parse("2006-01-02 15:04:05", tsRaw); perr == nil {
					sid = "aider-" + strconv.FormatInt(parsed.UnixMilli(), 10)
				}
				cur = &aiderSectionSpan{
					sessionID: sid,
					start:     lineStart,
				}
			} else {
				if cur == nil {
					cur = &aiderSectionSpan{start: lineStart}
				}
				if strings.TrimSpace(trimmed) != "" {
					cur.hasBody = true
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
	}
	flushCurrent(offset)
	return byID, nil
}

// extractAiderSessionSection 利用缓存的字节区段索引直接 ReadAt 定位目标会话：
// - 单会话区段超过 thresholdBytes：在该区段内执行首尾随机采样并返回 sampled=true；
// - 单会话区段不超过 thresholdBytes：完整读取该区段并走与标准完整解析完全一致的无截断解析路径，返回 sampled=false。
func extractAiderSessionSection(path string, info os.FileInfo, meta SessionMeta, thresholdBytes int64, edgeBytes int) (string, bool, error) {
	byID, err := getAiderSectionIndex(path, info)
	if err != nil {
		return "", false, err
	}
	chosen, ok := byID[meta.SessionID]
	if !ok {
		return "", false, nil
	}
	secLen := chosen.end - chosen.start
	if secLen <= 0 {
		return "", false, nil
	}

	// 仅当该会话自身区段超过 thresholdBytes 时才采样；绝不在返回 sampled=false 时截断或过滤文本
	if secLen > thresholdBytes {
		txt, serr := sampleFileRangePlainText(path, chosen.start, chosen.end, edgeBytes)
		return txt, true, serr
	}

	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()

	buf := make([]byte, secLen)
	n, rerr := f.ReadAt(buf, chosen.start)
	if rerr != nil && rerr != io.EOF {
		return "", false, rerr
	}
	sections := splitAiderHistorySections(string(buf[:n]))
	if len(sections) == 0 {
		return "", false, nil
	}
	detail := finalizeSessionDetail(meta, sections[0].messages)
	return ExtractDetailPlainText(detail), false, nil
}

func isVirtualSQLiteSource(src string) bool {
	return strings.HasPrefix(src, "sqlite:") || strings.HasPrefix(src, "cursor-vscdb:")
}

// sampleFileRangePlainText 通过 ReadAt 随机读取文件区间 [rangeStart, rangeEnd) 的首尾各 edgeBytes，提取高密度可读文本用于检索
func sampleFileRangePlainText(path string, rangeStart, rangeEnd int64, edgeBytes int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	spanLen := rangeEnd - rangeStart
	if spanLen <= 0 {
		return "", nil
	}

	headLen := int64(edgeBytes)
	if headLen > spanLen {
		headLen = spanLen
	}
	headBuf := make([]byte, headLen)
	nHead, err := f.ReadAt(headBuf, rangeStart)
	if err != nil && err != io.EOF {
		return "", err
	}
	headBuf = headBuf[:nHead]

	var tailBuf []byte
	tailOffset := rangeEnd - int64(edgeBytes)
	if tailOffset < rangeStart+headLen {
		tailOffset = rangeStart + headLen
	}
	if tailOffset < rangeEnd {
		tailBuf = make([]byte, rangeEnd-tailOffset)
		nTail, terr := f.ReadAt(tailBuf, tailOffset)
		if terr != nil && terr != io.EOF {
			return "", terr
		}
		tailBuf = tailBuf[:nTail]
	}

	headStr := trimValidUTF8Prefix(headBuf)
	tailStr := trimValidUTF8Suffix(tailBuf)

	var sb strings.Builder
	appendSampledWindow(&sb, headStr)
	appendSampledWindow(&sb, tailStr)
	return strings.TrimSpace(sb.String()), nil
}

func appendSampledWindow(sb *strings.Builder, window string) {
	if strings.TrimSpace(window) == "" {
		return
	}
	for _, rawLine := range strings.Split(window, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}") {
			var obj any
			if json.Unmarshal([]byte(line), &obj) == nil {
				before := sb.Len()
				collectSampledJSONStrings(sb, obj, 0)
				if sb.Len() > before {
					continue
				}
			}
		}
		// 非完整 JSON 行或纯文本行：剔除超长无空格编码噪音后保留可读词项
		cleaned := sanitizeSampledRawLine(line)
		if cleaned != "" {
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(cleaned)
		}
	}
}

func collectSampledJSONStrings(sb *strings.Builder, v any, depth int) {
	if depth > 8 || sb.Len() > 512*1024 {
		return
	}
	switch x := v.(type) {
	case string:
		t := strings.TrimSpace(x)
		if len(t) < 2 || looksLikeBinaryBlob(t) {
			return
		}
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		if len(t) > 16*1024 {
			t = trimValidUTF8Prefix([]byte(t[:16*1024]))
		}
		sb.WriteString(t)
	case []any:
		for _, item := range x {
			collectSampledJSONStrings(sb, item, depth+1)
		}
	case map[string]any:
		for k, val := range x {
			kl := strings.ToLower(k)
			if kl == "signature" || kl == "image" || kl == "data" || kl == "b64_json" || kl == "encrypted_content" {
				continue
			}
			collectSampledJSONStrings(sb, val, depth+1)
		}
	}
}

func sanitizeSampledRawLine(line string) string {
	if looksLikeBinaryBlob(line) {
		return ""
	}
	if len(line) > 8192 {
		line = trimValidUTF8Prefix([]byte(line[:8192]))
	}
	return strings.TrimSpace(line)
}

func looksLikeBinaryBlob(s string) bool {
	if len(s) < 512 {
		return false
	}
	// 大段无空白字符的 base64 / data URI 噪音直接跳过
	if strings.HasPrefix(s, "data:image/") {
		return true
	}
	sample := s
	if len(sample) > 512 {
		sample = sample[:512]
	}
	return !strings.ContainsAny(sample, " \t\r\n") && !hasCJKRune(sample)
}

func hasCJKRune(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

func trimValidUTF8Prefix(b []byte) string {
	b = bytes.TrimRight(b, "\x00")
	// 仅末尾切分边界可能存在至多 3 字节不完整 UTF-8 序列，O(1) 剥离
	for trimmed := 0; trimmed < 3 && len(b) > 0; trimmed++ {
		r, size := utf8.DecodeLastRune(b)
		if r != utf8.RuneError || size != 1 {
			break
		}
		b = b[:len(b)-1]
	}
	if !utf8.Valid(b) {
		b = bytes.ToValidUTF8(b, nil)
	}
	return string(b)
}

func trimValidUTF8Suffix(b []byte) string {
	b = bytes.TrimLeft(b, "\x00")
	// 仅起始切分边界可能存在至多 3 字节 UTF-8 续字节，O(1) 剥离
	for trimmed := 0; trimmed < 3 && len(b) > 0 && !utf8.RuneStart(b[0]); trimmed++ {
		b = b[1:]
	}
	if !utf8.Valid(b) {
		b = bytes.ToValidUTF8(b, nil)
	}
	return string(b)
}
