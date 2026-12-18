package ui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	codews "agent_deck/internal/modules/code_workspace"
)

// A missing target is a distinct state. Only an explicit not-exist permits creation.
type editorDiskSnapshot struct {
	path string
	info os.FileInfo
	data []byte
}

func readEditorDisk(path string) (editorDiskSnapshot, error) {
	s := editorDiskSnapshot{path: path}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return s, err
	}
	if !info.Mode().IsRegular() {
		return s, fmt.Errorf("not a regular file: %s", path)
	}
	s.info = info
	s.data, err = io.ReadAll(f)
	return s, err
}

func (s editorDiskSnapshot) check() error {
	cur, err := readEditorDisk(s.path)
	if err != nil {
		return err
	}
	if s.info == nil && cur.info == nil {
		return nil
	}
	if s.info == nil || cur.info == nil || !os.SameFile(s.info, cur.info) || !s.info.ModTime().Equal(cur.info.ModTime()) || !bytes.Equal(s.data, cur.data) {
		return errEditorTargetChanged
	}
	return nil
}

// Publish a complete file under a previously unused name, without replacing a
// file created after the existence check. Both names live in the same directory.
func createEditorFile(path string, data []byte) error {
	_, err := (editorDiskSnapshot{path: path}).replace(data)
	return err
}

func (s editorDiskSnapshot) replace(data []byte) (os.FileInfo, error) {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".agent_deck_export_*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if s.info != nil {
		err = f.Chmod(s.info.Mode().Perm())
	}
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	// File.Stat captures the Windows file ID while the temporary name still exists.
	verify, err := os.Open(f.Name())
	if err != nil {
		return nil, err
	}
	written, err := verify.Stat()
	verify.Close()
	if err != nil {
		return nil, err
	}
	if err = s.check(); err != nil {
		return nil, err
	}
	if s.info == nil {
		err = codews.RenamePathNoReplace(f.Name(), s.path)
	} else {
		err = os.Rename(f.Name(), s.path)
	}
	if err != nil {
		return nil, err
	}
	return written, nil
}

func (s editorDiskSnapshot) undo(written os.FileInfo, data []byte) error {
	cur := editorDiskSnapshot{path: s.path, info: written, data: data}
	if err := cur.check(); err != nil {
		return fmt.Errorf("rollback skipped for %s: %w", s.path, err)
	}
	if s.info == nil {
		return os.Remove(s.path)
	}
	if bytes.Equal(s.data, data) {
		return nil
	}
	_, err := cur.replace(s.data)
	return err
}

func (s editorDiskSnapshot) historyText() (string, string, string, bool) {
	if s.info == nil || len(s.data) > codews.MaxLocalHistoryFileBytes {
		return "", "", "", false
	}
	txt, enc, bin := codews.DetectAndDecodeText(s.data)
	return txt, enc, codews.DetectLineEnding(txt), !bin
}
