package registry

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type codexDaemonIdentity struct {
	BootID     string `json:"bootId"`
	StartTicks uint64 `json:"startTicks"`
}

type codexDaemonPIDFile struct {
	PID                  int                  `json:"pid"`
	ProcessStartTime     string               `json:"processStartTime"`
	ProcessIdentity      *codexDaemonIdentity `json:"processIdentity"`
	LinuxProcessIdentity *codexDaemonIdentity `json:"linuxProcessIdentity"`
}

func parseCodexDaemonPIDFile(raw []byte) (codexDaemonPIDFile, error) {
	var record codexDaemonPIDFile
	if err := json.Unmarshal(raw, &record); err != nil || record.PID <= 0 {
		return record, fmt.Errorf("invalid Codex daemon identity record")
	}
	if record.ProcessIdentity == nil {
		record.ProcessIdentity = record.LinuxProcessIdentity
	}
	return record, nil
}

func matchLinuxCodexDaemon(record codexDaemonPIDFile, process ProcessRecord) (bool, error) {
	if process.BootID == "" || process.StartTicks == 0 {
		return false, fmt.Errorf("cannot verify Codex daemon PID %d kernel identity", record.PID)
	}
	if identity := record.ProcessIdentity; identity != nil {
		if identity.BootID == "" || identity.StartTicks == 0 {
			return false, fmt.Errorf("incomplete Codex daemon kernel identity")
		}
		if identity.BootID != process.BootID || identity.StartTicks != process.StartTicks {
			return false, nil
		}
	} else {
		if strings.TrimSpace(record.ProcessStartTime) == "" || strings.TrimSpace(process.StartText) == "" {
			return false, fmt.Errorf("cannot verify legacy Codex daemon PID %d start time", record.PID)
		}
		if strings.TrimSpace(record.ProcessStartTime) != strings.TrimSpace(process.StartText) {
			return false, fmt.Errorf("legacy Codex daemon PID %d start time does not match", record.PID)
		}
	}
	if process.ExePath == "" || process.CmdLine == "" {
		return false, fmt.Errorf("cannot inspect Codex daemon PID %d executable", record.PID)
	}
	args := reloadProcessArguments(process)
	if !isCodexBinaryName(filepath.Base(strings.TrimSuffix(process.ExePath, " (deleted)"))) || codexReloadSubcommand(args) != "app-server" || !reloadHasArgument(args, "--managed-daemon") {
		return false, nil
	}
	return true, nil
}

func parseLinuxReloadStat(raw string) (parent int, ticks uint64, zombie bool, err error) {
	end := strings.LastIndexByte(raw, ')')
	if end < 0 {
		return 0, 0, false, fmt.Errorf("invalid Linux process stat")
	}
	fields := strings.Fields(raw[end+1:])
	if len(fields) < 20 {
		return 0, 0, false, fmt.Errorf("incomplete Linux process stat")
	}
	parent, err = strconv.Atoi(fields[1])
	if err != nil {
		return 0, 0, false, err
	}
	ticks, err = strconv.ParseUint(fields[19], 10, 64)
	return parent, ticks, fields[0] == "Z" || fields[0] == "X", err
}

// parseWSLReloadSnapshot 接收完整帧；超时、截断和权限不足不能冒充空进程列表。
func parseWSLReloadSnapshot(raw string) ([]ProcessRecord, error) {
	const begin = "AGENT_DECK_RELOAD_V1\x00"
	const end = "AGENT_DECK_RELOAD_END\x00"
	_, raw, ok := strings.Cut(raw, begin)
	if !ok || !strings.HasSuffix(raw, end) {
		return nil, fmt.Errorf("WSL process inspection was incomplete")
	}
	fields := strings.Split(strings.TrimSuffix(raw, end), "\x00")
	if len(fields) < 4 || fields[0] == "" {
		return nil, fmt.Errorf("missing WSL boot identity")
	}
	bootID := fields[0]
	bootSeconds, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid WSL boot time")
	}
	hz, err := strconv.ParseUint(fields[2], 10, 64)
	if err != nil || hz == 0 {
		return nil, fmt.Errorf("invalid WSL clock frequency")
	}
	fields = fields[3:]
	var processes []ProcessRecord
	var inspectionErr error
	for len(fields) > 1 {
		if len(fields) < 11 || fields[0] != "P" {
			return nil, fmt.Errorf("invalid WSL process inspection frame")
		}
		pid, err := strconv.Atoi(fields[1])
		if err != nil || pid <= 0 {
			return nil, fmt.Errorf("invalid WSL process ID")
		}
		parent, ticks, zombie, err := parseLinuxReloadStat(fields[4])
		_, afterTicks, afterZombie, afterErr := parseLinuxReloadStat(fields[7])
		if err != nil || afterErr != nil {
			return nil, fmt.Errorf("cannot inspect WSL process identity")
		}
		if !zombie && !afterZombie && ticks == afterTicks {
			argv, err := base64.StdEncoding.DecodeString(fields[5])
			if err != nil || (len(argv) > 0 && argv[len(argv)-1] != 0) {
				return nil, fmt.Errorf("incomplete WSL process arguments")
			}
			var args []string
			if len(argv) > 0 {
				args = strings.Split(strings.TrimSuffix(string(argv), "\x00"), "\x00")
			}
			processes = append(processes, ProcessRecord{
				PID: pid, ParentPID: parent, Name: normalizeProcessName(fields[2]), ExePath: fields[3],
				CmdLine: strings.Join(args, " "), Args: args, StartText: fields[6], BootID: bootID, StartTicks: ticks, IsWSL: true,
				StdoutPipe: fields[8] == "pipe", ExtensionOrigin: fields[9],
				StartedAt: time.Unix(bootSeconds+int64(ticks/hz), int64(ticks%hz)*int64(time.Second)/int64(hz)).UTC(),
			})
			if (isCodexBinaryName(fields[2]) || isClaudeBinaryName(fields[2])) && (fields[3] == "" || fields[5] == "" || fields[8] == "unknown") {
				inspectionErr = fmt.Errorf("cannot inspect executable or arguments of WSL PID %d", pid)
			}
		}
		fields = fields[10:]
	}
	return processes, inspectionErr
}

func reloadProcessArguments(process ProcessRecord) []string {
	if process.Args != nil {
		return process.Args
	}
	return parseReloadCommandLine(process.CmdLine)
}

func reloadHasArgument(args []string, argument string) bool {
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if arg == argument {
			return true
		}
	}
	return false
}

func reloadHasOptionValue(args []string, option, value string) bool {
	for i := 1; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		if args[i] == option+"="+value || (args[i] == option && i+1 < len(args) && args[i+1] == value) {
			return true
		}
	}
	return false
}

func codexReloadSubcommand(args []string) string {
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "-c" || arg == "--config" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "--config=") || strings.HasPrefix(arg, "-c=") {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return ""
		}
		if arg == "app-server" && i+1 < len(args) && args[i+1] == "daemon" {
			return ""
		}
		return arg
	}
	return ""
}

func remoteIDEHostID(process ProcessRecord) string {
	path := strings.ToLower(strings.ReplaceAll(process.ExePath+" "+process.CmdLine, `\`, "/"))
	if !reloadHasOptionValue(reloadProcessArguments(process), "--type", "extensionHost") && !(process.IsWSL && process.Name == "node") {
		return ""
	}
	for _, host := range knownIDEHosts {
		prefix := strings.TrimSuffix(host.ExtDirRel, "/extensions")
		if strings.Contains(path, "/"+prefix+"-server/") {
			return host.ID
		}
	}
	if strings.Contains(path, "/.vscode-server-insiders/") {
		return "vscode_insiders"
	}
	return ""
}

func isRemoteIDEHostProcess(process ProcessRecord) bool {
	return remoteIDEHostID(process) != ""
}
