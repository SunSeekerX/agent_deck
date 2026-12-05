package ui

import (
	"context"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/charmbracelet/x/ansi"
)

const (
	embeddedRadarInterval = 2 * time.Second
	embeddedRadarSilence  = 4 * time.Second
	embeddedStartupGrace  = 8 * time.Second
)

type embeddedRadarTarget struct {
	session  *embeddedTermSession
	pane     *embeddedTermPane
	preview  *terminalOutputPreview
	revision uint64
}

type embeddedRadarSample struct {
	embeddedRadarTarget
	hash   uint64
	length int
}

// pollEmbeddedTerminalRadar runs from the UI ticker; only bounded PTY tails are read in the worker.
func (m *Module) pollEmbeddedTerminalRadar(now time.Time) {
	if m.quitting || m.isDemo() {
		return
	}
	if !m.cfg().Terminal.IdleAttentionFallback {
		m.radarRunner.Cancel()
		m.lastRadarPollAt = time.Time{}
		return
	}
	if m.radarRunner.Running() || (!m.lastRadarPollAt.IsZero() && now.Sub(m.lastRadarPollAt) < embeddedRadarInterval) {
		return
	}
	m.lastRadarPollAt = now
	var targets []embeddedRadarTarget
	for _, sess := range m.term.Sessions {
		if sess == nil {
			continue
		}
		pane := sess.activePane()
		if sess.IsService || pane == nil || !pane.Running || pane.Exited || pane.OutputPreview == nil {
			continue
		}
		targets = append(targets, embeddedRadarTarget{sess, pane, pane.OutputPreview, sess.RadarRevision})
	}
	if len(targets) == 0 {
		return
	}
	uistore.RunLatest(&m.radarRunner, context.Background(), m.updateUI, func(ctx context.Context) []embeddedRadarSample {
		samples := make([]embeddedRadarSample, 0, len(targets))
		for _, target := range targets {
			if ctx.Err() != nil {
				return nil
			}
			hash, length := termkit.FingerprintOutputTail(ansi.Strip(target.preview.Text()), 2048)
			samples = append(samples, embeddedRadarSample{target, hash, length})
		}
		return samples
	}, func(samples []embeddedRadarSample) {
		if m.quitting || !m.cfg().Terminal.IdleAttentionFallback {
			return
		}
		m.applyEmbeddedRadarSamples(samples, now)
	})
}

func (m *Module) applyEmbeddedRadarSamples(samples []embeddedRadarSample, now time.Time) {
	for _, sample := range samples {
		sess := m.findTerminalSession(sample.session.ID)
		if sess == nil || sess != sample.session || sess.RadarRevision != sample.revision || sess.Activity == "exited" {
			continue
		}
		pane := sess.activePane()
		if pane != sample.pane || pane.OutputPreview != sample.preview || !pane.Running || pane.Exited {
			continue
		}
		sess.RadarRevision++
		if sess.RadarPane != pane {
			sess.RadarPane = pane
			sess.LastTextHash, sess.LastTextLen = sample.hash, sample.length
			continue
		}
		if sample.hash != sess.LastTextHash || sample.length != sess.LastTextLen {
			sess.LastTextHash, sess.LastTextLen = sample.hash, sample.length
			sess.LastOutputAt = now
			if hasExplicitTerminalAlert(sess) || pane.ActivityHint == "attention" {
				continue
			}
			startedAt := pane.CreatedAt
			if startedAt.IsZero() {
				startedAt = sess.CreatedAt
			}
			if !startedAt.IsZero() && now.Sub(startedAt) < embeddedStartupGrace && pane.ActivityHint != "working" {
				continue
			}
			sess.Activity, sess.EverWorked, sess.WorkCyclePending = "working", true, true
			sess.NeedsAttention, sess.AttentionKind, sess.AttentionReason = false, "", ""
			continue
		}
		if sess.Activity != "working" || pane.ActivityHint != "" || now.Sub(sess.LastOutputAt) < embeddedRadarSilence {
			continue
		}
		if state, _, _ := termkit.DetectTitleActivityKind(pane.Title); state == "working" {
			continue
		}
		if m.isSessionDirectlyFocused(sess.ID) {
			sess.Activity = "idle"
			continue
		}
		sess.Activity, sess.NeedsAttention, sess.AttentionKind = "attention", true, "idle"
		sess.AttentionReason = i18n.T("t_termcmd_radar_idle_reason")
		sess.AttentionAt = now
	}
}
