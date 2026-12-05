package storage

import (
	"database/sql"
	"errors"
)

var ErrSessionsMirrorUnavailable = errors.New("session mirror synchronization is pending; retry after the desktop session index has synchronized")

type SQLReader interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func checkSessionsMirrorReady(db SQLReader) error {
	var ready string
	if err := db.QueryRow(`SELECT val FROM search_meta WHERE key='sessions_mirror_ready'`).Scan(&ready); err != nil {
		return errors.Join(ErrSessionsMirrorUnavailable, err)
	}
	if ready != "1" {
		return ErrSessionsMirrorUnavailable
	}
	return nil
}

func (s *SearchEngine) SessionsMirrorReady() error {
	if s == nil {
		return ErrSessionsMirrorUnavailable
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.ftsDB == nil {
		return ErrSessionsMirrorUnavailable
	}
	return checkSessionsMirrorReady(s.ftsDB)
}

func (s *SearchEngine) InvalidateSessionsMirror() error {
	if s == nil {
		return ErrSessionsMirrorUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ftsDB == nil || s.readOnly {
		return ErrSessionsMirrorUnavailable
	}
	_, err := s.ftsDB.Exec(`INSERT INTO search_meta(key,val) VALUES('sessions_mirror_ready','0') ON CONFLICT(key) DO UPDATE SET val=excluded.val`)
	return err
}

// ReadSessions keeps readiness validation and mirror reads in one WAL snapshot.
func (h *Hub) ReadSessions(read func(SQLReader) error) error {
	if h == nil {
		return ErrSessionsMirrorUnavailable
	}
	if h.Core != nil && h.Core.DB() != nil {
		return read(h.Core.DB())
	}
	s := h.Search
	if s == nil {
		return ErrSessionsMirrorUnavailable
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.ftsDB == nil {
		return ErrSessionsMirrorUnavailable
	}
	tx, err := s.ftsDB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkSessionsMirrorReady(tx); err != nil {
		return err
	}
	return read(tx)
}
