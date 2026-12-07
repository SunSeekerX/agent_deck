package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
)

const sharedAnnotationParticipantName = "session_annotations"

// SessionAnnotation 描述单条对话会话的本地置顶、备注与标签元数据（由会话页与 Chat 共享单一真源）。
type SessionAnnotation struct {
	Pinned    bool     `json:"pinned,omitempty"`
	Note      string   `json:"note,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	UpdatedAt int64    `json:"updatedAt,omitempty"`
}

// SessionAnnotationStore 是 session_annotations.json 的进程级单一真源与串行落盘管理器，
// 防止 sessions/ui 与 chat/ui 维护各自副本而整文件互相覆盖导致收藏与备注丢失。
type SessionAnnotationStore struct {
	host     HostContext
	mu       sync.RWMutex
	items    map[string]SessionAnnotation
	loaded   bool
	loading  bool
	savePart *SerialSaveParticipant[map[string]SessionAnnotation]
}

// SharedAnnotationStore 返回绑定在 HostContext.Services() 上的唯一共享会话标注存储实例。
func SharedAnnotationStore(h HostContext) *SessionAnnotationStore {
	if h == nil {
		return NewSessionAnnotationStore(nil)
	}
	if existing, ok := UseService[*SessionAnnotationStore](h); ok && existing != nil {
		return existing
	}
	st := NewSessionAnnotationStore(h)
	ProvideService[*SessionAnnotationStore](h, st)
	return st
}

// NewSessionAnnotationStore 创建会话标注共享存储并向宿主 SaveCoordinator 注册单一串行落盘队列。
func NewSessionAnnotationStore(h HostContext) *SessionAnnotationStore {
	st := &SessionAnnotationStore{
		host:  h,
		items: map[string]SessionAnnotation{},
	}
	st.registerSaveParticipant()
	return st
}

func (s *SessionAnnotationStore) filePath() string {
	if s == nil || s.host == nil {
		return ""
	}
	dir := strings.TrimSpace(s.host.DataDir())
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "config", "session_annotations.json")
}

func (s *SessionAnnotationStore) registerSaveParticipant() {
	if s.savePart != nil {
		return
	}
	factory := func() *uistore.SerialSaveQueue[map[string]SessionAnnotation] {
		var q *uistore.SerialSaveQueue[map[string]SessionAnnotation]
		q = uistore.NewSerialSaveQueue[map[string]SessionAnnotation](
			func(snap map[string]SessionAnnotation) error {
				p := s.filePath()
				if p == "" {
					return nil
				}
				raw, err := json.MarshalIndent(snap, "", "  ")
				if err != nil {
					return err
				}
				return appcfg.AtomicWriteFile(p, append(raw, '\n'), 0o600)
			},
			func(seq uint64, latest bool, err error) {
				if !latest || err == nil || s.host == nil {
					return
				}
				s.host.UpdateUI(func() {
					if !q.IsLatestError(seq) {
						return
					}
					s.host.Toast(ToastSpec{
						Title:       i18n.T("t_sessions_annot_save_failed"),
						Description: i18n.FormatError(err),
						Kind:        "error",
					})
				})
			},
		)
		return q
	}
	s.savePart = NewSerialSaveParticipant(nil, factory)
	if s.host != nil && s.host.SaveQueues() != nil {
		s.host.SaveQueues().Register(sharedAnnotationParticipantName, s.savePart)
	}
}

// EnsureLoaded 惰性从磁盘加载 session_annotations.json，并合并已在内存中进行的最新修改。
func (s *SessionAnnotationStore) EnsureLoaded() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.loaded || s.loading {
		s.mu.Unlock()
		return
	}
	if s.host == nil || s.host.IsDemo() || s.filePath() == "" {
		s.loaded = true
		s.mu.Unlock()
		return
	}
	p := s.filePath()
	s.loading = true
	s.mu.Unlock()

	go func() {
		loaded := map[string]SessionAnnotation{}
		if raw, err := os.ReadFile(p); err == nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, &loaded)
		}
		apply := func() {
			s.mu.Lock()
			// A write may have synchronously loaded and changed the store while this callback was queued.
			if s.loaded {
				s.mu.Unlock()
				return
			}
			s.loading = false
			s.loaded = true
			if s.items == nil {
				s.items = map[string]SessionAnnotation{}
			}
			for k, v := range loaded {
				if cur, exists := s.items[k]; !exists || v.UpdatedAt > cur.UpdatedAt {
					s.items[k] = cloneSessionAnnotation(v)
				}
			}
			s.mu.Unlock()
			if s.host != nil && s.host.Events() != nil {
				uistore.Publish(s.host.Events(), SessionAnnotationsChangedEvent{})
			}
		}
		if s.host != nil {
			s.host.UpdateUI(apply)
		} else {
			apply()
		}
	}()
}

// LoadSync 同步从磁盘加载并与当前内存标注合并（主要供单测或首次写入前保障不丢失既有落盘数据）。
func (s *SessionAnnotationStore) loadSyncLocked() {
	if s.loaded || s.host == nil || s.host.IsDemo() {
		s.loaded = true
		return
	}
	p := s.filePath()
	if p == "" {
		s.loaded = true
		return
	}
	if raw, err := os.ReadFile(p); err == nil && len(raw) > 0 {
		loaded := map[string]SessionAnnotation{}
		if json.Unmarshal(raw, &loaded) == nil {
			if s.items == nil {
				s.items = map[string]SessionAnnotation{}
			}
			for k, v := range loaded {
				if cur, exists := s.items[k]; !exists || v.UpdatedAt > cur.UpdatedAt {
					s.items[k] = cloneSessionAnnotation(v)
				}
			}
		}
	}
	s.loaded = true
	s.loading = false
}

// Get 返回指定会话键的标注副本。
func (s *SessionAnnotationStore) Get(key string) SessionAnnotation {
	if s == nil || strings.TrimSpace(key) == "" {
		return SessionAnnotation{}
	}
	s.mu.RLock()
	a := cloneSessionAnnotation(s.items[key])
	s.mu.RUnlock()
	return a
}

// IsPinned 返回指定会话是否已收藏/置顶。
func (s *SessionAnnotationStore) IsPinned(key string) bool {
	return s.Get(key).Pinned
}

// PinnedCount 返回当前已收藏/置顶的会话总数。
func (s *SessionAnnotationStore) PinnedCount() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	n := 0
	for _, a := range s.items {
		if a.Pinned {
			n++
		}
	}
	s.mu.RUnlock()
	return n
}

// Snapshot 返回当前全部标注的深拷贝副本。
func (s *SessionAnnotationStore) Snapshot() map[string]SessionAnnotation {
	if s == nil {
		return map[string]SessionAnnotation{}
	}
	s.mu.RLock()
	out := make(map[string]SessionAnnotation, len(s.items))
	for k, v := range s.items {
		out[k] = cloneSessionAnnotation(v)
	}
	s.mu.RUnlock()
	return out
}

// TogglePin 切换指定会话的收藏/置顶状态并排队持久化，返回切换后的状态。
func (s *SessionAnnotationStore) TogglePin(key string) bool {
	if s == nil || strings.TrimSpace(key) == "" {
		return false
	}
	s.mu.Lock()
	s.loadSyncLocked()
	cur := s.items[key]
	cur.Pinned = !cur.Pinned
	cur.UpdatedAt = time.Now().UnixMilli()
	if !cur.Pinned && strings.TrimSpace(cur.Note) == "" && len(cur.Tags) == 0 {
		delete(s.items, key)
	} else {
		s.items[key] = cloneSessionAnnotation(cur)
	}
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.enqueueSave(snap, key)
	return cur.Pinned
}

// SetPinnedBatch 在单次加锁与单次快照保存中批量设置多条会话的置顶状态（O(N) 避免逐条深拷）。
func (s *SessionAnnotationStore) SetPinnedBatch(keys []string, pinned bool) int {
	if s == nil || len(keys) == 0 {
		return 0
	}
	s.mu.Lock()
	s.loadSyncLocked()
	now := time.Now().UnixMilli()
	changed := 0
	seen := make(map[string]bool, len(keys))
	for _, rawKey := range keys {
		key := strings.TrimSpace(rawKey)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		cur := s.items[key]
		if cur.Pinned == pinned {
			continue
		}
		cur.Pinned = pinned
		cur.UpdatedAt = now
		if !cur.Pinned && strings.TrimSpace(cur.Note) == "" && len(cur.Tags) == 0 {
			delete(s.items, key)
		} else {
			s.items[key] = cloneSessionAnnotation(cur)
		}
		changed++
	}
	if changed == 0 {
		s.mu.Unlock()
		return 0
	}
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.enqueueSave(snap, "batch_pin")
	return changed
}

// SetNote 更新指定会话的备注与标签并排队持久化。
func (s *SessionAnnotationStore) SetNote(key, note string, tags []string) {
	if s == nil || strings.TrimSpace(key) == "" {
		return
	}
	s.mu.Lock()
	s.loadSyncLocked()
	cur := s.items[key]
	cur.Note = strings.TrimSpace(note)
	cur.Tags = append([]string(nil), tags...)
	cur.UpdatedAt = time.Now().UnixMilli()
	if !cur.Pinned && cur.Note == "" && len(cur.Tags) == 0 {
		delete(s.items, key)
	} else {
		s.items[key] = cloneSessionAnnotation(cur)
	}
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.enqueueSave(snap, key)
}

// Flush 立即同步冲刷所有待落盘标注到磁盘。
func (s *SessionAnnotationStore) Flush() error {
	if s == nil || s.savePart == nil {
		return nil
	}
	return s.savePart.Flush()
}

func (s *SessionAnnotationStore) snapshotLocked() map[string]SessionAnnotation {
	out := make(map[string]SessionAnnotation, len(s.items))
	for k, v := range s.items {
		out[k] = cloneSessionAnnotation(v)
	}
	return out
}

func (s *SessionAnnotationStore) enqueueSave(snap map[string]SessionAnnotation, key string) {
	if s.host != nil && !s.host.IsDemo() && s.filePath() != "" {
		if s.savePart == nil {
			s.registerSaveParticipant()
		}
		s.savePart.Queue().Enqueue(snap, 250*time.Millisecond)
	}
	if s.host != nil && s.host.Events() != nil {
		uistore.Publish(s.host.Events(), SessionAnnotationsChangedEvent{SessionKey: key})
	}
}

func cloneSessionAnnotation(a SessionAnnotation) SessionAnnotation {
	out := a
	if len(a.Tags) > 0 {
		out.Tags = append([]string(nil), a.Tags...)
	}
	return out
}
