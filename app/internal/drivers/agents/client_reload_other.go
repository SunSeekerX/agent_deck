//go:build !windows

package registry

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

func defaultClientReloadEnv() ClientReloadEnv {
	return ClientReloadEnv{
		ListProcesses: listRelevantProcessesUnix,
		ReadCodexDaemon: func(req ClientReloadRequest, processes []ProcessRecord) (*DaemonPIDRecord, error) {
			return readCodexDaemonUnix(req.Env, processes)
		},
		DetectIDEExtension: detectInstalledIDEExtensionUnix,
		FindAppAlias:       func(string) string { return "" },
		Now:                time.Now,
	}
}

func listRelevantProcessesUnix(_ envscan.Environment) ([]ProcessRecord, error) {
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("process inspection is unavailable")
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("process inspection is unavailable")
	}
	bootRaw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return nil, err
	}
	bootID := strings.TrimSpace(string(bootRaw))
	selfPID := os.Getpid()
	out := make([]ProcessRecord, 0, 32)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || pid == selfPID {
			continue
		}
		procDir := filepath.Join("/proc", entry.Name())
		commRaw, err := os.ReadFile(filepath.Join(procDir, "comm"))
		if err != nil {
			continue
		}
		name := normalizeProcessName(string(commRaw))
		if name == "" {
			continue
		}
		rec := ProcessRecord{
			PID:  pid,
			Name: name,
		}
		if exe, err := os.Readlink(filepath.Join(procDir, "exe")); err == nil {
			rec.ExePath = exe
		}
		if stdout, err := os.Readlink(filepath.Join(procDir, "fd", "1")); err == nil {
			rec.StdoutPipe = strings.HasPrefix(stdout, "pipe:[") || strings.HasPrefix(stdout, "socket:[")
		}
		if cmdRaw, err := os.ReadFile(filepath.Join(procDir, "cmdline")); err == nil && len(cmdRaw) > 0 {
			rec.Args = strings.Split(strings.TrimSuffix(string(cmdRaw), "\x00"), "\x00")
			rec.CmdLine = strings.TrimSpace(strings.ReplaceAll(string(cmdRaw), "\x00", " "))
		}
		if statRaw, err := os.ReadFile(filepath.Join(procDir, "stat")); err == nil {
			parent, ticks, zombie, err := parseLinuxReloadStat(string(statRaw))
			if err != nil || zombie {
				continue
			}
			rec.ParentPID, rec.StartTicks, rec.BootID = parent, ticks, bootID
		}
		if isCodexBinaryName(rec.Name) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			out, _ := exec.CommandContext(ctx, "ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
			cancel()
			rec.StartText = strings.TrimSpace(string(out))
		}
		if info, err := os.Stat(procDir); err == nil {
			rec.StartedAt = info.ModTime().UTC()
		}
		out = append(out, rec)
	}
	return out, nil
}

func parseReloadCommandLine(string) []string {
	// Unix 进程只使用 /proc 的原始 argv，不把显示文本重新解释成参数。
	return nil
}

func parseLinuxStatPPID(statText string) (int, bool) {
	rparen := strings.LastIndexByte(statText, ')')
	if rparen < 0 || rparen+2 >= len(statText) {
		return 0, false
	}
	fields := strings.Fields(statText[rparen+1:])
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil || ppid <= 0 {
		return 0, false
	}
	return ppid, true
}

func readCodexDaemonUnix(env envscan.Environment, processes []ProcessRecord) (*DaemonPIDRecord, error) {
	codexHome := env.JoinHome(".codex")
	if env.Kind != envscan.KindWSL {
		if custom := strings.TrimSpace(os.Getenv("CODEX_HOME")); custom != "" {
			codexHome = custom
		}
	}
	if codexHome == "" {
		return nil, fmt.Errorf("missing target Codex home")
	}
	raw, err := os.ReadFile(filepath.Join(codexHome, "app-server-daemon", "daemon.pid"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	record, err := parseCodexDaemonPIDFile(raw)
	if err != nil {
		return nil, err
	}
	for _, process := range processes {
		if process.PID != record.PID {
			continue
		}
		matches, err := matchLinuxCodexDaemon(record, process)
		if err != nil || !matches {
			return nil, err
		}
		exePath := strings.TrimSpace(process.ExePath)
		if strings.HasSuffix(exePath, " (deleted)") {
			exePath = ""
		}
		return &DaemonPIDRecord{PID: record.PID, StartedAt: process.StartedAt, Alive: true,
			HomeDir: codexHome, ExePath: exePath, BootID: process.BootID, StartTicks: process.StartTicks, StartText: process.StartText}, nil
	}
	return nil, nil
}

func detectInstalledIDEExtensionUnix(_ envscan.Environment, ideID, extPrefix string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	rel := ""
	for _, h := range knownIDEHosts {
		if h.ID == ideID {
			rel = h.ExtDirRel
			break
		}
	}
	if rel == "" {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(home, filepath.FromSlash(rel)))
	if err != nil {
		return false
	}
	lowPref := strings.ToLower(strings.TrimSpace(extPrefix))
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), lowPref) {
			return true
		}
	}
	return false
}

func executeClientReloadActionOS(client AffectedRunningClient, mode ClientActionMode, _ envscan.Environment) ClientReloadActionResult {
	switch mode {
	case ActionRestartDaemon:
		codexPath := ""
		// 严格拒绝 exec.ErrDot 与非绝对路径，防止从当前工作目录执行不可信同名文件
		if lookedUp, err := exec.LookPath("codex"); err == nil && filepath.IsAbs(lookedUp) {
			codexPath = lookedUp
		}
		if codexPath == "" {
			if cand := strings.TrimSpace(client.DaemonExePath); cand != "" && filepath.IsAbs(cand) && !strings.HasSuffix(cand, " (deleted)") && isCodexBinaryName(filepath.Base(cand)) {
				if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
					codexPath = cand
				}
			}
		}
		if codexPath != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, codexPath, "app-server", "daemon", "restart")
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err == nil {
				return ClientReloadActionResult{
					Success: true,
					Message: i18n.T("t_client_reload_result_daemon_restarted"),
				}
			}
		}
		return ClientReloadActionResult{Error: "Codex daemon restart failed; restart manually"}
	case ActionKillWorker, ActionKillOnly:
		return killUnixPIDs(client)
	case ActionRestartApp:
		res := killUnixPIDs(client)
		if !res.Success {
			return res
		}
		time.Sleep(500 * time.Millisecond)
		if strings.TrimSpace(client.LaunchPath) == "" {
			return ClientReloadActionResult{
				Success: true,
				Message: i18n.Tf("t_client_reload_result_relaunch_missing", i18n.Args{"name": client.DisplayName}),
			}
		}
		if err := exec.Command(client.LaunchPath).Start(); err != nil {
			return ClientReloadActionResult{Success: false, Error: err.Error()}
		}
		return ClientReloadActionResult{
			Success: true,
			Message: i18n.Tf("t_client_reload_result_restarted", i18n.Args{"name": client.DisplayName}),
		}
	default:
		return ClientReloadActionResult{Success: false, Error: "unsupported reload action mode"}
	}
}

func filterVerifiedUnixPIDs(client AffectedRunningClient) []int {
	selfPID := os.Getpid()
	live := make([]int, 0, len(client.PIDs))
	for _, pid := range client.PIDs {
		if pid <= 0 || pid == selfPID || syscall.Kill(pid, 0) != nil {
			continue
		}
		expected, ok := client.PIDStartTimes[pid]
		if !ok || expected.IsZero() {
			continue
		}
		if runtime.GOOS == "linux" {
			info, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid)))
			if err != nil || !info.ModTime().UTC().Equal(expected.UTC()) {
				continue
			}
		}
		live = append(live, pid)
	}
	return live
}

func killUnixPIDs(client AffectedRunningClient) ClientReloadActionResult {
	live := filterVerifiedUnixPIDs(client)
	if len(live) == 0 {
		return ClientReloadActionResult{
			Success:    true,
			NotRunning: true,
			Message:    i18n.Tf("t_client_reload_result_not_running", i18n.Args{"name": client.DisplayName}),
		}
	}
	for _, pid := range live {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(filterVerifiedUnixPIDs(client)) == 0 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	var firstErr error
	for _, pid := range filterVerifiedUnixPIDs(client) {
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	waitKill := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(waitKill) {
		if len(filterVerifiedUnixPIDs(client)) == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if stillAlive := filterVerifiedUnixPIDs(client); len(stillAlive) > 0 {
		errMsg := fmt.Sprintf("failed to terminate %s PID(s) %v", client.DisplayName, stillAlive)
		if firstErr != nil {
			errMsg = fmt.Sprintf("%s: %v", errMsg, firstErr)
		}
		return ClientReloadActionResult{Success: false, Error: errMsg}
	}
	msg := i18n.Tf("t_client_reload_result_killed", i18n.Args{"name": client.DisplayName, "count": len(live)})
	if client.ActionMode == ActionKillWorker {
		msg = i18n.Tf("t_client_reload_result_worker_killed", i18n.Args{"name": client.DisplayName})
	}
	return ClientReloadActionResult{Success: true, Message: msg}
}
