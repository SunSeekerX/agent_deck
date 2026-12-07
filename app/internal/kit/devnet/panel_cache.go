package devnet

import (
	"strconv"
	"strings"
)

// PanelRow 保存网络调试面板单行展示的条目及其已脱敏 URL，避免每帧重复解析 URL。
type PanelRow struct {
	Entry      Entry
	DisplayURL string
}

// PanelView 表示网络调试面板单帧可直接消费的缓存列表与选中状态快照。
type PanelView struct {
	Total      int
	Rows       []PanelRow
	MaxMs      float64
	Selected   *Entry
	SelectedID uint64
}

// PanelCache 缓存开发态网络面板的过滤列表、脱敏 URL 与详情页签格式化文本；
// 仅在捕获库版本号或视图筛选/选中参数变化时重新计算，使未变化帧零克隆、零正则/JSON 格式化。
type PanelCache struct {
	listValid   bool
	listVersion uint64
	listQuery   string
	listOnlyErr bool
	listReveal  bool
	total       int
	rows        []PanelRow
	maxMs       float64

	detailValid   bool
	detailVersion uint64
	detailID      uint64
	detailTab     int
	detailReveal  bool
	detailEmpty   string
	detailText    string
}

// Sync 按当前存储版本号与筛选参数返回缓存的过滤行切片及选中条目。
func (c *PanelCache) Sync(query string, onlyErrors, revealSecrets bool, selectedID uint64) PanelView {
	ver := Version()
	normQuery := strings.ToLower(strings.TrimSpace(query))

	if !c.listValid ||
		c.listVersion != ver ||
		c.listQuery != normQuery ||
		c.listOnlyErr != onlyErrors ||
		c.listReveal != revealSecrets {
		all := Snapshot()
		rows := make([]PanelRow, 0, len(all))
		maxMs := 1.0
		var hay strings.Builder
		for _, e := range all {
			if onlyErrors && !e.IsError() {
				continue
			}
			if normQuery != "" {
				hay.Reset()
				hay.WriteString(e.Source)
				hay.WriteByte(' ')
				hay.WriteString(e.Method)
				hay.WriteByte(' ')
				hay.WriteString(e.URL)
				hay.WriteByte(' ')
				hay.WriteString(strconv.Itoa(e.StatusCode))
				hay.WriteByte(' ')
				hay.WriteString(e.Error)
				if !strings.Contains(strings.ToLower(hay.String()), normQuery) {
					continue
				}
			}
			if e.Timing.TotalMs > maxMs {
				maxMs = e.Timing.TotalMs
			}
			rows = append(rows, PanelRow{
				Entry:      e,
				DisplayURL: SanitizeURL(e.URL, revealSecrets),
			})
		}
		c.listValid = true
		c.listVersion = ver
		c.listQuery = normQuery
		c.listOnlyErr = onlyErrors
		c.listReveal = revealSecrets
		c.total = len(all)
		c.rows = rows
		c.maxMs = maxMs
	}

	var sel *Entry
	outSelectedID := selectedID
	for i := range c.rows {
		if c.rows[i].Entry.ID == selectedID {
			sel = &c.rows[i].Entry
			break
		}
	}
	if sel == nil && len(c.rows) > 0 {
		sel = &c.rows[0].Entry
		outSelectedID = c.rows[0].Entry.ID
	}

	return PanelView{
		Total:      c.total,
		Rows:       c.rows,
		MaxMs:      c.maxMs,
		Selected:   sel,
		SelectedID: outSelectedID,
	}
}

// DetailText 返回缓存的详情页签文本，仅在版本、选中条目、页签、脱敏开关或空态文案变化时重新格式化。
func (c *PanelCache) DetailText(e Entry, tab int, revealSecrets bool, emptyText string) string {
	ver := Version()
	if c.detailValid &&
		c.detailVersion == ver &&
		c.detailID == e.ID &&
		c.detailTab == tab &&
		c.detailReveal == revealSecrets &&
		c.detailEmpty == emptyText {
		return c.detailText
	}
	text := FormatDetailTab(e, tab, revealSecrets, emptyText)
	c.detailValid = true
	c.detailVersion = ver
	c.detailID = e.ID
	c.detailTab = tab
	c.detailReveal = revealSecrets
	c.detailEmpty = emptyText
	c.detailText = text
	return text
}

// Reset 清空所有列表与详情缓存。
func (c *PanelCache) Reset() {
	*c = PanelCache{}
}
