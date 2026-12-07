package sshcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	xunicode "golang.org/x/text/encoding/unicode"
)

func TestUniversalImportDetectionAndAllFormats(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func TestDecodeImportBytesMultiEncodingAndDBSanitize(t *testing.T) {
	t.Parallel()

	gbkText := "[Bookmarks_1]\r\nSubRep=生产集群\\华东机房\r\n主力节点=#109#0%10.1.2.3%22%root\r\n"
	gbkBytes, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(gbkText))
	if err != nil {
		t.Fatalf("encode GB18030 failed: %v", err)
	}
	decGBK, encGBK := DecodeImportBytes(gbkBytes)
	if encGBK != "GB18030" || decGBK != gbkText {
		t.Fatalf("GB18030 decode mismatch: enc=%q got=%q want=%q", encGBK, decGBK, gbkText)
	}

	utf16Text := "Windows Registry Editor Version 5.00\r\n[HKEY_CURRENT_USER\\Software\\SimonTatham\\PuTTY\\Sessions\\中文主机]\r\n"
	utf16LE, err := xunicode.UTF16(xunicode.LittleEndian, xunicode.UseBOM).NewEncoder().Bytes([]byte(utf16Text))
	if err != nil {
		t.Fatalf("encode UTF-16LE failed: %v", err)
	}
	decU16, encU16 := DecodeImportBytes(utf16LE)
	if encU16 != "UTF-16 LE" || decU16 != utf16Text {
		t.Fatalf("UTF-16 LE decode mismatch: enc=%q got=%q", encU16, decU16)
	}

	sjisText := "本番サーバー=10.0.0.1"
	sjisBytes, err := japanese.ShiftJIS.NewEncoder().Bytes([]byte(sjisText))
	if err != nil {
		t.Fatalf("encode Shift_JIS failed: %v", err)
	}
	decSJIS, encSJIS := DecodeImportBytes(sjisBytes)
	if encSJIS != "Shift_JIS" || decSJIS != sjisText {
		t.Fatalf("Shift_JIS decode mismatch: enc=%q got=%q", encSJIS, decSJIS)
	}

	krText := "운영서버=10.0.0.2"
	krBytes, err := korean.EUCKR.NewEncoder().Bytes([]byte(krText))
	if err != nil {
		t.Fatalf("encode EUC-KR failed: %v", err)
	}
	decKR, encKR := decodeImportBytesWithPreferred(krBytes, "EUC-KR")
	if encKR != "EUC-KR" || decKR != krText {
		t.Fatalf("EUC-KR decode mismatch: enc=%q got=%q", encKR, decKR)
	}

	big5Text := "繁體測試機房=10.0.0.3"
	big5Bytes, err := traditionalchinese.Big5.NewEncoder().Bytes([]byte(big5Text))
	if err != nil {
		t.Fatalf("encode Big5 failed: %v", err)
	}
	decBig5, encBig5 := decodeImportBytesWithPreferred(big5Bytes, "Big5")
	if encBig5 != "Big5" || decBig5 != big5Text {
		t.Fatalf("Big5 decode mismatch: enc=%q got=%q", encBig5, decBig5)
	}

	win1252Text := "Café München server"
	w1252Bytes, err := charmap.Windows1252.NewEncoder().Bytes([]byte(win1252Text))
	if err != nil {
		t.Fatalf("encode Windows-1252 failed: %v", err)
	}
	decW1252, encW1252 := DecodeImportBytes(w1252Bytes)
	if encW1252 != "Windows-1252" || decW1252 != win1252Text {
		t.Fatalf("Windows-1252 decode mismatch: enc=%q got=%q", encW1252, decW1252)
	}

	// Turso 写库层对裸非法 UTF-8 与 NUL 字节进行安全净化，不再报 turso: API misuse
	store, err := OpenStore(filepath.Join(t.TempDir(), "sanitize_mvcc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	badFolderName := string([]byte{'b', 'a', 'd', 0x00, 0xC9, 0xFA})
	if _, err := store.SaveFolder(Folder{Name: badFolderName}); err != nil {
		t.Fatalf("SaveFolder with invalid UTF-8 bytes must not fail: %v", err)
	}
	if _, err := store.SaveHost(HostProfile{
		Name: badFolderName,
		Host: "10.0.0.55",
		Port: 22,
		User: "root",
	}); err != nil {
		t.Fatalf("SaveHost with invalid UTF-8 bytes must not fail: %v", err)
	}
}

func TestMobaXtermGBKMultiProtocolAndProtocolFilter(t *testing.T) {
	t.Parallel()
	mobaUTF8 := strings.Join([]string{
		"[Bookmarks]",
		"SubRep=",
		"ImgNum=42",
		"",
		"[Bookmarks_1]",
		`SubRep=核心生产\Linux节点`,
		"ImgNum=41",
		"主力网关__PIPE__01=#109#0%10.10.1.1%22%deploy%%-1%-1%%%%%0%0%0%~/.ssh/id_prod%%-1%0%0%0%%1080%%0%0%1#MobaFont#0# #-1",
		"交换机Telnet=#98#1%10.10.1.2%23%admin%%-1%-1#MobaFont#0# #-1",
		"串口控制台=#131#8%COM5%115200%3%0%0%1%2#MobaFont#0# #-1",
		"",
		"[Bookmarks_2]",
		`SubRep=办公桌面\Windows主机`,
		"ImgNum=41",
		`财务远程桌面=#91#4%10.20.0.8%63333%CORP\admin%-1%0%0%0%-1%-1%0%-1#MobaFont#0# #-1`,
		"",
		"[Bookmarks_3]",
		`SubRep=预留空目录`,
		"ImgNum=41",
		"",
		"[Bookmarks_4]",
		`SubRep=仅本地Shell目录`,
		"ImgNum=41",
		"本地终端=#109#10%bash%0#MobaFont#0# #-1",
	}, "\r\n")

	gbkBytes, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(mobaUTF8))
	if err != nil {
		t.Fatalf("encode GB18030 failed: %v", err)
	}
	tmpPath := filepath.Join(t.TempDir(), "MobaXterm Sessions.mxtsessions")
	if err := os.WriteFile(tmpPath, gbkBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	prev, err := ParseUniversalImportFile(nil, tmpPath, ImportFormatAuto, "")
	if err != nil {
		t.Fatalf("ParseUniversalImportFile failed: %v", err)
	}
	if prev.DetectedFormat != ImportFormatMobaXterm {
		t.Fatalf("expected mobaxterm format, got %s", prev.DetectedFormat)
	}
	if prev.DetectedEncoding != "GB18030" {
		t.Fatalf("expected GB18030 encoding, got %q", prev.DetectedEncoding)
	}
	if len(prev.Items) != 4 {
		t.Fatalf("expected 4 multi-protocol items (SSH/Telnet/Serial/RDP), got %d: %+v", len(prev.Items), prev.Items)
	}
	counts := ImportPreviewProtocolCounts(prev)
	if counts[ProtocolSSH] != 1 || counts[ProtocolTelnet] != 1 || counts[ProtocolSerial] != 1 || counts[ProtocolRDP] != 1 {
		t.Fatalf("unexpected protocol counts: %+v", counts)
	}
	// 不支持协议的「仅本地Shell目录」不得生成空分组，真正空目录「预留空目录」应保留
	for _, fp := range prev.Folders {
		if strings.Contains(fp, "仅本地Shell目录") {
			t.Fatalf("unsupported-only folder should not be included: %v", prev.Folders)
		}
	}

	// 1. 按协议筛选：只保留 SSH，自动剔除仅 RDP 的「办公桌面/Windows主机」空分组
	sshOnly := FilterImportPreviewByProtocols(prev, map[HostProtocol]bool{ProtocolSSH: true})
	if len(sshOnly.Items) != 1 || sshOnly.Items[0].Profile.Name != "主力网关|01" {
		t.Fatalf("unexpected sshOnly items: %+v", sshOnly.Items)
	}
	for _, fp := range sshOnly.Folders {
		if strings.Contains(fp, "办公桌面") || strings.Contains(fp, "Windows主机") {
			t.Fatalf("deselected RDP folder leaked into sshOnly folders: %v", sshOnly.Folders)
		}
	}

	// 2. 全量写入真实 Turso MVCC 文件库并验证字段与中文无损
	store, err := OpenStore(filepath.Join(t.TempDir(), "moba_mvcc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	res, err := ApplyImportPreview(store, prev, DuplicateSkip)
	if err != nil {
		t.Fatalf("ApplyImportPreview failed: %v", err)
	}
	if res.HostsImported != 4 || len(res.Warnings) != 0 {
		t.Fatalf("unexpected import result: %+v", res)
	}
	hosts, err := store.ListHosts()
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 4 {
		t.Fatalf("expected 4 hosts stored, got %d", len(hosts))
	}
	var gotRDP HostProfile
	for _, h := range hosts {
		if h.Protocol == ProtocolRDP {
			gotRDP = h
		}
	}
	if gotRDP.Name != "财务远程桌面" || gotRDP.Host != "10.20.0.8" || gotRDP.Port != 63333 || gotRDP.User != "admin" || gotRDP.ProtocolCfg.RDP == nil || gotRDP.ProtocolCfg.RDP.Domain != "CORP" {
		t.Fatalf("unexpected imported RDP host: %+v", gotRDP)
	}
}

func TestImportNormalizesEffectiveUserBeforeDedup(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(filepath.Join(t.TempDir(), "norm_dedup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	prev, err := ParseUniversalImport(nil, "[Bookmarks]\nSubRep=\nA=#109#0%192.0.2.1%22%\nB=#109#0%192.0.2.1%22%root\n", "moba", ImportFormatMobaXterm, "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := ApplyImportPreview(store, prev, DuplicateSkip)
	if err != nil {
		t.Fatal(err)
	}
	hosts, err := store.ListHosts()
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 1 || res.HostsImported != 1 || res.HostsSkipped != 1 {
		t.Fatalf("expected empty-user and explicit root to deduplicate to 1 host, got hosts=%d added=%d skipped=%d", len(hosts), res.HostsImported, res.HostsSkipped)
	}
	if hosts[0].User != "root" {
		t.Fatalf("expected stored SSH user normalized to root, got %q", hosts[0].User)
	}

	// 预览阶段对比库中已有 root@192.0.2.1:22 时，空用户名条目也应标记为重复
	prev2, err := ParseUniversalImport(hosts, "[Bookmarks]\nSubRep=\nC=#109#0%192.0.2.1%22%\n", "moba", ImportFormatMobaXterm, "")
	if err != nil {
		t.Fatal(err)
	}
	if prev2.DuplicateCount != 1 || len(prev2.Items) != 1 || !prev2.Items[0].Duplicate {
		t.Fatalf("expected empty-user SSH preview item marked duplicate against existing root host: %+v", prev2)
	}
}

func TestImportRDPDedupIncludesDomain(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(filepath.Join(t.TempDir(), "rdp_domain.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	input := "[Bookmarks]\nSubRep=\nDomainA=#91#4%192.0.2.9%3389%ALPHA\\admin\nDomainB=#91#4%192.0.2.9%3389%BETA\\admin\nLocalAdmin=#91#4%192.0.2.9%3389%admin\n"
	prev, err := ParseUniversalImport(nil, input, "moba", ImportFormatMobaXterm, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Items) != 3 {
		t.Fatalf("expected 3 RDP items, got %d", len(prev.Items))
	}
	res, err := ApplyImportPreview(store, prev, DuplicateSkip)
	if err != nil {
		t.Fatal(err)
	}
	hosts, err := store.ListHosts()
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 3 || res.HostsImported != 3 || res.HostsSkipped != 0 {
		t.Fatalf("expected distinct RDP domains kept separate, got hosts=%d added=%d skipped=%d", len(hosts), res.HostsImported, res.HostsSkipped)
	}

	// 覆盖策略下再次导入同批次，3 条不同域仍保持独立更新，不互相覆盖
	res2, err := ApplyImportPreview(store, prev, DuplicateOverwrite)
	if err != nil {
		t.Fatal(err)
	}
	hosts2, err := store.ListHosts()
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts2) != 3 || res2.HostsUpdated != 3 {
		t.Fatalf("expected overwrite to preserve 3 distinct RDP domain hosts, got hosts=%d updated=%d", len(hosts2), res2.HostsUpdated)
	}

	// MobaXterm 导出往返应保留 RDP.Domain
	exp, err := ExportFromStore(store, ExportOptions{Format: ExportFormatMobaXterm})
	if err != nil {
		t.Fatal(err)
	}
	roundPrev, err := ParseUniversalImport(nil, exp.Content, "export.mxtsessions", ImportFormatAuto, "")
	if err != nil || len(roundPrev.Items) != 3 {
		t.Fatalf("expected 3 RDP hosts after MobaXterm round-trip, got len=%d err=%v", len(roundPrev.Items), err)
	}
	seenDomains := map[string]bool{}
	for _, it := range roundPrev.Items {
		if it.Profile.ProtocolCfg.RDP != nil {
			seenDomains[it.Profile.ProtocolCfg.RDP.Domain] = true
		}
	}
	if !seenDomains["ALPHA"] || !seenDomains["BETA"] || !seenDomains[""] {
		t.Fatalf("expected ALPHA, BETA, and empty domain preserved, got %+v", seenDomains)
	}
}

func TestImportInvalidRecordDoesNotPolluteDedupIndex(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(filepath.Join(t.TempDir(), "invalid_first.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	prev, err := ParseUniversalImport(nil, `[{"name":"same","host":"\u0000"},{"name":"same","host":"192.0.2.5"}]`, "json", ImportFormatGenericJSON, "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := ApplyImportPreview(store, prev, DuplicateSkip)
	if err != nil {
		t.Fatal(err)
	}
	hosts, err := store.ListHosts()
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 1 || res.HostsImported != 1 || res.HostsSkipped != 0 || len(res.Warnings) != 1 {
		t.Fatalf("expected invalid record to warn without blocking valid duplicate: hosts=%d added=%d skipped=%d warnings=%d",
			len(hosts), res.HostsImported, res.HostsSkipped, len(res.Warnings))
	}
	if hosts[0].Host != "192.0.2.5" || hosts[0].Name != "same" {
		t.Fatalf("unexpected saved host: %+v", hosts[0])
	}
}

func TestMobaXtermSerialPortFieldLayouts(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		spec     string
		wantPort string
		wantBaud int
		wantData int
		wantStop int
		wantPar  string
		wantFlow string
	}{
		{
			name:     "v23_1_standard_fields8_com1",
			spec:     "#131#8%1%115200%3%0%0%1%2%COM1%0#MobaFont#0# #-1",
			wantPort: "COM1",
			wantBaud: 115200,
			wantData: 8,
			wantStop: 1,
			wantPar:  "none",
			wantFlow: "xonxoff",
		},
		{
			name:     "v23_1_with_usb_description",
			spec:     "#131#8%1%9600%2%2%2%2%2%COM12 (USB-SERIAL CH340)%0#MobaFont#0# #-1",
			wantPort: "COM12",
			wantBaud: 9600,
			wantData: 7,
			wantStop: 2,
			wantPar:  "even",
			wantFlow: "rtscts",
		},
		{
			name:     "legacy_fields1_com5",
			spec:     "#131#8%COM5%115200%3%0%0%0%2#MobaFont#0# #-1",
			wantPort: "COM5",
			wantBaud: 115200,
			wantData: 8,
			wantStop: 1,
			wantPar:  "none",
			wantFlow: "none",
		},
		{
			name:     "numeric_index_only_com3",
			spec:     "#131#8%3%57600%3%0%1%0%2#MobaFont#0# #-1",
			wantPort: "COM3",
			wantBaud: 57600,
			wantData: 8,
			wantStop: 1,
			wantPar:  "odd",
			wantFlow: "none",
		},
		{
			name:     "posix_tty_device",
			spec:     "#131#8%1%115200%3%0%0%0%2%/dev/ttyUSB0%0#MobaFont#0# #-1",
			wantPort: "/dev/ttyUSB0",
			wantBaud: 115200,
			wantData: 8,
			wantStop: 1,
			wantPar:  "none",
			wantFlow: "none",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prof, ok := parseMobaXtermEntry(tc.name, tc.spec)
			if !ok || prof.Protocol != ProtocolSerial || prof.ProtocolCfg.Serial == nil {
				t.Fatalf("failed to parse serial spec %q: ok=%v prof=%+v", tc.spec, ok, prof)
			}
			sc := prof.ProtocolCfg.Serial
			if sc.PortName != tc.wantPort || prof.Host != tc.wantPort || sc.BaudRate != tc.wantBaud ||
				sc.DataBits != tc.wantData || sc.StopBits != tc.wantStop || sc.Parity != tc.wantPar || sc.FlowControl != tc.wantFlow {
				t.Fatalf("serial mismatch: got %+v (host=%q), want port=%q baud=%d data=%d stop=%d parity=%q flow=%q",
					sc, prof.Host, tc.wantPort, tc.wantBaud, tc.wantData, tc.wantStop, tc.wantPar, tc.wantFlow)
			}
		})
	}
}

func TestImportCrossDeviceDockerDedupAfterRename(t *testing.T) {
	t.Parallel()
	src, err := OpenStore(filepath.Join(t.TempDir(), "src.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()

	srcSSH, err := src.SaveHost(HostProfile{Name: "remote_ssh", Host: "192.0.2.20", User: "root"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.SaveHost(HostProfile{
		Name:        "original_container",
		Protocol:    ProtocolDocker,
		Host:        "app",
		ProtocolCfg: ProtocolConfig{Exec: &ExecTargetConfig{SSHHostID: srcSSH.ID, Container: "app"}},
	}); err != nil {
		t.Fatal(err)
	}

	exp, err := ExportFromStore(src, ExportOptions{Format: ExportFormatAgentDeckJSON})
	if err != nil {
		t.Fatal(err)
	}
	prev, err := ParseUniversalImport(nil, exp.Content, "backup.json", ImportFormatAuto, "")
	if err != nil {
		t.Fatal(err)
	}

	dst, err := OpenStore(filepath.Join(t.TempDir(), "dst.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()

	if _, err := ApplyImportPreview(dst, prev, DuplicateSkip); err != nil {
		t.Fatal(err)
	}
	hosts, err := dst.ListHosts()
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hosts {
		if h.Protocol == ProtocolDocker {
			h.Name = "locally_renamed_container"
			if _, err := dst.SaveHost(h); err != nil {
				t.Fatal(err)
			}
		}
	}

	// 预览与再次导入都应通过跨设备重映射后的宿主机 ID 识别出重复容器（即使容器在备份中排在宿主机之前）
	existingNow, err := dst.ListHostsMeta()
	if err != nil {
		t.Fatal(err)
	}
	prevAgain, err := ParseUniversalImport(existingNow, exp.Content, "backup.json", ImportFormatAuto, "")
	if err != nil {
		t.Fatal(err)
	}
	if prevAgain.DuplicateCount != 2 {
		t.Fatalf("expected both SSH host and renamed Docker container marked duplicate in preview, got dup=%d items=%+v", prevAgain.DuplicateCount, prevAgain.Items)
	}
	// 反序摆放（Docker 在 SSH 宿主机之前）再提交，依然不得重复入库
	reversed := prevAgain
	reversed.Items = append([]ParsedHostItem(nil), prevAgain.Items...)
	for i, j := 0, len(reversed.Items)-1; i < j; i, j = i+1, j-1 {
		reversed.Items[i], reversed.Items[j] = reversed.Items[j], reversed.Items[i]
	}
	res, err := ApplyImportPreview(dst, reversed, DuplicateSkip)
	if err != nil {
		t.Fatal(err)
	}
	hostsAfter, err := dst.ListHosts()
	if err != nil {
		t.Fatal(err)
	}
	containers := 0
	for _, h := range hostsAfter {
		if h.Protocol == ProtocolDocker {
			containers++
		}
	}
	if containers != 1 || res.HostsImported != 0 || res.HostsSkipped != 2 {
		t.Fatalf("expected renamed remote container deduplicated across devices: containers=%d imported=%d skipped=%d", containers, res.HostsImported, res.HostsSkipped)
	}
}

func TestImportBatchDuplicateOverwritePreservesSortOrder(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(filepath.Join(t.TempDir(), "order.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.SaveHost(HostProfile{Name: "previous_host", Host: "192.0.2.10", SortOrder: 10}); err != nil {
		t.Fatal(err)
	}
	prev, err := ParseUniversalImport(nil, "[Bookmarks]\nSubRep=\nrepeated=#109#0%192.0.2.11%22%root\nrepeated=#109#0%192.0.2.11%22%root\n", "moba", ImportFormatMobaXterm, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyImportPreview(st, prev, DuplicateOverwrite); err != nil {
		t.Fatal(err)
	}
	hosts, err := st.ListHosts()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, h := range hosts {
		if h.Name == "repeated" {
			found = true
			if h.SortOrder <= 10 {
				t.Fatalf("expected overwrite to preserve allocated sort_order > 10, got %d", h.SortOrder)
			}
		}
	}
	if !found {
		t.Fatalf("expected repeated host saved")
	}
}

func TestImportCommitWarningsSeparatedFromParseWarnings(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(filepath.Join(t.TempDir(), "warns.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	prev := ImportPreview{
		DetectedFormat: ImportFormatGenericJSON,
		Warnings:       []string{"parse-stage warning"},
		Items: []ParsedHostItem{
			{Profile: HostProfile{Name: "bad_host", Host: "\x00"}},
		},
	}
	res, err := ApplyImportPreview(st, prev, DuplicateSkip)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.CommitWarnings) != 1 || len(res.Warnings) != 2 {
		t.Fatalf("expected 1 commit warning and 2 total warnings, got commit=%v total=%v", res.CommitWarnings, res.Warnings)
	}
	if strings.Contains(res.CommitWarnings[0], "parse-stage") {
		t.Fatalf("parse warning leaked into CommitWarnings: %v", res.CommitWarnings)
	}
}

func TestImportedFoldersDefaultCollapsedWhileBackupRestoresExpandedState(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(filepath.Join(t.TempDir(), "collapse.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// 1. 手动新建分组仍保持默认展开
	manualFld, err := st.SaveFolder(Folder{Name: "ManualGroup"})
	if err != nil {
		t.Fatalf("SaveFolder manual: %v", err)
	}
	if !manualFld.Expanded {
		t.Fatalf("expected manually created folder to stay expanded by default")
	}

	// 2. MobaXterm 导入新建的多级分组全部默认收起
	mobaText := strings.Join([]string{
		"[Bookmarks]",
		"SubRep=",
		"ImgNum=42",
		"[Bookmarks_1]",
		`SubRep=archive\prod\cluster_a`,
		"ImgNum=41",
		"node-01=#109#0%10.0.1.11%22%root%%-1%-1%%%%%0%0%0%%%-1%0%0%0%%1080%%0%0%1#MobaFont#0# #-1",
	}, "\r\n")
	if _, err := ImportMobaXtermText(st, mobaText, "MobaXterm Sessions.mxtsessions"); err != nil {
		t.Fatalf("ImportMobaXtermText: %v", err)
	}
	folders, err := st.ListFoldersMeta()
	if err != nil {
		t.Fatalf("ListFoldersMeta: %v", err)
	}
	importedChecked := 0
	for _, f := range folders {
		if f.ID == manualFld.ID {
			if !f.Expanded {
				t.Fatalf("manual folder should stay expanded")
			}
			continue
		}
		importedChecked++
		if f.Expanded {
			t.Fatalf("expected imported MobaXterm folder %q to default collapsed, got Expanded=true", f.Name)
		}
	}
	if importedChecked != 3 {
		t.Fatalf("expected 3 imported MobaXterm folders, got %d", importedChecked)
	}

	// 3. OpenSSH 导入新建的分组也默认收起
	if _, err := ImportOpenSSHConfigText(st, "Host web-1\n  HostName 10.0.2.20\n  User ubuntu\n", "ssh_config"); err != nil {
		t.Fatalf("ImportOpenSSHConfigText: %v", err)
	}
	foldersAfterSSH, err := st.ListFoldersMeta()
	if err != nil {
		t.Fatalf("ListFoldersMeta after ssh config: %v", err)
	}
	for _, f := range foldersAfterSSH {
		if f.ID != manualFld.ID && f.Expanded {
			t.Fatalf("expected imported OpenSSH folder %q to default collapsed", f.Name)
		}
	}

	// 4. AgentDeck 备份包带 FolderConfigs 时精确恢复原始 Expanded 状态
	dst, err := OpenStore(filepath.Join(t.TempDir(), "backup_restore.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	backupPrev := ImportPreview{
		DetectedFormat: ImportFormatAgentDeckJSON,
		FolderConfigs: []BackupFolder{
			{Path: "ExpandedGrp", Name: "ExpandedGrp", Expanded: true},
			{Path: "CollapsedGrp", Name: "CollapsedGrp", Expanded: false},
		},
		Folders: []string{"ExpandedGrp", "CollapsedGrp"},
	}
	if _, err := ApplyImportPreview(dst, backupPrev, DuplicateSkip); err != nil {
		t.Fatalf("ApplyImportPreview backup: %v", err)
	}
	restored, err := dst.ListFoldersMeta()
	if err != nil {
		t.Fatalf("ListFoldersMeta restored: %v", err)
	}
	byName := map[string]bool{}
	for _, f := range restored {
		byName[f.Name] = f.Expanded
	}
	if !byName["ExpandedGrp"] {
		t.Fatalf("expected backup folder ExpandedGrp to restore Expanded=true")
	}
	if byName["CollapsedGrp"] {
		t.Fatalf("expected backup folder CollapsedGrp to restore Expanded=false")
	}
}
