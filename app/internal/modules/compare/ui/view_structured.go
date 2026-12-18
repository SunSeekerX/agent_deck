package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderStructuredSessionView(p uikit.Palette, tab *compareTab) {
	m.renderEndpointInputRow(p, tab, false, false)

	// Toolbar: Display filters + Registry Live Shortcuts / Export .reg + MP3 Save Tags
	ui.Row().Style(
		s.Padding(5, 10), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true),
		s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		ui.DynamicOn(func() string {
			m.contentRev.Track()
			return fmt.Sprintf("%s|%s|%s|%p", tab.Kind, tab.DisplayFilter, tab.SearchQuery, tab.StructuredResult)
		}, func(_ string) {
			for _, df := range []struct {
				f compare.DisplayFilter
				k string
			}{
				{compare.DisplayAll, "t_compare_flt_all"},
				{compare.DisplayDiffs, "t_compare_flt_diffs"},
				{compare.DisplaySame, "t_compare_flt_same"},
			} {
				item := df
				uikit.RenderToggleChip(p, "stf-"+string(item.f), i18n.T(item.k), tab.DisplayFilter == item.f, func() {
					tab.DisplayFilter = item.f
					m.contentRev.Bump()
				})
			}

			if tab.Kind == compare.SessionRegistry {
				for _, rk := range []struct {
					id   string
					lbl  string
					path string
				}{
					{"hkcu-sw", `HKCU\Software`, `HKCU\Software`},
					{"hkcu-env", `HKCU\Environment`, `HKCU\Environment`},
					{"hklm-run", `HKLM\...\Run`, `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Run`},
				} {
					preset := rk
					uikit.RenderPillButton(p, "reg-"+preset.id+"-"+tab.ID, uikit.IconRegistry, preset.lbl, false, func() {
						if tab.LeftPath == "" {
							tab.setLeftPath(preset.path)
						} else {
							tab.setRightPath(preset.path)
						}
						m.contentRev.Bump()
					})
				}
				uikit.RenderPillButton(p, "reg-exp-"+tab.ID, uikit.IconDownload, i18n.T("t_compare_reg_export_patch"), false, func() {
					m.exportRegistryPatchAsync(tab)
				})
			}
			if tab.Kind == compare.SessionMP3 && tab.RightPath != "" && len(tab.RightBytes) > 0 && len(tab.LeftBytes) > 0 {
				label := i18n.T("t_compare_mp3_copy_tags_r")
				if !compare.CanUpdateAudio(tab.RightAudio, tab.RightBytes) {
					label = i18n.T("t_compare_save_copy") + " JSON"
				}
				uikit.RenderPillButton(p, "mp3-sync-r-"+tab.ID, uikit.IconSave, label, false, func() { m.copyAudioTags(tab, "") })
			}

		})

		ui.Box().Style(s.Width(180), s.NoShrink(true)).Children(func() {
			sig := uikit.BindString(&tab.SearchQuery, func(string) { m.contentRev.Bump() })
			box := ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 7), s.Align(s.Center))
			uikit.StyleInputBox(box, p, false)
			box.Children(func() {
				inp := ui.TextInputBase(sig).Placeholder(i18n.T("t_common_search"))
				inp.Key("st-q-"+tab.ID).Label(i18n.T("t_common_search")).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.TextColor(p.Text))
			})
		})
	})

	// Column Header
	ui.Row().Unselectable().Style(
		s.Height(26), s.NoShrink(true), s.Padding(0, 12), s.Gap(8), s.Align(s.Center),
		s.Background(p.SurfaceSub.Alpha(0.6)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		ui.Text(i18n.T("t_compare_col_group")).Style(s.Width(180), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
		ui.Text(i18n.T("t_compare_col_field")).Style(s.Width(170), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
		ui.Text(i18n.T("t_compare_side_left")).Style(s.Grow(1), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
		ui.Text(i18n.T("t_compare_col_status")).Style(s.Width(76), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
		ui.Text(i18n.T("t_compare_side_right")).Style(s.Grow(1), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
	})

	ui.DynamicOn(func() string {
		m.contentRev.Track()
		n := 0
		if tab.StructuredResult != nil {
			n = len(tab.StructuredResult.Rows)
		}
		return fmt.Sprintf("%v|%p|%d|%s|%s|%s|%s", tab.Loading, tab.StructuredResult, n, tab.DisplayFilter, tab.SearchQuery, tab.LeftPath, tab.RightPath)
	}, func(_ string) {
		if tab.StructuredResult == nil || len(tab.StructuredResult.Rows) == 0 {
			if tab.Loading {
				m.renderTabLoadingViewport(p, tab)
				return
			}
			m.renderDualPaneEmptyDropCanvas(p, tab, false, sessionKindIcon(tab.Kind), nil)
			return
		}
		q := strings.ToLower(strings.TrimSpace(tab.SearchQuery))
		var visible []compare.StructuredRow
		for _, r := range tab.StructuredResult.Rows {
			if tab.DisplayFilter == compare.DisplayDiffs && r.Status == compare.StatusSame {
				continue
			}
			if tab.DisplayFilter == compare.DisplaySame && r.Status != compare.StatusSame {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(r.Group+" "+r.Key+" "+r.Left+" "+r.Right), q) {
				continue
			}
			visible = append(visible, r)
		}
		ui.List(visible, func(r compare.StructuredRow) string { return r.Group + "\x00" + r.Key }, func(r compare.StructuredRow, _ ui.ListRow) {
			row := r
			bg, fg := statusPaletteColors(p, row.Status)
			rowEl := ui.Row().Key("str-"+row.Group+"-"+row.Key).Selectable().Style(
				s.Height(26), s.Width(s.Fill), s.Padding(0, 12), s.Gap(8), s.Align(s.Center),
				s.Background(bg.Alpha(0.24)), s.Hover(s.Background(p.CardHover.Alpha(0.6))),
				s.BorderColor(p.Divider.Alpha(0.35)), s.BorderWidth(0, 0, 1, 0),
			)
			if tab.Kind == compare.SessionMP3 && row.Editable && row.Group == "Tags" && row.Status != compare.StatusSame && len(tab.LeftBytes) > 0 && compare.CanUpdateAudio(tab.RightAudio, tab.RightBytes) {
				rowEl.ContextMenu(func(menu *ui.Menu) {
					menu.Item(i18n.T("t_compare_mp3_copy_field_r")).Icon(uikit.MenuIconForSVG(uikit.IconChevronRight)).OnClick(func() {
						m.copyAudioTags(tab, row.Key)
					})
				})
			}
			rowEl.Children(func() {
				ui.Text(row.Group).Direction(ui.LeftToRight).Style(s.Width(180), s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
				ui.Text(row.Key).Direction(ui.LeftToRight).Style(s.Width(170), s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.SingleLine(true))
				ui.Text(row.Left).Direction(ui.LeftToRight).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true))
				ui.Box().Style(s.Width(76)).Children(func() {
					uikit.RenderBadge(p, bg, fg, statusShortLabel(row.Status))
				})
				ui.Text(row.Right).Direction(ui.LeftToRight).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true))
			})
		}).Style(s.Grow(1), s.MinHeight(0))
	})
}

func (m *Module) exportRegistryPatchAsync(tab *compareTab) {
	if tab == nil || tab.StructuredResult == nil || m.isDemo() {
		return
	}
	res := tab.StructuredResult
	m.exportFile(func(ctx context.Context) error {
		patch := compare.ExportRegistryDiffReg(res, true)
		if patch == "" {
			return fmt.Errorf("%s", i18n.T("t_compare_read_only"))
		}
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:             i18n.T("t_compare_reg_export_patch"),
			DefaultPath:       "registry_diff.reg",
			CreateDirectories: true,
		})
		if err != nil {
			return err
		}
		if dst == "" {
			return context.Canceled
		}
		return compare.SaveLocalFile(ctx, dst, bytes.NewReader(compare.EncodeTextWithEncoding(patch, "utf-16le")), false)
	})
}

func (m *Module) copyAudioTags(t *compareTab, field string) {
	if !m.canWrite(t) || len(t.LeftBytes) == 0 || len(t.RightBytes) == 0 {
		return
	}
	meta, raw := t.LeftAudio, t.RightBytes
	if !compare.CanUpdateAudio(t.RightAudio, raw) {
		m.saveBatch(t, []fileSave{{copyOnly: true, ext: ".json", data: func() ([]byte, error) { return json.MarshalIndent(meta, "", "  ") }}})
		return
	}
	spec, opts := m.endpointFor(t.RightPath, t.RightHostID), m.vfsOpenOpts()
	m.runWrite(t, func(ctx context.Context, _ progressFn) error {
		result, err := compare.UpdateMP3Tags(raw, meta, field)
		if err != nil {
			return err
		}
		current, err := compare.ReadEndpoint(ctx, spec, opts)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, raw) {
			return fmt.Errorf("%s", i18n.T("t_compare_recompare"))
		}
		return compare.WriteEndpoint(ctx, spec, opts, bytes.NewReader(result))
	}, func() { m.runTabCompare(t) })
}
