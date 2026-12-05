package ui

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	syncbundle "agent_deck/internal/modules/settings/sync_bundle"
)

type importPreviewTestHost struct {
	*stubHost
	callbacks chan func()
}

func (h *importPreviewTestHost) UpdateUI(fn func()) { h.callbacks <- fn }

func TestWebDAVPullCannotReplaceNewLocalPreview(t *testing.T) {
	started, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	blob, err := syncbundle.SealBundle(syncbundle.BundlePayload{SchemaVersion: 1, MachineHint: "remote A"}, "test-pass")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = w.Write(blob)
		close(returned)
	}))
	defer srv.Close()
	h := &importPreviewTestHost{stubHost: newStubHost(t, false), callbacks: make(chan func(), 8)}
	h.cfg.WebDAVSync.URL = srv.URL
	c := NewController()
	c.host = h
	h.stubHost.UpdateUI(func() { c.syncBundle.ImportPassphrase = "test-pass"; c.pullWebDAVBundleAsync() })
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("pull did not start")
	}
	h.stubHost.UpdateUI(func() {
		c.syncBundle.ImportFilePath = "local-b.agentdeck_bundle"
		c.onImportFilePathChanged()
		c.syncBundle.ImportPayload = &syncbundle.BundlePayload{SchemaVersion: 1, MachineHint: "local B"}
	})
	close(release)
	select {
	case <-returned:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not finish")
	}
	select {
	case callback := <-h.callbacks:
		h.stubHost.UpdateUI(callback)
	case <-time.After(3 * time.Second):
		t.Fatal("pull completion callback missing")
	}
	h.stubHost.UpdateUI(func() {
		if c.syncBundle.ImportPayload == nil || c.syncBundle.ImportPayload.MachineHint != "local B" || c.syncBundle.ImportFilePath != "local-b.agentdeck_bundle" {
			t.Fatalf("late remote payload replaced local preview: %+v", c.syncBundle.ImportPayload)
		}
		if c.syncBundle.WebDAVBusy || c.syncBundleModalOpen {
			t.Fatal("old pull kept busy state or reopened modal")
		}
	})
}
