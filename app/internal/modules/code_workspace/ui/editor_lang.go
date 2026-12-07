package ui

import (
	"path"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui/editor"
)

// resolveEditorLanguage 在 MyGo 内置 37 种语言基础上补充 Jenkinsfile/Groovy/Gradle、
// PowerShell、.gitignore、.env 以及 Dockerfile.* / Makefile.* 变体的完整语法高亮与括号配对。
func resolveEditorLanguage(filename, content string) *editor.Language {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(filename), `\`, "/"))
	low := strings.ToLower(base)

	// 1. 优先识别 Jenkinsfile / Groovy / Gradle（不含 .gradle.kts，交由 MyGo 原生 Kotlin 处理）
	if isJenkinsfileOrGroovyFilename(low) {
		return jenkinsfileGroovyLanguage
	}

	// 2. .gitignore / .dockerignore / .npmignore 等忽略规则文件
	if isIgnoreFilename(low) {
		return gitignoreLanguage
	}

	// 3. .env / .env.local / .env.production 等环境变量文件
	if isDotEnvFilename(low) {
		return dotenvLanguage
	}

	// 4. PowerShell 脚本 (.ps1 / .psm1 / .psd1)
	if isPowerShellFilename(low) {
		return powershellLanguage
	}

	// 5. MyGo 内置语言（精确文件名、扩展名与 shebang）
	if lang := editor.LanguageForText(base, content); lang != nil {
		return lang
	}

	// 6. 常见无扩展或前缀变体文件（Dockerfile.prod、Containerfile.dev、Makefile.ci 等）
	if strings.HasPrefix(low, "dockerfile.") || strings.HasPrefix(low, "containerfile.") || strings.HasSuffix(low, ".containerfile") {
		if lang := editor.LanguageFor("Dockerfile"); lang != nil {
			return lang
		}
	}
	if strings.HasPrefix(low, "makefile.") || strings.HasPrefix(low, "gnumakefile.") {
		if lang := editor.LanguageFor("Makefile"); lang != nil {
			return lang
		}
	}

	// 7. 内容特征兜底：无扩展名的 Groovy / Jenkins Pipeline 脚本
	if looksLikeJenkinsfileContent(content) {
		return jenkinsfileGroovyLanguage
	}
	return nil
}

func isJenkinsfileOrGroovyFilename(low string) bool {
	if low == "jenkinsfile" ||
		strings.HasPrefix(low, "jenkinsfile.") ||
		strings.HasPrefix(low, "jenkinsfile_") ||
		strings.HasPrefix(low, "jenkinsfile-") ||
		strings.HasSuffix(low, ".jenkinsfile") {
		return true
	}
	if strings.HasSuffix(low, ".gradle.kts") {
		return false
	}
	ext := path.Ext(low)
	switch ext {
	case ".groovy", ".gvy", ".gy", ".gsh", ".gradle":
		return true
	}
	return false
}

func isIgnoreFilename(low string) bool {
	switch low {
	case ".gitignore", ".dockerignore", ".npmignore", ".eslintignore", ".prettierignore", ".cursorignore", ".hgignore", ".bzrignore":
		return true
	}
	return strings.HasSuffix(low, ".gitignore") || strings.HasSuffix(low, ".dockerignore")
}

func isDotEnvFilename(low string) bool {
	return low == ".env" || strings.HasPrefix(low, ".env.") || strings.HasSuffix(low, ".env")
}

func isPowerShellFilename(low string) bool {
	switch path.Ext(low) {
	case ".ps1", ".psm1", ".psd1":
		return true
	}
	return false
}

func looksLikeJenkinsfileContent(content string) bool {
	if content == "" {
		return false
	}
	// 只扫描前 512 字节避免大文件开销
	head := content
	if len(head) > 512 {
		head = head[:512]
	}
	for _, raw := range strings.Split(head, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "#!") {
			if strings.Contains(strings.ToLower(line), "groovy") {
				return true
			}
			continue
		}
		if strings.HasPrefix(line, "@Library(") ||
			strings.HasPrefix(line, "pipeline {") || line == "pipeline{" ||
			strings.HasPrefix(line, "node(") || strings.HasPrefix(line, "node {") {
			return true
		}
		return false
	}
	return false
}

// --- Jenkinsfile / Groovy Language ---

var groovyBrackets = []editor.BracketPair{
	{Open: "{", Close: "}"},
	{Open: "(", Close: ")"},
	{Open: "[", Close: "]"},
}

var groovyAutoClose = []editor.BracketPair{
	{Open: "{", Close: "}", NotIn: []editor.TokenKind{editor.TokenString, editor.TokenComment}},
	{Open: "(", Close: ")", NotIn: []editor.TokenKind{editor.TokenString, editor.TokenComment}},
	{Open: "[", Close: "]", NotIn: []editor.TokenKind{editor.TokenString, editor.TokenComment}},
	{Open: `"`, Close: `"`, NotIn: []editor.TokenKind{editor.TokenString, editor.TokenComment}},
	{Open: "'", Close: "'", NotIn: []editor.TokenKind{editor.TokenString, editor.TokenComment}},
}

var jenkinsfileGroovyLanguage = &editor.Language{
	Name:         "Jenkinsfile / Groovy",
	Extensions:   []string{".groovy", ".gvy", ".gy", ".gsh", ".gradle", ".jenkinsfile"},
	Filenames:    []string{"Jenkinsfile", "jenkinsfile"},
	Interpreters: []string{"groovy"},
	LineComment:  "//",
	BlockComment: [2]string{"/*", "*/"},
	Brackets:     groovyBrackets,
	AutoClose:    groovyAutoClose,
	TabSize:      4,
	Tokenizer:    editor.TokenizerFunc(tokenizeGroovyJenkinsfile),
}

const (
	groovyStateNormal      uint64 = 0
	groovyStateBlockComm   uint64 = 1
	groovyStateTripleDQuot uint64 = 2
	groovyStateTripleSQuot uint64 = 3
)

var groovyKeywords = map[string]bool{
	// Groovy 语言关键字
	"as": true, "assert": true, "break": true, "case": true, "catch": true,
	"class": true, "const": true, "continue": true, "def": true, "default": true,
	"do": true, "else": true, "enum": true, "extends": true, "final": true,
	"finally": true, "for": true, "goto": true, "if": true, "implements": true,
	"import": true, "in": true, "instanceof": true, "interface": true, "new": true,
	"package": true, "private": true, "protected": true, "public": true, "return": true,
	"static": true, "super": true, "switch": true, "synchronized": true, "this": true,
	"throw": true, "throws": true, "trait": true, "transient": true, "try": true,
	"var": true, "volatile": true, "while": true,
	// Jenkins Declarative & Scripted Pipeline 结构块关键字
	"pipeline": true, "agent": true, "stages": true, "stage": true, "steps": true,
	"post": true, "environment": true, "options": true, "parameters": true, "triggers": true,
	"tools": true, "when": true, "matrix": true, "axes": true, "axis": true, "excludes": true,
	"exclude": true, "input": true, "parallel": true, "script": true, "node": true,
	"always": true, "changed": true, "fixed": true, "regression": true, "aborted": true,
	"failure": true, "success": true, "unstable": true, "unsuccessful": true, "cleanup": true,
	"any": true, "none": true, "docker": true, "dockerfile": true, "kubernetes": true,
	"label": true, "expression": true, "branch": true, "tag": true, "buildingTag": true,
	"changelog": true, "changeset": true, "changeRequest": true, "equals": true,
	"allOf": true, "anyOf": true, "not": true, "beforeAgent": true, "beforeInput": true,
	"beforeOptions": true, "triggeredBy": true,
}

var groovyTypes = map[string]bool{
	"void": true, "boolean": true, "byte": true, "char": true, "short": true,
	"int": true, "long": true, "float": true, "double": true,
	"String": true, "Object": true, "Map": true, "List": true, "Set": true,
	"Closure": true, "Exception": true, "Throwable": true, "File": true, "Integer": true,
	"Boolean": true, "BigDecimal": true, "Pattern": true,
}

var groovyConstants = map[string]bool{
	"true": true, "false": true, "null": true,
	"env": true, "params": true, "currentBuild": true, "scm": true, "WORKSPACE": true,
}

var jenkinsBuiltinSteps = map[string]bool{
	"sh": true, "bat": true, "powershell": true, "pwsh": true, "echo": true, "error": true,
	"dir": true, "ws": true, "withEnv": true, "withCredentials": true, "withDockerRegistry": true,
	"checkout": true, "git": true, "stash": true, "unstash": true, "archiveArtifacts": true,
	"junit": true, "publishHTML": true, "recordIssues": true, "build": true, "catchError": true,
	"warnError": true, "timeout": true, "retry": true, "sleep": true, "lock": true,
	"milestone": true, "timestamps": true, "ansiColor": true, "disableConcurrentBuilds": true,
	"buildDiscarder": true, "logRotator": true, "skipDefaultCheckout": true, "cleanWs": true,
	"deleteDir": true, "readFile": true, "writeFile": true, "fileExists": true, "readJSON": true,
	"readYaml": true, "writeJSON": true, "writeYaml": true, "emailext": true, "mail": true,
	"slackSend": true, "string": true, "booleanParam": true, "choice": true, "text": true,
	"password": true, "credentials": true, "usernamePassword": true, "stringCredentials": true,
	"sshUserPrivateKey": true, "cron": true, "pollSCM": true, "upstream": true,
	"image": true, "args": true, "registryUrl": true, "registryCredentialsId": true,
	"reuseNode": true, "customWorkspace": true, "println": true, "print": true,
}

func appendToken(tokens []editor.Token, end int, kind editor.TokenKind) []editor.Token {
	if len(tokens) > 0 && tokens[len(tokens)-1].Kind == kind {
		tokens[len(tokens)-1].End = end
		return tokens
	}
	return append(tokens, editor.Token{End: end, Kind: kind})
}

func tokenizeGroovyJenkinsfile(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	n := len(line)
	i := 0
	if n == 0 {
		return tokens, state
	}

	// 延续跨行块注释或跨行三引号字符串
	switch state {
	case groovyStateBlockComm:
		if end := strings.Index(line, "*/"); end >= 0 {
			tokens = appendToken(tokens, end+2, editor.TokenComment)
			i = end + 2
			state = groovyStateNormal
		} else {
			return appendToken(tokens, n, editor.TokenComment), groovyStateBlockComm
		}
	case groovyStateTripleDQuot:
		tokens, i, state = scanGroovyTripleString(line, 0, '"', true, tokens)
	case groovyStateTripleSQuot:
		tokens, i, state = scanGroovyTripleString(line, 0, '\'', false, tokens)
	}

	// 行首 Shebang
	if i == 0 && strings.HasPrefix(line, "#!") {
		return appendToken(tokens, n, editor.TokenComment), groovyStateNormal
	}

	for i < n {
		ch := line[i]
		// 空白
		if ch == ' ' || ch == '\t' || ch == '\r' {
			start := i
			for i < n && (line[i] == ' ' || line[i] == '\t' || line[i] == '\r') {
				i++
			}
			_ = start
			tokens = appendToken(tokens, i, editor.TokenText)
			continue
		}

		// 单行注释 //
		if ch == '/' && i+1 < n && line[i+1] == '/' {
			return appendToken(tokens, n, editor.TokenComment), groovyStateNormal
		}

		// 块注释 /* ... */
		if ch == '/' && i+1 < n && line[i+1] == '*' {
			if end := strings.Index(line[i+2:], "*/"); end >= 0 {
				i = i + 2 + end + 2
				tokens = appendToken(tokens, i, editor.TokenComment)
				continue
			}
			return appendToken(tokens, n, editor.TokenComment), groovyStateBlockComm
		}

		// 三引号多行字符串 """...""" 或 '''...'''
		if (ch == '"' || ch == '\'') && i+2 < n && line[i+1] == ch && line[i+2] == ch {
			tokens = appendToken(tokens, i+3, editor.TokenString)
			tokens, i, state = scanGroovyTripleString(line, i+3, ch, ch == '"', tokens)
			continue
		}

		// 单行双引号 GString（支持 \ 转义与 ${...} / $var 插值）
		if ch == '"' {
			tokens, i = scanGroovyQuotedString(line, i, '"', true, tokens)
			continue
		}

		// 单行单引号字符串
		if ch == '\'' {
			tokens, i = scanGroovyQuotedString(line, i, '\'', false, tokens)
			continue
		}

		// 注解 @Library / @NonCPS / @Field
		if ch == '@' && i+1 < n && isIdentStart(line[i+1]) {
			i++
			for i < n && isIdentPart(line[i]) {
				i++
			}
			tokens = appendToken(tokens, i, editor.TokenMeta)
			continue
		}

		// 数字（十六进制 / 浮点 / 下划线分隔）
		if ch >= '0' && ch <= '9' {
			i = scanNumberLiteral(line, i)
			tokens = appendToken(tokens, i, editor.TokenNumber)
			continue
		}

		// 标识符 / 关键字 / 内置 Pipeline 步骤 / 命名参数属性
		if isIdentStart(ch) {
			start := i
			i++
			for i < n && isIdentPart(line[i]) {
				i++
			}
			word := line[start:i]
			kind := classifyGroovyIdent(line, start, i, word)
			tokens = appendToken(tokens, i, kind)
			continue
		}

		// 括号与标点
		switch ch {
		case '{', '}', '(', ')', '[', ']', ',', ';', '.':
			i++
			tokens = appendToken(tokens, i, editor.TokenPunctuation)
		case '=', '!', '<', '>', '+', '-', '*', '/', '%', '&', '|', '^', '~', '?', ':':
			i++
			for i < n && strings.IndexByte("=!<>+-*/%&|^~?:", line[i]) >= 0 {
				// 避免吞掉 // 或 /* 注释起点
				if line[i] == '/' && i+1 < n && (line[i+1] == '/' || line[i+1] == '*') {
					break
				}
				i++
			}
			tokens = appendToken(tokens, i, editor.TokenOperator)
		default:
			i++
			tokens = appendToken(tokens, i, editor.TokenText)
		}
	}

	return tokens, state
}

func scanGroovyTripleString(line string, start int, quote byte, interp bool, tokens []editor.Token) ([]editor.Token, int, uint64) {
	n := len(line)
	i := start
	contState := groovyStateTripleSQuot
	if quote == '"' {
		contState = groovyStateTripleDQuot
	}
	for i < n {
		if line[i] == quote && i+2 < n && line[i+1] == quote && line[i+2] == quote {
			if i > start {
				tokens = appendToken(tokens, i, editor.TokenString)
			}
			i += 3
			tokens = appendToken(tokens, i, editor.TokenString)
			return tokens, i, groovyStateNormal
		}
		if line[i] == '\\' && i+1 < n {
			if i > start {
				tokens = appendToken(tokens, i, editor.TokenString)
			}
			i += 2
			tokens = appendToken(tokens, i, editor.TokenEscape)
			start = i
			continue
		}
		if interp && line[i] == '$' {
			if next, ok := scanGroovyInterpolation(line, i); ok {
				if i > start {
					tokens = appendToken(tokens, i, editor.TokenString)
				}
				tokens = appendToken(tokens, next, editor.TokenEscape)
				i = next
				start = i
				continue
			}
		}
		i++
	}
	if n > start {
		tokens = appendToken(tokens, n, editor.TokenString)
	}
	return tokens, n, contState
}

func scanGroovyQuotedString(line string, start int, quote byte, interp bool, tokens []editor.Token) ([]editor.Token, int) {
	n := len(line)
	i := start + 1
	segStart := start
	for i < n {
		if line[i] == '\\' && i+1 < n {
			if i > segStart {
				tokens = appendToken(tokens, i, editor.TokenString)
			}
			i += 2
			tokens = appendToken(tokens, i, editor.TokenEscape)
			segStart = i
			continue
		}
		if interp && line[i] == '$' {
			if next, ok := scanGroovyInterpolation(line, i); ok {
				if i > segStart {
					tokens = appendToken(tokens, i, editor.TokenString)
				}
				tokens = appendToken(tokens, next, editor.TokenEscape)
				i = next
				segStart = i
				continue
			}
		}
		if line[i] == quote {
			i++
			tokens = appendToken(tokens, i, editor.TokenString)
			return tokens, i
		}
		i++
	}
	tokens = appendToken(tokens, n, editor.TokenString)
	return tokens, n
}

func scanGroovyInterpolation(line string, pos int) (int, bool) {
	n := len(line)
	if pos+1 >= n {
		return pos, false
	}
	if line[pos+1] == '{' {
		depth := 1
		i := pos + 2
		for i < n && depth > 0 {
			switch line[i] {
			case '{':
				depth++
			case '}':
				depth--
			}
			i++
		}
		return i, true
	}
	if isIdentStart(line[pos+1]) {
		i := pos + 2
		for i < n && (isIdentPart(line[i]) || line[i] == '.') {
			if line[i] == '.' && (i+1 >= n || !isIdentStart(line[i+1])) {
				break
			}
			i++
		}
		return i, true
	}
	return pos, false
}

func classifyGroovyIdent(line string, start, end int, word string) editor.TokenKind {
	// 紧跟单个 ':' 且非 '::' -> Map/命名参数键（如 artifacts: 'dist/*.zip'）
	j := end
	for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
		j++
	}
	if j < len(line) && line[j] == ':' && (j+1 >= len(line) || line[j+1] != ':') {
		// 排除 switch 的 case/default 与三元运算符
		if !groovyKeywords[word] {
			return editor.TokenProperty
		}
	}

	// 属性访问 .prop
	isMember := start > 0 && line[start-1] == '.'
	if !isMember {
		if groovyKeywords[word] {
			return editor.TokenKeyword
		}
		if groovyConstants[word] {
			return editor.TokenConstant
		}
		if groovyTypes[word] {
			return editor.TokenType
		}
		if jenkinsBuiltinSteps[word] {
			return editor.TokenFunction
		}
	}

	// 方法调用 foo(...)
	if j < len(line) && line[j] == '(' {
		return editor.TokenFunction
	}
	if isMember {
		return editor.TokenProperty
	}
	if isAllCapsIdent(word) {
		return editor.TokenConstant
	}
	if len(word) > 1 && word[0] >= 'A' && word[0] <= 'Z' {
		return editor.TokenType
	}
	return editor.TokenVariable
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '$'
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func isAllCapsIdent(s string) bool {
	if len(s) < 2 {
		return false
	}
	hasLetter := false
	for _, r := range s {
		if unicode.IsLetter(r) {
			if !unicode.IsUpper(r) {
				return false
			}
			hasLetter = true
		} else if !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return hasLetter
}

func scanNumberLiteral(line string, start int) int {
	n := len(line)
	i := start
	if line[i] == '0' && i+1 < n && (line[i+1] == 'x' || line[i+1] == 'X') {
		i += 2
		for i < n && ((line[i] >= '0' && line[i] <= '9') || (line[i] >= 'a' && line[i] <= 'f') || (line[i] >= 'A' && line[i] <= 'F') || line[i] == '_') {
			i++
		}
		return i
	}
	for i < n && ((line[i] >= '0' && line[i] <= '9') || line[i] == '_') {
		i++
	}
	if i < n && line[i] == '.' && i+1 < n && line[i+1] >= '0' && line[i+1] <= '9' {
		i++
		for i < n && ((line[i] >= '0' && line[i] <= '9') || line[i] == '_') {
			i++
		}
	}
	if i < n && (line[i] == 'e' || line[i] == 'E') {
		i++
		if i < n && (line[i] == '+' || line[i] == '-') {
			i++
		}
		for i < n && ((line[i] >= '0' && line[i] <= '9') || line[i] == '_') {
			i++
		}
	}
	for i < n && (line[i] == 'L' || line[i] == 'l' || line[i] == 'f' || line[i] == 'F' || line[i] == 'd' || line[i] == 'D' || line[i] == 'G' || line[i] == 'g') {
		i++
	}
	return i
}

// --- .gitignore Language ---

var gitignoreLanguage = &editor.Language{
	Name:        "Git Ignore",
	Filenames:   []string{".gitignore", ".dockerignore", ".npmignore", ".eslintignore", ".prettierignore", ".cursorignore"},
	LineComment: "#",
	TabSize:     2,
	Tokenizer:   editor.TokenizerFunc(tokenizeGitIgnore),
}

func tokenizeGitIgnore(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	n := len(line)
	if n == 0 {
		return tokens, 0
	}
	trimmed := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(trimmed, "#") {
		return appendToken(tokens, n, editor.TokenComment), 0
	}
	i := 0
	if line[0] == '!' {
		tokens = appendToken(tokens, 1, editor.TokenOperator)
		i = 1
	}
	for i < n {
		switch line[i] {
		case '\\':
			if i+1 < n {
				i += 2
				tokens = appendToken(tokens, i, editor.TokenEscape)
				continue
			}
			i++
			tokens = appendToken(tokens, i, editor.TokenText)
		case '*', '?':
			for i < n && (line[i] == '*' || line[i] == '?') {
				i++
			}
			tokens = appendToken(tokens, i, editor.TokenKeyword)
		case '[':
			end := strings.IndexByte(line[i+1:], ']')
			if end >= 0 {
				i = i + 1 + end + 1
				tokens = appendToken(tokens, i, editor.TokenKeyword)
				continue
			}
			i++
			tokens = appendToken(tokens, i, editor.TokenPunctuation)
		case '/':
			i++
			tokens = appendToken(tokens, i, editor.TokenPunctuation)
		default:
			i++
			tokens = appendToken(tokens, i, editor.TokenString)
		}
	}
	return tokens, 0
}

// --- .env Language ---

var dotenvLanguage = &editor.Language{
	Name:        "DotEnv",
	Extensions:  []string{".env"},
	Filenames:   []string{".env"},
	LineComment: "#",
	TabSize:     2,
	Tokenizer:   editor.TokenizerFunc(tokenizeDotEnv),
}

func tokenizeDotEnv(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	n := len(line)
	if n == 0 {
		return tokens, 0
	}
	i := 0
	for i < n && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i > 0 {
		tokens = appendToken(tokens, i, editor.TokenText)
	}
	if i >= n {
		return tokens, 0
	}
	if line[i] == '#' {
		return appendToken(tokens, n, editor.TokenComment), 0
	}
	if strings.HasPrefix(line[i:], "export ") || strings.HasPrefix(line[i:], "export\t") {
		i += len("export")
		tokens = appendToken(tokens, i, editor.TokenKeyword)
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		tokens = appendToken(tokens, i, editor.TokenText)
	}
	eq := strings.IndexByte(line[i:], '=')
	if eq < 0 {
		return appendToken(tokens, n, editor.TokenVariable), 0
	}
	if eq > 0 {
		tokens = appendToken(tokens, i+eq, editor.TokenVariable)
	}
	i += eq + 1
	tokens = appendToken(tokens, i, editor.TokenOperator)
	for i < n && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i >= n {
		return tokens, 0
	}
	if line[i] == '"' || line[i] == '\'' {
		quote := line[i]
		tokens, i = scanGroovyQuotedString(line, i, quote, quote == '"', tokens)
		if i < n {
			rest := strings.TrimLeft(line[i:], " \t")
			if strings.HasPrefix(rest, "#") {
				tokens = appendToken(tokens, n, editor.TokenComment)
			} else {
				tokens = appendToken(tokens, n, editor.TokenText)
			}
		}
		return tokens, 0
	}
	valEnd := n
	if hash := strings.Index(line[i:], " #"); hash >= 0 {
		valEnd = i + hash
	}
	val := strings.TrimSpace(line[i:valEnd])
	switch strings.ToLower(val) {
	case "true", "false", "null":
		tokens = appendToken(tokens, valEnd, editor.TokenConstant)
	default:
		if len(val) > 0 && val[0] >= '0' && val[0] <= '9' && scanNumberLiteral(val, 0) == len(val) {
			tokens = appendToken(tokens, valEnd, editor.TokenNumber)
		} else {
			tokens = appendToken(tokens, valEnd, editor.TokenString)
		}
	}
	if valEnd < n {
		tokens = appendToken(tokens, n, editor.TokenComment)
	}
	return tokens, 0
}

// --- PowerShell Language ---

var powershellLanguage = &editor.Language{
	Name:         "PowerShell",
	Extensions:   []string{".ps1", ".psm1", ".psd1"},
	Interpreters: []string{"pwsh", "powershell"},
	LineComment:  "#",
	BlockComment: [2]string{"<#", "#>"},
	Brackets:     groovyBrackets,
	AutoClose:    groovyAutoClose,
	TabSize:      4,
	Tokenizer:    editor.TokenizerFunc(tokenizePowerShell),
}

var psKeywords = map[string]bool{
	"begin": true, "break": true, "catch": true, "class": true, "continue": true,
	"data": true, "default": true, "do": true, "dynamicparam": true, "else": true,
	"elseif": true, "end": true, "enum": true, "exit": true, "filter": true,
	"finally": true, "for": true, "foreach": true, "from": true, "function": true,
	"hidden": true, "if": true, "in": true, "inlinescript": true, "parallel": true,
	"param": true, "process": true, "return": true, "sequence": true, "static": true,
	"switch": true, "throw": true, "trap": true, "try": true, "until": true,
	"using": true, "var": true, "while": true, "workflow": true,
}

func tokenizePowerShell(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	n := len(line)
	if n == 0 {
		return tokens, state
	}
	i := 0
	if state == 1 {
		if end := strings.Index(line, "#>"); end >= 0 {
			tokens = appendToken(tokens, end+2, editor.TokenComment)
			i = end + 2
			state = 0
		} else {
			return appendToken(tokens, n, editor.TokenComment), 1
		}
	}
	for i < n {
		ch := line[i]
		if ch == ' ' || ch == '\t' || ch == '\r' {
			for i < n && (line[i] == ' ' || line[i] == '\t' || line[i] == '\r') {
				i++
			}
			tokens = appendToken(tokens, i, editor.TokenText)
			continue
		}
		if ch == '<' && i+1 < n && line[i+1] == '#' {
			if end := strings.Index(line[i+2:], "#>"); end >= 0 {
				i = i + 2 + end + 2
				tokens = appendToken(tokens, i, editor.TokenComment)
				continue
			}
			return appendToken(tokens, n, editor.TokenComment), 1
		}
		if ch == '#' {
			return appendToken(tokens, n, editor.TokenComment), 0
		}
		if ch == '"' || ch == '\'' {
			tokens, i = scanPowerShellQuotedString(line, i, ch, tokens)
			continue
		}
		if ch == '$' {
			i++
			if i < n && line[i] == '{' {
				for i < n && line[i] != '}' {
					i++
				}
				if i < n {
					i++
				}
			} else {
				for i < n && (isIdentPart(line[i]) || line[i] == ':') {
					i++
				}
			}
			tokens = appendToken(tokens, i, editor.TokenVariable)
			continue
		}
		if ch == '-' && i+1 < n && ((line[i+1] >= 'a' && line[i+1] <= 'z') || (line[i+1] >= 'A' && line[i+1] <= 'Z')) {
			i++
			for i < n && (isIdentPart(line[i]) || line[i] == '-') {
				i++
			}
			tokens = appendToken(tokens, i, editor.TokenAttribute)
			continue
		}
		if ch == '[' {
			end := strings.IndexByte(line[i+1:], ']')
			if end > 0 && end < 48 {
				i = i + 1 + end + 1
				tokens = appendToken(tokens, i, editor.TokenType)
				continue
			}
			i++
			tokens = appendToken(tokens, i, editor.TokenPunctuation)
			continue
		}
		if ch >= '0' && ch <= '9' {
			i = scanNumberLiteral(line, i)
			tokens = appendToken(tokens, i, editor.TokenNumber)
			continue
		}
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' {
			start := i
			i++
			for i < n && (isIdentPart(line[i]) || line[i] == '-') {
				i++
			}
			word := line[start:i]
			low := strings.ToLower(word)
			switch {
			case psKeywords[low]:
				tokens = appendToken(tokens, i, editor.TokenKeyword)
			case strings.Contains(word, "-"):
				tokens = appendToken(tokens, i, editor.TokenFunction)
			default:
				tokens = appendToken(tokens, i, editor.TokenText)
			}
			continue
		}
		if strings.IndexByte("{}()[],;.", ch) >= 0 {
			i++
			tokens = appendToken(tokens, i, editor.TokenPunctuation)
			continue
		}
		if strings.IndexByte("=!<>+-*/%|&", ch) >= 0 {
			i++
			tokens = appendToken(tokens, i, editor.TokenOperator)
			continue
		}
		i++
		tokens = appendToken(tokens, i, editor.TokenText)
	}
	return tokens, state
}

func scanPowerShellQuotedString(line string, start int, quote byte, tokens []editor.Token) ([]editor.Token, int) {
	n := len(line)
	i := start + 1
	segStart := start
	for i < n {
		if quote == '"' && line[i] == '`' && i+1 < n {
			if i > segStart {
				tokens = appendToken(tokens, i, editor.TokenString)
			}
			i += 2
			tokens = appendToken(tokens, i, editor.TokenEscape)
			segStart = i
			continue
		}
		if quote == '"' && line[i] == '$' {
			if next, ok := scanGroovyInterpolation(line, i); ok {
				if i > segStart {
					tokens = appendToken(tokens, i, editor.TokenString)
				}
				tokens = appendToken(tokens, next, editor.TokenEscape)
				i = next
				segStart = i
				continue
			}
		}
		if line[i] == quote {
			if quote == '\'' && i+1 < n && line[i+1] == '\'' {
				if i > segStart {
					tokens = appendToken(tokens, i, editor.TokenString)
				}
				i += 2
				tokens = appendToken(tokens, i, editor.TokenEscape)
				segStart = i
				continue
			}
			i++
			tokens = appendToken(tokens, i, editor.TokenString)
			return tokens, i
		}
		i++
	}
	tokens = appendToken(tokens, n, editor.TokenString)
	return tokens, n
}
