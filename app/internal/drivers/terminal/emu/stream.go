package termemu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"

	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/drivers/ssh"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// ErrUnexpectedDisconnect 标识 SSH 会话并非由远端 Shell 正常 exit/Ctrl+D 退出，而是网络断线或对端异常中止
var ErrUnexpectedDisconnect = errors.New("ssh session disconnected unexpectedly")

// IsUnexpectedDisconnect 判断终端退出错误是否属于需要自动重连的意外断线
func IsUnexpectedDisconnect(err error) bool {
	if err == nil || errors.Is(err, io.EOF) {
		return false
	}
	return errors.Is(err, ErrUnexpectedDisconnect) || !isNormalSSHExit(err)
}

func isNormalSSHExit(err error) bool {
	if err == nil {
		return true
	}
	var exitErr *ssh.ExitError
	return errors.As(err, &exitErr)
}

// Stream 统一抽象底层交互式终端字节流（屏蔽 SSH Shell、Windows ConPTY 与演示流差异）
type Stream interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	Wait() error
}

// SSHStreamOptions 定义打开远端交互式 SSH PTY 通道的可选参数
type SSHStreamOptions struct {
	Cols         int
	Rows         int
	TermType     string
	StartupCmd   string
	ForwardAgent bool
	EnableX11    bool
	EnvVars      string
}

// SSHStream 封装复用 sshcore.Lease 上的一条交互式 PTY Shell 通道
// 读写锁与 Resize 锁严格分离，防止网络 WindowChange RPC 阻塞键盘输入写入。
type SSHStream struct {
	lease        *sshcore.Lease
	session      *ssh.Session
	stdin        io.WriteCloser
	stdout       io.Reader
	outputWriter *io.PipeWriter
	x11Mu        sync.Mutex
	x11Cleanup   func()
	writeMu      sync.Mutex
	resizeMu     sync.Mutex
	closed       atomic.Bool
	waitDone     chan struct{}
	waitErr      error
}

// OpenSSHStream 在指定 SSH 连接租约上申请 PTY 并启动交互式 Shell
func OpenSSHStream(ctx context.Context, lease *sshcore.Lease, cols, rows int, startupCmd string) (*SSHStream, error) {
	return OpenSSHStreamWithOptions(ctx, lease, SSHStreamOptions{
		Cols:       cols,
		Rows:       rows,
		TermType:   "xterm-256color",
		StartupCmd: startupCmd,
	})
}

// OpenSSHStreamWithOptions 支持自定义 TERM、ForwardAgent 与环境变量打开远端 PTY Shell
func OpenSSHStreamWithOptions(ctx context.Context, lease *sshcore.Lease, opts SSHStreamOptions) (*SSHStream, error) {
	if lease == nil || lease.IsClosed() {
		return nil, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	cols, rows := opts.Cols, opts.Rows
	if cols <= 0 {
		cols = 100
	}
	if rows <= 0 {
		rows = 30
	}
	termType := strings.TrimSpace(opts.TermType)
	if termType == "" {
		termType = "xterm-256color"
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	releasePrimary := lease.ClaimPrimarySession()
	defer releasePrimary()
	sess, err := lease.NewSession(ctx)
	if err != nil {
		return nil, i18n.NewError("t_err_term_ssh_channel_failed", "Failed to create SSH shell channel", nil, err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		return nil, i18n.NewError("t_err_term_ssh_stdin_failed", "Failed to acquire SSH stdin pipe", nil, err)
	}
	pr, pw := io.Pipe()
	sess.Stdout = pw
	sess.Stderr = pw
	st := &SSHStream{
		lease: lease, session: sess, stdin: stdin, stdout: pr,
		outputWriter: pw, waitDone: make(chan struct{}),
	}
	ready := make(chan error, 1)
	go func() {
		setup := func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if opts.ForwardAgent {
				if err := lease.EnsureAgentForwarding(); err == nil {
					_ = agent.RequestAgentForwarding(sess)
				}
			}
			if opts.EnableX11 && lease.Client != nil {
				if cleanup, xerr := sshcore.SetupSSHX11Forwarding(lease.Client, sess, 0); xerr == nil && cleanup != nil {
					st.x11Mu.Lock()
					if st.closed.Load() {
						st.x11Mu.Unlock()
						cleanup()
					} else {
						st.x11Cleanup = cleanup
						st.x11Mu.Unlock()
					}
				}
			}
			for _, kv := range parseSSHEnvVars(opts.EnvVars) {
				if err := ctx.Err(); err != nil {
					return err
				}
				_ = sess.Setenv(kv[0], kv[1])
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}
			if err := sess.RequestPty(termType, rows, cols, modes); err != nil {
				return i18n.NewError("t_err_term_ssh_pty_failed", "Failed to request remote PTY", nil, err)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := sess.Shell(); err != nil {
				return i18n.NewError("t_err_term_ssh_shell_start_failed", "Failed to start remote interactive shell", nil, err)
			}
			go func() {
				werr := sess.Wait()
				st.waitErr = werr
				close(st.waitDone)
				if werr == nil || isNormalSSHExit(werr) {
					_ = pw.Close()
				} else {
					_ = pw.CloseWithError(fmt.Errorf("%w: %v", ErrUnexpectedDisconnect, werr))
				}
			}()
			if err := ctx.Err(); err != nil {
				return err
			}
			if cmd := strings.TrimSpace(opts.StartupCmd); cmd != "" {
				_, err := st.Write([]byte(cmd + "\n"))
				return err
			}
			return nil
		}
		ready <- setup()
	}()
	select {
	case <-ctx.Done():
		_ = st.Close()
		return nil, ctx.Err()
	case err := <-ready:
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			_ = st.Close()
			return nil, err
		}
	}

	return st, nil
}

func parseSSHEnvVars(raw string) [][2]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out [][2]string
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ';'
	}) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		out = append(out, [2]string{k, strings.TrimSpace(v)})
	}
	return out
}

func (s *SSHStream) Read(p []byte) (int, error) {
	return s.stdout.Read(p)
}

func (s *SSHStream) Write(p []byte) (int, error) {
	if s.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	return s.stdin.Write(p)
}

func (s *SSHStream) Resize(cols, rows int) error {
	if s.closed.Load() || s.session == nil {
		return nil
	}
	s.resizeMu.Lock()
	defer s.resizeMu.Unlock()
	if s.closed.Load() || s.session == nil {
		return nil
	}
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	return s.session.WindowChange(rows, cols)
}

func (s *SSHStream) Wait() error {
	if s.waitDone != nil {
		<-s.waitDone
		return s.waitErr
	}
	if s.session == nil {
		return nil
	}
	return s.session.Wait()
}

func (s *SSHStream) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	if closer, ok := s.stdout.(io.Closer); ok {
		_ = closer.Close()
	}
	if s.outputWriter != nil {
		_ = s.outputWriter.Close()
	}
	go func() {
		s.x11Mu.Lock()
		cleanup := s.x11Cleanup
		s.x11Cleanup = nil
		s.x11Mu.Unlock()
		if cleanup != nil {
			cleanup()
		}
		if s.session != nil {
			_ = s.session.Close()
		} else if s.stdin != nil {
			_ = s.stdin.Close()
		}
	}()
	return nil
}
