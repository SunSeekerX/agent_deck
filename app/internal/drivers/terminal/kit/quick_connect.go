package termkit

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// QuickConnectTarget 表示由快捷连接栏或命令面板解析出的连接目标（零网络解析、自动剥离内嵌密码）
type QuickConnectTarget struct {
	Protocol         string `json:"protocol"` // "ssh" | "rdp" | "telnet"
	User             string `json:"user,omitempty"`
	Host             string `json:"host"`
	Port             int    `json:"port"`
	IdentityFile     string `json:"identityFile,omitempty"`
	JumpHost         string `json:"jumpHost,omitempty"`
	StrippedPassword bool   `json:"strippedPassword,omitempty"`
}

// ParseQuickConnect 解析 user@host[:port]、ssh://、rdp://、telnet:// 以及 "ssh -p -l -i -J ..." 命令行。
// 严格拒绝控制字符与 shell 管道/连接符，并自动剥离 URI 中的明文密码。
func ParseQuickConnect(raw string) (QuickConnectTarget, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return QuickConnectTarget{}, fmt.Errorf("empty quick-connect target")
	}
	if strings.ContainsAny(s, "\r\n\x00;|&`$") {
		return QuickConnectTarget{}, fmt.Errorf("unsafe characters in quick-connect input")
	}

	lo := strings.ToLower(s)
	if strings.HasPrefix(lo, "ssh://") || strings.HasPrefix(lo, "rdp://") || strings.HasPrefix(lo, "telnet://") {
		return parseQuickConnectURI(s)
	}
	if strings.HasPrefix(lo, "ssh ") || lo == "ssh" {
		return parseSSHCommandLine(s)
	}
	return parseUserHostPort("ssh", s)
}

func parseQuickConnectURI(raw string) (QuickConnectTarget, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return QuickConnectTarget{}, err
	}
	proto := strings.ToLower(u.Scheme)
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return QuickConnectTarget{}, fmt.Errorf("missing host in URI")
	}
	port := defaultPortForProto(proto)
	if ps := u.Port(); ps != "" {
		p, perr := strconv.Atoi(ps)
		if perr != nil || p < 1 || p > 65535 {
			return QuickConnectTarget{}, fmt.Errorf("invalid port %q", ps)
		}
		port = p
	}
	res := QuickConnectTarget{
		Protocol: proto,
		Host:     host,
		Port:     port,
	}
	if u.User != nil {
		res.User = u.User.Username()
		if _, hasPass := u.User.Password(); hasPass {
			res.StrippedPassword = true
		}
	}
	return res, nil
}

func parseSSHCommandLine(raw string) (QuickConnectTarget, error) {
	fields := splitSimpleArgs(raw)
	if len(fields) < 2 {
		return QuickConnectTarget{}, fmt.Errorf("missing ssh host")
	}
	res := QuickConnectTarget{Protocol: "ssh", Port: 22}
	var positional string
	for i := 1; i < len(fields); i++ {
		tok := fields[i]
		switch tok {
		case "-p":
			if i+1 >= len(fields) {
				return QuickConnectTarget{}, fmt.Errorf("missing value for -p")
			}
			i++
			p, err := strconv.Atoi(fields[i])
			if err != nil || p < 1 || p > 65535 {
				return QuickConnectTarget{}, fmt.Errorf("invalid port %q", fields[i])
			}
			res.Port = p
		case "-l":
			if i+1 >= len(fields) {
				return QuickConnectTarget{}, fmt.Errorf("missing value for -l")
			}
			i++
			res.User = fields[i]
		case "-i":
			if i+1 >= len(fields) {
				return QuickConnectTarget{}, fmt.Errorf("missing value for -i")
			}
			i++
			res.IdentityFile = fields[i]
		case "-J":
			if i+1 >= len(fields) {
				return QuickConnectTarget{}, fmt.Errorf("missing value for -J")
			}
			i++
			res.JumpHost = fields[i]
		default:
			if strings.HasPrefix(tok, "-") {
				// 跳过常见无参标记 (-A, -X, -Y, -t, -v 等)；遇到危险的 -o ProxyCommand 等直接忽略参数值
				if tok == "-o" && i+1 < len(fields) {
					i++
				}
				continue
			}
			if positional == "" {
				positional = tok
			}
		}
	}
	if positional == "" {
		return QuickConnectTarget{}, fmt.Errorf("missing ssh host")
	}
	parsed, err := parseUserHostPort("ssh", positional)
	if err != nil {
		return QuickConnectTarget{}, err
	}
	res.Host = parsed.Host
	if res.User == "" {
		res.User = parsed.User
	}
	if parsed.Port != 22 && res.Port == 22 {
		res.Port = parsed.Port
	}
	res.StrippedPassword = parsed.StrippedPassword
	return res, nil
}

func parseUserHostPort(proto, s string) (QuickConnectTarget, error) {
	res := QuickConnectTarget{
		Protocol: proto,
		Port:     defaultPortForProto(proto),
	}
	hostPart := s
	if at := strings.LastIndex(s, "@"); at >= 0 {
		userPart := s[:at]
		hostPart = s[at+1:]
		if colon := strings.IndexByte(userPart, ':'); colon >= 0 {
			res.User = userPart[:colon]
			res.StrippedPassword = true
		} else {
			res.User = userPart
		}
	}
	hostPart = strings.TrimSpace(hostPart)
	if hostPart == "" {
		return QuickConnectTarget{}, fmt.Errorf("missing host")
	}
	// 支持 IPv6 [::1]:2222 或 host:port
	if h, pStr, err := net.SplitHostPort(hostPart); err == nil {
		p, perr := strconv.Atoi(pStr)
		if perr != nil || p < 1 || p > 65535 {
			return QuickConnectTarget{}, fmt.Errorf("invalid port %q", pStr)
		}
		res.Host = strings.Trim(h, "[]")
		res.Port = p
	} else {
		res.Host = strings.Trim(hostPart, "[]")
	}
	if res.Host == "" || strings.ContainsAny(res.Host, " \t/") {
		return QuickConnectTarget{}, fmt.Errorf("invalid host %q", res.Host)
	}
	return res, nil
}

func defaultPortForProto(proto string) int {
	switch proto {
	case "rdp":
		return 3389
	case "telnet":
		return 23
	default:
		return 22
	}
}

func splitSimpleArgs(s string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case ' ', '\t':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
