package termkit

import (
	"reflect"
	"testing"

	"agent_deck/internal/core/env"
)

func TestWSLStrictLaunchDirectoryGuard(t *testing.T) {
	prof := Profile{Kind: "wsl", Program: "wsl.exe", Distro: "TestDistro"}
	dir := "/home/user/project's $(touch injected); $HOME\nnext"
	guard := "cd -- '/home/user/project'\"'\"'s $(touch injected); $HOME\nnext' || exit $?\n"
	for _, tc := range []struct {
		name    string
		command string
		opts    LaunchOptions
		args    []string
	}{
		{"service", "make serve # comment", LaunchOptions{StrictWorkDir: true, ExitOnComplete: true}, []string{"--", "bash", "-lc", guard + "make serve # comment"}},
		{"archive_command", "echo restored # comment", LaunchOptions{StrictWorkDir: true}, []string{"--", "bash", "-lic", guard + "echo restored # comment\n" + `exec "${SHELL:-/bin/bash}" -i`}},
		{"archive_shell", "", LaunchOptions{StrictWorkDir: true}, []string{"--", "bash", "-lic", guard + "\n" + `exec "${SHELL:-/bin/bash}" -i`}},
		{"ordinary_shell", "", LaunchOptions{}, nil},
		{"ordinary_service", "make serve", LaunchOptions{ExitOnComplete: true}, []string{"--", "bash", "-lc", "make serve"}},
		{"ordinary_interactive", "echo restored", LaunchOptions{}, []string{"--", "bash", "-lic", `echo restored; exec "${SHELL:-/bin/bash}" -i`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := BuildLaunchSpecWithOptions(prof, dir, tc.command, envscan.Environment{}, tc.opts)
			want := append([]string{"wsl.exe", "-d", "TestDistro", "--cd", dir}, tc.args...)
			if !reflect.DeepEqual(spec.Command, want) {
				t.Fatalf("command = %#v, want %#v", spec.Command, want)
			}
			if spec.Dir != "" || spec.DisplayDir != dir || !spec.IsWSL || spec.Distro != "TestDistro" {
				t.Fatalf("unexpected launch metadata: %+v", spec)
			}
		})
	}
}
