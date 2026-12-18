package sessions

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"agent_deck/internal/kit/i18n"
)

var (
	vibeLogName     = regexp.MustCompile(`^([0-9]{16}-[0-9a-f]{32}|[0-9]+)\.jsonl$`)
	vibeJournalName = regexp.MustCompile(`^[0-9]{16}\.jsonl$`)
	dshLogName      = regexp.MustCompile(`^session(\.v[1-9][0-9]*)?\.jsonl(\.zstd)?$`)
)

type sessionRecord struct {
	path string
	info os.FileInfo
}

func ownershipError() error {
	return i18n.NewError("t_sessions_record_ownership", "The session files changed or their owner could not be verified. Refresh the list and try again.", nil, nil)
}

func isOriginalRecordPath(path, resolved string) bool {
	if runtime.GOOS == "windows" && !strings.HasPrefix(path, `\\`) {
		return strings.EqualFold(filepath.Clean(path), filepath.Clean(resolved))
	}
	return filepath.Clean(path) == filepath.Clean(resolved)
}

func HasMultipleRecordFiles(meta SessionMeta) bool {
	return meta.AgentID == "kimi" || meta.AgentID == "mistral_vibe" || meta.AgentID == "dsh"
}

func verifiedRecord(path string) (sessionRecord, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return sessionRecord{}, err
	}
	if !info.Mode().IsRegular() {
		return sessionRecord{}, ownershipError()
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return sessionRecord{}, err
	}
	if !isOriginalRecordPath(path, resolved) {
		return sessionRecord{}, ownershipError()
	}
	return sessionRecord{path, info}, nil
}

func (r sessionRecord) unchanged() bool {
	current, err := verifiedRecord(r.path)
	return err == nil && os.SameFile(current.info, r.info) && current.info.Size() == r.info.Size() && current.info.ModTime().Equal(r.info.ModTime())
}

func sessionParent(path string, n int) string {
	for range n {
		path = filepath.Dir(path)
	}
	return path
}

func dshRecordOwner(path string) (string, error) {
	var id string
	err := readDSHJSONLLines(path, 2<<20, func(b []byte) error {
		var rec map[string]any
		if json.Unmarshal(b, &rec) != nil || asString(rec["type"]) != "session" {
			return nil
		}
		id = firstNonEmpty(strFromMap(rec, "id", "sessionId"), strFromMap(dshEventPayload(rec), "id", "sessionId"))
		return io.EOF
	})
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return id, nil
}

func sessionRecordFiles(meta SessionMeta, src string) (string, []sessionRecord, error) {
	if meta.SessionID == "" || !filepath.IsAbs(src) {
		return "", nil, ownershipError()
	}
	dir := filepath.Dir(src)
	var records []sessionRecord
	var source os.FileInfo
	add := func(path string) error {
		rec, err := verifiedRecord(path)
		if errors.Is(err, os.ErrNotExist) && path != src {
			return nil
		}
		if err != nil {
			return err
		}
		if path == src {
			source = rec.info
		}
		records = append(records, rec)
		return nil
	}
	addNames := func(names ...string) error {
		for _, name := range names {
			if err := add(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
				return err
			}
		}
		return nil
	}
	switch meta.AgentID {
	case "kimi":
		if filepath.Base(dir) == "main" && filepath.Base(filepath.Dir(dir)) == "agents" {
			dir = sessionParent(dir, 2)
		}
		root := sessionParent(dir, 2)
		if filepath.Base(dir) != meta.SessionID || filepath.Base(root) != "sessions" ||
			(filepath.Base(filepath.Dir(root)) != ".kimi-code" && filepath.Base(filepath.Dir(root)) != ".kimi") {
			return "", nil, ownershipError()
		}
		if err := addNames("agents/main/wire.jsonl", "context.jsonl", "wire.jsonl", "state.json", "session-meta/state.json", "metadata.json"); err != nil {
			return "", nil, err
		}
		for _, rec := range records {
			if filepath.Ext(rec.path) != ".json" {
				continue
			}
			b, truncated, err := readFilePreview(rec.path, maxEcosystemMetaJSONBytes)
			var state map[string]any
			if err != nil || truncated || json.Unmarshal(b, &state) != nil || state == nil {
				return "", nil, ownershipError()
			}
			if id := strFromMap(state, "session_id", "sessionId"); id != "" && id != meta.SessionID {
				return "", nil, ownershipError()
			}
		}
	case "dsh":
		root := sessionParent(dir, 2)
		if filepath.Base(filepath.Dir(dir)) == "sessions" {
			root = filepath.Dir(dir)
		}
		if filepath.Base(root) != "sessions" || filepath.Base(filepath.Dir(root)) != ".dsh" {
			return "", nil, ownershipError()
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			return "", nil, err
		}
		for _, f := range files {
			if !dshLogName.MatchString(f.Name()) {
				continue
			}
			p := filepath.Join(dir, f.Name())
			if err := add(p); err != nil {
				return "", nil, err
			}
			id, err := dshRecordOwner(p)
			if err != nil || id != meta.SessionID {
				return "", nil, ownershipError()
			}
		}
	case "mistral_vibe":
		if filepath.Base(dir) == "logs" && vibeLogName.MatchString(filepath.Base(src)) {
			dir = filepath.Dir(dir)
		}
		base := filepath.Dir(dir)
		unified := filepath.Base(base) == "unified"
		if unified {
			base = filepath.Dir(base)
		}
		if filepath.Base(base) != "session" || filepath.Base(filepath.Dir(base)) != "logs" || filepath.Base(sessionParent(base, 2)) != ".vibe" {
			return "", nil, ownershipError()
		}
		if err := addNames("meta.json", "messages.jsonl", "tool-calls.jsonl", "host-effects.jsonl"); err != nil {
			return "", nil, err
		}
		identity := filepath.Base(dir)
		for _, rec := range records {
			if filepath.Base(rec.path) != "meta.json" {
				continue
			}
			var data map[string]any
			b, truncated, err := readFilePreview(rec.path, maxEcosystemMetaJSONBytes)
			if err != nil || truncated || json.Unmarshal(b, &data) != nil || data == nil {
				return "", nil, ownershipError()
			}
			identity = firstNonEmpty(strFromMap(data, "session_id", "sessionId", "id"), identity)
		}
		if identity != meta.SessionID {
			return "", nil, ownershipError()
		}
		if unified {
			for _, sub := range []string{"logs", "journal"} {
				parent := filepath.Join(dir, sub)
				files, err := os.ReadDir(parent)
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					return "", nil, err
				}
				for _, f := range files {
					name := f.Name()
					if (sub == "logs" && vibeLogName.MatchString(strings.TrimSuffix(name, ".gz"))) ||
						(sub == "journal" && vibeJournalName.MatchString(name)) {
						if err := add(filepath.Join(parent, name)); err != nil {
							return "", nil, err
						}
					}
				}
			}
		}
	default:
		return "", nil, ownershipError()
	}
	if source == nil {
		return "", nil, ownershipError()
	}
	size, mtime := source.Size(), source.ModTime().UnixMilli()
	if meta.AgentID == "mistral_vibe" && filepath.Base(src) == "meta.json" {
		for _, f := range records {
			if filepath.Base(filepath.Dir(f.path)) == "logs" && filepath.Ext(f.path) == ".jsonl" {
				size += f.info.Size()
				mtime = max(mtime, f.info.ModTime().UnixMilli())
			}
		}
	}
	if (meta.SourceMtime != 0 && meta.SourceMtime != mtime) || (meta.SourceSize != 0 && meta.SourceSize != size) {
		return "", nil, ownershipError()
	}
	return dir, records, nil
}

// Stage only verified records on the same volume. If any move fails, put earlier records back.
func deleteSessionRecords(meta SessionMeta, src string) error {
	dir, records, err := sessionRecordFiles(meta, src)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".agentdeck-delete-")
	if err != nil {
		return err
	}
	staged := func(i int) string { return filepath.Join(stage, fmt.Sprint(i)) }
	rollback := func(first, n int, cause error) error {
		for i := n - 1; i >= first; i-- {
			dst := records[i].path
			if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
				cause = errors.Join(cause, ownershipError())
				continue
			}
			cause = errors.Join(cause, os.Rename(staged(i), dst))
		}
		return errors.Join(cause, os.Remove(stage))
	}
	for i, rec := range records {
		if !rec.unchanged() {
			return rollback(0, i, ownershipError())
		}
		if err := os.Rename(rec.path, staged(i)); err != nil {
			return rollback(0, i, err)
		}
		info, err := os.Lstat(staged(i))
		if err != nil || !os.SameFile(info, rec.info) {
			return rollback(0, i+1, ownershipError())
		}
	}
	for i, r := range records {
		info, err := os.Lstat(staged(i))
		if err != nil || !os.SameFile(info, r.info) || info.Size() != r.info.Size() || !info.ModTime().Equal(r.info.ModTime()) {
			return rollback(0, len(records), ownershipError())
		}
		if _, err := os.Lstat(r.path); !errors.Is(err, os.ErrNotExist) {
			return rollback(0, len(records), ownershipError())
		}
	}
	for i := range records {
		if err := os.Remove(staged(i)); err != nil {
			return rollback(i, len(records), err)
		}
	}
	return os.Remove(stage)
}
