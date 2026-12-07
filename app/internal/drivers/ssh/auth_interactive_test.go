package sshcore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/crypto/ssh"
)

func startInteractiveAuthTestServer(t *testing.T, cfg *ssh.ServerConfig) (string, int) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("create host signer: %v", err)
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go handleTestSSHConn(c, cfg)
		}
	}()
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	return host, port
}

func TestPoolInteractivePasswordPromptForImportedHostAndRetry(t *testing.T) {
	t.Parallel()
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "alice" && string(pass) == "s3cr3t!" {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("invalid password")
		},
	}
	host, port := startInteractiveAuthTestServer(t, cfg)

	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// 模拟从 MobaXterm 导入的无密码主机
	imported, err := store.SaveHost(HostProfile{
		Name:     "moba-prod",
		Host:     host,
		Port:     port,
		User:     "root",
		AuthType: AuthPassword,
	})
	if err != nil {
		t.Fatalf("SaveHost: %v", err)
	}

	pool := NewPool(store)
	t.Cleanup(pool.CloseAll)

	var (
		mu          sync.Mutex
		reqs        []CredentialPromptRequest
		savedCalls  int
		savedSecret string
		savedUser   string
	)
	pool.SetCredentialPromptHandler(func(ctx context.Context, req CredentialPromptRequest) (CredentialPromptResponse, error) {
		mu.Lock()
		reqs = append(reqs, req)
		n := len(reqs)
		mu.Unlock()
		if n == 1 {
			// 第 1 次故意输错密码并勾选保存：保存回调绝不能在失败时触发
			return CredentialPromptResponse{Secret: "wrong-pass", Username: "root", Save: true}, nil
		}
		// 第 2 次修正用户名与正确密码
		return CredentialPromptResponse{Secret: "s3cr3t!", Username: "alice", Save: true}, nil
	})
	pool.SetCredentialSaveHandler(func(profile HostProfile, kind CredentialPromptKind, secret, username string) {
		mu.Lock()
		savedCalls++
		savedSecret = secret
		savedUser = username
		mu.Unlock()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, imported)
	if err != nil {
		t.Fatalf("Acquire expected success after retry, got %v", err)
	}
	defer pool.Release(lease.HostID, true)

	if lease.Profile.User != "alice" {
		t.Fatalf("expected lease user updated to alice, got %q", lease.Profile.User)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 credential prompts, got %d", len(reqs))
	}
	if reqs[0].Kind != CredentialPromptPassword || reqs[0].Attempt != 1 || reqs[0].Reason != "" || !reqs[0].CanSave {
		t.Fatalf("unexpected 1st prompt request: %+v", reqs[0])
	}
	if reqs[1].Attempt != 2 || reqs[1].Reason == "" {
		t.Fatalf("expected 2nd prompt with Attempt=2 and non-empty Reason, got %+v", reqs[1])
	}
	if savedCalls != 1 || savedSecret != "s3cr3t!" || savedUser != "alice" {
		t.Fatalf("expected save handler called once after success, got calls=%d secret=%q user=%q", savedCalls, savedSecret, savedUser)
	}
}

func TestPoolInteractiveKeyboardInteractiveRoutesPasswordToCredentialPrompt(t *testing.T) {
	t.Parallel()
	cfg := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(c ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			ans, err := client(c.User(), "", []string{"Password: "}, []bool{false})
			if err != nil || len(ans) != 1 || ans[0] != "kbd-pass-42" {
				return nil, errors.New("bad kbd password")
			}
			return &ssh.Permissions{}, nil
		},
	}
	host, port := startInteractiveAuthTestServer(t, cfg)

	pool := NewPool(nil)
	t.Cleanup(pool.CloseAll)

	challengeCalled := 0
	pool.SetChallengeHandler(func(ctx context.Context, req AuthChallengeRequest) ([]string, error) {
		challengeCalled++
		return []string{"should-not-be-used"}, nil
	})
	credCalled := 0
	pool.SetCredentialPromptHandler(func(ctx context.Context, req CredentialPromptRequest) (CredentialPromptResponse, error) {
		credCalled++
		return CredentialPromptResponse{Secret: "kbd-pass-42", Username: "deploy"}, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, HostProfile{
		Name:         "pam-kbd-host",
		Host:         host,
		Port:         port,
		User:         "deploy",
		AuthType:     AuthPassword,
		KeepAliveSec: -1,
	})
	if err != nil {
		t.Fatalf("Acquire over keyboard-interactive failed: %v", err)
	}
	defer pool.Release(lease.HostID, true)
	if credCalled != 1 || challengeCalled != 0 {
		t.Fatalf("expected plain PAM password routed to credPromptFn (cred=%d challenge=%d)", credCalled, challengeCalled)
	}
}

func TestPoolInteractivePassphrasePromptForEncryptedKey(t *testing.T) {
	t.Parallel()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate client key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh public key: %v", err)
	}
	pemBlock, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("key-unlock-99"))
	if err != nil {
		t.Fatalf("marshal encrypted key: %v", err)
	}
	encKeyPEM := string(pem.EncodeToMemory(pemBlock))

	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(key.Marshal(), sshPub.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("unknown key")
		},
	}
	host, port := startInteractiveAuthTestServer(t, cfg)

	pool := NewPool(nil)
	t.Cleanup(pool.CloseAll)

	var (
		reqs      []CredentialPromptRequest
		savedKind CredentialPromptKind
		savedSec  string
	)
	pool.SetCredentialPromptHandler(func(ctx context.Context, req CredentialPromptRequest) (CredentialPromptResponse, error) {
		reqs = append(reqs, req)
		if len(reqs) == 1 {
			return CredentialPromptResponse{Secret: "bad-passphrase", Save: true}, nil
		}
		return CredentialPromptResponse{Secret: "key-unlock-99", Save: true}, nil
	})
	pool.SetCredentialSaveHandler(func(profile HostProfile, kind CredentialPromptKind, secret, username string) {
		savedKind = kind
		savedSec = secret
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, HostProfile{
		ID:           "enc-key-host",
		Name:         "enc-key-host",
		Host:         host,
		Port:         port,
		User:         "ops",
		AuthType:     AuthKey,
		KeyContent:   encKeyPEM,
		KeepAliveSec: -1,
	})
	if err != nil {
		t.Fatalf("Acquire with encrypted key passphrase prompt failed: %v", err)
	}
	defer pool.Release(lease.HostID, true)

	if len(reqs) != 2 || reqs[0].Kind != CredentialPromptPassphrase || reqs[1].Kind != CredentialPromptPassphrase || reqs[1].Reason == "" {
		t.Fatalf("unexpected passphrase prompt sequence: %+v", reqs)
	}
	if savedKind != CredentialPromptPassphrase || savedSec != "key-unlock-99" {
		t.Fatalf("expected passphrase save callback, got kind=%q secret=%q", savedKind, savedSec)
	}
}

func TestPoolInteractivePasswordAuthUnsupportedStopsCleanly(t *testing.T) {
	t.Parallel()
	// 服务器仅开启公钥认证，关闭密码与 keyboard-interactive
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			return nil, errors.New("key rejected")
		},
	}
	host, port := startInteractiveAuthTestServer(t, cfg)

	pool := NewPool(nil)
	t.Cleanup(pool.CloseAll)

	calls := 0
	pool.SetCredentialPromptHandler(func(ctx context.Context, req CredentialPromptRequest) (CredentialPromptResponse, error) {
		calls++
		return CredentialPromptResponse{Secret: "some-password", Username: req.User}, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := pool.Acquire(ctx, HostProfile{
		Name:         "pubkey-only",
		Host:         host,
		Port:         port,
		User:         "ubuntu",
		AuthType:     AuthPassword,
		KeepAliveSec: -1,
	})
	if err == nil {
		t.Fatalf("expected pubkey-only server to fail password login")
	}
	if calls != 1 {
		t.Fatalf("expected prompt called once before detecting password auth unsupported, got %d", calls)
	}
	var le *i18n.LocalizedError
	if !errors.As(err, &le) || le.Code != "t_err_ssh_password_auth_unsupported" {
		t.Fatalf("expected t_err_ssh_password_auth_unsupported error, got %v", err)
	}
}

func TestPoolInteractiveAuthCanceledAndDisabledContext(t *testing.T) {
	t.Parallel()
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			return nil, errors.New("wrong")
		},
	}
	host, port := startInteractiveAuthTestServer(t, cfg)

	pool := NewPool(nil)
	t.Cleanup(pool.CloseAll)

	calls := 0
	pool.SetCredentialPromptHandler(func(ctx context.Context, req CredentialPromptRequest) (CredentialPromptResponse, error) {
		calls++
		return CredentialPromptResponse{}, NewAuthCanceledError()
	})

	// 1. 显式禁用交互弹窗的后台上下文绝不触发弹窗
	bgCtx, bgCancel := context.WithTimeout(WithInteractiveAuth(context.Background(), false), 8*time.Second)
	defer bgCancel()
	if _, err := pool.Acquire(bgCtx, HostProfile{
		Name:         "bg-host",
		Host:         host,
		Port:         port,
		User:         "root",
		AuthType:     AuthPassword,
		Password:     "wrong",
		KeepAliveSec: -1,
	}); err == nil {
		t.Fatalf("expected background acquire with wrong password to fail")
	}
	if calls != 0 {
		t.Fatalf("expected zero prompts when InteractiveAuth disabled, got %d", calls)
	}

	// 2. 用户取消弹窗应返回 IsAuthCanceledError == true
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err := pool.Acquire(ctx, HostProfile{
		Name:         "cancel-host",
		Host:         host,
		Port:         port,
		User:         "root",
		AuthType:     AuthPassword,
		KeepAliveSec: -1,
	})
	if !IsAuthCanceledError(err) {
		t.Fatalf("expected IsAuthCanceledError(err) == true, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 prompt before cancel, got %d", calls)
	}
}

func TestPoolHandshakeHonorsConfiguredTimeout(t *testing.T) {
	t.Parallel()
	// 模拟已建立 TCP 但永不发送 SSH 握手 banner 的僵死服务端
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var (
		mu    sync.Mutex
		conns []net.Conn
	)
	t.Cleanup(func() {
		mu.Lock()
		for _, c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
	})
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	pool := NewPool(nil)
	t.Cleanup(pool.CloseAll)

	// 外层不设超时（与 UI ConnectSSHHost 保持一致），仅依赖单主机配置的 5 秒握手超时
	start := time.Now()
	_, err = pool.Acquire(context.Background(), HostProfile{
		Name:              "silent-banner-host",
		Host:              host,
		Port:              port,
		User:              "root",
		AuthType:          AuthPassword,
		Password:          "pw",
		ConnectTimeoutSec: 5,
		KeepAliveSec:      -1,
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected handshake timeout error when server sends no SSH banner")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected wrapped DeadlineExceeded, got %v", err)
	}
	if elapsed > 6500*time.Millisecond {
		t.Fatalf("handshake timeout took too long: %v (configured 5s)", elapsed)
	}
}

func TestPoolPasswordSaveRequiresAcceptedPassword(t *testing.T) {
	t.Parallel()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh pubkey: %v", err)
	}
	pemBlock, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPEM := string(pem.EncodeToMemory(pemBlock))

	// 服务器拒绝错误密码，但在用户名为 alice 时允许公钥认证通过
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "alice" && string(pass) == "real-password" {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("bad password")
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == "alice" && bytes.Equal(key.Marshal(), sshPub.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("rejected key")
		},
	}
	host, port := startInteractiveAuthTestServer(t, cfg)

	pool := NewPool(nil)
	t.Cleanup(pool.CloseAll)

	savedCalls := 0
	pool.SetCredentialPromptHandler(func(ctx context.Context, req CredentialPromptRequest) (CredentialPromptResponse, error) {
		// 修正用户名为 alice、故意输入错误密码并勾选“记住密码”
		return CredentialPromptResponse{
			Secret:   "wrong-password",
			Username: "alice",
			Save:     true,
		}, nil
	})
	pool.SetCredentialSaveHandler(func(profile HostProfile, kind CredentialPromptKind, secret, username string) {
		savedCalls++
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, HostProfile{
		ID:           "fallback-key-host",
		Name:         "fallback-key-host",
		Host:         host,
		Port:         port,
		User:         "wrong-user",
		AuthType:     AuthPassword,
		KeyContent:   keyPEM,
		KeepAliveSec: -1,
	})
	if err != nil {
		t.Fatalf("expected handshake to succeed via publickey fallback, got %v", err)
	}
	defer pool.Release(lease.HostID, true)
	if savedCalls != 0 {
		t.Fatalf("rejected password must NOT be saved when publickey fallback succeeded, savedCalls=%d", savedCalls)
	}
}

func TestPoolBackgroundAuthNeverInvokesChallengeOrPrompt(t *testing.T) {
	t.Parallel()
	cfg := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(c ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			_, err := client(c.User(), "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			return nil, errors.New("rejected")
		},
	}
	host, port := startInteractiveAuthTestServer(t, cfg)

	pool := NewPool(nil)
	t.Cleanup(pool.CloseAll)

	challengeCalls := 0
	promptCalls := 0
	pool.SetChallengeHandler(func(ctx context.Context, req AuthChallengeRequest) ([]string, error) {
		challengeCalls++
		return []string{"should-never-run"}, nil
	})
	pool.SetCredentialPromptHandler(func(ctx context.Context, req CredentialPromptRequest) (CredentialPromptResponse, error) {
		promptCalls++
		return CredentialPromptResponse{Secret: "should-never-run"}, nil
	})

	bgCtx, cancel := context.WithTimeout(WithInteractiveAuth(context.Background(), false), 8*time.Second)
	defer cancel()
	_, err := pool.Acquire(bgCtx, HostProfile{
		Name:         "bg-kbd-host",
		Host:         host,
		Port:         port,
		User:         "root",
		AuthType:     AuthPassword,
		KeepAliveSec: -1,
	})
	if err == nil {
		t.Fatalf("expected background Acquire without password to fail")
	}
	if challengeCalls != 0 || promptCalls != 0 {
		t.Fatalf("WithInteractiveAuth(false) must never invoke challengeFn or credPromptFn (challenge=%d prompt=%d)", challengeCalls, promptCalls)
	}
}

func TestPoolPasswordSaveTracksServerAcceptanceAcrossMethods(t *testing.T) {
	for _, tc := range []struct {
		name             string
		partialPassword  bool
		keyboardPassword bool
		candidate        string
		wantSaved        int
	}{
		{name: "password_rejected_otp_succeeds", candidate: "rejected-password"},
		{name: "password_accepted_then_otp", partialPassword: true, candidate: "accepted-password", wantSaved: 1},
		{name: "keyboard_password_and_otp", keyboardPassword: true, candidate: "accepted-password", wantSaved: 1},
		{name: "keyboard_replaces_rejected_password", keyboardPassword: true, candidate: "rejected-password"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			challenge := func(c ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
				questions := []string{"Verification code:"}
				echos := []bool{false}
				if tc.keyboardPassword {
					questions = []string{"Password:", "Verification code:"}
					echos = []bool{false, false}
				}
				answers, err := ask(c.User(), "", questions, echos)
				if err != nil {
					return nil, err
				}
				if c.User() != "correct-user" || len(answers) != len(questions) || answers[len(answers)-1] != "123456" {
					return nil, errors.New("challenge rejected")
				}
				if tc.keyboardPassword && answers[0] != "accepted-password" {
					return nil, errors.New("password rejected")
				}
				return &ssh.Permissions{}, nil
			}
			cfg := &ssh.ServerConfig{
				KeyboardInteractiveCallback: challenge,
				PasswordCallback: func(c ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
					if tc.partialPassword && c.User() == "correct-user" && string(password) == "accepted-password" {
						return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{KeyboardInteractiveCallback: challenge}}
					}
					return nil, errors.New("password rejected")
				},
			}
			host, port := startInteractiveAuthTestServer(t, cfg)
			pool := NewPool(nil)
			t.Cleanup(pool.CloseAll)
			pool.SetCredentialPromptHandler(func(context.Context, CredentialPromptRequest) (CredentialPromptResponse, error) {
				return CredentialPromptResponse{Username: "correct-user", Secret: tc.candidate, Save: true}, nil
			})
			pool.SetChallengeHandler(func(_ context.Context, req AuthChallengeRequest) ([]string, error) {
				answers := make([]string, len(req.Questions))
				for i, question := range req.Questions {
					answers[i] = "123456"
					if IsPasswordChallengePrompt(question) {
						answers[i] = "accepted-password"
					}
				}
				return answers, nil
			})
			saved := 0
			pool.SetCredentialSaveHandler(func(_ HostProfile, kind CredentialPromptKind, secret, username string) {
				saved++
				if kind != CredentialPromptPassword || secret != "accepted-password" || username != "correct-user" {
					t.Error("save callback received an unaccepted credential")
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			lease, err := pool.Acquire(ctx, HostProfile{ID: tc.name, Host: host, Port: port, User: "wrong-user", AuthType: AuthPassword, KeepAliveSec: -1})
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Release(lease.HostID, true)
			if saved != tc.wantSaved {
				t.Fatalf("save calls = %d, want %d", saved, tc.wantSaved)
			}
		})
	}
}
