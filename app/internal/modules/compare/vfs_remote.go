package compare

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	sftpdrv "agent_deck/internal/drivers/sftp"
	sshcore "agent_deck/internal/drivers/ssh"
	"github.com/pkg/sftp"
)

// SFTPEndpointResolver resolves an AgentDeck SSH HostID (or sftp:// spec) into a connected *sftp.Client and root path.
type SFTPEndpointResolver interface {
	ResolveSFTP(ctx context.Context, spec EndpointSpec) (cli *sftp.Client, rootPath string, closeFn func(), err error)
}

// PoolSFTPResolver adapts L2 drivers/ssh + drivers/sftp into SFTPEndpointResolver without duplicating SFTP logic.
type PoolSFTPResolver struct {
	Store   *sshcore.Store
	Pool    *sshcore.Pool
	Manager *sftpdrv.Manager
}

// ResolveSFTP connects via shared SSH pool and SFTP pipelined client manager.
func (r *PoolSFTPResolver) ResolveSFTP(ctx context.Context, spec EndpointSpec) (*sftp.Client, string, func(), error) {
	if r == nil || r.Store == nil || r.Pool == nil || r.Manager == nil {
		return nil, "", nil, errors.New("SFTP runtime pool not available")
	}
	hostID := strings.TrimSpace(spec.HostID)
	if hostID == "" {
		return nil, "", nil, errors.New("missing SSH host ID")
	}
	prof, found, err := r.Store.GetHost(hostID)
	if err != nil {
		return nil, "", nil, err
	}
	if !found {
		return nil, "", nil, fmt.Errorf("SSH host %q not found", hostID)
	}
	lease, err := r.Pool.Acquire(ctx, prof)
	if err != nil {
		return nil, "", nil, err
	}
	release := sync.OnceFunc(func() { r.Pool.Release(lease.HostID, false) })
	cli, home, err := r.Manager.Client(ctx, lease)
	if err != nil {
		release()
		return nil, "", nil, err
	}
	root := sftpdrv.ResolvePath(spec.Path, home)
	return cli, root, release, nil
}

// SFTPVFS implements VFS over an active L2 *sftp.Client.
type SFTPVFS struct {
	label   string
	root    string
	cli     *sftp.Client
	closeFn func()
}

// OpenSFTPVFS connects an SFTP endpoint via resolver.
func OpenSFTPVFS(ctx context.Context, spec EndpointSpec, resolver SFTPEndpointResolver) (*SFTPVFS, error) {
	cli, root, closeFn, err := resolver.ResolveSFTP(ctx, spec)
	if err != nil {
		return nil, err
	}
	label := SafeLabel(spec.Raw)
	if label == "" {
		label = "sftp://" + spec.HostID + root
	}
	return &SFTPVFS{label: label, root: root, cli: cli, closeFn: closeFn}, nil
}

func (v *SFTPVFS) Kind() EndpointKind { return EndpointSFTP }
func (v *SFTPVFS) RootLabel() string  { return v.label }
func (v *SFTPVFS) ReadOnly() bool     { return false }
func (v *SFTPVFS) Close() error {
	if v.closeFn != nil {
		v.closeFn()
	}
	return nil
}

func (v *SFTPVFS) remotePath(relPath string) string {
	rel := normalizeRel(relPath)
	if rel == "" {
		return v.root
	}
	return path.Join(v.root, rel)
}

func (v *SFTPVFS) Walk(ctx context.Context, filter *CompiledFilter, _ bool, fn func(VFSEntry) error) error {
	var walkDir func(absDir, relDir string) error
	walkDir = func(absDir, relDir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		infos, err := v.cli.ReadDirContext(ctx, absDir)
		if err != nil {
			return err
		}
		for _, info := range infos {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := info.Name()
			if reservedEntry(name) {
				continue
			}
			if err := checkRelative(name); err != nil || strings.Contains(name, "/") {
				return errors.New("invalid SFTP entry")
			}
			rel := name
			if relDir != "" {
				rel = relDir + "/" + name
			}
			hidden := strings.HasPrefix(name, ".")
			e := VFSEntry{
				RelPath:   rel,
				Name:      name,
				IsDir:     info.IsDir(),
				IsSymlink: (info.Mode() & os.ModeSymlink) != 0,
				Size:      info.Size(),
				ModTime:   info.ModTime(),
				Mode:      info.Mode(),
				Hidden:    hidden,
			}
			if e.IsDir {
				if filter != nil && !filter.MatchDir(rel, hidden, false) {
					continue
				}
				if err := fn(e); err != nil {
					return err
				}
				if err := walkDir(path.Join(absDir, name), rel); err != nil {
					return err
				}
			} else {
				if filter != nil && !filter.MatchFile(rel, e.Size, e.ModTime, hidden, false) {
					continue
				}
				if err := fn(e); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walkDir(v.root, "")
}

func (v *SFTPVFS) Stat(ctx context.Context, rel string) (VFSEntry, error) {
	if err := v.check(ctx, rel); err != nil {
		return VFSEntry{}, err
	}
	info, err := v.cli.Lstat(v.remotePath(rel))
	if err != nil {
		return VFSEntry{}, err
	}
	return VFSEntry{RelPath: rel, Name: path.Base(rel), IsDir: info.IsDir(), IsSymlink: info.Mode()&os.ModeSymlink != 0, Size: info.Size(), ModTime: info.ModTime(), Mode: info.Mode(), Hidden: strings.HasPrefix(info.Name(), ".")}, nil
}
func (v *SFTPVFS) Open(ctx context.Context, rel string) (io.ReadCloser, error) {
	if err := v.check(ctx, rel); err != nil {
		return nil, err
	}
	return v.cli.Open(v.remotePath(rel))
}
func (v *SFTPVFS) ReadAll(ctx context.Context, rel string, maxBytes int64) ([]byte, error) {
	f, err := v.Open(ctx, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readComplete(ctx, f, maxBytes)
}
func (v *SFTPVFS) Write(ctx context.Context, rel string, r io.Reader, perm fs.FileMode, mt time.Time) error {
	return writeRemote(ctx, v, rel, r, perm, mt)
}
func (v *SFTPVFS) putTemp(ctx context.Context, rel string, r io.Reader, perm fs.FileMode, mt time.Time) error {
	target := v.remotePath(rel)
	f, err := v.cli.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	if _, err = io.Copy(f, r); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if perm != 0 {
		if err = v.cli.Chmod(target, perm.Perm()); err != nil {
			return err
		}
	}
	if !mt.IsZero() {
		if err = v.cli.Chtimes(target, mt, mt); err != nil {
			return err
		}
	}
	return ctx.Err()
}
func (v *SFTPVFS) MkdirAll(ctx context.Context, rel string) error {
	if err := v.check(ctx, rel); err != nil {
		return err
	}
	return v.mkdirRaw(ctx, rel)
}
func (v *SFTPVFS) mkdirRaw(ctx context.Context, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := v.rejectLinks(rel); err != nil {
		return err
	}
	return v.cli.MkdirAll(v.remotePath(rel))
}
func (v *SFTPVFS) Remove(ctx context.Context, rel string, _ bool) error {
	return removeRemote(ctx, v, rel)
}
func (v *SFTPVFS) discardTemp(_ context.Context, rel string) error {
	return v.cli.Remove(v.remotePath(rel))
}
func (v *SFTPVFS) Rename(ctx context.Context, from, to string) error {
	return renameRemote(ctx, v, from, to)
}
func (v *SFTPVFS) moveRaw(ctx context.Context, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := v.rejectLinks(from); err != nil {
		return err
	}
	if err := v.rejectLinks(to); err != nil {
		return err
	}
	return v.cli.Rename(v.remotePath(from), v.remotePath(to))
}
func (v *SFTPVFS) Chtimes(ctx context.Context, rel string, mt time.Time) error {
	if err := v.check(ctx, rel); err != nil {
		return err
	}
	return v.cli.Chtimes(v.remotePath(rel), mt, mt)
}

// --- Pure-Go WebDAV VFS (RFC 4918 PROPFIND / GET / PUT / MKCOL / DELETE / MOVE) ---

type WebDAVVFS struct {
	baseURL  string
	username string
	password string
	client   *http.Client
}

// OpenWebDAVVFS builds a pure-Go WebDAV VFS for http/https/webdav/webdavs URLs.
func OpenWebDAVVFS(_ context.Context, spec EndpointSpec) (*WebDAVVFS, error) {
	scheme := "http"
	if spec.TLS {
		scheme = "https"
	}
	host := spec.Host
	if spec.Port > 0 {
		host = net.JoinHostPort(host, strconv.Itoa(spec.Port))
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	p := spec.Path
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	base := (&url.URL{Scheme: scheme, Host: host, Path: strings.TrimRight(p, "/")}).String()
	return &WebDAVVFS{
		baseURL:  base,
		username: spec.Username,
		password: spec.Password,
		client:   &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func (w *WebDAVVFS) Kind() EndpointKind { return EndpointWebDAV }
func (w *WebDAVVFS) RootLabel() string  { return w.baseURL }
func (w *WebDAVVFS) ReadOnly() bool     { return false }
func (w *WebDAVVFS) Close() error       { return nil }

func (w *WebDAVVFS) targetURL(relPath string) string {
	rel := normalizeRel(relPath)
	if rel == "" {
		return w.baseURL + "/"
	}
	segs := strings.Split(rel, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return w.baseURL + "/" + strings.Join(segs, "/")
}

func (w *WebDAVVFS) doReq(ctx context.Context, method, rawURL string, body io.Reader, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	if w.username != "" {
		req.SetBasicAuth(w.username, w.password)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return w.client.Do(req)
}

func (w *WebDAVVFS) listDir(ctx context.Context, relDir string) ([]VFSEntry, error) {
	reqURL := w.targetURL(relDir)
	if !strings.HasSuffix(reqURL, "/") {
		reqURL += "/"
	}
	propBody := `<?xml version="1.0" encoding="utf-8"?><D:propfind xmlns:D="DAV:"><D:prop><D:resourcetype/><D:getcontentlength/><D:getlastmodified/></D:prop></D:propfind>`
	resp, err := w.doReq(ctx, "PROPFIND", reqURL, strings.NewReader(propBody), map[string]string{
		"Depth":        "1",
		"Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, os.ErrNotExist
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("WebDAV PROPFIND HTTP %d", resp.StatusCode)
	}
	raw, err := readComplete(ctx, resp.Body, 64<<20)
	if err != nil {
		return nil, err
	}
	type davProp struct {
		IsCollection *struct{} `xml:"resourcetype>collection"`
		Length       string    `xml:"getcontentlength"`
		Modified     string    `xml:"getlastmodified"`
	}
	type davResp struct {
		Status string `xml:"status"`
		Href   string `xml:"href"`
		Stat   []struct {
			Prop   davProp `xml:"prop"`
			Status string  `xml:"status"`
		} `xml:"propstat"`
	}
	type davMulti struct {
		XMLName   xml.Name  `xml:"multistatus"`
		Responses []davResp `xml:"response"`
	}
	var ms davMulti
	if err := xml.Unmarshal(raw, &ms); err != nil {
		return nil, err
	}
	reqU, _ := url.Parse(reqURL)
	basePath := ""
	if reqU != nil {
		basePath = strings.TrimRight(reqU.Path, "/")
	}
	var out []VFSEntry
	self := false
	successStatus := func(value string) bool {
		tokens := strings.Fields(value)
		return len(tokens) >= 2 && len(tokens[1]) == 3 && tokens[1][0] == '2'
	}
	for _, r := range ms.Responses {
		if r.Status != "" && !successStatus(r.Status) {
			return nil, errors.New("WebDAV partial listing")
		}

		u, err := url.Parse(strings.TrimSpace(r.Href))
		if err != nil || u.Path == "" {
			return nil, errors.New("invalid WebDAV response path")
		}
		p := strings.TrimRight(u.Path, "/")
		if p == basePath {
			for _, ps := range r.Stat {
				if successStatus(ps.Status) && ps.Prop.IsCollection != nil {
					self = true
				}
			}
			if !self {
				return nil, errors.New("inaccessible WebDAV directory")
			}
			continue
		}
		if path.Dir(p) != firstNonEmptyStr(basePath, "/") {
			return nil, errors.New("unexpected WebDAV child path")
		}
		name := path.Base(p)
		if reservedEntry(name) {
			continue
		}
		if err := checkRelative(name); err != nil {
			return nil, err
		}
		if name == "" || name == "." || name == "/" {
			continue
		}
		rel := name
		if relDir != "" {
			rel = relDir + "/" + name
		}
		var isDir bool
		var sz int64
		var mod time.Time
		if len(r.Stat) == 0 {
			return nil, fmt.Errorf("missing WebDAV metadata for %s", rel)
		}
		if len(r.Stat) > 0 {
			var pr davProp
			success := false
			for _, ps := range r.Stat {
				if !successStatus(ps.Status) {
					continue
				}
				if ps.Prop.IsCollection != nil {
					pr.IsCollection = ps.Prop.IsCollection
				}
				if ps.Prop.Length != "" {
					pr.Length = ps.Prop.Length
				}
				if ps.Prop.Modified != "" {
					pr.Modified = ps.Prop.Modified
				}
				success = true
			}
			if !success {
				return nil, fmt.Errorf("WebDAV property error: %s", rel)
			}
			isDir = pr.IsCollection != nil || strings.HasSuffix(r.Href, "/")
			if !isDir {
				v, e := strconv.ParseInt(strings.TrimSpace(pr.Length), 10, 64)
				if e != nil || v < 0 {
					return nil, fmt.Errorf("invalid WebDAV size: %s", rel)
				}
				sz = v
			}
			if t, e := http.ParseTime(strings.TrimSpace(pr.Modified)); e == nil {
				mod = t
			}
		}
		out = append(out, VFSEntry{
			RelPath: normalizeRel(rel),
			Name:    name,
			IsDir:   isDir,
			Size:    sz,
			ModTime: mod,
			Hidden:  strings.HasPrefix(name, "."),
		})
	}
	if !self {
		return nil, errors.New("incomplete WebDAV directory listing")
	}
	return out, nil
}

func (w *WebDAVVFS) Walk(ctx context.Context, filter *CompiledFilter, _ bool, fn func(VFSEntry) error) error {
	var walkDir func(relDir string) error
	walkDir = func(relDir string) error {
		entries, err := w.listDir(ctx, relDir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if e.IsDir {
				if filter != nil && !filter.MatchDir(e.RelPath, e.Hidden, false) {
					continue
				}
				if err := fn(e); err != nil {
					return err
				}
				if err := walkDir(e.RelPath); err != nil {
					return err
				}
			} else {
				if filter != nil && !filter.MatchFile(e.RelPath, e.Size, e.ModTime, e.Hidden, false) {
					continue
				}
				if err := fn(e); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walkDir("")
}

func (w *WebDAVVFS) Stat(ctx context.Context, relPath string) (VFSEntry, error) {
	if err := checkRelative(relPath); err != nil {
		return VFSEntry{}, err
	}
	entries, err := w.listDir(ctx, parentPath(relPath))
	if err != nil {
		return VFSEntry{}, err
	}
	for _, e := range entries {
		if e.RelPath == relPath {
			return e, nil
		}
	}
	return VFSEntry{}, os.ErrNotExist
}
func parentPath(rel string) string {
	dir := path.Dir(rel)
	if dir == "." {
		return ""
	}
	return dir
}

func (w *WebDAVVFS) Open(ctx context.Context, relPath string) (io.ReadCloser, error) {
	if err := checkRelative(relPath); err != nil {
		return nil, err
	}
	resp, err := w.doReq(ctx, http.MethodGet, w.targetURL(relPath), nil, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("WebDAV GET HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func (w *WebDAVVFS) ReadAll(ctx context.Context, relPath string, maxBytes int64) ([]byte, error) {
	rc, err := w.Open(ctx, relPath)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return readComplete(ctx, rc, maxBytes)
}

func (w *WebDAVVFS) Write(ctx context.Context, rel string, r io.Reader, perm fs.FileMode, mt time.Time) error {
	return writeRemote(ctx, w, rel, r, perm, mt)
}
func (w *WebDAVVFS) Rename(ctx context.Context, from, to string) error {
	return renameRemote(ctx, w, from, to)
}
func (w *WebDAVVFS) Remove(ctx context.Context, rel string, _ bool) error {
	return removeRemote(ctx, w, rel)
}
func (w *WebDAVVFS) MkdirAll(ctx context.Context, rel string) error {
	if err := checkRelative(rel); err != nil {
		return err
	}
	return w.mkdirRaw(ctx, rel)
}
func (w *WebDAVVFS) putTemp(ctx context.Context, relPath string, r io.Reader, _ fs.FileMode, _ time.Time) error {
	resp, err := w.doReq(ctx, http.MethodPut, w.targetURL(relPath), r, map[string]string{"If-None-Match": "*"})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("WebDAV PUT HTTP %d", resp.StatusCode)
	}
	return nil
}

func (w *WebDAVVFS) mkdirRaw(ctx context.Context, relPath string) error {
	rel := normalizeRel(relPath)
	if rel == "" {
		return nil
	}
	segs := strings.Split(rel, "/")
	cur := ""
	for _, seg := range segs {
		if cur == "" {
			cur = seg
		} else {
			cur += "/" + seg
		}
		resp, err := w.doReq(ctx, "MKCOL", w.targetURL(cur), nil, nil)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode != http.StatusMethodNotAllowed {
			return fmt.Errorf("WebDAV MKCOL HTTP %d", resp.StatusCode)
		}
	}
	return nil
}

func (w *WebDAVVFS) discardTemp(ctx context.Context, relPath string) error {
	resp, err := w.doReq(ctx, http.MethodDelete, w.targetURL(relPath), nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("WebDAV DELETE HTTP %d", resp.StatusCode)
	}
	return nil
}

func (w *WebDAVVFS) moveRaw(ctx context.Context, oldRel, newRel string) error {
	resp, err := w.doReq(ctx, "MOVE", w.targetURL(oldRel), nil, map[string]string{
		"Destination": w.targetURL(newRel),
		"Overwrite":   "F",
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("WebDAV MOVE HTTP %d", resp.StatusCode)
	}
	return nil
}

func (w *WebDAVVFS) Chtimes(ctx context.Context, rel string, mt time.Time) error {
	if err := checkRelative(rel); err != nil {
		return err
	}
	payload := "<D:propertyupdate xmlns:D=\"DAV:\"><D:set><D:prop><D:getlastmodified>" + mt.UTC().Format(http.TimeFormat) + "</D:getlastmodified></D:prop></D:set></D:propertyupdate>"
	resp, err := w.doReq(ctx, "PROPPATCH", w.targetURL(rel), strings.NewReader(payload), map[string]string{"Content-Type": "application/xml; charset=utf-8"})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("WebDAV PROPPATCH %d: %w", resp.StatusCode, errors.ErrUnsupported)
	}
	got, err := w.Stat(ctx, rel)
	if err != nil {
		return err
	}
	if got.ModTime.IsZero() || got.ModTime.Unix() != mt.Unix() {
		return fmt.Errorf("WebDAV timestamp unchanged: %w", errors.ErrUnsupported)
	}
	return nil
}

// --- Pure-Go RFC 959 FTP / Explicit FTPS VFS ---

type FTPVFS struct {
	mu    sync.Mutex
	label string
	root  string
	host  string
	tls   bool
	conn  net.Conn
	tp    *textproto.Conn
}

// OpenFTPVFS connects to an FTP/FTPS server using passive mode and binary transfer.
func OpenFTPVFS(ctx context.Context, spec EndpointSpec) (*FTPVFS, error) {
	port := spec.Port
	if port <= 0 {
		port = 21
	}
	addr := net.JoinHostPort(spec.Host, strconv.Itoa(port))
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	rawConn := conn
	stop := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	tp := textproto.NewConn(conn)
	if _, _, err := tp.ReadResponse(220); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ftp greeting: %w", err)
	}
	if spec.TLS {
		if _, err := ftpCmd(tp, 234, "AUTH TLS"); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("ftps AUTH TLS: %w", err)
		}
		tconn := tls.Client(conn, &tls.Config{ServerName: spec.Host, MinVersion: tls.VersionTLS12})
		if err := tconn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, err
		}
		conn = tconn
		tp = textproto.NewConn(conn)

	}
	user := spec.Username
	if user == "" {
		user = "anonymous"
	}
	code, _, err := ftpCmdRaw(tp, "USER "+user)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if code == 331 {
		pass := spec.Password
		if pass == "" && user == "anonymous" {
			pass = "agentdeck@local"
		}
		if _, err := ftpCmd(tp, 230, "PASS "+pass); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("ftp login: %w", err)
		}
	}
	if code != 230 && code != 331 {
		_ = conn.Close()
		return nil, fmt.Errorf("FTP login rejected: %d", code)
	}
	if spec.TLS {
		for _, cmd := range []string{"PBSZ 0", "PROT P"} {
			if _, err := ftpCmd(tp, 200, cmd); err != nil {
				_ = conn.Close()
				return nil, err
			}
		}
	}
	if _, err := ftpCmd(tp, 200, "TYPE I"); err != nil {
		_ = conn.Close()
		return nil, err
	}
	root := spec.Path
	if root == "" {
		root = "/"
	}
	return &FTPVFS{
		label: SafeLabel(spec.Raw),
		root:  root,
		host:  spec.Host,
		tls:   spec.TLS,
		conn:  conn,
		tp:    tp,
	}, nil
}

func ftpCmdRaw(tp *textproto.Conn, cmd string) (int, string, error) {
	if strings.ContainsAny(cmd, "\r\n\x00") {
		return 0, "", errors.New("invalid FTP command")
	}
	if err := tp.PrintfLine("%s", cmd); err != nil {
		return 0, "", err
	}
	return tp.ReadResponse(0)
}

func ftpCmd(tp *textproto.Conn, expect int, cmd string) (string, error) {
	if strings.ContainsAny(cmd, "\r\n\x00") {
		return "", errors.New("invalid FTP command")
	}
	if err := tp.PrintfLine("%s", cmd); err != nil {
		return "", err
	}
	_, msg, err := tp.ReadResponse(expect)
	return msg, err
}

func (f *FTPVFS) openPASV(ctx context.Context) (net.Conn, error) {
	msg, err := ftpCmd(f.tp, 227, "PASV")
	if err != nil {
		return nil, err
	}
	l := strings.IndexByte(msg, '(')
	r := strings.IndexByte(msg, ')')
	if l < 0 || r <= l {
		return nil, fmt.Errorf("invalid PASV response: %s", msg)
	}
	nums := strings.Split(msg[l+1:r], ",")
	if len(nums) != 6 {
		return nil, fmt.Errorf("invalid PASV tuple: %s", msg)
	}
	p1, _ := strconv.Atoi(strings.TrimSpace(nums[4]))
	p2, _ := strconv.Atoi(strings.TrimSpace(nums[5]))
	dataAddr := net.JoinHostPort(f.host, strconv.Itoa(p1*256+p2))
	d := &net.Dialer{Timeout: 15 * time.Second}
	dc, err := d.DialContext(ctx, "tcp", dataAddr)
	if err != nil {
		return nil, err
	}
	_ = dc.SetDeadline(time.Now().Add(2 * time.Minute))
	if f.tls {
		return tls.Client(dc, &tls.Config{ServerName: f.host, MinVersion: tls.VersionTLS12}), nil
	}
	return dc, nil
}

func (f *FTPVFS) deadline(ctx context.Context) func() {
	conn := f.conn
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	return func() { stop() }
}
func (f *FTPVFS) listDir(ctx context.Context, rel string) ([]VFSEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	defer f.deadline(ctx)()
	return f.listDirLocked(ctx, f.remotePath(rel), rel)
}

func (f *FTPVFS) remotePath(relPath string) string {
	rel := normalizeRel(relPath)
	if rel == "" {
		return f.root
	}
	return path.Join(f.root, rel)
}

func (f *FTPVFS) Kind() EndpointKind { return EndpointFTP }
func (f *FTPVFS) RootLabel() string  { return f.label }
func (f *FTPVFS) ReadOnly() bool     { return false }

func (f *FTPVFS) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tp != nil {
		_ = f.conn.SetDeadline(time.Now().Add(2 * time.Second))
		_ = f.tp.PrintfLine("QUIT")
		f.tp = nil
	}
	if f.conn != nil {
		err := f.conn.Close()
		f.conn = nil
		return err
	}
	return nil
}

func (f *FTPVFS) listDirLocked(ctx context.Context, absDir, relDir string) ([]VFSEntry, error) {
	dc, err := f.openPASV(ctx)
	if err != nil {
		return nil, err
	}
	useMLSD := true
	code, _, err := ftpCmdRaw(f.tp, "MLSD "+absDir)
	if err != nil || (code != 125 && code != 150) {
		useMLSD = false
		_ = dc.Close()
		dc, err = f.openPASV(ctx)
		if err != nil {
			return nil, err
		}
		code, _, err = ftpCmdRaw(f.tp, "LIST "+absDir)
		if err != nil || (code != 125 && code != 150) {
			_ = dc.Close()
			return nil, fmt.Errorf("ftp LIST failed (%d): %v", code, err)
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = dc.Close() })
	raw, readErr := readComplete(ctx, dc, 64<<20)
	stop()
	_ = dc.Close()
	if err := f.transferResult(readErr); err != nil {
		return nil, err
	}

	var out []VFSEntry
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r\n")
		if line == "" {
			continue
		}
		var e VFSEntry
		var ok bool
		if useMLSD {
			e, ok = parseFTPMLSDLine(line, relDir)
		} else {
			e, ok = parseFTPUnixListLine(line, relDir)
		}
		if !ok {
			low := strings.ToLower(line)
			if strings.Contains(low, "type=cdir;") || strings.Contains(low, "type=pdir;") || strings.HasPrefix(low, "total ") || strings.HasSuffix(low, " .") || strings.HasSuffix(low, " ..") {
				continue
			}
			return nil, errors.New("unrecognized FTP listing")
		}
		if reservedEntry(e.Name) {
			continue
		}
		if err := checkRelative(e.Name); err != nil || strings.Contains(e.Name, "/") {
			return nil, errors.New("invalid FTP name")
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

func parseFTPMLSDLine(line, relDir string) (VFSEntry, bool) {
	sp := strings.IndexByte(line, ' ')
	if sp <= 0 {
		return VFSEntry{}, false
	}
	facts := strings.Split(line[:sp], ";")
	name := line[sp+1:]
	if name == "" || name == "." || name == ".." {
		return VFSEntry{}, false
	}
	var isDir, hasType, hasSize bool
	var sz int64
	var mod time.Time
	for _, fact := range facts {
		eq := strings.IndexByte(fact, '=')
		if eq <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(fact[:eq]))
		v := strings.TrimSpace(fact[eq+1:])
		switch k {
		case "type":
			lv := strings.ToLower(v)
			if lv != "dir" && lv != "file" || hasType {
				return VFSEntry{}, false
			}
			isDir, hasType = lv == "dir", true
		case "size":
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 0 || hasSize {
				return VFSEntry{}, false
			}
			sz, hasSize = n, true
		case "modify":
			if len(v) >= 14 {
				if t, err := time.Parse("20060102150405", v[:14]); err == nil {
					mod = t
				}
			}
		}
	}
	if !hasType || !isDir && !hasSize {
		return VFSEntry{}, false
	}
	rel := name
	if relDir != "" {
		rel = relDir + "/" + name
	}
	return VFSEntry{RelPath: normalizeRel(rel), Name: name, IsDir: isDir, Size: sz, ModTime: mod, Hidden: strings.HasPrefix(name, ".")}, true
}

func parseFTPUnixListLine(line, relDir string) (VFSEntry, bool) {
	fields := strings.Fields(line)
	if len(fields) < 9 {
		return VFSEntry{}, false
	}
	perms := fields[0]
	isDir := strings.HasPrefix(perms, "d")
	sz, err := strconv.ParseInt(fields[4], 10, 64)
	if err != nil || sz < 0 || !isDir && !strings.HasPrefix(perms, "-") {
		return VFSEntry{}, false
	}
	name := line
	for _, field := range fields[:8] {
		name = strings.TrimLeft(name, " \t")
		name = strings.TrimPrefix(name, field)
	}
	if len(name) == 0 {
		return VFSEntry{}, false
	}
	name = name[1:]
	if name == "" || name == "." || name == ".." {
		return VFSEntry{}, false
	}
	rel := name
	if relDir != "" {
		rel = relDir + "/" + name
	}
	return VFSEntry{RelPath: normalizeRel(rel), Name: name, IsDir: isDir, Size: sz, Hidden: strings.HasPrefix(name, ".")}, true
}

func (f *FTPVFS) Walk(ctx context.Context, filter *CompiledFilter, _ bool, fn func(VFSEntry) error) error {
	var walkDir func(absDir, relDir string) error
	walkDir = func(absDir, relDir string) error {
		entries, err := f.listDir(ctx, relDir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if e.IsDir {
				if filter != nil && !filter.MatchDir(e.RelPath, e.Hidden, false) {
					continue
				}
				if err := fn(e); err != nil {
					return err
				}
				if err := walkDir(path.Join(absDir, e.Name), e.RelPath); err != nil {
					return err
				}
			} else {
				if filter != nil && !filter.MatchFile(e.RelPath, e.Size, e.ModTime, e.Hidden, false) {
					continue
				}
				if err := fn(e); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walkDir(f.root, "")
}

func (f *FTPVFS) Stat(ctx context.Context, rel string) (VFSEntry, error) {
	if err := checkRelative(rel); err != nil {
		return VFSEntry{}, err
	}
	dir := parentPath(rel)
	entries, err := f.listDir(ctx, dir)
	if err != nil {
		if dir != "" {
			if _, dirErr := f.Stat(ctx, dir); errors.Is(dirErr, os.ErrNotExist) {
				return VFSEntry{}, os.ErrNotExist
			}
		}
		return VFSEntry{}, err
	}
	for _, e := range entries {
		if e.RelPath == rel {
			return e, nil
		}
	}
	return VFSEntry{}, os.ErrNotExist
}

func (f *FTPVFS) transferResult(err error) error {
	code, _, responseErr := f.tp.ReadResponse(0)
	if responseErr != nil {
		return errors.Join(err, responseErr)
	}
	if code != 226 && code != 250 {
		return errors.Join(err, fmt.Errorf("FTP transfer rejected: %d", code))
	}
	return err
}

func (f *FTPVFS) transfer(ctx context.Context, cmd string, r io.Reader, w io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	defer f.deadline(ctx)()
	dc, err := f.openPASV(ctx)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = dc.Close() })
	defer stop()
	code, _, err := ftpCmdRaw(f.tp, cmd)
	if err != nil || (code != 125 && code != 150) {
		_ = dc.Close()
		return fmt.Errorf("FTP data command rejected (%d): %v", code, err)
	}
	if w != nil {
		_, err = io.Copy(w, contextReader{ctx, dc})
	} else {
		_, err = io.Copy(dc, contextReader{ctx, r})
	}
	if closeErr := dc.Close(); err == nil {
		err = closeErr
	}
	return f.transferResult(err)
}

type localTransfer struct{ *os.File }

func (f localTransfer) Close() error { return errors.Join(f.File.Close(), os.Remove(f.File.Name())) }

func (f *FTPVFS) Open(ctx context.Context, rel string) (io.ReadCloser, error) {
	if err := checkRelative(rel); err != nil {
		return nil, err
	}
	temp, err := os.CreateTemp("", "adcmp_ftp_*")
	if err != nil {
		return nil, err
	}
	file := localTransfer{temp}
	if err = f.transfer(ctx, "RETR "+f.remotePath(rel), nil, temp); err == nil {
		_, err = temp.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func (f *FTPVFS) ReadAll(ctx context.Context, rel string, limit int64) ([]byte, error) {
	rc, err := f.Open(ctx, rel)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return readComplete(ctx, rc, limit)
}

func (f *FTPVFS) Write(ctx context.Context, rel string, r io.Reader, perm fs.FileMode, mt time.Time) error {
	return writeRemote(ctx, f, rel, r, perm, mt)
}
func (f *FTPVFS) putTemp(ctx context.Context, rel string, r io.Reader, _ fs.FileMode, _ time.Time) error {
	return f.transfer(ctx, "STOR "+f.remotePath(rel), r, nil)
}
func (f *FTPVFS) Remove(ctx context.Context, rel string, _ bool) error {
	return removeRemote(ctx, f, rel)
}
func (f *FTPVFS) discardTemp(ctx context.Context, rel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	defer f.deadline(ctx)()
	_, err := ftpCmd(f.tp, 250, "DELE "+f.remotePath(rel))
	return err
}
func (f *FTPVFS) Rename(ctx context.Context, from, to string) error {
	return renameRemote(ctx, f, from, to)
}
func (f *FTPVFS) moveRaw(ctx context.Context, from, to string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	defer f.deadline(ctx)()
	if _, err := ftpCmd(f.tp, 350, "RNFR "+f.remotePath(from)); err != nil {
		return err
	}
	_, err := ftpCmd(f.tp, 250, "RNTO "+f.remotePath(to))
	return err
}
func (f *FTPVFS) MkdirAll(ctx context.Context, rel string) error {
	if err := checkRelative(rel); err != nil {
		return err
	}
	return f.mkdirRaw(ctx, rel)
}
func (f *FTPVFS) mkdirRaw(ctx context.Context, rel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	defer f.deadline(ctx)()
	dir := ""
	for _, p := range strings.Split(rel, "/") {
		dir = path.Join(dir, p)
		code, _, err := ftpCmdRaw(f.tp, "MKD "+f.remotePath(dir))
		if err != nil {
			return err
		}
		if code == 257 || code == 250 {
			continue
		}
		if code == 550 {
			if _, err := f.listDirLocked(ctx, f.remotePath(dir), dir); err == nil {
				continue
			}
		}
		return fmt.Errorf("FTP mkdir %s failed: %d", dir, code)
	}
	return nil
}
func (f *FTPVFS) Chtimes(ctx context.Context, rel string, mt time.Time) error {
	if err := checkRelative(rel); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	defer f.deadline(ctx)()
	_, err := ftpCmd(f.tp, 213, "MFMT "+mt.UTC().Format("20060102150405")+" "+f.remotePath(rel))
	return err
}
