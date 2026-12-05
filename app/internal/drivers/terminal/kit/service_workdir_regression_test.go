package termkit

import (
	"os"
	"testing"
	"testing/fstest"
)

func TestServiceWorkDirTargetDistroStat(t *testing.T) {
	for _, tc := range []struct {
		name string
		dir  string
		want string
	}{
		{"mounted_drive", "/mnt/d/project", `\\wsl.localhost\TargetDistro\mnt\d\project`},
		{"drive_root", "/mnt/d", `\\wsl.localhost\TargetDistro\mnt\d`},
		{"linux_home", "/home/User/Project", `\\wsl.localhost\TargetDistro\home\User\Project`},
		{"custom_mount", "/srv/project", `\\wsl.localhost\TargetDistro\srv\project`},
		{"root", "/", `\\wsl.localhost\TargetDistro`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, outcome := range []struct {
				name    string
				mode    os.FileMode
				err     error
				wantErr bool
			}{
				{"directory", os.ModeDir, nil, false},
				{"file", 0, nil, true},
				{"missing_in_distro", 0, os.ErrNotExist, true},
				{"access_denied", 0, os.ErrPermission, true},
			} {
				t.Run(outcome.name, func(t *testing.T) {
					calls := 0
					err := validateServiceWorkDir(tc.dir, true, "TargetDistro", func(path string) (os.FileInfo, error) {
						calls++
						if path != tc.want {
							t.Fatalf("stat path = %q, want %q", path, tc.want)
						}
						if outcome.err != nil {
							return nil, outcome.err
						}
						return (fstest.MapFS{"entry": &fstest.MapFile{Mode: outcome.mode}}).Stat("entry")
					})
					if (err != nil) != outcome.wantErr || calls != 1 {
						t.Fatalf("err = %v, wantErr = %v, stat calls = %d", err, outcome.wantErr, calls)
					}
				})
			}
		})
	}
}

func TestServiceWorkDirRejectsInvalidWSLBeforeStat(t *testing.T) {
	for _, tc := range []struct{ dir, distro string }{
		{"/mnt/d/project", ""},
		{"/mnt/d/project", "  "},
		{"/home/user", ""},
		{"", "TargetDistro"},
		{"~", "TargetDistro"},
		{"relative/path", "TargetDistro"},
		{`D:\project`, "TargetDistro"},
	} {
		t.Run(tc.dir+"_"+tc.distro, func(t *testing.T) {
			err := validateServiceWorkDir(tc.dir, true, tc.distro, func(string) (os.FileInfo, error) {
				t.Fatal("invalid WSL directory must not reach stat")
				return nil, os.ErrNotExist
			})
			if err == nil {
				t.Fatal("expected validation failure")
			}
		})
	}
}
