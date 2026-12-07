package sshcore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFolderBreadcrumbAndCycleProtection(t *testing.T) {
	t.Parallel()
	folders := []Folder{
		{ID: "f-root", ParentID: "", Name: "生产环境"},
		{ID: "f-gpu", ParentID: "f-root", Name: "GPU集群"},
		{ID: "f-h100", ParentID: "f-gpu", Name: "H100专区"},
		{ID: "f-other", ParentID: "", Name: "测试环境"},
	}

	if got := BuildFolderBreadcrumb("f-h100", folders); got != "生产环境 / GPU集群 / H100专区" {
		t.Fatalf("unexpected breadcrumb: %q", got)
	}
	if got := BuildFolderBreadcrumb("f-root", folders); got != "生产环境" {
		t.Fatalf("unexpected root breadcrumb: %q", got)
	}
	if got := BuildFolderBreadcrumb("", folders); got != "" {
		t.Fatalf("expected empty breadcrumb for empty id, got %q", got)
	}

	desc := FolderDescendantSet("f-root", folders)
	if !desc["f-root"] || !desc["f-gpu"] || !desc["f-h100"] || desc["f-other"] {
		t.Fatalf("unexpected descendant set: %+v", desc)
	}

	if !IsFolderCycle("f-root", "f-root", folders) {
		t.Fatalf("expected self move to be cycle")
	}
	if !IsFolderCycle("f-root", "f-h100", folders) {
		t.Fatalf("expected moving parent into grandchild to be cycle")
	}
	if IsFolderCycle("f-h100", "f-other", folders) {
		t.Fatalf("unexpected cycle when moving to sibling branch")
	}
	if IsFolderCycle("f-h100", "", folders) {
		t.Fatalf("moving folder to root should never be a cycle")
	}

	// 损坏成环数据防死循环
	cyclic := []Folder{
		{ID: "c1", ParentID: "c2", Name: "LoopA"},
		{ID: "c2", ParentID: "c1", Name: "LoopB"},
	}
	bc := BuildFolderBreadcrumb("c1", cyclic)
	if bc == "" {
		t.Fatalf("expected non-empty bounded breadcrumb on cyclic folders")
	}
}

func TestResolveEffectiveHostInheritance(t *testing.T) {
	t.Parallel()
	folders := []Folder{
		{
			ID:                "f-prod",
			Name:              "生产环境",
			DefaultEnvTier:    "prod",
			DefaultUser:       "ops",
			DefaultJumpHostID: "ssh-bastion",
			DefaultKeyID:      "key-prod",
			DefaultProxyType:  ProxySOCKS5,
			DefaultProxyHost:  "127.0.0.1",
			DefaultProxyPort:  1080,
			DefaultProxyUser:  "proxyu",
			DefaultProxyPass:  "proxyp",
		},
		{
			ID:             "f-gpu",
			ParentID:       "f-prod",
			Name:           "GPU集群",
			DefaultUser:    "gpuadmin",
			DefaultEnvTier: "staging",
		},
	}

	// 1. 继承开启：近祖先 GPU集群 覆盖 User/EnvTier，远祖先 生产环境 补全 Jump/Key/Proxy，并把空密码的 AuthPassword 转为 AuthKey
	h := HostProfile{
		ID:                    "ssh-1",
		FolderID:              "f-gpu",
		Name:                  "h100-01",
		Host:                  "10.0.1.10",
		AuthType:              AuthPassword,
		InheritFolderDefaults: true,
	}
	eff, info := ResolveEffectiveHost(h, folders)
	if eff.EnvTier != "staging" || info.EnvTierFrom != "GPU集群" {
		t.Fatalf("expected EnvTier from GPU集群, got tier=%q from=%q", eff.EnvTier, info.EnvTierFrom)
	}
	if eff.User != "gpuadmin" || info.UserFrom != "GPU集群" {
		t.Fatalf("expected User from GPU集群, got user=%q from=%q", eff.User, info.UserFrom)
	}
	if eff.JumpHostID != "ssh-bastion" || info.JumpHostFrom != "生产环境" {
		t.Fatalf("expected JumpHost from 生产环境, got jump=%q from=%q", eff.JumpHostID, info.JumpHostFrom)
	}
	if eff.KeyID != "key-prod" || eff.AuthType != AuthKey || info.KeyFrom != "生产环境" {
		t.Fatalf("expected KeyID and AuthKey from 生产环境, got key=%q auth=%q from=%q", eff.KeyID, eff.AuthType, info.KeyFrom)
	}
	if eff.ProxyType != ProxySOCKS5 || eff.ProxyHost != "127.0.0.1" || eff.ProxyPort != 1080 || eff.ProxyPass != "proxyp" || info.ProxyFrom != "生产环境" {
		t.Fatalf("expected Proxy from 生产环境, got %+v info=%+v", eff, info)
	}
	if !info.HasAny() {
		t.Fatalf("expected HasAny() true")
	}

	// 2. 主机显式覆盖字段不被祖先替换，且关闭继承时原样返回
	hExplicit := HostProfile{
		ID:                    "ssh-bastion",
		FolderID:              "f-prod",
		Name:                  "bastion",
		Host:                  "1.2.3.4",
		User:                  "deploy",
		AuthType:              AuthPassword,
		Password:              "explicit-pass",
		InheritFolderDefaults: true,
	}
	eff2, info2 := ResolveEffectiveHost(hExplicit, folders)
	if eff2.User != "deploy" || info2.UserFrom != "" {
		t.Fatalf("explicit user should not be overridden: user=%q from=%q", eff2.User, info2.UserFrom)
	}
	if eff2.JumpHostID != "" {
		t.Fatalf("host must not inherit itself as JumpHostID, got %q", eff2.JumpHostID)
	}
	if eff2.AuthType != AuthPassword {
		t.Fatalf("explicit password auth should stay AuthPassword, got %q", eff2.AuthType)
	}

	hDisabled := h
	hDisabled.InheritFolderDefaults = false
	eff3, info3 := ResolveEffectiveHost(hDisabled, folders)
	if eff3.User != "" || eff3.EnvTier != "" || eff3.KeyID != "" || info3.HasAny() {
		t.Fatalf("disabled inheritance should not apply defaults: eff=%+v info=%+v", eff3, info3)
	}
}

func TestNaturalSortAndCollectRecursive(t *testing.T) {
	t.Parallel()
	folders := []Folder{
		{ID: "f2", ParentID: "f-root", Name: "rack10", SortOrder: 20},
		{ID: "f1", ParentID: "f-root", Name: "rack2", SortOrder: 10},
		{ID: "f-root", ParentID: "", Name: "Prod", SortOrder: 10},
	}
	hosts := []HostProfile{
		{ID: "h1", FolderID: "f-root", Name: "node10", SortOrder: 30, LastUsedAt: 100},
		{ID: "h2", FolderID: "f-root", Name: "node2", SortOrder: 10, LastUsedAt: 500},
		{ID: "h3", FolderID: "f1", Name: "node1", SortOrder: 10, LastUsedAt: 300},
		{ID: "h4", FolderID: "f2", Name: "node20", SortOrder: 10, LastUsedAt: 200},
	}

	sortedAsc := SortHostsSlice(hosts, TreeSortNameAsc, nil)
	gotAsc := []string{sortedAsc[0].Name, sortedAsc[1].Name, sortedAsc[2].Name, sortedAsc[3].Name}
	wantAsc := []string{"node1", "node2", "node10", "node20"}
	for i := range wantAsc {
		if gotAsc[i] != wantAsc[i] {
			t.Fatalf("natural name asc mismatch: got %v want %v", gotAsc, wantAsc)
		}
	}

	sortedDesc := SortHostsSlice(hosts, TreeSortNameDesc, nil)
	if sortedDesc[0].Name != "node20" || sortedDesc[3].Name != "node1" {
		t.Fatalf("natural name desc mismatch: %+v", sortedDesc)
	}

	sortedRecent := SortHostsSlice(hosts, TreeSortRecent, nil)
	if sortedRecent[0].ID != "h2" || sortedRecent[1].ID != "h3" {
		t.Fatalf("recent sort mismatch: %+v", sortedRecent)
	}

	sortedOnline := SortHostsSlice(hosts, TreeSortOnline, map[string]bool{"h4": true, "h1": true})
	if sortedOnline[0].ID != "h1" || sortedOnline[1].ID != "h4" {
		t.Fatalf("online priority sort mismatch: got %s, %s", sortedOnline[0].ID, sortedOnline[1].ID)
	}

	collected := CollectFolderHostsRecursive("f-root", folders, hosts)
	if len(collected) != 4 {
		t.Fatalf("expected 4 hosts collected recursively, got %d", len(collected))
	}
	// f-root 直属主机 (h2:10, h1:30) -> f1 (h3) -> f2 (h4)
	wantOrder := []string{"h2", "h1", "h3", "h4"}
	for i, id := range wantOrder {
		if collected[i].ID != id {
			t.Fatalf("recursive collect order[%d]: got %s want %s", i, collected[i].ID, id)
		}
	}
}

func TestStoreTreeDragReorderBatchMoveDuplicateAndPermanentSort(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	fA, err := store.SaveFolder(Folder{Name: "Folder10"})
	if err != nil {
		t.Fatal(err)
	}
	fB, err := store.SaveFolder(Folder{Name: "Folder2"})
	if err != nil {
		t.Fatal(err)
	}
	fC, err := store.SaveFolder(Folder{ParentID: fA.ID, Name: "SubChild"})
	if err != nil {
		t.Fatal(err)
	}

	// 防成环：禁止把 fA 移入其子节点 fC
	if err := store.MoveAndReorderFolder(fA.ID, fC.ID, "", false); err == nil {
		t.Fatalf("expected cycle error moving folder into descendant")
	}

	// 把 fB 拖到 fA 之前（同级重排 -> 10, 20）
	if err := store.MoveAndReorderFolder(fB.ID, "", fA.ID, false); err != nil {
		t.Fatalf("MoveAndReorderFolder failed: %v", err)
	}
	allFolders, _ := store.ListFolders()
	folderOrd := map[string]int{}
	for _, f := range allFolders {
		folderOrd[f.ID] = f.SortOrder
	}
	if folderOrd[fB.ID] != 10 || folderOrd[fA.ID] != 20 {
		t.Fatalf("expected fB=10, fA=20 after reorder, got %+v", folderOrd)
	}

	// 主机重排、跨目录移动与批量移动
	h1, err := store.SaveHost(HostProfile{
		FolderID:    fA.ID,
		Name:        "srv10",
		Host:        "10.0.0.10",
		Port:        2222,
		User:        "deploy",
		AuthType:    AuthPassword,
		Password:    "SecretPass!1",
		EnableX11:   true,
		Pinned:      true,
		Color:       "#22c55e",
		Protocol:    ProtocolSSH,
		ProtocolCfg: ProtocolConfig{Serial: &SerialConfig{PortName: "COM3", BaudRate: 115200}},
		Tags:        []string{"prod", "gpu"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h2, err := store.SaveHost(HostProfile{FolderID: fA.ID, Name: "srv2", Host: "10.0.0.2", User: "root"})
	if err != nil {
		t.Fatal(err)
	}
	h3, err := store.SaveHost(HostProfile{FolderID: fA.ID, Name: "srv1", Host: "10.0.0.1", User: "root"})
	if err != nil {
		t.Fatal(err)
	}

	// 把 h3 移到 h1 之前
	if err := store.MoveAndReorderHost(h3.ID, fA.ID, h1.ID, false); err != nil {
		t.Fatalf("MoveAndReorderHost failed: %v", err)
	}
	hosts, _ := store.ListHosts()
	hostOrd := map[string]int{}
	for _, h := range hosts {
		hostOrd[h.ID] = h.SortOrder
	}
	if hostOrd[h3.ID] != 10 || hostOrd[h1.ID] != 20 || hostOrd[h2.ID] != 30 {
		t.Fatalf("unexpected host sort order after drag: %+v", hostOrd)
	}

	// 克隆 h1：验证名称追加 " (Copy)"、加密凭据与协议配置完整复制、且紧跟 h1 之后
	cloned, err := store.DuplicateHost(h1.ID)
	if err != nil {
		t.Fatalf("DuplicateHost failed: %v", err)
	}
	if cloned.Name != "srv10 (Copy)" || cloned.Password != "SecretPass!1" || !cloned.EnableX11 || cloned.Color != "#22c55e" {
		t.Fatalf("cloned host mismatch: %+v", cloned)
	}
	if cloned.ProtocolCfg.Serial == nil || cloned.ProtocolCfg.Serial.PortName != "COM3" {
		t.Fatalf("cloned ProtocolCfg mismatch: %+v", cloned.ProtocolCfg)
	}
	hostsAfterDup, _ := store.ListHosts()
	var fAOrder []string
	for _, h := range SortHostsSlice(hostsAfterDup, TreeSortManual, nil) {
		if h.FolderID == fA.ID {
			fAOrder = append(fAOrder, h.ID)
		}
	}
	wantDupOrder := []string{h3.ID, h1.ID, cloned.ID, h2.ID}
	for i, id := range wantDupOrder {
		if fAOrder[i] != id {
			t.Fatalf("expected clone right after original: got %v want %v", fAOrder, wantDupOrder)
		}
	}

	// 批量移动 [h2, h3] 到 fB
	if err := store.MoveHostsToFolder([]string{h2.ID, h3.ID}, fB.ID); err != nil {
		t.Fatalf("MoveHostsToFolder failed: %v", err)
	}
	gotH2, _, _ := store.GetHost(h2.ID)
	gotH3, _, _ := store.GetHost(h3.ID)
	if gotH2.FolderID != fB.ID || gotH3.FolderID != fB.ID || gotH2.SortOrder != 10 || gotH3.SortOrder != 20 {
		t.Fatalf("batch move mismatch: h2=%+v h3=%+v", gotH2, gotH3)
	}

	// 永久排序（自然数字升序）写回 SQLite
	if err := store.ApplyPermanentTreeSort(TreeSortNameAsc); err != nil {
		t.Fatalf("ApplyPermanentTreeSort failed: %v", err)
	}
	reloadedFolders, _ := store.ListFolders()
	var rootNames []string
	for _, f := range reloadedFolders {
		if f.ParentID == "" {
			rootNames = append(rootNames, f.Name)
		}
	}
	if len(rootNames) != 2 || rootNames[0] != "Folder2" || rootNames[1] != "Folder10" {
		t.Fatalf("permanent folder sort failed: %v", rootNames)
	}
	reloadedHosts, _ := store.ListHosts()
	var fBNames []string
	for _, h := range reloadedHosts {
		if h.FolderID == fB.ID {
			fBNames = append(fBNames, h.Name)
		}
	}
	if len(fBNames) != 2 || fBNames[0] != "srv1" || fBNames[1] != "srv2" {
		t.Fatalf("permanent host sort failed: %v", fBNames)
	}
}

func TestMemoryTreeHelpers(t *testing.T) {
	t.Parallel()
	folders := []Folder{
		{ID: "f1", ParentID: "", Name: "Parent", SortOrder: 10},
		{ID: "f2", ParentID: "f1", Name: "Child", SortOrder: 10},
		{ID: "f3", ParentID: "f2", Name: "GrandChild", SortOrder: 10},
	}
	hosts := []HostProfile{
		{ID: "h1", FolderID: "f2", Name: "app-1", Host: "10.0.0.1", Password: "p1", SortOrder: 10},
		{ID: "h2", FolderID: "f2", Name: "app-2", Host: "10.0.0.2", SortOrder: 20},
	}

	if _, err := ReorderFoldersMemory(folders, "f1", "f3", "", false); err == nil {
		t.Fatalf("expected cycle error in ReorderFoldersMemory")
	}
	reorderedF, err := ReorderFoldersMemory(folders, "f3", "", "f1", false)
	if err != nil {
		t.Fatalf("ReorderFoldersMemory failed: %v", err)
	}
	sortedF := SortFoldersSlice(reorderedF, TreeSortManual)
	var rootF []Folder
	for _, f := range sortedF {
		if f.ParentID == "" {
			rootF = append(rootF, f)
		}
	}
	if len(rootF) != 2 || rootF[0].ID != "f3" || rootF[0].SortOrder != 10 || rootF[1].ID != "f1" || rootF[1].SortOrder != 20 {
		t.Fatalf("unexpected memory folder reorder: %+v", rootF)
	}

	reorderedH, err := ReorderHostsMemory(hosts, "h2", "f2", "h1", false)
	if err != nil {
		t.Fatalf("ReorderHostsMemory failed: %v", err)
	}
	sortedH := SortHostsSlice(reorderedH, TreeSortManual, nil)
	if sortedH[0].ID != "h2" || sortedH[1].ID != "h1" {
		t.Fatalf("unexpected memory host reorder: %+v", sortedH)
	}

	dupedHosts, dup, err := DuplicateHostMemory(reorderedH, "h1")
	if err != nil || dup.Name != "app-1 (Copy)" || dup.Password != "p1" || len(dupedHosts) != 3 {
		t.Fatalf("DuplicateHostMemory failed: dup=%+v len=%d err=%v", dup, len(dupedHosts), err)
	}

	// 删除 f2 时，子文件夹 f3 与主机均应提升到 f1
	afterF, afterH := DeleteFolderMemory(folders, hosts, "f2")
	if len(afterF) != 2 {
		t.Fatalf("expected 2 folders after delete, got %d", len(afterF))
	}
	for _, f := range afterF {
		if f.ID == "f3" && f.ParentID != "f1" {
			t.Fatalf("expected child folder promoted to f1, got %q", f.ParentID)
		}
	}
	for _, h := range afterH {
		if h.FolderID != "f1" {
			t.Fatalf("expected host promoted to f1, got %q", h.FolderID)
		}
	}
}

func TestSSHConfigWatcherIncludeDepthAndRefresh(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mainCfg := filepath.Join(dir, "config")
	subA := filepath.Join(confDir, "a.conf")
	subLoop := filepath.Join(confDir, "loop.conf")

	if err := os.WriteFile(mainCfg, []byte(`
Include conf.d/*.conf

Host *
    ServerAliveInterval 30

Host bastion
    HostName 10.1.0.1
    User jump
    Port 2200
    ForwardAgent yes
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subA, []byte(`
Host gpu-01
    HostName 10.1.0.10
    User deploy
    IdentityFile ~/.ssh/id_gpu
    ProxyJump bastion
`), 0o600); err != nil {
		t.Fatal(err)
	}
	// 自循环 Include 不应死循环
	if err := os.WriteFile(subLoop, []byte("Include config\nInclude conf.d/loop.conf\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := NewSSHConfigWatcher(mainCfg)
	hosts, changed, err := w.RefreshIfChanged()
	if err != nil || !changed {
		t.Fatalf("initial RefreshIfChanged failed: changed=%v err=%v", changed, err)
	}
	if len(hosts) != 2 {
		t.Fatalf("expected 2 concrete hosts (ignoring Host *), got %d: %+v", len(hosts), hosts)
	}

	// 未改动再次刷新应命中缓存 changed=false
	_, changed2, err := w.RefreshIfChanged()
	if err != nil || changed2 {
		t.Fatalf("expected unchanged on second poll, got changed=%v err=%v", changed2, err)
	}

	// 新增一个匹配 conf.d/*.conf 的文件，应检测到变化
	subB := filepath.Join(confDir, "b.conf")
	if err := os.WriteFile(subB, []byte("Host edge-02\n  HostName 10.1.0.20\n  Port 2222\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hosts3, changed3, err := w.RefreshIfChanged()
	if err != nil || !changed3 || len(hosts3) != 3 {
		t.Fatalf("expected reload on new included file, got changed=%v len=%d err=%v", changed3, len(hosts3), err)
	}

	// 修改已有文件 mtime/size 应检测到变化
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(subB, []byte("Host edge-02\n  HostName 10.1.0.21\n  Port 2223\n  User ops\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hosts4, changed4, err := w.RefreshIfChanged()
	if err != nil || !changed4 {
		t.Fatalf("expected reload on modified included file, got changed=%v err=%v", changed4, err)
	}
	var edge ExternalSSHConfigHost
	for _, h := range hosts4 {
		if h.Alias == "edge-02" {
			edge = h
		}
	}
	if edge.Host != "10.1.0.21" || edge.Port != 2223 || edge.User != "ops" || edge.SourceFile != subB {
		t.Fatalf("unexpected updated edge host: %+v", edge)
	}

	// 转换为受管 HostProfile
	prof := ConvertExternalSSHConfigToProfile(hosts3[0], "fld-target")
	if prof.FolderID != "fld-target" || prof.Protocol != ProtocolSSH || !prof.InheritFolderDefaults {
		t.Fatalf("unexpected converted profile: %+v", prof)
	}
}

func TestSharedSessionsSanitizedExportAndLoad(t *testing.T) {
	t.Parallel()
	folders := []Folder{
		{
			ID:               "f-team",
			Name:             "AI-Infra",
			DefaultEnvTier:   "prod",
			DefaultProxyType: ProxySOCKS5,
			DefaultProxyHost: "127.0.0.1",
			DefaultProxyPort: 1080,
			DefaultProxyPass: "MUST_NOT_LEAK_PROXY",
		},
	}
	hosts := []HostProfile{
		{
			ID:         "h-team-1",
			FolderID:   "f-team",
			Name:       "train-01",
			Host:       "10.88.0.1",
			Port:       22,
			User:       "ubuntu",
			AuthType:   AuthKeyAndPassword,
			Password:   "MUST_NOT_LEAK_PASS",
			KeyContent: "-----BEGIN PRIVATE KEY-----\nLEAK\n-----END PRIVATE KEY-----",
			Passphrase: "MUST_NOT_LEAK_PHRASE",
			TOTPSecret: "JBSWY3DPEHPK3PXP",
			ProxyPass:  "MUST_NOT_LEAK_HPROXY",
		},
	}

	rawJSON, err := ExportSharedSessionsJSON(folders, hosts, "Infra Catalog")
	if err != nil {
		t.Fatalf("ExportSharedSessionsJSON failed: %v", err)
	}
	text := string(rawJSON)
	for _, secret := range []string{"MUST_NOT_LEAK_PROXY", "MUST_NOT_LEAK_PASS", "BEGIN PRIVATE KEY", "MUST_NOT_LEAK_PHRASE", "JBSWY3DPEHPK3PXP", "MUST_NOT_LEAK_HPROXY"} {
		if strings.Contains(text, secret) {
			t.Fatalf("shared export leaked secret %q", secret)
		}
	}

	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "team_sessions.json")
	if err := os.WriteFile(jsonPath, rawJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	loadedJSON, err := LoadSharedSessionsFile(jsonPath)
	if err != nil {
		t.Fatalf("LoadSharedSessionsFile JSON failed: %v", err)
	}
	if !loadedJSON.ReadOnly || loadedJSON.Name != "Infra Catalog" || len(loadedJSON.Folders) != 1 || len(loadedJSON.Hosts) != 1 {
		t.Fatalf("unexpected loaded JSON catalog: %+v", loadedJSON)
	}

	// YAML 文件即使误含敏感字段也必须被强制清空
	yamlPath := filepath.Join(dir, "team_sessions.yaml")
	yamlBody := `
name: YAML Team
folders:
  - id: f1
    name: SharedProd
    defaultEnvTier: prod
    defaultProxyPass: leak_folder_proxy
hosts:
  - id: h1
    folderId: f1
    name: api-01
    host: 10.99.0.1
    port: 2222
    user: ops
    password: leak_password
    keyContent: leak_key
    passphrase: leak_phrase
    totpSecret: leak_totp
    proxyPass: leak_proxy
`
	if err := os.WriteFile(yamlPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	loadedYAML, err := LoadSharedSessionsFile(yamlPath)
	if err != nil {
		t.Fatalf("LoadSharedSessionsFile YAML failed: %v", err)
	}
	if !loadedYAML.ReadOnly || len(loadedYAML.Folders) != 1 || len(loadedYAML.Hosts) != 1 {
		t.Fatalf("unexpected YAML catalog: %+v", loadedYAML)
	}
	if loadedYAML.Folders[0].DefaultEnvTier != "prod" || loadedYAML.Folders[0].DefaultProxyPass != "" {
		t.Fatalf("YAML folder sanitization mismatch: %+v", loadedYAML.Folders[0])
	}
	yh := loadedYAML.Hosts[0]
	if yh.FolderID != "f1" || yh.Port != 2222 || yh.Password != "" || yh.KeyContent != "" || yh.Passphrase != "" || yh.TOTPSecret != "" || yh.ProxyPass != "" {
		t.Fatalf("YAML host sanitization failed: %+v", yh)
	}
}

func TestMobaXtermExportAndExtendedBackupRoundTrip(t *testing.T) {
	t.Parallel()
	src, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()

	fRoot, err := src.SaveFolder(Folder{
		Name:           "Prod",
		Color:          "#ef4444",
		DefaultEnvTier: "prod",
		DefaultUser:    "deploy",
		SortOrder:      10,
	})
	if err != nil {
		t.Fatal(err)
	}
	fGPU, err := src.SaveFolder(Folder{
		ParentID:  fRoot.ID,
		Name:      "GPU",
		Color:     "#3b82f6",
		SortOrder: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 空文件夹也必须完整保留
	fEmpty, err := src.SaveFolder(Folder{
		ParentID:       fRoot.ID,
		Name:           "EmptyVault",
		DefaultEnvTier: "staging",
		SortOrder:      20,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = fEmpty

	macro, err := src.SaveMacro(MacroRecord{
		Name:        "LoginBastion",
		Category:    "Auth",
		Description: "Auto enter target",
		Steps:       []MacroStep{{Type: MacroStepSendText, Value: "sudo -i", AutoEnter: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	gpuHost, err := src.SaveHost(HostProfile{
		FolderID:              fGPU.ID,
		Name:                  "h100-node",
		Protocol:              ProtocolSSH,
		Host:                  "10.20.30.40",
		Port:                  2222,
		User:                  "deploy",
		AuthType:              AuthKey,
		KeyPath:               "~/.ssh/id_h100",
		EnableX11:             true,
		AutoMacroID:           macro.ID,
		Pinned:                true,
		InheritFolderDefaults: false,
		Color:                 "#10b981",
		SortOrder:             30,
	})
	if err != nil {
		t.Fatal(err)
	}
	serialHost, err := src.SaveHost(HostProfile{
		Name:        "switch-console",
		Protocol:    ProtocolSerial,
		Host:        "COM4",
		ProtocolCfg: ProtocolConfig{Serial: &SerialConfig{PortName: "COM4", BaudRate: 9600, DataBits: 8, StopBits: 1, Parity: "none"}},
		SortOrder:   10,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = serialHost

	if _, err := src.SaveSFTPBookmark(SFTPBookmark{HostID: gpuHost.ID, Name: "Logs", RemotePath: "/var/log/vllm", SortOrder: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.SaveHighlightRule(HighlightRule{ProfileName: "custom", Name: "OOM", Pattern: `CUDA out of memory`, ColorHex: "#ef4444", Bold: true, Enabled: true, SortOrder: 10}); err != nil {
		t.Fatal(err)
	}

	// 1. MobaXterm .mxtsessions 导出与二次解析
	mobaRes, err := ExportFromStore(src, ExportOptions{Format: ExportFormatMobaXterm})
	if err != nil {
		t.Fatalf("MobaXterm export failed: %v", err)
	}
	if !strings.HasSuffix(mobaRes.SuggestedName, ".mxtsessions") {
		t.Fatalf("unexpected suggested name: %s", mobaRes.SuggestedName)
	}
	if !strings.Contains(mobaRes.Content, "[Bookmarks]") || !strings.Contains(mobaRes.Content, `SubRep=Prod\GPU`) || !strings.Contains(mobaRes.Content, `SubRep=Prod\EmptyVault`) {
		t.Fatalf("unexpected MobaXterm content:\n%s", mobaRes.Content)
	}
	mobaPrev, err := ParseUniversalImport(nil, mobaRes.Content, "export.mxtsessions", ImportFormatAuto, "")
	if err != nil || mobaPrev.DetectedFormat != ImportFormatMobaXterm || len(mobaPrev.Items) != 2 {
		t.Fatalf("MobaXterm round-trip parse failed: fmt=%s items=%d err=%v", mobaPrev.DetectedFormat, len(mobaPrev.Items), err)
	}
	foundGPU, foundSerial := false, false
	for _, it := range mobaPrev.Items {
		if it.Profile.Name == "h100-node" && it.FolderPath == "Prod/GPU" && it.Profile.Port == 2222 && it.Profile.KeyPath == "~/.ssh/id_h100" && it.Profile.EffectiveProtocol() == ProtocolSSH {
			foundGPU = true
		}
		if it.Profile.Name == "switch-console" && it.Profile.EffectiveProtocol() == ProtocolSerial && it.Profile.ProtocolCfg.Serial != nil && it.Profile.ProtocolCfg.Serial.PortName == "COM4" && it.Profile.ProtocolCfg.Serial.BaudRate == 9600 {
			foundSerial = true
		}
	}
	if !foundGPU || !foundSerial {
		t.Fatalf("unexpected MobaXterm parsed items: %+v", mobaPrev.Items)
	}

	// 2. 扩展 JSON 备份无损往返到全新 Store
	jsonRes, err := ExportFromStore(src, ExportOptions{Format: ExportFormatAgentDeckJSON, IncludeSecrets: true})
	if err != nil {
		t.Fatalf("JSON backup export failed: %v", err)
	}
	if jsonRes.MacroCount != 1 || jsonRes.BookmarkCount != 1 || jsonRes.HighlightCount != 1 {
		t.Fatalf("unexpected extended counts: %+v", jsonRes)
	}
	var env BackupEnvelope
	if err := json.Unmarshal([]byte(jsonRes.Content), &env); err != nil || env.Payload == nil {
		t.Fatalf("unmarshal backup envelope failed: %v", err)
	}
	if len(env.Payload.FolderConfigs) != 3 {
		t.Fatalf("expected 3 folderConfigs (including empty folder), got %d", len(env.Payload.FolderConfigs))
	}

	dst, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()

	prev, err := ParseUniversalImport(nil, jsonRes.Content, "backup.json", ImportFormatAuto, "")
	if err != nil {
		t.Fatalf("ParseUniversalImport backup failed: %v", err)
	}
	if _, err := ApplyImportPreview(dst, prev, DuplicateSkip); err != nil {
		t.Fatalf("ApplyImportPreview backup failed: %v", err)
	}

	dstFolders, _ := dst.ListFolders()
	if len(dstFolders) != 3 {
		t.Fatalf("expected 3 restored folders including empty folder, got %d", len(dstFolders))
	}
	var foundEmpty Folder
	for _, f := range dstFolders {
		if f.Name == "EmptyVault" {
			foundEmpty = f
		}
	}
	if foundEmpty.DefaultEnvTier != "staging" || foundEmpty.SortOrder != 20 {
		t.Fatalf("empty folder metadata lost: %+v", foundEmpty)
	}

	dstHosts, _ := dst.ListHosts()
	var dstGPU, dstSerial HostProfile
	for _, h := range dstHosts {
		if h.Name == "h100-node" {
			dstGPU = h
		}
		if h.Name == "switch-console" {
			dstSerial = h
		}
	}
	if !dstGPU.EnableX11 || !dstGPU.Pinned || dstGPU.InheritFolderDefaults || dstGPU.Color != "#10b981" || dstGPU.SortOrder != 30 || dstGPU.AutoMacroID == "" {
		t.Fatalf("restored GPU host extended fields mismatch: %+v", dstGPU)
	}
	if dstSerial.Protocol != ProtocolSerial || dstSerial.ProtocolCfg.Serial == nil || dstSerial.ProtocolCfg.Serial.BaudRate != 9600 {
		t.Fatalf("restored Serial host ProtocolCfg mismatch: %+v", dstSerial)
	}
	dstMacros, _ := dst.ListMacros()
	dstBMs, _ := dst.ListSFTPBookmarks("")
	dstHRs, _ := dst.ListHighlightRules()
	if len(dstMacros) != 1 || len(dstBMs) != 1 || len(dstHRs) != 1 {
		t.Fatalf("expected macros/bookmarks/highlights restored: m=%d bm=%d hr=%d", len(dstMacros), len(dstBMs), len(dstHRs))
	}
}

func TestMultiClientImportDetectionAndParsing(t *testing.T) {
	t.Parallel()
	// 1. Xshell (.xsh)
	xsh := `
[SessionInfo]
Version=7.0
Description=Core API node

[CONNECTION]
Host=10.10.1.5
Port=2222
Protocol=SSH

[CONNECTION:AUTHENTICATION]
Method=PublicKey
UserName=deploy
UserKey=~/.ssh/id_xshell

[CONNECTION:SSH]
ForwardAgent=1
X11Forwarding=1
`
	xp, err := ParseUniversalImport(nil, xsh, "prod-api.xsh", ImportFormatAuto, "")
	if err != nil || xp.DetectedFormat != ImportFormatXshell || len(xp.Items) != 1 {
		t.Fatalf("Xshell import failed: fmt=%s len=%d err=%v", xp.DetectedFormat, len(xp.Items), err)
	}
	if xp.Items[0].Profile.Name != "prod-api" || xp.Items[0].Profile.Port != 2222 || xp.Items[0].Profile.User != "deploy" || !xp.Items[0].Profile.ForwardAgent || !xp.Items[0].Profile.EnableX11 {
		t.Fatalf("unexpected Xshell item: %+v", xp.Items[0])
	}

	// 2. PuTTY (.reg)
	puttyReg := `Windows Registry Editor Version 5.00

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\Default%20Settings]
"HostName"=""

[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\Cloud%2FProd%20GPU]
"HostName"="ops@10.20.0.8"
"PortNumber"=dword:000008ae
"Protocol"="ssh"
"PublicKeyFile"="C:\\Users\\ops\\.ssh\\id_putty.ppk"
"AgentFwd"=dword:00000001
"X11Forward"=dword:00000001
"PingIntervalSecs"=dword:0000001e
`
	pp, err := ParseUniversalImport(nil, puttyReg, "putty.reg", ImportFormatAuto, "")
	if err != nil || pp.DetectedFormat != ImportFormatPuTTY || len(pp.Items) != 1 {
		t.Fatalf("PuTTY import failed: fmt=%s len=%d err=%v", pp.DetectedFormat, len(pp.Items), err)
	}
	if pp.Items[0].FolderPath != "Cloud" || pp.Items[0].Profile.Name != "Prod GPU" || pp.Items[0].Profile.Host != "10.20.0.8" || pp.Items[0].Profile.User != "ops" || pp.Items[0].Profile.Port != 2222 || pp.Items[0].Profile.KeyPath != `C:\Users\ops\.ssh\id_putty.ppk` || pp.Items[0].Profile.KeepAliveSec != 30 {
		t.Fatalf("unexpected PuTTY item: %+v", pp.Items[0])
	}

	// 3. Tabby (config.yaml)
	tabbyCfg := `
version: 7
groups:
  - id: grp-prod
    name: Production/GPU
profiles:
  - id: ssh:custom:bastion
    type: ssh
    name: bastion-01
    group: grp-prod
    options:
      host: bastion.example.com
      port: 22
      user: jump
  - id: ssh:custom:gpu
    type: ssh
    name: gpu-01
    group: grp-prod
    options:
      host: 10.30.0.10
      port: 2222
      user: deploy
      privateKeys:
        - ~/.ssh/id_tabby
      jumpHost: ssh:custom:bastion
      agentForward: true
      x11: true
      keepaliveInterval: 30000
      forwardedPorts:
        - type: local
          host: 127.0.0.1
          port: 8080
          targetAddress: 127.0.0.1
          targetPort: 80
`
	tp, err := ParseUniversalImport(nil, tabbyCfg, "config.yaml", ImportFormatAuto, "")
	if err != nil || tp.DetectedFormat != ImportFormatTabby || len(tp.Items) != 2 || len(tp.Tunnels) != 1 {
		t.Fatalf("Tabby import failed: fmt=%s items=%d tunnels=%d err=%v", tp.DetectedFormat, len(tp.Items), len(tp.Tunnels), err)
	}
	if tp.Items[1].FolderPath != "Production/GPU" || tp.Items[1].JumpHostName != "bastion-01" || tp.Items[1].Profile.KeepAliveSec != 30 || !tp.Items[1].Profile.ForwardAgent || !tp.Items[1].Profile.EnableX11 {
		t.Fatalf("unexpected Tabby item 1: %+v", tp.Items[1])
	}

	// 4. FinalShell (JSON)
	finalShell := `[
  {"id": "d1", "name": "Prod", "parent_id": "", "type": "folder"},
  {"id": "d2", "name": "DB", "parent_id": "d1", "type": "folder"},
  {
    "id": "c1",
    "name": "pg-primary",
    "parent_id": "d2",
    "host": "10.40.0.5",
    "port": 22,
    "user_name": "postgres",
    "password": "PgSecret!1",
    "authentication_type": 1,
    "exec_command": "psql",
    "description": "Primary DB"
  }
]`
	fp, err := ParseUniversalImport(nil, finalShell, "finalshell.json", ImportFormatAuto, "")
	if err != nil || fp.DetectedFormat != ImportFormatFinalShell || len(fp.Items) != 1 {
		t.Fatalf("FinalShell import failed: fmt=%s len=%d err=%v", fp.DetectedFormat, len(fp.Items), err)
	}
	if fp.Items[0].FolderPath != "Prod/DB" || fp.Items[0].Profile.User != "postgres" || fp.Items[0].Profile.Password != "PgSecret!1" || fp.Items[0].Profile.StartupCmd != "psql" {
		t.Fatalf("unexpected FinalShell item: %+v", fp.Items[0])
	}

	// 5. SecureCRT (.ini)
	scrt := `S:"Protocol Name"=SSH2
S:"Hostname"=10.50.0.12
D:"[SSH2] Port"=000008ae
S:"Username"=admin
S:"Identity Filename V2"=~/.ssh/id_scrt
D:"Forward Agent"=00000001
D:"Forward X11"=00000001
S:"Firewall Name"=bastion-corp
Z:"Description"=00000001
 Core switch jump
`
	sp, err := ParseUniversalImport(nil, scrt, "core-sw.ini", ImportFormatAuto, "")
	if err != nil || sp.DetectedFormat != ImportFormatSecureCRT || len(sp.Items) != 1 {
		t.Fatalf("SecureCRT import failed: fmt=%s len=%d err=%v", sp.DetectedFormat, len(sp.Items), err)
	}
	if sp.Items[0].Profile.Name != "core-sw" || sp.Items[0].Profile.Port != 2222 || sp.Items[0].Profile.KeyPath != "~/.ssh/id_scrt" || sp.Items[0].JumpHostName != "bastion-corp" || sp.Items[0].Profile.Notes != "Core switch jump" {
		t.Fatalf("unexpected SecureCRT item: %+v", sp.Items[0])
	}

	// 6. WindTerm (user.sessions JSON)
	windTerm := `// WindTerm user.sessions
[
  {
    "session.uuid": "u-gw",
    "session.group": "Cloud>Gateway",
    "session.label": "gw-01",
    "session.protocol": "SSH",
    "session.target": "jump@10.60.0.1",
    "session.port": 22
  },
  {
    "session.uuid": "u-app",
    "session.group": "Cloud>App",
    "session.label": "app-01",
    "session.protocol": "SSH",
    "session.target": "10.60.0.20",
    "session.port": 2200,
    "ssh.user": "ubuntu",
    "ssh.privateKey": "~/.ssh/id_wind",
    "ssh.forwardAgent": true,
    "ssh.jumpServer": "u-gw"
  }
]`
	wp, err := ParseUniversalImport(nil, windTerm, "user.sessions", ImportFormatAuto, "")
	if err != nil || wp.DetectedFormat != ImportFormatWindTerm || len(wp.Items) != 2 {
		t.Fatalf("WindTerm import failed: fmt=%s len=%d err=%v", wp.DetectedFormat, len(wp.Items), err)
	}
	if wp.Items[0].FolderPath != "Cloud/Gateway" || wp.Items[0].Profile.User != "jump" {
		t.Fatalf("unexpected WindTerm item 0: %+v", wp.Items[0])
	}
	if wp.Items[1].FolderPath != "Cloud/App" || wp.Items[1].JumpHostName != "gw-01" || wp.Items[1].Profile.KeyPath != "~/.ssh/id_wind" || !wp.Items[1].Profile.ForwardAgent {
		t.Fatalf("unexpected WindTerm item 1: %+v", wp.Items[1])
	}
}

func TestSharedSessionsSanitizesFreeTextAndEnvVars(t *testing.T) {
	t.Parallel()
	folders := []Folder{
		{
			ID:                  "f-sec",
			Name:                "SecOps",
			DefaultProxyType:    ProxyCommand,
			DefaultProxyPass:    "folder_proxy_pass_secret",
			DefaultProxyCommand: "nc -X connect -x http://fuser:folder_url_secret@127.0.0.1:8080 %h %p",
		},
	}
	hosts := []HostProfile{
		{
			ID:           "h-sec-1",
			FolderID:     "f-sec",
			Name:         "app-01",
			Host:         "10.10.0.1",
			Port:         22,
			User:         "deploy",
			EnvVars:      "TERM=xterm-256color\nSERVICE_TOKEN=review_dummy_secret\nexport MY_AUTH=env_auth_secret\nPROXY_URL=https://alice:env_url_secret@proxy.local:8443\nRAW_GH=ghp_1234567890abcdef",
			ProxyType:    ProxyCommand,
			ProxyCommand: "proxy --password review_dummy_proxy --token=cli_tok_secret -pass 'quoted_cli_pass' && ssh -p 2222 bastion",
			StartupCmd:   "export API_KEY=review_dummy_start; curl -s -u bob:curl_u_secret https://api.example.com; sshpass -p sshpass_secret ssh -p 2222 host",
			Notes:        "Bearer bearer_note_secret\nBasic YWRtaW46c2VjcmV0\nsk-proj-note9999\nAKIAIOSFODNN7EXAMPLE\n-----BEGIN RSA PRIVATE KEY-----\nPEM_NOTE_SECRET_BODY\n-----END RSA PRIVATE KEY-----",
		},
	}

	secrets := []string{
		"folder_proxy_pass_secret",
		"folder_url_secret",
		"review_dummy_secret",
		"env_auth_secret",
		"env_url_secret",
		"ghp_1234567890abcdef",
		"review_dummy_proxy",
		"cli_tok_secret",
		"quoted_cli_pass",
		"review_dummy_start",
		"curl_u_secret",
		"sshpass_secret",
		"bearer_note_secret",
		"YWRtaW46c2VjcmV0",
		"sk-proj-note9999",
		"AKIAIOSFODNN7EXAMPLE",
		"PEM_NOTE_SECRET_BODY",
	}

	rawJSON, err := ExportSharedSessionsJSON(folders, hosts, "Sanitized Team")
	if err != nil {
		t.Fatalf("ExportSharedSessionsJSON failed: %v", err)
	}
	exported := string(rawJSON)
	for _, sec := range secrets {
		if strings.Contains(exported, sec) {
			t.Fatalf("ExportSharedSessionsJSON leaked secret %q in:\n%s", sec, exported)
		}
	}
	// 无害配置与 ssh -p 2222 端口参数必须保留
	for _, keep := range []string{"TERM=xterm-256color", "ssh -p 2222 bastion", "ssh -p 2222 host"} {
		if !strings.Contains(exported, keep) {
			t.Fatalf("expected harmless text %q preserved in:\n%s", keep, exported)
		}
	}

	// 直接喂入未脱敏 JSON/YAML 给 ParseSharedSessionsBytes 也必须全部脱敏
	dirtyYAML := `
name: Dirty Shared
folders:
  - id: f1
    name: Ops
    defaultProxyCommand: "sshpass -p folder_yaml_secret ssh -p 2222 jump"
hosts:
  - id: h1
    folderId: f1
    name: web-01
    host: 10.10.0.2
    user: deploy
    envVars: "LANG=en_US.UTF-8\nSERVICE_TOKEN=review_dummy_secret"
    proxyCommand: "proxy --password review_dummy_proxy"
    startupCmd: "export API_KEY=review_dummy_start"
    notes: "curl --user alice:yaml_user_pass https://x.local"
`
	cat, err := ParseSharedSessionsBytes([]byte(dirtyYAML), "dirty")
	if err != nil {
		t.Fatalf("ParseSharedSessionsBytes failed: %v", err)
	}
	catJSON, _ := json.Marshal(cat)
	catStr := string(catJSON)
	for _, sec := range []string{"folder_yaml_secret", "review_dummy_secret", "review_dummy_proxy", "review_dummy_start", "yaml_user_pass"} {
		if strings.Contains(catStr, sec) {
			t.Fatalf("ParseSharedSessionsBytes leaked secret %q in:\n%s", sec, catStr)
		}
	}
	if !strings.Contains(cat.Hosts[0].EnvVars, "LANG=en_US.UTF-8") || !strings.Contains(cat.Folders[0].DefaultProxyCommand, "ssh -p 2222 jump") {
		t.Fatalf("harmless fields corrupted during ParseSharedSessionsBytes: folder=%+v host=%+v", cat.Folders[0], cat.Hosts[0])
	}
}

func TestSSHConfigWatcherWildcardsIncludeAndProxyJump(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mainCfg := filepath.Join(dir, "config")
	extraCfg := filepath.Join(dir, "extra.conf")

	// 1. 验证 Host * 通配符默认值与 Include 不破坏当前 Host 块
	if err := os.WriteFile(extraCfg, []byte("Port 2222\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainCfg, []byte(`
Host app
    HostName 192.0.2.1
    Include extra.conf
    User deploy

Host web.prod
    HostName 192.0.2.10

Host db.prod
    HostName 192.0.2.11
    ProxyJump none
    ProxyCommand none

Host *.prod !db.prod
    User prodops
    Port 2202
    ProxyJump bastion1, bastion2

Host *
    User fallback
    Port 2299
    ProxyJump global-bastion
    ProxyCommand nc %h %p
`), 0o600); err != nil {
		t.Fatal(err)
	}

	w := NewSSHConfigWatcher(mainCfg)
	hosts, changed, err := w.RefreshIfChanged()
	if err != nil || !changed {
		t.Fatalf("RefreshIfChanged failed: changed=%v err=%v", changed, err)
	}
	byAlias := map[string]ExternalSSHConfigHost{}
	for _, h := range hosts {
		byAlias[h.Alias] = h
	}
	if len(byAlias) != 3 {
		t.Fatalf("expected 3 concrete hosts (app, web.prod, db.prod), got %+v", hosts)
	}

	app := byAlias["app"]
	if app.Host != "192.0.2.1" || app.Port != 2222 || app.User != "deploy" {
		t.Fatalf("app lost post-Include User or conditional Include Port: %+v", app)
	}
	web := byAlias["web.prod"]
	if web.User != "prodops" || web.Port != 2202 || web.ProxyJump != "bastion1, bastion2" {
		t.Fatalf("web.prod wildcard defaults mismatch: %+v", web)
	}
	db := byAlias["db.prod"]
	if db.User != "fallback" || db.Port != 2299 {
		t.Fatalf("db.prod negated wildcard should fall through to Host *, got %+v", db)
	}
	if db.ProxyJump != "" || db.ProxyCommand != "" {
		t.Fatalf("db.prod explicit ProxyJump/ProxyCommand none must block Host * defaults, got %+v", db)
	}

	// 2. 验证纯 Host app + Host * 简单场景（题面精确用例）
	simpleCfg := filepath.Join(dir, "simple_config")
	if err := os.WriteFile(simpleCfg, []byte("Host app\n HostName 192.0.2.1\nHost *\n User deploy\n Port 2222\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sw := NewSSHConfigWatcher(simpleCfg)
	sHosts, _, err := sw.RefreshIfChanged()
	if err != nil || len(sHosts) != 1 || sHosts[0].Host != "192.0.2.1" || sHosts[0].User != "deploy" || sHosts[0].Port != 2222 {
		t.Fatalf("Host * wildcard fallback failed: hosts=%+v err=%v", sHosts, err)
	}

	// 3. 验证 ProxyJump 转换为可执行 ProxyCommand、多跳 -J、注入拦截与已知托管主机 JumpHostID 匹配
	singleProf := ConvertExternalSSHConfigToProfile(ExternalSSHConfigHost{
		Alias:     "app",
		Host:      "192.0.2.1",
		Port:      22,
		User:      "deploy",
		ProxyJump: "bastion",
	}, "fld-1")
	if singleProf.ProxyType != ProxyCommand || singleProf.ProxyCommand != "ssh -W %h:%p bastion" || !strings.Contains(singleProf.Notes, "ProxyJump: bastion") {
		t.Fatalf("single-hop ProxyJump conversion mismatch: %+v", singleProf)
	}

	multiProf := ConvertExternalSSHConfigToProfile(ExternalSSHConfigHost{
		Alias:     "app",
		Host:      "192.0.2.1",
		Port:      22,
		ProxyJump: "hop1, hop2, hop3",
	}, "")
	if multiProf.ProxyType != ProxyCommand || multiProf.ProxyCommand != "ssh -J hop1,hop2 -W %h:%p hop3" {
		t.Fatalf("multi-hop ProxyJump conversion mismatch: %+v", multiProf)
	}

	unsafeProf := ConvertExternalSSHConfigToProfile(ExternalSSHConfigHost{
		Alias:     "app",
		Host:      "192.0.2.1",
		ProxyJump: "bastion;rm -rf /",
	}, "")
	if unsafeProf.ProxyType != ProxyNone || unsafeProf.ProxyCommand != "" {
		t.Fatalf("unsafe ProxyJump metacharacters must be rejected, got %+v", unsafeProf)
	}

	known := []HostProfile{{ID: "ssh-bastion-id", Name: "Bastion", Host: "10.0.0.1"}}
	matchedProf := ConvertExternalSSHConfigToProfileWithHosts(ExternalSSHConfigHost{
		Alias:     "app",
		Host:      "192.0.2.1",
		ProxyJump: "bastion",
	}, "fld-1", known)
	if matchedProf.JumpHostID != "ssh-bastion-id" || matchedProf.ProxyType != ProxyNone || matchedProf.ProxyCommand != "" {
		t.Fatalf("expected known host ProxyJump to bind JumpHostID, got %+v", matchedProf)
	}
	unmatchedProf := ConvertExternalSSHConfigToProfileWithHosts(ExternalSSHConfigHost{
		Alias:     "app",
		Host:      "192.0.2.1",
		ProxyJump: "other-bastion",
	}, "fld-1", known)
	if unmatchedProf.JumpHostID != "" || unmatchedProf.ProxyType != ProxyCommand || unmatchedProf.ProxyCommand != "ssh -W %h:%p other-bastion" {
		t.Fatalf("expected unmatched ProxyJump to fall back to ProxyCommand, got %+v", unmatchedProf)
	}
}

func TestPermanentTreeSortOnlinePriority(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	f, err := store.SaveFolder(Folder{Name: "Cluster"})
	if err != nil {
		t.Fatal(err)
	}
	hA, err := store.SaveHost(HostProfile{FolderID: f.ID, Name: "a-offline", Host: "10.0.0.1", User: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	hZ, err := store.SaveHost(HostProfile{FolderID: f.ID, Name: "z-online", Host: "10.0.0.2", User: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	hB, err := store.SaveHost(HostProfile{FolderID: f.ID, Name: "b-online", Host: "10.0.0.3", User: "ops"})
	if err != nil {
		t.Fatal(err)
	}

	online := map[string]bool{hZ.ID: true, hB.ID: true}
	if err := store.ApplyPermanentTreeSort(TreeSortOnline, online); err != nil {
		t.Fatalf("ApplyPermanentTreeSort(TreeSortOnline, online) failed: %v", err)
	}
	reloaded, err := store.ListHosts()
	if err != nil {
		t.Fatal(err)
	}
	sorted := SortHostsSlice(reloaded, TreeSortManual, nil)
	got := []string{sorted[0].Name, sorted[1].Name, sorted[2].Name}
	want := []string{"b-online", "z-online", "a-offline"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("permanent online sort order mismatch: got %v want %v", got, want)
	}
	_ = hA
}

func TestDeepFolderHierarchyBeyond64Levels(t *testing.T) {
	t.Parallel()
	const depth = 75
	folders := make([]Folder, depth)
	for i := 0; i < depth; i++ {
		pid := ""
		if i > 0 {
			pid = "f-" + strconv.Itoa(i-1)
		}
		f := Folder{
			ID:       "f-" + strconv.Itoa(i),
			ParentID: pid,
			Name:     "lvl" + strconv.Itoa(i),
		}
		if i == 0 {
			f.DefaultUser = "deepuser"
			f.DefaultEnvTier = "prod"
		}
		folders[i] = f
	}

	leafID := "f-" + strconv.Itoa(depth-1)
	bc := BuildFolderBreadcrumb(leafID, folders)
	if strings.Count(bc, " / ") != depth-1 || !strings.HasPrefix(bc, "lvl0 / ") || !strings.HasSuffix(bc, " / lvl74") {
		t.Fatalf("deep folder breadcrumb truncated: segments=%d bc=%q", strings.Count(bc, " / ")+1, bc)
	}
	if !IsFolderCycle("f-0", leafID, folders) {
		t.Fatalf("expected moving root into depth-75 leaf to detect cycle")
	}
	if IsFolderCycle(leafID, "f-0", folders) {
		t.Fatalf("moving leaf under root should not be a cycle")
	}
	desc := FolderDescendantSet("f-0", folders)
	if len(desc) != depth {
		t.Fatalf("expected %d descendants, got %d", depth, len(desc))
	}

	eff, info := ResolveEffectiveHost(HostProfile{
		ID:                    "h-deep",
		FolderID:              leafID,
		Name:                  "deep-node",
		Host:                  "10.0.75.1",
		InheritFolderDefaults: true,
	}, folders)
	if eff.User != "deepuser" || info.UserFrom != "lvl0" || eff.EnvTier != "prod" || info.EnvTierFrom != "lvl0" {
		t.Fatalf("deep folder inheritance truncated beyond 64 levels: eff=%+v info=%+v", eff, info)
	}

	// 验证 Store.SaveFolder 在超过 64 层深目录上同样可靠拦截成环
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var prevID, rootID string
	for i := 0; i < 70; i++ {
		saved, serr := store.SaveFolder(Folder{ParentID: prevID, Name: "db-lvl-" + strconv.Itoa(i)})
		if serr != nil {
			t.Fatalf("SaveFolder level %d failed: %v", i, serr)
		}
		if i == 0 {
			rootID = saved.ID
		}
		prevID = saved.ID
	}
	if _, err := store.SaveFolder(Folder{ID: rootID, ParentID: prevID, Name: "db-lvl-0"}); err == nil {
		t.Fatalf("expected SaveFolder to reject cycle across 70 folder levels")
	}
}

func TestDeleteFoldersAndHostsRecursiveAndCleanup(t *testing.T) {
	t.Parallel()

	// 1. 内存版测试：嵌套分组 + 环路防死循环 + 显式重叠主机 + 清理悬空跳板机引用
	memFolders := []Folder{
		{ID: "f-keep", Name: "Keep", DefaultJumpHostID: "h-sub"},
		{ID: "f-del", Name: "DelRoot"},
		{ID: "f-sub", ParentID: "f-del", Name: "DelSub"},
		{ID: "f-cyc-a", ParentID: "f-cyc-b", Name: "CycleA"},
		{ID: "f-cyc-b", ParentID: "f-cyc-a", Name: "CycleB"},
	}
	memHosts := []HostProfile{
		{ID: "h-keep", FolderID: "f-keep", Name: "keep-1", Host: "10.0.0.1", JumpHostID: "h-explicit"},
		{ID: "h-sub", FolderID: "f-sub", Name: "sub-1", Host: "10.0.0.2"},
		{ID: "h-explicit", FolderID: "f-keep", Name: "exp-1", Host: "10.0.0.3"},
		{ID: "h-cyc", FolderID: "f-cyc-b", Name: "cyc-1", Host: "10.0.0.4"},
	}
	nextF, nextH, delFCnt, delHCnt := DeleteFoldersAndHostsMemory(
		memFolders, memHosts,
		[]string{"f-del", "f-sub", "f-cyc-a", "missing"},
		[]string{"h-explicit", "h-sub", "missing"},
	)
	if delFCnt != 4 || delHCnt != 3 {
		t.Fatalf("memory delete count mismatch: delF=%d delH=%d (want 4, 3)", delFCnt, delHCnt)
	}
	if len(nextF) != 1 || nextF[0].ID != "f-keep" || nextF[0].DefaultJumpHostID != "" {
		t.Fatalf("expected only f-keep with cleared DefaultJumpHostID, got %+v", nextF)
	}
	if len(nextH) != 1 || nextH[0].ID != "h-keep" || nextH[0].JumpHostID != "" {
		t.Fatalf("expected only h-keep with cleared JumpHostID, got %+v", nextH)
	}

	// 2. SQLite 事务版测试：递归删除分组与主机，清理 tunnels / sftp_bookmarks / jump_host_id
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	fKeep, err := store.SaveFolder(Folder{Name: "Keep"})
	if err != nil {
		t.Fatal(err)
	}
	fDel, err := store.SaveFolder(Folder{Name: "Imported"})
	if err != nil {
		t.Fatal(err)
	}
	fChild, err := store.SaveFolder(Folder{ParentID: fDel.ID, Name: "ImportedChild"})
	if err != nil {
		t.Fatal(err)
	}

	hJump, err := store.SaveHost(HostProfile{FolderID: fChild.ID, Name: "jump-in-child", Host: "10.1.0.1", Port: 22, User: "root"})
	if err != nil {
		t.Fatal(err)
	}
	hExplicit, err := store.SaveHost(HostProfile{FolderID: fKeep.ID, Name: "explicit-del", Host: "10.1.0.2", Port: 22, User: "root"})
	if err != nil {
		t.Fatal(err)
	}
	hStay, err := store.SaveHost(HostProfile{FolderID: fKeep.ID, Name: "stay-host", Host: "10.1.0.3", Port: 22, User: "root", JumpHostID: hJump.ID})
	if err != nil {
		t.Fatal(err)
	}
	fKeep.DefaultJumpHostID = hExplicit.ID
	if _, err := store.SaveFolder(fKeep); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveTunnel(TunnelRule{HostID: hJump.ID, Name: "t-del", Mode: TunnelLocal, BindHost: "127.0.0.1", ListenPort: 18080, TargetHost: "127.0.0.1", TargetPort: 80}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveTunnel(TunnelRule{HostID: hStay.ID, Name: "t-stay", Mode: TunnelLocal, BindHost: "127.0.0.1", ListenPort: 18081, TargetHost: "127.0.0.1", TargetPort: 81}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSFTPBookmark(SFTPBookmark{HostID: hExplicit.ID, Name: "bm-del", RemotePath: "/tmp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSFTPBookmark(SFTPBookmark{HostID: hStay.ID, Name: "bm-stay", RemotePath: "/var"}); err != nil {
		t.Fatal(err)
	}

	df, dh, err := store.DeleteFoldersAndHosts([]string{fDel.ID}, []string{hExplicit.ID, hJump.ID})
	if err != nil {
		t.Fatalf("DeleteFoldersAndHosts failed: %v", err)
	}
	if df != 2 || dh != 2 {
		t.Fatalf("SQLite delete count mismatch: df=%d dh=%d (want 2, 2)", df, dh)
	}

	folders, err := store.ListFolders()
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 1 || folders[0].ID != fKeep.ID || folders[0].DefaultJumpHostID != "" {
		t.Fatalf("remaining folders mismatch: %+v", folders)
	}
	hosts, err := store.ListHosts()
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 1 || hosts[0].ID != hStay.ID || hosts[0].JumpHostID != "" {
		t.Fatalf("remaining hosts mismatch: %+v", hosts)
	}
	tunnels, err := store.ListTunnels()
	if err != nil {
		t.Fatal(err)
	}
	if len(tunnels) != 1 || tunnels[0].HostID != hStay.ID {
		t.Fatalf("remaining tunnels mismatch: %+v", tunnels)
	}
	bms, err := store.ListSFTPBookmarks(hExplicit.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(bms) != 0 {
		t.Fatalf("expected deleted host SFTP bookmarks cleared, got %+v", bms)
	}
	stayBms, err := store.ListSFTPBookmarks(hStay.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stayBms) != 1 {
		t.Fatalf("expected staying host SFTP bookmark preserved, got %+v", stayBms)
	}
}
