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
	"github.com/egoist/mygo"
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
		ws.settingsModalOpen || ws.keyVaultModal.Open || ws.challengeModal.Open ||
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
func (a *Module) renderSSHModals(c *ui.Context, p uikit.Palette) {
	if a.sshWS == nil {
		return
	}
	a.renderSSHHostModal(c, p)
	a.renderSSHFolderModal(c, p)
	a.renderSSHTunnelModal(c, p)
	a.renderSSHImportModal(c, p)
	a.renderSSHExportModal(c, p)
	a.renderSSHSnippetModal(c, p)
	a.renderSSHSettingsModal(c, p)
	a.renderSSHKeyVaultModal(c, p)
	a.renderSSHChallengeModal(c, p)
	a.renderSSHHostKeyConfirmModal(c, p)
	a.renderSSHDangerGuardModal(c, p)
	a.renderSSHSnippetParamModal(c, p)
	a.renderSSHCommandPaletteModal(c, p)
	a.renderSSHSFTPOpModal(c, p)
	a.renderSSHMoveTargetModal(c, p)
	a.renderSSHExtModals(c, p)
	a.renderSSHAICopilotModal(c, p)
}

// sshModalWidth 按语言适度放宽非 CJK 弹窗宽度，并以窗口宽度 winW-32 兜底
func (a *Module) sshModalWidth(c *ui.Context, cjkW, nonCJKW float32) float32 {
	w := cjkW
	if !a.isCJK() {
		w = nonCJKW
	}
	if winW, _ := c.Size(); winW > 0 && winW-32 < w {
		w = max(float32(320), winW-32)
	}
	return w
}

// renderSSHLTRInput 渲染强制从左到右（LTR）的等宽技术输入框，防止 RTL 环境下 IP:Port、路径与命令反转
func (a *Module) renderSSHLTRInput(c *ui.Context, p uikit.Palette, key string, val *string, placeholder, a11yLabel string, password bool) {
	box := ui.Row(c).FillWidth().MinHeight(32).Padding(4, 9).AlignItems(ui.Center).Direction(ui.LeftToRight)
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		inp := ui.TextInputBase(c.Key(key), val).Grow(1).MinWidth(0).
			FontSize(p.FS(12.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).
			TextColor(p.Text).Placeholder(placeholder).Label(a11yLabel)
		if password {
			inp.Password()
		}
	})
}

func (a *Module) renderSSHHostModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.hostModal
	panelW := a.sshModalWidth(c, 560, 596)
	portColW := a.kvLabelWidth(90, 108)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-host-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(32).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshh-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				a.cancelHostModalTest()
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_modal_host_title_new")
				if m.EditID != "" {
					title = i18n.T("t_ssh_modal_host_title_edit")
				}
				panel := ui.Column(c.Key("sshh-panel")).Width(panelW).MaxHeight(680).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconSSH).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_ssh_modal_host_dpapi_badge"))
						if uikit.RenderIconButton(c, p, "sshh-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							a.cancelHostModalTest()
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							if m.ErrMsg != "" {
								ui.Text(c, m.ErrMsg).FontSize(p.FS(12)).TextColor(p.Danger)
							}

							curProto := m.Protocol
							if curProto == "" {
								curProto = sshcore.ProtocolSSH
							}

							// 协议选择芯片（SSH / Serial / Telnet / RDP / Docker / K8s）
							ui.Column(c).Gap(5).Children(func() {
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proto_label"), "")
								ui.Row(c).Gap(5).Wrap().Children(func() {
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
										if uikit.RenderToggleChip(c, p, "sshh-proto-"+string(po.id), po.label, curProto == po.id) {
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
										}
									}
								})
							})

							// 名称（SSH 协议同行保留用户名输入）
							ui.Row(c).Gap(8).Children(func() {
								ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_name_label"), "")
									uikit.RenderStyledInput(c, p, "sshh-name", &m.Name, i18n.T("t_ssh_modal_host_name_placeholder"), i18n.T("t_ssh_modal_host_name_label"), false)
								})
								if curProto == sshcore.ProtocolSSH {
									ui.Column(c).Width(a.kvLabelWidth(120, 136)).Shrink(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_user_label"), "")
										a.renderSSHLTRInput(c, p, "sshh-user", &m.User, "root", i18n.T("t_ssh_modal_host_user_label"), false)
									})
								}
							})

							// 星标收藏快捷开关
							ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
								if uikit.RenderToggleChip(c, p, "sshh-pinned", i18n.T("t_ssh_modal_host_pinned_toggle"), m.Pinned) {
									m.Pinned = !m.Pinned
								}
							})

							// 所属分组选择（按层级排序并展示完整面包屑路径）
							if len(a.sshWS.folders) > 0 {
								ui.Column(c).Gap(5).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_folder_label"), "")
									ui.Row(c).Gap(5).Wrap().Children(func() {
										if uikit.RenderToggleChip(c, p, "sshh-fld-none", i18n.T("t_ssh_modal_host_folder_root"), m.FolderID == "") {
											m.FolderID = ""
										}
										for _, fld := range a.orderedSSHFoldersForSelect(nil) {
											f := fld
											crumb := sshcore.BuildFolderBreadcrumb(f.ID, a.sshWS.folders)
											if crumb == "" {
												crumb = f.Name
											}
											if uikit.RenderToggleChip(c, p, "sshh-fld-"+f.ID, crumb, m.FolderID == f.ID) {
												m.FolderID = f.ID
											}
										}
									})
								})
							}

							// 按协议分派专属连接参数表单
							switch curProto {
							case sshcore.ProtocolSerial:
								a.renderSSHHostModalSerialFields(c, p, m)
							case sshcore.ProtocolTelnet:
								ui.Row(c).Gap(8).Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_host_label"), "")
										a.renderSSHLTRInput(c, p, "sshh-host", &m.Host, i18n.T("t_ssh_modal_host_host_placeholder"), i18n.T("t_ssh_modal_host_host_a11y"), false)
									})
									ui.Column(c).Width(portColW).Shrink(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_port_label"), "")
										a.renderSSHLTRInput(c, p, "sshh-port", &m.PortText, "23", i18n.T("t_ssh_modal_host_port_a11y"), false)
									})
								})
								a.renderSSHHostEnvTierRow(c, p, m)
							case sshcore.ProtocolRDP:
								a.renderSSHHostModalRDPFields(c, p, m, portColW)
								a.renderSSHHostEnvTierRow(c, p, m)
							case sshcore.ProtocolDocker, sshcore.ProtocolK8s:
								a.renderSSHHostModalExecFields(c, p, m, curProto)
								a.renderSSHHostEnvTierRow(c, p, m)
							default:
								// SSH 主机连接字段
								ui.Row(c).Gap(8).Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_host_label"), "")
										a.renderSSHLTRInput(c, p, "sshh-host", &m.Host, i18n.T("t_ssh_modal_host_host_placeholder"), i18n.T("t_ssh_modal_host_host_a11y"), false)
									})
									ui.Column(c).Width(portColW).Shrink(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_port_label"), "")
										a.renderSSHLTRInput(c, p, "sshh-port", &m.PortText, "22", i18n.T("t_ssh_modal_host_port_a11y"), false)
									})
								})

								// 父目录配置继承开关 + 实时有效继承预览条
								if m.FolderID != "" {
									ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
										if uikit.RenderToggleChip(c, p, "sshh-inherit", i18n.T("t_ssh_modal_host_inherit_toggle"), m.InheritFolderDefaults) {
											m.InheritFolderDefaults = !m.InheritFolderDefaults
										}
									})
									if m.InheritFolderDefaults {
										a.renderSSHHostInheritPreview(c, p, m)
									}
								}

								// 环境等级色标
								a.renderSSHHostEnvTierRow(c, p, m)

								// 认证方式选择
								ui.Column(c).Gap(5).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_auth_label"), i18n.T("t_ssh_modal_host_auth_hint"))
									ui.Row(c).Gap(5).Wrap().Children(func() {
										for _, opt := range []struct {
											id    sshcore.AuthType
											label string
										}{
											{sshcore.AuthPassword, i18n.T("t_ssh_modal_host_auth_password")},
											{sshcore.AuthKey, i18n.T("t_ssh_modal_host_auth_key")},
											{sshcore.AuthKeyAndPassword, i18n.T("t_ssh_modal_host_auth_key_pass")},
											{sshcore.AuthAgent, i18n.T("t_ssh_modal_host_auth_agent")},
										} {
											if uikit.RenderToggleChip(c, p, "sshh-auth-"+string(opt.id), opt.label, m.AuthType == opt.id) {
												m.AuthType = opt.id
											}
										}
									})
								})

								if m.AuthType == sshcore.AuthPassword || m.AuthType == sshcore.AuthKeyAndPassword {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_password_label"), i18n.T("t_ssh_modal_host_password_hint"))
									uikit.RenderStyledInput(c, p, "sshh-pass", &m.Password, i18n.T("t_ssh_modal_host_password_placeholder"), i18n.T("t_ssh_modal_host_password_a11y"), true)
								}
								if m.AuthType == sshcore.AuthKey || m.AuthType == sshcore.AuthKeyAndPassword {
									ui.Column(c).Gap(5).Children(func() {
										ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
											ui.Text(c, i18n.T("t_ssh_modal_host_vault_key_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1)
											if a.renderSSHTinyBtn(c, p, "sshh-open-kv", uikit.IconKey, i18n.T("t_ssh_action_key_vault"), false) {
												a.openKeyVaultModal()
											}
										})
										ui.Row(c).Gap(5).Wrap().Children(func() {
											if uikit.RenderToggleChip(c, p, "sshh-vk-none", i18n.T("t_ssh_modal_host_vault_key_local"), m.KeyID == "") {
												m.KeyID = ""
											}
											for _, k := range a.sshWS.keys {
												kc := k
												if uikit.RenderToggleChip(c, p, "sshh-vk-"+kc.ID, kc.Name+" ("+strings.ToUpper(kc.KeyType)+")", m.KeyID == kc.ID) {
													m.KeyID = kc.ID
													m.Passphrase = ""
												}
											}
										})
									})
									if m.KeyID == "" {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_key_label"), i18n.T("t_ssh_modal_host_key_hint"))
										ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
											ui.Box(c).Grow(1).MinWidth(0).Children(func() {
												a.renderSSHLTRInput(c, p, "sshh-key", &m.KeyPath, `~/.ssh/id_ed25519`, i18n.T("t_ssh_modal_host_key_a11y"), false)
											})
											if uikit.RenderPillButton(c, p, "sshh-pick-key", uikit.IconFolder, i18n.T("t_ssh_modal_host_key_pick"), false) && !a.isDemo() {
												keyTitle := i18n.T("t_ssh_dialog_pick_key_file")
												go func() {
													paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
														Parent: a.win(),
														Title:  keyTitle,
													})
													if err == nil && len(paths) > 0 {
														a.updateUI(func() { m.KeyPath = paths[0] })
													}
												}()
											}
										})
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_passphrase_label"), i18n.T("t_ssh_modal_host_passphrase_hint"))
										uikit.RenderStyledInput(c, p, "sshh-keypass", &m.Passphrase, i18n.T("t_ssh_modal_host_passphrase_placeholder"), i18n.T("t_ssh_modal_host_passphrase_a11y"), true)
									}
								}

								// 跳板机（JumpHost）选择
								if len(a.sshWS.hosts) > 0 {
									ui.Column(c).Gap(5).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_jump_label"), i18n.T("t_ssh_modal_host_jump_hint"))
										ui.Row(c).Gap(5).Wrap().Children(func() {
											if uikit.RenderToggleChip(c, p, "sshh-jmp-none", i18n.T("t_ssh_modal_host_jump_direct"), m.JumpHostID == "") {
												m.JumpHostID = ""
											}
											for _, h := range a.sshWS.hosts {
												if h.ID == m.EditID || h.EffectiveProtocol() != sshcore.ProtocolSSH {
													continue
												}
												hc := h
												if uikit.RenderToggleChip(c, p, "sshh-jmp-"+hc.ID, hc.Name, m.JumpHostID == hc.ID) {
													m.JumpHostID = hc.ID
												}
											}
										})
									})
								}

								// 代理模式选择
								ui.Column(c).Gap(5).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proxy_label"), "")
									ui.Row(c).Gap(5).Wrap().Children(func() {
										for _, pt := range []struct {
											id    sshcore.ProxyType
											label string
										}{
											{sshcore.ProxyNone, i18n.T("t_ssh_modal_host_proxy_none")},
											{sshcore.ProxySOCKS5, "SOCKS5"},
											{sshcore.ProxyHTTP, "HTTP CONNECT"},
											{sshcore.ProxyCommand, "ProxyCommand"},
										} {
											if uikit.RenderToggleChip(c, p, "sshh-px-"+string(pt.id), pt.label, m.ProxyType == pt.id) {
												m.ProxyType = pt.id
											}
										}
									})
								})

								if m.ProxyType == sshcore.ProxySOCKS5 || m.ProxyType == sshcore.ProxyHTTP {
									ui.Row(c).Gap(8).Children(func() {
										ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
											uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proxy_host"), "")
											a.renderSSHLTRInput(c, p, "sshh-pxh", &m.ProxyHost, "127.0.0.1", i18n.T("t_ssh_modal_host_proxy_host"), false)
										})
										ui.Column(c).Width(portColW).Shrink(0).Gap(4).Children(func() {
											uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proxy_port"), "")
											a.renderSSHLTRInput(c, p, "sshh-pxp", &m.ProxyPortTxt, "1080", i18n.T("t_ssh_modal_host_proxy_port"), false)
										})
									})
									ui.Row(c).Gap(8).Children(func() {
										ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
											uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proxy_user"), "")
											a.renderSSHLTRInput(c, p, "sshh-pxu", &m.ProxyUser, "", i18n.T("t_ssh_modal_host_proxy_user"), false)
										})
										ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
											uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proxy_pass"), "")
											a.renderSSHLTRInput(c, p, "sshh-pxpw", &m.ProxyPass, "", i18n.T("t_ssh_modal_host_proxy_pass"), true)
										})
									})
								} else if m.ProxyType == sshcore.ProxyCommand {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proxy_cmd_label"), i18n.T("t_ssh_modal_host_proxy_cmd_hint"))
									a.renderSSHLTRInput(c, p, "sshh-pxcmd", &m.ProxyCommand, "cloudflared access ssh --hostname %h", "ProxyCommand", false)
								}

								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_startup_label"), i18n.T("t_ssh_modal_host_startup_hint"))
								a.renderSSHLTRInput(c, p, "sshh-cmd", &m.StartupCmd, "cd /workspace && ls", i18n.T("t_ssh_modal_host_startup_a11y"), false)

								ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
									if uikit.RenderToggleChip(c, p, "sshh-follow", i18n.T("t_ssh_modal_host_follow_sftp"), m.FollowSFTP) {
										m.FollowSFTP = !m.FollowSFTP
									}
									if uikit.RenderToggleChip(c, p, "sshh-adv-tog", i18n.T("t_ssh_modal_host_adv_toggle"), m.ShowAdvanced) {
										m.ShowAdvanced = !m.ShowAdvanced
									}
								})

								if m.ShowAdvanced {
									ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
										ui.Row(c).Gap(8).Children(func() {
											ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
												uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_keepalive_label"), i18n.T("t_ssh_modal_host_keepalive_hint"))
												a.renderSSHLTRInput(c, p, "sshh-ka", &m.KeepAliveTxt, "0", i18n.T("t_ssh_modal_host_keepalive_label"), false)
											})
											ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
												uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_timeout_label"), i18n.T("t_ssh_modal_host_timeout_hint"))
												a.renderSSHLTRInput(c, p, "sshh-to", &m.TimeoutTxt, "0", i18n.T("t_ssh_modal_host_timeout_label"), false)
											})
										})
										ui.Column(c).Gap(4).Children(func() {
											uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_term_label"), "")
											ui.Row(c).Gap(5).Wrap().Children(func() {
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
													if uikit.RenderToggleChip(c, p, "sshh-term-"+opt.val, opt.label, m.TermType == opt.val) {
														m.TermType = opt.val
													}
												}
											})
										})
										ui.Row(c).Gap(6).Wrap().Children(func() {
											if uikit.RenderToggleChip(c, p, "sshh-fwd-agent", i18n.T("t_ssh_modal_host_forward_agent"), m.ForwardAgent) {
												m.ForwardAgent = !m.ForwardAgent
											}
											if uikit.RenderToggleChip(c, p, "sshh-x11", i18n.T("t_ssh_modal_host_x11_toggle"), m.EnableX11) {
												m.EnableX11 = !m.EnableX11
											}
										})
										// 登录后自动执行宏选择芯片
										ui.Column(c).Gap(4).Children(func() {
											ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
												ui.Text(c, i18n.T("t_ssh_modal_host_auto_macro_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1)
												if a.renderSSHTinyBtn(c, p, "sshh-open-mac", uikit.IconBolt, i18n.T("t_ssh_modal_host_manage_macros"), false) {
													a.openMacroModal()
												}
											})
											ui.Row(c).Gap(5).Wrap().Children(func() {
												if uikit.RenderToggleChip(c, p, "sshh-mac-none", i18n.T("t_ssh_modal_host_auto_macro_none"), m.AutoMacroID == "") {
													m.AutoMacroID = ""
												}
												for _, mac := range a.sshWS.macros {
													mc := mac
													if uikit.RenderToggleChip(c, p, "sshh-mac-"+mc.ID, mc.Name, m.AutoMacroID == mc.ID) {
														m.AutoMacroID = mc.ID
													}
												}
											})
										})
										ui.Column(c).Gap(4).Children(func() {
											uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_env_label"), i18n.T("t_ssh_modal_host_env_hint"))
											a.renderSSHLTRInput(c, p, "sshh-env", &m.EnvVars, "LANG=en_US.UTF-8;EDITOR=vim", i18n.T("t_ssh_modal_host_env_label"), false)
										})
										ui.Row(c).Gap(8).Children(func() {
											ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
												uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_tmux_label"), i18n.T("t_ssh_modal_host_tmux_hint"))
												a.renderSSHLTRInput(c, p, "sshh-tmux", &m.TmuxSession, "main", i18n.T("t_ssh_modal_host_tmux_label"), false)
											})
											ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
												totpHint := i18n.T("t_ssh_modal_host_totp_hint")
												if strings.TrimSpace(m.TOTPSecret) != "" {
													if code, rem, terr := sshcore.GenerateTOTPCode(m.TOTPSecret, time.Now()); terr == nil {
														totpHint = fmt.Sprintf("TOTP: %s (%ds)", code, rem)
													}
												}
												uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_totp_label"), totpHint)
												a.renderSSHLTRInput(c, p, "sshh-totp", &m.TOTPSecret, "JBSWY3DPEHPK3PXP", i18n.T("t_ssh_modal_host_totp_label"), true)
											})
										})
									})
								}
							}

							uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_tags_label"), i18n.T("t_ssh_modal_host_tags_hint"))
							uikit.RenderStyledInput(c, p, "sshh-tags", &m.TagsText, i18n.T("t_ssh_modal_host_tags_placeholder"), i18n.T("t_ssh_modal_host_tags_label"), false)

							uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_notes_label"), i18n.T("t_ssh_modal_host_notes_hint"))
							uikit.RenderStyledInput(c, p, "sshh-notes", &m.Notes, i18n.T("t_ssh_modal_host_notes_placeholder"), i18n.T("t_ssh_modal_host_notes_label"), false)
						})
					})

					// 实时连接测试诊断结果卡片（仅 SSH 协议适用）
					if (m.Protocol == "" || m.Protocol == sshcore.ProtocolSSH) && (m.Testing || m.TestResult != nil) {
						ui.Box(c).Height(1).FillWidth().Background(p.Divider)
						a.renderSSHConnTestResultBanner(c, p, m)
					}

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						if m.Protocol == "" || m.Protocol == sshcore.ProtocolSSH {
							if m.Testing {
								if uikit.RenderPillButton(c, p, "sshh-test-cancel", uikit.IconStop, i18n.T("t_ssh_modal_host_cancel_test"), true) {
									a.cancelHostModalTest()
								}
							} else {
								if uikit.RenderPillButton(c, p, "sshh-test-go", uikit.IconBolt, i18n.T("t_ssh_modal_host_test_btn"), false) {
									a.testHostModalConnectionAsync()
								}
							}
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshh-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							a.cancelHostModalTest()
							m.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "sshh-save", uikit.IconCheck, i18n.T("t_ssh_modal_host_save")) {
							a.cancelHostModalTest()
							a.commitHostModal()
						}
					})
				})
			})
		})
	})
}

func (a *Module) renderSSHHostEnvTierRow(c *ui.Context, p uikit.Palette, m *sshHostModalState) {
	ui.Column(c).Gap(5).Children(func() {
		uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_envtier_label"), i18n.T("t_ssh_modal_host_envtier_hint"))
		ui.Row(c).Gap(5).Wrap().Children(func() {
			for _, opt := range []struct {
				id    string
				label string
			}{
				{"", i18n.T("t_ssh_envtier_none")},
				{"prod", i18n.T("t_ssh_envtier_prod")},
				{"staging", i18n.T("t_ssh_envtier_staging")},
				{"dev", i18n.T("t_ssh_envtier_dev")},
			} {
				if uikit.RenderToggleChip(c, p, "sshh-tier-"+opt.id, opt.label, m.EnvTier == opt.id) {
					m.EnvTier = opt.id
				}
			}
		})
	})
}

func (a *Module) renderSSHHostInheritPreview(c *ui.Context, p uikit.Palette, m *sshHostModalState) {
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
	ui.Column(c).FillWidth().Padding(7, 10).Gap(3).Radius(8).Background(p.AccentSoft).Border(1, p.AccentBorder).Children(func() {
		ui.Text(c, i18n.T("t_ssh_modal_host_inherit_preview_title")).FontSize(p.FS(10.5)).FontWeight(p.FW(700)).TextColor(p.Accent)
		ui.Text(c, strings.Join(parts, "  ·  ")).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text)
	})
}

func (a *Module) renderSSHHostModalSerialFields(c *ui.Context, p uikit.Palette, m *sshHostModalState) {
	ui.Column(c).Gap(8).Children(func() {
		ui.Column(c).Gap(5).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_ssh_modal_serial_port_label")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
				if a.renderSSHTinyBtn(c, p, "sshh-ser-ref", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false) && !a.isDemo() {
					a.sshWS.serialPorts = sshcore.ListSerialPorts()
				}
			})
			if len(a.sshWS.serialPorts) > 0 {
				ui.Row(c).Gap(5).Wrap().Children(func() {
					for _, sp := range a.sshWS.serialPorts {
						sc := sp
						lbl := sc.Name
						if sc.Device != "" && sc.Device != sc.Name {
							lbl = sc.Name + " · " + uikit.TruncateText(sc.Device, 18)
						}
						if uikit.RenderToggleChip(c, p, "sshh-sp-"+sc.Name, lbl, strings.EqualFold(m.SerialPort, sc.Name)) {
							m.SerialPort = sc.Name
						}
					}
				})
			}
			a.renderSSHLTRInput(c, p, "sshh-ser-port", &m.SerialPort, "COM3", i18n.T("t_ssh_modal_serial_port_label"), false)
		})

		ui.Column(c).Gap(5).Children(func() {
			uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_serial_baud_label"), "")
			ui.Row(c).Gap(5).Wrap().Children(func() {
				for _, b := range []string{"9600", "19200", "38400", "57600", "115200", "921600"} {
					if uikit.RenderToggleChip(c, p, "sshh-baud-"+b, b, m.SerialBaudTxt == b) {
						m.SerialBaudTxt = b
					}
				}
			})
			a.renderSSHLTRInput(c, p, "sshh-ser-baud", &m.SerialBaudTxt, "115200", i18n.T("t_ssh_modal_serial_baud_label"), false)
		})

		ui.Row(c).Gap(10).Wrap().Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_serial_databits_label"), "")
				ui.Row(c).Gap(4).Children(func() {
					for _, db := range []int{5, 6, 7, 8} {
						if uikit.RenderToggleChip(c, p, fmt.Sprintf("sshh-db-%d", db), strconv.Itoa(db), m.SerialDataBits == db) {
							m.SerialDataBits = db
						}
					}
				})
			})
			ui.Column(c).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_serial_stopbits_label"), "")
				ui.Row(c).Gap(4).Children(func() {
					for _, sb := range []int{1, 2} {
						if uikit.RenderToggleChip(c, p, fmt.Sprintf("sshh-sb-%d", sb), strconv.Itoa(sb), m.SerialStopBits == sb) {
							m.SerialStopBits = sb
						}
					}
				})
			})
		})

		ui.Row(c).Gap(10).Wrap().Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_serial_parity_label"), "")
				ui.Row(c).Gap(4).Children(func() {
					for _, po := range []struct{ id, lbl string }{{"none", "None"}, {"odd", "Odd"}, {"even", "Even"}} {
						if uikit.RenderToggleChip(c, p, "sshh-par-"+po.id, po.lbl, firstNonEmpty(m.SerialParity, "none") == po.id) {
							m.SerialParity = po.id
						}
					}
				})
			})
			ui.Column(c).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_serial_flow_label"), "")
				ui.Row(c).Gap(4).Children(func() {
					for _, fo := range []struct{ id, lbl string }{{"none", "None"}, {"rtscts", "RTS/CTS"}, {"xonxoff", "XON/XOFF"}} {
						if uikit.RenderToggleChip(c, p, "sshh-flw-"+fo.id, fo.lbl, firstNonEmpty(m.SerialFlow, "none") == fo.id) {
							m.SerialFlow = fo.id
						}
					}
				})
			})
		})

		ui.Row(c).Gap(6).Children(func() {
			if uikit.RenderToggleChip(c, p, "sshh-ser-hex", i18n.T("t_ssh_modal_serial_hex_toggle"), m.SerialHexView) {
				m.SerialHexView = !m.SerialHexView
			}
		})
	})
}

func (a *Module) renderSSHHostModalRDPFields(c *ui.Context, p uikit.Palette, m *sshHostModalState, portColW float32) {
	ui.Column(c).Gap(8).Children(func() {
		ui.Row(c).Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_host_label"), "")
				a.renderSSHLTRInput(c, p, "sshh-host", &m.Host, "192.168.1.100", i18n.T("t_ssh_modal_host_host_a11y"), false)
			})
			ui.Column(c).Width(portColW).Shrink(0).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_port_label"), "")
				a.renderSSHLTRInput(c, p, "sshh-port", &m.PortText, "3389", i18n.T("t_ssh_modal_host_port_a11y"), false)
			})
		})
		ui.Row(c).Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_user_label"), "")
				a.renderSSHLTRInput(c, p, "sshh-rdp-user", &m.User, "Administrator", i18n.T("t_ssh_modal_host_user_label"), false)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_rdp_domain_label"), "")
				a.renderSSHLTRInput(c, p, "sshh-rdp-dom", &m.RDPDomain, "CORP", i18n.T("t_ssh_modal_rdp_domain_label"), false)
			})
		})
		uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_password_label"), i18n.T("t_ssh_modal_host_password_hint"))
		uikit.RenderStyledInput(c, p, "sshh-rdp-pass", &m.Password, i18n.T("t_ssh_modal_host_password_placeholder"), i18n.T("t_ssh_modal_host_password_a11y"), true)

		ui.Column(c).Gap(5).Children(func() {
			uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_rdp_res_label"), "")
			ui.Row(c).Gap(5).Wrap().Children(func() {
				for _, res := range []struct{ w, h string }{{"1280", "720"}, {"1440", "900"}, {"1920", "1080"}, {"2560", "1440"}} {
					lbl := res.w + "x" + res.h
					if uikit.RenderToggleChip(c, p, "sshh-res-"+lbl, lbl, m.RDPWidthTxt == res.w && m.RDPHeightTxt == res.h) {
						m.RDPWidthTxt = res.w
						m.RDPHeightTxt = res.h
					}
				}
			})
			ui.Row(c).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_rdp_width_label"), "")
					a.renderSSHLTRInput(c, p, "sshh-rdp-w", &m.RDPWidthTxt, "1920", i18n.T("t_ssh_modal_rdp_width_label"), false)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_rdp_height_label"), "")
					a.renderSSHLTRInput(c, p, "sshh-rdp-h", &m.RDPHeightTxt, "1080", i18n.T("t_ssh_modal_rdp_height_label"), false)
				})
			})
		})
		ui.Row(c).Gap(6).Wrap().Children(func() {
			if uikit.RenderToggleChip(c, p, "sshh-rdp-full", i18n.T("t_ssh_modal_rdp_fullscreen"), m.RDPFullscreen) {
				m.RDPFullscreen = !m.RDPFullscreen
			}
			if uikit.RenderToggleChip(c, p, "sshh-rdp-clip", i18n.T("t_ssh_modal_rdp_clipboard"), m.RDPClipboard) {
				m.RDPClipboard = !m.RDPClipboard
			}
			if uikit.RenderToggleChip(c, p, "sshh-rdp-drv", i18n.T("t_ssh_modal_rdp_drive"), m.RDPDrive) {
				m.RDPDrive = !m.RDPDrive
			}
			if uikit.RenderToggleChip(c, p, "sshh-rdp-adm", i18n.T("t_ssh_modal_rdp_admin"), m.RDPAdmin) {
				m.RDPAdmin = !m.RDPAdmin
			}
		})
	})
}

func (a *Module) renderSSHHostModalExecFields(c *ui.Context, p uikit.Palette, m *sshHostModalState, proto sshcore.HostProtocol) {
	ui.Column(c).Gap(8).Children(func() {
		// 可选宿主机 SSH 跳板
		ui.Column(c).Gap(5).Children(func() {
			uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_exec_via_label"), "")
			ui.Row(c).Gap(5).Wrap().Children(func() {
				if uikit.RenderToggleChip(c, p, "sshh-exvia-local", i18n.T("t_ssh_modal_exec_via_local"), m.ExecSSHHostID == "") {
					m.ExecSSHHostID = ""
				}
				for _, h := range a.sshWS.hosts {
					if h.ID == m.EditID || h.EffectiveProtocol() != sshcore.ProtocolSSH {
						continue
					}
					hc := h
					if uikit.RenderToggleChip(c, p, "sshh-exvia-"+hc.ID, hc.Name, m.ExecSSHHostID == hc.ID) {
						m.ExecSSHHostID = hc.ID
					}
				}
			})
		})

		if proto == sshcore.ProtocolDocker {
			uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_exec_container_label"), "")
			a.renderSSHLTRInput(c, p, "sshh-ex-ctr", &m.ExecContainer, "vllm-h100", i18n.T("t_ssh_modal_exec_container_label"), false)
		} else {
			ui.Row(c).Gap(8).Children(func() {
				ui.Column(c).Width(a.kvLabelWidth(140, 160)).Shrink(0).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_exec_ns_label"), "")
					a.renderSSHLTRInput(c, p, "sshh-ex-ns", &m.ExecNamespace, "default", i18n.T("t_ssh_modal_exec_ns_label"), false)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_exec_pod_label"), "")
					a.renderSSHLTRInput(c, p, "sshh-ex-pod", &m.ExecPod, "api-server-0", i18n.T("t_ssh_modal_exec_pod_label"), false)
				})
			})
			ui.Row(c).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_exec_container_opt_label"), "")
					a.renderSSHLTRInput(c, p, "sshh-ex-kctr", &m.ExecContainer, "app", i18n.T("t_ssh_modal_exec_container_opt_label"), false)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_exec_kubectx_label"), "")
					a.renderSSHLTRInput(c, p, "sshh-ex-kctx", &m.ExecKubeCtx, "prod-cluster", i18n.T("t_ssh_modal_exec_kubectx_label"), false)
				})
			})
		}

		ui.Column(c).Gap(5).Children(func() {
			uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_exec_shell_label"), "")
			ui.Row(c).Gap(5).Wrap().Children(func() {
				for _, sh := range []string{"/bin/bash", "/bin/sh", "ash"} {
					if uikit.RenderToggleChip(c, p, "sshh-exsh-"+sh, sh, m.ExecShell == sh) {
						m.ExecShell = sh
					}
				}
			})
			a.renderSSHLTRInput(c, p, "sshh-ex-shell", &m.ExecShell, "/bin/sh", i18n.T("t_ssh_modal_exec_shell_label"), false)
		})
	})
}

func (a *Module) renderSSHFolderModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.folderModal
	panelW := a.sshModalWidth(c, 480, 520)
	portColW := a.kvLabelWidth(96, 112)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-fld-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(32).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshf-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_modal_folder_title")
				if m.EditID != "" {
					title = i18n.T("t_ssh_modal_folder_title_edit")
				}
				panel := ui.Column(c.Key("sshf-panel")).Width(panelW).MaxHeight(660).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconFolder).Size(15, 15).TextColor(folderAccentColor(p, m.Color)).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "sshf-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							if m.ErrMsg != "" {
								ui.Text(c, m.ErrMsg).FontSize(p.FS(12)).TextColor(p.Danger)
							}
							uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_folder_name_label"), i18n.T("t_ssh_modal_folder_name_hint"))
							uikit.RenderStyledInput(c, p, "sshf-name", &m.Name, i18n.T("t_ssh_modal_folder_name_placeholder"), i18n.T("t_ssh_modal_folder_name_label"), false)

							// 父目录选择器（排除自身及后代防环，并展示完整面包屑）
							if len(a.sshWS.folders) > 0 {
								exclude := sshcore.FolderDescendantSet(m.EditID, a.sshWS.folders)
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_folder_parent_label"), "")
								ui.Row(c).Gap(5).Wrap().Children(func() {
									if uikit.RenderToggleChip(c, p, "sshf-p-root", i18n.T("t_ssh_modal_folder_parent_root"), m.ParentID == "") {
										m.ParentID = ""
									}
									for _, fld := range a.orderedSSHFoldersForSelect(exclude) {
										fc := fld
										crumb := sshcore.BuildFolderBreadcrumb(fc.ID, a.sshWS.folders)
										if crumb == "" {
											crumb = fc.Name
										}
										if uikit.RenderToggleChip(c, p, "sshf-p-"+fc.ID, crumb, m.ParentID == fc.ID) {
											m.ParentID = fc.ID
										}
									}
								})
							}

							// 分组颜色芯片
							ui.Column(c).Gap(5).Children(func() {
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_folder_color_label"), "")
								ui.Row(c).Gap(5).Wrap().Children(func() {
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
										active := m.Color == co.id
										btn := ui.ButtonBase(c.Key("sshf-col-"+co.id)).MinHeight(25).Padding(3, 8).Radius(p.ChipRadius).
											AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(co.label).Shrink(0)
										if active {
											btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
										} else if btn.Hovered() {
											btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
										} else {
											btn.Background(p.Card).Border(1, p.Border)
										}
										fg := p.TextSecondary
										if active {
											fg = p.Accent
										}
										btn.Children(func() {
											if co.id != "" {
												ui.Box(c).Size(7, 7).Radius(99).Background(folderAccentColor(p, co.id)).Shrink(0)
											}
											ui.Text(c, co.label).FontSize(p.FS(11)).FontWeight(p.FW(500)).TextColor(fg).SingleLine()
										})
										if btn.Clicked() {
											m.Color = co.id
										}
									}
								})
							})

							// 可折叠：文件夹级默认配置继承区
							ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
								if uikit.RenderToggleChip(c, p, "sshf-inh-tog", i18n.T("t_ssh_modal_folder_inherit_toggle"), m.ShowInherit) {
									m.ShowInherit = !m.ShowInherit
								}
								ui.Text(c, i18n.T("t_ssh_modal_folder_inherit_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
							})

							if m.ShowInherit {
								ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
									// 默认环境等级
									ui.Column(c).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_folder_def_envtier"), "")
										ui.Row(c).Gap(5).Wrap().Children(func() {
											for _, opt := range []struct{ id, label string }{
												{"", i18n.T("t_ssh_modal_folder_def_none")},
												{"prod", i18n.T("t_ssh_envtier_prod")},
												{"staging", i18n.T("t_ssh_envtier_staging")},
												{"dev", i18n.T("t_ssh_envtier_dev")},
											} {
												if uikit.RenderToggleChip(c, p, "sshf-tier-"+opt.id, opt.label, m.DefaultEnvTier == opt.id) {
													m.DefaultEnvTier = opt.id
												}
											}
										})
									})

									// 默认用户名
									ui.Column(c).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_folder_def_user"), "")
										a.renderSSHLTRInput(c, p, "sshf-def-user", &m.DefaultUser, "deploy", i18n.T("t_ssh_modal_folder_def_user"), false)
									})

									// 默认跳板机
									if len(a.sshWS.hosts) > 0 {
										ui.Column(c).Gap(4).Children(func() {
											uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_folder_def_jump"), "")
											ui.Row(c).Gap(5).Wrap().Children(func() {
												if uikit.RenderToggleChip(c, p, "sshf-jmp-none", i18n.T("t_ssh_modal_folder_def_none"), m.DefaultJumpHostID == "") {
													m.DefaultJumpHostID = ""
												}
												for _, h := range a.sshWS.hosts {
													if h.EffectiveProtocol() != sshcore.ProtocolSSH {
														continue
													}
													hc := h
													if uikit.RenderToggleChip(c, p, "sshf-jmp-"+hc.ID, hc.Name, m.DefaultJumpHostID == hc.ID) {
														m.DefaultJumpHostID = hc.ID
													}
												}
											})
										})
									}

									// 默认托管密钥
									if len(a.sshWS.keys) > 0 {
										ui.Column(c).Gap(4).Children(func() {
											uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_folder_def_key"), "")
											ui.Row(c).Gap(5).Wrap().Children(func() {
												if uikit.RenderToggleChip(c, p, "sshf-vk-none", i18n.T("t_ssh_modal_folder_def_none"), m.DefaultKeyID == "") {
													m.DefaultKeyID = ""
												}
												for _, k := range a.sshWS.keys {
													kc := k
													if uikit.RenderToggleChip(c, p, "sshf-vk-"+kc.ID, kc.Name, m.DefaultKeyID == kc.ID) {
														m.DefaultKeyID = kc.ID
													}
												}
											})
										})
									}

									// 默认前置代理
									ui.Column(c).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_folder_def_proxy"), "")
										ui.Row(c).Gap(5).Wrap().Children(func() {
											for _, pt := range []struct {
												id    sshcore.ProxyType
												label string
											}{
												{sshcore.ProxyNone, i18n.T("t_ssh_modal_host_proxy_none")},
												{sshcore.ProxySOCKS5, "SOCKS5"},
												{sshcore.ProxyHTTP, "HTTP CONNECT"},
												{sshcore.ProxyCommand, "ProxyCommand"},
											} {
												if uikit.RenderToggleChip(c, p, "sshf-px-"+string(pt.id), pt.label, firstNonEmpty(string(m.DefaultProxyType), string(sshcore.ProxyNone)) == string(pt.id)) {
													m.DefaultProxyType = pt.id
												}
											}
										})
									})
									if m.DefaultProxyType == sshcore.ProxySOCKS5 || m.DefaultProxyType == sshcore.ProxyHTTP {
										ui.Row(c).Gap(8).Children(func() {
											ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
												uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proxy_host"), "")
												a.renderSSHLTRInput(c, p, "sshf-pxh", &m.DefaultProxyHost, "127.0.0.1", i18n.T("t_ssh_modal_host_proxy_host"), false)
											})
											ui.Column(c).Width(portColW).Shrink(0).Gap(4).Children(func() {
												uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proxy_port"), "")
												a.renderSSHLTRInput(c, p, "sshf-pxp", &m.DefaultProxyPortTxt, "1080", i18n.T("t_ssh_modal_host_proxy_port"), false)
											})
										})
										ui.Row(c).Gap(8).Children(func() {
											ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
												uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proxy_user"), "")
												a.renderSSHLTRInput(c, p, "sshf-pxu", &m.DefaultProxyUser, "", i18n.T("t_ssh_modal_host_proxy_user"), false)
											})
											ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
												uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proxy_pass"), "")
												a.renderSSHLTRInput(c, p, "sshf-pxpw", &m.DefaultProxyPass, "", i18n.T("t_ssh_modal_host_proxy_pass"), true)
											})
										})
									} else if m.DefaultProxyType == sshcore.ProxyCommand {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_proxy_cmd_label"), "")
										a.renderSSHLTRInput(c, p, "sshf-pxcmd", &m.DefaultProxyCommand, "cloudflared access ssh --hostname %h", "ProxyCommand", false)
									}
								})
							}
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshf-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "sshf-save", uikit.IconCheck, i18n.T("t_ssh_modal_folder_submit")) {
							a.commitFolderModal()
						}
					})
				})
			})
		})
	})
}

func (a *Module) renderSSHTunnelModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.tunnelModal
	panelW := a.sshModalWidth(c, 500, 540)
	portColW := a.kvLabelWidth(100, 118)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-tun-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(32).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("ssht-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("ssht-panel")).Width(panelW).MaxHeight(640).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_ssh_modal_tunnel_title")).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("t_ssh_modal_tunnel_heading")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "ssht-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							if m.ErrMsg != "" {
								ui.Text(c, m.ErrMsg).FontSize(p.FS(12)).TextColor(p.Danger)
							}

							// 快捷隧道预设芯片（一键填充模式/端口/名称）
							ui.Column(c).Gap(5).Children(func() {
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_tunnel_presets_label"), "")
								ui.Row(c).Gap(5).Wrap().Children(func() {
									for _, pr := range sshcore.BuiltinTunnelPresets() {
										pc := pr
										if uikit.RenderToggleChip(c, p, "ssht-pre-"+pc.ID, pc.Name, m.Name == pc.Name && m.Mode == pc.Mode) {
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
										}
									}
								})
							})

							uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_tunnel_name_label"), "")
							uikit.RenderStyledInput(c, p, "ssht-name", &m.Name, i18n.T("t_ssh_modal_tunnel_name_placeholder"), i18n.T("t_ssh_modal_tunnel_name_a11y"), false)

							uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_tunnel_host_label"), "")
							ui.Row(c).Gap(5).Wrap().Children(func() {
								for _, h := range a.sshWS.hosts {
									hc := h
									if uikit.RenderToggleChip(c, p, "ssht-h-"+hc.ID, hc.Name, m.HostID == hc.ID) {
										m.HostID = hc.ID
									}
								}
							})

							uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_tunnel_mode_label"), "")
							ui.Row(c).Gap(5).Wrap().Children(func() {
								for _, opt := range []struct {
									id    sshcore.TunnelMode
									label string
								}{
									{sshcore.TunnelLocal, i18n.T("t_ssh_modal_tunnel_mode_local")},
									{sshcore.TunnelRemote, i18n.T("t_ssh_modal_tunnel_mode_remote")},
									{sshcore.TunnelDynamic, i18n.T("t_ssh_modal_tunnel_mode_dynamic")},
								} {
									if uikit.RenderToggleChip(c, p, "ssht-m-"+string(opt.id), opt.label, m.Mode == opt.id) {
										m.Mode = opt.id
									}
								}
							})

							ui.Row(c).Gap(8).Children(func() {
								ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_tunnel_bind_label"), "")
									a.renderSSHLTRInput(c, p, "ssht-bh", &m.BindHost, "127.0.0.1", i18n.T("t_ssh_modal_tunnel_bind_a11y"), false)
								})
								ui.Column(c).Width(portColW).Shrink(0).Gap(4).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_tunnel_listen_port"), "")
									a.renderSSHLTRInput(c, p, "ssht-lp", &m.ListenPortTxt, "8000", i18n.T("t_ssh_modal_tunnel_listen_port"), false)
								})
							})

							// 本地端口冲突探测与一键替换空闲端口（Local / Dynamic）
							if m.Mode != sshcore.TunnelRemote {
								if lp, perr := strconv.Atoi(strings.TrimSpace(m.ListenPortTxt)); perr == nil && lp > 0 && lp <= 65535 {
									avail, suggested := cachedCheckTunnelLocalPort(m.BindHost, lp)
									if avail {
										ui.Row(c).Padding(5, 9).Gap(6).Radius(7).Background(p.SuccessSoft).AlignItems(ui.Center).Children(func() {
											ui.Icon(c, uikit.IconCheck).Size(12, 12).TextColor(p.Success).Shrink(0)
											ui.Text(c, i18n.T("t_ssh_modal_tunnel_port_free")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Success)
										})
									} else {
										ui.Row(c).Padding(6, 9).Gap(7).Radius(7).Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.45)).AlignItems(ui.Center).Wrap().Children(func() {
											ui.Icon(c, uikit.IconAlert).Size(12.5, 12.5).TextColor(p.Warning).Shrink(0)
											ui.Text(c, i18n.Tf("t_ssh_modal_tunnel_port_in_use", i18n.Args{"port": lp})).
												FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Warning).Grow(1)
											if suggested > 0 {
												if a.renderSSHTinyBtn(c, p, "ssht-use-free", uikit.IconBolt, i18n.Tf("t_ssh_modal_tunnel_port_use_free", i18n.Args{"port": suggested}), true) {
													m.ListenPortTxt = strconv.Itoa(suggested)
												}
											}
										})
									}
								}
							}

							if m.Mode != sshcore.TunnelDynamic {
								ui.Row(c).Gap(8).Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_tunnel_target_host"), "")
										a.renderSSHLTRInput(c, p, "ssht-th", &m.TargetHost, "127.0.0.1", i18n.T("t_ssh_modal_tunnel_target_host"), false)
									})
									ui.Column(c).Width(portColW).Shrink(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_tunnel_target_port"), "")
										a.renderSSHLTRInput(c, p, "ssht-tp", &m.TargetPortTxt, "8000", i18n.T("t_ssh_modal_tunnel_target_port"), false)
									})
								})
							}

							if uikit.RenderToggleChip(c, p, "ssht-auto", i18n.T("t_ssh_modal_tunnel_auto_start"), m.AutoStart) {
								m.AutoStart = !m.AutoStart
							}
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "ssht-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "ssht-save", uikit.IconCheck, i18n.T("t_ssh_modal_tunnel_submit")) {
							a.commitTunnelModal()
						}
					})
				})
			})
		})
	})
}

func (a *Module) renderSSHSnippetModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.snippetModal
	panelW := a.sshModalWidth(c, 440, 476)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-snip-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(32).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshs-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("sshs-panel")).Width(panelW).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_ssh_modal_snippet_title")).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("t_ssh_modal_snippet_heading")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "sshs-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						if m.ErrMsg != "" {
							ui.Text(c, m.ErrMsg).FontSize(p.FS(12)).TextColor(p.Danger)
						}
						uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_snippet_name_label"), "")
						uikit.RenderStyledInput(c, p, "sshs-name", &m.Name, i18n.T("t_ssh_modal_snippet_name_placeholder"), i18n.T("t_ssh_modal_snippet_name_label"), false)
						uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_snippet_cmd_label"), "")
						a.renderSSHLTRInput(c, p, "sshs-cmd", &m.Command, "nvidia-smi -l 2", i18n.T("t_ssh_modal_snippet_cmd_label"), false)
						if uikit.RenderToggleChip(c, p, "sshs-ent", i18n.T("t_ssh_modal_snippet_auto_enter"), m.AutoEnter) {
							m.AutoEnter = !m.AutoEnter
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshs-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "sshs-save", uikit.IconCheck, i18n.T("t_ssh_modal_snippet_submit")) {
							a.commitSnippetModal()
						}
					})
				})
			})
		})
	})
}

func (a *Module) renderSSHConnTestResultBanner(c *ui.Context, p uikit.Palette, m *sshHostModalState) {
	if m.Testing {
		ui.Row(c).Padding(10, 16).Gap(8).Background(p.AccentSoft).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c).Size(7, 7).Radius(99).Background(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_ssh_test_testing_banner")).
				FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Accent).Grow(1).SingleLine()
		})
		return
	}

	r := m.TestResult
	if r == nil {
		return
	}

	if r.OK {
		ui.Column(c).Selectable().Padding(10, 16).Gap(5).Background(p.SuccessSoft).Shrink(0).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Icon(c, uikit.IconCheck).Size(14, 14).TextColor(p.Success).Shrink(0)
				ui.Text(c, i18n.Tf("t_ssh_test_pass_banner", i18n.Args{"ms": r.TotalMs})).FontSize(p.FS(12)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Success)
				uikit.RenderBadge(c, p, p.Card, p.TextSecondary, fmt.Sprintf("TCP %dms", r.TCPMs))
				uikit.RenderBadge(c, p, p.Card, p.TextSecondary, fmt.Sprintf("SSH %dms", r.SSHMs))
				if r.SFTPOK {
					uikit.RenderBadge(c, p, p.Card, p.Success, i18n.Tf("t_ssh_test_sftp_ready_ms", i18n.Args{"ms": r.SFTPMs}))
				} else if r.SFTPError != "" {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_ssh_test_sftp_unavailable"))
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
				ui.Text(c, meta).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
			}
			if r.HostFingerprint != "" {
				keyTag := i18n.T("t_ssh_test_fp_first_seen")
				if r.HostKeyStatus == "matched" {
					keyTag = i18n.T("t_ssh_test_fp_matched")
				}
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, fmt.Sprintf("%s · %s (%s)", r.HostKeyType, r.HostFingerprint, keyTag)).
						FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
					uikit.RenderCopyIconButton(c, p, "sshh-fp-cp", i18n.T("t_ssh_test_fp_label"), r.HostFingerprint, a.copyTextToClipboard)
				})
			}
		})
		return
	}

	ui.Column(c).Selectable().Padding(10, 16).Gap(5).Background(p.DangerSoft).Shrink(0).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Danger).Shrink(0)
			ui.Text(c, i18n.Tf("t_ssh_test_fail_banner", i18n.Args{"stage": connTestStageLabel(r.Stage)})).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Danger).Grow(1).SingleLine()
			if r.TotalMs > 0 {
				ui.Textf(c, "%dms", r.TotalMs).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Danger).SingleLine()
			}
		})
		if r.Error != "" {
			ui.Text(c, r.Error).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text)
		}
		if r.Hint != "" {
			ui.Text(c, i18n.Tf("t_ssh_test_hint_prefix", i18n.Args{"hint": r.Hint})).FontSize(p.FS(11)).TextColor(p.TextSecondary)
		}
		if r.HostKeyStatus == "mismatch" {
			ui.Row(c).Gap(6).Children(func() {
				if uikit.RenderDangerAction(c, p, "sshh-reset-fp", uikit.IconRefresh, i18n.T("t_ssh_test_reset_fp_btn")) {
					a.resetModalHostKnownKeyAndRetest()
				}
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
func (a *Module) renderSSHSettingsModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	panelW := a.sshModalWidth(c, 600, 648)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-settings-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(32).Children(func() {
			if ws == nil || !ws.settingsModalOpen {
				return
			}
			back := ui.Box(c.Key("sshcfg-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				ws.settingsModalOpen = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_settings_title")
				panel := ui.Column(c.Key("sshcfg-panel")).Width(panelW).MaxHeight(740).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconSettings).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
							ui.Text(c, i18n.T("t_ssh_settings_subtitle")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
						})
						if uikit.RenderIconButton(c, p, "sshcfg-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							ws.settingsModalOpen = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					cfg := &a.sshCfg
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(10, 14).Gap(8).Children(func() {
							// 分区 1：终端外观与渲染
							ui.Column(c).FillWidth().Padding(9, 12).Gap(7).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
								ui.Text(c, i18n.T("t_ssh_settings_sec_terminal")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)

								// 字号步进器
								ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_font_size")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1)
									if a.renderSSHTinyBtn(c, p, "sshcfg-fs-dec", nil, "A-", false) && cfg.FontSize > 10 {
										cfg.FontSize--
										a.applySSHSettingsToTabs()
									}
									ui.Textf(c, "%.0f px", cfg.FontSize).FontSize(p.FS(12)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Text).SingleLine()
									if a.renderSSHTinyBtn(c, p, "sshcfg-fs-inc", nil, "A+", false) && cfg.FontSize < 24 {
										cfg.FontSize++
										a.applySSHSettingsToTabs()
									}
								})

								// 配色方案
								ui.Column(c).Gap(5).Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_theme_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
									ui.Row(c).Gap(5).Wrap().Children(func() {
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
											if uikit.RenderToggleChip(c, p, "sshcfg-th-"+th.id, th.label, cfg.ThemePreset == th.id) {
												cfg.ThemePreset = th.id
												a.applySSHSettingsToTabs()
											}
										}
									})
								})

								// 光标样式与闪烁
								ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_cursor_style")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
									for _, cur := range []struct {
										id    string
										label string
									}{
										{"block", i18n.T("t_ssh_settings_cursor_block")},
										{"underline", i18n.T("t_ssh_settings_cursor_underline")},
										{"bar", i18n.T("t_ssh_settings_cursor_bar")},
									} {
										if uikit.RenderToggleChip(c, p, "sshcfg-cur-"+cur.id, cur.label, cfg.CursorStyle == cur.id) {
											cfg.CursorStyle = cur.id
											a.applySSHSettingsToTabs()
										}
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-blink", i18n.T("t_ssh_settings_cursor_blink"), cfg.CursorBlink) {
										cfg.CursorBlink = !cfg.CursorBlink
										a.applySSHSettingsToTabs()
									}
								})

								// 历史回滚行数、日志关键词自动高亮与行级时间戳
								ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_scrollback")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
									for _, sb := range []struct {
										lines int
										label string
									}{
										{2000, "2,000"},
										{10000, "10,000"},
										{50000, "50,000"},
									} {
										if uikit.RenderToggleChip(c, p, fmt.Sprintf("sshcfg-sb-%d", sb.lines), sb.label, cfg.ScrollbackLines == sb.lines) {
											cfg.ScrollbackLines = sb.lines
											a.applySSHSettingsToTabs()
										}
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-loghl", i18n.T("t_ssh_settings_log_highlight"), cfg.LogHighlightEnabled) {
										cfg.LogHighlightEnabled = !cfg.LogHighlightEnabled
										a.applySSHSettingsToTabs()
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-ts", i18n.T("t_ssh_settings_line_timestamps"), cfg.ShowLineTimestamps) {
										cfg.ShowLineTimestamps = !cfg.ShowLineTimestamps
										a.applySSHSettingsToTabs()
									}
								})

								// 高亮规则集切换 + 自定义高亮规则按钮
								ui.Column(c).Gap(5).Children(func() {
									ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
										ui.Text(c, i18n.T("t_ssh_settings_hl_profile_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1)
										if a.renderSSHTinyBtn(c, p, "sshcfg-hl-custom", uikit.IconPalette, i18n.T("t_ssh_settings_hl_custom_btn"), false) {
											a.openHighlightRulesModal()
										}
									})
									ui.Row(c).Gap(5).Wrap().Children(func() {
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
											if uikit.RenderToggleChip(c, p, "sshcfg-hlp-"+hp.id, hp.label, curHL == hp.id) {
												cfg.HighlightProfile = hp.id
												a.applySSHSettingsToTabs()
											}
										}
									})
								})
							})

							// 分区 2：复制粘贴与键盘行为
							ui.Column(c).FillWidth().Padding(9, 12).Gap(6).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
								ui.Text(c, i18n.T("t_ssh_settings_sec_interaction")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
								ui.Row(c).Gap(6).Wrap().Children(func() {
									if uikit.RenderToggleChip(c, p, "sshcfg-cos", i18n.T("t_ssh_settings_copy_on_select"), cfg.CopyOnSelect) {
										cfg.CopyOnSelect = !cfg.CopyOnSelect
										a.applySSHSettingsToTabs()
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-rcp", i18n.T("t_ssh_settings_right_click_paste"), cfg.RightClickPaste) {
										cfg.RightClickPaste = !cfg.RightClickPaste
										a.applySSHSettingsToTabs()
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-mcp", i18n.T("t_ssh_settings_middle_click_paste"), cfg.MiddleClickPaste) {
										cfg.MiddleClickPaste = !cfg.MiddleClickPaste
										a.applySSHSettingsToTabs()
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-mlp", i18n.T("t_ssh_settings_multiline_paste"), cfg.ConfirmMultilinePaste) {
										cfg.ConfirmMultilinePaste = !cfg.ConfirmMultilinePaste
										a.applySSHSettingsToTabs()
									}
								})
								ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_backspace_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
									if uikit.RenderToggleChip(c, p, "sshcfg-bs-del", i18n.T("t_ssh_settings_backspace_del"), cfg.BackspaceMode != "ctrl_h") {
										cfg.BackspaceMode = "del"
										a.applySSHSettingsToTabs()
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-bs-h", i18n.T("t_ssh_settings_backspace_ctrlh"), cfg.BackspaceMode == "ctrl_h") {
										cfg.BackspaceMode = "ctrl_h"
										a.applySSHSettingsToTabs()
									}
								})
								// 双击选词分词符
								ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_word_sep_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
									prevSep := cfg.WordSeparators
									ui.Box(c).Grow(1).MinWidth(0).Children(func() {
										a.renderSSHLTRInput(c, p, "sshcfg-wsep", &cfg.WordSeparators, ` "'()[]{}<>,;=`, i18n.T("t_ssh_settings_word_sep_label"), false)
									})
									if cfg.WordSeparators != prevSep {
										a.applySSHSettingsToTabs()
									}
									if a.renderSSHTinyBtn(c, p, "sshcfg-wsep-rst", nil, i18n.T("t_ssh_settings_word_sep_reset"), false) {
										cfg.WordSeparators = appcfg.DefaultSSHConfig().WordSeparators
										a.applySSHSettingsToTabs()
									}
								})
							})

							// 分区 3：连接、SFTP、会话树与安全默认项
							ui.Column(c).FillWidth().Padding(9, 12).Gap(7).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
								ui.Text(c, i18n.T("t_ssh_settings_sec_connection")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)

								ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_term_type")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
									for _, tt := range []string{"xterm-256color", "xterm", "screen-256color", "vt100"} {
										if uikit.RenderToggleChip(c, p, "sshcfg-term-"+tt, tt, cfg.TermType == tt) {
											cfg.TermType = tt
											a.applySSHSettingsToTabs()
										}
									}
								})

								ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_timeout")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
									for _, sec := range []int{5, 10, 15, 30, 60} {
										if uikit.RenderToggleChip(c, p, fmt.Sprintf("sshcfg-to-%d", sec), fmt.Sprintf("%ds", sec), cfg.ConnectTimeoutSec == sec) {
											cfg.ConnectTimeoutSec = sec
											a.applySSHSettingsToTabs()
										}
									}
								})

								ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_keepalive")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
									for _, sec := range []int{0, 15, 30, 60} {
										lbl := fmt.Sprintf("%ds", sec)
										if sec == 0 {
											lbl = i18n.T("t_ssh_settings_keepalive_off")
										}
										if uikit.RenderToggleChip(c, p, fmt.Sprintf("sshcfg-ka-%d", sec), lbl, cfg.KeepAliveSec == sec) {
											cfg.KeepAliveSec = sec
											a.applySSHSettingsToTabs()
										}
									}
								})

								ui.Row(c).Gap(6).Wrap().Children(func() {
									if uikit.RenderToggleChip(c, p, "sshcfg-reconn", i18n.T("t_ssh_settings_auto_reconnect"), cfg.AutoReconnect) {
										cfg.AutoReconnect = !cfg.AutoReconnect
										a.applySSHSettingsToTabs()
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-hk-confirm", i18n.T("t_ssh_settings_confirm_hostkey"), cfg.ConfirmUnknownHostKey) {
										cfg.ConfirmUnknownHostKey = !cfg.ConfirmUnknownHostKey
										a.applySSHSettingsToTabs()
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-autorec", i18n.T("t_ssh_settings_auto_record_log"), cfg.AutoRecordLog) {
										cfg.AutoRecordLog = !cfg.AutoRecordLog
										a.applySSHSettingsToTabs()
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-fts", i18n.T("t_ssh_settings_index_logs_fts"), cfg.IndexLogsToFTS) {
										cfg.IndexLogsToFTS = !cfg.IndexLogsToFTS
										a.applySSHSettingsToTabs()
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-watch-cfg", i18n.T("t_ssh_settings_watch_ssh_config"), cfg.WatchLocalSSHConfig) {
										cfg.WatchLocalSSHConfig = !cfg.WatchLocalSSHConfig
										a.applySSHSettingsToTabs()
										if cfg.WatchLocalSSHConfig {
											a.refreshLocalSSHConfigAsync()
										}
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-auto-sftp", i18n.T("t_ssh_settings_auto_follow_sftp"), cfg.AutoFollowSFTP) {
										cfg.AutoFollowSFTP = !cfg.AutoFollowSFTP
										a.applySSHSettingsToTabs()
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-auto-ag", i18n.T("t_ssh_settings_auto_sync_agents"), cfg.AutoSyncRemoteAgents) {
										cfg.AutoSyncRemoteAgents = !cfg.AutoSyncRemoteAgents
										a.applySSHSettingsToTabs()
									}
								})

								// SFTP 传输冲突策略 / 断点续传 / 小文件打包快传
								ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_sftp_conflict_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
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
										if uikit.RenderToggleChip(c, p, "sshcfg-sc-"+opt.id, opt.label, curPol == opt.id) {
											cfg.SFTPConflictPolicy = opt.id
											a.applySSHSettingsToTabs()
										}
									}
								})
								ui.Row(c).Gap(6).Wrap().Children(func() {
									if uikit.RenderToggleChip(c, p, "sshcfg-sftp-res", i18n.T("t_ssh_settings_sftp_resume"), cfg.SFTPResumeEnabled) {
										cfg.SFTPResumeEnabled = !cfg.SFTPResumeEnabled
										a.applySSHSettingsToTabs()
									}
									if uikit.RenderToggleChip(c, p, "sshcfg-sftp-pack", i18n.T("t_ssh_settings_sftp_pack"), cfg.SFTPPackSmallFiles) {
										cfg.SFTPPackSmallFiles = !cfg.SFTPPackSmallFiles
										a.applySSHSettingsToTabs()
									}
								})

								ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_danger_guard")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
									for _, opt := range []struct {
										id    string
										label string
									}{
										{"prod_and_broadcast", i18n.T("t_ssh_settings_danger_prod")},
										{"all", i18n.T("t_ssh_settings_danger_all")},
										{"off", i18n.T("t_ssh_settings_keepalive_off")},
									} {
										if uikit.RenderToggleChip(c, p, "sshcfg-dg-"+opt.id, opt.label, cfg.DangerGuardMode == opt.id) {
											cfg.DangerGuardMode = opt.id
											a.applySSHSettingsToTabs()
										}
									}
								})

								// 主密码锁屏管理
								ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_vault_lock_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
									vEnabled := ws.vaultLock != nil && ws.vaultLock.IsEnabled()
									vLocked := ws.vaultLock != nil && ws.vaultLock.IsLocked()
									if vLocked {
										uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_ssh_vault_btn_locked"))
									} else if vEnabled {
										uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_ssh_settings_vault_lock_on"))
									} else {
										uikit.RenderBadge(c, p, p.Card, p.TextMuted, i18n.T("t_ssh_settings_vault_lock_off"))
									}
									ui.Spacer(c)
									if vLocked {
										if a.renderSSHTinyBtn(c, p, "sshcfg-v-unlock", iconSSHUnlock, i18n.T("t_ssh_settings_vault_unlock_now"), true) {
											a.openVaultUnlockModal()
										}
									} else if vEnabled {
										if a.renderSSHTinyBtn(c, p, "sshcfg-v-lock", iconSSHLock, i18n.T("t_ssh_settings_vault_lock_now"), false) {
											a.lockVaultNow()
										}
									}
									if a.renderSSHTinyBtn(c, p, "sshcfg-v-mgr", uikit.IconShield, i18n.T("t_ssh_settings_vault_lock_manage"), false) {
										a.openVaultSetupModal()
									}
								})
							})

							// 分区 4：底部 MobaXterm 风格动态监控栏
							ui.Column(c).FillWidth().Padding(9, 12).Gap(6).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
								ui.Text(c, i18n.T("t_ssh_settings_sec_monitor")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
								ui.Row(c).Gap(6).Wrap().Children(func() {
									if uikit.RenderToggleChip(c, p, "sshcfg-mon-en", i18n.T("t_ssh_settings_monitor_enabled"), cfg.BottomMonitorEnabled) {
										cfg.BottomMonitorEnabled = !cfg.BottomMonitorEnabled
										a.applySSHSettingsToTabs()
									}
								})
								ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_ssh_settings_monitor_interval")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
									for _, sec := range []int{2, 3, 5} {
										if uikit.RenderToggleChip(c, p, fmt.Sprintf("sshcfg-mon-iv-%d", sec), fmt.Sprintf("%ds", sec), cfg.MonitorIntervalSec == sec) {
											cfg.MonitorIntervalSec = sec
											a.applySSHSettingsToTabs()
										}
									}
								})
							})
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						if uikit.RenderPillButton(c, p, "sshcfg-reset", uikit.IconRefresh, i18n.T("t_ssh_settings_reset_defaults"), false) {
							a.resetSSHSettingsDefaults()
						}
						ui.Spacer(c)
						if uikit.RenderPrimaryAction(c, p, "sshcfg-done", uikit.IconCheck, i18n.T("t_ssh_settings_done")) {
							ws.settingsModalOpen = false
						}
					})
				})
			})
		})
	})
}
