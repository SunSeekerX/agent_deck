package i18n

import (
	"strings"
)

// LocalizedError 表示支持按当前活跃语言实时渲染的业务错误，同时完整保留底层 Cause 供 errors.Is/As 链式判断
type LocalizedError struct {
	Code     string
	Args     Args
	Fallback string
	Cause    error
}

// NewError 构造结构化本地化错误
func NewError(code, fallback string, args Args, cause error) error {
	return &LocalizedError{
		Code:     code,
		Args:     args,
		Fallback: fallback,
		Cause:    cause,
	}
}

// Error 按当前全局活跃语言返回可读错误文案
func (e *LocalizedError) Error() string {
	return e.Format(Current())
}

// Unwrap 暴露底层原始错误以兼容标准 errors.Is / errors.As
func (e *LocalizedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Format 按指定语言渲染错误文案
func (e *LocalizedError) Format(b *Bundle) string {
	if e == nil {
		return ""
	}
	if b == nil {
		b = Current()
	}
	msg := b.Lookupf(e.Code, e.Fallback, e.Args)
	if msg == "" {
		msg = e.Code
	}
	if e.Cause != nil {
		causeText := FormatErrorFor(b, e.Cause)
		if causeText != "" && !strings.Contains(msg, causeText) {
			return msg + ": " + causeText
		}
	}
	return msg
}

// FormatError 按当前全局活跃语言渲染任意错误（自动识别嵌套 LocalizedError）
func FormatError(err error) string {
	return FormatErrorFor(Current(), err)
}

// replaceLocalizedChild 在 raw 错误文本中查找 child 在当前或任意历史语言下的渲染片段，替换为目标语言 b 的渲染结果
func replaceLocalizedChild(raw string, child error, b *Bundle) (string, bool) {
	if child == nil {
		return raw, false
	}
	locChild := FormatErrorFor(b, child)
	if locChild == "" {
		return raw, false
	}
	if cur := child.Error(); cur != "" {
		if raw == cur {
			return locChild, true
		}
		if strings.HasSuffix(raw, cur) {
			return raw[:len(raw)-len(cur)] + locChild, true
		}
		if strings.Contains(raw, cur) {
			return strings.Replace(raw, cur, locChild, 1), true
		}
	}
	// fmt.Errorf("%w", err) 在构造时即冻结当时语言的 child.Error()；
	// 仅遍历本次进程实际加载过的语种包匹配该冻结片段并替换为目标语种文案，避免误触发加载全部 16 份未使用的语言目录。
	loaded := loadedBundlesSnapshot()
	if len(loaded) == 0 {
		return raw, false
	}
	cands := make([]string, len(loaded))
	for i, candBundle := range loaded {
		cand := FormatErrorFor(candBundle, child)
		cands[i] = cand
		if cand == "" {
			continue
		}
		if raw == cand {
			return locChild, true
		}
		if strings.HasSuffix(raw, cand) {
			return raw[:len(raw)-len(cand)] + locChild, true
		}
	}
	for _, cand := range cands {
		if cand != "" && strings.Contains(raw, cand) {
			return strings.Replace(raw, cand, locChild, 1), true
		}
	}
	return raw, false
}

// FormatErrorFor 按指定语言渲染任意错误；完整保留 errors.Join 多错误与 fmt.Errorf(%w) 外层上下文，不吞掉并行失败项，并支持跨语言切换重译已包装错误
func FormatErrorFor(b *Bundle, err error) string {
	if err == nil {
		return ""
	}
	if b == nil {
		b = Current()
	}
	if le, ok := err.(*LocalizedError); ok {
		return le.Format(b)
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		children := multi.Unwrap()
		if len(children) > 0 {
			rawParts := make([]string, 0, len(children))
			locParts := make([]string, 0, len(children))
			for _, child := range children {
				if child == nil || child == err {
					continue
				}
				rawParts = append(rawParts, child.Error())
				if s := FormatErrorFor(b, child); s != "" {
					locParts = append(locParts, s)
				}
			}
			raw := err.Error()
			// 标准 errors.Join 直接以换行拼接各子错误；直接按目标语言逐项渲染并保留全部子错误
			if raw == strings.Join(rawParts, "\n") {
				return strings.Join(locParts, "\n")
			}
			// fmt.Errorf("...: %w; %w", e1, e2) 场景保留外层文案并逐个替换已本地化的子错误（兼容构造后切换语言）
			out := raw
			for _, child := range children {
				if child == nil || child == err {
					continue
				}
				out, _ = replaceLocalizedChild(out, child, b)
			}
			return out
		}
	}
	if single, ok := err.(interface{ Unwrap() error }); ok {
		if inner := single.Unwrap(); inner != nil && inner != err {
			raw := err.Error()
			if replaced, ok := replaceLocalizedChild(raw, inner, b); ok {
				return replaced
			}
			return raw
		}
	}
	return err.Error()
}
