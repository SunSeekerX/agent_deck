package compare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

func CleanPath(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) > 1 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		s = s[1 : len(s)-1]
	}
	return s
}

func JoinEndpoint(root, rel string) string {
	spec := ParseEndpoint(root)
	switch spec.Kind {
	case EndpointArchive, EndpointSnapshot:
		return root + "::/" + rel
	case EndpointSFTP, EndpointWebDAV, EndpointFTP:
		u, err := url.Parse(root)
		if err != nil {
			return ""
		}
		u.Path = strings.TrimRight(u.Path, "/") + "/" + rel
		u.RawPath = ""
		u.RawQuery = ""
		u.Fragment = ""
		return u.String()
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}

func SFTPPath(hostID, raw string) EndpointSpec {
	if raw == "" {
		return EndpointSpec{}
	}
	p, sub, member := strings.Cut(raw, "::/")
	if member && !IsArchivePath(p) {
		return EndpointSpec{}
	}
	u := url.URL{Scheme: "sftp", Host: hostID, Path: "/" + strings.TrimPrefix(p, "/")}
	label := u.String()
	if member {
		label += "::/" + sub
	}
	return EndpointSpec{Kind: EndpointSFTP, HostID: hostID, Raw: label, Path: p, SubPath: sub}
}

func (s EndpointSpec) Filename() string {
	if s.SubPath != "" {
		return s.SubPath
	}
	return s.Path
}

func openFileRoot(ctx context.Context, s EndpointSpec, opts VFSOpenOptions) (VFS, string, error) {
	if s.Kind == "" {
		return nil, "", errors.New("invalid endpoint")
	}
	if s.Raw == "" && s.HostID == "" {
		return nil, "", errors.New("file path required")
	}
	if s.SubPath != "" {
		parts := strings.Split(s.SubPath, "::/")
		for _, sub := range parts {
			if err := checkRelative(sub); err != nil {
				return nil, "", err
			}
		}
		s.SubPath = ""
		s.Raw, _, _ = strings.Cut(s.Raw, "::/")
		var v VFS
		var err error
		switch s.Kind {
		case EndpointSFTP, EndpointFTP, EndpointWebDAV:
			if !IsArchivePath(s.Path) {
				return nil, "", errors.New("archive required")
			}
			parent, base, openErr := openFileRoot(ctx, s, opts)
			if openErr != nil {
				return nil, "", openErr
			}
			v, err = openContainedArchive(ctx, parent, base)
			parent.Close()
		default:
			v, err = OpenVFS(ctx, s, opts)
		}
		if err != nil {
			return nil, "", err
		}
		for _, sub := range parts[:len(parts)-1] {
			nested, openErr := openContainedArchive(ctx, v, sub)
			v.Close()
			if openErr != nil {
				return nil, "", openErr
			}
			v = nested
		}
		return v, parts[len(parts)-1], nil
	}
	switch s.Kind {
	case EndpointSFTP, EndpointWebDAV, EndpointFTP:
		if strings.HasSuffix(s.Path, "/") {
			return nil, "", fmt.Errorf("file path required: %s", SafeLabel(s.Raw))
		}
		dir, base := path.Dir(s.Path), path.Base(s.Path)
		if err := checkRelative(base); err != nil {
			return nil, "", err
		}
		s.Path = dir
		v, err := OpenVFS(ctx, s, opts)
		return v, base, err
	default:
		if strings.TrimSpace(s.Path) == "" {
			return nil, "", errors.New("file path required")
		}
		v := NewLocalVFS(filepath.Dir(s.Path))
		v.fileRoot = true
		return v, filepath.Base(s.Path), nil
	}
}

func ReadEndpoint(ctx context.Context, s EndpointSpec, opts VFSOpenOptions) ([]byte, error) {
	if s.Raw == "" && s.HostID == "" {
		return nil, nil
	}
	v, rel, err := openFileRoot(ctx, s, opts)
	if err != nil {
		return nil, err
	}
	defer v.Close()
	return v.ReadAll(ctx, rel, 0)
}

func WriteEndpoint(ctx context.Context, s EndpointSpec, opts VFSOpenOptions, r io.Reader) error {
	v, rel, err := openFileRoot(ctx, s, opts)
	if err != nil {
		return err
	}
	defer v.Close()
	if v.ReadOnly() {
		return fmt.Errorf("%w: read-only endpoint", os.ErrPermission)
	}
	return v.Write(ctx, rel, r, 0644, time.Now())
}

func IsWritableArchive(file string) bool {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".zip", ".jar", ".war", ".ear", ".whl", ".nupkg", ".vsix", ".apk":
		return true
	}
	return false
}

func IsTextWritable(filename, enc string) bool {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".docx", ".pdf", ".xlsx", ".doc", ".xls", ".pptx", ".ppt", ".odt", ".ods", ".rtf":
		return false
	}
	return enc != "docx-xml" && enc != "pdf-text" && enc != "lossy"
}

func ReadRegistryEndpoint(ctx context.Context, s EndpointSpec, opts VFSOpenOptions) (RegistrySnapshot, error) {
	if s.Raw == "" || IsRegistryRootPath(s.Raw) {
		return LoadRegistrySource(s.Raw, 0)
	}
	b, err := ReadEndpoint(ctx, s, opts)
	if err != nil {
		return RegistrySnapshot{}, err
	}
	return ParseRegFileBytes(SafeLabel(s.Raw), b), nil
}
