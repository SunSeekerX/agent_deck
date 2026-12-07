package registry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/kit/formats"
)

func populateConfigProfileFileHashes(p *ConfigProfile) {
	if p == nil || len(p.Files) == 0 {
		return
	}
	hashes := make(map[string]string, len(p.Files))
	for _, f := range p.Files {
		hashes[profileFileStableKey(f)] = ComputeConfigFilesFingerprint([]ConfigProfileFile{f})
	}
	p.FileHashes = hashes
}

func profileMatchesPrecomputedFileHashes(p ConfigProfile, hashes map[string]string) bool {
	if len(p.Files) == 0 || len(hashes) == 0 {
		return false
	}
	if len(p.FileHashes) > 0 {
		for k, want := range p.FileHashes {
			if hashes[k] != want {
				return false
			}
		}
		return true
	}
	return profileMatchesFileHashes(p.Files, hashes)
}

func profileMatchesFileHashes(files []ConfigProfileFile, hashes map[string]string) bool {
	if len(files) == 0 || len(hashes) == 0 {
		return false
	}
	for _, f := range files {
		if hashes[profileFileStableKey(f)] != ComputeConfigFilesFingerprint([]ConfigProfileFile{f}) {
			return false
		}
	}
	return true
}

// 只在后台捕获、指纹扫描或切换事务中解析动态凭据；UI 使用无 I/O 的 ProfileTargetFiles。
func resolvedProfileTargets(agent DiscoveredAgent, saved []ConfigProfileFile) ([]DiscoveredFile, error) {
	targets := ProfileTargetFiles(agent)
	add := func(role, rel, path string) {
		targets = append(targets, DiscoveredFile{Spec: ConfigFileSpec{Role: role, RelPath: rel, Editable: true, ContainsSecrets: true, Format: formats.FormatJSON}, AbsPath: path, Format: formats.FormatJSON})
	}
	if agent.Spec.ID == "kiro_cli" {
		if path := kiroCLIDBPath(agent.Env); path != "" {
			add("kiro_cli_sqlite", "kiro-cli/data.sqlite3#auth", path)
		}
		return targets, nil
	}
	if agent.Spec.ID != "kiro" {
		return targets, nil
	}
	var token []byte
	if saved == nil {
		var err error
		token, err = readCachedFile(agent.Env.JoinHome(".aws", "sso", "cache", "kiro-auth-token.json"))
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	} else {
		for _, f := range saved {
			if f.Role == "oauth_credentials" && f.Exists {
				token = []byte(f.Content)
				break
			}
		}
	}
	if len(token) > 0 {
		var doc struct {
			ClientIDHash string `json:"clientIdHash"`
		}
		if err := json.Unmarshal(token, &doc); err != nil {
			return nil, err
		}
		hash := strings.TrimSpace(doc.ClientIDHash)
		if hash != "" {
			if strings.ContainsAny(hash, `/\:`) || hash == "." || hash == ".." {
				return nil, fmt.Errorf("invalid Kiro clientIdHash")
			}
			name := hash + ".json"
			add("kiro_client_reg", ".aws/sso/cache/"+name, agent.Env.JoinHome(".aws", "sso", "cache", name))
			if saved != nil {
				hasRegistration := false
				for _, f := range saved {
					if f.Role == "kiro_client_reg" && filepath.Base(filepath.ToSlash(f.RelPath)) != name {
						return nil, fmt.Errorf("Kiro client registration does not match saved token")
					}
					if f.Role == "kiro_client_reg" && f.Exists {
						hasRegistration = true
					}
				}
				if !hasRegistration && !isKiroOIDCClientRegFile(agent.Env.JoinHome(".aws", "sso", "cache", name)) {
					return nil, fmt.Errorf("saved Kiro profile is missing client registration %s", name)
				}
			}
		}
	}
	// 仅在加载历史旧方案（明确含 kiro_cli_sqlite 槽位）时兼容保留回写目标；Kiro IDE 新方案与 Kiro CLI 解耦
	for _, f := range saved {
		if f.Role == "kiro_cli_sqlite" {
			if path := kiroCLIDBPath(agent.Env); path != "" {
				add("kiro_cli_sqlite", "kiro-cli/data.sqlite3#auth", path)
			}
			break
		}
	}
	return targets, nil
}

func readProfileTarget(f DiscoveredFile) ([]byte, error) {
	if f.Spec.Role != "kiro_cli_sqlite" {
		return readCachedFile(f.AbsPath)
	}
	if _, err := os.Stat(f.AbsPath); err != nil {
		return nil, err
	}
	snap, err := readKiroCLISnapshot(f.AbsPath)
	if err != nil {
		return nil, err
	}
	return json.Marshal(snap)
}

func writeProfileKiroSnapshot(path, content string) error {
	var snap kiroCLISnapshot
	if err := json.Unmarshal([]byte(content), &snap); err != nil {
		return err
	}
	if snap.AuthKV == nil || snap.State == nil {
		return fmt.Errorf("Kiro CLI snapshot requires authKv and state objects")
	}
	return writeKiroCLISnapshot(path, snap)
}
