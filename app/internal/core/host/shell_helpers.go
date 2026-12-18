package host

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
)

// TickMode classifies how the shell background loop should handle a 1-second tick.
type TickMode uint8

const (
	// TickSkip skips the tick completely without waking the UI thread.
	TickSkip TickMode = iota
	// TickSilent runs on the main thread without triggering a window GPU repaint (tray / hidden mode).
	TickSilent
	// TickUI runs via Window.Update so active UI state updates repaint on screen.
	TickUI
	// TickAwakeOnly checks smart-awake state silently and invalidates only if awake state changed.
	TickAwakeOnly
)

// PlanBackgroundTick decides the minimum-wakeup execution mode for one background loop tick.
func (r *FeatureRegistry) PlanBackgroundTick(now time.Time, tick int, visible, awakeTimer bool) (mode TickMode, includeUnchecked bool) {
	t := uint64(max(0, tick))
	if !visible {
		reduced := tick%10 == 0
		if !reduced && !awakeTimer && !r.NeedsUITick(now, t, false) {
			return TickSkip, false
		}
		return TickSilent, reduced
	}
	if awakeTimer || r.NeedsUITick(now, t, true) {
		return TickUI, true
	}
	if tick%10 == 0 {
		return TickAwakeOnly, false
	}
	return TickSkip, false
}

// ResolveInitialLayoutAndConfig reuses pre-resolved startup layout/config when supplied,
// avoiding duplicate disk reads between main.go and shell.New.
func ResolveInitialLayoutAndConfig(
	initLayout *appcfg.DataLayout,
	initCfg *appcfg.Config,
	initCfgErr error,
	layoutOpts appcfg.LayoutOptions,
) (layout appcfg.DataLayout, cfg appcfg.Config, layoutErr, cfgErr error) {
	if initLayout != nil && strings.TrimSpace(initLayout.Root) != "" {
		layout = *initLayout
	} else {
		layout, layoutErr = appcfg.ResolveLayout(layoutOpts)
		if layoutErr != nil {
			return appcfg.DataLayout{}, appcfg.DefaultConfig(), layoutErr, nil
		}
	}
	appcfg.SetActiveLayout(layout)
	if initCfg != nil {
		return layout, *initCfg, nil, initCfgErr
	}
	res, lerr := appcfg.Load(layout.ConfigFile)
	return layout, res.Config, nil, lerr
}

// ParseFileLocationSpec parses path, path:line, or path:line:col into a cleaned absolute file path.
func ParseFileLocationSpec(spec string) (filePath string, line, col int) {
	s := strings.Trim(strings.TrimSpace(spec), `"'`)
	for i := 0; i < 2; i++ {
		idx := strings.LastIndexByte(s, ':')
		if idx <= 1 || idx == len(s)-1 || strings.ContainsAny(s[idx+1:], `/\ `) {
			break
		}
		n, err := strconv.Atoi(s[idx+1:])
		if err != nil || n <= 0 {
			break
		}
		if i == 0 {
			line, col = n, 1
		} else {
			col, line = line, n
		}
		s = strings.TrimSpace(s[:idx])
	}
	if s == "" {
		return "", 0, 0
	}
	if !filepath.IsAbs(s) && !strings.HasPrefix(s, `\\`) {
		if abs, err := filepath.Abs(s); err == nil && strings.TrimSpace(abs) != "" {
			s = abs
		}
	}
	return filepath.Clean(s), line, col
}

// SplitJumpArgs splits a quoted Jump List argument string into argv tokens.
func SplitJumpArgs(s string) []string {
	var out []string
	var b strings.Builder
	var q rune
	inTok := false
	for _, r := range s {
		switch {
		case q != 0 && r == q:
			q = 0
		case q == 0 && (r == '"' || r == '\''):
			q, inTok = r, true
		case q == 0 && (r == ' ' || r == '\t'):
			if inTok {
				out, inTok = append(out, b.String()), false
				b.Reset()
			}
		default:
			b.WriteRune(r)
			inTok = true
		}
	}
	if inTok {
		out = append(out, b.String())
	}
	return out
}

// EvaluateSmartAwake computes the next smart-awake decision and timers from active features.
func EvaluateSmartAwake(
	now time.Time,
	mode string,
	timerUntil, graceUntil time.Time,
	gracePeriod time.Duration,
	reg *FeatureRegistry,
	fallbackReasons map[ModuleID]string,
) (want bool, reason string, nextTimer, nextGrace time.Time) {
	nextTimer, nextGrace = timerUntil, graceUntil
	switch {
	case timerUntil.After(now):
		return true, "timer", timerUntil, graceUntil
	case mode == appcfg.AwakeModeAlways:
		return true, "always", time.Time{}, graceUntil
	case mode == appcfg.AwakeModeSmart:
		nextTimer = time.Time{}
		for _, f := range reg.All() {
			if ap, ok := f.(AwakeActivityProvider); ok {
				if active, r := ap.AwakeActivityReason(); active {
					reason = strings.TrimSpace(r)
					if reason == "" {
						reason = fallbackReasons[f.ID()]
					}
					if reason == "" {
						reason = "terminal"
					}
					return true, reason, nextTimer, now.Add(gracePeriod)
				}
			}
			if m := f.Meta(); m.Loading != nil && m.Loading() {
				reason = fallbackReasons[m.ID]
				if reason == "" {
					reason = "terminal"
				}
				return true, reason, nextTimer, now.Add(gracePeriod)
			}
		}
		if graceUntil.After(now) {
			return true, "grace", nextTimer, graceUntil
		}
		return false, "", nextTimer, graceUntil
	default:
		return false, "", time.Time{}, time.Time{}
	}
}

// PrivacyMaskEnabled returns whether screenshot-safe privacy masking is active on h (defaults to true).
func PrivacyMaskEnabled(h HostContext) bool {
	if h == nil {
		return true
	}
	return h.Config().PrivacyMask
}

// SetPrivacyMask updates Config.PrivacyMask, persists asynchronously, broadcasts ConfigChangedEvent,
// and triggers an immediate coalesced UI & Shell chrome repaint.
func SetPrivacyMask(h HostContext, enabled bool) {
	if h == nil {
		return
	}
	changed := false
	h.UpdateConfig(func(cfg *appcfg.Config) {
		if cfg.PrivacyMask != enabled || !cfg.PrivacyMaskInitialized {
			cfg.SetPrivacyMask(enabled)
			changed = true
		}
	})
	if !changed {
		return
	}
	h.SaveConfigAsync()
	if ev := h.Events(); ev != nil {
		uistore.Publish(ev, ConfigChangedEvent{Reason: "privacy_mask"})
	}
	h.TrackFeature("switch", "privacy.mask.toggle", string(h.ActiveModule()), map[string]any{"enabled": enabled})
	titleKey, descKey, kind := "t_privacy_toast_off_title", "t_privacy_toast_off_desc", "warning"
	if enabled {
		titleKey, descKey, kind = "t_privacy_toast_on_title", "t_privacy_toast_on_desc", "success"
	}
	h.Toast(ToastSpec{
		ID:          "privacy-mask-toggle",
		Title:       i18n.T(titleKey),
		Description: i18n.T(descKey),
		Kind:        kind,
	})
	uikit.BumpChrome()
	uikit.BumpUI()
}

// TogglePrivacyMask flips Config.PrivacyMask and broadcasts the change across the entire workbench.
func TogglePrivacyMask(h HostContext) bool {
	next := !PrivacyMaskEnabled(h)
	SetPrivacyMask(h, next)
	return next
}
