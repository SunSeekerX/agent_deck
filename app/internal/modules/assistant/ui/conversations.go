package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/assistant"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

type chatState struct {
	threadID         string
	search           string
	rename           string
	hideHistory      bool
	railTab          int // 0 = conversations, 1 = schedules
	renaming         bool
	sending          bool
	compacting       bool
	planMode         bool
	todoExpanded     bool
	teamExpanded     bool
	permMode         assistant.PermissionMode
	reasoning        assistant.ReasoningLevel
	allowCLI         bool
	editingTurnID    string
	calendarTurn     string
	calendarTime     string
	activeSkill      *assistant.SkillRef
	slashSelIdx      int
	slashDismissed   bool
	mentionSelIdx    int
	mentionDismissed bool
	btwOpen          bool
	btwLoading       bool
	btwQuestion      string
	btwAnswer        string
	btwError         string
	btwSerial        uint64
	inlinePanel      string

	confirmingProposals map[string]bool
	approvedModelSwitch map[string]string
	expandedScopes      map[string]bool
	chatDraft           assistant.Request
	draftEngineExplicit bool
	blankDraftExplicit  bool
	steering            bool
	drafts              map[string]assistant.Request
	draftSkills         map[string]*assistant.SkillRef
	chatData            assistant.ChatSnapshot
	matched             []assistant.Conversation
	liveTurns           map[string]assistant.LiveTurnState
	thinkOpen           map[string]bool
	stepOpen            map[string]bool
	searchInputRef      *ui.TextInputElement
	composerFocus       func()
	cancelSearch        context.CancelFunc
	searchSerial        uint64
}

func (m *Module) effectivePermMode() assistant.PermissionMode {
	if m.settingsCorrupt {
		return assistant.PermSafe
	}
	if m.permMode == "" {
		return assistant.PermAuto
	}
	return m.permMode
}

func normalizeArtifactRefKey(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(trimmed)
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

// syncDraftArtifactRefs publishes an immutable snapshot of all file and image
// paths currently referenced by UI drafts (m.chatDraft + m.drafts).
// Must ONLY be called on the UI main thread.
func (m *Module) syncDraftArtifactRefs() {
	var refs map[string]bool
	add := func(paths []string) {
		for _, raw := range paths {
			if key := normalizeArtifactRefKey(raw); key != "" {
				if refs == nil {
					refs = make(map[string]bool)
				}
				refs[key] = true
			}
		}
	}
	add(m.chatDraft.Paths)
	add(m.chatDraft.ImagePaths)
	for _, d := range m.drafts {
		add(d.Paths)
		add(d.ImagePaths)
	}
	if refs == nil {
		m.draftArtifactRefs.Store(nil)
		return
	}
	m.draftArtifactRefs.Store(&refs)
}

// collectExternalArtifactRefs returns normalized paths currently referenced
// outside Chats (active scheduled tasks + UI composer drafts). Safe to invoke
// from background Chats cleanup goroutines.
func (m *Module) collectExternalArtifactRefs() map[string]bool {
	refs := make(map[string]bool)
	add := func(paths []string) {
		for _, raw := range paths {
			if key := normalizeArtifactRefKey(raw); key != "" {
				refs[key] = true
			}
		}
	}
	if svc := m.svc(); svc != nil {
		for _, t := range svc.Snapshot().Tasks {
			add(t.Request.Paths)
			add(t.Request.ImagePaths)
		}
	}
	if ptr := m.draftArtifactRefs.Load(); ptr != nil {
		for k, active := range *ptr {
			if active {
				refs[k] = true
			}
		}
	}
	return refs
}

func receiptErrorText(r assistant.Receipt) string {
	if r.SourceRevoked {
		return tr("error_source_revoked")
	}
	return errorCodeText(r.Error)
}

func errorCodeText(code string) string {
	c := strings.TrimSpace(code)
	if c == "" {
		return ""
	}
	switch assistant.Fault(c) {
	case assistant.ErrChatFull:
		return tr("chat_blocked")
	case assistant.ErrModelChanged:
		return tr("model_switch_notice")
	}
	if txt := i18n.Lookup("t_assistant_error_"+c, ""); txt != "" {
		return txt
	}
	return tr("error_" + string(assistant.ErrInvalid))
}

func (m *Module) resetChats() {
	if m.cancelSearch != nil {
		m.cancelSearch()
		m.cancelSearch = nil
	}
	def := assistant.DefaultSettings()
	m.threadID, m.search, m.rename, m.editingTurnID, m.calendarTurn = "", "", "", "", ""
	m.railTab = 0
	if m.settingsCorrupt {
		m.permMode = assistant.PermSafe
	} else {
		m.permMode = def.PermissionMode
	}
	m.reasoning = def.Reasoning
	m.allowCLI = def.CLIDelegateEnabled()
	m.planMode = false
	m.todoExpanded = true
	m.teamExpanded = false
	m.compacting = false
	m.activeSkill = nil
	m.slashSelIdx = 0
	m.slashDismissed = false
	m.mentionSelIdx = 0
	m.mentionDismissed = false
	m.btwOpen = false
	m.btwLoading = false
	m.btwQuestion = ""
	m.btwAnswer = ""
	m.btwError = ""
	m.btwSerial++
	m.inlinePanel = ""
	m.confirmingProposals = nil
	m.approvedModelSwitch = nil
	m.expandedScopes = nil
	m.chatDraft = assistant.Request{}
	m.draftEngineExplicit = false
	m.blankDraftExplicit = false
	m.drafts = nil
	m.draftSkills = nil
	m.syncDraftArtifactRefs()
	m.chatData = assistant.ChatSnapshot{}
	m.matched = nil
	m.liveTurns = nil
	m.ctxStatsValid = false
	m.setChatPendingAttention(false)
	m.thinkOpen = nil
	m.stepOpen = nil
	m.renaming, m.sending = false, false
	m.searchSerial++
}

func (m *Module) chats() *assistant.Chats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.book
}

func (m *Module) trackLiveThread(threadID string) {
	if threadID == "" {
		return
	}
	m.mu.Lock()
	if m.trackedLive == nil {
		m.trackedLive = make(map[string]struct{}, 4)
	}
	m.trackedLive[threadID] = struct{}{}
	m.mu.Unlock()
}

func (m *Module) snapshotTrackedLiveIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.trackedLive) == 0 {
		return nil
	}
	ids := make([]string, 0, len(m.trackedLive))
	for id := range m.trackedLive {
		ids = append(ids, id)
	}
	return ids
}

func (m *Module) untrackLiveThread(threadID string) {
	m.mu.Lock()
	delete(m.trackedLive, threadID)
	m.mu.Unlock()
}

// startChats opens conversation history lazily when the Harness view is first shown.
func (m *Module) startChats() {
	if !m.opened {
		return
	}
	m.mu.Lock()
	ctx := m.ctx
	if ctx == nil || ctx.Err() != nil || m.book != nil || m.loadingChats {
		m.mu.Unlock()
		return
	}
	m.loadingChats = true
	m.workers.Add(1)
	m.mu.Unlock()

	dir := m.h.DataDir()
	go func() {
		defer m.workers.Done()
		book, err := assistant.OpenChats(ctx, dir, m.rt)
		m.mu.Lock()
		m.loadingChats = false
		if ctx.Err() != nil {
			m.mu.Unlock()
			return
		}
		if err != nil {
			m.mu.Unlock()
			m.h.UpdateUI(func() {
				if ctx.Err() == nil {
					m.problem = tr("error_store")
					m.headerRev.Bump()
				}
			})
			return
		}
		book.SetExternalArtifactRefProvider(m.collectExternalArtifactRefs)
		m.book = book
		m.workers.Add(1)
		m.mu.Unlock()

		// Dedicated 33ms coalescer goroutine for streaming deltas (<=30Hz, 0Hz idle).
		go m.watchLiveTurns(ctx, book)

		for {
			next := book.Snapshot()
			var activeCount int32
			for _, th := range next.Threads {
				if th.Last().Reply.Phase.Busy() {
					activeCount++
					m.trackLiveThread(th.ID)
				}
			}
			m.liveBusyCount.Store(activeCount)

			m.h.UpdateUI(func() {
				if ctx.Err() != nil {
					return
				}
				prevTurns := len(m.currentChat().Turns)
				uikit.BatchUI(func() {
					m.chatData = next
					if cur, ok := next.ByID[m.threadID]; ok {
						m.planMode = cur.PlanMode
						m.chatDraft.PlanMode = cur.PlanMode
					}
					// Clear any stale live overlay once the turn is committed & no longer busy.
					for tid := range m.liveTurns {
						if th, ok := next.ByID[tid]; !ok || !th.Last().Reply.Phase.Busy() {
							delete(m.liveTurns, tid)
							m.untrackLiveThread(tid)
						}
					}
					m.refreshChatPendingAttention()
					m.chatRev.Bump()
					m.headerRev.Bump()
					m.composerRev.Bump()
					m.filterChats(false)
					uikit.BumpChrome()
				})
				if len(m.currentChat().Turns) != prevTurns {
					m.refreshContextBreakdown()
				}
			})
			select {
			case <-ctx.Done():
				return
			case <-book.Changes():
			}
		}
	}()
}

// watchLiveTurns coalesces high-frequency streaming live updates to at most 30Hz (33ms)
// while sitting completely idle (0Hz) when no turn is streaming.
func (m *Module) watchLiveTurns(ctx context.Context, book *assistant.Chats) {
	defer m.workers.Done()
	const interval = 33 * time.Millisecond
	var (
		lastFlush time.Time
		timer     *time.Timer
		timerC    <-chan time.Time
		pending   bool
	)
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerC = nil
		}
	}
	defer stopTimer()

	flush := func() {
		pending = false
		stopTimer()
		lastFlush = time.Now()

		ids := m.snapshotTrackedLiveIDs()
		liveMap := make(map[string]assistant.LiveTurnState, len(ids))
		anyWaiting := false
		for _, tid := range ids {
			if st, ok := book.LiveState(tid); ok {
				liveMap[tid] = st
				if st.WaitingApproval || st.WaitingPlan || st.WaitingQuestion {
					anyWaiting = true
				}
			} else {
				m.untrackLiveThread(tid)
			}
		}
		m.liveBusyCount.Store(int32(len(liveMap)))
		m.setChatPendingAttention(anyWaiting)

		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			prevWaiting := false
			prevFollow := 0
			for tid, old := range m.liveTurns {
				if old.WaitingApproval || old.WaitingPlan || old.WaitingQuestion {
					prevWaiting = true
				}
				if tid == m.threadID {
					prevFollow = old.PendingFollowUps
				}
			}
			nextFollow := 0
			if lv, ok := liveMap[m.threadID]; ok {
				nextFollow = lv.PendingFollowUps
			}
			uikit.BatchUI(func() {
				if len(liveMap) == 0 {
					if len(m.liveTurns) > 0 {
						m.liveTurns = nil
						m.refreshChatPendingAttention()
						m.liveRev.Bump()
						m.railRev.Bump()
						m.composerRev.Bump()
					}
					return
				}
				m.liveTurns = liveMap
				m.refreshChatPendingAttention()
				m.liveRev.Bump()
				if prevWaiting != anyWaiting {
					m.railRev.Bump()
					uikit.BumpChrome()
				}
				if prevFollow != nextFollow {
					m.composerRev.Bump()
				}
			})
		})
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-book.LiveChanges():
			if time.Since(lastFlush) >= interval {
				flush()
			} else if !pending {
				pending = true
				wait := interval - time.Since(lastFlush)
				if wait < time.Millisecond {
					wait = time.Millisecond
				}
				timer = time.NewTimer(wait)
				timerC = timer.C
			}
		case <-timerC:
			flush()
		}
	}
}

func (m *Module) retryRecords(s *assistant.Service) error {
	err := s.RetrySave()
	if b := m.chats(); b != nil {
		err = errors.Join(err, b.RetrySave())
	}
	return err
}

func (m *Module) background(fn func(context.Context)) bool {
	m.mu.Lock()
	ctx := m.ctx
	if ctx == nil || ctx.Err() != nil {
		m.mu.Unlock()
		return false
	}
	m.workers.Add(1)
	m.mu.Unlock()
	go func() { defer m.workers.Done(); fn(ctx) }()
	return true
}

func (m *Module) refreshClients() {
	if m.discovering {
		return
	}
	dir := m.h.DataDir()
	m.discovering = m.background(func(ctx context.Context) {
		found := registry.InstalledDelegates()
		extras := make([]assistant.Source, 0, len(found))
		for _, d := range found {
			extras = append(extras, assistant.DelegateSource(d, dir))
		}
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			m.discovering = false
			if slices.EqualFunc(m.extras, extras, func(a, b assistant.Source) bool { return a.ID == b.ID }) {
				return
			}
			m.extras = extras
			m.catalog()
		})
	})
}

func (m *Module) filterChats(debounce bool) {
	if m.cancelSearch != nil {
		m.cancelSearch()
		m.cancelSearch = nil
	}
	m.searchSerial++
	version := m.searchSerial
	q := strings.ToLower(strings.TrimSpace(m.search))
	items := m.chatData.Threads
	if q == "" {
		m.matched = items
		m.railRev.Bump()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelSearch = cancel
	m.background(func(lifetime context.Context) {
		if debounce {
			timer := time.NewTimer(160 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-lifetime.Done():
				return
			case <-timer.C:
			}
		}
		var matches []assistant.Conversation
		for _, c := range items {
			if ctx.Err() != nil || lifetime.Err() != nil {
				return
			}
			if c.Matches(q) {
				matches = append(matches, c)
			}
		}
		m.h.UpdateUI(func() {
			if ctx.Err() != nil || lifetime.Err() != nil || version != m.searchSerial {
				return
			}
			m.matched = matches
			m.railRev.Bump()
		})
	})
}

func (m *Module) currentChat() assistant.Conversation { return m.chatData.ByID[m.threadID] }

func (m *Module) findTurn(turnID string) (assistant.Turn, bool) {
	c := m.currentChat()
	for _, t := range c.Turns {
		if t.Reply.ID == turnID {
			return t, true
		}
	}
	return assistant.Turn{}, false
}

func (m *Module) liveStateForTurn(turnID string) (assistant.LiveTurnState, bool) {
	if m.threadID == "" || len(m.liveTurns) == 0 {
		return assistant.LiveTurnState{}, false
	}
	lv, ok := m.liveTurns[m.threadID]
	if !ok || lv.TurnID != turnID {
		return assistant.LiveTurnState{}, false
	}
	return lv, true
}

func (m *Module) isLiveTurn(turnID string) bool {
	_, ok := m.liveStateForTurn(turnID)
	return ok
}

func (m *Module) liveTextFor(turnID string) string {
	if lv, ok := m.liveStateForTurn(turnID); ok {
		return lv.Text
	}
	return ""
}

func conversationLastEngine(turns []assistant.Turn) string {
	for i := len(turns) - 1; i >= 0; i-- {
		if eng := strings.TrimSpace(turns[i].Request.Engine); eng != "" {
			return eng
		}
	}
	return ""
}

func boundEngineFor(c assistant.Conversation) string {
	return conversationLastEngine(c.Turns)
}

func (m *Module) confirmModelSwitch(c assistant.Conversation, prevEngine, nextEngine string, onConfirm func()) {
	if m.h == nil {
		return
	}
	prevLbl := prevEngine
	if src := m.source(prevEngine); src.Label != "" {
		prevLbl = src.Label
	} else if lbl := m.conversationModelLabel(c); lbl != "" {
		prevLbl = lbl
	}
	nextLbl := nextEngine
	if src := m.source(nextEngine); src.Label != "" {
		nextLbl = src.Label
	}
	tid := c.ID
	m.h.Confirm(host.ConfirmSpec{
		Title:        tr("model_switch_title"),
		Message:      tr("model_switch_notice"),
		Details:      prevLbl + " -> " + nextLbl,
		ConfirmLabel: tr("model_switch_confirm"),
		OnConfirm: func() {
			if m.approvedModelSwitch == nil {
				m.approvedModelSwitch = make(map[string]string)
			}
			m.approvedModelSwitch[tid] = nextEngine
			if onConfirm != nil {
				onConfirm()
			}
		},
	})
}

func (m *Module) selectChat(id string) {
	if m.sending {
		return
	}
	if id != "" && id == m.threadID {
		return
	}
	if id != "" && m.chatData.ByID[id].ID == "" {
		return
	}
	if m.drafts == nil {
		m.drafts = map[string]assistant.Request{}
	}
	if m.draftSkills == nil {
		m.draftSkills = map[string]*assistant.SkillRef{}
	}
	if m.threadID != id {
		if m.threadID == "" {
			m.blankDraftExplicit = m.draftEngineExplicit
		}
		if strings.TrimSpace(m.chatDraft.Instruction) != "" || len(m.chatDraft.Paths) > 0 || len(m.chatDraft.ImagePaths) > 0 || m.chatDraft.WorkDir != "" {
			m.drafts[m.threadID] = m.chatDraft
		} else {
			delete(m.drafts, m.threadID)
		}
		if m.activeSkill != nil {
			cp := *m.activeSkill
			m.draftSkills[m.threadID] = &cp
		} else {
			delete(m.draftSkills, m.threadID)
		}
	}
	prevWorkDir := m.chatDraft.WorkDir

	m.threadID = id
	m.calendarTurn = ""
	m.editingTurnID = ""
	m.renaming = false
	m.slashSelIdx = 0
	m.slashDismissed = false
	m.mentionSelIdx = 0
	m.mentionDismissed = false
	m.inlinePanel = ""
	m.btwOpen = false
	m.btwLoading = false
	m.btwSerial++
	m.chatDraft = m.drafts[id]
	delete(m.drafts, id)
	if savedSkill, ok := m.draftSkills[id]; ok && savedSkill != nil {
		cp := *savedSkill
		m.activeSkill = &cp
	} else {
		m.activeSkill = nil
	}
	delete(m.draftSkills, id)

	if curChat := m.currentChat(); id != "" {
		m.draftEngineExplicit = false
		last := curChat.Last().Request
		if m.chatDraft.Engine == "" {
			m.chatDraft.Engine = firstNonEmpty(last.Engine, conversationLastEngine(curChat.Turns))
		}
		if m.chatDraft.Reviewer == "" {
			m.chatDraft.Reviewer = last.Reviewer
		}
		if m.chatDraft.WorkDir == "" {
			m.chatDraft.WorkDir = firstNonEmpty(curChat.WorkDir, last.WorkDir)
		}
		if m.settingsCorrupt {
			m.permMode = assistant.PermSafe
		} else if last.PermissionMode != "" {
			m.permMode = last.PermissionMode
		}
		if last.Reasoning != "" {
			m.reasoning = last.Reasoning
		}
		m.planMode = curChat.PlanMode
		m.chatDraft.PlanMode = curChat.PlanMode
	} else {
		// New blank conversations always follow the configured default model priority
		// instead of accidentally inheriting an arbitrary historical thread's engine.
		m.draftEngineExplicit = m.blankDraftExplicit && m.chatDraft.Engine != ""
		m.blankDraftExplicit = false
		if !m.draftEngineExplicit {
			m.chatDraft.Engine = m.defaultModelID()
		}
		if strings.TrimSpace(m.chatDraft.Reviewer) == "" {
			m.chatDraft.Reviewer = m.settings.DefaultReviewer
		}
		if m.chatDraft.WorkDir == "" {
			m.chatDraft.WorkDir = firstNonEmpty(prevWorkDir, m.settings.DefaultWorkDir)
		}
		if m.settingsCorrupt {
			m.permMode = assistant.PermSafe
		} else if m.settings.PermissionMode != "" {
			m.permMode = m.settings.PermissionMode
		}
		if m.settings.Reasoning != "" {
			m.reasoning = m.settings.Reasoning
		}
		m.planMode = false
		m.chatDraft.PlanMode = false
	}
	// Drop any revoked or CLI reviewer restored from historical threads or drafts so it never blocks sending.
	if m.chatDraft.Reviewer != "" {
		if rev := m.source(m.chatDraft.Reviewer); rev.ID == "" || rev.CLI {
			m.chatDraft.Reviewer = ""
		}
	}
	m.syncDraftArtifactRefs()
	// Only auto-fallback on brand-new/empty conversations; preserve original engine on existing conversations.
	if curChat := m.currentChat(); id == "" || len(curChat.Turns) == 0 {
		if cur := m.source(m.chatDraft.Engine); cur.ID == "" || cur.CLI {
			m.chatDraft.Engine = m.defaultModelID()
			m.draftEngineExplicit = false
		}
	} else if strings.TrimSpace(m.chatDraft.Engine) == "" {
		m.chatDraft.Engine = conversationLastEngine(curChat.Turns)
	}

	uikit.BatchUI(func() {
		m.railRev.Bump()
		m.headerRev.Bump()
		m.chatRev.Bump()
		m.liveRev.Bump()
		m.composerRev.Bump()
		m.paletteRev.Bump()
	})
	m.refreshContextBreakdown()
	if m.cachedSkillsWorkDir != strings.TrimSpace(m.chatDraft.WorkDir) {
		m.refreshSkillsAsync(m.chatDraft.WorkDir)
	}
}

func (m *Module) newChat() {
	if m.sending {
		return
	}
	uikit.BatchUI(func() {
		m.railTab = 0
		m.search = ""
		m.filterChats(false)
		m.selectChat("")
		m.activeSkill = nil
		delete(m.draftSkills, "")
		m.composerRev.Bump()
		m.paletteRev.Bump()
	})
}

func (m *Module) chatOperation(op func(*assistant.Chats) error, done func()) {
	b := m.chats()
	if b == nil {
		return
	}
	m.background(func(ctx context.Context) {
		err := op(b)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil || b != m.chats() {
				return
			}
			if err != nil {
				m.report(err)
				return
			}
			if done != nil {
				uikit.BatchUI(done)
			}
		})
	})
}

func (m *Module) renameChat(c assistant.Conversation, title string) {
	m.chatOperation(func(b *assistant.Chats) error {
		return b.Update(c.ID, c.Last().Reply.ID, title, c.Pinned)
	}, func() {
		if m.threadID == c.ID {
			m.renaming = false
		}
		m.headerRev.Bump()
		m.railRev.Bump()
	})
}

func (m *Module) pinChat(c assistant.Conversation) {
	m.chatOperation(func(b *assistant.Chats) error {
		return b.Update(c.ID, c.Last().Reply.ID, c.Title, !c.Pinned)
	}, func() {
		m.headerRev.Bump()
		m.railRev.Bump()
	})
}

func (m *Module) deleteChat(c assistant.Conversation) {
	m.h.Confirm(host.ConfirmSpec{
		Title:        tr("chat_delete"),
		Message:      tr("chat_delete_notice"),
		Details:      c.Title,
		Danger:       true,
		ConfirmLabel: tr("chat_delete"),
		OnConfirm: func() {
			m.syncDraftArtifactRefs()
			m.chatOperation(func(b *assistant.Chats) error {
				return b.Delete(c.ID, c.Last().Reply.ID)
			}, func() {
				delete(m.drafts, c.ID)
				delete(m.draftSkills, c.ID)
				delete(m.approvedModelSwitch, c.ID)

				if m.threadID == c.ID {
					m.chatDraft = assistant.Request{
						Engine:   m.chatDraft.Engine,
						Reviewer: m.chatDraft.Reviewer,
						WorkDir:  m.chatDraft.WorkDir,
					}
					m.activeSkill = nil
					m.threadID = ""
					m.editingTurnID = ""
					m.renaming = false
					m.railRev.Bump()
					m.headerRev.Bump()
					m.chatRev.Bump()
					m.composerRev.Bump()
				}
				m.syncDraftArtifactRefs()
			})
		},
	})
}

func (m *Module) prepareHarnessRequest(q assistant.Request) (assistant.Request, *assistant.SkillRef, error) {
	m.flushDebouncedSettingsSave()
	cfg := m.settings.Normalized()
	q.Chat = true
	q.Language = m.h.EffectiveLocale()
	q.Instruction = strings.TrimSpace(q.Instruction)
	q.Paths = slices.Clone(q.Paths)
	q.ImagePaths = slices.Clone(q.ImagePaths)
	q.WorkDir = strings.TrimSpace(m.chatDraft.WorkDir)
	q.PermissionMode = m.effectivePermMode()
	q.Reasoning = m.reasoning
	q.AllowCLIDelegate = cfg.CLIDelegateEnabled()
	q.PlanMode = m.planMode
	q.DisableAutoCompact = cfg.DisableAutoCompact
	q.DisableProjectRules = cfg.DisableProjectRules
	q.DisableMemory = cfg.DisableMemory
	q.DisableMCPBridge = cfg.DisableMCPBridge
	q.DisableHooks = cfg.DisableHooks
	q.SystemPrompt = cfg.SystemPrompt
	q.MaxSteps = cfg.MaxSteps
	q.ContextTurns = cfg.ContextTurns
	q.DisabledToolGroups = slices.Clone(cfg.DisabledToolGroups)
	q.DisabledTools = slices.Clone(cfg.DisabledTools)
	q.CustomTools = cloneCustomToolSpecs(cfg.CustomTools)

	var attachedSkill *assistant.SkillRef
	if m.activeSkill != nil {
		cp := *m.activeSkill
		attachedSkill = &cp
		q.SkillSlug = cp.Slug
		if strings.TrimSpace(cp.Content) != "" {
			q.SkillContent = cp.Content
		}
	}

	if q.Instruction == "" {
		return q, nil, assistant.ErrInput
	}
	c := m.currentChat()
	hasHistory := c.ID != "" && len(c.Turns) > 0
	if !hasHistory {
		if m.source(q.Engine).ID == "" || m.source(q.Engine).CLI {
			q.Engine = m.defaultModelID()
			m.chatDraft.Engine = q.Engine
		}
	} else if strings.TrimSpace(q.Engine) == "" {
		q.Engine = conversationLastEngine(c.Turns)
	}
	if q.Reviewer != "" {
		if rev := m.source(q.Reviewer); rev.ID == "" || rev.CLI {
			q.Reviewer = ""
			m.chatDraft.Reviewer = ""
		}
	}
	if src := m.source(q.Engine); src.ID == "" || src.CLI {
		return q, nil, assistant.ErrSource
	}
	if err := q.Validate(); err != nil {
		return q, nil, err
	}
	return q, attachedSkill, nil
}

func (m *Module) sendChat(q assistant.Request) {
	c := m.currentChat()
	if m.sending || c.Last().Reply.Phase.Busy() {
		return
	}
	if m.threadID != "" && c.ID == "" {
		m.report(assistant.ErrBusy)
		return
	}
	req, attachedSkill, err := m.prepareHarnessRequest(q)
	if err != nil {
		if errors.Is(err, assistant.ErrSource) && len(m.nonCLISources()) == 0 {
			m.openSetupDrawer()
			return
		}
		m.report(err)
		return
	}
	book := m.chats()
	if book == nil {
		m.startChats()
		m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("not_ready"), Kind: "warning"})
		return
	}

	editTurnID := m.editingTurnID
	targetThreadID := c.ID
	targetLastID := c.Last().Reply.ID

	dispatch := func(sendReq assistant.Request) {
		if m.sending {
			return
		}
		b := m.chats()
		if b == nil {
			return
		}
		m.syncDraftArtifactRefs()
		m.sending = m.background(func(ctx context.Context) {
			// Load skill markdown off UI thread if only FilePath was cached.
			if attachedSkill != nil && strings.TrimSpace(sendReq.SkillContent) == "" {
				if body, loadErr := assistant.LoadSkillBody(*attachedSkill); loadErr == nil {
					sendReq.SkillContent = body
				}
			}
			var (
				id  string
				err error
			)
			if editTurnID != "" && targetThreadID != "" {
				id = targetThreadID
				err = b.EditAndResend(targetThreadID, editTurnID, sendReq)
			} else {
				id, err = b.Send(targetThreadID, targetLastID, sendReq, sendReq.AllowModelSwitch)
			}
			if err == nil && id != "" {
				m.trackLiveThread(id)
			}
			m.h.UpdateUI(func() {
				if ctx.Err() != nil {
					return
				}
				uikit.BatchUI(func() {
					m.sending = false
					if err != nil {
						m.report(err)
						m.composerRev.Bump()
						return
					}
					if m.threadID == targetThreadID {
						m.threadID = id
						m.editingTurnID = ""
						m.activeSkill = nil
						m.inlinePanel = ""
						m.chatDraft = assistant.Request{
							Engine:   sendReq.Engine,
							Reviewer: sendReq.Reviewer,
							WorkDir:  sendReq.WorkDir,
							PlanMode: m.planMode,
						}
						m.syncDraftArtifactRefs()
						m.railRev.Bump()
						m.headerRev.Bump()
						m.chatRev.Bump()
						m.liveRev.Bump()
						m.composerRev.Bump()
						m.paletteRev.Bump()
					}
				})
			})
		})
		m.composerRev.Bump()
	}

	if targetThreadID != "" && len(c.Turns) > 0 {
		prevEngine := conversationLastEngine(c.Turns)
		if editTurnID != "" {
			prevEngine = ""
			for idx, turn := range c.Turns {
				if turn.Reply.ID == editTurnID {
					if idx > 0 {
						prevEngine = conversationLastEngine(c.Turns[:idx])
					}
					break
				}
			}
		}
		if prevEngine != "" && req.Engine != prevEngine && !req.AllowModelSwitch {
			if m.approvedModelSwitch[targetThreadID] == req.Engine {
				req.AllowModelSwitch = true
			} else {
				m.confirmModelSwitch(c, prevEngine, req.Engine, func() {
					req.AllowModelSwitch = true
					dispatch(req)
				})
				return
			}
		}
	}
	dispatch(req)
}

func (m *Module) currentExecution() assistant.Request {
	cfg := m.settings.Normalized()
	if m.settingsCorrupt {
		cfg = assistant.FailSafeSettings()
	}
	return assistant.Request{
		WorkDir: strings.TrimSpace(m.chatDraft.WorkDir), Reviewer: strings.TrimSpace(m.chatDraft.Reviewer), Language: m.h.EffectiveLocale(), PermissionMode: m.effectivePermMode(),
		Reasoning: m.reasoning, PlanMode: m.planMode, AllowCLIDelegate: cfg.CLIDelegateEnabled(), DisableAutoCompact: cfg.DisableAutoCompact,
		DisableProjectRules: cfg.DisableProjectRules, DisableMemory: cfg.DisableMemory, DisableMCPBridge: cfg.DisableMCPBridge, DisableHooks: cfg.DisableHooks,
		SystemPrompt: cfg.SystemPrompt, MaxSteps: cfg.MaxSteps, ContextTurns: cfg.ContextTurns, DisabledToolGroups: slices.Clone(cfg.DisabledToolGroups), DisabledTools: slices.Clone(cfg.DisabledTools),
		CustomTools: cloneCustomToolSpecs(cfg.CustomTools),
	}
}
func (m *Module) steerCurrentChat(guidance string) {
	text := strings.TrimSpace(guidance)
	c := m.currentChat()
	if text == "" || c.ID == "" || !c.Last().Reply.Phase.Busy() {
		return
	}
	book := m.chats()
	if book == nil {
		return
	}
	tid := c.ID
	if m.steering {
		return
	}
	m.steering = m.background(func(ctx context.Context) {
		err := book.Steer(tid, text)
		m.h.UpdateUI(func() {
			m.steering = false
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				m.report(err)
				return
			}
			if m.threadID == tid && strings.TrimSpace(m.chatDraft.Instruction) == text {
				m.chatDraft.Instruction = ""
				m.composerRev.Bump()
				m.paletteRev.Bump()
			} else if d, ok := m.drafts[tid]; ok && strings.TrimSpace(d.Instruction) == text {
				d.Instruction = ""
				m.drafts[tid] = d
			}
			m.liveRev.Bump()
			if m.h != nil {
				m.h.Toast(host.ToastSpec{Title: tr("dsh_steer_btn"), Description: uikit.TruncateText(text, 48), Kind: "info"})
			}
		})
	})
}

func (m *Module) queueFollowUpChat(q assistant.Request) {
	c := m.currentChat()
	if c.ID == "" {
		return
	}
	req, attachedSkill, err := m.prepareHarnessRequest(q)
	if err != nil {
		m.report(err)
		return
	}
	book := m.chats()
	if book == nil {
		return
	}
	tid := c.ID
	dispatch := func(sendReq assistant.Request) {
		b := m.chats()
		if b == nil {
			return
		}
		m.background(func(ctx context.Context) {
			if attachedSkill != nil && strings.TrimSpace(sendReq.SkillContent) == "" {
				if body, loadErr := assistant.LoadSkillBody(*attachedSkill); loadErr == nil {
					sendReq.SkillContent = body
				}
			}
			err := b.QueueFollowUp(tid, sendReq)

			m.h.UpdateUI(func() {
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					m.report(err)
					return
				}
				uikit.BatchUI(func() {
					if m.threadID == tid {
						m.activeSkill = nil
						m.chatDraft = assistant.Request{
							Engine:   sendReq.Engine,
							Reviewer: sendReq.Reviewer,
							WorkDir:  sendReq.WorkDir,
							PlanMode: m.planMode,
						}
						m.syncDraftArtifactRefs()
					}
					m.composerRev.Bump()
					m.liveRev.Bump()
					m.paletteRev.Bump()
				})
				if m.h != nil {
					m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("dsh_followup_queued"), Kind: "success"})
				}
			})
		})
	}
	if len(c.Turns) > 0 {
		prevEngine := conversationLastEngine(c.Turns)
		if prevEngine != "" && req.Engine != prevEngine && !req.AllowModelSwitch {
			if m.approvedModelSwitch[tid] == req.Engine {
				req.AllowModelSwitch = true
			} else {
				m.confirmModelSwitch(c, prevEngine, req.Engine, func() {
					req.AllowModelSwitch = true
					dispatch(req)
				})
				return
			}
		}
	}
	dispatch(req)
}

func (m *Module) pendingFollowUpCount(threadID string) int {
	return m.chatData.FollowUps[threadID].Count
}

func (m *Module) followUpErrorFor(threadID string) string {
	if threadID == "" || len(m.chatData.FollowUpErrors) == 0 {
		return ""
	}
	return strings.TrimSpace(m.chatData.FollowUpErrors[threadID])
}

func (m *Module) retryFollowUpChat(threadID, expectedID string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	book := m.chats()
	if book == nil {
		return
	}
	if expectedID == "" || m.threadID != tid {
		return
	}
	current := m.currentExecution()
	m.background(func(ctx context.Context) {
		err := book.RetryFollowUpWith(tid, expectedID, current)
		if err == nil {
			m.trackLiveThread(tid)
		}
		snap := book.Snapshot()

		m.h.UpdateUI(func() {
			if ctx.Err() != nil || book != m.chats() {
				return
			}
			uikit.BatchUI(func() {
				m.chatData = snap

				m.chatRev.Bump()
				m.liveRev.Bump()
				m.composerRev.Bump()
				m.headerRev.Bump()
				m.filterChats(false)
			})
			if err != nil {
				m.report(err)
			}
		})
	})
}

func (m *Module) clearFollowUpsChat(threadID string) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return
	}
	book := m.chats()
	if book == nil {
		return
	}
	m.background(func(ctx context.Context) {
		book.ClearFollowUps(tid)
		snap := book.Snapshot()
		m.h.UpdateUI(func() {
			if ctx.Err() != nil || book != m.chats() {
				return
			}
			uikit.BatchUI(func() {
				m.chatData = snap

				if lv, ok := m.liveTurns[tid]; ok && lv.PendingFollowUps > 0 {
					lv.PendingFollowUps = 0
					m.liveTurns[tid] = lv
				}
				m.composerRev.Bump()
				m.liveRev.Bump()
				m.chatRev.Bump()
			})
		})
	})
}

func (m *Module) togglePlanMode() {
	next := !m.planMode
	tid := m.threadID
	uikit.BatchUI(func() {
		m.planMode = next
		m.chatDraft.PlanMode = next
		m.composerRev.Bump()
		m.headerRev.Bump()
		m.liveRev.Bump()
	})
	if tid != "" {
		if book := m.chats(); book != nil {
			m.background(func(ctx context.Context) {
				err := book.SetPlanMode(tid, next)
				m.h.UpdateUI(func() {
					if ctx.Err() != nil {
						return
					}
					if err != nil {
						m.report(err)
					}
				})
			})
		}
	}
}

func (m *Module) resolvePlan(threadID, stepID string, dec assistant.PlanDecision) {
	m.chatOperation(func(b *assistant.Chats) error {
		return b.ResolvePlan(threadID, stepID, dec)
	}, func() {
		if dec.Approved && m.threadID == threadID {
			m.planMode = false
			m.chatDraft.PlanMode = false
		}
		m.liveRev.Bump()
		m.chatRev.Bump()
		m.composerRev.Bump()
		m.railRev.Bump()
	})
}

func (m *Module) resolveQuestion(threadID, stepID string, ans assistant.QuestionAnswer) {
	m.chatOperation(func(b *assistant.Chats) error {
		return b.ResolveQuestion(threadID, stepID, ans)
	}, func() {
		m.liveRev.Bump()
		m.chatRev.Bump()
		m.railRev.Bump()
	})
}

func (m *Module) forkChat(threadID, atTurnID string) {
	book := m.chats()
	if book == nil || threadID == "" {
		return
	}
	m.background(func(ctx context.Context) {
		newID, err := book.Fork(threadID, atTurnID)
		var snap assistant.ChatSnapshot
		if err == nil {
			snap = book.Snapshot()
		}
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				m.report(err)
				return
			}
			uikit.BatchUI(func() {
				m.chatData = snap
				m.filterChats(false)
				m.selectChat(newID)
			})
			if m.h != nil {
				m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("dsh_forked"), Kind: "success"})
			}
		})
	})
}

func (m *Module) rewindChat(threadID, toTurnID string, revertFiles bool) {
	book := m.chats()
	if book == nil || threadID == "" || toTurnID == "" {
		return
	}
	m.syncDraftArtifactRefs()
	m.background(func(ctx context.Context) {
		res, err := book.Rewind(threadID, toTurnID, revertFiles)
		// Always refresh snapshot even on failure so any partial state is synced.
		snap := book.Snapshot()
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil || len(res.FailedReverts) > 0 {
				uikit.BatchUI(func() {
					m.chatData = snap
					m.filterChats(false)
					m.railRev.Bump()
					m.headerRev.Bump()
					m.chatRev.Bump()
					m.liveRev.Bump()
				})
				m.refreshContextBreakdown()
				if err != nil {
					m.report(err)
				}
				if len(res.FailedReverts) > 0 && m.h != nil {
					desc := tr("rewind_partial_fail")
					if detail := strings.TrimSpace(res.FailedReverts[0]); detail != "" {
						desc += " · " + uikit.TruncateText(detail, 140)
					}
					m.h.Toast(host.ToastSpec{Title: tr("name"), Description: desc, Kind: "warning"})
				}
				return
			}
			wasActive := m.threadID == threadID
			uikit.BatchUI(func() {
				m.chatData = snap
				m.filterChats(false)
				if wasActive {
					if _, exists := snap.ByID[threadID]; !exists {
						m.threadID = ""

					}
					if strings.TrimSpace(res.RestoredPrompt) != "" {
						m.chatDraft.Instruction = res.RestoredPrompt
					}
					m.chatDraft.Paths = slices.Clone(res.RestoredPaths)
					m.chatDraft.ImagePaths = slices.Clone(res.RestoredImagePaths)
					m.editingTurnID = ""
				} else if _, exists := snap.ByID[threadID]; !exists {
					delete(m.drafts, threadID)
					delete(m.draftSkills, threadID)
					delete(m.approvedModelSwitch, threadID)

				}
				m.syncDraftArtifactRefs()
				m.railRev.Bump()
				m.headerRev.Bump()
				m.chatRev.Bump()
				m.liveRev.Bump()
				m.composerRev.Bump()
				m.paletteRev.Bump()
			})
			m.refreshContextBreakdown()
			if m.h != nil {
				m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("dsh_rewound"), Kind: "success"})
			}
		})
	})
}

func (m *Module) stopChat() {
	c := m.currentChat()
	r := c.Last().Reply
	if c.ID == "" || !r.Phase.Busy() {
		return
	}
	m.chatOperation(func(b *assistant.Chats) error {
		return b.Stop(c.ID, r.ID)
	}, nil)
}

func (m *Module) regenerateChat() {
	c := m.currentChat()
	if c.ID == "" || len(c.Turns) == 0 || m.sending || c.Last().Reply.Phase.Busy() {
		return
	}
	book := m.chats()
	if book == nil {
		return
	}
	m.flushDebouncedSettingsSave()
	cfg := m.settings.Normalized()
	lastReq := c.Last().Request
	targetEngine := strings.TrimSpace(m.chatDraft.Engine)
	if targetEngine == "" {
		targetEngine = strings.TrimSpace(lastReq.Engine)
	}
	if src := m.source(targetEngine); src.ID == "" || src.CLI {
		m.report(assistant.ErrSource)
		return
	}
	targetReviewer := strings.TrimSpace(m.chatDraft.Reviewer)
	if targetReviewer != "" {
		if rev := m.source(targetReviewer); rev.ID == "" || rev.CLI {
			targetReviewer = ""
			m.chatDraft.Reviewer = ""
		}
	}

	current := assistant.Request{
		Engine:              targetEngine,
		Reviewer:            targetReviewer,
		Language:            m.h.EffectiveLocale(),
		WorkDir:             strings.TrimSpace(m.chatDraft.WorkDir),
		PermissionMode:      m.effectivePermMode(),
		Reasoning:           m.reasoning,
		AllowCLIDelegate:    cfg.CLIDelegateEnabled(),
		PlanMode:            m.planMode,
		DisableAutoCompact:  cfg.DisableAutoCompact,
		DisableProjectRules: cfg.DisableProjectRules,
		DisableMemory:       cfg.DisableMemory,
		DisableMCPBridge:    cfg.DisableMCPBridge,
		DisableHooks:        cfg.DisableHooks,
		SystemPrompt:        cfg.SystemPrompt,
		MaxSteps:            cfg.MaxSteps,
		ContextTurns:        cfg.ContextTurns,
		DisabledToolGroups:  slices.Clone(cfg.DisabledToolGroups),
		DisabledTools:       slices.Clone(cfg.DisabledTools),
		CustomTools:         cloneCustomToolSpecs(cfg.CustomTools),
	}

	tid := c.ID
	dispatch := func(req assistant.Request) {
		b := m.chats()
		if b == nil {
			return
		}
		m.syncDraftArtifactRefs()
		m.trackLiveThread(tid)
		m.background(func(ctx context.Context) {
			err := b.RegenerateWith(tid, req)
			m.h.UpdateUI(func() {
				if ctx.Err() != nil || b != m.chats() {
					return
				}
				if err != nil {
					m.report(err)
					return
				}
				uikit.BatchUI(func() {
					m.chatRev.Bump()
					m.liveRev.Bump()
					m.composerRev.Bump()
				})
			})
		})
	}

	prevEngine := strings.TrimSpace(lastReq.Engine)
	if prevEngine == "" && len(c.Turns) > 1 {
		prevEngine = conversationLastEngine(c.Turns[:len(c.Turns)-1])
	}
	if prevEngine != "" && current.Engine != prevEngine {
		if m.approvedModelSwitch[tid] == current.Engine {
			current.AllowModelSwitch = true
		} else {
			m.confirmModelSwitch(c, prevEngine, current.Engine, func() {
				current.AllowModelSwitch = true
				dispatch(current)
			})
			return
		}
	}
	dispatch(current)
}

func (m *Module) startEditTurn(t assistant.Turn) {
	if m.sending || m.currentChat().Last().Reply.Phase.Busy() {
		return
	}
	uikit.BatchUI(func() {
		m.editingTurnID = t.Reply.ID
		m.chatDraft.Instruction = t.Request.Instruction
		m.chatDraft.Paths = slices.Clone(t.Request.Paths)
		m.chatDraft.ImagePaths = slices.Clone(t.Request.ImagePaths)
		m.chatDraft.WorkDir = t.Request.WorkDir
		m.syncDraftArtifactRefs()
		m.activeSkill = nil
		if slug := strings.TrimSpace(t.Request.SkillSlug); slug != "" {
			for _, sk := range m.cachedSkills {
				if strings.EqualFold(sk.Slug, slug) {
					cp := sk
					m.activeSkill = &cp
					break
				}
			}
			if m.activeSkill == nil {
				m.activeSkill = &assistant.SkillRef{Slug: slug, Name: slug}
			}
		}
		m.composerRev.Bump()
		m.paletteRev.Bump()
	})
}

func (m *Module) cancelEditTurn() {
	if m.editingTurnID == "" {
		return
	}
	uikit.BatchUI(func() {
		m.editingTurnID = ""
		m.chatDraft.Instruction = ""
		m.chatDraft.Paths = nil
		m.chatDraft.ImagePaths = nil
		m.syncDraftArtifactRefs()
		m.activeSkill = nil
		m.composerRev.Bump()
		m.paletteRev.Bump()
	})
}

func (m *Module) resolveApproval(threadID, turnID, stepID string, decision assistant.ApprovalDecision) {
	m.chatOperation(func(b *assistant.Chats) error {
		return b.ResolveApproval(threadID, turnID, stepID, decision)
	}, func() {
		m.liveRev.Bump()
		m.railRev.Bump()
	})
}

func (m *Module) undoStep(threadID, turnID, stepID string) {
	m.chatOperation(func(b *assistant.Chats) error {
		return b.UndoStep(threadID, turnID, stepID)
	}, func() {
		m.chatRev.Bump()
		if m.h != nil {
			m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("tool_undone"), Kind: "success"})
		}
	})
}

func (m *Module) confirmScheduleProposal(threadID, turnID, stepID string, override *assistant.Schedule) {
	m.confirmScheduleProposalWithDelivery(threadID, turnID, stepID, override, nil)
}

func (m *Module) confirmScheduleProposalWithDelivery(threadID, turnID, stepID string, override *assistant.Schedule, overrideDelivery *assistant.Delivery) {
	svc := m.svc()
	if svc == nil {
		if m.h != nil {
			m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("not_ready"), Kind: "warning"})
		}
		return
	}
	book := m.chats()
	if book == nil {
		return
	}
	key := threadID + ":" + turnID + ":" + stepID
	if m.confirmingProposals[key] {
		return
	}
	if m.confirmingProposals == nil {
		m.confirmingProposals = make(map[string]bool)
	}
	m.confirmingProposals[key] = true
	m.chatRev.Bump()
	m.liveRev.Bump()
	m.drawerRev.Bump()

	current := m.currentExecution()
	if override != nil && m.schedEditMode == "proposal" && m.schedEditThreadID == threadID && m.schedEditTurnID == turnID && m.schedEditStepID == stepID {
		current.ScheduledTools = slices.Clone(m.schedTools.selected)
	}
	started := m.background(func(ctx context.Context) {
		_, err := book.ConfirmScheduleWithExecution(threadID, turnID, stepID, svc, override, overrideDelivery, &current)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			delete(m.confirmingProposals, key)
			if err != nil {
				m.report(err)
				m.chatRev.Bump()
				m.liveRev.Bump()
				m.drawerRev.Bump()
				return
			}
			uikit.BatchUI(func() {
				m.schedEditMode = ""
				m.schedEditProposal = nil
				m.clearScheduleSecrets()
				m.railRev.Bump()
				m.chatRev.Bump()
				m.liveRev.Bump()
				m.headerRev.Bump()
				m.drawerRev.Bump()
			})
			if m.h != nil {
				m.h.Toast(host.ToastSpec{Title: tr("drawer_schedules"), Description: tr("schedule_confirmed"), Kind: "success"})
			}
		})
	})
	if !started {
		delete(m.confirmingProposals, key)
		m.chatRev.Bump()
		m.liveRev.Bump()
		m.drawerRev.Bump()
	}
}

func (m *Module) dismissScheduleProposal(threadID, turnID, stepID string) {
	m.chatOperation(func(b *assistant.Chats) error {
		return b.DismissScheduleProposal(threadID, turnID, stepID)
	}, func() {
		m.chatRev.Bump()
		m.liveRev.Bump()
	})
}

func (m *Module) scheduleReply(t assistant.Task, plan assistant.Schedule) {
	svc := m.svc()
	if svc == nil || m.saving {
		return
	}
	t.Request = m.scheduleExecution(t.Request)
	t.Request.ScheduledTools = slices.Clone(m.schedTools.selected)
	m.saving = m.background(func(ctx context.Context) {
		_, err := svc.ScheduleReply(t, plan)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			uikit.BatchUI(func() {
				m.saving = false
				if err != nil {
					m.report(err)
					m.drawerRev.Bump()
					return
				}
				m.schedEditMode = ""
				m.schedEditTask = assistant.Task{}
				m.railRev.Bump()
				m.drawerRev.Bump()
				m.headerRev.Bump()
				m.chatRev.Bump()
				if m.h != nil {
					m.h.Toast(host.ToastSpec{Title: tr("drawer_schedules"), Description: tr("schedule_confirmed"), Kind: "success"})
				}
			})
		})
	})
	m.drawerRev.Bump()
}

func (m *Module) createManualSchedule(prop assistant.ScheduleProposal, plan assistant.Schedule) {
	svc := m.svc()
	if svc == nil || m.saving {
		return
	}
	// Strictly bind the exact engine previewed in the manual schedule editor;
	// never silently substitute another service without explicit user selection.
	engine := strings.TrimSpace(m.schedManualEngine)
	if src := m.source(engine); src.ID == "" || src.CLI {
		m.report(assistant.ErrSource)
		return
	}
	if rev := m.source(m.schedManualReviewer); m.schedManualReviewer != "" && (rev.ID == "" || rev.CLI) {
		m.report(assistant.ErrSource)
		return
	}
	m.flushDebouncedSettingsSave()
	base := m.currentExecution()
	base.Engine = engine
	base.Reviewer = m.schedManualReviewer
	base.ScheduledTools = slices.Clone(m.schedTools.selected)
	m.saving = m.background(func(ctx context.Context) {
		_, err := svc.ScheduleProposal(prop, base, plan)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			uikit.BatchUI(func() {
				m.saving = false
				if err != nil {
					m.report(err)
					m.drawerRev.Bump()
					return
				}
				m.schedEditMode = ""
				m.schedManualInstr = ""
				m.schedManualEngine = ""
				m.schedManualReviewer = ""
				m.railRev.Bump()
				m.drawerRev.Bump()
				m.headerRev.Bump()
				if m.h != nil {
					m.h.Toast(host.ToastSpec{Title: tr("drawer_schedules"), Description: tr("schedule_confirmed"), Kind: "success"})
				}
			})
		})
	})
	m.drawerRev.Bump()
}

func (m *Module) pick(dir bool) {
	if m.h == nil || m.h.IsDemo() || m.h.DisableDesktop() {
		return
	}
	win := m.h.Window()
	thread := m.threadID
	go func() {
		paths, e := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Directory: dir, Multiple: !dir})
		m.h.UpdateUI(func() {
			if e != nil {
				m.report(assistant.ErrFile)
				return
			}
			if len(paths) == 0 || thread != m.threadID {
				return
			}
			for _, raw := range paths {
				clean := filepath.Clean(raw)
				if dir && !strings.HasSuffix(clean, string(filepath.Separator)) {
					clean += string(filepath.Separator)
				}
				if !slices.Contains(m.chatDraft.Paths, clean) {
					m.chatDraft.Paths = append(m.chatDraft.Paths, clean)
				}
			}
			m.syncDraftArtifactRefs()
			m.composerRev.Bump()
		})
	}()
}

func (m *Module) pickWorkDir() {
	if m.h == nil || m.h.IsDemo() || m.h.DisableDesktop() {
		return
	}
	win := m.h.Window()
	thread := m.threadID
	go func() {
		paths, e := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Directory: true, Multiple: false})
		m.h.UpdateUI(func() {
			if e != nil {
				m.report(assistant.ErrFile)
				return
			}
			if len(paths) == 0 || thread != m.threadID {
				return
			}
			m.setWorkDir(filepath.Clean(paths[0]))
		})
	}()
}

func (m *Module) pickImages() {
	if m.h == nil || m.h.IsDemo() || m.h.DisableDesktop() {
		return
	}
	win := m.h.Window()
	thread := m.threadID
	title := tr("dsh_image_add")
	go func() {
		paths, e := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:   win,
			Title:    title,
			Multiple: true,
			Filters: []mygo.FileFilter{
				{Name: "Images (*.png, *.jpg, *.jpeg, *.webp, *.gif)", Extensions: []string{"png", "jpg", "jpeg", "webp", "gif"}},
			},
		})
		m.h.UpdateUI(func() {
			if e != nil {
				m.report(assistant.ErrFile)
				return
			}
			if len(paths) == 0 || thread != m.threadID {
				return
			}
			for _, raw := range paths {
				if len(m.chatDraft.ImagePaths) >= assistant.MaxRequestImages {
					m.report(assistant.ErrLimit)
					break
				}
				clean := filepath.Clean(raw)
				if !slices.Contains(m.chatDraft.ImagePaths, clean) {
					m.chatDraft.ImagePaths = append(m.chatDraft.ImagePaths, clean)
				}
			}
			m.syncDraftArtifactRefs()
			m.composerRev.Bump()
		})
	}()
}

func (m *Module) pasteClipboardImage() {
	if m.h == nil || m.h.IsDemo() {
		return
	}
	dir := m.h.DataDir()
	if dir == "" {
		m.report(assistant.ErrStore)
		return
	}
	if len(m.chatDraft.ImagePaths) >= assistant.MaxRequestImages {
		m.report(assistant.ErrLimit)
		return
	}
	thread := m.threadID
	attDir := filepath.Join(dir, "assistant", "clipboard")
	m.background(func(ctx context.Context) {
		payload, ok := termkit.ReadNativeClipboardImage()
		if !ok || len(payload.Bytes) == 0 {
			m.h.UpdateUI(func() {
				if ctx.Err() == nil && m.h != nil {
					m.h.Toast(host.ToastSpec{Title: tr("dsh_image_paste"), Description: tr("error_input"), Kind: "warning"})
				}
			})
			return
		}
		savedPath, err := termkit.ReserveAndSaveClipboardImagePayload(attDir, "clip_"+uuid.NewString()[:8], payload)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				m.report(assistant.ErrFile)
				return
			}
			if thread != m.threadID {
				return
			}
			if len(m.chatDraft.ImagePaths) >= assistant.MaxRequestImages {
				m.report(assistant.ErrLimit)
				return
			}
			if !slices.Contains(m.chatDraft.ImagePaths, savedPath) {
				m.chatDraft.ImagePaths = append(m.chatDraft.ImagePaths, savedPath)
			}
			m.syncDraftArtifactRefs()
			m.composerRev.Bump()
		})
	})
}

func (m *Module) removeImageAttachment(index int) {
	if index < 0 || index >= len(m.chatDraft.ImagePaths) {
		return
	}
	m.chatDraft.ImagePaths = slices.Delete(m.chatDraft.ImagePaths, index, index+1)
	m.syncDraftArtifactRefs()
	m.composerRev.Bump()
}

func (m *Module) setWorkDir(dir string) {
	clean := strings.TrimSpace(dir)
	uikit.BatchUI(func() {
		m.chatDraft.WorkDir = clean
		m.settings.DefaultWorkDir = clean
		m.cachedGlobDir = ""
		m.cachedGlobFiles = nil
		m.headerRev.Bump()
		m.composerRev.Bump()
		m.drawerRev.Bump()
	})
	m.saveSettingsAsync()
	m.refreshSkillsAsync(clean)
	m.refreshContextBreakdown()
}

// exportLocal writes a local markdown/text/mail/calendar draft file directly without a nagging confirmation modal.
func (m *Module) exportLocal(kind, title, text string, start time.Time) {
	if m.h == nil || m.h.IsDemo() {
		return
	}
	dir := m.h.DataDir()
	if dir == "" {
		m.report(assistant.ErrStore)
		return
	}
	openShell := !m.h.DisableDesktop()
	m.background(func(ctx context.Context) {
		var (
			path string
			err  error
		)
		if kind == "markdown" || kind == "md" {
			var ext, body string
			ext, body, err = assistant.DraftFile("markdown", title, text, start)
			if err == nil {
				exportsDir := filepath.Join(dir, "assistant", "exports")
				fileName := fmt.Sprintf("AgentDeck_%s_%s%s", time.Now().Format("20060102_150405"), uuid.NewString()[:8], ext)
				path = filepath.Join(exportsDir, fileName)
				err = assistant.ExportMarkdownToFile(path, body)
			}
		} else {
			ext, body, derr := assistant.DraftFile(kind, title, text, start)
			err = derr
			if err == nil {
				path, err = assistant.OpenableResult(dir, ext, body)
			}
		}
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				m.report(err)
				return
			}
			if openShell {
				_ = mygo.Shell.OpenPath(path)
			}
			m.h.Toast(host.ToastSpec{
				Title:       tr("export"),
				Description: filepath.Base(path),
				Kind:        "success",
			})
		})
	})
}
