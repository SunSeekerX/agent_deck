package sshcore

import (
	"fmt"
	"path/filepath"
	"testing"
)

var benchSSHHostsSink []HostProfile

func BenchmarkListHostsMeta50(b *testing.B) {
	st, err := OpenStore(filepath.Join(b.TempDir(), "bench_ssh.db"))
	if err != nil {
		b.Fatalf("OpenStore failed: %v", err)
	}
	defer func() { _ = st.Close() }()

	folderIDs := make([]string, 5)
	for i := range folderIDs {
		fld, ferr := st.SaveFolder(Folder{
			Name:             fmt.Sprintf("Cluster-%02d", i),
			DefaultEnvTier:   "prod",
			DefaultUser:      "deploy",
			DefaultProxyType: ProxySOCKS5,
			DefaultProxyHost: "127.0.0.1",
			DefaultProxyPort: 1080 + i,
			DefaultProxyUser: "proxy_user",
			DefaultProxyPass: fmt.Sprintf("FolderProxySecret-%02d!", i),
			Expanded:         true,
		})
		if ferr != nil {
			b.Fatalf("SaveFolder %d failed: %v", i, ferr)
		}
		folderIDs[i] = fld.ID
	}

	for i := 0; i < 50; i++ {
		_, herr := st.SaveHost(HostProfile{
			FolderID:              folderIDs[i%len(folderIDs)],
			Name:                  fmt.Sprintf("gpu-node-%02d", i),
			Host:                  fmt.Sprintf("10.24.%d.%d", i/10, (i%10)+11),
			Port:                  22,
			User:                  "ops",
			AuthType:              AuthPassword,
			Password:              fmt.Sprintf("HostSecretPass-%02d!", i),
			KeyContent:            fmt.Sprintf("-----BEGIN OPENSSH PRIVATE KEY-----\nBENCH-KEY-%02d\n-----END OPENSSH PRIVATE KEY-----", i),
			Passphrase:            fmt.Sprintf("KeyPassphrase-%02d!", i),
			TOTPSecret:            "JBSWY3DPEHPK3PXP",
			ProxyType:             ProxySOCKS5,
			ProxyHost:             "127.0.0.1",
			ProxyPort:             1080,
			ProxyUser:             "puser",
			ProxyPass:             fmt.Sprintf("HostProxySecret-%02d!", i),
			EnvTier:               "prod",
			Tags:                  []string{"gpu", "linux", fmt.Sprintf("rack-%d", i%5)},
			Notes:                 fmt.Sprintf("Benchmark host metadata record %02d", i),
			InheritFolderDefaults: true,
		})
		if herr != nil {
			b.Fatalf("SaveHost %d failed: %v", i, herr)
		}
	}

	hosts, err := st.ListHostsMeta()
	if err != nil {
		b.Fatalf("ListHostsMeta warmup failed: %v", err)
	}
	if len(hosts) != 50 {
		b.Fatalf("expected 50 hosts, got %d", len(hosts))
	}
	if hosts[0].Password != "" || hosts[0].KeyContent != "" || !hosts[0].HasPassword || !hosts[0].HasKeyContent || hosts[0].SecretsLoaded {
		b.Fatalf("ListHostsMeta must skip secret decryption and populate Has* flags: %+v", hosts[0])
	}

	b.ReportAllocs()
	b.ResetTimer()
	var out []HostProfile
	for i := 0; i < b.N; i++ {
		out, err = st.ListHostsMeta()
		if err != nil {
			b.Fatalf("ListHostsMeta failed: %v", err)
		}
	}
	benchSSHHostsSink = out
}
