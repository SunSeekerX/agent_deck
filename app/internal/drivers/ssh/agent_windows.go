//go:build windows

package sshcore

import (
	"io"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/crypto/ssh/agent"
)

const windowsSSHAgentPipe = `\\.\pipe\openssh-ssh-agent`

// openSystemSSHAgent 在 Windows 上直连内置 OpenSSH Agent 命名管道（零 CGO）
func openSystemSSHAgent() (agent.ExtendedAgent, io.Closer, error) {
	f, err := os.OpenFile(windowsSSHAgentPipe, os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	return agent.NewClient(f), f, nil
}

func configureHiddenProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}

func buildProxyShellCommand(commandLine string) *exec.Cmd {
	cmd := exec.Command("cmd.exe", "/C", commandLine)
	configureHiddenProc(cmd)
	return cmd
}
