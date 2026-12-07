//go:build !mygo_noinspector

package host

import (
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"agent_deck/internal/kit/devnet"
)

const devNetCacheRefreshInterval = 250 * time.Millisecond

// DevNetPanelView holds a memoized, filtered view of captured devnet entries for one render frame.
type DevNetPanelView struct {
	Stats         devnet.Stats
	TotalAll      int
	Filtered      []devnet.Entry
	SanitizedURLs []string
	MaxMs         float64
}

// DevNetPanelCache memoizes devnet.StatsSummary, devnet.Snapshot, filtering, URL sanitization,
// and detail tab formatting across frames so the DevTools Network dock stays zero-churn on idle frames.
type DevNetPanelCache struct {
	statsDirty atomic.Bool
	snapDirty  atomic.Bool
	subscribed atomic.Bool

	statsLoaded bool
	statsAt     time.Time
	stats       devnet.Stats

	snapLoaded bool
	snapAt     time.Time
	snapRev    uint64
	all        []devnet.Entry

	filterRev     uint64
	filterQuery   string
	filterErrors  bool
	filterReveal  bool
	filtered      []devnet.Entry
	sanitizedURLs []string
	maxMs         float64

	detailRev    uint64
	detailID     uint64
	detailTab    int
	detailReveal bool
	detailEmpty  string
	detailText   string
}

// SetSubscribed records whether a live devnet.Subscribe callback is wired to call MarkDirty.
func (c *DevNetPanelCache) SetSubscribed(on bool) {
	c.subscribed.Store(on)
	c.MarkDirty()
}

// MarkDirty flags both stats and snapshot caches to refresh from devnet on the next render frame.
func (c *DevNetPanelCache) MarkDirty() {
	c.statsDirty.Store(true)
	c.snapDirty.Store(true)
}

// Stats returns cached devnet statistics, refreshing immediately when dirty or periodically when unsubscribed.
func (c *DevNetPanelCache) Stats() devnet.Stats {
	now := time.Now()
	need := !c.statsLoaded || c.statsDirty.Swap(false) || (!c.subscribed.Load() && now.Sub(c.statsAt) >= devNetCacheRefreshInterval)
	if need {
		next := devnet.StatsSummary()
		if c.statsLoaded && next != c.stats {
			c.snapDirty.Store(true)
		}
		c.stats = next
		c.statsAt = now
		c.statsLoaded = true
	}
	return c.stats
}

// View returns memoized filtered entries, sanitized URLs, and timing scale for the Network panel.
func (c *DevNetPanelCache) View(query string, onlyErrors, revealSecrets bool) DevNetPanelView {
	now := time.Now()
	needSnap := !c.snapLoaded || c.snapDirty.Swap(false)
	if !needSnap && !c.subscribed.Load() && now.Sub(c.snapAt) >= devNetCacheRefreshInterval {
		st := devnet.StatsSummary()
		if !c.statsLoaded || st != c.stats || st.Pending > 0 {
			c.stats = st
			c.statsAt = now
			c.statsLoaded = true
			needSnap = true
		}
	}
	if needSnap {
		c.statsDirty.Store(false)
		c.stats = devnet.StatsSummary()
		c.statsAt = now
		c.statsLoaded = true
		c.all = devnet.Snapshot()
		c.snapAt = now
		c.snapLoaded = true
		c.snapRev++
	}

	q := strings.ToLower(strings.TrimSpace(query))
	if c.filterRev != c.snapRev || c.filterQuery != q || c.filterErrors != onlyErrors || c.filterReveal != revealSecrets {
		filtered := make([]devnet.Entry, 0, len(c.all))
		urls := make([]string, 0, len(c.all))
		maxMs := 1.0
		for _, e := range c.all {
			if onlyErrors && !e.IsError() {
				continue
			}
			if q != "" && !devNetEntryMatchesQuery(e, q) {
				continue
			}
			filtered = append(filtered, e)
			urls = append(urls, devnet.SanitizeURL(e.URL, revealSecrets))
			if e.Timing.TotalMs > maxMs {
				maxMs = e.Timing.TotalMs
			}
		}
		c.filtered = filtered
		c.sanitizedURLs = urls
		c.maxMs = maxMs
		c.filterRev = c.snapRev
		c.filterQuery = q
		c.filterErrors = onlyErrors
		c.filterReveal = revealSecrets
	}

	return DevNetPanelView{
		Stats:         c.stats,
		TotalAll:      len(c.all),
		Filtered:      c.filtered,
		SanitizedURLs: c.sanitizedURLs,
		MaxMs:         c.maxMs,
	}
}

// FormatDetail returns memoized formatted text for the active detail tab of entry e.
func (c *DevNetPanelCache) FormatDetail(e devnet.Entry, tab int, revealSecrets bool, emptyText string) string {
	if c.detailRev == c.snapRev && c.detailID == e.ID && c.detailTab == tab && c.detailReveal == revealSecrets && c.detailEmpty == emptyText {
		return c.detailText
	}
	c.detailText = devnet.FormatDetailTab(e, tab, revealSecrets, emptyText)
	c.detailRev = c.snapRev
	c.detailID = e.ID
	c.detailTab = tab
	c.detailReveal = revealSecrets
	c.detailEmpty = emptyText
	return c.detailText
}

func devNetEntryMatchesQuery(e devnet.Entry, lowerQ string) bool {
	if strings.Contains(strings.ToLower(e.URL), lowerQ) ||
		strings.Contains(strings.ToLower(e.Method), lowerQ) ||
		strings.Contains(strings.ToLower(e.Source), lowerQ) ||
		strings.Contains(strings.ToLower(e.Error), lowerQ) {
		return true
	}
	if e.StatusCode > 0 && strings.Contains(strconv.Itoa(e.StatusCode), lowerQ) {
		return true
	}
	return false
}
