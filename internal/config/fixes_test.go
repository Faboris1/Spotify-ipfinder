package config

import (
	"path/filepath"
	"testing"
)

func TestAuditFixesConfig(t *testing.T) {
	high := Config{Watchdog: WatchdogConfig{FailThreshold: 999}}.Normalize()
	if high.Watchdog.FailThreshold != 100 {
		t.Fatalf("FailThreshold = %d; want 100", high.Watchdog.FailThreshold)
	}
	dir := t.TempDir()
	got := resolveDataDir("  "+dir+"  ", false, func() (string, error) { return "", nil })
	if got != filepath.Clean(dir) {
		t.Fatalf("resolveDataDir trimmed = %q; want %q", got, filepath.Clean(dir))
	}
}
