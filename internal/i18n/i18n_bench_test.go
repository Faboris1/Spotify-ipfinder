package i18n

import "testing"

func BenchmarkLookupT(b *testing.B) {
	prev := Current()
	defer Set(prev)

	for _, tc := range []struct {
		name string
		lang Lang
	}{
		{"EN", LangEN},
		{"RU", LangRU},
	} {
		b.Run(tc.name, func(b *testing.B) {
			Set(tc.lang)
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_ = T("flyout.status.ok")
			}
		})
	}
	b.Run("Parallel", func(b *testing.B) {
		Set(LangEN)
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				_ = T("flyout.status.ok")
			}
		})
	})
}

func BenchmarkFormatTf(b *testing.B) {
	prev := Current()
	defer Set(prev)

	for _, tc := range []struct {
		name string
		lang Lang
	}{
		{"EN", LangEN},
		{"RU", LangRU},
	} {
		b.Run(tc.name, func(b *testing.B) {
			Set(tc.lang)
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_ = Tf("flyout.hero.ping_ms", 62)
			}
		})
	}
}
