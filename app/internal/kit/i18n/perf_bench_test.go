package i18n

import "testing"

var (
	benchI18nStringSink string
	benchI18nMapSink    map[string]string
)

func BenchmarkI18nT(b *testing.B) {
	const key = "t_nav_module_agents"
	if got := T(key); got == "" || got == key {
		b.Fatalf("expected localized value for %q, got %q", key, got)
	}
	b.ReportAllocs()
	b.ResetTimer()
	var s string
	for i := 0; i < b.N; i++ {
		s = T(key)
	}
	benchI18nStringSink = s
}

func BenchmarkI18nNormalizeLocale(b *testing.B) {
	inputs := []string{
		"zh-Hans",
		"en",
		"zh_CN",
		"zh-TW",
		"en-US",
		"pt_BR",
		"ja",
		"fr",
	}
	b.ReportAllocs()
	b.ResetTimer()
	var s string
	for i := 0; i < b.N; i++ {
		s = NormalizeLocale(inputs[i&7])
	}
	benchI18nStringSink = s
}

func BenchmarkI18nParseCatalogFlatJSON(b *testing.B) {
	raw, err := catalogFS.ReadFile("catalogs/zh-Hans.json")
	if err != nil {
		b.Fatalf("read embedded zh-Hans catalog: %v", err)
	}
	if len(raw) == 0 {
		b.Fatal("embedded zh-Hans catalog is empty")
	}
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	var msgs map[string]string
	for i := 0; i < b.N; i++ {
		msgs, err = parseFlatJSONCatalog(raw)
		if err != nil {
			b.Fatalf("parseFlatJSONCatalog failed: %v", err)
		}
	}
	benchI18nMapSink = msgs
}
