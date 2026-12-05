//go:build windows

package disklens

import (
	"agent_deck/internal/modules/disk_lens/wslhelper"
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDiskFixWSLIsolatedFixture(t *testing.T) {
	if os.Getenv("RUN_DISK_FIX_WSL") != "1" {
		t.Skip("set RUN_DISK_FIX_WSL=1 for owned WSL fixtures")
	}
	var distro string
	for _, tg := range discoverWSLTargets() {
		if tg.Distro == "Ubuntu-22.04" {
			distro = tg.Distro
			break
		}
	}
	if distro == "" {
		t.Skip("Ubuntu-22.04 not installed")
	}
	run := func(input []byte, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "wsl.exe", append([]string{"-d", distro, "-e"}, args...)...)
		hideWinConsole(cmd)
		if input != nil {
			cmd.Stdin = bytes.NewReader(input)
		}
		return cmd.Output()
	}
	out, err := run(nil, "sh", "-c", "umask 077; mktemp -d /tmp/agent_deck_review_XXXXXXXX")
	if err != nil {
		t.Fatal(err)
	}
	root := strings.TrimSpace(string(out))
	if !strings.HasPrefix(root, "/tmp/agent_deck_review_") {
		t.Fatal("unexpected fixture path")
	}
	t.Logf("owned WSL fixture: %s", root)
	t.Cleanup(func() {
		if _, err := run(nil, "rm", "-rf", "--", root); err != nil {
			t.Errorf("cleanup %s: %v", root, err)
		}
	})
	elf, _, err := wslhelper.LinuxAMD64Binary()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(elf, "sh", "-c", `cat > "$1/helper" && chmod 700 "$1/helper"`, "_", root); err != nil {
		t.Fatal(err)
	}
	prep := `mkdir -- "$1/plain" "$1/plain " "$1/hardlinks"; printf wrong > "$1/plain/wrong"; printf right > "$1/plain /right"; printf payload > "$1/hardlinks/a"; ln -- "$1/hardlinks/a" "$1/hardlinks/b"`
	if _, err := run(nil, "sh", "-c", prep, "_", root); err != nil {
		t.Fatal(err)
	}
	t.Run("trailing_space_scan_root", func(t *testing.T) {
		want := root + "/plain "
		out, err := run(nil, root+"/helper", "-root", want)
		if err != nil {
			t.Fatal(err)
		}
		tr, _, _, err := ReadWireStream(bytes.NewReader(out), ScanTarget{Kind: TargetWSL, Distro: distro, Path: want}, EngineWSLHelper, nil)
		if err != nil {
			t.Fatal(err)
		}
		tr.Finalize()
		if len(tr.Nodes) != 2 || tr.NodeName(1) != "right" {
			t.Errorf("embedded scanner analyzed other directory: file=%q root=%q wanted root=%q", tr.NodeName(1), tr.RootPrefix, want)
		}
	})
	t.Run("hardlink_transfer", func(t *testing.T) {
		dir := root + "/hardlinks"
		out, err := run(nil, root+"/helper", "-root", dir)
		if err != nil {
			t.Fatal(err)
		}
		tr, _, _, err := ReadWireStream(bytes.NewReader(out), ScanTarget{Kind: TargetWSL, Distro: distro, Path: dir}, EngineWSLHelper, nil)
		if err != nil {
			t.Fatal(err)
		}
		tr.Finalize()
		var primary uint32
		for i := uint32(1); int(i) < len(tr.Nodes); i++ {
			if tr.Nodes[i].AllocSize > 0 {
				primary = i
				break
			}
		}
		if primary == 0 {
			t.Fatal("no allocated hardlink in fixture")
		}
		before := tr.Nodes[0].AllocSize
		if _, err := run(nil, "rm", "--", tr.FullPath(primary)); err != nil {
			t.Fatal(err)
		}
		tr.MarkDeleted(primary)
		if tr.Nodes[0].AllocSize != before {
			t.Errorf("WSL stream lost hardlink group: before=%d after=%d group_entries=%d surviving_files=%d", before, tr.Nodes[0].AllocSize, len(tr.HardlinkGroups), tr.Nodes[0].FileCount)
		}
	})
	t.Run("root_used_capacity", func(t *testing.T) {
		total, calculated, available, ok := queryWSLRootCapacity(distro)
		if !ok {
			t.Fatal("df query failed")
		}
		_ = available
		out, err := run(nil, "df", "-P", "-B1", "/")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		fields := strings.Fields(lines[len(lines)-1])
		if len(fields) < 4 {
			t.Fatal("unexpected df output")
		}
		used, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		delta := calculated - used
		if delta < 0 {
			delta = -delta
		}
		if total <= 0 || delta > 16<<20 {
			t.Errorf("VHDX used differs from df: calculated=%d df_used=%d", calculated, used)
		}
	})
}
