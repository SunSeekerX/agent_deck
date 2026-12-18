package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/modules/compare"
)

type parsedCompareCLI struct {
	BCScript    bool
	Headless    bool
	ExitCode    int
	BCQuick     bool
	BCMode      string
	QuickMode   bool
	QuickRules  bool
	ScriptPath  string
	SelectLeft  bool
	WithLeft    bool
	DataDir     string
	ConfigPath  string
	Portable    bool
	UseRealData bool
	Demo        bool
	Theme       string
	Lang        string
	LogLevel    string
	Payload     host.CompareRoutePayload
	ScriptArgs  []string
}

func parseCompareCLIArgs(args []string, workingDir string) (parsedCompareCLI, error) {
	var out parsedCompareCLI
	var (
		kindStr   string
		mergeFlag bool
		syncFlag  bool
		clipFlag  bool
		leftFlag  string
		rightFlag string
		baseFlag  string
		outFlag   string
	)
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.BoolVar(&out.Demo, "demo", false, "")
	fs.BoolVar(&out.Portable, "portable", false, "")
	fs.BoolVar(&out.UseRealData, "real-data", false, "")
	fs.StringVar(&out.DataDir, "data-dir", "", "")
	fs.StringVar(&out.ConfigPath, "config", "", "")
	fs.StringVar(&out.Theme, "theme", "", "")
	fs.StringVar(&out.Lang, "lang", "", "")
	fs.StringVar(&out.LogLevel, "log-level", "", "")

	fs.BoolVar(&out.QuickMode, "quick", false, "Headless quick compare returning exit code 0=same, 1=diff, 2=error")
	fs.BoolVar(&out.QuickRules, "rules", false, "Use rules-based text comparison in --quick mode")
	fs.StringVar(&out.ScriptPath, "script", "", "Execute Beyond Compare-compatible script file headlessly")
	fs.BoolVar(&mergeFlag, "merge", false, "Open 3-way merge session (left right [base] [output])")
	fs.BoolVar(&syncFlag, "sync", false, "Open folder sync session")
	fs.BoolVar(&clipFlag, "clipboard", false, "Open clipboard text compare")
	fs.BoolVar(&out.SelectLeft, "select-left", false, "Record path as left side for Windows Explorer context compare")
	fs.BoolVar(&out.WithLeft, "with-left", false, "Compare path against previously selected left side")
	fs.StringVar(&kindStr, "kind", "", "Explicit session kind (folder|folder_merge|folder_sync|text|text_merge|table|hex|picture|mp3|version|registry|patch)")
	fs.StringVar(&leftFlag, "left", "", "")
	fs.StringVar(&rightFlag, "right", "", "")
	fs.StringVar(&baseFlag, "base", "", "")
	fs.StringVar(&outFlag, "output", "", "")

	// Process BC switches before flag.Parse stops at the first path. Never
	// reinterpret a flag value or a script argument as a command.
	var positional, hasScript bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if mode, ok := bcQuickSwitch(arg); ok {
			if out.BCQuick {
				return out, fmt.Errorf("duplicate quick comparison switch")
			}
			out.BCQuick, out.BCMode = true, mode
			args = append(append([]string(nil), args[:i]...), args[i+1:]...)
			i--
			continue
		}
		if positional {
			if arg == "--quick" || arg == "-quick" || arg == "--script" || arg == "-script" {
				return out, fmt.Errorf("place %s before file paths", arg)
			}
			continue
		}
		if strings.HasPrefix(arg, "@") && len(arg) > 1 {
			out.BCScript = true
			hasScript = true
			args = append(append([]string(nil), args[:i]...), append([]string{"--script=" + arg[1:], "--"}, args[i+1:]...)...)
			break
		}
		if !strings.HasPrefix(arg, "-") {
			positional = true
			continue
		}
		key, _, assigned := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if key == "script" {
			hasScript = true
			break
		}
		if f := fs.Lookup(key); f != nil && !assigned {
			if b, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !b.IsBoolFlag() {
				i++
			}
		}
	}
	if err := fs.Parse(args); err != nil {
		return out, err
	}

	out.QuickMode = out.QuickMode || out.BCQuick
	if (hasScript && (strings.TrimSpace(out.ScriptPath) == "" || out.QuickMode)) ||
		(out.SelectLeft && out.WithLeft) || ((out.SelectLeft || out.WithLeft) && (out.QuickMode || hasScript)) {
		return out, fmt.Errorf("invalid or incompatible comparison modes")
	}
	pos := fs.Args()
	resolveArg := func(raw string) string {
		s := strings.Trim(strings.TrimSpace(raw), `"`)
		if s == "" {
			return ""
		}
		ep := compare.ParseEndpoint(s)
		if (ep.Kind == compare.EndpointLocal || ep.Kind == compare.EndpointArchive || ep.Kind == compare.EndpointSnapshot || ep.Kind == compare.EndpointRegistry && !compare.IsRegistryRootPath(s)) && workingDir != "" && !filepath.IsAbs(s) {
			return filepath.Join(workingDir, s)
		}
		return s
	}

	if out.ScriptPath != "" {
		out.ScriptPath = resolveArg(out.ScriptPath)
		out.ScriptArgs = append([]string(nil), pos...)
		out.Headless = true
		return out, nil
	}

	if leftFlag != "" {
		out.Payload.Left = resolveArg(leftFlag)
	}
	if rightFlag != "" {
		out.Payload.Right = resolveArg(rightFlag)
	}
	if baseFlag != "" {
		out.Payload.Base = resolveArg(baseFlag)
	}
	if outFlag != "" {
		out.Payload.Output = resolveArg(outFlag)
	}
	if (out.SelectLeft || out.WithLeft) && (len(pos) > 1 || len(pos) == 1 && leftFlag != "" || rightFlag != "" || baseFlag != "" || outFlag != "") {
		return out, fmt.Errorf("Explorer compare requires one path")
	}
	for _, p := range pos {
		rp := resolveArg(p)
		switch {
		case out.Payload.Left == "":
			out.Payload.Left = rp
		case out.Payload.Right == "":
			out.Payload.Right = rp
		case out.Payload.Base == "":
			out.Payload.Base = rp
		case out.Payload.Output == "":
			out.Payload.Output = rp
		default:
			return out, fmt.Errorf("too many comparison paths")
		}
	}

	if (out.SelectLeft || out.WithLeft) && out.Payload.Left == "" {
		return out, fmt.Errorf("Explorer compare requires one path")
	}
	if out.QuickMode && (out.Payload.Base != "" || out.Payload.Output != "" || mergeFlag || syncFlag || clipFlag) {
		return out, fmt.Errorf("quick compare requires exactly two input paths")
	}
	out.Payload.Clipboard = clipFlag
	out.Payload.SelectLeft = out.SelectLeft
	switch {
	case kindStr != "":
		out.Payload.SessionKind = kindStr
	case mergeFlag:
		if compare.DetectSessionKind(out.Payload.Left, out.Payload.Right) == compare.SessionFolder {
			out.Payload.SessionKind = string(compare.SessionFolderMerge)
		} else {
			out.Payload.SessionKind = string(compare.SessionTextMerge)
		}
	case syncFlag:
		out.Payload.SessionKind = string(compare.SessionFolderSync)
	default:
		out.Payload.SessionKind = string(compare.SessionAuto)
	}

	if out.BCQuick || out.QuickMode {
		out.Headless = true
	}
	return out, nil
}

func runHeadlessCompareCLI(parsed parsedCompareCLI) int {
	if parsed.BCQuick {
		res := compare.BCQuickCompare(context.Background(), parsed.Payload.Left, parsed.Payload.Right, parsed.BCMode, compare.VFSOpenOptions{})
		fmt.Println(res.Summary)
		return res.ExitCode
	}
	if parsed.ScriptPath != "" {
		raw, err := os.ReadFile(parsed.ScriptPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			if parsed.BCScript {
				return 105
			}
			return compare.QuickExitError
		}
		res := compare.RunScript(context.Background(), string(raw), parsed.ScriptArgs, compare.VFSOpenOptions{}, func(ln compare.ScriptLogLine) {
			fmt.Fprintf(os.Stdout, "[%s] %s\n", strings.ToUpper(ln.Level), ln.Message)
		})
		if res.ErrorMessage != "" {
			fmt.Fprintln(os.Stderr, res.ErrorMessage)
		}
		if parsed.BCScript && res.ExitCode != 0 {
			if res.ExitCode == 2 {
				return 106
			}
			return 107
		}
		return res.ExitCode
	}
	mode := compare.ContentBinary
	if parsed.QuickRules {
		mode = compare.ContentRules
	}
	qc := compare.QuickCompare(context.Background(), parsed.Payload.Left, parsed.Payload.Right, mode, compare.DefaultTextRuleConfig(), compare.VFSOpenOptions{})
	fmt.Println(qc.Summary)
	return qc.ExitCode
}

func resolveCompareWithLeftPayload(parsed *parsedCompareCLI, isDev bool) (handledHeadless bool) {
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{
		DataDir:       strings.TrimSpace(parsed.DataDir),
		ConfigPath:    strings.TrimSpace(parsed.ConfigPath),
		ForcePortable: parsed.Portable,
		DevMode:       isDev,
		UseRealData:   parsed.UseRealData,
	})
	fail := func(err error) bool {
		fmt.Fprintln(os.Stderr, compare.SafeLabel(err.Error()))
		parsed.ExitCode = compare.QuickExitError
		return true
	}
	if err != nil {
		return fail(err)
	}
	if parsed.SelectLeft {
		if err := compare.SavePendingLeftPath(layout.Root, parsed.Payload.Left); err != nil {
			return fail(err)
		}
		return true
	}
	if parsed.WithLeft {
		prevLeft := compare.LoadPendingLeftPath(layout.Root)
		if prevLeft == "" {
			return fail(fmt.Errorf("no left path selected"))
		}
		parsed.Payload.Right = parsed.Payload.Left
		parsed.Payload.Left = prevLeft
	}
	return false
}

func parseComparePayloadFromSecondInstance(argv []string, workingDir string, isDev bool) (*host.CompareRoutePayload, bool) {
	sub, pre, rest := splitCLISubcommand(argv)
	if sub != "compare" && len(argv) > 1 {
		// Handle full os.Args where argv[0] is the executable path (e.g., mygo.App.OnSecondInstance).
		sub, pre, rest = splitCLISubcommand(argv[1:])
	}
	if sub != "compare" {
		return nil, false
	}
	combined := append(append([]string(nil), pre...), rest...)
	parsed, err := parseCompareCLIArgs(combined, workingDir)
	if err != nil {
		return nil, false
	}
	if parsed.Headless || parsed.SelectLeft || parsed.WithLeft && resolveCompareWithLeftPayload(&parsed, isDev) {
		return nil, false
	}
	return &parsed.Payload, true
}

func bcQuickSwitch(raw string) (string, bool) {
	k, opt, _ := strings.Cut(strings.ToLower(raw), "=")
	switch k {
	case "/qc", "/quickcompare", "-qc", "-quickcompare", "--qc", "--quickcompare":
		return opt, true
	}
	return "", false
}
