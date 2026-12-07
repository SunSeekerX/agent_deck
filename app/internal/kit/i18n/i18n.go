package i18n

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mygoi18n "github.com/egoist/mygo/i18n"
)

//go:embed catalogs/*.json
var catalogFS embed.FS

//go:embed mygo_overrides/*.json
var mygoOverridesFS embed.FS

// Args 承载命名占位符参数（例如 i18n.Args{"count": 3, "name": "Claude"}）
type Args map[string]any

// Bundle 表示某一种语言完整解析后的只读不可变词条快照，支持无锁并发读取
type Bundle struct {
	locale       string
	info         LocaleInfo
	messages     map[string]string
	fallbackTags []string
}

type localeSlot struct {
	tag    string
	loaded atomic.Pointer[Bundle]
	once   sync.Once
}

func (s *localeSlot) load() *Bundle {
	if b := s.loaded.Load(); b != nil {
		return b
	}
	s.once.Do(func() {
		b, err := loadLocaleBundle(s.tag)
		if err != nil {
			panic("i18n: load embedded catalog " + s.tag + ": " + err.Error())
		}
		s.loaded.Store(b)
		recordLoadedBundle(b)
	})
	return s.loaded.Load()
}

var (
	localeSlots       map[string]*localeSlot
	activeBundle      atomic.Pointer[Bundle]
	pseudoMode        atomic.Bool
	mygoOverridesOnce sync.Once
	loadedBundlesMu   sync.Mutex
	loadedBundles     atomic.Pointer[[]*Bundle]
)

func init() {
	localeSlots = make(map[string]*localeSlot, len(SupportedLocales))
	for _, info := range SupportedLocales {
		localeSlots[info.Tag] = &localeSlot{tag: info.Tag}
	}
}

func recordLoadedBundle(b *Bundle) {
	if b == nil {
		return
	}
	loadedBundlesMu.Lock()
	defer loadedBundlesMu.Unlock()
	var prev []*Bundle
	if p := loadedBundles.Load(); p != nil {
		prev = *p
	}
	for _, existing := range prev {
		if existing.locale == b.locale {
			return
		}
	}
	next := make([]*Bundle, len(prev)+1)
	copy(next, prev)
	next[len(prev)] = b
	loadedBundles.Store(&next)
}

func loadedBundlesSnapshot() []*Bundle {
	if p := loadedBundles.Load(); p != nil {
		return *p
	}
	return nil
}

func loadLocaleBundle(tag string) (*Bundle, error) {
	p := path.Join("catalogs", tag+".json")
	data, err := catalogFS.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	msgs, err := parseFlatJSONCatalog(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", p, err)
	}
	chain := FallbackChain(tag)
	var fbTags []string
	if len(chain) > 1 {
		fbTags = chain[1:]
	}
	info, ok := localeInfoByTag[tag]
	if !ok {
		info = localeInfoByTag["en"]
	}
	return &Bundle{
		locale:       tag,
		info:         info,
		messages:     msgs,
		fallbackTags: fbTags,
	}, nil
}

// LoadMyGoOverridesCatalog 加载并解析嵌入的 MyGo 内置控件多语言覆写目录（供初始化与测试守卫共用）
func LoadMyGoOverridesCatalog() (*mygoi18n.Catalog, error) {
	sub, err := fs.Sub(mygoOverridesFS, "mygo_overrides")
	if err != nil {
		return nil, err
	}
	return mygoi18n.NewCatalog(sub, "en")
}

func ensureMyGoControlOverrides() {
	mygoOverridesOnce.Do(registerMyGoControlOverrides)
}

func registerMyGoControlOverrides() {
	cat, err := LoadMyGoOverridesCatalog()
	if err != nil || cat == nil {
		return
	}
	mygoi18n.Register(cat)
}

// SetActive 原子切换当前全局活跃语言，返回规范化后的语言标签
func SetActive(tag string) string {
	ensureMyGoControlOverrides()
	norm := NormalizeLocale(tag)
	if norm == "" {
		norm = "en"
	}
	b := BundleFor(norm)
	activeBundle.Store(b)
	return b.locale
}

// Active 返回当前全局活跃语言的 BCP 47 标签
func Active() string {
	if b := activeBundle.Load(); b != nil {
		return b.locale
	}
	return "zh-Hans"
}

// Current 返回当前全局活跃词条包
func Current() *Bundle {
	if b := activeBundle.Load(); b != nil {
		return b
	}
	b := BundleFor("zh-Hans")
	if activeBundle.CompareAndSwap(nil, b) {
		return b
	}
	return activeBundle.Load()
}

// BundleFor 返回指定语言的词条包（按需惰性解析并缓存，不修改全局状态，适合并行单测与导出功能）
func BundleFor(tag string) *Bundle {
	norm := NormalizeLocale(tag)
	if slot, ok := localeSlots[norm]; ok {
		return slot.load()
	}
	if slot, ok := localeSlots["en"]; ok {
		return slot.load()
	}
	return localeSlots["zh-Hans"].load()
}

// SetPseudo 开启或关闭伪本地化压测模式（用于离屏布局溢出验收）
func SetPseudo(enabled bool) {
	pseudoMode.Store(enabled)
}

// Locale 返回该词条包的 BCP 47 标签
func (b *Bundle) Locale() string {
	if b == nil {
		return "en"
	}
	return b.locale
}

// Info 返回该词条包对应的语言元数据（O(1) 零分配）
func (b *Bundle) Info() LocaleInfo {
	if b == nil {
		return localeInfoByTag["en"]
	}
	return b.info
}

func (b *Bundle) rawExact(key string) (string, bool) {
	if v, ok := b.messages[key]; ok {
		return v, true
	}
	for _, fbTag := range b.fallbackTags {
		if slot, ok := localeSlots[fbTag]; ok {
			if fb := slot.load(); fb != nil {
				if v, ok := fb.messages[key]; ok {
					return v, true
				}
			}
		}
	}
	return "", false
}

// Raw 按回退链查找原始模板，返回模板与是否命中；对含连字符的动态 ID 自动兜底转换为下划线
func (b *Bundle) Raw(key string) (string, bool) {
	if b == nil {
		return "", false
	}
	if v, ok := b.rawExact(key); ok {
		return v, true
	}
	if strings.ContainsRune(key, '-') {
		return b.rawExact(strings.ReplaceAll(key, "-", "_"))
	}
	return "", false
}

// T 返回静态本地化文案；未命中时返回 key 便于排查
func (b *Bundle) T(key string) string {
	v, ok := b.Raw(key)
	if !ok {
		return key
	}
	if pseudoMode.Load() {
		return pseudoTransform(v)
	}
	return v
}

// Lookup 按 key 查询本地化文案，未命中时返回 fallback（适用于领域实体按稳定 ID 覆盖）
func (b *Bundle) Lookup(key, fallback string) string {
	if v, ok := b.Raw(key); ok && v != "" {
		if pseudoMode.Load() {
			return pseudoTransform(v)
		}
		return v
	}
	return fallback
}

// Tf 使用命名占位符 {name} 格式化本地化文案
func (b *Bundle) Tf(key string, args Args) string {
	v, ok := b.Raw(key)
	if !ok {
		return key
	}
	out := interpolate(v, args)
	if pseudoMode.Load() {
		return pseudoTransform(out)
	}
	return out
}

// Lookupf 按 key 查询模板并插值，未命中时对 fallback 插值
func (b *Bundle) Lookupf(key, fallback string, args Args) string {
	tmpl, ok := b.Raw(key)
	if !ok || tmpl == "" {
		tmpl = fallback
	}
	out := interpolate(tmpl, args)
	if pseudoMode.Load() {
		return pseudoTransform(out)
	}
	return out
}

// Tn 按 CLDR 复数规则选择 key_<category>（zero/one/two/few/many/other）并自动注入 {count}
func (b *Bundle) Tn(key string, count int, args Args) string {
	merged := make(Args, len(args)+1)
	for k, v := range args {
		merged[k] = v
	}
	if _, exists := merged["count"]; !exists {
		merged["count"] = count
	}

	if count == 0 {
		if v, ok := b.Raw(key + "_zero"); ok {
			out := interpolate(v, merged)
			if pseudoMode.Load() {
				return pseudoTransform(out)
			}
			return out
		}
	}
	ops, err := mygoi18n.NewOperands(count)
	cat := "other"
	if err == nil {
		cat = mygoi18n.PluralCategory(b.Locale(), ops).String()
	}
	if v, ok := b.Raw(key + "_" + cat); ok {
		out := interpolate(v, merged)
		if pseudoMode.Load() {
			return pseudoTransform(out)
		}
		return out
	}
	if v, ok := b.Raw(key + "_other"); ok {
		out := interpolate(v, merged)
		if pseudoMode.Load() {
			return pseudoTransform(out)
		}
		return out
	}
	return b.Tf(key, merged)
}

// FormatRelativeTime 按当前语言格式化相对时间（基于 MyGo CLDR 数据）
func (b *Bundle) FormatRelativeTime(t, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	diff := t.Sub(now)
	sec := diff.Seconds()
	absSec := sec
	if absSec < 0 {
		absSec = -absSec
	}
	opts := mygoi18n.RelativeTimeOptions{Auto: true}
	switch {
	case absSec < 60:
		return mygoi18n.FormatRelativeTime(b.Locale(), float64(int(sec)), mygoi18n.RelativeSecond, opts)
	case absSec < 3600:
		return mygoi18n.FormatRelativeTime(b.Locale(), float64(int(sec/60)), mygoi18n.RelativeMinute, opts)
	case absSec < 86400:
		return mygoi18n.FormatRelativeTime(b.Locale(), float64(int(sec/3600)), mygoi18n.RelativeHour, opts)
	default:
		return mygoi18n.FormatRelativeTime(b.Locale(), float64(int(sec/86400)), mygoi18n.RelativeDay, opts)
	}
}

// 顶层便捷函数（直接作用于当前全局活跃语言，零锁 O(1)）

func T(key string) string                                     { return Current().T(key) }
func Tf(key string, args Args) string                         { return Current().Tf(key, args) }
func Tn(key string, count int, args Args) string              { return Current().Tn(key, count, args) }
func Lookup(key, fallback string) string                      { return Current().Lookup(key, fallback) }
func Lookupf(key, fallback string, args Args) string          { return Current().Lookupf(key, fallback, args) }
func FormatRelativeTime(t, now time.Time) string              { return Current().FormatRelativeTime(t, now) }

// interpolate 执行高性能单趟 {placeholder} 替换（保留未知花括号原样输出，避免 JSON/代码片段被破坏）
func interpolate(tmpl string, args Args) string {
	if len(args) == 0 || !strings.ContainsRune(tmpl, '{') {
		return tmpl
	}
	var b strings.Builder
	b.Grow(len(tmpl) + 24)
	n := len(tmpl)
	for i := 0; i < n; {
		open := strings.IndexByte(tmpl[i:], '{')
		if open < 0 {
			b.WriteString(tmpl[i:])
			break
		}
		b.WriteString(tmpl[i : i+open])
		start := i + open + 1
		closeRel := strings.IndexByte(tmpl[start:], '}')
		if closeRel < 0 {
			b.WriteString(tmpl[i+open:])
			break
		}
		name := tmpl[start : start+closeRel]
		if val, ok := args[name]; ok {
			b.WriteString(fmt.Sprint(val))
		} else {
			b.WriteByte('{')
			b.WriteString(name)
			b.WriteByte('}')
		}
		i = start + closeRel + 1
	}
	return b.String()
}

// pseudoTransform 生成拉长约 35% 的伪本地化文本，用于自动化视觉溢出检测
func pseudoTransform(s string) string {
	if s == "" {
		return s
	}
	padLen := max(2, len([]rune(s))/3)
	return "⟪" + s + strings.Repeat("·", padLen) + "⟫"
}

// CatalogFiles 返回嵌入式目录中指定语言的词条文件名（单文件形态：catalogs/<tag>.json）
func CatalogFiles(tag string) ([]string, error) {
	name := tag + ".json"
	if _, err := fs.Stat(catalogFS, path.Join("catalogs", name)); err != nil {
		return nil, err
	}
	return []string{name}, nil
}
