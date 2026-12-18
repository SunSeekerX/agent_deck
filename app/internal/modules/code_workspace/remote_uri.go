package codews

import (
	"path"
	"strings"
)

const RemoteSSHScheme = "ssh://"

// BuildRemoteSSHURI 构造规范的远程 SSH 工作区路径 URI（ssh://<hostID>/<posixPath>）。
// 严格保留 POSIX 路径中的合法空格与反斜杠字符，仅规范化多余的 `/` 分隔符。
func BuildRemoteSSHURI(hostID, remotePath string) string {
	hid := strings.TrimSpace(hostID)
	if hid == "" {
		return ""
	}
	rp := remotePath
	if rp == "" {
		rp = "/"
	}
	if !strings.HasPrefix(rp, "/") {
		rp = "/" + rp
	}
	rp = path.Clean(rp)
	if !strings.HasPrefix(rp, "/") {
		rp = "/" + rp
	}
	return RemoteSSHScheme + hid + rp
}

// ParseRemoteSSHURI 解析 ssh://<hostID>/<posixPath>，若不是合法远程 URI 则返回 ok=false。
// 严格保留 POSIX 文件路径中的合法空白与反斜杠字符。
func ParseRemoteSSHURI(raw string) (hostID, remotePath string, ok bool) {
	if len(raw) <= len(RemoteSSHScheme) || !strings.EqualFold(raw[:len(RemoteSSHScheme)], RemoteSSHScheme) {
		return "", "", false
	}
	rest := raw[len(RemoteSSHScheme):]
	if rest == "" {
		return "", "", false
	}
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		hid := strings.TrimSpace(rest)
		return hid, "/", hid != ""
	}
	hid := strings.TrimSpace(rest[:slash])
	if hid == "" {
		return "", "", false
	}
	rp := path.Clean(rest[slash:])
	if !strings.HasPrefix(rp, "/") {
		rp = "/" + rp
	}
	return hid, rp, true
}

// IsRemoteSSHURI 判断路径是否为远程 SSH 工作区 URI。
func IsRemoteSSHURI(raw string) bool {
	_, _, ok := ParseRemoteSSHURI(raw)
	return ok
}

// JoinRemoteSSHURI 在远程 SSH 目录 URI 下安全拼接子路径段。
func JoinRemoteSSHURI(baseURI string, elems ...string) string {
	hid, rp, ok := ParseRemoteSSHURI(baseURI)
	if !ok {
		return baseURI
	}
	parts := append([]string{rp}, elems...)
	joined := path.Join(parts...)
	return BuildRemoteSSHURI(hid, joined)
}

// RemoteSSHParentURI 返回远程 SSH 路径的父目录 URI。
func RemoteSSHParentURI(uri string) string {
	hid, rp, ok := ParseRemoteSSHURI(uri)
	if !ok {
		return ""
	}
	return BuildRemoteSSHURI(hid, path.Dir(rp))
}

// RemoteSSHBaseName 返回远程 SSH 路径的最后一段名称（根目录返回 "/"）。
func RemoteSSHBaseName(uri string) string {
	_, rp, ok := ParseRemoteSSHURI(uri)
	if !ok {
		return uri
	}
	if rp == "/" {
		return "/"
	}
	return path.Base(rp)
}

// IsRemotePathWithinRoot 判断两个远程 SSH URI 是否位于同一主机且 target 处于 root 目录下。
func IsRemotePathWithinRoot(targetURI, rootURI string) bool {
	th, tp, tok := ParseRemoteSSHURI(targetURI)
	rh, rp, rok := ParseRemoteSSHURI(rootURI)
	if !tok || !rok || th != rh {
		return false
	}
	if rp == "/" {
		return true
	}
	return tp == rp || strings.HasPrefix(tp, rp+"/")
}
