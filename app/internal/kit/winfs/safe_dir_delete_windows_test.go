//go:build windows

package winfs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestPendingDeleteKeepsOriginalIdentityAndDoesNotOverwriteOnRollback(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	id, err := CapturePathIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	p, err := PreparePermanentDelete(t.Context(), target, id)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err = os.Rename(target, target+"_moved"); err == nil {
		t.Fatal("target was not pinned")
	}
	if err = p.Stage(); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err = p.Rollback(); err == nil {
		t.Fatal("new directory replaced")
	}
	if _, err = os.Stat(p.Path()); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err = p.Rollback(); err != nil {
		t.Fatal(err)
	}
	p.Close()
	if err = VerifyPathIdentity(target, id); err != nil {
		t.Fatal(err)
	}
	if err = VerifyPathIdentity(target, PathIdentity{}); !errors.Is(err, ErrTargetIdentityChanged) {
		t.Fatalf("unverified identity accepted: %v", err)
	}
}

func TestPendingDeleteLateLockPreservesRemainderAndReadonlyHardlink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(root, "outside")
	if err := os.WriteFile(external, []byte("safe"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(external, filepath.Join(target, "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(external, 0400); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(external, 0600)
	if err := os.WriteFile(filepath.Join(target, "z"), []byte("locked"), 0600); err != nil {
		t.Fatal(err)
	}
	id, err := CapturePathIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	p, err := PreparePermanentDelete(t.Context(), target, id)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err = p.Stage(); err != nil {
		t.Fatal(err)
	}
	if err = p.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(p.Path(), "z")
	handle, err := os.Open(locked)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if err = p.Purge(t.Context()); err == nil {
		t.Fatal("late lock reported success")
	}
	if err = p.Rollback(); err == nil {
		t.Fatal("partial contents restored over original")
	}
	if p.Path() == target {
		t.Fatal("lost location of remainder")
	}
	if body, err := os.ReadFile(locked); err != nil || string(body) != "locked" {
		t.Fatalf("lost remainder: %s %v", body, err)
	}
	if info, err := os.Stat(external); err != nil || info.Mode().Perm()&0200 != 0 {
		t.Fatalf("modified external link: %v %v", info, err)
	}
	handle.Close()
	p.Close()
	rem, err := CapturePathIdentity(p.Path())
	if err != nil || !rem.Matches(id) {
		t.Fatalf("unexpected object: %v", err)
	}
	if err = DeleteDirectoryAtomicPermanent(t.Context(), p.Path(), rem, nil); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(external); err != nil || string(body) != "safe" {
		t.Fatalf("damaged unrelated file: %v", err)
	}
}

func TestProtectedPathsCannotPanicOrLoseAncestor(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"C:.", "C:\\. ", "D:\\  ", "\\\\server\\share\\", "\\\\server\\c$\\Users\\a", "\\\\wsl$\\Ubuntu\\mnt\\c\\Users\\a", "\\\\wsl.localhost\\Ubuntu\\home\\a"} {
		if !IsProtectedSystemPath(p, false) {
			t.Errorf("not protected: %q", p)
		}
	}
	if !IsProtectedSystemPath("/mnt/c/Temp/../Windows", true) {
		t.Fatal("lexical bypass")
	}
}

func TestRecycleVerifiedRoundTrip(t *testing.T) {
	if os.Getenv("AGENTDECK_TEST_RECYCLE") != "1" {
		t.Skip("opt-in isolated Windows recycle test")
	}
	fixture, err := os.MkdirTemp(t.TempDir(), "agentdeck_recycle_test_")
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(fixture, "fixture.txt")
	if err = os.WriteFile(marker, []byte(filepath.Base(fixture)), 0600); err != nil {
		t.Fatal(err)
	}
	id, err := CapturePathIdentity(fixture)
	if err != nil {
		t.Fatal(err)
	}
	wrong := id
	wrong.FileIndexLo ^= 1
	if err = RecycleVerified(fixture, wrong); !errors.Is(err, ErrTargetIdentityChanged) {
		t.Fatalf("changed identity accepted: %v", err)
	}
	if err = RecycleVerified(fixture, id); err != nil {
		t.Fatalf("recycle failed: %v", err)
	}
	if _, err = os.Lstat(fixture); !os.IsNotExist(err) {
		t.Fatalf("fixture not moved %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	restore := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", `
$ErrorActionPreference='Stop'
$original = $env:AGENTDECK_RESTORE_TEST_DIR
$name = [IO.Path]::GetFileName($original)
if ($name -notmatch '^agentdeck_recycle_test_[0-9]+$' -or [IO.Directory]::Exists($original)) {throw 'unexpected fixture path'}
$bin=(New-Object -ComObject Shell.Application).Namespace(10)
$matching=@($bin.Items() | Where-Object {$_.Name -ceq $name -and $bin.GetDetailsOf($_,1) -eq [IO.Path]::GetDirectoryName($original)})
if($matching.Count -ne 1){throw 'unique fixture absent'}
$matching[0].InvokeVerb('undelete')
for($i=0;$i -lt 80 -and ![IO.File]::Exists([IO.Path]::Combine($original,'fixture.txt'));$i++){Start-Sleep -Milliseconds 100}
`)
	restore.Env = append(os.Environ(), "AGENTDECK_RESTORE_TEST_DIR="+fixture)
	if out, err := restore.CombinedOutput(); err != nil {
		t.Fatalf("restore %q failed: %v %s", fixture, err, out)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != filepath.Base(fixture) {
		t.Fatalf("missing restored test file %q %v", fixture, err)
	}
}
