package model

import "testing"

type stubBundleContributor struct {
	id string
}

func (s stubBundleContributor) ID() string                        { return s.id }
func (s stubBundleContributor) Export(string) (any, error)        { return map[string]any{"ok": true}, nil }
func (s stubBundleContributor) Import(string, any) error          { return nil }

func TestBundleContributorRegistry(t *testing.T) {
	RegisterBundleContributor(nil)
	RegisterBundleContributor(stubBundleContributor{id: ""})
	RegisterBundleContributor(stubBundleContributor{id: "test_z_contrib"})
	RegisterBundleContributor(stubBundleContributor{id: "test_a_contrib"})
	t.Cleanup(func() {
		bundleContribMu.Lock()
		delete(bundleContribRegistry, "test_z_contrib")
		delete(bundleContribRegistry, "test_a_contrib")
		bundleContribMu.Unlock()
	})

	list := BundleContributors()
	idxA, idxZ := -1, -1
	for i, c := range list {
		if c.ID() == "test_a_contrib" {
			idxA = i
		}
		if c.ID() == "test_z_contrib" {
			idxZ = i
		}
	}
	if idxA < 0 || idxZ < 0 || idxA >= idxZ {
		t.Fatalf("expected sorted contributors with test_a_contrib before test_z_contrib, got idxA=%d idxZ=%d", idxA, idxZ)
	}
}
