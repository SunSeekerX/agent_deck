package sshcore

import (
	"fmt"
	"testing"
)

func TestStoreMetaListingsSkipSecretsAndHydrateOnDemand(t *testing.T) {
	t.Parallel()
	st, err := OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer func() { _ = st.Close() }()

	fld, err := st.SaveFolder(Folder{
		Name:             "Prod",
		DefaultEnvTier:   "prod",
		DefaultUser:      "deploy",
		DefaultProxyType: ProxySOCKS5,
		DefaultProxyHost: "127.0.0.1",
		DefaultProxyPort: 1080,
		DefaultProxyUser: "puser",
		DefaultProxyPass: "FolderProxySecret!1",
		Expanded:         true,
	})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	key, err := st.SaveKey(SSHKeyRecord{
		Name:        "PrimaryEd25519",
		KeyType:     "ed25519",
		Fingerprint: "SHA256:testfp",
		PublicKey:   "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest",
		PrivateKey:  "PRIVATE-KEY-MATERIAL",
		Passphrase:  "KeyPass!2",
	})
	if err != nil {
		t.Fatalf("SaveKey: %v", err)
	}

	host, err := st.SaveHost(HostProfile{
		FolderID:              fld.ID,
		Name:                  "gpu-01",
		Host:                  "10.0.0.11",
		Port:                  22,
		User:                  "",
		AuthType:              AuthPassword,
		Password:              "HostPass!3",
		KeyContent:            "INLINE-PEM",
		Passphrase:            "InlinePass!4",
		TOTPSecret:            "JBSWY3DPEHPK3PXP",
		ProxyPass:             "HostProxyPass!5",
		InheritFolderDefaults: true,
	})
	if err != nil {
		t.Fatalf("SaveHost: %v", err)
	}

	// 1. Metadata-only listings must not populate plaintext secrets, while setting Has* flags.
	fMeta, err := st.ListFoldersMeta()
	if err != nil || len(fMeta) != 1 {
		t.Fatalf("ListFoldersMeta err=%v len=%d", err, len(fMeta))
	}
	if fMeta[0].DefaultProxyPass != "" || !fMeta[0].HasDefaultProxyPass || fMeta[0].SecretsLoaded {
		t.Fatalf("unexpected folder meta secrets state: %+v", fMeta[0])
	}

	hMeta, err := st.ListHostsMeta()
	if err != nil || len(hMeta) != 1 {
		t.Fatalf("ListHostsMeta err=%v len=%d", err, len(hMeta))
	}
	hm := hMeta[0]
	if hm.Password != "" || hm.KeyContent != "" || hm.Passphrase != "" || hm.TOTPSecret != "" || hm.ProxyPass != "" {
		t.Fatalf("ListHostsMeta leaked plaintext secrets: %+v", hm)
	}
	if !hm.HasPassword || !hm.HasKeyContent || !hm.HasPassphrase || !hm.HasTOTPSecret || !hm.HasProxyPass || hm.SecretsLoaded {
		t.Fatalf("ListHostsMeta missing Has* flags: %+v", hm)
	}

	kMeta, err := st.ListKeysMeta()
	if err != nil || len(kMeta) != 1 {
		t.Fatalf("ListKeysMeta err=%v len=%d", err, len(kMeta))
	}
	if kMeta[0].PrivateKey != "" || kMeta[0].Passphrase != "" || !kMeta[0].HasPrivateKey || !kMeta[0].HasPassphrase || kMeta[0].SecretsLoaded {
		t.Fatalf("unexpected key meta state: %+v", kMeta[0])
	}

	// 2. RenameFolder must update name without clobbering encrypted default_proxy_pass_enc.
	if err := st.RenameFolder(fld.ID, "ProdRenamed"); err != nil {
		t.Fatalf("RenameFolder: %v", err)
	}
	fullFld, ok, err := st.GetFolderWithSecrets(fld.ID)
	if err != nil || !ok {
		t.Fatalf("GetFolderWithSecrets err=%v ok=%v", err, ok)
	}
	if fullFld.Name != "ProdRenamed" || fullFld.DefaultProxyPass != "FolderProxySecret!1" || !fullFld.SecretsLoaded {
		t.Fatalf("RenameFolder/GetFolderWithSecrets mismatch: %+v", fullFld)
	}

	// 3. On-demand hydration restores full secrets.
	fullHost, ok, err := st.GetHostWithSecrets(host.ID)
	if err != nil || !ok {
		t.Fatalf("GetHostWithSecrets err=%v ok=%v", err, ok)
	}
	if fullHost.Password != "HostPass!3" || fullHost.KeyContent != "INLINE-PEM" || fullHost.Passphrase != "InlinePass!4" || fullHost.TOTPSecret != "JBSWY3DPEHPK3PXP" || fullHost.ProxyPass != "HostProxyPass!5" || !fullHost.SecretsLoaded {
		t.Fatalf("GetHostWithSecrets mismatch: %+v", fullHost)
	}

	fullKey, ok, err := st.GetKeyWithSecrets(key.ID)
	if err != nil || !ok {
		t.Fatalf("GetKeyWithSecrets err=%v ok=%v", err, ok)
	}
	if fullKey.PrivateKey != "PRIVATE-KEY-MATERIAL" || fullKey.Passphrase != "KeyPass!2" || !fullKey.SecretsLoaded {
		t.Fatalf("GetKeyWithSecrets mismatch: %+v", fullKey)
	}

	// 4. ResolveEffectiveHostWithMap must produce identical AuthType/KeyID on meta vs full host.
	fld2, err := st.SaveFolder(Folder{
		Name:           "Keyed",
		DefaultKeyID:   key.ID,
		DefaultUser:    "ops",
		DefaultEnvTier: "staging",
		Expanded:       true,
	})
	if err != nil {
		t.Fatalf("SaveFolder Keyed: %v", err)
	}
	hPassOnly, err := st.SaveHost(HostProfile{
		FolderID:              fld2.ID,
		Name:                  "pw-host",
		Host:                  "10.0.0.22",
		AuthType:              AuthPassword,
		Password:              "OnlyPass!9",
		InheritFolderDefaults: true,
	})
	if err != nil {
		t.Fatalf("SaveHost pw-host: %v", err)
	}
	foldersMeta, _ := st.ListFoldersMeta()
	byID := make(map[string]Folder, len(foldersMeta))
	for _, f := range foldersMeta {
		byID[f.ID] = f
	}
	hostsMeta, _ := st.ListHostsMeta()
	var pwMeta HostProfile
	for _, h := range hostsMeta {
		if h.ID == hPassOnly.ID {
			pwMeta = h
		}
	}
	effFull, inhFull := ResolveEffectiveHost(hPassOnly, foldersMeta)
	effMeta, inhMeta := ResolveEffectiveHostWithMap(pwMeta, byID)
	if effFull.AuthType != effMeta.AuthType || effFull.KeyID != effMeta.KeyID || effFull.User != effMeta.User || inhFull != inhMeta {
		t.Fatalf("meta vs full resolve mismatch: full=(%v,%q,%v) meta=(%v,%q,%v)",
			effFull.AuthType, effFull.KeyID, inhFull, effMeta.AuthType, effMeta.KeyID, inhMeta)
	}
}

func BenchmarkResolveEffectiveHostWithMap(b *testing.B) {
	folders := make([]Folder, 64)
	byID := make(map[string]Folder, 64)
	for i := range folders {
		parent := ""
		if i > 0 {
			parent = fmt.Sprintf("f-%d", (i-1)/2)
		}
		f := Folder{
			ID:             fmt.Sprintf("f-%d", i),
			ParentID:       parent,
			Name:           fmt.Sprintf("Folder %d", i),
			DefaultEnvTier: "prod",
			DefaultUser:    "deploy",
		}
		folders[i] = f
		byID[f.ID] = f
	}
	h := HostProfile{
		ID:                    "h-1",
		FolderID:              "f-63",
		Name:                  "node-63",
		Host:                  "10.0.0.63",
		InheritFolderDefaults: true,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ResolveEffectiveHostWithMap(h, byID)
	}
}
