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
	decoded, _ := DecodeImportBytes(raw)
	return ImportOpenSSHConfigText(store, decoded, configPath)
}

// ImportOpenSSHConfigText 解析 OpenSSH config 文本并写入 Store（支持按别名去重与 ProxyJump 关联）
func ImportOpenSSHConfigText(store *Store, content, source string) (ImportResult, error) {
	content, _ = DecodeImportString(content)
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
	decoded, _ := DecodeImportBytes(raw)
	return ImportMobaXtermText(store, decoded, path)
}

// ImportMobaXtermText 解析 MobaXterm 书签文本内容（[Bookmarks] / [Bookmarks_N] + SubRep=A\B）
func ImportMobaXtermText(store *Store, content, source string) (ImportResult, error) {
	content, _ = DecodeImportString(content)
	prev := parseMobaXtermToPreview(content, source)
	if store == nil {
		return ImportResult{Source: source}, i18n.NewError("t_err_ssh_store_conn_nil", "SQLite connection cannot be nil", nil, nil)
	}
	existing, err := store.ListHostsMeta()
	if err != nil {
		return ImportResult{Source: source}, err
	}
	annotateDuplicatesAndFolders(&prev, existing)
	return ApplyImportPreview(store, prev, DuplicateSkip)
}

// unescapeMobaXtermText 还原 MobaXterm .mxtsessions 键名与路径中的常见转义占位符
func unescapeMobaXtermText(s string) string {
	if !strings.Contains(s, "__") {
		return s
	}
	return strings.NewReplacer(
		"__PIPE__", "|",
		"__DBLQUOTE__", `"`,
		"__PERCENT__", "%",
		"__HASH__", "#",
		"__EQ__", "=",
	).Replace(s)
}

func cleanMobaXtermUser(raw string) string {
	u := strings.TrimSpace(raw)
	// MobaXterm 凭据引用形如 [mycred] 或 user[mycred]，去除方括号引用保留登录名
	if idx := strings.Index(u, "["); idx >= 0 {
		u = strings.TrimSpace(u[:idx])
	}
	return u
}

// parseMobaXtermEntry 解析 MobaXterm 书签条目，支持 SSH(0)、Telnet(1)、RDP(4) 与 Serial(8) 四种原生协议。
func parseMobaXtermEntry(sessName, spec string) (HostProfile, bool) {
	if !strings.HasPrefix(spec, "#") {
		return HostProfile{}, false
	}
	parts := strings.SplitN(spec[1:], "#", 3)
	if len(parts) < 2 {
		return HostProfile{}, false
	}
	fields := strings.Split(parts[1], "%")
	if len(fields) < 2 {
		return HostProfile{}, false
	}
	name := strings.TrimSpace(unescapeMobaXtermText(sessName))
	protoCode := strings.TrimSpace(fields[0])
	switch protoCode {
	case "0": // SSH
		if len(fields) < 4 {
			return HostProfile{}, false
		}
		host := strings.TrimSpace(fields[1])
		if host == "" {
			return HostProfile{}, false
		}
		port := 22
		if p, err := strconv.Atoi(strings.TrimSpace(fields[2])); err == nil && p > 0 && p <= 65535 {
			port = p
		}
		user := cleanMobaXtermUser(fields[3])
		keyPath := ""
		if len(fields) > 14 {
			kp := strings.TrimSpace(fields[14])
			if kp != "" && kp != "-1" && kp != "0" {
				keyPath = kp
			}
		}
		authType := AuthPassword
		if keyPath != "" {
			authType = AuthKey
		}
		if name == "" {
			name = host
		}
		return HostProfile{
			Name:       name,
			Protocol:   ProtocolSSH,
			Host:       host,
			Port:       port,
			User:       user,
			AuthType:   authType,
			KeyPath:    keyPath,
			FollowSFTP: true,
			Tags:       []string{"mobaxterm"},
		}, true

	case "1": // Telnet
		if len(fields) < 3 {
			return HostProfile{}, false
		}
		host := strings.TrimSpace(fields[1])
		if host == "" {
			return HostProfile{}, false
		}
		port := 23
		if p, err := strconv.Atoi(strings.TrimSpace(fields[2])); err == nil && p > 0 && p <= 65535 {
			port = p
		}
		user := ""
		if len(fields) > 3 {
			user = cleanMobaXtermUser(fields[3])
		}
		if name == "" {
			name = host
		}
		return HostProfile{
			Name:       name,
			Protocol:   ProtocolTelnet,
			Host:       host,
			Port:       port,
			User:       user,
			AuthType:   AuthPassword,
			FollowSFTP: false,
			Tags:       []string{"mobaxterm"},
		}, true

	case "4": // RDP
		if len(fields) < 3 {
			return HostProfile{}, false
		}
		host := strings.TrimSpace(fields[1])
		if host == "" {
			return HostProfile{}, false
		}
		port := 3389
		if p, err := strconv.Atoi(strings.TrimSpace(fields[2])); err == nil && p > 0 && p <= 65535 {
			port = p
		}
		user := ""
		rdpDomain := ""
		if len(fields) > 3 {
			user = cleanMobaXtermUser(fields[3])
			if dom, u, ok := strings.Cut(user, `\`); ok && strings.TrimSpace(u) != "" {
				rdpDomain = strings.TrimSpace(dom)
				user = strings.TrimSpace(u)
			}
		}
		if name == "" {
			name = host
		}
		return HostProfile{
			Name:       name,
			Protocol:   ProtocolRDP,
			Host:       host,
			Port:       port,
			User:       user,
			AuthType:   AuthPassword,
			FollowSFTP: false,
			ProtocolCfg: ProtocolConfig{
				RDP: &RDPConfig{
					Domain:            rdpDomain,
					ClipboardRedirect: true,
				},
			},
			Tags: []string{"mobaxterm"},
		}, true

	case "8": // Serial
		portName := extractMobaXtermSerialPort(fields)
		if portName == "" {
			return HostProfile{}, false
		}
		baud := 115200
		if len(fields) > 2 {
			if b, err := strconv.Atoi(strings.TrimSpace(fields[2])); err == nil && b > 0 {
				baud = b
			}
		}
		dataBits := 8
		if len(fields) > 3 {
			switch strings.TrimSpace(fields[3]) {
			case "0":
				dataBits = 5
			case "1":
				dataBits = 6
			case "2":
				dataBits = 7
			case "3":
				dataBits = 8
			}
		}
		stopBits := 1
		if len(fields) > 4 && strings.TrimSpace(fields[4]) == "2" {
			stopBits = 2
		}
		parity := "none"
		if len(fields) > 5 {
			switch strings.TrimSpace(fields[5]) {
			case "1":
				parity = "odd"
			case "2":
				parity = "even"
			}
		}
		flowControl := "none"
		if len(fields) > 6 {
			switch strings.TrimSpace(fields[6]) {
			case "1":
				flowControl = "xonxoff"
			case "2":
				flowControl = "rtscts"
			}
		}
		if name == "" {
			name = portName
		}
		return HostProfile{
			Name:       name,
			Protocol:   ProtocolSerial,
			Host:       portName,
			FollowSFTP: false,
			ProtocolCfg: ProtocolConfig{
				Serial: &SerialConfig{
					PortName:    portName,
					BaudRate:    baud,
					DataBits:    dataBits,
					StopBits:    stopBits,
					Parity:      parity,
					FlowControl: flowControl,
				},
			},
			Tags: []string{"mobaxterm"},
		}, true
	}
	return HostProfile{}, false
}

// parseSerialPortToken 从 MobaXterm 串口字段中识别并规范化 COMx 或 POSIX 串口设备路径。
func parseSerialPortToken(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	trimmed := strings.TrimPrefix(s, `\\.\`)
	upper := strings.ToUpper(trimmed)
	if strings.HasPrefix(upper, "COM") && len(upper) > 3 {
		end := 3
		for end < len(upper) && upper[end] >= '0' && upper[end] <= '9' {
			end++
		}
		if end > 3 && (end == len(upper) || upper[end] == ' ' || upper[end] == '(' || upper[end] == '\t' || upper[end] == ':' || upper[end] == '-') {
			return upper[:end], true
		}
	}
	if strings.HasPrefix(s, "/dev/tty") || strings.HasPrefix(s, "/dev/cu.") || strings.HasPrefix(s, "/dev/serial/") {
		if tok := strings.Fields(s); len(tok) > 0 {
			return tok[0], true
		}
	}
	return "", false
}

// extractMobaXtermSerialPort 兼容 MobaXterm v23.1+（fields[1] 为序号、fields[8] 为真实 COM 设备名）
// 以及旧版/导出格式（fields[1] 直接存放 COMx 或纯串口序号）。
func extractMobaXtermSerialPort(fields []string) string {
	// 1. 优先检查 MobaXterm v20-v24 标准设备名字段 fields[8]
	if len(fields) > 8 {
		if tok, ok := parseSerialPortToken(fields[8]); ok {
			return tok
		}
		if raw8 := strings.TrimSpace(fields[8]); raw8 != "" {
			if _, err := strconv.Atoi(raw8); err != nil {
				return raw8
			}
		}
	}
	// 2. 扫描其余字段中显式出现的 COMx 或 /dev/tty* 设备名（兼容 fields[1]=COM5 等布局）
	for i := 1; i < len(fields); i++ {
		if tok, ok := parseSerialPortToken(fields[i]); ok {
			return tok
		}
	}
	// 3. 回退到 fields[1]：纯正整数串口号映射为 COM<n>，否则保留自定义设备名
	if len(fields) > 1 {
		f1 := strings.TrimSpace(fields[1])
		if f1 == "" || f1 == "0" || f1 == "-1" {
			return ""
		}
		if n, err := strconv.Atoi(f1); err == nil {
			if n >= 1 && n <= 256 {
				return "COM" + strconv.Itoa(n)
			}
			return ""
		}
		return f1
	}
	return ""
}

// parseMobaXtermSSHValue 解析 MobaXterm 书签值中的 SSH 协议段落
func parseMobaXtermSSHValue(spec string) (host string, port int, user string, keyPath string, ok bool) {
	prof, parsed := parseMobaXtermEntry("", spec)
	if !parsed || prof.Protocol != ProtocolSSH {
		return "", 0, "", "", false
	}
	return prof.Host, prof.Port, prof.User, prof.KeyPath, true
}

func ensureFolderPath(store *Store, parts []string) (string, int, error) {
	folders, err := store.ListFoldersMeta()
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
		nf, serr := store.saveFolder(Folder{
			ParentID: parentID,
			Name:     name,
		}, false)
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
