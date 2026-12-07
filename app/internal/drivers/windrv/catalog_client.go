package windrv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

const (
	msCatalogSearchBase = "https://www.catalog.update.microsoft.com/Search.aspx"
	msCatalogDialogURL  = "https://www.catalog.update.microsoft.com/DownloadDialog.aspx"
	msCatalogDateSort   = "ctl00$catalogBody$updateMatches$ctl02$dateHeaderLink"
	catalogMinInterval  = 450 * time.Millisecond
)

var (
	reCatalogVersionTail = regexp.MustCompile(`(\d+(?:\.\d+){1,3})\s*$`)
	reCatalogDownloadURL = regexp.MustCompile(`downloadInformation\[\d+\]\.files\[\d+\]\.url\s*=\s*'([^']+)'`)
	reAllowedMSHost      = regexp.MustCompile(`(?i)^(?:dl\.delivery\.mp\.microsoft\.com|(?:catalog\.s\.|www\.)?download\.windowsupdate\.com)$`)
	reHWIDRev            = regexp.MustCompile(`(?i)&REV_[0-9A-F]+`)
	reHWIDMI             = regexp.MustCompile(`(?i)&MI_[0-9A-F]+`)
	reHWIDSubsys         = regexp.MustCompile(`(?i)&SUBSYS_[0-9A-F]+`)
)

// CatalogClient 封装对 Microsoft Update Catalog 官方站点的节流查询、PostBack 日期降序排序与域白名单下载。
type CatalogClient struct {
	HTTP       *http.Client
	SearchBase string
	DialogURL  string

	mu          sync.Mutex
	lastReqTime time.Time
}

// NewCatalogClient 创建默认超时与限速配置的 Microsoft Update Catalog 客户端。
func NewCatalogClient() *CatalogClient {
	return &CatalogClient{
		HTTP:       &http.Client{Timeout: 25 * time.Second},
		SearchBase: msCatalogSearchBase,
		DialogURL:  msCatalogDialogURL,
	}
}

// BuildCatalogQueryHWIDs 为单台真实物理设备生成最多 3 级从具体到泛化的安全 Catalog 查询键。
// 自动过滤虚拟设备、软件设备与微软内置通用基础设施（PCI 桥/AHCI/NVMe/xHCI/USB Root Hub）。
func BuildCatalogQueryHWIDs(dev DeviceInfo) []string {
	if dev.Virtual || !dev.Present {
		return nil
	}
	isMSInbox := strings.Contains(strings.ToLower(dev.Provider), "microsoft")
	var queries []string
	seen := map[string]bool{}
	add := func(q string) {
		q = strings.TrimSpace(q)
		if q == "" || len(queries) >= 3 {
			return
		}
		up := strings.ToUpper(q)
		if strings.Contains(up, "&CC_") || strings.Contains(up, `CLASS_`) {
			return
		}
		if !seen[up] {
			seen[up] = true
			queries = append(queries, q)
		}
	}

	for _, raw := range dev.HardwareIDs {
		up := strings.ToUpper(strings.TrimSpace(raw))
		if !strings.HasPrefix(up, `PCI\VEN_`) && !strings.HasPrefix(up, `USB\VID_`) && !strings.HasPrefix(up, `HDAUDIO\`) {
			continue
		}
		if isMSInbox && isGenericMSInfraHWID(up) {
			return nil
		}
		// 去除可能存在的设备实例尾段
		if idx := strings.Index(raw[8:], `\`); idx > 0 {
			raw = raw[:8+idx]
		}
		add(raw)
		noRev := reHWIDRev.ReplaceAllString(raw, "")
		add(noRev)
		noMI := reHWIDMI.ReplaceAllString(noRev, "")
		add(noMI)
		noSub := reHWIDSubsys.ReplaceAllString(noMI, "")
		add(noSub)
		if len(queries) >= 3 {
			break
		}
	}
	return queries
}

func isGenericMSInfraHWID(up string) bool {
	if strings.Contains(up, `USB\COMPOSITE`) || strings.Contains(up, `USB\ROOT_HUB`) ||
		strings.Contains(up, `USB\CLASS_08`) || strings.Contains(up, `USB\CLASS_09`) {
		return true
	}
	for _, cc := range []string{"&CC_0600", "&CC_0601", "&CC_0604", "&CC_0106", "&CC_0108", "&CC_0C03"} {
		if strings.Contains(up, cc) {
			return true
		}
	}
	return false
}

// SearchDeviceUpdates 对单台物理设备执行最多 3 级 HWID 查询，并通过 ASP.NET PostBack 按 LastUpdated 降序排序，
// 过滤出严格高于当前已装版本且发布日期不早于当前驱动 7 天以上的候选更新（防止跨分支误升旧驱动）。
func (c *CatalogClient) SearchDeviceUpdates(ctx context.Context, dev DeviceInfo) ([]UpdateCandidate, error) {
	queries := BuildCatalogQueryHWIDs(dev)
	if len(queries) == 0 {
		return nil, nil
	}
	curVer, hasCurVer := ParseDriverVersion(dev.DriverVersion)
	var lastErr error
	for _, hwid := range queries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		rows, err := c.searchSortedByDateDesc(ctx, hwid)
		if err != nil {
			lastErr = err
			continue
		}
		if len(rows) == 0 {
			continue
		}
		var matched []UpdateCandidate
		for _, r := range rows {
			if !strings.Contains(strings.ToLower(r.Classification), "driver") {
				continue
			}
			candVer, hasCandVer := ParseDriverVersion(r.Version)
			if hasCurVer && hasCandVer && candVer.Compare(curVer) <= 0 {
				continue
			}
			// 跨分支防倒退护栏：候选日期早于当前已装驱动超过 7 天则拒绝推荐
			if !dev.DriverDate.IsZero() && !r.LastUpdated.IsZero() && r.LastUpdated.Before(dev.DriverDate.AddDate(0, 0, -7)) {
				continue
			}
			matched = append(matched, UpdateCandidate{
				Source:           "catalog",
				ID:               "cat:" + r.GUID,
				Title:            r.Title,
				Version:          r.Version,
				Date:             r.LastUpdated,
				SizeBytes:        r.SizeBytes,
				Class:            dev.Class,
				Manufacturer:     dev.Manufacturer,
				DeviceInstanceID: dev.InstanceID,
				DeviceName:       dev.DisplayName(),
				MatchedHWID:      hwid,
				CatalogGUID:      r.GUID,
				TrustLevel:       "query_only",
			})
			if len(matched) >= 3 {
				break
			}
		}
		if len(matched) > 0 {
			return matched, nil
		}
	}
	return nil, lastErr
}

// ResolveDownloadURLs 通过 DownloadDialog.aspx 解析官方微软下载链接，并严格按微软域名白名单校验。
func (c *CatalogClient) ResolveDownloadURLs(ctx context.Context, catalogGUID string) ([]string, error) {
	guid := strings.TrimSpace(catalogGUID)
	if guid == "" {
		return nil, errors.New("empty catalog update GUID")
	}
	form := url.Values{}
	form.Set("updateIDs", fmt.Sprintf(`[{"size":0,"languages":"","uidInfo":"%s","updateID":"%s"}]`, guid, guid))
	body, err := c.doThrottled(ctx, http.MethodPost, c.dialogURL(), strings.NewReader(form.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return nil, err
	}
	return ExtractAllowedMSDownloadURLs(body), nil
}

// ExtractAllowedMSDownloadURLs 从 DownloadDialog 响应文本中提取且仅放行微软官方下载域 URL。
func ExtractAllowedMSDownloadURLs(body string) []string {
	matches := reCatalogDownloadURL.FindAllStringSubmatch(body, -1)
	seen := map[string]bool{}
	var out []string
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		raw := strings.TrimSpace(m[1])
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
			continue
		}
		if !reAllowedMSHost.MatchString(u.Hostname()) {
			continue
		}
		if strings.EqualFold(u.Hostname(), "www.download.windowsupdate.com") {
			u.Host = "download.windowsupdate.com"
		}
		u.Scheme = "https"
		clean := u.String()
		if !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return out
}

// DownloadAndVerifyCatalogDriver 下载官方 .cab、解压至 workDir、验证 .cat 数字签名并检查包内 .inf 精确包含设备硬件 ID。
func (c *CatalogClient) DownloadAndVerifyCatalogDriver(ctx context.Context, cand UpdateCandidate, devHWIDs []string, workDir string) (UpdateCandidate, error) {
	urls := cand.DownloadURLs
	if len(urls) == 0 {
		var err error
		urls, err = c.ResolveDownloadURLs(ctx, cand.CatalogGUID)
		if err != nil {
			return cand, err
		}
		cand.DownloadURLs = urls
	}
	if len(urls) == 0 {
		return cand, errors.New("no official Microsoft download URLs found for catalog update")
	}

	var cabURL string
	for _, u := range urls {
		if strings.HasSuffix(strings.ToLower(u), ".cab") {
			cabURL = u
			break
		}
	}
	if cabURL == "" {
		cabURL = urls[0]
	}

	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return cand, err
	}
	cabPath := filepath.Join(workDir, "driver_pkg.cab")
	if err := c.downloadToFile(ctx, cabURL, cabPath); err != nil {
		return cand, fmt.Errorf("download official cab: %w", err)
	}

	extractDir := filepath.Join(workDir, "extracted")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return cand, err
	}
	if err := expandCabArchive(ctx, cabPath, extractDir); err != nil {
		return cand, fmt.Errorf("extract cab archive: %w", err)
	}

	var infFiles []string
	var walkErr error
	_ = filepath.WalkDir(extractDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			walkErr = errors.New("extracted driver package contains forbidden symlink")
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".inf") {
			infFiles = append(infFiles, p)
		}
		return nil
	})
	if walkErr != nil {
		return cand, walkErr
	}
	if len(infFiles) == 0 {
		return cand, errors.New("extracted driver package contains no .inf files")
	}

	// 1. 先按严格 INF [Manufacturer] -> [Models*] 节解析匹配设备 HWID，定位真正待安装的 .inf
	matchedInf := ""
	var matchedMeta InfMetadata
	for _, inf := range infFiles {
		meta, rerr := LoadApplicableInfMetadata(inf)
		if rerr != nil {
			continue
		}
		if meta.MatchesAnyHardwareID(devHWIDs) {
			matchedInf = inf
			matchedMeta = meta
			break
		}
	}
	if matchedInf == "" {
		return cand, errors.New("driver .inf [Models] section does not declare an exact matching hardware ID for target device")
	}

	// 2. 必须解析该 .inf [Version] 显式声明的 CatalogFile（绝不把包内任意无关 .cat 的签名套给当前 .inf）
	catCandidates := matchedMeta.DeclaredCatalogFiles()
	if len(catCandidates) == 0 {
		return cand, errors.New("matched .inf does not declare a CatalogFile in [Version]")
	}
	infDir := filepath.Dir(matchedInf)
	boundCat := ""
	for _, relCat := range catCandidates {
		cleanRel := filepath.Clean(strings.TrimSpace(relCat))
		if cleanRel == "" || filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, "..") {
			continue
		}
		candidatePath := filepath.Join(infDir, cleanRel)
		if !isWithinExtractedDir(extractDir, candidatePath) {
			continue
		}
		if fi, serr := os.Stat(candidatePath); serr == nil && !fi.IsDir() {
			boundCat = candidatePath
			break
		}
	}
	if boundCat == "" {
		return cand, fmt.Errorf("declared CatalogFile (%s) for %s is missing from extracted package",
			strings.Join(catCandidates, ", "), filepath.Base(matchedInf))
	}

	// 3. 严格校验：所选 .inf 本身以及同包全部待安装二进制负载（.sys/.dll/.exe/.drv/.efi）必须全部被该 .cat 密码学哈希签名绑定
	verifiedSigner, ok, err := VerifyCatalogMemberStrict(boundCat, matchedInf)
	if err != nil || !ok {
		return cand, fmt.Errorf("selected .inf is not cryptographically bound to signed catalog %s: %w",
			filepath.Base(boundCat), err)
	}

	var payloadFiles []string
	_ = filepath.WalkDir(infDir, func(p string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(d.Name())) {
		case ".sys", ".dll", ".exe", ".drv", ".efi":
			payloadFiles = append(payloadFiles, p)
		}
		return nil
	})
	for _, binPath := range payloadFiles {
		if _, binOK, binErr := VerifyCatalogMemberStrict(boundCat, binPath); binErr != nil || !binOK {
			return cand, fmt.Errorf("driver binary %s is not verified in signed catalog %s: %w",
				filepath.Base(binPath), filepath.Base(boundCat), binErr)
		}
	}

	cand.TrustLevel = "verified"
	cand.VerifiedSigner = verifiedSigner
	cand.ExtractedInfPath = matchedInf
	cand.IsDownloaded = true
	return cand, nil
}

func isWithinExtractedDir(root, candidate string) bool {
	r := strings.ToLower(filepath.Clean(root))
	c := strings.ToLower(filepath.Clean(candidate))
	if r == c {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(r, sep) {
		r += sep
	}
	return strings.HasPrefix(c, r)
}

// InfMetadata 保存结构化解析后的 .inf [Version] 目录声明与 [Manufacturer]/[Models*] 硬件 ID 集合。
type InfMetadata struct {
	CatalogFiles map[string]string // lower key (e.g. "catalogfile.ntamd64", "catalogfile") -> filename
	ModelHWIDs   map[string]bool   // UPPERCASE exact hardware/compatible IDs declared in valid [Models*] sections
}

// DeclaredCatalogFiles 按当前架构优先级返回 [Version] 中声明的 .cat 文件列表。
func (m InfMetadata) DeclaredCatalogFiles() []string {
	order := []string{"catalogfile.ntamd64", "catalogfile.ntx86", "catalogfile.ntarm64", "catalogfile.nt", "catalogfile"}
	var out []string
	seen := map[string]bool{}
	for _, k := range order {
		if v := strings.TrimSpace(m.CatalogFiles[k]); v != "" {
			low := strings.ToLower(v)
			if !seen[low] {
				seen[low] = true
				out = append(out, v)
			}
		}
	}
	// 兼容带版本后缀的 CatalogFile.NTamd64.10.0 等键
	for k, v := range m.CatalogFiles {
		if strings.HasPrefix(k, "catalogfile") {
			v = strings.TrimSpace(v)
			low := strings.ToLower(v)
			if v != "" && !seen[low] {
				seen[low] = true
				out = append(out, v)
			}
		}
	}
	return out
}

// MatchesAnyHardwareID 仅对 [Models*] 节声明的精确硬件 ID 令牌进行大小写无关全等比对（严禁全文子串匹配）。
func (m InfMetadata) MatchesAnyHardwareID(hwids []string) bool {
	if len(m.ModelHWIDs) == 0 {
		return false
	}
	for _, id := range hwids {
		needle := strings.ToUpper(strings.TrimSpace(id))
		if needle == "" {
			continue
		}
		if m.ModelHWIDs[needle] {
			return true
		}
		// 仅允许剥离 &REV_xx 后的同一硬件/子系统 ID 精确相等（严禁截断匹配不同 SUBSYS）
		noRev := reHWIDRev.ReplaceAllString(needle, "")
		if noRev != needle && len(noRev) >= 16 && m.ModelHWIDs[noRev] {
			return true
		}
	}
	return false
}

// ParseInfMetadata 解析 Windows .inf 文件的 [Version]、[Manufacturer] 与对应 [Models*] 节，
// 自动去除行内分号注释并忽略 [Strings] 等非模型节。
func ParseInfMetadata(raw []byte) InfMetadata {
	meta := InfMetadata{
		CatalogFiles: map[string]string{},
		ModelHWIDs:   map[string]bool{},
	}
	if len(raw) == 0 {
		return meta
	}
	text := decodeInfText(raw)
	sections := map[string][]string{}
	curSec := ""
	for _, rawLine := range strings.Split(text, "\n") {
		line := stripInfComment(rawLine)
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			curSec = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		if curSec != "" {
			sections[curSec] = append(sections[curSec], line)
		}
	}

	// 1. 解析 [Version] 节中的 CatalogFile* 声明
	for _, line := range sections["version"] {
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:eq]))
		v := strings.Trim(strings.TrimSpace(line[eq+1:]), `"`)
		if strings.HasPrefix(k, "catalogfile") && v != "" {
			meta.CatalogFiles[k] = v
		}
	}

	// 2. 解析 [Manufacturer] 声明的所有目标 Models 节名称（含带 TargetOSVersion 装饰后缀的节）
	modelSections := map[string]bool{}
	for _, line := range sections["manufacturer"] {
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		rhs := strings.TrimSpace(line[eq+1:])
		if rhs == "" {
			continue
		}
		fields := splitInfCSV(rhs)
		if len(fields) == 0 {
			continue
		}
		base := strings.ToLower(strings.Trim(strings.TrimSpace(fields[0]), `"`))
		if base == "" {
			continue
		}
		if len(fields) == 1 {
			modelSections[base] = true
			continue
		}
		modelSections[base] = true
		for _, deco := range fields[1:] {
			d := strings.ToLower(strings.Trim(strings.TrimSpace(deco), `"`))
			if d != "" {
				modelSections[base+"."+d] = true
			}
		}
	}

	// 3. 仅遍历合法的 [Models*] 节，提取等号右侧第 2+ 逗号字段作为精确硬件/兼容 ID
	for secName := range modelSections {
		for _, line := range sections[secName] {
			eq := strings.IndexByte(line, '=')
			if eq <= 0 {
				continue
			}
			rhs := strings.TrimSpace(line[eq+1:])
			fields := splitInfCSV(rhs)
			if len(fields) < 2 {
				continue
			}
			for _, idTok := range fields[1:] {
				clean := strings.ToUpper(strings.Trim(strings.TrimSpace(idTok), `"`))
				if clean != "" {
					meta.ModelHWIDs[clean] = true
				}
			}
		}
	}
	return meta
}

func stripInfComment(line string) string {
	line = strings.TrimRight(line, "\r")
	inQuotes := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if ch == '"' {
			inQuotes = !inQuotes
		} else if ch == ';' && !inQuotes {
			return line[:i]
		}
	}
	return line
}

func splitInfCSV(s string) []string {
	var out []string
	var cur strings.Builder
	inQuotes := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '"' {
			inQuotes = !inQuotes
			cur.WriteByte(ch)
			continue
		}
		if ch == ',' && !inQuotes {
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	out = append(out, cur.String())
	return out
}

// InfContainsAnyHardwareID 读取 .inf（兼容 UTF-8 与 UTF-16LE）并基于结构化 [Models*] 节校验精确硬件 ID 匹配。
func InfContainsAnyHardwareID(infPath string, hwids []string) bool {
	raw, err := os.ReadFile(infPath)
	if err != nil || len(raw) == 0 {
		return false
	}
	return ParseInfMetadata(raw).MatchesAnyHardwareID(hwids)
}

func decodeInfText(raw []byte) string {
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		u16 := make([]rune, 0, (len(raw)-2)/2)
		for i := 2; i+1 < len(raw); i += 2 {
			u16 = append(u16, rune(uint16(raw[i])|uint16(raw[i+1])<<8))
		}
		return string(u16)
	}
	return string(raw)
}

type catalogRow struct {
	GUID           string
	Title          string
	Products       string
	Classification string
	LastUpdated    time.Time
	Version        string
	SizeBytes      int64
}

func (c *CatalogClient) searchSortedByDateDesc(ctx context.Context, query string) ([]catalogRow, error) {
	u := c.searchURL() + "?q=" + url.QueryEscape(query)
	body, err := c.doThrottled(ctx, http.MethodGet, u, nil, "")
	if err != nil {
		return nil, err
	}
	rows, state := ParseCatalogSearchHTML(body)
	if len(rows) == 0 {
		return nil, nil
	}
	// 当存在下一页或超过 1 条时通过 ASP.NET PostBack 触发按 LastUpdated 降序排序，防止 >25 条时漏掉最新版
	if state.ViewState != "" && state.EventValidation != "" && len(rows) > 1 {
		form := url.Values{}
		form.Set("__EVENTTARGET", msCatalogDateSort)
		form.Set("__EVENTARGUMENT", "")
		form.Set("__VIEWSTATE", state.ViewState)
		if state.ViewStateGenerator != "" {
			form.Set("__VIEWSTATEGENERATOR", state.ViewStateGenerator)
		}
		form.Set("__EVENTVALIDATION", state.EventValidation)
		if sortedBody, serr := c.doThrottled(ctx, http.MethodPost, u, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded"); serr == nil {
			if sortedRows, _ := ParseCatalogSearchHTML(sortedBody); len(sortedRows) > 0 {
				return sortedRows, nil
			}
		}
	}
	return rows, nil
}

type aspNetState struct {
	ViewState          string
	ViewStateGenerator string
	EventValidation    string
}

// ParseCatalogSearchHTML 解析 Microsoft Update Catalog 搜索结果表格与 ASP.NET 隐藏表单字段。
func ParseCatalogSearchHTML(rawHTML string) ([]catalogRow, aspNetState) {
	doc, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return nil, aspNetState{}
	}
	var state aspNetState
	var rows []catalogRow

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "input":
				id := attrVal(n, "id")
				name := attrVal(n, "name")
				val := attrVal(n, "value")
				switch {
				case id == "__VIEWSTATE" || name == "__VIEWSTATE":
					state.ViewState = val
				case id == "__VIEWSTATEGENERATOR" || name == "__VIEWSTATEGENERATOR":
					state.ViewStateGenerator = val
				case id == "__EVENTVALIDATION" || name == "__EVENTVALIDATION":
					state.EventValidation = val
				}
			case "table":
				if attrVal(n, "id") == "ctl00_catalogBody_updateMatches" {
					rows = parseCatalogTable(n)
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return rows, state
}

func parseCatalogTable(table *html.Node) []catalogRow {
	var out []catalogRow
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "tr" {
			if attrVal(n, "id") == "headerRow" {
				return
			}
			var tds []*html.Node
			for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
				if ch.Type == html.ElementNode && ch.Data == "td" {
					tds = append(tds, ch)
				}
			}
			if len(tds) >= 7 {
				title := strings.TrimSpace(textContent(tds[1]))
				guid := extractCatalogRowGUID(tds[1], tds[len(tds)-1])
				if guid != "" && title != "" {
					ver := strings.TrimSpace(textContent(tds[5]))
					if ver == "" || strings.EqualFold(ver, "n/a") {
						if m := reCatalogVersionTail.FindStringSubmatch(title); len(m) == 2 {
							ver = m[1]
						}
					}
					dateStr := strings.TrimSpace(textContent(tds[4]))
					parsedDate, _ := time.Parse("1/2/2006", dateStr)
					sizeBytes := extractHiddenSizeBytes(tds[6])
					out = append(out, catalogRow{
						GUID:           guid,
						Title:          title,
						Products:       strings.TrimSpace(textContent(tds[2])),
						Classification: strings.TrimSpace(textContent(tds[3])),
						LastUpdated:    parsedDate,
						Version:        ver,
						SizeBytes:      sizeBytes,
					})
				}
			}
			return
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(table)
	return out
}

func extractCatalogRowGUID(titleCell, actionCell *html.Node) string {
	var guid string
	var find func(*html.Node)
	find = func(n *html.Node) {
		if guid != "" {
			return
		}
		if n.Type == html.ElementNode {
			id := attrVal(n, "id")
			if n.Data == "a" && strings.HasSuffix(id, "_link") {
				guid = strings.TrimSuffix(id, "_link")
				return
			}
			if n.Data == "input" && len(id) >= 32 {
				guid = id
				return
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			find(ch)
		}
	}
	find(titleCell)
	if guid == "" && actionCell != nil {
		find(actionCell)
	}
	return strings.TrimSpace(guid)
}

func extractHiddenSizeBytes(sizeCell *html.Node) int64 {
	var spans []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "span" {
			spans = append(spans, strings.TrimSpace(textContent(n)))
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(sizeCell)
	for i := len(spans) - 1; i >= 0; i-- {
		if v, err := strconv.ParseInt(spans[i], 10, 64); err == nil && v >= 0 {
			return v
		}
	}
	return 0
}

func attrVal(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		}
		for ch := cur.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func (c *CatalogClient) searchURL() string {
	if strings.TrimSpace(c.SearchBase) != "" {
		return c.SearchBase
	}
	return msCatalogSearchBase
}

func (c *CatalogClient) dialogURL() string {
	if strings.TrimSpace(c.DialogURL) != "" {
		return c.DialogURL
	}
	return msCatalogDialogURL
}

func (c *CatalogClient) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 25 * time.Second}
}

func (c *CatalogClient) doThrottled(ctx context.Context, method, rawURL string, body io.Reader, contentType string) (string, error) {
	c.mu.Lock()
	if wait := catalogMinInterval - time.Since(c.lastReqTime); wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			c.mu.Unlock()
			return "", ctx.Err()
		}
	}
	c.lastReqTime = time.Now()
	c.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AgentDeck/1")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		return "", fmt.Errorf("microsoft update catalog rate limited (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("microsoft update catalog HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (c *CatalogClient) downloadToFile(ctx context.Context, rawURL, dstPath string) error {
	u, err := url.Parse(rawURL)
	if err != nil || !reAllowedMSHost.MatchString(u.Hostname()) {
		return fmt.Errorf("refused non-Microsoft download host: %s", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		_ = f.Close()
		_ = os.Remove(dstPath)
		return err
	}
	return f.Close()
}
