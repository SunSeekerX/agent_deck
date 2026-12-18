package ui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type fileSave struct {
	before, after          [32]byte
	loaded                 bool
	spec                   compare.EndpointSpec
	data                   func() ([]byte, error)
	ext                    string
	label                  string
	left, output, copyOnly bool
	version                uint64
	table                  *compare.TableCompareResult
	hex                    *compare.HexCompareResult
	text                   *compare.TextDiffResult
}

func (m *Module) sideSave(t *compareTab, left bool) (fileSave, error) {
	file, hostID, txt, enc, ds, raw := t.RightPath, t.RightHostID, t.RightText, t.RightDetectedEnc, t.RightTable, t.RightBytes
	if left {
		file, hostID, txt, enc, ds, raw = t.LeftPath, t.LeftHostID, t.LeftText, t.LeftDetectedEnc, t.LeftTable, t.LeftBytes
	}
	s := fileSave{spec: m.endpointFor(file, hostID), left: left, table: t.TableResult, hex: t.HexResult, text: t.TextDiff}
	s.label = compare.SafeLabel(s.spec.Raw)
	if left {
		s.before = t.leftDigest
		s.loaded = t.leftLoaded
	} else {
		s.before = t.rightDigest
		s.loaded = t.rightLoaded
	}
	switch t.Kind {
	case compare.SessionText:
		if t.TextDiff == nil {
			return s, errors.New(i18n.T("t_compare_recompare"))
		}
		if t.DiffViewState != nil {
			b := t.DiffViewState.New
			if left {
				b = t.DiffViewState.Old
			}
			if b != nil {
				s.version = b.Version()
			}
		}
		if !compare.IsTextWritable(s.spec.Filename(), enc) || s.spec.Raw == "" {
			s.ext = ".txt"
			s.copyOnly = true
			enc = "utf-8"
		}
		s.data = func() ([]byte, error) { return compare.EncodeTextChecked(txt, enc) }
	case compare.SessionHex:
		if t.HexResult == nil {
			return s, errors.New(i18n.T("t_compare_recompare"))
		}
		if file == "" {
			s.ext = ".bin"
			s.copyOnly = true
		}
		s.data = func() ([]byte, error) { return raw, nil }
	case compare.SessionTable:
		if t.TableResult == nil {
			return s, errors.New(i18n.T("t_compare_recompare"))
		}
		if !ds.CanWriteOriginal(file) {
			s.ext = ".csv"
			s.copyOnly = true
			ds.Delimiter = ','
		}
		ds.Rows = append([][]string(nil), ds.Rows...)
		ds.Headers = append([]string(nil), ds.Headers...)
		s.data = func() ([]byte, error) { return ds.EncodeForSave(s.copyOnly) }
	default:
		return s, errors.New(i18n.T("t_compare_read_only"))
	}
	if s.spec.SubPath != "" && (s.spec.Kind != compare.EndpointArchive || strings.Contains(s.spec.SubPath, "::/") || !compare.IsWritableArchive(s.spec.Path)) {
		s.copyOnly = true
		if s.ext == "" {
			s.ext = filepath.Ext(s.spec.SubPath)
			if s.ext == "" {
				s.ext = ".txt"
			}
		}
	}
	return s, nil
}

func (m *Module) saveSides(t *compareTab, left, right bool) {
	if !m.canWrite(t) {
		return
	}
	if t.TextEditorMode {
		m.syncLiveEditorBack(t)
	}
	var batch []fileSave
	for _, isLeft := range []bool{true, false} {
		if isLeft && !left || !isLeft && !right {
			continue
		}
		item, err := m.sideSave(t, isLeft)
		if err != nil {
			m.notifyToast(i18n.T("t_compare_save_failed"), err.Error(), "error")
			return
		}
		batch = append(batch, item)
	}
	if len(batch) > 0 {
		m.saveBatch(t, batch)
	}
}

func (m *Module) saveTextSide(t *compareTab, left bool)  { m.saveSides(t, left, !left) }
func (m *Module) saveHexSide(t *compareTab, left bool)   { m.saveSides(t, left, !left) }
func (m *Module) saveTableSide(t *compareTab, left bool) { m.saveSides(t, left, !left) }

func (m *Module) saveMergeOutput(t *compareTab) {
	if !m.canWrite(t) || t.TextMerge == nil || t.MergeOutEdState == nil || t.MergeOutEdState.Buffer == nil {
		return
	}
	spec := m.endpointFor(t.OutputPath, "")
	snap := t.MergeOutEdState.Buffer.Snapshot()
	s := fileSave{spec: spec, output: true, version: snap.Version(), label: compare.SafeLabel(spec.Raw)}
	if t.mergeSource != "" && strings.EqualFold(t.mergeSource, spec.Raw) {
		s.loaded, s.before = true, t.mergeDigest
	}
	conflicts := t.TextMerge.UnresolvedConflicts()
	unresolved := conflicts > 0
	enc := t.mergeEncoding
	if enc == "" {
		enc = "utf-8"
	}
	if unresolved || spec.Raw == "" || !compare.IsTextWritable(spec.Filename(), enc) {
		s.copyOnly = true
		s.ext = ".txt"
		enc = "utf-8"
		if unresolved {
			s.ext = ".conflict.txt"
		}
	}
	s.data = func() ([]byte, error) {
		var buf strings.Builder
		if _, err := snap.WriteTo(&buf); err != nil {
			return nil, err
		}
		value := buf.String()
		if unresolved || strings.Contains(value, "<<<<<<<") {
			_, _, _, merge := compare.ParseGitConflictMerge(value)
			if unresolved && (merge == nil || merge.UnresolvedConflicts() != conflicts) || !unresolved && merge != nil && !s.copyOnly {
				return nil, errors.New(i18n.T("t_compare_manual_conflict"))
			}
		}
		return compare.EncodeTextChecked(value, enc)
	}
	epoch, output := t.epoch, t.OutputPath
	save := func() {
		if epoch != t.epoch || output != t.OutputPath || t.MergeOutEdState == nil || t.MergeOutEdState.Buffer.Version() != s.version {
			m.notifyToast(i18n.T("t_compare_recompare"), "", "warning")
			return
		}
		m.saveBatch(t, []fileSave{s})
	}
	if !s.copyOnly && m.host != nil {
		m.host.Confirm(host.ConfirmSpec{Title: i18n.T("t_compare_btn_save_output"), Message: s.label, ConfirmLabel: i18n.T("t_compare_btn_save_output"), OnConfirm: save})
	} else {
		save()
	}
}

func (m *Module) saveBatch(t *compareTab, files []fileSave) {
	if !m.canWrite(t) {
		return
	}
	var targets []string
	for _, f := range files {
		if f.copyOnly {
			continue
		}
		k := strings.ToLower(f.label)
		if !strings.Contains(k, "://") {
			k = filepath.Clean(k)
		}
		if m.saveTargets[k] || len(targets) > 0 && targets[0] == k {
			m.notifyToast(i18n.T("t_compare_save_failed"), i18n.T("t_compare_recompare"), "warning")
			return
		}
		targets = append(targets, k)
	}
	if m.saveTargets == nil {
		m.saveTargets = make(map[string]bool)
	}
	for _, k := range targets {
		m.saveTargets[k] = true
	}
	opts := m.vfsOpenOpts()
	m.runWrite(t, func(ctx context.Context, progress progressFn) error {
		defer m.updateUI(func() {
			for _, k := range targets {
				delete(m.saveTargets, k)
			}
		})
		for i := range files {
			f := &files[i]
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if f.copyOnly {
				dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Title: i18n.T("t_compare_save_copy") + " (" + f.ext + ")", DefaultPath: "compare_copy" + f.ext, CreateDirectories: true})
				if err != nil {
					return err
				}
				if dst == "" {
					return context.Canceled
				}
				if !strings.EqualFold(filepath.Ext(dst), filepath.Ext(f.ext)) {
					return errors.New(i18n.T("t_compare_save_copy") + " " + f.ext)
				}
				f.label = dst
			}
		}
		for i, f := range files {
			progress(i, len(files), f.label)
			data, err := f.data()
			if err != nil {
				return err
			}
			if f.copyOnly {
				err = compare.SaveLocalFile(ctx, f.label, bytes.NewReader(data), true)
			} else {
				if f.loaded {
					current, readErr := compare.ReadEndpoint(ctx, f.spec, opts)
					if readErr != nil {
						return readErr
					}
					if sha256.Sum256(current) != f.before {
						return errors.New(i18n.T("t_compare_recompare"))
					}
				}
				err = compare.WriteEndpoint(ctx, f.spec, opts, bytes.NewReader(data))
				files[i].after = sha256.Sum256(data)
			}
			if err != nil {
				return err
			}
			f.after = files[i].after
			m.updateUI(func() {
				if m.findTabByID(t.ID) == t {
					m.markFileSaved(t, f)
				}
			})
		}
		return nil
	}, nil)
}

func (m *Module) markFileSaved(t *compareTab, f fileSave) {
	if f.output && !f.copyOnly {
		t.mergeSource, t.mergeDigest = f.spec.Raw, f.after
	} else if !f.copyOnly && f.loaded {
		if f.left {
			t.leftDigest = f.after
		} else {
			t.rightDigest = f.after
		}
	}
	if f.output {
		if t.MergeOutEdState != nil && t.MergeOutEdState.Buffer.Version() == f.version {
			t.outputVersion = f.version
			t.OutputText = bufferText(t.MergeOutEdState.Buffer)
			t.DirtyOut = false
			if !f.copyOnly {
				t.setOutputPath(f.spec.Raw)
			}
		}
	} else if f.hex == t.HexResult && f.table == t.TableResult && f.text == t.TextDiff {
		if f.left {
			if t.DiffViewState == nil || t.DiffViewState.Old.Version() == f.version {
				t.DirtyLeft = false
				t.leftVersion = f.version
			}
		} else if t.DiffViewState == nil || t.DiffViewState.New.Version() == f.version {
			t.DirtyRight = false
			t.rightVersion = f.version
		}
	}
	m.notifyToast(i18n.T("t_compare_saved_title"), f.label, "success")
}

func (m *Module) watchEditor(t *compareTab, ed *editor.State, side string) {
	if ed == nil || ed.Buffer == nil {
		return
	}
	initial := ed.Buffer.Version()
	ui.Watch(ed.Version, func(ver, _ uint64) {
		if ver == initial {
			return
		}
		switch side {
		case "left":
			t.DirtyLeft = true
		case "right":
			t.DirtyRight = true
		case "output":
			t.DirtyOut = true
		}
		m.shellRev.Bump()
		m.contentRev.Bump()
	})
}
