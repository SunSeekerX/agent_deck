package termkit

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ChainActionKind 表示 wt.exe 风格串联复合命令行支持的子动作类型。
type ChainActionKind = string

const (
	ChainActionNewTab    ChainActionKind = "new-tab"
	ChainActionSplitPane ChainActionKind = "split-pane"
	ChainActionFocusTab  ChainActionKind = "focus-tab"
	ChainActionMoveFocus ChainActionKind = "move-focus"
	ChainActionSwapPane  ChainActionKind = "swap-pane"
	ChainActionMovePane  ChainActionKind = "move-pane"
	ChainActionQuake     ChainActionKind = "quake"
)

// ChainCommand 表示解析后的单条复合终端子命令。
type ChainCommand struct {
	Kind      string
	Profile   string
	Dir       string
	Title     string
	TabColor  string
	SplitDir  string  // "horizontal" | "vertical" | ""
	SplitSize float32 // 0.1..0.9（0 表示使用默认 0.5）
	TargetIdx int     // focus-tab / move-pane 目标标签页索引（未指定为 -1）
	FocusDir  string  // move-focus / swap-pane 方向或 focus-tab 的 next/previous
	Elevate   bool
	Duplicate bool
	Command   []string
}

// SplitTerminalChainString 将命令面板或命令行输入的原始字符串拆分为供 ParseTerminalChain 消费的参数切片：
//   - 支持双引号与单引号包裹含空格参数（保留 Windows 路径反斜杠）；
//   - 引号外未转义的 ';' 独立拆为分隔符 token ";"；
//   - '\;' 以及引号内部的 ';' 统一编码为 "\;"，供 ParseTerminalChain 还原为字面 ';' 而不触发拆分。
func SplitTerminalChainString(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	var cur strings.Builder
	hasToken := false
	inSingle := false
	inDouble := false

	flush := func() {
		if hasToken {
			out = append(out, cur.String())
			cur.Reset()
			hasToken = false
		}
	}

	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if inSingle {
			if ch == '\'' {
				inSingle = false
			} else if ch == '\\' && i+1 < len(raw) && raw[i+1] == ';' {
				cur.WriteString(`\;`)
				i++
			} else if ch == ';' {
				cur.WriteString(`\;`)
			} else {
				cur.WriteByte(ch)
			}
			continue
		}
		if inDouble {
			if ch == '"' {
				inDouble = false
			} else if ch == '\\' && i+1 < len(raw) {
				next := raw[i+1]
				switch {
				case next == '"':
					cur.WriteByte('"')
					i++
				case next == ';':
					cur.WriteString(`\;`)
					i++
				case next == '\\' && i+2 < len(raw) && raw[i+2] == '"':
					cur.WriteByte('\\')
					i++
				default:
					cur.WriteByte('\\')
				}
			} else if ch == ';' {
				cur.WriteString(`\;`)
			} else {
				cur.WriteByte(ch)
			}
			continue
		}

		switch ch {
		case ' ', '\t', '\r', '\n':
			flush()
		case '\'':
			inSingle = true
			hasToken = true
		case '"':
			inDouble = true
			hasToken = true
		case '\\':
			if i+1 < len(raw) {
				next := raw[i+1]
				if next == ';' {
					cur.WriteString(`\;`)
					hasToken = true
					i++
					continue
				}
				if next == '"' {
					cur.WriteByte('"')
					hasToken = true
					i++
					continue
				}
			}
			cur.WriteByte('\\')
			hasToken = true
		case ';':
			flush()
			out = append(out, ";")
		default:
			cur.WriteByte(ch)
			hasToken = true
		}
	}
	flush()
	return out
}

// ParseTerminalChain 按 wt.exe 复合命令行语法解析参数序列：
//   - 未转义 ';' 拆分多条子命令，'\;' 保留为字面 ';'；
//   - 支持 nt/new-tab、sp/split-pane、ft/focus-tab、mf/move-focus、swap-pane、mp/move-pane、quake；
//   - 无显式子命令时默认解析为 new-tab；
//   - 对非法参数、缺失参数值、越界分屏比例、冲突方向或无效颜色返回精准错误。
func ParseTerminalChain(args []string) ([]ChainCommand, error) {
	if len(args) == 0 {
		return nil, nil
	}
	segments := splitChainArgsBySemicolon(args)
	if len(segments) == 0 {
		return nil, fmt.Errorf("empty terminal command chain")
	}
	cmds := make([]ChainCommand, 0, len(segments))
	for idx, seg := range segments {
		cmd, err := parseSingleChainSegment(seg)
		if err != nil {
			return nil, fmt.Errorf("command #%d: %w", idx+1, err)
		}
		cmds = append(cmds, cmd)
	}
	return cmds, nil
}

// FormatChainSummary 生成紧凑可读的复合命令链摘要，供命令面板 ">" 模式实时预览校验。
func FormatChainSummary(cmds []ChainCommand) string {
	if len(cmds) == 0 {
		return ""
	}
	parts := make([]string, 0, len(cmds))
	for _, cmd := range cmds {
		parts = append(parts, formatSingleChainCommand(cmd))
	}
	return strings.Join(parts, " -> ")
}

func formatSingleChainCommand(cmd ChainCommand) string {
	var meta []string
	switch cmd.Kind {
	case ChainActionNewTab, ChainActionSplitPane:
		if cmd.Kind == ChainActionSplitPane {
			switch cmd.SplitDir {
			case "horizontal":
				meta = append(meta, "H")
			case "vertical":
				meta = append(meta, "V")
			}
			if cmd.SplitSize > 0 {
				meta = append(meta, fmt.Sprintf("%d%%", int(math.Round(float64(cmd.SplitSize)*100))))
			}
			if cmd.Duplicate {
				meta = append(meta, "dup")
			}
		}
		if cmd.Profile != "" {
			meta = append(meta, cmd.Profile)
		}
		if cmd.Dir != "" {
			meta = append(meta, "dir="+cmd.Dir)
		}
		if cmd.Title != "" {
			meta = append(meta, "title="+cmd.Title)
		}
		if cmd.TabColor != "" {
			meta = append(meta, "color="+cmd.TabColor)
		}
		if cmd.Elevate {
			meta = append(meta, "elevated")
		}
		if len(cmd.Command) > 0 {
			meta = append(meta, "cmd="+strings.Join(cmd.Command, " "))
		}
	case ChainActionFocusTab:
		if cmd.TargetIdx >= 0 {
			meta = append(meta, fmt.Sprintf("#%d", cmd.TargetIdx))
		} else if cmd.FocusDir != "" {
			meta = append(meta, cmd.FocusDir)
		}
	case ChainActionMoveFocus, ChainActionSwapPane:
		if cmd.FocusDir != "" {
			meta = append(meta, cmd.FocusDir)
		}
	case ChainActionMovePane:
		if cmd.TargetIdx >= 0 {
			meta = append(meta, fmt.Sprintf("#%d", cmd.TargetIdx))
		}
	case ChainActionQuake:
		if cmd.Profile != "" {
			meta = append(meta, cmd.Profile)
		}
		if cmd.Dir != "" {
			meta = append(meta, "dir="+cmd.Dir)
		}
		if cmd.Title != "" {
			meta = append(meta, "title="+cmd.Title)
		}
		if cmd.Elevate {
			meta = append(meta, "elevated")
		}
	}
	if len(meta) == 0 {
		return cmd.Kind
	}
	return fmt.Sprintf("%s(%s)", cmd.Kind, strings.Join(meta, ", "))
}

func splitChainArgsBySemicolon(args []string) [][]string {
	var segments [][]string
	var cur []string

	flushSeg := func() {
		if len(cur) > 0 {
			segments = append(segments, cur)
			cur = nil
		}
	}

	for _, arg := range args {
		if arg == ";" {
			flushSeg()
			continue
		}
		var piece strings.Builder
		hadSplit := false
		for i := 0; i < len(arg); i++ {
			if arg[i] == '\\' && i+1 < len(arg) && arg[i+1] == ';' {
				piece.WriteByte(';')
				i++
				continue
			}
			if arg[i] == ';' {
				hadSplit = true
				if piece.Len() > 0 {
					cur = append(cur, piece.String())
					piece.Reset()
				}
				flushSeg()
				continue
			}
			piece.WriteByte(arg[i])
		}
		if piece.Len() > 0 || !hadSplit {
			cur = append(cur, piece.String())
		}
	}
	flushSeg()
	return segments
}

func parseSingleChainSegment(seg []string) (ChainCommand, error) {
	if len(seg) == 0 {
		return ChainCommand{}, fmt.Errorf("empty subcommand")
	}
	kind := ChainActionNewTab
	rest := seg

	switch strings.ToLower(seg[0]) {
	case "nt", "new-tab":
		kind = ChainActionNewTab
		rest = seg[1:]
	case "sp", "split-pane":
		kind = ChainActionSplitPane
		rest = seg[1:]
	case "ft", "focus-tab":
		kind = ChainActionFocusTab
		rest = seg[1:]
	case "mf", "move-focus":
		kind = ChainActionMoveFocus
		rest = seg[1:]
	case "swap-pane":
		kind = ChainActionSwapPane
		rest = seg[1:]
	case "mp", "move-pane":
		kind = ChainActionMovePane
		rest = seg[1:]
	case "quake":
		kind = ChainActionQuake
		rest = seg[1:]
	}

	cmd := ChainCommand{
		Kind:      kind,
		TargetIdx: -1,
	}

	switch kind {
	case ChainActionNewTab:
		if err := parseLaunchChainFlags(&cmd, rest, false); err != nil {
			return ChainCommand{}, err
		}
	case ChainActionSplitPane:
		if err := parseLaunchChainFlags(&cmd, rest, true); err != nil {
			return ChainCommand{}, err
		}
	case ChainActionFocusTab:
		if err := parseFocusTabFlags(&cmd, rest); err != nil {
			return ChainCommand{}, err
		}
	case ChainActionMoveFocus, ChainActionSwapPane:
		if err := parseDirectionCommandFlags(&cmd, rest); err != nil {
			return ChainCommand{}, err
		}
	case ChainActionMovePane:
		if err := parseMovePaneFlags(&cmd, rest); err != nil {
			return ChainCommand{}, err
		}
	case ChainActionQuake:
		if err := parseQuakeFlags(&cmd, rest); err != nil {
			return ChainCommand{}, err
		}
	}
	return cmd, nil
}

func splitLongFlagInlineValue(tok string) (flagKey string, inlineVal string, hasInline bool) {
	if strings.HasPrefix(tok, "--") {
		if eq := strings.IndexByte(tok, '='); eq > 2 {
			return strings.ToLower(tok[:eq]), tok[eq+1:], true
		}
		return strings.ToLower(tok), "", false
	}
	return tok, "", false
}

func parseLaunchChainFlags(cmd *ChainCommand, args []string, allowSplit bool) error {
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			if i+1 < len(args) {
				cmd.Command = append(cmd.Command, args[i+1:]...)
			}
			return nil
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			cmd.Command = append(cmd.Command, args[i:]...)
			return nil
		}

		flagKey, inlineVal, hasInline := splitLongFlagInlineValue(tok)
		takeValue := func() (string, error) {
			if hasInline {
				return inlineVal, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("flag %q requires a value", tok)
			}
			i++
			return args[i], nil
		}

		switch flagKey {
		case "-p", "--profile":
			val, err := takeValue()
			if err != nil {
				return err
			}
			cmd.Profile = val
		case "-d", "--startingdirectory", "--starting-directory", "--dir":
			val, err := takeValue()
			if err != nil {
				return err
			}
			cmd.Dir = val
		case "--title":
			val, err := takeValue()
			if err != nil {
				return err
			}
			cmd.Title = val
		case "--tabcolor", "--tab-color":
			val, err := takeValue()
			if err != nil {
				return err
			}
			if strings.TrimSpace(val) == "" {
				cmd.TabColor = ""
			} else {
				norm, ok := NormalizeHexColor(val)
				if !ok {
					return fmt.Errorf("invalid --tabColor %q: expected hex color such as #RRGGBB", val)
				}
				cmd.TabColor = norm
			}
		case "--elevate":
			if hasInline {
				b, err := strconv.ParseBool(inlineVal)
				if err != nil {
					return fmt.Errorf("invalid boolean value %q for --elevate", inlineVal)
				}
				cmd.Elevate = b
			} else {
				cmd.Elevate = true
			}
		case "-H", "--horizontal":
			if !allowSplit {
				return fmt.Errorf("unknown flag %q for %s", tok, cmd.Kind)
			}
			if hasInline {
				return fmt.Errorf("flag %q does not accept an inline value", tok)
			}
			if cmd.SplitDir == "vertical" {
				return fmt.Errorf("conflicting split directions: cannot specify both horizontal and vertical")
			}
			cmd.SplitDir = "horizontal"
		case "-V", "--vertical":
			if !allowSplit {
				return fmt.Errorf("unknown flag %q for %s", tok, cmd.Kind)
			}
			if hasInline {
				return fmt.Errorf("flag %q does not accept an inline value", tok)
			}
			if cmd.SplitDir == "horizontal" {
				return fmt.Errorf("conflicting split directions: cannot specify both horizontal and vertical")
			}
			cmd.SplitDir = "vertical"
		case "-s", "--size":
			if !allowSplit {
				return fmt.Errorf("unknown flag %q for %s", tok, cmd.Kind)
			}
			val, err := takeValue()
			if err != nil {
				return err
			}
			f, perr := strconv.ParseFloat(val, 32)
			if perr != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0.1 || f > 0.9 {
				return fmt.Errorf("invalid split size %q: must be between 0.1 and 0.9", val)
			}
			cmd.SplitSize = float32(f)
		case "-D", "--duplicate":
			if !allowSplit {
				return fmt.Errorf("unknown flag %q for %s", tok, cmd.Kind)
			}
			if hasInline {
				b, err := strconv.ParseBool(inlineVal)
				if err != nil {
					return fmt.Errorf("invalid boolean value %q for --duplicate", inlineVal)
				}
				cmd.Duplicate = b
			} else {
				cmd.Duplicate = true
			}
		default:
			return fmt.Errorf("unknown flag %q for %s", tok, cmd.Kind)
		}
	}
	return nil
}

func parseFocusTabFlags(cmd *ChainCommand, args []string) error {
	for i := 0; i < len(args); i++ {
		tok := args[i]
		flagKey, inlineVal, hasInline := splitLongFlagInlineValue(tok)
		switch flagKey {
		case "-t", "--target":
			var val string
			if hasInline {
				val = inlineVal
			} else {
				if i+1 >= len(args) {
					return fmt.Errorf("flag %q requires a tab index", tok)
				}
				i++
				val = args[i]
			}
			idx, err := parseNonNegativeTabIndex(val)
			if err != nil {
				return err
			}
			if cmd.FocusDir != "" {
				return fmt.Errorf("focus-tab cannot combine -t with --%s", cmd.FocusDir)
			}
			cmd.TargetIdx = idx
		case "-n", "--next":
			if hasInline {
				return fmt.Errorf("flag %q does not accept a value", tok)
			}
			if cmd.TargetIdx >= 0 || cmd.FocusDir == "previous" {
				return fmt.Errorf("conflicting focus-tab target flags")
			}
			cmd.FocusDir = "next"
		case "-p", "--previous":
			if hasInline {
				return fmt.Errorf("flag %q does not accept a value", tok)
			}
			if cmd.TargetIdx >= 0 || cmd.FocusDir == "next" {
				return fmt.Errorf("conflicting focus-tab target flags")
			}
			cmd.FocusDir = "previous"
		default:
			if !strings.HasPrefix(tok, "-") && cmd.TargetIdx < 0 && cmd.FocusDir == "" {
				idx, err := parseNonNegativeTabIndex(tok)
				if err != nil {
					return err
				}
				cmd.TargetIdx = idx
				continue
			}
			return fmt.Errorf("unknown argument %q for focus-tab", tok)
		}
	}
	if cmd.TargetIdx < 0 && cmd.FocusDir == "" {
		return fmt.Errorf("focus-tab requires -t <index>, --next, or --previous")
	}
	return nil
}

func parseDirectionCommandFlags(cmd *ChainCommand, args []string) error {
	for i := 0; i < len(args); i++ {
		tok := args[i]
		flagKey, inlineVal, hasInline := splitLongFlagInlineValue(tok)
		var dirVal string
		switch flagKey {
		case "-d", "--direction":
			if hasInline {
				dirVal = inlineVal
			} else {
				if i+1 >= len(args) {
					return fmt.Errorf("flag %q requires a direction", tok)
				}
				i++
				dirVal = args[i]
			}
		default:
			if strings.HasPrefix(tok, "-") {
				return fmt.Errorf("unknown flag %q for %s", tok, cmd.Kind)
			}
			dirVal = tok
		}
		if cmd.FocusDir != "" {
			return fmt.Errorf("unexpected extra argument %q for %s", tok, cmd.Kind)
		}
		norm := strings.ToLower(strings.TrimSpace(dirVal))
		switch norm {
		case "left", "right", "up", "down", "first", "previous":
			cmd.FocusDir = norm
		default:
			return fmt.Errorf("invalid direction %q for %s: expected left|right|up|down|first|previous", dirVal, cmd.Kind)
		}
	}
	if cmd.FocusDir == "" {
		return fmt.Errorf("%s requires a direction (left|right|up|down|first|previous)", cmd.Kind)
	}
	return nil
}

func parseMovePaneFlags(cmd *ChainCommand, args []string) error {
	for i := 0; i < len(args); i++ {
		tok := args[i]
		flagKey, inlineVal, hasInline := splitLongFlagInlineValue(tok)
		switch flagKey {
		case "-t", "--target":
			var val string
			if hasInline {
				val = inlineVal
			} else {
				if i+1 >= len(args) {
					return fmt.Errorf("flag %q requires a tab index", tok)
				}
				i++
				val = args[i]
			}
			idx, err := parseNonNegativeTabIndex(val)
			if err != nil {
				return err
			}
			cmd.TargetIdx = idx
		default:
			if !strings.HasPrefix(tok, "-") && cmd.TargetIdx < 0 {
				idx, err := parseNonNegativeTabIndex(tok)
				if err != nil {
					return err
				}
				cmd.TargetIdx = idx
				continue
			}
			return fmt.Errorf("unknown argument %q for move-pane", tok)
		}
	}
	if cmd.TargetIdx < 0 {
		return fmt.Errorf("move-pane requires -t <index>")
	}
	return nil
}

func parseQuakeFlags(cmd *ChainCommand, args []string) error {
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !strings.HasPrefix(tok, "-") {
			return fmt.Errorf("unexpected argument %q for quake", tok)
		}
		flagKey, inlineVal, hasInline := splitLongFlagInlineValue(tok)
		takeValue := func() (string, error) {
			if hasInline {
				return inlineVal, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("flag %q requires a value", tok)
			}
			i++
			return args[i], nil
		}
		switch flagKey {
		case "-p", "--profile":
			val, err := takeValue()
			if err != nil {
				return err
			}
			cmd.Profile = val
		case "-d", "--startingdirectory", "--starting-directory", "--dir":
			val, err := takeValue()
			if err != nil {
				return err
			}
			cmd.Dir = val
		case "--title":
			val, err := takeValue()
			if err != nil {
				return err
			}
			cmd.Title = val
		case "--elevate":
			if hasInline {
				b, err := strconv.ParseBool(inlineVal)
				if err != nil {
					return fmt.Errorf("invalid boolean value %q for --elevate", inlineVal)
				}
				cmd.Elevate = b
			} else {
				cmd.Elevate = true
			}
		default:
			return fmt.Errorf("unknown flag %q for quake", tok)
		}
	}
	return nil
}

func parseNonNegativeTabIndex(raw string) (int, error) {
	idx, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || idx < 0 {
		return -1, fmt.Errorf("invalid tab index %q: expected non-negative integer", raw)
	}
	return idx, nil
}
