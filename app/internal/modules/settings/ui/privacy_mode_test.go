package ui

import (
	"strings"
	"testing"

	"agent_deck/internal/core/buildinfo"
	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSettingsPrivacyToggleAndAboutPathMasking(t *testing.T) {
	h := newStubHost(t, false)
	ctrl := NewController()
	sf := NewSettingsFeature(ctrl)
	if err := sf.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	sf.RegisterOverlays(h.Overlays())

	var reasons []string
	unsub := uistore.Subscribe(h.Events(), func(ev host.ConfigChangedEvent) {
		reasons = append(reasons, ev.Reason)
	})
	defer unsub()

	// Seed About snapshot with a user-identifying ExePath and DataRoot.
	ctrl.about.SnapshotLoaded = true
	ctrl.about.Snapshot = buildinfo.Snapshot{
		DisplayVersion: "v99",
		DataRoot:       `C:\Users\ssx\AppData\Roaming\agent_deck`,
		Runtime: buildinfo.RuntimeInfo{
			ExePath: `C:\Users\ssx\AppData\Local\Programs\agent_deck\agent_deck.exe`,
		},
	}
	ctrl.settingsSection = "about"
	ctrl.about.ShowTechDetails = true
	ctrl.settingsRev.Bump()

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			sf.Render(p)
		})
	}, 1280, 800)
	t.Cleanup(func() { h.UpdateUI(tt.Close) })
	tt.Frame()

	aboutMasked := strings.Join(tt.Texts(), "\n")
	if strings.Contains(aboutMasked, `\Users\ssx\`) {
		t.Fatalf("About section leaked raw OS username in paths under default privacy mode: %q", aboutMasked)
	}
	if !strings.Contains(aboutMasked, privacy.MaskPath(ctrl.about.Snapshot.DataRoot)) {
		t.Fatalf("expected masked DataRoot in About section, got: %q", aboutMasked)
	}

	// Switch to General section and toggle Privacy Mode OFF via segmented control.
	ctrl.settingsSection = "general"
	ctrl.settingsRev.Bump()
	tt.Frame()

	if !tt.HasText(i18n.T("t_privacy_settings_label")) {
		t.Fatalf("expected privacy mode row in General settings")
	}
	if err := tt.Click(i18n.T("t_privacy_settings_opt_off")); err != nil {
		t.Fatalf("click privacy off option failed: %v", err)
	}
	tt.Frame()

	if h.Config().PrivacyMask {
		t.Fatalf("expected PrivacyMask=false after clicking OFF option in General settings")
	}
	if len(reasons) == 0 || reasons[len(reasons)-1] != "privacy_mask" {
		t.Fatalf("expected ConfigChangedEvent(privacy_mask), got %v", reasons)
	}

	// Switching back to About now shows unmasked paths.
	ctrl.settingsSection = "about"
	ctrl.settingsRev.Bump()
	tt.Frame()
	aboutPlain := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(aboutPlain, ctrl.about.Snapshot.DataRoot) {
		t.Fatalf("expected unmasked DataRoot when PrivacyMask=false, got: %q", aboutPlain)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads in Settings privacy test, got %v", got)
	}
}

func TestHistoryAccountNonEmailUsernameMasking(t *testing.T) {
	t.Parallel()
	cases := []appcfg.ChangeRecord{
		{
			Category:   "account",
			ActionCode: "oauth_switch",
			Summary:    "Switched account to octocat_dev (Pro, updated 2 credential files)",
		},
		{
			Category:   "account",
			ActionCode: "oauth_switch",
			Summary:    "Switched local account to github_handle_99 (GitHub Copilot)",
		},
		{
			Category:   "account",
			ActionCode: "oauth_switch",
			Summary:    "\u5df2\u5207\u6362\u8d26\u53f7\u81f3 octocat_cn\uff08Pro\uff0c\u5199\u5165 2 \u4e2a\u51ed\u636e\u6587\u4ef6\uff09",
		},
	}
	for _, rec := range cases {
		masked := maskHistoryRecordSummary(rec, true)
		if strings.Contains(masked, "octocat_dev") || strings.Contains(masked, "github_handle_99") || strings.Contains(masked, "octocat_cn") {
			t.Fatalf("#10 account history summary leaked non-email username: raw=%q -> masked=%q", rec.Summary, masked)
		}
		if !strings.Contains(masked, "***") {
			t.Fatalf("#10 expected masked token with *** in %q", masked)
		}
		if plain := maskHistoryRecordSummary(rec, false); plain != rec.Summary {
			t.Fatalf("expected unmasked summary when PrivacyMask=false, got %q", plain)
		}
	}
}

func TestAccountHistoryPrivacyAcrossLocales(t *testing.T) {
	const account = "octocat_private_42"
	for _, locale := range i18n.SupportedLocales {
		b := i18n.BundleFor(locale.Tag)
		for _, summary := range []string{
			b.Tf("t_err_account_changelog_summary", i18n.Args{"account": account, "plan": "Pro", "count": 2}),
			b.Tf("t_accounts_changelog_switch_summary", i18n.Args{"account": account, "plan": "Pro"}),
		} {
			rec := appcfg.ChangeRecord{Category: "account", ActionCode: "oauth_switch", Summary: summary}
			if masked := maskHistoryRecordSummary(rec, true); strings.Contains(masked, account) || masked == "" {
				t.Fatalf("%s leaked a private login: %q", locale.Tag, masked)
			}
			if maskHistoryRecordSummary(rec, false) != summary {
				t.Fatalf("unmasked history changed for %s", locale.Tag)
			}
		}
	}
}

func TestPrivacyHistoryRequiresMatchingSnapshotsAndRelocksByFile(t *testing.T) {
	ui.TakeTurn(t)
	h := newStubHost(t, false)
	ctrl := NewController()
	ctrl.host = h
	rec := appcfg.ChangeRecord{ID: "one", AddedLines: 1, RemovedLines: 1, DiffPreview: "- previous\n+ new-opaque-value", Files: []appcfg.RollbackFileEntry{
		{TargetPath: "config.toml"}, {TargetPath: "auth.json"},
	}}
	full := &historyFullDiffEntry{Ready: true, Available: true, Masked: true, CompareKind: "next_snapshot"}
	ctrl.historyDiffModeOverride[rec.ID] = "preview"
	if ctrl.effectiveHistoryDiffMode(rec, full) != "full" {
		t.Fatal("should prefer redacted snapshots over a raw summary")
	}
	full.CompareKind = "current_file"
	if ctrl.effectiveHistoryDiffMode(rec, full) != "counts" {
		t.Fatal("a later working file is not a snapshot")
	}
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.DynamicOn(func() string {
				ctrl.historyRev.Track()
				return ctrl.historyFullDiffFile[rec.ID]
			}, func(string) { ctrl.renderChangeLogDiffWindow(uikit.PaletteFor(true), rec, full) })
		})
	}, 1100, 680)
	defer tt.Close()
	tt.Frame()
	for _, step := range []string{"t_history_diff_reveal_preview", "auth.json", "config.toml"} {
		label := step
		if step == "t_history_diff_reveal_preview" {
			label = i18n.T("t_history_diff_reveal_preview")
		}
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		_, visible := tt.Find("Code editor")
		if visible != (step == "t_history_diff_reveal_preview") || !h.Config().PrivacyMask {
			t.Fatalf("preview visible=%v after %q", visible, step)
		}
	}
}
