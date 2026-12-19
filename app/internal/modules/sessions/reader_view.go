package sessions

import (
	"fmt"
	"strings"
)

// ReaderViewMode 控制对话历史阅读器的展示密度。
type ReaderViewMode string

const (
	// ReaderViewDialogue 默认对话主线模式：突出用户输入与 Agent 文本输出，轮间过程折叠为单行胶囊。
	ReaderViewDialogue ReaderViewMode = "dialogue"
	// ReaderViewFull 完整过程模式：展示全部对话、思考与按 CallID 配对归并后的工具调用明细。
	ReaderViewFull ReaderViewMode = "full"
)

// NormalizeReaderViewMode 将持久化配置值规范化为合法阅读视图模式。
func NormalizeReaderViewMode(raw string) ReaderViewMode {
	if strings.EqualFold(strings.TrimSpace(raw), string(ReaderViewFull)) {
		return ReaderViewFull
	}
	return ReaderViewDialogue
}

// ReaderRowKind 标识投影后阅读器虚拟列表单行的渲染形态。
type ReaderRowKind uint8

const (
	ReaderRowMessage      ReaderRowKind = iota // 对话或完整视图下的消息卡片
	ReaderRowProcessGroup                      // 对话模式下轮间过程胶囊头（折叠/展开按钮）
	ReaderRowProcessBlock                      // 已展开过程胶囊内的单条虚拟化过程块
)

// ReaderSearchMatchKind 标识会话内搜索命中来源的位掩码。
type ReaderSearchMatchKind uint8

const (
	SearchMatchNone     ReaderSearchMatchKind = 0
	SearchMatchDialogue ReaderSearchMatchKind = 1 << iota
	SearchMatchTool
	SearchMatchOutput
	SearchMatchThinking
	SearchMatchSystem
)

// HasProcessHit 判断是否命中了工具、输出、思考或常规系统过程内容。
func (k ReaderSearchMatchKind) HasProcessHit() bool {
	return k&(SearchMatchTool|SearchMatchOutput|SearchMatchThinking|SearchMatchSystem) != 0
}

// ProcessGroupStats 汇总单组折叠过程的工具调用、文件改动、思考与异常统计。
type ProcessGroupStats struct {
	ToolCalls      int
	EditedFiles    int
	LinesAdded     int
	LinesRemoved   int
	ThinkingBlocks int
	SystemEvents   int
	ErrorCount     int
	Interrupted    bool
}

// ReaderProcessItem 描述过程组内的单个原子过程块（用于外层虚拟列表按需渲染）。
type ReaderProcessItem struct {
	GroupID     string
	RawMsgIdx   int
	RawBlockIdx int
	Role        string
	Block       SessionBlock
	IsLast      bool
}

// ReaderProcessGroup 描述两段对话之间（或文末）被折叠的一组工具/思考/系统过程。
type ReaderProcessGroup struct {
	ID       string
	Expanded bool
	Stats    ProcessGroupStats
	Items    []ReaderProcessItem
}

// ReaderRow 描述对话阅读器虚拟列表中的单条稳定行项。
type ReaderRow struct {
	Kind             ReaderRowKind
	Key              string
	RawMsgStartIdx   int
	RawMsgEndIdx     int
	Message          SessionMessage
	RawBlockIndices  []int // 与 Message.Blocks 等长，记录每个显示块对应的原始块下标
	ProcessGroup     *ReaderProcessGroup
	ProcessItem      *ReaderProcessItem
	SearchMatchKind  ReaderSearchMatchKind
	AutoExpandBlocks map[int]bool
}

// ReaderTimelineOptions 描述对话详情时间线投影参数。
type ReaderTimelineOptions struct {
	Mode           ReaderViewMode
	ShowInjected   bool
	SearchQuery    string
	ExpandedGroups map[string]bool // 仅用于对话模式：键为 group.ID，命中时将该组过程块拍平为独立虚拟化行
}

// ReaderTimeline 保存投影后的可读行列表、搜索命中统计与原始消息索引映射。
type ReaderTimeline struct {
	Mode              ReaderViewMode
	Rows              []ReaderRow
	TotalPairedMsgs   int
	MatchedMsgs       int
	HiddenProcessHits int
	Query             string
}

// RowIndexForRawMessage 将原始 detail.Messages 下标映射到投影列表中最接近的可视行下标。
// 优先精确匹配消息行（确保 Turn 大纲锚点始终落在该条用户消息卡片上），再回退包含该下标的过程行。
func (t ReaderTimeline) RowIndexForRawMessage(rawIdx int) int {
	if len(t.Rows) == 0 || rawIdx < 0 {
		return 0
	}
	fallback, process := -1, -1
	for i, row := range t.Rows {
		if row.Kind == ReaderRowMessage && row.RawMsgStartIdx <= rawIdx && rawIdx <= row.RawMsgEndIdx {
			return i
		}
		if process < 0 && row.Kind == ReaderRowProcessBlock && row.RawMsgStartIdx == rawIdx {
			process = i
		}
		if fallback < 0 && row.RawMsgEndIdx >= rawIdx {
			fallback = i
		}
	}
	if process >= 0 {
		return process
	}
	if fallback >= 0 {
		return fallback
	}
	return len(t.Rows) - 1
}

type indexedSessionMsg struct {
	rawIdx      int
	msg         SessionMessage
	origBlkIdxs []int // 与 msg.Blocks 等长；nil 表示恒等映射 0..len-1
}

func (im indexedSessionMsg) origBlockIndex(bi int) int {
	if bi >= 0 && bi < len(im.origBlkIdxs) {
		return im.origBlkIdxs[bi]
	}
	return bi
}

type blockCoord struct {
	msgIdx int
	blkIdx int
}

// BuildReaderTimeline 将原始 SessionMessage 列表按阅读模式、工具配对与会话内搜索投影为可视时间线。
// 该函数绝不修改传入的 messages 底层切片或块内容。
func BuildReaderTimeline(messages []SessionMessage, opts ReaderTimelineOptions) ReaderTimeline {
	mode := NormalizeReaderViewMode(string(opts.Mode))
	query := strings.ToLower(strings.TrimSpace(opts.SearchQuery))

	paired := pairSessionToolResults(messages, opts.ShowInjected)
	timeline := ReaderTimeline{
		Mode:            mode,
		TotalPairedMsgs: len(paired),
		Query:           query,
	}
	if len(paired) == 0 {
		return timeline
	}

	if query != "" {
		buildSearchTimeline(&timeline, paired, mode, query)
		return timeline
	}

	if mode == ReaderViewFull {
		timeline.Rows = make([]ReaderRow, len(paired))
		for i, im := range paired {
			timeline.Rows[i] = ReaderRow{
				Kind:            ReaderRowMessage,
				Key:             fmt.Sprintf("full-%d", im.rawIdx),
				RawMsgStartIdx:  im.rawIdx,
				RawMsgEndIdx:    im.rawIdx,
				Message:         im.msg,
				RawBlockIndices: im.origBlkIdxs,
			}
		}
		return timeline
	}

	buildDialogueTimeline(&timeline, paired, opts.ExpandedGroups)
	return timeline
}

// pairSessionToolResults 按时间线因果顺序将 BlockToolResult 归并到最近一次前置的同 CallID BlockToolCall。
// 使用精确的 (msgIdx, blkIdx) 坐标作为归并键，避免不同轮次复用相同 CallID（如 read_file-0）时跨轮错配；
// 无法配对的孤立 BlockToolResult 原样保留，不丢失任何内容。
func pairSessionToolResults(messages []SessionMessage, showInjected bool) []indexedSessionMsg {
	visible := make([]indexedSessionMsg, 0, len(messages))
	for rawIdx, msg := range messages {
		if msg.Injected && !showInjected {
			continue
		}
		visible = append(visible, indexedSessionMsg{rawIdx: rawIdx, msg: msg})
	}
	if len(visible) == 0 {
		return nil
	}

	// 同轮分片和重复回执始终归属最近的调用，不能退回更早的同名调用。
	calls := make(map[string]blockCoord)
	matchedResults := make(map[blockCoord][]SessionBlock)
	absorbed := make(map[blockCoord]bool)
	msgTouched := make([]bool, len(visible))

	for i, im := range visible {
		if len(im.msg.Blocks) == 0 {
			if im.msg.Role == "user" && !im.msg.Injected && strings.TrimSpace(im.msg.PlainText) != "" {
				clear(calls)
			}
			continue
		}
		for bi, blk := range im.msg.Blocks {
			switch blk.Type {
			case BlockToolCall:
				if blk.CallID == "" {
					continue
				}
				calls[blk.CallID] = blockCoord{msgIdx: i, blkIdx: bi}
			case BlockToolResult:
				loc, ok := calls[blk.CallID]
				if blk.CallID == "" && bi > 0 {
					// 同条消息内连续生成的无 ID 调用与结果（如 Codex web_search_call）。
					prev := im.msg.Blocks[bi-1]
					if prev.Type == BlockToolCall && prev.CallID == "" {
						loc, ok = blockCoord{msgIdx: i, blkIdx: bi - 1}, true
					}
				}
				if !ok {
					continue
				}
				matchedResults[loc] = append(matchedResults[loc], blk)
				absorbed[blockCoord{msgIdx: i, blkIdx: bi}] = true
				msgTouched[i] = true
				msgTouched[loc.msgIdx] = true
			default:
				if im.msg.Role == "user" && !im.msg.Injected && isDialogueBlock(im.msg.Role, blk) {
					clear(calls)
				}
			}
		}
	}
	if len(matchedResults) == 0 {
		return visible
	}

	out := make([]indexedSessionMsg, 0, len(visible))
	for i, im := range visible {
		if !msgTouched[i] || len(im.msg.Blocks) == 0 {
			out = append(out, im)
			continue
		}
		nextBlocks := make([]SessionBlock, 0, len(im.msg.Blocks))
		origIdxs := make([]int, 0, len(im.msg.Blocks))
		for bi, blk := range im.msg.Blocks {
			coord := blockCoord{msgIdx: i, blkIdx: bi}
			if absorbed[coord] {
				continue
			}
			if blk.Type == BlockToolCall {
				if resList := matchedResults[coord]; len(resList) > 0 {
					blk = mergePairedToolResults(blk, resList)
				}
			}
			nextBlocks = append(nextBlocks, blk)
			origIdxs = append(origIdxs, bi)
		}
		if len(nextBlocks) == 0 {
			// 该消息原有的全部块都是已被归并的 tool_result，直接消融避免空卡片。
			continue
		}
		cp := im.msg
		cp.Blocks = nextBlocks
		out = append(out, indexedSessionMsg{
			rawIdx:      im.rawIdx,
			msg:         cp,
			origBlkIdxs: origIdxs,
		})
	}
	return out
}

func mergePairedToolResults(call SessionBlock, results []SessionBlock) SessionBlock {
	var outParts []string
	if existing := strings.TrimSpace(call.OutputPreview); existing != "" {
		outParts = append(outParts, call.OutputPreview)
	}
	status := call.Status
	durMs := call.DurationMs

	for _, res := range results {
		if txt := strings.TrimSpace(res.OutputPreview); txt != "" {
			if len(outParts) == 0 || strings.TrimSpace(outParts[len(outParts)-1]) != txt {
				outParts = append(outParts, res.OutputPreview)
			}
		}
		status = mergeToolStatus(status, res.Status)
		if durMs == 0 && res.DurationMs > 0 {
			durMs = res.DurationMs
		}
		if call.Diff == nil && res.Diff != nil {
			call.Diff = res.Diff
		}
	}

	call.OutputPreview = strings.Join(outParts, "\n")
	call.Status = status
	call.DurationMs = durMs
	return call
}

func mergeToolStatus(cur, next string) string {
	rank := func(s string) int {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "error":
			return 4
		case "interrupted":
			return 3
		case "ok":
			return 2
		case "":
			return 0
		default:
			return 1
		}
	}
	if rank(next) > rank(cur) {
		return next
	}
	return cur
}

func isDialogueBlock(role string, blk SessionBlock) bool {
	switch blk.Type {
	case BlockText:
		if role == "system" || role == "tool" {
			return false
		}
		return strings.TrimSpace(blk.Text) != ""
	case BlockEvent:
		if strings.TrimSpace(blk.Text) == "" {
			return false
		}
		// 用户主动输入的斜杠命令（如 Claude Code 的 /review）以及报错/中断事件均属对话主线。
		return role == "user" || blk.Status == "error" || blk.Status == "interrupted"
	default:
		return false
	}
}

func buildDialogueTimeline(timeline *ReaderTimeline, paired []indexedSessionMsg, expandedGroups map[string]bool) {
	rows := make([]ReaderRow, 0, len(paired))
	var (
		pendingItems   []ReaderProcessItem
		pendingStats   ProcessGroupStats
		pendingFiles   map[string]struct{}
		pendingStart   int
		pendingStartBI int
		pendingEnd     int
	)

	appendProcessItem := func(rawMsgIdx, rawBlkIdx int, role string, blk SessionBlock) {
		if len(pendingItems) == 0 {
			pendingStart = rawMsgIdx
			pendingStartBI = rawBlkIdx
			pendingFiles = make(map[string]struct{})
		}
		pendingEnd = rawMsgIdx
		pendingItems = append(pendingItems, ReaderProcessItem{
			RawMsgIdx:   rawMsgIdx,
			RawBlockIdx: rawBlkIdx,
			Role:        role,
			Block:       blk,
		})
		accumulateProcessStats(&pendingStats, pendingFiles, role, blk)
	}

	flushPending := func() {
		if len(pendingItems) == 0 {
			return
		}
		pendingStats.EditedFiles = len(pendingFiles)
		// 使用首个过程块的原始坐标作为稳定 ID，活跃会话尾部追加步骤时不改变 ID、不触发已展开胶囊收起。
		id := fmt.Sprintf("pg-%d-%d", pendingStart, pendingStartBI)
		expanded := expandedGroups != nil && expandedGroups[id]
		for i := range pendingItems {
			pendingItems[i].GroupID = id
			pendingItems[i].IsLast = i == len(pendingItems)-1
		}
		grp := &ReaderProcessGroup{
			ID:       id,
			Expanded: expanded,
			Stats:    pendingStats,
			Items:    pendingItems,
		}
		rows = append(rows, ReaderRow{
			Kind:           ReaderRowProcessGroup,
			Key:            id,
			RawMsgStartIdx: pendingStart,
			RawMsgEndIdx:   pendingEnd,
			ProcessGroup:   grp,
		})
		if expanded {
			for i := range grp.Items {
				item := &grp.Items[i]
				rows = append(rows, ReaderRow{
					Kind:           ReaderRowProcessBlock,
					Key:            fmt.Sprintf("pblk-%d-%d", item.RawMsgIdx, item.RawBlockIdx),
					RawMsgStartIdx: item.RawMsgIdx,
					RawMsgEndIdx:   item.RawMsgIdx,
					ProcessItem:    item,
				})
			}
		}
		pendingItems = nil
		pendingStats = ProcessGroupStats{}
		pendingFiles = nil
	}

	for _, im := range paired {
		msg := im.msg
		if len(msg.Blocks) == 0 {
			if strings.TrimSpace(msg.PlainText) == "" {
				continue
			}
			if msg.Role == "user" || msg.Role == "assistant" {
				flushPending()
				rows = append(rows, ReaderRow{
					Kind:           ReaderRowMessage,
					Key:            fmt.Sprintf("dlg-%d", im.rawIdx),
					RawMsgStartIdx: im.rawIdx,
					RawMsgEndIdx:   im.rawIdx,
					Message:        msg,
				})
			} else if msg.Role == "tool" {
				appendProcessItem(im.rawIdx, 0, msg.Role, SessionBlock{Type: BlockToolResult, OutputPreview: msg.PlainText})
			} else {
				appendProcessItem(im.rawIdx, 0, msg.Role, SessionBlock{Type: BlockEvent, Text: msg.PlainText})
			}
			continue
		}

		// 快速路径：整条消息全部属于对话或全部属于过程时，零切分处理。
		hasDlg, hasProc := false, false
		for _, blk := range msg.Blocks {
			if isDialogueBlock(msg.Role, blk) {
				hasDlg = true
			} else {
				hasProc = true
			}
			if hasDlg && hasProc {
				break
			}
		}
		if hasDlg && !hasProc {
			flushPending()
			rows = append(rows, ReaderRow{
				Kind:            ReaderRowMessage,
				Key:             fmt.Sprintf("dlg-%d", im.rawIdx),
				RawMsgStartIdx:  im.rawIdx,
				RawMsgEndIdx:    im.rawIdx,
				Message:         msg,
				RawBlockIndices: im.origBlkIdxs,
			})
			continue
		}
		if !hasDlg && hasProc {
			for bi, blk := range msg.Blocks {
				appendProcessItem(im.rawIdx, im.origBlockIndex(bi), msg.Role, blk)
			}
			continue
		}

		// 混合消息：按块顺序分成连续对话段与连续过程段，仅在最后一个对话段保留用量页脚。
		type seg struct {
			dialogue bool
			blocks   []SessionBlock
			origIdxs []int
		}
		var segs []seg
		lastDlgSegIdx := -1
		for bi, blk := range msg.Blocks {
			dlg := isDialogueBlock(msg.Role, blk)
			if len(segs) == 0 || segs[len(segs)-1].dialogue != dlg {
				segs = append(segs, seg{dialogue: dlg})
			}
			cur := &segs[len(segs)-1]
			cur.blocks = append(cur.blocks, blk)
			cur.origIdxs = append(cur.origIdxs, im.origBlockIndex(bi))
			if dlg {
				lastDlgSegIdx = len(segs) - 1
			}
		}
		dlgPart := 0
		for si, s := range segs {
			if !s.dialogue {
				for k, blk := range s.blocks {
					appendProcessItem(im.rawIdx, s.origIdxs[k], msg.Role, blk)
				}
				continue
			}
			flushPending()
			partMsg := msg
			partMsg.Blocks = s.blocks
			if si != lastDlgSegIdx {
				partMsg.Meta = nil
			}
			rows = append(rows, ReaderRow{
				Kind:            ReaderRowMessage,
				Key:             fmt.Sprintf("dlg-%d-%d", im.rawIdx, dlgPart),
				RawMsgStartIdx:  im.rawIdx,
				RawMsgEndIdx:    im.rawIdx,
				Message:         partMsg,
				RawBlockIndices: s.origIdxs,
			})
			dlgPart++
		}
	}
	flushPending()
	timeline.Rows = rows
}

func accumulateProcessStats(stats *ProcessGroupStats, files map[string]struct{}, role string, blk SessionBlock) {
	switch blk.Type {
	case BlockToolCall, BlockToolResult, BlockDiff:
		if blk.Type != BlockDiff {
			stats.ToolCalls++
		}
		switch blk.Status {
		case "error":
			stats.ErrorCount++
			return
		case "interrupted":
			stats.Interrupted = true
			return
		}
		// 工具输入只是计划，独立变更记录和成功回执才能证明改动已执行。
		if blk.Type == BlockToolResult || (blk.Type == BlockToolCall && blk.Status != "ok") {
			return
		}
		if blk.Diff != nil {
			stats.LinesAdded += blk.Diff.Added
			stats.LinesRemoved += blk.Diff.Removed
			for _, path := range blk.Diff.Paths() {
				files[normalizeDiffFileKey(path)] = struct{}{}
			}
		} else if (blk.ToolKind == ToolEdit || blk.ToolKind == ToolWrite) && blk.Title != "" && blk.Title != blk.ToolName {
			files[normalizeDiffFileKey(blk.Title)] = struct{}{}
		}
	case BlockThinking:
		stats.ThinkingBlocks++
	case BlockEvent:
		if strings.TrimSpace(blk.Text) != "" {
			stats.SystemEvents++
		}
	case BlockText:
		if strings.TrimSpace(blk.Text) == "" {
			return
		}
		if role == "tool" {
			stats.ToolCalls++
		} else {
			stats.SystemEvents++
		}
	}
}

func buildSearchTimeline(timeline *ReaderTimeline, paired []indexedSessionMsg, mode ReaderViewMode, lowerQuery string) {
	rows := make([]ReaderRow, 0, len(paired))
	for _, im := range paired {
		matchKind, matchedBlocks, expandableBlocks := matchSessionMessageDetailed(im.msg, lowerQuery)
		if matchKind == SearchMatchNone {
			continue
		}
		timeline.MatchedMsgs++

		msgToRender := im.msg
		rawBlkIdxs := im.origBlkIdxs
		autoExpand := expandableBlocks

		if mode == ReaderViewDialogue {
			if matchKind.HasProcessHit() {
				timeline.HiddenProcessHits++
			}
			if len(im.msg.Blocks) > 0 {
				// 对话模式下搜索：保留全部对话正文块 + 仅本次命中的过程块，并仅自动展开非遮蔽的命中过程块。
				filtered := make([]SessionBlock, 0, len(im.msg.Blocks))
				filteredOrig := make([]int, 0, len(im.msg.Blocks))
				nextExpand := make(map[int]bool, len(expandableBlocks))
				for bi, blk := range im.msg.Blocks {
					dlg := isDialogueBlock(im.msg.Role, blk)
					hitProc := !dlg && matchedBlocks[bi]
					if !dlg && !hitProc {
						continue
					}
					newIdx := len(filtered)
					filtered = append(filtered, blk)
					filteredOrig = append(filteredOrig, im.origBlockIndex(bi))
					if hitProc && expandableBlocks[bi] {
						nextExpand[newIdx] = true
					}
				}
				if len(filtered) > 0 {
					msgToRender.Blocks = filtered
					rawBlkIdxs = filteredOrig
					autoExpand = nextExpand
				}
			}
		}

		rows = append(rows, ReaderRow{
			Kind:             ReaderRowMessage,
			Key:              fmt.Sprintf("search-%d", im.rawIdx),
			RawMsgStartIdx:   im.rawIdx,
			RawMsgEndIdx:     im.rawIdx,
			Message:          msgToRender,
			RawBlockIndices:  rawBlkIdxs,
			SearchMatchKind:  matchKind,
			AutoExpandBlocks: autoExpand,
		})
	}
	timeline.Rows = rows
}

func matchSessionMessageDetailed(msg SessionMessage, lowerQuery string) (ReaderSearchMatchKind, map[int]bool, map[int]bool) {
	if lowerQuery == "" {
		return SearchMatchNone, nil, nil
	}
	var (
		kind       ReaderSearchMatchKind
		matched    map[int]bool
		expandable map[int]bool
	)
	markBlock := func(bi int, canExpand bool) {
		if matched == nil {
			matched = make(map[int]bool)
		}
		matched[bi] = true
		if canExpand {
			if expandable == nil {
				expandable = make(map[int]bool)
			}
			expandable[bi] = true
		}
	}

	contains := func(s string) bool {
		return s != "" && strings.Contains(strings.ToLower(s), lowerQuery)
	}

	for bi, blk := range msg.Blocks {
		switch blk.Type {
		case BlockText:
			if contains(blk.Text) {
				if isDialogueBlock(msg.Role, blk) {
					kind |= SearchMatchDialogue
				} else if msg.Role == "tool" {
					kind |= SearchMatchOutput
					markBlock(bi, false)
				} else {
					kind |= SearchMatchSystem
					markBlock(bi, false)
				}
			}
		case BlockThinking:
			// 已遮蔽思考块绝不检索或展开其受保护的 Text 载荷（仅当存在公开 Summary 时匹配摘要且不展开）。
			if blk.Redacted {
				if contains(blk.Summary) {
					kind |= SearchMatchThinking
					markBlock(bi, false)
				}
				continue
			}
			if contains(blk.Text) || contains(blk.Summary) {
				kind |= SearchMatchThinking
				markBlock(bi, true)
			}
		case BlockToolCall:
			toolHit := contains(blk.Title) || contains(blk.ToolName) || contains(blk.Detail) ||
				contains(blk.Server) || contains(blk.InputPreview) ||
				diffContainsQuery(blk.Diff, lowerQuery)
			outHit := contains(blk.OutputPreview)
			if toolHit {
				kind |= SearchMatchTool
				markBlock(bi, true)
			}
			if outHit {
				kind |= SearchMatchOutput
				markBlock(bi, true)
			}
		case BlockToolResult:
			if contains(blk.OutputPreview) || contains(blk.Title) || contains(blk.ToolName) {
				kind |= SearchMatchOutput
				markBlock(bi, true)
			}
		case BlockDiff:
			if diffContainsQuery(blk.Diff, lowerQuery) {
				kind |= SearchMatchTool
				markBlock(bi, true)
			}
		case BlockEvent:
			if contains(blk.Text) {
				if isDialogueBlock(msg.Role, blk) {
					kind |= SearchMatchDialogue
				} else {
					kind |= SearchMatchSystem
					markBlock(bi, false)
				}
			}
		default:
			if contains(blk.Text) {
				kind |= SearchMatchSystem
				markBlock(bi, false)
			}
		}
	}

	if len(msg.Blocks) == 0 && contains(msg.PlainText) {
		switch msg.Role {
		case "user", "assistant":
			kind |= SearchMatchDialogue
		case "tool":
			kind |= SearchMatchOutput
		default:
			kind |= SearchMatchSystem
		}
	}
	if msg.Meta != nil && contains(msg.Meta.Model) && kind == SearchMatchNone {
		hasDlg := len(msg.Blocks) == 0 && (msg.Role == "user" || msg.Role == "assistant")
		for _, blk := range msg.Blocks {
			if isDialogueBlock(msg.Role, blk) {
				hasDlg = true
				break
			}
		}
		if hasDlg {
			kind |= SearchMatchDialogue
		} else {
			kind |= SearchMatchSystem
		}
	}
	return kind, matched, expandable
}

func diffContainsQuery(diff *DiffSummary, lowerQuery string) bool {
	if diff == nil || lowerQuery == "" {
		return false
	}
	for _, f := range diff.Paths() {
		if f != "" && strings.Contains(strings.ToLower(f), lowerQuery) {
			return true
		}
	}
	return diff.Preview != "" && strings.Contains(strings.ToLower(diff.Preview), lowerQuery)
}
