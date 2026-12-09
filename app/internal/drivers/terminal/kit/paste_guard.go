package termkit

import (
	"strings"
	"unicode/utf8"

	"agent_deck/internal/kit/secguard"
)

const (
	// DefaultLargePasteThresholdRunes 是默认大文本粘贴告警阈值（5 KiB / 5120 字符），对齐 Windows Terminal。
	DefaultLargePasteThresholdRunes = 5120
	// DefaultPastePreviewMaxRunes 是粘贴确认弹窗预览文本的最大字符数上限。
	DefaultPastePreviewMaxRunes = 512
)

// PastePolicy 定义终端粘贴预处理与安全确认策略。
type PastePolicy struct {
	TrimPaste      bool
	MultiLineWarn  string // "automatic" | "always" | "never"
	LargePasteWarn bool
	LargeThreshold int
	StrictProdMode bool // 生产环境强防护：任何换行（含单行末尾换行）均强制确认
}

// DefaultPastePolicy 返回推荐默认粘贴安全策略。
func DefaultPastePolicy() PastePolicy {
	return PastePolicy{
		TrimPaste:      true,
		MultiLineWarn:  "automatic",
		LargePasteWarn: true,
		LargeThreshold: DefaultLargePasteThresholdRunes,
	}
}

// PasteDecision 描述一次粘贴经过清洗、修剪与风险评估后的完整决策结果。
type PasteDecision struct {
	Text                   string
	HasUnsafeControl       bool
	HasSuspiciousUnicode   bool
	SuspiciousUnicodeCount int
	RiskWarnings           []string
	IsMultiLine            bool
	IsLarge                bool
	NeedsConfirm           bool
	Reason                 string // "security" | "multiline" | "large" | "both" | ""
	Preview                string
	LineCount              int
	RuneCount              int
}

// SanitizePasteText 复用 FilterPasteText 剥离所有非 HT(0x09)/LF(0x0A)/CR(0x0D) 的 C0 (0x00..0x1F)
// 与 DEL/C1 (0x7F..0x9F) 控制字符，封堵 ESC[201~ Bracketed Paste 逃逸注入，并返回是否发生了剥离。
func SanitizePasteText(raw string) (cleaned string, stripped bool) {
	cleaned = FilterPasteText(raw)
	return cleaned, len(cleaned) != len(raw)
}

// TrimPasteText 严格对齐 Windows Terminal Utils::TrimPaste（src/types/utils.cpp）：
//   - 开启 Bracketed Paste 时原样保留，避免破坏编辑器/TUI 对多行与空白的语义；
//   - 非 Bracketed Paste 时仅按 ASCII 空白（\t \n \v \f \r 空格）判定，保留全角空格/NBSP 等 Unicode 空白：
//     全为 ASCII 空白返回空串；包含多行正文（首个 \n/\v/\f/\r 位于最后一个非空白字符之前）原样保留
//     全部前导/行内/尾部空格与换行；仅单行正文时裁去末尾 ASCII 空白与换行防止误触发回车执行。
func TrimPasteText(text string, bracketedPaste bool) string {
	if bracketedPaste || text == "" {
		return text
	}
	lastNonSpace := -1
	for i := len(text) - 1; i >= 0; i-- {
		if !isWindowsTerminalASCIIPasteSpace(text[i]) {
			lastNonSpace = i
			break
		}
	}
	if lastNonSpace < 0 {
		return ""
	}
	firstNewline := strings.IndexAny(text, "\n\v\f\r")
	if firstNewline >= 0 && firstNewline < lastNonSpace {
		return text
	}
	return text[:lastNonSpace+1]
}

func isWindowsTerminalASCIIPasteSpace(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	default:
		return false
	}
}

// SafePastePreview 按 UTF-8 rune 边界安全截断文本至 maxRunes 字符并在超出时附加 "\n…"。
func SafePastePreview(text string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = DefaultPastePreviewMaxRunes
	}
	count := 0
	for i := range text {
		if count == maxRunes {
			return text[:i] + "\n…"
		}
		count++
	}
	return text
}

// EvaluatePasteSafety 执行粘贴全流程评估：先剥离危险控制字符，检测隐形/双向控制 Unicode（Bidi Trojan）与高危命令启发式，
// 再按策略修剪尾部空白并生成确认决策。
func EvaluatePasteSafety(raw string, bracketedPaste bool, policy PastePolicy) PasteDecision {
	cleaned, stripped := SanitizePasteText(raw)
	rawHadNewline := containsAnyNewline(cleaned)
	suspUnicodeCnt := countSuspiciousUnicode(cleaned)
	riskWarnings := detectPasteRiskHeuristics(cleaned)

	text := cleaned
	if policy.TrimPaste && !policy.StrictProdMode {
		text = TrimPasteText(text, bracketedPaste)
	}

	threshold := policy.LargeThreshold
	if threshold <= 0 {
		threshold = DefaultLargePasteThresholdRunes
	}

	runeCount := utf8.RuneCountInString(text)
	lineCount, hasNewline := countPasteLines(text)
	isMultiLine := hasNewline || (policy.StrictProdMode && rawHadNewline)
	isLarge := runeCount >= threshold

	warnMultiLine := false
	if policy.StrictProdMode && isMultiLine {
		warnMultiLine = true
	} else {
		switch strings.ToLower(strings.TrimSpace(policy.MultiLineWarn)) {
		case "always":
			warnMultiLine = isMultiLine
		case "never":
			warnMultiLine = false
		default: // "automatic" 或空值默认
			warnMultiLine = isMultiLine && !bracketedPaste
		}
	}
	warnLarge := policy.LargePasteWarn && isLarge
	warnSecurity := suspUnicodeCnt > 0 || len(riskWarnings) > 0

	reason := ""
	switch {
	case warnSecurity:
		reason = "security"
	case warnMultiLine && warnLarge:
		reason = "both"
	case warnMultiLine:
		reason = "multiline"
	case warnLarge:
		reason = "large"
	}

	return PasteDecision{
		Text:                   text,
		HasUnsafeControl:       stripped,
		HasSuspiciousUnicode:   suspUnicodeCnt > 0,
		SuspiciousUnicodeCount: suspUnicodeCnt,
		RiskWarnings:           riskWarnings,
		IsMultiLine:            isMultiLine,
		IsLarge:                isLarge,
		NeedsConfirm:           warnSecurity || warnMultiLine || warnLarge,
		Reason:                 reason,
		Preview:                SafePastePreview(text, DefaultPastePreviewMaxRunes),
		LineCount:              lineCount,
		RuneCount:              runeCount,
	}
}

func containsAnyNewline(s string) bool {
	for _, r := range s {
		switch r {
		case '\n', '\r', '\u0085', '\u2028', '\u2029':
			return true
		}
	}
	return false
}

// countSuspiciousUnicode 统计剪贴板中的 Unicode Tags (U+E0000..U+E007F)、变体选择符补充区、
// Bidi 双向重排与隐形零宽控制字符，防范 Rules File Backdoor 与 Trojan Source 视觉欺骗。
func countSuspiciousUnicode(s string) int {
	return secguard.ScanInvisibleUnicode(s).TotalCount
}

// detectPasteRiskHeuristics 识别常见远程下载管道执行、编码混淆、LOLBin、未锁版本包执行、持久化篡改与高危破坏模式
func detectPasteRiskHeuristics(s string) []string {
	return secguard.DetectCommandRisks(s)
}

func countPasteLines(text string) (lineCount int, hasNewline bool) {
	if text == "" {
		return 0, false
	}
	breaks := 0
	endedWithBreak := false
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\r':
			breaks++
			hasNewline = true
			if i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
			endedWithBreak = (i == len(text)-1)
		case '\n':
			breaks++
			hasNewline = true
			endedWithBreak = (i == len(text)-1)
		default:
			endedWithBreak = false
		}
	}
	if endedWithBreak {
		return breaks, hasNewline
	}
	return breaks + 1, hasNewline
}
