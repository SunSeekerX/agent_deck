package syncbundle

import (
	"net/http"
	"path/filepath"
	"testing"

	sshcore "agent_deck/internal/drivers/ssh"
)

func TestWebDAVClientSingletonReuse(t *testing.T) {
	t.Parallel()
	c1 := newWebDAVClient()
	c2 := newWebDAVClient()
	if c1 == nil || c2 == nil {
		t.Fatal("expected non-nil WebDAV HTTP client")
	}
	if c1 != c2 {
		t.Fatalf("expected singleton persistent *http.Client, got distinct pointers %p vs %p", c1, c2)
	}
	tr, ok := c1.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("expected *http.Transport, got %T", c1.Transport)
	}
	if tr.MaxIdleConns <= 0 || tr.MaxIdleConnsPerHost <= 0 {
		t.Fatalf("expected pooled keep-alive transport config, got MaxIdleConns=%d MaxIdleConnsPerHost=%d", tr.MaxIdleConns, tr.MaxIdleConnsPerHost)
	}
}

func TestApplySSHHostsMetaLookupPreservesAndIsolatesSecrets(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "core.db")
	store, err := sshcore.OpenStore(dbPath)
	if err != nil {
		t.Fatalf("open ssh store: %v", err)
	}
	defer func() { _ = store.Close() }()

	_, err = store.SaveHost(sshcore.HostProfile{
		ID:        "h-same",
		Name:      "prod-1",
		Host:      "10.0.0.1",
		Port:      22,
		User:      "ops",
		AuthType:  sshcore.AuthPassword,
		Password:  "keep-me-secret",
		ProxyType: sshcore.ProxySOCKS5,
		ProxyHost: "127.0.0.1",
		ProxyPort: 1080,
		ProxyUser: "puser",
		ProxyPass: "proxy-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.SaveHost(sshcore.HostProfile{
		ID:       "h-changed",
		Name:     "prod-2",
		Host:     "10.0.0.2",
		Port:     22,
		User:     "ops",
		AuthType: sshcore.AuthPassword,
		Password: "must-drop-on-host-change",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Non-secret export uses metadata-only fast path and leaves all secret fields blank
	metaExport, err := collectSSHHosts(dbPath, store, false)
	if err != nil {
		t.Fatalf("collectSSHHosts(includeSecrets=false): %v", err)
	}
	if len(metaExport) != 2 {
		t.Fatalf("expected 2 exported hosts, got %d", len(metaExport))
	}
	for _, item := range metaExport {
		if item.Password != "" || item.ProxyPass != "" {
			t.Fatalf("expected empty secrets on non-secret export, got %+v", item)
		}
	}

	// Applying metadata-only updates must preserve secrets for same target and drop them when target changes
	applied, err := applySSHHosts(dbPath, store, []BundleSSHHost{
		{
			Host: sshcore.HostProfile{
				ID:        "h-same",
				Name:      "prod-1-renamed",
				Host:      "10.0.0.1",
				Port:      22,
				User:      "ops",
				AuthType:  sshcore.AuthPassword,
				ProxyType: sshcore.ProxySOCKS5,
				ProxyHost: "127.0.0.1",
				ProxyPort: 1080,
				ProxyUser: "puser",
			},
		},
		{
			Host: sshcore.HostProfile{
				ID:       "h-changed",
				Name:     "prod-2-moved",
				Host:     "10.0.0.99",
				Port:     22,
				User:     "ops",
				AuthType: sshcore.AuthPassword,
			},
		},
		{
			Host: sshcore.HostProfile{
				ID:       "h-new",
				Name:     "fresh-box",
				Host:     "10.0.0.3",
				Port:     22,
				User:     "root",
				AuthType: sshcore.AuthAgent,
			},
		},
	}, false)
	if err != nil {
		t.Fatalf("applySSHHosts: %v", err)
	}
	if applied != 3 {
		t.Fatalf("expected 3 applied hosts, got %d", applied)
	}

	gotSame, ok, err := store.GetHostWithSecrets("h-same")
	if err != nil || !ok {
		t.Fatalf("GetHostWithSecrets(h-same): ok=%v err=%v", ok, err)
	}
	if gotSame.Name != "prod-1-renamed" || gotSame.Password != "keep-me-secret" || gotSame.ProxyPass != "proxy-secret" {
		t.Fatalf("expected secrets preserved for same target, got %+v", gotSame)
	}

	gotChanged, ok, err := store.GetHostWithSecrets("h-changed")
	if err != nil || !ok {
		t.Fatalf("GetHostWithSecrets(h-changed): ok=%v err=%v", ok, err)
	}
	if gotChanged.Host != "10.0.0.99" || gotChanged.Password != "" {
		t.Fatalf("expected secret dropped when target host changed, got %+v", gotChanged)
	}
}
