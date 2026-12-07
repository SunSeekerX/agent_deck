//go:build !windows

package registry

import (
	"bytes"
	"context"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type localAgentVersionProbe struct {
	Version        string
	RawVersion     string
	InstallChannel string
	FromDesktop    bool
	Error          string
}

func buildProxyAwareTransport() *http.Transport {
	tr := newBaseVersionTransport()
	tr.Proxy = http.ProxyFromEnvironment
	return tr
}

func probeLocalAgentVersions(ctx context.Context, agents []DiscoveredAgent) map[string]localAgentVersionProbe {
	out := make(map[string]localAgentVersionProbe, len(agents))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)

	for _, ag := range agents {
		if isDesktopOrIDECategory(ag.Spec.Category) || !ag.HasCLI {
			if strings.TrimSpace(ag.AppVersion) != "" {
				mu.Lock()
				out[ag.Key] = localAgentVersionProbe{
					Version:        ExtractAgentSemVer(ag.AppVersion),
					RawVersion:     strings.TrimSpace(ag.AppVersion),
					InstallChannel: "desktop",
					FromDesktop:    true,
				}
				mu.Unlock()
			}
			continue
		}
		agentCopy := ag
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			exe := strings.TrimSpace(agentCopy.CLIPath)
			if exe == "" {
				exe = strings.TrimSpace(agentCopy.Spec.CLICommand)
			}
			if exe == "" {
				return
			}
			ch := DetectInstallChannel(agentCopy)
			if ver, rawVer, cacheKey, cacheable, hit := lookupLocalCLIVersionCache(exe); hit {
				mu.Lock()
				out[agentCopy.Key] = localAgentVersionProbe{
					Version:        ver,
					RawVersion:     rawVer,
					InstallChannel: ch,
				}
				mu.Unlock()
				return
			} else {
				cctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
				defer cancel()
				cmd := exec.CommandContext(cctx, exe, "--version")
				cmd.Stdin = nil
				var buf bytes.Buffer
				cmd.Stdout = &buf
				cmd.Stderr = &buf
				runErr := cmd.Run()
				raw := strings.TrimSpace(buf.String())
				ver = ExtractAgentSemVer(raw)
				first := firstNonEmptyLine(raw)
				errMsg := ""
				if runErr != nil {
					ver = ""
					errMsg = runErr.Error()
				} else if ver == "" {
					errMsg = "version output empty"
				} else if cacheable {
					storeLocalCLIVersionCache(cacheKey, ver, first)
				}
				mu.Lock()
				out[agentCopy.Key] = localAgentVersionProbe{
					Version:        ver,
					RawVersion:     first,
					InstallChannel: ch,
					Error:          errMsg,
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if t != "" {
			return t
		}
	}
	return ""
}
