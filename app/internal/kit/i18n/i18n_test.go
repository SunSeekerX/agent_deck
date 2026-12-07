package i18n

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	mygoi18n "github.com/egoist/mygo/i18n"
)

func TestSupportedLocalesAndNormalization(t *testing.T) {
	if len(SupportedLocales) != 16 {
		t.Fatalf("expected 16 supported locales, got %d", len(SupportedLocales))
	}
	cases := map[string]string{
		"":           "",
		"auto":       "",
		"system":     "",
		"zh":         "zh-Hans",
		"zh-CN":      "zh-Hans",
		"zh_cn":      "zh-Hans",
		"zh-SG":      "zh-Hans",
		"zh-Hans-CN": "zh-Hans",
		"zh-TW":      "zh-Hant",
		"zh-HK":      "zh-Hant",
		"zh-Hant-TW": "zh-Hant",
		"en":         "en",
		"en-US":      "en",
		"en-GB":      "en",
		"ja":         "ja",
		"ja-JP":      "ja",
		"ko-KR":      "ko",
		"de-DE":      "de",
		"fr-FR":      "fr",
		"es-MX":      "es",
		"pt":         "pt-BR",
		"pt-PT":      "pt-BR",
		"pt_BR":      "pt-BR",
		"ru-RU":      "ru",
		"it-IT":      "it",
		"pl-PL":      "pl",
		"vi-VN":      "vi",
		"id-ID":      "id",
		"in-ID":      "id",
		"tr-TR":      "tr",
		"ar":         "ar",
		"ar-SA":      "ar",
		"ar-EG":      "ar",
	}
	for in, want := range cases {
		if got := NormalizeLocale(in); got != want {
			t.Errorf("NormalizeLocale(%q) = %q, want %q", in, got, want)
		}
	}
	if !IsRTL("ar") || IsRTL("en") || IsRTL("zh-Hans") {
		t.Fatalf("unexpected RTL classification")
	}
	if !PreferChineseRegion("zh-Hans") || !PreferChineseRegion("zh-Hant") || PreferChineseRegion("en") || PreferChineseRegion("ja") {
		t.Fatalf("unexpected PreferChineseRegion classification")
	}
}

func TestResolveLocalePriority(t *testing.T) {
	if got := ResolveLocale("ja", "en", []string{"zh-CN"}); got != "ja" {
		t.Fatalf("override should win, got %q", got)
	}
	if got := ResolveLocale("", "de", []string{"zh-CN"}); got != "de" {
		t.Fatalf("configured locale should win over system, got %q", got)
	}
	if got := ResolveLocale("", "auto", []string{"ar-SA", "en-US"}); got != "ar" {
		t.Fatalf("expected system Arabic match, got %q", got)
	}
	if got := ResolveLocale("", "auto", []string{"sv-SE"}); got != "en" {
		t.Fatalf("unsupported system locale should fallback to en, got %q", got)
	}
	// 显式 --lang auto / AGENT_DECK_LANG=auto 必须覆盖已保存的语言配置，转而跟随系统首选语言
	if got := ResolveLocale("auto", "de", []string{"en-US"}); got != "en" {
		t.Fatalf("explicit auto override must bypass configured 'de', got %q", got)
	}
	if got := ResolveLocale("system", "de", []string{"ja-JP"}); got != "ja" {
		t.Fatalf("explicit system override must bypass configured 'de', got %q", got)
	}
	if got := ResolveLocale("auto", "de", []string{"sv-SE"}); got != "en" {
		t.Fatalf("explicit auto override with unsupported system locale should fallback to en, got %q", got)
	}

	// MyGo 宿主语言列表首位必须为 en，确保未支持系统语言（如 sv-SE）在业务 UI 与 MyGo 控件间完全一致
	tags := SupportedTags()
	if len(tags) != len(SupportedLocales) || tags[0] != "en" {
		t.Fatalf("SupportedTags must start with 'en' for MyGo fallback alignment, got %v", tags)
	}
	hostMatched := mygoi18n.Match([]string{"sv-SE"}, tags)
	if hostMatched == "" {
		hostMatched = tags[0]
	}
	if hostMatched != "en" {
		t.Fatalf("MyGo host fallback for sv-SE = %q, want en", hostMatched)
	}
	if target := HostLocaleTarget("", "auto", []string{"sv-SE"}); target != "" && target != "en" {
		t.Fatalf("HostLocaleTarget(sv-SE) = %q, want '' or 'en'", target)
	}
	if target := HostLocaleTarget("auto", "de", []string{"en-US"}); target == "de" {
		t.Fatalf("HostLocaleTarget with explicit auto override must not return saved 'de'")
	}
	if target := HostLocaleTarget("", "auto", []string{"in-ID"}); target != "id" && mygoi18n.Match([]string{"in-ID"}, tags) != "id" {
		t.Fatalf("HostLocaleTarget(in-ID) = %q must ensure MyGo resolves 'id'", target)
	}
}

func TestFormatErrorPreservesJoinedAndWrappedErrors(t *testing.T) {
	e1 := NewError("t_err_test_claude", "Claude MCP parse failed: {file}", Args{"file": "claude.json"}, nil)
	e2 := NewError("t_err_test_codex", "Codex MCP parse failed: {file}", Args{"file": "codex.toml"}, nil)
	joined := errors.Join(e1, e2)

	msg := FormatErrorFor(BundleFor("en"), joined)
	if !strings.Contains(msg, "Claude MCP parse failed: claude.json") || !strings.Contains(msg, "Codex MCP parse failed: codex.toml") {
		t.Fatalf("FormatErrorFor dropped joined error(s): %q", msg)
	}

	// 混合普通错误与本地化错误均不得丢弃
	mixed := errors.Join(e1, errors.New("codex permission denied"))
	mixedMsg := FormatErrorFor(BundleFor("en"), mixed)
	if !strings.Contains(mixedMsg, "Claude MCP parse failed: claude.json") || !strings.Contains(mixedMsg, "codex permission denied") {
		t.Fatalf("FormatErrorFor dropped sibling plain error: %q", mixedMsg)
	}

	// 外层 fmt.Errorf(%w) 在中文下构造冻结后，切换全局语言至英文/德文仍必须替换为目标语言文案
	prev := Active()
	defer SetActive(prev)

	SetActive("zh-Hans")
	innerReal := NewError("t_err_envmgr_mirror_empty", "Mirror URL cannot be empty", nil, nil)
	wrapped := fmt.Errorf("apply mirror: %w", innerReal)
	nested := fmt.Errorf("outer step: %w", wrapped)
	inner2 := NewError("t_err_envmgr_project_dir_empty", "Project directory path cannot be empty", nil, nil)
	multiWrapped := fmt.Errorf("first=%w; second=%w", innerReal, inner2)

	SetActive("en")
	if got := FormatError(wrapped); got != "apply mirror: "+BundleFor("en").T("t_err_envmgr_mirror_empty") {
		t.Fatalf("wrapped error did not relocalize after SetActive(en): got %q", got)
	}
	if got := FormatError(nested); got != "outer step: apply mirror: "+BundleFor("en").T("t_err_envmgr_mirror_empty") {
		t.Fatalf("nested wrapped error did not relocalize after SetActive(en): got %q", got)
	}
	mwGot := FormatError(multiWrapped)
	if !strings.Contains(mwGot, BundleFor("en").T("t_err_envmgr_mirror_empty")) || !strings.Contains(mwGot, BundleFor("en").T("t_err_envmgr_project_dir_empty")) {
		t.Fatalf("multi-wrapped error did not relocalize both children after SetActive(en): got %q", mwGot)
	}

	SetActive("de")
	loadedBefore := len(loadedBundlesSnapshot())
	if got := FormatError(wrapped); got != "apply mirror: "+BundleFor("de").T("t_err_envmgr_mirror_empty") {
		t.Fatalf("wrapped error did not relocalize after SetActive(de): got %q", got)
	}
	if loadedAfter := len(loadedBundlesSnapshot()); loadedAfter != loadedBefore {
		t.Fatalf("FormatError unexpectedly loaded %d extra locale catalogs (before=%d after=%d)",
			loadedAfter-loadedBefore, loadedBefore, loadedAfter)
	}
}

func TestInterpolationAndLocalizedError(t *testing.T) {
	got := interpolate("Restore {file} at {time} ({missing})", Args{"file": "settings.json", "time": "12:00"})
	if got != "Restore settings.json at 12:00 ({missing})" {
		t.Fatalf("unexpected interpolation: %q", got)
	}
	rootErr := errors.New("permission denied")
	lerr := NewError("t_err_test_missing", "Failed to save {file}", Args{"file": "a.toml"}, rootErr)
	if !errors.Is(lerr, rootErr) {
		t.Fatalf("LocalizedError must unwrap cause")
	}
	if msg := FormatError(lerr); msg != "Failed to save a.toml: permission denied" {
		t.Fatalf("unexpected FormatError: %q", msg)
	}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	rel := BundleFor("en").FormatRelativeTime(now.Add(-5*time.Minute), now)
	if rel == "" || rel == "-" {
		t.Fatalf("expected relative time output, got %q", rel)
	}
}

func TestTnUnderscorePluralAndHyphenFallback(t *testing.T) {
	en := BundleFor("en")
	if got := en.Tn("t_agents_showing_count", 1, nil); got != "Showing 1 item" {
		t.Fatalf("Tn singular got %q, want %q", got, "Showing 1 item")
	}
	if got := en.Tn("t_agents_showing_count", 3, nil); got != "Showing 3 items" {
		t.Fatalf("Tn plural got %q, want %q", got, "Showing 3 items")
	}
	zh := BundleFor("zh-Hans")
	want := zh.T("t_net_target_dom_baidu_name")
	got, ok := zh.Raw("t_net_target_dom-baidu_name")
	if !ok || got != want {
		t.Fatalf("Raw hyphen fallback got (%q, %v), want (%q, true)", got, ok, want)
	}
}

func TestMultiPluralCLDRForms(t *testing.T) {
	// 波兰语：1 -> one (sesja), 2..4/22 -> few (sesje), 5/25 -> many (sesji)
	pl := BundleFor("pl")
	if got := pl.Tn("t_sessions_list_count", 1, nil); got != "1 sesja" {
		t.Fatalf("pl 1 session got %q, want %q", got, "1 sesja")
	}
	if got := pl.Tn("t_sessions_list_count", 2, nil); got != "2 sesje" {
		t.Fatalf("pl 2 sessions got %q, want %q", got, "2 sesje")
	}
	if got := pl.Tn("t_sessions_list_count", 5, nil); got != "5 sesji" {
		t.Fatalf("pl 5 sessions got %q, want %q", got, "5 sesji")
	}
	if got := pl.Tn("t_sessions_list_count", 22, nil); got != "22 sesje" {
		t.Fatalf("pl 22 sessions got %q, want %q", got, "22 sesje")
	}

	// 俄语：1/21 -> one (сессия), 2..4/22 -> few (сессии), 5/25 -> many (сессий)
	ru := BundleFor("ru")
	if got := ru.Tn("t_sessions_list_count", 1, nil); got != "1 сессия" {
		t.Fatalf("ru 1 session got %q, want %q", got, "1 сессия")
	}
	if got := ru.Tn("t_sessions_list_count", 2, nil); got != "2 сессии" {
		t.Fatalf("ru 2 sessions got %q, want %q", got, "2 сессии")
	}
	if got := ru.Tn("t_sessions_list_count", 5, nil); got != "5 сессий" {
		t.Fatalf("ru 5 sessions got %q, want %q", got, "5 сессий")
	}

	// 阿拉伯语：zero / one / two / few / many 均命中各自形式
	ar := BundleFor("ar")
	ar2 := ar.Tn("t_sessions_list_count", 2, nil)
	ar3 := ar.Tn("t_sessions_list_count", 3, nil)
	ar11 := ar.Tn("t_sessions_list_count", 11, nil)
	if !strings.Contains(ar2, "جلستان") || !strings.Contains(ar3, "جلسات") || !strings.Contains(ar11, "جلسة") {
		t.Fatalf("unexpected Arabic plural forms: 2=%q 3=%q 11=%q", ar2, ar3, ar11)
	}
}

func TestMyGoOverridesCompleteAndParseable(t *testing.T) {
	cat, err := LoadMyGoOverridesCatalog()
	if err != nil {
		t.Fatalf("LoadMyGoOverridesCatalog failed: %v", err)
	}
	sub, err := fs.Sub(mygoOverridesFS, "mygo_overrides")
	if err != nil {
		t.Fatalf("fs.Sub mygo_overrides: %v", err)
	}
	enRaw, err := fs.ReadFile(sub, "en.json")
	if err != nil {
		t.Fatalf("read mygo_overrides/en.json: %v", err)
	}
	var enMap map[string]string
	if err := json.Unmarshal(enRaw, &enMap); err != nil {
		t.Fatalf("parse mygo_overrides/en.json: %v", err)
	}
	delete(enMap, "@@locale")
	if len(enMap) < 200 {
		t.Fatalf("expected full MyGo l10n keyset (>=200), got %d", len(enMap))
	}

	// 验证每个覆写语种具备与 en.json 完全一致的键集且每条 ICU 模板均可被 mygo/i18n 严格解析
	overrideLangs := []string{"ko", "de", "fr", "es", "pt-BR", "ru", "it", "pl", "vi", "id", "tr", "ar"}
	for _, lang := range overrideLangs {
		raw, rerr := fs.ReadFile(sub, lang+".json")
		if rerr != nil {
			t.Fatalf("missing mygo_overrides/%s.json: %v", lang, rerr)
		}
		var m map[string]string
		if uerr := json.Unmarshal(raw, &m); uerr != nil {
			t.Fatalf("invalid json in mygo_overrides/%s.json: %v", lang, uerr)
		}
		delete(m, "@@locale")
		missing := 0
		for k := range enMap {
			v, ok := m[k]
			if !ok || strings.TrimSpace(v) == "" {
				missing++
				if missing <= 5 {
					t.Errorf("[mygo_overrides/%s] missing or empty key %q", lang, k)
				}
				continue
			}
			if _, perr := mygoi18n.ParseMessage(v); perr != nil {
				t.Errorf("[mygo_overrides/%s] invalid ICU message for %q (%q): %v", lang, k, v, perr)
			}
		}
		for k := range m {
			if _, ok := enMap[k]; !ok {
				t.Errorf("[mygo_overrides/%s] unknown extra key %q", lang, k)
			}
		}
	}

	// 定向校验德语（及法/波/俄/阿）关键编辑控件字符串已完全本地化而非回退英文
	deFindSel := cat.Format("de", "mygo.findInSelection", nil)
	deMatches := cat.Format("de", "mygo.matches", map[string]any{"current": 1, "total": 2})
	deLineRange := cat.Format("de", "mygo.lineRange", map[string]any{"lines": 20})
	deInvalid := cat.Format("de", "mygo.invalid", nil)
	if deFindSel == "Find in selection" || deFindSel == "" {
		t.Fatalf("de mygo.findInSelection not localized: %q", deFindSel)
	}
	if deMatches == "1 of 2" || !strings.Contains(deMatches, "1") || !strings.Contains(deMatches, "2") {
		t.Fatalf("de mygo.matches not localized: %q", deMatches)
	}
	if strings.HasPrefix(deLineRange, "Line 1 to") || !strings.Contains(deLineRange, "20") {
		t.Fatalf("de mygo.lineRange not localized: %q", deLineRange)
	}
	if deInvalid == "Invalid" || deInvalid == "" {
		t.Fatalf("de mygo.invalid not localized: %q", deInvalid)
	}
}

var placeholderRe = regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)

func extractPlaceholders(s string) []string {
	matches := placeholderRe.FindAllStringSubmatch(s, -1)
	seen := map[string]bool{}
	var out []string
	for _, m := range matches {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	sort.Strings(out)
	return out
}

func TestCatalogIntegrityAll16Locales(t *testing.T) {
	base := BundleFor("en")
	if len(base.messages) == 0 {
		t.Fatalf("en base catalog must not be empty")
	}
	baseFiles, err := CatalogFiles("en")
	if err != nil || len(baseFiles) != 1 || baseFiles[0] != "en.json" {
		t.Fatalf("CatalogFiles(en) failed: files=%v err=%v", baseFiles, err)
	}

	// 守卫：catalogs/ 根目录下仅允许 16 个单语言 JSON 文件，不允许残留子目录或孤儿文件
	rootEntries, rerr := fs.ReadDir(catalogFS, "catalogs")
	if rerr != nil {
		t.Fatalf("ReadDir(catalogs) failed: %v", rerr)
	}
	jsonCount := 0
	for _, e := range rootEntries {
		if e.IsDir() {
			t.Errorf("unexpected subdirectory in catalogs/: %q", e.Name())
			continue
		}
		if strings.HasSuffix(e.Name(), ".json") {
			jsonCount++
		} else {
			t.Errorf("unexpected non-json file in catalogs/: %q", e.Name())
		}
	}
	if jsonCount != len(SupportedLocales) {
		t.Errorf("catalogs/ json file count=%d, want %d", jsonCount, len(SupportedLocales))
	}

	keyFormatRe := regexp.MustCompile(`^t_[a-z0-9_]+$`)
	hanRe := regexp.MustCompile(`[\x{4e00}-\x{9fff}]`)

	badKeyCnt := 0
	for k := range base.messages {
		if !keyFormatRe.MatchString(k) {
			badKeyCnt++
			if badKeyCnt <= 10 {
				t.Errorf("[en] key %q does not match ^t_[a-z0-9_]+$", k)
			}
		}
	}

	// 识别英文基准中的所有复数键族（同时含 _one 与 _other），用于按各语言 CLDR 复数规则校验完整性
	pluralBases := map[string]string{} // base -> en _other value（作为占位符基准）
	for k, v := range base.messages {
		if strings.HasSuffix(k, "_one") {
			baseKey := strings.TrimSuffix(k, "_one")
			if otherVal, ok := base.messages[baseKey+"_other"]; ok {
				pluralBases[baseKey] = otherVal
			}
			_ = v
		}
	}

	for _, info := range SupportedLocales {
		tag := info.Tag
		b := BundleFor(tag)
		files, ferr := CatalogFiles(tag)
		if ferr != nil {
			t.Errorf("[%s] CatalogFiles error: %v", tag, ferr)
			continue
		}
		if len(files) != 1 || files[0] != tag+".json" {
			t.Errorf("[%s] catalog files=%v, want [%s.json]", tag, files, tag)
		}

		// 构建当前语种的完整期望键集：所有英文基准键 + 该语种 CLDR 要求的额外复数类别键
		expected := make(map[string]string, len(base.messages)+len(pluralBases)*4)
		for k, enVal := range base.messages {
			expected[k] = enVal
		}
		for pBase, enOther := range pluralBases {
			for _, cat := range mygoi18n.PluralCategories(tag) {
				pk := pBase + "_" + cat.String()
				if _, exists := expected[pk]; !exists {
					expected[pk] = enOther
				}
			}
		}

		if len(b.messages) != len(expected) {
			t.Errorf("[%s] key count=%d, want %d (including CLDR plural forms)", tag, len(b.messages), len(expected))
		}
		missing := 0
		phErr := 0
		emptyCnt := 0
		hanLeak := 0
		for k, enVal := range expected {
			if !keyFormatRe.MatchString(k) {
				t.Errorf("[%s] expected key %q does not match ^t_[a-z0-9_]+$", tag, k)
			}
			val, ok := b.messages[k]
			if !ok {
				missing++
				if missing <= 5 {
					t.Errorf("[%s] missing key %q", tag, k)
				}
				continue
			}
			if val == "" {
				emptyCnt++
				if emptyCnt <= 5 {
					t.Errorf("[%s] empty value for key %q", tag, k)
				}
			}
			enP := extractPlaceholders(enVal)
			valP := extractPlaceholders(val)
			if len(enP) != len(valP) {
				phErr++
				if phErr <= 5 {
					t.Errorf("[%s] placeholder mismatch for %q: en=%v got=%v", tag, k, enP, valP)
				}
			} else {
				for i := range enP {
					if enP[i] != valP[i] {
						phErr++
						if phErr <= 5 {
							t.Errorf("[%s] placeholder mismatch for %q: en=%v got=%v", tag, k, enP, valP)
						}
						break
					}
				}
			}
			if tag != "zh-Hans" && tag != "zh-Hant" && tag != "ja" && hanRe.MatchString(val) {
				hanLeak++
				if hanLeak <= 5 {
					t.Errorf("[%s] unexpected CJK Han character in %q: %q", tag, k, val)
				}
			}
		}
		for k := range b.messages {
			if _, ok := expected[k]; !ok {
				t.Errorf("[%s] extra key %q not in expected set", tag, k)
			}
		}
		// 校验各语言字体栈非空
		if DefaultFontStack(tag) == "" || SystemFontStack(tag) == "" {
			t.Errorf("[%s] font stack must not be empty", tag)
		}
		if b.Info() != InfoFor(tag) {
			t.Errorf("[%s] Bundle.Info()=%+v, want %+v", tag, b.Info(), InfoFor(tag))
		}
	}
}

func TestParseFlatJSONCatalogParityAndEscapes(t *testing.T) {
	raw := []byte(`{
		"@@locale": "en",
		"t_plain": "hello world",
		"t_escapes": "quote=\" slash=\\ fwd=\/ bs=\b ff=\f nl=\n cr=\r tab=\t",
		"t_unicode": "\u4e2d\u6587 \uD83D\uDE80 \uD83D\u0041 \uDC00"
	}`)
	got, err := parseFlatJSONCatalog(raw)
	if err != nil {
		t.Fatalf("parseFlatJSONCatalog failed: %v", err)
	}
	var std map[string]string
	if err := json.Unmarshal(raw, &std); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	delete(std, "@@locale")
	if len(got) != len(std) {
		t.Fatalf("key count mismatch: got=%d want=%d", len(got), len(std))
	}
	for k, want := range std {
		if got[k] != want {
			t.Errorf("key %q: got %q, want %q", k, got[k], want)
		}
	}

	// Duplicate keys and malformed JSON must be rejected.
	for _, bad := range []string{
		`{"t_a":"1","t_a":"2"}`,
		`{"t_a":"1",}`,
		`{"t_a":123}`,
		`{"t_a":"unterminated`,
		`{"t_a":"bad\xescape"}`,
		`{"t_a":"raw
newline"}`,
	} {
		if _, err := parseFlatJSONCatalog([]byte(bad)); err == nil {
			t.Errorf("expected parseFlatJSONCatalog to reject %q", bad)
		}
	}

	// Verify byte-for-byte parity with encoding/json on all 16 embedded catalogs.
	for _, info := range SupportedLocales {
		p := "catalogs/" + info.Tag + ".json"
		data, err := catalogFS.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		fastMap, err := parseFlatJSONCatalog(data)
		if err != nil {
			t.Fatalf("parseFlatJSONCatalog(%s): %v", p, err)
		}
		var stdMap map[string]string
		if err := json.Unmarshal(data, &stdMap); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", p, err)
		}
		for k := range stdMap {
			if strings.HasPrefix(k, "@") {
				delete(stdMap, k)
			}
		}
		if len(fastMap) != len(stdMap) {
			t.Fatalf("[%s] len=%d want %d", info.Tag, len(fastMap), len(stdMap))
		}
		for k, want := range stdMap {
			if fastMap[k] != want {
				t.Fatalf("[%s] key %q mismatch: got %q want %q", info.Tag, k, fastMap[k], want)
			}
		}
	}
}
