package sshcore

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

// ImportFormat 描述自动嗅探或手动指定的 SSH 导入格式
type ImportFormat string

const (
	ImportFormatAuto               ImportFormat = "auto"
	ImportFormatAgentDeckJSON      ImportFormat = "agentdeck_json"
	ImportFormatAgentDeckEncrypted ImportFormat = "agentdeck_encrypted"
	ImportFormatOpenSSH            ImportFormat = "openssh"
	ImportFormatMobaXterm          ImportFormat = "mobaxterm"
	ImportFormatXshell             ImportFormat = "xshell"
	ImportFormatPuTTY              ImportFormat = "putty"
	ImportFormatTabby              ImportFormat = "tabby"
	ImportFormatFinalShell         ImportFormat = "finalshell"
	ImportFormatSecureCRT          ImportFormat = "securecrt"
	ImportFormatWindTerm           ImportFormat = "windterm"
	ImportFormatAnsible            ImportFormat = "ansible"
	ImportFormatCSV                ImportFormat = "csv"
	ImportFormatGenericJSON        ImportFormat = "generic_json"
	ImportFormatGenericYAML        ImportFormat = "generic_yaml"
	ImportFormatLines              ImportFormat = "lines"
)

// DuplicatePolicy 控制遇到重复主机时的合并策略
type DuplicatePolicy string

const (
	DuplicateSkip      DuplicatePolicy = "skip"      // 默认：跳过重复主机
	DuplicateOverwrite DuplicatePolicy = "overwrite" // 覆盖更新既有主机
	DuplicateKeepBoth  DuplicatePolicy = "keep_both" // 保留副本（自动追加序号）
)

// ParsedHostItem 描述预解析阶段的一条主机记录（尚未落库，供预览确认）
type ParsedHostItem struct {
	LineNo          int         `json:"lineNo,omitempty"`
	SourceID        string      `json:"sourceId,omitempty"`
	FolderPath      string      `json:"folderPath,omitempty"`
	JumpHostName    string      `json:"jumpHostName,omitempty"`
	ExecSSHHostName string      `json:"execSshHostName,omitempty"`
	KeyName         string      `json:"keyName,omitempty"`
	KeyFingerprint  string      `json:"keyFingerprint,omitempty"`
	AutoMacroName   string      `json:"autoMacroName,omitempty"`
	Profile         HostProfile `json:"profile"`
	Duplicate       bool        `json:"duplicate"`
	DuplicateHostID string      `json:"duplicateHostId,omitempty"`
	DuplicateReason string      `json:"duplicateReason,omitempty"`
	RawLine         string      `json:"rawLine,omitempty"`
}

// ImportPreview 承载万能嗅探解析后的预览清单与统计
type ImportPreview struct {
	CompleteProfiles bool                 `json:"completeProfiles,omitempty"`
	IncludesSecrets  bool                 `json:"includesSecrets,omitempty"`
	Source           string               `json:"source"`
	DetectedFormat   ImportFormat         `json:"detectedFormat"`
	DetectedEncoding string               `json:"detectedEncoding,omitempty"`
	NeedsPassphrase  bool                 `json:"needsPassphrase"`
	EncryptedMeta    *BackupEnvelopeMeta  `json:"encryptedMeta,omitempty"`
	Items            []ParsedHostItem     `json:"items"`
	Folders          []string             `json:"folders,omitempty"`
	FolderConfigs    []BackupFolder       `json:"folderConfigs,omitempty"`
	Tunnels          []ExportTunnel       `json:"tunnels,omitempty"`
	Snippets         []QuickSnippet       `json:"snippets,omitempty"`
	Keys             []BackupKey          `json:"keys,omitempty"`
	Macros           []MacroRecord        `json:"macros,omitempty"`
	SFTPBookmarks    []ExportSFTPBookmark `json:"sftpBookmarks,omitempty"`
	HighlightRules   []HighlightRule      `json:"highlightRules,omitempty"`
	DuplicateCount   int                  `json:"duplicateCount"`
	Warnings         []string             `json:"warnings,omitempty"`
}

// DetectImportFormat 根据文本内容自动嗅探最匹配的 SSH 导入格式
func DetectImportFormat(content string) ImportFormat {
	trimmed := strings.TrimSpace(strings.TrimPrefix(content, "\uFEFF"))
	if trimmed == "" {
		return ImportFormatLines
	}

	// 1. JSON（AgentDeck 备份包 / WindTerm / FinalShell / Electerm / 通用主机列表）
	jsonCand := trimmed
	if strings.HasPrefix(trimmed, "//") {
		jsonCand = strings.TrimSpace(stripJSONLineComments(trimmed))
	}
	if strings.HasPrefix(jsonCand, "{") || strings.HasPrefix(jsonCand, "[") {
		var env struct {
			Format    string `json:"format"`
			Encrypted bool   `json:"encrypted"`
		}
		if json.Unmarshal([]byte(jsonCand), &env) == nil && env.Format == backupFormatID {
			if env.Encrypted {
				return ImportFormatAgentDeckEncrypted
			}
			return ImportFormatAgentDeckJSON
		}
		var anyJSON any
		if json.Unmarshal([]byte(jsonCand), &anyJSON) == nil {
			if looksLikeWindTermJSON(anyJSON) {
				return ImportFormatWindTerm
			}
			if looksLikeFinalShellJSON(anyJSON) {
				return ImportFormatFinalShell
			}
			return ImportFormatGenericJSON
		}
	}

	// 2. PuTTY .reg 注册表导出
	if looksLikePuTTYReg(trimmed) {
		return ImportFormatPuTTY
	}

	// 3. MobaXterm .mxtsessions / MobaXterm.ini
	if (strings.Contains(trimmed, "[Bookmarks") || strings.Contains(trimmed, "[bookmarks")) &&
		(strings.Contains(trimmed, "SubRep=") || strings.Contains(trimmed, "#109#") || strings.Contains(trimmed, "#91#")) {
		return ImportFormatMobaXterm
	}

	// 4. SecureCRT .ini
	if looksLikeSecureCRTINI(trimmed) {
		return ImportFormatSecureCRT
	}

	// 5. Xshell .xsh INI
	if looksLikeXshellINI(trimmed) {
		return ImportFormatXshell
	}

	// 6. Ansible Inventory INI
	if looksLikeAnsibleInventory(trimmed) {
		return ImportFormatAnsible
	}

	// 7. OpenSSH ~/.ssh/config
	if looksLikeOpenSSHConfig(trimmed) {
		return ImportFormatOpenSSH
	}

	// 8. YAML（Tabby config.yaml / 通用 YAML 主机列表）
	if looksLikeTabbyYAML(trimmed) {
		return ImportFormatTabby
	}
	if looksLikeYAMLHostDoc(trimmed) {
		return ImportFormatGenericYAML
	}

	// 9. CSV / TSV（带中英文表头）
	if looksLikeCSVWithHeader(trimmed) {
		return ImportFormatCSV
	}

	// 10. 万能一行一台混合文本（ssh:// URI / ssh 命令 / 简写分隔符行）
	return ImportFormatLines
}

// ParseUniversalImportFile 读取本地文件并执行万能编码识别、格式自动嗅探与预解析
func ParseUniversalImportFile(existing []HostProfile, filePath string, formatHint ImportFormat, passphrase string) (ImportPreview, error) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return ImportPreview{Source: filePath}, fmt.Errorf("读取待导入文件失败: %w", err)
	}
	decoded, encName := DecodeImportBytes(raw)
	prev, err := ParseUniversalImport(existing, decoded, filePath, formatHint, passphrase)
	if prev.DetectedEncoding == "" || prev.DetectedEncoding == "UTF-8" {
		prev.DetectedEncoding = encName
	}
	return prev, err
}

// ParseUniversalImport 对任意粘贴文本或文件内容执行万能嗅探解析，返回带冲突标注的预览结果
func ParseUniversalImport(existing []HostProfile, content, source string, formatHint ImportFormat, passphrase string) (ImportPreview, error) {
	clean, encName := DecodeImportString(content)
	fmtDetected := formatHint
	if fmtDetected == "" || fmtDetected == ImportFormatAuto {
		fmtDetected = DetectImportFormat(clean)
	}

	prev := ImportPreview{
		Source:           source,
		DetectedFormat:   fmtDetected,
		DetectedEncoding: encName,
	}
	if strings.TrimSpace(clean) == "" {
		return prev, fmt.Errorf("待导入内容为空")
	}

	var err error
	switch fmtDetected {
	case ImportFormatAgentDeckEncrypted, ImportFormatAgentDeckJSON:
		prev, err = parseAgentDeckBackupToPreview(clean, source, passphrase)
	case ImportFormatOpenSSH:
		prev = parseOpenSSHToPreview(clean, source)
	case ImportFormatMobaXterm:
		prev = parseMobaXtermToPreview(clean, source)
	case ImportFormatXshell:
		prev = parseXshellToPreview(clean, source)
	case ImportFormatPuTTY:
		prev = parsePuTTYToPreview(clean, source)
	case ImportFormatTabby:
		prev, err = parseTabbyToPreview(clean, source)
	case ImportFormatFinalShell:
		prev, err = parseFinalShellToPreview(clean, source)
	case ImportFormatSecureCRT:
		prev = parseSecureCRTToPreview(clean, source)
	case ImportFormatWindTerm:
		prev, err = parseWindTermToPreview(clean, source)
	case ImportFormatAnsible:
		prev = parseAnsibleToPreview(clean, source)
	case ImportFormatCSV:
		prev = parseCSVToPreview(clean, source)
	case ImportFormatGenericJSON:
		prev, err = parseGenericJSONToPreview(clean, source)
	case ImportFormatGenericYAML:
		prev, err = parseGenericYAMLToPreview(clean, source)
	default:
		prev = parseUniversalLinesToPreview(clean, source)
	}
	prev.DetectedEncoding = encName
	if err != nil {
		return prev, err
	}
	if prev.NeedsPassphrase {
		return prev, nil
	}

	annotateDuplicatesAndFolders(&prev, existing)
	return prev, nil
}

// ImportPreviewProtocolCounts 统计预览清单中各协议主机数量。
func ImportPreviewProtocolCounts(prev ImportPreview) map[HostProtocol]int {
	counts := make(map[HostProtocol]int)
	for _, it := range prev.Items {
		p := it.Profile.EffectiveProtocol()
		counts[p]++
	}
	return counts
}

// FilterImportPreviewByProtocols 按勾选协议集合过滤预览条目，并自动移除仅属于未选协议的空分组。
// 当 enabled 为 nil 时原样返回。
func FilterImportPreviewByProtocols(prev ImportPreview, enabled map[HostProtocol]bool) ImportPreview {
	if enabled == nil {
		return prev
	}
	out := prev
	out.Items = make([]ParsedHostItem, 0, len(prev.Items))
	out.DuplicateCount = 0

	allItemFolders := make(map[string]bool)
	deselectedFolders := make(map[string]bool)
	keptItemFolders := make(map[string]bool)

	markWithAncestors := func(dst map[string]bool, fp string) {
		parts := splitFolderPath(fp)
		for i := 1; i <= len(parts); i++ {
			dst[strings.Join(parts[:i], "/")] = true
		}
	}

	for _, it := range prev.Items {
		fp := normalizeFolderPath(it.FolderPath)
		if fp != "" {
			markWithAncestors(allItemFolders, fp)
		}
		if enabled[it.Profile.EffectiveProtocol()] {
			out.Items = append(out.Items, it)
			if it.Duplicate {
				out.DuplicateCount++
			}
			if fp != "" {
				markWithAncestors(keptItemFolders, fp)
			}
		} else if fp != "" {
			markWithAncestors(deselectedFolders, fp)
		}
	}

	keptFolderSet := make(map[string]bool, len(keptItemFolders))
	for fp := range keptItemFolders {
		keptFolderSet[fp] = true
	}
	for _, fp := range prev.Folders {
		n := normalizeFolderPath(fp)
		if n == "" {
			continue
		}
		// 若该分组归属于保留条目则保留；若是原文件中真正为空的分组（不承载任何被取消勾选的条目）亦保留
		if keptItemFolders[n] || (!allItemFolders[n] && !deselectedFolders[n]) {
			keptFolderSet[n] = true
		}
	}
	out.Folders = make([]string, 0, len(keptFolderSet))
	for fp := range keptFolderSet {
		out.Folders = append(out.Folders, fp)
	}
	sort.Strings(out.Folders)

	if len(prev.FolderConfigs) > 0 {
		out.FolderConfigs = make([]BackupFolder, 0, len(prev.FolderConfigs))
		for _, bf := range prev.FolderConfigs {
			fp := normalizeFolderPath(firstNonEmptyStr(bf.Path, bf.Name))
			if fp != "" && keptFolderSet[fp] {
				out.FolderConfigs = append(out.FolderConfigs, bf)
			}
		}
	}
	return out
}

// ApplyImportPreview 按所选合并策略将预览结果安全落库（支持文件夹树、跳板机二次关联、隧道与快捷命令）
func ApplyImportPreview(store *Store, preview ImportPreview, policy DuplicatePolicy) (ImportResult, error) {
	return ApplyImportPreviewContext(context.Background(), store, preview, policy)
}

// ApplyImportPreviewContext 取消时停止后续写入，主机批次未提交的事务全部回滚。
func ApplyImportPreviewContext(ctx context.Context, store *Store, preview ImportPreview, policy DuplicatePolicy) (ImportResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	res := ImportResult{
		Source:         preview.Source,
		DetectedFormat: string(preview.DetectedFormat),
		Warnings:       append([]string(nil), preview.Warnings...),
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if store == nil {
		return res, fmt.Errorf("SSH 主机存储未初始化")
	}
	if policy == "" {
		policy = DuplicateSkip
	}

	addCommitWarn := func(msg string, err error) {
		res.Warnings = append(res.Warnings, msg)
		res.CommitWarnings = append(res.CommitWarnings, msg)
		res.CommitErrors = append(res.CommitErrors, err)
	}

	existing, err := store.ListHostsMeta()
	if err != nil {
		return res, err
	}
	byName := make(map[string]HostProfile, len(existing))
	byEndpoint := make(map[string]HostProfile, len(existing))
	usedNames := make(map[string]bool, len(existing))
	usedIDs := make(map[string]bool, len(existing))
	existingInDB := make(map[string]bool, len(existing))
	maxOrderByFolder := make(map[string]int)
	for _, h := range existing {
		usedIDs[h.ID] = true
		existingInDB[h.ID] = true
		if h.SortOrder > maxOrderByFolder[h.FolderID] {
			maxOrderByFolder[h.FolderID] = h.SortOrder
		}
		ln := strings.ToLower(strings.TrimSpace(sanitizeDBText(h.Name)))
		if ln != "" {
			byName[ln] = h
			usedNames[ln] = true
		}
		byEndpoint[hostEndpointDedupKey(h)] = h
	}
	allocSortOrder := func(folderID string) int {
		next := maxOrderByFolder[folderID] + 10
		maxOrderByFolder[folderID] = next
		return next
	}

	// 优先恢复备份包中的密钥库托管密钥并建立跨设备 KeyID / 指纹 / 名称映射表
	existingKeys, _ := store.ListKeysMeta()
	keyIDMap := make(map[string]string, len(existingKeys)+len(preview.Keys))
	keyByFP := make(map[string]string, len(existingKeys)+len(preview.Keys))
	keyByName := make(map[string]string, len(existingKeys)+len(preview.Keys))
	for _, k := range existingKeys {
		keyIDMap[k.ID] = k.ID
		if fp := strings.TrimSpace(k.Fingerprint); fp != "" {
			keyByFP[fp] = k.ID
		}
		if nm := strings.ToLower(strings.TrimSpace(k.Name)); nm != "" {
			keyByName[nm] = k.ID
		}
	}
	for _, bk := range preview.Keys {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if strings.TrimSpace(bk.Name) == "" {
			continue
		}
		fp := strings.TrimSpace(bk.Fingerprint)
		if fp != "" {
			if existID, ok := keyByFP[fp]; ok {
				if bk.ID != "" {
					keyIDMap[bk.ID] = existID
				}
				// 若已有记录缺私钥且备份包携带了完整私钥，则补全更新
				if strings.TrimSpace(bk.PrivateKey) != "" {
					if curK, found, _ := store.GetKey(existID); found && strings.TrimSpace(curK.PrivateKey) == "" {
						curK.PrivateKey = bk.PrivateKey
						curK.Passphrase = bk.Passphrase
						if _, err := store.SaveKey(curK); err != nil {
							addCommitWarn(fmt.Sprintf("%s: %v", bk.Name, err), err)
						}
					}
				}
				continue
			}
		}
		if strings.TrimSpace(bk.PrivateKey) == "" && strings.TrimSpace(bk.PublicKey) == "" {
			continue
		}
		savedKey, kerr := store.SaveKey(SSHKeyRecord{
			Name:        bk.Name,
			KeyType:     firstNonEmptyStr(bk.KeyType, "ed25519"),
			Fingerprint: fp,
			PublicKey:   bk.PublicKey,
			PrivateKey:  bk.PrivateKey,
			Passphrase:  bk.Passphrase,
			Notes:       bk.Notes,
		})
		if kerr != nil {
			addCommitWarn(fmt.Sprintf("恢复托管密钥 %s 失败: %v", bk.Name, kerr), kerr)
			continue
		}
		res.KeysImported++
		if bk.ID != "" {
			keyIDMap[bk.ID] = savedKey.ID
		}
		if savedKey.Fingerprint != "" {
			keyByFP[savedKey.Fingerprint] = savedKey.ID
		}
		if nm := strings.ToLower(strings.TrimSpace(savedKey.Name)); nm != "" {
			keyByName[nm] = savedKey.ID
		}
	}

	resolveKeyID := func(origID, fp, name string) string {
		if origID != "" {
			if mapped, ok := keyIDMap[origID]; ok {
				return mapped
			}
		}
		if s := strings.TrimSpace(fp); s != "" {
			if mapped, ok := keyByFP[s]; ok {
				return mapped
			}
		}
		if s := strings.ToLower(strings.TrimSpace(name)); s != "" {
			if mapped, ok := keyByName[s]; ok {
				return mapped
			}
		}
		return origID
	}

	// 预先创建备份包内声明的文件夹结构与完整元数据（单次 ListFoldersMeta 内存索引，避免重复全表扫描与 DPAPI 解密）
	existingFolders, ferr := store.ListFoldersMeta()
	if ferr != nil {
		return res, ferr
	}
	folderByID := make(map[string]Folder, len(existingFolders))
	folderByParentName := make(map[string]string, len(existingFolders))
	for _, f := range existingFolders {
		folderByID[f.ID] = f
		folderByParentName[f.ParentID+"\x00"+strings.ToLower(strings.TrimSpace(f.Name))] = f.ID
	}
	folderCache := map[string]string{}
	ensureCachedFolder := func(fp string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		fp = normalizeFolderPath(fp)
		if fp == "" {
			return "", nil
		}
		if id, ok := folderCache[fp]; ok {
			return id, nil
		}
		parts := splitFolderPath(fp)
		if len(parts) == 0 {
			return "", nil
		}
		parentID := ""
		for _, part := range parts {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			key := parentID + "\x00" + strings.ToLower(strings.TrimSpace(part))
			if foundID, ok := folderByParentName[key]; ok {
				parentID = foundID
				continue
			}
			// 导入新建的分组默认收起，避免大批量会话（如 MobaXterm 多层目录）瞬间撑爆左侧树；
			// 若备份包带 FolderConfigs 则在下方按原始 Expanded 状态精确恢复。
			nf, serr := store.saveFolder(Folder{
				ParentID: parentID,
				Name:     part,
			}, false)
			if serr != nil {
				return "", serr
			}
			folderByID[nf.ID] = nf
			folderByParentName[key] = nf.ID
			parentID = nf.ID
			res.FoldersCreated++
		}
		folderCache[fp] = parentID
		return parentID, nil
	}

	type pendingFolderJump struct {
		folderID string
		jumpName string
	}
	var pendingFolderJumps []pendingFolderJump
	if len(preview.FolderConfigs) > 0 {
		for _, bf := range preview.FolderConfigs {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			fp := normalizeFolderPath(firstNonEmptyStr(bf.Path, bf.Name))
			if fp == "" {
				continue
			}
			fid, ferr := ensureCachedFolder(fp)
			if ferr != nil {
				return res, ferr
			}
			if cur, ok := folderByID[fid]; ok {
				if !preview.IncludesSecrets && cur.HasDefaultProxyPass && !cur.SecretsLoaded {
					if fullF, found, gerr := store.GetFolderWithSecrets(fid); gerr == nil && found {
						cur = fullF
					}
				}
				cur.Color = bf.Color
				cur.Icon = bf.Icon
				cur.DefaultEnvTier = bf.DefaultEnvTier
				cur.DefaultUser = bf.DefaultUser
				cur.DefaultKeyID = resolveKeyID(bf.DefaultKeyID, bf.DefaultKeyFP, bf.DefaultKeyName)
				cur.DefaultProxyType = bf.DefaultProxyType
				cur.DefaultProxyHost = bf.DefaultProxyHost
				cur.DefaultProxyPort = bf.DefaultProxyPort
				cur.DefaultProxyUser = bf.DefaultProxyUser
				if preview.IncludesSecrets {
					cur.DefaultProxyPass = bf.DefaultProxyPass
				}
				cur.DefaultProxyCommand = bf.DefaultProxyCommand
				if bf.SortOrder != 0 {
					cur.SortOrder = bf.SortOrder
				}
				cur.Expanded = bf.Expanded
				if savedF, serr := store.SaveFolder(cur); serr == nil {
					folderByID[fid] = savedF
				} else {
					addCommitWarn(fmt.Sprintf("%s: %v", fp, serr), serr)
				}
				if err := store.SetFolderExpanded(cur.ID, bf.Expanded); err != nil {
					addCommitWarn(fmt.Sprintf("%s: %v", fp, err), err)
				}
			}
			if jn := strings.TrimSpace(bf.DefaultJumpHostName); jn != "" {
				pendingFolderJumps = append(pendingFolderJumps, pendingFolderJump{folderID: fid, jumpName: jn})
			}
		}
	}
	for _, fp := range preview.Folders {
		if _, ferr := ensureCachedFolder(fp); ferr != nil {
			return res, ferr
		}
	}

	// 恢复备份包中的自动化宏并建立映射表（供主机的 AutoMacroID 跨设备映射）
	macroIDMap := make(map[string]string)
	macroByName := make(map[string]string)
	if len(preview.Macros) > 0 {
		existingMacros, _ := store.ListMacros()
		for _, m := range existingMacros {
			macroIDMap[m.ID] = m.ID
			if nm := strings.ToLower(strings.TrimSpace(m.Name)); nm != "" {
				macroByName[nm] = m.ID
			}
		}
		for _, m := range preview.Macros {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			nm := strings.ToLower(strings.TrimSpace(m.Name))
			if nm == "" {
				continue
			}
			if existID, ok := macroByName[nm]; ok {
				if m.ID != "" {
					macroIDMap[m.ID] = existID
				}
				continue
			}
			savedM, merr := store.SaveMacro(MacroRecord{
				Name:        m.Name,
				Category:    m.Category,
				Description: m.Description,
				Steps:       append([]MacroStep(nil), m.Steps...),
				SortOrder:   m.SortOrder,
			})
			if merr == nil {
				if m.ID != "" {
					macroIDMap[m.ID] = savedM.ID
				}
				macroByName[nm] = savedM.ID
			} else {
				addCommitWarn(fmt.Sprintf("%s: %v", m.Name, merr), merr)
			}
		}
	}

	type pendingJump struct {
		hostID   string
		jumpName string
	}
	var pendingJumps []pendingJump

	type pendingExecHost struct {
		hostID       string
		oldSSHHostID string
		execHostName string
	}
	var pendingExecHosts []pendingExecHost
	oldHostIDMap := make(map[string]string, len(preview.Items))
	previewSourceMap := buildPreviewHostIDMap(preview.Items, byName, byEndpoint)

	type plannedHostWrite struct {
		prepared          preparedHostWrite
		item              ParsedHostItem
		isUpdate          bool
		nameKey           string
		epKey             string
		origExecSSHHostID string
	}
	planned := make([]plannedHostWrite, 0, len(preview.Items))

	allocHostID := func() string {
		for {
			cand := "ssh-" + uuid.NewString()[:8]
			if !usedIDs[cand] {
				usedIDs[cand] = true
				return cand
			}
		}
	}

	for _, item := range preview.Items {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		prof := item.Profile
		rawHost := strings.TrimSpace(prof.Host)
		if rawHost == "" {
			switch prof.EffectiveProtocol() {
			case ProtocolSerial:
				if prof.ProtocolCfg.Serial != nil {
					rawHost = strings.TrimSpace(prof.ProtocolCfg.Serial.PortName)
				}
			case ProtocolDocker:
				if prof.ProtocolCfg.Exec != nil {
					rawHost = strings.TrimSpace(prof.ProtocolCfg.Exec.Container)
				}
			case ProtocolK8s:
				if prof.ProtocolCfg.Exec != nil {
					rawHost = strings.TrimSpace(prof.ProtocolCfg.Exec.Pod)
				}
			}
		}
		if rawHost == "" {
			continue
		}

		// 在查重与登记去重索引前先完成完整清洗、默认字段规范化与合法性校验，
		// 避免如空用户名与显式 root 误判不同连接，或非法记录提前占位导致后续有效记录被误跳过。
		folderPath := normalizeFolderPath(item.FolderPath)
		hasFolder := strings.TrimSpace(sanitizeDBText(prof.FolderID)) != "" || folderPath != ""
		normalized, nerr := normalizeHostProfile(prof, hasFolder)
		if nerr != nil {
			addCommitWarn(fmt.Sprintf("保存主机 %s 失败: %v", strings.TrimSpace(sanitizeDBText(prof.Name)), nerr), nerr)
			continue
		}
		prof = normalized

		// Docker / K8s 在跨设备导入查重前先尝试将宿主机 SSHHostID 映射到目标库真实 ID，
		// 防止本地重命名容器后再导入同一份备份时因旧宿主机 ID 不匹配而被重复创建。
		origExecSSHHostID := ""
		if (prof.Protocol == ProtocolDocker || prof.Protocol == ProtocolK8s) && prof.ProtocolCfg.Exec != nil {
			origExecSSHHostID = strings.TrimSpace(prof.ProtocolCfg.Exec.SSHHostID)
			if resolved := resolveExecSSHHostIDForDedup(prof, item, oldHostIDMap, previewSourceMap, byName, existingInDB); resolved != "" {
				ec := *prof.ProtocolCfg.Exec
				ec.SSHHostID = resolved
				prof.ProtocolCfg.Exec = &ec
			}
		}

		// 跨设备映射托管密钥 ID 与自动宏 ID
		prof.KeyID = resolveKeyID(prof.KeyID, item.KeyFingerprint, item.KeyName)
		if prof.AutoMacroID != "" {
			if mapped, ok := macroIDMap[prof.AutoMacroID]; ok {
				prof.AutoMacroID = mapped
			} else if item.AutoMacroName != "" {
				if mapped, ok := macroByName[strings.ToLower(strings.TrimSpace(item.AutoMacroName))]; ok {
					prof.AutoMacroID = mapped
				}
			}
		} else if item.AutoMacroName != "" {
			if mapped, ok := macroByName[strings.ToLower(strings.TrimSpace(item.AutoMacroName))]; ok {
				prof.AutoMacroID = mapped
			}
		}
		importedHasExplicitAuth := prof.Password != "" || prof.KeyID != "" || prof.KeyPath != "" || prof.KeyContent != ""
		if prof.AuthType == "" {
			prof.AuthType = inferAuthType(prof)
		}

		// 检查是否与已有记录重复（同名或规范化后同协议连接键）
		var dupHost HostProfile
		hasDup := false
		if h, ok := byName[strings.ToLower(prof.Name)]; ok {
			dupHost, hasDup = h, true
		} else if h, ok := byEndpoint[hostEndpointDedupKeyWithFolder(prof, hasFolder)]; ok {
			dupHost, hasDup = h, true
		}

		isNew := true
		isUpdate := false
		if hasDup {
			switch policy {
			case DuplicateSkip:
				if sid := strings.TrimSpace(item.SourceID); sid != "" {
					oldHostIDMap[sid] = dupHost.ID
				}
				res.HostsSkipped++
				continue
			case DuplicateOverwrite:
				// 仅在需要保留旧加密凭据时按需解密单台原主机，避免全量 DPAPI RPC
				needsOldSecrets := (!preview.CompleteProfiles || !preview.IncludesSecrets) &&
					!dupHost.SecretsLoaded && existingInDB[dupHost.ID] &&
					(dupHost.HasPassword || dupHost.HasKeyContent || dupHost.HasPassphrase || dupHost.HasTOTPSecret || dupHost.HasProxyPass)
				if needsOldSecrets {
					if full, found, gerr := store.GetHost(dupHost.ID); gerr == nil && found {
						dupHost = full
					}
				}
				prof.ID = dupHost.ID
				if prof.CreatedAt == 0 {
					prof.CreatedAt = dupHost.CreatedAt
				}
				if prof.SortOrder == 0 {
					prof.SortOrder = dupHost.SortOrder
				}
				isNew = false
				isUpdate = true
				if preview.CompleteProfiles {
					if !preview.IncludesSecrets {
						prof.Password = dupHost.Password
						prof.KeyContent = dupHost.KeyContent
						prof.Passphrase = dupHost.Passphrase
						prof.TOTPSecret = dupHost.TOTPSecret
						prof.ProxyPass = dupHost.ProxyPass
					}
					break
				}
				// 覆盖更新时若导入项不含敏感凭据且原主机已有凭据，默认保留原加密凭据、托管密钥关联、TOTP 与安全配置防止无意清空
				if prof.Password == "" && dupHost.Password != "" {
					prof.Password = dupHost.Password
				}
				if prof.Passphrase == "" && dupHost.Passphrase != "" {
					prof.Passphrase = dupHost.Passphrase
				}
				if prof.KeyID == "" && prof.KeyPath == "" && prof.KeyContent == "" && dupHost.KeyID != "" {
					prof.KeyID = dupHost.KeyID
				}
				if prof.KeyPath == "" && prof.KeyID == "" && dupHost.KeyPath != "" {
					prof.KeyPath = dupHost.KeyPath
				}
				if prof.KeyContent == "" && dupHost.KeyContent != "" {
					prof.KeyContent = dupHost.KeyContent
				}
				if prof.TOTPSecret == "" && dupHost.TOTPSecret != "" {
					prof.TOTPSecret = dupHost.TOTPSecret
				}
				if prof.ProxyPass == "" && dupHost.ProxyPass != "" {
					prof.ProxyPass = dupHost.ProxyPass
				}
				if !importedHasExplicitAuth && dupHost.AuthType != "" {
					prof.AuthType = dupHost.AuthType
				}
				if prof.EnvTier == "" && dupHost.EnvTier != "" {
					prof.EnvTier = dupHost.EnvTier
				}
				if prof.TmuxSession == "" && dupHost.TmuxSession != "" {
					prof.TmuxSession = dupHost.TmuxSession
				}
				if prof.KeepAliveSec == 0 && dupHost.KeepAliveSec != 0 {
					prof.KeepAliveSec = dupHost.KeepAliveSec
				}
				if prof.ConnectTimeoutSec == 0 && dupHost.ConnectTimeoutSec != 0 {
					prof.ConnectTimeoutSec = dupHost.ConnectTimeoutSec
				}
				if prof.TermType == "" && dupHost.TermType != "" {
					prof.TermType = dupHost.TermType
				}
				if !prof.ForwardAgent && dupHost.ForwardAgent {
					prof.ForwardAgent = dupHost.ForwardAgent
				}
				if !prof.EnableX11 && dupHost.EnableX11 {
					prof.EnableX11 = dupHost.EnableX11
				}
				if prof.EnvVars == "" && dupHost.EnvVars != "" {
					prof.EnvVars = dupHost.EnvVars
				}
				if prof.AutoMacroID == "" && dupHost.AutoMacroID != "" {
					prof.AutoMacroID = dupHost.AutoMacroID
				}
				if prof.Color == "" && dupHost.Color != "" {
					prof.Color = dupHost.Color
				}
				if !prof.Pinned && dupHost.Pinned {
					prof.Pinned = dupHost.Pinned
				}
				if item.FolderPath == "" && prof.FolderID == "" {
					prof.FolderID = dupHost.FolderID
				}
			case DuplicateKeepBoth:
				prof.ID = allocHostID()
				prof.Name = allocateUniqueHostName(prof.Name, usedNames)
			}
		} else {
			prof.ID = allocHostID()
		}

		if folderPath != "" {
			fid, ferr := ensureCachedFolder(folderPath)
			if ferr != nil {
				addCommitWarn(fmt.Sprintf("创建分组 %s 失败: %v", folderPath, ferr), ferr)
			} else {
				prof.FolderID = fid
			}
		}

		// 规划阶段即为新增记录分配 SortOrder，避免同批后续覆盖记录继承到 SortOrder=0 将顺序清零。
		if isNew {
			if prof.SortOrder == 0 {
				prof.SortOrder = allocSortOrder(prof.FolderID)
			} else if prof.SortOrder > maxOrderByFolder[prof.FolderID] {
				maxOrderByFolder[prof.FolderID] = prof.SortOrder
			}
		} else if prof.SortOrder > maxOrderByFolder[prof.FolderID] {
			maxOrderByFolder[prof.FolderID] = prof.SortOrder
		}

		// 完整执行落库前校验与加密准备；只有确认可落库后才登记到去重索引中。
		pw, perr := prepareHostForSave(prof)
		if perr != nil {
			addCommitWarn(fmt.Sprintf("保存主机 %s 失败: %v", prof.Name, perr), perr)
			continue
		}
		if isNew {
			pw.isNew = true
			if pw.host.CreatedAt == 0 {
				pw.host.CreatedAt = pw.host.UpdatedAt
			}
		}

		ln := strings.ToLower(strings.TrimSpace(pw.host.Name))
		epk := hostEndpointDedupKey(pw.host)
		byName[ln] = pw.host
		usedNames[ln] = true
		byEndpoint[epk] = pw.host
		if sid := strings.TrimSpace(item.SourceID); sid != "" {
			oldHostIDMap[sid] = pw.host.ID
		}
		planned = append(planned, plannedHostWrite{
			prepared:          pw,
			item:              item,
			isUpdate:          isUpdate,
			nameKey:           ln,
			epKey:             epk,
			origExecSSHHostID: origExecSSHHostID,
		})
	}

	// 单事务批量写入主机，兼顾百/千台大规模 MobaXterm 导入性能
	if len(planned) > 0 {
		preparedBatch := make([]preparedHostWrite, len(planned))
		for i, pl := range planned {
			preparedBatch[i] = pl.prepared
		}
		savedHosts, batchErrs := store.savePreparedHostsBatchTxContext(ctx, preparedBatch)
		for i, pl := range planned {
			if batchErrs[i] != nil {
				addCommitWarn(fmt.Sprintf("保存主机 %s 失败: %v", pl.prepared.host.Name, batchErrs[i]), batchErrs[i])
				continue
			}
			saved := savedHosts[i]
			byName[pl.nameKey] = saved
			byEndpoint[pl.epKey] = saved
			if sid := strings.TrimSpace(pl.item.SourceID); sid != "" {
				oldHostIDMap[sid] = saved.ID
			}
			if pl.isUpdate {
				res.HostsUpdated++
			} else {
				res.HostsImported++
			}
			if jn := strings.TrimSpace(pl.item.JumpHostName); jn != "" {
				pendingJumps = append(pendingJumps, pendingJump{hostID: saved.ID, jumpName: jn})
			}
			if saved.ProtocolCfg.Exec != nil {
				oldExecID := firstNonEmptyStr(pl.origExecSSHHostID, strings.TrimSpace(saved.ProtocolCfg.Exec.SSHHostID))
				execName := strings.TrimSpace(pl.item.ExecSSHHostName)
				if oldExecID != "" || execName != "" {
					pendingExecHosts = append(pendingExecHosts, pendingExecHost{
						hostID:       saved.ID,
						oldSSHHostID: oldExecID,
						execHostName: execName,
					})
				}
			}
		}
	}

	// 二次关联跳板机 JumpHostID
	for _, pj := range pendingJumps {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		target, ok := byName[strings.ToLower(pj.jumpName)]
		if !ok || target.ID == pj.hostID {
			continue
		}
		if cur, found, gerr := store.GetHost(pj.hostID); gerr == nil && found {
			cur.JumpHostID = target.ID
			if _, err := store.SaveHost(cur); err != nil {
				addCommitWarn(fmt.Sprintf("%s: %v", cur.Name, err), err)
			}
		} else if gerr != nil {
			addCommitWarn(gerr.Error(), gerr)
		}
	}

	// 二次重映射 Docker/K8s Exec 宿主机 ProtocolCfg.Exec.SSHHostID
	for _, pe := range pendingExecHosts {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		resolvedID := ""
		if pe.oldSSHHostID != "" {
			if mapped, ok := oldHostIDMap[pe.oldSSHHostID]; ok {
				resolvedID = mapped
			}
		}
		if resolvedID == "" && pe.execHostName != "" {
			if target, ok := byName[strings.ToLower(pe.execHostName)]; ok {
				resolvedID = target.ID
			}
		}
		if resolvedID == "" || resolvedID == pe.hostID {
			continue
		}
		if cur, found, gerr := store.GetHost(pe.hostID); gerr == nil && found && cur.ProtocolCfg.Exec != nil {
			if cur.ProtocolCfg.Exec.SSHHostID != resolvedID {
				cur.ProtocolCfg.Exec.SSHHostID = resolvedID
				if _, err := store.SaveHost(cur); err != nil {
					addCommitWarn(fmt.Sprintf("%s: %v", cur.Name, err), err)
				}
			}
		} else if gerr != nil {
			addCommitWarn(gerr.Error(), gerr)
		}
	}

	// 二次关联文件夹默认跳板机 DefaultJumpHostID
	if len(pendingFolderJumps) > 0 {
		curFolders, _ := store.ListFolders()
		folderByID := make(map[string]Folder, len(curFolders))
		for _, f := range curFolders {
			folderByID[f.ID] = f
		}
		for _, pfj := range pendingFolderJumps {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			target, ok := byName[strings.ToLower(pfj.jumpName)]
			if !ok {
				continue
			}
			if f, ok := folderByID[pfj.folderID]; ok {
				f.DefaultJumpHostID = target.ID
				if _, err := store.SaveFolder(f); err != nil {
					addCommitWarn(fmt.Sprintf("%s: %v", f.Name, err), err)
				}
			}
		}
	}

	// 导入完整备份包附带的隧道规则（按主机+模式+监听端口去重）
	if len(preview.Tunnels) > 0 {
		existingTuns, _ := store.ListTunnels()
		tunSeen := make(map[string]bool, len(existingTuns))
		for _, t := range existingTuns {
			tunSeen[fmt.Sprintf("%s|%s|%s:%d", t.HostID, t.Mode, t.BindHost, t.ListenPort)] = true
		}
		for _, et := range preview.Tunnels {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			h, ok := byName[strings.ToLower(strings.TrimSpace(et.HostName))]
			if !ok {
				continue
			}
			key := fmt.Sprintf("%s|%s|%s:%d", h.ID, et.Mode, et.BindHost, et.ListenPort)
			if tunSeen[key] {
				continue
			}
			if _, serr := store.SaveTunnel(TunnelRule{
				HostID:     h.ID,
				Name:       et.Name,
				Mode:       et.Mode,
				BindHost:   et.BindHost,
				ListenPort: et.ListenPort,
				TargetHost: et.TargetHost,
				TargetPort: et.TargetPort,
				AutoStart:  et.AutoStart,
			}); serr == nil {
				tunSeen[key] = true
				res.TunnelsImported++
			} else {
				addCommitWarn(fmt.Sprintf("%s: %v", et.Name, serr), serr)
			}
		}
	}

	// 导入完整备份包附带的快捷命令（按名称+命令去重）
	if len(preview.Snippets) > 0 {
		existingSnips, _ := store.ListSnippets()
		snipSeen := make(map[string]bool, len(existingSnips))
		for _, s := range existingSnips {
			snipSeen[strings.ToLower(strings.TrimSpace(s.Name)+"|"+strings.TrimSpace(s.Command))] = true
		}
		for _, sn := range preview.Snippets {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			key := strings.ToLower(strings.TrimSpace(sn.Name) + "|" + strings.TrimSpace(sn.Command))
			if strings.TrimSpace(sn.Name) == "" || strings.TrimSpace(sn.Command) == "" || snipSeen[key] {
				continue
			}
			if _, serr := store.SaveSnippet(QuickSnippet{
				Name:      sn.Name,
				Category:  sn.Category,
				Command:   sn.Command,
				AutoEnter: sn.AutoEnter,
				SortOrder: sn.SortOrder,
			}); serr == nil {
				snipSeen[key] = true
				res.SnippetsImported++
			} else {
				addCommitWarn(fmt.Sprintf("%s: %v", sn.Name, serr), serr)
			}
		}
	}

	// 导入备份包附带的 SFTP 目录书签（按主机 + 路径去重）
	if len(preview.SFTPBookmarks) > 0 {
		existingBMs, _ := store.ListSFTPBookmarks("")
		bmSeen := make(map[string]bool, len(existingBMs))
		for _, b := range existingBMs {
			bmSeen[b.HostID+"|"+strings.TrimSpace(b.RemotePath)] = true
		}
		for _, bm := range preview.SFTPBookmarks {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			h, ok := byName[strings.ToLower(strings.TrimSpace(bm.HostName))]
			if !ok || strings.TrimSpace(bm.RemotePath) == "" {
				continue
			}
			key := h.ID + "|" + strings.TrimSpace(bm.RemotePath)
			if bmSeen[key] {
				continue
			}
			if _, serr := store.SaveSFTPBookmark(SFTPBookmark{
				HostID:     h.ID,
				Name:       bm.Name,
				RemotePath: bm.RemotePath,
				SortOrder:  bm.SortOrder,
			}); serr == nil {
				bmSeen[key] = true
			} else {
				addCommitWarn(fmt.Sprintf("%s: %v", bm.Name, serr), serr)
			}
		}
	}

	// 导入备份包附带的自定义日志语法高亮规则（按 profile + name + pattern 去重）
	if len(preview.HighlightRules) > 0 {
		existingHRs, _ := store.ListHighlightRules()
		hrSeen := make(map[string]bool, len(existingHRs))
		for _, r := range existingHRs {
			hrSeen[strings.ToLower(r.ProfileName+"|"+r.Name+"|"+r.Pattern)] = true
		}
		for _, r := range preview.HighlightRules {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			key := strings.ToLower(r.ProfileName + "|" + r.Name + "|" + r.Pattern)
			if strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.Pattern) == "" || hrSeen[key] {
				continue
			}
			if _, serr := store.SaveHighlightRule(HighlightRule{
				ProfileName: r.ProfileName,
				Name:        r.Name,
				Pattern:     r.Pattern,
				ColorHex:    r.ColorHex,
				BgHex:       r.BgHex,
				Bold:        r.Bold,
				Enabled:     r.Enabled,
				SortOrder:   r.SortOrder,
			}); serr == nil {
				hrSeen[key] = true
			} else {
				addCommitWarn(fmt.Sprintf("%s: %v", r.Name, serr), serr)
			}
		}
	}

	return res, ctx.Err()
}

// --- 格式嗅探辅助判定 ---

func looksLikeWindTermJSON(root any) bool {
	checkObj := func(m map[string]any) bool {
		if _, ok := m["session.protocol"]; ok {
			return true
		}
		if _, ok := m["session.target"]; ok {
			return true
		}
		prefixHits := 0
		for k := range m {
			if strings.HasPrefix(k, "session.") || strings.HasPrefix(k, "ssh.") {
				prefixHits++
				if prefixHits >= 2 {
					return true
				}
			}
		}
		return false
	}
	switch v := root.(type) {
	case []any:
		for i := 0; i < len(v) && i < 16; i++ {
			if m, ok := v[i].(map[string]any); ok && checkObj(m) {
				return true
			}
		}
	case map[string]any:
		if checkObj(v) {
			return true
		}
		if arr, ok := v["sessions"].([]any); ok {
			for i := 0; i < len(arr) && i < 16; i++ {
				if m, ok := arr[i].(map[string]any); ok && checkObj(m) {
					return true
				}
			}
		}
	}
	return false
}

func looksLikeFinalShellJSON(root any) bool {
	checkObj := func(m map[string]any) bool {
		hasAddr := anyToStr(m["host"]) != "" || anyToStr(m["ip"]) != ""
		_, hasUserName := m["user_name"]
		_, hasAuthType := m["authentication_type"]
		_, hasSecretKeyID := m["secret_key_id"]
		_, hasExecCmd := m["exec_command"]
		_, hasParentID := m["parent_id"]
		if hasAddr && (hasUserName || hasAuthType || hasSecretKeyID || hasExecCmd) {
			return true
		}
		if hasParentID && hasUserName {
			return true
		}
		return false
	}
	checkList := func(arr []any) bool {
		for i := 0; i < len(arr) && i < 32; i++ {
			if m, ok := arr[i].(map[string]any); ok && checkObj(m) {
				return true
			}
		}
		return false
	}
	switch v := root.(type) {
	case []any:
		return checkList(v)
	case map[string]any:
		if checkObj(v) {
			return true
		}
		for _, k := range []string{"connections", "conn_list", "nodes", "data", "config"} {
			if arr, ok := v[k].([]any); ok && checkList(arr) {
				return true
			}
		}
	}
	return false
}

func looksLikePuTTYReg(s string) bool {
	cleaned := stripUTF16Nul(s)
	low := strings.ToLower(cleaned)
	if !strings.Contains(low, `\putty\sessions\`) {
		return false
	}
	return strings.Contains(low, "windows registry editor") ||
		strings.Contains(low, "regedit4") ||
		strings.Contains(low, "[hkey_") ||
		strings.Contains(low, "[hkcu\\")
}

func looksLikeSecureCRTINI(s string) bool {
	hasTypedPrefix := false
	hasKeyField := false
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if strings.HasPrefix(line, `S:"`) || strings.HasPrefix(line, `D:"`) || strings.HasPrefix(line, `Z:"`) {
			hasTypedPrefix = true
			if strings.HasPrefix(line, `S:"Hostname"=`) ||
				strings.HasPrefix(line, `D:"[SSH2] Port"=`) ||
				strings.HasPrefix(line, `D:"[SSH1] Port"=`) ||
				strings.HasPrefix(line, `S:"Protocol Name"=`) {
				hasKeyField = true
			}
		}
		if hasTypedPrefix && hasKeyField {
			return true
		}
	}
	return false
}

func looksLikeXshellINI(s string) bool {
	if strings.Contains(s, "ansible_") {
		return false
	}
	hasConnectionSec := false
	hasXshellMarker := false
	hasHost := false
	hasProto := false
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		low := strings.ToLower(line)
		switch low {
		case "[connection]":
			hasConnectionSec = true
		case "[connection:authentication]", "[connection:ssh]", "[sessioninfo]":
			hasXshellMarker = true
		default:
			if strings.HasPrefix(low, "host=") {
				hasHost = true
			} else if strings.HasPrefix(low, "protocol=") {
				hasProto = true
			}
		}
		if hasConnectionSec && (hasXshellMarker || (hasHost && hasProto)) {
			return true
		}
	}
	return false
}

func looksLikeTabbyYAML(s string) bool {
	low := strings.ToLower(s)
	if !strings.Contains(low, "profiles:") || (!strings.Contains(low, "options:") && !strings.Contains(low, "host:")) {
		return false
	}
	if strings.Contains(low, "ssh:custom:") || strings.Contains(low, "disabledynamictitle:") || strings.Contains(low, "colorscheme:") {
		return true
	}
	for _, raw := range strings.Split(low, "\n") {
		trimmed := strings.TrimSuffix(raw, "\r")
		if len(trimmed) == 0 || trimmed[0] == ' ' || trimmed[0] == '\t' || trimmed[0] == '#' {
			continue
		}
		for _, topKey := range []string{"version:", "groups:", "terminal:", "hotkeys:", "appearance:", "configsync:", "vault:", "ssh:"} {
			if strings.HasPrefix(trimmed, topKey) {
				return true
			}
		}
	}
	return false
}

func looksLikeOpenSSHConfig(s string) bool {
	hasHost := false
	hasDirective := false
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, _, ok := splitSSHConfigKV(line)
		if !ok {
			continue
		}
		switch strings.ToLower(k) {
		case "host":
			hasHost = true
		case "hostname", "identityfile", "proxyjump", "proxycommand", "serveraliveinterval", "forwardagent":
			hasDirective = true
		}
		if hasHost && hasDirective {
			return true
		}
	}
	return false
}

func looksLikeAnsibleInventory(s string) bool {
	hasSection := false
	hasAnsibleVar := false
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") && !strings.HasPrefix(strings.ToLower(line), "[bookmarks") {
			hasSection = true
		}
		if strings.Contains(line, "ansible_host=") || strings.Contains(line, "ansible_ssh_host=") || strings.Contains(line, "ansible_user=") {
			hasAnsibleVar = true
		}
	}
	return hasAnsibleVar || (hasSection && strings.Contains(s, "ansible_"))
}

func looksLikeYAMLHostDoc(s string) bool {
	low := strings.ToLower(s)
	return (strings.Contains(low, "profiles:") && strings.Contains(low, "host:")) ||
		(strings.Contains(low, "hosts:") && strings.Contains(low, "host:")) ||
		(strings.HasPrefix(strings.TrimSpace(s), "- ") && strings.Contains(low, "host:"))
}

func looksLikeCSVWithHeader(s string) bool {
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		delim := detectCSVDelimiter(line)
		if delim == 0 {
			return false
		}
		cols := strings.Split(line, string(delim))
		if len(cols) < 2 {
			return false
		}
		matched := 0
		hasHostCol := false
		for _, c := range cols {
			if field := mapCSVHeaderColumn(c); field != "" {
				matched++
				if field == "host" {
					hasHostCol = true
				}
			}
		}
		return hasHostCol && matched >= 2
	}
	return false
}

// --- 各类具体解析器 ---

func parseAgentDeckBackupToPreview(content, source, passphrase string) (ImportPreview, error) {
	var env BackupEnvelope
	if err := json.Unmarshal([]byte(content), &env); err != nil {
		return ImportPreview{Source: source, DetectedFormat: ImportFormatAgentDeckJSON}, fmt.Errorf("解析 AgentDeck 备份文件失败: %w", err)
	}
	prev := ImportPreview{
		Source:         source,
		DetectedFormat: ImportFormatAgentDeckJSON,
	}
	if env.Encrypted {
		prev.DetectedFormat = ImportFormatAgentDeckEncrypted
		metaCopy := env.Meta
		prev.EncryptedMeta = &metaCopy
		if strings.TrimSpace(passphrase) == "" {
			prev.NeedsPassphrase = true
			return prev, nil
		}
	}
	payload, err := DecryptBackupEnvelope(env, passphrase)
	if err != nil {
		return prev, err
	}
	prev.CompleteProfiles = true
	prev.IncludesSecrets = payload.IncludesSecrets || env.Encrypted || env.Meta.HasSecrets
	prev.Folders = append([]string(nil), payload.Folders...)
	prev.FolderConfigs = append([]BackupFolder(nil), payload.FolderConfigs...)
	prev.Tunnels = append([]ExportTunnel(nil), payload.Tunnels...)
	prev.Snippets = append([]QuickSnippet(nil), payload.Snippets...)
	prev.Keys = append([]BackupKey(nil), payload.Keys...)
	prev.Macros = append([]MacroRecord(nil), payload.Macros...)
	prev.SFTPBookmarks = append([]ExportSFTPBookmark(nil), payload.SFTPBookmarks...)
	prev.HighlightRules = append([]HighlightRule(nil), payload.HighlightRules...)
	for _, bf := range payload.FolderConfigs {
		if fp := normalizeFolderPath(firstNonEmptyStr(bf.Path, bf.Name)); fp != "" {
			prev.Folders = append(prev.Folders, fp)
		}
	}
	sourceIDToName := make(map[string]string, len(payload.Hosts))
	for _, bh := range payload.Hosts {
		if sid := strings.TrimSpace(bh.SourceID); sid != "" {
			sourceIDToName[sid] = firstNonEmptyStr(bh.Name, bh.Host)
		}
	}
	for i, bh := range payload.Hosts {
		inherit := true
		if bh.InheritFolderDefaults != nil {
			inherit = *bh.InheritFolderDefaults
		}
		var protoCfg ProtocolConfig
		if bh.ProtocolCfg != nil {
			protoCfg = cloneProtocolConfig(*bh.ProtocolCfg)
		}
		execSSHHostID := ""
		if protoCfg.Exec != nil {
			execSSHHostID = strings.TrimSpace(protoCfg.Exec.SSHHostID)
		}
		prof := HostProfile{
			Name:                  firstNonEmptyStr(bh.Name, bh.Host),
			Protocol:              bh.Protocol,
			Host:                  strings.TrimSpace(bh.Host),
			Port:                  bh.Port,
			User:                  strings.TrimSpace(bh.User),
			AuthType:              bh.AuthType,
			Password:              bh.Password,
			KeyID:                 strings.TrimSpace(bh.KeyID),
			KeyPath:               strings.TrimSpace(bh.KeyPath),
			KeyContent:            bh.KeyContent,
			Passphrase:            bh.Passphrase,
			TOTPSecret:            strings.TrimSpace(bh.TOTPSecret),
			EnvTier:               strings.TrimSpace(bh.EnvTier),
			TmuxSession:           strings.TrimSpace(bh.TmuxSession),
			ProxyType:             bh.ProxyType,
			ProxyHost:             strings.TrimSpace(bh.ProxyHost),
			ProxyPort:             bh.ProxyPort,
			ProxyUser:             strings.TrimSpace(bh.ProxyUser),
			ProxyPass:             bh.ProxyPass,
			ProxyCommand:          strings.TrimSpace(bh.ProxyCommand),
			KeepAliveSec:          bh.KeepAliveSec,
			ConnectTimeoutSec:     bh.ConnectTimeoutSec,
			TermType:              strings.TrimSpace(bh.TermType),
			ForwardAgent:          bh.ForwardAgent,
			EnableX11:             bh.EnableX11,
			EnvVars:               bh.EnvVars,
			StartupCmd:            strings.TrimSpace(bh.StartupCmd),
			AutoMacroID:           strings.TrimSpace(bh.AutoMacroID),
			FollowSFTP:            bh.FollowSFTP,
			Pinned:                bh.Pinned,
			InheritFolderDefaults: inherit,
			Color:                 strings.TrimSpace(bh.Color),
			ProtocolCfg:           protoCfg,
			Tags:                  append([]string(nil), bh.Tags...),
			Notes:                 bh.Notes,
			OSFamily:              bh.OSFamily,
			SortOrder:             bh.SortOrder,
		}
		prof.Protocol = prof.EffectiveProtocol()
		if prof.Port <= 0 || prof.Port > 65535 {
			prof.Port = prof.EffectivePort()
		}
		if prof.AuthType == "" {
			prof.AuthType = inferAuthType(prof)
		}
		prev.Items = append(prev.Items, ParsedHostItem{
			LineNo:          i + 1,
			SourceID:        strings.TrimSpace(bh.SourceID),
			FolderPath:      normalizeFolderPath(bh.FolderPath),
			JumpHostName:    strings.TrimSpace(bh.JumpHostName),
			ExecSSHHostName: firstNonEmptyStr(bh.ExecSSHHostName, sourceIDToName[execSSHHostID]),
			KeyName:         strings.TrimSpace(bh.KeyName),
			KeyFingerprint:  strings.TrimSpace(bh.KeyFingerprint),
			AutoMacroName:   strings.TrimSpace(bh.AutoMacroName),
			Profile:         prof,
		})
	}
	return prev, nil
}

func parseOpenSSHToPreview(content, source string) ImportPreview {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatOpenSSH}
	type block struct {
		lineNo       int
		folderPath   string
		note         string
		aliases      []string
		hostName     string
		user         string
		port         int
		identityFile string
		proxyJump    string
		proxyCommand string
		keepAlive    int
	}
	var blocks []*block
	var cur *block
	pendingFolder := ""
	pendingNote := ""

	for idx, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			cBody := strings.TrimSpace(strings.TrimPrefix(line, "#"))
			if after, ok := cutPrefixFold(cBody, "Folder:"); ok {
				pendingFolder = normalizeFolderPath(after)
			} else if after, ok := cutPrefixFold(cBody, "Group:"); ok {
				pendingFolder = normalizeFolderPath(after)
			} else if after, ok := cutPrefixFold(cBody, "Note:"); ok {
				pendingNote = strings.TrimSpace(after)
			}
			continue
		}
		if pos := strings.Index(line, " #"); pos > 0 {
			line = strings.TrimSpace(line[:pos])
		}
		k, v, ok := splitSSHConfigKV(line)
		if !ok {
			continue
		}
		switch strings.ToLower(k) {
		case "host":
			aliases := strings.Fields(v)
			var concrete []string
			for _, a := range aliases {
				if !strings.ContainsAny(a, "*?!") {
					concrete = append(concrete, a)
				}
			}
			cur = &block{
				lineNo:     idx + 1,
				folderPath: pendingFolder,
				note:       pendingNote,
				aliases:    concrete,
				port:       22,
			}
			pendingFolder = ""
			pendingNote = ""
			blocks = append(blocks, cur)
		case "hostname":
			if cur != nil {
				cur.hostName = strings.Trim(v, `"'`)
			}
		case "user":
			if cur != nil {
				cur.user = strings.Trim(v, `"'`)
			}
		case "port":
			if cur != nil {
				if p, err := strconv.Atoi(v); err == nil && p > 0 && p <= 65535 {
					cur.port = p
				}
			}
		case "identityfile":
			if cur != nil && cur.identityFile == "" {
				cur.identityFile = strings.Trim(v, `"'`)
			}
		case "proxyjump":
			if cur != nil {
				cur.proxyJump = strings.Trim(v, `"'`)
			}
		case "proxycommand":
			if cur != nil {
				cur.proxyCommand = v
			}
		case "serveraliveinterval":
			if cur != nil {
				if sec, err := strconv.Atoi(v); err == nil && sec >= 0 {
					cur.keepAlive = sec
				}
			}
		}
	}

	for _, blk := range blocks {
		for _, alias := range blk.aliases {
			host := firstNonEmptyStr(blk.hostName, alias)
			if host == "" {
				continue
			}
			authType := AuthAgent
			if blk.identityFile != "" {
				authType = AuthKey
			}
			proxyType := ProxyNone
			if blk.proxyCommand != "" && !strings.EqualFold(blk.proxyCommand, "none") {
				proxyType = ProxyCommand
			}
			jumpName := ""
			if blk.proxyJump != "" && !strings.EqualFold(blk.proxyJump, "none") {
				firstHop := strings.TrimSpace(strings.Split(blk.proxyJump, ",")[0])
				if at := strings.LastIndex(firstHop, "@"); at >= 0 {
					firstHop = firstHop[at+1:]
				}
				if colon := strings.LastIndex(firstHop, ":"); colon >= 0 {
					firstHop = firstHop[:colon]
				}
				jumpName = strings.TrimSpace(firstHop)
			}
			prev.Items = append(prev.Items, ParsedHostItem{
				LineNo:       blk.lineNo,
				FolderPath:   blk.folderPath,
				JumpHostName: jumpName,
				Profile: HostProfile{
					Name:         alias,
					Host:         host,
					Port:         blk.port,
					User:         blk.user,
					AuthType:     authType,
					KeyPath:      blk.identityFile,
					ProxyType:    proxyType,
					ProxyCommand: blk.proxyCommand,
					KeepAliveSec: blk.keepAlive,
					FollowSFTP:   true,
					Notes:        blk.note,
					Tags:         []string{"openssh"},
				},
			})
		}
	}
	return prev
}

func parseMobaXtermToPreview(content, source string) ImportPreview {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatMobaXterm}
	curSection := ""
	curFolder := ""
	secTotalEntries := 0
	secParsedEntries := 0

	flushSectionFolder := func() {
		if curFolder == "" {
			return
		}
		// 保留含已解析主机的分组以及原文件中真正为空的分组；若分组内仅包含未支持协议则不生成多余空分组
		if secParsedEntries > 0 || secTotalEntries == 0 {
			prev.Folders = append(prev.Folders, curFolder)
		}
	}

	for idx, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			flushSectionFolder()
			curSection = strings.TrimSpace(line[1 : len(line)-1])
			curFolder = ""
			secTotalEntries = 0
			secParsedEntries = 0
			continue
		}
		if !strings.HasPrefix(strings.ToLower(curSection), "bookmarks") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if strings.EqualFold(k, "SubRep") {
			curFolder = normalizeFolderPath(unescapeMobaXtermText(v))
			continue
		}
		if strings.EqualFold(k, "ImgNum") {
			continue
		}
		secTotalEntries++
		prof, parsed := parseMobaXtermEntry(k, v)
		if !parsed {
			continue
		}
		secParsedEntries++
		prev.Items = append(prev.Items, ParsedHostItem{
			LineNo:     idx + 1,
			FolderPath: curFolder,
			Profile:    prof,
		})
	}
	flushSectionFolder()
	return prev
}

func parseXshellToPreview(content, source string) ImportPreview {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatXshell}
	defaultName := deriveDefaultSessionName(source)

	type xshBlock struct {
		lineNo     int
		name       string
		folderPath string
		host       string
		port       int
		protocol   HostProtocol
		user       string
		method     string
		keyPath    string
		notes      string
		fwdAgent   bool
		enableX11  bool
		startupCmd string
		hasData    bool
	}
	var blocks []*xshBlock
	cur := &xshBlock{lineNo: 1, protocol: ProtocolSSH}
	curSection := ""

	flushBlock := func(nextLine int) {
		if cur != nil && cur.hasData && strings.TrimSpace(cur.host) != "" {
			blocks = append(blocks, cur)
		}
		cur = &xshBlock{lineNo: nextLine, protocol: ProtocolSSH}
	}

	for idx, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			cBody := strings.TrimSpace(strings.TrimLeft(line, "#;"))
			if after, ok := cutPrefixFold(cBody, "Folder:"); ok {
				cur.folderPath = normalizeFolderPath(after)
			} else if after, ok := cutPrefixFold(cBody, "Group:"); ok {
				cur.folderPath = normalizeFolderPath(after)
			} else if after, ok := cutPrefixFold(cBody, "Name:"); ok {
				cur.name = strings.TrimSpace(after)
			} else if after, ok := cutPrefixFold(cBody, "SessionName:"); ok {
				cur.name = strings.TrimSpace(after)
			}
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sec := strings.TrimSpace(line[1 : len(line)-1])
			lowSec := strings.ToLower(sec)
			if (lowSec == "sessioninfo" && cur.hasData) || (lowSec == "connection" && cur.host != "") {
				flushBlock(idx + 1)
			}
			curSection = lowSec
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		switch curSection {
		case "sessioninfo":
			switch k {
			case "description":
				cur.notes = v
			case "name":
				cur.name = v
			case "folder":
				cur.folderPath = normalizeFolderPath(v)
			}
		case "connection":
			cur.hasData = true
			switch k {
			case "host":
				cur.host = v
			case "port":
				if p, err := strconv.Atoi(v); err == nil && p > 0 && p <= 65535 {
					cur.port = p
				}
			case "protocol":
				switch strings.ToUpper(v) {
				case "TELNET":
					cur.protocol = ProtocolTelnet
				case "SERIAL":
					cur.protocol = ProtocolSerial
				case "RDP":
					cur.protocol = ProtocolRDP
				default:
					cur.protocol = ProtocolSSH
				}
			case "description":
				if cur.notes == "" {
					cur.notes = v
				}
			}
		case "connection:authentication":
			cur.hasData = true
			switch k {
			case "username":
				cur.user = v
			case "userkey":
				cur.keyPath = v
			case "method":
				cur.method = strings.ToLower(v)
			}
		case "connection:ssh":
			switch k {
			case "forwardagent":
				cur.fwdAgent = v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
			case "x11forwarding":
				cur.enableX11 = v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
			}
		case "connection:loginscripts":
			if k == "command" && cur.startupCmd == "" {
				cur.startupCmd = v
			}
		}
	}
	flushBlock(0)

	for i, blk := range blocks {
		name := blk.name
		if name == "" && len(blocks) == 1 && defaultName != "" {
			name = defaultName
		}
		if name == "" {
			name = blk.host
		}
		prof := HostProfile{
			Name:                  name,
			Protocol:              blk.protocol,
			Host:                  blk.host,
			Port:                  blk.port,
			User:                  blk.user,
			KeyPath:               blk.keyPath,
			ForwardAgent:          blk.fwdAgent,
			EnableX11:             blk.enableX11,
			StartupCmd:            blk.startupCmd,
			Notes:                 blk.notes,
			FollowSFTP:            blk.protocol == ProtocolSSH,
			InheritFolderDefaults: true,
			Tags:                  []string{"xshell"},
		}
		if prof.Port <= 0 || prof.Port > 65535 {
			prof.Port = prof.EffectivePort()
		}
		switch {
		case blk.keyPath != "" || blk.method == "publickey" || blk.method == "2":
			prof.AuthType = AuthKey
		case blk.method == "password" || blk.method == "1":
			prof.AuthType = AuthPassword
		default:
			prof.AuthType = inferAuthType(prof)
		}
		prev.Items = append(prev.Items, ParsedHostItem{
			LineNo:     maxInt(blk.lineNo, i+1),
			FolderPath: blk.folderPath,
			Profile:    prof,
		})
	}
	return prev
}

func parsePuTTYToPreview(content, source string) ImportPreview {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatPuTTY}
	cleaned := stripUTF16Nul(content)

	type puttySession struct {
		lineNo      int
		rawName     string
		hostName    string
		port        int
		userName    string
		protocol    string
		keyPath     string
		fwdAgent    bool
		x11         bool
		pingSec     int
		proxyMethod int
		proxyHost   string
		proxyPort   int
		proxyUser   string
		proxyCmd    string
		remoteCmd   string
		serialLine  string
		serialSpeed int
	}

	var sessions []*puttySession
	var cur *puttySession

	// 合并 .reg 反斜杠续行
	rawLines := strings.Split(cleaned, "\n")
	var mergedLines []string
	var lineNos []int
	for idx := 0; idx < len(rawLines); idx++ {
		ln := strings.TrimSuffix(rawLines[idx], "\r")
		startNo := idx + 1
		for strings.HasSuffix(strings.TrimSpace(ln), `\`) && idx+1 < len(rawLines) && !strings.HasPrefix(strings.TrimSpace(ln), "[") {
			ln = strings.TrimSuffix(strings.TrimSpace(ln), `\`) + strings.TrimSpace(strings.TrimSuffix(rawLines[idx+1], "\r"))
			idx++
		}
		mergedLines = append(mergedLines, ln)
		lineNos = append(lineNos, startNo)
	}

	const marker = `\putty\sessions\`
	for i, raw := range mergedLines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sec := strings.TrimSpace(line[1 : len(line)-1])
			low := strings.ToLower(sec)
			pos := strings.Index(low, marker)
			if pos < 0 {
				cur = nil
				continue
			}
			sessName := strings.TrimSpace(sec[pos+len(marker):])
			if sessName == "" {
				cur = nil
				continue
			}
			cur = &puttySession{
				lineNo:  lineNos[i],
				rawName: sessName,
			}
			sessions = append(sessions, cur)
			continue
		}
		if cur == nil {
			continue
		}
		kRaw, vRaw, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.Trim(strings.TrimSpace(kRaw), `"`))
		val := strings.TrimSpace(vRaw)
		parseStrVal := func(v string) string {
			v = strings.TrimSpace(v)
			if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
				return unescapeRegString(v[1 : len(v)-1])
			}
			return v
		}
		parseDwordVal := func(v string) (int, bool) {
			if after, ok := cutPrefixFold(v, "dword:"); ok {
				n, err := strconv.ParseInt(strings.TrimSpace(after), 16, 32)
				if err == nil {
					return int(n), true
				}
			}
			return 0, false
		}
		switch key {
		case "hostname":
			cur.hostName = parseStrVal(val)
		case "portnumber":
			if n, ok := parseDwordVal(val); ok && n > 0 && n <= 65535 {
				cur.port = n
			}
		case "username":
			cur.userName = parseStrVal(val)
		case "protocol":
			cur.protocol = strings.ToLower(parseStrVal(val))
		case "publickeyfile":
			cur.keyPath = parseStrVal(val)
		case "agentfwd":
			if n, ok := parseDwordVal(val); ok {
				cur.fwdAgent = n != 0
			}
		case "x11forward":
			if n, ok := parseDwordVal(val); ok {
				cur.x11 = n != 0
			}
		case "pingintervalsecs":
			if n, ok := parseDwordVal(val); ok && n >= 0 {
				cur.pingSec = n
			}
		case "proxymethod":
			if n, ok := parseDwordVal(val); ok {
				cur.proxyMethod = n
			}
		case "proxyhost":
			cur.proxyHost = parseStrVal(val)
		case "proxyport":
			if n, ok := parseDwordVal(val); ok && n > 0 && n <= 65535 {
				cur.proxyPort = n
			}
		case "proxyusername":
			cur.proxyUser = parseStrVal(val)
		case "proxytelnetcommand":
			cur.proxyCmd = parseStrVal(val)
		case "remotecommand":
			cur.remoteCmd = parseStrVal(val)
		case "serialline":
			cur.serialLine = parseStrVal(val)
		case "serialspeed":
			if n, ok := parseDwordVal(val); ok && n > 0 {
				cur.serialSpeed = n
			}
		}
	}

	for _, s := range sessions {
		decodedName, err := url.PathUnescape(s.rawName)
		if err != nil || strings.TrimSpace(decodedName) == "" {
			decodedName = s.rawName
		}
		decodedName = strings.TrimSpace(decodedName)
		if strings.EqualFold(decodedName, "Default Settings") && strings.TrimSpace(s.hostName) == "" {
			continue
		}

		proto := ProtocolSSH
		switch s.protocol {
		case "telnet":
			proto = ProtocolTelnet
		case "serial":
			proto = ProtocolSerial
		}

		host := strings.TrimSpace(s.hostName)
		user := strings.TrimSpace(s.userName)
		if at := strings.LastIndex(host, "@"); at > 0 {
			if user == "" {
				user = strings.TrimSpace(host[:at])
			}
			host = strings.TrimSpace(host[at+1:])
		}
		var protoCfg ProtocolConfig
		if proto == ProtocolSerial {
			if host == "" {
				host = strings.TrimSpace(s.serialLine)
			}
			if host == "" {
				continue
			}
			baud := s.serialSpeed
			if baud <= 0 {
				baud = 115200
			}
			protoCfg.Serial = &SerialConfig{PortName: host, BaudRate: baud, DataBits: 8, StopBits: 1, Parity: "none"}
		} else if host == "" {
			continue
		}

		folderPath := ""
		name := decodedName
		normName := strings.ReplaceAll(decodedName, `\`, "/")
		if slash := strings.LastIndex(normName, "/"); slash > 0 {
			folderPath = normalizeFolderPath(normName[:slash])
			name = strings.TrimSpace(normName[slash+1:])
		}
		if name == "" {
			name = host
		}

		proxyType := ProxyNone
		proxyCmd := ""
		switch s.proxyMethod {
		case 1:
			if s.proxyHost != "" {
				proxyType = ProxyHTTP
			}
		case 3:
			if s.proxyHost != "" {
				proxyType = ProxySOCKS5
			}
		case 5:
			if s.proxyCmd != "" {
				proxyType = ProxyCommand
				proxyCmd = s.proxyCmd
			}
		}

		prof := HostProfile{
			Name:                  name,
			Protocol:              proto,
			Host:                  host,
			Port:                  s.port,
			User:                  user,
			KeyPath:               s.keyPath,
			ProxyType:             proxyType,
			ProxyHost:             s.proxyHost,
			ProxyPort:             s.proxyPort,
			ProxyUser:             s.proxyUser,
			ProxyCommand:          proxyCmd,
			KeepAliveSec:          s.pingSec,
			ForwardAgent:          s.fwdAgent,
			EnableX11:             s.x11,
			StartupCmd:            s.remoteCmd,
			ProtocolCfg:           protoCfg,
			FollowSFTP:            proto == ProtocolSSH,
			InheritFolderDefaults: true,
			Tags:                  []string{"putty"},
		}
		if prof.Port <= 0 || prof.Port > 65535 {
			prof.Port = prof.EffectivePort()
		}
		prof.AuthType = inferAuthType(prof)
		prev.Items = append(prev.Items, ParsedHostItem{
			LineNo:     s.lineNo,
			FolderPath: folderPath,
			Profile:    prof,
		})
	}
	return prev
}

func parseTabbyToPreview(content, source string) (ImportPreview, error) {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatTabby}
	var root map[string]any
	if err := yaml.Unmarshal([]byte(content), &root); err != nil {
		return prev, fmt.Errorf("Tabby YAML 语法错误: %w", err)
	}
	if root == nil {
		return prev, fmt.Errorf("Tabby 配置为空")
	}

	groupNameByID := map[string]string{}
	if groups, ok := root["groups"].([]any); ok {
		for _, g := range groups {
			if gm, ok := g.(map[string]any); ok {
				gid := anyToStr(gm["id"])
				name := anyToStr(gm["name"])
				if gid != "" && name != "" {
					groupNameByID[gid] = name
				}
			}
		}
	}

	rawProfiles, _ := root["profiles"].([]any)
	profileNameByID := make(map[string]string, len(rawProfiles))
	for _, p := range rawProfiles {
		if pm, ok := p.(map[string]any); ok {
			pid := anyToStr(pm["id"])
			pname := anyToStr(pm["name"])
			if pid != "" && pname != "" {
				profileNameByID[pid] = pname
			}
		}
	}

	for idx, p := range rawProfiles {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		typ := strings.ToLower(anyToStr(pm["type"]))
		var proto HostProtocol
		switch typ {
		case "", "ssh":
			proto = ProtocolSSH
		case "telnet":
			proto = ProtocolTelnet
		case "serial":
			proto = ProtocolSerial
		default:
			continue
		}

		opt, _ := pm["options"].(map[string]any)
		if opt == nil {
			opt = pm
		}

		var protoCfg ProtocolConfig
		host := firstNonEmptyStr(anyToStr(opt["host"]), anyToStr(opt["hostname"]), anyToStr(opt["ip"]))
		port := anyToInt(opt["port"])
		if proto == ProtocolSerial {
			portName := firstNonEmptyStr(anyToStr(opt["port"]), host)
			if portName == "" {
				continue
			}
			host = portName
			baud := anyToInt(opt["baudrate"])
			if baud <= 0 {
				baud = 115200
			}
			protoCfg.Serial = &SerialConfig{PortName: portName, BaudRate: baud, DataBits: 8, StopBits: 1, Parity: "none"}
			port = 0
		} else if host == "" {
			continue
		}

		name := firstNonEmptyStr(anyToStr(pm["name"]), host)
		group := anyToStr(pm["group"])
		if mapped, ok := groupNameByID[group]; ok {
			group = mapped
		}
		user := firstNonEmptyStr(anyToStr(opt["user"]), anyToStr(opt["username"]))
		pass := anyToStr(opt["password"])
		keyPath := firstNonEmptyStr(anyToStr(opt["privateKeyPath"]), anyToStr(opt["keyPath"]))
		if keyPath == "" {
			if arr, ok := opt["privateKeys"].([]any); ok && len(arr) > 0 {
				keyPath = anyToStr(arr[0])
			}
		}
		jumpRaw := anyToStr(opt["jumpHost"])
		jumpName := jumpRaw
		if mapped, ok := profileNameByID[jumpRaw]; ok {
			jumpName = mapped
		}
		proxyCmd := anyToStr(opt["proxyCommand"])
		proxyType := ProxyNone
		if proxyCmd != "" && !strings.EqualFold(proxyCmd, "none") {
			proxyType = ProxyCommand
		} else {
			proxyCmd = ""
		}
		keepAlive := anyToInt(opt["keepaliveInterval"])
		if keepAlive >= 1000 {
			keepAlive = keepAlive / 1000
		}

		prof := HostProfile{
			Name:                  name,
			Protocol:              proto,
			Host:                  host,
			Port:                  port,
			User:                  user,
			Password:              pass,
			KeyPath:               keyPath,
			ProxyType:             proxyType,
			ProxyCommand:          proxyCmd,
			KeepAliveSec:          keepAlive,
			ForwardAgent:          anyToBool(opt["agentForward"]),
			EnableX11:             anyToBool(opt["x11"]),
			ProtocolCfg:           protoCfg,
			FollowSFTP:            proto == ProtocolSSH,
			InheritFolderDefaults: true,
			Color:                 anyToStr(pm["color"]),
			Tags:                  []string{"tabby"},
		}
		if prof.Port <= 0 || prof.Port > 65535 {
			prof.Port = prof.EffectivePort()
		}
		prof.AuthType = inferAuthType(prof)

		prev.Items = append(prev.Items, ParsedHostItem{
			LineNo:       idx + 1,
			FolderPath:   normalizeFolderPath(group),
			JumpHostName: jumpName,
			Profile:      prof,
		})

		// 提取 Tabby SSH 端口转发规则
		if fps, ok := opt["forwardedPorts"].([]any); ok {
			for _, fp := range fps {
				fm, ok := fp.(map[string]any)
				if !ok {
					continue
				}
				listenPort := anyToInt(fm["port"])
				if listenPort <= 0 || listenPort > 65535 {
					continue
				}
				mode := TunnelLocal
				switch strings.ToLower(anyToStr(fm["type"])) {
				case "remote":
					mode = TunnelRemote
				case "dynamic":
					mode = TunnelDynamic
				}
				bindHost := firstNonEmptyStr(anyToStr(fm["host"]), "127.0.0.1")
				targetHost := anyToStr(fm["targetAddress"])
				targetPort := anyToInt(fm["targetPort"])
				prev.Tunnels = append(prev.Tunnels, ExportTunnel{
					HostName:   name,
					Name:       firstNonEmptyStr(anyToStr(fm["description"]), fmt.Sprintf("%s :%d", strings.ToUpper(string(mode)), listenPort)),
					Mode:       mode,
					BindHost:   bindHost,
					ListenPort: listenPort,
					TargetHost: targetHost,
					TargetPort: targetPort,
				})
			}
		}
	}
	if len(prev.Items) == 0 {
		return prev, fmt.Errorf("未在 Tabby 配置中找到可导入的远程会话")
	}
	return prev, nil
}

func parseFinalShellToPreview(content, source string) (ImportPreview, error) {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatFinalShell}
	var root any
	if err := json.Unmarshal([]byte(content), &root); err != nil {
		return prev, fmt.Errorf("FinalShell JSON 语法错误: %w", err)
	}

	var nodes []map[string]any
	collectMaps := func(arr []any) {
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok {
				nodes = append(nodes, m)
			}
		}
	}
	switch v := root.(type) {
	case []any:
		collectMaps(v)
	case map[string]any:
		for _, k := range []string{"folders", "connections", "conn_list", "nodes", "data", "config"} {
			if arr, ok := v[k].([]any); ok {
				collectMaps(arr)
			}
		}
		if len(nodes) == 0 {
			nodes = append(nodes, v)
		}
	}

	type fsFolder struct {
		name     string
		parentID string
	}
	folderMap := make(map[string]fsFolder)
	for _, n := range nodes {
		id := anyToStr(n["id"])
		host := firstNonEmptyStr(anyToStr(n["host"]), anyToStr(n["ip"]))
		typ := strings.ToLower(anyToStr(n["type"]))
		isFolder := anyToBool(n["is_folder"]) || typ == "folder" || typ == "dir" || (id != "" && host == "" && anyToStr(n["name"]) != "")
		if isFolder && id != "" {
			folderMap[id] = fsFolder{
				name:     anyToStr(n["name"]),
				parentID: anyToStr(n["parent_id"]),
			}
		}
	}
	resolveFSFolderPath := func(parentID string) string {
		if parentID == "" {
			return ""
		}
		var parts []string
		seen := make(map[string]bool)
		cur := parentID
		for hops := 0; cur != "" && hops < 32; hops++ {
			if seen[cur] {
				break
			}
			seen[cur] = true
			f, ok := folderMap[cur]
			if !ok {
				break
			}
			if f.name != "" {
				parts = append(parts, f.name)
			}
			cur = f.parentID
		}
		for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
			parts[i], parts[j] = parts[j], parts[i]
		}
		return normalizeFolderPath(strings.Join(parts, "/"))
	}
	for id := range folderMap {
		if fp := resolveFSFolderPath(id); fp != "" {
			prev.Folders = append(prev.Folders, fp)
		}
	}

	for idx, n := range nodes {
		host := firstNonEmptyStr(anyToStr(n["host"]), anyToStr(n["ip"]))
		if host == "" {
			continue
		}
		proto := ProtocolSSH
		protoRaw := strings.ToLower(firstNonEmptyStr(anyToStr(n["protocol"]), anyToStr(n["type"])))
		switch protoRaw {
		case "rdp", "102":
			proto = ProtocolRDP
		case "telnet":
			proto = ProtocolTelnet
		}
		port := anyToInt(n["port"])
		user := firstNonEmptyStr(anyToStr(n["user_name"]), anyToStr(n["username"]), anyToStr(n["user"]))
		pass := anyToStr(n["password"])
		keyPath := firstNonEmptyStr(anyToStr(n["secret_key_path"]), anyToStr(n["private_key_path"]), anyToStr(n["key_path"]))
		name := firstNonEmptyStr(anyToStr(n["name"]), host)
		folder := firstNonEmptyStr(anyToStr(n["folder"]), anyToStr(n["folder_path"]), anyToStr(n["group"]))
		if folder == "" {
			folder = resolveFSFolderPath(anyToStr(n["parent_id"]))
		}

		prof := HostProfile{
			Name:                  name,
			Protocol:              proto,
			Host:                  host,
			Port:                  port,
			User:                  user,
			Password:              pass,
			KeyPath:               keyPath,
			StartupCmd:            anyToStr(n["exec_command"]),
			Notes:                 firstNonEmptyStr(anyToStr(n["description"]), anyToStr(n["notes"])),
			FollowSFTP:            proto == ProtocolSSH,
			InheritFolderDefaults: true,
			Tags:                  []string{"finalshell"},
		}
		if prof.Port <= 0 || prof.Port > 65535 {
			prof.Port = prof.EffectivePort()
		}
		switch anyToInt(n["authentication_type"]) {
		case 1:
			prof.AuthType = AuthPassword
		case 2:
			prof.AuthType = AuthKey
		case 3:
			prof.AuthType = AuthAgent
		default:
			prof.AuthType = inferAuthType(prof)
		}
		prev.Items = append(prev.Items, ParsedHostItem{
			LineNo:     idx + 1,
			FolderPath: normalizeFolderPath(folder),
			Profile:    prof,
		})
	}
	if len(prev.Items) == 0 {
		return prev, fmt.Errorf("未在 FinalShell JSON 中找到可导入的主机记录")
	}
	return prev, nil
}

func parseSecureCRTToPreview(content, source string) ImportPreview {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatSecureCRT}
	defaultName := deriveDefaultSessionName(source)

	type scrtSession struct {
		lineNo       int
		name         string
		folderPath   string
		host         string
		port         int
		user         string
		protocol     HostProtocol
		keyPath      string
		fwdAgent     bool
		enableX11    bool
		firewallName string
		descLines    []string
	}
	var sessions []*scrtSession
	cur := &scrtSession{lineNo: 1, protocol: ProtocolSSH}
	flush := func(nextLine int, nextName string) {
		if cur != nil && strings.TrimSpace(cur.host) != "" {
			sessions = append(sessions, cur)
		}
		cur = &scrtSession{lineNo: nextLine, name: nextName, protocol: ProtocolSSH}
	}

	rawLines := strings.Split(content, "\n")
	for idx := 0; idx < len(rawLines); idx++ {
		line := strings.TrimSpace(strings.TrimSuffix(rawLines[idx], "\r"))
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sec := strings.TrimSpace(line[1 : len(line)-1])
			flush(idx+1, sec)
			continue
		}
		if len(line) < 5 || line[1] != ':' || line[2] != '"' {
			continue
		}
		kind := line[0]
		rest := line[3:]
		endQ := strings.IndexByte(rest, '"')
		if endQ < 0 {
			continue
		}
		key := rest[:endQ]
		afterQ := rest[endQ+1:]
		if !strings.HasPrefix(afterQ, "=") {
			continue
		}
		val := strings.TrimSpace(afterQ[1:])

		switch kind {
		case 'S':
			switch strings.ToLower(key) {
			case "hostname":
				if cur.host != "" {
					flush(idx+1, "")
				}
				cur.host = val
			case "username":
				cur.user = val
			case "protocol name":
				switch strings.ToUpper(val) {
				case "TELNET":
					cur.protocol = ProtocolTelnet
				case "SERIAL":
					cur.protocol = ProtocolSerial
				default:
					cur.protocol = ProtocolSSH
				}
			case "identity filename v2", "identity filename":
				if val != "" {
					cur.keyPath = val
				}
			case "firewall name":
				if val != "" && !strings.EqualFold(val, "none") {
					cur.firewallName = val
				}
			case "folder", "subrep":
				cur.folderPath = normalizeFolderPath(val)
			case "session name":
				cur.name = val
			}
		case 'D':
			num, err := strconv.ParseInt(val, 16, 32)
			if err != nil {
				if dec, derr := strconv.Atoi(val); derr == nil {
					num = int64(dec)
					err = nil
				}
			}
			if err != nil {
				continue
			}
			switch strings.ToLower(key) {
			case "[ssh2] port", "[ssh1] port", "port":
				if num > 0 && num <= 65535 {
					cur.port = int(num)
				}
			case "forward agent":
				cur.fwdAgent = num != 0
			case "forward x11":
				cur.enableX11 = num != 0
			}
		case 'Z':
			cnt, err := strconv.ParseInt(val, 16, 32)
			if err != nil || cnt <= 0 {
				continue
			}
			isDesc := strings.EqualFold(key, "description")
			for c := int64(0); c < cnt && idx+1 < len(rawLines); c++ {
				idx++
				if isDesc {
					if dl := strings.TrimSpace(strings.TrimSuffix(rawLines[idx], "\r")); dl != "" {
						cur.descLines = append(cur.descLines, dl)
					}
				}
			}
		}
	}
	flush(0, "")

	for i, s := range sessions {
		name := s.name
		if name == "" && len(sessions) == 1 && defaultName != "" {
			name = defaultName
		}
		if name == "" {
			name = s.host
		}
		prof := HostProfile{
			Name:                  name,
			Protocol:              s.protocol,
			Host:                  s.host,
			Port:                  s.port,
			User:                  s.user,
			KeyPath:               s.keyPath,
			ForwardAgent:          s.fwdAgent,
			EnableX11:             s.enableX11,
			Notes:                 strings.Join(s.descLines, "\n"),
			FollowSFTP:            s.protocol == ProtocolSSH,
			InheritFolderDefaults: true,
			Tags:                  []string{"securecrt"},
		}
		if prof.Port <= 0 || prof.Port > 65535 {
			prof.Port = prof.EffectivePort()
		}
		prof.AuthType = inferAuthType(prof)
		prev.Items = append(prev.Items, ParsedHostItem{
			LineNo:       maxInt(s.lineNo, i+1),
			FolderPath:   s.folderPath,
			JumpHostName: s.firewallName,
			Profile:      prof,
		})
	}
	return prev
}

func parseWindTermToPreview(content, source string) (ImportPreview, error) {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatWindTerm}
	cleaned := stripJSONLineComments(content)
	var root any
	if err := json.Unmarshal([]byte(cleaned), &root); err != nil {
		return prev, fmt.Errorf("WindTerm JSON 语法错误: %w", err)
	}

	var entries []map[string]any
	switch v := root.(type) {
	case []any:
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				entries = append(entries, m)
			}
		}
	case map[string]any:
		if arr, ok := v["sessions"].([]any); ok {
			for _, item := range arr {
				if m, ok := item.(map[string]any); ok {
					entries = append(entries, m)
				}
			}
		} else {
			entries = append(entries, v)
		}
	}

	labelByUUID := make(map[string]string, len(entries))
	for _, m := range entries {
		uid := firstNonEmptyStr(anyToStr(m["session.uuid"]), anyToStr(m["uuid"]))
		label := firstNonEmptyStr(anyToStr(m["session.label"]), anyToStr(m["label"]), anyToStr(m["name"]))
		if uid != "" && label != "" {
			labelByUUID[uid] = label
		}
	}

	for idx, m := range entries {
		protoRaw := strings.ToLower(firstNonEmptyStr(anyToStr(m["session.protocol"]), anyToStr(m["protocol"])))
		var proto HostProtocol
		switch protoRaw {
		case "", "ssh":
			proto = ProtocolSSH
		case "telnet":
			proto = ProtocolTelnet
		case "serial":
			proto = ProtocolSerial
		case "rdp":
			proto = ProtocolRDP
		default:
			continue
		}

		targetRaw := firstNonEmptyStr(anyToStr(m["session.target"]), anyToStr(m["target"]), anyToStr(m["host"]))
		if targetRaw == "" {
			continue
		}
		uTarget, host, targetPort := splitEndpointToken(targetRaw)
		if host == "" {
			host = targetRaw
		}
		port := anyToInt(m["session.port"])
		if port <= 0 {
			port = anyToInt(m["port"])
		}
		if port <= 0 && targetPort > 0 {
			port = targetPort
		}
		user := firstNonEmptyStr(anyToStr(m["ssh.user"]), anyToStr(m["session.user"]), anyToStr(m["user"]), uTarget)
		keyPath := firstNonEmptyStr(anyToStr(m["ssh.privateKey"]), anyToStr(m["session.privateKey"]), anyToStr(m["privateKey"]))
		name := firstNonEmptyStr(anyToStr(m["session.label"]), anyToStr(m["label"]), anyToStr(m["name"]), host)
		groupRaw := firstNonEmptyStr(anyToStr(m["session.group"]), anyToStr(m["group"]))
		folderPath := normalizeFolderPath(strings.ReplaceAll(groupRaw, ">", "/"))

		jumpRaw := firstNonEmptyStr(anyToStr(m["ssh.jumpServer"]), anyToStr(m["session.jumpServer"]))
		jumpName := jumpRaw
		if mapped, ok := labelByUUID[jumpRaw]; ok {
			jumpName = mapped
		}

		var protoCfg ProtocolConfig
		if proto == ProtocolSerial {
			baud := anyToInt(m["serial.baudRate"])
			if baud <= 0 {
				baud = 115200
			}
			protoCfg.Serial = &SerialConfig{PortName: host, BaudRate: baud, DataBits: 8, StopBits: 1, Parity: "none"}
		}

		prof := HostProfile{
			Name:                  name,
			Protocol:              proto,
			Host:                  host,
			Port:                  port,
			User:                  user,
			Password:              firstNonEmptyStr(anyToStr(m["ssh.password"]), anyToStr(m["password"])),
			KeyPath:               keyPath,
			ForwardAgent:          anyToBool(m["ssh.forwardAgent"]) || anyToBool(m["session.forwardAgent"]),
			EnableX11:             anyToBool(m["ssh.x11Forwarding"]) || anyToBool(m["ssh.forwardX11"]),
			StartupCmd:            firstNonEmptyStr(anyToStr(m["ssh.command"]), anyToStr(m["session.command"])),
			Notes:                 firstNonEmptyStr(anyToStr(m["session.description"]), anyToStr(m["description"])),
			ProtocolCfg:           protoCfg,
			FollowSFTP:            proto == ProtocolSSH,
			InheritFolderDefaults: true,
			Tags:                  []string{"windterm"},
		}
		if prof.Port <= 0 || prof.Port > 65535 {
			prof.Port = prof.EffectivePort()
		}
		prof.AuthType = inferAuthType(prof)
		prev.Items = append(prev.Items, ParsedHostItem{
			LineNo:       idx + 1,
			FolderPath:   folderPath,
			JumpHostName: jumpName,
			Profile:      prof,
		})
	}
	if len(prev.Items) == 0 {
		return prev, fmt.Errorf("未在 WindTerm 会话文件中找到可导入的远程主机")
	}
	return prev, nil
}

func stripUTF16Nul(s string) string {
	if !strings.ContainsRune(s, '\x00') {
		return s
	}
	s = strings.TrimPrefix(s, "\xff\xfe")
	s = strings.TrimPrefix(s, "\xfe\xff")
	return strings.ReplaceAll(s, "\x00", "")
}

func unescapeRegString(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			next := s[i+1]
			if next == '\\' || next == '"' {
				sb.WriteByte(next)
				i++
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

func deriveDefaultSessionName(source string) string {
	s := strings.TrimSpace(source)
	if s == "" || s == "paste" {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(s))
	switch ext {
	case ".xsh", ".ini":
		base := filepath.Base(s)
		return strings.TrimSuffix(base, filepath.Ext(base))
	default:
		return ""
	}
}

func stripJSONLineComments(s string) string {
	var out []string
	for _, raw := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if strings.HasPrefix(trimmed, "//") {
			continue
		}
		out = append(out, raw)
	}
	return strings.Join(out, "\n")
}

func anyToBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int:
		return x != 0
	case float64:
		return x != 0
	case string:
		low := strings.ToLower(strings.TrimSpace(x))
		return low == "true" || low == "1" || low == "yes"
	default:
		return false
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func parseAnsibleToPreview(content, source string) ImportPreview {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatAnsible}
	groupVars := map[string]map[string]string{}
	curGroup := ""
	inVars := false
	inChildren := false

	type rawEntry struct {
		lineNo int
		group  string
		alias  string
		kv     map[string]string
		raw    string
	}
	var entries []rawEntry

	for idx, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sec := strings.TrimSpace(line[1 : len(line)-1])
			inVars = false
			inChildren = false
			if base, ok := strings.CutSuffix(sec, ":vars"); ok {
				curGroup = strings.TrimSpace(base)
				inVars = true
				if groupVars[curGroup] == nil {
					groupVars[curGroup] = map[string]string{}
				}
			} else if strings.HasSuffix(sec, ":children") {
				inChildren = true
				curGroup = ""
			} else {
				curGroup = sec
			}
			continue
		}
		if inChildren {
			continue
		}
		if inVars {
			if k, v, ok := strings.Cut(line, "="); ok {
				groupVars[curGroup][strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
			}
			continue
		}
		toks := splitShellTokens(line)
		if len(toks) == 0 {
			continue
		}
		kv := map[string]string{}
		for _, tok := range toks[1:] {
			if k, v, ok := strings.Cut(tok, "="); ok {
				kv[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
		entries = append(entries, rawEntry{
			lineNo: idx + 1,
			group:  curGroup,
			alias:  toks[0],
			kv:     kv,
			raw:    line,
		})
	}

	lookupVar := func(e rawEntry, keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(e.kv[k]); v != "" {
				return v
			}
		}
		if gv := groupVars[e.group]; gv != nil {
			for _, k := range keys {
				if v := strings.TrimSpace(gv[k]); v != "" {
					return v
				}
			}
		}
		if av := groupVars["all"]; av != nil {
			for _, k := range keys {
				if v := strings.TrimSpace(av[k]); v != "" {
					return v
				}
			}
		}
		return ""
	}

	for _, e := range entries {
		host := lookupVar(e, "ansible_host", "ansible_ssh_host")
		port := 22
		name := e.alias
		if host == "" {
			h, p := splitHostPortDefault(e.alias, 22)
			host, port = h, p
		}
		if ps := lookupVar(e, "ansible_port", "ansible_ssh_port"); ps != "" {
			if p, err := strconv.Atoi(ps); err == nil && p > 0 && p <= 65535 {
				port = p
			}
		}
		user := lookupVar(e, "ansible_user", "ansible_ssh_user")
		pass := lookupVar(e, "ansible_password", "ansible_ssh_pass")
		keyPath := lookupVar(e, "ansible_ssh_private_key_file")
		prof := HostProfile{
			Name:       name,
			Host:       host,
			Port:       port,
			User:       user,
			Password:   pass,
			KeyPath:    keyPath,
			FollowSFTP: true,
			Tags:       []string{"ansible"},
		}
		prof.AuthType = inferAuthType(prof)
		prev.Items = append(prev.Items, ParsedHostItem{
			LineNo:     e.lineNo,
			FolderPath: normalizeFolderPath(e.group),
			Profile:    prof,
			RawLine:    e.raw,
		})
	}
	return prev
}

func parseCSVToPreview(content, source string) ImportPreview {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatCSV}
	var nonComment []string
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		nonComment = append(nonComment, line)
	}
	if len(nonComment) == 0 {
		return prev
	}
	delim := detectCSVDelimiter(nonComment[0])
	if delim == 0 {
		delim = ','
	}
	r := csv.NewReader(strings.NewReader(strings.Join(nonComment, "\n")))
	r.Comma = delim
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil || len(rows) < 2 {
		if err != nil {
			prev.Warnings = append(prev.Warnings, fmt.Sprintf("CSV 解析告警: %v", err))
		}
		return prev
	}

	colMap := map[string]int{}
	for idx, h := range rows[0] {
		if field := mapCSVHeaderColumn(h); field != "" {
			if _, exists := colMap[field]; !exists {
				colMap[field] = idx
			}
		}
	}
	getCol := func(row []string, field string) string {
		idx, ok := colMap[field]
		if !ok || idx >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[idx])
	}

	for rowIdx, row := range rows[1:] {
		hostRaw := getCol(row, "host")
		if hostRaw == "" {
			continue
		}
		host, port := splitHostPortDefault(hostRaw, 22)
		if ps := getCol(row, "port"); ps != "" {
			if p, perr := strconv.Atoi(ps); perr == nil && p > 0 && p <= 65535 {
				port = p
			}
		}
		user := getCol(row, "user")
		if at := strings.LastIndex(host, "@"); at > 0 && user == "" {
			user = host[:at]
			host = host[at+1:]
		}
		name := firstNonEmptyStr(getCol(row, "name"), host)
		pass := getCol(row, "password")
		keyPath := getCol(row, "key_path")
		passphrase := getCol(row, "passphrase")
		authRaw := strings.ToLower(getCol(row, "auth_type"))
		var tags []string
		if rawTags := getCol(row, "tags"); rawTags != "" {
			for _, t := range strings.FieldsFunc(rawTags, func(r rune) bool { return r == '|' || r == ',' || r == ';' }) {
				if ts := strings.TrimSpace(t); ts != "" {
					tags = append(tags, ts)
				}
			}
		}
		proxyPort, _ := strconv.Atoi(getCol(row, "proxy_port"))
		prof := HostProfile{
			Name:       name,
			Host:       host,
			Port:       port,
			User:       user,
			Password:   pass,
			KeyPath:    keyPath,
			Passphrase: passphrase,
			ProxyType:  parseProxyTypeStr(getCol(row, "proxy_type")),
			ProxyHost:  getCol(row, "proxy_host"),
			ProxyPort:  proxyPort,
			StartupCmd: getCol(row, "startup_cmd"),
			Tags:       tags,
			Notes:      getCol(row, "notes"),
			FollowSFTP: true,
		}
		prof.AuthType = parseAuthTypeStr(authRaw, prof)
		prev.Items = append(prev.Items, ParsedHostItem{
			LineNo:       rowIdx + 2,
			FolderPath:   normalizeFolderPath(getCol(row, "folder")),
			JumpHostName: getCol(row, "jump_host"),
			Profile:      prof,
		})
	}
	return prev
}

func parseGenericJSONToPreview(content, source string) (ImportPreview, error) {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatGenericJSON}
	var root any
	if err := json.Unmarshal([]byte(content), &root); err != nil {
		return prev, fmt.Errorf("JSON 语法错误: %w", err)
	}
	extractGenericRecords(&prev, root)
	if len(prev.Items) == 0 {
		return prev, fmt.Errorf("未在 JSON 中找到可识别的 SSH 主机字段（host/hostname/ip）")
	}
	return prev, nil
}

func parseGenericYAMLToPreview(content, source string) (ImportPreview, error) {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatGenericYAML}
	var root any
	if err := yaml.Unmarshal([]byte(content), &root); err != nil {
		return prev, fmt.Errorf("YAML 语法错误: %w", err)
	}
	extractGenericRecords(&prev, root)
	if len(prev.Items) == 0 {
		return prev, fmt.Errorf("未在 YAML 中找到可识别的 SSH 主机字段")
	}
	return prev, nil
}

func extractGenericRecords(prev *ImportPreview, root any) {
	groupTitleByID := map[string]string{}
	var records []map[string]any

	switch v := root.(type) {
	case []any:
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				records = append(records, m)
			}
		}
	case map[string]any:
		// 兼容 Electerm bookmarkGroups 分组映射
		if bgs, ok := v["bookmarkGroups"].([]any); ok {
			for _, g := range bgs {
				if gm, ok := g.(map[string]any); ok {
					gid := anyToStr(gm["id"])
					title := anyToStr(gm["title"])
					if gid != "" && title != "" {
						groupTitleByID[gid] = title
					}
					if bIds, ok := gm["bookmarkIds"].([]any); ok {
						for _, bid := range bIds {
							if s := anyToStr(bid); s != "" && title != "" {
								groupTitleByID["bm:"+s] = title
							}
						}
					}
				}
			}
		}
		for _, key := range []string{"hosts", "bookmarks", "profiles", "sessions", "connections", "servers", "items"} {
			if arr, ok := v[key].([]any); ok {
				for _, item := range arr {
					if m, ok := item.(map[string]any); ok {
						records = append(records, m)
					}
				}
			}
		}
		if len(records) == 0 && (anyToStr(v["host"]) != "" || anyToStr(v["hostname"]) != "" || anyToStr(v["ip"]) != "") {
			records = append(records, v)
		}
	}

	for idx, rec := range records {
		// Tabby profile 的连接字段嵌套在 options 下
		target := rec
		if opt, ok := rec["options"].(map[string]any); ok {
			if typ := strings.ToLower(anyToStr(rec["type"])); typ != "" && typ != "ssh" {
				continue
			}
			target = opt
		}
		host := firstNonEmptyStr(anyToStr(target["host"]), anyToStr(target["hostname"]), anyToStr(target["ip"]), anyToStr(target["address"]))
		if host == "" {
			continue
		}
		port := 22
		if p := anyToInt(target["port"]); p > 0 && p <= 65535 {
			port = p
		}
		user := firstNonEmptyStr(anyToStr(target["user"]), anyToStr(target["username"]), anyToStr(target["login"]))
		pass := firstNonEmptyStr(anyToStr(target["password"]), anyToStr(target["pass"]))
		keyPath := firstNonEmptyStr(anyToStr(target["keyPath"]), anyToStr(target["key_path"]), anyToStr(target["privateKeyPath"]), anyToStr(target["identityFile"]))
		if keyPath == "" {
			if arr, ok := target["privateKeys"].([]any); ok && len(arr) > 0 {
				keyPath = anyToStr(arr[0])
			}
		}
		name := firstNonEmptyStr(anyToStr(rec["name"]), anyToStr(rec["title"]), anyToStr(rec["alias"]), host)
		folder := firstNonEmptyStr(anyToStr(rec["folder"]), anyToStr(rec["folderPath"]), anyToStr(rec["group"]))
		if folder == "" {
			if bmID := anyToStr(rec["id"]); bmID != "" {
				folder = groupTitleByID["bm:"+bmID]
			}
		}
		if resolved, ok := groupTitleByID[folder]; ok {
			folder = resolved
		}
		prof := HostProfile{
			Name:       name,
			Host:       host,
			Port:       port,
			User:       user,
			Password:   pass,
			KeyPath:    keyPath,
			Passphrase: firstNonEmptyStr(anyToStr(target["passphrase"]), anyToStr(rec["passphrase"])),
			Notes:      firstNonEmptyStr(anyToStr(rec["notes"]), anyToStr(rec["description"]), anyToStr(rec["note"])),
			FollowSFTP: true,
		}
		prof.AuthType = inferAuthType(prof)
		prev.Items = append(prev.Items, ParsedHostItem{
			LineNo:       idx + 1,
			FolderPath:   normalizeFolderPath(folder),
			JumpHostName: firstNonEmptyStr(anyToStr(rec["jumpHostName"]), anyToStr(rec["jumpHost"]), anyToStr(target["jumpHost"])),
			Profile:      prof,
		})
	}
}

// parseUniversalLinesToPreview 逐行解析一行一台的混合文本（SSH URI / ssh 命令 / 分隔符或空格简写）
func parseUniversalLinesToPreview(content, source string) ImportPreview {
	prev := ImportPreview{Source: source, DetectedFormat: ImportFormatLines}
	activeFolder := ""

	for idx, raw := range strings.Split(content, "\n") {
		lineNo := idx + 1
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "#") {
			cBody := strings.TrimSpace(strings.TrimPrefix(line, "#"))
			if after, ok := cutPrefixFold(cBody, "Folder:"); ok {
				activeFolder = normalizeFolderPath(after)
			} else if after, ok := cutPrefixFold(cBody, "Group:"); ok {
				activeFolder = normalizeFolderPath(after)
			}
			continue
		}
		// 支持 [分组名] 作为段落分组标题
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") && !strings.Contains(line, " ") {
			activeFolder = normalizeFolderPath(line[1 : len(line)-1])
			continue
		}

		item, ok := parseSingleUniversalLine(line, lineNo, activeFolder)
		if !ok {
			prev.Warnings = append(prev.Warnings, fmt.Sprintf("第 %d 行无法识别: %s", lineNo, truncatePreviewLine(line, 64)))
			continue
		}
		prev.Items = append(prev.Items, item)
	}
	return prev
}

func parseSingleUniversalLine(line string, lineNo int, defaultFolder string) (ParsedHostItem, bool) {
	// 1. ssh:// URI（一行一条标准推荐格式）
	if strings.HasPrefix(strings.ToLower(line), "ssh://") {
		return parseSSHURILine(line, lineNo, defaultFolder)
	}

	// 2. OpenSSH 命令行（ssh root@host -p 2222 -i ~/.ssh/id_ed25519 -J bastion）
	if strings.HasPrefix(strings.ToLower(line), "ssh ") || strings.HasPrefix(strings.ToLower(line), "ssh\t") {
		return parseSSHCommandLine(line, lineNo, defaultFolder)
	}

	// 3. 混合分隔符 / 空格简写行
	return parseShorthandLine(line, lineNo, defaultFolder)
}

func parseSSHURILine(line string, lineNo int, defaultFolder string) (ParsedHostItem, bool) {
	u, err := url.Parse(strings.TrimSpace(line))
	if err != nil || u.Hostname() == "" {
		return ParsedHostItem{}, false
	}
	port := 22
	if ps := u.Port(); ps != "" {
		if p, perr := strconv.Atoi(ps); perr == nil && p > 0 && p <= 65535 {
			port = p
		}
	}
	user := ""
	pass := ""
	if u.User != nil {
		user = u.User.Username()
		if p, ok := u.User.Password(); ok {
			pass = p
		}
	}
	q := u.Query()
	folder := normalizeFolderPath(firstNonEmptyStr(q.Get("folder"), q.Get("group"), defaultFolder))
	keyPath := firstNonEmptyStr(q.Get("key"), q.Get("identity"))
	passphrase := q.Get("passphrase")
	jump := firstNonEmptyStr(q.Get("jump"), q.Get("jump_host"))
	note := firstNonEmptyStr(q.Get("note"), q.Get("notes"))
	startup := firstNonEmptyStr(q.Get("cmd"), q.Get("startup"))
	var tags []string
	if rawTags := q.Get("tags"); rawTags != "" {
		for _, t := range strings.Split(rawTags, ",") {
			if ts := strings.TrimSpace(t); ts != "" {
				tags = append(tags, ts)
			}
		}
	}
	name := strings.TrimSpace(u.Fragment)
	if name == "" {
		name = firstNonEmptyStr(q.Get("name"), u.Hostname())
	}
	prof := HostProfile{
		Name:       name,
		Host:       u.Hostname(),
		Port:       port,
		User:       user,
		Password:   pass,
		KeyPath:    keyPath,
		Passphrase: passphrase,
		StartupCmd: startup,
		Tags:       tags,
		Notes:      note,
		FollowSFTP: true,
	}
	prof.AuthType = inferAuthType(prof)
	return ParsedHostItem{
		LineNo:       lineNo,
		FolderPath:   folder,
		JumpHostName: jump,
		Profile:      prof,
		RawLine:      line,
	}, true
}

func parseSSHCommandLine(line string, lineNo int, defaultFolder string) (ParsedHostItem, bool) {
	// 支持尾部 `# 显示名` 注释
	customName := ""
	body := line
	if idx := strings.Index(body, " #"); idx > 0 {
		customName = strings.TrimSpace(body[idx+2:])
		body = strings.TrimSpace(body[:idx])
	}
	toks := splitShellTokens(body)
	if len(toks) < 2 {
		return ParsedHostItem{}, false
	}
	var (
		host     string
		port     = 22
		user     string
		keyPath  string
		jumpHost string
	)
	for i := 1; i < len(toks); i++ {
		t := toks[i]
		switch t {
		case "-p":
			if i+1 < len(toks) {
				i++
				if p, err := strconv.Atoi(toks[i]); err == nil && p > 0 && p <= 65535 {
					port = p
				}
			}
		case "-l":
			if i+1 < len(toks) {
				i++
				user = toks[i]
			}
		case "-i":
			if i+1 < len(toks) {
				i++
				keyPath = toks[i]
			}
		case "-J":
			if i+1 < len(toks) {
				i++
				jumpHost = strings.Split(toks[i], ",")[0]
				if at := strings.LastIndex(jumpHost, "@"); at >= 0 {
					jumpHost = jumpHost[at+1:]
				}
			}
		case "-o":
			if i+1 < len(toks) {
				i++
				if k, v, ok := strings.Cut(toks[i], "="); ok {
					switch strings.ToLower(strings.TrimSpace(k)) {
					case "port":
						if p, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && p > 0 && p <= 65535 {
							port = p
						}
					case "user":
						user = strings.TrimSpace(v)
					case "identityfile":
						keyPath = strings.TrimSpace(v)
					case "proxyjump":
						jumpHost = strings.TrimSpace(v)
					}
				}
			}
		default:
			if strings.HasPrefix(t, "-") {
				// 跳过带参短选项 -F/-c/-b/-D/-L/-R
				if len(t) == 2 && strings.ContainsRune("FcbDLRw", rune(t[1])) && i+1 < len(toks) {
					i++
				}
				continue
			}
			if host == "" {
				u, h, p := splitEndpointToken(t)
				if u != "" && user == "" {
					user = u
				}
				host = h
				if p > 0 {
					port = p
				}
			}
		}
	}
	if !looksLikeHostTarget(host) {
		return ParsedHostItem{}, false
	}
	prof := HostProfile{
		Name:       firstNonEmptyStr(customName, host),
		Host:       host,
		Port:       port,
		User:       user,
		KeyPath:    keyPath,
		FollowSFTP: true,
	}
	prof.AuthType = inferAuthType(prof)
	return ParsedHostItem{
		LineNo:       lineNo,
		FolderPath:   defaultFolder,
		JumpHostName: jumpHost,
		Profile:      prof,
		RawLine:      line,
	}, true
}

func parseShorthandLine(line string, lineNo int, defaultFolder string) (ParsedHostItem, bool) {
	// 优先按显式结构分隔符（| / \t / ,）切分，否则按空白切分
	var toks []string
	switch {
	case strings.Contains(line, "|"):
		for _, p := range strings.Split(line, "|") {
			toks = append(toks, strings.TrimSpace(p))
		}
	case strings.Contains(line, "\t"):
		for _, p := range strings.Split(line, "\t") {
			toks = append(toks, strings.TrimSpace(p))
		}
	case strings.Contains(line, ","):
		r := csv.NewReader(strings.NewReader(line))
		r.LazyQuotes = true
		if row, err := r.Read(); err == nil {
			for _, p := range row {
				toks = append(toks, strings.TrimSpace(p))
			}
		}
	default:
		toks = splitShellTokens(line)
	}

	if len(toks) == 0 {
		return ParsedHostItem{}, false
	}

	var (
		name, host, user, pass, keyPath, folder, notes string
		port                                           = 22
	)
	folder = defaultFolder

	assignSecret := func(tok string) {
		if tok == "" {
			return
		}
		if looksLikeKeyPath(tok) {
			keyPath = tok
		} else {
			pass = tok
		}
	}

	switch len(toks) {
	case 1:
		u, h, p := splitEndpointToken(toks[0])
		if !looksLikeHostTarget(h) {
			return ParsedHostItem{}, false
		}
		user, host, name = u, h, h
		if p > 0 {
			port = p
		}

	case 2:
		u0, h0, p0 := splitEndpointToken(toks[0])
		u1, h1, p1 := splitEndpointToken(toks[1])
		if strings.Contains(toks[1], "@") || (!looksLikeHostTarget(h0) && looksLikeHostTarget(h1)) {
			// 格式: name user@host[:port] 或 name host[:port]
			name = toks[0]
			user, host = u1, h1
			if p1 > 0 {
				port = p1
			}
		} else if looksLikeHostTarget(h0) {
			// 格式: user@host[:port] password_or_key
			user, host, name = u0, h0, h0
			if p0 > 0 {
				port = p0
			}
			assignSecret(toks[1])
		} else {
			return ParsedHostItem{}, false
		}

	default:
		// 3 列及以上：按常见顺序启发式匹配
		// 情况 A: host port user [pass/key] [folder] [notes]
		if looksLikeHostTarget(toks[0]) && isValidPortToken(toks[1]) {
			host = toks[0]
			name = host
			port, _ = strconv.Atoi(toks[1])
			user = toks[2]
			if len(toks) >= 4 {
				assignSecret(toks[3])
			}
			if len(toks) >= 5 && toks[4] != "" {
				folder = normalizeFolderPath(toks[4])
			}
			if len(toks) >= 6 {
				notes = strings.Join(toks[5:], " ")
			}
		} else if looksLikeHostTarget(toks[1]) && isValidPortToken(toks[2]) {
			// 情况 B: name host port [user] [pass/key] [folder] [notes]
			name = toks[0]
			host = toks[1]
			port, _ = strconv.Atoi(toks[2])
			if len(toks) >= 4 {
				user = toks[3]
			}
			if len(toks) >= 5 {
				assignSecret(toks[4])
			}
			if len(toks) >= 6 && toks[5] != "" {
				folder = normalizeFolderPath(toks[5])
			}
			if len(toks) >= 7 {
				notes = strings.Join(toks[6:], " ")
			}
		} else if u1, h1, p1 := splitEndpointToken(toks[1]); strings.Contains(toks[1], "@") && looksLikeHostTarget(h1) {
			// 情况 C: name user@host[:port] [pass/key] [folder] [notes]
			name, user, host = toks[0], u1, h1
			if p1 > 0 {
				port = p1
			}
			if len(toks) >= 3 {
				assignSecret(toks[2])
			}
			if len(toks) >= 4 && toks[3] != "" {
				folder = normalizeFolderPath(toks[3])
			}
			if len(toks) >= 5 {
				notes = strings.Join(toks[4:], " ")
			}
		} else if u0, h0, p0 := splitEndpointToken(toks[0]); looksLikeHostTarget(h0) {
			// 情况 D: user@host[:port] user_or_pass [pass] [folder]
			user, host, name = u0, h0, h0
			if p0 > 0 {
				port = p0
			}
			if user == "" {
				user = toks[1]
				if len(toks) >= 3 {
					assignSecret(toks[2])
				}
				if len(toks) >= 4 && toks[3] != "" {
					folder = normalizeFolderPath(toks[3])
				}
			} else {
				assignSecret(toks[1])
				if len(toks) >= 3 && toks[2] != "" {
					name = toks[2]
				}
				if len(toks) >= 4 && toks[3] != "" {
					folder = normalizeFolderPath(toks[3])
				}
			}
		} else {
			return ParsedHostItem{}, false
		}
	}

	if !looksLikeHostTarget(host) {
		return ParsedHostItem{}, false
	}
	prof := HostProfile{
		Name:       firstNonEmptyStr(name, host),
		Host:       host,
		Port:       port,
		User:       user,
		Password:   pass,
		KeyPath:    keyPath,
		Notes:      notes,
		FollowSFTP: true,
	}
	prof.AuthType = inferAuthType(prof)
	return ParsedHostItem{
		LineNo:     lineNo,
		FolderPath: folder,
		Profile:    prof,
		RawLine:    line,
	}, true
}

// --- 辅助工具 ---

func buildPreviewHostIDMap(items []ParsedHostItem, byName map[string]HostProfile, byEndpoint map[string]HostProfile) map[string]string {
	out := make(map[string]string)
	for _, it := range items {
		sid := strings.TrimSpace(it.SourceID)
		if sid == "" {
			continue
		}
		proto := it.Profile.EffectiveProtocol()
		if proto == ProtocolDocker || proto == ProtocolK8s {
			continue
		}
		hasFolder := strings.TrimSpace(sanitizeDBText(it.Profile.FolderID)) != "" || normalizeFolderPath(it.FolderPath) != ""
		nameKey := strings.ToLower(strings.TrimSpace(sanitizeDBText(it.Profile.Name)))
		if nameKey == "" {
			nameKey = strings.ToLower(strings.TrimSpace(sanitizeDBText(it.Profile.Host)))
		}
		if h, ok := byName[nameKey]; ok && h.ID != "" {
			out[sid] = h.ID
			continue
		}
		if h, ok := byEndpoint[hostEndpointDedupKeyWithFolder(it.Profile, hasFolder)]; ok && h.ID != "" {
			out[sid] = h.ID
		}
	}
	return out
}

func resolveExecSSHHostIDForDedup(
	prof HostProfile,
	item ParsedHostItem,
	oldHostIDMap map[string]string,
	previewSourceMap map[string]string,
	byName map[string]HostProfile,
	existingInDB map[string]bool,
) string {
	if prof.ProtocolCfg.Exec == nil {
		return ""
	}
	oldExecID := strings.TrimSpace(sanitizeDBText(prof.ProtocolCfg.Exec.SSHHostID))
	if oldExecID != "" {
		if mapped, ok := oldHostIDMap[oldExecID]; ok && mapped != "" {
			return mapped
		}
		if mapped, ok := previewSourceMap[oldExecID]; ok && mapped != "" {
			return mapped
		}
	}
	if execName := strings.TrimSpace(sanitizeDBText(item.ExecSSHHostName)); execName != "" {
		if target, ok := byName[strings.ToLower(execName)]; ok && target.ID != "" {
			return target.ID
		}
	}
	if oldExecID != "" && existingInDB[oldExecID] {
		return oldExecID
	}
	return oldExecID
}

func annotateDuplicatesAndFolders(prev *ImportPreview, existing []HostProfile) {
	byName := make(map[string]HostProfile, len(existing))
	byEndpoint := make(map[string]HostProfile, len(existing))
	existingInDB := make(map[string]bool, len(existing))
	for _, h := range existing {
		existingInDB[h.ID] = true
		if ln := strings.ToLower(strings.TrimSpace(sanitizeDBText(h.Name))); ln != "" {
			byName[ln] = h
		}
		byEndpoint[hostEndpointDedupKey(h)] = h
	}
	previewSourceMap := buildPreviewHostIDMap(prev.Items, byName, byEndpoint)
	folderSet := map[string]bool{}
	for _, fp := range prev.Folders {
		if n := normalizeFolderPath(fp); n != "" {
			folderSet[n] = true
		}
	}
	dupCount := 0
	for i := range prev.Items {
		it := &prev.Items[i]
		it.FolderPath = normalizeFolderPath(it.FolderPath)
		if it.FolderPath != "" {
			folderSet[it.FolderPath] = true
		}
		hasFolder := strings.TrimSpace(sanitizeDBText(it.Profile.FolderID)) != "" || it.FolderPath != ""
		nameKey := strings.ToLower(strings.TrimSpace(sanitizeDBText(it.Profile.Name)))
		if nameKey == "" {
			nameKey = strings.ToLower(strings.TrimSpace(sanitizeDBText(it.Profile.Host)))
		}
		epProf := it.Profile
		if (epProf.EffectiveProtocol() == ProtocolDocker || epProf.EffectiveProtocol() == ProtocolK8s) && epProf.ProtocolCfg.Exec != nil {
			if resolved := resolveExecSSHHostIDForDedup(epProf, *it, nil, previewSourceMap, byName, existingInDB); resolved != "" {
				ec := *epProf.ProtocolCfg.Exec
				ec.SSHHostID = resolved
				epProf.ProtocolCfg.Exec = &ec
			}
		}
		if h, ok := byName[nameKey]; ok {
			it.Duplicate = true
			it.DuplicateHostID = h.ID
			it.DuplicateReason = "同名主机已存在"
			dupCount++
		} else if h, ok := byEndpoint[hostEndpointDedupKeyWithFolder(epProf, hasFolder)]; ok {
			it.Duplicate = true
			it.DuplicateHostID = h.ID
			it.DuplicateReason = "相同连接地址已存在"
			dupCount++
		}
	}
	prev.DuplicateCount = dupCount
	folders := make([]string, 0, len(folderSet))
	for fp := range folderSet {
		folders = append(folders, fp)
	}
	sort.Strings(folders)
	prev.Folders = folders
}

func hostEndpointDedupKey(h HostProfile) string {
	return hostEndpointDedupKeyWithFolder(h, strings.TrimSpace(sanitizeDBText(h.FolderID)) != "")
}

func hostEndpointDedupKeyWithFolder(h HostProfile, hasFolder bool) string {
	proto := h.EffectiveProtocol()
	host := strings.TrimSpace(sanitizeDBText(h.Host))
	user := strings.TrimSpace(sanitizeDBText(h.User))
	switch proto {
	case ProtocolSSH:
		if user == "" && !(h.InheritFolderDefaults && hasFolder) {
			user = "root"
		}
		return strings.ToLower(string(proto) + "|" + user + "@" + host + ":" + strconv.Itoa(h.EffectivePort()))
	case ProtocolRDP:
		domain := ""
		if h.ProtocolCfg.RDP != nil {
			domain = strings.TrimSpace(sanitizeDBText(h.ProtocolCfg.RDP.Domain))
		}
		identity := user
		if domain != "" {
			identity = domain + `\` + user
		}
		return strings.ToLower(string(proto) + "|" + identity + "@" + host + ":" + strconv.Itoa(h.EffectivePort()))
	case ProtocolSerial:
		portName := host
		baud := 0
		if h.ProtocolCfg.Serial != nil {
			if p := strings.TrimSpace(sanitizeDBText(h.ProtocolCfg.Serial.PortName)); p != "" {
				portName = p
			}
			baud = h.ProtocolCfg.Serial.BaudRate
		}
		if baud <= 0 {
			baud = 115200
		}
		return strings.ToLower(string(proto) + "|" + portName + "@" + strconv.Itoa(baud))
	case ProtocolDocker:
		sshID, container := "", host
		if h.ProtocolCfg.Exec != nil {
			sshID = strings.TrimSpace(sanitizeDBText(h.ProtocolCfg.Exec.SSHHostID))
			if c := strings.TrimSpace(sanitizeDBText(h.ProtocolCfg.Exec.Container)); c != "" {
				container = c
			}
		}
		return strings.ToLower(string(proto) + "|" + sshID + "/" + container)
	case ProtocolK8s:
		sshID, ns, pod, kubeCtx := "", "", host, ""
		if h.ProtocolCfg.Exec != nil {
			sshID = strings.TrimSpace(sanitizeDBText(h.ProtocolCfg.Exec.SSHHostID))
			ns = strings.TrimSpace(sanitizeDBText(h.ProtocolCfg.Exec.Namespace))
			if p := strings.TrimSpace(sanitizeDBText(h.ProtocolCfg.Exec.Pod)); p != "" {
				pod = p
			}
			kubeCtx = strings.TrimSpace(sanitizeDBText(h.ProtocolCfg.Exec.KubeContext))
		}
		return strings.ToLower(string(proto) + "|" + sshID + "/" + kubeCtx + "/" + ns + "/" + pod)
	default:
		return strings.ToLower(string(proto) + "|" + user + "@" + host + ":" + strconv.Itoa(h.EffectivePort()))
	}
}

func allocateUniqueHostName(base string, used map[string]bool) string {
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s (%d)", base, i)
		if !used[strings.ToLower(cand)] {
			return cand
		}
	}
	return base + "-copy"
}

func normalizeFolderPath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	parts := splitFolderPath(p)
	return strings.Join(parts, "/")
}

func splitFolderPath(p string) []string {
	var out []string
	for _, seg := range strings.Split(strings.ReplaceAll(p, `\`, "/"), "/") {
		seg = strings.TrimSpace(seg)
		if seg != "" && seg != "." && seg != ".." {
			out = append(out, seg)
		}
	}
	return out
}

func detectCSVDelimiter(headerLine string) rune {
	for _, d := range []rune{'\t', ',', ';'} {
		if strings.ContainsRune(headerLine, d) {
			return d
		}
	}
	return 0
}

func mapCSVHeaderColumn(raw string) string {
	k := strings.ToLower(strings.TrimSpace(strings.Trim(raw, `"'`)))
	k = strings.ReplaceAll(k, " ", "_")
	k = strings.ReplaceAll(k, "-", "_")
	switch k {
	case "name", "alias", "title", "label", "display_name", "名称", "别名", "主机名", "显示名称":
		return "name"
	case "host", "hostname", "ip", "address", "addr", "server", "主机", "地址", "主机地址", "ip地址":
		return "host"
	case "port", "ssh_port", "端口", "端口号":
		return "port"
	case "user", "username", "login", "account", "用户", "用户名", "账号":
		return "user"
	case "password", "pass", "pwd", "passwd", "密码", "登录密码":
		return "password"
	case "auth", "auth_type", "authtype", "认证", "认证方式":
		return "auth_type"
	case "key", "key_path", "keypath", "identity", "identity_file", "private_key", "私钥", "私钥路径":
		return "key_path"
	case "passphrase", "key_pass", "key_passphrase", "口令", "私钥口令":
		return "passphrase"
	case "folder", "folder_path", "group", "category", "dir", "分组", "目录", "文件夹":
		return "folder"
	case "jump", "jump_host", "jumphost", "proxy_jump", "bastion", "跳板", "跳板机":
		return "jump_host"
	case "proxy_type", "proxytype", "代理类型":
		return "proxy_type"
	case "proxy_host", "proxyhost", "代理主机":
		return "proxy_host"
	case "proxy_port", "proxyport", "代理端口":
		return "proxy_port"
	case "startup_cmd", "startup", "cmd", "command", "启动命令":
		return "startup_cmd"
	case "tags", "tag", "标签":
		return "tags"
	case "notes", "note", "remark", "comment", "desc", "description", "备注", "说明":
		return "notes"
	default:
		return ""
	}
}

func inferAuthType(p HostProfile) AuthType {
	hasKey := strings.TrimSpace(p.KeyPath) != "" || strings.TrimSpace(p.KeyContent) != ""
	hasPass := p.Password != ""
	switch {
	case hasKey && hasPass:
		return AuthKeyAndPassword
	case hasKey:
		return AuthKey
	case hasPass:
		return AuthPassword
	default:
		return AuthAgent
	}
}

func parseAuthTypeStr(s string, p HostProfile) AuthType {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "password", "pass", "密码":
		return AuthPassword
	case "key", "privatekey", "publickey", "私钥":
		return AuthKey
	case "agent", "ssh-agent":
		return AuthAgent
	case "key_and_password", "key+password":
		return AuthKeyAndPassword
	default:
		return inferAuthType(p)
	}
}

func parseProxyTypeStr(s string) ProxyType {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "socks5", "socks":
		return ProxySOCKS5
	case "http", "https":
		return ProxyHTTP
	case "proxycommand", "command":
		return ProxyCommand
	default:
		return ProxyNone
	}
}

func splitEndpointToken(tok string) (user, host string, port int) {
	s := strings.TrimSpace(tok)
	if at := strings.LastIndex(s, "@"); at > 0 {
		user = strings.TrimSpace(s[:at])
		s = strings.TrimSpace(s[at+1:])
	}
	host, port = splitHostPortDefault(s, 0)
	return user, host, port
}

func splitHostPortDefault(s string, defPort int) (string, int) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", defPort
	}
	if h, pStr, err := net.SplitHostPort(s); err == nil {
		if p, perr := strconv.Atoi(pStr); perr == nil && p > 0 && p <= 65535 {
			return strings.Trim(h, "[]"), p
		}
	}
	return strings.Trim(s, "[]"), defPort
}

func looksLikeHostTarget(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 253 || strings.ContainsAny(s, " \t/\\@") {
		return false
	}
	if net.ParseIP(s) != nil {
		return true
	}
	if strings.EqualFold(s, "localhost") {
		return true
	}
	if !strings.Contains(s, ".") && !strings.Contains(s, "-") {
		return false
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func isValidPortToken(s string) bool {
	p, err := strconv.Atoi(strings.TrimSpace(s))
	return err == nil && p > 0 && p <= 65535
}

func looksLikeKeyPath(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(low, "~/") || strings.HasPrefix(low, `~\`) ||
		strings.HasPrefix(low, "/") || strings.Contains(low, `:\`) ||
		strings.HasSuffix(low, ".pem") || strings.HasSuffix(low, ".key") ||
		strings.HasSuffix(low, ".ppk") || strings.Contains(low, "id_rsa") || strings.Contains(low, "id_ed25519")
}

func splitShellTokens(line string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	inTok := false
	for _, r := range line {
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			inTok = true
			continue
		}
		if r == ' ' || r == '\t' {
			if inTok {
				out = append(out, cur.String())
				cur.Reset()
				inTok = false
			}
			continue
		}
		cur.WriteRune(r)
		inTok = true
	}
	if inTok {
		out = append(out, cur.String())
	}
	return out
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) {
		return "", false
	}
	if strings.EqualFold(s[:len(prefix)], prefix) {
		return strings.TrimSpace(s[len(prefix):]), true
	}
	return "", false
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func anyToStr(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	default:
		return ""
	}
}

func anyToInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	default:
		return 0
	}
}

func truncatePreviewLine(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen-1]) + "…"
}
