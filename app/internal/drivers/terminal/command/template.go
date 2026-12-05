package shellcmd

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"
)

type Shell struct {
	Family  string `json:"family"`
	Program string `json:"program"`
}

type Input struct {
	Template string            `json:"template"`
	Values   map[string]string `json:"values"`
	Shell    Shell             `json:"shell"`
}

type payload struct {
	Prefix   string            `json:"prefix"`
	Script   string            `json:"script"`
	Bindings map[string]string `json:"bindings"`
	Shell    Shell             `json:"shell"`
}

var variablePattern = regexp.MustCompile(`\{\{([a-zA-Z0-9_]+)\}\}`)

// Preview is display text. It is never submitted to a shell as executable source.
func Preview(template string, values map[string]string) string {
	return variablePattern.ReplaceAllStringFunc(template, func(match string) string {
		name := match[2 : len(match)-2]
		if value, ok := values[name]; ok {
			return value
		}
		return match
	})
}

// Prepare keeps user parameters out of Windows shell source. POSIX values are
// represented as literal strings using the template's actual quoting context.
func Prepare(in Input, executable, directory string) (string, error) {
	if !variablePattern.MatchString(in.Template) {
		return in.Template, nil
	}
	for _, match := range variablePattern.FindAllStringSubmatch(in.Template, -1) {
		if _, ok := in.Values[match[1]]; !ok {
			return "", fmt.Errorf("missing parameter %s", match[1])
		}
	}
	if in.Shell.Family == "bash" || in.Shell.Family == "zsh" || in.Shell.Family == "sh" {
		return fillPOSIX(in.Template, in.Values)
	}
	if in.Shell.Family != "cmd" && in.Shell.Family != "powershell" && in.Shell.Family != "pwsh" {
		return "", fmt.Errorf("unsupported terminal shell %q", in.Shell.Family)
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	prefix := "ADP" + hex.EncodeToString(nonce[:]) + "X"
	p := payload{Prefix: prefix, Shell: in.Shell, Bindings: make(map[string]string)}
	p.Script = variablePattern.ReplaceAllStringFunc(in.Template, func(match string) string {
		marker := fmt.Sprintf("%s%dZ", prefix, len(p.Bindings))
		p.Bindings[marker] = in.Values[match[2:len(match)-2]]
		return marker
	})
	if p.Shell.Program == "" {
		return "", fmt.Errorf("terminal shell executable is unavailable")
	}
	if p.Shell.Family == "cmd" {
		if _, err := wrapCMD(p.Script, prefix); err != nil {
			return "", err
		}
	}
	data, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	if len(data) > 16<<20 {
		return "", fmt.Errorf("command input exceeds 16 MiB")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	path := filepath.Join(directory, hex.EncodeToString(sum[:])+".json")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		if writeErr != nil {
			return "", writeErr
		}
		return "", closeErr
	}
	if in.Shell.Family == "powershell" || in.Shell.Family == "pwsh" {
		return powerShellEntry(executable, path), nil
	}
	// Only trusted executable/file paths enter this bootstrap. The complete
	// bootstrap is encoded, so CMD never sees parameter data or percent expansion.
	script := powerShellSetup(executable, path) + "& $adRunner --internal-command-run $adInputPath; exit $LASTEXITCODE"
	bootstrap, err := bootstrapPowerShell()
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(bootstrap, " \t&|<>^()") {
		bootstrap = `"` + bootstrap + `"`
	}
	return bootstrap + " -NoProfile -NonInteractive -EncodedCommand " + encodePS(script), nil
}

func psLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func encodePS(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[i*2:], v)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func fillPOSIX(template string, values map[string]string) (string, error) {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(template); {
		if loc := variablePattern.FindStringSubmatchIndex(template[i:]); loc != nil && loc[0] == 0 {
			value := values[template[i+loc[2]:i+loc[3]]]
			if strings.ContainsRune(value, 0) {
				return "", fmt.Errorf("shell parameters cannot contain NUL")
			}
			switch quote {
			case '\'':
				out.WriteString(strings.ReplaceAll(value, "'", `'\''`))
			case '"':
				for _, r := range value {
					if r == '$' || r == '`' || r == '"' || r == '\\' {
						out.WriteByte('\\')
					}
					out.WriteRune(r)
				}
			default:
				out.WriteString("'" + strings.ReplaceAll(value, "'", `'\''`) + "'")
			}
			i += loc[1]
			continue
		}
		ch := template[i]
		out.WriteByte(ch)
		i++
		if ch == '\\' && quote != '\'' && i < len(template) {
			out.WriteByte(template[i])
			i++
			continue
		}
		if quote == 0 && (ch == '\'' || ch == '"') {
			quote = ch
		} else if ch == quote {
			quote = 0
		}
	}
	if quote != 0 {
		return "", fmt.Errorf("unterminated shell quote")
	}
	return out.String(), nil
}

// wrapCMD leaves syntax and values separate, including command lists and blocks.
func wrapCMD(script, marker string) (string, error) {
	var out strings.Builder
	start, depth := 0, 0
	quoted, escaped := false, false
	for i := 0; i < len(script); i++ {
		ch := script[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '^' {
			escaped = true
			continue
		}
		if ch == '"' {
			quoted = !quoted
			continue
		}
		if quoted {
			continue
		}
		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			depth--
			if depth < 0 {
				return "", fmt.Errorf("unbalanced CMD block")
			}
			continue
		}
		if depth == 0 && (ch == '&' || ch == '|' || ch == '\n' || ch == '\r') {
			if i > 0 && script[i-1] == '>' {
				continue
			}
			part, err := wrapCMDSimple(script[start:i], marker)
			if err != nil {
				return "", err
			}
			out.WriteString(part)
			out.WriteByte(ch)
			if i+1 < len(script) && script[i+1] == ch {
				i++
				out.WriteByte(ch)
			}
			start = i + 1
		}
	}
	if quoted || depth != 0 {
		return "", fmt.Errorf("unterminated CMD quote or block")
	}
	part, err := wrapCMDSimple(script[start:], marker)
	if err != nil {
		return "", err
	}
	out.WriteString(part)
	return out.String(), nil
}

func wrapCMDSimple(part, marker string) (string, error) {
	s := strings.TrimSpace(part)
	if !strings.Contains(s, marker) {
		return part, nil
	}
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		inner, err := wrapCMD(s[1:len(s)-1], marker)
		return "(" + inner + ")", err
	}
	spans := cmdWordSpans(s)
	if len(spans) == 0 {
		return "", fmt.Errorf("empty CMD command")
	}
	word := func(i int) string { return strings.ToLower(s[spans[i][0]:spans[i][1]]) }
	switch word(0) {
	case "if":
		i := 1
		for i < len(spans) && (word(i) == "/i" || word(i) == "not") {
			i++
		}
		if i >= len(spans) {
			return "", fmt.Errorf("incomplete CMD condition")
		}
		if word(i) == "exist" || word(i) == "defined" || word(i) == "errorlevel" || word(i) == "cmdextversion" {
			i += 2
		} else if strings.Contains(word(i), "==") {
			i++
		} else {
			i += 3
		}
		if i >= len(spans) {
			return "", fmt.Errorf("incomplete CMD condition")
		}
		end := spans[i][0]
		if strings.Contains(s[:end], marker) {
			return "", fmt.Errorf("pass condition data as arguments to a script instead of templating CMD syntax")
		}
		body, err := wrapCMD(s[end:], marker)
		return s[:end] + body, err
	case "for":
		for i := 1; i < len(spans); i++ {
			if word(i) == "do" && i+1 < len(spans) {
				end := spans[i+1][0]
				if strings.Contains(s[:end], marker) {
					return "", fmt.Errorf("pass loop data as arguments to a script instead of templating CMD syntax")
				}
				body, err := wrapCMD(s[end:], marker)
				return s[:end] + body, err
			}
		}
		return "", fmt.Errorf("incomplete CMD loop")
	case "call":
		body, err := wrapCMDSimple(strings.TrimSpace(s[spans[0][1]:]), marker)
		return "call " + body, err
	}
	return `"%AD_COMMAND_RUNNER%" --internal-command-argv "%AD_COMMAND_INPUT%" -- ` + s, nil
}

func cmdWordSpans(s string) [][2]int {
	var out [][2]int
	start := -1
	quote := false
	for i := 0; i < len(s); i++ {
		if start < 0 {
			if strings.ContainsRune(" \t\r\n", rune(s[i])) {
				continue
			}
			start = i
		}
		if s[i] == '^' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '"' {
			quote = !quote
		}
		if !quote && strings.ContainsRune(" \t\r\n", rune(s[i])) {
			out = append(out, [2]int{start, i})
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, [2]int{start, len(s)})
	}
	return out
}
