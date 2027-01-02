package config

import (
	"path/filepath"
	"testing"
)

func BenchmarkConfigLoadAndNormalize(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := Save(path, Default().Normalize()); err != nil {
		b.Fatalf("Save: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		cfg, err := Load(path, false)
		if err != nil {
			b.Fatalf("Load: %v", err)
		}
		if cfg.Version == 0 {
			b.Fatal("unexpected zero version")
		}
	}
}
