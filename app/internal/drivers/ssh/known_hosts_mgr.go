package sshcore

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/crypto/ssh"
)

// LocalKnownHostRecord 表示本地 OpenSSH known_hosts 文件中的一条主机指纹记录
type LocalKnownHostRecord struct {
	LineNumber       int      `json:"lineNumber"`
	Patterns         []string `json:"patterns"`
	HostDisplay      string   `json:"hostDisplay"`
	Marker           string   `json:"marker,omitempty"` // "" | "@revoked" | "@cert-authority"
	Hashed           bool     `json:"hashed"`
	KeyType          string   `json:"keyType"`
	Fingerprint      string   `json:"fingerprint"`
	FingerprintLast6 string   `json:"fingerprintLast6"`
	Comment          string   `json:"comment,omitempty"`
}

// DefaultOpenSSHKnownHostsPath 返回当前用户默认 ~/.ssh/known_hosts 文件路径
func DefaultOpenSSHKnownHostsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".ssh", "known_hosts")
}

// ParseKnownHostsFile 只读解析 OpenSSH known_hosts 文件，提取主机模式、标记、算法与 SHA-256 指纹
func ParseKnownHostsFile(path string) (records []LocalKnownHostRecord, malformedCount int, err error) {
	p := expandTildePath(strings.TrimSpace(path))
	if p == "" {
		p = DefaultOpenSSHKnownHostsPath()
	}
	if p == "" {
		return nil, 0, nil
	}
	f, oerr := os.Open(p)
	if oerr != nil {
		if os.IsNotExist(oerr) {
			return nil, 0, nil
		}
		return nil, 0, oerr
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 512*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		raw := strings.TrimSpace(sc.Text())
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		marker, hosts, pubKey, comment, _, perr := ssh.ParseKnownHosts([]byte(raw))
		if perr != nil || pubKey == nil || len(hosts) == 0 {
			malformedCount++
			continue
		}
		fp := ssh.FingerprintSHA256(pubKey)
		last6 := fingerprintTail6(fp)
		hashed := false
		for _, h := range hosts {
			if strings.HasPrefix(h, "|1|") {
				hashed = true
				break
			}
		}
		records = append(records, LocalKnownHostRecord{
			LineNumber:       lineNo,
			Patterns:         hosts,
			HostDisplay:      strings.Join(hosts, ", "),
			Marker:           marker,
			Hashed:           hashed,
			KeyType:          pubKey.Type(),
			Fingerprint:      fp,
			FingerprintLast6: last6,
			Comment:          strings.TrimSpace(comment),
		})
	}
	if serr := sc.Err(); serr != nil {
		return records, malformedCount, serr
	}
	return records, malformedCount, nil
}

// RemoveKnownHostLineVerified 校验待删除记录的 SHA-256 指纹末 6 位后原子移除该行并保留 .bak 备份
func RemoveKnownHostLineVerified(path string, lineNumber int, expectedLast6 string) error {
	p := expandTildePath(strings.TrimSpace(path))
	if p == "" {
		p = DefaultOpenSSHKnownHostsPath()
	}
	if p == "" || lineNumber <= 0 {
		return i18n.NewError("t_err_ssh_known_host_invalid_line", "Invalid known_hosts line number", nil, nil)
	}
	want := strings.TrimSpace(expectedLast6)
	if len(want) < 6 {
		return i18n.NewError("t_err_ssh_known_host_verify_failed", "Fingerprint confirmation mismatch: please enter the last 6 characters of the SHA-256 fingerprint", nil, nil)
	}

	raw, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if lineNumber > len(lines) {
		return i18n.NewError("t_err_ssh_known_host_invalid_line", "Invalid known_hosts line number", nil, nil)
	}

	targetLine := strings.TrimSpace(lines[lineNumber-1])
	_, _, pubKey, _, _, perr := ssh.ParseKnownHosts([]byte(targetLine))
	if perr != nil || pubKey == nil {
		return i18n.NewError("t_err_ssh_known_host_invalid_line", "Target line is not a valid known_hosts key entry", nil, perr)
	}
	actualLast6 := fingerprintTail6(ssh.FingerprintSHA256(pubKey))
	if !strings.EqualFold(actualLast6, want) {
		return i18n.NewError("t_err_ssh_known_host_verify_failed", "Fingerprint confirmation mismatch: please enter the last 6 characters of the SHA-256 fingerprint", nil, nil)
	}

	// 写入 .bak 备份失败时立即中止，严禁在无备份情况下修改或删除原 known_hosts 记录
	if err := os.WriteFile(p+".bak", raw, 0o600); err != nil {
		return i18n.NewError("t_err_ssh_known_host_backup_failed", "Failed to write known_hosts backup: {err}", i18n.Args{"err": err.Error()}, err)
	}

	outLines := make([]string, 0, len(lines)-1)
	for i, ln := range lines {
		if i == lineNumber-1 {
			continue
		}
		outLines = append(outLines, ln)
	}
	updated := strings.Join(outLines, "\n")
	if updated != "" && !strings.HasSuffix(updated, "\n") {
		updated += "\n"
	}

	tmpPath := p + ".agentdeck.tmp"
	if err := os.WriteFile(tmpPath, []byte(updated), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, p); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func fingerprintTail6(fp string) string {
	s := strings.TrimSpace(fp)
	if len(s) <= 6 {
		return s
	}
	return s[len(s)-6:]
}
