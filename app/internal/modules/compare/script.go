package compare

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ScriptLogLine captures timestamped execution feedback from the BC-compatible script engine.
type ScriptLogLine struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"` // info | ok | warn | error
	Message string    `json:"message"`
}

// ScriptRunResult holds execution logs, written report paths, and final status.
type ScriptRunResult struct {
	Logs         []ScriptLogLine `json:"logs"`
	Reports      []string        `json:"reports,omitempty"`
	ExitCode     int             `json:"exitCode"`
	ErrorMessage string          `json:"errorMessage,omitempty"`
	Duration     time.Duration   `json:"duration"`
}

// RunScript executes a Beyond Compare-compatible automation script.
// Supported commands:
//   - log verbose|normal|none [append:]<file>
//   - option confirm:yes-to-all
//   - criteria timestamp[:Nsec] size binary crc sha256 rules-based version ignore-unimportant
//   - filter "<pattern>"
//   - load <left> <right>
//   - expand all
//   - select all|all.files|diff|diff.files|orphan|newer|left.orphan|right.orphan|left.newer|right.newer
//   - sync update:left->right|update:right->left|update:all|mirror:left->right|mirror:right->left
//   - copy left->right|right->left
//   - snapshot [save-crc] [save-sha256] left|right output:<file>
//   - folder-report layout:side-by-side|summary options:display-all|display-mismatches output-to:<file> [output-options:html-color|plain|csv|json]
//   - text-report layout:side-by-side|patch options:display-all|display-mismatches output-to:<file> [output-options:html-color|plain] <left> <right>
//   - data-report / hex-report
func RunScript(ctx context.Context, scriptText string, args []string, vfsOpts VFSOpenOptions, onLog func(ScriptLogLine)) (res ScriptRunResult) {
	started := time.Now()
	var logFilePath string
	var logAppend bool
	var logBuf strings.Builder

	emit := func(level, msg string) {
		line := ScriptLogLine{Time: time.Now(), Level: level, Message: msg}
		res.Logs = append(res.Logs, line)
		fmt.Fprintf(&logBuf, "[%s] [%s] %s\n", line.Time.Format("15:04:05"), strings.ToUpper(level), msg)
		if onLog != nil {
			onLog(line)
		}
	}
	defer func() {
		res.Duration = time.Since(started)
		if logFilePath != "" {
			var err error
			if logAppend {
				if strings.Contains(logFilePath, "://") {
					res.ExitCode, res.ErrorMessage = 2, "local log file required"
					return
				}
				if e := os.MkdirAll(filepath.Dir(logFilePath), 0700); e != nil {
					res.ExitCode, res.ErrorMessage = 2, e.Error()
					return
				}
				flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
				var f *os.File
				f, err = os.OpenFile(logFilePath, flags, 0600)
				if err == nil {
					_, err = f.WriteString(logBuf.String())
					if ce := f.Close(); err == nil {
						err = ce
					}
				}
			} else {
				err = SaveLocalFile(ctx, logFilePath, strings.NewReader(logBuf.String()), false)
			}
			if err != nil {
				res.ExitCode = 2
				res.ErrorMessage = err.Error()
			}
		}
	}()

	fail := func(err error) ScriptRunResult {
		emit("error", err.Error())
		res.ExitCode = 2
		res.ErrorMessage = err.Error()
		return res
	}
	scriptText = scriptLines(scriptText)
	if err := validateScript(scriptText, args); err != nil {
		return fail(err)
	}
	expanded, selectedExplicit, refuseWrite := false, false, false
	criteria := DefaultFolderCriteria()
	filterCfg := FilterConfig{}
	var leftVFS, rightVFS VFS
	var folderRes *FolderCompareResult
	var selected []*FolderNode
	var selectTokens []string
	var selectedExpanded bool
	refresh := func() error {
		if folderRes == nil {
			return nil
		}
		updated, err := CompareFolders(ctx, leftVFS, rightVFS, criteria, filterCfg)
		if err != nil {
			return err
		}
		folderRes = updated
		selected, selectTokens, selectedExplicit = nil, nil, false
		return nil
	}

	defer func() {
		if leftVFS != nil {
			_ = leftVFS.Close()
		}
		if rightVFS != nil {
			_ = rightVFS.Close()
		}
	}()

	rawLines := strings.Split(strings.ReplaceAll(scriptText, "\r\n", "\n"), "\n")
	for lineNo, rawLine := range rawLines {
		if err := ctx.Err(); err != nil {
			emit("error", "cancelled: "+err.Error())
			res.ExitCode = 2
			res.ErrorMessage = err.Error()
			return res
		}
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		tokens, parseErr := scriptLine(line, args)
		if parseErr != nil {
			return fail(parseErr)
		}
		if len(tokens) == 0 {
			continue
		}
		cmd := strings.ToLower(tokens[0])
		rest := tokens[1:]

		switch cmd {
		case "log":
			for _, tok := range rest {
				low := strings.ToLower(tok)
				if low == "none" {
					logFilePath = ""
					logAppend = false
					continue
				}
				if low == "verbose" || low == "normal" || low == "verbose-long" || low == "none" {
					continue
				}
				if strings.HasPrefix(low, "append:") || strings.HasPrefix(low, "append-to:") {
					logAppend = true
					_, logFilePath, _ = strings.Cut(tok, ":")
				} else {
					logFilePath = strings.Trim(tok, `"`)
				}
			}
			emit("info", "log configured: "+firstNonEmptyStr(logFilePath, "memory"))

		case "option":
			refuseWrite = strings.HasPrefix(strings.ToLower(rest[0]), "confirm:no")
			emit("info", "option: "+strings.Join(rest, " "))

		case "criteria":
			criteria = DefaultFolderCriteria()
			criteria.CompareTimestamp = false
			criteria.CompareSize = false
			criteria.ContentMode = ContentNone
			for _, tok := range rest {
				low := strings.ToLower(tok)
				switch {
				case strings.HasPrefix(low, "timestamp"):
					criteria.CompareTimestamp = true
					if idx := strings.IndexByte(low, ':'); idx > 0 {
						secStr := strings.TrimSuffix(low[idx+1:], "sec")
						if v, err := strconv.Atoi(secStr); err == nil {
							criteria.TimestampToleranceS = v
						}
					}
				case low == "size":
					criteria.CompareSize = true
				case low == "binary":
					criteria.ContentMode = ContentBinary
				case low == "crc":
					criteria.ContentMode = ContentCRC32
				case low == "sha256":
					criteria.ContentMode = ContentSHA256
				case low == "rules-based":
					criteria.ContentMode = ContentRules
				case low == "version":
					criteria.CompareVersion = true
				case low == "ignore-unimportant":
					criteria.TextRules.IgnoreUnimportant = true
				case low == "case":
					criteria.CompareCase = true
				case low == "attrib" || low == "attributes":
					criteria.CompareAttributes = true
				case low == "ignore-dst":
					criteria.IgnoreDST = true
				case low == "ignore-timezone" || low == "ignore-time-zone":
					criteria.IgnoreTimezone = true
				default:
					return fail(fmt.Errorf("unsupported criterion %s", low))
				}
			}
			if err := refresh(); err != nil {
				return fail(err)
			}
			emit("info", fmt.Sprintf("criteria updated (timestamp=%v size=%v content=%s)", criteria.CompareTimestamp, criteria.CompareSize, criteria.ContentMode))

		case "filter":
			filterCfg.NameFilter = strings.Join(rest, ";")
			if err := refresh(); err != nil {
				return fail(err)
			}
			emit("info", "filter set: "+filterCfg.NameFilter)

		case "load":
			if len(rest) < 2 {
				errMsg := fmt.Sprintf("line %d: load requires <left> <right>", lineNo+1)
				emit("error", errMsg)
				res.ExitCode = 2
				res.ErrorMessage = errMsg
				return res
			}
			if leftVFS != nil {
				_ = leftVFS.Close()
				leftVFS = nil
			}
			if rightVFS != nil {
				_ = rightVFS.Close()
				rightVFS = nil
			}
			var err error
			leftVFS, err = OpenVFS(ctx, ParseEndpoint(rest[0]), vfsOpts)
			if err != nil {
				emit("error", fmt.Sprintf("line %d: open left failed: %v", lineNo+1, err))
				res.ExitCode = 1
				res.ErrorMessage = err.Error()
				return res
			}
			rightVFS, err = OpenVFS(ctx, ParseEndpoint(rest[1]), vfsOpts)
			if err != nil {
				emit("error", fmt.Sprintf("line %d: open right failed: %v", lineNo+1, err))
				res.ExitCode = 1
				res.ErrorMessage = err.Error()
				return res
			}
			folderRes, err = CompareFolders(ctx, leftVFS, rightVFS, criteria, filterCfg)
			if err != nil {
				emit("error", fmt.Sprintf("line %d: compare folders failed: %v", lineNo+1, err))
				res.ExitCode = 1
				res.ErrorMessage = err.Error()
				return res
			}
			selected = nil
			selectedExplicit = false
			expanded = false
			emit("ok", fmt.Sprintf("loaded: %s <-> %s (files=%d, diffs=%d, left_only=%d, right_only=%d)",
				SafeLabel(rest[0]), SafeLabel(rest[1]), folderRes.Stats.TotalFiles, folderRes.Stats.DiffFiles, folderRes.Stats.LeftOnlyFiles, folderRes.Stats.RightOnlyFiles))

		case "clearselection":
			selected = nil
			selectTokens = nil
			selectedExplicit = true
		case "refresh":
			if folderRes == nil {
				return fail(fmt.Errorf("load before refresh"))
			}
			if err := refresh(); err != nil {
				return fail(err)
			}
		case "expand", "collapse":
			if folderRes == nil {
				return fail(fmt.Errorf("line %d: load folders first", lineNo+1))
			}
			expanded = cmd == "expand"
			emit("info", cmd+" all")
		case "select":
			if folderRes == nil {
				return fail(fmt.Errorf("line %d: load folders first", lineNo+1))
			}
			var selErr error
			selected, selErr = scriptSelection(folderRes.Flat, rest, expanded)
			if selErr != nil {
				return fail(selErr)
			}
			selectTokens = rest
			selectedExpanded = expanded
			selectedExplicit = true
			emit("info", fmt.Sprintf("selected %d item(s)", len(selected)))
		case "copy", "copyto", "sync", "sync-visible":
			if folderRes == nil {
				return fail(fmt.Errorf("line %d: load folders first", lineNo+1))
			}
			if refuseWrite {
				return fail(fmt.Errorf("line %d: operation denied by confirm setting", lineNo+1))
			}
			if cmd == "copy" || cmd == "copyto" {
				fromLeft, err := scriptDirection(rest)
				if cmd == "copyto" {
					fromLeft = strings.EqualFold(rest[0], "left")
					err = nil
				}
				if err != nil {
					return fail(err)
				}
				if !selectedExplicit {
					return fail(fmt.Errorf("line %d: copy requires an explicit selection", lineNo+1))
				}
				selected, err = selectedOnSide(folderRes.Flat, selectTokens, selectedExpanded, fromLeft)
				if err != nil {
					return fail(err)
				}
				if len(selected) == 0 {
					emit("info", "empty selection: 0 copied")
					continue
				}
				src, dst := leftVFS, rightVFS
				if !fromLeft {
					src, dst = dst, src
				}
				var paths []string
				for _, n := range selected {
					if fromLeft && n.Left != nil || !fromLeft && n.Right != nil {
						paths = append(paths, n.RelPath)
					}
				}
				if len(paths) == 0 {
					continue
				}
				entries, err := SelectedEntries(folderRes, paths)
				if err != nil {
					return fail(err)
				}
				action := "copy"
				if cmd == "copyto" {
					action = "export"
					dst, err = OpenVFS(ctx, ParseEndpoint(rest[1]), vfsOpts)
					if err != nil {
						return fail(err)
					}
				}
				err = ApplyFolderSelection(ctx, src, dst, entries, fromLeft, action, true, nil)
				if cmd == "copyto" {
					_ = dst.Close()
				}
				if err != nil {
					return fail(err)
				}
				emit("ok", fmt.Sprintf("copy %s completed (%d entries)", rest[0], len(entries)))
			} else {
				preset, err := scriptSyncPreset(rest)
				if err != nil {
					return fail(err)
				}
				syncCfg := DefaultSyncConfig(preset)
				plan := BuildSyncPlan(folderRes, syncCfg)
				if cmd == "sync-visible" && !expanded {
					for i, n := range folderRes.Flat {
						if n.Depth > 0 || n.IsDir && n.HasChild {
							plan.Items[i].Action = SyncNone
						}
					}
					plan.RecomputeSummary()
				}
				for _, item := range plan.Items {
					if item.Action == SyncConflict {
						return fail(fmt.Errorf("unresolved sync conflict: %s", item.RelPath))
					}
				}
				execRes := ExecuteSyncPlan(ctx, plan, leftVFS, rightVFS, syncCfg, nil)
				if len(execRes.Errors) > 0 {
					return fail(fmt.Errorf("sync: %s", strings.Join(execRes.Errors, ", ")))
				}
				emit("ok", fmt.Sprintf("sync %s done: ->R=%d ->L=%d delL=%d delR=%d", preset, execRes.CopiedToRight, execRes.CopiedToLeft, execRes.DeletedLeft, execRes.DeletedRight))
			}
			if err := refresh(); err != nil {
				return fail(err)
			}
		case "snapshot":
			var saveCRC, saveSHA bool
			side := "left"
			outPath := ""
			for _, tok := range rest {
				low := strings.ToLower(tok)
				switch {
				case low == "save-crc" || low == "crc":
					saveCRC = true
				case low == "save-sha256":
					saveSHA = true
				case low == "left" || low == "right":
					side = low
				case strings.HasPrefix(low, "output:"):
					outPath = tok[len("output:"):]
				case strings.HasPrefix(low, "output-to:"):
					outPath = tok[len("output-to:"):]
				default:
					if outPath != "" {
						return fail(fmt.Errorf("invalid snapshot parameter %s", tok))
					}
					outPath = tok
				}
			}
			src := leftVFS
			if side == "right" {
				src = rightVFS
			}
			if src == nil || outPath == "" {
				emit("error", fmt.Sprintf("line %d: snapshot requires loaded side and output:<path>", lineNo+1))
				res.ExitCode = 2
				return res
			}
			snap, err := CreateFolderSnapshot(ctx, src, outPath, SnapshotOptions{Filter: filterCfg, ComputeCRC32: saveCRC, ComputeSHA256: saveSHA})
			if err != nil {
				emit("error", fmt.Sprintf("line %d: snapshot failed: %v", lineNo+1, err))
				res.ExitCode = 2
				return res
			}
			res.Reports = append(res.Reports, outPath)
			emit("ok", fmt.Sprintf("snapshot saved to %s (%d entries)", outPath, len(snap.Entries)))

		case "folder-report":
			if folderRes == nil {
				emit("error", fmt.Sprintf("line %d: folder-report requires loaded folders", lineNo+1))
				res.ExitCode = 2
				return res
			}
			opts, outPath, _ := parseReportScriptArgs(rest)
			content := GenerateFolderReport(folderRes, opts)
			if outPath != "" {
				if err := SaveLocalFile(ctx, outPath, strings.NewReader(content), false); err != nil {
					emit("error", fmt.Sprintf("line %d: write report failed: %v", lineNo+1, err))
					res.ExitCode = 2
					return res
				}
				res.Reports = append(res.Reports, outPath)
				emit("ok", "folder-report written to "+outPath)
			}

		case "text-report":
			opts, outPath, files := parseReportScriptArgs(rest)
			if len(files) < 2 {
				emit("error", fmt.Sprintf("line %d: text-report requires <left> <right>", lineNo+1))
				res.ExitCode = 2
				return res
			}
			lb, lerr := ReadEndpoint(ctx, ParseEndpoint(files[0]), vfsOpts)
			rb, rerr := ReadEndpoint(ctx, ParseEndpoint(files[1]), vfsOpts)
			if lerr != nil || rerr != nil {
				emit("error", fmt.Sprintf("line %d: read text files failed", lineNo+1))
				res.ExitCode = 2
				return res
			}
			lt, _ := ExtractDocumentText(files[0], lb, "auto")
			rt, _ := ExtractDocumentText(files[1], rb, "auto")
			diff := DiffTextForFile(files[0], lt, rt, criteria.TextRules)
			opts.LeftLabel = SafeLabel(files[0])
			opts.RightLabel = SafeLabel(files[1])
			content := GenerateTextReport(diff, lt, rt, opts)
			if outPath != "" {
				if err := SaveLocalFile(ctx, outPath, strings.NewReader(content), false); err != nil {
					emit("error", fmt.Sprintf("line %d: write text-report failed: %v", lineNo+1, err))
					res.ExitCode = 2
					return res
				}
				res.Reports = append(res.Reports, outPath)
				emit("ok", "text-report written to "+outPath)
			}

		case "data-report", "table-report":
			opts, outPath, files := parseReportScriptArgs(rest)
			if len(files) < 2 {
				emit("error", fmt.Sprintf("line %d: data-report requires <left> <right>", lineNo+1))
				res.ExitCode = 2
				return res
			}
			lb, lerr := ReadEndpoint(ctx, ParseEndpoint(files[0]), vfsOpts)
			rb, rerr := ReadEndpoint(ctx, ParseEndpoint(files[1]), vfsOpts)
			if lerr != nil || rerr != nil {
				emit("error", fmt.Sprintf("line %d: read data files failed", lineNo+1))
				res.ExitCode = 2
				return res
			}
			tRules := DefaultTableRuleConfig()
			ld, err := LoadTableDataset(files[0], lb, tRules, "")
			if err != nil {
				return fail(err)
			}
			rd, err := LoadTableDataset(files[1], rb, tRules, "")
			if err != nil {
				return fail(err)
			}
			tRes := CompareTables(ld, rd, tRules)
			content := GenerateTableReport(tRes, opts)
			if outPath != "" {
				if err := SaveLocalFile(ctx, outPath, strings.NewReader(content), false); err != nil {
					return fail(err)
				}
				res.Reports = append(res.Reports, outPath)
				emit("ok", "data-report written to "+outPath)
			}

		case "hex-report":
			opts, outPath, files := parseReportScriptArgs(rest)
			if len(files) < 2 {
				emit("error", fmt.Sprintf("line %d: hex-report requires <left> <right>", lineNo+1))
				res.ExitCode = 2
				return res
			}
			lb, lerr := ReadEndpoint(ctx, ParseEndpoint(files[0]), vfsOpts)
			rb, rerr := ReadEndpoint(ctx, ParseEndpoint(files[1]), vfsOpts)
			if lerr != nil || rerr != nil {
				emit("error", fmt.Sprintf("line %d: read binary files failed", lineNo+1))
				res.ExitCode = 2
				return res
			}
			hRes := CompareHex(lb, rb, DefaultHexRuleConfig())
			content := GenerateHexReport(hRes, opts)
			if outPath != "" {
				if err := SaveLocalFile(ctx, outPath, strings.NewReader(content), false); err != nil {
					return fail(err)
				}
				res.Reports = append(res.Reports, outPath)
				emit("ok", "hex-report written to "+outPath)
			}

		default:
			emit("warn", fmt.Sprintf("line %d: unrecognized script command %q (skipped)", lineNo+1, cmd))
		}
	}
	return res
}

func splitScriptTokens(line string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && (c == ' ' || c == '\t') {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func parseReportScriptArgs(tokens []string) (ReportOptions, string, []string) {
	opts := ReportOptions{Format: ReportText, ContextLines: 3}
	var outPath string
	var files []string
	for _, tok := range tokens {
		low := strings.ToLower(tok)
		switch {
		case strings.HasPrefix(low, "layout:"):
			if strings.Contains(low, "patch") {
				opts.Format = ReportPatch
			}
		case strings.HasPrefix(low, "options:"):
			if strings.Contains(low, "display-mismatches") || strings.Contains(low, "display-diffs") {
				opts.OnlyDiffs = true
			}
		case strings.HasPrefix(low, "output-to:"):
			outPath = tok[len("output-to:"):]
		case strings.HasPrefix(low, "output-options:"):
			switch {
			case strings.Contains(low, "html"):
				opts.Format = ReportHTML
			case strings.Contains(low, "csv"):
				opts.Format = ReportCSV
			case strings.Contains(low, "json"):
				opts.Format = ReportJSON
			default:
				opts.Format = ReportText
			}
		case strings.HasPrefix(low, "title:"):
			opts.Title = tok[len("title:"):]
		default:
			if !strings.Contains(tok, ":") || strings.Contains(tok, "://") || (len(tok) >= 2 && tok[1] == ':') {
				files = append(files, tok)
			}
		}
	}
	if opts.Format == ReportText && strings.HasSuffix(strings.ToLower(outPath), ".html") {
		opts.Format = ReportHTML
	}
	return opts, outPath, files
}
