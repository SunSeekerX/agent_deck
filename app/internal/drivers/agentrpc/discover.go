package agentrpc

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	envscan "agent_deck/internal/core/env"
)

// DiscoverRuntimes passively probes each supplied environment for Antigravity CLI (agy)
// and Codex CLI (codex) binaries using filesystem checks and PATH lookup only.
// It NEVER spawns agy, codex, or wsl.exe.
func DiscoverRuntimes(envs []envscan.Environment) []DiscoveredRuntime {
	if len(envs) == 0 {
		return nil
	}
	harnesses := []HarnessKind{HarnessAGY, HarnessCodex}
	out := make([]DiscoveredRuntime, 0, len(envs)*len(harnesses))
	for _, env := range envs {
		for _, h := range harnesses {
			bin := discoverBinary(env, h)
			out = append(out, DiscoveredRuntime{
				Harness:    h,
				Env:        env,
				BinaryPath: bin,
				Available:  bin != "",
			})
		}
	}
	return out
}

func discoverBinary(env envscan.Environment, harness HarnessKind) string {
	switch env.Kind {
	case envscan.KindWindows:
		return discoverWindowsBinary(env, harness)
	case envscan.KindWSL:
		return discoverWSLBinary(env, harness)
	default:
		return discoverUnixBinary(env, harness)
	}
}

func discoverWindowsBinary(env envscan.Environment, harness HarnessKind) string {
	switch harness {
	case HarnessAGY:
		candidates := []string{
			env.JoinHome(".gemini", "antigravity-cli", "bin", "agy.exe"),
			env.JoinHome(".gemini", "antigravity-cli", "bin", "agy.cmd"),
			env.JoinLocalAppData("antigravity-cli", "bin", "agy.exe"),
			env.JoinLocalAppData("Programs", "antigravity-cli", "agy.exe"),
			env.JoinLocalAppData("Programs", "antigravity", "bin", "agy.exe"),
			env.JoinHome(".local", "bin", "agy.exe"),
			env.JoinAppData("npm", "agy.cmd"),
		}
		for _, cand := range candidates {
			if isExistingFile(cand) {
				return cand
			}
		}
		if allowHostLookPath(env, "windows") {
			if p := lookPathWindows("agy"); p != "" {
				return p
			}
		}
		return ""

	case HarnessCodex:
		if binDir := env.JoinLocalAppData("OpenAI", "Codex", "bin"); binDir != "" {
			if found := findNewestVersionedBinary(binDir, "codex.exe"); found != "" {
				return found
			}
		}
		candidates := []string{
			env.JoinLocalAppData("OpenAI", "Codex", "codex.exe"),
			env.JoinAppData("npm", "codex.cmd"),
			env.JoinHome(".local", "bin", "codex.exe"),
			env.JoinHome(".cargo", "bin", "codex.exe"),
		}
		for _, cand := range candidates {
			if isExistingFile(cand) {
				return cand
			}
		}
		if allowHostLookPath(env, "windows") {
			if p := lookPathWindows("codex"); p != "" {
				return p
			}
		}
		return ""

	default:
		return ""
	}
}

func discoverWSLBinary(env envscan.Environment, harness HarnessKind) string {
	home := strings.TrimSpace(env.HomeDir)
	if home == "" {
		return ""
	}

	var unixHome string
	var uncRoot string
	if distro, uhome, ok := envscan.ToWSLUnixPath(home); ok {
		unixHome = strings.TrimRight(uhome, "/")
		if unixHome == "" {
			unixHome = "/"
		}
		uncRoot = wslUNCRoot(home, distro)
	} else {
		slash := strings.TrimRight(filepath.ToSlash(home), "/")
		if strings.HasPrefix(slash, "/") {
			unixHome = slash
		} else {
			unixHome = "/home/" + filepath.Base(home)
		}
	}

	checkHomeRel := func(relParts ...string) string {
		hostPath := filepath.Join(append([]string{home}, relParts...)...)
		if !isExistingFile(hostPath) {
			return ""
		}
		return path.Join(append([]string{unixHome}, relParts...)...)
	}

	checkNVM := func(binName string) string {
		nodeDir := filepath.Join(home, ".nvm", "versions", "node")
		entries, err := os.ReadDir(nodeDir)
		if err != nil || len(entries) == 0 {
			return ""
		}
		versions := make([]string, 0, len(entries))
		for _, e := range entries {
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				versions = append(versions, e.Name())
			}
		}
		sortVersionNamesDesc(versions)
		for _, ver := range versions {
			hostPath := filepath.Join(nodeDir, ver, "bin", binName)
			if isExistingFile(hostPath) {
				return path.Join(unixHome, ".nvm", "versions", "node", ver, "bin", binName)
			}
		}
		return ""
	}

	checkSystemBin := func(unixAbs string) string {
		if uncRoot == "" {
			return ""
		}
		rel := strings.TrimLeft(unixAbs, "/")
		hostPath := filepath.Join(uncRoot, filepath.FromSlash(rel))
		if isExistingFile(hostPath) {
			return unixAbs
		}
		return ""
	}

	switch harness {
	case HarnessAGY:
		if p := checkHomeRel(".local", "bin", "agy"); p != "" {
			return p
		}
		if p := checkHomeRel(".gemini", "antigravity-cli", "bin", "agy"); p != "" {
			return p
		}
		if p := checkHomeRel(".npm-global", "bin", "agy"); p != "" {
			return p
		}
		if p := checkNVM("agy"); p != "" {
			return p
		}
		if p := checkSystemBin("/usr/local/bin/agy"); p != "" {
			return p
		}
		if p := checkSystemBin("/usr/bin/agy"); p != "" {
			return p
		}
		return ""

	case HarnessCodex:
		if p := checkNVM("codex"); p != "" {
			return p
		}
		if p := checkHomeRel(".local", "bin", "codex"); p != "" {
			return p
		}
		if p := checkHomeRel(".npm-global", "bin", "codex"); p != "" {
			return p
		}
		if p := checkHomeRel(".bun", "bin", "codex"); p != "" {
			return p
		}
		if p := checkHomeRel(".cargo", "bin", "codex"); p != "" {
			return p
		}
		if p := checkSystemBin("/usr/local/bin/codex"); p != "" {
			return p
		}
		if p := checkSystemBin("/usr/bin/codex"); p != "" {
			return p
		}
		return ""

	default:
		return ""
	}
}

func discoverUnixBinary(env envscan.Environment, harness HarnessKind) string {
	binName := ""
	switch harness {
	case HarnessAGY:
		binName = "agy"
	case HarnessCodex:
		binName = "codex"
	default:
		return ""
	}

	var candidates []string
	if env.HomeDir != "" {
		if harness == HarnessAGY {
			candidates = append(candidates,
				env.JoinHome(".local", "bin", "agy"),
				env.JoinHome(".gemini", "antigravity-cli", "bin", "agy"),
				env.JoinHome(".npm-global", "bin", "agy"),
			)
		} else {
			if found := findNewestVersionedBinary(filepath.Join(env.HomeDir, ".nvm", "versions", "node"), filepath.Join("bin", "codex")); found != "" {
				return found
			}
			candidates = append(candidates,
				env.JoinHome(".local", "bin", "codex"),
				env.JoinHome(".npm-global", "bin", "codex"),
				env.JoinHome(".bun", "bin", "codex"),
				env.JoinHome(".cargo", "bin", "codex"),
			)
		}
	}
	for _, cand := range candidates {
		if isExistingFile(cand) {
			return cand
		}
	}
	if env.HomeDir != "" && harness == HarnessAGY {
		if found := findNewestVersionedBinary(filepath.Join(env.HomeDir, ".nvm", "versions", "node"), filepath.Join("bin", "agy")); found != "" {
			return found
		}
	}

	if allowHostLookPath(env, runtime.GOOS) {
		for _, sysCand := range []string{"/usr/local/bin/" + binName, "/opt/homebrew/bin/" + binName, "/usr/bin/" + binName} {
			if isExistingFile(sysCand) {
				return sysCand
			}
		}
		if p, err := exec.LookPath(binName); err == nil && p != "" {
			return p
		}
	}
	return ""
}

func allowHostLookPath(env envscan.Environment, targetGOOS string) bool {
	if runtime.GOOS != targetGOOS {
		return false
	}
	if env.IsPrimary || strings.TrimSpace(env.HomeDir) == "" {
		return true
	}
	if realHome, err := os.UserHomeDir(); err == nil && realHome != "" {
		return strings.EqualFold(filepath.Clean(env.HomeDir), filepath.Clean(realHome))
	}
	return false
}

func lookPathWindows(name string) string {
	p, err := exec.LookPath(name)
	if err != nil || p == "" {
		return ""
	}
	if strings.EqualFold(filepath.Ext(p), ".ps1") {
		cmdSibling := strings.TrimSuffix(p, filepath.Ext(p)) + ".cmd"
		if isExistingFile(cmdSibling) {
			return cmdSibling
		}
	}
	return p
}

func wslUNCRoot(home, distro string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(home), "/", `\`)
	low := strings.ToLower(norm)
	for _, prefix := range []string{`\\wsl.localhost\`, `\\wsl$\`} {
		if strings.HasPrefix(low, prefix) {
			rest := norm[len(prefix):]
			if idx := strings.IndexByte(rest, '\\'); idx > 0 {
				return norm[:len(prefix)+idx]
			}
			return norm
		}
	}
	if distro != "" {
		return `\\wsl.localhost\` + distro
	}
	return ""
}

func findNewestVersionedBinary(parentDir, relFile string) string {
	entries, err := os.ReadDir(parentDir)
	if err != nil || len(entries) == 0 {
		return ""
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			names = append(names, e.Name())
		}
	}
	sortVersionNamesDesc(names)
	for _, name := range names {
		cand := filepath.Join(parentDir, name, relFile)
		if isExistingFile(cand) {
			return cand
		}
	}
	return ""
}

func isExistingFile(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func sortVersionNamesDesc(names []string) {
	sort.Slice(names, func(i, j int) bool {
		return compareVersionNames(names[i], names[j]) > 0
	})
}

func compareVersionNames(a, b string) int {
	pa := parseVersionParts(a)
	pb := parseVersionParts(b)
	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va != vb {
			if va > vb {
				return 1
			}
			return -1
		}
	}
	return strings.Compare(a, b)
}

func parseVersionParts(s string) []int {
	trimmed := strings.TrimLeft(strings.TrimSpace(s), "vV")
	if trimmed == "" {
		return nil
	}
	rawParts := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == '.' || r == '-' || r == '_'
	})
	out := make([]int, 0, len(rawParts))
	for _, p := range rawParts {
		n, err := strconv.Atoi(p)
		if err != nil {
			break
		}
		out = append(out, n)
	}
	return out
}
