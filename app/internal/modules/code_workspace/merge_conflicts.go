package codews

import "strings"

// MergeConflictChoice 定义合并冲突块的解决策略。
type MergeConflictChoice uint8

const (
	MergeAcceptCurrent MergeConflictChoice = iota
	MergeAcceptIncoming
	MergeAcceptBoth
	MergeAcceptBothReverse
)

// MergeConflict 描述源码中一个标准的 2-way 或 diff3 3-way Git 合并冲突块。
// 所有行号均为 0-based（直接对应 MyGo editor.Block / LineBackground）。
type MergeConflict struct {
	StartLine     int // <<<<<<< 所在行（0-based）
	BaseLine      int // ||||||| 所在行（diff3 时 >= 0，否则 -1）
	SepLine       int // ======= 所在行（0-based）
	EndLine       int // >>>>>>> 所在行（0-based）
	StartByte     int // 整个冲突块在原文本中的起始字节偏移
	EndByte       int // 整个冲突块在原文本中的结束字节偏移（含末尾换行）
	CurrentLabel  string
	IncomingLabel string
	CurrentText   string
	BaseText      string
	IncomingText  string
}

type conflictLineSpan struct {
	text  string // 去除行尾 \r\n 的纯行内容
	start int    // 在原文中的起始字节偏移
	end   int    // 在原文中的结束字节偏移（含 \n）
}

func splitLinesWithOffsets(content string) []conflictLineSpan {
	if content == "" {
		return nil
	}
	var out []conflictLineSpan
	start := 0
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			raw := content[start:i]
			raw = strings.TrimSuffix(raw, "\r")
			out = append(out, conflictLineSpan{text: raw, start: start, end: i + 1})
			start = i + 1
		}
	}
	if start < len(content) {
		raw := strings.TrimSuffix(content[start:], "\r")
		out = append(out, conflictLineSpan{text: raw, start: start, end: len(content)})
	}
	return out
}

// ParseMergeConflicts 解析源码中的全部 Git 合并冲突块（兼容标准 2-way 与 diff3 3-way 标记）。
func ParseMergeConflicts(content string) []MergeConflict {
	if !strings.Contains(content, "<<<<<<<") || !strings.Contains(content, ">>>>>>>") {
		return nil
	}
	lines := splitLinesWithOffsets(content)
	var out []MergeConflict
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i].text, "<<<<<<<") {
			continue
		}
		startLine := i
		curLabel := strings.TrimSpace(strings.TrimPrefix(lines[i].text, "<<<<<<<"))
		baseLine := -1
		sepLine := -1
		endLine := -1

		for j := i + 1; j < len(lines); j++ {
			t := lines[j].text
			if strings.HasPrefix(t, "<<<<<<<") {
				// 遇到新的起始标记说明前一个未闭合，重启搜索
				startLine = j
				curLabel = strings.TrimSpace(strings.TrimPrefix(t, "<<<<<<<"))
				baseLine, sepLine = -1, -1
				continue
			}
			if strings.HasPrefix(t, "|||||||") && sepLine < 0 && baseLine < 0 {
				baseLine = j
				continue
			}
			if t == "=======" && sepLine < 0 {
				sepLine = j
				continue
			}
			if strings.HasPrefix(t, ">>>>>>>") && sepLine >= 0 {
				endLine = j
				break
			}
		}
		if sepLine < 0 || endLine < 0 {
			continue
		}

		curEndLine := sepLine
		if baseLine >= 0 {
			curEndLine = baseLine
		}
		curText := sliceLinesContent(content, lines, startLine+1, curEndLine)
		baseText := ""
		if baseLine >= 0 {
			baseText = sliceLinesContent(content, lines, baseLine+1, sepLine)
		}
		incText := sliceLinesContent(content, lines, sepLine+1, endLine)
		incLabel := strings.TrimSpace(strings.TrimPrefix(lines[endLine].text, ">>>>>>>"))

		out = append(out, MergeConflict{
			StartLine:     startLine,
			BaseLine:      baseLine,
			SepLine:       sepLine,
			EndLine:       endLine,
			StartByte:     lines[startLine].start,
			EndByte:       lines[endLine].end,
			CurrentLabel:  curLabel,
			IncomingLabel: incLabel,
			CurrentText:   curText,
			BaseText:      baseText,
			IncomingText:  incText,
		})
		i = endLine
	}
	return out
}

func sliceLinesContent(content string, lines []conflictLineSpan, fromLine, toLine int) string {
	if fromLine >= toLine || fromLine < 0 || toLine > len(lines) {
		return ""
	}
	return content[lines[fromLine].start:lines[toLine-1].end]
}

// ReplacementForMergeConflict 返回指定解决策略替换整个冲突块后的文本。
func ReplacementForMergeConflict(c MergeConflict, choice MergeConflictChoice) string {
	switch choice {
	case MergeAcceptIncoming:
		return c.IncomingText
	case MergeAcceptBoth:
		return c.CurrentText + c.IncomingText
	case MergeAcceptBothReverse:
		return c.IncomingText + c.CurrentText
	default:
		return c.CurrentText
	}
}

// ResolveMergeConflict 按 choice 替换 content 中的单个合并冲突块。
func ResolveMergeConflict(content string, c MergeConflict, choice MergeConflictChoice) string {
	if c.StartByte < 0 || c.EndByte > len(content) || c.StartByte > c.EndByte {
		return content
	}
	rep := ReplacementForMergeConflict(c, choice)
	return content[:c.StartByte] + rep + content[c.EndByte:]
}

// ResolveAllMergeConflicts 批量解决源码中的全部合并冲突块。
func ResolveAllMergeConflicts(content string, choice MergeConflictChoice) string {
	conflicts := ParseMergeConflicts(content)
	if len(conflicts) == 0 {
		return content
	}
	var b strings.Builder
	prev := 0
	for _, c := range conflicts {
		if c.StartByte < prev || c.EndByte > len(content) {
			continue
		}
		b.WriteString(content[prev:c.StartByte])
		b.WriteString(ReplacementForMergeConflict(c, choice))
		prev = c.EndByte
	}
	b.WriteString(content[prev:])
	return b.String()
}
