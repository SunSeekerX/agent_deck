package sshcore

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"time"
	"unicode"

	"agent_deck/internal/kit/i18n"
	"github.com/google/uuid"
)

// HostInheritanceInfo 记录主机各连接属性从祖先文件夹继承的来源文件夹名
type HostInheritanceInfo struct {
	EnvTierFrom  string `json:"envTierFrom,omitempty"`
	UserFrom     string `json:"userFrom,omitempty"`
	JumpHostFrom string `json:"jumpHostFrom,omitempty"`
	KeyFrom      string `json:"keyFrom,omitempty"`
	ProxyFrom    string `json:"proxyFrom,omitempty"`
}

// HasAny 判断主机是否存在任意从祖先文件夹继承生效的属性
func (info HostInheritanceInfo) HasAny() bool {
	return info.EnvTierFrom != "" || info.UserFrom != "" || info.JumpHostFrom != "" ||
		info.KeyFrom != "" || info.ProxyFrom != ""
}

// BuildFolderBreadcrumb 沿父级链向上拼接文件夹面包屑路径（如 "生产环境 / GPU集群"），带防环保护
func BuildFolderBreadcrumb(folderID string, folders []Folder) string {
	folderID = strings.TrimSpace(folderID)
	if folderID == "" || len(folders) == 0 {
		return ""
	}
	byID := make(map[string]Folder, len(folders))
	for _, f := range folders {
		byID[f.ID] = f
	}
	var parts []string
	seen := make(map[string]bool, 8)
	curID := folderID
	maxHops := len(folders) + 1
	for hops := 0; curID != "" && hops < maxHops; hops++ {
		if seen[curID] {
			break
		}
		seen[curID] = true
		f, ok := byID[curID]
		if !ok {
			break
		}
		if name := strings.TrimSpace(f.Name); name != "" {
			parts = append(parts, name)
		}
		curID = strings.TrimSpace(f.ParentID)
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, " / ")
}

// FolderDescendantSet 返回 folderID 自身及所有后代文件夹 ID 集合，用于拖拽与弹窗防成环
func FolderDescendantSet(folderID string, folders []Folder) map[string]bool {
	out := make(map[string]bool)
	folderID = strings.TrimSpace(folderID)
	if folderID == "" {
		return out
	}
	children := make(map[string][]string, len(folders))
	for _, f := range folders {
		if f.ParentID != "" {
			children[f.ParentID] = append(children[f.ParentID], f.ID)
		}
	}
	queue := []string{folderID}
	out[folderID] = true
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, childID := range children[cur] {
			if !out[childID] {
				out[childID] = true
				queue = append(queue, childID)
			}
		}
	}
	return out
}

// IsFolderCycle 判断把 srcFolderID 移入 targetParentID 是否会造成目录循环引用
func IsFolderCycle(srcFolderID, targetParentID string, folders []Folder) bool {
	srcFolderID = strings.TrimSpace(srcFolderID)
	targetParentID = strings.TrimSpace(targetParentID)
	if srcFolderID == "" || targetParentID == "" {
		return false
	}
	if srcFolderID == targetParentID {
		return true
	}
	desc := FolderDescendantSet(srcFolderID, folders)
	if desc[targetParentID] {
		return true
	}
	parentByID := make(map[string]string, len(folders))
	for _, f := range folders {
		parentByID[f.ID] = f.ParentID
	}
	seen := make(map[string]bool, 8)
	cur := targetParentID
	maxHops := len(folders) + 1
	for hops := 0; cur != "" && hops < maxHops; hops++ {
		if cur == srcFolderID {
			return true
		}
		if seen[cur] {
			break
		}
		seen[cur] = true
		cur = parentByID[cur]
	}
	return false
}

// ResolveEffectiveHost 沿祖先文件夹链解析主机最终生效配置及字段继承来源
func ResolveEffectiveHost(h HostProfile, folders []Folder) (HostProfile, HostInheritanceInfo) {
	if !h.InheritFolderDefaults || strings.TrimSpace(h.FolderID) == "" || len(folders) == 0 {
		return h, HostInheritanceInfo{}
	}
	byID := make(map[string]Folder, len(folders))
	for _, f := range folders {
		byID[f.ID] = f
	}
	return ResolveEffectiveHostWithMap(h, byID)
}

// ResolveEffectiveHostWithMap 使用调用方预构建的 folderID->Folder 索引沿祖先链解析主机生效配置，
// 避免列表遍历/渲染热路径中每台主机重复分配文件夹索引 map。
func ResolveEffectiveHostWithMap(h HostProfile, byID map[string]Folder) (HostProfile, HostInheritanceInfo) {
	eff := h
	var info HostInheritanceInfo
	if !h.InheritFolderDefaults || strings.TrimSpace(h.FolderID) == "" || len(byID) == 0 {
		return eff, info
	}

	seen := make(map[string]bool, 8)
	curID := strings.TrimSpace(h.FolderID)
	maxHops := len(byID) + 1
	for hops := 0; curID != "" && hops < maxHops; hops++ {
		if seen[curID] {
			break
		}
		seen[curID] = true
		f, ok := byID[curID]
		if !ok {
			break
		}
		srcName := strings.TrimSpace(f.Name)
		if strings.TrimSpace(eff.EnvTier) == "" && strings.TrimSpace(f.DefaultEnvTier) != "" {
			eff.EnvTier = strings.TrimSpace(f.DefaultEnvTier)
			info.EnvTierFrom = srcName
		}
		if strings.TrimSpace(eff.User) == "" && strings.TrimSpace(f.DefaultUser) != "" {
			eff.User = strings.TrimSpace(f.DefaultUser)
			info.UserFrom = srcName
		}
		if strings.TrimSpace(eff.JumpHostID) == "" && strings.TrimSpace(f.DefaultJumpHostID) != "" && f.DefaultJumpHostID != eff.ID {
			eff.JumpHostID = strings.TrimSpace(f.DefaultJumpHostID)
			info.JumpHostFrom = srcName
		}
		if strings.TrimSpace(eff.KeyID) == "" && strings.TrimSpace(eff.KeyPath) == "" && !eff.HasKeyContent && strings.TrimSpace(eff.KeyContent) == "" && strings.TrimSpace(f.DefaultKeyID) != "" {
			eff.KeyID = strings.TrimSpace(f.DefaultKeyID)
			info.KeyFrom = srcName
			if eff.AuthType == "" || (eff.AuthType == AuthPassword && eff.Password == "" && !eff.HasPassword) {
				eff.AuthType = AuthKey
			}
		}
		if (eff.ProxyType == "" || eff.ProxyType == ProxyNone) && f.DefaultProxyType != "" && f.DefaultProxyType != ProxyNone {
			eff.ProxyType = f.DefaultProxyType
			eff.ProxyHost = f.DefaultProxyHost
			eff.ProxyPort = f.DefaultProxyPort
			eff.ProxyUser = f.DefaultProxyUser
			eff.ProxyPass = f.DefaultProxyPass
			eff.InheritedProxyFolderID = f.ID
			eff.HasProxyPass = f.HasDefaultProxyPass || f.DefaultProxyPass != ""
			eff.ProxyCommand = f.DefaultProxyCommand
			info.ProxyFrom = srcName
		}
		curID = strings.TrimSpace(f.ParentID)
	}
	return eff, info
}

// CollectFolderHostsRecursive 按当前树顺序递归收集指定文件夹及其全部子目录下的主机
func CollectFolderHostsRecursive(folderID string, folders []Folder, hosts []HostProfile) []HostProfile {
	childFolders := make(map[string][]Folder)
	for _, f := range folders {
		childFolders[f.ParentID] = append(childFolders[f.ParentID], f)
	}
	for pid := range childFolders {
		childFolders[pid] = SortFoldersSlice(childFolders[pid], TreeSortManual)
	}

	hostsByFolder := make(map[string][]HostProfile)
	for _, h := range hosts {
		hostsByFolder[h.FolderID] = append(hostsByFolder[h.FolderID], h)
	}
	for fid := range hostsByFolder {
		hostsByFolder[fid] = SortHostsSlice(hostsByFolder[fid], TreeSortManual, nil)
	}

	var out []HostProfile
	visited := make(map[string]bool)
	var walk func(fid string)
	walk = func(fid string) {
		if fid != "" {
			if visited[fid] {
				return
			}
			visited[fid] = true
		}
		out = append(out, hostsByFolder[fid]...)
		for _, sub := range childFolders[fid] {
			walk(sub.ID)
		}
	}
	walk(strings.TrimSpace(folderID))
	return out
}

// CompareNatural 按自然数字顺序比较字符串（例如 node2 < node10）
func CompareNatural(a, b string) int {
	if a == b {
		return 0
	}
	ra := []rune(a)
	rb := []rune(b)
	ia, ib := 0, 0
	for ia < len(ra) && ib < len(rb) {
		da := isASCIIDigit(ra[ia])
		db := isASCIIDigit(rb[ib])
		if da && db {
			startA := ia
			for ia < len(ra) && isASCIIDigit(ra[ia]) {
				ia++
			}
			startB := ib
			for ib < len(rb) && isASCIIDigit(rb[ib]) {
				ib++
			}
			nzA := startA
			for nzA < ia && ra[nzA] == '0' {
				nzA++
			}
			nzB := startB
			for nzB < ib && rb[nzB] == '0' {
				nzB++
			}
			lenA := ia - nzA
			lenB := ib - nzB
			if lenA != lenB {
				if lenA < lenB {
					return -1
				}
				return 1
			}
			for k := 0; k < lenA; k++ {
				if ra[nzA+k] != rb[nzB+k] {
					if ra[nzA+k] < rb[nzB+k] {
						return -1
					}
					return 1
				}
			}
			continue
		}
		la := unicode.ToLower(ra[ia])
		lb := unicode.ToLower(rb[ib])
		if la != lb {
			if la < lb {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	if ia < len(ra) {
		return 1
	}
	if ib < len(rb) {
		return -1
	}
	return strings.Compare(a, b)
}

func isASCIIDigit(r rune) bool {
	return r >= '0' && r <= '9'
}

// SortFoldersSlice 按指定排序模式返回文件夹的新排序切片（不修改原切片）
func SortFoldersSlice(folders []Folder, mode TreeSortMode) []Folder {
	out := append([]Folder(nil), folders...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch mode {
		case TreeSortNameAsc:
			if c := CompareNatural(a.Name, b.Name); c != 0 {
				return c < 0
			}
			return a.ID < b.ID
		case TreeSortNameDesc:
			if c := CompareNatural(a.Name, b.Name); c != 0 {
				return c > 0
			}
			return a.ID < b.ID
		case TreeSortRecent:
			if a.UpdatedAt != b.UpdatedAt {
				return a.UpdatedAt > b.UpdatedAt
			}
			if c := CompareNatural(a.Name, b.Name); c != 0 {
				return c < 0
			}
			return a.ID < b.ID
		case TreeSortOnline:
			if a.SortOrder != b.SortOrder {
				return a.SortOrder < b.SortOrder
			}
			if c := CompareNatural(a.Name, b.Name); c != 0 {
				return c < 0
			}
			return a.ID < b.ID
		default: // TreeSortManual
			if a.SortOrder != b.SortOrder {
				return a.SortOrder < b.SortOrder
			}
			if c := CompareNatural(a.Name, b.Name); c != 0 {
				return c < 0
			}
			return a.ID < b.ID
		}
	})
	return out
}

// SortHostsSlice 按指定排序模式返回主机的新排序切片（支持自然数字排序、最近使用与在线优先）
func SortHostsSlice(hosts []HostProfile, mode TreeSortMode, online map[string]bool) []HostProfile {
	out := append([]HostProfile(nil), hosts...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch mode {
		case TreeSortNameAsc:
			if c := CompareNatural(a.Name, b.Name); c != 0 {
				return c < 0
			}
			return a.ID < b.ID
		case TreeSortNameDesc:
			if c := CompareNatural(a.Name, b.Name); c != 0 {
				return c > 0
			}
			return a.ID < b.ID
		case TreeSortRecent:
			if a.LastUsedAt != b.LastUsedAt {
				return a.LastUsedAt > b.LastUsedAt
			}
			if c := CompareNatural(a.Name, b.Name); c != 0 {
				return c < 0
			}
			return a.ID < b.ID
		case TreeSortOnline:
			oa := online != nil && online[a.ID]
			ob := online != nil && online[b.ID]
			if oa != ob {
				return oa
			}
			if c := CompareNatural(a.Name, b.Name); c != 0 {
				return c < 0
			}
			return a.ID < b.ID
		default: // TreeSortManual
			if a.SortOrder != b.SortOrder {
				return a.SortOrder < b.SortOrder
			}
			if c := CompareNatural(a.Name, b.Name); c != 0 {
				return c < 0
			}
			return a.ID < b.ID
		}
	})
	return out
}

// MoveAndReorderFolder 单事务移动文件夹到目标父目录并规范化兄弟排序（10, 20, 30...）
func (s *Store) MoveAndReorderFolder(srcID, targetParentID, anchorID string, insertAfter bool) error {
	if s == nil || s.db == nil {
		return i18n.NewError("t_err_ssh_store_conn_nil", "SQLite connection cannot be nil", nil, nil)
	}
	srcID = strings.TrimSpace(srcID)
	targetParentID = strings.TrimSpace(targetParentID)
	anchorID = strings.TrimSpace(anchorID)
	if srcID == "" {
		return i18n.NewError("t_err_ssh_folder_not_found", "Source folder not found", nil, nil)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	folders, err := queryFolderTreeMetaTx(tx)
	if err != nil {
		return err
	}
	var srcFolder Folder
	foundSrc := false
	foundTarget := targetParentID == ""
	for _, f := range folders {
		if f.ID == srcID {
			srcFolder = f
			foundSrc = true
		}
		if targetParentID != "" && f.ID == targetParentID {
			foundTarget = true
		}
	}
	if !foundSrc {
		return i18n.NewError("t_err_ssh_folder_not_found", "Source folder not found", nil, nil)
	}
	if !foundTarget {
		return i18n.NewError("t_err_ssh_folder_parent_not_found", "Target parent folder not found", nil, nil)
	}
	if IsFolderCycle(srcID, targetParentID, folders) {
		return i18n.NewError("t_err_ssh_folder_cycle", "Circular folder hierarchy detected", nil, nil)
	}

	var targetSibs []Folder
	var oldSibs []Folder
	for _, f := range folders {
		if f.ID == srcID {
			continue
		}
		if f.ParentID == targetParentID {
			targetSibs = append(targetSibs, f)
		} else if f.ParentID == srcFolder.ParentID && srcFolder.ParentID != targetParentID {
			oldSibs = append(oldSibs, f)
		}
	}
	targetSibs = SortFoldersSlice(targetSibs, TreeSortManual)
	sibIDs := make([]string, len(targetSibs))
	for i, f := range targetSibs {
		sibIDs[i] = f.ID
	}
	ordered := insertIDAtAnchor(sibIDs, srcID, anchorID, insertAfter)

	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`UPDATE ssh_folders SET parent_id = ?, updated_at = ? WHERE id = ?`, targetParentID, now, srcID); err != nil {
		return err
	}
	for i, id := range ordered {
		if _, err := tx.Exec(`UPDATE ssh_folders SET sort_order = ? WHERE id = ?`, (i+1)*10, id); err != nil {
			return err
		}
	}
	if srcFolder.ParentID != targetParentID && len(oldSibs) > 0 {
		oldSibs = SortFoldersSlice(oldSibs, TreeSortManual)
		for i, f := range oldSibs {
			if _, err := tx.Exec(`UPDATE ssh_folders SET sort_order = ? WHERE id = ?`, (i+1)*10, f.ID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// MoveAndReorderHost 单事务移动主机到目标文件夹并规范化兄弟排序（10, 20, 30...）
func (s *Store) MoveAndReorderHost(srcID, targetFolderID, anchorID string, insertAfter bool) error {
	if s == nil || s.db == nil {
		return i18n.NewError("t_err_ssh_store_conn_nil", "SQLite connection cannot be nil", nil, nil)
	}
	srcID = strings.TrimSpace(srcID)
	targetFolderID = strings.TrimSpace(targetFolderID)
	anchorID = strings.TrimSpace(anchorID)
	if srcID == "" {
		return i18n.NewError("t_err_ssh_host_not_found", "Host not found", nil, nil)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if targetFolderID != "" {
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(1) FROM ssh_folders WHERE id = ?`, targetFolderID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return i18n.NewError("t_err_ssh_folder_not_found", "Target folder not found", nil, nil)
		}
	}

	var oldFolderID string
	err = tx.QueryRow(`SELECT folder_id FROM ssh_hosts WHERE id = ?`, srcID).Scan(&oldFolderID)
	if err == sql.ErrNoRows {
		return i18n.NewError("t_err_ssh_host_not_found", "Host not found", nil, nil)
	}
	if err != nil {
		return err
	}

	targetSibs, err := queryHostTreeMetaByFolderTx(tx, targetFolderID)
	if err != nil {
		return err
	}
	sibIDs := make([]string, 0, len(targetSibs))
	for _, h := range SortHostsSlice(targetSibs, TreeSortManual, nil) {
		if h.ID != srcID {
			sibIDs = append(sibIDs, h.ID)
		}
	}
	ordered := insertIDAtAnchor(sibIDs, srcID, anchorID, insertAfter)

	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`UPDATE ssh_hosts SET folder_id = ?, updated_at = ? WHERE id = ?`, targetFolderID, now, srcID); err != nil {
		return err
	}
	for i, id := range ordered {
		if _, err := tx.Exec(`UPDATE ssh_hosts SET sort_order = ? WHERE id = ?`, (i+1)*10, id); err != nil {
			return err
		}
	}
	if oldFolderID != targetFolderID {
		oldSibs, err := queryHostTreeMetaByFolderTx(tx, oldFolderID)
		if err != nil {
			return err
		}
		for i, h := range SortHostsSlice(oldSibs, TreeSortManual, nil) {
			if _, err := tx.Exec(`UPDATE ssh_hosts SET sort_order = ? WHERE id = ?`, (i+1)*10, h.ID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// MoveHostsToFolder 批量移动多台主机到目标文件夹并追加到末尾 sort_order
func (s *Store) MoveHostsToFolder(hostIDs []string, targetFolderID string) error {
	if s == nil || s.db == nil {
		return i18n.NewError("t_err_ssh_store_conn_nil", "SQLite connection cannot be nil", nil, nil)
	}
	uniqueIDs := dedupeNonEmptyStrings(hostIDs)
	if len(uniqueIDs) == 0 {
		return nil
	}
	targetFolderID = strings.TrimSpace(targetFolderID)

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if targetFolderID != "" {
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(1) FROM ssh_folders WHERE id = ?`, targetFolderID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return i18n.NewError("t_err_ssh_folder_not_found", "Target folder not found", nil, nil)
		}
	}

	movingSet := make(map[string]bool, len(uniqueIDs))
	for _, id := range uniqueIDs {
		movingSet[id] = true
	}

	// 记录受影响的旧目录并确认待移动主机存在
	oldFolders := make(map[string]bool)
	validIDs := make([]string, 0, len(uniqueIDs))
	for _, id := range uniqueIDs {
		var fid string
		err := tx.QueryRow(`SELECT folder_id FROM ssh_hosts WHERE id = ?`, id).Scan(&fid)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		validIDs = append(validIDs, id)
		if fid != targetFolderID {
			oldFolders[fid] = true
		}
	}
	if len(validIDs) == 0 {
		return nil
	}

	existingInTarget, err := queryHostTreeMetaByFolderTx(tx, targetFolderID)
	if err != nil {
		return err
	}
	ordered := make([]string, 0, len(existingInTarget)+len(validIDs))
	for _, h := range SortHostsSlice(existingInTarget, TreeSortManual, nil) {
		if !movingSet[h.ID] {
			ordered = append(ordered, h.ID)
		}
	}
	ordered = append(ordered, validIDs...)

	now := time.Now().UnixMilli()
	for _, id := range validIDs {
		if _, err := tx.Exec(`UPDATE ssh_hosts SET folder_id = ?, updated_at = ? WHERE id = ?`, targetFolderID, now, id); err != nil {
			return err
		}
	}
	for i, id := range ordered {
		if _, err := tx.Exec(`UPDATE ssh_hosts SET sort_order = ? WHERE id = ?`, (i+1)*10, id); err != nil {
			return err
		}
	}
	for oldFID := range oldFolders {
		rem, err := queryHostTreeMetaByFolderTx(tx, oldFID)
		if err != nil {
			return err
		}
		for i, h := range SortHostsSlice(rem, TreeSortManual, nil) {
			if _, err := tx.Exec(`UPDATE ssh_hosts SET sort_order = ? WHERE id = ?`, (i+1)*10, h.ID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// ApplyPermanentTreeSort 按指定排序策略将所有层级的文件夹与主机永久写回 sort_order
func (s *Store) ApplyPermanentTreeSort(mode TreeSortMode, onlineIDs ...map[string]bool) error {
	if s == nil || s.db == nil {
		return i18n.NewError("t_err_ssh_store_conn_nil", "SQLite connection cannot be nil", nil, nil)
	}
	var online map[string]bool
	if len(onlineIDs) > 0 {
		online = onlineIDs[0]
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	folders, err := queryFolderTreeMetaTx(tx)
	if err != nil {
		return err
	}
	foldersByParent := make(map[string][]Folder)
	for _, f := range folders {
		foldersByParent[f.ParentID] = append(foldersByParent[f.ParentID], f)
	}
	for _, group := range foldersByParent {
		sorted := SortFoldersSlice(group, mode)
		for i, f := range sorted {
			if _, err := tx.Exec(`UPDATE ssh_folders SET sort_order = ? WHERE id = ?`, (i+1)*10, f.ID); err != nil {
				return err
			}
		}
	}

	hosts, err := queryAllHostTreeMetaTx(tx)
	if err != nil {
		return err
	}
	hostsByFolder := make(map[string][]HostProfile)
	for _, h := range hosts {
		hostsByFolder[h.FolderID] = append(hostsByFolder[h.FolderID], h)
	}
	for _, group := range hostsByFolder {
		sorted := SortHostsSlice(group, mode, online)
		for i, h := range sorted {
			if _, err := tx.Exec(`UPDATE ssh_hosts SET sort_order = ? WHERE id = ?`, (i+1)*10, h.ID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// DuplicateHost 克隆完整主机（含加密凭据与协议配置），名称追加 " (Copy)" 并紧跟原主机重排同级
func (s *Store) DuplicateHost(hostID string) (HostProfile, error) {
	if s == nil || s.db == nil {
		return HostProfile{}, i18n.NewError("t_err_ssh_store_conn_nil", "SQLite connection cannot be nil", nil, nil)
	}
	orig, found, err := s.GetHost(strings.TrimSpace(hostID))
	if err != nil {
		return HostProfile{}, err
	}
	if !found {
		return HostProfile{}, i18n.NewError("t_err_ssh_host_not_found", "Host not found", nil, nil)
	}

	now := time.Now().UnixMilli()
	cloned := cloneHostStruct(orig, now)

	passEnc, err := ProtectSecret(cloned.Password)
	if err != nil {
		return HostProfile{}, err
	}
	keyContEnc, err := ProtectSecret(cloned.KeyContent)
	if err != nil {
		return HostProfile{}, err
	}
	passphrEnc, err := ProtectSecret(cloned.Passphrase)
	if err != nil {
		return HostProfile{}, err
	}
	totpEnc, err := ProtectSecret(cloned.TOTPSecret)
	if err != nil {
		return HostProfile{}, err
	}
	proxyPassEnc, err := ProtectSecret(cloned.ProxyPass)
	if err != nil {
		return HostProfile{}, err
	}
	tagsBytes, _ := json.Marshal(cloned.Tags)
	protoCfgBytes, _ := json.Marshal(cloned.ProtocolCfg)
	if len(protoCfgBytes) == 0 {
		protoCfgBytes = []byte("{}")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return HostProfile{}, err
	}
	defer func() { _ = tx.Rollback() }()

	sibs, err := queryHostTreeMetaByFolderTx(tx, orig.FolderID)
	if err != nil {
		return HostProfile{}, err
	}
	sibIDs := make([]string, 0, len(sibs))
	for _, h := range SortHostsSlice(sibs, TreeSortManual, nil) {
		sibIDs = append(sibIDs, h.ID)
	}
	ordered := insertIDAtAnchor(sibIDs, cloned.ID, orig.ID, true)
	for i, id := range ordered {
		if id == cloned.ID {
			cloned.SortOrder = (i + 1) * 10
			break
		}
	}

	_, err = tx.Exec(`
		INSERT INTO ssh_hosts(
			id, folder_id, name, protocol, host, port, username, auth_type,
			password_enc, key_id, key_path, key_content_enc, passphrase_enc, totp_secret_enc, env_tier, tmux_session,
			jump_host_id, proxy_type, proxy_host, proxy_port, proxy_user, proxy_pass_enc, proxy_command,
			keep_alive_sec, connect_timeout_sec, term_type, forward_agent, enable_x11, env_vars,
			startup_cmd, auto_macro_id, follow_sftp, pinned, inherit_folder_defaults, color, protocol_cfg_json,
			tags_json, notes, os_family,
			sort_order, last_used_at, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		cloned.ID, cloned.FolderID, cloned.Name, string(cloned.Protocol), cloned.Host, cloned.Port, cloned.User, string(cloned.AuthType),
		passEnc, cloned.KeyID, cloned.KeyPath, keyContEnc, passphrEnc, totpEnc, cloned.EnvTier, cloned.TmuxSession,
		cloned.JumpHostID, string(cloned.ProxyType), cloned.ProxyHost, cloned.ProxyPort, cloned.ProxyUser, proxyPassEnc, cloned.ProxyCommand,
		cloned.KeepAliveSec, cloned.ConnectTimeoutSec, cloned.TermType, boolToInt(cloned.ForwardAgent), boolToInt(cloned.EnableX11), cloned.EnvVars,
		cloned.StartupCmd, cloned.AutoMacroID, boolToInt(cloned.FollowSFTP), boolToInt(cloned.Pinned), boolToInt(cloned.InheritFolderDefaults), cloned.Color, string(protoCfgBytes),
		string(tagsBytes), cloned.Notes, cloned.OSFamily,
		cloned.SortOrder, cloned.LastUsedAt, cloned.CreatedAt, cloned.UpdatedAt,
	)
	if err != nil {
		return HostProfile{}, err
	}
	for i, id := range ordered {
		if _, err := tx.Exec(`UPDATE ssh_hosts SET sort_order = ? WHERE id = ?`, (i+1)*10, id); err != nil {
			return HostProfile{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return HostProfile{}, err
	}
	return cloned, nil
}

// --- 纯内存切片辅助函数（供 Demo 模式与无状态树演练使用） ---

// ReorderFoldersMemory 在内存中移动文件夹并规范化目标及原父级兄弟的 sort_order
func ReorderFoldersMemory(folders []Folder, srcID, targetParentID, anchorID string, insertAfter bool) ([]Folder, error) {
	srcID = strings.TrimSpace(srcID)
	targetParentID = strings.TrimSpace(targetParentID)
	anchorID = strings.TrimSpace(anchorID)
	if srcID == "" {
		return nil, i18n.NewError("t_err_ssh_folder_not_found", "Source folder not found", nil, nil)
	}
	out := append([]Folder(nil), folders...)
	srcIdx := -1
	foundTarget := targetParentID == ""
	for i, f := range out {
		if f.ID == srcID {
			srcIdx = i
		}
		if targetParentID != "" && f.ID == targetParentID {
			foundTarget = true
		}
	}
	if srcIdx < 0 {
		return nil, i18n.NewError("t_err_ssh_folder_not_found", "Source folder not found", nil, nil)
	}
	if !foundTarget {
		return nil, i18n.NewError("t_err_ssh_folder_parent_not_found", "Target parent folder not found", nil, nil)
	}
	if IsFolderCycle(srcID, targetParentID, out) {
		return nil, i18n.NewError("t_err_ssh_folder_cycle", "Circular folder hierarchy detected", nil, nil)
	}

	oldParentID := out[srcIdx].ParentID
	var targetSibs []Folder
	var oldSibs []Folder
	for _, f := range out {
		if f.ID == srcID {
			continue
		}
		if f.ParentID == targetParentID {
			targetSibs = append(targetSibs, f)
		} else if f.ParentID == oldParentID && oldParentID != targetParentID {
			oldSibs = append(oldSibs, f)
		}
	}
	targetSibs = SortFoldersSlice(targetSibs, TreeSortManual)
	sibIDs := make([]string, len(targetSibs))
	for i, f := range targetSibs {
		sibIDs[i] = f.ID
	}
	ordered := insertIDAtAnchor(sibIDs, srcID, anchorID, insertAfter)
	orderMap := make(map[string]int, len(ordered)+len(oldSibs))
	for i, id := range ordered {
		orderMap[id] = (i + 1) * 10
	}
	if oldParentID != targetParentID {
		for i, f := range SortFoldersSlice(oldSibs, TreeSortManual) {
			orderMap[f.ID] = (i + 1) * 10
		}
	}
	now := time.Now().UnixMilli()
	out[srcIdx].ParentID = targetParentID
	out[srcIdx].UpdatedAt = now
	for i := range out {
		if ord, ok := orderMap[out[i].ID]; ok {
			out[i].SortOrder = ord
		}
	}
	return out, nil
}

// ReorderHostsMemory 在内存中移动主机并规范化目标及原目录兄弟的 sort_order
func ReorderHostsMemory(hosts []HostProfile, srcID, targetFolderID, anchorID string, insertAfter bool) ([]HostProfile, error) {
	srcID = strings.TrimSpace(srcID)
	targetFolderID = strings.TrimSpace(targetFolderID)
	anchorID = strings.TrimSpace(anchorID)
	if srcID == "" {
		return nil, i18n.NewError("t_err_ssh_host_not_found", "Host not found", nil, nil)
	}
	out := append([]HostProfile(nil), hosts...)
	srcIdx := -1
	for i, h := range out {
		if h.ID == srcID {
			srcIdx = i
			break
		}
	}
	if srcIdx < 0 {
		return nil, i18n.NewError("t_err_ssh_host_not_found", "Host not found", nil, nil)
	}

	oldFolderID := out[srcIdx].FolderID
	var targetSibs []HostProfile
	var oldSibs []HostProfile
	for _, h := range out {
		if h.ID == srcID {
			continue
		}
		if h.FolderID == targetFolderID {
			targetSibs = append(targetSibs, h)
		} else if h.FolderID == oldFolderID && oldFolderID != targetFolderID {
			oldSibs = append(oldSibs, h)
		}
	}
	targetSibs = SortHostsSlice(targetSibs, TreeSortManual, nil)
	sibIDs := make([]string, len(targetSibs))
	for i, h := range targetSibs {
		sibIDs[i] = h.ID
	}
	ordered := insertIDAtAnchor(sibIDs, srcID, anchorID, insertAfter)
	orderMap := make(map[string]int, len(ordered)+len(oldSibs))
	for i, id := range ordered {
		orderMap[id] = (i + 1) * 10
	}
	if oldFolderID != targetFolderID {
		for i, h := range SortHostsSlice(oldSibs, TreeSortManual, nil) {
			orderMap[h.ID] = (i + 1) * 10
		}
	}
	now := time.Now().UnixMilli()
	out[srcIdx].FolderID = targetFolderID
	out[srcIdx].UpdatedAt = now
	for i := range out {
		if ord, ok := orderMap[out[i].ID]; ok {
			out[i].SortOrder = ord
		}
	}
	return out, nil
}

// MoveHostsToFolderMemory 在内存中批量移动多台主机到目标文件夹并追加到末尾 sort_order
func MoveHostsToFolderMemory(hosts []HostProfile, hostIDs []string, targetFolderID string) []HostProfile {
	out := append([]HostProfile(nil), hosts...)
	uniqueIDs := dedupeNonEmptyStrings(hostIDs)
	if len(uniqueIDs) == 0 {
		return out
	}
	targetFolderID = strings.TrimSpace(targetFolderID)
	movingSet := make(map[string]bool, len(uniqueIDs))
	for _, id := range uniqueIDs {
		movingSet[id] = true
	}

	indexByID := make(map[string]int, len(out))
	for i, h := range out {
		indexByID[h.ID] = i
	}
	oldFolders := make(map[string]bool)
	validIDs := make([]string, 0, len(uniqueIDs))
	for _, id := range uniqueIDs {
		if idx, ok := indexByID[id]; ok {
			validIDs = append(validIDs, id)
			if out[idx].FolderID != targetFolderID {
				oldFolders[out[idx].FolderID] = true
			}
		}
	}
	if len(validIDs) == 0 {
		return out
	}

	var keepTarget []HostProfile
	for _, h := range out {
		if h.FolderID == targetFolderID && !movingSet[h.ID] {
			keepTarget = append(keepTarget, h)
		}
	}
	ordered := make([]string, 0, len(keepTarget)+len(validIDs))
	for _, h := range SortHostsSlice(keepTarget, TreeSortManual, nil) {
		ordered = append(ordered, h.ID)
	}
	ordered = append(ordered, validIDs...)

	now := time.Now().UnixMilli()
	for _, id := range validIDs {
		idx := indexByID[id]
		out[idx].FolderID = targetFolderID
		out[idx].UpdatedAt = now
	}
	for i, id := range ordered {
		out[indexByID[id]].SortOrder = (i + 1) * 10
	}
	for oldFID := range oldFolders {
		var rem []HostProfile
		for _, h := range out {
			if h.FolderID == oldFID {
				rem = append(rem, h)
			}
		}
		for i, h := range SortHostsSlice(rem, TreeSortManual, nil) {
			out[indexByID[h.ID]].SortOrder = (i + 1) * 10
		}
	}
	return out
}

// DuplicateHostMemory 在内存中克隆指定主机并紧跟原主机重排同级 sort_order
func DuplicateHostMemory(hosts []HostProfile, hostID string) ([]HostProfile, HostProfile, error) {
	hostID = strings.TrimSpace(hostID)
	origIdx := -1
	for i, h := range hosts {
		if h.ID == hostID {
			origIdx = i
			break
		}
	}
	if origIdx < 0 {
		return nil, HostProfile{}, i18n.NewError("t_err_ssh_host_not_found", "Host not found", nil, nil)
	}
	orig := hosts[origIdx]
	cloned := cloneHostStruct(orig, time.Now().UnixMilli())

	var sibs []HostProfile
	for _, h := range hosts {
		if h.FolderID == orig.FolderID {
			sibs = append(sibs, h)
		}
	}
	sibs = SortHostsSlice(sibs, TreeSortManual, nil)
	sibIDs := make([]string, len(sibs))
	for i, h := range sibs {
		sibIDs[i] = h.ID
	}
	ordered := insertIDAtAnchor(sibIDs, cloned.ID, orig.ID, true)
	orderMap := make(map[string]int, len(ordered))
	for i, id := range ordered {
		orderMap[id] = (i + 1) * 10
	}
	cloned.SortOrder = orderMap[cloned.ID]

	out := make([]HostProfile, 0, len(hosts)+1)
	out = append(out, hosts...)
	out = append(out, cloned)
	for i := range out {
		if ord, ok := orderMap[out[i].ID]; ok {
			out[i].SortOrder = ord
		}
	}
	return out, cloned, nil
}

// DeleteFolderMemory 在内存中删除指定文件夹，并将其子文件夹与主机安全提升至其父级
func DeleteFolderMemory(folders []Folder, hosts []HostProfile, folderID string) ([]Folder, []HostProfile) {
	folderID = strings.TrimSpace(folderID)
	parentID := ""
	found := false
	for _, f := range folders {
		if f.ID == folderID {
			parentID = f.ParentID
			found = true
			break
		}
	}
	if !found {
		return append([]Folder(nil), folders...), append([]HostProfile(nil), hosts...)
	}
	newFolders := make([]Folder, 0, len(folders)-1)
	for _, f := range folders {
		if f.ID == folderID {
			continue
		}
		if f.ParentID == folderID {
			f.ParentID = parentID
		}
		newFolders = append(newFolders, f)
	}
	newHosts := make([]HostProfile, len(hosts))
	for i, h := range hosts {
		if h.FolderID == folderID {
			h.FolderID = parentID
		}
		newHosts[i] = h
	}
	return newFolders, newHosts
}

// CollectFoldersAndHostsForDelete 递归展开待删除分组及其全部子分组，并收集其下所有主机及显式选中的主机（防环且去重）。
func CollectFoldersAndHostsForDelete(folders []Folder, hosts []HostProfile, folderIDs, hostIDs []string) (allFolderIDs []string, allHostIDs []string) {
	if len(folderIDs) == 0 && len(hostIDs) == 0 {
		return nil, nil
	}
	folderExists := make(map[string]bool, len(folders))
	children := make(map[string][]string, len(folders))
	for _, f := range folders {
		if f.ID == "" {
			continue
		}
		folderExists[f.ID] = true
		if f.ParentID != "" {
			children[f.ParentID] = append(children[f.ParentID], f.ID)
		}
	}

	folderSet := make(map[string]bool, len(folderIDs))
	queue := make([]string, 0, len(folderIDs))
	for _, rawID := range folderIDs {
		id := strings.TrimSpace(rawID)
		if id == "" || !folderExists[id] || folderSet[id] {
			continue
		}
		folderSet[id] = true
		allFolderIDs = append(allFolderIDs, id)
		queue = append(queue, id)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, childID := range children[cur] {
			if !folderSet[childID] {
				folderSet[childID] = true
				allFolderIDs = append(allFolderIDs, childID)
				queue = append(queue, childID)
			}
		}
	}

	explicitHostSet := make(map[string]bool, len(hostIDs))
	for _, rawID := range hostIDs {
		if id := strings.TrimSpace(rawID); id != "" {
			explicitHostSet[id] = true
		}
	}
	hostAdded := make(map[string]bool, len(explicitHostSet))
	for _, h := range hosts {
		if h.ID == "" || hostAdded[h.ID] {
			continue
		}
		if folderSet[h.FolderID] || explicitHostSet[h.ID] {
			hostAdded[h.ID] = true
			allHostIDs = append(allHostIDs, h.ID)
		}
	}
	return allFolderIDs, allHostIDs
}

// DeleteFoldersAndHostsMemory 在内存中批量删除指定分组（含全部子分组与主机）及显式主机，并清理悬空跳板机引用。
func DeleteFoldersAndHostsMemory(folders []Folder, hosts []HostProfile, folderIDs, hostIDs []string) (nextFolders []Folder, nextHosts []HostProfile, deletedFolders int, deletedHosts int) {
	delFolderIDs, delHostIDs := CollectFoldersAndHostsForDelete(folders, hosts, folderIDs, hostIDs)
	if len(delFolderIDs) == 0 && len(delHostIDs) == 0 {
		return append([]Folder(nil), folders...), append([]HostProfile(nil), hosts...), 0, 0
	}
	delF := make(map[string]bool, len(delFolderIDs))
	for _, id := range delFolderIDs {
		delF[id] = true
	}
	delH := make(map[string]bool, len(delHostIDs))
	for _, id := range delHostIDs {
		delH[id] = true
	}
	nextFolders = make([]Folder, 0, len(folders)-len(delF))
	for _, f := range folders {
		if delF[f.ID] {
			continue
		}
		if delH[f.DefaultJumpHostID] {
			f.DefaultJumpHostID = ""
		}
		nextFolders = append(nextFolders, f)
	}
	nextHosts = make([]HostProfile, 0, len(hosts)-len(delH))
	for _, h := range hosts {
		if delH[h.ID] {
			continue
		}
		if delH[h.JumpHostID] {
			h.JumpHostID = ""
		}
		nextHosts = append(nextHosts, h)
	}
	return nextFolders, nextHosts, len(delFolderIDs), len(delHostIDs)
}

// DeleteFoldersAndHosts 在单事务内批量删除指定分组（递归含全部子分组及其下主机）与显式选中的主机，
// 并一并清理关联的端口转发规则、SFTP 书签和跳板机引用。
func (s *Store) DeleteFoldersAndHosts(folderIDs, hostIDs []string) (deletedFolders int, deletedHosts int, err error) {
	if s == nil || s.db == nil {
		return 0, 0, i18n.NewError("t_err_ssh_store_conn_nil", "SQLite connection cannot be nil", nil, nil)
	}
	if len(folderIDs) == 0 && len(hostIDs) == 0 {
		return 0, 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	allFolders, err := queryFolderTreeMetaTx(tx)
	if err != nil {
		return 0, 0, err
	}
	allHosts, err := queryAllHostTreeMetaTx(tx)
	if err != nil {
		return 0, 0, err
	}
	delFolderIDs, delHostIDs := CollectFoldersAndHostsForDelete(allFolders, allHosts, folderIDs, hostIDs)
	if len(delFolderIDs) == 0 && len(delHostIDs) == 0 {
		return 0, 0, nil
	}

	if len(delHostIDs) > 0 {
		if err := execSQLInChunks(tx, `UPDATE ssh_hosts SET jump_host_id = '' WHERE jump_host_id IN `, delHostIDs); err != nil {
			return 0, 0, err
		}
		if err := execSQLInChunks(tx, `UPDATE ssh_folders SET default_jump_host_id = '' WHERE default_jump_host_id IN `, delHostIDs); err != nil {
			return 0, 0, err
		}
		if err := execSQLInChunks(tx, `DELETE FROM ssh_tunnels WHERE host_id IN `, delHostIDs); err != nil {
			return 0, 0, err
		}
		if err := execSQLInChunks(tx, `DELETE FROM ssh_sftp_bookmarks WHERE host_id IN `, delHostIDs); err != nil {
			return 0, 0, err
		}
		if err := execSQLInChunks(tx, `DELETE FROM ssh_hosts WHERE id IN `, delHostIDs); err != nil {
			return 0, 0, err
		}
	}
	if len(delFolderIDs) > 0 {
		if err := execSQLInChunks(tx, `DELETE FROM ssh_folders WHERE id IN `, delFolderIDs); err != nil {
			return 0, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return len(delFolderIDs), len(delHostIDs), nil
}

func execSQLInChunks(tx *sql.Tx, prefix string, ids []string) error {
	const chunkSize = 400
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		args := make([]any, len(chunk))
		var sb strings.Builder
		sb.Grow(len(prefix) + len(chunk)*2 + 2)
		sb.WriteString(prefix)
		sb.WriteByte('(')
		for i, id := range chunk {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteByte('?')
			args[i] = id
		}
		sb.WriteByte(')')
		if _, err := tx.Exec(sb.String(), args...); err != nil {
			return err
		}
	}
	return nil
}

// --- 内部辅助函数 ---

func queryFolderTreeMetaTx(tx *sql.Tx) ([]Folder, error) {
	rows, err := tx.Query(`SELECT id, parent_id, name, sort_order, updated_at FROM ssh_folders`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Folder
	for rows.Next() {
		var f Folder
		if err := rows.Scan(&f.ID, &f.ParentID, &f.Name, &f.SortOrder, &f.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func queryHostTreeMetaByFolderTx(tx *sql.Tx, folderID string) ([]HostProfile, error) {
	rows, err := tx.Query(`SELECT id, folder_id, name, sort_order, last_used_at FROM ssh_hosts WHERE folder_id = ?`, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HostProfile
	for rows.Next() {
		var h HostProfile
		if err := rows.Scan(&h.ID, &h.FolderID, &h.Name, &h.SortOrder, &h.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func queryAllHostTreeMetaTx(tx *sql.Tx) ([]HostProfile, error) {
	rows, err := tx.Query(`SELECT id, folder_id, name, sort_order, last_used_at FROM ssh_hosts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HostProfile
	for rows.Next() {
		var h HostProfile
		if err := rows.Scan(&h.ID, &h.FolderID, &h.Name, &h.SortOrder, &h.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func insertIDAtAnchor(siblings []string, srcID, anchorID string, insertAfter bool) []string {
	res := make([]string, 0, len(siblings)+1)
	if anchorID == "" || anchorID == srcID {
		res = append(res, siblings...)
		res = append(res, srcID)
		return res
	}
	inserted := false
	for _, id := range siblings {
		if id == anchorID {
			if insertAfter {
				res = append(res, id, srcID)
			} else {
				res = append(res, srcID, id)
			}
			inserted = true
		} else {
			res = append(res, id)
		}
	}
	if !inserted {
		res = append(res, srcID)
	}
	return res
}

func dedupeNonEmptyStrings(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, it := range items {
		s := strings.TrimSpace(it)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func cloneProtocolConfig(cfg ProtocolConfig) ProtocolConfig {
	out := ProtocolConfig{}
	if cfg.Serial != nil {
		cp := *cfg.Serial
		out.Serial = &cp
	}
	if cfg.RDP != nil {
		cp := *cfg.RDP
		out.RDP = &cp
	}
	if cfg.Exec != nil {
		cp := *cfg.Exec
		out.Exec = &cp
	}
	return out
}

func cloneHostStruct(orig HostProfile, now int64) HostProfile {
	cloned := orig
	cloned.ID = "ssh-" + uuid.NewString()[:8]
	cloned.Name = orig.Name + " (Copy)"
	cloned.Protocol = orig.EffectiveProtocol()
	cloned.ProtocolCfg = cloneProtocolConfig(orig.ProtocolCfg)
	if orig.Tags != nil {
		cloned.Tags = append([]string(nil), orig.Tags...)
	}
	cloned.LastUsedAt = 0
	cloned.CreatedAt = now
	cloned.UpdatedAt = now
	return cloned
}
