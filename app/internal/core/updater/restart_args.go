package updater

import "strings"

// FilterRestartArgs 从进程命令行参数（os.Args[1:]）筛选需要在升级重启后原样透传的参数
//（如 --data-dir、--config、--portable、--real-data、--theme、--lang、--module），自动过滤一次性参数。
func FilterRestartArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	boolFlags := map[string]bool{
		"portable":  true,
		"real-data": true,
	}
	valueFlags := map[string]bool{
		"data-dir": true,
		"config":   true,
		"theme":    true,
		"lang":     true,
		"module":   true,
	}

	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		raw := strings.TrimSpace(args[i])
		if raw == "" || !strings.HasPrefix(raw, "-") {
			continue
		}
		trimmed := strings.TrimLeft(raw, "-")
		name := trimmed
		hasEq := false
		if eq := strings.IndexByte(trimmed, '='); eq >= 0 {
			name = trimmed[:eq]
			hasEq = true
		}
		lower := strings.ToLower(name)
		if boolFlags[lower] {
			out = append(out, raw)
			continue
		}
		if valueFlags[lower] {
			if hasEq {
				out = append(out, raw)
			} else if i+1 < len(args) {
				out = append(out, raw, args[i+1])
				i++
			}
		}
	}
	return out
}
