package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/modules/assistant"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var setupProtocolList = []struct {
	id    ir.ProtocolID
	label func() string
}{
	{ir.ProtocolOpenAIChat, func() string { return "Chat" }},
	{ir.ProtocolOpenAIResponses, func() string { return "Responses" }},
	{ir.ProtocolAnthropicMessages, func() string { return "Claude" }},
	{ir.ProtocolGemini, func() string { return "Gemini" }},
	{ir.ProtocolGrokResponses, func() string { return "Grok" }},
	{ir.ProtocolKiroEventStream, func() string { return tr("protocol_kiro") }},
}

type welcomeServiceStripKey struct {
	engineID           string
	label              string
	target             string
	protocol           string
	authHint           string
	origin             assistant.SourceOrigin
	localReuseOn       bool
	detectedLocalCount int
	privacyMask        bool
}

type serviceDrawerCatalogKey struct {
	activeEngineID     string
	activeLabel        string
	activeTarget       string
	activeProtocol     string
	activeAuthHint     string
	activeOrigin       assistant.SourceOrigin
	localReuseOn       bool
	settingsCorrupt    bool
	detectedLocalCount int
	sourcesSig         string
	privacyMask        bool
}

type setupFormKey struct {
	hasCustom   bool
	saving      bool
	customBase  string
	customModel string
	customProto ir.ProtocolID
}

// modelButtonLabel preserves both provider/source and model name (e.g. "Claude Code · claude-opus-5-5")
// so users always see which service handles their chat right on the composer pill.
func modelButtonLabel(src assistant.Source) string {
	if src.ID == "" {
		return ""
	}
	return uikit.TruncateText(strings.TrimSpace(src.Label), 36)
}

func sourceOriginLabel(origin assistant.SourceOrigin) string {
	switch origin {
	case assistant.SourceOriginGateway:
		return tr("model_group_gateway")
	case assistant.SourceOriginLocalAgent:
		return tr("model_group_local_agent")
	case assistant.SourceOriginCustom:
		return tr("model_group_custom")
	case assistant.SourceOriginProfile:
		return tr("model_group_configured")
	default:
		return tr("model_group_configured")
	}
}

func sourceOriginColors(p uikit.Palette, origin assistant.SourceOrigin) (bg, fg s.Color) {
	switch origin {
	case assistant.SourceOriginGateway:
		return p.AccentSoft, p.Accent
	case assistant.SourceOriginLocalAgent:
		return p.CyanSoft, p.Cyan
	case assistant.SourceOriginCustom:
		return p.SuccessSoft, p.Success
	default:
		return p.SurfaceSub, p.TextSecondary
	}
}

func sourceProtocolLabel(proto string) string {
	switch ir.ProtocolID(strings.TrimSpace(proto)) {
	case ir.ProtocolOpenAIChat:
		return "OpenAI Chat"
	case ir.ProtocolOpenAIResponses:
		return "OpenAI Responses"
	case ir.ProtocolAnthropicMessages:
		return "Anthropic Claude"
	case ir.ProtocolGemini:
		return "Google Gemini"
	case ir.ProtocolGrokResponses:
		return "xAI Grok"
	case ir.ProtocolKiroEventStream:
		return tr("protocol_kiro")
	default:
		return strings.TrimSpace(proto)
	}
}

func sourceAuthLabel(authHint string) string {
	switch strings.TrimSpace(authHint) {
	case "gateway_token":
		return tr("auth_gateway_token")
	case "auth_token":
		return tr("auth_bearer")
	case "api_key":
		return tr("auth_api_key")
	case "custom_header":
		return tr("auth_custom_header")
	case "local":
		return tr("auth_local")
	case "none":
		return tr("auth_none")
	default:
		return ""
	}
}

func sourceMenuLabel(src assistant.Source) string {
	lbl := strings.TrimSpace(src.Label)
	compactTarget := assistant.CompactTargetForWidth(src.Target, 28)
	if compactTarget == "" {
		return uikit.TruncateText(lbl, 52)
	}
	// Reserve budget for the trailing endpoint suffix so long model names never truncate it away.
	suffix := " (" + compactTarget + ")"
	const maxMenuRunes = 62
	prefixBudget := maxMenuRunes - len([]rune(suffix))
	if prefixBudget < 16 {
		prefixBudget = 16
	}
	return uikit.TruncateText(lbl, prefixBudget) + suffix
}

func sourceMenuLabels(list []assistant.Source) []string {
	labels := make([]string, len(list))
	counts := make(map[string]int, len(list))
	for i, src := range list {
		labels[i] = sourceMenuLabel(src)
		counts[labels[i]]++
	}
	for i, src := range list {
		if counts[labels[i]] > 1 {
			labels[i] = src.Label + " (" + src.Target + ")"
		}
	}
	return labels
}

func sourceTooltip(src assistant.Source) string {
	if src.ID == "" {
		return ""
	}
	var parts []string
	if src.Origin != "" {
		parts = append(parts, sourceOriginLabel(src.Origin))
	}
	if lbl := strings.TrimSpace(src.Label); lbl != "" {
		parts = append(parts, lbl)
	}
	if tgt := strings.TrimSpace(src.Target); tgt != "" {
		if src.Origin == assistant.SourceOriginGateway {
			tgt = tr("service_candidates") + " · " + tgt
		}
		parts = append(parts, tgt)
	}
	if proto := sourceProtocolLabel(src.Protocol); proto != "" {
		parts = append(parts, proto)
	}
	return strings.Join(parts, " · ")
}

func turnServiceTooltip(modelLabel, modelTarget string, src assistant.Source, hits []assistant.ServiceHit) string {
	var parts []string
	if src.ID != "" && src.Origin != "" {
		parts = append(parts, sourceOriginLabel(src.Origin))
	}
	if lbl := strings.TrimSpace(modelLabel); lbl != "" {
		parts = append(parts, lbl)
	} else if src.Label != "" {
		parts = append(parts, src.Label)
	}
	if tgt := firstNonEmpty(strings.TrimSpace(modelTarget), strings.TrimSpace(src.Target)); tgt != "" && len(hits) == 0 {
		if src.Origin == assistant.SourceOriginGateway && tgt == src.Target {
			tgt = tr("service_candidates") + " · " + tgt
		}
		parts = append(parts, tgt)
	}
	if src.ID != "" {
		if proto := sourceProtocolLabel(src.Protocol); proto != "" {
			parts = append(parts, proto)
		}
	}
	lines := []string{strings.Join(parts, " · ")}
	for _, hit := range hits {
		lines = append(lines, serviceHitLine(hit))
	}
	return strings.Join(lines, "\n")
}

func serviceHitLine(hit assistant.ServiceHit) string {
	if hit.Name == "" {
		return hit.Target
	}
	return hit.Name + " · " + hit.Target
}

func turnServiceLabel(target string, src assistant.Source, hits []assistant.ServiceHit) string {
	if len(hits) == 0 {
		if src.Origin == assistant.SourceOriginGateway && target == src.Target {
			return tr("service_candidates") + " · " + assistant.CompactTargetForWidth(target, 36)
		}
		return assistant.CompactTargetForWidth(target, 36)
	}
	latest := hits[0]
	_, upstream, ok := strings.Cut(latest.Target, " → ")
	label := assistant.CompactTargetForWidth(latest.Target, 36)
	if ok {
		label = assistant.CompactTargetForWidth(upstream, 32)
	}
	if latest.Name != "" && (ok || latest.Name != src.Provider) {
		label = uikit.TruncateText(latest.Name, 24) + " · " + label
	}
	return label + " · " + i18n.Tf("t_assistant_service_count", i18n.Args{"count": len(hits)})
}

func maskAssistantTarget(target string, masked bool) string {
	if !masked || strings.TrimSpace(target) == "" {
		return target
	}
	if left, right, ok := strings.Cut(target, " → "); ok {
		candidates := strings.Split(right, ", ")
		for i, raw := range candidates {
			candidates[i] = privacy.MaskEndpoint(raw)
		}
		return privacy.MaskEndpoint(left) + " → " + strings.Join(candidates, ", ")
	}
	if !strings.Contains(target, "://") && strings.ContainsAny(target, "/\\") {
		return privacy.MaskFreeText(target)
	}
	return privacy.MaskEndpoint(target)
}

func maskAssistantSource(src assistant.Source, masked bool) assistant.Source {
	if !masked {
		return src
	}
	src.Label = privacy.MaskFreeText(src.Label)
	src.Target = maskAssistantTarget(src.Target, true)
	return src
}

func (m *Module) sourceMenuLabels(list []assistant.Source) []string {
	masked := m.privacyMask()
	if !masked {
		return sourceMenuLabels(list)
	}
	safe := make([]assistant.Source, len(list))
	for i, src := range list {
		safe[i] = maskAssistantSource(src, true)
	}
	return sourceMenuLabels(safe)
}

func (m *Module) sourceTooltip(src assistant.Source) string {
	return sourceTooltip(maskAssistantSource(src, m.privacyMask()))
}

func (m *Module) renderTurnService(p uikit.Palette, modelLabel, target string, src assistant.Source, hits []assistant.ServiceHit) {
	masked := m.privacyMask()
	if !masked {
		renderTurnService(p, modelLabel, target, src, hits)
		return
	}
	safeSrc := maskAssistantSource(src, true)
	safeModel := privacy.MaskFreeText(modelLabel)
	safeTarget := maskAssistantTarget(target, true)
	var safeHits []assistant.ServiceHit
	if len(hits) > 0 {
		safeHits = make([]assistant.ServiceHit, len(hits))
		for i, h := range hits {
			h.Name = privacy.MaskFreeText(h.Name)
			h.Target = maskAssistantTarget(h.Target, true)
			safeHits[i] = h
		}
	}
	renderTurnService(p, safeModel, safeTarget, safeSrc, safeHits)
}

func renderTurnService(p uikit.Palette, modelLabel, target string, src assistant.Source, hits []assistant.ServiceHit) {
	tip := turnServiceTooltip(modelLabel, target, src, hits)
	ui.Box().Style(s.NoShrink(true)).Tooltip(tip).Children(func() {
		uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, uikit.TruncateText(modelLabel, 42))
	})
	if label := turnServiceLabel(target, src, hits); label != "" {
		ui.Box().Style(s.MinWidth(0)).Tooltip(tip).Children(func() {
			ui.Text(label).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
		})
	}
}

func sourcesListSignature(lists ...[]assistant.Source) string {
	var b strings.Builder
	for i, list := range lists {
		if i > 0 {
			b.WriteByte('|')
		}
		for _, src := range list {
			b.WriteString(src.ID)
			b.WriteByte(':')
			b.WriteString(string(src.Origin))
			b.WriteByte(':')
			b.WriteString(src.Label)
			b.WriteByte(':')
			b.WriteString(src.Target)
			b.WriteByte(':')
			b.WriteString(src.Protocol)
			b.WriteByte(':')
			b.WriteString(src.AuthHint)
			b.WriteByte(';')
		}
	}
	return b.String()
}

// renderWelcomeServiceStrip renders a quiet, single-line clickable pill right above
// the empty-state Composer so users immediately see which service & endpoint handle
// their conversation before sending a message.
func (m *Module) renderWelcomeServiceStrip(p uikit.Palette) {
	ui.DynamicOn(func() welcomeServiceStripKey {
		m.composerRev.Track()
		src := m.source(m.chatDraft.Engine)
		return welcomeServiceStripKey{
			engineID:           src.ID,
			label:              src.Label,
			target:             src.Target,
			protocol:           src.Protocol,
			authHint:           src.AuthHint,
			origin:             src.Origin,
			localReuseOn:       m.localAgentReuseAllowed(),
			detectedLocalCount: len(m.discoveredLocalAgents),
			privacyMask:        m.privacyMask(),
		}
	}, func(wk welcomeServiceStripKey) {
		src := m.source(wk.engineID)
		if src.ID == "" {
			btn := ui.ButtonBase().Key("as_welcome_service_empty").Label(tr("model_none")).Tooltip(tr("service_empty_notice")).Style(
				s.MinHeight(28),
				s.Padding(4, 12),
				s.Radius(99),
				s.Align(s.Center),
				s.Gap(7),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Background(p.WarningSoft.Alpha(0.75)),
				s.BorderWidth(1),
				s.BorderColor(p.Warning.Alpha(0.45)),
				s.Hover(s.Background(p.WarningSoft), s.BorderColor(p.Warning.Alpha(0.70))),
				uikit.ControlMotion,
			)
			btn.OnClick(uikit.Action(m.openSetupDrawer))
			btn.Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Warning), s.NoShrink(true))
				ui.Text(tr("model_none")).Style(
					s.FontSize(p.FS(11.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Warning),
					s.SingleLine(true),
				)
				if !wk.localReuseOn && wk.detectedLocalCount > 0 {
					ui.Text("· "+i18n.Tf("t_assistant_service_local_disabled_hint", i18n.Args{"count": wk.detectedLocalCount})).Style(
						s.FontSize(p.FS(11)),
						s.TextColor(p.TextSecondary),
						s.SingleLine(true),
					)
				}
				ui.Text(tr("service_configure")).Style(
					s.FontSize(p.FS(11)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Accent),
					s.SingleLine(true),
				)
				ui.Icon(uikit.IconChevronRight).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Accent), s.NoShrink(true))
			})
			return
		}

		originBg, originFg := sourceOriginColors(p, src.Origin)
		displaySrc := maskAssistantSource(src, wk.privacyMask)
		host := assistant.CompactTargetForWidth(displaySrc.Target, 36)
		btn := ui.ButtonBase().Key("as_welcome_service_strip").Label(tr("service_drawer_title")).Tooltip(sourceTooltip(displaySrc)).Style(
			s.MinHeight(28),
			s.MaxWidth(p.FS(760)),
			s.Padding(3, 10, 3, 6),
			s.Radius(99),
			s.Align(s.Center),
			s.Gap(7),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Background(p.SurfaceSub.Alpha(0.85)),
			s.BorderWidth(1),
			s.BorderColor(p.Border.Alpha(0.75)),
			s.Hover(s.Background(p.CardHover), s.BorderColor(p.AccentBorder.Alpha(0.55))),
			uikit.ControlMotion,
		)
		btn.OnClick(uikit.Action(m.openSetupDrawer))
		btn.Children(func() {
			uikit.RenderTinyTag(p, originBg, originFg, sourceOriginLabel(displaySrc.Origin))
			if brandID := modelBrandID(displaySrc); brandID != "" && uikit.LookupBrandIcon(brandID) != nil {
				uikit.RenderAgentGlyph(p, brandID, 12, p.Text)
			}
			ui.Text(uikit.TruncateText(displaySrc.Label, 42)).Style(
				s.FontSize(p.FS(11.5)),
				s.FontWeight(s.Weight(p.FW(600))),
				s.TextColor(p.Text),
				s.SingleLine(true),
			)
			if host != "" {
				ui.Text("·").Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Text(uikit.TruncateText(host, 36)).Style(
					s.FontSize(p.FS(11)),
					s.TextColor(p.TextSecondary),
					s.SingleLine(true),
				)
			}
			ui.Text(tr("service_switch")).Style(
				s.FontSize(p.FS(11)),
				s.FontWeight(s.Weight(p.FW(600))),
				s.TextColor(p.Accent),
				s.SingleLine(true),
				s.NoShrink(true),
			)
			ui.Icon(uikit.IconChevronRight).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Accent), s.NoShrink(true))
		})
	})
}

// renderSetupDrawer renders the Order 34 unified "Model & Service Sources" slide-out drawer:
// 1. Active Service inspection card (origin, model, endpoint, protocol, auth);
// 2. Grouped Available Sources switcher + 1-click Local Agent Reuse toggle;
// 3. Custom Direct Model configuration form (with Save & Clear).
func (m *Module) renderSetupDrawer(p uikit.Palette) {
	c := ui.Current()
	ui.Show(func() bool {
		m.drawerRev.Track()
		return m.setupDrawerOpen && !m.settingsPending()
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("as-setup", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.drawerRev.Track()
					return m.saving
				},
				OnClose: uikit.Action(m.closeSetupDrawer),
			})
			back := ui.Box().Key("as-setup-back").Style(
				s.Position(s.Absolute),
				s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop),
				s.ZIndex(34),
				uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 34)

			panelBg := p.Drawer
			if panelBg.A == 0 {
				panelBg = p.Card
			}

			panel := ui.Column().Key("as-setup-panel").Role(ui.RoleDialog).Label(tr("service_drawer_title")).Selectable().Style(
				s.Position(s.Absolute),
				s.Top(uikit.OverlaySafeTop(c)),
				s.Bottom(uikit.DialogMaskHintReserve),
				s.InsetEnd(0),
				drawerWidthAttr(c, 540),
				s.ZIndex(35),
				s.Background(panelBg),
				s.BorderColor(p.Border),
				s.BorderWidth(s.Pad(1, 0, 1, 1).Logical()),
				s.Radius(12, 0, 0, 12),
				s.Shadow(s.BoxShadow{X: -6, Y: 0, Blur: 22, Spread: 0, Color: p.ShadowDrawer}),
				m.drawerMotion(),
			)
			mask.BindPanel(panel)
			panel.Children(func() {
				// Header bar.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(12, 16),
					s.Gap(8),
					s.Align(s.Center),
					s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(p.Divider),
					s.NoShrink(true),
				).Children(func() {
					ui.Icon(uikit.IconSliders).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(tr("service_drawer_title")).Style(
						s.FontSize(p.FS(14)),
						s.FontWeight(s.Weight(p.FW(700))),
						s.TextColor(p.Text),
						s.Grow(1),
						s.SingleLine(true),
					)
					uikit.RenderIconButton(p, "as_setup_close", uikit.IconClose, tr("drawer_close"), false, m.closeSetupDrawer)
				})

				sv := ui.ScrollView().Key("as-setup-scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
				uikit.AttachResponsiveWheelScroll(sv, nil)
				sv.Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16, 24, 16), s.Gap(16)).Children(func() {
						// Section 1 + 2: Active Service Summary + Grouped Source Switcher + Local Agent Reuse Toggle.
						m.renderServiceDrawerCatalog(p)

						// Subtle section divider before Custom Direct form.
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Divider))

						// Section 3: Custom Direct Model Form (scoped DynamicOn so typing never loses focus).
						m.renderServiceDrawerCustomForm(p)
					})
				})
			})
		})
	})
}

func (m *Module) renderServiceDrawerCatalog(p uikit.Palette) {
	ui.DynamicOn(func() serviceDrawerCatalogKey {
		m.composerRev.Track()
		m.drawerRev.Track()
		cur := m.source(m.chatDraft.Engine)
		return serviceDrawerCatalogKey{
			activeEngineID:     cur.ID,
			activeLabel:        cur.Label,
			activeTarget:       cur.Target,
			activeProtocol:     cur.Protocol,
			activeAuthHint:     cur.AuthHint,
			activeOrigin:       cur.Origin,
			localReuseOn:       m.localAgentReuseAllowed(),
			settingsCorrupt:    m.settingsCorrupt,
			detectedLocalCount: len(m.discoveredLocalAgents),
			sourcesSig:         sourcesListSignature(m.gatewaySources, m.configuredSources, m.customSources, m.localAgentSources, m.nonCLISources()),
			privacyMask:        m.privacyMask(),
		}
	}, func(ck serviceDrawerCatalogKey) {
		cur := maskAssistantSource(m.source(ck.activeEngineID), ck.privacyMask)

		// 1. Active Service Detail Card.
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Text(tr("service_current_title")).Style(
				s.FontSize(p.FS(12)),
				s.FontWeight(s.Weight(p.FW(600))),
				s.TextColor(p.TextSecondary),
				s.SingleLine(true),
			)
			if cur.ID == "" {
				ui.Row().Key("as_srv_active_empty").Style(
					s.Width(s.Fill),
					s.Padding(10, 12),
					s.Radius(10),
					s.Gap(8),
					s.Align(s.Center),
					s.Background(p.WarningSoft.Alpha(0.65)),
					s.BorderWidth(1),
					s.BorderColor(p.Warning.Alpha(0.35)),
				).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
					ui.Text(tr("service_empty_notice")).Style(
						s.FontSize(p.FS(11.5)),
						s.TextColor(p.Text),
						s.Grow(1),
						s.MinWidth(0),
					)
				})
			} else {
				originBg, originFg := sourceOriginColors(p, cur.Origin)
				ui.Column().Key("as_srv_active_card").Style(
					s.Width(s.Fill),
					s.Padding(12, 14),
					s.Radius(10),
					s.Gap(8),
					s.Background(p.SurfaceSub),
					s.BorderWidth(1),
					s.BorderColor(p.Border),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
						if brandID := modelBrandID(cur); brandID != "" && uikit.LookupBrandIcon(brandID) != nil {
							uikit.RenderAgentGlyph(p, brandID, 14, p.Text)
						} else {
							ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
						}
						ui.Text(cur.Label).Style(
							s.FontSize(p.FS(13)),
							s.FontWeight(s.Weight(p.FW(700))),
							s.TextColor(p.Text),
							s.Grow(1),
							s.MinWidth(0),
						)
						uikit.RenderTinyTag(p, originBg, originFg, sourceOriginLabel(cur.Origin))
					})

					renderServiceMetaRow := func(label, val string) {
						if strings.TrimSpace(val) == "" {
							return
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
							ui.Text(label).Style(
								s.FontSize(p.FS(11)),
								s.TextColor(p.TextMuted),
								s.Width(p.FS(72)),
								s.NoShrink(true),
								s.SingleLine(true),
							)
							ui.Text(val).Style(
								s.FontSize(p.FS(11.5)),
								s.FontWeight(s.Weight(p.FW(500))),
								s.TextColor(p.TextSecondary),
								s.Grow(1),
								s.MinWidth(0),
							)
						})
					}

					endpointLabel := tr("service_field_endpoint")
					if cur.Origin == assistant.SourceOriginGateway {
						endpointLabel = tr("service_candidates")
					}
					renderServiceMetaRow(endpointLabel, cur.Target)
					renderServiceMetaRow(tr("service_field_protocol"), sourceProtocolLabel(cur.Protocol))
					renderServiceMetaRow(tr("service_field_auth"), sourceAuthLabel(cur.AuthHint))

					if cur.Origin == assistant.SourceOriginLocalAgent {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Padding(2, 0, 0, 0)).Children(func() {
							ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.Cyan), s.NoShrink(true))
							ui.Text(tr("service_local_reuse_note")).Style(
								s.FontSize(p.FS(11)),
								s.TextColor(p.TextMuted),
								s.Grow(1),
								s.MinWidth(0),
							)
						})
					}
				})
			}
		})

		// 2. Local Agent Auto-Reuse Switch + Grouped Source Switcher.
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(tr("service_sources_section")).Style(
					s.FontSize(p.FS(12)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.TextSecondary),
					s.Grow(1),
					s.SingleLine(true),
				)
				uikit.RenderPillButton(p, "as_setup_gateway", uikit.IconGateway, tr("setup_gateway_link"), false, func() {
					m.closeSetupDrawer()
					if m.h != nil {
						m.h.Navigate(host.ModuleGateway, nil)
					}
				})
			})

			// Local Agent auto-reuse segmented switch row.
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(9, 12),
				s.Radius(10),
				s.Gap(6),
				s.Background(p.SurfaceSub.Alpha(0.75)),
				s.BorderWidth(1),
				s.BorderColor(p.Border.Alpha(0.75)),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
					ui.Text(tr("service_reuse_local")).Style(
						s.FontSize(p.FS(12)),
						s.FontWeight(s.Weight(p.FW(500))),
						s.TextColor(p.Text),
						s.Grow(1),
						s.MinWidth(0),
					)
					reuseIdx := 0
					if ck.localReuseOn {
						reuseIdx = 1
					}
					reuseSig := ui.NewSignal(reuseIdx)
					firstReuse := true
					ui.Watch(reuseSig.Get, func(idx, _ int) {
						if firstReuse {
							firstReuse = false
							return
						}
						if m.settingsCorrupt {
							if idx != 0 {
								reuseSig.Set(0)
							}
							return
						}
						m.setLocalAgentReuse(idx == 1)
					})
					seg := uikit.RenderSegmented(p, reuseSig, tr("cfg_cli_off"), tr("cfg_cli_on"))
					seg.Key("as_srv_local_reuse_seg").Style(s.NoShrink(true))
					seg.Choice(0).Style(s.Padding(3, 10), s.FontSize(p.FS(11)), s.MinHeight(24))
					seg.Choice(1).Style(s.Padding(3, 10), s.FontSize(p.FS(11)), s.MinHeight(24))
				})
				if !ck.localReuseOn && ck.detectedLocalCount > 0 {
					ui.Text(i18n.Tf("t_assistant_service_local_disabled_hint", i18n.Args{"count": ck.detectedLocalCount})).Style(
						s.FontSize(p.FS(11)),
						s.TextColor(p.TextMuted),
					)
				}
			})

			// Grouped source list.
			renderGroup := func(groupKey, title string, list []assistant.Source) {
				if len(list) == 0 {
					return
				}
				ui.Column().Key("as_srv_grp_"+groupKey).Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					ui.Text(fmt.Sprintf("%s (%d)", title, len(list))).Style(
						s.FontSize(p.FS(11)),
						s.FontWeight(s.Weight(p.FW(600))),
						s.TextColor(p.TextMuted),
						s.SingleLine(true),
					)
					for _, item := range list {
						src := maskAssistantSource(item, ck.privacyMask)
						active := src.ID == ck.activeEngineID
						host := assistant.CompactTargetForWidth(src.Target, 38)
						proto := sourceProtocolLabel(src.Protocol)
						var subParts []string
						if host != "" {
							subParts = append(subParts, host)
						}
						if proto != "" {
							subParts = append(subParts, proto)
						}
						subText := strings.Join(subParts, " · ")

						rowBg := p.Card.Alpha(0.75)
						rowBorder := p.Border.Alpha(0.75)
						if active {
							rowBg = p.AccentSoft.Alpha(0.65)
							rowBorder = p.AccentBorder.Alpha(0.65)
						}

						btn := ui.ButtonBase().Key("as_srv_src_"+src.ID).Label(src.Label).Tooltip(sourceTooltip(src)).Style(
							s.Width(s.Fill),
							s.Padding(8, 10),
							s.Radius(9),
							s.Align(s.Center),
							s.Gap(8),
							s.Cursor(s.CursorPointer),
							s.Background(rowBg),
							s.BorderWidth(1),
							s.BorderColor(rowBorder),
							s.Hover(s.Background(p.CardHover), s.BorderColor(p.AccentBorder.Alpha(0.65))),
							uikit.ControlMotion,
						)
						btn.OnClick(uikit.Action(func() {
							m.selectModelSource(src.ID)
						}))
						btn.Children(func() {
							if brandID := modelBrandID(src); brandID != "" && uikit.LookupBrandIcon(brandID) != nil {
								uikit.RenderAgentGlyph(p, brandID, 14, p.Text)
							} else {
								ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
							}
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text(uikit.TruncateText(src.Label, 48)).Style(
									s.FontSize(p.FS(12)),
									s.FontWeight(s.Weight(p.FW(600))),
									s.TextColor(p.Text),
									s.SingleLine(true),
								)
								if subText != "" {
									ui.Text(uikit.TruncateText(subText, 56)).Style(
										s.FontSize(p.FS(10.5)),
										s.TextColor(p.TextMuted),
										s.SingleLine(true),
									)
								}
							})
							if active {
								uikit.RenderTinyTag(p, p.Accent, p.AccentText, tr("service_active_badge"))
							} else {
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, tr("service_use_btn"))
							}
						})
					}
				})
			}

			if len(m.gatewaySources)+len(m.configuredSources)+len(m.customSources)+len(m.localAgentSources) > 0 {
				renderGroup("gateway", tr("model_group_gateway"), m.gatewaySources)
				renderGroup("configured", tr("model_group_configured"), m.configuredSources)
				renderGroup("custom", tr("model_group_custom"), m.customSources)
				renderGroup("local_agent", tr("model_group_local_agent"), m.localAgentSources)
			} else if fallback := m.nonCLISources(); len(fallback) > 0 {
				renderGroup("configured", tr("model_group_configured"), fallback)
			}
		})
	})
}

func (m *Module) renderServiceDrawerCustomForm(p uikit.Palette) {
	ui.DynamicOn(func() setupFormKey {
		m.drawerRev.Track()
		return setupFormKey{
			hasCustom:   m.custom.Valid(),
			saving:      m.saving,
			customBase:  m.custom.Upstream.BaseURL,
			customModel: m.custom.Name,
			customProto: m.custom.Upstream.Protocol,
		}
	}, func(fk setupFormKey) {
		ui.Column().Style(s.Width(s.Fill), s.Gap(11)).Children(func() {
			ui.Text(tr("service_custom_section")).Style(
				s.FontSize(p.FS(12)),
				s.FontWeight(s.Weight(p.FW(600))),
				s.TextColor(p.TextSecondary),
				s.SingleLine(true),
			)

			// Protocol segmented selector across all 6 protocols.
			uikit.RenderFieldLabel(p, tr("protocol"), "")
			protoIdx := 0
			for i, item := range setupProtocolList {
				if item.id == m.setup.Upstream.Protocol {
					protoIdx = i
					break
				}
			}
			protoSig := ui.NewSignal(protoIdx)
			firstProto := true
			ui.Watch(protoSig.Get, func(idx, _ int) {
				if firstProto {
					firstProto = false
					return
				}
				if idx >= 0 && idx < len(setupProtocolList) {
					m.setup.Upstream.Protocol = setupProtocolList[idx].id
				}
			})
			labels := make([]string, len(setupProtocolList))
			for i, item := range setupProtocolList {
				labels[i] = item.label()
			}
			seg := uikit.RenderSegmented(p, protoSig, labels...)
			seg.Key("as_setup_proto_seg").Style(s.Width(s.Fill), s.NoShrink(false))
			for i := range labels {
				seg.Choice(i).Style(s.Padding(4, 7), s.FontSize(p.FS(11)), s.NoShrink(false), s.Shrink(1), s.MinWidth(0))
			}

			// Base URL.
			uikit.RenderFieldLabel(p, tr("api_url"), "")
			uikit.RenderStyledInputDynamicPassword(p, "as_setup_base", &m.setup.Upstream.BaseURL, tr("api_url"), tr("api_url"), func() bool {
				m.drawerRev.Track()
				return m.privacyMask() && privacy.IsPrivateEndpoint(m.setup.Upstream.BaseURL)
			})

			// Masked API Key.
			keyPlaceholder := tr("api_key")
			if m.customKey != "" {
				keyPlaceholder = "••••••••"
			}
			uikit.RenderFieldLabel(p, tr("api_key"), "")
			uikit.RenderStyledInput(p, "as_setup_key", &m.setup.Upstream.APIKey, keyPlaceholder, tr("api_key"), true)
			if m.customKey != "" {
				ui.Text(tr("chat_key")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
			}

			// Model Name.
			uikit.RenderFieldLabel(p, tr("model"), "")
			uikit.RenderStyledInput(p, "as_setup_model", &m.setup.Name, tr("model"), tr("model"), false)

			// Single concise security note.
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Text(tr("private")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
			})

			// Action bar: optional Clear Custom Model + Save.
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Gap(8),
				s.Padding(8, 0, 0, 0),
				s.BorderWidth(1, 0, 0, 0),
				s.BorderColor(p.Divider),
			).Children(func() {
				if fk.hasCustom {
					uikit.RenderDangerAction(p, "as_setup_clear", uikit.IconTrash, tr("service_clear_custom"), m.clearCustomModel)
				}
				ui.Spacer()
				uikit.RenderPrimaryAction(p, "as_setup_save", uikit.IconSave, tr("save"), m.saveModel)
			})
		})
	})
}
