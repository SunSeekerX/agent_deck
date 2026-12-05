package termemu

import (
	"fmt"
	"io"
	"path"
	"strings"
	"sync"

	"agent_deck/internal/kit/i18n"
)

// DemoStream 供 --demo 演示模式与无头 UI 测试使用的交互式模拟 SSH Shell 流（发出真实 ANSI 与 OSC 7）
type DemoStream struct {
	hostName string
	user     string
	cwd      string
	pr       *io.PipeReader
	pw       *io.PipeWriter
	mu       sync.Mutex
	lineBuf  []rune
	closed   bool
}

// NewDemoStream 创建一个可交互模拟 Shell 流，并预输出欢迎横幅与初始目录 OSC 7
func NewDemoStream(user, hostName, initialDir, startupCmd string) *DemoStream {
	if user == "" {
		user = "deploy"
	}
	if hostName == "" {
		hostName = "prod-gpu-01"
	}
	if initialDir == "" {
		initialDir = "/home/" + user
	}
	pr, pw := io.Pipe()
	ds := &DemoStream{
		hostName: hostName,
		user:     user,
		cwd:      initialDir,
		pr:       pr,
		pw:       pw,
	}
	go func() {
		// 字符单元格模拟终端不支持 RTL 阿拉伯连写整形，RTL 语言下保持标准英文 Linux SSH 登录横幅
		termBundle := i18n.Current()
		if i18n.IsRTL(termBundle.Locale()) {
			termBundle = i18n.BundleFor("en")
		}
		banner := fmt.Sprintf(
			"\x1b]7;file://%s%s\x07\x1b]0;%s@%s: %s\x07"+
				"\x1b[1;36mAgentDeck Native GPU SSH Terminal\x1b[0m · \x1b[32m%s\x1b[0m\r\n"+
				"\x1b[90mUbuntu 24.04.1 LTS (GNU/Linux 6.8.0-49-generic x86_64) · %s\x1b[0m\r\n"+
				"\x1b[90m%s\x1b[0m\r\n\r\n",
			hostName, initialDir, user, hostName, initialDir,
			termBundle.Tf("t_err_term_demo_reused_conn", i18n.Args{"user": user, "host": hostName}),
			termBundle.T("t_err_term_demo_sftp_follow"),
			termBundle.T("t_err_term_demo_welcome_hint"),
		)
		_, _ = pw.Write([]byte(banner))
		ds.writePrompt()
		if cmd := strings.TrimSpace(startupCmd); cmd != "" {
			_, _ = ds.Write([]byte(cmd + "\r"))
		}
	}()
	return ds
}

func (d *DemoStream) writePrompt() {
	osc := fmt.Sprintf("\x1b]7;file://%s%s\x07", d.hostName, d.cwd)
	prompt := fmt.Sprintf("%s\x1b[1;32m%s@%s\x1b[0m:\x1b[1;34m%s\x1b[0m$ ", osc, d.user, d.hostName, d.cwd)
	_, _ = d.pw.Write([]byte(prompt))
}

func (d *DemoStream) Read(p []byte) (int, error) {
	return d.pr.Read(p)
}

func (d *DemoStream) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, io.ErrClosedPipe
	}
	for _, r := range string(p) {
		switch r {
		case '\r', '\n':
			_, _ = d.pw.Write([]byte("\r\n"))
			cmd := strings.TrimSpace(string(d.lineBuf))
			d.lineBuf = d.lineBuf[:0]
			d.execDemoCommand(cmd)
			d.writePrompt()
		case 0x7f, '\b':
			if len(d.lineBuf) > 0 {
				d.lineBuf = d.lineBuf[:len(d.lineBuf)-1]
				_, _ = d.pw.Write([]byte("\b \b"))
			}
		case 0x03: // Ctrl+C
			d.lineBuf = d.lineBuf[:0]
			_, _ = d.pw.Write([]byte("^C\r\n"))
			d.writePrompt()
		case 0x0c: // Ctrl+L
			_, _ = d.pw.Write([]byte("\x1b[2J\x1b[H"))
			d.writePrompt()
		default:
			if r >= 0x20 {
				d.lineBuf = append(d.lineBuf, r)
				_, _ = d.pw.Write([]byte(string(r)))
			}
		}
	}
	return len(p), nil
}

func (d *DemoStream) execDemoCommand(cmd string) {
	if cmd == "" {
		return
	}
	fields := strings.Fields(cmd)
	switch fields[0] {
	case "help":
		_, _ = d.pw.Write([]byte(i18n.T("t_err_term_demo_help_prefix") + ": \x1b[36mls\x1b[0m, \x1b[36mcd <dir>\x1b[0m, \x1b[36mpwd\x1b[0m, \x1b[36muname -a\x1b[0m, \x1b[36mfree -h\x1b[0m, \x1b[36mclaude\x1b[0m, \x1b[36mclear\x1b[0m\r\n"))
	case "pwd":
		_, _ = d.pw.Write([]byte(d.cwd + "\r\n"))
	case "clear":
		_, _ = d.pw.Write([]byte("\x1b[2J\x1b[H"))
	case "ls":
		_, _ = d.pw.Write([]byte("\x1b[1;34m.claude\x1b[0m  \x1b[1;34m.codex\x1b[0m  \x1b[1;34mprojects\x1b[0m  \x1b[1;34mscripts\x1b[0m  \x1b[32mdeploy.sh\x1b[0m  docker-compose.yml  README.md\r\n"))
	case "cd":
		target := "/home/" + d.user
		if len(fields) > 1 {
			arg := fields[1]
			if arg == "~" {
				target = "/home/" + d.user
			} else if strings.HasPrefix(arg, "/") {
				target = path.Clean(arg)
			} else {
				target = path.Clean(path.Join(d.cwd, arg))
			}
		}
		d.cwd = target
	case "uname":
		_, _ = d.pw.Write([]byte("Linux " + d.hostName + " 6.8.0-49-generic #49-Ubuntu SMP x86_64 GNU/Linux\r\n"))
	case "free":
		_, _ = d.pw.Write([]byte("               total        used        free      shared  buff/cache   available\r\nMem:            62Gi        18Gi        24Gi       512Mi        20Gi        43Gi\r\n"))
	case "claude":
		_, _ = d.pw.Write([]byte("\x1b[1;35mClaude Code v2.1.x\x1b[0m · " + i18n.T("t_err_term_demo_claude_connected") + "\r\n"))
	default:
		_, _ = d.pw.Write([]byte(fmt.Sprintf("\x1b[33m[demo]\x1b[0m executed: %s\r\n", cmd)))
	}
}

func (d *DemoStream) Resize(_, _ int) error { return nil }
func (d *DemoStream) Wait() error           { return nil }
func (d *DemoStream) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	d.mu.Unlock()
	_ = d.pw.Close()
	return d.pr.Close()
}
