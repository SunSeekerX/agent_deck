package termtheme

import (
	"fmt"
	"testing"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

func TestRenderCommandHistoryModalReactivityAndSelection(t *testing.T) {
	prevLoc := i18n.Active()
	defer i18n.SetActive(prevLoc)
	i18n.SetActive("zh-Hans")

	st := &CommandHistoryModalState{}
	st.ResetForOpen("sess-1", "pane-1", "PowerShell · agent_deck", `D:\code\ssx\agent_deck`, "pwsh")
	st.GlobalLoading = false
	st.GlobalEntries = []termkit.CommandHistoryEntry{
		{Command: "git log --oneline -n 10"},
		{Command: "npm run build"},
	}

	var rev uikit.Rev
	var selectedCmd string
	var selectedExec bool
	var closed bool
	var copiedCmd string

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		RenderCommandHistoryModal(pDark, CommandHistoryModalProps{
			KeyPrefix: "test-hist",
			State:     st,
			TrackRev:  func() { _ = rev.Get() },
			WindowMarks: func() []termkit.CommandMark {
				return []termkit.CommandMark{
					{Command: "go test ./internal/drivers/terminal/kit"},
					{Command: "git status -sb"},
				}
			},
			DirEntries: func() []termkit.CommandHistoryEntry {
				return []termkit.CommandHistoryEntry{
					{Command: "git status -sb"},
					{Command: "go vet ./..."},
				}
			},
			StoreGlobalEntries: func() []termkit.CommandHistoryEntry {
				return []termkit.CommandHistoryEntry{
					{Command: "docker ps -a"},
				}
			},
			OnClose: func() {
				closed = true
				st.Close()
				rev.Bump()
			},
			OnSelect: func(command string, execute bool) {
				selectedCmd = command
				selectedExec = execute
				st.Close()
				rev.Bump()
			},
			OnCopy: func(command string) {
				copiedCmd = command
			},
		})
	}, 1100, 720)

	tt.Frame()
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reactive reads in RenderCommandHistoryModal, got %d: %v", len(got), got)
	}

	// 验证输入框中直接按 Enter 回填第一条（本窗口最新命令 "git status -sb"）且不执行
	tt.KeyPress(0, ui.KeyEnter)
	tt.Frame()
	if selectedCmd != "git status -sb" || selectedExec {
		t.Fatalf("Enter select = (%q, exec=%v), want (\"git status -sb\", exec=false)", selectedCmd, selectedExec)
	}

	// 重新打开并用 Shift+Enter 执行第二条（先按 Down 选到 "go test ..."）
	selectedCmd, selectedExec = "", false
	st.ResetForOpen("sess-1", "pane-1", "PowerShell · agent_deck", `D:\code\ssx\agent_deck`, "pwsh")
	st.GlobalLoading = false
	rev.Bump()
	tt.Frame()

	tt.KeyPress(0, ui.KeyDown)
	tt.Frame()
	tt.KeyPress(ui.Shift, ui.KeyEnter)
	tt.Frame()
	if selectedCmd != "go test ./internal/drivers/terminal/kit" || !selectedExec {
		t.Fatalf("Down+Shift+Enter select = (%q, exec=%v), want (\"go test ./internal/drivers/terminal/kit\", exec=true)", selectedCmd, selectedExec)
	}

	// 重新打开并用 Esc 关闭
	closed = false
	st.ResetForOpen("sess-1", "pane-1", "PowerShell · agent_deck", `D:\code\ssx\agent_deck`, "pwsh")
	st.GlobalLoading = false
	rev.Bump()
	tt.Frame()
	tt.KeyPress(0, ui.KeyEscape)
	tt.Frame()
	if !closed || st.Open {
		t.Fatalf("Escape did not close modal: closed=%v open=%v", closed, st.Open)
	}
	_ = copiedCmd
}

func TestCommandHistoryModalEnvIsolationAndScrollWrapSelection(t *testing.T) {
	prevLoc := i18n.Active()
	defer i18n.SetActive(prevLoc)
	i18n.SetActive("zh-Hans")

	st := &CommandHistoryModalState{}
	// 1. 从 PowerShell 窗口切换到 Bash 窗口，ResetForOpenWithEnv 必须立即清空上一窗口的 GlobalEntries
	st.ResetForOpenWithEnv("sess-ps", "pane-ps", "PowerShell", `D:\code`, "pwsh", false, "")
	st.GlobalEntries = []termkit.CommandHistoryEntry{{Command: "Get-Process"}}
	st.GlobalLoading = false

	st.ResetForOpenWithEnv("sess-bash", "pane-bash", "WSL Bash", `/home/ssx`, "bash", true, "Ubuntu-24.04")
	if len(st.GlobalEntries) != 0 {
		t.Fatalf("switching window/env must clear previous GlobalEntries, got %+v", st.GlobalEntries)
	}

	// 2. 65 条记录下从第 0 条按 Up 绕回选中第 64 条，虚拟列表同步滚动且按 Enter 命中最后一条
	marks := make([]termkit.CommandMark, 65)
	for i := 0; i < 65; i++ {
		marks[i] = termkit.CommandMark{Command: fmt.Sprintf("cmd-%02d", i)}
	}
	st.GlobalLoading = false

	var rev uikit.Rev
	var picked string
	var pickedExec bool
	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		RenderCommandHistoryModal(pDark, CommandHistoryModalProps{
			KeyPrefix:   "test-scroll-hist",
			State:       st,
			TrackRev:    func() { _ = rev.Get() },
			WindowMarks: func() []termkit.CommandMark { return marks },
			OnClose:     func() { st.Close(); rev.Bump() },
			OnSelect: func(command string, execute bool) {
				picked = command
				pickedExec = execute
				st.Close()
				rev.Bump()
			},
		})
	}, 1100, 720)

	tt.Frame()
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reactive reads, got %v", got)
	}
	// 最新命令 cmd-64 在索引 0；按 Up 绕回最老命令 cmd-00（索引 64）
	tt.KeyPress(0, ui.KeyUp)
	tt.Frame()
	if st.SelectedIdx != 64 {
		t.Fatalf("SelectedIdx after Up wrap = %d, want 64", st.SelectedIdx)
	}
	tt.KeyPress(0, ui.KeyEnter)
	tt.Frame()
	if picked != "cmd-00" || pickedExec {
		t.Fatalf("Enter after Up wrap = (%q, exec=%v), want (cmd-00, false)", picked, pickedExec)
	}
}

func TestHistorySelectionSurvivesNativeHistoryLoad(t *testing.T) {
	st := new(CommandHistoryModalState)
	st.ResetForOpen("s1", "p1", "test", "", "pwsh")
	var rev uikit.Rev
	selected := ""
	tt := ui.NewTester(func() {
		RenderCommandHistoryModal(uikit.PaletteFor(true), CommandHistoryModalProps{State: st, TrackRev: rev.Track,
			StoreGlobalEntries: func() []termkit.CommandHistoryEntry {
				return []termkit.CommandHistoryEntry{{Command: "git local status"}, {Command: "general staging"}}
			},
			OnSelect: func(c string, b bool) { selected = c }})
	}, 1100, 720)
	tt.Frame()
	tt.Type("gsta")
	tt.Frame()
	tt.Frame()
	tt.KeyPress(0, ui.KeyDown)
	tt.Frame()
	tt.Frame()
	if !tt.HasExactText("sta") {
		t.Fatal("missing fuzzy selection highlighting")
	}
	st.GlobalEntries = []termkit.CommandHistoryEntry{{Command: "gsta"}, {Command: "git status"}}
	st.GlobalLoading = false
	rev.Bump()
	tt.Frame()
	tt.Frame()
	tt.KeyPress(ui.Shift, ui.KeyEnter)
	tt.Frame()
	if selected != "git local status" || st.SelectedIdx != 3 {
		t.Fatalf("selection changed to %q at %d", selected, st.SelectedIdx)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatal(got)
	}
}
