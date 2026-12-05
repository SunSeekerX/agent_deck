package sshcore

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"agent_deck/internal/kit/i18n"
)

// DefaultSSHConfigPath 返回当前用户默认的 ~/.ssh/config 路径
func DefaultSSHConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".ssh", "config")
}

// ImportOpenSSHConfig 从标准 OpenSSH config 文件解析并导入主机到 Store
func ImportOpenSSHConfig(store *Store, configPath string) (ImportResult, error) {
	res := ImportResult{Source: configPath}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return res, i18n.NewError("t_err_ssh_import_config_read", "Failed to read SSH config", nil, err)
	}
	return ImportOpenSSHConfigText(store, string(raw), configPath)
}

// ImportOpenSSHConfigText 解析 OpenSSH config 文本并写入 Store（支持按别名去重与 ProxyJump 关联）
func ImportOpenSSHConfigText(store *Store, content, source string) (ImportResult, error) {
	res := ImportResult{Source: source}
	type parsedBlock struct {
		aliases      []string
		hostName     string
		user         string
		port         int
		identityFile string
		proxyJump    string
		proxyCommand string
		keepAlive    int
	}

	var blocks []*parsedBlock
	var cur *parsedBlock
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// 去除行内注释
		if idx := strings.Index(line, " #"); idx > 0 {
			line = strings.TrimSpace(line[:idx])
		}
		key, val, ok := splitSSHConfigKV(line)
		if !ok {
			continue
		}
		lowerKey := strings.ToLower(key)
		if lowerKey == "host" {
			aliases := strings.Fields(val)
			cur = &parsedBlock{aliases: aliases, port: 22}
			blocks = append(blocks, cur)
			continue
		}
		if cur == nil {
			continue
		}
		switch lowerKey {
		case "hostname":
			cur.hostName = strings.Trim(val, `"'`)
		case "user":
			cur.user = strings.Trim(val, `"'`)
		case "port":
			if p, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && p > 0 && p <= 65535 {
				cur.port = p
			}
		case "identityfile":
			if cur.identityFile == "" {
				cur.identityFile = expandTildePath(strings.Trim(val, `"'`))
			}
		case "proxyjump":
			cur.proxyJump = strings.TrimSpace(val)
		case "proxycommand":
			if !strings.EqualFold(strings.TrimSpace(val), "none") {
				cur.proxyCommand = strings.TrimSpace(val)
			}
		case "serveraliveinterval":
			if sec, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && sec >= 0 {
				cur.keepAlive = sec
			}
		}
	}

	existing, err := store.ListHosts()
	if err != nil {
		return res, err
	}
	existingByKey := make(map[string]HostProfile, len(existing))
	byAlias := make(map[string]string, len(existing))
	for _, h := range existing {
		existingByKey[strings.ToLower(h.Name+"|"+h.Host+":"+strconv.Itoa(h.EffectivePort()))] = h
		byAlias[strings.ToLower(h.Name)] = h.ID
	}

	// 归入统一导入文件夹，方便整理
	folderID, created, err := ensureFolderPath(store, []string{i18n.T("t_err_ssh_import_folder_name")})
	if err != nil {
		return res, err
	}
	res.FoldersCreated += created

	type pendingJump struct {
		hostID    string
		jumpAlias string
	}
	var pendingJumps []pendingJump

	for _, blk := range blocks {
		for _, alias := range blk.aliases {
			if strings.ContainsAny(alias, "*?!") {
				continue
			}
			hostAddr := blk.hostName
			if hostAddr == "" {
				hostAddr = alias
			}
			dedupKey := strings.ToLower(alias + "|" + hostAddr + ":" + strconv.Itoa(blk.port))
			if _, dup := existingByKey[dedupKey]; dup {
				res.HostsSkipped++
				continue
			}
			authType := AuthAgent
			if blk.identityFile != "" {
				authType = AuthKey
			}
			proxyType := ProxyNone
			if blk.proxyCommand != "" {
				proxyType = ProxyCommand
			}
			saved, serr := store.SaveHost(HostProfile{
				FolderID:     folderID,
				Name:         alias,
				Host:         hostAddr,
				Port:         blk.port,
				User:         blk.user,
				AuthType:     authType,
				KeyPath:      blk.identityFile,
				ProxyType:    proxyType,
				ProxyCommand: blk.proxyCommand,
				KeepAliveSec: blk.keepAlive,
				FollowSFTP:   true,
				Tags:         []string{"ssh-config"},
			})
			if serr != nil {
				res.Warnings = append(res.Warnings, i18n.Tf("t_err_ssh_import_host_failed", i18n.Args{"name": alias, "err": i18n.FormatError(serr)}))
				continue
			}
			existingByKey[dedupKey] = saved
			byAlias[strings.ToLower(alias)] = saved.ID
			res.HostsImported++
			if blk.proxyJump != "" && !strings.EqualFold(blk.proxyJump, "none") {
				firstHop := strings.TrimSpace(strings.Split(blk.proxyJump, ",")[0])
				if at := strings.LastIndex(firstHop, "@"); at >= 0 {
					firstHop = firstHop[at+1:]
				}
				if colon := strings.LastIndex(firstHop, ":"); colon >= 0 {
					firstHop = firstHop[:colon]
				}
				pendingJumps = append(pendingJumps, pendingJump{hostID: saved.ID, jumpAlias: firstHop})
			}
		}
	}

	// 二次关联 ProxyJump 跳板机 ID
	for _, pj := range pendingJumps {
		if jid, ok := byAlias[strings.ToLower(pj.jumpAlias)]; ok && jid != pj.hostID {
			if h, found, gerr := store.GetHost(pj.hostID); gerr == nil && found {
				h.JumpHostID = jid
				_, _ = store.SaveHost(h)
			}
		}
	}
	return res, nil
}

// ImportMobaXtermFile 解析 MobaXterm .mxtsessions / MobaXterm.ini 书签文件并保留完整文件夹层级
func ImportMobaXtermFile(store *Store, path string) (ImportResult, error) {
	res := ImportResult{Source: path}
	raw, err := os.ReadFile(path)
	if err != nil {
		return res, i18n.NewError("t_err_ssh_import_mobaxterm_read", "Failed to read MobaXterm session file", nil, err)
	}
	return ImportMobaXtermText(store, string(raw), path)
}

// ImportMobaXtermText 解析 MobaXterm 书签文本内容（[Bookmarks] / [Bookmarks_N] + SubRep=A\B）
func ImportMobaXtermText(store *Store, content, source string) (ImportResult, error) {
	res := ImportResult{Source: source}
	type mobaSec struct {
		name    string
		subRep  string
		entries [][2]string
	}
	var sections []*mobaSec
	var cur *mobaSec
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			secName := strings.TrimSpace(line[1 : len(line)-1])
			cur = &mobaSec{name: secName}
			sections = append(sections, cur)
			continue
		}
		if cur == nil {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if strings.EqualFold(k, "SubRep") {
			cur.subRep = v
			continue
		}
		if strings.EqualFold(k, "ImgNum") {
			continue
		}
		cur.entries = append(cur.entries, [2]string{k, v})
	}

	existing, err := store.ListHosts()
	if err != nil {
		return res, err
	}
	existingByKey := make(map[string]bool, len(existing))
	for _, h := range existing {
		existingByKey[strings.ToLower(h.Name+"|"+h.Host+":"+strconv.Itoa(h.EffectivePort()))] = true
	}

	for _, sec := range sections {
		if !strings.HasPrefix(strings.ToLower(sec.name), "bookmarks") {
			continue
		}
		var pathParts []string
		if sec.subRep != "" {
			for _, part := range strings.Split(sec.subRep, `\`) {
				part = strings.TrimSpace(part)
				if part != "" {
					pathParts = append(pathParts, part)
				}
			}
		}
		var folderID string
		if len(pathParts) > 0 {
			fid, created, ferr := ensureFolderPath(store, pathParts)
			if ferr != nil {
				return res, ferr
			}
			folderID = fid
			res.FoldersCreated += created
		}
		for _, kv := range sec.entries {
			sessName, spec := kv[0], kv[1]
			// MobaXterm SSH 会话典型格式: #109#0%host%port%user%...#...
			host, port, user, keyPath, ok := parseMobaXtermSSHValue(spec)
			if !ok {
				continue
			}
			dedupKey := strings.ToLower(sessName + "|" + host + ":" + strconv.Itoa(port))
			if existingByKey[dedupKey] {
				res.HostsSkipped++
				continue
			}
			authType := AuthPassword
			if keyPath != "" {
				authType = AuthKey
			}
			if _, serr := store.SaveHost(HostProfile{
				FolderID:   folderID,
				Name:       sessName,
				Host:       host,
				Port:       port,
				User:       user,
				AuthType:   authType,
				KeyPath:    keyPath,
				FollowSFTP: true,
				Tags:       []string{"mobaxterm"},
			}); serr != nil {
				res.Warnings = append(res.Warnings, i18n.Tf("t_err_ssh_import_mobaxterm_entry_failed", i18n.Args{"name": sessName, "err": i18n.FormatError(serr)}))
				continue
			}
			existingByKey[dedupKey] = true
			res.HostsImported++
		}
	}
	return res, nil
}

// parseMobaXtermSSHValue 解析 MobaXterm 书签值中的 SSH 协议段落
func parseMobaXtermSSHValue(spec string) (host string, port int, user string, keyPath string, ok bool) {
	// 典型格式: #109#0%10.0.0.10%22%root%%-1%-1%%%%%0%0%0%keypath%%-1%0%0%0%%1080%%0%0%1#MobaFont...
	if !strings.HasPrefix(spec, "#") {
		return "", 0, "", "", false
	}
	parts := strings.SplitN(spec[1:], "#", 3)
	if len(parts) < 2 {
		return "", 0, "", "", false
	}
	protoBody := parts[1]
	fields := strings.Split(protoBody, "%")
	// 0 表示 SSH 协议
	if len(fields) < 4 || strings.TrimSpace(fields[0]) != "0" {
		return "", 0, "", "", false
	}
	host = strings.TrimSpace(fields[1])
	if host == "" {
		return "", 0, "", "", false
	}
	port = 22
	if p, err := strconv.Atoi(strings.TrimSpace(fields[2])); err == nil && p > 0 && p <= 65535 {
		port = p
	}
	user = strings.TrimSpace(fields[3])
	// MobaXterm 凭据引用形如 [mycred] 或 user[mycred]，去除方括号引用保留登录名
	if idx := strings.Index(user, "["); idx >= 0 {
		user = strings.TrimSpace(user[:idx])
	}
	if len(fields) > 14 {
		kp := strings.TrimSpace(fields[14])
		if kp != "" && kp != "-1" && kp != "0" {
			keyPath = kp
		}
	}
	return host, port, user, keyPath, true
}

func ensureFolderPath(store *Store, parts []string) (string, int, error) {
	folders, err := store.ListFolders()
	if err != nil {
		return "", 0, err
	}
	parentID := ""
	created := 0
	for _, name := range parts {
		foundID := ""
		for _, f := range folders {
			if f.ParentID == parentID && strings.EqualFold(f.Name, name) {
				foundID = f.ID
				break
			}
		}
		if foundID != "" {
			parentID = foundID
			continue
		}
		nf, serr := store.SaveFolder(Folder{
			ParentID: parentID,
			Name:     name,
		})
		if serr != nil {
			return "", created, serr
		}
		folders = append(folders, nf)
		parentID = nf.ID
		created++
	}
	return parentID, created, nil
}

func splitSSHConfigKV(line string) (string, string, bool) {
	for i := 0; i < len(line); i++ {
		if line[i] == '=' || line[i] == ' ' || line[i] == '\t' {
			k := strings.TrimSpace(line[:i])
			v := strings.TrimSpace(strings.TrimLeft(line[i:], "= \t"))
			if k != "" && v != "" {
				return k, v, true
			}
			return "", "", false
		}
	}
	return "", "", false
}

func expandTildePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(p, "~"), "/"))
		}
	}
	return p
}
