package ui

import (
	"context"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	sftpdrv "agent_deck/internal/drivers/sftp"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// mountRemoteSSHModalState hosts the "Mount Remote SSH Folder" modal dialog.
type mountRemoteSSHModalState struct {
	Open           bool
	Hosts          []sshcore.HostProfile
	SelectedHostID string
	RemotePath     string
	Alias          string
	ErrMsg         string
	Busy           bool
	PathInput      *ui.TextInputElement
	AliasInput     *ui.TextInputElement
}

func (m *Module) sshWorkspacePort() sshcore.WorkspacePort {
	if m.host == nil {
		return nil
	}
	p, _ := host.UseService[sshcore.WorkspacePort](m.host)
	return p
}

func (m *Module) remoteFilePort() sshcore.RemoteFilePort {
	if m.host == nil {
		return nil
	}
	p, _ := host.UseService[sshcore.RemoteFilePort](m.host)
	return p
}

func (m *Module) ensureSFTPManager() *sftpdrv.Manager {
	m.codeWS.sftpMu.Lock()
	defer m.codeWS.sftpMu.Unlock()
	if m.codeWS.SFTP == nil {
		m.codeWS.SFTP = sftpdrv.NewManager()
	}
	return m.codeWS.SFTP
}

func (m *Module) closeSFTPManager() {
	m.codeWS.sftpMu.Lock()
	mgr := m.codeWS.SFTP
	m.codeWS.SFTP = nil
	m.codeWS.sftpMu.Unlock()
	if mgr != nil {
		mgr.CloseAll()
	}
}

// acquireSSHLease 返回可用 SSH 租约以及对应的释放回调。
// 若复用了已活跃租约（GetActiveLease，不增引用计数），release 为空操作；
// 若通过 Pool.Acquire 新建/递增了引用计数，调用方必须 defer release() 避免连接池引用泄漏。
func (m *Module) acquireSSHLease(ctx context.Context, hostID string) (*sshcore.Lease, func(), error) {
	noop := func() {}
	sp := m.sshWorkspacePort()
	if sp == nil || sp.Pool() == nil {
		return nil, noop, fmt.Errorf("%s", i18n.T("t_codews_ssh_service_unavailable"))
	}
	if lease, ok := sp.Pool().GetActiveLease(hostID); ok && lease != nil && !lease.IsClosed() {
		return lease, noop, nil
	}
	if sp.Store() == nil {
		return nil, noop, fmt.Errorf("%s", i18n.T("t_codews_ssh_host_not_found"))
	}
	prof, ok, err := sp.Store().GetHostWithSecrets(hostID)
	if err != nil {
		return nil, noop, err
	}
	if !ok {
		return nil, noop, fmt.Errorf("%s", i18n.T("t_codews_ssh_host_not_found"))
	}
	lease, err := sp.Pool().Acquire(ctx, prof)
	if err != nil {
		return nil, noop, err
	}
	pool := sp.Pool()
	return lease, func() {
		pool.Release(hostID, false)
	}, nil
}

// OpenMountRemoteSSHModal opens the Remote SSH Workspace folder mount dialog using configured SSH hosts.
func (m *Module) OpenMountRemoteSSHModal() {
	pw := m.ensureCWSPower()
	mm := &pw.MountSSHModal
	mm.Open = true
	mm.ErrMsg = ""
	mm.Busy = false
	if mm.RemotePath == "" {
		mm.RemotePath = "/home"
	}
	mm.Alias = ""
	mm.Hosts = nil
	if sp := m.sshWorkspacePort(); sp != nil && sp.Store() != nil {
		if hosts, err := sp.Store().ListHostsMeta(); err == nil {
			mm.Hosts = hosts
		}
	}
	if len(mm.Hosts) > 0 {
		found := false
		for _, h := range mm.Hosts {
			if h.ID == mm.SelectedHostID {
				found = true
				break
			}
		}
		if !found {
			mm.SelectedHostID = mm.Hosts[0].ID
		}
	} else {
		mm.SelectedHostID = ""
	}
	m.bumpOverlayVisibility()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.remote_ssh.open_modal", "workspace", nil)
}

// MountRemoteSSHFolder mounts ssh://<hostID>/<remotePath> as a top-level folder in the workspace sidebar.
func (m *Module) MountRemoteSSHFolder(hostID, remotePath, alias string) error {
	if m.workspaceChangesBlocked() {
		return workspaceOperationBusyError()
	}
	if err := m.requireWritableWorkspace(); err != nil {
		return err
	}
	if m.isActiveWorkspaceFileCorrupt(m.codeWS.Data.ActiveWorkspaceFile) {
		return fmt.Errorf("%s", i18n.T("t_codews_err_ws_corrupt_write"))
	}
	hid := strings.TrimSpace(hostID)
	if hid == "" {
		return fmt.Errorf("%s", i18n.T("t_codews_ssh_select_host_err"))
	}
	uri := codews.BuildRemoteSSHURI(hid, remotePath)
	_, cleanRemote, ok := codews.ParseRemoteSSHURI(uri)
	if !ok {
		return fmt.Errorf("invalid remote ssh path")
	}
	for _, existing := range m.codeWS.Data.Folders {
		if equalPath(existing.Path, uri) {
			m.codeWS.Data.ActiveFolderID = existing.ID
			m.codeWS.Data.ExpandedDirs[existing.Path] = true
			m.ensureDirLoaded(existing.Path)
			m.bumpFolderSelection()
			return nil
		}
	}

	name := strings.TrimSpace(alias)
	if name == "" {
		hostLabel := hid
		if sp := m.sshWorkspacePort(); sp != nil && sp.Store() != nil {
			if hp, ok, _ := sp.Store().GetHost(hid); ok && strings.TrimSpace(hp.Name) != "" {
				hostLabel = strings.TrimSpace(hp.Name)
			}
		}
		base := path.Base(cleanRemote)
		if base == "/" || base == "." || base == "" {
			name = hostLabel + ":/"
		} else {
			name = fmt.Sprintf("%s:%s", hostLabel, base)
		}
	}

	folder := codews.WorkspaceFolder{
		ID:         fmt.Sprintf("ssh-%s-%d", hid, time.Now().UnixNano()),
		Name:       name,
		Path:       uri,
		Source:     "ssh",
		HostID:     hid,
		RemotePath: cleanRemote,
	}
	m.codeWS.Data.Folders = append(m.codeWS.Data.Folders, folder)
	m.codeWS.Data.ActiveFolderID = folder.ID
	if m.codeWS.Data.ExpandedDirs == nil {
		m.codeWS.Data.ExpandedDirs = map[string]bool{}
	}
	m.codeWS.Data.ExpandedDirs[folder.Path] = true
	m.markWorkspaceFoldersChanged()
	m.codeWS.TreeRevision++
	m.ensureDirLoaded(folder.Path)
	m.saveCodeWorkspaceAsync()
	m.syncActiveWorkspaceFileAsync()
	m.sidebarRev.Bump()
	m.toast(i18n.T("t_codews_ssh_mount_title"), name, "success")
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.remote_ssh.mount", "workspace", nil)
	return nil
}

// OpenRemoteSSHTerminal opens a live SSH terminal session to hostID via the L2 sshcore.WorkspacePort.
func (m *Module) OpenRemoteSSHTerminal(hostID string) {
	sp := m.sshWorkspacePort()
	if sp == nil {
		m.toast(i18n.T("t_codews_ssh_mount_title"), i18n.T("t_codews_ssh_service_unavailable"), "warning")
		return
	}
	if err := sp.OpenHostTerminal(hostID); err != nil {
		m.toast(i18n.T("t_codews_ssh_mount_title"), err.Error(), "error")
	}
}

func (m *Module) readRemoteSSHDirListing(ctx context.Context, dirURI string) sidebarListing {
	hostID, remotePath, ok := codews.ParseRemoteSSHURI(dirURI)
	if !ok {
		return sidebarListing{dir: dirURI, err: "invalid ssh uri"}
	}
	lease, release, err := m.acquireSSHLease(ctx, hostID)
	if err != nil {
		return sidebarListing{dir: dirURI, err: err.Error()}
	}
	defer release()
	resolvedDir, entries, err := m.ensureSFTPManager().ListDir(ctx, lease, remotePath)
	if err != nil {
		return sidebarListing{dir: dirURI, err: err.Error()}
	}
	out := make([]codews.DirEntry, 0, len(entries))
	for _, e := range entries {
		childPath := e.Path
		if childPath == "" {
			childPath = path.Join(resolvedDir, e.Name)
		}
		out = append(out, codews.DirEntry{
			Name:      e.Name,
			Path:      codews.BuildRemoteSSHURI(hostID, childPath),
			IsDir:     e.IsDir,
			Size:      e.Size,
			ModTimeNS: e.ModTime.UnixNano(),
			Ext:       strings.ToLower(path.Ext(e.Name)),
			Hidden:    strings.HasPrefix(e.Name, "."),
		})
	}
	return sidebarListing{dir: dirURI, entries: out}
}

func (m *Module) ensureRemoteSSHDirLoaded(dirURI string) {
	if m.codeWS.DirLoading == nil {
		m.codeWS.DirLoading = map[string]uint64{}
	}
	if _, loading := m.codeWS.DirLoading[dirURI]; loading {
		return
	}
	gen := m.codeWS.DirCacheGen
	if !m.shouldRunWorkspaceIOAsync() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		item := m.readRemoteSSHDirListing(ctx, dirURI)
		cancel()
		m.applySidebarListing(item)
		m.codeWS.TreeRevision++
		return
	}
	m.codeWS.DirLoading[dirURI] = gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		item := m.readRemoteSSHDirListing(ctx, dirURI)
		cancel()
		m.updateUI(func() {
			if current, loading := m.codeWS.DirLoading[dirURI]; !loading || current != gen {
				uikit.MarkScopedUpdate()
				return
			}
			m.applySidebarListing(item)
			m.codeWS.TreeRevision++
			m.sidebarRev.Bump()
		})
	}()
}

// readRemoteSSHRawBytes 读取远端 SSH 文件原始字节切片与修改时间，保留 os.ErrNotExist 语义。
func (m *Module) readRemoteSSHRawBytes(ctx context.Context, uri string, maxBytes int64) ([]byte, time.Time, error) {
	hostID, remotePath, ok := codews.ParseRemoteSSHURI(uri)
	if !ok {
		return nil, time.Time{}, fmt.Errorf("invalid ssh uri: %s", uri)
	}
	if maxBytes <= 0 {
		maxBytes = codews.DefaultMaxEditableFileBytes
	}
	if rfp := m.remoteFilePort(); rfp != nil {
		raw, _, mtime, err := rfp.ReadRemoteFile(ctx, hostID, remotePath)
		if err != nil {
			return nil, time.Time{}, err
		}
		if int64(len(raw)) > maxBytes {
			return nil, mtime, fmt.Errorf("remote file exceeds size limit (%d > %d bytes)", len(raw), maxBytes)
		}
		return raw, mtime, nil
	}
	lease, release, err := m.acquireSSHLease(ctx, hostID)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer release()
	raw, info, err := m.ensureSFTPManager().ReadRawBytes(ctx, lease, remotePath, maxBytes)
	if err != nil {
		return nil, time.Time{}, err
	}
	var mtime time.Time
	if info != nil {
		mtime = info.ModTime().UTC()
	}
	return raw, mtime, nil
}

func (m *Module) readRemoteSSHTextFileWithEncoding(ctx context.Context, uri, forcedEncoding string) (codews.TextFileReadResult, error) {
	raw, mtime, err := m.readRemoteSSHRawBytes(ctx, uri, codews.DefaultMaxEditableFileBytes)
	if err != nil {
		return codews.TextFileReadResult{}, err
	}
	res := codews.TextFileReadResult{
		Size:    int64(len(raw)),
		ModTime: mtime,
	}
	if strings.TrimSpace(forcedEncoding) != "" {
		norm := codews.NormalizeEncoding(forcedEncoding)
		dec, derr := codews.DecodeBytesWithEncoding(raw, norm)
		if derr != nil {
			return codews.TextFileReadResult{}, derr
		}
		res.Content = dec
		res.Encoding = norm
		return res, nil
	}
	content, enc, isBin := codews.DetectAndDecodeText(raw)
	res.Content = content
	res.Encoding = enc
	res.IsBinary = isBin
	return res, nil
}

func (m *Module) readRemoteSSHTextFile(ctx context.Context, uri string) (codews.TextFileReadResult, error) {
	return m.readRemoteSSHTextFileWithEncoding(ctx, uri, "")
}

// checkRemoteCodeTabExternalConflict 在保存远端 SSH 文件前校验外部修改或删除冲突。
func (m *Module) checkRemoteCodeTabExternalConflict(ctx context.Context, tab *codeEditorTab) (changed bool, deleted bool, remoteDiskContent string, err error) {
	if tab == nil || !codews.IsRemoteSSHURI(tab.Path) {
		return false, false, "", nil
	}
	raw, mtime, rerr := m.readRemoteSSHRawBytes(ctx, tab.Path, codews.DefaultMaxEditableFileBytes)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			if tab.DiskLoaded || !tab.ModTime.IsZero() {
				return true, true, "", nil
			}
			return false, false, "", nil
		}
		return false, false, "", rerr
	}
	var dec string
	if strings.TrimSpace(tab.DiskEncoding) != "" {
		if d, derr := codews.DecodeBytesWithEncoding(raw, tab.DiskEncoding); derr == nil {
			dec = d
		} else {
			var isBin bool
			dec, _, isBin = codews.DetectAndDecodeText(raw)
			if isBin {
				return true, false, "", nil
			}
		}
	} else {
		var isBin bool
		dec, _, isBin = codews.DetectAndDecodeText(raw)
		if isBin {
			return true, false, "", nil
		}
	}
	if tab.DiskLoaded {
		if dec != tab.DiskContent {
			return true, false, dec, nil
		}
		return false, false, dec, nil
	}
	if !tab.ModTime.IsZero() && (!mtime.Equal(tab.ModTime) || int64(len(raw)) != tab.Size) {
		return true, false, dec, nil
	}
	return false, false, dec, nil
}

// writeRemoteSSHTextFileWithEncoding 按指定编码将文本编码为原始字节并原子写回远端，保留真实字节数与编码。
func (m *Module) writeRemoteSSHTextFileWithEncoding(ctx context.Context, uri, diskContent, encID string) (time.Time, int64, error) {
	hostID, remotePath, ok := codews.ParseRemoteSSHURI(uri)
	if !ok {
		return time.Time{}, 0, fmt.Errorf("invalid ssh uri: %s", uri)
	}
	encoded, err := codews.EncodeTextWithEncoding(diskContent, encID)
	if err != nil {
		return time.Time{}, 0, err
	}
	if rfp := m.remoteFilePort(); rfp != nil {
		mtime, werr := rfp.WriteRemoteFile(ctx, hostID, remotePath, encoded)
		if werr != nil {
			return time.Time{}, 0, werr
		}
		return mtime, int64(len(encoded)), nil
	}
	lease, release, err := m.acquireSSHLease(ctx, hostID)
	if err != nil {
		return time.Time{}, 0, err
	}
	defer release()
	st, err := m.ensureSFTPManager().WriteBytesAtomic(ctx, lease, remotePath, encoded)
	if err != nil {
		return time.Time{}, 0, err
	}
	mtime := time.Now().UTC()
	written := int64(len(encoded))
	if st != nil {
		mtime = st.ModTime().UTC()
		written = st.Size()
	}
	return mtime, written, nil
}

func (m *Module) writeRemoteSSHTextFile(ctx context.Context, uri, diskContent string) (time.Time, error) {
	mtime, _, err := m.writeRemoteSSHTextFileWithEncoding(ctx, uri, diskContent, codews.EncodingUTF8)
	return mtime, err
}

func (m *Module) renderMountRemoteSSHModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.MountSSHModal.Open
	}, func() {
		ui.Overlay(func() {
			mm := &m.cwsPower.MountSSHModal
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("cws-mssh", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return mm.Busy
				},
				OnClose: uikit.Action(func() {
					mm.Open = false
					m.bumpOverlayVisibility()
				}),
			})
			back := ui.Box().Key("cws-mssh-back").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Background(p.Backdrop), style.ZIndex(45), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 45)

			ui.Box().Key("cws-mssh-wrap").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve),
				style.Padding(12, 16), style.Align(style.Center), style.Justify(style.Center),
				style.ZIndex(46), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cws-mssh-panel").Selectable().Style(
					style.Width(540), style.MaxWidth(style.Percent(96)),
					style.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 540, 24)), style.Overflow(style.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_ssh_mount_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {
					ui.DynamicOn(func() struct {
						sel    string
						errMsg string
						count  int
						locale string
					} {
						m.modalRev.Track()
						return struct {
							sel    string
							errMsg string
							count  int
							locale string
						}{
							sel:    mm.SelectedHostID,
							errMsg: mm.ErrMsg,
							count:  len(mm.Hosts),
							locale: i18n.Active(),
						}
					}, func(mk struct {
						sel    string
						errMsg string
						count  int
						locale string
					}) {
						// Header
						ui.Row().Unselectable().Style(
							style.Height(44), style.NoShrink(true), style.Padding(0, 14), style.Gap(8),
							style.Align(style.Center), style.Background(p.Card),
							style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
						).Children(func() {
							ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
							ui.Text(i18n.T("t_codews_ssh_mount_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
							uikit.RenderIconButton(p, "cws-mssh-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								mm.Open = false
								m.bumpOverlayVisibility()
							})
						})

						// Body
						ui.Column().Style(style.Padding(14), style.Gap(10), style.Grow(1), style.MinHeight(0)).Children(func() {
							uikit.RenderFieldLabel(p, i18n.T("t_codews_ssh_select_host"), "")
							if len(mm.Hosts) == 0 {
								ui.Column().Style(
									style.Padding(14), style.Radius(8), style.Gap(4),
									style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Divider),
								).Children(func() {
									ui.Text(i18n.T("t_codews_ssh_no_hosts")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
								})
							} else {
								ui.ScrollView().Style(style.MaxHeight(170), style.Radius(8), style.BorderWidth(1), style.BorderColor(p.Divider)).Children(func() {
									ui.Column().Style(style.Padding(6), style.Gap(4)).Children(func() {
										for _, h := range mm.Hosts {
											hCopy := h
											active := hCopy.ID == mk.sel
											bg := p.Card
											bdr := p.Divider
											if active {
												bg = p.AccentSoft
												bdr = p.AccentBorder
											}
											row := ui.ButtonBase().Key("cws-mssh-host-"+hCopy.ID).Style(
												style.Width(style.Fill), style.Padding(7, 10), style.Radius(6),
												style.Align(style.Center), style.Justify(style.Start), style.Gap(8),
												style.Background(bg), style.BorderWidth(1), style.BorderColor(bdr),
												style.Cursor(style.CursorPointer), style.Hover(style.Background(p.CardHover)),
											).Label(hCopy.Name)
											row.Children(func() {
												uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, "SSH")
												ui.Text(firstNonEmpty(hCopy.Name, hCopy.Host)).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.NoShrink(true))
												ui.Text(fmt.Sprintf("%s@%s:%d", hCopy.User, hCopy.Host, hCopy.Port)).Style(
													style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextMuted),
													style.Grow(1), style.MinWidth(0), style.SingleLine(true),
												).Direction(ui.LeftToRight)
											})
											row.OnClick(uikit.Action(func() {
												mm.SelectedHostID = hCopy.ID
												mm.ErrMsg = ""
												m.modalRev.Bump()
											}))
										}
									})
								})
							}

							uikit.RenderFieldLabel(p, i18n.T("t_codews_ssh_remote_path"), "")
							mm.PathInput = uikit.RenderStyledInput(p, "cws-mssh-path", &mm.RemotePath, "/srv/app", i18n.T("t_codews_ssh_remote_path"), false)

							uikit.RenderFieldLabel(p, i18n.T("t_codews_ssh_alias_opt"), "")
							mm.AliasInput = uikit.RenderStyledInput(p, "cws-mssh-alias", &mm.Alias, i18n.T("t_codews_ssh_alias_placeholder"), i18n.T("t_codews_ssh_alias_opt"), false)

							if mk.errMsg != "" {
								ui.Text(mk.errMsg).Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger))
							}
						})

						// Footer
						ui.Row().Unselectable().Style(
							style.Padding(10, 14), style.Gap(8), style.Align(style.Center), style.Justify(style.End),
							style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(1, 0, 0, 0),
							style.NoShrink(true),
						).Children(func() {
							uikit.RenderPillButton(p, "cws-mssh-cancel", nil, i18n.T("t_common_cancel"), false, func() {
								mm.Open = false
								m.bumpOverlayVisibility()
							})
							uikit.RenderPrimaryAction(p, "cws-mssh-ok", uikit.IconFolderPlus, i18n.T("t_codews_ssh_mount_confirm"), func() {
								if err := m.MountRemoteSSHFolder(mm.SelectedHostID, mm.RemotePath, mm.Alias); err != nil {
									mm.ErrMsg = err.Error()
									m.modalRev.Bump()
									return
								}
								mm.Open = false
								m.bumpOverlayVisibility()
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) createRemoteHistoryTarget(ctx context.Context, uri, content, enc string) error {
	h, p, ok := codews.ParseRemoteSSHURI(uri)
	if !ok {
		return fmt.Errorf("invalid SSH path")
	}
	data, err := codews.EncodeTextWithEncoding(content, enc)
	if err != nil {
		return err
	}
	lease, release, err := m.acquireSSHLease(ctx, h)
	if err != nil {
		return err
	}
	defer release()
	_, err = m.ensureSFTPManager().CreateBytesAtomic(ctx, lease, p, data)
	return err
}
