package termkit

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseTerminalChainComplexCompositionAndEscapedSemicolon(t *testing.T) {
	raw := `nt -p "PowerShell 7" -d "D:\code\my app" --title "API Server" --tabColor #2563eb --elevate -- pwsh -NoLogo -c "echo a; echo b" ; sp -V -s 0.4 -D -- bash -c echo1\;echo2 ; mf left ; swap-pane right ; mp -t 1 ; ft -t 0 ; quake`
	tokens := SplitTerminalChainString(raw)
	cmds, err := ParseTerminalChain(tokens)
	if err != nil {
		t.Fatalf("ParseTerminalChain failed: %v (tokens=%#v)", err, tokens)
	}
	if len(cmds) != 7 {
		t.Fatalf("expected 7 commands, got %d: %+v", len(cmds), cmds)
	}

	// #1 new-tab
	c0 := cmds[0]
	if c0.Kind != ChainActionNewTab || c0.Profile != "PowerShell 7" || c0.Dir != `D:\code\my app` ||
		c0.Title != "API Server" || c0.TabColor != "#2563EB" || !c0.Elevate {
		t.Fatalf("unexpected cmd[0]: %+v", c0)
	}
	wantCmd0 := []string{"pwsh", "-NoLogo", "-c", "echo a; echo b"}
	if !reflect.DeepEqual(c0.Command, wantCmd0) {
		t.Fatalf("cmd[0].Command = %#v, want %#v", c0.Command, wantCmd0)
	}

	// #2 split-pane（验证 \; 转义不拆分子命令并还原字面分号）
	c1 := cmds[1]
	if c1.Kind != ChainActionSplitPane || c1.SplitDir != "vertical" || !almostEqual32(c1.SplitSize, 0.4) || !c1.Duplicate {
		t.Fatalf("unexpected cmd[1]: %+v", c1)
	}
	wantCmd1 := []string{"bash", "-c", "echo1;echo2"}
	if !reflect.DeepEqual(c1.Command, wantCmd1) {
		t.Fatalf("cmd[1].Command = %#v, want %#v", c1.Command, wantCmd1)
	}

	// #3 move-focus
	if cmds[2].Kind != ChainActionMoveFocus || cmds[2].FocusDir != "left" {
		t.Fatalf("unexpected cmd[2]: %+v", cmds[2])
	}
	// #4 swap-pane
	if cmds[3].Kind != ChainActionSwapPane || cmds[3].FocusDir != "right" {
		t.Fatalf("unexpected cmd[3]: %+v", cmds[3])
	}
	// #5 move-pane
	if cmds[4].Kind != ChainActionMovePane || cmds[4].TargetIdx != 1 {
		t.Fatalf("unexpected cmd[4]: %+v", cmds[4])
	}
	// #6 focus-tab
	if cmds[5].Kind != ChainActionFocusTab || cmds[5].TargetIdx != 0 {
		t.Fatalf("unexpected cmd[5]: %+v", cmds[5])
	}
	// #7 quake
	if cmds[6].Kind != ChainActionQuake {
		t.Fatalf("unexpected cmd[6]: %+v", cmds[6])
	}

	// 验证摘要预览包含核心语义
	summary := FormatChainSummary(cmds)
	for _, wantSub := range []string{"new-tab(", "split-pane(V, 40%, dup", "move-focus(left)", "swap-pane(right)", "move-pane(#1)", "focus-tab(#0)", "quake"} {
		if !strings.Contains(summary, wantSub) {
			t.Fatalf("FormatChainSummary missing %q: %s", wantSub, summary)
		}
	}
}

func TestParseTerminalChainImplicitNewTabAndDirectArgsSemicolon(t *testing.T) {
	// 无显式子命令时默认 new-tab
	cmds, err := ParseTerminalChain([]string{"-p", "Ubuntu-24.04", "--startingDirectory", "/home/ssx", "--", "bash", "-c", `ls\;pwd`, ";", "sp", "-H", "-s", "0.35"})
	if err != nil {
		t.Fatalf("ParseTerminalChain failed: %v", err)
	}
	if len(cmds) != 2 {
		t.Fatalf("expected 2 commands, got %d", len(cmds))
	}
	if cmds[0].Kind != ChainActionNewTab || cmds[0].Profile != "Ubuntu-24.04" || cmds[0].Dir != "/home/ssx" {
		t.Fatalf("unexpected implicit new-tab: %+v", cmds[0])
	}
	if !reflect.DeepEqual(cmds[0].Command, []string{"bash", "-c", "ls;pwd"}) {
		t.Fatalf("expected escaped semicolon in direct args preserved, got %#v", cmds[0].Command)
	}
	if cmds[1].Kind != ChainActionSplitPane || cmds[1].SplitDir != "horizontal" || !almostEqual32(cmds[1].SplitSize, 0.35) {
		t.Fatalf("unexpected split-pane cmd: %+v", cmds[1])
	}

	// 紧贴单词的未转义分号也要正确拆分
	cmds2, err := ParseTerminalChain(SplitTerminalChainString(`nt -p pwsh;sp -V`))
	if err != nil || len(cmds2) != 2 || cmds2[0].Profile != "pwsh" || cmds2[1].SplitDir != "vertical" {
		t.Fatalf("attached semicolon parse failed: cmds=%+v err=%v", cmds2, err)
	}
}

func TestParseTerminalChainRejectsInvalidArgsPrecisely(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantSub string
	}{
		{"only_semicolon", []string{";"}, "empty"},
		{"unknown_flag_new_tab", []string{"nt", "--bogus"}, "unknown flag"},
		{"split_flag_on_new_tab", []string{"nt", "-H"}, "unknown flag"},
		{"missing_profile_value", []string{"nt", "-p"}, "requires a value"},
		{"invalid_tab_color", []string{"nt", "--tabColor", "not-a-color"}, "tabColor"},
		{"conflicting_split_dir", []string{"sp", "-H", "-V"}, "conflicting split"},
		{"split_size_too_small", []string{"sp", "-s", "0.05"}, "split size"},
		{"split_size_too_large", []string{"sp", "--size", "0.95"}, "split size"},
		{"split_size_nan", []string{"sp", "-s", "NaN"}, "split size"},
		{"focus_tab_missing_target", []string{"ft"}, "requires"},
		{"focus_tab_negative_index", []string{"ft", "-t", "-1"}, "tab index"},
		{"move_focus_invalid_dir", []string{"mf", "diagonal"}, "invalid direction"},
		{"move_focus_missing_dir", []string{"mf"}, "requires a direction"},
		{"swap_pane_invalid_dir", []string{"swap-pane", "center"}, "invalid direction"},
		{"move_pane_missing_target", []string{"mp"}, "requires"},
		{"move_pane_bad_target", []string{"mp", "-t", "abc"}, "tab index"},
		{"quake_unknown_flag", []string{"quake", "--bad"}, "unknown flag"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmds, err := ParseTerminalChain(tc.args)
			if err == nil {
				t.Fatalf("expected error containing %q, got cmds=%+v", tc.wantSub, cmds)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantSub)) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}
