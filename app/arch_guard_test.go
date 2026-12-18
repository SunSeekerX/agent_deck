package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode"

	"agent_deck/internal/kit/i18n"
)

const modulePrefix = "agent_deck/internal/"

type archLayer int

const (
	layerUnknown archLayer = iota
	layerKit               // L0 internal/kit/*
	layerCore              // L1 internal/core/*
	layerDrivers           // L2 internal/drivers/*
	layerModules           // L3 internal/modules/<domain>/...
	layerShell             // L4 internal/shell
)

func classifyImportLayer(impPath string) (archLayer, string) {
	if !strings.HasPrefix(impPath, modulePrefix) {
		return layerUnknown, ""
	}
	rel := strings.TrimPrefix(impPath, modulePrefix)
	parts := strings.Split(rel, "/")
	if len(parts) == 0 {
		return layerUnknown, ""
	}
	switch parts[0] {
	case "kit":
		return layerKit, ""
	case "core":
		return layerCore, ""
	case "drivers":
		return layerDrivers, ""
	case "modules":
		if len(parts) >= 2 {
			return layerModules, parts[1]
		}
		return layerModules, ""
	case "shell":
		return layerShell, ""
	default:
		return layerUnknown, parts[0]
	}
}

type internalGoFile struct {
	relPath   string
	pkgImport string
	isTest    bool
	file      *ast.File
	parseErr  error
}

var (
	internalASTOnce  sync.Once
	internalASTFset  *token.FileSet
	internalASTFiles []internalGoFile
	internalASTErr   error

	temporalPatchFileRe = regexp.MustCompile(`^(p\d+_|fix\d+_|recheck\d+_|audit\d*_)`)
	staticI18nKeyRe     = regexp.MustCompile(`^t_[a-z0-9_]+$`)
	doubleBraceRe       = regexp.MustCompile(`\{\{[^{}]*\}\}`)
	singlePlaceholderRe = regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)
)

func loadInternalGoFiles() (*token.FileSet, []internalGoFile, error) {
	internalASTOnce.Do(func() {
		fset := token.NewFileSet()
		var files []internalGoFile
		walkErr := filepath.WalkDir("internal", func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") {
				return nil
			}
			parsed, perr := parser.ParseFile(fset, path, nil, 0)
			rel := filepath.ToSlash(path)
			pkgRel := strings.TrimPrefix(filepath.ToSlash(filepath.Dir(path)), "internal/")
			files = append(files, internalGoFile{
				relPath:   rel,
				pkgImport: modulePrefix + pkgRel,
				isTest:    strings.HasSuffix(name, "_test.go"),
				file:      parsed,
				parseErr:  perr,
			})
			return nil
		})
		internalASTFset = fset
		internalASTFiles = files
		internalASTErr = walkErr
	})
	return internalASTFset, internalASTFiles, internalASTErr
}

func walkInternalGoFiles(t *testing.T, includeTests bool, fn func(relPath, pkgImport string, file *ast.File, fset *token.FileSet)) {
	t.Helper()
	fset, files, err := loadInternalGoFiles()
	if err != nil {
		t.Fatalf("walk internal: %v", err)
	}
	for _, entry := range files {
		if !includeTests && entry.isTest {
			continue
		}
		if entry.parseErr != nil {
			t.Errorf("parse %s: %v", entry.relPath, entry.parseErr)
			continue
		}
		fn(entry.relPath, entry.pkgImport, entry.file, fset)
	}
}

// TestArchGuardFourLayerDAGAndZeroHorizontalModules 强制守卫四层单向依赖（ADP/SDP）与同层 modules/* 零互引。
func TestArchGuardFourLayerDAGAndZeroHorizontalModules(t *testing.T) {
	var violations []string
	walkInternalGoFiles(t, true, func(relPath, pkgImport string, file *ast.File, _ *token.FileSet) {
		srcLayer, srcDomain := classifyImportLayer(pkgImport)
		if srcLayer == layerUnknown {
			violations = append(violations, relPath+": package outside L0-L4 concentric layers ("+pkgImport+")")
			return
		}
		for _, imp := range file.Imports {
			dst, err := strconv.Unquote(imp.Path.Value)
			if err != nil || !strings.HasPrefix(dst, modulePrefix) {
				continue
			}
			dstLayer, dstDomain := classifyImportLayer(dst)
			if dstLayer == layerUnknown {
				violations = append(violations, relPath+": imports non-layered internal package "+dst)
				continue
			}
			// 禁止下层反向引用上层
			if dstLayer > srcLayer {
				violations = append(violations, relPath+": upward layer violation ("+pkgImport+" -> "+dst+")")
			}
			// 禁止同层 modules/<A> 引用 modules/<B>
			if srcLayer == layerModules && dstLayer == layerModules && srcDomain != dstDomain {
				violations = append(violations, relPath+": horizontal module violation (modules/"+srcDomain+" -> modules/"+dstDomain+")")
			}
			// 禁止极薄 shell 耦合具体业务模块或驱动
			if srcLayer == layerShell && (dstLayer == layerModules || dstLayer == layerDrivers) {
				violations = append(violations, relPath+": shell must not import modules/drivers ("+dst+")")
			}
		}
	})
	if len(violations) > 0 {
		t.Fatalf("architecture layer/isolation violations (%d):\n%s", len(violations), strings.Join(violations, "\n"))
	}
}

// TestArchGuardPureDomainLogicZeroUIDeps 守卫每个业务域的纯逻辑核心包（modules/<domain> 非 ui 子包）绝不依赖 UI 框架或宿主。
func TestArchGuardPureDomainLogicZeroUIDeps(t *testing.T) {
	forbidden := []string{
		"github.com/egoist/mygo",
		"agent_deck/internal/core/uikit",
		"agent_deck/internal/core/host",
		"agent_deck/internal/shell",
	}
	var violations []string
	walkInternalGoFiles(t, false, func(relPath, pkgImport string, file *ast.File, _ *token.FileSet) {
		layer, _ := classifyImportLayer(pkgImport)
		if layer != layerModules {
			return
		}
		if strings.HasSuffix(pkgImport, "/ui") || strings.Contains(pkgImport, "/ui/") {
			return
		}
		for _, imp := range file.Imports {
			dst, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			for _, bad := range forbidden {
				if dst == bad || strings.HasPrefix(dst, bad+"/") {
					violations = append(violations, relPath+": pure logic package imports UI dependency "+dst)
				}
			}
		}
	})
	if len(violations) > 0 {
		t.Fatalf("pure domain logic UI-leak violations (%d):\n%s", len(violations), strings.Join(violations, "\n"))
	}
}

// TestArchGuardZeroWorkbenchRemnantsAndThinShell 守卫旧 workbench 上帝包已彻底清除，且新 shell 保持极薄（< 2,500 代码行）。
func TestArchGuardZeroWorkbenchRemnantsAndThinShell(t *testing.T) {
	if _, err := os.Stat(filepath.Join("internal", "workbench")); !os.IsNotExist(err) {
		t.Fatalf("legacy god package internal/workbench must not exist")
	}
	entries, err := os.ReadDir(filepath.Join("internal", "shell"))
	if err != nil {
		t.Fatalf("read internal/shell: %v", err)
	}
	codeLines := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join("internal", "shell", name))
		if rerr != nil {
			t.Fatalf("read shell/%s: %v", name, rerr)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			tr := strings.TrimSpace(line)
			if tr == "" || strings.HasPrefix(tr, "//") {
				continue
			}
			codeLines++
		}
	}
	if codeLines >= 2500 {
		t.Fatalf("internal/shell exceeded ultra-thin LOC budget: %d >= 2500", codeLines)
	}
}

// TestArchGuardZeroTemporalPatchNames 守卫全仓杜绝 p0_* / fix* / audit* / recheck* 时间补丁式文件名，以及目录/文件名下划线规范。
func TestArchGuardZeroTemporalPatchNames(t *testing.T) {
	var violations []string
	err := filepath.WalkDir("internal", func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		name := d.Name()
		rel := filepath.ToSlash(path)
		if d.IsDir() {
			if strings.Contains(name, "-") && !strings.Contains(rel, "i18n/catalogs") && !strings.Contains(rel, "mygo_overrides") {
				violations = append(violations, rel+": directory name contains hyphen '-' (use underscore '_')")
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") {
			return nil
		}
		if temporalPatchFileRe.MatchString(name) {
			violations = append(violations, rel+": temporal/patch-named file violates Clean Slate discipline")
		}
		if strings.Contains(name, "-") {
			violations = append(violations, rel+": Go filename contains hyphen '-' (use underscore '_')")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("naming discipline violations (%d):\n%s", len(violations), strings.Join(violations, "\n"))
	}
}

// TestArchGuardZeroHardcodedCJKInAllUI 全 UI 视图层（shell + core/uikit + core/host + 全部 modules/*/ui）零裸中文 Go AST 守卫。
func TestArchGuardZeroHardcodedCJKInAllUI(t *testing.T) {
	allowedFiles := map[string]bool{
		"internal/core/uikit/theme.go": true, // DirectWrite 字体族名（如 源泉圓體月 / 霞鹜文楷）
	}
	var violations []string
	walkInternalGoFiles(t, false, func(relPath, pkgImport string, file *ast.File, fset *token.FileSet) {
		isUI := strings.HasPrefix(relPath, "internal/shell/") ||
			strings.HasPrefix(relPath, "internal/core/uikit/") ||
			strings.HasPrefix(relPath, "internal/core/host/") ||
			(strings.HasPrefix(relPath, "internal/modules/") && strings.Contains(relPath, "/ui/"))
		if !isUI || allowedFiles[relPath] {
			return
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			for _, r := range val {
				if unicode.Is(unicode.Han, r) {
					pos := fset.Position(lit.Pos())
					violations = append(violations, pos.String()+": "+val)
					break
				}
			}
			return true
		})
	})
	if len(violations) > 0 {
		limit := len(violations)
		if limit > 30 {
			limit = 30
		}
		t.Fatalf("found %d hardcoded CJK string literals across UI packages (first %d):\n%s",
			len(violations), limit, strings.Join(violations[:limit], "\n"))
	}
}

// TestArchGuardAllStaticI18nKeysAndPlaceholders 守卫全仓生产代码引用的静态 t_* 词条键全部存在于内置词条表，
// 且严格对齐运行时语义：仅 i18n.Tn 允许按 _other 复数族解析，其余全部调用与静态键均要求精确键命中，
// 并校验 i18n.T / i18n.Tf / i18n.Tn 与模板中单花括号占位符的一致性。
func TestArchGuardAllStaticI18nKeysAndPlaceholders(t *testing.T) {
	zh := i18n.BundleFor("zh-Hans")
	en := i18n.BundleFor("en")

	var violations []string
	walkInternalGoFiles(t, false, func(relPath, _ string, file *ast.File, fset *token.FileSet) {
		if strings.HasPrefix(relPath, "internal/kit/i18n/") {
			return
		}
		violations = append(violations, auditStaticI18nFile(file, fset, zh, en)...)
	})

	if len(violations) > 0 {
		limit := len(violations)
		if limit > 40 {
			limit = 40
		}
		t.Fatalf("found %d i18n key/placeholder violations (first %d):\n%s",
			len(violations), limit, strings.Join(violations[:limit], "\n"))
	}
}

func auditStaticI18nFile(file *ast.File, fset *token.FileSet, zh, en *i18n.Bundle) []string {
	extractPlaceholders := func(tmpl string) []string {
		if !strings.ContainsRune(tmpl, '{') {
			return nil
		}
		cleaned := doubleBraceRe.ReplaceAllString(tmpl, "")
		matches := singlePlaceholderRe.FindAllStringSubmatch(cleaned, -1)
		if len(matches) == 0 {
			return nil
		}
		seen := make(map[string]bool, len(matches))
		var out []string
		for _, m := range matches {
			if !seen[m[1]] {
				seen[m[1]] = true
				out = append(out, m[1])
			}
		}
		return out
	}

	lookupExact := func(key string) (string, bool) {
		v, zhOK := zh.Raw(key)
		if !zhOK {
			return "", false
		}
		if _, enOK := en.Raw(key); !enOK {
			return "", false
		}
		return v, true
	}

	// 严格对齐 Bundle.Tn 的运行时解析：优先 key_other（CLDR 复数族必填兜底），其次回退精确键。
	lookupPlural := func(key string) (string, bool) {
		if v, zhOK := zh.Raw(key + "_other"); zhOK {
			if _, enOK := en.Raw(key + "_other"); enOK {
				return v, true
			}
			return "", false
		}
		return lookupExact(key)
	}

	var violations []string
	// 带显式 fallback 的 i18n.Lookup / Lookupf 首参允许不存在
	optionalLookupLits := map[*ast.BasicLit]bool{}
	// 仅 i18n.Tn 的首参字面量允许命中 _other 复数族
	tnKeyLits := map[*ast.BasicLit]bool{}
	// 已在调用级报错的字面量，避免全文件字面量扫描重复报告
	reportedLits := map[*ast.BasicLit]bool{}

	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkgIdent, ok := sel.X.(*ast.Ident)
		if !ok || pkgIdent.Name != "i18n" {
			return true
		}
		fnName := sel.Sel.Name
		if (fnName == "Lookup" || fnName == "Lookupf") && len(call.Args) >= 1 {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				optionalLookupLits[lit] = true
			}
			return true
		}

		if (fnName != "T" && fnName != "Tf" && fnName != "Tn") || len(call.Args) == 0 {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		key, uerr := strconv.Unquote(lit.Value)
		if uerr != nil || !strings.HasPrefix(key, "t_") || !staticI18nKeyRe.MatchString(key) || strings.HasSuffix(key, "_") {
			return true
		}
		pos := fset.Position(call.Pos()).String()

		var (
			tmpl   string
			exists bool
		)
		if fnName == "Tn" {
			tnKeyLits[lit] = true
			tmpl, exists = lookupPlural(key)
			if !exists {
				reportedLits[lit] = true
				violations = append(violations, pos+": missing i18n plural key "+key)
				return true
			}
		} else {
			tmpl, exists = lookupExact(key)
			if !exists {
				reportedLits[lit] = true
				if _, isPlural := lookupPlural(key); isPlural {
					violations = append(violations, pos+": i18n."+fnName+"("+key+") uses plural-only key; use i18n.Tn instead")
				} else {
					violations = append(violations, pos+": missing i18n key "+key)
				}
				return true
			}
		}

		needed := extractPlaceholders(tmpl)
		if len(needed) == 0 {
			return true
		}
		if fnName == "T" {
			violations = append(violations, pos+": i18n.T("+key+") called for template requiring placeholders "+strings.Join(needed, ","))
			return true
		}
		argIdx := 1
		if fnName == "Tn" {
			argIdx = 2
		}
		if len(call.Args) <= argIdx {
			return true
		}
		comp, ok := call.Args[argIdx].(*ast.CompositeLit)
		if !ok {
			if ident, isNil := call.Args[argIdx].(*ast.Ident); isNil && ident.Name == "nil" {
				for _, ph := range needed {
					if fnName == "Tn" && ph == "count" {
						continue
					}
					violations = append(violations, pos+": i18n."+fnName+"("+key+") passes nil args but template requires {"+ph+"}")
				}
			}
			return true
		}
		provided := make(map[string]bool, len(comp.Elts))
		for _, elt := range comp.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			klit, ok := kv.Key.(*ast.BasicLit)
			if !ok || klit.Kind != token.STRING {
				continue
			}
			if kstr, kerr := strconv.Unquote(klit.Value); kerr == nil {
				provided[kstr] = true
			}
		}
		for _, ph := range needed {
			if fnName == "Tn" && ph == "count" {
				continue
			}
			if !provided[ph] {
				violations = append(violations, pos+": i18n."+fnName+"("+key+") missing placeholder arg {"+ph+"}")
			}
		}
		return true
	})

	// 扫描全文件其余静态 t_* 字符串字面量（如结构体 LabelKey / 常量 / switch 返回值），均要求精确键命中
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING || optionalLookupLits[lit] || tnKeyLits[lit] || reportedLits[lit] {
			return true
		}
		val, uerr := strconv.Unquote(lit.Value)
		if uerr != nil || !strings.HasPrefix(val, "t_") || !staticI18nKeyRe.MatchString(val) || strings.HasSuffix(val, "_") {
			return true
		}
		if _, exists := lookupExact(val); !exists {
			pos := fset.Position(lit.Pos()).String()
			if _, isPlural := lookupPlural(val); isPlural {
				violations = append(violations, pos+": plural-only i18n key "+val+" can only be used with i18n.Tn")
			} else {
				violations = append(violations, pos+": missing i18n key "+val)
			}
		}
		return true
	})

	return violations
}

// TestArchGuardStaticI18nAuditRejectsRegressions 自测静态词条守卫，确保复数基键误传给 T/Tf/普通字面量、
// 缺失词条及占位符漏传均会被可靠拦截，且合法的 Tn 与带 fallback 的 Lookup 正常放行。
func TestArchGuardStaticI18nAuditRejectsRegressions(t *testing.T) {
	zh := i18n.BundleFor("zh-Hans")
	en := i18n.BundleFor("en")

	parseAndAudit := func(src string) []string {
		t.Helper()
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, "sample.go", src, 0)
		if err != nil {
			t.Fatalf("parse sample: %v", err)
		}
		return auditStaticI18nFile(parsed, fset, zh, en)
	}

	t.Run("rejects_plural_only_key_in_Tf_T_and_plain_literal", func(t *testing.T) {
		src := `package sample
import "agent_deck/internal/kit/i18n"
func demo() {
	_ = i18n.Tf("t_agents_showing_count", i18n.Args{"count": 1})
	_ = i18n.T("t_agents_showing_count")
	_ = "t_agents_showing_count"
}`
		got := parseAndAudit(src)
		if len(got) != 3 {
			t.Fatalf("expected 3 violations for plural-only key misuse, got %d:\n%s", len(got), strings.Join(got, "\n"))
		}
		for _, v := range got {
			if !strings.Contains(v, "plural-only") {
				t.Errorf("expected plural-only diagnostic, got: %s", v)
			}
		}
	})

	t.Run("allows_valid_Tn_and_optional_Lookup", func(t *testing.T) {
		src := `package sample
import "agent_deck/internal/kit/i18n"
func demo(n int) {
	_ = i18n.Tn("t_agents_showing_count", n, nil)
	_ = i18n.Lookup("t_optional_custom_entity_label", "Fallback")
	_ = i18n.Tf("t_settings_backup_restore_confirm_msg", i18n.Args{"id": "1", "time": "now", "files": 2})
}`
		if got := parseAndAudit(src); len(got) != 0 {
			t.Fatalf("expected 0 violations for valid calls, got:\n%s", strings.Join(got, "\n"))
		}
	})

	t.Run("rejects_missing_key_and_placeholder_errors", func(t *testing.T) {
		src := `package sample
import "agent_deck/internal/kit/i18n"
func demo() {
	_ = i18n.T("t_nonexistent_guard_test_key")
	_ = i18n.T("t_settings_backup_verify_ok_desc")
	_ = i18n.Tf("t_settings_backup_restore_confirm_msg", i18n.Args{"id": "1", "time": "now"})
}`
		got := parseAndAudit(src)
		if len(got) != 3 {
			t.Fatalf("expected 3 violations, got %d:\n%s", len(got), strings.Join(got, "\n"))
		}
	})
}

// TestArchGuardAllDialogsSelectable 确保全仓所有 Role(ui.RoleDialog) 弹窗与抽屉均开启 Selectable()，
// 保障用户可直接划选并复制弹窗中的错误信息、路径与说明文本，防止回退。
func TestArchGuardAllDialogsSelectable(t *testing.T) {
	var violations []string
	walkInternalGoFiles(t, false, func(relPath, pkgImport string, file *ast.File, fset *token.FileSet) {
		ast.Inspect(file, func(n ast.Node) bool {
			// 检查语句或表达式顶层链，避免在链内每个节点重复检查
			switch stmt := n.(type) {
			case *ast.AssignStmt:
				for _, rhs := range stmt.Rhs {
					checkDialogChainSelectable(rhs, fset, &violations)
				}
			case *ast.ExprStmt:
				checkDialogChainSelectable(stmt.X, fset, &violations)
			}
			return true
		})
	})
	if len(violations) > 0 {
		t.Fatalf("found %d dialogs missing .Selectable():\n%s", len(violations), strings.Join(violations, "\n"))
	}
}

func checkDialogChainSelectable(expr ast.Expr, fset *token.FileSet, violations *[]string) {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return
	}
	hasRoleDialog := false
	hasSelectable := false
	var rolePos token.Pos
	for cur := ast.Expr(call); cur != nil; {
		c, ok := cur.(*ast.CallExpr)
		if !ok {
			break
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			break
		}
		switch sel.Sel.Name {
		case "Selectable":
			hasSelectable = true
		case "Role":
			if len(c.Args) == 1 {
				if argSel, ok := c.Args[0].(*ast.SelectorExpr); ok && argSel.Sel.Name == "RoleDialog" {
					hasRoleDialog = true
					rolePos = c.Pos()
				}
			}
		}
		cur = sel.X
	}
	if hasRoleDialog && !hasSelectable {
		*violations = append(*violations, fset.Position(rolePos).String()+": dialog missing .Selectable()")
	}
}

// TestArchGuardNoCoarseGlobalDynamicOrBlockingToast 永久守卫 MyGo 1.0 细粒度响应式与防遮挡铁律：
//  1. 严禁重新引入 uikit.Dynamic(...) 或裸 ui.Dynamic(...) 全量订阅整窗刷新；
//  2. 严禁 ui.DynamicOn(uikit.UIRev().Get, ...) 等价粗粒度全窗重建；
//  3. 所有 ui.ToastViewportBase 必须显式设置 Position(...Absolute) 避免撑满顶栏拦截点击。
func TestArchGuardNoCoarseGlobalDynamicOrBlockingToast(t *testing.T) {
	var violations []string

	auditFile := func(file *ast.File, fset *token.FileSet) {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkgIdent, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			pos := fset.Position(call.Pos()).String()
			switch {
			case pkgIdent.Name == "uikit" && sel.Sel.Name == "Dynamic":
				violations = append(violations, pos+": forbidden coarse uikit.Dynamic(...); use scoped uikit.Rev + ui.DynamicOn / ui.Show / ui.For / ui.Text(fn)")
			case pkgIdent.Name == "ui" && sel.Sel.Name == "Dynamic":
				violations = append(violations, pos+": forbidden coarse ui.Dynamic(...); use ui.DynamicOn with a semantic key or scoped ui.Signal")
			case pkgIdent.Name == "ui" && sel.Sel.Name == "DynamicOn" && len(call.Args) >= 1:
				if argSel, ok := call.Args[0].(*ast.SelectorExpr); ok && argSel.Sel.Name == "Get" {
					if innerCall, ok := argSel.X.(*ast.CallExpr); ok {
						if innerSel, ok := innerCall.Fun.(*ast.SelectorExpr); ok && innerSel.Sel.Name == "UIRev" {
							violations = append(violations, pos+": forbidden coarse ui.DynamicOn(UIRev().Get, ...); use scoped Rev + semantic key")
						}
					}
				}
			case pkgIdent.Name == "ui" && sel.Sel.Name == "ToastViewportBase" && len(call.Args) >= 1:
				hasAbsolute := false
				ast.Inspect(call.Args[0], func(sub ast.Node) bool {
					subCall, ok := sub.(*ast.CallExpr)
					if !ok {
						return true
					}
					subSel, ok := subCall.Fun.(*ast.SelectorExpr)
					if !ok || subSel.Sel.Name != "Position" || len(subCall.Args) != 1 {
						return true
					}
					if argSel, ok := subCall.Args[0].(*ast.SelectorExpr); ok && argSel.Sel.Name == "Absolute" {
						hasAbsolute = true
						return false
					}
					return true
				})
				if !hasAbsolute {
					violations = append(violations, pos+": ui.ToastViewportBase setup must set style.Position(style.Absolute) so it never blocks TopBar clicks")
				}
			}
			return true
		})
	}

	walkInternalGoFiles(t, false, func(relPath, pkgImport string, file *ast.File, fset *token.FileSet) {
		auditFile(file, fset)
	})

	// 同步扫描 app 根目录非测试 Go 文件（如 elevated_terminal.go、main.go）
	rootEntries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read app root: %v", err)
	}
	rootFset := token.NewFileSet()
	for _, e := range rootEntries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		parsed, perr := parser.ParseFile(rootFset, e.Name(), nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", e.Name(), perr)
		}
		auditFile(parsed, rootFset)
	}

	if len(violations) > 0 {
		t.Fatalf("MyGo 1.0 reactivity / overlay guard violations (%d):\n%s", len(violations), strings.Join(violations, "\n"))
	}
}

// TestArchGuardOverlayDirectChildrenForMotion 守卫 MyGo 1.0 ui.Overlay 动效铁律：
// ui.Overlay(func() { ... }) 内部禁止再套一层 ui.Box().Key("...-layer") 包装盒，
// 否则 MyGo 的 enters()/leaveLayer() 仅作用于直接一级子元素，会静默吞掉弹窗的 Enter 与 Exit GPU 动效。
func TestArchGuardOverlayDirectChildrenForMotion(t *testing.T) {
	var violations []string
	walkInternalGoFiles(t, false, func(relPath, pkgImport string, file *ast.File, fset *token.FileSet) {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Overlay" {
				return true
			}
			pkgIdent, ok := sel.X.(*ast.Ident)
			if !ok || pkgIdent.Name != "ui" {
				return true
			}
			fnLit, ok := call.Args[0].(*ast.FuncLit)
			if !ok || fnLit.Body == nil {
				return true
			}
			for _, stmt := range fnLit.Body.List {
				ast.Inspect(stmt, func(sub ast.Node) bool {
					if sub != stmt {
						if _, isFunc := sub.(*ast.FuncLit); isFunc {
							return false
						}
					}
					sc, ok := sub.(*ast.CallExpr)
					if !ok || len(sc.Args) != 1 {
						return true
					}
					ssel, ok := sc.Fun.(*ast.SelectorExpr)
					if !ok || ssel.Sel.Name != "Key" {
						return true
					}
					if lit, ok := sc.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if k, err := strconv.Unquote(lit.Value); err == nil && strings.HasSuffix(k, "-layer") {
							violations = append(violations, fset.Position(sc.Pos()).String()+": ui.Overlay contains animation-swallowing wrapper key "+k+"; mount backdrop and modal/drawer panel directly under ui.Overlay")
						}
					}
					return true
				})
			}
			return true
		})
	})
	if len(violations) > 0 {
		t.Fatalf("found %d ui.Overlay animation-swallowing -layer wrappers:\n%s", len(violations), strings.Join(violations, "\n"))
	}
}

// TestArchGuardHoverShowMenuLifetime 守卫 MyGo 弹出菜单锚点生命周期铁律（防移动鼠标菜单秒消失）：
// MyGo 中 .Menu / .PopoverMenuButton / .ContextMenu 都会向当前响应式作用域注册 OnCleanup(t.close)；
// 若带弹出菜单的按钮位于由 hover 信号控制的 ui.Show 内，鼠标移出原行移向菜单会触发 OnHover(false) 立即销毁菜单。
// 因此任何 hover 条件的 ui.Show 内部严禁调用 .Menu/.ContextMenu，必须使用 PopoverMenuButtonOptions{Open: openSig}
// 并在 ui.Show 条件中显式引用同一个 openSig 保活。
func TestArchGuardHoverShowMenuLifetime(t *testing.T) {
	collectIdents := func(n ast.Node) map[string]bool {
		out := map[string]bool{}
		ast.Inspect(n, func(sub ast.Node) bool {
			if id, ok := sub.(*ast.Ident); ok {
				out[id.Name] = true
			}
			return true
		})
		return out
	}
	hasHoverIdent := func(idents map[string]bool) bool {
		for name := range idents {
			if strings.Contains(strings.ToLower(name), "hover") {
				return true
			}
		}
		return false
	}
	extractOpenSigIdent := func(call *ast.CallExpr) string {
		for _, arg := range call.Args {
			var found string
			ast.Inspect(arg, func(sub ast.Node) bool {
				kv, ok := sub.(*ast.KeyValueExpr)
				if !ok {
					return true
				}
				k, ok := kv.Key.(*ast.Ident)
				if !ok || k.Name != "Open" {
					return true
				}
				if v, ok := kv.Value.(*ast.Ident); ok && v.Name != "nil" {
					found = v.Name
					return false
				}
				return true
			})
			if found != "" {
				return found
			}
		}
		return ""
	}

	var violations []string
	walkInternalGoFiles(t, false, func(relPath, pkgImport string, file *ast.File, fset *token.FileSet) {
		// 记录同文件内调用了菜单触发器（.Menu / .PopoverMenuButton / .ContextMenu）的私有/方法 helper
		helperHasMenu := map[string]bool{}
		for _, decl := range file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				sc, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := sc.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch sel.Sel.Name {
				case "Menu", "PopoverMenuButton", "ContextMenu":
					helperHasMenu[fd.Name.Name] = true
					return false
				}
				return true
			})
		}

		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Show" {
				return true
			}
			pkgIdent, ok := sel.X.(*ast.Ident)
			if !ok || pkgIdent.Name != "ui" {
				return true
			}
			condIdents := collectIdents(call.Args[0])
			if !hasHoverIdent(condIdents) {
				return true
			}
			body := call.Args[1]
			ast.Inspect(body, func(sub ast.Node) bool {
				sc, ok := sub.(*ast.CallExpr)
				if !ok {
					return true
				}
				ssel, ok := sc.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pos := fset.Position(sc.Pos()).String()
				switch ssel.Sel.Name {
				case "Menu", "ContextMenu":
					violations = append(violations, pos+": hover-gated ui.Show must not mount ."+ssel.Sel.Name+"(...); use .PopoverMenuButton(build, ui.PopoverMenuButtonOptions{Open: openSig}) and keep ui.Show alive with openSig.Get()")
				case "PopoverMenuButton":
					openName := extractOpenSigIdent(sc)
					if openName == "" || !condIdents[openName] {
						violations = append(violations, pos+": hover-gated ui.Show .PopoverMenuButton must pass PopoverMenuButtonOptions{Open: openSig} where openSig is also tracked by the enclosing ui.Show condition")
					}
				default:
					if helperHasMenu[ssel.Sel.Name] {
						keptAlive := false
						for _, arg := range sc.Args {
							if id, ok := arg.(*ast.Ident); ok && id.Name != "nil" && condIdents[id.Name] {
								keptAlive = true
								break
							}
						}
						if !keptAlive {
							violations = append(violations, pos+": hover-gated ui.Show calls menu helper "+ssel.Sel.Name+" without passing a keep-alive openSig tracked in the ui.Show condition")
						}
					}
				}
				return true
			})
			return true
		})
	})

	if len(violations) > 0 {
		t.Fatalf("found %d hover-unmounted popover menu violations (moving mouse off row closes menu):\n%s", len(violations), strings.Join(violations, "\n"))
	}
}

// TestArchGuardInputDialogsMaskLocked 永久守卫含输入/编辑控件的模态弹窗防误关红线：
//  1. 除显式放行的只读速查/快速跳转面板外，任何 ui.Overlay 内（含同包辅助函数间接渲染）挂载输入或编辑器控件的弹窗
//     必须完整接入 uikit.NewDialogMaskLock + BindBackdrop + BindPanel + RenderHint；
//  2. 自动泛化匹配所有 *TextInput* / *TextArea* / *StyledInput* / *MultilineInput* / *SecretInput* / *FieldInput* / CodeEditor / editor.View，
//     防止命名变体（如 RenderStyledInputSigDynamicPassword）或间接辅助函数绕过检测。
func TestArchGuardInputDialogsMaskLocked(t *testing.T) {
	pkgFiles := map[string][]*ast.File{}
	var entries []internalGoFile
	fset, files, err := loadInternalGoFiles()
	if err != nil {
		t.Fatalf("load internal go files: %v", err)
	}
	for _, entry := range files {
		if entry.isTest || entry.parseErr != nil {
			continue
		}
		entries = append(entries, entry)
		pkgFiles[entry.pkgImport] = append(pkgFiles[entry.pkgImport], entry.file)
	}

	var violations []string
	for _, entry := range entries {
		violations = append(violations, auditInputDialogsMaskLocked(entry.relPath, entry.file, pkgFiles[entry.pkgImport], fset)...)
	}
	if len(violations) > 0 {
		t.Fatalf("found %d input dialogs missing complete DialogMaskLock wiring:\n%s", len(violations), strings.Join(violations, "\n"))
	}
}

func isDialogInputWidgetCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	name := sel.Sel.Name
	if pkg, ok := sel.X.(*ast.Ident); ok {
		if pkg.Name == "editor" && (name == "New" || name == "View") {
			return true
		}
		if pkg.Name == "ui" && (name == "Input" || name == "PasswordInput") {
			return true
		}
	}
	for _, token := range []string{"TextInput", "TextArea", "StyledInput", "MultilineInput", "SecretInput", "FieldInput", "CodeEditor"} {
		if strings.Contains(name, token) {
			return true
		}
	}
	return false
}

func dialogReceiverType(expr ast.Expr) string {
	switch x := expr.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.StarExpr:
		return dialogReceiverType(x.X)
	case *ast.IndexExpr:
		return dialogReceiverType(x.X)
	case *ast.IndexListExpr:
		return dialogReceiverType(x.X)
	}
	return ""
}

func dialogHelperName(expr ast.Expr) string {
	switch fn := expr.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		id, ok := fn.X.(*ast.Ident)
		if !ok || id.Obj == nil {
			return ""
		}
		if field, ok := id.Obj.Decl.(*ast.Field); ok {
			return dialogReceiverType(field.Type) + "." + fn.Sel.Name
		}
		if spec, ok := id.Obj.Decl.(*ast.ValueSpec); ok {
			return dialogReceiverType(spec.Type) + "." + fn.Sel.Name
		}
	}
	return ""
}

func auditInputDialogsMaskLocked(relPath string, file *ast.File, pkgFiles []*ast.File, fset *token.FileSet) []string {
	allowedSearchPopups := map[string]bool{
		"internal/drivers/terminal/theme/command_history_modal.go:RenderCommandHistoryModal": true,
		"internal/modules/cmd_guide/ui/drawer.go:renderCommandGuideDrawer":                   true,
		"internal/modules/code_workspace/ui/navigation.go:renderOutlineModal":                true,
		"internal/modules/code_workspace/ui/view.go:renderQuickOpenModal":                    true,
		"internal/modules/ssh/ui/view_ssh_pro_modals.go:renderSSHCommandPaletteContent":      true,
		"internal/shell/overlays.go:renderSheetWithMask":                                     true,
	}

	// 索引同包所有函数/方法体，用于递归穿透同包辅助渲染函数（如 renderScheduleEditor）
	pkgBodies := map[string]*ast.BlockStmt{}
	for _, pf := range pkgFiles {
		for _, decl := range pf.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			name := fd.Name.Name
			if fd.Recv != nil {
				name = dialogReceiverType(fd.Recv.List[0].Type) + "." + name
			}
			pkgBodies[name] = fd.Body
		}
	}

	var violations []string
	for _, decl := range file.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		if allowedSearchPopups[relPath+":"+fd.Name.Name] {
			continue
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Overlay" {
				return true
			}
			pkgIdent, ok := sel.X.(*ast.Ident)
			if !ok || pkgIdent.Name != "ui" {
				return true
			}

			var hasInput bool
			type bindings struct{ back, panel, hint bool }
			locks := map[*ast.Object]*bindings{}
			visited := map[*ast.BlockStmt]bool{}
			var scanNode func(node ast.Node)
			scanNode = func(node ast.Node) {
				if node == nil {
					return
				}
				ast.Inspect(node, func(sub ast.Node) bool {
					if assign, ok := sub.(*ast.AssignStmt); ok && len(assign.Rhs) == 1 {
						if init, ok := assign.Rhs[0].(*ast.CallExpr); ok {
							if sel, ok := init.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "NewDialogMaskLock" {
								if id, ok := assign.Lhs[0].(*ast.Ident); ok && id.Obj != nil {
									locks[id.Obj] = &bindings{}
								}
							}
						}
					}
					sc, ok := sub.(*ast.CallExpr)
					if !ok {
						return true
					}
					if ssel, ok := sc.Fun.(*ast.SelectorExpr); ok {
						switch ssel.Sel.Name {
						case "Overlay":
							if pkg, ok := ssel.X.(*ast.Ident); ok && pkg.Name == "ui" {
								return false
							}
						case "BindBackdrop", "BindPanel", "RenderHint":
							if id, ok := ssel.X.(*ast.Ident); ok {
								if lock := locks[id.Obj]; lock != nil {
									switch ssel.Sel.Name {
									case "BindBackdrop":
										lock.back = true
									case "BindPanel":
										lock.panel = true
									case "RenderHint":
										lock.hint = true
									}
								}
							}
						case "OnClick", "OnPointer", "OnSubmit", "OnDoubleClick", "OnPress", "OnKey", "OnTextKey",
							"RenderPillButton", "RenderPrimaryAction", "RenderDangerAction", "RenderIconButton", "RenderToggleChip":
							// 仅扫描视图渲染链，跳过按钮点击事件回调，避免把跳转/打开文件动作误判为弹窗内嵌编辑器
							scanNode(ssel.X)
							return false
						}
					}
					if isDialogInputWidgetCall(sc) {
						hasInput = true
					}
					if body := pkgBodies[dialogHelperName(sc.Fun)]; body != nil && !visited[body] {
						visited[body] = true
						scanNode(body)
					}
					return true
				})
			}
			scanNode(call.Args[0])

			if hasInput {
				missing := []string{"uikit.NewDialogMaskLock", "BindBackdrop", "BindPanel", "RenderHint"}
				for _, lock := range locks {
					var gaps []string
					if !lock.back {
						gaps = append(gaps, "BindBackdrop")
					}
					if !lock.panel {
						gaps = append(gaps, "BindPanel")
					}
					if !lock.hint {
						gaps = append(gaps, "RenderHint")
					}
					if len(gaps) < len(missing) {
						missing = gaps
					}
				}
				if len(missing) > 0 {
					pos := fset.Position(call.Pos()).String()
					violations = append(violations, pos+" ("+fd.Name.Name+"): input dialog ui.Overlay missing "+strings.Join(missing, ", "))
				}
			}
			return true
		})
	}
	return violations
}

// TestArchGuardInputDialogsMaskLockedRejectsRegressions 自测输入弹窗遮罩门禁，确保三类漏检均会被可靠拦截。
func TestArchGuardInputDialogsMaskLockedRejectsRegressions(t *testing.T) {
	auditSrc := func(src string) []string {
		t.Helper()
		fset := token.NewFileSet()
		pf, err := parser.ParseFile(fset, "sample_modal.go", src, 0)
		if err != nil {
			t.Fatalf("parse sample: %v", err)
		}
		return auditInputDialogsMaskLocked("internal/modules/demo/ui/sample_modal.go", pf, []*ast.File{pf}, fset)
	}

	t.Run("catches_dynamic_password_input_variant", func(t *testing.T) {
		src := `package demo
func renderA() {
	ui.Overlay(func() {
		uikit.RenderStyledInputSigDynamicPassword(p, "k", sig)
	})
}`
		if got := auditSrc(src); len(got) != 1 {
			t.Fatalf("expected 1 violation for RenderStyledInputSigDynamicPassword, got %v", got)
		}
	})

	t.Run("catches_indirect_helper_input", func(t *testing.T) {
		src := `package demo
func renderOuter() {
	ui.Overlay(func() {
		renderInnerEditor()
	})
}
func renderInnerEditor() {
	ui.TextInputBase(sig)
}`
		if got := auditSrc(src); len(got) != 1 {
			t.Fatalf("expected 1 violation for indirect helper input, got %v", got)
		}
	})

	t.Run("catches_partial_wiring_missing_BindBackdrop", func(t *testing.T) {
		src := `package demo
func renderPartial() {
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("k", uikit.DialogMaskLockOptions{})
		mask.RenderHint(p, 30)
		mask.BindPanel(panel)
		ui.TextInputBase(sig)
	})
}`
		got := auditSrc(src)
		if len(got) != 1 || !strings.Contains(got[0], "BindBackdrop") {
			t.Fatalf("expected BindBackdrop violation, got %v", got)
		}
	})

	for name, src := range map[string]string{
		"nested_overlay": `package demo
func render() {
	ui.Overlay(func() {
		ui.TextInputBase(sig)
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("inner", opts)
			mask.BindBackdrop(back)
			mask.BindPanel(panel)
			mask.RenderHint(p, 30)
		})
	})
}`,
		"shadowed_mask": `package demo
func render() {
	ui.Overlay(func() {
		ui.TextInputBase(sig)
		mask := uikit.NewDialogMaskLock("outer", opts)
		mask.BindBackdrop(back)
		ui.Column().Children(func() {
			mask := uikit.NewDialogMaskLock("other", opts)
			mask.BindPanel(panel)
			mask.RenderHint(p, 30)
		})
	})
}`,
		"same_method_name": `package demo
type Editor struct{}
type Other struct{}
func (m *Editor) render() { ui.Overlay(func() { m.body() }) }
func (m *Editor) body() { ui.TextInputBase(sig) }
func (m *Other) body() {
	mask := uikit.NewDialogMaskLock("unrelated", opts)
	mask.BindBackdrop(back)
	mask.BindPanel(panel)
	mask.RenderHint(p, 30)
}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got := auditSrc(src); len(got) != 1 {
				t.Fatalf("expected one unprotected input overlay, got %v", got)
			}
		})
	}

	t.Run("allows_complete_wiring", func(t *testing.T) {
		src := `package demo
func renderOK() {
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("k", uikit.DialogMaskLockOptions{})
		mask.BindBackdrop(back)
		mask.RenderHint(p, 30)
		mask.BindPanel(panel)
		renderInnerEditor()
	})
}
func renderInnerEditor() {
	uikit.RenderStyledInputSigDynamicPassword(p, "k", sig)
}`
		if got := auditSrc(src); len(got) != 0 {
			t.Fatalf("expected 0 violations for complete wiring, got %v", got)
		}
	})
}
