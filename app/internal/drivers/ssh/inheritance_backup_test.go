package sshcore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestSaveHostPreservesEmptyUserForFolderInheritance(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	fld, err := store.SaveFolder(Folder{
		Name:        "Prod",
		DefaultUser: "deploy",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 开启文件夹继承且归属文件夹时，留空 User 不得被强填为 root
	inheritedHost, err := store.SaveHost(HostProfile{
		FolderID:              fld.ID,
		Name:                  "app-inherit",
		Host:                  "10.0.0.1",
		Port:                  22,
		User:                  "",
		InheritFolderDefaults: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if inheritedHost.User != "" {
		t.Fatalf("expected empty User preserved for folder inheritance, got %q", inheritedHost.User)
	}
	if lbl := inheritedHost.EndpointLabel(); lbl != "10.0.0.1:22" {
		t.Fatalf("expected clean EndpointLabel without leading '@' or 'root@', got %q", lbl)
	}
	folders, _ := store.ListFolders()
	eff, info := ResolveEffectiveHost(inheritedHost, folders)
	if eff.User != "deploy" || info.UserFrom != "Prod" || eff.EndpointLabel() != "deploy@10.0.0.1:22" {
		t.Fatalf("folder username inheritance failed: eff=%+v info=%+v", eff, info)
	}

	// 2. 未归属文件夹或关闭继承时，空 User 仍按默认回退为 root
	ungrouped, err := store.SaveHost(HostProfile{
		Name:                  "ungrouped",
		Host:                  "10.0.0.2",
		InheritFolderDefaults: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ungrouped.User != "root" {
		t.Fatalf("expected ungrouped host empty User to default to root, got %q", ungrouped.User)
	}

	noInherit, err := store.SaveHost(HostProfile{
		FolderID:              fld.ID,
		Name:                  "no-inherit",
		Host:                  "10.0.0.3",
		InheritFolderDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if noInherit.User != "root" {
		t.Fatalf("expected host with InheritFolderDefaults=false to default empty User to root, got %q", noInherit.User)
	}
}

func startStrictAuthSSHServer(t *testing.T, wantUser string, wantPubKey ssh.PublicKey, allowDirectTCPIP bool) (string, func()) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	srvCfg := &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if conn.User() != wantUser {
				return nil, fmt.Errorf("unexpected user %q (want %q)", conn.User(), wantUser)
			}
			if !bytes.Equal(key.Marshal(), wantPubKey.Marshal()) {
				return nil, fmt.Errorf("unexpected public key")
			}
			return &ssh.Permissions{}, nil
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			raw, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc, chans, reqs, herr := ssh.NewServerConn(c, srvCfg)
				if herr != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					if allowDirectTCPIP && nc.ChannelType() == "direct-tcpip" {
						var dreq struct {
							DestAddr   string
							DestPort   uint32
							OriginAddr string
							OriginPort uint32
						}
						if uerr := ssh.Unmarshal(nc.ExtraData(), &dreq); uerr != nil {
							_ = nc.Reject(ssh.UnknownChannelType, "bad direct-tcpip")
							continue
						}
						dst, derr := net.DialTimeout("tcp", net.JoinHostPort(dreq.DestAddr, strconv.Itoa(int(dreq.DestPort))), 2*time.Second)
						if derr != nil {
							_ = nc.Reject(ssh.ConnectionFailed, derr.Error())
							continue
						}
						ch, rch, aerr := nc.Accept()
						if aerr != nil {
							_ = dst.Close()
							continue
						}
						go ssh.DiscardRequests(rch)
						go func() {
							defer ch.Close()
							defer dst.Close()
							go func() {
								_, _ = io.Copy(dst, ch)
								_ = dst.Close()
							}()
							_, _ = io.Copy(ch, dst)
						}()
						continue
					}
					ch, rch, aerr := nc.Accept()
					if aerr != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range rch {
							if req.WantReply {
								_ = req.Reply(true, nil)
							}
						}
					}()
				}
			}(raw)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func TestPoolDialChainAndProbeResolveFolderDefaultsForTargetAndJump(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	bastionKeyRec, err := GenerateSSHKeyPair("bastion-key", "ed25519", "")
	if err != nil {
		t.Fatal(err)
	}
	bastionKey, err := store.SaveKey(bastionKeyRec)
	if err != nil {
		t.Fatal(err)
	}
	bastionPub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(bastionKey.PublicKey))
	if err != nil {
		t.Fatal(err)
	}

	appKeyRec, err := GenerateSSHKeyPair("app-key", "ed25519", "")
	if err != nil {
		t.Fatal(err)
	}
	appKey, err := store.SaveKey(appKeyRec)
	if err != nil {
		t.Fatal(err)
	}
	appPub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(appKey.PublicKey))
	if err != nil {
		t.Fatal(err)
	}

	bastionAddr, stopBastion := startStrictAuthSSHServer(t, "bastion_user", bastionPub, true)
	defer stopBastion()
	targetAddr, stopTarget := startStrictAuthSSHServer(t, "app_user", appPub, false)
	defer stopTarget()

	bHost, bPortStr, _ := net.SplitHostPort(bastionAddr)
	bPort, _ := strconv.Atoi(bPortStr)
	tHost, tPortStr, _ := net.SplitHostPort(targetAddr)
	tPort, _ := strconv.Atoi(tPortStr)

	// 跳板机与目标主机分别归属不同文件夹，双方均完全依赖文件夹继承的 User / KeyID / JumpHostID
	fBastion, err := store.SaveFolder(Folder{
		Name:         "BastionGroup",
		DefaultUser:  "bastion_user",
		DefaultKeyID: bastionKey.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	bastionProfile, err := store.SaveHost(HostProfile{
		FolderID:              fBastion.ID,
		Name:                  "bastion-node",
		Host:                  bHost,
		Port:                  bPort,
		User:                  "",
		AuthType:              AuthPassword,
		InheritFolderDefaults: true,
		KeepAliveSec:          -1,
	})
	if err != nil {
		t.Fatal(err)
	}

	fApp, err := store.SaveFolder(Folder{
		Name:              "AppGroup",
		DefaultUser:       "app_user",
		DefaultKeyID:      appKey.ID,
		DefaultJumpHostID: bastionProfile.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	appProfile, err := store.SaveHost(HostProfile{
		FolderID:              fApp.ID,
		Name:                  "app-node",
		Host:                  tHost,
		Port:                  tPort,
		User:                  "",
		AuthType:              AuthPassword,
		InheritFolderDefaults: true,
		KeepAliveSec:          -1,
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := NewPool(store)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. TestConnection 必须解析目标与跳板机双方的文件夹默认继承
	probeRes := pool.TestConnection(ctx, appProfile, false)
	if !probeRes.OK || probeRes.Stage != "ok" || !strings.HasPrefix(probeRes.Endpoint, "app_user@") {
		t.Fatalf("TestConnection failed with folder-inherited target & jump defaults: %+v", probeRes)
	}

	// 2. TunnelManager.Start（内部经 Pool.Acquire -> Pool.dialChain）必须成功建连
	tm := NewTunnelManager(pool)
	defer tm.StopAll()
	if _, err := tm.Start(ctx, TunnelRule{
		ID:         "tun-inherit-1",
		HostID:     appProfile.ID,
		Name:       "inherit-local",
		Mode:       TunnelLocal,
		BindHost:   "127.0.0.1",
		ListenPort: 0,
		TargetHost: "127.0.0.1",
		TargetPort: 8080,
	}, appProfile); err != nil {
		t.Fatalf("TunnelManager.Start failed with folder-inherited target & jump defaults: %v", err)
	}
	lease, ok := pool.GetActiveLease(appProfile.ID)
	if !ok || lease.Profile.User != "app_user" || lease.Profile.JumpHostID != bastionProfile.ID {
		t.Fatalf("expected active lease with resolved folder defaults, ok=%v lease=%+v", ok, lease)
	}
}

func TestBackupRestoreRemapsExecSSHHostIDAndEmptyHostFolders(t *testing.T) {
	t.Parallel()
	src, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()

	dockerNode, err := src.SaveHost(HostProfile{
		Name:     "docker-node-1",
		Protocol: ProtocolSSH,
		Host:     "10.80.0.10",
		Port:     22,
		User:     "ops",
		AuthType: AuthPassword,
		Password: "pw1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.SaveHost(HostProfile{
		Name:     "web-container",
		Protocol: ProtocolDocker,
		Host:     "nginx-prod",
		ProtocolCfg: ProtocolConfig{
			Exec: &ExecTargetConfig{
				SSHHostID: dockerNode.ID,
				Container: "nginx-prod",
				Shell:     "/bin/sh",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.SaveHost(HostProfile{
		Name:     "api-pod",
		Protocol: ProtocolK8s,
		Host:     "api-0",
		ProtocolCfg: ProtocolConfig{
			Exec: &ExecTargetConfig{
				SSHHostID: dockerNode.ID,
				Namespace: "prod",
				Pod:       "api-0",
				Shell:     "/bin/sh",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	expRes, err := ExportFromStore(src, ExportOptions{Format: ExportFormatAgentDeckJSON, IncludeSecrets: true})
	if err != nil {
		t.Fatalf("ExportFromStore failed: %v", err)
	}

	// 1. 恢复到全新 Store：SSH 宿主机获得新 ID，Docker 与 K8s 会话的 Exec.SSHHostID 必须同步重映射
	dstFresh, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer dstFresh.Close()

	prev, err := ParseUniversalImport(nil, expRes.Content, "backup.json", ImportFormatAuto, "")
	if err != nil {
		t.Fatalf("ParseUniversalImport failed: %v", err)
	}
	if _, err := ApplyImportPreview(dstFresh, prev, DuplicateSkip); err != nil {
		t.Fatalf("ApplyImportPreview fresh failed: %v", err)
	}
	dstHosts, _ := dstFresh.ListHosts()
	byName := map[string]HostProfile{}
	for _, h := range dstHosts {
		byName[h.Name] = h
	}
	newSSH := byName["docker-node-1"]
	if newSSH.ID == "" || newSSH.ID == dockerNode.ID {
		t.Fatalf("expected regenerated SSH host ID, old=%q new=%q", dockerNode.ID, newSSH.ID)
	}
	for _, execName := range []string{"web-container", "api-pod"} {
		eh := byName[execName]
		if eh.ProtocolCfg.Exec == nil || eh.ProtocolCfg.Exec.SSHHostID != newSSH.ID {
			t.Fatalf("%s Exec.SSHHostID was not remapped: got %+v want %q", execName, eh.ProtocolCfg.Exec, newSSH.ID)
		}
	}

	// 2. DuplicateSkip 场景：目标库已存在同名 docker-node-1 时，新导入的 Docker 会话必须绑定已有宿主机 ID
	dstSkip, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer dstSkip.Close()
	existingNode, err := dstSkip.SaveHost(HostProfile{
		Name:     "docker-node-1",
		Protocol: ProtocolSSH,
		Host:     "10.80.0.10",
		Port:     22,
		User:     "ops",
		AuthType: AuthPassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	prevSkip, err := ParseUniversalImport([]HostProfile{existingNode}, expRes.Content, "backup.json", ImportFormatAuto, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyImportPreview(dstSkip, prevSkip, DuplicateSkip); err != nil {
		t.Fatal(err)
	}
	skipHosts, _ := dstSkip.ListHosts()
	for _, h := range skipHosts {
		if h.Name == "web-container" {
			if h.ProtocolCfg.Exec == nil || h.ProtocolCfg.Exec.SSHHostID != existingNode.ID {
				t.Fatalf("DuplicateSkip failed to remap Exec.SSHHostID to existing host: got %+v want %q", h.ProtocolCfg.Exec, existingNode.ID)
			}
		}
	}

	// 3. DuplicateKeepBoth 场景：保留副本重命名为 "docker-node-1 (2)" 时，新导入副本必须通过 oldHostIDMap 绑定到新副本 ID
	prevKeep, err := ParseUniversalImport([]HostProfile{existingNode}, expRes.Content, "backup.json", ImportFormatAuto, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyImportPreview(dstSkip, prevKeep, DuplicateKeepBoth); err != nil {
		t.Fatal(err)
	}
	keepHosts, _ := dstSkip.ListHosts()
	keepByName := map[string]HostProfile{}
	for _, h := range keepHosts {
		keepByName[h.Name] = h
	}
	dupNode := keepByName["docker-node-1 (2)"]
	dupWeb := keepByName["web-container (2)"]
	if dupNode.ID == "" || dupWeb.ProtocolCfg.Exec == nil || dupWeb.ProtocolCfg.Exec.SSHHostID != dupNode.ID {
		t.Fatalf("DuplicateKeepBoth failed to remap Exec.SSHHostID via oldHostIDMap: dupNode=%q dupWeb=%+v", dupNode.ID, dupWeb.ProtocolCfg.Exec)
	}

	// 4. 仅含空文件夹（0 台主机）的备份包必须支持无损导出与恢复
	emptyHostExp, err := ExportDatasetContent(ExportDataset{
		Folders: []Folder{
			{ID: "f-only-1", Name: "EmptyRoot", DefaultEnvTier: "prod", SortOrder: 10},
			{ID: "f-only-2", ParentID: "f-only-1", Name: "EmptyChild", DefaultUser: "ops", SortOrder: 10},
		},
	}, ExportOptions{Format: ExportFormatAgentDeckJSON})
	if err != nil {
		t.Fatalf("ExportDatasetContent empty-host folders failed: %v", err)
	}
	dstEmpty, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer dstEmpty.Close()
	emptyPrev, err := ParseUniversalImport(nil, emptyHostExp.Content, "folders_only.json", ImportFormatAuto, "")
	if err != nil {
		t.Fatalf("ParseUniversalImport folders-only backup failed: %v", err)
	}
	emptyApply, err := ApplyImportPreview(dstEmpty, emptyPrev, DuplicateSkip)
	if err != nil {
		t.Fatalf("ApplyImportPreview folders-only backup failed: %v", err)
	}
	restoredFolders, _ := dstEmpty.ListFolders()
	if emptyApply.FoldersCreated != 2 || len(restoredFolders) != 2 {
		t.Fatalf("expected 2 restored folders from 0-host backup, got created=%d total=%d", emptyApply.FoldersCreated, len(restoredFolders))
	}
}
