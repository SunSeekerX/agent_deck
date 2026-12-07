package storage

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	zvec "github.com/zvec-ai/zvec-go"
)

// replaceCompactFTSFile 先完整构建新库，再同目录替换；旧库及其日志文件绝不逐项删除。
func replaceCompactFTSFile(dbPath string, docs []preservedSearchDoc) error {
	f, err := os.CreateTemp(filepath.Dir(dbPath), ".search_rebuild_*.db")
	if err != nil {
		return err
	}
	stagedPath := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(stagedPath)
		return err
	}
	defer func() {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			_ = os.Remove(stagedPath + suffix)
		}
	}()
	db, err := openFTSDB(stagedPath)
	if err != nil {
		return err
	}
	defer db.Close()
	staged := &SearchEngine{ftsDB: db, ftsPath: stagedPath}
	if err := staged.initFTSSchema(); err != nil {
		return err
	}
	if err := staged.restorePreservedDocsLocked(docs); err != nil {
		return err
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM search_docs`).Scan(&count); err != nil {
		return err
	}
	if count != len(docs) {
		return fmt.Errorf("incomplete search index rebuild: saved %d of %d documents", count, len(docs))
	}
	var check string
	if err := db.QueryRow(`PRAGMA quick_check`).Scan(&check); err != nil || check != "ok" {
		return fmt.Errorf("search index verification failed: %s (%v)", check, err)
	}
	if err := prepareFTSReplacement(db); err != nil {
		return err
	}
	if err := db.Close(); err != nil {
		return err
	}
	stagedFile, err := os.OpenFile(stagedPath, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	syncErr := stagedFile.Sync()
	closeErr := stagedFile.Close()
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}

	// 由 SQLite 自己完成日志恢复和检查点；任何失败都保留原始文件组。
	original, err := sql.Open("sqlite3", strings.Replace(sqliteReadOnlyAllowTempURI(dbPath), "mode=ro", "mode=rw", 1))
	if err != nil {
		return err
	}
	original.SetMaxOpenConns(1)
	prepareErr := prepareFTSReplacement(original)
	closeErr = original.Close()
	if prepareErr != nil {
		return prepareErr
	}
	if closeErr != nil {
		return closeErr
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(dbPath + suffix); err == nil {
			return fmt.Errorf("search index journal is still in use: %s", dbPath+suffix)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return os.Rename(stagedPath, dbPath)
}

func prepareFTSReplacement(db *sql.DB) error {
	var busy, pages, checkpointed int
	if err := db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &pages, &checkpointed); err != nil {
		return err
	}
	if busy != 0 || pages != checkpointed {
		return fmt.Errorf("search index checkpoint is busy")
	}
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode=DELETE`).Scan(&mode); err != nil {
		return err
	}
	if !strings.EqualFold(mode, "delete") {
		return fmt.Errorf("search index journal mode is still %s", mode)
	}
	return nil
}

// recoverTrigramBodyTokens 按位置拼回重叠三字符片段，再按当前词项规则分词。
func recoverTrigramBodyTokens(db *sql.DB, table string, ids []int64, add func(int64, string)) error {
	if _, err := db.Exec(`CREATE VIRTUAL TABLE temp._rebuild_trigram_vocab USING fts5vocab(main, ` + table + `, instance)`); err != nil {
		return err
	}
	defer db.Exec(`DROP TABLE temp._rebuild_trigram_vocab`)
	for _, id := range ids {
		rows, err := db.Query(`SELECT col, offset, term FROM temp._rebuild_trigram_vocab WHERE doc=? ORDER BY col, offset`, id)
		if err != nil {
			return err
		}
		var body strings.Builder
		var lastCol string
		var lastOffset int64 = -2
		var tail string
		for rows.Next() {
			var col sql.NullString
			var offset sql.NullInt64
			var term string
			if err := rows.Scan(&col, &offset, &term); err != nil {
				rows.Close()
				return err
			}
			runes := []rune(term)
			if !col.Valid || !offset.Valid || len(runes) != 3 {
				rows.Close()
				return fmt.Errorf("cannot safely recover trigram positions for document %d", id)
			}
			if col.String == lastCol && offset.Int64 == lastOffset+1 && string(runes[:2]) == tail {
				body.WriteRune(runes[2])
			} else {
				body.WriteByte(' ')
				body.WriteString(term)
			}
			lastCol, lastOffset, tail = col.String, offset.Int64, string(runes[1:])
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, token := range strings.Fields(buildBodySearchTokens(body.String())) {
			add(id, token)
		}
	}
	return nil
}

func (s *SearchEngine) restorePreservedVectors(docs []preservedSearchDoc) {
	if !s.zvecActive || s.zvecCol == nil {
		return
	}
	for _, d := range docs {
		emb := decodeSearchEmbedding(d.Embedding)
		if len(emb) != embeddingDim {
			emb = EmbedText128(buildSearchTokens(d.Title+" "+d.Summary+" "+d.ProjectDir) + " " + d.BodyTokens)
		}
		zdoc := zvec.NewDoc()
		zdoc.SetPK(d.Key)
		_ = zdoc.AddStringField("doc_type", d.DocType)
		_ = zdoc.AddStringField("agent_id", d.AgentID)
		_ = zdoc.AddStringField("env_id", d.EnvID)
		_ = zdoc.AddVectorFP32Field("embedding", emb)
		_, err := s.zvecCol.Upsert([]*zvec.Doc{zdoc})
		zdoc.Destroy()
		if err != nil {
			// SQLite 保留完整检索记录，向量后端不可用时降级至 FTS。
			_ = s.zvecCol.Close()
			s.zvecCol, s.zvecActive = nil, false
			return
		}
	}
}
