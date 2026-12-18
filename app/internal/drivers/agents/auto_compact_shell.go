package registry

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	"mvdan.cc/sh/v3/syntax"
)

type rcFileBaseline struct {
	existed bool
	content string
}

type plannedRCWrite struct {
	path    string
	existed bool
	updated string
}

var compactStartupFiles = []string{".bash_profile", ".bash_login", ".profile", ".bashrc", ".zshenv", ".zprofile", ".zshrc", ".zlogin"}

func shellInterpreterForRC(rcPath string) string {
	switch filepath.Base(rcPath) {
	case ".zshrc", ".zprofile", ".zshenv", ".zlogin":
		return "zsh"
	case ".bashrc", ".bash_profile", ".bash_login":
		return "bash"
	default:
		return "sh"
	}
}

func loginShell(env envscan.Environment) (string, error) {
	home := env.HomeDir
	if home == "" {
		return "", i18n.NewError("t_err_auto_compact_home_missing", "Target home directory unavailable.", nil, nil)
	}
	root := wslUNCRootFromHome(home)
	if root == "" {
		root = filepath.Dir(home)
		if filepath.Base(root) == "home" {
			root = filepath.Dir(root)
		}
	}
	rel, err := filepath.Rel(root, home)
	if err != nil {
		return "", err
	}
	posixHome := "/" + filepath.ToSlash(rel)
	raw, err := os.ReadFile(filepath.Join(root, "etc", "passwd"))
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		fields := strings.Split(strings.TrimSpace(line), ":")
		if len(fields) == 7 && fields[5] == posixHome {
			switch name := filepath.Base(fields[6]); name {
			case "bash", "zsh", "sh":
				return name, nil
			case "dash":
				return "sh", nil
			default:
				return "", fmt.Errorf("unsupported login shell %q", name)
			}
		}
	}
	return "", fmt.Errorf("login shell not found for %s", posixHome)
}

func readRC(path string) (rcFileBaseline, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return rcFileBaseline{}, nil
	}
	if err != nil {
		return rcFileBaseline{}, err
	}
	return rcFileBaseline{true, string(raw)}, nil
}

func captureAutoCompactRCBaselines(env envscan.Environment) (map[string]rcFileBaseline, error) {
	files := make(map[string]rcFileBaseline, len(compactStartupFiles))
	for _, name := range compactStartupFiles {
		rc, err := readRC(env.JoinHome(name))
		if err != nil {
			return nil, err
		}
		files[name] = rc
	}
	return files, nil
}

// Bash 登录时仅读取第一个存在的登录文件。交互式非登录终端另读 .bashrc。
func shellEntrypoints(shell string, files map[string]rcFileBaseline) []string {
	switch shell {
	case "bash":
		for _, name := range []string{".bash_profile", ".bash_login"} {
			if files[name].existed {
				return []string{name, ".bashrc"}
			}
		}
		return []string{".profile", ".bashrc"}
	case "zsh":
		return []string{".zprofile", ".zshrc"}
	default:
		return []string{".profile"}
	}
}

func shellAutoCompactValue(env envscan.Environment, key string, files map[string]rcFileBaseline) (string, error) {
	shell, err := loginShell(env)
	if err != nil {
		return "", err
	}
	// 发现扫描只读生效候选。打开编辑器时使用已加载的同一份基线。
	order := []string{".profile"}
	switch shell {
	case "bash":
		order = []string{".bash_profile", ".bash_login", ".profile", ".bashrc"}
	case "zsh":
		order = []string{".zlogin", ".zshrc", ".zprofile", ".zshenv"}
	}
	loginFound := false
	for _, name := range order {
		if shell == "bash" && loginFound && name != ".bashrc" {
			continue
		}
		rc := files[name]
		if files == nil {
			rc, err = readRC(env.JoinHome(name))
			if err != nil {
				return "", err
			}
		}
		if !rc.existed {
			continue
		}
		loginFound = true
		if !strings.Contains(rc.content, key) {
			continue
		}
		state, err := inspectShellRC(name, rc.content, key)
		if err != nil {
			return "", err
		}
		if state.exported {
			return state.value, nil
		}
		if state.unset {
			return "", nil
		}
	}
	return "", nil
}

func planAutoCompactRCWrites(env envscan.Environment, key, value string, baselines map[string]rcFileBaseline) ([]plannedRCWrite, error) {
	shell, err := loginShell(env)
	if err != nil {
		return nil, err
	}
	current, err := captureAutoCompactRCBaselines(env)
	if err != nil {
		return nil, err
	}
	primary := shellEntrypoints(shell, current)
	var plans []plannedRCWrite
	for _, name := range compactStartupFiles {
		rc := current[name]
		if base, ok := baselines[name]; ok && base != rc {
			return nil, i18n.NewError("t_agents_drawer_external_modified", "Config file changed externally. Reload from disk before saving.", nil, nil)
		}
		required := name == primary[0] || (len(primary) == 2 && name == primary[1])
		if !strings.Contains(rc.content, key) && (!required || value == "") {
			continue
		}
		path := env.JoinHome(name)
		state, err := inspectShellRC(path, rc.content, key)
		if err != nil {
			return nil, err
		}
		if !required && len(state.remove) == 0 && !state.exported {
			continue
		}
		updated, err := state.patch(path, key, value)
		if err != nil {
			return nil, err
		}
		if updated == rc.content {
			continue
		}
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			return nil, fmt.Errorf("refusing to replace non-regular shell file %s", path)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err := validateAutoCompactShellSyntax(env, path, rc.content, updated); err != nil {
			return nil, shellSyntaxError(path, err)
		}
		plans = append(plans, plannedRCWrite{path, rc.existed, updated})
	}
	return plans, nil
}

func shellSyntaxError(path string, err error) error {
	return i18n.NewError("t_err_auto_compact_shell_syntax", "Refusing to write {file}: shell syntax check failed.", i18n.Args{"file": filepath.Base(path)}, err)
}

func managedBlockBegin(key string) string { return "# >>> AgentDeck auto-compact: " + key + " >>>" }
func managedBlockEnd(key string) string   { return "# <<< AgentDeck auto-compact: " + key + " <<<" }

type shellRCState struct {
	lines    []string
	remove   map[int]bool
	value    string
	exported bool
	unset    bool
	complex  bool
}

// 仅在语法树确认是顶层独立导出时才允许删除整行。保留源文件的其余字节。
func inspectShellRC(path, src, key string) (shellRCState, error) {
	state := shellRCState{lines: strings.SplitAfter(src, "\n"), remove: map[int]bool{}}
	lang := syntax.LangBash
	if shellInterpreterForRC(path) == "zsh" {
		lang = syntax.LangZsh
	}
	tree, err := syntax.NewParser(syntax.Variant(lang), syntax.KeepComments(true)).Parse(strings.NewReader(src), path)
	if err != nil {
		return state, shellSyntaxError(path, err)
	}
	comments := map[int]string{}
	collect := func(cs []syntax.Comment) {
		for _, c := range cs {
			i := int(c.Pos().Line()) - 1
			if tr := strings.TrimSpace(state.lines[i]); tr == strings.TrimSpace("#"+c.Text) {
				comments[i] = tr
			}
		}
	}
	collect(tree.Last)
	for _, stmt := range tree.Stmts {
		collect(stmt.Comments)
		switch cmd := stmt.Cmd.(type) {
		case *syntax.DeclClause:
			if cmd.Variant.Value != "export" {
				continue
			}
			for _, a := range cmd.Args {
				if a.Name == nil || a.Name.Value != key {
					continue
				}
				state.exported = true
				if a.Naked {
					state.complex = true
					continue
				}
				val, literal := shellLiteral(a)
				state.value = val
				i := int(stmt.Pos().Line()) - 1
				if literal && len(cmd.Args) == 1 && len(cmd.Assigns) == 0 && len(stmt.Redirs) == 0 &&
					!stmt.Negated && !stmt.Background && !stmt.Semicolon.IsValid() && stmt.Pos().Line() == stmt.End().Line() &&
					strings.TrimSpace(state.lines[i]) == src[stmt.Pos().Offset():stmt.End().Offset()] {
					state.remove[i] = true
				} else {
					state.complex = true
				}
			}
		case *syntax.CallExpr:
			if len(cmd.Args) != 0 {
				if cmd.Args[0].Lit() == "unset" {
					for _, arg := range cmd.Args[1:] {
						if arg.Lit() == key {
							state.value, state.exported, state.unset = "", false, true
						}
					}
				}
				continue
			}
			for _, a := range cmd.Assigns {
				if a.Name != nil && a.Name.Value == key {
					state.value, _ = shellLiteral(a)
				}
			}
		default:
			syntax.Walk(stmt, func(n syntax.Node) bool {
				if d, ok := n.(*syntax.DeclClause); ok && d.Variant.Value == "export" {
					for _, a := range d.Args {
						if a.Name != nil && a.Name.Value == key {
							state.complex = true
						}
					}
				}
				return true
			})
		}
	}
	for i, comment := range comments {
		switch comment {
		case managedBlockBegin(key):
			if !state.remove[i+1] || comments[i+2] != managedBlockEnd(key) {
				return state, shellSyntaxError(path, errors.New("incomplete auto-compact block"))
			}
			state.remove[i], state.remove[i+2] = true, true
		case managedBlockEnd(key):
			if comments[i-2] != managedBlockBegin(key) {
				return state, shellSyntaxError(path, errors.New("unexpected auto-compact block end"))
			}
		default:
			if state.remove[i+1] && (comment == autoCompactShellComment || comment == "# Antigravity CLI auto-compaction threshold (sweet spot below ~740K-774K cache-miss cliff)") {
				state.remove[i] = true
			}
		}
	}
	return state, nil
}

func shellLiteral(a *syntax.Assign) (string, bool) {
	if a.Array != nil || a.Index != nil || a.Append {
		return "", false
	}
	if a.Value == nil {
		return "", true
	}
	if len(a.Value.Parts) != 1 {
		return "", false
	}
	switch v := a.Value.Parts[0].(type) {
	case *syntax.Lit:
		return v.Value, true
	case *syntax.SglQuoted:
		return v.Value, !v.Dollar
	case *syntax.DblQuoted:
		if len(v.Parts) == 0 {
			return "", true
		}
		if len(v.Parts) == 1 {
			if lit, ok := v.Parts[0].(*syntax.Lit); ok {
				return lit.Value, true
			}
		}
	}
	return "", false
}

func (s shellRCState) patch(path, key, value string) (string, error) {
	if value == "" && s.complex {
		return "", i18n.NewError("t_err_auto_compact_shell_complex", "Cannot safely remove {key} in {file}.", i18n.Args{"file": filepath.Base(path), "key": key}, nil)
	}
	var b strings.Builder
	for i, line := range s.lines {
		if !s.remove[i] {
			b.WriteString(line)
		}
	}
	if value != "" {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s\nexport %s=\"%s\"\n%s\n", managedBlockBegin(key), key, value, managedBlockEnd(key))
	}
	return b.String(), nil
}
