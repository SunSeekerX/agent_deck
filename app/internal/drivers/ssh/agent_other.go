//go:build !windows

package sshcore

import (
	"io"
	"net"
	"os"
	"os/exec"
	"strings"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/crypto/ssh/agent"
)

func openSystemSSHAgent() (agent.ExtendedAgent, io.Closer, error) {
	sock := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK"))
	if sock == "" {
		return nil, nil, i18n.NewError("t_err_ssh_auth_sock_unset", "SSH_AUTH_SOCK is not set", nil, nil)
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return nil, nil, err
	}
	return agent.NewClient(conn), conn, nil
}

func configureHiddenProc(_ *exec.Cmd) {}

func buildProxyShellCommand(commandLine string) *exec.Cmd {
	return exec.Command("sh", "-c", commandLine)
}
