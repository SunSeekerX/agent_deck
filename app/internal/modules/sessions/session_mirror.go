package sessions

import (
	"database/sql"
	"fmt"
	"hash/fnv"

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
	const sigQuery = `SELECT COUNT(*), COALESCE(SUM(source_mtime), 0), COALESCE(SUM(source_size), 0), COALESCE(SUM(last_active_at), 0), COALESCE(SUM(meta_ver), 0), COALESCE(SUM(message_count), 0), COALESCE(SUM(total_input_tokens), 0), COALESCE(SUM(total_output_tokens), 0) FROM sessions_meta`
	var coreCnt, coreMtime, coreSize, coreActive, coreMetaVer, coreMsgs, coreInTok, coreOutTok int64
	if err := coreDB.QueryRow(sigQuery).Scan(&coreCnt, &coreMtime, &coreSize, &coreActive, &coreMetaVer, &coreMsgs, &coreInTok, &coreOutTok); err != nil {
		return false
	}
	var mirrorCnt, mirrorMtime, mirrorSize, mirrorActive, mirrorMetaVer, mirrorMsgs, mirrorInTok, mirrorOutTok int64
	if err := mirrorDB.QueryRow(sigQuery).Scan(&mirrorCnt, &mirrorMtime, &mirrorSize, &mirrorActive, &mirrorMetaVer, &mirrorMsgs, &mirrorInTok, &mirrorOutTok); err != nil {
		return false
	}
	if coreCnt != mirrorCnt || coreMtime != mirrorMtime || coreSize != mirrorSize || coreActive != mirrorActive ||
		coreMetaVer != mirrorMetaVer || coreMsgs != mirrorMsgs || coreInTok != mirrorInTok || coreOutTok != mirrorOutTok {
		return false
	}
	coreFP, err := sessionMirrorPreviewFingerprint(coreDB)
	if err != nil {
		return false
	}
	mirrorFP, err := sessionMirrorPreviewFingerprint(mirrorDB)
	if err != nil {
		return false
	}
	return coreFP == mirrorFP
}

func sessionMirrorPreviewFingerprint(db *sql.DB) (uint64, error) {
	rows, err := db.Query(`SELECT session_key, title, summary, first_message, last_message, last_message_role, end_status, model FROM sessions_meta ORDER BY session_key ASC`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	h := fnv.New64a()
	sep := []byte{0}
	var k, title, summary, firstMsg, lastMsg, lastRole, endStatus, model string
	for rows.Next() {
		if err := rows.Scan(&k, &title, &summary, &firstMsg, &lastMsg, &lastRole, &endStatus, &model); err != nil {
			return 0, err
		}
		for _, field := range [...]string{k, title, summary, firstMsg, lastMsg, lastRole, endStatus, model} {
			_, _ = h.Write([]byte(field))
			_, _ = h.Write(sep)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return h.Sum64(), nil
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
