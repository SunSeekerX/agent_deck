package compare

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/net/webdav"
)

func TestWebDAVStagingBackupAndRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	dav := &webdav.Handler{FileSystem: webdav.Dir(root), LockSystem: webdav.NewMemLS()}
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() && r.Method == "MOVE" && strings.Contains(r.URL.Path, ".adcmp_stage_") {
			http.Error(w, "rejected test transfer", http.StatusConflict)
			return
		}
		dav.ServeHTTP(w, r)
	}))
	defer server.Close()
	v, err := OpenWebDAVVFS(ctx, ParseEndpoint(server.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(s string) error { return v.Write(ctx, "dir/a b.txt", strings.NewReader(s), 0644, time.Time{}) }
	if err = write("old"); err != nil {
		t.Fatal(err)
	}
	st, err := v.Stat(ctx, "dir")
	if err != nil || !st.IsDir {
		t.Fatal(st, err)
	}
	fail.Store(true)
	if err = write("partial"); err == nil {
		t.Fatal("failed promotion reported success")
	}
	path := filepath.Join(root, "dir", "a b.txt")
	if data, _ := os.ReadFile(path); string(data) != "old" {
		t.Fatal("failed restore")
	}
	fail.Store(false)
	if err = write("latest"); err != nil {
		t.Fatal(err)
	}
	b, err := ReadEndpoint(ctx, ParseEndpoint(server.URL+"/dir/a b.txt"), VFSOpenOptions{})
	if err != nil || string(b) != "latest" {
		t.Fatal(err, string(b))
	}
	if err = v.Remove(ctx, "dir", true); !errors.Is(err, ErrNotEmpty) {
		t.Fatal("recursive directory delete", err)
	}
	if err = v.Remove(ctx, "dir/a b.txt", true); err != nil {
		t.Fatal(err)
	}
	copies, err := filepath.Glob(filepath.Join(root, backupFolder, "*", "dir", "a b.txt"))
	if err != nil || len(copies) != 2 {
		t.Fatal("missing backups", copies, err)
	}
	err = v.Walk(ctx, nil, false, func(e VFSEntry) error {
		if strings.Contains(e.RelPath, backupFolder) {
			t.Fatal(e)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSFTPProtectedMutation(t *testing.T) {
	t.Parallel()
	left, right := net.Pipe()
	srv := sftp.NewRequestServer(left, sftp.InMemHandler())
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = srv.Serve() }()
	cli, err := sftp.NewClientPipe(right, right)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Close(); _ = srv.Close(); <-stopped }()
	ctx := t.Context()
	v := &SFTPVFS{root: "/", cli: cli, label: "sftp://local/"}
	put := func(s string) error { return v.Write(ctx, "folder/file", strings.NewReader(s), 0, time.Time{}) }
	if err := put("original"); err != nil {
		t.Fatal(err)
	}
	if err := v.Write(ctx, "folder/file", io.MultiReader(strings.NewReader("partial"), failedRead{}), 0, time.Time{}); err == nil {
		t.Fatal("expected copy error")
	}
	if data, err := v.ReadAll(ctx, "folder/file", 0); err != nil || string(data) != "original" {
		t.Fatal(err, string(data))
	}
	if err := put("updated"); err != nil {
		t.Fatal(err)
	}
	if err := cli.Symlink("/folder", "/link"); err != nil {
		t.Fatal(err)
	}
	if err := v.Remove(ctx, "link", true); err == nil {
		t.Fatal("symlink accepted")
	}
	if data, err := v.ReadAll(ctx, "folder/file", 0); err != nil || string(data) != "updated" {
		t.Fatal(err, string(data))
	}
	if err := v.Remove(ctx, "folder/file", true); err != nil {
		t.Fatal(err)
	}
	dirs, err := cli.ReadDir("/" + backupFolder)
	if err != nil || len(dirs) != 2 {
		t.Fatal("backup count", len(dirs), err)
	}
}

type failedRead struct{}

func (failedRead) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestFTPTraversalAndTransfer(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	go func() {
		defer close(stop)
		c, err := listener.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(8 * time.Second))
		fmt.Fprint(c, "220 welcome\r\n")
		var data *net.TCPListener
		scanner := bufio.NewScanner(c)
		for scanner.Scan() {
			cmd, _, _ := strings.Cut(scanner.Text(), " ")
			switch cmd {
			case "USER":
				fmt.Fprint(c, "230 OK\r\n")
			case "TYPE":
				fmt.Fprint(c, "200 OK\r\n")
			case "PASV":
				d, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
				if err != nil {
					return
				}
				data = d
				_ = d.SetDeadline(time.Now().Add(5 * time.Second))
				p := d.Addr().(*net.TCPAddr).Port
				fmt.Fprintf(c, "227 (127,0,0,1,%d,%d)\r\n", p/256, p%256)
			case "RETR", "MLSD", "STOR":
				if data == nil {
					return
				}
				conn, err := data.Accept()
				data.Close()
				if err != nil {
					return
				}
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				fmt.Fprint(c, "150 data\r\n")
				if cmd == "MLSD" {
					fmt.Fprint(conn, "type=file;size=3; file\r\n")
				} else if cmd == "RETR" {
					fmt.Fprint(conn, "abc")
				} else {
					_, _ = io.Copy(io.Discard, conn)
				}
				conn.Close()
				if cmd == "STOR" {
					fmt.Fprint(c, "552 insufficient space\r\n")
				} else {
					fmt.Fprint(c, "226 transferred\r\n")
				}
			case "QUIT":
				return
			default:
				fmt.Fprint(c, "550 denied\r\n")
			}
		}
	}()
	defer func() { listener.Close(); <-stop }()
	v, err := OpenFTPVFS(ctx, ParseEndpoint("ftp://"+listener.Addr().String()+"/"))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	result, err := CreateFolderSnapshot(ctx, v, "", SnapshotOptions{ComputeCRC32: true, ComputeSHA256: true})
	if err != nil || len(result.Entries) != 1 || !result.Entries[0].HasCRC || result.Entries[0].SHA256 == "" {
		t.Fatal(result, err)
	}
	if err = v.putTemp(ctx, "tmp", strings.NewReader("data"), 0, time.Time{}); err == nil {
		t.Fatal("552 accepted")
	}
}

func TestRemoteMemberNamesAndArchiveReadOnly(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	for _, base := range []string{"ftp://user:secret@host/a", "sftp://host/a", "https://host/a"} {
		joined := JoinEndpoint(base, "dir/one ?#%25.txt")
		if p := ParseEndpoint(joined); p.Path != "/a/dir/one ?#%25.txt" || strings.Contains(SafeLabel(joined), "secret") {
			t.Fatal("remote path or credentials mishandled")
		}
	}
	if s := SFTPPath("host", "/dir/a#b.txt"); ParseEndpoint(s.Raw).Path != s.Path {
		t.Fatalf("path: %q", s.Raw)
	}
	if s := SFTPPath("host", ""); s.Raw != "" {
		t.Fatal("empty path resolved to remote root")
	}
	p := filepath.Join(d, "input.zip")
	if err := createTestZip(p, map[string]string{"file.txt": "test"}); err != nil {
		t.Fatal(err)
	}
	dav := &webdav.Handler{FileSystem: webdav.Dir(d), LockSystem: webdav.NewMemLS()}
	server := httptest.NewServer(dav)
	defer server.Close()
	spec := ParseEndpoint(server.URL + "/input.zip::/file.txt")
	if b, err := ReadEndpoint(t.Context(), spec, VFSOpenOptions{}); err != nil || string(b) != "test" {
		t.Fatalf("%q %v", b, err)
	}
	if err := WriteEndpoint(t.Context(), spec, VFSOpenOptions{}, strings.NewReader("wrong")); err == nil {
		t.Fatal("write into temporary archive allowed")
	}
	if _, err := os.Stat(filepath.Join(d, "file.txt")); !os.IsNotExist(err) {
		t.Fatal("member escaped its archive")
	}
}

func TestRejectIncompleteRemoteListings(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"<html/>", "<multistatus/>", "<multistatus><response><href>/</href><status>HTTP/1.1 403 Forbidden</status></response></multistatus>"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(207); io.WriteString(w, bad) }))
		v, err := OpenWebDAVVFS(t.Context(), ParseEndpoint(server.URL+"/"))
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		_, err = CompareFolders(t.Context(), v, NewMemoryVFS("target"), DefaultFolderCriteria(), FilterConfig{})
		server.Close()
		if err == nil {
			t.Fatalf("WebDAV failure mistaken for an empty source %s", bad)
		}
	}
	for _, bad := range []string{"type=file;size=bad; file", "size=0; file", "type=OS.unix=slink;size=3; link", "type=file; file"} {
		if _, ok := parseFTPMLSDLine(bad, ""); ok {
			t.Fatal("accepted malformed FTP entry", bad)
		}
	}
	if e, ok := parseFTPUnixListLine("-rw-r--r-- 1 owner group 3 Dec 1 00:00 a  b", "dir"); !ok || e.RelPath != "dir/a  b" {
		t.Fatal("wrong FTP path", e)
	}
}
