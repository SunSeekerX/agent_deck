package registry

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"
)

func reloadTestLinuxStat(pid, parent int, ticks uint64, state string) string {
	fields := make([]string, 20)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0], fields[1], fields[19] = state, fmt.Sprint(parent), fmt.Sprint(ticks)
	return fmt.Sprintf("%d (codex) %s", pid, strings.Join(fields, " "))
}

func reloadTestWSLFrame(command, startText string) string {
	stat := reloadTestLinuxStat(100, 10, 1234, "S")
	return "AGENT_DECK_RELOAD_V1\x00boot-example\x001000\x00100\x00" +
		strings.Join([]string{"P", "100", "codex", "/usr/bin/codex", stat, base64.StdEncoding.EncodeToString([]byte(strings.Join(strings.Fields(command), "\x00") + "\x00")), startText, stat, "pipe", "", ""}, "\x00") +
		"AGENT_DECK_RELOAD_END\x00"
}

func TestClientReloadWSLIdentityMatchesOfficialPIDRecord(t *testing.T) {
	processes, err := parseWSLReloadSnapshot(reloadTestWSLFrame("codex app-server --managed-daemon", "Fri Dec  4 10:00:00 2026"))
	if err != nil || len(processes) != 1 {
		t.Fatalf("snapshot failed: %v", err)
	}
	process := processes[0]
	if process.ParentPID != 10 || process.StartTicks != 1234 || !process.IsWSL || !process.StartedAt.Equal(time.Unix(1012, 340000000)) {
		t.Fatalf("kernel process identity was parsed incorrectly: %+v", process)
	}
	for _, field := range []string{"processIdentity", "linuxProcessIdentity"} {
		record, err := parseCodexDaemonPIDFile([]byte(fmt.Sprintf(`{"pid":100,"processStartTime":"","%s":{"bootId":"boot-example","startTicks":1234}}`, field)))
		if err != nil {
			t.Fatal(err)
		}
		if matched, err := matchLinuxCodexDaemon(record, process); !matched || err != nil {
			t.Fatalf("native identity rejected: %v", err)
		}
		record.ProcessIdentity.StartTicks++
		if matched, err := matchLinuxCodexDaemon(record, process); matched || err != nil {
			t.Fatal("reused PID should be identified as a different process")
		}
	}
	legacy := codexDaemonPIDFile{PID: 100, ProcessStartTime: process.StartText}
	if matched, err := matchLinuxCodexDaemon(legacy, process); !matched || err != nil {
		t.Fatal("valid legacy record rejected")
	}
	process.StartText = ""
	if matched, err := matchLinuxCodexDaemon(legacy, process); matched || err == nil {
		t.Fatal("missing legacy start time must be unknown, never alive")
	}
	legacy.ProcessStartTime = ""
	if matched, err := matchLinuxCodexDaemon(legacy, process); matched || err == nil {
		t.Fatal("missing recorded and live start times accepted")
	}
}

func TestClientReloadWSLSnapshotRejectsIncompleteProbe(t *testing.T) {
	frame := reloadTestWSLFrame("codex app-server --managed-daemon", "")
	for _, raw := range []string{"", strings.TrimSuffix(frame, "AGENT_DECK_RELOAD_END\x00"), strings.Replace(frame, "\x001000\x00100\x00", "\x001000\x000\x00", 1)} {
		if _, err := parseWSLReloadSnapshot(raw); err == nil {
			t.Fatal("incomplete probe accepted as a complete snapshot")
		}
	}
	frame = strings.ReplaceAll(frame, "(codex) S", "(codex) Z")
	processes, err := parseWSLReloadSnapshot(frame)
	if err != nil || len(processes) != 0 {
		t.Fatal("zombie process reported as live")
	}
}
