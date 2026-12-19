package ui

import (
	"agent_deck/internal/core/uikit"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// sshTunnelPortCheckCache 缓存端口可用性探测结果，避免 60fps 渲染每帧执行 net.Listen 系统调用
var (
	sshTunnelPortMu        sync.Mutex
	sshTunnelPortKey       string
	sshTunnelPortAvail     bool
	sshTunnelPortSuggest   int
	sshTunnelPortCheckedAt time.Time
)

func cachedCheckTunnelLocalPort(bindHost string, port int) (avail bool, suggested int) {
	if port <= 0 || port > 65535 {
		return true, 0
	}
	host := firstNonEmpty(strings.TrimSpace(bindHost), "127.0.0.1")
	key := fmt.Sprintf("%s:%d", host, port)
	now := time.Now()
	sshTunnelPortMu.Lock()
	if sshTunnelPortKey == key && now.Sub(sshTunnelPortCheckedAt) < 2*time.Second {
		a, s := sshTunnelPortAvail, sshTunnelPortSuggest
		sshTunnelPortMu.Unlock()
		return a, s
	}
	sshTunnelPortMu.Unlock()

	a, s := sshcore.CheckLocalPortAvailable(host, port)
	sshTunnelPortMu.Lock()
	sshTunnelPortKey = key
	sshTunnelPortAvail = a
	sshTunnelPortSuggest = s
	sshTunnelPortCheckedAt = now
	sshTunnelPortMu.Unlock()
	return a, s
}

func (a *Module) hasSSHModalOpen() bool {
	if a.sshWS == nil {
		return false
	}
	ws := a.sshWS
	return ws.hostModal.Open || ws.folderModal.Open || ws.tunnelModal.Open ||
		ws.importModal.Open || ws.exportModal.Open || ws.snippetModal.Open ||
		ws.settingsModalOpen || ws.keyVaultModal.Open || ws.credPromptModal.Open ||
		ws.challengeModal.Open ||
		ws.hostKeyModal.Open || ws.dangerModal.Open || ws.snippetParamModal.Open ||
		ws.paletteModal.Open || ws.sftpOpModal.Open ||
		ws.macroModal.Open || ws.hlRulesModal.Open || ws.multilinePasteModal.Open ||
		ws.watchModal.Open || ws.sftpSearchModal.Open || ws.sftpTailModal.Open ||
		ws.sftpDiffModal.Open || ws.extEditConflictModal.Open || ws.clusterModal.Open ||
		ws.httpShareModal.Open || ws.vaultLockModal.Open || ws.revProxyModal.Open ||
		ws.tabRenameModal.Open || ws.aiCopilotModal.Open || ws.moveTargetModal.Open ||
		ws.sftpBookmarkModal.Open
}

// renderSSHModals 统一渲染 SSH 模块的全部弹窗（含扩展运维弹窗、移动目标弹窗与 AI 运维副驾）
func (a *Module) renderSSHModals(p uikit.Palette) {
	if a.sshWS == nil {
		return
	}
	a.renderSSHHostModal(p)
	a.renderSSHFolderModal(p)
	a.renderSSHTunnelModal(p)
	a.renderSSHImportModal(p)
	a.renderSSHExportModal(p)
	a.renderSSHSnippetModal(p)
	a.renderSSHSettingsModal(p)
	a.renderSSHKeyVaultModal(p)
	a.renderSSHCredPromptModal(p)
	a.renderSSHChallengeModal(p)
	a.renderSSHHostKeyConfirmModal(p)
	a.renderSSHDangerGuardModal(p)
	a.renderSSHSnippetParamModal(p)
	a.renderSSHCommandPaletteModal(p)
	a.renderSSHSFTPOpModal(p)
	a.renderSSHMoveTargetModal(p)
	a.renderSSHExtModals(p)
	a.renderSSHAICopilotModal(p)
}

// sshModalWidth 按语言适度放宽非 CJK 弹窗宽度，并以窗口宽度 winW-32 兜底
func (a *Module) sshModalWidth(cjkW, nonCJKW float32) float32 {
	c := ui.Current()
	w := cjkW
	if !a.isCJK() {
		w = nonCJKW
	}
	if winW := c.Size().Peek().Width; winW > 0 && winW-32 < w {
		w = max(float32(320), winW-32)
	}
	return w
}

// renderSSHLTRInput 渲染强制从左到右（LTR）的等宽技术输入框，防止 RTL 环境下 IP:Port、路径与命令反转
func (a *Module) renderSSHLTRInput(p uikit.Palette, key string, val *string, placeholder, a11yLabel string, password bool, onChange ...func(string)) {
	box := ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(4, 9), style.Align(style.Center)).Direction(ui.LeftToRight)
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		inp := ui.TextInputBase(uikit.BindString(val, onChange...)).
			Placeholder(placeholder).
			Password(password)
		inp.Key(key).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(
			p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight).
			Label(a11yLabel)
	})
}

func (a *Module) renderSSHLTRInputDynamicPassword(p uikit.Palette, key string, val *string, placeholder, a11yLabel string, passwordFn func() bool, onChange ...func(string)) {
	sig := uikit.BindString(val, onChange...)
	ui.Watch(func() string {
		a.modalRev.Track()
		return *val
	}, func(value, _ string) {
		if sig.Peek() != value {
			sig.Set(value)
		}
	})
	box := ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(4, 9), style.Align(style.Center)).Direction(ui.LeftToRight)
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		inp := ui.TextInputBase(sig).
			Placeholder(placeholder).
			Password(func() bool {
				_ = sig.Get()
				return passwordFn()
			})
		inp.Key(key).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(
			p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight).
			Label(a11yLabel)
	})
}

func (a *Module) renderSSHHostModal(p uikit.Palette) {
	m := &a.sshWS.hostModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(560, 596)
	portColW := a.kvLabelWidth(90, 108)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_host_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				a.cancelHostModalTest()
				m.Open = false
			}),
		})
		back := ui.Box().Key("sshh-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(32), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 32)
		ui.Column().Key("sshh-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(33), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_modal_host_title_new")
			if m.EditID != "" {
				title = i18n.T("t_ssh_modal_host_title_edit")
			}

			panel := ui.Column().Key("sshh-panel").Selectable().Style(style.Width(panelW), style.MaxHeight(680), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconSSH).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Accent), style.NoShrink(true))

						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_ssh_modal_host_dpapi_badge"))
						ui.DynamicOn(func() struct {
							mask   bool
							locale string
						} {
							a.modalRev.Track()
							return struct {
								mask   bool
								locale string
							}{a.privacyMask(), i18n.Active()}
						}, func(pk struct {
							mask   bool
							locale string
						}) {
							uikit.RenderPrivacyToggleButton(p, "sshh-privacy", pk.mask, true, a.togglePrivacyMask)
						})
						uikit.RenderIconButton(p, "sshh-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							a.cancelHostModalTest()
							m.Open = false
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() uint64 {
							a.modalRev.Track()
							h := newSSHHash64()
							h.writeString(m.EditID)
							h.writeString(m.ErrMsg)
							h.writeString(string(m.Protocol))
							h.writeString(m.FolderID)
							h.writeString(string(m.AuthType))
							h.writeString(m.KeyID)
							h.writeString(m.EnvTier)
							h.writeString(m.JumpHostID)
							h.writeString(string(m.ProxyType))
							h.writeBool(m.ShowAdvanced)
							h.writeBool(m.ForwardAgent)
							h.writeBool(m.EnableX11)
							h.writeString(m.AutoMacroID)
							h.writeBool(m.FollowSFTP)
							h.writeBool(m.Pinned)
							h.writeBool(m.InheritFolderDefaults)
							h.writeString(m.Color)
							h.writeInt(m.SerialDataBits)
							h.writeInt(m.SerialStopBits)
							h.writeString(m.SerialParity)
							h.writeString(m.SerialFlow)
							h.writeBool(m.SerialHexView)
							h.writeBool(m.RDPFullscreen)
							h.writeBool(m.RDPDrive)
							h.writeBool(m.RDPClipboard)
							h.writeBool(m.RDPAdmin)
							h.writeString(m.ExecSSHHostID)
							h.writeBool(a.privacyMask())
							return h.sum()
						}, func(_ uint64) {
							ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {

								if m.ErrMsg != "" {

									ui.Text(m.ErrMsg).Style(style.FontSize(p.FS(12)), style.TextColor(p.Danger))
								}

								curProto := m.Protocol
							if curProto == "" {
								curProto = sshcore.ProtocolSSH
							}

							// 协议选择芯片（SSH / Serial / Telnet / RDP / Docker / K8s）
							ui.Column().Style(style.Gap(5)).Children(func() {
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proto_label"), "")
								ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
									for _, po := range []struct {
										id    sshcore.HostProtocol
										label string
										port  string
									}{
										{sshcore.ProtocolSSH, "SSH", "22"},
										{sshcore.ProtocolSerial, "Serial", ""},
										{sshcore.ProtocolTelnet, "Telnet", "23"},
										{sshcore.ProtocolRDP, "RDP", "3389"},
										{sshcore.ProtocolDocker, "Docker", ""},
										{sshcore.ProtocolK8s, "K8s", ""},
									} {
										uikit.RenderToggleChip(p, "sshh-proto-"+string(po.id), po.label, curProto == po.id, func() {
											prevPort := strings.TrimSpace(m.PortText)
											m.Protocol = po.id
											if po.port != "" && (prevPort == "" || prevPort == "22" || prevPort == "23" || prevPort == "3389") {
												m.PortText = po.port
											}
											if po.id == sshcore.ProtocolSerial {
												if strings.TrimSpace(m.SerialPort) == "" {
													if len(a.sshWS.serialPorts) > 0 {
														m.SerialPort = a.sshWS.serialPorts[0].Name
													} else {
														m.SerialPort = "COM1"
													}
												}
												if strings.TrimSpace(m.SerialBaudTxt) == "" {
													m.SerialBaudTxt = "115200"
												}
												if m.SerialDataBits <= 0 {
													m.SerialDataBits = 8
												}
												if m.SerialStopBits <= 0 {
													m.SerialStopBits = 1
												}
											}
										})

									}
								})
							})

							// 名称（SSH 协议同行保留用户名输入）
							ui.Row().Style(style.Gap(8)).Children(func() {
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_name_label"), "")
									uikit.RenderStyledInputDynamicPassword(p, "sshh-name", &m.Name, i18n.T("t_ssh_modal_host_name_placeholder"), i18n.T("t_ssh_modal_host_name_label"), func() bool {
										a.modalRev.Track()
										return a.privacyMask() && privacy.MaskFreeText(m.Name) != m.Name
									})
								})

								if curProto == sshcore.ProtocolSSH {

									ui.Column().Style(style.Width(a.kvLabelWidth(120, 136)), style.NoShrink(true), style.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_user_label"), "")
										a.renderSSHLTRInputDynamicPassword(p, "sshh-user", &m.User, "root", i18n.T("t_ssh_modal_host_user_label"), func() bool {
											a.modalRev.Track()
											return a.privacyMask() && strings.TrimSpace(m.User) != ""
										})
									})
								}
							})

							// 星标收藏快捷开关
							ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
								uikit.RenderToggleChip(p, "sshh-pinned", i18n.T("t_ssh_modal_host_pinned_toggle"), m.Pinned, func() {
									m.Pinned = !m.Pinned
								})

							})

							// 所属分组选择（按层级排序并展示完整面包屑路径）

							if len(a.sshWS.folders) > 0 {
								ui.Column().Style(style.Gap(5)).Children(func() {
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_folder_label"), "")
									ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
										uikit.RenderToggleChip(p, "sshh-fld-none", i18n.T("t_ssh_modal_host_folder_root"), m.FolderID == "", func() {
											m.FolderID = ""
										})

										for _, fld := range a.orderedSSHFoldersForSelect(nil) {
											f := fld
											crumb := sshcore.BuildFolderBreadcrumb(f.ID, a.sshWS.folders)
											if crumb == "" {
												crumb = f.Name
											}
											uikit.RenderToggleChip(p, "sshh-fld-"+f.ID, crumb, m.FolderID == f.ID, func() {
												m.FolderID = f.ID
											})

										}
									})
								})
							}

							// 按协议分派专属连接参数表单
							switch curProto {
							case sshcore.ProtocolSerial:
								a.renderSSHHostModalSerialFields(p, m)
							case sshcore.ProtocolTelnet:
								ui.Row().Style(style.Gap(8)).Children(func() {
									ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_host_label"), "")
										a.renderSSHLTRInputDynamicPassword(p, "sshh-host", &m.Host, i18n.T("t_ssh_modal_host_host_placeholder"), i18n.T("t_ssh_modal_host_host_a11y"), func() bool {
											a.modalRev.Track()
											return a.privacyMask() && strings.TrimSpace(m.Host) != "" && !privacy.IsLoopbackHost(m.Host)
										})
									})

									ui.Column().Style(style.Width(portColW), style.NoShrink(true), style.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_port_label"), "")
										a.renderSSHLTRInput(p, "sshh-port", &m.PortText, "23", i18n.T("t_ssh_modal_host_port_a11y"), false)
									})
								})
								a.renderSSHHostEnvTierRow(p, m)
							case sshcore.ProtocolRDP:
								a.renderSSHHostModalRDPFields(p, m, portColW)
								a.renderSSHHostEnvTierRow(p, m)
							case sshcore.ProtocolDocker, sshcore.ProtocolK8s:
								a.renderSSHHostModalExecFields(p, m, curProto)
								a.renderSSHHostEnvTierRow(p, m)
							default:
								// SSH 主机连接字段
								ui.Row().Style(style.Gap(8)).Children(func() {
									ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_host_label"), "")
										a.renderSSHLTRInputDynamicPassword(p, "sshh-host", &m.Host, i18n.T("t_ssh_modal_host_host_placeholder"), i18n.T("t_ssh_modal_host_host_a11y"), func() bool {
											a.modalRev.Track()
											return a.privacyMask() && strings.TrimSpace(m.Host) != "" && !privacy.IsLoopbackHost(m.Host)
										})
									})

									ui.Column().Style(style.Width(portColW), style.NoShrink(true), style.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_port_label"), "")
										a.renderSSHLTRInput(p, "sshh-port", &m.PortText, "22", i18n.T("t_ssh_modal_host_port_a11y"), false)
									})
								})

								// 父目录配置继承开关 + 实时有效继承预览条
								if m.FolderID != "" {
									ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
										uikit.RenderToggleChip(p, "sshh-inherit", i18n.T("t_ssh_modal_host_inherit_toggle"), m.InheritFolderDefaults, func() {
											m.InheritFolderDefaults = !m.InheritFolderDefaults
										})

									})
									if m.InheritFolderDefaults {
										a.renderSSHHostInheritPreview(p, m)
									}
								}

								// 环境等级色标
								a.renderSSHHostEnvTierRow(p, m)

								// 认证方式选择
								ui.Column().Style(style.Gap(5)).Children(func() {
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_auth_label"), i18n.T("t_ssh_modal_host_auth_hint"))
									ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
										for _, opt := range []struct {
											id    sshcore.AuthType
											label string
										}{
											{sshcore.AuthPassword, i18n.T("t_ssh_modal_host_auth_password")},
											{sshcore.AuthKey, i18n.T("t_ssh_modal_host_auth_key")},
											{sshcore.AuthKeyAndPassword, i18n.T("t_ssh_modal_host_auth_key_pass")},
											{sshcore.AuthAgent, i18n.T("t_ssh_modal_host_auth_agent")},
										} {
											uikit.RenderToggleChip(p, "sshh-auth-"+string(opt.id), opt.label, m.AuthType == opt.id, func() {
												m.AuthType = opt.id
											})

										}
									})
								})

								if m.AuthType == sshcore.AuthPassword || m.AuthType == sshcore.AuthKeyAndPassword {
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_password_label"), i18n.T("t_ssh_modal_host_password_hint"))
									uikit.RenderStyledInput(p, "sshh-pass", &m.Password, i18n.T("t_ssh_modal_host_password_placeholder"), i18n.T("t_ssh_modal_host_password_a11y"), true)
								}
								if m.AuthType == sshcore.AuthKey || m.AuthType == sshcore.AuthKeyAndPassword {
									ui.Column().Style(style.Gap(5)).Children(func() {
										ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {

											ui.Text(i18n.T("t_ssh_modal_host_vault_key_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.Grow(1))
											a.renderSSHTinyBtn(p, "sshh-open-kv", uikit.IconKey, i18n.T("t_ssh_action_key_vault"), false, func() {
												a.openKeyVaultModal()
											})
										})
										ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
											uikit.RenderToggleChip(p, "sshh-vk-none", i18n.T("t_ssh_modal_host_vault_key_local"), m.KeyID == "", func() {
												m.KeyID = ""
											})

											for _, k := range a.sshWS.keys {
												kc := k
												uikit.RenderToggleChip(p, "sshh-vk-"+kc.ID, kc.Name+" ("+strings.ToUpper(kc.KeyType)+")", m.KeyID == kc.ID, func() {
													m.KeyID = kc.ID
													m.Passphrase = ""
												})

											}
										})
									})
									if m.KeyID == "" {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_key_label"), i18n.T("t_ssh_modal_host_key_hint"))
										ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
											ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
												a.renderSSHLTRInputDynamicPassword(p, "sshh-key", &m.KeyPath, `~/.ssh/id_ed25519`, i18n.T("t_ssh_modal_host_key_a11y"), func() bool {
													a.modalRev.Track()
													return a.privacyMask() && strings.TrimSpace(m.KeyPath) != ""
												})
											})
											uikit.RenderPillButton(p, "sshh-pick-key", uikit.IconFolder, i18n.T("t_ssh_modal_host_key_pick"), false, func() {
												if !a.isDemo() {
													keyTitle := i18n.T("t_ssh_dialog_pick_key_file")
													editID, oldPath := m.EditID, m.KeyPath
													go func() {
														paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
															Parent: a.win(),
															Title:  keyTitle,
														})
														if err == nil && len(paths) > 0 {
															a.updateUI(func() {
																if m.Open && m.EditID == editID && m.KeyPath == oldPath {
																	m.KeyPath = paths[0]
																	a.modalRev.Bump()
																}
															})
														}
													}()
												}
											})

										})
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_passphrase_label"), i18n.T("t_ssh_modal_host_passphrase_hint"))
										uikit.RenderStyledInput(p, "sshh-keypass", &m.Passphrase, i18n.T("t_ssh_modal_host_passphrase_placeholder"), i18n.T("t_ssh_modal_host_passphrase_a11y"), true)
									}
								}

								// 跳板机（JumpHost）选择
								if len(a.sshWS.hosts) > 0 {
									ui.Column().Style(style.Gap(5)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_jump_label"), i18n.T("t_ssh_modal_host_jump_hint"))
										ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
											uikit.RenderToggleChip(p, "sshh-jmp-none", i18n.T("t_ssh_modal_host_jump_direct"), m.JumpHostID == "", func() {
												m.JumpHostID = ""
											})

											for _, h := range a.sshWS.hosts {
												if h.ID == m.EditID || h.EffectiveProtocol() != sshcore.ProtocolSSH {
													continue
												}
												hc := h
												uikit.RenderToggleChip(p, "sshh-jmp-"+hc.ID, hc.Name, m.JumpHostID == hc.ID, func() {
													m.JumpHostID = hc.ID
												})

											}
										})
									})
								}

								// 代理模式选择
								ui.Column().Style(style.Gap(5)).Children(func() {
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proxy_label"), "")
									ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
										for _, pt := range []struct {
											id    sshcore.ProxyType
											label string
										}{
											{sshcore.ProxyNone, i18n.T("t_ssh_modal_host_proxy_none")},
											{sshcore.ProxySOCKS5, "SOCKS5"},
											{sshcore.ProxyHTTP, "HTTP CONNECT"},
											{sshcore.ProxyCommand, "ProxyCommand"},
										} {
											uikit.RenderToggleChip(p, "sshh-px-"+string(pt.id), pt.label, m.ProxyType == pt.id, func() {
												m.ProxyType = pt.id
											})

										}
									})
								})

								if m.ProxyType == sshcore.ProxySOCKS5 || m.ProxyType == sshcore.ProxyHTTP {
									ui.Row().Style(style.Gap(8)).Children(func() {
										ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proxy_host"), "")
											a.renderSSHLTRInputDynamicPassword(p, "sshh-pxh", &m.ProxyHost, "127.0.0.1", i18n.T("t_ssh_modal_host_proxy_host"), func() bool {
												a.modalRev.Track()
												return a.privacyMask() && strings.TrimSpace(m.ProxyHost) != "" && !privacy.IsLoopbackHost(m.ProxyHost)
											})
										})

										ui.Column().Style(style.Width(portColW), style.NoShrink(true), style.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proxy_port"), "")
											a.renderSSHLTRInput(p, "sshh-pxp", &m.ProxyPortTxt, "1080", i18n.T("t_ssh_modal_host_proxy_port"), false)
										})
									})
									ui.Row().Style(style.Gap(8)).Children(func() {
										ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proxy_user"), "")
											a.renderSSHLTRInputDynamicPassword(p, "sshh-pxu", &m.ProxyUser, "", i18n.T("t_ssh_modal_host_proxy_user"), func() bool {
												a.modalRev.Track()
												return a.privacyMask() && strings.TrimSpace(m.ProxyUser) != ""
											})
										})
										ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proxy_pass"), "")
											a.renderSSHLTRInput(p, "sshh-pxpw", &m.ProxyPass, "", i18n.T("t_ssh_modal_host_proxy_pass"), true)
										})
									})
								} else if m.ProxyType == sshcore.ProxyCommand {
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proxy_cmd_label"), i18n.T("t_ssh_modal_host_proxy_cmd_hint"))
									a.renderSSHLTRInputDynamicPassword(p, "sshh-pxcmd", &m.ProxyCommand, "cloudflared access ssh --hostname %h", "ProxyCommand", func() bool {
										a.modalRev.Track()
										return a.privacyMask() && strings.TrimSpace(m.ProxyCommand) != ""
									})
								}

								uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_startup_label"), i18n.T("t_ssh_modal_host_startup_hint"))
								a.renderSSHLTRInput(p, "sshh-cmd", &m.StartupCmd, "cd /workspace && ls", i18n.T("t_ssh_modal_host_startup_a11y"), false)

								ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
									uikit.RenderToggleChip(p, "sshh-follow", i18n.T("t_ssh_modal_host_follow_sftp"), m.FollowSFTP, func() {
										m.FollowSFTP = !m.FollowSFTP
									})

									uikit.RenderToggleChip(p, "sshh-adv-tog", i18n.T("t_ssh_modal_host_adv_toggle"), m.ShowAdvanced, func() {
										m.ShowAdvanced = !m.ShowAdvanced
									})

								})

								if m.ShowAdvanced {

									ui.Column().Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(8), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
										ui.Row().Style(style.Gap(8)).Children(func() {
											ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_keepalive_label"), i18n.T("t_ssh_modal_host_keepalive_hint"))
												a.renderSSHLTRInput(p, "sshh-ka", &m.KeepAliveTxt, "0", i18n.T("t_ssh_modal_host_keepalive_label"), false)
											})
											ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_timeout_label"), i18n.T("t_ssh_modal_host_timeout_hint"))
												a.renderSSHLTRInput(p, "sshh-to", &m.TimeoutTxt, "0", i18n.T("t_ssh_modal_host_timeout_label"), false)
											})
										})
										ui.Column().Style(style.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_term_label"), "")
											ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
												termOpts := []struct {
													val   string
													label string
												}{
													{"", i18n.T("t_ssh_modal_host_term_inherit")},
													{"xterm-256color", "xterm-256color"},
													{"xterm", "xterm"},
													{"screen-256color", "screen-256color"},
													{"vt100", "vt100"},
												}
												for _, opt := range termOpts {
													uikit.RenderToggleChip(p, "sshh-term-"+opt.val, opt.label, m.TermType == opt.val, func() {
														m.TermType = opt.val
													})

												}
											})
										})
										ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
											uikit.RenderToggleChip(p, "sshh-fwd-agent", i18n.T("t_ssh_modal_host_forward_agent"), m.ForwardAgent, func() {
												m.ForwardAgent = !m.ForwardAgent
											})

											uikit.RenderToggleChip(p, "sshh-x11", i18n.T("t_ssh_modal_host_x11_toggle"), m.EnableX11, func() {
												m.EnableX11 = !m.EnableX11
											})

										})
										// 登录后自动执行宏选择芯片
										ui.Column().Style(style.Gap(4)).Children(func() {
											ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {

												ui.Text(i18n.T("t_ssh_modal_host_auto_macro_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.Grow(1))
												a.renderSSHTinyBtn(p, "sshh-open-mac", uikit.IconBolt, i18n.T("t_ssh_modal_host_manage_macros"), false, func() {
													a.openMacroModal()
												})
											})
											ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
												uikit.RenderToggleChip(p, "sshh-mac-none", i18n.T("t_ssh_modal_host_auto_macro_none"), m.AutoMacroID == "", func() {
													m.AutoMacroID = ""
												})

												for _, mac := range a.sshWS.macros {
													mc := mac
													uikit.RenderToggleChip(p, "sshh-mac-"+mc.ID, mc.Name, m.AutoMacroID == mc.ID, func() {
														m.AutoMacroID = mc.ID
													})

												}
											})
										})
										ui.Column().Style(style.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_env_label"), i18n.T("t_ssh_modal_host_env_hint"))
											a.renderSSHLTRInput(p, "sshh-env", &m.EnvVars, "LANG=en_US.UTF-8;EDITOR=vim", i18n.T("t_ssh_modal_host_env_label"), false)
										})
										ui.Row().Style(style.Gap(8)).Children(func() {
											ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_tmux_label"), i18n.T("t_ssh_modal_host_tmux_hint"))
												a.renderSSHLTRInput(p, "sshh-tmux", &m.TmuxSession, "main", i18n.T("t_ssh_modal_host_tmux_label"), false)
											})
											ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
												totpHint := i18n.T("t_ssh_modal_host_totp_hint")
												if strings.TrimSpace(m.TOTPSecret) != "" {
													if code, rem, terr := sshcore.GenerateTOTPCode(m.TOTPSecret, time.Now()); terr == nil {
														if a.privacyMask() {
															totpHint = fmt.Sprintf("TOTP: •••••• (%ds)", rem)
														} else {
															totpHint = fmt.Sprintf("TOTP: %s (%ds)", code, rem)
														}
													}
												}
												uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_totp_label"), totpHint)
												a.renderSSHLTRInput(p, "sshh-totp", &m.TOTPSecret, "JBSWY3DPEHPK3PXP", i18n.T("t_ssh_modal_host_totp_label"), true)
											})
										})
									})
								}
							}

							uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_tags_label"), i18n.T("t_ssh_modal_host_tags_hint"))
							uikit.RenderStyledInput(p, "sshh-tags", &m.TagsText, i18n.T("t_ssh_modal_host_tags_placeholder"), i18n.T("t_ssh_modal_host_tags_label"), false)

							uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_notes_label"), i18n.T("t_ssh_modal_host_notes_hint"))
							uikit.RenderStyledInputDynamicPassword(p, "sshh-notes", &m.Notes, i18n.T("t_ssh_modal_host_notes_placeholder"), i18n.T("t_ssh_modal_host_notes_label"), func() bool {
								a.modalRev.Track()
								return a.privacyMask() && strings.TrimSpace(m.Notes) != ""
							})
						})
						})
					})

					// 实时连接测试诊断结果卡片（仅 SSH 协议适用）
					ui.DynamicOn(func() uint64 {
						a.modalRev.Track()
						h := newSSHHash64()
						h.writeString(string(m.Protocol))
						h.writeBool(m.Testing)
						h.writeBool(a.privacyMask())
						h.writeInt(m.TestSeq)
						if m.TestResult != nil {
							h.writeBool(true)
							h.writeBool(m.TestResult.OK)
							h.writeInt64(m.TestResult.TotalMs)
							h.writeString(m.TestResult.Stage)
							h.writeBool(m.TestResult.SFTPOK)
							h.writeString(m.TestResult.SFTPError)
							h.writeString(m.TestResult.HostKeyStatus)
						}
						return h.sum()
					}, func(_ uint64) {
						if (m.Protocol == "" || m.Protocol == sshcore.ProtocolSSH) && (m.Testing || m.TestResult != nil) {
							ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
							a.renderSSHConnTestResultBanner(p, m)
						}

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
						ui.Row().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							if m.Protocol == "" || m.Protocol == sshcore.ProtocolSSH {
								if m.Testing {
									uikit.RenderPillButton(p, "sshh-test-cancel", uikit.IconStop, i18n.T("t_ssh_modal_host_cancel_test"), true, func() {
										a.cancelHostModalTest()
										a.bumpModal()
									})
								} else {
									uikit.RenderPillButton(p, "sshh-test-go", uikit.IconBolt, i18n.T("t_ssh_modal_host_test_btn"), false, func() {
										a.testHostModalConnectionAsync()
										a.bumpModal()
									})
								}
							}
							ui.Spacer()
							uikit.RenderPillButton(p, "sshh-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
								a.cancelHostModalTest()
								m.Open = false
								a.bumpModal()
							})
							uikit.RenderPrimaryAction(p, "sshh-save", uikit.IconCheck, i18n.T("t_ssh_modal_host_save"), func() {
								a.cancelHostModalTest()
								a.commitHostModal()
								a.bumpModal()
								a.bumpTreeAndChrome()
							})
						})
					})
				})
			})
	})
}

func (a *Module) renderSSHHostEnvTierRow(p uikit.Palette, m *sshHostModalState) {
	ui.Column().Style(style.Gap(5)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_envtier_label"), i18n.T("t_ssh_modal_host_envtier_hint"))
		ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
			for _, opt := range []struct {
				id    string
				label string
			}{
				{"", i18n.T("t_ssh_envtier_none")},
				{"prod", i18n.T("t_ssh_envtier_prod")},
				{"staging", i18n.T("t_ssh_envtier_staging")},
				{"dev", i18n.T("t_ssh_envtier_dev")},
			} {
				uikit.RenderToggleChip(p, "sshh-tier-"+opt.id, opt.label, m.EnvTier == opt.id, func() {
					m.EnvTier = opt.id
				})

			}
		})
	})
}

func (a *Module) renderSSHHostInheritPreview(p uikit.Palette, m *sshHostModalState) {
	draft := a.buildHostProfileFromModal(m)
	eff, inh := sshcore.ResolveEffectiveHost(draft, a.sshWS.folders)
	if !inh.HasAny() {
		return
	}
	var parts []string
	if inh.EnvTierFrom != "" {
		parts = append(parts, fmt.Sprintf("Env=%s (%s)", strings.ToUpper(eff.EnvTier), inh.EnvTierFrom))
	}
	if inh.UserFrom != "" {
		parts = append(parts, fmt.Sprintf("User=%s (%s)", eff.User, inh.UserFrom))
	}
	if inh.JumpHostFrom != "" {
		jName := eff.JumpHostID
		if jh, ok := a.findSSHHost(eff.JumpHostID); ok {
			jName = jh.Name
		}
		parts = append(parts, fmt.Sprintf("Jump=%s (%s)", jName, inh.JumpHostFrom))
	}
	if inh.KeyFrom != "" {
		kName := eff.KeyID
		if kr, ok := a.findVaultKey(eff.KeyID); ok {
			kName = kr.Name
		}
		parts = append(parts, fmt.Sprintf("Key=%s (%s)", kName, inh.KeyFrom))
	}
	if inh.ProxyFrom != "" {
		parts = append(parts, fmt.Sprintf("Proxy=%s (%s)", strings.ToUpper(string(eff.ProxyType)), inh.ProxyFrom))
	}

	ui.Column().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(3), style.Radius(8), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder)).Children(func() {

		ui.Text(i18n.T("t_ssh_modal_host_inherit_preview_title")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Accent))

		ui.Text(strings.Join(parts, "  ·  ")).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight)
	})
}

func (a *Module) renderSSHHostModalSerialFields(p uikit.Palette, m *sshHostModalState) {
	ui.Column().Style(style.Gap(8)).Children(func() {
		ui.Column().Style(style.Gap(5)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {

				ui.Text(i18n.T("t_ssh_modal_serial_port_label")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1))
				a.renderSSHTinyBtn(p, "sshh-ser-ref", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false, func() {
					if !a.isDemo() {
						a.sshWS.serialPorts = sshcore.ListSerialPorts()
					}
				})
			})

			if len(a.sshWS.serialPorts) > 0 {
				ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
					for _, sp := range a.sshWS.serialPorts {
						sc := sp
						lbl := sc.Name
						if sc.Device != "" && sc.Device != sc.Name {
							lbl = sc.Name + " · " + uikit.TruncateText(sc.Device, 18)
						}
						uikit.RenderToggleChip(p, "sshh-sp-"+sc.Name, lbl, strings.EqualFold(m.SerialPort, sc.Name), func() {
							m.SerialPort = sc.Name
						})

					}
				})
			}
			a.renderSSHLTRInput(p, "sshh-ser-port", &m.SerialPort, "COM3", i18n.T("t_ssh_modal_serial_port_label"), false)
		})

		ui.Column().Style(style.Gap(5)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_serial_preset_label"), "")
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, pr := range sshcore.BuiltinSerialPresets() {
					pc := pr
					active := m.SerialBaudTxt == strconv.Itoa(pc.BaudRate) && m.SerialDataBits == pc.DataBits && firstNonEmpty(m.SerialFlow, "none") == pc.FlowControl
					uikit.RenderToggleChip(p, "sshh-ser-pr-"+pc.ID, pc.Label, active, func() {
						m.SerialBaudTxt = strconv.Itoa(pc.BaudRate)
						m.SerialDataBits = pc.DataBits
						m.SerialStopBits = pc.StopBits
						m.SerialParity = pc.Parity
						m.SerialFlow = pc.FlowControl
					})

				}
			})
		})

		ui.Column().Style(style.Gap(5)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_serial_baud_label"), "")
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, b := range []string{"9600", "19200", "38400", "57600", "115200", "921600"} {
					uikit.RenderToggleChip(p, "sshh-baud-"+b, b, m.SerialBaudTxt == b, func() {
						m.SerialBaudTxt = b
					})

				}
			})
			a.renderSSHLTRInput(p, "sshh-ser-baud", &m.SerialBaudTxt, "115200", i18n.T("t_ssh_modal_serial_baud_label"), false)
		})

		ui.Row().Style(style.Gap(10), style.Wrap(true)).Children(func() {
			ui.Column().Style(style.Gap(4)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_serial_databits_label"), "")
				ui.Row().Style(style.Gap(4)).Children(func() {
					for _, db := range []int{5, 6, 7, 8} {
						uikit.RenderToggleChip(p, fmt.Sprintf("sshh-db-%d", db), strconv.Itoa(db), m.SerialDataBits == db, func() {
							m.SerialDataBits = db
						})

					}
				})
			})
			ui.Column().Style(style.Gap(4)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_serial_stopbits_label"), "")
				ui.Row().Style(style.Gap(4)).Children(func() {
					for _, sb := range []int{1, 2} {
						uikit.RenderToggleChip(p, fmt.Sprintf("sshh-sb-%d", sb), strconv.Itoa(sb), m.SerialStopBits == sb, func() {
							m.SerialStopBits = sb
						})

					}
				})
			})
		})

		ui.Row().Style(style.Gap(10), style.Wrap(true)).Children(func() {
			ui.Column().Style(style.Gap(4)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_serial_parity_label"), "")
				ui.Row().Style(style.Gap(4)).Children(func() {
					for _, po := range []struct{ id, lbl string }{{"none", "None"}, {"odd", "Odd"}, {"even", "Even"}} {
						uikit.RenderToggleChip(p, "sshh-par-"+po.id, po.lbl, firstNonEmpty(m.SerialParity, "none") == po.id, func() {
							m.SerialParity = po.id
						})

					}
				})
			})
			ui.Column().Style(style.Gap(4)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_serial_flow_label"), "")
				ui.Row().Style(style.Gap(4)).Children(func() {
					for _, fo := range []struct{ id, lbl string }{{"none", "None"}, {"rtscts", "RTS/CTS"}, {"xonxoff", "XON/XOFF"}} {
						uikit.RenderToggleChip(p, "sshh-flw-"+fo.id, fo.lbl, firstNonEmpty(m.SerialFlow, "none") == fo.id, func() {
							m.SerialFlow = fo.id
						})

					}
				})
			})
		})

		ui.Row().Style(style.Gap(6)).Children(func() {
			uikit.RenderToggleChip(p, "sshh-ser-hex", i18n.T("t_ssh_modal_serial_hex_toggle"), m.SerialHexView, func() {
				m.SerialHexView = !m.SerialHexView
			})

		})
	})
}

func (a *Module) renderSSHHostModalRDPFields(p uikit.Palette, m *sshHostModalState, portColW float32) {
	ui.Column().Style(style.Gap(8)).Children(func() {
		ui.Row().Style(style.Gap(8)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_host_label"), "")
				a.renderSSHLTRInputDynamicPassword(p, "sshh-host", &m.Host, "192.168.1.100", i18n.T("t_ssh_modal_host_host_a11y"), func() bool {
					a.modalRev.Track()
					return a.privacyMask() && privacy.IsPrivateEndpoint(m.Host)
				})
			})
			ui.Column().Style(style.Width(portColW), style.NoShrink(true), style.Gap(4)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_port_label"), "")
				a.renderSSHLTRInput(p, "sshh-port", &m.PortText, "3389", i18n.T("t_ssh_modal_host_port_a11y"), false)
			})
		})
		ui.Row().Style(style.Gap(8)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_user_label"), "")
				a.renderSSHLTRInputDynamicPassword(p, "sshh-rdp-user", &m.User, "Administrator", i18n.T("t_ssh_modal_host_user_label"), func() bool {
					a.modalRev.Track()
					return a.privacyMask() && strings.TrimSpace(m.User) != ""
				})
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_rdp_domain_label"), "")
				a.renderSSHLTRInputDynamicPassword(p, "sshh-rdp-dom", &m.RDPDomain, "CORP", i18n.T("t_ssh_modal_rdp_domain_label"), func() bool {
					a.modalRev.Track()
					return a.privacyMask() && strings.TrimSpace(m.RDPDomain) != ""
				})
			})
		})
		uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_password_label"), i18n.T("t_ssh_modal_host_password_hint"))
		uikit.RenderStyledInput(p, "sshh-rdp-pass", &m.Password, i18n.T("t_ssh_modal_host_password_placeholder"), i18n.T("t_ssh_modal_host_password_a11y"), true)

		ui.Column().Style(style.Gap(5)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_rdp_res_label"), "")
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, res := range []struct{ w, h string }{{"1280", "720"}, {"1440", "900"}, {"1920", "1080"}, {"2560", "1440"}} {
					lbl := res.w + "x" + res.h
					uikit.RenderToggleChip(p, "sshh-res-"+lbl, lbl, m.RDPWidthTxt == res.w && m.RDPHeightTxt == res.h, func() {
						m.RDPWidthTxt = res.w
						m.RDPHeightTxt = res.h
					})

				}
			})
			ui.Row().Style(style.Gap(8)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
					uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_rdp_width_label"), "")
					a.renderSSHLTRInput(p, "sshh-rdp-w", &m.RDPWidthTxt, "1920", i18n.T("t_ssh_modal_rdp_width_label"), false)
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
					uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_rdp_height_label"), "")
					a.renderSSHLTRInput(p, "sshh-rdp-h", &m.RDPHeightTxt, "1080", i18n.T("t_ssh_modal_rdp_height_label"), false)
				})
			})
		})
		ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
			uikit.RenderToggleChip(p, "sshh-rdp-full", i18n.T("t_ssh_modal_rdp_fullscreen"), m.RDPFullscreen, func() {
				m.RDPFullscreen = !m.RDPFullscreen
			})

			uikit.RenderToggleChip(p, "sshh-rdp-clip", i18n.T("t_ssh_modal_rdp_clipboard"), m.RDPClipboard, func() {
				m.RDPClipboard = !m.RDPClipboard
			})

			uikit.RenderToggleChip(p, "sshh-rdp-drv", i18n.T("t_ssh_modal_rdp_drive"), m.RDPDrive, func() {
				m.RDPDrive = !m.RDPDrive
			})

			uikit.RenderToggleChip(p, "sshh-rdp-adm", i18n.T("t_ssh_modal_rdp_admin"), m.RDPAdmin, func() {
				m.RDPAdmin = !m.RDPAdmin
			})

		})
	})
}

func (a *Module) renderSSHHostModalExecFields(p uikit.Palette, m *sshHostModalState, proto sshcore.HostProtocol) {
	ui.Column().Style(style.Gap(8)).Children(func() {
		// 可选宿主机 SSH 跳板
		ui.Column().Style(style.Gap(5)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_exec_via_label"), "")
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				uikit.RenderToggleChip(p, "sshh-exvia-local", i18n.T("t_ssh_modal_exec_via_local"), m.ExecSSHHostID == "", func() {
					m.ExecSSHHostID = ""
				})

				for _, h := range a.sshWS.hosts {
					if h.ID == m.EditID || h.EffectiveProtocol() != sshcore.ProtocolSSH {
						continue
					}
					hc := h
					uikit.RenderToggleChip(p, "sshh-exvia-"+hc.ID, hc.Name, m.ExecSSHHostID == hc.ID, func() {
						m.ExecSSHHostID = hc.ID
					})

				}
			})
		})

		if proto == sshcore.ProtocolDocker {
			uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_exec_container_label"), "")
			a.renderSSHLTRInput(p, "sshh-ex-ctr", &m.ExecContainer, "vllm-h100", i18n.T("t_ssh_modal_exec_container_label"), false)
		} else {
			ui.Row().Style(style.Gap(8)).Children(func() {

				ui.Column().Style(style.Width(a.kvLabelWidth(140, 160)), style.NoShrink(true), style.Gap(4)).Children(func() {
					uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_exec_ns_label"), "")
					a.renderSSHLTRInput(p, "sshh-ex-ns", &m.ExecNamespace, "default", i18n.T("t_ssh_modal_exec_ns_label"), false)
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
					uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_exec_pod_label"), "")
					a.renderSSHLTRInput(p, "sshh-ex-pod", &m.ExecPod, "api-server-0", i18n.T("t_ssh_modal_exec_pod_label"), false)
				})
			})
			ui.Row().Style(style.Gap(8)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
					uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_exec_container_opt_label"), "")
					a.renderSSHLTRInput(p, "sshh-ex-kctr", &m.ExecContainer, "app", i18n.T("t_ssh_modal_exec_container_opt_label"), false)
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
					uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_exec_kubectx_label"), "")
					a.renderSSHLTRInput(p, "sshh-ex-kctx", &m.ExecKubeCtx, "prod-cluster", i18n.T("t_ssh_modal_exec_kubectx_label"), false)
				})
			})
		}

		ui.Column().Style(style.Gap(5)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_exec_shell_label"), "")
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				for _, sh := range []string{"/bin/bash", "/bin/sh", "ash"} {
					uikit.RenderToggleChip(p, "sshh-exsh-"+sh, sh, m.ExecShell == sh, func() {
						m.ExecShell = sh
					})

				}
			})
			a.renderSSHLTRInput(p, "sshh-ex-shell", &m.ExecShell, "/bin/sh", i18n.T("t_ssh_modal_exec_shell_label"), false)
		})
	})
}

func (a *Module) renderSSHFolderModal(p uikit.Palette) {
	m := &a.sshWS.folderModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(480, 520)
	portColW := a.kvLabelWidth(96, 112)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_folder_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sshf-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(32), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 32)
		ui.Column().Key("sshf-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(33), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_modal_folder_title")
			if m.EditID != "" {
				title = i18n.T("t_ssh_modal_folder_title_edit")
			}

			panel := ui.Column().Key("sshf-panel").Selectable().Style(style.Width(panelW), style.MaxHeight(660), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(15, 15), style.TextColor(folderAccentColor(p, m.Color)), style.NoShrink(true))

						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "sshf-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() uint64 {
							a.modalRev.Track()
							h := newSSHHash64()
							h.writeString(m.EditID)
							h.writeString(m.ErrMsg)
							h.writeString(m.ParentID)
							h.writeString(m.Color)
							h.writeString(m.DefaultEnvTier)
							h.writeString(m.DefaultJumpHostID)
							h.writeString(m.DefaultKeyID)
							h.writeString(string(m.DefaultProxyType))
							h.writeBool(m.ShowInherit)
							return h.sum()
						}, func(_ uint64) {
							ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {

								if m.ErrMsg != "" {

									ui.Text(m.ErrMsg).Style(style.FontSize(p.FS(12)), style.TextColor(p.Danger))
								}
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_folder_name_label"), i18n.T("t_ssh_modal_folder_name_hint"))
							uikit.RenderStyledInput(p, "sshf-name", &m.Name, i18n.T("t_ssh_modal_folder_name_placeholder"), i18n.T("t_ssh_modal_folder_name_label"), false)

							// 父目录选择器（排除自身及后代防环，并展示完整面包屑）

							if len(a.sshWS.folders) > 0 {
								exclude := sshcore.FolderDescendantSet(m.EditID, a.sshWS.folders)
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_folder_parent_label"), "")
								ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
									uikit.RenderToggleChip(p, "sshf-p-root", i18n.T("t_ssh_modal_folder_parent_root"), m.ParentID == "", func() {
										m.ParentID = ""
									})

									for _, fld := range a.orderedSSHFoldersForSelect(exclude) {
										fc := fld
										crumb := sshcore.BuildFolderBreadcrumb(fc.ID, a.sshWS.folders)
										if crumb == "" {
											crumb = fc.Name
										}
										uikit.RenderToggleChip(p, "sshf-p-"+fc.ID, crumb, m.ParentID == fc.ID, func() {
											m.ParentID = fc.ID
										})

									}
								})
							}

							// 分组颜色芯片
							ui.Column().Style(style.Gap(5)).Children(func() {
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_folder_color_label"), "")
								ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
									colorOpts := []struct {
										id    string
										label string
									}{
										{"", i18n.T("t_ssh_color_none")},
										{"red", i18n.T("t_ssh_color_red")},
										{"amber", i18n.T("t_ssh_color_amber")},
										{"green", i18n.T("t_ssh_color_green")},
										{"blue", i18n.T("t_ssh_color_blue")},
										{"purple", i18n.T("t_ssh_color_purple")},
										{"cyan", i18n.T("t_ssh_color_cyan")},
									}
									for _, co := range colorOpts {
										coCopy := co
										active := m.Color == coCopy.id
										btnAttrs := []style.Attr{
											style.MinHeight(25),
											style.Padding(3, 8),
											style.Radius(p.ChipRadius),
											style.Align(style.Center),
											style.Gap(5),
											style.Cursor(style.CursorPointer),
											style.NoShrink(true),
											style.BorderWidth(1),
										}
										if active {
											btnAttrs = append(btnAttrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
										} else {
											btnAttrs = append(btnAttrs,
												style.Background(p.Card),
												style.BorderColor(p.Border),
												style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.BorderStrong)),
											)
										}
										btn := ui.ButtonBase().Key("sshf-col-"+coCopy.id).Style(btnAttrs...).Label(coCopy.label)
										fg := p.TextSecondary
										if active {
											fg = p.Accent
										}
										btn.Children(func() {
											if coCopy.id != "" {
												ui.Box().Style(uikit.SizeAttr(7, 7), style.Radius(99), style.Background(folderAccentColor(p, coCopy.id)), style.NoShrink(true))
											}
											ui.Text(coCopy.label).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(fg), style.SingleLine(true))
										})
										btn.OnClick(uikit.Action(func() {
											m.Color = coCopy.id
										}))
									}
								})
							})

							// 可折叠：文件夹级默认配置继承区
							ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
								uikit.RenderToggleChip(p, "sshf-inh-tog", i18n.T("t_ssh_modal_folder_inherit_toggle"), m.ShowInherit, func() {
									m.ShowInherit = !m.ShowInherit
								})

								ui.Text(i18n.T("t_ssh_modal_folder_inherit_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
							})

							if m.ShowInherit {

								ui.Column().Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(8), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
									// 默认环境等级
									ui.Column().Style(style.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_folder_def_envtier"), "")
										ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
											for _, opt := range []struct{ id, label string }{
												{"", i18n.T("t_ssh_modal_folder_def_none")},
												{"prod", i18n.T("t_ssh_envtier_prod")},
												{"staging", i18n.T("t_ssh_envtier_staging")},
												{"dev", i18n.T("t_ssh_envtier_dev")},
											} {
												uikit.RenderToggleChip(p, "sshf-tier-"+opt.id, opt.label, m.DefaultEnvTier == opt.id, func() {
													m.DefaultEnvTier = opt.id
												})

											}
										})
									})

									// 默认用户名
									ui.Column().Style(style.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_folder_def_user"), "")
										a.renderSSHLTRInputDynamicPassword(p, "sshf-def-user", &m.DefaultUser, "deploy", i18n.T("t_ssh_modal_folder_def_user"), func() bool {
											a.modalRev.Track()
											return a.privacyMask() && strings.TrimSpace(m.DefaultUser) != ""
										})
									})

									// 默认跳板机
									if len(a.sshWS.hosts) > 0 {
										ui.Column().Style(style.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_folder_def_jump"), "")
											ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
												uikit.RenderToggleChip(p, "sshf-jmp-none", i18n.T("t_ssh_modal_folder_def_none"), m.DefaultJumpHostID == "", func() {
													m.DefaultJumpHostID = ""
												})

												for _, h := range a.sshWS.hosts {
													if h.EffectiveProtocol() != sshcore.ProtocolSSH {
														continue
													}
													hc := h
													uikit.RenderToggleChip(p, "sshf-jmp-"+hc.ID, hc.Name, m.DefaultJumpHostID == hc.ID, func() {
														m.DefaultJumpHostID = hc.ID
													})

												}
											})
										})
									}

									// 默认托管密钥
									if len(a.sshWS.keys) > 0 {
										ui.Column().Style(style.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_folder_def_key"), "")
											ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
												uikit.RenderToggleChip(p, "sshf-vk-none", i18n.T("t_ssh_modal_folder_def_none"), m.DefaultKeyID == "", func() {
													m.DefaultKeyID = ""
												})

												for _, k := range a.sshWS.keys {
													kc := k
													uikit.RenderToggleChip(p, "sshf-vk-"+kc.ID, kc.Name, m.DefaultKeyID == kc.ID, func() {
														m.DefaultKeyID = kc.ID
													})

												}
											})
										})
									}

									// 默认前置代理
									ui.Column().Style(style.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_folder_def_proxy"), "")
										ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
											for _, pt := range []struct {
												id    sshcore.ProxyType
												label string
											}{
												{sshcore.ProxyNone, i18n.T("t_ssh_modal_host_proxy_none")},
												{sshcore.ProxySOCKS5, "SOCKS5"},
												{sshcore.ProxyHTTP, "HTTP CONNECT"},
												{sshcore.ProxyCommand, "ProxyCommand"},
											} {
												uikit.RenderToggleChip(p, "sshf-px-"+string(pt.id), pt.label, firstNonEmpty(string(m.DefaultProxyType), string(sshcore.ProxyNone)) == string(pt.id), func() {
													m.DefaultProxyType = pt.id
												})

											}
										})
									})
									if m.DefaultProxyType == sshcore.ProxySOCKS5 || m.DefaultProxyType == sshcore.ProxyHTTP {
										ui.Row().Style(style.Gap(8)).Children(func() {
											ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proxy_host"), "")
												a.renderSSHLTRInputDynamicPassword(p, "sshf-pxh", &m.DefaultProxyHost, "127.0.0.1", i18n.T("t_ssh_modal_host_proxy_host"), func() bool {
													a.modalRev.Track()
													return a.privacyMask() && strings.TrimSpace(m.DefaultProxyHost) != "" && !privacy.IsLoopbackHost(m.DefaultProxyHost)
												})
											})

											ui.Column().Style(style.Width(portColW), style.NoShrink(true), style.Gap(4)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proxy_port"), "")
												a.renderSSHLTRInput(p, "sshf-pxp", &m.DefaultProxyPortTxt, "1080", i18n.T("t_ssh_modal_host_proxy_port"), false)
											})
										})
										ui.Row().Style(style.Gap(8)).Children(func() {
											ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proxy_user"), "")
												a.renderSSHLTRInputDynamicPassword(p, "sshf-pxu", &m.DefaultProxyUser, "", i18n.T("t_ssh_modal_host_proxy_user"), func() bool {
													a.modalRev.Track()
													return a.privacyMask() && strings.TrimSpace(m.DefaultProxyUser) != ""
												})
											})
											ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proxy_pass"), "")
												a.renderSSHLTRInput(p, "sshf-pxpw", &m.DefaultProxyPass, "", i18n.T("t_ssh_modal_host_proxy_pass"), true)
											})
										})
									} else if m.DefaultProxyType == sshcore.ProxyCommand {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_proxy_cmd_label"), "")
										a.renderSSHLTRInputDynamicPassword(p, "sshf-pxcmd", &m.DefaultProxyCommand, "cloudflared access ssh --hostname %h", "ProxyCommand", func() bool {
											a.modalRev.Track()
											return a.privacyMask() && strings.TrimSpace(m.DefaultProxyCommand) != ""
										})
									}
								})
							}
						})
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Style(style.Padding(10, 16), style.Gap(8)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "sshf-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
							m.Open = false
							a.bumpModal()
						})

						uikit.RenderPrimaryAction(p, "sshf-save", uikit.IconCheck, i18n.T("t_ssh_modal_folder_submit"), func() {
							a.commitFolderModal()
							a.bumpModal()
							a.bumpTree()
						})

					})
				})
			})
	})
}

func (a *Module) renderSSHTunnelModal(p uikit.Palette) {
	m := &a.sshWS.tunnelModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(500, 540)
	portColW := a.kvLabelWidth(100, 118)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_tunnel_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("ssht-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(32), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 32)
		ui.Column().Key("ssht-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(33), uikit.ModalMotion).PassThrough(true).Children(func() {

			panel := ui.Column().Key("ssht-panel").Selectable().Style(style.Width(panelW), style.MaxHeight(640), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(i18n.T("t_ssh_modal_tunnel_title"))
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Align(style.Center)).Children(func() {

						ui.Text(i18n.T("t_ssh_modal_tunnel_heading")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "ssht-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() uint64 {
							a.modalRev.Track()
							h := newSSHHash64()
							h.writeString(m.ErrMsg)
							h.writeString(m.HostID)
							h.writeString(string(m.Mode))
							h.writeString(m.Name)
							h.writeString(m.BindHost)
							h.writeString(m.ListenPortTxt)
							h.writeString(m.TargetHost)
							h.writeString(m.TargetPortTxt)
							h.writeBool(m.AutoStart)
							return h.sum()
						}, func(_ uint64) {
							ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {

								if m.ErrMsg != "" {

									ui.Text(m.ErrMsg).Style(style.FontSize(p.FS(12)), style.TextColor(p.Danger))
								}

								// 快捷隧道预设芯片（一键填充模式/端口/名称）
							ui.Column().Style(style.Gap(5)).Children(func() {
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_tunnel_presets_label"), "")
								ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
									for _, pr := range sshcore.BuiltinTunnelPresets() {
										pc := pr
										uikit.RenderToggleChip(p, "ssht-pre-"+pc.ID, pc.Name, m.Name == pc.Name && m.Mode == pc.Mode, func() {
											m.Name = pc.Name
											m.Mode = pc.Mode
											m.BindHost = firstNonEmpty(pc.BindHost, "127.0.0.1")
											m.ListenPortTxt = strconv.Itoa(pc.ListenPort)
											m.TargetHost = pc.TargetHost
											if pc.TargetPort > 0 {
												m.TargetPortTxt = strconv.Itoa(pc.TargetPort)
											} else {
												m.TargetPortTxt = ""
											}
										})

									}
								})
							})

							uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_tunnel_name_label"), "")
							uikit.RenderStyledInput(p, "ssht-name", &m.Name, i18n.T("t_ssh_modal_tunnel_name_placeholder"), i18n.T("t_ssh_modal_tunnel_name_a11y"), false)

							uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_tunnel_host_label"), "")
							ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
								for _, h := range a.sshWS.hosts {
									hc := h
									uikit.RenderToggleChip(p, "ssht-h-"+hc.ID, hc.Name, m.HostID == hc.ID, func() {
										m.HostID = hc.ID
									})

								}
							})

							uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_tunnel_mode_label"), "")
							ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
								for _, opt := range []struct {
									id    sshcore.TunnelMode
									label string
								}{
									{sshcore.TunnelLocal, i18n.T("t_ssh_modal_tunnel_mode_local")},
									{sshcore.TunnelRemote, i18n.T("t_ssh_modal_tunnel_mode_remote")},
									{sshcore.TunnelDynamic, i18n.T("t_ssh_modal_tunnel_mode_dynamic")},
								} {
									uikit.RenderToggleChip(p, "ssht-m-"+string(opt.id), opt.label, m.Mode == opt.id, func() {
										m.Mode = opt.id
									})

								}
							})

							ui.Row().Style(style.Gap(8)).Children(func() {
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_tunnel_bind_label"), "")
									a.renderSSHLTRInput(p, "ssht-bh", &m.BindHost, "127.0.0.1", i18n.T("t_ssh_modal_tunnel_bind_a11y"), false)
								})

								ui.Column().Style(style.Width(portColW), style.NoShrink(true), style.Gap(4)).Children(func() {
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_tunnel_listen_port"), "")
									a.renderSSHLTRInput(p, "ssht-lp", &m.ListenPortTxt, "8000", i18n.T("t_ssh_modal_tunnel_listen_port"), false)
								})
							})

							// 本地端口冲突探测与一键替换空闲端口（Local / Dynamic）

							if m.Mode != sshcore.TunnelRemote {
								if lp, perr := strconv.Atoi(strings.TrimSpace(m.ListenPortTxt)); perr == nil && lp > 0 && lp <= 65535 {
									avail, suggested := cachedCheckTunnelLocalPort(m.BindHost, lp)
									if avail {

										ui.Row().Style(style.Padding(5, 9), style.Gap(6), style.Radius(7), style.Background(p.SuccessSoft), style.Align(style.Center)).Children(func() {

											ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(12, 12), style.TextColor(p.Success), style.NoShrink(true))

											ui.Text(i18n.T("t_ssh_modal_tunnel_port_free")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Success))
										})
									} else {

										ui.Row().Style(style.Padding(6, 9), style.Gap(7), style.Radius(7), style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.45)), style.Align(style.Center), style.Wrap(true)).Children(func() {

											ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Warning), style.NoShrink(true))

											ui.Text(i18n.Tf("t_ssh_modal_tunnel_port_in_use", i18n.Args{"port": lp})).
												Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Warning), style.Grow(1))
											if suggested > 0 {
												sug := suggested
												a.renderSSHTinyBtn(p, "ssht-use-free", uikit.IconBolt, i18n.Tf("t_ssh_modal_tunnel_port_use_free", i18n.Args{"port": sug}), true, func() {
													m.ListenPortTxt = strconv.Itoa(sug)
												})
											}
										})
									}
								}
							}

							if m.Mode != sshcore.TunnelDynamic {
								ui.Row().Style(style.Gap(8)).Children(func() {
									ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_tunnel_target_host"), "")
										a.renderSSHLTRInput(p, "ssht-th", &m.TargetHost, "127.0.0.1", i18n.T("t_ssh_modal_tunnel_target_host"), false)
									})

									ui.Column().Style(style.Width(portColW), style.NoShrink(true), style.Gap(4)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_tunnel_target_port"), "")
										a.renderSSHLTRInput(p, "ssht-tp", &m.TargetPortTxt, "8000", i18n.T("t_ssh_modal_tunnel_target_port"), false)
									})
								})
							}

							uikit.RenderToggleChip(p, "ssht-auto", i18n.T("t_ssh_modal_tunnel_auto_start"), m.AutoStart, func() {
								m.AutoStart = !m.AutoStart
								a.bumpModal()
							})

						})
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Style(style.Padding(10, 16), style.Gap(8)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "ssht-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
							m.Open = false
							a.bumpModal()
						})

						uikit.RenderPrimaryAction(p, "ssht-save", uikit.IconCheck, i18n.T("t_ssh_modal_tunnel_submit"), func() {
							a.commitTunnelModal()
							a.bumpModal()
							a.bumpPort()
						})

					})
				})
			})
	})
}

func (a *Module) renderSSHSnippetModal(p uikit.Palette) {
	m := &a.sshWS.snippetModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(440, 476)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_snippet_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sshs-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(32), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 32)
		ui.Column().Key("sshs-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(33), uikit.ModalMotion).PassThrough(true).Children(func() {

			panel := ui.Column().Key("sshs-panel").Selectable().Style(style.Width(panelW), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(i18n.T("t_ssh_modal_snippet_title"))
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(style.Padding(12, 16), style.Align(style.Center)).Children(func() {

						ui.Text(i18n.T("t_ssh_modal_snippet_heading")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "sshs-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
						ui.Show(func() bool {
							a.modalRev.Track()
							return m.ErrMsg != ""
						}, func() {
							ui.Text(func() string {
								a.modalRev.Track()
								return m.ErrMsg
							}).Style(style.FontSize(p.FS(12)), style.TextColor(p.Danger))
						})
						uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_snippet_name_label"), "")
						uikit.RenderStyledInput(p, "sshs-name", &m.Name, i18n.T("t_ssh_modal_snippet_name_placeholder"), i18n.T("t_ssh_modal_snippet_name_label"), false)
						uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_snippet_cmd_label"), "")
						a.renderSSHLTRInput(p, "sshs-cmd", &m.Command, "nvidia-smi -l 2", i18n.T("t_ssh_modal_snippet_cmd_label"), false)
						renderSSHToggleChipReactive(p, "sshs-ent",
							func() string { return i18n.T("t_ssh_modal_snippet_auto_enter") },
							func() bool { a.modalRev.Track(); return m.AutoEnter },
							func() {
								m.AutoEnter = !m.AutoEnter
								a.bumpModal()
							})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Style(style.Padding(10, 16), style.Gap(8)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "sshs-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
							m.Open = false
							a.bumpModal()
						})

						uikit.RenderPrimaryAction(p, "sshs-save", uikit.IconCheck, i18n.T("t_ssh_modal_snippet_submit"), func() {
							a.commitSnippetModal()
							a.bumpModal()
						})

					})
				})
			})
	})
}

func (a *Module) renderSSHConnTestResultBanner(p uikit.Palette, m *sshHostModalState) {

	if m.Testing {

		ui.Row().Style(style.Padding(10, 16), style.Gap(8), style.Background(p.AccentSoft), style.Align(style.Center), style.NoShrink(true)).Children(func() {

			ui.Box().Style(uikit.SizeAttr(7, 7), style.Radius(99), style.Background(p.Accent), style.NoShrink(true))

			ui.Text(i18n.T("t_ssh_test_testing_banner")).
				Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.Grow(1), style.SingleLine(true))
		})
		return
	}

	r := m.TestResult
	if r == nil {
		return
	}

	if r.OK {

		ui.Column().Selectable().Style(style.Padding(10, 16), style.Gap(5), style.Background(p.SuccessSoft), style.NoShrink(true)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {

				ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Success), style.NoShrink(true))

				ui.Text(i18n.Tf("t_ssh_test_pass_banner", i18n.Args{"ms": r.TotalMs})).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Success))
				uikit.RenderBadge(p, p.Card, p.TextSecondary, fmt.Sprintf("TCP %dms", r.TCPMs))
				uikit.RenderBadge(p, p.Card, p.TextSecondary, fmt.Sprintf("SSH %dms", r.SSHMs))
				if r.SFTPOK {
					uikit.RenderBadge(p, p.Card, p.Success, i18n.Tf("t_ssh_test_sftp_ready_ms", i18n.Args{"ms": r.SFTPMs}))
				} else if r.SFTPError != "" {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_ssh_test_sftp_unavailable"))
				}
			})
			meta := ""
			if r.ServerVersion != "" {
				meta = r.ServerVersion
			}
			if len(r.JumpChain) > 0 {
				if meta != "" {
					meta += " · "
				}
				meta += i18n.Tf("t_ssh_test_jump_chain", i18n.Args{"chain": strings.Join(r.JumpChain, " -> ")})
			}
			if meta != "" {

				ui.Text(meta).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
			}
			if r.HostFingerprint != "" {
				keyTag := i18n.T("t_ssh_test_fp_first_seen")
				if r.HostKeyStatus == "matched" {
					keyTag = i18n.T("t_ssh_test_fp_matched")
				}
				ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {

					ui.Textf("%s · %s (%s)", r.HostKeyType, r.HostFingerprint, keyTag).
						Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
					uikit.RenderCopyIconButton(p, "sshh-fp-cp", i18n.T("t_ssh_test_fp_label"), r.HostFingerprint, a.copyTextToClipboard)
				})
			}
		})
		return
	}

	ui.Column().Selectable().Style(style.Padding(10, 16), style.Gap(5), style.Background(p.DangerSoft), style.NoShrink(true)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {

			ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Danger), style.NoShrink(true))

			ui.Text(i18n.Tf("t_ssh_test_fail_banner", i18n.Args{"stage": connTestStageLabel(r.Stage)})).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Danger), style.Grow(1), style.SingleLine(true))

			if r.TotalMs > 0 {

				ui.Textf("%dms", r.TotalMs).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.Danger), style.SingleLine(true))
			}
		})

		if r.Error != "" {

			msg := r.Error
			if a.privacyMask() && r.HostKeyMismatchAddr != "" {
				msg = a.formatHostKeyDisplay("", r.HostKeyMismatchAddr) + " · " + i18n.T("t_ssh_hostkey_changed_modal_title")
			}
			ui.Text(msg).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight)
		}

		if r.Hint != "" {

			ui.Text(i18n.Tf("t_ssh_test_hint_prefix", i18n.Args{"hint": r.Hint})).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
		}

		if r.HostKeyStatus == "mismatch" {
			ui.Row().Style(style.Gap(6)).Children(func() {
				uikit.RenderDangerAction(p, "sshh-reset-fp", uikit.IconRefresh, i18n.T("t_ssh_test_reset_fp_btn"), func() {
					a.resetModalHostKnownKeyAndRetest()
				})

			})
		}
	})
}

func connTestStageLabel(stage string) string {
	switch stage {
	case "params":
		return i18n.T("t_ssh_test_stage_params")
	case "auth_config":
		return i18n.T("t_ssh_test_stage_auth_config")
	case "jump":
		return i18n.T("t_ssh_test_stage_jump")
	case "tcp":
		return i18n.T("t_ssh_test_stage_tcp")
	case "hostkey":
		return i18n.T("t_ssh_test_stage_hostkey")
	case "auth":
		return i18n.T("t_ssh_test_stage_auth")
	default:
		return i18n.T("t_ssh_test_stage_unknown")
	}
}

// renderSSHSettingsModal 渲染全局 SSH 终端外观、交互行为、连接默认值与底部监控栏配置弹窗
func (a *Module) renderSSHSettingsModal(p uikit.Palette) {
	ws := a.sshWS
	if ws == nil || !ws.settingsModalOpen {
		return
	}
	panelW := a.sshModalWidth(600, 648)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_settings_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				ws.settingsModalOpen = false
			}),
		})
		back := ui.Box().Key("sshcfg-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(32), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 32)
		ui.Column().Key("sshcfg-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(ui.Current())), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Padding(10, 16, 14, 16), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(33), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_settings_title")

			panel := ui.Column().Key("sshcfg-panel").Selectable().Style(style.Width(panelW), style.MaxWidth(style.Percent(100)), style.MaxHeight(uikit.OverlayMaxHeightLockedFunc(ui.Current(), 740, 24)), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconSettings).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {

							ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))

							ui.Text(i18n.T("t_ssh_settings_subtitle")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true))
						})
						uikit.RenderIconButton(p, "sshcfg-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							ws.settingsModalOpen = false
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					cfg := &a.sshCfg
					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() uint64 {
							a.modalRev.Track()
							a.termRev.Track()
							h := newSSHHash64()
							h.writeUint64(a.customTermSchemesRev)
							h.writeString(fmt.Sprintf("%+v", *cfg))
							return h.sum()
						}, func(_ uint64) {
							ui.Column().Style(style.Padding(10, 14), style.Gap(8)).Children(func() {
							// 分区 1：终端外观与渲染

							ui.Column().Style(style.Width(style.Fill), style.Padding(9, 12), style.Gap(7), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {

								ui.Text(i18n.T("t_ssh_settings_sec_terminal")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))

								// 字号步进器
								ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
									ui.Text(i18n.T("t_ssh_settings_font_size")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.Grow(1))
									a.renderSSHTinyBtn(p, "sshcfg-fs-dec", nil, "A-", false, func() {
										if cfg.FontSize > 10 {
											cfg.FontSize--
											a.applySSHSettingsToTabs()
										}
									})
									ui.Textf("%.0f px", cfg.FontSize).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true))
									a.renderSSHTinyBtn(p, "sshcfg-fs-inc", nil, "A+", false, func() {
										if cfg.FontSize < 24 {
											cfg.FontSize++
											a.applySSHSettingsToTabs()
										}
									})
								})

								// 配色方案
								ui.Column().Style(style.Gap(5)).Children(func() {

									ui.Text(i18n.T("t_ssh_settings_theme_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
									ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
										themes := []struct {
											id    string
											label string
										}{
											{"auto", i18n.T("t_ssh_settings_theme_auto")},
											{"obsidian", i18n.T("t_ssh_settings_theme_obsidian")},
											{"tokyonight", i18n.T("t_ssh_settings_theme_tokyonight")},
											{"dracula", i18n.T("t_ssh_settings_theme_dracula")},
											{"catppuccin", i18n.T("t_ssh_settings_theme_catppuccin")},
											{"light_slate", i18n.T("t_ssh_settings_theme_light_slate")},
										}
										for _, th := range themes {
											uikit.RenderToggleChip(p, "sshcfg-th-"+th.id, th.label, cfg.ThemePreset == th.id, func() {
												cfg.ThemePreset = th.id
												a.applySSHSettingsToTabs()
											})

										}
									})
								})

								// 光标样式与闪烁
								ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {

									ui.Text(i18n.T("t_ssh_settings_cursor_style")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
									for _, cur := range []struct {
										id    string
										label string
									}{
										{"block", i18n.T("t_ssh_settings_cursor_block")},
										{"underline", i18n.T("t_ssh_settings_cursor_underline")},
										{"bar", i18n.T("t_ssh_settings_cursor_bar")},
									} {
										uikit.RenderToggleChip(p, "sshcfg-cur-"+cur.id, cur.label, cfg.CursorStyle == cur.id, func() {
											cfg.CursorStyle = cur.id
											a.applySSHSettingsToTabs()
										})

									}
									uikit.RenderToggleChip(p, "sshcfg-blink", i18n.T("t_ssh_settings_cursor_blink"), cfg.CursorBlink, func() {
										cfg.CursorBlink = !cfg.CursorBlink
										a.applySSHSettingsToTabs()
									})

								})

								// 历史回滚行数、日志关键词自动高亮与行级时间戳
								ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
									ui.Text(i18n.T("t_ssh_settings_scrollback")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
									for _, sb := range []struct {
										lines int
										label string
									}{
										{2000, "2,000"},
										{10000, "10,000"},
										{32767, "32,767"},
										{50000, "50,000"},
										{100000, "100,000"},
									} {
										sbCopy := sb
										uikit.RenderToggleChip(p, fmt.Sprintf("sshcfg-sb-%d", sbCopy.lines), sbCopy.label, cfg.ScrollbackLines == sbCopy.lines, func() {
											cfg.ScrollbackLines = sbCopy.lines
											a.applySSHSettingsToTabs()
										})
									}
									uikit.RenderToggleChip(p, "sshcfg-loghl", i18n.T("t_ssh_settings_log_highlight"), cfg.LogHighlightEnabled, func() {
										cfg.LogHighlightEnabled = !cfg.LogHighlightEnabled
										a.applySSHSettingsToTabs()
									})

									uikit.RenderToggleChip(p, "sshcfg-ts", i18n.T("t_ssh_settings_line_timestamps"), cfg.ShowLineTimestamps, func() {
										cfg.ShowLineTimestamps = !cfg.ShowLineTimestamps
										a.applySSHSettingsToTabs()
									})
								})

								// 高亮规则集切换 + 自定义高亮规则按钮
								ui.Column().Style(style.Gap(5)).Children(func() {
									ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
										ui.Text(i18n.T("t_ssh_settings_hl_profile_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.Grow(1))
										a.renderSSHTinyBtn(p, "sshcfg-hl-custom", uikit.IconPalette, i18n.T("t_ssh_settings_hl_custom_btn"), false, func() {
											a.openHighlightRulesModal()
										})
									})
									ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
										hlProfs := []struct {
											id    string
											label string
										}{
											{"general", i18n.T("t_ssh_settings_hl_general")},
											{"nginx", i18n.T("t_ssh_settings_hl_nginx")},
											{"k8s", i18n.T("t_ssh_settings_hl_k8s")},
											{"dev", i18n.T("t_ssh_settings_hl_dev")},
											{"sql", i18n.T("t_ssh_settings_hl_sql")},
											{"network", i18n.T("t_ssh_settings_hl_network")},
										}
										curHL := firstNonEmpty(cfg.HighlightProfile, "general")
										for _, hp := range hlProfs {
											uikit.RenderToggleChip(p, "sshcfg-hlp-"+hp.id, hp.label, curHL == hp.id, func() {
												cfg.HighlightProfile = hp.id
												a.applySSHSettingsToTabs()
											})

										}
									})
								})
							})

							// 分区 2：复制粘贴与键盘行为

							ui.Column().Style(style.Width(style.Fill), style.Padding(9, 12), style.Gap(6), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {

								ui.Text(i18n.T("t_ssh_settings_sec_interaction")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
								ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
									uikit.RenderToggleChip(p, "sshcfg-cos", i18n.T("t_ssh_settings_copy_on_select"), cfg.CopyOnSelect, func() {
										cfg.CopyOnSelect = !cfg.CopyOnSelect
										a.applySSHSettingsToTabs()
									})

									uikit.RenderToggleChip(p, "sshcfg-rcp", i18n.T("t_ssh_settings_right_click_paste"), cfg.RightClickPaste, func() {
										cfg.RightClickPaste = !cfg.RightClickPaste
										a.applySSHSettingsToTabs()
									})

									uikit.RenderToggleChip(p, "sshcfg-mcp", i18n.T("t_ssh_settings_middle_click_paste"), cfg.MiddleClickPaste, func() {
										cfg.MiddleClickPaste = !cfg.MiddleClickPaste
										a.applySSHSettingsToTabs()
									})

									uikit.RenderToggleChip(p, "sshcfg-mlp", i18n.T("t_ssh_settings_multiline_paste"), cfg.ConfirmMultilinePaste, func() {
										cfg.ConfirmMultilinePaste = !cfg.ConfirmMultilinePaste
										a.applySSHSettingsToTabs()
									})

								})
								ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {

									ui.Text(i18n.T("t_ssh_settings_backspace_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
									uikit.RenderToggleChip(p, "sshcfg-bs-del", i18n.T("t_ssh_settings_backspace_del"), cfg.BackspaceMode != "ctrl_h", func() {
										cfg.BackspaceMode = "del"
										a.applySSHSettingsToTabs()
									})

									uikit.RenderToggleChip(p, "sshcfg-bs-h", i18n.T("t_ssh_settings_backspace_ctrlh"), cfg.BackspaceMode == "ctrl_h", func() {
										cfg.BackspaceMode = "ctrl_h"
										a.applySSHSettingsToTabs()
									})

								})
								// 双击选词分词符
								ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
									ui.Text(i18n.T("t_ssh_settings_word_sep_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.NoShrink(true))
									ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
										a.renderSSHLTRInput(p, "sshcfg-wsep", &cfg.WordSeparators, ` "'()[]{}<>,;=`, i18n.T("t_ssh_settings_word_sep_label"), false, func(_ string) {
											a.applySSHSettingsToTabs()
										})
									})
									a.renderSSHTinyBtn(p, "sshcfg-wsep-rst", nil, i18n.T("t_ssh_settings_word_sep_reset"), false, func() {
										cfg.WordSeparators = appcfg.DefaultSSHConfig().WordSeparators
										a.applySSHSettingsToTabs()
									})
								})
							})

							// 分区 3：连接、SFTP、会话树与安全默认项

							ui.Column().Style(style.Width(style.Fill), style.Padding(9, 12), style.Gap(7), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {

								ui.Text(i18n.T("t_ssh_settings_sec_connection")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))

								ui.Row().Style(style.Align(style.Center), style.Gap(5), style.Wrap(true)).Children(func() {

									ui.Text(i18n.T("t_ssh_settings_term_type")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
									for _, tt := range []string{"xterm-256color", "xterm", "screen-256color", "vt100"} {
										uikit.RenderToggleChip(p, "sshcfg-term-"+tt, tt, cfg.TermType == tt, func() {
											cfg.TermType = tt
											a.applySSHSettingsToTabs()
										})

									}
								})

								ui.Row().Style(style.Align(style.Center), style.Gap(5), style.Wrap(true)).Children(func() {

									ui.Text(i18n.T("t_ssh_settings_timeout")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
									for _, sec := range []int{5, 10, 15, 30, 60} {
										uikit.RenderToggleChip(p, fmt.Sprintf("sshcfg-to-%d", sec), fmt.Sprintf("%ds", sec), cfg.ConnectTimeoutSec == sec, func() {
											cfg.ConnectTimeoutSec = sec
											a.applySSHSettingsToTabs()
										})

									}
								})

								ui.Row().Style(style.Align(style.Center), style.Gap(5), style.Wrap(true)).Children(func() {

									ui.Text(i18n.T("t_ssh_settings_keepalive")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
									for _, sec := range []int{0, 15, 30, 60} {
										lbl := fmt.Sprintf("%ds", sec)
										if sec == 0 {
											lbl = i18n.T("t_ssh_settings_keepalive_off")
										}
										uikit.RenderToggleChip(p, fmt.Sprintf("sshcfg-ka-%d", sec), lbl, cfg.KeepAliveSec == sec, func() {
											cfg.KeepAliveSec = sec
											a.applySSHSettingsToTabs()
										})

									}
								})

								ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
									uikit.RenderToggleChip(p, "sshcfg-reconn", i18n.T("t_ssh_settings_auto_reconnect"), cfg.AutoReconnect, func() {
										cfg.AutoReconnect = !cfg.AutoReconnect
										a.applySSHSettingsToTabs()
									})

									uikit.RenderToggleChip(p, "sshcfg-hk-confirm", i18n.T("t_ssh_settings_confirm_hostkey"), cfg.ConfirmUnknownHostKey, func() {
										cfg.ConfirmUnknownHostKey = !cfg.ConfirmUnknownHostKey
										a.applySSHSettingsToTabs()
									})

									uikit.RenderToggleChip(p, "sshcfg-autorec", i18n.T("t_ssh_settings_auto_record_log"), cfg.AutoRecordLog, func() {
										cfg.AutoRecordLog = !cfg.AutoRecordLog
										a.applySSHSettingsToTabs()
									})

									uikit.RenderToggleChip(p, "sshcfg-fts", i18n.T("t_ssh_settings_index_logs_fts"), cfg.IndexLogsToFTS, func() {
										cfg.IndexLogsToFTS = !cfg.IndexLogsToFTS
										a.applySSHSettingsToTabs()
									})

									uikit.RenderToggleChip(p, "sshcfg-watch-cfg", i18n.T("t_ssh_settings_watch_ssh_config"), cfg.WatchLocalSSHConfig, func() {
										cfg.WatchLocalSSHConfig = !cfg.WatchLocalSSHConfig
										a.applySSHSettingsToTabs()
										if cfg.WatchLocalSSHConfig {
											a.refreshLocalSSHConfigAsync()
										}
									})

									uikit.RenderToggleChip(p, "sshcfg-auto-sftp", i18n.T("t_ssh_settings_auto_follow_sftp"), cfg.AutoFollowSFTP, func() {
										cfg.AutoFollowSFTP = !cfg.AutoFollowSFTP
										a.applySSHSettingsToTabs()
									})

									uikit.RenderToggleChip(p, "sshcfg-auto-ag", i18n.T("t_ssh_settings_auto_sync_agents"), cfg.AutoSyncRemoteAgents, func() {
										cfg.AutoSyncRemoteAgents = !cfg.AutoSyncRemoteAgents
										a.applySSHSettingsToTabs()
									})

								})

								// SFTP 传输冲突策略 / 断点续传 / 小文件打包快传
								ui.Row().Style(style.Align(style.Center), style.Gap(5), style.Wrap(true)).Children(func() {

									ui.Text(i18n.T("t_ssh_settings_sftp_conflict_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
									curPol := firstNonEmpty(cfg.SFTPConflictPolicy, "overwrite")
									for _, opt := range []struct {
										id    string
										label string
									}{
										{"overwrite", i18n.T("t_ssh_settings_sftp_conflict_overwrite")},
										{"skip", i18n.T("t_ssh_settings_sftp_conflict_skip")},
										{"rename", i18n.T("t_ssh_settings_sftp_conflict_rename")},
										{"overwrite_newer", i18n.T("t_ssh_settings_sftp_conflict_newer")},
									} {
										uikit.RenderToggleChip(p, "sshcfg-sc-"+opt.id, opt.label, curPol == opt.id, func() {
											cfg.SFTPConflictPolicy = opt.id
											a.applySSHSettingsToTabs()
										})

									}
								})
								ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
									uikit.RenderToggleChip(p, "sshcfg-sftp-res", i18n.T("t_ssh_settings_sftp_resume"), cfg.SFTPResumeEnabled, func() {
										cfg.SFTPResumeEnabled = !cfg.SFTPResumeEnabled
										a.applySSHSettingsToTabs()
									})

									uikit.RenderToggleChip(p, "sshcfg-sftp-pack", i18n.T("t_ssh_settings_sftp_pack"), cfg.SFTPPackSmallFiles, func() {
										cfg.SFTPPackSmallFiles = !cfg.SFTPPackSmallFiles
										a.applySSHSettingsToTabs()
									})

								})

								ui.Row().Style(style.Align(style.Center), style.Gap(5), style.Wrap(true)).Children(func() {

									ui.Text(i18n.T("t_ssh_settings_danger_guard")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
									for _, opt := range []struct {
										id    string
										label string
									}{
										{"prod_and_broadcast", i18n.T("t_ssh_settings_danger_prod")},
										{"all", i18n.T("t_ssh_settings_danger_all")},
										{"off", i18n.T("t_ssh_settings_keepalive_off")},
									} {
										uikit.RenderToggleChip(p, "sshcfg-dg-"+opt.id, opt.label, cfg.DangerGuardMode == opt.id, func() {
											cfg.DangerGuardMode = opt.id
											a.applySSHSettingsToTabs()
										})

									}
								})

								// 主密码锁屏管理
								ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {

									ui.Text(i18n.T("t_ssh_settings_vault_lock_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
									vEnabled := ws.vaultLock != nil && ws.vaultLock.IsEnabled()
									vLocked := ws.vaultLock != nil && ws.vaultLock.IsLocked()
									if vLocked {
										uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_ssh_vault_btn_locked"))
									} else if vEnabled {
										uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_ssh_settings_vault_lock_on"))
									} else {
										uikit.RenderBadge(p, p.Card, p.TextMuted, i18n.T("t_ssh_settings_vault_lock_off"))
									}
									ui.Spacer()
									if vLocked {
										a.renderSSHTinyBtn(p, "sshcfg-v-unlock", iconSSHUnlock, i18n.T("t_ssh_settings_vault_unlock_now"), true, func() {
											a.openVaultUnlockModal()
										})
									} else if vEnabled {
										a.renderSSHTinyBtn(p, "sshcfg-v-lock", iconSSHLock, i18n.T("t_ssh_settings_vault_lock_now"), false, func() {
											a.lockVaultNow()
										})
									}
									a.renderSSHTinyBtn(p, "sshcfg-v-mgr", uikit.IconShield, i18n.T("t_ssh_settings_vault_lock_manage"), false, func() {
										a.openVaultSetupModal()
									})
								})
							})

							// 分区 4：底部 MobaXterm 风格动态监控栏

							ui.Column().Style(style.Width(style.Fill), style.Padding(9, 12), style.Gap(6), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {

								ui.Text(i18n.T("t_ssh_settings_sec_monitor")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
								ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
									uikit.RenderToggleChip(p, "sshcfg-mon-en", i18n.T("t_ssh_settings_monitor_enabled"), cfg.BottomMonitorEnabled, func() {
										cfg.BottomMonitorEnabled = !cfg.BottomMonitorEnabled
										a.applySSHSettingsToTabs()
									})

								})
								ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {

									ui.Text(i18n.T("t_ssh_settings_monitor_interval")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
									for _, sec := range []int{2, 3, 5} {
										uikit.RenderToggleChip(p, fmt.Sprintf("sshcfg-mon-iv-%d", sec), fmt.Sprintf("%ds", sec), cfg.MonitorIntervalSec == sec, func() {
											cfg.MonitorIntervalSec = sec
											a.applySSHSettingsToTabs()
											a.bumpModal()
											a.bumpTerm()
										})

									}
								})
							})
						})
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
						uikit.RenderPillButton(p, "sshcfg-reset", uikit.IconRefresh, i18n.T("t_ssh_settings_reset_defaults"), false, func() {
							a.resetSSHSettingsDefaults()
							a.bumpModal()
							a.bumpTerm()
						})

						ui.Spacer()
						uikit.RenderPrimaryAction(p, "sshcfg-done", uikit.IconCheck, i18n.T("t_ssh_settings_done"), func() {
							ws.settingsModalOpen = false
							a.bumpModal()
						})

					})
				})
			})
	})
}
