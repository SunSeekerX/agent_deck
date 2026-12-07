package sessions

import (
	"database/sql"
	"fmt"

	"agent_deck/internal/core/storage"
)

func (s *Store) sessionMirrorMatchesCoreLocked(coreDB *sql.DB) bool {
	if coreDB == nil || s.hub == nil || s.hub.Search == nil {
		return false
	}
	mirrorDB := s.hub.Search.SessionsMirrorDB()
	if mirrorDB == nil {
		return false
	}
	const sigQuery = `SELECT COUNT(*), COALESCE(SUM(source_mtime), 0), COALESCE(SUM(source_size), 0), COALESCE(SUM(last_active_at), 0) FROM sessions_meta`
	var coreCnt, coreMtime, coreSize, coreActive int64
	if err := coreDB.QueryRow(sigQuery).Scan(&coreCnt, &coreMtime, &coreSize, &coreActive); err != nil {
		return false
	}
	var mirrorCnt, mirrorMtime, mirrorSize, mirrorActive int64
	if err := mirrorDB.QueryRow(sigQuery).Scan(&mirrorCnt, &mirrorMtime, &mirrorSize, &mirrorActive); err != nil {
		return false
	}
	return coreCnt == mirrorCnt && coreMtime == mirrorMtime && coreSize == mirrorSize && coreActive == mirrorActive
}

func (s *Store) ensureSessionMirrorLocked() error {
	if s.hub.Search == nil {
		return storage.ErrSessionsMirrorUnavailable
	}
	if s.hub.Search.SessionsMirrorReady() == nil {
		return nil
	}
	return s.rebuildSessionMirrorLocked()
}

func (s *Store) rebuildSessionMirrorLocked() error {
	if err := s.hub.Search.InvalidateSessionsMirror(); err != nil {
		return fmt.Errorf("invalidate session mirror: %w", err)
	}
	all, err := s.LoadAllSessions()
	if err != nil {
		return err
	}
	if err := s.hub.Search.PublishSessionsMirror(sessionMetasToMirrorRows(all), nil, true); err != nil {
		return fmt.Errorf("rebuild session mirror: %w", err)
	}
	return nil
}

func (s *Store) publishSessionMirrorLocked(keys, removed []string) error {
	var rows []storage.SessionMirrorRow
	for start := 0; start < len(keys); start += 400 {
		metas, err := s.loadSessionMetas(keys[start:min(start+400, len(keys))])
		if err != nil {
			return err
		}
		rows = append(rows, sessionMetasToMirrorRows(metas)...)
	}
	if err := s.hub.Search.PublishSessionsMirror(rows, removed, false); err != nil {
		return fmt.Errorf("publish session mirror: %w", err)
	}
	return nil
}
