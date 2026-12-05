package sshcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUniversalImportDetectionAndAllFormats(t *testing.T) {
	// 1. 混合一行一台（URI + ssh 命令 + 空格简写 + 分组注释 + 无法识别告警行）
	mixedLines := `
# Folder: 生产集群/推理节点
ssh://deploy:UriSecret!@10.24.8.101:22?key=~/.ssh/id_ed25519&jump=bastion-01&note=主力节点#prod-gpu-01
ssh ops@10.24.8.102 -p 2222 -i ~/.ssh/id_ops -J bastion-01 # edge-node
[测试环境]
staging-web 192.168.1.50 22 ubuntu StagePass99
10.0.0.99:2200
not a valid ssh line at all !!!
`
	prev, err := ParseUniversalImport(nil, mixedLines, "paste", ImportFormatAuto, "")
	if err != nil {
		t.Fatalf("ParseUniversalImport lines failed: %v", err)
	}
	if prev.DetectedFormat != ImportFormatLines {
		t.Fatalf("expected lines format, got %s", prev.DetectedFormat)
	}
	if len(prev.Items) != 4 {
		t.Fatalf("expected 4 parsed items, got %d (%+v)", len(prev.Items), prev.Items)
	}
	if len(prev.Warnings) != 1 {
		t.Fatalf("expected 1 warning for invalid line, got %v", prev.Warnings)
	}
	if prev.Items[0].Profile.Name != "prod-gpu-01" || prev.Items[0].Profile.Password != "UriSecret!" || prev.Items[0].FolderPath != "生产集群/推理节点" || prev.Items[0].JumpHostName != "bastion-01" {
		t.Fatalf("unexpected item 0: %+v", prev.Items[0])
	}
	if prev.Items[1].Profile.Name != "edge-node" || prev.Items[1].Profile.Port != 2222 || prev.Items[1].Profile.User != "ops" {
		t.Fatalf("unexpected item 1: %+v", prev.Items[1])
	}
	if prev.Items[2].Profile.Name != "staging-web" || prev.Items[2].Profile.Password != "StagePass99" || prev.Items[2].FolderPath != "测试环境" {
		t.Fatalf("unexpected item 2: %+v", prev.Items[2])
	}
	if prev.Items[3].Profile.Host != "10.0.0.99" || prev.Items[3].Profile.Port != 2200 {
		t.Fatalf("unexpected item 3: %+v", prev.Items[3])
	}

	// 2. 中英文自适应 CSV 表头
	csvText := "名称,主机,端口,用户名,密码,分组,备注\nGPU-A,10.1.1.1,22,root,PassA,集群/A100,训练节点\nGPU-B,10.1.1.2,2222,deploy,,集群/H100,推理节点\n"
	csvPrev, err := ParseUniversalImport(nil, csvText, "hosts.csv", ImportFormatAuto, "")
	if err != nil || csvPrev.DetectedFormat != ImportFormatCSV || len(csvPrev.Items) != 2 {
		t.Fatalf("CSV parse failed: fmt=%s len=%d err=%v", csvPrev.DetectedFormat, len(csvPrev.Items), err)
	}
	if csvPrev.Items[0].FolderPath != "集群/A100" || csvPrev.Items[0].Profile.Password != "PassA" {
		t.Fatalf("unexpected CSV item 0: %+v", csvPrev.Items[0])
	}

	// 3. Ansible Inventory（含组变量继承）
	ansibleText := `
[gpu_cluster]
gpu-01 ansible_host=10.9.0.1
gpu-02 ansible_host=10.9.0.2 ansible_port=2202

[gpu_cluster:vars]
ansible_user=ubuntu
ansible_ssh_private_key_file=~/.ssh/id_cluster
`
	ansPrev, err := ParseUniversalImport(nil, ansibleText, "inventory.ini", ImportFormatAuto, "")
	if err != nil || ansPrev.DetectedFormat != ImportFormatAnsible || len(ansPrev.Items) != 2 {
		t.Fatalf("Ansible parse failed: fmt=%s len=%d err=%v", ansPrev.DetectedFormat, len(ansPrev.Items), err)
	}
	if ansPrev.Items[0].Profile.User != "ubuntu" || ansPrev.Items[0].Profile.KeyPath != "~/.ssh/id_cluster" || ansPrev.Items[1].Profile.Port != 2202 {
		t.Fatalf("unexpected Ansible items: %+v", ansPrev.Items)
	}

	// 4. Electerm 风格 JSON（含 bookmarkGroups）
	electermJSON := `{"bookmarkGroups":[{"id":"g1","title":"Prod","bookmarkIds":["b1"]}],"bookmarks":[{"id":"b1","title":"api-01","host":"10.8.8.1","port":22,"username":"ops"}]}`
	ejPrev, err := ParseUniversalImport(nil, electermJSON, "electerm.json", ImportFormatAuto, "")
	if err != nil || ejPrev.DetectedFormat != ImportFormatGenericJSON || len(ejPrev.Items) != 1 || ejPrev.Items[0].FolderPath != "Prod" {
		t.Fatalf("Electerm JSON parse failed: %+v err=%v", ejPrev, err)
	}

	// 5. Tabby 风格 YAML
	tabbyYAML := `
profiles:
  - type: ssh
    name: tabby-node
    group: Cloud
    options:
      host: 10.7.7.7
      port: 2222
      user: admin
      privateKeys:
        - ~/.ssh/id_tabby
`
	tyPrev, err := ParseUniversalImport(nil, tabbyYAML, "config.yaml", ImportFormatAuto, "")
	if err != nil || tyPrev.DetectedFormat != ImportFormatGenericYAML || len(tyPrev.Items) != 1 {
		t.Fatalf("Tabby YAML parse failed: %+v err=%v", tyPrev, err)
	}
	if tyPrev.Items[0].Profile.KeyPath != "~/.ssh/id_tabby" || tyPrev.Items[0].FolderPath != "Cloud" {
		t.Fatalf("unexpected Tabby YAML item: %+v", tyPrev.Items[0])
	}
}

func TestExportSanitizationRoundTripAndEncryptedVault(t *testing.T) {
	srcStore, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer srcStore.Close()

	fldRoot, err := srcStore.SaveFolder(Folder{Name: "生产集群"})
	if err != nil {
		t.Fatal(err)
	}
	fldGPU, err := srcStore.SaveFolder(Folder{ParentID: fldRoot.ID, Name: "GPU 节点"})
	if err != nil {
		t.Fatal(err)
	}
	bastion, err := srcStore.SaveHost(HostProfile{
		Name:     "bastion-edge",
		Host:     "bastion.example.com",
		Port:     22,
		User:     "jump",
		AuthType: AuthAgent,
	})
	if err != nil {
		t.Fatal(err)
	}
	secretPwd := "TopSecret!Migrate#2026"
	secretPhrase := "KeyPhrase!9876"
	gpu, err := srcStore.SaveHost(HostProfile{
		FolderID:   fldGPU.ID,
		Name:       "prod-gpu-01",
		Host:       "10.24.8.101",
		Port:       2222,
		User:       "deploy",
		AuthType:   AuthKeyAndPassword,
		Password:   secretPwd,
		KeyPath:    "~/.ssh/id_ed25519",
		Passphrase: secretPhrase,
		JumpHostID: bastion.ID,
		FollowSFTP: true,
		Tags:       []string{"H100", "AI"},
		Notes:      "主力推理节点",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srcStore.SaveTunnel(TunnelRule{
		HostID:     gpu.ID,
		Name:       "vLLM API",
		Mode:       TunnelLocal,
		BindHost:   "127.0.0.1",
		ListenPort: 8000,
		TargetHost: "127.0.0.1",
		TargetPort: 8000,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := srcStore.SaveSnippet(QuickSnippet{
		Name:      "检查显存",
		Category:  "GPU",
		Command:   "nvidia-smi --query-gpu=memory.used --format=csv",
		AutoEnter: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. OpenSSH 导出：绝不含明文密码，含 Folder 注释与 ProxyJump，并能无损二次解析
	sshExp, err := ExportFromStore(srcStore, ExportOptions{Format: ExportFormatOpenSSH})
	if err != nil {
		t.Fatalf("OpenSSH export failed: %v", err)
	}
	if strings.Contains(sshExp.Content, secretPwd) || strings.Contains(sshExp.Content, secretPhrase) {
		t.Fatalf("OpenSSH export must never contain plaintext secrets")
	}
	if !strings.Contains(sshExp.Content, "# Folder: 生产集群/GPU 节点") || !strings.Contains(sshExp.Content, "ProxyJump bastion-edge") {
		t.Fatalf("unexpected OpenSSH export content:\n%s", sshExp.Content)
	}
	sshPrev, err := ParseUniversalImport(nil, sshExp.Content, "export.conf", ImportFormatAuto, "")
	if err != nil || sshPrev.DetectedFormat != ImportFormatOpenSSH || len(sshPrev.Items) != 2 {
		t.Fatalf("OpenSSH round-trip parse failed: %+v err=%v", sshPrev, err)
	}

	// 2. CSV 与 URI 导出默认脱敏；勾选 IncludeSecrets 才包含并支持无损往返
	csvSafe, err := ExportFromStore(srcStore, ExportOptions{Format: ExportFormatCSV, IncludeSecrets: false})
	if err != nil || strings.Contains(csvSafe.Content, secretPwd) || strings.Contains(csvSafe.Content, secretPhrase) {
		t.Fatalf("sanitized CSV leaked secret or failed: err=%v", err)
	}
	uriSafe, err := ExportFromStore(srcStore, ExportOptions{Format: ExportFormatURI, IncludeSecrets: false})
	if err != nil || strings.Contains(uriSafe.Content, secretPwd) {
		t.Fatalf("sanitized URI leaked secret or failed: err=%v", err)
	}
	if !strings.Contains(uriSafe.Content, "folder=生产集群/GPU%20节点") {
		t.Fatalf("expected human-readable UTF-8 folder in URI export, got:\n%s", uriSafe.Content)
	}
	uriFull, err := ExportFromStore(srcStore, ExportOptions{Format: ExportFormatURI, IncludeSecrets: true})
	if err != nil || !uriFull.HasSecrets || !strings.Contains(uriFull.Content, "prod-gpu-01") {
		t.Fatalf("full URI export failed: err=%v", err)
	}
	uriPrev, err := ParseUniversalImport(nil, uriFull.Content, "uris.txt", ImportFormatAuto, "")
	if err != nil || len(uriPrev.Items) != 2 || uriPrev.Items[1].FolderPath != "生产集群/GPU 节点" {
		t.Fatalf("URI round-trip parse failed: %+v err=%v", uriPrev, err)
	}

	// 3. 口令加密完整备份包：密文无明文泄漏，无口令提示解锁，错口令报错，对口令 100% 无损恢复到全新 Store
	if _, err := ExportFromStore(srcStore, ExportOptions{Format: ExportFormatAgentDeckEncrypted, Passphrase: "123"}); err == nil {
		t.Fatalf("expected error for passphrase shorter than 4 chars")
	}
	encExp, err := ExportFromStore(srcStore, ExportOptions{Format: ExportFormatAgentDeckEncrypted, Passphrase: "MigrateVault!2026"})
	if err != nil {
		t.Fatalf("encrypted vault export failed: %v", err)
	}
	if strings.Contains(encExp.Content, secretPwd) || strings.Contains(encExp.Content, "10.24.8.101") {
		t.Fatalf("encrypted vault leaked plaintext payload data")
	}

	// 原子写盘验证
	outPath := filepath.Join(t.TempDir(), encExp.SuggestedName)
	if err := WriteExportFileAtomic(outPath, encExp.Content); err != nil {
		t.Fatalf("WriteExportFileAtomic failed: %v", err)
	}
	rawDisk, err := os.ReadFile(outPath)
	if err != nil || string(rawDisk) != encExp.Content {
		t.Fatalf("written export file mismatch: err=%v", err)
	}

	// 无口令预览 -> NeedsPassphrase
	lockedPrev, err := ParseUniversalImportFile(nil, outPath, ImportFormatAuto, "")
	if err != nil || !lockedPrev.NeedsPassphrase || lockedPrev.EncryptedMeta == nil || lockedPrev.EncryptedMeta.HostCount != 2 {
		t.Fatalf("expected locked vault preview with metadata, got %+v err=%v", lockedPrev, err)
	}
	// 错口令 -> 解密失败
	if _, err := ParseUniversalImportFile(nil, outPath, ImportFormatAuto, "WrongPassphrase"); err == nil {
		t.Fatalf("expected decryption failure with wrong passphrase")
	}
	// 正确口令 -> 完整解密并写入新 Store
	unlockedPrev, err := ParseUniversalImportFile(nil, outPath, ImportFormatAuto, "MigrateVault!2026")
	if err != nil || unlockedPrev.NeedsPassphrase || len(unlockedPrev.Items) != 2 || len(unlockedPrev.Tunnels) != 1 {
		t.Fatalf("expected unlocked vault preview, got %+v err=%v", unlockedPrev, err)
	}

	dstStore, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer dstStore.Close()

	impRes, err := ApplyImportPreview(dstStore, unlockedPrev, DuplicateSkip)
	if err != nil {
		t.Fatalf("ApplyImportPreview failed: %v", err)
	}
	if impRes.HostsImported != 2 || impRes.FoldersCreated != 2 || impRes.TunnelsImported != 1 {
		t.Fatalf("unexpected import result: %+v", impRes)
	}

	restoredHosts, _ := dstStore.ListHosts()
	var restoredGPU, restoredBastion HostProfile
	for _, h := range restoredHosts {
		if h.Name == "prod-gpu-01" {
			restoredGPU = h
		}
		if h.Name == "bastion-edge" {
			restoredBastion = h
		}
	}
	if restoredGPU.Password != secretPwd || restoredGPU.Passphrase != secretPhrase || restoredGPU.JumpHostID != restoredBastion.ID {
		t.Fatalf("restored GPU host mismatch: pass=%q phrase=%q jump=%q wantJump=%q",
			restoredGPU.Password, restoredGPU.Passphrase, restoredGPU.JumpHostID, restoredBastion.ID)
	}
}

func TestDuplicateMergePolicies(t *testing.T) {
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	orig, err := store.SaveHost(HostProfile{
		Name:     "prod-01",
		Host:     "10.0.0.1",
		Port:     22,
		User:     "root",
		AuthType: AuthPassword,
		Password: "KeepExistingPassword!",
		Notes:    "old note",
	})
	if err != nil {
		t.Fatal(err)
	}

	existing, _ := store.ListHosts()
	// 导入同名主机但端口升级为 2222、无密码字段
	incoming := "ssh://root@10.0.0.1:2222?note=new-note#prod-01\n"
	prev, err := ParseUniversalImport(existing, incoming, "paste", ImportFormatAuto, "")
	if err != nil || prev.DuplicateCount != 1 || !prev.Items[0].Duplicate {
		t.Fatalf("expected 1 duplicate detected, got %+v err=%v", prev, err)
	}

	// 策略 1：跳过重复
	rSkip, err := ApplyImportPreview(store, prev, DuplicateSkip)
	if err != nil || rSkip.HostsSkipped != 1 || rSkip.HostsImported != 0 {
		t.Fatalf("DuplicateSkip mismatch: %+v err=%v", rSkip, err)
	}

	// 策略 2：覆盖更新（保留原有加密密码，同时更新端口与备注）
	rOver, err := ApplyImportPreview(store, prev, DuplicateOverwrite)
	if err != nil || rOver.HostsUpdated != 1 {
		t.Fatalf("DuplicateOverwrite mismatch: %+v err=%v", rOver, err)
	}
	gotOver, _, _ := store.GetHost(orig.ID)
	if gotOver.Port != 2222 || gotOver.Notes != "new-note" || gotOver.Password != "KeepExistingPassword!" {
		t.Fatalf("overwrite did not preserve existing password or update port/notes: %+v", gotOver)
	}

	// 策略 3：保留副本（生成 prod-01 (2)）
	rBoth, err := ApplyImportPreview(store, prev, DuplicateKeepBoth)
	if err != nil || rBoth.HostsImported != 1 {
		t.Fatalf("DuplicateKeepBoth mismatch: %+v err=%v", rBoth, err)
	}
	all, _ := store.ListHosts()
	if len(all) != 2 {
		t.Fatalf("expected 2 hosts after keep_both, got %d", len(all))
	}
}
