package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/secret_vault"
	"github.com/google/uuid"
)

// Only ciphertext reaches the atomic writer, including task instructions,
// evidence, mail settings and webhook URLs. Bind each record to its name.
type store struct{ root string }

func taskStore(dir string) store { return store{filepath.Join(dir, "assistant")} }
func (s store) write(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil || len(b) > 26<<20 {
		return ErrStore
	}
	sealed, err := secretvault.ProtectWithDomain(string(b), "assistant.v1/"+name)
	if err != nil {
		return ErrStore
	}
	if err = os.MkdirAll(s.root, 0700); err != nil {
		return ErrStore
	}
	if err = appcfg.AtomicWriteFile(filepath.Join(s.root, name), []byte(sealed), 0600); err != nil {
		return ErrStore
	}
	return nil
}
func (s store) read(name string, v any) error {
	p := filepath.Join(s.root, name)
	info, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 48<<20 || info.Size() == 0 {
		return ErrStore
	}
	f, err := os.Open(p)
	if err != nil {
		return ErrStore
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return ErrStore
	}
	b, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || int64(len(b)) != info.Size() {
		return ErrStore
	}
	value, err := secretvault.UnprotectWithDomain(string(b), "assistant.v1/"+name)
	if err != nil || json.Unmarshal([]byte(value), v) != nil {
		return ErrStore
	}
	return nil
}

func (s store) load() (map[string]Task, int, error) {
	all := map[string]Task{}
	entries, err := os.ReadDir(s.root)
	if errors.Is(err, os.ErrNotExist) {
		return all, 0, nil
	}
	if err != nil {
		return nil, 0, ErrStore
	}
	damaged := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".task") {
			continue
		}
		var t Task
		name := e.Name()
		if s.read(name, &t) != nil || name != t.ID+".task" || !validTaskRecord(t) {
			damaged++
			continue
		}
		all[t.ID] = t
	}
	return all, damaged, nil
}

// Unrecognized states must never be dispatched by an older app version.
func validTaskRecord(t Task) bool {
	if uuid.Validate(t.ID) != nil || uuid.Validate(t.Current.ID) != nil || t.Request.Validate() != nil {
		return false
	}
	if t.Schedule == (Schedule{}) {
		if t.Automatic || !t.Next.IsZero() {
			return false
		}
	} else if !t.Schedule.Valid() || t.Next.IsZero() {
		return false
	}
	if t.Automatic && (t.Request.Delivery.Channel == Draft || t.Request.Delivery.Channel == Submit && t.AuthorizedForm == "") {
		return false
	}
	switch t.Current.Phase {
	case Review, Done, Canceled, Failed, Interrupted, Uncertain, Undone:
		return true
	}
	return t.Current.Phase.Busy()
}

func (s store) put(t Task) error {
	if uuid.Validate(t.ID) != nil {
		return ErrInvalid
	}
	if err := s.write(t.ID+".task", t); err != nil {
		return fmt.Errorf("%w: %s", ErrStore, t.ID)
	}
	return nil
}
func (s store) remove(id string) error {
	if uuid.Validate(id) != nil {
		return ErrInvalid
	}
	if err := os.Remove(filepath.Join(s.root, id+".task.bak")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ErrStore
	}
	if err := os.Remove(filepath.Join(s.root, id+".task")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ErrStore
	}
	return nil
}

func (s store) hasConfirmedProposal(t Task) bool {
	parts := strings.Split(t.Request.OriginProposalID, ":")
	if len(parts) != 3 || uuid.Validate(parts[0]) != nil {
		return false
	}
	var c Conversation
	if s.read(parts[0]+".chat", &c) != nil || c.ID != parts[0] {
		return false
	}
	for _, turn := range c.Turns {
		if turn.Reply.ID != parts[1] {
			continue
		}
		for _, step := range turn.Reply.Steps {
			p := step.ScheduleProposal
			if step.ID == parts[2] && p != nil && p.Confirmed && !p.Dismissed && p.TaskID == t.ID {
				return true
			}
		}
	}
	return false
}
