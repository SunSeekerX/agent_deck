//go:build windows

package envmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/env"
)

func TestUIRoundNativeRegistryAndAuth(t *testing.T) {
	var reject atomic.Bool
	var leaked atomic.Int32
	metadata := func(w http.ResponseWriter, name, version string) {
		_ = json.NewEncoder(w).Encode(map[string]any{"name": name, "dist-tags": map[string]string{"latest": version}, "versions": map[string]any{version: map[string]any{"name": name, "version": version, "dist": map[string]string{"tarball": "http://127.0.0.1/never_download_fixture.tgz", "shasum": strings.Repeat("0", 40)}}}})
	}
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reject.Load() || r.Header.Get("Authorization") != "Bearer isolated_test_token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		metadata(w, "@review/private", "2.0.0")
	}))
	defer private.Close()
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "private") {
			leaked.Add(1)
		}
		metadata(w, "review_public", "3.0.0")
	}))
	defer public.Close()
	dir := t.TempDir()
	u, _ := url.Parse(private.URL)
	config := fmt.Sprintf("registry=%s\n@review:registry=%s\n//%s/:_authToken=isolated_test_token\n", public.URL, private.URL, u.Host)
	userConfig, globalConfig := filepath.Join(dir, "user_npmrc"), filepath.Join(dir, "global_npmrc")
	if err := os.WriteFile(userConfig, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalConfig, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"NPM_CONFIG_USERCONFIG": userConfig, "NPM_CONFIG_GLOBALCONFIG": globalConfig, "NPM_CONFIG_CACHE": filepath.Join(dir, "npm_cache"), "HTTP_PROXY": "", "HTTPS_PROXY": "", "ALL_PROXY": "", "NO_PROXY": "127.0.0.1,localhost", "NPM_CONFIG_PROXY": "", "NPM_CONFIG_HTTPS_PROXY": "", "NPM_CONFIG_REGISTRY": public.URL} {
		t.Setenv(k, v)
	}
	for _, manager := range []string{"npm", "pnpm"} {
		t.Run(manager, func(t *testing.T) {
			if _, err := exec.LookPath(manager); err != nil {
				t.Skip(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			env := envscan.Environment{ID: "test_windows", Kind: envscan.KindWindows}
			pkgs := []GlobalPackage{{Name: "@review/private", Version: "1.0.0"}, {Name: "review_public", Version: "1.0.0"}}
			reject.Store(false)
			got, _, err := CheckGlobalPackagesOutdated(ctx, env, manager, pkgs)
			if err != nil || got["@review/private"] != "2.0.0" || got["review_public"] != "3.0.0" {
				out, queryErr := runNpmView(ctx, env, manager, "@review/private@latest", "version")
				t.Logf("isolated CLI fixture: %s (%v)", out, queryErr)
				t.Fatalf("native scoped lookup: %v, %v", got, err)
			}
			opts, _, err := FetchGlobalPackageVersions(ctx, env, manager, "@review/private")
			if err != nil || len(opts) == 0 || opts[0].Value != "2.0.0" {
				t.Fatalf("native version picker: %v, %v", opts, err)
			}
			reject.Store(true)
			got, _, err = CheckGlobalPackagesOutdated(ctx, env, manager, pkgs)
			if err == nil || got["@review/private"] != "" || got["review_public"] != "3.0.0" {
				t.Fatalf("401 must remain an incomplete lookup: %v, %v", got, err)
			}
			if leaked.Load() != 0 {
				t.Fatal("private package sent to public registry")
			}
		})
	}
}

func TestUIRoundUpdateFailures(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	for _, manager := range []string{"npm", "pnpm", "pip", "uv_tool", "cargo"} {
		_, _, err := CheckGlobalPackagesOutdated(ctx, envscan.Environment{}, manager, []GlobalPackage{{Name: "test", Version: "1.0.0"}})
		if err == nil {
			t.Errorf("%s swallowed deadline", manager)
		}
	}
	if err := globalPackagesCheckError(context.Background(), []GlobalPackage{{Name: "a"}, {Name: "b"}}, map[string]string{"a": "2.0.0"}); err == nil {
		t.Fatal("partial lookup reported complete")
	}
}
